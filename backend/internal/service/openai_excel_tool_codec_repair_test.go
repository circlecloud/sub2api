//go:build unit

package service

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestExcelToolCodecRepairCandidateStreamsAtOriginalSlot(t *testing.T) {
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolRAW, ExcelToolProtocolJSON} {
		t.Run(string(protocol), func(t *testing.T) {
			nonce := strings.Repeat("1", 32)
			kind := "function"
			var payload any = map[string]any{"value": `prefix\qrepair_tail`}
			if protocol == ExcelToolProtocolRAW {
				kind = "custom"
				payload = "opaque_prefix_repair_tail"
			}
			valid, err := excelEncodeToolOuter(protocol, nonce, "tool", kind, payload)
			if err != nil {
				t.Fatal(err)
			}
			var broken map[string]any
			if err := decodeExcelToolJSON([]byte(valid), &broken); err != nil {
				t.Fatal(err)
			}
			if protocol == ExcelToolProtocolRAW {
				broken["extended_summary"] = "[]"
			} else {
				arguments, _ := json.Marshal(payload)
				quoted, _ := json.Marshal(string(arguments))
				broken["code"] = `{"name":"tool","arguments":` + string(quoted) + `}`
			}
			invalid, _ := json.Marshal(broken)
			original := map[string]any{"type": "function_call", "name": "run_officejs", "id": "fc_original", "call_id": "call_original", "status": "completed", "arguments": string(invalid)}
			corrected := cloneExcelObject(original)
			corrected["id"], corrected["call_id"], corrected["arguments"] = "fc_corrected", "call_corrected", valid
			message := map[string]any{"type": "message", "id": "msg_original", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": "Original commentary"}}}
			source := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{message, original})})
			prepared, _ := json.Marshal(map[string]any{"model": "selected-model", "metadata": map[string]any{"task_id": "task_test", "turn_id": "turn_test", "agent_iteration": "1"}, "input": []any{}})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			release := make(chan struct{})
			defer func() {
				select {
				case <-release:
				default:
					close(release)
				}
			}()
			settings := defaultOpenAIExcelSettings()
			settings.ProtocolRepairEnabled = true
			var repairs atomic.Int32
			runtime := &excelStreamRuntime{settings: settings, preparedBody: func() []byte { return prepared }, protocolRepair: func(requestCtx context.Context, _ []byte) (io.ReadCloser, error) {
				repairs.Add(1)
				reader, writer := io.Pipe()
				go func() {
					defer writer.Close()
					split := strings.Index(valid, "repair_tail")
					if _, err := io.WriteString(writer, excelFrame(t, earlyParityStart(corrected, 0))+excelFrame(t, earlyParityDelta(corrected, 0, valid[:split]))); err != nil {
						return
					}
					select {
					case <-release:
					case <-requestCtx.Done():
						return
					}
					_, _ = io.WriteString(writer, excelFrame(t, earlyParityDelta(corrected, 0, valid[split:]))+excelFixtureProtocolDoneFrames(t, corrected, 0)+excelFrame(t, earlyParityCompleted(corrected)))
				}()
				return reader, nil
			}}
			body := newExcelStreamBodyWithOptions(ctx, io.NopCloser(strings.NewReader(source)), excelTestCatalog(map[string]string{"tool": kind}), t.Name(), time.Hour, false, excelToolOptions{Protocol: protocol, RequestNonce: nonce, parallel: true, runtime: runtime})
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
			identity, delta := false, false
			deadline := time.NewTimer(2 * time.Second)
			defer deadline.Stop()
			for !identity || !delta {
				select {
				case event, ok := <-events:
					if !ok {
						t.Fatal("correction ended before its prefix")
					}
					typ, _ := event["type"].(string)
					if typ == "response.output_item.added" {
						identity = true
						if excelNumber(event["output_index"]) != 1 {
							t.Fatal("correction preview changed original slot")
						}
					}
					if strings.HasSuffix(typ, ".delta") && (strings.Contains(typ, "arguments") || strings.Contains(typ, "input")) {
						delta = true
					}
					if strings.HasSuffix(typ, ".done") || typ == "response.completed" {
						t.Fatal("correction completed before terminal")
					}
				case <-deadline.C:
					t.Fatal("correction prefix was buffered until terminal")
				}
			}
			close(release)
			completed := false
			for event := range events {
				if event["type"] == "response.completed" {
					completed = true
				}
			}
			<-body.done
			terminal, response, _, err := body.state.snapshot()
			if err != nil || terminal != "response.completed" || !completed || repairs.Load() != 1 {
				t.Fatalf("correction failed: %s %v repairs=%d", terminal, err, repairs.Load())
			}
			output := response["output"].([]any)
			if len(output) != 2 || output[0].(map[string]any)["id"] != "msg_original" || output[1].(map[string]any)["call_id"] != "call_corrected" {
				t.Fatal("correction changed final item association")
			}
		})
	}
}

