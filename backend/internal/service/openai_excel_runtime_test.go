package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func excelRuntimeTestBody(t *testing.T, wire string, settings OpenAIExcelSettings, count func([]any) (map[string]any, error)) *excelStreamBody {
	t.Helper()
	opts := excelToolOptions{Protocol: ExcelToolProtocolJSON, runtime: &excelStreamRuntime{settings: settings, count: count}}
	return newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), excelTestCatalog(map[string]string{"lookup": "function"}), t.Name()+time.Now().String(), time.Hour, false, opts)
}

type excelChunkReader struct {
	io.Reader
	size int
}

func (r excelChunkReader) Read(p []byte) (int, error) {
	if len(p) > r.size {
		p = p[:r.size]
	}
	return r.Reader.Read(p)
}

func TestExcelBlankDeltaFragmentedFrames(t *testing.T) {
	for _, size := range []int{1, 2, 3, 7} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			wire := "event: response.output_text.delta\r\ndata: {\"item_id\":\" raw \",\r\ndata: \"delta\":\"　\"}\r\n\r\n" +
				": upstream heartbeat\r\n\r\n" +
				"event: response.reasoning_text.delta\r\ndata: {\"item_id\":\" raw \",\"delta\":\"　\"}"
			opts := excelToolOptions{Protocol: ExcelToolProtocolJSON, runtime: &excelStreamRuntime{settings: OpenAIExcelSettings{BlankDeltaThreshold: 2, BlankDeltaAction: "error"}}}
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(excelChunkReader{strings.NewReader(wire), size}), nil, t.Name(), time.Hour, false, opts)
			defer body.Close()
			raw, err := io.ReadAll(body)
			require.ErrorContains(t, err, "upstream_blank_delta_limit")
			require.Equal(t, 1, strings.Count(string(raw), "event: response.output_text.delta"))
			require.NotContains(t, string(raw), "event: response.reasoning_text.delta")
		})
	}
}

func TestExcelBlankDefaultBoundary(t *testing.T) {
	for _, tc := range []struct {
		name             string
		threshold, limit int
		runtime          bool
	}{
		{name: "no runtime", limit: 10},
		{name: "zero", runtime: true, limit: 10},
		{name: "negative", runtime: true, threshold: -1, limit: 10},
		{name: "above maximum", runtime: true, threshold: 10001, limit: 10},
		{name: "saved custom", runtime: true, threshold: 50, limit: 50},
	} {
		for _, n := range []int{tc.limit - 1, tc.limit} {
			t.Run(tc.name+"/"+strconv.Itoa(n), func(t *testing.T) {
				frame := excelFrame(t, map[string]any{"type": "response.output_text.delta", "item_id": "default", "delta": ""})
				wire := strings.Repeat(frame, n) + excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{})})
				opts := excelToolOptions{Protocol: ExcelToolProtocolJSON}
				if tc.runtime {
					opts.runtime = &excelStreamRuntime{settings: OpenAIExcelSettings{BlankDeltaThreshold: tc.threshold, BlankDeltaAction: "complete_tools"}}
				}
				body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), nil, t.Name(), time.Hour, false, opts)
				defer body.Close()
				raw, err := io.ReadAll(body)
				if n == tc.limit {
					require.ErrorContains(t, err, "upstream_blank_delta_limit")
					require.NotContains(t, string(raw), "event: response.completed")
					require.Equal(t, n-1, strings.Count(string(raw), "event: response.output_text.delta\n"))
				} else {
					require.NoError(t, err)
					require.Contains(t, string(raw), "event: response.completed")
				}
			})
		}
	}
}

func TestExcelBlankDefaultCompleteToolsBoundary(t *testing.T) {
	for _, n := range []int{9, 10} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			native := excelTestDirectCall("lookup", "call_native", `{"q":"ok"}`)
			wire := excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": native})
			frame := excelFrame(t, map[string]any{"type": "response.function_call_arguments.delta", "output_index": 0, "item_id": native["id"], "delta": " "})
			wire += strings.Repeat(frame, n)
			native["arguments"] = native["arguments"].(string) + strings.Repeat(" ", n)
			wire += excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{native})})
			calls := 0
			body := excelRuntimeTestBody(t, wire, parseOpenAIExcelSettings(nil), func([]any) (map[string]any, error) {
				calls++
				return excelMeasuredUsage(), nil
			})
			defer body.Close()
			raw, err := io.ReadAll(body)
			<-body.done
			require.NoError(t, err)
			require.Equal(t, 1, strings.Count(string(raw), "event: response.completed\n"))
			require.Equal(t, n-9, calls)
			require.Equal(t, n == 10, body.state.localUsage)
		})
	}
}

func TestExcelBlankIgnoresNonDeltaExtensions(t *testing.T) {
	for _, extension := range []string{"", "meaningful"} {
		t.Run(extension, func(t *testing.T) {
			delta := excelFrame(t, map[string]any{"type": "response.output_text.delta", "item_id": "a", "delta": " "})
			metadata := excelFrame(t, map[string]any{"type": "response.in_progress", "item_id": "a", "delta": extension, "response": map[string]any{"id": "resp"}})
			for _, trigger := range []bool{false, true} {
				wire := delta + metadata
				if trigger {
					wire += delta
				}
				wire += excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{})})
				body := excelRuntimeTestBody(t, wire, OpenAIExcelSettings{BlankDeltaThreshold: 2, BlankDeltaAction: "error"}, nil)
				_, err := io.ReadAll(body)
				_ = body.Close()
				if trigger {
					require.ErrorContains(t, err, "upstream_blank_delta_limit")
				} else {
					require.NoError(t, err)
				}
			}
		})
	}
}

func TestExcelBlankDeltaCounter(t *testing.T) {
	for _, blank := range []string{"", "\t\r\n", "\u00a0", "\u0085", "\u2003", "\u3000"} {
		t.Run("blank_"+blank, func(t *testing.T) {
			wire := ""
			delta := func(id, text string) {
				wire += excelFrame(t, map[string]any{"type": "response.output_text.delta", "item_id": id, "delta": text})
			}
			delta(" a ", blank)
			delta("b", "nonblank")
			delta("a", blank)
			delta(" a ", blank)
			wire += excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{})})
			body := excelRuntimeTestBody(t, wire, OpenAIExcelSettings{BlankDeltaThreshold: 2, BlankDeltaAction: "error"}, nil)
			defer body.Close()
			raw, err := io.ReadAll(body)
			require.ErrorContains(t, err, "upstream_blank_delta_limit")
			require.Equal(t, 1, strings.Count(string(raw), "event: response.failed\n"))
			require.NotContains(t, string(raw), "upstream_blank_delta_limit")
			require.ErrorContains(t, body.state.err, "upstream_blank_delta_limit")
			require.NotContains(t, string(raw), "event: response.completed")
		})
	}
	for _, nonblank := range []string{"\u001c", "\u001f", "\u200b", "\ufeff", "\x00", "x"} {
		t.Run("reset_"+nonblank, func(t *testing.T) {
			wire := ""
			for _, delta := range []string{" ", nonblank, " "} {
				wire += excelFrame(t, map[string]any{"type": "response.output_text.delta", "item_id": "a", "delta": delta})
			}
			wire += excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{})})
			body := excelRuntimeTestBody(t, wire, OpenAIExcelSettings{BlankDeltaThreshold: 2, BlankDeltaAction: "error"}, nil)
			defer body.Close()
			_, err := io.ReadAll(body)
			require.NoError(t, err)
		})
	}
}

