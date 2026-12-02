package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func excelRepairTestJSON(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	require.NoError(t, err)
	return string(encoded)
}

func excelRepairTestFrame(t *testing.T, event map[string]any) string {
	t.Helper()
	return "event: " + event["type"].(string) + "\ndata: " + excelRepairTestJSON(t, event) + "\n\n"
}

func excelRepairTestUsage(in, out int) map[string]any {
	return map[string]any{"input_tokens": in, "output_tokens": out, "total_tokens": in + out}
}

func excelRepairTestTokens(t *testing.T, usage map[string]any) int {
	t.Helper()
	value, err := excelExactUsageInteger(usage["input_tokens"])
	require.NoError(t, err)
	return value
}

func excelRepairTestTerminal(t *testing.T, id string, output []any, usage map[string]any) string {
	t.Helper()
	return excelRepairTestFrame(t, map[string]any{"type": "response.completed", "response": map[string]any{"id": id, "status": "completed", "output": output, "usage": usage}})
}

func excelRepairTestRound(t *testing.T, output []any, usage map[string]any) *excelHiddenRound {
	t.Helper()
	round, err := excelReadHiddenRound(context.Background(), io.NopCloser(strings.NewReader(excelRepairTestTerminal(t, "resp_original", output, usage))), excelHiddenReadOptions{})
	require.NoError(t, err)
	return round
}

func excelRepairTestPrepared(t *testing.T) (*excelPreparedTools, []byte) {
	t.Helper()
	raw := map[string]any{"parallel_tool_calls": true, "tools": []any{
		map[string]any{"type": "function", "name": "script", "parameters": map[string]any{"type": "object", "properties": map[string]any{"code": map[string]any{"type": "string"}}, "required": []any{"code"}, "additionalProperties": false}},
		map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object", "properties": map[string]any{"q": map[string]any{"type": "string"}}, "required": []any{"q"}, "additionalProperties": false}},
	}}
	prepared, err := prepareExcelTools(raw, ExcelToolProtocolJSON)
	require.NoError(t, err)
	prepared.options.Protocol = ExcelToolProtocolJSON
	body := []byte(excelRepairTestJSON(t, map[string]any{"model": "selected-model", "reasoning_effort": "high", "metadata": map[string]any{"task_id": "task_x", "turn_id": "turn_x", "agent_iteration": "7"}, "input": []any{
		map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_file", "file_id": "uploaded_file"}}},
		map[string]any{"type": "context_management", "value": "keep"}, map[string]any{"type": "compaction_trigger", "value": "last"},
	}}))
	return prepared, body
}

func excelRepairTestCall(t *testing.T, id, code string, valid bool) map[string]any {
	t.Helper()
	var arguments any = map[string]any{"code": code}
	if !valid {
		arguments = excelRepairTestJSON(t, arguments)
	}
	inner := excelRepairTestJSON(t, map[string]any{"name": "script", "arguments": arguments})
	outer := map[string]any{"summary": "Call script", "code": inner, "extended_summary": "Client tool arguments", "destructive": false, "references": []any{}}
	return map[string]any{"type": "function_call", "id": "item_" + id, "call_id": id, "name": "run_officejs", "status": "completed", "arguments": excelRepairTestJSON(t, outer)}
}

func excelRepairTestWrapper(t *testing.T, id, name string, args map[string]any) map[string]any {
	t.Helper()
	code := excelRepairTestJSON(t, map[string]any{"name": name, "arguments": args})
	return map[string]any{"type": "function_call", "id": "item_" + id, "call_id": id, "name": "run_officejs", "status": "completed", "arguments": excelRepairTestJSON(t, map[string]any{"summary": "Call client tool", "code": code, "extended_summary": "Client tool arguments", "destructive": false, "references": []any{}})}
}

func TestExcelRepairUsageExactMaximumSumAndOverflow(t *testing.T) {
	if strconv.IntSize < 64 {
		t.Skip("large usage requires 64-bit int")
	}
	large := json.Number("9007199254740993")
	first := map[string]any{"input_tokens": large, "output_tokens": json.Number("2.0"), "input_tokens_details": map[string]any{"cached_tokens": json.Number("1e2"), "cached_tokens_details": map[string]any{"text_tokens": json.Number("9007199254740993")}}}
	maximum, err := excelUsageMaximum(first, map[string]any{"input_tokens": json.Number("9007199254740992"), "output_tokens": 7})
	require.NoError(t, err)
	usage, err := excelExactUsage(maximum)
	require.NoError(t, err)
	require.Equal(t, int(9007199254740993), usage.InputTokens)
	require.Equal(t, 7, usage.OutputTokens)
	require.Equal(t, 100, usage.CacheReadInputTokens)
	require.Equal(t, int(9007199254740993), maximum["input_tokens_details"].(map[string]any)["cached_tokens_details"].(map[string]any)["text_tokens"])
	total, err := excelUsageSum(maximum, excelRepairTestUsage(2, 3))
	require.NoError(t, err)
	require.Equal(t, int(9007199254740995), total["input_tokens"])
	_, err = excelUsageSum(map[string]any{"input_tokens": int(^uint(0) >> 1), "output_tokens": 0}, excelRepairTestUsage(1, 0))
	require.Error(t, err)
	for _, invalid := range []any{json.Number("1.5"), json.Number("-1"), json.Number("1/1"), json.Number("1e4097"), "1", nil, json.Number("9223372036854775808")} {
		_, err := excelExactUsage(map[string]any{"input_tokens": invalid, "output_tokens": 0})
		require.Error(t, err, "%v", invalid)
	}
}

