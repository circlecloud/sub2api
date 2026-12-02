//go:build unit

package service

import (
	"context"
	"encoding/json"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestExcelToolCodecCoreProtocols(t *testing.T) {
	const nonce = "0123456789abcdef0123456789abcdef"
	const customInput = "原始\n\"input\"\\尾"
	wantParserKinds := []string{"name", "delta", "member_done", "width"}
	for _, test := range []struct {
		name                    string
		protocol                ExcelToolProtocol
		kind                    string
		payload                 any
		summary, code, metadata string
		schema                  string
	}{
		{
			name: "function", protocol: ExcelToolProtocolRAW, kind: "function",
			payload: map[string]any{"a": "", "b": "第二行\n", "description": "保留", "n": json.Number("9007199254740993")},
			summary: "excel2api.probe.raw/function/" + nonce + "/functions.example/a/b",
			code:    "<<<" + nonce + ">>>第二行\n", metadata: `{"description":"保留","n":9007199254740993}`,
		},
		{
			name: "custom", protocol: ExcelToolProtocolRAW, kind: "custom", payload: customInput,
			summary: "excel2api.probe.raw/custom/" + nonce + "/functions.custom", code: customInput, metadata: `{}`,
		},
		{
			name: "function", protocol: ExcelToolProtocolJSON, kind: "function",
			payload: map[string]any{"n": json.Number("12300.0"), "text": "双层\"\\\n"},
			summary: "Call the declared client tool.", code: `{"name":"functions.example","arguments":{"n":12300.0,"text":"双层\"\\\n"}}`,
			metadata: "Forward the original client payload.",
		},
		{
			name: "custom", protocol: ExcelToolProtocolJSON, kind: "custom", payload: customInput,
			summary: "Call the declared client tool.", code: `{"name":"functions.custom","input":"原始\n\"input\"\\尾"}`,
			metadata: "Forward the original client payload.",
		},
		{
			name: "function", protocol: ExcelToolProtocolJSONRaw, kind: "function",
			payload: map[string]any{"code": "", "description": "保留", "n": json.Number("2"), "path": "路径/雪"},
			summary: "excel2api.probe.json/function/functions.example/code", code: "", metadata: `{"description":"保留","n":2,"path":"路径/雪"}`,
			schema: `{"type":"object","properties":{"code":{"type":"string"},"description":{"type":"string"},"n":{"type":"integer"},"path":{"type":"string"}},"required":["code","description","n","path"]}`,
		},
		{
			name: "custom", protocol: ExcelToolProtocolJSONRaw, kind: "custom", payload: customInput,
			summary: "excel2api.probe.json/custom/functions.custom", code: customInput, metadata: `{}`,
		},
		{
			name: "description", protocol: ExcelToolProtocolJSONRaw, kind: "function", payload: map[string]any{"description": "说明"},
			summary: "excel2api.probe.json/function/functions.example/description", code: "说明", metadata: `{}`,
			schema: `{"type":"object","properties":{"description":{"type":"string"}},"required":["description"]}`,
		},
		{
			name: "slash_field", protocol: ExcelToolProtocolJSONRaw, kind: "function",
			payload: map[string]any{"flag": false, "ordinary": "末😀", "slash/name": "保留"},
			summary: "excel2api.probe.json/function/functions.example/ordinary", code: "末😀", metadata: `{"flag":false,"slash/name":"保留"}`,
			schema: `{"type":"object","properties":{"flag":{"type":"boolean"},"ordinary":{"type":"string"},"slash/name":{"type":"string"}},"required":["flag","ordinary","slash/name"]}`,
		},
		{
			name: "empty_field", protocol: ExcelToolProtocolJSONRaw, kind: "function", payload: map[string]any{"": "", "ordinary": "O"},
			summary: "excel2api.probe.json/function/functions.example/", code: "", metadata: `{"ordinary":"O"}`,
			schema: `{"type":"object","properties":{"":{"type":"string"},"ordinary":{"type":"string"}},"required":["","ordinary"]}`,
		},
	} {
		t.Run(string(test.protocol)+"/"+test.name, func(t *testing.T) {
			name, field, wantType, eventPrefix := "functions.example", "arguments", "function_call", "response.function_call_arguments"
			if test.kind == "custom" {
				name, field, wantType, eventPrefix = "functions.custom", "input", "custom_tool_call", "response.custom_tool_call_input"
			}
			encoded, err := excelEncodeToolOuter(test.protocol, nonce, name, test.kind, test.payload)
			if err != nil {
				t.Fatal(err)
			}
			var outer map[string]any
			if err := decodeExcelToolJSON([]byte(encoded), &outer); err != nil {
				t.Fatal(err)
			}
			wantOuter := map[string]any{"summary": test.summary, "code": test.code, "extended_summary": test.metadata, "destructive": false, "references": []any{}}
			if !reflect.DeepEqual(outer, wantOuter) {
				t.Fatalf("outer mismatch\ngot: %s\nwant: %#v", encoded, wantOuter)
			}
			assertExcelToolOuterOrder(t, encoded)
			opts := excelToolOptions{Protocol: test.protocol}
			if test.protocol == ExcelToolProtocolJSONRaw {
				tool := map[string]any{"name": name, "type": test.kind}
				if test.kind == "function" {
					var schema map[string]any
					if err := decodeExcelToolJSON([]byte(test.schema), &schema); err != nil {
						t.Fatal(err)
					}
					tool["parameters"] = schema
				}
				opts.jsonRawBindings = map[string]excelJSONRawFieldBinding{name: excelJSONRawBindTool(tool, DefaultOpenAIExcelJSONRawFieldsConfig())}
			}
			if test.protocol == ExcelToolProtocolRAW {
				opts.RequestNonce = nonce
			}
			decoded, err := excelDecodeToolOuter(map[string]any{"arguments": encoded}, opts)
			if err != nil {
				t.Fatal(err)
			}
			if raw, ok := decoded.(*excelRawToolEnvelope); ok {
				decoded = raw.envelope
			}
			envelope := decoded.(map[string]any)
			actual := envelope[field]
			if arguments, ok := actual.(string); ok && test.kind == "function" {
				if err := decodeExcelToolJSON([]byte(arguments), &actual); err != nil {
					t.Fatal(err)
				}
			}
			if envelope["name"] != name || !reflect.DeepEqual(actual, test.payload) {
				t.Fatalf("decoded payload changed: %#v", envelope)
			}
			parser := newExcelTransportParserWithOptions(opts)
			var kinds []string
			for _, b := range []byte(encoded) {
				parser.feed(string([]byte{b}))
				for _, event := range parser.drainEvents() {
					if event.kind == "error" {
						t.Fatal(event.err)
					}
					if len(kinds) == 0 || kinds[len(kinds)-1] != event.kind {
						kinds = append(kinds, event.kind)
					}
				}
			}
			if !reflect.DeepEqual(kinds, wantParserKinds) {
				t.Fatalf("events=%v", kinds)
			}
			catalog := excelToolCatalog{name: excelToolSpec{kind: test.kind, name: strings.TrimPrefix(name, "functions."), namespace: "functions"}}
			native := map[string]any{"type": "function_call", "name": "run_officejs", "id": "fc_core", "call_id": "call_core", "status": "completed", "arguments": encoded}
			source := excelFrame(t, earlyParityStart(native, 0)) + excelFrame(t, earlyParityDelta(native, 0, encoded)) + excelFixtureProtocolDoneFrames(t, native, 0) + excelFrame(t, earlyParityCompleted(native))
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(source)), catalog, t.Name(), time.Hour, false, opts)
			defer body.Close()
			wire, readErr := io.ReadAll(body)
			<-body.done
			terminal, response, _, streamErr := body.state.snapshot()
			if readErr != nil || streamErr != nil || terminal != "response.completed" {
				t.Fatalf("core stream: %v %v %s", readErr, streamErr, terminal)
			}
			var clientKinds []string
			var events []map[string]any
			for _, line := range strings.Split(string(wire), "\n") {
				if !strings.HasPrefix(line, "data: ") {
					continue
				}
				var event map[string]any
				if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event) != nil {
					t.Fatal("invalid client event")
				}
				clientKinds = append(clientKinds, event["type"].(string))
				events = append(events, event)
			}
			wantClientKinds := []string{"response.output_item.added", eventPrefix + ".delta", eventPrefix + ".done", "response.output_item.done", "response.completed"}
			if !reflect.DeepEqual(clientKinds, wantClientKinds) {
				t.Fatalf("client events=%v", clientKinds)
			}
			output := response["output"].([]any)
			if len(output) != 1 {
				t.Fatal("stream did not produce one client call")
			}
			call := output[0].(map[string]any)
			id, _ := call["id"].(string)
			if id == "" || call["type"] != wantType || call["name"] != strings.TrimPrefix(name, "functions.") || call["namespace"] != "functions" || call["call_id"] != "call_core" {
				t.Fatalf("nonstandard client identity: %#v", call)
			}
			start := events[0]["item"].(map[string]any)
			for _, key := range []string{"id", "call_id", "name", "namespace", "type"} {
				if start[key] != call[key] {
					t.Fatalf("client identity changed: %s", key)
				}
			}
			for _, event := range events[:4] {
				if event["output_index"] != float64(0) {
					t.Fatalf("client output index changed: %#v", event)
				}
			}
			if events[1]["item_id"] != id || events[2]["item_id"] != id || events[1]["delta"] != call[field] || events[2][field] != call[field] || !reflect.DeepEqual(events[3]["item"], call) || !reflect.DeepEqual(events[4]["response"].(map[string]any)["output"], output) {
				t.Fatal("client event payload or identity changed at completion")
			}
			if strings.Contains(string(wire), excelRAWMarkerPrefix) || strings.Contains(string(wire), excelJSONRawMarkerPrefix) || strings.Contains(string(wire), nonce) {
				t.Fatal("internal wrapper framing reached client events")
			}
			actual = call[field]
			if test.kind == "function" {
				if err := decodeExcelToolJSON([]byte(actual.(string)), &actual); err != nil {
					t.Fatal(err)
				}
			}
			if !reflect.DeepEqual(actual, test.payload) {
				t.Fatalf("client payload changed: %#v", actual)
			}
		})
	}
}