func TestExcelBlankCompleteToolsAndCountingFailure(t *testing.T) {
	for _, tc := range []struct {
		name                                       string
		unfinished, failCount, errorMode, itemDone bool
	}{
		{name: "complete"}, {name: "item done", itemDone: true}, {name: "unfinished sibling", unfinished: true}, {name: "count failure", failCount: true}, {name: "error mode", errorMode: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			native := excelTestDirectCall("lookup", "call_native", `{"q":"ok"}`)
			wire := excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": native})
			if tc.itemDone {
				wire += excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": native})
			}
			if tc.unfinished {
				sibling := cloneExcelObject(native)
				sibling["id"] = "b"
				sibling["call_id"] = "b"
				sibling["arguments"] = "{"
				wire += excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 1, "item": sibling})
			}
			for i := 0; i < 2; i++ {
				wire += excelFrame(t, map[string]any{"type": "response.function_call_arguments.delta", "output_index": 0, "item_id": native["id"], "delta": ""})
			}
			wire += excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{})})
			action := "complete_tools"
			if tc.errorMode {
				action = "error"
			}
			calls := 0
			body := excelRuntimeTestBody(t, wire, OpenAIExcelSettings{BlankDeltaThreshold: 2, BlankDeltaAction: action}, func(output []any) (map[string]any, error) {
				calls++
				if tc.failCount {
					return nil, errors.New("count failed")
				}
				return excelEstimateUsage([]byte(`{"model":"gpt-5","input":"hello"}`), "gpt-5", output)
			})
			defer body.Close()
			raw, err := io.ReadAll(body)
			<-body.done
			if tc.unfinished || tc.failCount || tc.errorMode {
				require.ErrorContains(t, err, "upstream_blank_delta_limit")
				require.NotContains(t, string(raw), "event: response.completed")
				_, _, usage, _ := body.state.snapshot()
				require.Empty(t, usage)
			} else {
				require.NoError(t, err)
				require.Equal(t, 1, calls)
				require.Equal(t, 1, strings.Count(string(raw), "event: response.completed\n"))
				require.True(t, body.state.localUsage)
				require.Equal(t, body.readBytes.Load(), body.terminalEnd.Load())
			}
		})
	}
}

func TestExcelBlankCompletionValidatesWholeNativeOutput(t *testing.T) {
	for _, tc := range []string{"partial outer", "partial inner", "unfinished text", "wrong identity", "custom missing done", "custom done", "custom revised after done"} {
		t.Run(tc, func(t *testing.T) {
			native := excelTestDirectCall("lookup", "call_native", `{}`)
			catalog := excelTestCatalog(map[string]string{"lookup": "function", "patch": "custom"})
			if tc == "partial outer" {
				native = excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{}})
				native["arguments"] = strings.TrimSuffix(native["arguments"].(string), "}")
			}
			if tc == "partial inner" {
				native = earlyParityNative(`{"summary":"Call client tool","code":"` + earlyParityEncoded(t, `{"name":"lookup","arguments":{`))
			}
			custom := strings.HasPrefix(tc, "custom")
			prefix := "response.function_call_arguments"
			if custom {
				native = map[string]any{"type": "custom_tool_call", "name": "patch", "id": "custom", "call_id": "custom-call", "status": "completed", "input": "arbitrary text"}
				prefix = "response.custom_tool_call_input"
			}
			wire := excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": native})
			if custom {
				wire = excelFrame(t, earlyParityStart(native, 0)) + excelFrame(t, earlyParityDelta(native, 0, native["input"].(string)))
			}
			if tc == "partial outer" || tc == "partial inner" {
				wire = excelFrame(t, earlyParityStart(native, 0)) + excelFrame(t, earlyParityDelta(native, 0, native["arguments"].(string)))
			}
			if tc == "unfinished text" {
				wire += excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 1, "item": map[string]any{"id": "text", "type": "message", "content": []any{}}})
			}
			if tc == "custom done" || tc == "custom revised after done" {
				wire += excelFrame(t, map[string]any{"type": prefix + ".done", "output_index": 0, "item_id": native["id"], "input": native["input"]})
				wire += excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": native})
			}
			id := native["id"]
			if tc == "wrong identity" {
				id = "wrong"
			}
			delta := ""
			if tc == "custom revised after done" {
				// Whitespace reaches the blank threshold before tool-stage validation.
				delta = " "
			}
			wire += excelFrame(t, map[string]any{"type": prefix + ".delta", "output_index": 0, "item_id": id, "delta": delta})
			opts := excelToolOptions{Protocol: ExcelToolProtocolJSON, parallel: tc == "partial inner", runtime: &excelStreamRuntime{settings: OpenAIExcelSettings{BlankDeltaThreshold: 1, BlankDeltaAction: "complete_tools"}, count: func(output []any) (map[string]any, error) { return excelMeasuredUsage(), nil }}}
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), catalog, t.Name(), time.Hour, false, opts)
			defer body.Close()
			raw, err := io.ReadAll(body)
			if tc == "partial outer" {
				require.NoError(t, err)
				require.Contains(t, string(raw), "event: response.completed")
				require.True(t, body.state.localUsage)
			} else {
				require.ErrorContains(t, err, "upstream_blank_delta_limit")
				require.NotContains(t, string(raw), "event: response.completed")
			}
		})
	}
}

func TestExcelEncryptedContentTokenAccounting(t *testing.T) {
	for _, encrypted := range []string{"ASCII+bytes==", "中文密文", "🙂🚀", "\"quoted\"\\escaped\n\t", "  \t\n　 ", ""} {
		t.Run(strconv.Quote(encrypted), func(t *testing.T) {
			plain := []byte(`{"model":"gpt-5","input":[{"type":"reasoning"}]}`)
			with := excelJSON(t, map[string]any{"model": "gpt-5", "input": []any{map[string]any{"type": "reasoning", "encrypted_content": encrypted}}})
			baseline, err := excelEstimateUsage(plain, "gpt-5", nil)
			require.NoError(t, err)
			actual, err := excelEstimateUsage(with, "gpt-5", []any{map[string]any{"type": "reasoning", "encrypted_content": encrypted}})
			require.NoError(t, err)
			n := utf8.RuneCountInString(encrypted)
			require.Equal(t, n, actual["input_tokens"].(int)-baseline["input_tokens"].(int))
			require.Equal(t, n, actual["output_tokens"])
			require.NotContains(t, actual, "output_tokens_details")
			usage := excelUsage(actual)
			require.Zero(t, usage.CacheReadInputTokens)
			require.Equal(t, usage.InputTokens, usage.CacheCreationInputTokens)
			require.Equal(t, usage.InputTokens+usage.OutputTokens, actual["total_tokens"])
		})
	}
}

