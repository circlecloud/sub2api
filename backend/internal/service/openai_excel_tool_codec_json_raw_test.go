//go:build unit

package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/exceldashboard"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func excelJSONRawTestOuter(summary, code, metadata string, references []any) map[string]any {
	return map[string]any{"summary": summary, "code": code, "extended_summary": metadata, "references": references, "destructive": false}
}

func excelJSONRawParserTestOptions(name string, fields ...string) excelToolOptions {
	binding := excelJSONRawFieldBinding{ToolName: name, ToolType: "function", MetadataOnly: len(fields) == 0}
	if len(fields) > 0 {
		field := fields[0]
		binding.CodeField, binding.ReferenceFields = &field, append([]string{}, fields[1:]...)
	}
	return excelToolOptions{Protocol: ExcelToolProtocolJSONRaw, jsonRawBindings: map[string]excelJSONRawFieldBinding{name: binding}}
}

func TestExcelJSONRawCustomUniqueLeafAuthorization(t *testing.T) {
	tools := excelTestNamespaceTools("functions", map[string]any{"type": "custom", "name": "exec"})
	_, catalog, err := excelCanonicalTools(tools)
	if err != nil {
		t.Fatal(err)
	}
	opts := excelToolOptions{Protocol: ExcelToolProtocolJSONRaw, parallel: true}
	outer := excelJSONRawTestOuter(excelJSONRawMarkerPrefix+"custom/exec", "opaque\r\n合成", `{"title":"检查单元格"}`, []any{})
	encoded, _ := json.Marshal(outer)
	native := excelCodecNative(t, ExcelToolProtocolJSONRaw, "call_leaf", map[string]any{})
	native["arguments"] = string(encoded)
	calls, _, err := decodeExcelToolBatch(native, catalog, opts)
	if err != nil || len(calls) != 1 || calls[0]["name"] != "exec" || calls[0]["namespace"] != "functions" || calls[0]["input"] != outer["code"] {
		t.Fatalf("unique custom marker was not authorized: calls=%v err=%v", calls, err)
	}
	prepared, err := prepareExcelTools(map[string]any{"tools": tools}, ExcelToolProtocolJSONRaw)
	if err != nil {
		t.Fatal(err)
	}
	history, _, _, err := excelRebuildHistoryCallPrepared(calls[0], t.Name(), prepared, catalog)
	if err != nil {
		t.Fatal(err)
	}
	var replayed excelJSONRawToolOuter
	if err := json.Unmarshal([]byte(history["arguments"].(string)), &replayed); err != nil {
		t.Fatal(err)
	}
	if replayed.Summary != excelJSONRawMarkerPrefix+"custom/functions.exec" || replayed.ExtendedSummary != "{}" || replayed.Code != outer["code"] {
		t.Fatalf("custom history changed: %+v", replayed)
	}
	previews := newExcelToolPreviews(catalog, opts)
	added := cloneExcelObject(native)
	added["arguments"], added["status"] = "", "in_progress"
	if err := previews.observe(0, added, string(encoded), nil, false); err != nil {
		t.Fatal(err)
	}
	events := previews.events()
	if previews.err != nil || len(events) == 0 || events[0]["item"].(map[string]any)["namespace"] != "functions" || previews.states[0].markerName != "exec" {
		t.Fatalf("preview lost catalog key or raw marker: events=%v err=%v", events, previews.err)
	}
	operation, err := excelRepairIntendedOperation(native, catalog, opts)
	if err != nil || operation.name != "functions.exec" || operation.kind != "custom" {
		t.Fatalf("repair target did not use authorized catalog key: op=%v err=%v", operation, err)
	}
	changed := cloneExcelObject(outer)
	changed["summary"] = excelJSONRawMarkerPrefix + "custom/functions.exec"
	changedJSON, _ := json.Marshal(changed)
	changedText := string(changedJSON)
	if err := previews.observe(0, native, "", &changedText, true); err == nil {
		t.Fatal("equivalent marker spelling replaced an already observed marker")
	}
	ambiguousTools := append(cloneExcelTools(tools), excelTestNamespaceTools("other", map[string]any{"type": "function", "name": "exec"})...)
	_, ambiguous, err := excelCanonicalTools(ambiguousTools)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := decodeExcelToolBatch(native, ambiguous, opts); err == nil {
		t.Fatal("function declaration did not make the custom leaf ambiguous")
	}
	exactTools := append(cloneExcelTools(tools), map[string]any{"type": "custom", "name": "exec"})
	_, exact, _ := excelCanonicalTools(exactTools)
	calls, _, err = decodeExcelToolBatch(native, exact, opts)
	if err != nil || calls[0]["namespace"] != nil {
		t.Fatalf("exact declaration did not win: calls=%v err=%v", calls, err)
	}
	functionOuter := excelJSONRawTestOuter(excelJSONRawMarkerPrefix+"function/exec", "", "{}", []any{})
	functionJSON, _ := json.Marshal(functionOuter)
	function := cloneExcelObject(native)
	function["arguments"] = string(functionJSON)
	_, functionCatalog, _ := excelCanonicalTools(excelTestNamespaceTools("functions", map[string]any{"type": "function", "name": "exec"}))
	if _, _, err := decodeExcelToolBatch(function, functionCatalog, opts); err == nil {
		t.Fatal("JSON RAW function leaf was relaxed")
	}
	rawText, err := excelEncodeToolOuter(ExcelToolProtocolRAW, strings.Repeat("1", 32), "exec", "custom", "opaque")
	if err != nil {
		t.Fatal(err)
	}
	rawNative := cloneExcelObject(native)
	rawNative["arguments"] = rawText
	if _, _, err := decodeExcelToolBatch(rawNative, catalog, excelToolOptions{Protocol: ExcelToolProtocolRAW, RequestNonce: strings.Repeat("1", 32)}); err == nil {
		t.Fatal("RAW custom leaf was relaxed")
	}
	jsonNative := excelNativeCall(t, map[string]any{"name": "exec", "input": "opaque"})
	if _, _, err := decodeExcelToolBatch(jsonNative, catalog, excelToolOptions{Protocol: ExcelToolProtocolJSON}); err == nil {
		t.Fatal("JSON envelope custom leaf was relaxed")
	}
}

