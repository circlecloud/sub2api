//go:build unit && slow

package service

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSlowExcelJSONRawReferencesByteChunks(t *testing.T) {
	text := strings.Repeat("雪😀\\\"\n", 8192)
	outer := excelJSONRawTestOuter("excel2api.probe.json/function/tool/code/a/b/c/d", "C", `{}`, []any{text, "", "third", "fourth"})
	wire, err := json.Marshal(outer)
	if err != nil {
		t.Fatal(err)
	}
	parser := newExcelTransportParserWithOptions(excelJSONRawParserTestOptions("tool", "code", "a", "b", "c", "d"))
	var got strings.Builder
	for index := range wire {
		parser.feed(string(wire[index : index+1]))
		for _, event := range parser.drainEvents() {
			if event.kind == "error" {
				t.Fatal(event.err)
			}
			if event.kind == "delta" {
				got.WriteString(event.text)
			}
		}
	}
	parser.finish()
	want, err := excelRAWClientArguments(map[string]any{"code": "C", "a": text, "b": "", "c": "third", "d": "fourth"}, []string{"code", "a", "b", "c", "d"})
	if err != nil || parser.failed || got.String() != want {
		t.Fatalf("byte references changed payload: failed=%t err=%v", parser.failed, err)
	}
	if parser.outer.scanned != len(wire) || parser.outer.fragmentScanned > 4*len(wire) {
		t.Fatalf("references re-scanned input: wire=%d scanned=%d fragment=%d", len(wire), parser.outer.scanned, parser.outer.fragmentScanned)
	}
}

func TestSlowExcelToolCodecReconstructedBudgets(t *testing.T) {
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolRAW, ExcelToolProtocolJSON, ExcelToolProtocolJSONRaw} {
		for _, kind := range []string{"function", "custom"} {
			for _, name := range []string{"exact_ascii", "over_ascii", "exact_html", "over_line_separator"} {
				t.Run(string(protocol)+"/"+kind+"/"+name, func(t *testing.T) {
					overhead := len(`{"code":""}`)
					if kind == "custom" {
						overhead = len(`{"input":""}`)
					}
					room := excelToolClientMaxBytes - overhead
					var text string
					valid := true
					switch name {
					case "exact_ascii":
						text = strings.Repeat("x", room)
					case "over_ascii":
						text, valid = strings.Repeat("x", room+1), false
					case "exact_html":
						text = strings.Repeat("<", room/6) + strings.Repeat("x", room%6)
					case "over_line_separator":
						text, valid = strings.Repeat("\u2028", room/6)+strings.Repeat("x", room%6+1), false
					}
					runExcelToolCodecReconstructedBudget(t, protocol, kind, text, valid)
				})
			}
		}
	}
	t.Run("oversized_outer_parser", func(t *testing.T) {
		parser := newExcelTransportParserWithOptions(excelToolOptions{Protocol: ExcelToolProtocolJSONRaw})
		parser.feed(strings.Repeat(" ", excelToolOuterMaxBytes+1))
		if !parser.failed {
			t.Fatal("oversized outer wire accepted")
		}
	})
}