func TestExcelRepairConfirmedPartialUsageProjection(t *testing.T) {
	require.Nil(t, excelConfirmedUsageProjection(nil))
	require.Nil(t, excelConfirmedUsageProjection(map[string]any{}))
	partial := map[string]any{"input_tokens": json.Number("7.0"), "input_tokens_details": map[string]any{"cached_tokens": 2}}
	projected := excelConfirmedUsageProjection(partial)
	usage, err := excelExactUsage(projected)
	require.NoError(t, err)
	require.Equal(t, 7, usage.InputTokens)
	require.Zero(t, usage.OutputTokens)
	require.Equal(t, 2, usage.CacheReadInputTokens)
	require.NotContains(t, partial, "output_tokens")
	prefix := excelRepairTestFrame(t, map[string]any{"type": "response.in_progress", "response": map[string]any{"usage": excelRepairTestUsage(9, 4)}})
	round, err := excelReadHiddenRound(context.Background(), io.NopCloser(strings.NewReader(prefix+excelRepairTestTerminal(t, "resp", []any{}, partial))), excelHiddenReadOptions{})
	require.Error(t, err)
	require.False(t, round.validated)
	require.Equal(t, 9, excelRepairTestTokens(t, round.Usage))
}

func TestExcelHiddenReaderTracksRawIdentitiesAndRealTerminal(t *testing.T) {
	call := excelRepairTestCall(t, "opaque_call", "return 1;\n", true)
	delete(call, "id")
	added := cloneExcelObject(call)
	added["status"], added["arguments"] = "in_progress", ""
	stream := excelRepairTestFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": added}) +
		excelRepairTestFrame(t, map[string]any{"type": "response.function_call_arguments.delta", "output_index": 0, "delta": call["arguments"]}) +
		excelRepairTestFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": call}) +
		excelRepairTestTerminal(t, "resp_x", []any{call}, excelRepairTestUsage(3, 5))
	round, err := excelReadHiddenRound(context.Background(), io.NopCloser(strings.NewReader(stream)), excelHiddenReadOptions{})
	require.NoError(t, err)
	require.True(t, round.validated)
	require.True(t, round.BusinessSeen)
	require.Equal(t, "opaque_call", round.Output[0].(map[string]any)["call_id"])
	for _, changedID := range []any{"late_id", []any{"id"}, map[string]any{"id": 1}} {
		t.Run(fmt.Sprint(changedID), func(t *testing.T) {
			final := cloneExcelObject(call)
			final["id"] = changedID
			broken := strings.TrimSuffix(stream, excelRepairTestTerminal(t, "resp_x", []any{call}, excelRepairTestUsage(3, 5))) + excelRepairTestTerminal(t, "resp_x", []any{final}, excelRepairTestUsage(3, 5))
			_, err := excelReadHiddenRound(context.Background(), io.NopCloser(strings.NewReader(broken)), excelHiddenReadOptions{})
			require.Error(t, err)
		})
	}
	_, err = excelReadHiddenRound(context.Background(), io.NopCloser(strings.NewReader(strings.Split(stream, "event: response.completed")[0]+"data: [DONE]\n\n")), excelHiddenReadOptions{})
	require.Error(t, err)
}

func TestExcelHiddenReaderTerminalOmissionNativeEvidenceAndUsage(t *testing.T) {
	call := excelRepairTestCall(t, "call_x", "x", true)
	stream := excelRepairTestFrame(t, map[string]any{"type": "response.in_progress", "response": map[string]any{"id": "resp_x", "usage": excelRepairTestUsage(9, 4)}}) +
		excelRepairTestFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": call}) +
		excelRepairTestTerminal(t, "resp_x", []any{}, excelRepairTestUsage(2, 1))
	round, err := excelReadHiddenRound(context.Background(), io.NopCloser(strings.NewReader(stream)), excelHiddenReadOptions{})
	require.Error(t, err)
	require.Equal(t, 9, round.Usage["input_tokens"])
	stream = excelRepairTestFrame(t, map[string]any{"type": "response.web_search_call.searching"}) + excelRepairTestTerminal(t, "resp_x", []any{}, excelRepairTestUsage(2, 1))
	round, err = excelReadHiddenRound(context.Background(), io.NopCloser(strings.NewReader(stream)), excelHiddenReadOptions{})
	require.NoError(t, err)
	require.True(t, round.NativeExecution)
	stream = excelRepairTestFrame(t, map[string]any{"type": "response.in_progress", "response": map[string]any{"usage": excelRepairTestUsage(9, 4)}}) +
		excelRepairTestFrame(t, map[string]any{"type": "error", "code": "rate_limit_exceeded"})
	round, err = excelReadHiddenRound(context.Background(), io.NopCloser(strings.NewReader(stream)), excelHiddenReadOptions{})
	require.Error(t, err)
	require.False(t, round.BusinessSeen)
	require.Equal(t, "rate_limit_exceeded", round.RetryEvent["code"])
	require.Equal(t, 9, round.Usage["input_tokens"])
}