func TestExcelToolCodecRepairPublicationBoundary(t *testing.T) {
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolRAW, ExcelToolProtocolJSON} {
		for _, prefix := range []bool{false, true} {
			name := string(protocol) + "/snapshot"
			if prefix {
				name = string(protocol) + "/prefix"
			}
			t.Run(name, func(t *testing.T) {
				nonce := strings.Repeat("1", 32)
				kind := "function"
				var payload any = map[string]any{"value": `prefix\q`}
				if protocol == ExcelToolProtocolRAW {
					kind = "custom"
					payload = "opaque original\ninput"
				}
				encoded, err := excelEncodeToolOuter(protocol, nonce, "tool", kind, payload)
				if err != nil {
					t.Fatal(err)
				}
				var broken map[string]any
				if err := decodeExcelToolJSON([]byte(encoded), &broken); err != nil {
					t.Fatal(err)
				}
				if protocol == ExcelToolProtocolRAW {
					broken["extended_summary"] = "[]"
				} else {
					arguments, _ := json.Marshal(payload)
					quoted, _ := json.Marshal(string(arguments))
					broken["code"] = `{"name":"tool","arguments":` + string(quoted) + `}`
				}
				bad, _ := json.Marshal(broken)
				native := map[string]any{"type": "function_call", "name": "run_officejs", "id": "fc_repair_boundary", "call_id": "call_repair_boundary", "status": "completed", "arguments": string(bad)}
				corrected := cloneExcelObject(native)
				corrected["id"], corrected["call_id"], corrected["arguments"] = "fc_corrected", "call_corrected", encoded
				source := ""
				if prefix {
					source = excelFrame(t, earlyParityStart(native, 0)) + excelFrame(t, earlyParityDelta(native, 0, string(bad))) + excelFixtureProtocolDoneFrames(t, native, 0)
				}
				source += excelFrame(t, earlyParityCompleted(native))
				prepared, _ := json.Marshal(map[string]any{"model": "selected-model", "metadata": map[string]any{"task_id": "task_test", "turn_id": "turn_test", "agent_iteration": "1"}, "input": []any{map[string]any{"type": "message", "role": "developer", "content": []any{map[string]any{"type": "input_text", "text": "Selected " + string(protocol) + " client transport."}}}}})
				if protocol == ExcelToolProtocolRAW {
					prepared, _ = json.Marshal(map[string]any{"model": "selected-model", "metadata": map[string]any{"task_id": "task_test", "turn_id": "turn_test", "agent_iteration": "1"}, "input": []any{map[string]any{"type": "message", "role": "developer", "content": []any{map[string]any{"type": "input_text", "text": excelRAWRuntimePrefix + nonce + "; separator=" + excelRAWDelimiter(nonce)}}}}})
				}
				settings := defaultOpenAIExcelSettings()
				settings.ProtocolRepairEnabled = true
				var repairs atomic.Int32
				runtime := &excelStreamRuntime{settings: settings, preparedBody: func() []byte { return prepared }, protocolRepair: func(_ context.Context, body []byte) (io.ReadCloser, error) {
					repairs.Add(1)
					if protocol == ExcelToolProtocolRAW && !strings.Contains(string(body), nonce) {
						t.Error("repair lost request nonce")
					}
					return io.NopCloser(strings.NewReader(excelFrame(t, earlyParityCompleted(corrected)))), nil
				}}
				body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(source)), excelTestCatalog(map[string]string{"tool": kind}), t.Name(), time.Hour, false, excelToolOptions{Protocol: protocol, RequestNonce: nonce, parallel: true, runtime: runtime})
				defer body.Close()
				wire, _ := io.ReadAll(body)
				<-body.done
				terminal, response, _, streamErr := body.state.snapshot()
				if prefix {
					if repairs.Load() != 0 || terminal == "response.completed" || streamErr == nil {
						t.Fatalf("published prefix was repaired: calls=%d terminal=%s err=%v", repairs.Load(), terminal, streamErr)
					}
					if !strings.Contains(string(wire), "response.output_item.added") || strings.Contains(string(wire), "response.output_item.done") || strings.Contains(string(wire), "response.function_call_arguments.done") || strings.Contains(string(wire), "response.custom_tool_call_input.done") {
						t.Fatalf("invalid published lifecycle: %s", wire)
					}
					if response["retryable"] != false {
						t.Fatal("published prefix remained replayable")
					}
				} else {
					if repairs.Load() != 1 || terminal != "response.completed" || streamErr != nil {
						t.Fatalf("unpublished operation was not repaired: calls=%d terminal=%s err=%v", repairs.Load(), terminal, streamErr)
					}
					output := response["output"].([]any)
					call := output[0].(map[string]any)
					if kind == "custom" {
						if call["input"] != payload {
							t.Fatal("custom repair changed input")
						}
					} else {
						var arguments any
						if err := decodeExcelToolJSON([]byte(call["arguments"].(string)), &arguments); err != nil {
							t.Fatal(err)
						}
						if arguments.(map[string]any)["value"] != payload.(map[string]any)["value"] {
							t.Fatal("function repair changed arguments")
						}
					}
				}
			})
		}
	}
}