func TestExcelJSONRawCustomMetadata(t *testing.T) {
	const input = "  {\"title\":\"原始输入\"}\r\n"
	opts := excelCodecDeclaredTestOptions(excelToolOptions{Protocol: ExcelToolProtocolJSONRaw}, "exec", "custom")
	catalog := excelTestCatalog(map[string]string{"exec": "custom"})
	for _, test := range []struct {
		name   string
		value  any
		reason string
	}{
		{"empty_object", `{}`, ""},
		{"title", ` {"title":"检查标题：雪\ud83d\ude00"} `, ""},
		{"empty_title", `{"title":""}`, ""},
		{"array", `[]`, "json_raw_metadata_invalid"},
		{"null_object", `null`, "json_raw_metadata_invalid"},
		{"string_object", `"title"`, "json_raw_metadata_invalid"},
		{"bad_json", `{"title":"missing brace"`, "json_raw_metadata_invalid"},
		{"trailing_json", `{"title":"label"}{}`, "json_raw_metadata_invalid"},
		{"numeric_title", `{"title":1}`, "json_raw_metadata_invalid"},
		{"null_title", `{"title":null}`, "json_raw_metadata_invalid"},
		{"object_title", `{"title":{"input":"alternate"}}`, "json_raw_metadata_invalid"},
		{"duplicate_title", `{"title":"a","\u0074itle":"b"}`, "json_raw_metadata_invalid"},
		{"invalid_unicode", `{"title":"\ud800"}`, "json_raw_metadata_invalid"},
		{"bom", "\ufeff{}", "json_raw_metadata_invalid"},
		{"input", `{"title":"label","input":"alternate"}`, "json_raw_metadata_invalid"},
		{"code", `{"code":"alternate"}`, "json_raw_metadata_invalid"},
		{"name", `{"name":"alternate"}`, "json_raw_metadata_invalid"},
		{"outer_object", map[string]any{}, "outer_types_invalid"},
	} {
		metadata, err := json.Marshal(test.value)
		if err != nil {
			t.Fatal(err)
		}
		code, _ := json.Marshal(input)
		marker := `"summary":"excel2api.probe.json/custom/exec"`
		payload := `"code":` + string(code)
		meta := `"extended_summary":` + string(metadata)
		outerTail := `,"references":[],"destructive":false}`
		for _, order := range []struct {
			name string
			wire string
		}{
			{"summary_first", "{" + marker + "," + payload + "," + meta + outerTail},
			{"metadata_first", "{" + meta + "," + payload + "," + marker + outerTail},
		} {
			t.Run(test.name+"/"+order.name, func(t *testing.T) {
				var wantErr error
				if test.reason != "" {
					wantErr = excelToolError(test.reason)
				}
				native := map[string]any{"type": "function_call", "name": "run_officejs", "id": "fc_metadata", "call_id": "call_metadata", "status": "completed", "arguments": order.wire}
				calls, _, err := decodeExcelToolBatch(native, catalog, opts)
				if !errors.Is(err, wantErr) {
					t.Fatalf("complete tool error = %v, want %v", err, wantErr)
				}
				parser := newExcelTransportParserWithOptions(opts)
				var gotErr error
				var final *excelRawToolEnvelope
				var deltas strings.Builder
				for i := 0; i < len(order.wire); i++ {
					parser.feed(order.wire[i : i+1])
					for _, event := range parser.drainEvents() {
						switch event.kind {
						case "error":
							gotErr = event.err
						case "delta":
							if event.field != "input" {
								t.Fatalf("unexpected custom delta field %q", event.field)
							}
							deltas.WriteString(event.text)
						case "member_done":
							final = event.rawEnvelope
						}
					}
				}
				parser.finish()
				if !errors.Is(gotErr, wantErr) || parser.failed != (wantErr != nil) {
					t.Fatalf("stream tool error = %v, want %v", gotErr, wantErr)
				}
				if wantErr != nil {
					if len(calls) != 0 || final != nil {
						t.Fatal("invalid custom metadata completed a tool call")
					}
					return
				}
				if len(calls) != 1 || calls[0]["type"] != "custom_tool_call" || calls[0]["input"] != input {
					t.Fatalf("unexpected complete calls: %v", calls)
				}
				if final == nil || !reflect.DeepEqual(final.envelope, map[string]any{"name": "exec", "input": input}) || deltas.String() != input {
					t.Fatalf("streamed custom payload changed: final=%+v deltas=%q", final, deltas.String())
				}
			})
		}
	}
}

func TestExcelDashboardCustomJSONRawMetadata(t *testing.T) {
	const input = "opaque payload\r\n雪"
	for _, metadataFirst := range []bool{false, true} {
		for _, test := range []struct {
			name, metadata string
			valid          bool
		}{
			{"title", `{"title":"private_title"}`, true},
			{"extra_field", `{"title":"private_title","input":"alternate"}`, false},
		} {
			order := "summary_first"
			if metadataFirst {
				order = "metadata_first"
			}
			t.Run(test.name+"/"+order, func(t *testing.T) {
				marker := `"summary":"excel2api.probe.json/custom/exec"`
				metadata := `"extended_summary":` + string(excelJSON(t, test.metadata))
				if metadataFirst {
					marker, metadata = metadata, marker
				}
				first := "{" + marker + `,"code":` + string(excelJSON(t, input))
				rest := "," + metadata + `,"destructive":false,"references":[]}`
				native := earlyParityNative(first + rest)
				wire := excelFrame(t, earlyParityStart(native, 0)) + excelFrame(t, earlyParityDelta(native, 0, first)) + excelFrame(t, earlyParityDelta(native, 0, rest)) +
					excelFixtureProtocolDoneFrames(t, native, 0) + excelFrame(t, earlyParityCompleted(native))
				detail, public := excelDashboardTestDetail(t, func(c *gin.Context) {
					ctx := c.Request.Context()
					opts := excelCodecDeclaredTestOptions(excelToolOptions{Protocol: ExcelToolProtocolJSONRaw}, "exec", "custom")
					body := newExcelStreamBodyWithOptions(ctx, io.NopCloser(strings.NewReader(wire)), excelTestCatalog(map[string]string{"exec": "custom"}), t.Name(), time.Minute, false, opts)
					defer body.Close()
					data, readErr := io.ReadAll(body)
					<-body.done
					terminal, result, _, stateErr := body.state.snapshot()
					body.confirmDelivery(readErr == nil && stateErr == nil)
					if test.valid {
						require.NoError(t, readErr)
						require.NoError(t, stateErr)
						require.Equal(t, "response.completed", terminal)
						output := result["output"].([]any)
						require.Len(t, output, 1)
						require.Equal(t, input, output[0].(map[string]any)["input"])
					} else {
						require.Error(t, stateErr)
						require.NotEqual(t, "response.completed", terminal)
					}
					_, _ = c.Writer.Write(data)
				})
				require.NotContains(t, public.Body.String(), "private_title")
				var metadataIssue *exceldashboard.Diagnostic
				for i := range detail.Errors {
					if detail.Errors[i].Stage == "json_raw_metadata" {
						metadataIssue = &detail.Errors[i]
						break
					}
				}
				if test.valid {
					require.Nil(t, metadataIssue)
				} else {
					require.NotContains(t, public.Body.String(), "response.custom_tool_call_input.done")
					require.True(t, detail.HasError)
					require.NotNil(t, metadataIssue)
					require.Equal(t, "/extended_summary", metadataIssue.Path)
					require.Equal(t, "exec", metadataIssue.ToolName)
					require.Equal(t, native["call_id"], metadataIssue.CallID)
				}
				require.Condition(t, func() bool {
					for _, raw := range detail.Tools {
						var tool exceldashboard.Tool
						require.NoError(t, json.Unmarshal(raw, &tool))
						if tool.CallID != native["call_id"] || tool.Protocol != string(ExcelToolProtocolJSONRaw) || tool.Raw != native["arguments"] {
							continue
						}
						if test.valid {
							return tool.Name == "exec" && tool.Arguments == input
						}
						return tool.Arguments == nil
					}
					return false
				}, "raw metadata may be recorded in the private snapshot while only code supplies the reconstructed input")
			})
		}
	}
}

