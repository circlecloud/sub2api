//go:build unit

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

func excelJSONRawFallbackTestConfig(mode string) OpenAIExcelJSONRawFieldsConfig {
	config := DefaultOpenAIExcelJSONRawFieldsConfig()
	switch mode {
	case "priority":
		config.Code, config.References, config.ExtendedSummary = []string{"code"}, []string{"path"}, []string{"description"}
	case "configured_metadata":
		config.Code, config.References, config.ExtendedSummary = []string{"absent"}, []string{"missing"}, []string{"a_first", "z_last"}
	case "empty":
		config.Code, config.References, config.ExtendedSummary = []string{}, []string{}, []string{}
	case "typed":
		config.Code, config.References, config.ExtendedSummary = []string{"code"}, []string{"ref"}, []string{"description"}
	case "method_leaf", "method_full":
		config.Code, config.References, config.ExtendedSummary = []string{"query"}, []string{"path"}, []string{}
		fallback := OpenAIExcelJSONRawFieldGroups{Code: []string{}, References: []string{}, ExtendedSummary: []string{"query", "head"}}
		config.Methods["WRITE"] = fallback
		if mode == "method_full" {
			config.Methods["WRITE"] = OpenAIExcelJSONRawFieldGroups{Code: []string{"query"}, References: []string{"path"}, ExtendedSummary: []string{}}
			config.Methods["WORKSPACE.WRITE"] = fallback
		}
	}
	return config
}

// ASCII outer JSON permits genuine byte-wide SSE deltas without creating an
// invalid UTF-8 delta string; decoded client strings still contain original Unicode.
func excelJSONRawFallbackASCIIWire(wire string) string {
	var escaped strings.Builder
	for _, char := range wire {
		if char < 128 {
			escaped.WriteRune(char)
			continue
		}
		for _, unit := range utf16.Encode([]rune{char}) {
			_, _ = fmt.Fprintf(&escaped, `\u%04x`, unit)
		}
	}
	return escaped.String()
}

