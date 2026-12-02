//go:build unit

package service

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"
)

func excelCodecDeclaredTestOptions(opts excelToolOptions, name, kind string, fields ...string) excelToolOptions {
	if opts.Protocol != ExcelToolProtocolJSONRaw {
		return opts
	}
	tool := map[string]any{"name": name, "type": kind}
	if kind == "function" {
		properties := map[string]any{}
		for _, field := range fields {
			properties[field] = map[string]any{"type": "string"}
		}
		tool["parameters"] = map[string]any{"type": "object", "properties": properties, "required": fields}
	}
	opts.jsonRawBindings = excelJSONRawBindings([]any{tool}, DefaultOpenAIExcelJSONRawFieldsConfig())
	return opts
}

func excelCodecNative(t *testing.T, protocol ExcelToolProtocol, callID string, payload map[string]any) map[string]any {
	t.Helper()
	outer, err := excelEncodeToolOuter(protocol, strings.Repeat("1", 32), "tool", "function", payload)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]any{"type": "function_call", "name": "run_officejs", "id": "fc_" + callID, "call_id": callID, "status": "completed", "arguments": outer}
}

func excelCodecDoneFrames(t *testing.T, native map[string]any, index int) string {
	t.Helper()
	return excelFrame(t, map[string]any{"type": "response.function_call_arguments.done", "output_index": index, "item_id": native["id"], "arguments": native["arguments"]}) +
		excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": index, "item": native})
}

func TestExcelJSONRawStreamEmptyCodeMetadataRecovery(t *testing.T) {
	parser := newExcelTransportParserWithOptions(excelJSONRawParserTestOptions("tool", "code"))
	var deltas strings.Builder
	var final *excelRawToolEnvelope
	for index, chunk := range []string{
		`{"summary":"excel2api.probe.json/function/tool/code","code":""`,
		`,"extended_summary":"{\"code\":0}"`,
		`,"references":[],"destructive":false}`,
	} {
		parser.feed(chunk)
		for _, event := range parser.drainEvents() {
			switch event.kind {
			case "error":
				t.Fatal(event.err)
			case "delta":
				deltas.WriteString(event.text)
			case "member_done":
				final = event.rawEnvelope
			}
		}
		if index == 0 && strings.Contains(deltas.String(), `"code":`) {
			t.Fatal("empty code was published before metadata could determine its JSON type")
		}
	}
	parser.finish()
	if parser.failed || final == nil {
		t.Fatal("JSON RAW stream did not complete")
	}
	want, err := excelRAWClientArguments(final.envelope["arguments"].(map[string]any), final.fields)
	if err != nil || want != `{"code":0}` || deltas.String() != want {
		t.Fatalf("incremental/final metadata recovery mismatch: %q %q %v", deltas.String(), want, err)
	}
}

func TestExcelJSONRawReferencesStreamBeforeClosure(t *testing.T) {
	for _, metadataFirst := range []bool{false, true} {
		for _, chunks := range []int{1, 2, 7, 4096} {
			name := "tool"
			opts := excelJSONRawParserTestOptions(name, "code", "path", "cwd", "fourth", "fifth")
			parser := newExcelTransportParserWithOptions(opts)
			// Mutating the caller's maps and slices cannot change this parser.
			binding := opts.jsonRawBindings[name]
			*binding.CodeField = "changed"
			binding.ReferenceFields[0] = "changed"
			var got strings.Builder
			consume := func(text string) {
				for start := 0; start < len(text); start += chunks {
					end := start + chunks
					if end > len(text) {
						end = len(text)
					}
					parser.feed(text[start:end])
					for _, event := range parser.drainEvents() {
						if event.kind == "error" {
							t.Fatal(event.err)
						}
						if event.kind == "delta" {
							got.WriteString(event.text)
						}
					}
				}
			}
			prefix := `{"summary":"excel2api.probe.json/function/tool/code/path/cwd/fourth/fifth","code":"A"`
			if metadataFirst {
				prefix += `,"extended_summary":"{}"`
			}
			consume(prefix + `,"references":["LI`)
			if metadataFirst && got.String() != `{"code":"A","path":"LI` {
				t.Fatalf("reference did not stream before its closing quote: %q", got.String())
			}
			if !metadataFirst && got.String() != `{"code":"A"` {
				t.Fatalf("reference streamed before metadata: %q", got.String())
			}
			consume(`NE","雪\ud83d\ude00\\\"","","tail"]`)
			if !metadataFirst {
				consume(`,"extended_summary":"{}"`)
			}
			consume(`,"destructive":false}`)
			parser.finish()
			want := `{"code":"A","path":"LINE","cwd":"雪😀\\\"","fourth":"","fifth":"tail"}`
			if parser.failed || got.String() != want {
				t.Fatalf("byte-chunked reference mismatch (chunk=%d metadataFirst=%t): %q != %q", chunks, metadataFirst, got.String(), want)
			}
		}
	}
}

