//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func excelToolNumericWire(t *testing.T, protocol ExcelToolProtocol, layer, token string) (string, string) {
	t.Helper()
	arguments := `{ "nested" : [{"number":` + token + `}] }`
	outer := excelToolOuter{Summary: "Call the declared client tool.", ExtendedSummary: "Preserve the client payload.", References: []any{}}
	switch protocol {
	case ExcelToolProtocolRAW:
		outer.Summary = excelRAWMarkerPrefix + "function/" + strings.Repeat("a", 32) + "/tool"
		outer.ExtendedSummary = arguments
	case ExcelToolProtocolJSON:
		outer.Code = `{"name":"tool","arguments":` + arguments + `}`
	case ExcelToolProtocolJSONRaw:
		outer.Summary = excelJSONRawMarkerPrefix + "function/tool"
		outer.ExtendedSummary = arguments
	}
	if layer != "payload" {
		arguments = `{}`
		if protocol == ExcelToolProtocolJSON {
			outer.Code = `{"name":"tool","arguments":{}}`
		} else {
			outer.ExtendedSummary = `{}`
		}
		outer.References = []any{json.Number(token)}
		if layer == "nested_references" {
			outer.References = []any{map[string]any{"nested": []any{json.Number(token)}}}
		}
	}
	wire, err := json.Marshal(outer)
	if err != nil {
		t.Fatal(err)
	}
	return string(wire), arguments
}

func TestExcelToolCodecNumericWireContract(t *testing.T) {
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolRAW, ExcelToolProtocolJSON, ExcelToolProtocolJSONRaw} {
		layers := []string{"payload"}
		if protocol != ExcelToolProtocolJSONRaw {
			layers = append(layers, "references", "nested_references")
		}
		for _, layer := range layers {
			for _, test := range []struct {
				token string
				valid bool
			}{
				{"0.1", true}, {"1e-3", true}, {"1.2300e2", true}, {"0e-999", true}, {"-0.0", true},
				{"5e-324", true}, {"1.7976931348623157e308", true}, {"9007199254740993", true},
				{"1e400", false}, {"1.00000000000000001", false}, {"9007199254740993.0", false}, {"1e-999", false},
			} {
				t.Run(string(protocol)+"/"+layer+"/"+test.token, func(t *testing.T) {
					wire, arguments := excelToolNumericWire(t, protocol, layer, test.token)
					native := map[string]any{"type": "function_call", "name": "run_officejs", "id": "fc_numeric", "call_id": "call_numeric", "arguments": wire, "status": "completed"}
					catalog := excelTestCatalog(map[string]string{"tool": "function"})
					opts := excelToolOptions{Protocol: protocol}
					calls, _, err := decodeExcelToolBatch(native, catalog, opts)
					if test.valid != (err == nil) {
						t.Fatalf("numeric decoder validity=%v: %v", test.valid, err)
					}
					if !test.valid {
						var local excelToolValidationError
						if !errors.As(err, &local) || local.kind != "tool_decode_error" {
							t.Fatalf("numeric wire error lost private decode classification: %v", err)
						}
					}
					if test.valid && protocol == ExcelToolProtocolJSON && calls[0]["arguments"] != arguments {
						t.Fatal("valid numeric object tokens were rewritten")
					}
					parser := newExcelTransportParserWithOptions(opts)
					for _, b := range []byte(wire) {
						parser.feed(string([]byte{b}))
						parser.drainEvents()
					}
					parser.finish()
					if test.valid == parser.failed {
						t.Fatalf("byte-split numeric validity=%v failed=%v", test.valid, parser.failed)
					}
					for _, terminalOnly := range []bool{false, true} {
						source := ""
						if !terminalOnly {
							source = excelFrame(t, earlyParityStart(native, 0)) + excelFrame(t, earlyParityDelta(native, 0, wire)) + excelCodecDoneFrames(t, native, 0)
						}
						source += excelFrame(t, earlyParityCompleted(native))
						body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(source)), catalog, t.Name(), time.Hour, false, opts)
						public, _ := io.ReadAll(body)
						<-body.done
						terminal, _, _, streamErr := body.state.snapshot()
						_ = body.Close()
						if test.valid != (terminal == "response.completed" && streamErr == nil) {
							t.Fatalf("numeric stream validity=%v terminalOnly=%v terminal=%s: %v", test.valid, terminalOnly, terminal, streamErr)
						}
						if !test.valid && strings.Contains(string(public), "response.function_call_arguments.done") {
							t.Fatal("invalid numeric wire published a successful done")
						}
					}
				})
			}
		}
	}
}

func TestExcelToolCodecNumericHistoryContract(t *testing.T) {
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolRAW, ExcelToolProtocolJSON, ExcelToolProtocolJSONRaw} {
		for _, test := range []struct {
			token string
			valid bool
		}{
			{"0.1", true}, {"0e-999", true}, {"9007199254740993", true},
			{"1e400", false}, {"1.00000000000000001", false}, {"1e-999", false},
		} {
			t.Run(string(protocol)+"/"+test.token, func(t *testing.T) {
				item := map[string]any{"type": "function_call", "name": "tool", "call_id": "call_numeric_history", "arguments": `{"nested":[{"number":` + test.token + `}]}`}
				_, _, _, err := excelRebuildHistoryCallPrepared(item, t.Name(), &excelPreparedTools{Protocol: protocol})
				if test.valid != (err == nil) {
					t.Fatalf("numeric history validity=%v: %v", test.valid, err)
				}
			})
		}
	}
}