func TestExcelEncryptedJSONEscapesCountDecodedCharacters(t *testing.T) {
	request := []byte(`{"input":[{"type":"reasoning","encrypted_content":"\u4e2d\ud83d\ude42\n\t\"\\"}]}`)
	baseline, err := excelEstimateUsage([]byte(`{"input":[{"type":"reasoning"}]}`), "gpt-5", nil)
	require.NoError(t, err)
	actual, err := excelEstimateUsage(request, "gpt-5", nil)
	require.NoError(t, err)
	require.Equal(t, 6, actual["input_tokens"].(int)-baseline["input_tokens"].(int))
}

func TestExcelEncryptedSnapshotsCountOnce(t *testing.T) {
	for _, repeats := range []int{1, 3} {
		t.Run(strconv.Itoa(repeats), func(t *testing.T) {
			encrypted := " 密文🙂\n "
			reasoning := map[string]any{"type": "reasoning", "id": "reasoning", "encrypted_content": encrypted, "summary": []any{}}
			native := excelTestDirectCall("lookup", "call_native", `{}`)
			wire := strings.Repeat(excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": reasoning}), repeats)
			wire += excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 1, "item": native})
			wire += excelFrame(t, map[string]any{"type": "response.function_call_arguments.delta", "output_index": 1, "item_id": native["id"], "delta": ""})
			counts := 0
			body := excelRuntimeTestBody(t, wire, OpenAIExcelSettings{BlankDeltaThreshold: 1, BlankDeltaAction: "complete_tools"}, func(output []any) (map[string]any, error) {
				counts++
				require.Len(t, output, 2)
				actual, err := excelEstimateUsage([]byte(`{"input":"hello"}`), "gpt-5", output)
				require.NoError(t, err)
				plain := make([]any, 0, len(output))
				for _, value := range output {
					item := value.(map[string]any)
					copy := make(map[string]any, len(item))
					for key, value := range item {
						if key != "encrypted_content" {
							copy[key] = value
						}
					}
					plain = append(plain, copy)
				}
				baseline, err := excelEstimateUsage([]byte(`{"input":"hello"}`), "gpt-5", plain)
				require.NoError(t, err)
				require.Equal(t, utf8.RuneCountInString(encrypted), actual["output_tokens"].(int)-baseline["output_tokens"].(int))
				require.Equal(t, baseline["input_tokens_details"], actual["input_tokens_details"])
				return actual, nil
			})
			defer body.Close()
			raw, err := io.ReadAll(body)
			require.NoError(t, err, string(raw))
			<-body.done
			require.Equal(t, 1, counts)
			require.Equal(t, 1, strings.Count(string(raw), "event: response.completed\n"))
			require.True(t, body.state.localUsage)
		})
	}
}

func TestExcelLocalUsageCacheClassification(t *testing.T) {
	for _, role := range []string{"system", "developer"} {
		t.Run(role, func(t *testing.T) {
			system := map[string]any{"type": "message", "role": role, "content": []any{map[string]any{"type": "input_text", "text": "system guidance"}}}
			base := map[string]any{"instructions": "top-level instructions", "input": []any{system}}
			baseline, err := excelEstimateUsage(excelJSON(t, base), "gpt-5", nil)
			require.NoError(t, err)
			cached := baseline["input_tokens"].(int)
			require.Positive(t, cached)
			require.Equal(t, cached, excelUsage(baseline).CacheReadInputTokens)
			require.Zero(t, excelUsage(baseline).CacheCreationInputTokens)
			base["input"] = []any{system,
				map[string]any{"role": "user", "content": "new user input"},
				map[string]any{"role": "assistant", "content": "assistant history"},
				map[string]any{"type": "function_call", "name": "lookup", "arguments": `{"q":"history"}`, "call_id": "call_1"},
				map[string]any{"type": "function_call_output", "output": "tool result", "call_id": "call_1"},
				map[string]any{"type": "reasoning", "encrypted_content": "密文🙂\n"},
			}
			base["tools"] = []any{map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object"}}}
			base["tool_choice"] = "auto"
			text := " output plaintext "
			actual, err := excelEstimateUsage(excelJSON(t, base), "gpt-5", []any{map[string]any{"type": "message", "content": []any{map[string]any{"type": "output_text", "text": text}}}, map[string]any{"type": "reasoning", "encrypted_content": " output🙂 "}})
			require.NoError(t, err)
			usage := excelUsage(actual)
			require.Equal(t, cached, usage.CacheReadInputTokens)
			require.Positive(t, usage.CacheCreationInputTokens)
			require.Equal(t, usage.InputTokens, usage.CacheReadInputTokens+usage.CacheCreationInputTokens)
			codec, err := openAIInputTokensCodecForModel("gpt-5")
			require.NoError(t, err)
			plainCount, err := codec.Count(text)
			require.NoError(t, err)
			require.Equal(t, plainCount+utf8.RuneCountInString(" output🙂 "), usage.OutputTokens)
			withoutOutput, err := excelEstimateUsage(excelJSON(t, base), "gpt-5", nil)
			require.NoError(t, err)
			require.Equal(t, actual["input_tokens_details"], withoutOutput["input_tokens_details"])
			require.Equal(t, usage.InputTokens+usage.OutputTokens, actual["total_tokens"])
		})
	}
	usage, err := excelEstimateUsage([]byte(`{"instructions":"instructions only"}`), "gpt-5", nil)
	require.NoError(t, err)
	require.Equal(t, excelUsage(usage).InputTokens, excelUsage(usage).CacheReadInputTokens)
	require.Zero(t, excelUsage(usage).CacheCreationInputTokens)
	usage, err = excelEstimateUsage([]byte(`{"input":"user text"}`), "gpt-5", nil)
	require.NoError(t, err)
	require.Zero(t, excelUsage(usage).CacheReadInputTokens)
	require.Equal(t, excelUsage(usage).InputTokens, excelUsage(usage).CacheCreationInputTokens)
}

func TestExcelBlankRejectsUnfinishedReasoningAfterDone(t *testing.T) {
	for _, indexed := range []bool{false, true} {
		t.Run(strconv.FormatBool(indexed), func(t *testing.T) {
			reasoning := map[string]any{"type": "reasoning", "id": "r", "encrypted_content": "cipher", "summary": []any{map[string]any{"type": "summary_text", "text": "old"}}}
			native := excelTestDirectCall("lookup", "call_native", `{}`)
			wire := excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": reasoning})
			delta := map[string]any{"type": "response.reasoning_text.delta", "item_id": "unindexed-new", "delta": "new text"}
			if indexed {
				delta["item_id"] = "r"
				delta["output_index"] = 0
			}
			wire += excelFrame(t, delta) + excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 1, "item": native}) + excelFrame(t, map[string]any{"type": "response.function_call_arguments.delta", "output_index": 1, "item_id": native["id"], "delta": ""})
			counted := false
			body := excelRuntimeTestBody(t, wire, OpenAIExcelSettings{BlankDeltaThreshold: 1, BlankDeltaAction: "complete_tools"}, func([]any) (map[string]any, error) { counted = true; return excelMeasuredUsage(), nil })
			defer body.Close()
			raw, err := io.ReadAll(body)
			require.ErrorContains(t, err, "upstream_blank_delta_limit")
			require.NotContains(t, string(raw), "event: response.completed")
			require.False(t, counted)
		})
	}
}