func excelCodecRepairEvents(reader io.Reader) <-chan map[string]any {
	events := make(chan map[string]any, 256)
	go func() {
		defer close(events)
		scanner := bufio.NewScanner(reader)
		for scanner.Scan() {
			if line := scanner.Text(); strings.HasPrefix(line, "data: ") {
				var event map[string]any
				if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event) == nil {
					events <- event
				}
			}
		}
	}()
	return events
}

func TestExcelToolCodecRepairLeadingOutputAndLifecycle(t *testing.T) {
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolRAW, ExcelToolProtocolJSON} {
		for _, privateType := range []string{"message", "reasoning"} {
			for _, deferPreview := range []bool{false, true} {
				name := string(protocol) + "/" + privateType
				if deferPreview {
					name += "/deferred"
				}
				t.Run(name, func(t *testing.T) {
					nonce := strings.Repeat("1", 32)
					encoded, err := excelEncodeToolOuter(protocol, nonce, "lookup", "function", map[string]any{"value": "prefix_remaining"})
					if err != nil {
						t.Fatal(err)
					}
					native := map[string]any{"type": "function_call", "name": "run_officejs", "id": "fc_leading", "call_id": "call_leading", "status": "completed", "arguments": encoded}
					private := map[string]any{"type": privateType, "id": "private_item", "status": "completed"}
					if privateType == "message" {
						private["role"] = "assistant"
						private["content"] = []any{map[string]any{"type": "output_text", "text": "Private commentary"}}
					} else {
						private["summary"] = []any{map[string]any{"type": "summary_text", "text": "Private reasoning"}}
					}
					added := cloneExcelObject(private)
					added["status"] = "in_progress"
					ctx, cancel := context.WithCancel(context.Background())
					defer cancel()
					release := make(chan struct{})
					defer func() {
						select {
						case <-release:
						default:
							close(release)
						}
					}()
					reader, writer := io.Pipe()
					split := strings.Index(encoded, "remaining")
					if deferPreview {
						split = len(encoded)
					}
					go func() {
						defer writer.Close()
						first := excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": added}) + excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": private}) + excelFrame(t, earlyParityStart(native, 1)) + excelFrame(t, earlyParityDelta(native, 1, encoded[:split]))
						if _, err := io.WriteString(writer, first); err != nil {
							return
						}
						select {
						case <-release:
						case <-ctx.Done():
							return
						}
						tail := ""
						if split < len(encoded) {
							tail = excelFrame(t, earlyParityDelta(native, 1, encoded[split:]))
						}
						_, _ = io.WriteString(writer, tail+excelFixtureProtocolDoneFrames(t, native, 1)+excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{private, native})}))
					}()
					settings := defaultOpenAIExcelSettings()
					settings.ProtocolRepairEnabled = true
					runtime := &excelStreamRuntime{settings: settings}
					body := newExcelStreamBodyWithOptions(ctx, reader, excelTestCatalog(map[string]string{"lookup": "function"}), t.Name(), time.Hour, false, excelToolOptions{Protocol: protocol, RequestNonce: nonce, parallel: true, deferToolPreviews: deferPreview, runtime: runtime})
					defer body.Close()
					events := excelCodecRepairEvents(body)
					counts := map[string]int{}
					identity, delta := false, false
					deadline := time.NewTimer(2 * time.Second)
					defer deadline.Stop()
					for !identity || !delta {
						select {
						case event, ok := <-events:
							if !ok {
								t.Fatal("stream ended before its prefix")
							}
							typ, _ := event["type"].(string)
							counts[typ]++
							if counts["response.created"] != 1 && typ != "response.created" {
								t.Fatal("tool prefix lacked created")
							}
							if typ == "response.output_item.added" {
								identity = true
								if excelNumber(event["output_index"]) != 1 || counts["response.in_progress"] != 1 {
									t.Fatal("private output changed tool slot or lifecycle")
								}
							}
							if typ == "response.function_call_arguments.delta" {
								delta = true
							}
							if strings.HasSuffix(typ, ".done") || typ == "response.completed" || typ == "response.output_text.delta" || typ == "response.reasoning_summary_text.delta" {
								t.Fatal("private output or completion preceded validated terminal")
							}
						case <-deadline.C:
							t.Fatal("leading private output buffered tool prefix")
						}
					}
					close(release)
					for event := range events {
						typ, _ := event["type"].(string)
						counts[typ]++
					}
					<-body.done
					terminal, _, _, err := body.state.snapshot()
					if err != nil || terminal != "response.completed" || counts["response.created"] != 1 || counts["response.in_progress"] != 1 {
						t.Fatalf("invalid lifecycle: terminal=%s err=%v counts=%v", terminal, err, counts)
					}
				})
			}
		}
	}
}