func TestExcelJSONRawUnknownAndMismatchedBindingsBuffer(t *testing.T) {
	for _, opts := range []excelToolOptions{
		{Protocol: ExcelToolProtocolJSONRaw},
		excelJSONRawParserTestOptions("other", "code", "path"),
		excelJSONRawParserTestOptions("tool", "other", "path"),
		excelJSONRawParserTestOptions("tool", "code", "different"),
	} {
		parser := newExcelTransportParserWithOptions(opts)
		parser.feed(`{"summary":"excel2api.probe.json/function/tool/code/path","code":"private","extended_summary":"{}","references":["secret"],"destructive":false}`)
		parser.finish()
		complete := false
		for _, event := range parser.drainEvents() {
			if event.kind == "delta" {
				t.Fatalf("unbound tool emitted %s", event.kind)
			}
			if event.kind == "error" {
				t.Fatal(event.err)
			}
			complete = complete || event.kind == "member_done"
		}
		if !complete {
			t.Fatal("complete explicit field mapping was not decoded")
		}
	}
}

func TestExcelToolCodecStreamTerminalConsistency(t *testing.T) {
	for _, repairEnabled := range []bool{false, true} {
		for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolRAW, ExcelToolProtocolJSON, ExcelToolProtocolJSONRaw} {
			for _, scenario := range []string{"terminal_only", "complete_stages", "added_missing_arguments", "partial_stage", "snapshot_suffix", "added_nonempty", "added_wrong_type", "delta_without_added", "done_without_added", "done_without_delta", "duplicate_added", "duplicate_done", "delta_after_done", "terminal_revised", "done_revised", "failed_terminal", "truncated", "later_invalid_call"} {
				name := string(protocol) + "/" + scenario
				if repairEnabled {
					name = string(protocol) + "/repair/" + scenario
				}
				t.Run(name, func(t *testing.T) {
					native := excelCodecNative(t, protocol, "call_consistency", map[string]any{"value": "original"})
					wire := ""
					if scenario != "terminal_only" {
						if scenario == "added_nonempty" {
							wire += excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": native})
						} else if scenario == "added_wrong_type" || scenario == "added_missing_arguments" {
							start := earlyParityStart(native, 0)
							item := start["item"].(map[string]any)
							if scenario == "added_wrong_type" {
								item["arguments"] = 7
							} else {
								delete(item, "arguments")
							}
							wire += excelFrame(t, start)
						} else if scenario != "delta_without_added" && scenario != "done_without_added" {
							wire += excelFrame(t, earlyParityStart(native, 0))
						}
						arguments := native["arguments"].(string)
						if scenario == "partial_stage" || scenario == "snapshot_suffix" {
							arguments = arguments[:len(arguments)/2]
						}
						if scenario != "done_without_delta" && scenario != "done_without_added" {
							wire += excelFrame(t, earlyParityDelta(native, 0, arguments))
						}
						if scenario != "partial_stage" && scenario != "truncated" {
							wire += excelCodecDoneFrames(t, native, 0)
						}
					}
					if scenario == "duplicate_added" {
						wire += excelFrame(t, earlyParityStart(native, 0))
					}
					if scenario == "duplicate_done" {
						wire += excelCodecDoneFrames(t, native, 0)
					}
					if scenario == "delta_after_done" {
						wire += excelFrame(t, earlyParityDelta(native, 0, ""))
					}
					final := cloneExcelObject(native)
					if scenario == "terminal_revised" {
						final = excelCodecNative(t, protocol, "call_consistency", map[string]any{"value": "revised"})
					}
					if scenario == "done_revised" {
						revised := excelCodecNative(t, protocol, "call_consistency", map[string]any{"value": "revised"})
						wire += excelCodecDoneFrames(t, revised, 0)
					}
					if scenario == "later_invalid_call" {
						invalid := excelCodecNative(t, protocol, "call_invalid", map[string]any{"value": "second"})
						invalid["arguments"] = `{"summary":"bad","code":"not JSON","extended_summary":"x","destructive":false,"references":[]}`
						wire += excelFrame(t, earlyParityStart(invalid, 1)) + excelFrame(t, earlyParityDelta(invalid, 1, invalid["arguments"].(string)))
						wire += excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{final, invalid})})
					} else if scenario == "failed_terminal" {
						response := excelCompletedResponse([]any{final})
						response["status"] = "failed"
						response["error"] = map[string]any{"code": "upstream_failed", "message": "failed"}
						wire += excelFrame(t, map[string]any{"type": "response.failed", "response": response})
					} else if scenario != "truncated" {
						wire += excelFrame(t, earlyParityCompleted(final))
					}
					opts := excelCodecDeclaredTestOptions(excelToolOptions{Protocol: protocol, RequestNonce: strings.Repeat("1", 32), parallel: true}, "tool", "function", "value")
					if repairEnabled {
						settings := defaultOpenAIExcelSettings()
						settings.ProtocolRepairEnabled = true
						opts.runtime = &excelStreamRuntime{settings: settings}
					}
					body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), excelTestCatalog(map[string]string{"tool": "function"}), t.Name(), time.Hour, false, opts)
					defer body.Close()
					output, _ := io.ReadAll(body)
					<-body.done
					terminal, _, _, err := body.state.snapshot()
					if scenario == "terminal_only" || scenario == "complete_stages" || scenario == "added_missing_arguments" {
						if err != nil || terminal != "response.completed" {
							t.Fatalf("successful snapshot failed: %v %s", err, terminal)
						}
						if !strings.Contains(string(output), "response.function_call_arguments.done") || !strings.Contains(string(output), "response.output_item.done") {
							t.Fatal("missing standard completions")
						}
					} else {
						if terminal == "response.completed" || strings.Contains(string(output), "response.function_call_arguments.done") || strings.Contains(string(output), "response.output_item.done") {
							t.Fatalf("invalid phase published success: terminal=%s err=%v wire=%s", terminal, err, output)
						}
						if scenario != "partial_stage" && scenario != "snapshot_suffix" && scenario != "added_nonempty" && scenario != "added_wrong_type" && scenario != "delta_without_added" && scenario != "done_without_added" && scenario != "done_without_delta" && !strings.Contains(string(output), "response.function_call_arguments.delta") {
							t.Fatal("valid prefix was not observable")
						}
					}
				})
			}
		}
	}
}