func TestExcelJSONRawStringFallbackRouting(t *testing.T) {
	for _, test := range []struct {
		name, mode, payload, code, metadata string
		fields                              []string
		references                          []any
	}{
		{"default_description", "", `{"description":"说明"}`, "说明", `{}`, []string{"description"}, []any{}},
		{"unknown_only", "", `{"ordinary":"末😀\\q\n"}`, "末😀\\q\n", `{}`, []string{"ordinary"}, []any{}},
		{"code_priority", "priority", `{"ordinary":"O","path":"P","code":"C","description":"D"}`, "C", `{"description":"D","ordinary":"O"}`, []string{"code", "path"}, []any{"P"}},
		{"reference_priority", "priority", `{"ordinary":"O","path":"P","description":"D"}`, "P", `{"description":"D","ordinary":"O"}`, []string{"path"}, []any{}},
		{"configured_metadata", "configured_metadata", `{"z_last":"Z","a_first":"A","flag":false}`, "Z", `{"a_first":"A","flag":false}`, []string{"z_last"}, []any{}},
		{"empty_groups", "empty", `{"code":"C","path":"P","amount":0}`, "C", `{"amount":0,"path":"P"}`, []string{"code"}, []any{}},
		{"empty_key_and_value", "", `{"":"","ordinary":"O","nested":{"code":"inside"}}`, "", `{"nested":{"code":"inside"},"ordinary":"O"}`, []string{""}, []any{}},
		{"empty_metadata_value", "", `{"description":"","ordinary":"O"}`, "", `{"ordinary":"O"}`, []string{"description"}, []any{}},
		{"slash_then_ordinary", "", `{"slash/name":"S","ordinary":"O","last":"T"}`, "O", `{"last":"T","slash/name":"S"}`, []string{"ordinary"}, []any{}},
		{"slash_only", "", `{"slash/name":"S","other/slash":"T","flag":false}`, "", `{"flag":false,"other/slash":"T","slash/name":"S"}`, []string{}, []any{}},
		{"non_strings", "", `{"count":0,"flag":false,"nothing":null,"items":["inside"],"nested":{"code":"inside"}}`, "", `{"count":0,"flag":false,"items":["inside"],"nested":{"code":"inside"},"nothing":null}`, []string{}, []any{}},
		{"non_string_candidates", "typed", `{"code":0,"ref":null,"description":"","tail":"T"}`, "", `{"code":0,"ref":null,"tail":"T"}`, []string{"description"}, []any{}},
		{"method_leaf_replacement", "method_leaf", `{"head":"H","query":"Q","path":"P"}`, "H", `{"path":"P","query":"Q"}`, []string{"head"}, []any{}},
		{"method_full_replacement", "method_full", `{"head":"H","query":"Q","path":"P"}`, "H", `{"path":"P","query":"Q"}`, []string{"head"}, []any{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := excelJSONRawFallbackTestConfig(test.mode)
			before, _ := json.Marshal(config)
			wire, err := excelEncodeToolOuter(ExcelToolProtocolJSONRaw, "", "workspace.Write", "function", test.payload, config)
			if err != nil {
				t.Fatal(err)
			}
			var outer map[string]any
			if err := decodeExcelToolJSON([]byte(wire), &outer); err != nil {
				t.Fatal(err)
			}
			summary := excelJSONRawMarkerPrefix + "function/workspace.Write"
			for _, field := range test.fields {
				summary += "/" + field
			}
			if outer["summary"] != summary || outer["code"] != test.code || outer["extended_summary"] != test.metadata || !reflect.DeepEqual(outer["references"], test.references) {
				t.Fatalf("fallback routing mismatch: %s", wire)
			}
			wire = excelJSONRawFallbackASCIIWire(wire)
			native := map[string]any{"type": "function_call", "name": "run_officejs", "id": "fc_fallback", "call_id": "call_fallback", "status": "completed", "arguments": wire}
			catalog := excelToolCatalog{"workspace.Write": {kind: "function", name: "Write", namespace: "workspace"}}
			opts := excelToolOptions{Protocol: ExcelToolProtocolJSONRaw, JSONRawFields: config.Clone(), parallel: true}
			calls, _, err := decodeExcelToolBatch(native, catalog, opts)
			if err != nil || len(calls) != 1 {
				t.Fatalf("non-streaming fallback roundtrip failed: %v", err)
			}
			var expected, actual any
			if decodeExcelToolJSON([]byte(test.payload), &expected) != nil || decodeExcelToolJSON([]byte(calls[0]["arguments"].(string)), &actual) != nil || !reflect.DeepEqual(expected, actual) {
				t.Fatal("non-streaming fallback changed actual argument values")
			}
			var widths []int
			switch test.name {
			case "unknown_only", "code_priority", "non_string_candidates", "slash_only", "method_full_replacement":
				widths = []int{1, 7}
			}
			for _, width := range widths {
				source := excelFrame(t, earlyParityStart(native, 0))
				for offset := 0; offset < len(wire); offset += width {
					source += excelFrame(t, earlyParityDelta(native, 0, wire[offset:min(offset+width, len(wire))]))
				}
				source += excelCodecDoneFrames(t, native, 0) + excelFrame(t, earlyParityCompleted(native))
				body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(source)), catalog, t.Name(), time.Hour, false, opts)
				public, _ := io.ReadAll(body)
				<-body.done
				terminal, response, _, streamErr := body.state.snapshot()
				_ = body.Close()
				if streamErr != nil || terminal != "response.completed" {
					t.Fatalf("streaming fallback failed width=%d: %v", width, streamErr)
				}
				completed := response["output"].([]any)[0].(map[string]any)
				var emitted strings.Builder
				for _, line := range strings.Split(string(public), "\n") {
					if data, ok := strings.CutPrefix(line, "data: "); ok {
						var event map[string]any
						if err := decodeExcelToolJSON([]byte(data), &event); err != nil {
							t.Fatal(err)
						}
						if event["type"] == "response.function_call_arguments.delta" {
							emitted.WriteString(event["delta"].(string))
						}
					}
				}
				if completed["arguments"] != calls[0]["arguments"] || emitted.String() != completed["arguments"] {
					t.Fatalf("incremental/final/non-streaming fallback differed width=%d", width)
				}
			}
			after, _ := json.Marshal(config)
			if string(before) != string(after) {
				t.Fatal("fallback routing mutated request field configuration")
			}
		})
	}
}