func assertExcelToolOuterOrder(t *testing.T, text string) {
	t.Helper()
	last := -1
	keys := []string{"summary", "code", "extended_summary", "destructive", "references"}
	if strings.Contains(text, excelJSONRawMarkerPrefix) {
		keys = []string{"summary", "code", "extended_summary", "references", "destructive"}
	}
	for _, key := range keys {
		at := strings.Index(text, `"`+key+`":`)
		if at < 0 || at <= last {
			t.Fatalf("outer order: %s", text)
		}
		last = at
	}
}

func TestExcelToolCodecRAWFieldCases(t *testing.T) {
	nonce := "0123456789abcdef0123456789abcdef"
	for _, arguments := range []map[string]any{
		{}, {"": ""}, {"description": ""}, {" a\n雪": "值\n\\\"", "z": "", "description": "说明", "nested": map[string]any{"s": "x"}}, {"n": json.Number("9007199254740993"), "numeric/slash": json.Number("1"), "list": []any{"雪", json.Number("1.00e+2")}}, {"name": "data", "metadata": "data", "framing": "data", "arguments": "data", "input": "data", "description": "description"},
	} {
		encoded, err := excelEncodeToolOuter(ExcelToolProtocolRAW, nonce, "functions.example", "function", arguments)
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := excelDecodeToolOuter(map[string]any{"arguments": encoded}, excelToolOptions{Protocol: ExcelToolProtocolRAW, RequestNonce: nonce})
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(decoded.(*excelRawToolEnvelope).envelope["arguments"], arguments) {
			t.Fatalf("roundtrip: %s", encoded)
		}
	}
	if _, err := excelEncodeToolOuter(ExcelToolProtocolRAW, nonce, "tool", "function", map[string]any{"a/b": "x"}); err == nil {
		t.Fatal("slash field accepted")
	}
	if _, err := excelEncodeToolOuter(ExcelToolProtocolJSON, "", "tool", "function", map[string]any{"a/b": "x"}); err != nil {
		t.Fatal(err)
	}
}