func TestExcelToolCodecRepairEnabledPublishesBeforeTerminal(t *testing.T) {
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolRAW, ExcelToolProtocolJSON, ExcelToolProtocolJSONRaw} {
		t.Run(string(protocol), func(t *testing.T) {
			native := excelCodecNative(t, protocol, "call_repair_preview", map[string]any{"value": "prefix_repair_tail"})
			arguments := native["arguments"].(string)
			split := strings.Index(arguments, "repair_tail")
			if split < 0 {
				t.Fatal("missing split")
			}
			reader, writer := io.Pipe()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			defer writer.Close()
			settings := defaultOpenAIExcelSettings()
			settings.ProtocolRepairEnabled = true
			body := newExcelStreamBodyWithOptions(ctx, reader, excelTestCatalog(map[string]string{"tool": "function"}), t.Name(), time.Hour, false, excelCodecDeclaredTestOptions(excelToolOptions{Protocol: protocol, RequestNonce: strings.Repeat("1", 32), parallel: true, runtime: &excelStreamRuntime{settings: settings}}, "tool", "function", "value"))
			defer body.Close()
			events := make(chan map[string]any, 128)
			go func() {
				scanner := bufio.NewScanner(body)
				for scanner.Scan() {
					line := scanner.Text()
					if strings.HasPrefix(line, "data: ") {
						var event map[string]any
						if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event) == nil {
							events <- event
						}
					}
				}
				close(events)
			}()
			if _, err := io.WriteString(writer, excelFrame(t, earlyParityStart(native, 0))+excelFrame(t, earlyParityDelta(native, 0, arguments[:split]))); err != nil {
				t.Fatal(err)
			}
			identity, delta := false, false
			deadline := time.NewTimer(2 * time.Second)
			defer deadline.Stop()
			for !identity || !delta {
				select {
				case event, ok := <-events:
					if !ok {
						t.Fatal("repair stream ended before terminal")
					}
					typ, _ := event["type"].(string)
					if typ == "response.output_item.added" {
						identity = true
					}
					if typ == "response.function_call_arguments.delta" {
						delta = true
					}
					if strings.HasSuffix(typ, ".done") || typ == "response.completed" {
						t.Fatal("repair stream completed before terminal")
					}
				case <-deadline.C:
					t.Fatal("repair-enabled transport buffered a confirmed tool prefix")
				}
			}
			rest := excelFrame(t, earlyParityDelta(native, 0, arguments[split:])) + excelFixtureProtocolDoneFrames(t, native, 0) + excelFrame(t, earlyParityCompleted(native))
			if _, err := io.WriteString(writer, rest); err != nil {
				t.Fatal(err)
			}
			_ = writer.Close()
			completed := false
			for event := range events {
				if event["type"] == "response.completed" {
					completed = true
				}
			}
			<-body.done
			_, _, _, err := body.state.snapshot()
			if err != nil || !completed {
				t.Fatalf("repair-enabled stream failed: %v", err)
			}
		})
	}
}