func TestExcelInputReasoningPlaintextSupplement(t *testing.T) {
	text := "plaintext reasoning with semantic spaces "
	request := func(value string) []byte {
		return excelJSON(t, map[string]any{"model": "gpt-5", "input": []any{map[string]any{"type": "reasoning", "content": []any{map[string]any{"type": "reasoning_text", "text": value}}}}})
	}
	before, err := excelEstimateUsage(request(""), "gpt-5", nil)
	require.NoError(t, err)
	after, err := excelEstimateUsage(request(text), "gpt-5", nil)
	require.NoError(t, err)
	codec, err := openAIInputTokensCodecForModel("gpt-5")
	require.NoError(t, err)
	count, err := codec.Count(text)
	require.NoError(t, err)
	require.Equal(t, count, after["input_tokens"].(int)-before["input_tokens"].(int))
}

func TestExcelSSELimitRetryBeforeBusinessOnly(t *testing.T) {
	for _, business := range []bool{false, true} {
		t.Run(map[bool]string{false: "metadata", true: "business"}[business], func(t *testing.T) {
			old := excelFrame(t, map[string]any{"type": "response.created", "response": map[string]any{"id": "old"}})
			if business {
				old += excelFrame(t, map[string]any{"type": "response.output_text.delta", "item_id": "a", "delta": " "})
			}
			old += excelFrame(t, map[string]any{"type": "error", "error": map[string]any{"code": "rate_limit_exceeded", "message": "slow down", "headers": map[string]any{"retry-after-ms": "23"}}})
			retries := 0
			opts := excelToolOptions{Protocol: ExcelToolProtocolJSON, runtime: &excelStreamRuntime{settings: excelRuntimeRetryDefaults(), retry: func(ctx context.Context, headers http.Header) (io.ReadCloser, error) {
				retries++
				require.Equal(t, "23", headers.Get("retry-after-ms"))
				response := excelCompletedResponse([]any{})
				response["id"] = "new"
				return io.NopCloser(strings.NewReader(excelFrame(t, map[string]any{"type": "response.completed", "response": response}))), nil
			}}}
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(old)), nil, t.Name(), time.Hour, false, opts)
			defer body.Close()
			raw, err := io.ReadAll(body)
			require.NoError(t, err)
			if business {
				require.Zero(t, retries)
				require.Contains(t, string(raw), "rate_limit_exceeded")
			} else {
				require.Equal(t, 1, retries)
				require.NotContains(t, string(raw), "old")
				require.Contains(t, string(raw), `"id":"new"`)
			}
		})
	}
}

func TestExcelSSEMeasuredFailureDoesNotRetry(t *testing.T) {
	response := excelCompletedResponse([]any{})
	response["status"] = "failed"
	response["error"] = map[string]any{"code": "rate_limit_exceeded"}
	wire := excelFrame(t, map[string]any{"type": "response.failed", "response": response})
	attempts := 0
	opts := excelToolOptions{Protocol: ExcelToolProtocolJSON, runtime: &excelStreamRuntime{settings: excelRuntimeRetryDefaults(), retry: func(context.Context, http.Header) (io.ReadCloser, error) { attempts++; return nil, nil }}}
	body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), nil, t.Name(), time.Hour, false, opts)
	defer body.Close()
	_, err := io.ReadAll(body)
	require.NoError(t, err)
	<-body.done
	require.Zero(t, attempts)
	terminal, _, usage, protocolErr := body.state.snapshot()
	require.Equal(t, "response.failed", terminal)
	require.Error(t, protocolErr)
	require.True(t, excelUsagePresent(usage))
	require.Nil(t, body.state.finalHTTPError, "diagnostic code does not establish an HTTP status")
}

func TestExcelKeepaliveIngressMapping(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		t.Run(ingress, func(t *testing.T) {
			c, w := excelTestContext(`{"stream":true}`)
			wire := ": keepalive\n\n" + excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{})})
			resp := &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(wire))}
			s := excelPublicTestService(t, nil)
			account := excelTestAccount()
			var err error
			switch ingress {
			case "chat":
				_, err = s.handleChatStreamingResponse(context.Background(), resp, c, account, "gpt-5.6-sol", "gpt-5.6-sol", "gpt-5.6-sol", time.Now(), 0, false)
			case "messages":
				_, err = s.handleAnthropicStreamingResponse(context.Background(), resp, c, account, "gpt-5.6-sol", "gpt-5.6-sol", "gpt-5.6-sol", time.Now())
			default:
				_, err = s.handleStreamingResponseWithReasoning(context.Background(), resp, c, account, time.Now(), "gpt-5.6-sol", "gpt-5.6-sol", "", false)
			}
			require.NoError(t, err)
			if ingress == "messages" {
				require.Contains(t, w.Body.String(), "event: ping\n")
			} else {
				require.Contains(t, w.Body.String(), ": keepalive\n\n")
			}
		})
	}
}

func TestExcelRetryWaitKeepsAliveAndCancels(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wire := excelFrame(t, map[string]any{"type": "error", "error": map[string]any{"code": "rate_limit_exceeded"}})
	stopped := make(chan struct{})
	opts := excelToolOptions{Protocol: ExcelToolProtocolJSON, runtime: &excelStreamRuntime{settings: excelRuntimeRetryDefaults(), retry: func(ctx context.Context, _ http.Header) (io.ReadCloser, error) {
		defer close(stopped)
		return nil, excelWaitRetry(ctx, time.Hour)
	}}}
	body := newExcelStreamBodyWithOptions(ctx, io.NopCloser(strings.NewReader(wire)), nil, t.Name(), time.Millisecond, false, opts)
	buffer := make([]byte, len(": keepalive\n\n"))
	_, err := io.ReadFull(body, buffer)
	require.NoError(t, err)
	require.Equal(t, ": keepalive\n\n", string(buffer))
	cancel()
	require.NoError(t, body.Close())
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("retry wait did not cancel")
	}
	select {
	case <-body.done:
	case <-time.After(time.Second):
		t.Fatal("stream did not terminate")
	}
}

func TestExcelRetryDelayAndCancellation(t *testing.T) {
	require.Equal(t, time.Second, excelRetryDelay(1, http.Header{"Retry-After-Ms": []string{"23"}, "Retry-After": []string{"3"}}))
	require.Equal(t, 3*time.Second, excelRetryDelay(1, http.Header{"Retry-After": []string{"3"}}))
	require.Equal(t, 600*time.Second, excelRetryDelay(300, http.Header{"Retry-After-Ms": []string{"600000"}}))
	require.Equal(t, 3*time.Second, excelRetryDelay(1, http.Header{"Retry-After-Ms": []string{"invalid"}, "Retry-After": []string{"3"}}))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, excelWaitRetry(ctx, time.Hour), context.Canceled)
	for _, typ := range []string{"error", "response.failed"} {
		errorObject := map[string]any{"error": map[string]any{"code": "rate_limit_exceeded"}}
		event := map[string]any{"type": typ, "error": errorObject["error"]}
		if typ == "response.failed" {
			event["response"] = errorObject
		}
		_, ok := excelRateLimitHeaders(event)
		require.True(t, ok)
		if typ == "response.failed" {
			errorObject["usage"] = excelMeasuredUsage()
			_, ok = excelRateLimitHeaders(event)
			require.True(t, ok)
			require.True(t, excelEventHasMeasuredUsage(event))
		}
	}
}