func TestExcelJSONRawConfiguredRouting(t *testing.T) {
	config := DefaultOpenAIExcelJSONRawFieldsConfig()
	config.References = []string{"path", "cwd", "file"}
	config.ExtendedSummary = []string{"description", "explanation"}
	for _, test := range []struct {
		name, payload, summary, code, metadata string
		references                             []any
	}{
		{"configured_order", `{"command":"first","code":"second","path":"P","cwd":"C","n":2,"description":"D"}`, "code/path/cwd", "second", `{"command":"first","description":"D","n":2}`, []any{"P", "C"}},
		{"reference_order", `{"cwd":"C","file":"F","path":"P"}`, "path/cwd/file", "P", `{}`, []any{"C", "F"}},
		{"typed_candidates", `{"code":1,"path":null,"query":"","cwd":"雪"}`, "query/cwd", "", `{"code":1,"path":null}`, []any{"雪"}},
		{"ordinary_string_fallback", `{"explanation":"说明","other":"文本","n":1}`, "explanation", "说明", `{"n":1,"other":"文本"}`, []any{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			wire, err := excelEncodeToolOuter(ExcelToolProtocolJSONRaw, "", "functions.tool", "function", test.payload, config)
			if err != nil {
				t.Fatal(err)
			}
			assertExcelToolOuterOrder(t, wire)
			var outer map[string]any
			if err := decodeExcelToolJSON([]byte(wire), &outer); err != nil {
				t.Fatal(err)
			}
			summary := excelJSONRawMarkerPrefix + "function/functions.tool"
			if test.summary != "" {
				summary += "/" + test.summary
			}
			if outer["summary"] != summary || outer["code"] != test.code || outer["extended_summary"] != test.metadata || !reflect.DeepEqual(outer["references"], test.references) {
				t.Fatalf("routing mismatch: %s", wire)
			}
			decoded, err := excelDecodeToolOuterValues(outer, excelToolOptions{Protocol: ExcelToolProtocolJSONRaw})
			if err != nil {
				t.Fatal(err)
			}
			var expected any
			if err := decodeExcelToolJSON([]byte(test.payload), &expected); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(decoded.(*excelRawToolEnvelope).envelope["arguments"], expected) {
				t.Fatalf("payload changed: %#v", decoded)
			}
		})
	}
}

func TestExcelJSONRawSchemaBindingPriority(t *testing.T) {
	for _, test := range []struct {
		name                           string
		required, code, refs, metadata []string
		wantCode                       string
		wantRefs                       []string
	}{
		{"configured_code", nil, []string{"missing", "number", "z", "a"}, nil, nil, "z", []string{}},
		{"configured_references", nil, nil, []string{"missing", "number", "z", "a"}, nil, "z", []string{"a"}},
		{"configured_code_before_single_required", []string{"body"}, []string{"optional"}, []string{"path"}, []string{"body"}, "optional", []string{"path"}},
		{"single_required_without_code_candidate", []string{"body"}, nil, []string{"path"}, []string{"body"}, "body", []string{"path"}},
		{"required_code_order", []string{"title", "path", "body"}, []string{"body", "title"}, []string{"path"}, nil, "body", []string{"path"}},
		{"reversed_code_order", []string{"body", "path", "title"}, []string{"title", "body"}, []string{"path"}, nil, "title", []string{"path"}},
		{"code_before_multiple_required", []string{"beta", "alpha", "path"}, []string{"optional"}, []string{"path"}, []string{"beta"}, "optional", []string{"path"}},
		{"ungrouped_required", []string{"beta", "alpha", "path"}, nil, []string{"path"}, []string{"beta"}, "alpha", []string{"path"}},
		{"excluded_required", []string{"title", "path"}, []string{"optional"}, []string{"path"}, []string{"title"}, "optional", []string{"path"}},
		{"reference_fallback", []string{"title", "path"}, nil, []string{"z", "path"}, []string{"title"}, "z", []string{"path"}},
		{"sorted_fallback", nil, nil, nil, []string{"alpha"}, "a", []string{}},
		{"code_before_empty_required", []string{""}, []string{"optional"}, []string{"path"}, nil, "optional", []string{"path"}},
		{"empty_required", []string{""}, nil, []string{"path"}, nil, "", []string{"path"}},
		{"unicode_config_order", []string{"中", "𐍈", "é"}, []string{"𐍈", "中", "é"}, []string{"z", "a"}, nil, "𐍈", []string{"z", "a"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := OpenAIExcelJSONRawFieldsConfig{Code: append([]string{}, test.code...), References: append([]string{}, test.refs...), ExtendedSummary: append([]string{}, test.metadata...), Methods: map[string]OpenAIExcelJSONRawFieldGroups{}}
			if err := config.Validate(); err != nil {
				t.Fatal(err)
			}
			var previous excelJSONRawFieldBinding
			for _, names := range [][]string{{"", "a", "alpha", "beta", "body", "optional", "path", "title", "z", "é", "中", "𐍈"}, {"𐍈", "中", "é", "z", "title", "path", "optional", "body", "beta", "alpha", "a", ""}} {
				properties := map[string]any{"number": map[string]any{"type": "number"}}
				for _, name := range names {
					if name != "" || strings.HasSuffix(test.name, "empty_required") {
						properties[name] = map[string]any{"type": "string"}
					}
				}
				tool := map[string]any{"name": "Edit", "type": "function", "parameters": map[string]any{"type": "object", "properties": properties, "required": test.required}}
				binding := excelJSONRawBindTool(tool, config)
				if binding.MetadataOnly || binding.CodeField == nil || *binding.CodeField != test.wantCode || !reflect.DeepEqual(binding.ReferenceFields, test.wantRefs) {
					t.Fatalf("unexpected binding: %#v", binding)
				}
				if previous.ToolName != "" && !reflect.DeepEqual(binding, previous) {
					t.Fatal("schema property order changed binding")
				}
				previous = binding
			}
		})
	}
}