func TestExcelToolCodecConcurrentPrefixes(t *testing.T) {
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolRAW, ExcelToolProtocolJSON, ExcelToolProtocolJSONRaw} {
		previews := newExcelToolPreviews(excelTestCatalog(map[string]string{"tool": "function"}), excelCodecDeclaredTestOptions(excelToolOptions{Protocol: protocol, RequestNonce: strings.Repeat("1", 32), parallel: true}, "tool", "function", "value"))
		for index, value := range []string{"first_tail", "second_tail"} {
			native := excelCodecNative(t, protocol, []string{"call_parallel_first", "call_parallel_second"}[index], map[string]any{"value": value})
			start := cloneExcelObject(native)
			start["status"], start["arguments"] = "in_progress", ""
			empty := ""
			if err := previews.observe(index, start, "", &empty, false); err != nil {
				t.Fatal(err)
			}
			arguments := native["arguments"].(string)
			split := strings.Index(arguments, "tail")
			if split < 0 {
				t.Fatal("missing prefix split")
			}
			if err := previews.observe(index, nil, arguments[:split], nil, false); err != nil {
				t.Fatal(err)
			}
		}
		added, deltas := map[int]bool{}, map[int]bool{}
		for _, event := range previews.events() {
			index := int(excelNumber(event["output_index"]))
			if event["type"] == "response.output_item.added" {
				added[index] = true
			}
			if event["type"] == "response.function_call_arguments.delta" {
				deltas[index] = true
			}
			if event["type"] == "response.output_item.done" {
				t.Fatal("prefix completed before terminal")
			}
		}
		if previews.err != nil || !added[0] || !added[1] || !deltas[0] || !deltas[1] {
			t.Fatalf("interleaved %s prefixes were blocked: added=%v deltas=%v err=%v", protocol, added, deltas, previews.err)
		}
	}
}