func excelRuntimeRetryDefaults() OpenAIExcelSettings {
	settings := defaultOpenAIExcelSettings()
	settings.RetryIntervals = []int{1}
	settings.BlankDeltaThreshold = 50
	return settings
}

func excelRuntimeSettings(t *testing.T, intervals string, threshold string, action string) *SettingService {
	t.Helper()
	previous, _ := gatewayForwardingCache.Load().(*cachedGatewayForwardingSettings)
	gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
	t.Cleanup(func() { gatewayForwardingCache.Store(previous) })
	return NewSettingService(&gatewayForwardingSettingRepoStub{values: map[string]string{
		SettingKeyOpenAIExcelRetryIntervals:      intervals,
		SettingKeyOpenAIExcelBlankDeltaThreshold: threshold,
		SettingKeyOpenAIExcelBlankDeltaAction:    action,
	}}, &config.Config{})
}

func TestExcelPublicLocalCompletionAcrossIngress(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, stream := range []bool{false, true} {
			t.Run(ingress+map[bool]string{false: " buffered", true: " stream"}[stream], func(t *testing.T) {
				// Direct native tools retain local complete_tools settlement without an upstream terminal.
				native := map[string]any{"type": "function_call", "id": "fc_native", "call_id": "local_success_" + excelDigest(t.Name())[:20], "name": "lookup", "status": "completed", "arguments": `{"q":"ok"}`}
				scope := ""
				var expectedInput OpenAIUsage
				transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					sent, e := io.ReadAll(req.Body)
					require.NoError(t, e)
					counted, e := excelEstimateUsage(sent, "gpt-5.6-sol", nil)
					require.NoError(t, e)
					expectedInput = excelUsage(counted)
					outbound := excelObject(t, sent)
					scope = strings.TrimPrefix(outbound["metadata"].(map[string]any)["task_id"].(string), "task_")
					wire := excelFrame(t, map[string]any{"type": "response.created", "response": map[string]any{"id": "local-complete", "model": "gpt-5.6-sol"}})
					wire += excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": native})
					wire += excelFrame(t, map[string]any{"type": "response.function_call_arguments.delta", "output_index": 0, "item_id": native["id"], "delta": " "})
					return &http.Response{StatusCode: 200, Header: http.Header{"X-Request-Id": []string{"excel-local-" + t.Name()}}, Body: io.NopCloser(strings.NewReader(wire))}, nil
				}}
				s := excelPublicTestService(t, transport)
				s.settingService = excelRuntimeSettings(t, "[]", "1", "complete_tools")
				payload := excelPublicRequest(ingress, stream)
				if ingress == "chat" {
					payload["tools"] = []any{map[string]any{"type": "function", "function": map[string]any{"name": "lookup", "parameters": map[string]any{"type": "object"}}}}
				} else if ingress == "messages" {
					payload["tools"] = []any{map[string]any{"name": "lookup", "input_schema": map[string]any{"type": "object"}}}
				} else {
					payload["tools"] = []any{map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object"}}}
				}
				raw := excelJSON(t, payload)
				c, w := excelTestContext(string(raw))
				result, err := excelPublicForward(s, c, excelTestAccount(), raw, ingress)
				require.NoError(t, err, w.Body.String())
				require.True(t, result.StreamCompleted)
				require.True(t, result.ExcelLocalUsageCaptured)
				require.False(t, result.ResponsesFinalUsageCaptured)
				require.True(t, result.HasExcelBillableUsage())
				require.Positive(t, result.Usage.InputTokens)
				require.Positive(t, result.Usage.OutputTokens)
				require.Positive(t, result.Usage.CacheReadInputTokens)
				require.Positive(t, result.Usage.CacheCreationInputTokens)
				require.Equal(t, expectedInput.InputTokens, result.Usage.InputTokens)
				require.Equal(t, expectedInput.CacheReadInputTokens, result.Usage.CacheReadInputTokens)
				require.Equal(t, expectedInput.CacheCreationInputTokens, result.Usage.CacheCreationInputTokens)
				require.Equal(t, result.Usage.InputTokens, result.Usage.CacheReadInputTokens+result.Usage.CacheCreationInputTokens)
				readKey, writeKey := "cached_tokens", "cache_write_tokens"
				if ingress == "messages" {
					readKey, writeKey = "cache_read_input_tokens", "cache_creation_input_tokens"
				}
				require.Contains(t, w.Body.String(), `"`+readKey+`":`+strconv.Itoa(result.Usage.CacheReadInputTokens))
				require.Contains(t, w.Body.String(), `"`+writeKey+`":`+strconv.Itoa(result.Usage.CacheCreationInputTokens))
				require.Equal(t, 1, transport.calls)
				usageService := newOpenAIRecordUsageServiceForTest(&openAIRecordUsageLogRepoStub{inserted: true}, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
				usageService.accountRepo = &excelResourceAccountRepo{parent: excelTestParent(), route: excelTestAccount()}
				ledger := &openAIRecordUsageDedupBillingRepoStub{}
				usageService.usageBillingRepo = ledger
				record := &OpenAIRecordUsageInput{APIKey: &APIKey{ID: 12}, User: &User{ID: 11}, Account: excelTestAccount(), OriginalModel: result.Model, UpstreamEndpoint: result.UpstreamEndpoint, RequestPayloadHash: t.Name(), Result: result}
				first, err := usageService.RecordUsageWithResult(context.Background(), record)
				require.NoError(t, err)
				require.True(t, first.Billing.Applied)
				require.Zero(t, first.UsageLog.InputTokens)
				require.Equal(t, result.Usage.CacheReadInputTokens, first.UsageLog.CacheReadTokens)
				require.Equal(t, result.Usage.CacheCreationInputTokens, first.UsageLog.CacheCreationTokens)
				require.Equal(t, result.Usage.OutputTokens, first.UsageLog.OutputTokens)
				require.Equal(t, excelTestParent().ID, first.UsageLog.AccountID)
				second, err := usageService.RecordUsageWithResult(context.Background(), record)
				require.NoError(t, err)
				require.False(t, second.Billing.Applied)
				require.Len(t, ledger.fingerprints, 1)
				calls, _, decodeErr := decodeExcelToolBatch(native, excelTestCatalog(map[string]string{"lookup": "function"}), excelToolOptions{Protocol: ExcelToolProtocolJSON})
				require.NoError(t, decodeErr)
				for _, call := range calls {
					_, committed := excelToolReplay.get(scope, call["call_id"].(string))
					require.True(t, committed)
				}
			})
		}
	}
}