func TestExcelJSONRawSchemaBindingSafety(t *testing.T) {
	keywordCode, bodyCode := "if", "body"
	for _, test := range []struct {
		name, schema string
		wantCode     *string
	}{
		{"missing_schema", `null`, nil},
		{"boolean_schema", `true`, nil},
		{"missing_properties", `{"type":"object"}`, nil},
		{"nullable_only", `{"type":"object","properties":{"body":{"type":["string","null"]},"slash/name":{"type":"string"},"constant":{"const":"literal"}}}`, nil},
		{"reference", `{"type":"object","properties":{"body":{"type":"string"}},"$ref":"#/$defs/tool","$defs":{"tool":{"type":"object"}}}`, nil},
		{"branch", `{"type":"object","properties":{"body":{"type":"string"}},"anyOf":[{"required":["body"]},{}]}`, nil},
		{"nested_branch", `{"type":"object","properties":{"body":{"type":"string"},"nested":{"allOf":[{"type":"object"}]}}}`, &bodyCode},
		{"complex_string", `{"type":"object","properties":{"body":{"type":"string","allOf":[{"minLength":1}]}}}`, nil},
		{"pattern", `{"type":"object","properties":{"body":{"type":"string"}},"patternProperties":{"^x":{"type":"string"}}}`, nil},
		{"root_oneof", `{"type":"object","properties":{"body":{"type":"string"},"a":{"type":"integer"}},"additionalProperties":false,"oneOf":[{"type":"object","properties":{"body":{"type":"string"}},"required":["body"],"additionalProperties":false},{"type":"object","properties":{"a":{"type":"integer"}},"required":["a"],"additionalProperties":false}]}`, &bodyCode},
		{"oneof_open_root", `{"type":"object","properties":{"body":{"type":"string"}},"oneOf":[{"type":"object","properties":{"body":{"type":"string"}},"additionalProperties":false}]}`, nil},
		{"oneof_open_branch", `{"type":"object","properties":{"body":{"type":"string"}},"additionalProperties":false,"oneOf":[{"type":"object","properties":{"body":{"type":"string"}}}]}`, nil},
		{"oneof_changed_property", `{"type":"object","properties":{"body":{"type":"string"}},"additionalProperties":false,"oneOf":[{"type":"object","properties":{"body":{"type":"string","minLength":1}},"additionalProperties":false}]}`, nil},
		{"oneof_added_property", `{"type":"object","properties":{"body":{"type":"string"}},"additionalProperties":false,"oneOf":[{"type":"object","properties":{"other":{"type":"string"}},"additionalProperties":false}]}`, nil},
		{"oneof_duplicate_required", `{"type":"object","properties":{"body":{"type":"string"}},"additionalProperties":false,"oneOf":[{"type":"object","properties":{"body":{"type":"string"}},"required":["body","body"],"additionalProperties":false}]}`, nil},
		{"oneof_unknown_required", `{"type":"object","properties":{"body":{"type":"string"}},"additionalProperties":false,"oneOf":[{"type":"object","properties":{"body":{"type":"string"}},"required":["other"],"additionalProperties":false}]}`, nil},
		{"oneof_complex_branch", `{"type":"object","properties":{"body":{"type":"string"}},"additionalProperties":false,"oneOf":[{"type":"object","properties":{"body":{"type":"string"}},"additionalProperties":false,"anyOf":[{}]}]}`, nil},
		{"invalid_required", `{"type":"object","properties":{"body":{"type":"string"}},"required":["body",null]}`, nil},
		{"keyword_names_and_annotations", `{"type":"object","properties":{"if":{"type":["string"]},"allOf":{"type":"string"}},"required":["if"],"default":{"$ref":"literal"},"examples":[{"if":"literal"}],"enum":[{"oneOf":"literal"}],"const":{"then":"literal"}}`, &keywordCode},
	} {
		t.Run(test.name, func(t *testing.T) {
			var schema any
			if err := decodeExcelToolJSON([]byte(test.schema), &schema); err != nil {
				t.Fatal(err)
			}
			binding := excelJSONRawBindTool(map[string]any{"name": "Edit", "type": "function", "parameters": schema}, DefaultOpenAIExcelJSONRawFieldsConfig())
			if !reflect.DeepEqual(binding.CodeField, test.wantCode) || binding.MetadataOnly != (test.wantCode == nil) {
				t.Fatalf("unexpected schema binding: %#v", binding)
			}
			if test.wantCode == nil {
				wire, err := excelEncodeJSONRawToolOuter("Edit", "function", map[string]any{"body": "original", "nested": map[string]any{"z": false, "a": []any{nil, 0}}}, DefaultOpenAIExcelJSONRawFieldsConfig(), binding)
				if err != nil {
					t.Fatal(err)
				}
				var outer excelJSONRawToolOuter
				if err := json.Unmarshal([]byte(wire), &outer); err != nil {
					t.Fatal(err)
				}
				if outer.Summary != excelJSONRawMarkerPrefix+"function/Edit" || outer.Code != "" || len(outer.References) != 0 || outer.ExtendedSummary != `{"body":"original","nested":{"a":[null,0],"z":false}}` {
					t.Fatalf("unsafe schema did not preserve all metadata: %s", wire)
				}
			}
		})
	}
}

func TestExcelJSONRawBoundSlotEncoding(t *testing.T) {
	var tool map[string]any
	if err := decodeExcelToolJSON([]byte(`{"name":"Edit","type":"function","parameters":{"type":"object","properties":{"body":{"type":["string"]},"z":{"type":"string"},"middle":{"type":"string"},"a":{"type":"string"},"nullable":{"type":["string","null"]},"slash/name":{"type":"string"}},"required":["nullable","body","slash/name"]}}`), &tool); err != nil {
		t.Fatal(err)
	}
	config := OpenAIExcelJSONRawFieldsConfig{Code: []string{"nullable"}, References: []string{"z", "middle", "a"}, ExtendedSummary: []string{}, Methods: map[string]OpenAIExcelJSONRawFieldGroups{}}
	binding := excelJSONRawBindTool(tool, config)
	if binding.CodeField == nil || *binding.CodeField != "body" || !reflect.DeepEqual(binding.MetadataFields, []string{"nullable", "slash/name"}) {
		t.Fatalf("nullable or slash-bearing strings became slots: %#v", binding)
	}
	for _, test := range []struct {
		name, payload, fields, code string
		references                  []any
	}{
		{"all_references", `{"a":"A","middle":"M","body":"雪😀","z":"Z","nullable":"kept","slash/name":"literal","extra":{"z":[false,0,null],"a":1}}`, "/body/z/middle/a", "雪😀", []any{"Z", "M", "A"}},
		{"optional_compression", `{"a":"","body":"","z":"Z"}`, "/body/z/a", "", []any{"Z", ""}},
		{"no_references", `{"body":"B"}`, "/body", "B", []any{}},
		{"missing_code", `{"z":"Z","a":"A","other":"not replacement"}`, "", "", []any{}},
		{"null_code", `{"body":null,"z":"Z"}`, "", "", []any{}},
		{"number_reference", `{"body":"B","z":0}`, "", "", []any{}},
		{"boolean_reference", `{"body":"B","middle":false}`, "", "", []any{}},
		{"nested_reference", `{"body":"B","a":{"inside":[null,false,0]}}`, "", "", []any{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			wire, err := excelEncodeJSONRawToolOuter("Edit", "function", test.payload, config, binding)
			if err != nil {
				t.Fatal(err)
			}
			var outer map[string]any
			if err := decodeExcelToolJSON([]byte(wire), &outer); err != nil {
				t.Fatal(err)
			}
			if outer["summary"] != excelJSONRawMarkerPrefix+"function/Edit"+test.fields || outer["code"] != test.code || !reflect.DeepEqual(outer["references"], test.references) {
				t.Fatalf("bound slots changed: %s", wire)
			}
			decoded, err := excelDecodeToolOuterValues(outer, excelToolOptions{Protocol: ExcelToolProtocolJSONRaw})
			if err != nil {
				t.Fatal(err)
			}
			var expected map[string]any
			if err := decodeExcelToolJSON([]byte(test.payload), &expected); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(decoded.(*excelRawToolEnvelope).envelope["arguments"], expected) {
				t.Fatalf("bound encoding changed values: %s", wire)
			}
			if test.fields == "" {
				metadata, _ := json.Marshal(expected)
				if outer["extended_summary"] != string(metadata) {
					t.Fatal("metadata fallback dropped arguments")
				}
			}
		})
	}
}

