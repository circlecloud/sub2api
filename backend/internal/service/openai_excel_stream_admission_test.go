package service

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func excelStreamExtraOptions(t *testing.T, protocol ExcelToolProtocol, mode string) excelToolOptions {
	t.Helper()
	policy, err := newExcelToolPolicy(map[string]any{}, OpenAIExcelToolFilterConfig{Mode: mode, Names: []string{"private.extra"}})
	require.NoError(t, err)
	return excelToolOptions{Protocol: protocol, JSONRawFields: DefaultOpenAIExcelJSONRawFieldsConfig(), policy: policy}
}

func TestExcelStreamExtraToolsWaitForTrustedTerminal(t *testing.T) {
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolJSON, ExcelToolProtocolRAW, ExcelToolProtocolJSONRaw} {
		for _, mode := range []string{"whitelist", "blacklist", "off"} {
			for _, shape := range []string{"wrapped_function", "wrapped_custom", "native_function", "native_custom"} {
				for _, ending := range []string{"completed", "failed", "missing_usage", "eof"} {
					t.Run(string(protocol)+"/"+mode+"/"+shape+"/"+ending, func(t *testing.T) {
						opts := excelStreamExtraOptions(t, protocol, mode)
						if mode == "blacklist" {
							opts.policy.filter.Names = []string{"blocked"}
						}
						kind, payload := "function", any(map[string]any{"q": "EXTRA_PRIVATE_PAYLOAD"})
						if strings.HasSuffix(shape, "custom") {
							kind, payload = "custom", "EXTRA_PRIVATE_PAYLOAD"
						}
						var native map[string]any
						if strings.HasPrefix(shape, "wrapped") {
							arguments, err := excelEncodeToolOuter(protocol, excelHistoryNonce("call_extra"), "private.extra", kind, payload, opts.JSONRawFields)
							require.NoError(t, err)
							native = earlyParityNative(arguments)
						} else {
							native = map[string]any{"type": "function_call", "name": "private.extra", "id": "extra_private_item", "call_id": "extra_private_call", "status": "completed", "arguments": string(excelJSON(t, payload))}
							if kind == "custom" {
								native["type"], native["input"] = "custom_tool_call", payload
								delete(native, "arguments")
							}
						}
						s := newEarlyParityStreamWithOptions(t, nil, opts)
						field, prefix := excelCallField(native)
						text := native[field].(string)
						s.gate(true, earlyParityStart(native, 0), earlyParityDelta(native, 0, text[:len(text)/2]))
						require.Empty(t, s.starts())
						s.gate(false, earlyParityDelta(native, 0, text[len(text)/2:]),
							map[string]any{"type": prefix + ".done", "output_index": 0, "item_id": native["id"], field: text},
							map[string]any{"type": "response.output_item.done", "output_index": 0, "item": native},
							map[string]any{"type": "response.future_progress", "output_index": 0, "item_id": native["id"], "value": "EXTRA_PRIVATE_EXTENSION"})
						for _, event := range s.events {
							raw := string(excelJSON(t, event))
							for _, private := range []string{"private.extra", "EXTRA_PRIVATE", native["call_id"].(string), native["id"].(string)} {
								require.NotContains(t, raw, private)
							}
						}
						if ending == "eof" {
							require.NoError(t, s.w.Close())
							require.Error(t, s.drain())
						} else {
							response := excelCompletedResponse([]any{native})
							typ := "response.completed"
							if ending == "failed" {
								typ, response["status"] = "response.failed", "failed"
								response["error"] = map[string]any{"code": "upstream_failed", "message": "Workbook is temporarily locked"}
							}
							if ending == "missing_usage" {
								delete(response, "usage")
							}
							err := s.finish(map[string]any{"type": typ, "response": response})
							if ending == "missing_usage" {
								require.ErrorContains(t, err, "missing valid usage")
							} else {
								require.NoError(t, err)
							}
						}
						if ending == "completed" {
							require.Len(t, s.starts(), 1)
							require.Equal(t, native["call_id"], s.starts()[0]["call_id"])
							s.body.confirmDelivery(true)
							_, cached := excelToolReplay.get(s.scope, native["call_id"].(string))
							require.True(t, cached)
						} else {
							for _, event := range s.events {
								raw := string(excelJSON(t, event))
								require.NotContains(t, raw, "private.extra")
								require.NotContains(t, raw, "EXTRA_PRIVATE")
							}
							require.Empty(t, s.starts())
							_, cached := excelToolReplay.get(s.scope, native["call_id"].(string))
							require.False(t, cached)
						}
					})
				}
			}
		}
	}
}