func TestExcelToolCodecJSONLateNameAndInterleavedCalls(t *testing.T) {
	first := excelCodecNative(t, ExcelToolProtocolJSON, "call_first", map[string]any{"z": "first"})
	payload := `{ "n":1.2300e+4, "text":"晚到雪\\\"" }`
	inner := `{"arguments":` + payload + `,"name":"tool"}`
	outer, _ := json.Marshal(excelToolOuter{Summary: "Call", Code: inner, ExtendedSummary: "Explain", References: []any{}})
	second := excelCodecNative(t, ExcelToolProtocolJSON, "call_second", map[string]any{})
	second["arguments"] = string(outer)
	firstText := first["arguments"].(string)
	wire := excelFrame(t, earlyParityStart(first, 0)) + excelFrame(t, earlyParityDelta(first, 0, firstText[:len(firstText)/2]))
	wire += excelFrame(t, earlyParityStart(second, 1)) + excelFrame(t, earlyParityDelta(second, 1, string(outer)))
	wire += excelFrame(t, earlyParityDelta(first, 0, firstText[len(firstText)/2:]))
	wire += excelCodecDoneFrames(t, second, 1) + excelCodecDoneFrames(t, first, 0)
	wire += excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{first, second})})
	body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), excelTestCatalog(map[string]string{"tool": "function"}), t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON, parallel: true})
	defer body.Close()
	_, _ = io.ReadAll(body)
	<-body.done
	terminal, response, _, err := body.state.snapshot()
	if err != nil || terminal != "response.completed" {
		t.Fatalf("interleaved stream failed: %v", err)
	}
	output := response["output"].([]any)
	if len(output) != 2 || output[1].(map[string]any)["arguments"] != payload {
		t.Fatalf("late-name payload changed: %#v", output)
	}
}

func TestExcelToolCodecStreamRejectsOuterArrays(t *testing.T) {
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolRAW, ExcelToolProtocolJSON, ExcelToolProtocolJSONRaw} {
		for _, wire := range []string{`[]`, `[{}]`, `[[{}]]`, `[{"summary":"invalid","code":"text","references":[]}]`} {
			parser := newExcelTransportParserWithOptions(excelToolOptions{Protocol: protocol, RequestNonce: strings.Repeat("1", 32)})
			for _, b := range []byte(wire) {
				parser.feed(string([]byte{b}))
			}
			if !parser.failed {
				t.Fatalf("%s accepted an outer array: %s", protocol, wire)
			}
			for _, event := range parser.drainEvents() {
				if event.kind != "error" {
					t.Fatalf("invalid outer array published %s", event.kind)
				}
			}
		}
	}
}