func TestExcelMeasuredCacheUsageAcrossIngress(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, stream := range []bool{false, true} {
			t.Run(ingress+strconv.FormatBool(stream), func(t *testing.T) {
				transport := &excelTestHTTP{do: func(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					response := excelCompletedResponse([]any{})
					response["usage"] = map[string]any{"input_tokens": 100, "output_tokens": 7, "total_tokens": 107, "input_tokens_details": map[string]any{"cached_tokens": 13, "cache_write_tokens": 17}}
					wire := excelFrame(t, map[string]any{"type": "response.completed", "response": response})
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(wire))}, nil
				}}
				s := excelPublicTestService(t, transport)
				s.settingService = excelRuntimeSettings(t, "[]", "1", "complete_tools")
				raw := excelJSON(t, excelPublicRequest(ingress, stream))
				c, w := excelTestContext(string(raw))
				result, err := excelPublicForward(s, c, excelTestAccount(), raw, ingress)
				require.NoError(t, err, w.Body.String())
				require.True(t, result.StreamCompleted)
				require.True(t, result.ResponsesFinalUsageCaptured)
				require.False(t, result.ExcelLocalUsageCaptured)
				require.Equal(t, OpenAIUsage{InputTokens: 100, OutputTokens: 7, CacheReadInputTokens: 13, CacheCreationInputTokens: 17}, result.Usage)
			})
		}
	}
}

func TestExcelPublicLocalDeliveryFailureRollsBackUsageAndReplay(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, stream := range []bool{false, true} {
			for _, failure := range []string{"error", "short_write", "cancel"} {
				t.Run(ingress+strconv.FormatBool(stream)+failure, func(t *testing.T) {
					native := map[string]any{"type": "function_call", "id": "fc_native", "call_id": "local_failure_" + excelDigest(t.Name())[:20], "name": "lookup", "status": "completed", "arguments": "{}"}
					scope := ""
					transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
						sent, e := io.ReadAll(req.Body)
						require.NoError(t, e)
						outbound := excelObject(t, sent)
						scope = strings.TrimPrefix(outbound["metadata"].(map[string]any)["task_id"].(string), "task_")
						wire := excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": native}) + excelFrame(t, map[string]any{"type": "response.function_call_arguments.delta", "output_index": 0, "item_id": native["id"], "delta": ""})
						return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(wire))}, nil
					}}
					payload := excelPublicRequest(ingress, stream)
					tool := map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object"}}
					if ingress == "chat" {
						tool = map[string]any{"type": "function", "function": tool}
					}
					if ingress == "messages" {
						tool = map[string]any{"name": "lookup", "input_schema": map[string]any{"type": "object"}}
					}
					payload["tools"] = []any{tool}
					raw := excelJSON(t, payload)
					writer := &excelFailingHTTPWriter{ResponseRecorder: httptest.NewRecorder(), short: failure == "short_write"}
					if stream {
						writer.marker = map[string]string{"responses": "response.completed", "chat": `"finish_reason":"tool_calls"`, "messages": "message_stop"}[ingress]
					}
					c, _ := gin.CreateTestContext(writer)
					c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(string(raw)))
					if failure == "cancel" {
						ctx, cancel := context.WithCancel(c.Request.Context())
						defer cancel()
						writer.cancel = cancel
						c.Request = c.Request.WithContext(ctx)
					}
					c.Set("api_key", &APIKey{ID: 12, UserID: 11})
					s := excelPublicTestService(t, transport)
					s.settingService = excelRuntimeSettings(t, "[]", "1", "complete_tools")
					result, err := excelPublicForward(s, c, excelTestAccount(), raw, ingress)
					require.True(t, writer.failed)
					require.Error(t, err)
					require.NotNil(t, result)
					require.False(t, result.StreamCompleted)
					require.False(t, result.ResponsesFinalUsageCaptured)
					require.False(t, result.BillableFailure)
					require.False(t, result.HasExcelBillableUsage())
					calls, _, decodeErr := decodeExcelToolBatch(native, excelTestCatalog(map[string]string{"lookup": "function"}), excelToolOptions{Protocol: ExcelToolProtocolJSON})
					require.NoError(t, decodeErr)
					require.NotEmpty(t, scope)
					for _, call := range calls {
						_, committed := excelToolReplay.get(scope, call["call_id"].(string))
						require.False(t, committed)
					}
				})
			}
		}
	}
}

func TestExcelPublicToolChoiceNone(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%t", ingress, stream), func(t *testing.T) {
				call := excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{"q": "secret_arguments"}})
				call["id"], call["call_id"] = "secret_tool_id", "secret_call_id"
				transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					sent, err := io.ReadAll(req.Body)
					require.NoError(t, err)
					require.NotContains(t, string(sent), `"name":"lookup"`)
					wire := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{call})})
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(wire))}, nil
				}}
				s := excelPublicTestService(t, transport)
				req := excelPublicRequest(ingress, stream)
				req["tool_choice"] = "none"
				req["tools"] = []any{map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object"}}}
				if ingress == "chat" {
					req["tools"] = []any{map[string]any{"type": "function", "function": map[string]any{"name": "lookup", "parameters": map[string]any{"type": "object"}}}}
				}
				if ingress == "messages" {
					req["tool_choice"] = map[string]any{"type": "none"}
					req["tools"] = []any{map[string]any{"name": "lookup", "input_schema": map[string]any{"type": "object"}}}
				}
				raw := excelJSON(t, req)
				c, w := excelTestContext(string(raw))
				result, err := excelPublicForward(s, c, excelTestAccount(), raw, ingress)
				require.Error(t, err)
				require.NotNil(t, result)
				require.False(t, result.StreamCompleted)
				require.Equal(t, 1, transport.calls)
				for _, secret := range []string{"secret_tool_id", "secret_call_id", "secret_arguments"} {
					require.NotContains(t, w.Body.String(), secret)
				}
				require.NotContains(t, w.Header().Get(excelRequestDegradedHeader), "tool_choice")
			})
		}
	}
}

func TestExcelPublicUnfinishedToolItemIsNotParseFailure(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, status := range []string{"failed", "incomplete"} {
			for _, stream := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/stream=%t", ingress, status, stream), func(t *testing.T) {
					native := excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{}})
					native["call_id"] = "unfinished_" + excelDigest(t.Name())[:20]
					calls, _, decodeErr := decodeExcelToolBatch(native, excelTestCatalog(map[string]string{"lookup": "function"}), excelToolOptions{Protocol: ExcelToolProtocolJSON})
					require.NoError(t, decodeErr)
					native["status"] = status
					scope := ""
					transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
						sent, readErr := io.ReadAll(req.Body)
						require.NoError(t, readErr)
						outbound := excelObject(t, sent)
						scope = strings.TrimPrefix(outbound["metadata"].(map[string]any)["task_id"].(string), "task_")
						wire := excelFrame(t, earlyParityStart(native, 0))
						wire += excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": native})
						wire += excelFrame(t, earlyParityCompleted(native))
						return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(wire))}, nil
					}}
					s := excelPublicTestService(t, transport)
					s.settingService = excelRuntimeSettings(t, "[1]", "50", "error")
					req := excelPublicRequest(ingress, stream)
					req["tools"] = []any{map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object"}}}
					if ingress == "chat" {
						req["tools"] = []any{map[string]any{"type": "function", "function": map[string]any{"name": "lookup", "parameters": map[string]any{"type": "object"}}}}
					}
					if ingress == "messages" {
						req["tools"] = []any{map[string]any{"name": "lookup", "input_schema": map[string]any{"type": "object"}}}
					}
					raw := excelJSON(t, req)
					c, w := excelTestContext(string(raw))
					result, err := excelPublicForward(s, c, excelTestAccount(), raw, ingress)
					require.Error(t, err)
					require.NotNil(t, result)
					require.False(t, result.StreamCompleted)
					require.False(t, result.HasExcelBillableUsage())
					require.Equal(t, 1, transport.calls)
					require.NotContains(t, w.Body.String(), "excel_tool_parse_failed")
					require.NotContains(t, w.Body.String(), `"retryable":true`)
					require.NotContains(t, w.Body.String(), "response.completed")
					require.NotContains(t, w.Body.String(), "message_stop")
					require.NotContains(t, w.Body.String(), `"finish_reason":"tool_calls"`)
					if !stream {
						if ingress == "responses" {
							require.Equal(t, 200, w.Code)
						} else {
							require.Equal(t, 502, w.Code)
						}
					}
					require.NotEmpty(t, scope)
					for _, call := range calls {
						_, committed := excelToolReplay.get(scope, call["call_id"].(string))
						require.False(t, committed)
					}
				})
			}
		}
	}
}