func TestExcelStreamOrdinaryExtensionsAndOwnership(t *testing.T) {
	text := map[string]any{"type": "message", "id": "msg_extension", "status": "completed", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "ok"}}}
	for _, scenario := range []string{"global", "related", "wrong_id", "unknown_owner", "invalid_delta", "unsupported_tool"} {
		t.Run(scenario, func(t *testing.T) {
			extension := map[string]any{"type": "response.future_progress", "value": "future value"}
			if scenario != "global" {
				extension["output_index"], extension["item_id"] = 0, text["id"]
			}
			switch scenario {
			case "wrong_id":
				extension["item_id"] = "other"
			case "unknown_owner":
				extension["output_index"] = 1
			case "invalid_delta":
				extension["delta"] = map[string]any{"private": "INVALID_EXTENSION_PAYLOAD"}
			case "unsupported_tool":
				extension["type"] = "response.future_tool.delta"
			}
			wire := excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": text}) + excelFrame(t, extension) + excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{text})})
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), nil, t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON})
			defer body.Close()
			raw, err := io.ReadAll(body)
			if scenario == "global" || scenario == "related" {
				require.NoError(t, err)
				require.Contains(t, string(raw), "event: response.future_progress")
				require.Contains(t, string(raw), "event: response.completed")
			} else {
				require.Error(t, err)
				require.NotContains(t, string(raw), "event: response.completed")
				require.NotContains(t, string(raw), "INVALID_EXTENSION_PAYLOAD")
			}
		})
	}
}

func TestExcelStreamPublishedExtensionPreventsTransparentRetry(t *testing.T) {
	attempts := 0
	opts := excelToolOptions{Protocol: ExcelToolProtocolJSON, runtime: &excelStreamRuntime{settings: excelRuntimeRetryDefaults(), retry: func(context.Context, http.Header) (io.ReadCloser, error) {
		attempts++
		return io.NopCloser(strings.NewReader(excelFrame(t, earlyParityCompleted()))), nil
	}}}
	wire := excelFrame(t, map[string]any{"type": "response.future_progress", "value": "visible"}) + excelFrame(t, map[string]any{"type": "response.failed", "response": map[string]any{"status": "failed", "output": []any{}, "retryable": true, "error": map[string]any{"code": "rate_limit_exceeded", "message": "retry later"}}})
	body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), nil, t.Name(), time.Hour, false, opts)
	defer body.Close()
	raw, err := io.ReadAll(body)
	require.NoError(t, err)
	require.Zero(t, attempts)
	require.Contains(t, string(raw), "response.future_progress")
	require.Equal(t, 1, strings.Count(string(raw), "event: response.failed\n"))
}

func TestExcelStreamTerminalUsageMustBeMeasured(t *testing.T) {
	for _, scenario := range []string{"missing", "null", "invalid", "zero"} {
		t.Run(scenario, func(t *testing.T) {
			response := excelCompletedResponse([]any{})
			switch scenario {
			case "missing":
				delete(response, "usage")
			case "null":
				response["usage"] = nil
			case "invalid":
				response["usage"] = map[string]any{"input_tokens": -1, "output_tokens": 0}
			case "zero":
				response["usage"] = map[string]any{"input_tokens": 0, "output_tokens": 0}
			}
			wire := excelFrame(t, map[string]any{"type": "response.created", "response": excelCompletedResponse([]any{})}) + excelFrame(t, map[string]any{"type": "response.completed", "response": response})
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), nil, t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON})
			defer body.Close()
			raw, err := io.ReadAll(body)
			if scenario == "zero" {
				require.NoError(t, err)
				require.Contains(t, string(raw), "event: response.completed")
			} else {
				require.ErrorContains(t, err, "missing valid usage")
				require.NotContains(t, string(raw), "event: response.completed")
				_, _, usage, _ := body.state.snapshot()
				require.Empty(t, usage)
			}
		})
	}
}