func TestExcelToolCodecRepairCandidateOutOfOrderSlots(t *testing.T) {
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolRAW, ExcelToolProtocolJSON} {
		t.Run(string(protocol), func(t *testing.T) {
			nonce := strings.Repeat("1", 32)
			kind := "function"
			if protocol == ExcelToolProtocolRAW {
				kind = "custom"
			}
			var original, corrected []any
			originalPrivate := map[string]any{"type": "message", "id": "msg_original", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": "Original commentary"}}}
			original = append(original, originalPrivate)
			candidatePrivate := map[string]any{"type": "reasoning", "id": "rs_candidate", "status": "completed", "summary": []any{map[string]any{"type": "summary_text", "text": "Candidate reasoning"}}}
			corrected = append(corrected, candidatePrivate)
			wires := make([]string, 2)
			for index, name := range []string{"first", "second"} {
				var payload any = map[string]any{"value": name + "_remaining"}
				if kind == "custom" {
					payload = name + "_remaining"
				}
				wire, err := excelEncodeToolOuter(protocol, nonce, name, kind, payload)
				if err != nil {
					t.Fatal(err)
				}
				wires[index] = wire
				var invalid map[string]any
				if err := decodeExcelToolJSON([]byte(wire), &invalid); err != nil {
					t.Fatal(err)
				}
				if protocol == ExcelToolProtocolRAW {
					invalid["extended_summary"] = "[]"
				} else {
					arguments, _ := json.Marshal(payload)
					quoted, _ := json.Marshal(string(arguments))
					invalid["code"] = `{"name":"` + name + `","arguments":` + string(quoted) + `}`
				}
				bad, _ := json.Marshal(invalid)
				if index == 1 {
					between := cloneExcelObject(originalPrivate)
					between["id"] = "msg_between"
					original = append(original, between)
				}
				original = append(original, map[string]any{"type": "function_call", "name": "run_officejs", "id": "fc_original_" + name, "call_id": "call_original_" + name, "status": "completed", "arguments": string(bad)})
				corrected = append(corrected, map[string]any{"type": "function_call", "name": "run_officejs", "id": "fc_corrected_" + name, "call_id": "call_corrected_" + name, "status": "completed", "arguments": wire})
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			release := make(chan struct{})
			defer func() {
				select {
				case <-release:
				default:
					close(release)
				}
			}()
			prepared, _ := json.Marshal(map[string]any{"model": "selected-model", "metadata": map[string]any{"task_id": "task_test", "turn_id": "turn_test", "agent_iteration": "1"}, "input": []any{}})
			settings := defaultOpenAIExcelSettings()
			settings.ProtocolRepairEnabled = true
			var repairs atomic.Int32
			runtime := &excelStreamRuntime{settings: settings, preparedBody: func() []byte { return prepared }, protocolRepair: func(requestCtx context.Context, _ []byte) (io.ReadCloser, error) {
				repairs.Add(1)
				reader, writer := io.Pipe()
				go func() {
					defer writer.Close()
					a, b := corrected[1].(map[string]any), corrected[2].(map[string]any)
					splitA, splitB := strings.Index(wires[0], "remaining"), strings.Index(wires[1], "remaining")
					privateAdded := cloneExcelObject(candidatePrivate)
					privateAdded["status"] = "in_progress"
					first := excelFrame(t, earlyParityStart(b, 2)) + excelFrame(t, earlyParityDelta(b, 2, wires[1][:splitB])) + excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": privateAdded}) + excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": candidatePrivate}) + excelFrame(t, earlyParityStart(a, 1)) + excelFrame(t, earlyParityDelta(a, 1, wires[0][:splitA]))
					if _, err := io.WriteString(writer, first); err != nil {
						return
					}
					select {
					case <-release:
					case <-requestCtx.Done():
						return
					}
					_, _ = io.WriteString(writer, excelFrame(t, earlyParityDelta(b, 2, wires[1][splitB:]))+excelFixtureProtocolDoneFrames(t, b, 2)+excelFrame(t, earlyParityDelta(a, 1, wires[0][splitA:]))+excelFixtureProtocolDoneFrames(t, a, 1)+excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse(corrected)}))
				}()
				return reader, nil
			}}
			source := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse(original)})
			body := newExcelStreamBodyWithOptions(ctx, io.NopCloser(strings.NewReader(source)), excelTestCatalog(map[string]string{"first": kind, "second": kind}), t.Name(), time.Hour, false, excelToolOptions{Protocol: protocol, RequestNonce: nonce, parallel: true, runtime: runtime})
			defer body.Close()
			events := excelCodecRepairEvents(body)
			identities, deltas := map[int]bool{}, map[int]bool{}
			counts := map[string]int{}
			deadline := time.NewTimer(2 * time.Second)
			defer deadline.Stop()
			for len(identities) < 2 || len(deltas) < 2 {
				select {
				case event, ok := <-events:
					if !ok {
						t.Fatal("repair ended before both tool prefixes")
					}
					typ, _ := event["type"].(string)
					counts[typ]++
					index := int(excelNumber(event["output_index"]))
					if typ == "response.output_item.added" {
						item, _ := event["item"].(map[string]any)
						expected := map[int]string{1: "first", 3: "second"}[index]
						if expected == "" || item["name"] != expected || item["call_id"] != "call_corrected_"+expected {
							t.Fatalf("candidate mapped by arrival order: %v", event)
						}
						identities[index] = true
					}
					if typ == "response.function_call_arguments.delta" || typ == "response.custom_tool_call_input.delta" {
						deltas[index] = true
					}
					if strings.HasSuffix(typ, ".done") || typ == "response.completed" {
						t.Fatal("candidate completed before validated terminal")
					}
				case <-deadline.C:
					t.Fatal("out-of-order candidate prefixes were buffered")
				}
			}
			close(release)
			for event := range events {
				typ, _ := event["type"].(string)
				counts[typ]++
			}
			<-body.done
			terminal, response, _, err := body.state.snapshot()
			if err != nil || terminal != "response.completed" || repairs.Load() != 1 || counts["response.created"] != 1 || counts["response.in_progress"] != 1 {
				t.Fatalf("out-of-order repair failed: %s %v repairs=%d counts=%v", terminal, err, repairs.Load(), counts)
			}
			output := response["output"].([]any)
			if len(output) != 4 || output[0].(map[string]any)["id"] != "msg_original" || output[1].(map[string]any)["call_id"] != "call_corrected_first" || output[2].(map[string]any)["id"] != "msg_between" || output[3].(map[string]any)["call_id"] != "call_corrected_second" {
				t.Fatalf("repair changed original slots: %v", output)
			}
		})
	}
}