func TestExcelHiddenReaderBlankDeltaOwnership(t *testing.T) {
	blank := excelRepairTestFrame(t, map[string]any{"type": "response.output_text.delta", "output_index": 0, "content_index": 0, "delta": " "})
	text := map[string]any{"type": "message", "id": "msg_no_owner", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": "  "}}}
	wire := blank + blank + excelRepairTestTerminal(t, "resp_no_owner", []any{text}, excelRepairTestUsage(1, 1))
	round, err := excelReadHiddenRound(context.Background(), io.NopCloser(strings.NewReader(wire)), excelHiddenReadOptions{BlankLimit: 2})
	require.NoError(t, err)
	require.True(t, round.validated)
	_, err = excelReadHiddenRound(context.Background(), io.NopCloser(strings.NewReader(blank+blank)), excelHiddenReadOptions{BlankLimit: 2})
	require.ErrorContains(t, err, "without a terminal")
	require.NotContains(t, err.Error(), "blank_delta_limit")
}

func TestExcelHiddenReaderLimitsBlankAndTruncated(t *testing.T) {
	output := make([]any, excelHiddenMaxItems+1)
	for i := range output {
		output[i] = map[string]any{"type": "message", "id": fmt.Sprint("msg_", i), "content": []any{}}
	}
	atLimit, err := excelReadHiddenRound(context.Background(), io.NopCloser(strings.NewReader(excelRepairTestTerminal(t, "resp_x", output[:excelHiddenMaxItems], excelRepairTestUsage(1, 1)))), excelHiddenReadOptions{})
	require.NoError(t, err)
	require.Len(t, atLimit.Output, excelHiddenMaxItems)
	_, err = excelReadHiddenRound(context.Background(), io.NopCloser(strings.NewReader(excelRepairTestTerminal(t, "resp_x", output, excelRepairTestUsage(1, 1)))), excelHiddenReadOptions{})
	require.Error(t, err)
	blank := excelRepairTestFrame(t, map[string]any{"type": "response.output_text.delta", "output_index": 0, "item_id": "msg_blank", "content_index": 0, "delta": " "})
	_, err = excelReadHiddenRound(context.Background(), io.NopCloser(strings.NewReader(blank+blank)), excelHiddenReadOptions{BlankLimit: 2})
	require.ErrorContains(t, err, "upstream_blank_delta_limit")
	truncated := excelRepairTestFrame(t, map[string]any{"type": "response.incomplete", "response": map[string]any{"id": "resp_x", "status": "incomplete", "output": []any{}, "usage": excelRepairTestUsage(1, 1), "incomplete_details": map[string]any{"reason": "max_output_tokens"}}})
	round, err := excelReadHiddenRound(context.Background(), io.NopCloser(strings.NewReader(truncated)), excelHiddenReadOptions{AllowTruncated: true})
	require.NoError(t, err)
	require.Equal(t, "response.incomplete", round.Terminal)
	_, err = excelRepairWrappers(round)
	require.Error(t, err)
}

type excelRepairTestBlockingBody struct {
	reader *io.PipeReader
	closed atomic.Bool
}

func (b *excelRepairTestBlockingBody) Read(p []byte) (int, error) { return b.reader.Read(p) }
func (b *excelRepairTestBlockingBody) Close() error               { b.closed.Store(true); return b.reader.Close() }

func TestExcelHiddenReaderKeepalivesAndSilenceWaitForTerminal(t *testing.T) {
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolJSON, ExcelToolProtocolRAW} {
		for _, hasOutput := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/output=%t", protocol, hasOutput), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					reader, writer := io.Pipe()
					defer writer.Close()
					body := &excelRepairTestBlockingBody{reader: reader}
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					type result struct {
						round *excelHiddenRound
						err   error
					}
					done := make(chan result, 1)
					go func() {
						round, err := excelReadHiddenRound(ctx, body, excelHiddenReadOptions{Protocol: protocol, BlankLimit: 1})
						done <- result{round, err}
					}()
					prefix := ": upstream heartbeat\n\nevent: keepalive\n\nevent: keepalive\ndata: {}\n\ndata: {\"type\":\"keepalive\"}\n\n"
					output := []any{}
					if hasOutput {
						prefix += excelRepairTestFrame(t, map[string]any{"type": "response.output_text.delta", "output_index": 0, "item_id": "message", "content_index": 0, "delta": "slow answer"})
						output = append(output, map[string]any{"type": "message", "id": "message", "content": []any{map[string]any{"type": "output_text", "text": "slow answer"}}})
					}
					_, err := io.WriteString(writer, prefix)
					require.NoError(t, err)
					time.Sleep(3 * time.Minute)
					synctest.Wait()
					require.False(t, body.closed.Load())
					require.Empty(t, done)
					_, err = io.WriteString(writer, excelRepairTestTerminal(t, "resp", output, excelRepairTestUsage(7, 3)))
					require.NoError(t, err)
					got := <-done
					require.NoError(t, got.err)
					require.True(t, got.round.validated)
					require.Equal(t, hasOutput, got.round.BusinessSeen)
					require.Equal(t, 7, excelRepairTestTokens(t, got.round.Usage))
					require.Empty(t, got.round.Extensions)
					require.True(t, body.closed.Load())
				})
			})
		}
	}
}

func TestExcelProtocolRepairSlowCorrectionRetainsBothAttemptsUsage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		prepared, requestBody := excelRepairTestPrepared(t)
		original := excelRepairTestRound(t, []any{excelRepairTestCall(t, "original", "payload", false)}, excelRepairTestUsage(5, 2))
		_, _, _, validation := prepareExcelOutput(original.Output, prepared.catalog, prepared.options)
		require.Error(t, validation)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		reader, writer := io.Pipe()
		defer writer.Close()
		body := &excelRepairTestBlockingBody{reader: reader}
		requestCtx := make(chan context.Context, 1)
		requests := 0
		cfg := excelProtocolRepairConfig{PreparedBody: requestBody, Catalog: prepared.catalog, Options: prepared.options,
			Request: func(ctx context.Context, _ []byte) (io.ReadCloser, error) {
				requests++
				requestCtx <- ctx
				return body, nil
			},
		}
		type result struct {
			round *excelHiddenRound
			err   error
		}
		done := make(chan result, 1)
		go func() {
			round, err := excelRepairProtocol(ctx, original, validation, cfg)
			done <- result{round, err}
		}()
		upstreamCtx := <-requestCtx
		corrected := excelRepairTestCall(t, "corrected", "payload", true)
		prefix := ": correction keepalive\n\nevent: keepalive\ndata: {}\n\n"
		prefix += excelRepairTestFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": corrected})
		_, err := io.WriteString(writer, prefix)
		require.NoError(t, err)
		time.Sleep(3 * time.Minute)
		synctest.Wait()
		require.NoError(t, upstreamCtx.Err())
		require.False(t, body.closed.Load())
		require.Empty(t, done)
		_, err = io.WriteString(writer, excelRepairTestTerminal(t, "resp_corrected", []any{corrected}, excelRepairTestUsage(3, 1)))
		require.NoError(t, err)
		got := <-done
		require.NoError(t, got.err)
		require.Equal(t, "response.completed", got.round.Terminal)
		require.Equal(t, 8, excelUsage(got.round.Usage).InputTokens)
		require.Equal(t, 3, excelUsage(got.round.Usage).OutputTokens)
		require.Equal(t, 1, requests)
		require.True(t, body.closed.Load())
	})
}