func TestExcelJSONRawBindingSharedPromptAndHistory(t *testing.T) {
	var raw map[string]any
	if err := decodeExcelToolJSON([]byte(`{"tools":[{"type":"namespace","name":"workspace","tools":[{"type":"function","name":"Edit","parameters":{"type":"object","properties":{"body":{"type":"string"},"title":{"type":"string"},"path":{"type":"string"},"tail":{"type":"string"},"overwrite":{"type":"boolean"}},"required":["title","path","body"]}}]}]}`), &raw); err != nil {
		t.Fatal(err)
	}
	prepared, err := prepareExcelTools(raw)
	if err != nil {
		t.Fatal(err)
	}
	if prepared.jsonRawBindings != nil {
		t.Fatal("fields were bound before final protocol configuration")
	}
	config := DefaultOpenAIExcelJSONRawFieldsConfig()
	config.Methods["EDIT"] = OpenAIExcelJSONRawFieldGroups{Code: []string{"title"}, References: []string{"path", "tail"}, ExtendedSummary: []string{"body"}}
	config.Methods["WORKSPACE.EDIT"] = OpenAIExcelJSONRawFieldGroups{Code: []string{"body"}, References: []string{"tail", "path"}, ExtendedSummary: []string{"title"}}
	transport := OpenAIExcelToolTransportConfig{Default: ExcelToolProtocolJSONRaw, Models: map[string]ExcelToolProtocol{}}
	if err := prepared.selectProtocol(transport, "model", config); err != nil {
		t.Fatal(err)
	}
	groups := config.Methods["WORKSPACE.EDIT"]
	groups.Code[0], groups.References[0] = "other", "missing"
	config.Methods["WORKSPACE.EDIT"] = groups
	if err := prepared.selectProtocol(transport, "model", config); err != nil {
		t.Fatal(err)
	}
	instructions, err := excelSelectedToolInstructions(prepared, raw["tools"], nil, true)
	if err != nil {
		t.Fatal(err)
	}
	reminder, err := excelToolProtocolReminderPrepared(prepared, true)
	if err != nil {
		t.Fatal(err)
	}
	binding := excelPreparedJSONRawBinding(prepared, "workspace.Edit", "function")
	bindingJSON, _ := json.Marshal(binding)
	for _, prompt := range []string{instructions, reminder} {
		if !strings.Contains(prompt, `Tool "workspace.Edit": fixed JSON RAW binding `+string(bindingJSON)) {
			t.Fatal("prompt and history did not share the request binding")
		}
		var example excelJSONRawToolOuter
		if err := json.Unmarshal([]byte(excelTransportPromptExample(t, prompt, "Outer arguments JSON: ")), &example); err != nil {
			t.Fatal(err)
		}
		if example.Summary != excelJSONRawMarkerPrefix+"function/workspace.Edit/body/tail/path" || len(example.References) != 2 || example.Code == "" {
			t.Fatal("prompt example did not use fixed slots")
		}
	}
	if !strings.Contains(instructions, `"json_raw_binding":`+string(bindingJSON)) {
		t.Fatal("tool directory omitted its fixed binding")
	}
	var stable string
	for _, payload := range []string{`{"title":"title","path":"P","body":"原文😀","tail":"","overwrite":false,"extra":{"z":0,"a":[false,null]}}`, `{"extra":{"a":[false,null],"z":0},"overwrite":false,"tail":"","body":"原文😀","path":"P","title":"title"}`} {
		item := map[string]any{"type": "function_call", "name": "Edit", "namespace": "workspace", "call_id": "call_fixed_binding", "arguments": payload}
		native, client, _, err := excelRebuildHistoryCallPrepared(item, t.Name(), prepared, prepared.catalog)
		if err != nil {
			t.Fatal(err)
		}
		if client["call_id"] != item["call_id"] || native["call_id"] != item["call_id"] || stable != "" && native["arguments"] != stable {
			t.Fatal("fixed-binding history changed identity or depended on argument key order")
		}
		stable = native["arguments"].(string)
		var outer excelJSONRawToolOuter
		if err := json.Unmarshal([]byte(stable), &outer); err != nil {
			t.Fatal(err)
		}
		if outer.Summary != excelJSONRawMarkerPrefix+"function/workspace.Edit/body/tail/path" || outer.Code != "原文😀" || !reflect.DeepEqual(outer.References, []any{"", "P"}) || outer.ExtendedSummary != `{"extra":{"a":[false,null],"z":0},"overwrite":false,"title":"title"}` {
			t.Fatalf("history did not use snapshotted fixed slots: %s", stable)
		}
	}
	for _, test := range []struct {
		name     string
		bindings map[string]excelJSONRawFieldBinding
	}{
		{"undeclared", map[string]excelJSONRawFieldBinding{}},
		{"other_namespace", map[string]excelJSONRawFieldBinding{"other.Edit": binding}},
		{"custom_declaration", map[string]excelJSONRawFieldBinding{"workspace.Edit": {ToolName: "workspace.Edit", ToolType: "custom"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			copy := *prepared
			copy.jsonRawBindings = test.bindings
			item := map[string]any{"type": "function_call", "name": "Edit", "namespace": "workspace", "call_id": "call_binding_identity", "arguments": `{"body":"old","path":false}`}
			native, _, _, err := excelRebuildHistoryCallPrepared(item, t.Name(), &copy)
			if err != nil {
				t.Fatal(err)
			}
			var outer excelJSONRawToolOuter
			if err := json.Unmarshal([]byte(native["arguments"].(string)), &outer); err != nil {
				t.Fatal(err)
			}
			if outer.Summary != excelJSONRawMarkerPrefix+"function/workspace.Edit" || outer.Code != "" || len(outer.References) != 0 || outer.ExtendedSummary != `{"body":"old","path":false}` {
				t.Fatal("history used a different tool's binding")
			}
		})
	}
}

func TestExcelJSONRawFixedReferencesAndMetadataPrecedence(t *testing.T) {
	for _, test := range []struct {
		name, code, metadata string
		first                any
	}{
		{"nonempty_code", "actual", `{"code":"shadow","path":99,"flag":true}`, "actual"},
		{"empty_code_metadata", "", `{"code":0,"path":99,"flag":true}`, json.Number("0")},
		{"empty_code_missing_key", "", `{"path":99,"flag":true}`, ""},
		{"whitespace_code", " ", `{"code":0,"path":99,"flag":true}`, " "},
	} {
		t.Run(test.name, func(t *testing.T) {
			outer := excelJSONRawTestOuter(excelJSONRawMarkerPrefix+"function/tool/code/path/cwd", test.code, test.metadata, []any{"overridden-secret", "correct-slot", "surplus"})
			value, err := excelDecodeToolOuterValues(outer, excelToolOptions{Protocol: ExcelToolProtocolJSONRaw})
			if err != nil {
				t.Fatal(err)
			}
			got := value.(*excelRawToolEnvelope).envelope["arguments"].(map[string]any)
			want := map[string]any{"code": test.first, "path": json.Number("99"), "cwd": "correct-slot", "flag": true}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("fixed reference index or metadata precedence changed: %#v", got)
			}
			outer["references"] = []any{"unused", "correct-slot", 1}
			if _, err := excelDecodeToolOuterValues(outer, excelToolOptions{Protocol: ExcelToolProtocolJSONRaw}); err == nil {
				t.Fatal("non-string surplus reference accepted")
			}
		})
	}
}

