package service

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestExcelInnerJSONRepairGoldenEverySplit(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{`\x`, `\\x`}, {`\q`, `\\q`}, {`\(`, `\\(`},
		{`C:\work\project`, `C:\\work\\project`},
		{`\u`, `\\u`}, {`\u0`, `\\u0`}, {`\u12`, `\\u12`}, {`\u123`, `\\u123`},
		{`\u12Z4`, `\\u12Z4`}, {`\u12345`, `\u12345`},
		{`\u12\q`, `\\u12\\q`}, {`\u12\"quoted`, `\\u12\"quoted`},
		{`\u12\\next`, `\\u12\\next`},
		{`\uD83D\uDE00`, `\uD83D\uDE00`}, {`\uD83D`, `\uD83D`}, {`\uDE00`, `\uDE00`},
		{`\u4e2d`, `\u4e2d`}, {`你好😀`, `你好😀`},
		{`\\n \\u1234 \\path`, `\\n \\u1234 \\path`},
		{`\" \\ \/ \b \f \n \r \t`, `\" \\ \/ \b \f \n \r \t`},
	} {
		t.Run(fmt.Sprintf("%x", []byte(tc.input)), func(t *testing.T) {
			text := "{\r\n \"text\": \"prefix " + tc.input + `", "number": -0.00e+02, "large":9007199254740993 }` + "\t"
			want := "{\r\n \"text\": \"prefix " + tc.want + `", "number": -0.00e+02, "large":9007199254740993 }` + "\t"
			require.Equal(t, want, excelRepairJSONBackslashes(text))
			for cut := 0; cut <= len(text); cut++ {
				var repair excelJSONBackslashRepair
				first := repair.feed(text[:cut])
				require.LessOrEqual(t, len(repair.pending), 5)
				second := repair.feed(text[cut:])
				require.LessOrEqual(t, len(repair.pending), 5)
				require.Equal(t, want, first+second+repair.finish(), "split %d", cut)
				require.Equal(t, len(text), repair.scanned)
			}
			var repair excelJSONBackslashRepair
			var output strings.Builder
			for i := range len(text) {
				output.WriteString(repair.feed(text[i : i+1]))
				require.LessOrEqual(t, len(repair.pending), 5)
			}
			output.WriteString(repair.finish())
			require.Empty(t, repair.finish(), "finish must flush at most once")
			require.Equal(t, want, output.String())
			decoded, err := decodeExcelTransportCode(text)
			if tc.input == `\uD83D` || tc.input == `\uDE00` {
				// Repair leaves lone surrogates untouched; strict tool JSON rejects them.
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			var expected any
			require.NoError(t, decodeExcelToolJSON([]byte(want), &expected))
			require.Equal(t, expected, decoded)
			require.Equal(t, json.Number("9007199254740993"), decoded.(map[string]any)["large"])
			require.Equal(t, json.Number("-0.00e+02"), decoded.(map[string]any)["number"])
		})
	}
}