func TestExcelToolCodecCustomOpaqueInputs(t *testing.T) {
	nonce := strings.Repeat("1", 32)
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolRAW, ExcelToolProtocolJSON, ExcelToolProtocolJSONRaw} {
		for _, input := range []string{"", `{"name":"not a nested tool","arguments":{}}`, "雪\n\r\t\\\"" + excelRAWDelimiter(nonce)} {
			outer, err := excelEncodeToolOuter(protocol, nonce, "custom_tool", "custom", input)
			if err != nil {
				t.Fatal(err)
			}
			value, err := excelDecodeToolOuter(map[string]any{"arguments": outer}, excelToolOptions{Protocol: protocol, RequestNonce: nonce})
			if err != nil {
				t.Fatal(err)
			}
			if raw, ok := value.(*excelRawToolEnvelope); ok {
				value = raw.envelope
			}
			if value.(map[string]any)["input"] != input {
				t.Fatal("opaque custom input changed")
			}
		}
	}
}

func TestExcelToolCodecJSONPreservesTokens(t *testing.T) {
	payload := `{ "z" : 1.2300e+04, "a" : "\u96ea\\\"", "nested": { "b": 9007199254740993 } }`
	inner := `{"name":"functions.example","arguments":` + payload + `}`
	outer, _ := json.Marshal(excelToolOuter{Summary: "Call", Code: inner, ExtendedSummary: "Explain", References: []any{}})
	opts := excelToolOptions{Protocol: ExcelToolProtocolJSON}
	decoded, err := excelDecodeToolOuter(map[string]any{"arguments": string(outer)}, opts)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.(map[string]any)["arguments"] != payload {
		t.Fatalf("token spelling changed: %#v", decoded)
	}
	parser := newExcelTransportParserWithOptions(opts)
	var streamed strings.Builder
	for _, b := range outer {
		parser.feed(string([]byte{b}))
		for _, event := range parser.drainEvents() {
			if event.kind == "error" {
				t.Fatal(event.err)
			}
			if event.kind == "delta" {
				streamed.WriteString(event.text)
			}
		}
	}
	if streamed.String() != payload {
		t.Fatalf("streamed tokens=%s", streamed.String())
	}
}