func TestExcelJSONRawUndeclaredExplicitSlotsRequireCompleteWire(t *testing.T) {
	policy, err := newExcelToolPolicy(map[string]any{}, OpenAIExcelToolFilterConfig{Mode: "off", Names: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	opts := excelToolOptions{Protocol: ExcelToolProtocolJSONRaw, policy: policy}
	for _, test := range []struct {
		name, metadata string
		refs           []any
		valid          bool
	}{
		{"explicit_code_and_reference", `{}`, []any{"R"}, true},
		{"metadata_owns_reference", `{"ref":false}`, []any{"ignored"}, true},
		{"metadata_syntax", `{"broken":`, []any{"R"}, false},
		{"missing_reference", `{}`, []any{}, false},
		{"metadata_cannot_recover_missing_slot", `{"ref":"shadow"}`, []any{}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			outer := excelJSONRawTestOuter(excelJSONRawMarkerPrefix+"function/private.extra/code/ref", "C", test.metadata, test.refs)
			encoded, _ := json.Marshal(outer)
			native := map[string]any{"type": "function_call", "name": "run_officejs", "id": "fc_extra", "call_id": "call_extra", "arguments": string(encoded), "status": "completed"}
			calls, _, err := decodeExcelToolBatch(native, excelToolCatalog{}, opts)
			if (err == nil) != test.valid {
				t.Fatalf("complete extra decode valid=%t: %v", test.valid, err)
			}
			if test.valid && (calls[0]["call_id"] != "call_extra" || calls[0]["id"] != "fc_extra") {
				t.Fatalf("extra call identity changed: %#v", calls)
			}
		})
	}
}

func TestExcelJSONRawMetadataRecoveryRequiresCompleteSchema(t *testing.T) {
	schema := map[string]any{"type": "object", "properties": map[string]any{"code": map[string]any{"type": "string"}, "path": map[string]any{"type": "string"}}, "required": []any{"code", "path"}, "additionalProperties": false}
	opts := excelTestCompiledOptions(t, excelToolOptions{Protocol: ExcelToolProtocolJSONRaw, schemas: map[string]any{"tool": schema}})
	catalog := excelTestCatalog(map[string]string{"tool": "function"})
	for _, test := range []struct {
		name, metadata string
		references     []any
		valid          bool
	}{
		{"syntax_prefix", `{"broken":`, []any{"path"}, true},
		{"syntax_missing_required", `{"broken":`, []any{}, false},
		{"valid_missing_reference", `{}`, []any{}, false},
		{"schema_type", `{"path":2}`, []any{}, false},
		{"schema_additional", `{"extra":true}`, []any{"path"}, false},
		{"duplicate", `{"a":1,"a":2}`, []any{"path"}, false},
		{"duplicate_before_syntax", `{"a":1,"a":2,`, []any{"path"}, false},
		{"unicode", `{"a":"\ud800"}`, []any{"path"}, false},
		{"unicode_before_syntax", `{"a":"\udfff","broken":`, []any{"path"}, false},
		{"nonfinite", `{"a":NaN}`, []any{"path"}, false},
		{"overflow_before_syntax", `{"a":1e400,"broken":`, []any{"path"}, false},
		{"precision", `{"a":1.00000000000000001}`, []any{"path"}, false},
		{"resource", strings.Repeat("[", 129), []any{"path"}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			outer := excelJSONRawTestOuter(excelJSONRawMarkerPrefix+"function/tool/code/path", "code", test.metadata, test.references)
			wire, err := json.Marshal(outer)
			if err != nil {
				t.Fatal(err)
			}
			native := map[string]any{"type": "function_call", "name": "run_officejs", "id": "fc_metadata", "call_id": "call_metadata", "arguments": string(wire), "status": "completed"}
			calls, _, err := decodeExcelToolBatch(native, catalog, opts)
			if test.valid && (err != nil || len(calls) != 1) {
				t.Fatalf("schema-valid prefix rejected: %v", err)
			}
			if !test.valid && err == nil {
				t.Fatal("invalid metadata/schema published a call")
			}
		})
	}
	for _, metadata := range []string{`{"bad":`, `{"description":"not empty"}`, `null`} {
		outer := excelJSONRawTestOuter(excelJSONRawMarkerPrefix+"custom/tool", "opaque", metadata, []any{})
		if _, err := excelDecodeToolOuterValues(outer, opts); err == nil {
			t.Fatal("custom metadata was recovered")
		}
	}
}

func TestExcelJSONRawRejectsKnownInvalidMetadataBeforeIdentity(t *testing.T) {
	for _, wire := range []string{
		`{"extended_summary":"{bad","summary":"excel2api.probe.json/custom/tool","code":"private"}`,
		`{"extended_summary":"{\"a\":1,\"a\":2}","summary":"excel2api.probe.json/function/tool/code","code":"private"}`,
		`{"extended_summary":"[]","summary":"excel2api.probe.json/function/tool/code","code":"private"}`,
	} {
		parser := newExcelTransportParserWithOptions(excelToolOptions{Protocol: ExcelToolProtocolJSONRaw})
		parser.feed(wire)
		if !parser.failed {
			t.Fatal("known invalid metadata was accepted")
		}
		for _, event := range parser.drainEvents() {
			if event.kind != "error" {
				t.Fatalf("invalid metadata published a %s event", event.kind)
			}
		}
	}
}

func TestExcelJSONRawByteStreamOrderAndReferencePrivacy(t *testing.T) {
	for _, wire := range []string{
		`{"summary":"excel2api.probe.json/function/tool/code/path/cwd","code":"雪\n\"\\","references":["overridden-secret","right-slot","unused"],"extended_summary":"{\"path\":99}","destructive":false}`,
		`{"references":["overridden-secret","right-slot","unused"],"code":"雪\n\"\\","destructive":false,"summary":"excel2api.probe.json/function/tool/code/path/cwd","extended_summary":"{\"path\":99}"}`,
		`{"extended_summary":"{\"path\":99}","destructive":false,"references":["overridden-secret","right-slot","unused"],"code":"雪\n\"\\","summary":"excel2api.probe.json/function/tool/code/path/cwd"}`,
	} {
		parser := newExcelTransportParserWithOptions(excelJSONRawParserTestOptions("tool", "code", "path", "cwd"))
		var deltas strings.Builder
		var final *excelRawToolEnvelope
		for _, b := range []byte(wire) {
			parser.feed(string([]byte{b}))
			for _, event := range parser.drainEvents() {
				if event.kind == "error" {
					t.Fatal(event.err)
				}
				if event.kind == "delta" {
					deltas.WriteString(event.text)
					if strings.Contains(deltas.String(), "overridden-secret") || strings.Contains(deltas.String(), "unused") {
						t.Fatal("overridden or surplus reference reached a preview")
					}
				}
				if event.kind == "member_done" {
					final = event.rawEnvelope
				}
			}
		}
		parser.finish()
		if parser.failed || final == nil {
			t.Fatal("byte stream did not complete")
		}
		want, err := excelRAWClientArguments(final.envelope["arguments"].(map[string]any), final.fields)
		if err != nil || deltas.String() != want {
			t.Fatalf("incremental/final mismatch: %q %q %v", deltas.String(), want, err)
		}
		if !strings.Contains(want, `"path":99,"cwd":"right-slot"`) {
			t.Fatalf("metadata precedence changed: %s", want)
		}
	}
}

func TestExcelRAWCallLocalNonceOpaqueAndSchemaPrefix(t *testing.T) {
	for _, nonce := range []string{"opaque-not-hex", strings.Repeat("a", 32)} {
		code := "literal " + excelRAWDelimiter(nonce) + " trailing"
		outer := excelJSONRawTestOuter(excelRAWMarkerPrefix+"function/"+nonce+"/tool/description", code, `{}`, []any{})
		value, err := excelDecodeToolOuterValues(outer, excelToolOptions{Protocol: ExcelToolProtocolRAW, RequestNonce: strings.Repeat("b", 32)})
		if err != nil || value.(*excelRawToolEnvelope).envelope["arguments"].(map[string]any)["description"] != code {
			t.Fatalf("single opaque field rejected: %v", err)
		}
		wire, _ := json.Marshal(outer)
		parser := newExcelTransportParserWithOptions(excelToolOptions{Protocol: ExcelToolProtocolRAW})
		parser.feed(string(wire))
		if parser.failed {
			t.Fatal("opaque delimiter was interpreted as framing")
		}
	}
	catalog := excelTestCatalog(map[string]string{"tool": "function"})
	nonce := strings.Repeat("c", 32)
	outer := excelJSONRawTestOuter(excelRAWMarkerPrefix+"function/"+nonce+"/tool/a/b", "present", `{}`, []any{})
	wire, _ := json.Marshal(outer)
	native := map[string]any{"type": "function_call", "name": "run_officejs", "id": "fc_prefix", "call_id": "call_prefix", "arguments": string(wire)}
	for _, required := range [][]any{{"a"}, {"a", "b"}} {
		opts := excelTestCompiledOptions(t, excelToolOptions{Protocol: ExcelToolProtocolRAW, schemas: map[string]any{"tool": map[string]any{"type": "object", "required": required}}})
		calls, _, err := decodeExcelToolBatch(native, catalog, opts)
		if len(required) == 1 && (err != nil || len(calls) != 1 || calls[0]["arguments"] != `{"a":"present"}`) {
			t.Fatalf("schema-valid RAW prefix rejected: %v", err)
		}
		if len(required) == 2 && err == nil {
			t.Fatal("incomplete RAW arguments passed a required schema")
		}
	}
	id := "call_history_domain"
	sum := sha256.Sum256([]byte("excel2api.probe.raw/history/v1:" + id))
	if excelHistoryNonce(id) != hex.EncodeToString(sum[:16]) {
		t.Fatal("history nonce domain changed")
	}
	if _, err := excelEncodeToolOuter(ExcelToolProtocolRAW, nonce, "tool", "function", map[string]any{"a": "collision" + excelRAWDelimiter(nonce), "b": "tail"}); err == nil {
		t.Fatal("multi-field history delimiter collision accepted")
	}
}