func TestExcelPublicToolParseFailureOnceWithoutResend(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for caseIndex, scenario := range []string{"unknown_tool", "conflicting_payload", "invalid_outer_json", "unfinished_outer_json"} {
			t.Run(ingress+"/"+scenario, func(t *testing.T) {
				transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					require.Equal(t, ExcelToolProtocolRAW, excelFixtureProtocolOptions(t, req).Protocol)
					envelope := map[string]any{"name": "lookup", "arguments": map[string]any{"q": "prefix"}}
					native := excelFixtureProtocolCall(t, req, earlyParityNative(""), envelope)
					wire, index := "", 0
					output := []any{}
					switch scenario {
					case "unknown_tool":
						wire += excelFrame(t, earlyParityStart(native, index)) + excelFrame(t, earlyParityDelta(native, index, native["arguments"].(string)))
						wire += excelFixtureProtocolDoneFrames(t, native, index)
						output = append(output, native)
						index++
						identity := cloneExcelObject(native)
						identity["id"], identity["call_id"] = "fc_unknown", "call_unknown"
						native = excelFixtureProtocolCall(t, req, identity, map[string]any{"name": "unknown", "arguments": map[string]any{}})
					case "conflicting_payload":
						native["arguments"] = strings.Replace(native["arguments"].(string), `"extended_summary":"{}"`, `"extended_summary":"{\"q\":0}"`, 1)
					case "invalid_outer_json":
						native["arguments"] = strings.Replace(native["arguments"].(string), `{"summary":`, `{"summary":!`, 1)
					case "unfinished_outer_json":
						arguments := native["arguments"].(string)
						at := strings.Index(arguments, `","code":`)
						require.Positive(t, at)
						native["arguments"] = arguments[:at]
					}
					wire += excelFrame(t, earlyParityStart(native, index)) + excelFrame(t, earlyParityDelta(native, index, native["arguments"].(string)))
					if scenario != "unfinished_outer_json" {
						wire += excelFixtureProtocolDoneFrames(t, native, index)
						output = append(output, native)
						wire += excelFrame(t, earlyParityCompleted(output...))
					}
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(wire))}, nil
				}}
				s := excelPublicTestService(t, transport)
				s.settingService = excelRuntimeSettings(t, "[1]", "50", "error")
				req := excelPublicRequest(ingress, true)
				req["tools"] = []any{map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object"}}}
				if ingress == "chat" {
					req["tools"] = []any{map[string]any{"type": "function", "function": map[string]any{"name": "lookup", "parameters": map[string]any{"type": "object"}}}}
				}
				if ingress == "messages" {
					req["tools"] = []any{map[string]any{"name": "lookup", "input_schema": map[string]any{"type": "object"}}}
				}
				req["parallel_tool_calls"] = true
				raw := excelJSON(t, req)
				c, w := excelTestContext(string(raw))
				result, err := excelPublicForward(s, c, excelTestAccount(), raw, ingress)
				require.Error(t, err)
				require.NotNil(t, result)
				require.False(t, result.StreamCompleted)
				require.Equal(t, 1, transport.calls, "adopted request is never resent")
				privateCode := []string{"tool_not_allowed", "conflicting_raw_tool_payload", "invalid_tool_arguments_json", "invalid_tool_code_json"}[caseIndex]
				expectedCode := "invalid_prompt"
				if caseIndex >= 2 {
					expectedCode = "server_error"
				}
				require.NotContains(t, w.Body.String(), privateCode)
				require.NotContains(t, w.Body.String(), "response.function_call_arguments.done")
				require.NotContains(t, w.Body.String(), "response.output_item.done")
				found := 0
				for _, line := range strings.Split(w.Body.String(), "\n") {
					if !strings.Contains(line, `"error":`) {
						continue
					}
					event := excelObject(t, []byte(strings.TrimPrefix(line, "data: ")))
					detail := excelSafeErrorDetail(event)
					require.Equal(t, expectedCode, detail["code"])
					retryable, known := excelResponseRetryable(event)
					require.True(t, known)
					require.Equal(t, caseIndex >= 2, retryable)
					found++
				}
				require.Equal(t, 1, found, w.Body.String())
			})
		}
	}
}

func TestExcelPublicBlankFailureAcrossIngress(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, stream := range []bool{false, true} {
			t.Run(ingress+strconv.FormatBool(stream), func(t *testing.T) {
				transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					wire := excelFrame(t, map[string]any{"type": "response.created", "response": map[string]any{"id": "blank-failure"}}) + excelFrame(t, map[string]any{"type": "response.output_text.delta", "item_id": "a", "delta": " "})
					wire += excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{})})
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(wire))}, nil
				}}
				s := excelPublicTestService(t, transport)
				s.settingService = excelRuntimeSettings(t, "[]", "1", "error")
				raw := excelJSON(t, excelPublicRequest(ingress, stream))
				c, w := excelTestContext(string(raw))
				result, err := excelPublicForward(s, c, excelTestAccount(), raw, ingress)
				require.Error(t, err)
				require.NotNil(t, result)
				require.False(t, result.HasExcelBillableUsage())
				require.False(t, result.StreamCompleted)
				require.NotContains(t, w.Body.String(), "upstream_blank_delta_limit")
				require.Contains(t, w.Body.String(), "server_error")
				requireExcelDiagnostic(t, c, "upstream_blank_delta_limit", http.StatusOK)
				if stream {
					marker := `"error":`
					if ingress == "responses" {
						marker = "event: response.failed\n"
					}
					require.Equal(t, 1, strings.Count(w.Body.String(), marker), w.Body.String())
				} else {
					require.Equal(t, 502, w.Code, w.Body.String())
				}
			})
		}
	}
}