func TestExcelToolCodecRejectsProtocolAndShape(t *testing.T) {
	nonce := "0123456789abcdef0123456789abcdef"
	for _, code := range []string{`[]`, `{"calls":[]}`, `{"name":"tool","arguments":"{}"}`, `{"name":"tool","arguments":{},"input":""}`, `{"name":"tool","name":"other","arguments":{}}`} {
		outer, _ := json.Marshal(excelToolOuter{Summary: "Call", Code: code, ExtendedSummary: "Explain", References: []any{}})
		if _, err := excelDecodeToolOuter(map[string]any{"arguments": string(outer)}, excelToolOptions{Protocol: ExcelToolProtocolJSON}); err == nil {
			t.Fatalf("accepted %s", code)
		}
	}
	raw, err := excelEncodeToolOuter(ExcelToolProtocolRAW, nonce, "tool", "function", map[string]any{"x": "value"})
	if err != nil {
		t.Fatal(err)
	}
	for _, opts := range []excelToolOptions{{Protocol: ExcelToolProtocolJSON}, {Protocol: ExcelToolProtocolJSONRaw}} {
		if _, err := excelDecodeToolOuter(map[string]any{"arguments": raw}, opts); err == nil {
			t.Fatal("protocol/nonce mismatch accepted")
		}
	}
}

