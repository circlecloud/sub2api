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