func TestExcelStreamJSONReferencesBlankCompletion(t *testing.T) {
	inner := `{"name":"lookup","arguments":{"q":"ready"}}`
	base := `{"summary":"Call client tool","code":"` + earlyParityEncoded(t, inner) + `","extended_summary":"complete metadata","destructive":false,"references":`
	for _, scenario := range []string{"array", "string", "nested", "closed_references", "code_open", "inner_open", "metadata_open", "missing_destructive", "sibling_open", "extra_sibling"} {
		t.Run(scenario, func(t *testing.T) {
			prefix := base + `[`
			success := true
			switch scenario {
			case "string":
				prefix += `"unfinished reference`
			case "nested":
				prefix += `{"nested":[`
			case "closed_references":
				prefix = base + `[]`
			case "code_open":
				prefix, success = `{"summary":"Call client tool","code":"`+earlyParityEncoded(t, inner), false
			case "inner_open":
				prefix, success = `{"summary":"Call client tool","code":"`+earlyParityEncoded(t, `{"name":"lookup","arguments":{"q":"rea`), false
			case "metadata_open":
				prefix, success = `{"summary":"Call client tool","code":"`+earlyParityEncoded(t, inner)+`","extended_summary":"unfinished`, false
			case "missing_destructive":
				prefix, success = strings.Replace(base, `"destructive":false,`, "", 1)+`[`, false
			case "sibling_open", "extra_sibling":
				success = false
			}
			native := earlyParityNative(prefix)
			wire := excelFrame(t, earlyParityStart(native, 0)) + excelFrame(t, earlyParityDelta(native, 0, prefix))
			if scenario == "sibling_open" || scenario == "extra_sibling" {
				sibling := excelTestDirectCall("lookup", "call_sibling", "")
				if scenario == "extra_sibling" {
					sibling["name"], sibling["arguments"] = "private.extra", `{}`
				}
				wire += excelFrame(t, earlyParityStart(sibling, 1))
				if scenario == "sibling_open" {
					wire += excelFrame(t, earlyParityDelta(sibling, 1, `{"q":"unfinished`))
				}
			}
			wire += strings.Repeat(excelFrame(t, earlyParityDelta(native, 0, " ")), 10)
			counts := 0
			opts := excelStreamExtraOptions(t, ExcelToolProtocolJSON, "off")
			opts.parallel = true
			opts.schemas = map[string]any{"lookup": map[string]any{"type": "object", "properties": map[string]any{"q": map[string]any{"type": "string"}}, "required": []any{"q"}}}
			opts.runtime = &excelStreamRuntime{settings: defaultOpenAIExcelSettings(), count: func(output []any) (map[string]any, error) {
				counts++
				return excelMeasuredUsage(), nil
			}}
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), excelTestCatalog(map[string]string{"lookup": "function"}), t.Name(), time.Hour, false, opts)
			defer body.Close()
			raw, err := io.ReadAll(body)
			if success {
				require.NoError(t, err)
				require.Equal(t, 1, counts)
				require.True(t, body.state.localUsage)
				require.Equal(t, 1, strings.Count(string(raw), "event: response.completed\n"))
				require.NotContains(t, string(raw), "unfinished reference")
				body.confirmDelivery(true)
				_, cached := excelToolReplay.get(t.Name(), native["call_id"].(string))
				require.True(t, cached)
			} else {
				require.Error(t, err)
				require.Zero(t, counts)
				require.NotContains(t, string(raw), "event: response.completed")
				_, cached := excelToolReplay.get(t.Name(), native["call_id"].(string))
				require.False(t, cached)
			}
		})
	}
}

func TestExcelStreamBlankWithoutItemIDDoesNotAccumulate(t *testing.T) {
	for _, id := range []any{nil, "", "   "} {
		event := map[string]any{"type": "response.output_text.delta", "delta": " "}
		if id != nil {
			event["item_id"] = id
		}
		wire := strings.Repeat(excelFrame(t, event), 11) + excelFrame(t, earlyParityCompleted())
		body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), nil, t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON})
		raw, err := io.ReadAll(body)
		require.NoError(t, body.Close())
		require.NoError(t, err)
		require.Contains(t, string(raw), "event: response.completed")
	}
}