func TestExcelJSONRawRequestSnapshotAndHistory(t *testing.T) {
	raw := map[string]any{"tools": []any{map[string]any{"type": "function", "name": "tool", "parameters": map[string]any{"type": "object", "properties": map[string]any{"query": map[string]any{"type": "string"}, "path": map[string]any{"type": "string"}}}}}}
	prepared, err := prepareExcelTools(raw)
	if err != nil {
		t.Fatal(err)
	}
	config := OpenAIExcelToolTransportConfig{Default: ExcelToolProtocolRAW, Models: map[string]ExcelToolProtocol{"Actual-Model": ExcelToolProtocolJSONRaw}}
	fields := DefaultOpenAIExcelJSONRawFieldsConfig()
	fields.Methods["tool"] = OpenAIExcelJSONRawFieldGroups{Code: []string{"query"}, References: []string{"path"}, ExtendedSummary: []string{}}
	if err := prepared.selectProtocol(config, "Actual-Model", fields); err != nil {
		t.Fatal(err)
	}
	config.Models["Actual-Model"] = ExcelToolProtocolJSON
	groups := fields.Methods["tool"]
	groups.Code[0], groups.References[0] = "content", "cwd"
	fields.Methods["tool"] = groups
	if err := prepared.selectProtocol(config, "Actual-Model", fields); err != nil || prepared.Protocol != ExcelToolProtocolJSONRaw {
		t.Fatal("running request observed updated protocol")
	}
	resolved := prepared.options.JSONRawFields.Resolve("tool")
	if !reflect.DeepEqual(resolved.Code, []string{"query"}) || !reflect.DeepEqual(resolved.References, []string{"path"}) {
		t.Fatal("running request observed updated field lists")
	}
	var stable string
	for _, payload := range []string{`{"path":"P","query":"Q","nested":{"z":2,"a":1}}`, `{"nested":{"a":1,"z":2},"query":"Q","path":"P"}`} {
		item := map[string]any{"type": "function_call", "name": "tool", "call_id": "call_stable", "arguments": payload}
		native, client, _, err := excelRebuildHistoryCallPrepared(item, t.Name(), prepared)
		if err != nil || client["call_id"] != "call_stable" || native["call_id"] != "call_stable" {
			t.Fatalf("history identity changed: %v", err)
		}
		if stable != "" && native["arguments"] != stable {
			t.Fatal("history bytes depended on source key order")
		}
		stable = native["arguments"].(string)
		if !strings.Contains(stable, "function/tool/query/path") {
			t.Fatal("history did not use snapshotted field groups")
		}
	}
	if calls, _, err := decodeExcelToolBatch(map[string]any{"type": "function_call", "name": "run_officejs", "call_id": "call_unauthorized", "id": "fc_unauthorized", "arguments": stable}, nil, prepared.options); err == nil || len(calls) != 0 {
		t.Fatal("history became authority for a new call")
	}
}

func TestExcelJSONRawActualModelAndFieldSnapshot(t *testing.T) {
	account := excelTestAccount()
	account.Credentials["model_mapping"] = map[string]any{"Client-Alias": "Actual-Model"}
	raw := map[string]any{"model": "Client-Alias", "tools": []any{map[string]any{"type": "function", "name": "tool", "parameters": map[string]any{"type": "object", "properties": map[string]any{"query": map[string]any{"type": "string"}, "path": map[string]any{"type": "string"}}}}}, "input": []any{map[string]any{"type": "function_call", "name": "tool", "call_id": "call_snapshot", "arguments": `{"query":"Q","path":"P"}`}}}
	body, _ := json.Marshal(raw)
	settings := defaultOpenAIExcelSettings()
	settings.ToolTransport.Models = map[string]ExcelToolProtocol{"Client-Alias": ExcelToolProtocolJSON, "Actual-Model": ExcelToolProtocolJSONRaw}
	settings.JSONRawFields.Code, settings.JSONRawFields.References, settings.JSONRawFields.ExtendedSummary = []string{"query"}, []string{"path"}, []string{}
	prepared, err := prepareExcelTools(raw)
	if err != nil {
		t.Fatal(err)
	}
	first, err := normalizeExcelResponsesBodyPrepared(context.Background(), account, body, nil, true, prepared, settings)
	if err != nil || prepared.Protocol != ExcelToolProtocolJSONRaw || !strings.Contains(string(first), `"model":"Actual-Model"`) || !strings.Contains(string(first), "function/tool/query/path") {
		t.Fatalf("actual upstream model/field routing was not selected: %v", err)
	}
	settings.ToolTransport.Models["Actual-Model"] = ExcelToolProtocolRAW
	settings.JSONRawFields.Code[0], settings.JSONRawFields.References[0] = "content", "cwd"
	repeated, err := normalizeExcelResponsesBodyPrepared(context.Background(), account, body, nil, true, prepared, settings)
	if err != nil || string(first) != string(repeated) {
		t.Fatalf("request snapshot changed across retry normalization: %v", err)
	}
	settings.ToolTransport.Models = map[string]ExcelToolProtocol{"actual-model": ExcelToolProtocolJSONRaw}
	fresh, err := prepareExcelTools(raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := normalizeExcelResponsesBodyPrepared(context.Background(), account, body, nil, true, fresh, settings); err != nil || fresh.Protocol != ExcelToolProtocolRAW {
		t.Fatalf("model override changed exact-case matching: %v", err)
	}
}

func TestExcelJSONRawProtocolIsolationAndTerminalFrame(t *testing.T) {
	encoded := map[ExcelToolProtocol]string{}
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolRAW, ExcelToolProtocolJSON, ExcelToolProtocolJSONRaw} {
		var err error
		encoded[protocol], err = excelEncodeToolOuter(protocol, strings.Repeat("a", 32), "tool", "function", map[string]any{"code": "opaque"})
		if err != nil {
			t.Fatal(err)
		}
	}
	for selected := range encoded {
		for actual, wire := range encoded {
			_, err := excelDecodeToolOuter(map[string]any{"arguments": wire}, excelToolOptions{Protocol: selected})
			if (selected == actual) != (err == nil) {
				t.Fatalf("protocol isolation selected=%s actual=%s error=%v", selected, actual, err)
			}
		}
	}
	native := map[string]any{"type": "function_call", "name": "run_officejs", "call_id": "call_frame", "id": "fc_frame", "arguments": encoded[ExcelToolProtocolJSONRaw], "status": "completed"}
	stages := excelFrame(t, earlyParityStart(native, 0)) + excelFrame(t, earlyParityDelta(native, 0, native["arguments"].(string))) + excelCodecDoneFrames(t, native, 0)
	completed := excelFrame(t, earlyParityCompleted(native))
	for _, test := range []struct {
		suffix string
		valid  bool
	}{
		{"data: [DONE]\n\n", false},
		{strings.TrimSuffix(completed, "}\n\n"), false},
		{strings.TrimSuffix(completed, "\n"), true},
	} {
		body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(stages+test.suffix)), excelTestCatalog(map[string]string{"tool": "function"}), t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSONRaw})
		wire, _ := io.ReadAll(body)
		<-body.done
		terminal, _, _, err := body.state.snapshot()
		_ = body.Close()
		if test.valid {
			if err != nil || terminal != "response.completed" || !strings.Contains(string(wire), "response.function_call_arguments.done") {
				t.Fatalf("complete terminal frame at EOF was rejected: terminal=%s error=%v", terminal, err)
			}
		} else if err == nil || terminal == "response.completed" || strings.Contains(string(wire), "response.function_call_arguments.done") {
			t.Fatalf("unfinished SSE authorized completion: terminal=%s error=%v", terminal, err)
		}
	}
}