func TestExcelToolCodecRAWRejectsInvalidFraming(t *testing.T) {
	nonce := strings.Repeat("1", 32)
	valid, err := excelEncodeToolOuter(ExcelToolProtocolRAW, nonce, "tool", "function", map[string]any{"a": "one", "b": "two"})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name  string
		patch map[string]any
	}{
		{"duplicate_fields", map[string]any{"summary": excelRAWMarkerPrefix + "function/" + nonce + "/tool/a/a"}},
		{"invalid_nonce", map[string]any{"summary": excelRAWMarkerPrefix + "function/bad/tool/a/b"}},
		{"metadata_overlap", map[string]any{"extended_summary": `{"a":1}`}},
		{"metadata_string", map[string]any{"extended_summary": `{"hidden":"value"}`}},
		{"separator_count", map[string]any{"code": "one" + excelRAWDelimiter(nonce) + "two" + excelRAWDelimiter(nonce) + "three"}},
		{"zero_fields_nonempty", map[string]any{"summary": excelRAWMarkerPrefix + "function/" + nonce + "/tool"}},
		{"custom_fields", map[string]any{"summary": excelRAWMarkerPrefix + "custom/" + nonce + "/tool/input"}},
		{"custom_metadata", map[string]any{"summary": excelRAWMarkerPrefix + "custom/" + nonce + "/tool", "extended_summary": `{"n":1}`}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var outer map[string]any
			if err := decodeExcelToolJSON([]byte(valid), &outer); err != nil {
				t.Fatal(err)
			}
			for key, value := range test.patch {
				outer[key] = value
			}
			if _, err := excelDecodeToolOuterValues(outer, excelToolOptions{Protocol: ExcelToolProtocolRAW, RequestNonce: nonce}); err == nil {
				t.Fatal("invalid framing accepted")
			}
		})
	}
}