func TestExcelStreamJSONRawExtraMetadataTerminalOnly(t *testing.T) {
	for _, payload := range []map[string]any{{"x": "ADMISSION_PAYLOAD"}, {"nested": map[string]any{"x": "ADMISSION_PAYLOAD"}}} {
		opts := excelStreamExtraOptions(t, ExcelToolProtocolJSONRaw, "off")
		encoded, err := excelEncodeToolOuter(ExcelToolProtocolJSONRaw, excelHistoryNonce(t.Name()), "private.extra", "function", payload)
		require.NoError(t, err)
		native := earlyParityNative(encoded)
		body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(excelFrame(t, earlyParityCompleted(native)))), nil, t.Name()+encoded, time.Hour, false, opts)
		raw, err := io.ReadAll(body)
		require.NoError(t, body.Close())
		require.NoError(t, err)
		terminal, response, _, stateErr := body.state.snapshot()
		require.NoError(t, stateErr, "%v", response)
		require.Equal(t, "response.completed", terminal)
		require.Contains(t, string(raw), "ADMISSION_PAYLOAD")
	}
}

func TestExcelStreamJSONRawReferencesUseFrozenBinding(t *testing.T) {
	codeField := "a"
	opts := excelToolOptions{Protocol: ExcelToolProtocolJSONRaw, jsonRawBindings: map[string]excelJSONRawFieldBinding{"lookup": {ToolName: "lookup", ToolType: "function", CodeField: &codeField, ReferenceFields: []string{"b", "c"}}}, schemas: map[string]any{"lookup": map[string]any{"type": "object", "properties": map[string]any{"a": map[string]any{"type": "string"}, "b": map[string]any{"type": "string"}, "c": map[string]any{"type": "string"}}, "required": []any{"a", "b", "c"}}}}
	s := newEarlyParityStreamWithOptions(t, excelTestCatalog(map[string]string{"lookup": "function"}), opts)
	prefix := `{"summary":"` + excelJSONRawMarkerPrefix + `function/lookup/a/b/c","extended_summary":"{}","code":"A","destructive":false,"references":["LI`
	native := earlyParityNative(prefix + `NE","Ω😀"]}`)
	s.gate(true, earlyParityStart(native, 0), earlyParityDelta(native, 0, prefix))
	require.Len(t, s.starts(), 1)
	require.Equal(t, `{"a":"A","b":"LI`, s.preview(0))
	// A later administrative/caller mutation cannot replace this request's slots.
	opts.jsonRawBindings["lookup"].ReferenceFields[0] = "changed"
	s.gate(true, earlyParityDelta(native, 0, `NE","Ω`))
	require.Equal(t, `{"a":"A","b":"LINE","c":"Ω`, s.preview(0))
	s.gate(true, earlyParityDelta(native, 0, `😀"]}`), map[string]any{"type": "response.function_call_arguments.done", "output_index": 0, "item_id": native["id"], "arguments": native["arguments"]}, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": native})
	require.NoError(t, s.finish(earlyParityCompleted(native)))
	s.assertCompleted(`{"a":"A","b":"LINE","c":"Ω😀"}`)
}

func TestExcelStreamExtensionWireContract(t *testing.T) {
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolJSON, ExcelToolProtocolRAW, ExcelToolProtocolJSONRaw} {
		for _, scenario := range []string{"mismatched_ordinary", "invalid_json", "nonobject", "invalid_terminal", "first_terminal", "extension_eof"} {
			t.Run(string(protocol)+"/"+scenario, func(t *testing.T) {
				terminal := excelFrame(t, earlyParityCompleted())
				wire := terminal
				switch scenario {
				case "mismatched_ordinary":
					wire = "event: response.future_event\ndata: {\"type\":\"response.other_event\",\"value\":\"kept\"}\n\n" + terminal
				case "invalid_json":
					wire = "event: response.future_event\ndata: {broken\n\n" + terminal
				case "nonobject":
					wire = "event: response.future_event\ndata: []\n\n" + terminal
				case "invalid_terminal":
					wire = "event: response.completed\ndata: {broken\n\n" + terminal
				case "first_terminal":
					wire = terminal + terminal + excelFrame(t, map[string]any{"type": "response.output_text.delta", "item_id": "after", "delta": "AFTER_TERMINAL"})
				case "extension_eof":
					wire = excelFrame(t, map[string]any{"type": "response.future_event", "value": "kept"})
				}
				body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), nil, t.Name(), time.Hour, false, excelToolOptions{Protocol: protocol})
				defer body.Close()
				raw, err := io.ReadAll(body)
				success := scenario == "mismatched_ordinary" || scenario == "first_terminal" || protocol == ExcelToolProtocolRAW && (scenario == "invalid_json" || scenario == "nonobject")
				if success {
					require.NoError(t, err)
					require.Equal(t, 1, strings.Count(string(raw), "event: response.completed\n"))
				} else {
					require.Error(t, err)
					require.NotContains(t, string(raw), "event: response.completed")
				}
				if scenario == "mismatched_ordinary" {
					require.Contains(t, string(raw), "event: response.future_event\n")
					require.Contains(t, string(raw), `"type":"response.other_event"`)
				}
				require.NotContains(t, string(raw), "AFTER_TERMINAL")
				require.NotContains(t, string(raw), "{broken")
			})
		}
	}
}