func TestExcelAdaptersWaitForDelayedTerminal(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%t", ingress, stream), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					first := excelFrame(t, map[string]any{"type": "response.created", "response": map[string]any{"id": "resp_excel", "status": "in_progress"}}) +
						excelFrame(t, map[string]any{"type": "response.output_text.delta", "output_index": 0, "item_id": "msg", "content_index": 0, "delta": "first text"})
					lastDelta := excelFrame(t, map[string]any{"type": "response.output_text.delta", "output_index": 0, "item_id": "msg", "content_index": 0, "delta": " and final text"})
					message := map[string]any{"type": "message", "id": "msg", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": "first text and final text"}}}
					terminal := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{message})})
					reader, writer := io.Pipe()
					defer reader.Close()
					go func() {
						defer writer.Close()
						time.Sleep(2 * time.Second)
						if _, err := io.WriteString(writer, first); err != nil {
							return
						}
						time.Sleep(16 * time.Second)
						_, _ = io.WriteString(writer, lastDelta+terminal)
					}()
					transport := &excelTestHTTP{do: func(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
						return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: reader}, nil
					}}
					svc := excelPublicTestService(t, transport)
					svc.cfg.Gateway.StreamDataIntervalTimeout = 1
					svc.cfg.Gateway.OpenAIFirstOutputTimeoutSeconds = 1
					raw := excelJSON(t, excelPublicRequest(ingress, stream))
					c, w := excelTestContext(string(raw))
					ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
					defer cancel()
					c.Request = c.Request.WithContext(WithOpenAIStreamFirstTokenRectifier(ctx, 1, 1, time.Second, 500*time.Millisecond))

					result, err := excelPublicForward(svc, c, excelTestAccount(), raw, ingress)
					require.NoError(t, err, w.Body.String())
					require.True(t, result.StreamCompleted)
					require.Equal(t, "response.completed", result.UpstreamTerminalEvent)
					require.Equal(t, 100, result.Usage.InputTokens)
					require.Contains(t, w.Body.String(), "first text")
					require.Contains(t, w.Body.String(), "final text")
				})
			})
		}
	}
}

func TestExcelAdaptersRespectCallerCancellation(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%t", ingress, stream), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					first := excelFrame(t, map[string]any{"type": "response.output_text.delta", "output_index": 0, "item_id": "msg", "content_index": 0, "delta": "partial text"})
					reader, writer := io.Pipe()
					defer reader.Close()
					defer writer.Close()
					transport := &excelTestHTTP{do: func(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
						return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: reader}, nil
					}}
					svc := excelPublicTestService(t, transport)
					svc.cfg.Gateway.StreamDataIntervalTimeout = 1
					svc.cfg.Gateway.OpenAIFirstOutputTimeoutSeconds = 1
					raw := excelJSON(t, excelPublicRequest(ingress, stream))
					c, w := excelTestContext(string(raw))
					ctx, cancel := context.WithCancel(c.Request.Context())
					defer cancel()
					c.Request = c.Request.WithContext(ctx)
					go func() {
						if _, err := io.WriteString(writer, first); err == nil {
							time.Sleep(2 * time.Second)
						}
						cancel()
					}()

					result, err := excelPublicForward(svc, c, excelTestAccount(), raw, ingress)
					require.ErrorIs(t, err, context.Canceled)
					if result != nil {
						require.False(t, result.StreamCompleted)
					}
					if stream {
						require.Contains(t, w.Body.String(), "partial text")
					}
					_, err = io.WriteString(writer, "upstream body closed")
					require.ErrorIs(t, err, io.ErrClosedPipe)
				})
			})
		}
	}
}

func TestExcelSSEHTTPRetryHintWaitIsHonored(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		attempts := 0
		started := time.Now()
		transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
			attempts++
			wire := excelFrame(t, map[string]any{"type": "error", "error": map[string]any{"code": "rate_limit_exceeded"}})
			if attempts == 2 {
				wire = excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{})})
			}
			return &http.Response{StatusCode: 200, Header: http.Header{"Retry-After-Ms": []string{"1500"}}, Body: io.NopCloser(strings.NewReader(wire))}, nil
		}}
		s := excelPublicTestService(t, transport)
		s.settingService = excelRuntimeSettings(t, "[1]", "50", "error")
		s.cfg.Gateway.OpenAIFirstOutputTimeoutSeconds = 1
		raw := excelJSON(t, excelPublicRequest("responses", true))
		c, w := excelTestContext(string(raw))
		result, err := excelPublicForward(s, c, excelTestAccount(), raw, "responses")
		require.NoError(t, err, w.Body.String())
		require.True(t, result.StreamCompleted)
		require.Equal(t, 2, attempts)
		require.GreaterOrEqual(t, time.Since(started), 1400*time.Millisecond)
	})
}

func TestExcelPublicHTTPAndSSEShareRetryTags(t *testing.T) {
	for _, tags := range []string{"[]", "[1]", "[1,1]"} {
		t.Run(tags, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				attempts := 0
				transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					attempts++
					if attempts == 1 {
						return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After-Ms": []string{"23"}}, Body: io.NopCloser(strings.NewReader(`{"error":{"code":"rate_limit_exceeded"}}`))}, nil
					}
					wire := excelFrame(t, map[string]any{"type": "response.created", "response": map[string]any{"id": "discarded"}})
					if attempts == 2 {
						wire += excelFrame(t, map[string]any{"type": "response.failed", "response": map[string]any{"status": "failed", "error": map[string]any{"code": "rate_limit_exceeded"}}})
					} else {
						wire = excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{})})
					}
					return &http.Response{StatusCode: 200, Header: http.Header{"X-Request-Id": []string{"attempt-" + strconv.Itoa(attempts)}}, Body: io.NopCloser(strings.NewReader(wire))}, nil
				}}
				s := excelPublicTestService(t, transport)
				s.settingService = excelRuntimeSettings(t, tags, "50", "error")
				s.cfg.Gateway.OpenAIFirstOutputTimeoutSeconds = 1
				raw := excelJSON(t, excelPublicRequest("responses", true))
				c, w := excelTestContext(string(raw))
				result, err := excelPublicForward(s, c, excelTestAccount(), raw, "responses")
				expected := map[string]int{"[]": 1, "[1]": 2, "[1,1]": 3}[tags]
				require.Equal(t, expected, attempts)
				if expected == 3 {
					require.NoError(t, err, w.Body.String())
					require.True(t, result.StreamCompleted)
					require.NotContains(t, w.Body.String(), "discarded")
					require.Equal(t, "attempt-3", result.RequestID)
					require.NotEqual(t, "attempt-2", w.Header().Get("X-Request-Id"))
				} else {
					require.Error(t, err)
				}
			})
		})
	}
}

func TestExcelLocalUsageRequiresSuccessfulDelivery(t *testing.T) {
	result := &OpenAIForwardResult{ExcelLocalUsageCaptured: true, UpstreamEndpoint: excelResponsesEndpoint, UpstreamTerminalEvent: "response.completed"}
	require.False(t, result.HasExcelBillableUsage())
	require.False(t, result.SucceededForScheduling())
	result.StreamCompleted = true
	require.True(t, result.HasExcelBillableUsage())
	require.True(t, result.SucceededForScheduling())
	result.UpstreamError = true
	require.False(t, result.HasExcelBillableUsage())
	require.False(t, result.SucceededForScheduling())
	result.ExcelLocalUsageCaptured = false
	result.ResponsesFinalUsageCaptured = true
	require.True(t, result.HasExcelBillableUsage())
}