func TestExcelProtocolRepairFormatPreservesOperationsAndResponse(t *testing.T) {
	prepared, body := excelRepairTestPrepared(t)
	text := map[string]any{"type": "message", "id": "original_text", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": "preserve original"}}}
	code := "await sheet.run();\n  "
	original := excelRepairTestRound(t, []any{text, excelRepairTestCall(t, "original_call", code, false)}, excelRepairTestUsage(10, 3))
	_, _, _, validation := prepareExcelOutput(original.Output, prepared.catalog, prepared.options)
	require.Error(t, validation)
	var requests [][]byte
	cfg := excelProtocolRepairConfig{PreparedBody: body, Catalog: prepared.catalog, Options: prepared.options, Request: func(ctx context.Context, next []byte) (io.ReadCloser, error) {
		requests = append(requests, append([]byte{}, next...))
		corrected := excelRepairTestCall(t, "accepted_call", code, true)
		commentary := map[string]any{"type": "message", "id": "discarded_text", "content": []any{map[string]any{"type": "output_text", "text": "private correction"}}}
		return io.NopCloser(strings.NewReader(excelRepairTestTerminal(t, "resp_corrected", []any{commentary, corrected}, excelRepairTestUsage(4, 2)))), nil
	}}
	accepted, err := excelRepairProtocol(context.Background(), original, validation, cfg)
	require.NoError(t, err)
	require.Len(t, requests, 1)
	require.Equal(t, "resp_original", accepted.Response["id"])
	require.Equal(t, "original_text", accepted.Output[0].(map[string]any)["id"])
	require.Equal(t, "accepted_call", accepted.Output[1].(map[string]any)["call_id"])
	require.Equal(t, 14, excelRepairTestTokens(t, accepted.Usage))
	var request map[string]any
	require.NoError(t, decodeExcelToolJSON(requests[0], &request))
	require.Equal(t, "selected-model", request["model"])
	require.Equal(t, "high", request["reasoning_effort"])
	metadata := request["metadata"].(map[string]any)
	require.Equal(t, "task_x", metadata["task_id"])
	require.Equal(t, "turn_x", metadata["turn_id"])
	require.Equal(t, "8", metadata["agent_iteration"])
	input := request["input"].([]any)
	require.Equal(t, "context_management", input[len(input)-2].(map[string]any)["type"])
	require.Equal(t, "compaction_trigger", input[len(input)-1].(map[string]any)["type"])
	require.Contains(t, string(requests[0]), "uploaded_file")
	found := false
	for _, raw := range input {
		item := raw.(map[string]any)
		if item["type"] == "function_call_output" {
			found = true
			var feedback map[string]any
			require.NoError(t, decodeExcelToolJSON([]byte(item["output"].(string)), &feedback))
			require.Equal(t, false, feedback["executed"])
			require.Equal(t, "original_call", item["call_id"])
		}
	}
	require.True(t, found)
}

func TestExcelProtocolRepairFormatTwoRoundsAndExhaustion(t *testing.T) {
	for _, succeeds := range []bool{true, false} {
		t.Run(fmt.Sprint(succeeds), func(t *testing.T) {
			prepared, body := excelRepairTestPrepared(t)
			original := excelRepairTestRound(t, []any{excelRepairTestCall(t, "original", "same bytes\n", false)}, excelRepairTestUsage(2, 1))
			_, _, _, validation := prepareExcelOutput(original.Output, prepared.catalog, prepared.options)
			count := 0
			cfg := excelProtocolRepairConfig{PreparedBody: body, Catalog: prepared.catalog, Options: prepared.options, Request: func(ctx context.Context, next []byte) (io.ReadCloser, error) {
				count++
				var request map[string]any
				require.NoError(t, decodeExcelToolJSON(next, &request))
				require.Equal(t, strconv.Itoa(7+count), request["metadata"].(map[string]any)["agent_iteration"])
				if count == 2 {
					require.Contains(t, string(next), "corrected_1")
				}
				return io.NopCloser(strings.NewReader(excelRepairTestTerminal(t, fmt.Sprint("resp_", count), []any{excelRepairTestCall(t, fmt.Sprint("corrected_", count), "same bytes\n", succeeds && count == 2)}, excelRepairTestUsage(3, 2)))), nil
			}}
			accepted, err := excelRepairProtocol(context.Background(), original, validation, cfg)
			if succeeds {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, "protocol_repair_exhausted")
			}
			require.Equal(t, 2, count)
			require.Equal(t, 8, excelRepairTestTokens(t, accepted.Usage))
		})
	}
}

func TestExcelProtocolRepairFormatRejectsChangedRawAndNonFormatErrors(t *testing.T) {
	prepared, body := excelRepairTestPrepared(t)
	original := excelRepairTestRound(t, []any{excelRepairTestCall(t, "original", "original\n", false)}, excelRepairTestUsage(5, 2))
	_, _, _, validation := prepareExcelOutput(original.Output, prepared.catalog, prepared.options)
	count := 0
	cfg := excelProtocolRepairConfig{PreparedBody: body, Catalog: prepared.catalog, Options: prepared.options, Request: func(context.Context, []byte) (io.ReadCloser, error) {
		count++
		return io.NopCloser(strings.NewReader(excelRepairTestTerminal(t, "resp_2", []any{excelRepairTestCall(t, "new", "changed\n", true)}, excelRepairTestUsage(2, 1)))), nil
	}}
	result, err := excelRepairProtocol(context.Background(), original, validation, cfg)
	require.Error(t, err)
	require.Equal(t, 1, count)
	require.Equal(t, 7, excelRepairTestTokens(t, result.Usage))
	for _, reason := range []string{"schema_mismatch", "raw_transport_mismatch", "duplicate_call_identity", "streamed_identity_mismatch", "catalog_mismatch", "outer_invalid_json", "parallel_not_enabled"} {
		count = 0
		_, err := excelRepairProtocol(context.Background(), original, excelToolError(reason), cfg)
		require.Error(t, err)
		require.Zero(t, count, reason)
	}
}