func TestExcelStreamErrorRedactionKeepsSuccessfulArguments(t *testing.T) {
	secret := "stream-known-credential-TEST"
	for _, ending := range []string{"error_eof", "failed", "incomplete", "completed"} {
		t.Run(ending, func(t *testing.T) {
			ctx := withExcelErrorRedactor(context.Background(), newExcelErrorRedactor(secret))
			wire := ""
			if ending == "completed" {
				call := excelTestDirectCall("lookup", "call_success", string(excelJSON(t, map[string]any{"q": secret, "token": "business parameter"})))
				wire = excelFrame(t, earlyParityCompleted(call))
			} else if ending == "error_eof" {
				wire = excelFrame(t, map[string]any{"type": "error", "error": map[string]any{"code": "upstream_busy", "message": "Workbook is temporarily locked " + secret, "metadata": map[string]any{"authorization": "Bearer TEST_CREDENTIAL"}}})
			} else {
				wire = excelFrame(t, map[string]any{"type": "response." + ending, "response": map[string]any{"status": ending, "output": []any{}, "error": map[string]any{"code": "upstream_busy", "message": "Workbook is temporarily locked " + secret}}})
			}
			body := newExcelStreamBodyWithOptions(ctx, io.NopCloser(strings.NewReader(wire)), excelTestCatalog(map[string]string{"lookup": "function"}), t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON})
			defer body.Close()
			raw, err := io.ReadAll(body)
			require.NoError(t, err)
			if ending == "completed" {
				require.Contains(t, string(raw), secret)
				require.Contains(t, string(raw), "business parameter")
			} else {
				require.NotContains(t, string(raw), secret)
				require.NotContains(t, string(raw), "TEST_CREDENTIAL")
				require.Contains(t, string(raw), "Workbook is temporarily locked")
				_, response, _, _ := body.state.snapshot()
				require.NotContains(t, string(excelJSON(t, response)), secret)
			}
		})
	}
}

func TestExcelStreamRawBlankCannotUseJSONRecovery(t *testing.T) {
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolRAW, ExcelToolProtocolJSONRaw} {
		t.Run(string(protocol), func(t *testing.T) {
			opts := excelToolOptions{Protocol: protocol, JSONRawFields: DefaultOpenAIExcelJSONRawFieldsConfig()}
			arguments, err := excelEncodeToolOuter(protocol, excelHistoryNonce("call_lookup"), "lookup", "function", map[string]any{"q": "ready"}, opts.JSONRawFields)
			require.NoError(t, err)
			native := earlyParityNative(arguments)
			wire := excelFrame(t, earlyParityStart(native, 0)) + excelFrame(t, earlyParityDelta(native, 0, arguments)) + strings.Repeat(excelFrame(t, earlyParityDelta(native, 0, " ")), 10)
			counts := 0
			opts.runtime = &excelStreamRuntime{settings: defaultOpenAIExcelSettings(), count: func([]any) (map[string]any, error) { counts++; return excelMeasuredUsage(), nil }}
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), excelTestCatalog(map[string]string{"lookup": "function"}), t.Name(), time.Hour, false, opts)
			defer body.Close()
			raw, readErr := io.ReadAll(body)
			require.ErrorContains(t, readErr, "upstream_blank_delta_limit")
			require.Zero(t, counts)
			require.NotContains(t, string(raw), "event: response.completed")
		})
	}
}