func TestExcelToolCodecRequestIsolation(t *testing.T) {
	raw := map[string]any{"tools": []any{map[string]any{"type": "function", "name": "tool", "parameters": map[string]any{"type": "object"}}}}
	config := OpenAIExcelToolTransportConfig{Default: ExcelToolProtocolRAW, Models: map[string]ExcelToolProtocol{"Actual-Model": ExcelToolProtocolJSON}}
	first, err := prepareExcelTools(raw)
	if err != nil {
		t.Fatal(err)
	}
	second, err := prepareExcelTools(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.selectProtocol(config, "Actual-Model"); err != nil {
		t.Fatal(err)
	}
	if err := second.selectProtocol(config, "actual-model"); err != nil {
		t.Fatal(err)
	}
	if first.Protocol != ExcelToolProtocolJSON || first.RequestNonce != "" || second.Protocol != ExcelToolProtocolRAW || second.RequestNonce != "" {
		t.Fatal("request states were not independently selected")
	}
	nonce := second.RequestNonce
	config.Models["actual-model"] = ExcelToolProtocolJSON
	if err := second.selectProtocol(config, "actual-model"); err != nil || second.Protocol != ExcelToolProtocolRAW || second.RequestNonce != nonce {
		t.Fatal("prepared state changed during a request")
	}
	third, err := prepareExcelTools(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := third.selectProtocol(DefaultOpenAIExcelToolTransportConfig(), "other"); err != nil {
		t.Fatal(err)
	}
	if third.RequestNonce != "" || excelToolRuntimeInstructions(third) != "" {
		t.Fatal("RAW selected request-wide nonce state")
	}
}

func TestExcelToolCodecHistoryCanonicalSerialization(t *testing.T) {
	variants := []string{`{"z":1.2300e+04,"description":"\u96ea<>&","object":{"b":"\u0041","a":9007199254740993},"text":"\u96ea<>&","array":[2,1]}`, `{ "array": [2,1], "text":"雪<>&", "object":{"a":9007199254740993,"b":"A"}, "description":"雪<>&", "z":1.2300e+04 }`}
	canonical := `{"array":[2,1],"description":"雪\u003c\u003e\u0026","object":{"a":9007199254740993,"b":"A"},"text":"雪\u003c\u003e\u0026","z":1.2300e+04}`
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolRAW, ExcelToolProtocolJSON, ExcelToolProtocolJSONRaw} {
		t.Run(string(protocol), func(t *testing.T) {
			catalog := excelTestCatalog(map[string]string{"tool": "function"})
			prepared := &excelPreparedTools{Protocol: protocol, catalog: catalog}
			item := map[string]any{"type": "function_call", "name": "tool", "call_id": "call_history_canonical", "arguments": variants[0], "status": "completed"}
			native, client, _, err := excelRebuildHistoryCallPrepared(item, t.Name(), prepared, catalog)
			if err != nil {
				t.Fatal(err)
			}
			if client["arguments"] != canonical {
				t.Fatalf("noncanonical history arguments: %s", client["arguments"])
			}
			alternate := cloneExcelObject(item)
			alternate["arguments"] = variants[1]
			again, otherClient, _, err := excelRebuildHistoryCallPrepared(alternate, t.Name(), prepared, catalog)
			if err != nil || again["arguments"] != native["arguments"] || otherClient["arguments"] != canonical {
				t.Fatal("equivalent history used different serialization")
			}
			assertExcelToolOuterOrder(t, native["arguments"].(string))
		})
	}
}

func TestExcelToolCodecRejectsInvalidUTF8(t *testing.T) {
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolRAW, ExcelToolProtocolJSON, ExcelToolProtocolJSONRaw} {
		t.Run(string(protocol), func(t *testing.T) {
			nonce := strings.Repeat("1", 32)
			if _, err := excelEncodeToolOuter(protocol, nonce, "tool", "custom", string([]byte{0xff})); err == nil {
				t.Fatal("invalid UTF-8 custom input was rewritten during encoding")
			}
			if _, err := excelEncodeToolOuter(protocol, nonce, string([]byte{0xff}), "custom", "input"); err == nil {
				t.Fatal("invalid UTF-8 tool name was rewritten during encoding")
			}
			encoded, err := excelEncodeToolOuter(protocol, nonce, "tool", "custom", "prefix_é_suffix")
			if err != nil {
				t.Fatal(err)
			}
			invalid := strings.Replace(encoded, "é", string([]byte{0xff}), 1)
			if _, err := excelDecodeToolOuter(map[string]any{"arguments": invalid}, excelToolOptions{Protocol: protocol, RequestNonce: nonce}); err == nil {
				t.Fatal("invalid UTF-8 wire was accepted")
			}
			native := map[string]any{"type": "function_call", "name": "run_officejs", "id": "fc_invalid_utf8", "call_id": "call_invalid_utf8", "status": "completed", "arguments": encoded}
			source := strings.Replace(excelFrame(t, earlyParityCompleted(native)), "é", string([]byte{0xff}), 1)
			for _, repair := range []bool{false, true} {
				settings := defaultOpenAIExcelSettings()
				settings.ProtocolRepairEnabled = repair
				opts := excelToolOptions{Protocol: protocol, RequestNonce: nonce, parallel: true, runtime: &excelStreamRuntime{settings: settings}}
				body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(source)), excelTestCatalog(map[string]string{"tool": "custom"}), t.Name(), time.Hour, false, opts)
				wire, _ := io.ReadAll(body)
				<-body.done
				terminal, _, _, streamErr := body.state.snapshot()
				body.Close()
				if streamErr == nil || terminal == "response.completed" || strings.Contains(string(wire), "response.output_item.done") {
					t.Fatalf("invalid UTF-8 stream was accepted: repair=%t terminal=%s err=%v", repair, terminal, streamErr)
				}
			}
		})
	}
}