func TestExcelProtocolRepairCustomFallbackUsesSharedIdentity(t *testing.T) {
	prepared, err := prepareExcelTools(map[string]any{"tools": []any{map[string]any{"type": "custom", "name": "patch"}}}, ExcelToolProtocolJSON)
	require.NoError(t, err)
	prepared.options.Protocol = ExcelToolProtocolJSON
	for _, nativeID := range []any{nil, "", json.Number("7"), []any{"bad"}, map[string]any{"bad": true}, "native_item"} {
		t.Run(fmt.Sprint(nativeID), func(t *testing.T) {
			callID := "opaque_custom_call"
			envelope := excelRepairTestJSON(t, map[string]any{"name": "patch", "args": "preserved bytes\n"})
			native := map[string]any{"type": "function_call", "id": nativeID, "call_id": callID, "name": "run_officejs", "status": "completed", "arguments": excelRepairTestJSON(t, map[string]any{"summary": "Call patch", "code": envelope, "extended_summary": "Client tool arguments", "destructive": false, "references": []any{}})}
			candidate := map[string]any{}
			require.NoError(t, excelApplyCallIdentity(native, candidate, prepared.catalog["patch"], true, false))
			message := map[string]any{"type": "message", "id": candidate["id"], "content": []any{}}
			round := excelRepairTestRound(t, []any{message, native}, excelRepairTestUsage(1, 1))
			_, _, _, validation := prepareExcelOutput(round.Output, prepared.catalog, prepared.options)
			require.Error(t, validation)
			require.Error(t, excelRepairOriginalIdentities(round, prepared.catalog, prepared.options))
			message["id"] = "independent_message"
			round = excelRepairTestRound(t, []any{message, native}, excelRepairTestUsage(1, 1))
			require.NoError(t, excelRepairOriginalIdentities(round, prepared.catalog, prepared.options))
		})
	}
}

func TestExcelProtocolRepairHistoryPairsCustomResults(t *testing.T) {
	prepared, err := prepareExcelTools(map[string]any{"tools": []any{
		map[string]any{"type": "custom", "name": "exec"},
		map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object"}},
	}}, ExcelToolProtocolJSON)
	require.NoError(t, err)
	prepared.options.Protocol = ExcelToolProtocolJSON
	const callID = "call_repair_history_exec"
	encoded, err := excelEncodeToolOuter(ExcelToolProtocolJSON, "", "exec", "custom", "text('ready')")
	require.NoError(t, err)
	customWrapper := map[string]any{"type": "function_call", "name": "run_officejs", "id": "fc_repair_history_exec", "call_id": callID, "status": "completed", "arguments": encoded}
	alias := cloneExcelObject(customWrapper)
	alias["name"] = "functions.run_officejs"
	wrappedFunction := excelRepairTestWrapper(t, callID, "lookup", map[string]any{"cell": "A1"})
	directFunction := map[string]any{"type": "function_call", "name": "lookup", "id": "fc_repair_lookup", "call_id": callID, "status": "completed", "arguments": `{"cell":"A1"}`}
	directCustom := map[string]any{"type": "custom_tool_call", "name": "exec", "id": "ctc_repair_exec", "call_id": callID, "input": "text('ready')"}
	for _, tc := range []struct {
		name   string
		call   map[string]any
		typ    string
		itemID any
		kind   string
	}{
		{"wrapped custom", customWrapper, "custom_tool_call_output", "ctco_repair_exec", "custom"},
		{"transport alias", alias, "custom_tool_call_output", "ctco_repair_exec", "custom"},
		{"direct custom", directCustom, "custom_tool_call_output", "ctco_repair_exec", "custom"},
		{"historical function result", customWrapper, "function_call_output", nil, "custom"},
		{"synthetic function feedback", customWrapper, "function_call_output", "fco_repair_feedback", "custom"},
		{"ordinary function result", directFunction, "function_call_output", "fco_repair_lookup", "function"},
		{"wrapped function with custom result", wrappedFunction, "custom_tool_call_output", "ctco_repair_exec", ""},
		{"ordinary function with custom result", directFunction, "custom_tool_call_output", "ctco_repair_exec", ""},
		{"direct custom with function result", directCustom, "function_call_output", "fco_repair_feedback", ""},
		{"wrapped custom with missing result ID", customWrapper, "custom_tool_call_output", nil, ""},
		{"wrapped custom with old result ID", customWrapper, "custom_tool_call_output", "fc_repair_exec", ""},
		{"wrapped custom with non-string result ID", customWrapper, "custom_tool_call_output", 12, ""},
		{"wrapped custom with empty result ID suffix", customWrapper, "custom_tool_call_output", "ctco_", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := map[string]any{"type": tc.typ, "call_id": callID, "output": "ready"}
			if tc.itemID != nil {
				result["id"] = tc.itemID
			}
			body := excelJSON(t, map[string]any{"input": []any{tc.call, result}})
			history, err := excelSummarizeRepairHistory(body, prepared.catalog, prepared.options)
			if tc.kind == "" {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, 1, history.count)
			require.Len(t, history.operations, 1)
			require.Equal(t, tc.kind, history.operations[0].kind)
		})
	}
	result := map[string]any{"type": "custom_tool_call_output", "id": "ctco_repair_exec", "call_id": callID, "output": "ready"}
	orphan := cloneExcelObject(result)
	orphan["call_id"] = "other_call"
	for _, input := range [][]any{{customWrapper, orphan}, {customWrapper, result, result}} {
		_, err := excelSummarizeRepairHistory(excelJSON(t, map[string]any{"input": input}), prepared.catalog, prepared.options)
		require.Error(t, err)
	}
}