func TestExcelStreamExtensionsRejectToolPayloadBeforeTerminal(t *testing.T) {
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolJSON, ExcelToolProtocolRAW, ExcelToolProtocolJSONRaw} {
		for _, shape := range []string{"top_level", "nested", "nested_array", "typed_item", "tool_aliases", "nested_tool_aliases", "camel_tool_aliases"} {
			t.Run(string(protocol)+"/"+shape, func(t *testing.T) {
				tool := map[string]any{"type": "function_call", "name": "private.compute", "call_id": "PRIVATE_EXTENSION_CALL", "arguments": `{"secret":"PRIVATE_EXTENSION_PAYLOAD"}`}
				event := map[string]any{"type": "response.future_event"}
				switch shape {
				case "top_level":
					for key, value := range tool {
						if key != "type" {
							event[key] = value
						}
					}
				case "nested":
					event["payload"] = tool
				case "nested_array":
					event["payload"] = []any{map[string]any{"name": "ordinary label"}, map[string]any{"result": tool}}
				case "typed_item":
					event["payload"] = map[string]any{"type": "custom_tool_call", "name": "private.compute", "id": "PRIVATE_EXTENSION_ITEM"}
				case "tool_aliases":
					event["tool_name"], event["tool_call_id"], event["tool_arguments"] = "private.compute", "PRIVATE_EXTENSION_CALL", "PRIVATE_EXTENSION_PAYLOAD"
				case "nested_tool_aliases":
					event["payload"] = map[string]any{"tool-name": "private.compute", "tool-call-id": "PRIVATE_EXTENSION_CALL", "tool-arguments": "PRIVATE_EXTENSION_PAYLOAD"}
				case "camel_tool_aliases":
					event["toolName"], event["toolCallId"], event["toolArguments"] = "private.compute", "PRIVATE_EXTENSION_CALL", "PRIVATE_EXTENSION_PAYLOAD"
				}
				s := newEarlyParityStreamWithOptions(t, nil, excelToolOptions{Protocol: protocol})
				require.Error(t, s.finish(event, earlyParityCompleted()))
				for _, public := range s.events {
					raw := string(excelJSON(t, public))
					require.NotContains(t, raw, "private.compute")
					require.NotContains(t, raw, "PRIVATE_EXTENSION")
					require.NotEqual(t, "response.future_event", public["type"])
					require.NotEqual(t, "response.completed", public["type"])
				}
			})
		}
		t.Run(string(protocol)+"/ordinary_name_and_text", func(t *testing.T) {
			event := map[string]any{"type": "response.future_event", "name": "ordinary label", "text": "ordinary text", "tooltip": "Help", "metadata": map[string]any{"name": "ordinary nested label"}}
			wire := excelFrame(t, event) + excelFrame(t, earlyParityCompleted())
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), nil, t.Name(), time.Hour, false, excelToolOptions{Protocol: protocol})
			defer body.Close()
			raw, err := io.ReadAll(body)
			require.NoError(t, err)
			require.Contains(t, string(raw), "event: response.future_event")
			require.Contains(t, string(raw), "ordinary nested label")
		})
	}
}