func TestExcelJSONRawStringFallbackActualOrderAndHistory(t *testing.T) {
	config := excelJSONRawFallbackTestConfig("configured_metadata")
	prepared := &excelPreparedTools{Protocol: ExcelToolProtocolJSONRaw, options: excelToolOptions{JSONRawFields: config.Clone()}}
	var stable string
	for index, payload := range []string{
		`{"z_last":"Z","a_first":"A","nested":{"z":2,"a":1}}`,
		`{"nested":{"a":1,"z":2},"a_first":"A","z_last":"Z"}`,
	} {
		wire, err := excelEncodeToolOuter(ExcelToolProtocolJSONRaw, "", "workspace.Write", "function", payload, config)
		if err != nil {
			t.Fatal(err)
		}
		var outer map[string]any
		if err := decodeExcelToolJSON([]byte(wire), &outer); err != nil {
			t.Fatal(err)
		}
		first := []string{"z_last", "a_first"}[index]
		if outer["summary"] != excelJSONRawMarkerPrefix+"function/workspace.Write/"+first {
			t.Fatal("live fallback used configuration/schema order instead of actual parameter order")
		}
		item := map[string]any{"type": "function_call", "name": "Write", "namespace": "workspace", "call_id": "call_fallback_history", "arguments": payload}
		native, _, _, err := excelRebuildHistoryCallPrepared(item, t.Name(), prepared)
		if err != nil {
			t.Fatal(err)
		}
		if stable != "" && native["arguments"] != stable {
			t.Fatal("history fallback depended on the original key order")
		}
		stable = native["arguments"].(string)
		if err := decodeExcelToolJSON([]byte(stable), &outer); err != nil {
			t.Fatal(err)
		}
		if outer["summary"] != excelJSONRawMarkerPrefix+"function/workspace.Write" || outer["code"] != "" || len(outer["references"].([]any)) != 0 || outer["extended_summary"] != `{"a_first":"A","nested":{"a":1,"z":2},"z_last":"Z"}` {
			t.Fatal("history without a schema binding did not preserve all arguments in metadata")
		}
	}
}

func TestExcelJSONRawStringFallbackCustomOpaque(t *testing.T) {
	for _, payload := range []string{"", "{\"content\":\"opaque\"}\\n😀"} {
		var stable string
		for _, mode := range []string{"", "empty", "method_full"} {
			wire, err := excelEncodeToolOuter(ExcelToolProtocolJSONRaw, "", "workspace.Write", "custom", payload, excelJSONRawFallbackTestConfig(mode))
			if err != nil {
				t.Fatal(err)
			}
			if stable != "" && wire != stable {
				t.Fatal("field fallback configuration changed custom wire framing")
			}
			stable = wire
			var outer map[string]any
			if err := decodeExcelToolJSON([]byte(wire), &outer); err != nil {
				t.Fatal(err)
			}
			if outer["summary"] != excelJSONRawMarkerPrefix+"custom/workspace.Write" || outer["code"] != payload || outer["extended_summary"] != `{}` || len(outer["references"].([]any)) != 0 {
				t.Fatal("custom input was interpreted by the function fallback")
			}
			value, err := excelDecodeToolOuterValues(outer, excelToolOptions{Protocol: ExcelToolProtocolJSONRaw})
			if err != nil || value.(*excelRawToolEnvelope).envelope["input"] != payload {
				t.Fatalf("opaque custom fallback roundtrip failed: %v", err)
			}
		}
	}
}

func TestExcelJSONRawStringFallbackPromptHints(t *testing.T) {
	config := excelJSONRawFallbackTestConfig("method_full")
	prepared := &excelPreparedTools{Protocol: ExcelToolProtocolJSONRaw, tools: []any{map[string]any{"type": "function", "name": "workspace.Write", "parameters": map[string]any{"type": "object"}}}, catalog: excelToolCatalog{"workspace.Write": {kind: "function", name: "Write", namespace: "workspace"}}, options: excelToolOptions{JSONRawFields: config}}
	instructions, err := excelSelectedToolInstructions(prepared, nil, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	reminder, err := excelToolProtocolReminderPrepared(prepared, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{instructions, reminder} {
		for _, expected := range []string{
			excelJSONRawFixedBindingInstructions,
			`Tool "workspace.Write": fixed JSON RAW binding {"tool_name":"workspace.Write","tool_type":"function","code_field":null,"reference_fields":[],"metadata_fields":[],"metadata_only":true}`,
			"Use these exact slots for this request's calls and history",
			"Never add absent optional arguments or defaults",
		} {
			if !strings.Contains(text, expected) {
				t.Fatalf("generic/per-tool fallback hint missing %q", expected)
			}
		}
		for _, obsolete := range []string{"original argument iteration order", "sorted by exact field name", "choose the first actual code-group field"} {
			if strings.Contains(text, obsolete) {
				t.Fatalf("prompt contains obsolete value-based routing: %q", obsolete)
			}
		}
	}
}