func TestExcelToolCodecReconstructedBudgets(t *testing.T) {
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolRAW, ExcelToolProtocolJSON, ExcelToolProtocolJSONRaw} {
		for _, kind := range []string{"function", "custom"} {
			for _, tc := range []struct{ name, text string }{
				{"ascii", "small payload"},
				{"html", "<small>payload</small>"},
				{"line_separator", "before\u2028after"},
			} {
				t.Run(string(protocol)+"/"+kind+"/"+tc.name, func(t *testing.T) {
					runExcelToolCodecReconstructedBudget(t, protocol, kind, tc.text, true)
				})
			}
		}
	}
}

func runExcelToolCodecReconstructedBudget(t *testing.T, protocol ExcelToolProtocol, kind, text string, valid bool) {
	t.Helper()
	var payload any = map[string]any{"code": text}
	if kind == "custom" {
		payload = text
	}
	outer, err := excelEncodeToolOuter(protocol, strings.Repeat("a", 32), "tool", kind, payload)
	if err != nil {
		t.Fatal(err)
	}
	native := map[string]any{"type": "function_call", "name": "run_officejs", "id": "fc_limit", "call_id": "call_limit", "arguments": outer, "status": "completed"}
	catalog := excelTestCatalog(map[string]string{"tool": kind})
	opts := excelToolOptions{Protocol: protocol}
	_, _, err = decodeExcelToolBatch(native, catalog, opts)
	if valid != (err == nil) {
		t.Fatalf("reconstructed limit valid=%v: %v", valid, err)
	}
	// A pure terminal snapshot must enforce the same budget as stages.
	body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(excelFrame(t, earlyParityCompleted(native)))), catalog, t.Name(), time.Hour, false, opts)
	_, _ = io.Copy(io.Discard, body)
	<-body.done
	terminal, _, _, streamErr := body.state.snapshot()
	_ = body.Close()
	if valid != (terminal == "response.completed" && streamErr == nil) {
		t.Fatalf("terminal budget differs valid=%v terminal=%s: %v", valid, terminal, streamErr)
	}
}

func TestExcelRAWIndependentPayloadAndSummaryBudgets(t *testing.T) {
	nonce := strings.Repeat("a", 32)
	base := excelRAWMarkerPrefix + "function/" + nonce + "/tool"
	for _, kind := range []string{"metadata_whitespace", "metadata_unicode", "summary_ascii", "summary_unicode"} {
		for _, extra := range []int{0, 1} {
			t.Run(kind+"/"+string(rune('0'+extra)), func(t *testing.T) {
				outer := excelJSONRawTestOuter(base, "", `{}`, []any{})
				limit := excelToolClientMaxBytes + extra
				switch kind {
				case "metadata_whitespace":
					outer["extended_summary"] = "{" + strings.Repeat(" ", limit-2) + "}"
				case "metadata_unicode":
					room := limit - len(`{"description":""}`)
					outer["extended_summary"] = `{"description":"` + strings.Repeat("雪", room/3) + strings.Repeat("x", room%3) + `"}`
				case "summary_ascii":
					outer["summary"] = base + "/" + strings.Repeat("a", limit-len(base)-1)
				case "summary_unicode":
					room := limit - len(base) - 1
					outer["summary"] = base + "/" + strings.Repeat("雪", room/3) + strings.Repeat("x", room%3)
				}
				wire, err := json.Marshal(outer)
				if err != nil {
					t.Fatal(err)
				}
				native := map[string]any{"type": "function_call", "name": "run_officejs", "call_id": "call_raw_limit", "id": "fc_raw_limit", "arguments": string(wire)}
				_, _, err = decodeExcelToolBatch(native, excelTestCatalog(map[string]string{"tool": "function"}), excelToolOptions{Protocol: ExcelToolProtocolRAW})
				if (extra == 0) != (err == nil) {
					t.Fatalf("RAW independent budget extra=%d: %v", extra, err)
				}
				parser := newExcelTransportParserWithOptions(excelToolOptions{Protocol: ExcelToolProtocolRAW})
				for offset := 0; offset < len(wire) && !parser.failed; offset += 8191 {
					end := offset + 8191
					if end > len(wire) {
						end = len(wire)
					}
					parser.feed(string(wire[offset:end]))
					parser.drainEvents()
				}
				parser.finish()
				if (extra != 0) != parser.failed {
					t.Fatalf("RAW incremental budget differs extra=%d failed=%v", extra, parser.failed)
				}
			})
		}
	}
}

func TestExcelToolCodecInternalNarrationInstructions(t *testing.T) {
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolRAW, ExcelToolProtocolJSON, ExcelToolProtocolJSONRaw} {
		for _, declared := range []bool{false, true} {
			prepared := &excelPreparedTools{Protocol: protocol}
			if declared {
				prepared.catalog = excelTestCatalog(map[string]string{"tool": "function"})
			}
			text, err := excelToolInstructionsPrepared(prepared, nil, nil, true)
			if err != nil || !strings.Contains(text, excelInternalTransportNarrationInstructions) {
				t.Fatalf("catalog prompt missing internal narration rule: %v", err)
			}
			if declared {
				reminder, err := excelToolProtocolReminderPrepared(prepared, true)
				if err != nil || !strings.Contains(reminder, excelInternalTransportNarrationInstructions) {
					t.Fatal("reminder missing internal narration rule")
				}
			}
		}
	}
}

func TestExcelToolCodecHiddenRetryClassification(t *testing.T) {
	for _, test := range []struct {
		name, pendingCode, terminalCode, expected string
		quota                                     bool
	}{
		{"configured_raw_code", "internal.retry.private", "", "internal.retry.private", false},
		{"bare_rate_limit", "rate_limit_exceeded", "", "rate_limit_exceeded", false},
		{"terminal_precedence", "earlier.retry", "final.retry", "final.retry", false},
		{"quota", "usage_limit_reached", "", "usage_limit_reached", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			pending := map[string]any{"type": "error", "error": map[string]any{"code": test.pendingCode, "message": "private classifier detail"}}
			response := excelCompletedResponse([]any{})
			response["status"] = "failed"
			delete(response, "error")
			if test.terminalCode != "" {
				response["error"] = map[string]any{"code": test.terminalCode}
			}
			wire := excelFrame(t, pending) + excelFrame(t, map[string]any{"type": "response.failed", "response": response})
			round, err := excelReadHiddenRound(context.Background(), io.NopCloser(strings.NewReader(wire)), excelHiddenReadOptions{})
			if err == nil || round == nil || excelStreamFailureDetail(round.RetryEvent)["code"] != test.expected {
				t.Fatalf("hidden classifier lost original error: round=%#v error=%v", round, err)
			}
			if _, matched := excelRetrySSEHeaders(round.RetryEvent, []string{test.expected}); !matched {
				t.Fatal("configured raw retry code no longer matched")
			}
			if excelQuotaExhausted(round.RetryEvent) != test.quota {
				t.Fatal("quota classification changed after diagnostic projection")
			}
		})
	}
}