func TestExcelToolCodecProtocolNames(t *testing.T) {
	for _, test := range []struct {
		name string
		raw  bool
	}{
		{"执行", true}, {"workspace.执行", true}, {"a·b", true}, {"℘", true}, {"a\u200cb", false}, {"a\u200db", false}, {"a\u0301", true},
		{"a--b", true}, {"a..b", true}, {"\u037a", false}, {"\u309b", false}, {"a\u20dd", false},
		{"name with space", false}, {"a/b", false}, {"script\"\\line\n<tool>", false}, {"-name", false}, {".name", false}, {"1name", false},
	} {
		for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolJSON, ExcelToolProtocolRAW, ExcelToolProtocolJSONRaw} {
			wire, err := excelEncodeToolOuter(protocol, strings.Repeat("1", 32), test.name, "custom", "opaque\x00雪😀\r\n")
			if protocol != ExcelToolProtocolJSON && !test.raw {
				if err == nil {
					t.Fatalf("%s accepted invalid raw identifier %q", protocol, test.name)
				}
				continue
			}
			if err != nil {
				t.Fatalf("%s rejected %q: %v", protocol, test.name, err)
			}
			decoded, err := excelDecodeToolOuter(map[string]any{"arguments": wire}, excelToolOptions{Protocol: protocol})
			if err != nil {
				t.Fatal(err)
			}
			var envelope map[string]any
			if raw, ok := decoded.(*excelRawToolEnvelope); ok {
				envelope = raw.envelope
			} else {
				envelope = decoded.(map[string]any)
			}
			if envelope["name"] != test.name || envelope["input"] != "opaque\x00雪😀\r\n" {
				t.Fatalf("name or custom bytes changed: %#v", envelope)
			}
			native := map[string]any{"type": "function_call", "name": "run_officejs", "id": "fc_names", "call_id": "call_names", "arguments": wire, "status": "completed"}
			catalog := excelToolCatalog{test.name: excelToolSpec{kind: "custom", name: test.name}}
			calls, _, err := decodeExcelToolBatch(native, catalog, excelToolOptions{Protocol: protocol})
			wantID := "ctc_call_names"
			if protocol != ExcelToolProtocolJSON {
				wantID = "ctc_" + excelDigest("call_names")[:32]
			}
			if err != nil || len(calls) != 1 || calls[0]["name"] != test.name || calls[0]["id"] != wantID || calls[0]["call_id"] != "call_names" {
				t.Fatalf("declared %s name or identity changed for %q: calls=%#v err=%v", protocol, test.name, calls, err)
			}
		}
	}
}

func TestExcelToolHistoryNonceAndDeterminism(t *testing.T) {
	if got := excelHistoryNonce("call_123"); got != "b7f1ef9cf70970c8620588001839cb5a" {
		t.Fatalf("history nonce: %s", got)
	}
	first := map[string]any{"z": "尾", "a": "头", "object": map[string]any{"b": json.Number("1.00"), "a": []any{"x", "y"}}}
	second := map[string]any{"object": map[string]any{"a": []any{"x", "y"}, "b": json.Number("1.00")}, "a": "头", "z": "尾"}
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolRAW, ExcelToolProtocolJSON, ExcelToolProtocolJSONRaw} {
		a, err := excelEncodeToolOuter(protocol, excelHistoryNonce("call_123"), "tool", "function", first)
		if err != nil {
			t.Fatal(err)
		}
		b, err := excelEncodeToolOuter(protocol, excelHistoryNonce("call_123"), "tool", "function", second)
		if err != nil {
			t.Fatal(err)
		}
		if a != b {
			t.Fatalf("unstable history: %s != %s", a, b)
		}
	}
}