func TestExcelProtocolRepairUnknownRegenerationAndHistoryContinuation(t *testing.T) {
	for _, historyMode := range []string{"none", "closed", "open", "repeat", "identity"} {
		t.Run(historyMode, func(t *testing.T) {
			prepared, body := excelRepairTestPrepared(t)
			if historyMode != "none" {
				var request map[string]any
				require.NoError(t, decodeExcelToolJSON(body, &request))
				historical := excelRepairTestWrapper(t, "history_call", "lookup", map[string]any{"q": "old"})
				input := []any{historical}
				if historyMode != "open" {
					input = append(input, map[string]any{"type": "function_call_output", "call_id": "history_call", "output": "done"})
				}
				request["input"] = input
				body = []byte(excelRepairTestJSON(t, request))
			}
			original := excelRepairTestRound(t, []any{map[string]any{"type": "message", "id": "draft", "content": []any{}}, excelRepairTestWrapper(t, "unknown_call", "undeclared", map[string]any{"q": "x"})}, excelRepairTestUsage(5, 1))
			_, _, _, validation := prepareExcelOutput(original.Output, prepared.catalog, prepared.options)
			var typed excelUnknownToolWrapperError
			require.ErrorAs(t, validation, &typed)
			count := 0
			cfg := excelProtocolRepairConfig{PreparedBody: body, Catalog: prepared.catalog, Options: prepared.options, Request: func(ctx context.Context, next []byte) (io.ReadCloser, error) {
				count++
				if historyMode == "none" {
					require.NotContains(t, string(next), "unknown_call")
					require.NotContains(t, string(next), "function_call_output")
				} else {
					require.Contains(t, string(next), "unknown_call")
					require.Contains(t, string(next), "function_call_output")
				}
				q, id := "new", "accepted_call"
				if historyMode == "repeat" {
					q = "old"
				}
				if historyMode == "identity" {
					id = "history_call"
				}
				return io.NopCloser(strings.NewReader(excelRepairTestTerminal(t, "resp_accepted", []any{excelRepairTestWrapper(t, id, "lookup", map[string]any{"q": q})}, excelRepairTestUsage(2, 1)))), nil
			}}
			result, err := excelRepairProtocol(context.Background(), original, validation, cfg)
			if historyMode == "none" || historyMode == "closed" {
				require.NoError(t, err)
				require.Equal(t, "resp_accepted", result.Response["id"])
				require.Len(t, result.Output, 1)
			} else {
				require.Error(t, err)
			}
			if historyMode == "open" {
				require.Zero(t, count)
			} else {
				require.Equal(t, 1, count)
			}
		})
	}
}

// Emit bounded comment lines without allocating a complete hidden response.
type excelRepairTestCommentReader struct {
	remaining int
	position  int
}

func (r *excelRepairTestCommentReader) Read(p []byte) (int, error) {
	if r.remaining == 0 {
		return 0, io.EOF
	}
	if len(p) > r.remaining {
		p = p[:r.remaining]
	}
	for i := range p {
		p[i] = 'x'
		switch r.position % 4096 {
		case 0:
			p[i] = ':'
		case 4095:
			p[i] = '\n'
		}
		r.position++
	}
	r.remaining -= len(p)
	return len(p), nil
}

func TestExcelHiddenReaderCumulativeByteBoundary(t *testing.T) {
	terminal := excelRepairTestTerminal(t, "resp_limit", []any{}, excelRepairTestUsage(1, 1))
	prefix := (excelHiddenMaxBytes - len(terminal)) / 4096 * 4096
	padding := strings.Repeat("\n", excelHiddenMaxBytes-prefix-len(terminal))
	exact := io.MultiReader(&excelRepairTestCommentReader{remaining: prefix}, strings.NewReader(padding), strings.NewReader(terminal))
	round, err := excelReadHiddenRound(context.Background(), io.NopCloser(exact), excelHiddenReadOptions{})
	require.NoError(t, err)
	require.True(t, round.validated)
	over := &excelRepairTestCommentReader{remaining: excelHiddenMaxBytes + 1}
	_, err = excelReadHiddenRound(context.Background(), io.NopCloser(over), excelHiddenReadOptions{})
	require.ErrorContains(t, err, "byte limit")
}

func TestExcelHiddenReaderContentPartAndEventIdentityValidation(t *testing.T) {
	message := map[string]any{"type": "message", "id": "msg", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "refusal", "refusal": "not available"}}}
	part := message["content"].([]any)[0].(map[string]any)
	stream := excelRepairTestFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": map[string]any{"type": "message", "id": "msg", "role": "assistant", "status": "in_progress", "content": []any{}}}) + excelRepairTestFrame(t, map[string]any{"type": "response.content_part.done", "item_id": "msg", "output_index": 0, "content_index": 0, "part": part})
	_, err := excelReadHiddenRound(context.Background(), io.NopCloser(strings.NewReader(stream+excelRepairTestTerminal(t, "resp", []any{message}, excelRepairTestUsage(1, 1)))), excelHiddenReadOptions{})
	require.NoError(t, err)
	changed := cloneExcelObject(message)
	changed["content"] = []any{}
	_, err = excelReadHiddenRound(context.Background(), io.NopCloser(strings.NewReader(stream+excelRepairTestTerminal(t, "resp", []any{changed}, excelRepairTestUsage(1, 1)))), excelHiddenReadOptions{})
	require.Error(t, err)
	wrongIdentity := excelRepairTestFrame(t, map[string]any{"type": "response.refusal.delta", "item_id": "different", "output_index": 0, "content_index": 0, "delta": "not available"})
	_, err = excelReadHiddenRound(context.Background(), io.NopCloser(strings.NewReader(stream+wrongIdentity)), excelHiddenReadOptions{})
	require.Error(t, err)
}

func TestExcelProtocolRepairHeaderWaitCancellationClosesLateBody(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	started, release := make(chan struct{}), make(chan struct{})
	reader, writer := io.Pipe()
	defer writer.Close()
	body := &excelRepairTestBlockingBody{reader: reader}
	finished := make(chan error, 1)
	go func() {
		_, err := excelRequestProtocolRepair(ctx, func(context.Context, []byte) (io.ReadCloser, error) { close(started); <-release; return body, nil }, nil, time.Minute)
		finished <- err
	}()
	<-started
	cancel()
	require.Error(t, <-finished)
	close(release)
	require.Eventually(t, body.closed.Load, time.Second, time.Millisecond)
}