func TestExcelInnerJSONRepairLeavesInvalidSyntax(t *testing.T) {
	for _, suffix := range []string{"", `\`, `\u`, `\u1`, `\u12`, `\u123`, `\u1234`} {
		text := `{"name":"lookup","arguments":{"q":"open` + suffix
		var repair excelJSONBackslashRepair
		var output strings.Builder
		for i := range len(text) {
			output.WriteString(repair.feed(text[i : i+1]))
		}
		output.WriteString(repair.finish())
		require.Equal(t, excelRepairJSONBackslashes(text), output.String())
		require.False(t, json.Valid([]byte(output.String())))
		_, err := decodeExcelTransportCode(text)
		require.Error(t, err, suffix)
	}
	for _, control := range []string{"\n", "\r", "\t", "\x00"} {
		for _, prefix := range []string{"", `\x`, `\u12`} {
			text := `{"name":"lookup","arguments":{"q":"left` + prefix + control + `right"}}`
			require.Contains(t, excelRepairJSONBackslashes(text), control)
			_, err := decodeExcelTransportCode(text)
			require.Error(t, err)
		}
	}
	// A backslash outside a string is never repaired.
	require.Equal(t, `\{"q":1}`, excelRepairJSONBackslashes(`\{"q":1}`))
}

func TestExcelInnerJSONMalformedPayloadNeverCommits(t *testing.T) {
	bad := []string{`{"name":"lookup","arguments":{"q":"bad\x"}}`, `{"name":"lookup","arguments":{"q":"old","q":"new"}}`, `{"name":"lookup","arguments":{"q":"open`}
	for _, control := range []string{"\n", "\r", "\t", "\x00"} {
		bad = append(bad, `{"name":"lookup","arguments":{"q":"left`+control+`right"}}`)
	}
	for index, inner := range bad {
		for _, size := range []int{1, 4096} {
			t.Run(fmt.Sprintf("%d/%d", index, size), func(t *testing.T) {
				native := earlyParityNative(earlyParityJSONArguments(t, inner))
				events, body, err := excelJSONStreamRun(t, native, size, nil)
				require.Error(t, err)
				assertExcelInnerFailedPrefix(t, events, 0)
				_, _, _, stateErr := body.state.snapshot()
				require.Error(t, stateErr)
				_, cached := excelToolReplay.get(t.Name()+fmt.Sprint(size), native["call_id"].(string))
				require.False(t, cached)
			})
		}
	}
}

func TestExcelInnerJSONOuterAndDirectRemainStrict(t *testing.T) {
	valid := `{"name":"lookup","arguments":{"q":"valid"}}`
	outer := earlyParityJSONArguments(t, valid)
	for _, tc := range []struct {
		name   string
		native map[string]any
	}{
		{"outer_invalid_escape", earlyParityNative(outer[:len(outer)-1] + `,"note":"bad\x"}`)},
		{"outer_duplicate_code", earlyParityNative(outer[:len(outer)-1] + `,"code":"{}"}`)},
		{"direct_invalid_escape", map[string]any{"type": "function_call", "name": "lookup", "id": "fc_direct", "call_id": "call_direct", "status": "completed", "arguments": `{"q":"bad\x"}`}},
		{"string_arguments_strict", earlyParityNative(string(excelJSON(t, map[string]any{"code": map[string]any{"name": "lookup", "arguments": `{"q":"bad\x"}`}})))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events, _, err := excelJSONStreamRun(t, tc.native, 1, nil)
			require.Error(t, err)
			assertExcelInnerFailedPrefix(t, events, 0)
			_, cached := excelToolReplay.get(t.Name()+"1", tc.native["call_id"].(string))
			require.False(t, cached)
		})
	}
}

func assertExcelInnerFailedPrefix(t *testing.T, events []map[string]any, wantDone int) {
	t.Helper()
	done := 0
	for _, event := range events {
		require.NotEqual(t, "response.completed", event["type"])
		if event["type"] == "response.output_item.done" {
			item, _ := event["item"].(map[string]any)
			if item["type"] == "function_call" || item["type"] == "custom_tool_call" {
				done++
			}
		}
	}
	require.Equal(t, wantDone, done, "only the fully validated prefix may complete")
}

func TestExcelInnerJSONDepthLimit(t *testing.T) {
	p := newExcelTransportParserWithOptions(excelToolOptions{Protocol: ExcelToolProtocolJSON})
	p.inner.feed(`{"name":"lookup","arguments":{"q":` + strings.Repeat("[", 128))
	require.True(t, p.inner.invalid)
	require.True(t, p.failed)
	for _, event := range p.drainEvents() {
		require.NotEqual(t, "member_done", event.kind)
	}
}

func TestExcelInnerJSONMemberFinishScansOnlyNewBytes(t *testing.T) {
	inner := `{"name":"lookup","arguments":{"q":"x"}}`
	raw := earlyParityJSONArguments(t, inner)
	p := newExcelTransportParserWithOptions(excelToolOptions{Protocol: ExcelToolProtocolJSON})
	for i := range len(raw) {
		p.feed(raw[i : i+1])
	}
	p.finish()
	p.finish()
	require.Equal(t, len(raw), p.outer.scanned)
	require.Equal(t, len(inner), p.inner.scanned)
	var kinds []string
	for _, event := range p.drainEvents() {
		if event.kind != "delta" {
			kinds = append(kinds, event.kind)
		}
	}
	require.Equal(t, []string{"name", "member_done", "width"}, kinds)
	require.Empty(t, p.drainEvents())
}

func TestExcelInnerJSONFragmentUTF8LinearAndComplete(t *testing.T) {
	for _, size := range []int{1, 10000} {
		p := newExcelTransportParserWithOptions(excelToolOptions{Protocol: ExcelToolProtocolJSON})
		prefix := strings.Repeat("a", 2048)
		inner := `{"name":"patch","input":"` + prefix + string([]byte{0xff}) + strings.Repeat("b", 2048) + `"}`
		for at := 0; at < len(inner); at += size {
			p.inner.feed(inner[at:min(at+size, len(inner))])
		}
		require.True(t, p.inner.invalid)
		require.True(t, p.failed)
		require.Zero(t, p.inner.fragment.Len())
		require.LessOrEqual(t, p.inner.fragmentScanned, len(prefix)+1)
		var received strings.Builder
		for _, event := range p.drainEvents() {
			require.NotEqual(t, "member_done", event.kind)
			if event.kind == "delta" {
				received.WriteString(event.text)
			}
		}
		require.Equal(t, prefix, received.String())
	}
	for index, inner := range []string{
		`{"name":"patch","input":"` + string([]byte{0xf0, 0x9f}) + `"}`,
		`{"name":"patch","input":"` + string([]byte{0xf0, 0x9f}),
	} {
		p := newExcelTransportParserWithOptions(excelToolOptions{Protocol: ExcelToolProtocolJSON})
		p.inner.feed(inner)
		if index == 0 {
			require.True(t, p.inner.invalid, "closed string rejects a partial rune immediately")
			require.True(t, p.failed)
		} else {
			require.False(t, p.inner.invalid, "an open string may receive remaining rune bytes")
			require.False(t, p.failed)
			require.False(t, p.inner.complete)
		}
		p.finish()
		require.True(t, p.failed)
		for _, event := range p.drainEvents() {
			require.NotEqual(t, "member_done", event.kind)
		}
	}
	inner := `{"name":"patch","input":"你好😀"}`
	wire := earlyParityJSONArguments(t, inner)
	for split := 0; split <= len(wire); split++ {
		p := newExcelTransportParserWithOptions(excelToolOptions{Protocol: ExcelToolProtocolJSON})
		p.feed(wire[:split])
		require.LessOrEqual(t, p.inner.fragment.Len(), 3)
		p.feed(wire[split:])
		require.False(t, p.inner.invalid)
		require.LessOrEqual(t, p.inner.fragmentScanned, len(inner)*4)
		var received strings.Builder
		done := 0
		for _, event := range p.drainEvents() {
			if event.kind == "delta" {
				received.WriteString(event.text)
			}
			if event.kind == "member_done" {
				done++
			}
		}
		require.Equal(t, "你好😀", received.String())
		require.Equal(t, 1, done)
	}
}

func TestExcelInnerJSONDuplicateMemberNeverCompletes(t *testing.T) {
	p := newExcelTransportParserWithOptions(excelToolOptions{Protocol: ExcelToolProtocolJSON})
	p.inner.feed(`{"name":"lookup","arguments":{},"name":"patch"}`)
	for _, event := range p.drainEvents() {
		require.NotEqual(t, "member_done", event.kind)
	}
	require.True(t, p.failed)
}

func TestExcelInnerJSONUnescapedQuoteHistoryPatterns(t *testing.T) {
	for _, inner := range []string{`{"name":"lookup","arguments":{"q":"synthetic "/synthetic" suffix"}}`, `{"name":"lookup","arguments":{"q":"synthetic "$SYNTH" suffix"}}`} {
		for _, size := range []int{1, 4096} {
			t.Run(fmt.Sprintf("%s/%d", excelDigest(inner)[:8], size), func(t *testing.T) {
				require.Equal(t, inner, excelRepairJSONBackslashes(inner))
				_, decodeErr := decodeExcelTransportCode(inner)
				require.Error(t, decodeErr)
				native := earlyParityNative(earlyParityJSONArguments(t, inner))
				events, body, err := excelJSONStreamRun(t, native, size, nil)
				require.Error(t, err)
				assertExcelInnerFailedPrefix(t, events, 0)
				_, _, _, stateErr := body.state.snapshot()
				require.Error(t, stateErr)
				_, cached := excelToolReplay.get(t.Name()+fmt.Sprint(size), native["call_id"].(string))
				require.False(t, cached)
			})
		}
	}
}