func TestExcelToolCodecStreamCancellation(t *testing.T) {
	for _, repairEnabled := range []bool{false, true} {
		for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolRAW, ExcelToolProtocolJSON, ExcelToolProtocolJSONRaw} {
			native := excelCodecNative(t, protocol, "call_cancel", map[string]any{"value": "cancellation_tail"})
			arguments := native["arguments"].(string)
			split := strings.Index(arguments, "cancellation_tail")
			if split < 0 {
				t.Fatal("missing split marker")
			}
			reader, writer := io.Pipe()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			defer writer.Close()
			opts := excelCodecDeclaredTestOptions(excelToolOptions{Protocol: protocol, RequestNonce: strings.Repeat("1", 32), parallel: true}, "tool", "function", "value")
			scope := t.Name() + string(protocol)
			if repairEnabled {
				settings := defaultOpenAIExcelSettings()
				settings.ProtocolRepairEnabled = true
				opts.runtime = &excelStreamRuntime{settings: settings}
				scope += "/repair"
			}
			body := newExcelStreamBodyWithOptions(ctx, reader, excelTestCatalog(map[string]string{"tool": "function"}), scope, time.Hour, false, opts)
			defer body.Close()
			out := make(chan []byte, 1)
			visible := make(chan struct{})
			go func() {
				scanner := bufio.NewScanner(body)
				var data strings.Builder
				signalled := false
				for scanner.Scan() {
					line := scanner.Text()
					data.WriteString(line)
					data.WriteByte('\n')
					if !signalled && strings.Contains(line, "response.function_call_arguments.delta") {
						signalled = true
						close(visible)
					}
				}
				out <- []byte(data.String())
			}()
			wrote := make(chan error, 1)
			go func() {
				_, err := io.WriteString(writer, excelFrame(t, earlyParityStart(native, 0))+excelFrame(t, earlyParityDelta(native, 0, arguments[:split+1])))
				wrote <- err
			}()
			select {
			case err := <-wrote:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("stream prefix blocked")
			}
			select {
			case <-visible:
			case <-time.After(2 * time.Second):
				cancel()
				t.Fatal("client did not observe the argument prefix")
			}
			cancel()
			select {
			case data := <-out:
				if !strings.Contains(string(data), "response.function_call_arguments.delta") || strings.Contains(string(data), "response.output_item.done") || strings.Contains(string(data), "response.completed") {
					t.Fatalf("cancelled stream completion: %s", data)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("cancel did not end stream")
			}
			_ = writer.Close()
			_ = body.Close()
			<-body.done
		}
	}
}

func TestExcelToolCodecRejectsUnknownSSEType(t *testing.T) {
	const sentinel = "PRIVATE_UNKNOWN_SSE_DIAGNOSTIC_SENTINEL"
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolRAW, ExcelToolProtocolJSON, ExcelToolProtocolJSONRaw} {
		for _, scenario := range []string{"before_tools", "transport_prefix", "direct_function_done", "direct_custom_done"} {
			t.Run(string(protocol)+"/"+scenario, func(t *testing.T) {
				kind := "function"
				source := ": keepalive\n\ndata: [DONE]\n\n"
				var native map[string]any
				output := []any{}
				if scenario != "before_tools" {
					if scenario == "transport_prefix" {
						native = excelCodecNative(t, protocol, "call_unknown", map[string]any{"code": "business"})
					} else if scenario == "direct_custom_done" {
						kind = "custom"
						native = map[string]any{"type": "custom_tool_call", "name": "tool", "id": "ctc_unknown", "call_id": "call_unknown", "input": "business", "status": "completed"}
					} else {
						native = map[string]any{"type": "function_call", "name": "tool", "id": "fc_unknown", "call_id": "call_unknown", "arguments": `{"code":"business"}`, "status": "completed"}
					}
					field, prefix := excelCallField(native)
					text := native[field].(string)
					source += excelFrame(t, earlyParityStart(native, 0)) + excelFrame(t, earlyParityDelta(native, 0, text))
					source += excelFrame(t, map[string]any{"type": prefix + ".done", "output_index": 0, "item_id": native["id"], field: text})
					source += excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": native})
					output = []any{native}
				}
				source += excelFrame(t, map[string]any{"type": "internal.diagnostic", "message": sentinel, "stack": sentinel})
				source += excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse(output)})
				body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(source)), excelTestCatalog(map[string]string{"tool": kind}), t.Name(), time.Hour, false, excelCodecDeclaredTestOptions(excelToolOptions{Protocol: protocol, parallel: true}, "tool", kind, "code"))
				public, _ := io.ReadAll(body)
				<-body.done
				terminal, response, _, err := body.state.snapshot()
				_ = body.Close()
				if err == nil || terminal != "response.failed" || strings.Contains(string(public), sentinel) || strings.Contains(string(public), "internal.diagnostic") || strings.Contains(string(public), `"stack"`) {
					t.Fatalf("unknown SSE event escaped its boundary: terminal=%s error=%v public=%s", terminal, err, public)
				}
				if strings.Contains(string(public), "response.completed") {
					t.Fatal("unknown event was followed by public success")
				}
				if scenario != "before_tools" {
					if response["retryable"] != false || response["partial"] != true || !strings.Contains(string(public), "business") {
						t.Fatal("published tool prefix lost its non-retryable partial failure")
					}
				}
				if strings.HasPrefix(scenario, "direct_") && !strings.Contains(string(public), "response.output_item.done") {
					t.Fatal("validated direct tool completion was not retained before failure")
				}
				if scenario == "transport_prefix" && strings.Contains(string(public), "response.output_item.done") {
					t.Fatal("transport member completed without a successful terminal")
				}
			})
		}
	}
}