func TestExcelStreamPassiveEventsRejectToolOwners(t *testing.T) {
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolJSON, ExcelToolProtocolRAW, ExcelToolProtocolJSONRaw} {
		for _, typ := range []string{"response.output_text.delta", "response.content_part.added", "response.reasoning_text.delta", "response.refusal.delta"} {
			for _, shape := range []string{"index_only", "id_only", "tool_item"} {
				t.Run(string(protocol)+"/"+typ+"/"+shape, func(t *testing.T) {
					opts := excelStreamExtraOptions(t, protocol, "off")
					native := map[string]any{"type": "function_call", "name": "private.extra", "id": "PRIVATE_PASSIVE_ITEM", "call_id": "PRIVATE_PASSIVE_CALL", "status": "completed", "arguments": `{}`}
					s := newEarlyParityStreamWithOptions(t, nil, opts)
					s.gate(false, earlyParityStart(native, 0))
					event := map[string]any{"type": typ, "delta": "PRIVATE_PASSIVE_PAYLOAD"}
					if typ == "response.content_part.added" {
						delete(event, "delta")
						event["part"] = map[string]any{"type": "output_text", "text": "PRIVATE_PASSIVE_PAYLOAD"}
					}
					switch shape {
					case "index_only":
						event["output_index"] = 0
					case "id_only":
						event["item_id"] = native["id"]
					case "tool_item":
						event["item"] = native
					}
					require.Error(t, s.finish(event, earlyParityCompleted()))
					for _, public := range s.events {
						raw := string(excelJSON(t, public))
						require.NotContains(t, raw, "PRIVATE_PASSIVE")
						require.NotContains(t, raw, "private.extra")
						require.NotEqual(t, "response.completed", public["type"])
					}
					s.body.confirmDelivery(true)
					_, cached := excelToolReplay.get(s.scope, native["call_id"].(string))
					require.False(t, cached)
				})
			}
		}
	}
}

func TestExcelStreamOutputOwnerTypeCannotChange(t *testing.T) {
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolJSON, ExcelToolProtocolRAW, ExcelToolProtocolJSONRaw} {
		t.Run(string(protocol), func(t *testing.T) {
			opts := excelStreamExtraOptions(t, protocol, "off")
			native := map[string]any{"type": "function_call", "name": "private.extra", "id": "PRIVATE_REBOUND_ITEM", "call_id": "PRIVATE_REBOUND_CALL", "status": "completed", "arguments": `{}`}
			s := newEarlyParityStreamWithOptions(t, nil, opts)
			s.gate(false, earlyParityStart(native, 0))
			rebound := map[string]any{"type": "message", "id": native["id"], "role": "assistant", "status": "in_progress", "content": []any{map[string]any{"type": "output_text", "text": "PRIVATE_REBOUND_PAYLOAD"}}}
			require.Error(t, s.finish(map[string]any{"type": "response.output_item.added", "output_index": 0, "item": rebound}, earlyParityCompleted()))
			for _, public := range s.events {
				raw := string(excelJSON(t, public))
				require.NotContains(t, raw, "PRIVATE_REBOUND")
				require.NotEqual(t, "response.completed", public["type"])
			}
			s.body.confirmDelivery(true)
			_, cached := excelToolReplay.get(s.scope, native["call_id"].(string))
			require.False(t, cached)
		})
	}
}

func TestExcelExtensionKnownToolAliases(t *testing.T) {
	for _, key := range []string{"tool_name", "toolName", "tool-name", "tool_call_id", "toolCallId", "tool-call-id", "tool_arguments", "toolArguments", "tool-arguments", "tool_input", "tool_output", "tool_calls"} {
		t.Run(key, func(t *testing.T) {
			payload := map[string]any{key: "PRIVATE_EXTENSION_PAYLOAD"}
			require.True(t, excelExtensionHasToolData(payload))
			require.True(t, excelExtensionHasToolData(map[string]any{"metadata": []any{payload}}))
		})
	}
	require.False(t, excelExtensionHasToolData(map[string]any{"name": "label", "text": "ordinary text", "tooltip": "Help"}))
}

func TestExcelSelectedObserverKeepsExtraCustomPrivate(t *testing.T) {
	opts := excelStreamExtraOptions(t, ExcelToolProtocolJSON, "off")
	observer := newExcelSelectedToolObserver(nil, opts, nil, nil)
	item := map[string]any{"type": "custom_tool_call", "name": "private.extra", "id": "custom_extra", "call_id": "call_custom_extra", "status": "completed", "input": "PRIVATE_CUSTOM_INPUT"}
	for _, event := range []map[string]any{earlyParityStart(item, 0), earlyParityDelta(item, 0, item["input"].(string)), {"type": "response.custom_tool_call_input.done", "output_index": 0, "item_id": item["id"], "input": item["input"]}, {"type": "response.output_item.done", "output_index": 0, "item": item}, earlyParityCompleted(item)} {
		public, err := observer.observe(event)
		require.NoError(t, err)
		require.Empty(t, public)
	}
}