func TestExcelProtocolRepairProtocolAndParallelIneligibility(t *testing.T) {
	for _, mode := range []string{"protocol_mismatch", "parallel"} {
		t.Run(mode, func(t *testing.T) {
			prepared, body := excelRepairTestPrepared(t)
			var output []any
			if mode == "protocol_mismatch" {
				arguments, err := excelEncodeToolOuter(ExcelToolProtocolRAW, strings.Repeat("a", 32), "lookup", "function", map[string]any{"q": "raw bytes"})
				require.NoError(t, err)
				output = []any{excelRepairTestCall(t, "first", "preserved bytes", false), map[string]any{"type": "function_call", "id": "item_raw", "call_id": "call_raw", "name": "run_officejs", "status": "completed", "arguments": arguments}}
			} else {
				prepared.options.parallel = false
				output = []any{excelRepairTestCall(t, "first", "raw bytes", false), excelRepairTestCall(t, "second", "other bytes", true)}
			}
			original := excelRepairTestRound(t, output, excelRepairTestUsage(5, 2))
			_, _, _, validation := prepareExcelOutput(original.Output, prepared.catalog, prepared.options)
			require.Error(t, validation)
			require.True(t, excelFormatRepairError(validation), "the leading format error must not hide an ineligible sibling/mode")
			calls := 0
			_, err := excelRepairProtocol(context.Background(), original, validation, excelProtocolRepairConfig{PreparedBody: body, Catalog: prepared.catalog, Options: prepared.options, Request: func(context.Context, []byte) (io.ReadCloser, error) {
				calls++
				return nil, errors.New("unexpected correction")
			}})
			require.Error(t, err)
			require.Zero(t, calls)
		})
	}
}

func TestExcelHiddenReaderAddedAndLifecyclePayloadPrefixes(t *testing.T) {
	for _, source := range []string{"added", "lifecycle"} {
		for _, nativeType := range []string{"function_call", "custom_tool_call"} {
			for _, validPrefix := range []bool{false, true} {
				t.Run(fmt.Sprint(source, "/", nativeType, "/", validPrefix), func(t *testing.T) {
					final := excelRepairTestCall(t, "call", "preserved", true)
					field := "arguments"
					if nativeType == "custom_tool_call" {
						final = map[string]any{"type": "custom_tool_call", "id": "custom_item", "call_id": "custom_call", "name": "patch", "status": "completed", "input": "preserved"}
						field = "input"
					}
					added := cloneExcelObject(final)
					added["status"] = "in_progress"
					added[field] = "revised payload"
					if validPrefix {
						added[field] = final[field].(string)[:1]
					}
					var prefix string
					if source == "added" {
						prefix = excelRepairTestFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": added})
					} else {
						prefix = excelRepairTestFrame(t, map[string]any{"type": "response.in_progress", "response": map[string]any{"id": "resp", "output": []any{added}}})
					}
					round, err := excelReadHiddenRound(context.Background(), io.NopCloser(strings.NewReader(prefix+excelRepairTestTerminal(t, "resp", []any{final}, excelRepairTestUsage(1, 1)))), excelHiddenReadOptions{})
					if validPrefix {
						require.NoError(t, err)
						require.True(t, round.validated)
					} else {
						require.Error(t, err)
						require.False(t, round.validated)
					}
				})
			}
		}
	}
}

func TestExcelHiddenReaderRejectsNativePayloadEventTypeMismatch(t *testing.T) {
	for _, order := range []string{"added_first", "delta_first", "terminal_only"} {
		for _, nativeType := range []string{"function_call", "custom_tool_call"} {
			t.Run(order+"/"+nativeType, func(t *testing.T) {
				final := excelRepairTestCall(t, "call", "raw", true)
				field, wrongField, wrongEvent := "arguments", "input", "response.custom_tool_call_input.delta"
				if nativeType == "custom_tool_call" {
					final = map[string]any{"type": "custom_tool_call", "id": "custom_item", "call_id": "custom_call", "name": "patch", "status": "completed", "input": "raw"}
					field, wrongField, wrongEvent = "input", "arguments", "response.function_call_arguments.delta"
				}
				added := cloneExcelObject(final)
				added["status"], added[field] = "in_progress", ""
				final[wrongField] = "wrong event payload"
				addedFrame := excelRepairTestFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": added})
				deltaFrame := excelRepairTestFrame(t, map[string]any{"type": wrongEvent, "output_index": 0, "delta": "wrong event payload"})
				prefix := addedFrame + deltaFrame
				if order == "delta_first" {
					prefix = deltaFrame + addedFrame
				}
				if order == "terminal_only" {
					prefix = deltaFrame
				}
				round, err := excelReadHiddenRound(context.Background(), io.NopCloser(strings.NewReader(prefix+excelRepairTestTerminal(t, "resp", []any{final}, excelRepairTestUsage(1, 1)))), excelHiddenReadOptions{})
				require.Error(t, err)
				require.False(t, round.validated)
			})
		}
	}
}

func TestExcelHiddenReaderDoneSnapshotsAreImmutable(t *testing.T) {
	for _, kind := range []string{"arguments", "text"} {
		for _, identical := range []bool{false, true} {
			t.Run(fmt.Sprint(kind, "/", identical), func(t *testing.T) {
				var doneFirst, doneSecond map[string]any
				var output []any
				if kind == "arguments" {
					call := excelRepairTestCall(t, "call", "raw", true)
					doneFirst = map[string]any{"type": "response.function_call_arguments.done", "output_index": 0, "arguments": ""}
					doneSecond = cloneExcelObject(doneFirst)
					doneSecond["arguments"] = call["arguments"]
					output = []any{call}
				} else {
					doneFirst = map[string]any{"type": "response.output_text.done", "output_index": 0, "content_index": 0, "text": "A"}
					doneSecond = cloneExcelObject(doneFirst)
					doneSecond["text"] = "AB"
					output = []any{map[string]any{"type": "message", "id": "msg", "content": []any{map[string]any{"type": "output_text", "text": "AB"}}}}
				}
				if identical {
					doneFirst = cloneExcelObject(doneSecond)
				}
				stream := excelRepairTestFrame(t, doneFirst) + excelRepairTestFrame(t, doneSecond) + excelRepairTestTerminal(t, "resp", output, excelRepairTestUsage(1, 1))
				round, err := excelReadHiddenRound(context.Background(), io.NopCloser(strings.NewReader(stream)), excelHiddenReadOptions{})
				if identical {
					require.NoError(t, err)
					require.True(t, round.validated)
				} else {
					require.Error(t, err)
					require.False(t, round.validated)
				}
			})
		}
	}
}