func TestExcelToolCodecRejectsUnknownSSEHeader(t *testing.T) {
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolRAW, ExcelToolProtocolJSON, ExcelToolProtocolJSONRaw} {
		for _, frame := range []string{
			"event: internal.diagnostic\n\n",
			"event: internal.diagnostic\ndata:\n\n",
			"event: internal.diagnostic\ndata: [DONE]\n\n",
		} {
			source := ": keepalive\n\n" + frame + excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{})})
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(source)), nil, t.Name()+string(protocol), time.Hour, false, excelToolOptions{Protocol: protocol})
			public, _ := io.ReadAll(body)
			<-body.done
			terminal, _, _, err := body.state.snapshot()
			_ = body.Close()
			if err == nil || terminal != "response.failed" || strings.Contains(string(public), "internal.diagnostic") || strings.Contains(string(public), "response.completed") {
				t.Fatalf("unknown explicit event header was ignored: protocol=%s terminal=%s error=%v public=%s", protocol, terminal, err, public)
			}
		}
	}
}

func TestExcelToolCodecDirectNativeKeepsSnapshotPath(t *testing.T) {
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolRAW, ExcelToolProtocolJSON, ExcelToolProtocolJSONRaw} {
		native := map[string]any{"type": "function_call", "name": "update_plan", "call_id": "call_direct", "id": "fc_direct", "status": "completed", "arguments": `{"plan":[{"step":"Inspect","status":"pending"}]}`}
		wire := excelFrame(t, earlyParityStart(native, 0)) + excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": native}) + excelFrame(t, earlyParityCompleted(native))
		body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), excelTestCatalog(map[string]string{"update_plan": "function"}), t.Name()+string(protocol), time.Hour, false, excelToolOptions{Protocol: protocol, parallel: true})
		_, _ = io.ReadAll(body)
		<-body.done
		_ = body.Close()
		terminal, _, _, err := body.state.snapshot()
		if err != nil || terminal != "response.completed" {
			t.Fatalf("direct native changed for %s: %v", protocol, err)
		}
	}
}

func TestExcelToolCodecRepairHistoryUsesHistoryNonce(t *testing.T) {
	raw := excelCodecRequest()
	prepared, err := prepareExcelTools(raw)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(raw)
	normalized, err := normalizeExcelResponsesBodyPrepared(context.Background(), excelTestAccount(), body, nil, true, prepared)
	if err != nil {
		t.Fatal(err)
	}
	history, err := excelSummarizeRepairHistory(normalized, prepared.catalog, prepared.options)
	if err != nil || history.count != 2 {
		t.Fatalf("history=%#v err=%v", history, err)
	}
}