func TestExcelHiddenReaderFinalTerminalOwnsBareErrorHints(t *testing.T) {
	for _, permission := range []any{nil, "true", false, true} {
		t.Run(fmt.Sprint(permission), func(t *testing.T) {
			bare := map[string]any{"type": "error", "code": "rate_limit_exceeded", "response": map[string]any{"retryable": true}}
			final := map[string]any{"id": "resp", "status": "failed", "output": []any{}, "error": map[string]any{"code": "final_failure"}, "usage": excelRepairTestUsage(100, 20)}
			if permission != nil {
				final["retryable"] = permission
			}
			stream := excelRepairTestFrame(t, bare) + excelRepairTestFrame(t, map[string]any{"type": "response.failed", "response": final})
			round, err := excelReadHiddenRound(context.Background(), io.NopCloser(strings.NewReader(stream)), excelHiddenReadOptions{})
			require.Error(t, err)
			require.Equal(t, "response.failed", round.RetryEvent["type"])
			allowed, known := excelResponseRetryable(round.RetryEvent)
			expected, valid := permission.(bool)
			require.Equal(t, valid, known)
			require.Equal(t, expected, allowed)
			require.Equal(t, 100, excelRepairTestTokens(t, round.Usage))
			require.False(t, round.BusinessSeen)
		})
	}
	bare := excelRepairTestFrame(t, map[string]any{"type": "error", "code": "rate_limit_exceeded", "response": map[string]any{"retryable": true}})
	round, err := excelReadHiddenRound(context.Background(), io.NopCloser(strings.NewReader(bare)), excelHiddenReadOptions{})
	require.Error(t, err)
	require.Equal(t, "error", round.RetryEvent["type"])
	round, err = excelReadHiddenRound(context.Background(), io.NopCloser(strings.NewReader(bare+excelRepairTestTerminal(t, "resp", []any{}, excelRepairTestUsage(1, 1)))), excelHiddenReadOptions{})
	require.NoError(t, err)
	require.True(t, round.validated)
	require.Nil(t, round.RetryEvent)
	for _, invalidSuffix := range []string{"data: {invalid}\n\n", excelRepairTestFrame(t, map[string]any{"type": "response.output_text.delta", "output_index": 0, "item_id": "msg_blank", "content_index": 0, "delta": " "})} {
		round, err := excelReadHiddenRound(context.Background(), io.NopCloser(strings.NewReader(bare+invalidSuffix)), excelHiddenReadOptions{BlankLimit: 1})
		require.Error(t, err)
		require.Nil(t, round.RetryEvent)
	}
	synctest.Test(t, func(t *testing.T) {
		reader, writer := io.Pipe()
		defer writer.Close()
		body := &excelRepairTestBlockingBody{reader: reader}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go func() {
			_, _ = io.WriteString(writer, bare)
			time.Sleep(3 * time.Minute)
			cancel()
		}()
		round, err := excelReadHiddenRound(ctx, body, excelHiddenReadOptions{})
		require.ErrorIs(t, err, context.Canceled)
		require.Nil(t, round.RetryEvent)
		require.True(t, body.closed.Load())
	})
}

func TestExcelProtocolRepairIOStopsAndRetainsConfirmedUsage(t *testing.T) {
	for _, failureMode := range []string{"http", "read", "unknown_event", "usage_overflow"} {
		t.Run(failureMode, func(t *testing.T) {
			prepared, body := excelRepairTestPrepared(t)
			original := excelRepairTestRound(t, []any{excelRepairTestCall(t, "original", "payload", false)}, excelRepairTestUsage(5, 2))
			_, _, _, validation := prepareExcelOutput(original.Output, prepared.catalog, prepared.options)
			count := 0
			sentinel := errors.New("private HTTP or model guard detail")
			cfg := excelProtocolRepairConfig{PreparedBody: body, Catalog: prepared.catalog, Options: prepared.options, Request: func(context.Context, []byte) (io.ReadCloser, error) {
				count++
				if failureMode == "http" {
					return nil, sentinel
				}
				usage := excelRepairTestUsage(3, 1)
				if failureMode == "unknown_event" {
					wire := "event: response.unknown_tool_call\n\n" + excelRepairTestTerminal(t, "resp_corrected", []any{}, usage)
					return io.NopCloser(strings.NewReader(wire)), nil
				}
				if failureMode == "usage_overflow" {
					usage["input_tokens"] = int(^uint(0) >> 1)
				}
				return io.NopCloser(strings.NewReader(excelRepairTestFrame(t, map[string]any{"type": "response.in_progress", "response": map[string]any{"usage": usage}}))), nil
			}}
			result, err := excelRepairProtocol(context.Background(), original, validation, cfg)
			require.Error(t, err)
			require.NotErrorIs(t, err, sentinel)
			require.NotContains(t, err.Error(), "private HTTP")
			require.Equal(t, 1, count)
			want := 5
			if failureMode == "read" || failureMode == "unknown_event" {
				want = 8
			}
			if failureMode == "unknown_event" {
				require.ErrorContains(t, err, "response.unknown_tool_call")
				require.ErrorContains(t, err, "protocol_repair_read")
			}
			require.Equal(t, want, excelRepairTestTokens(t, result.Usage))
		})
	}
}
