package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

// Keep raw reads separate from adapter output; a comment is a real body byte
// even though the adapter discards it and emits business events much later.
type excelFirstByteBody struct {
	chunks    []string
	delay     time.Duration
	err       error
	firstAt   time.Time
	readTimes []time.Time
}

func (b *excelFirstByteBody) Read(p []byte) (int, error) {
	if len(b.chunks) == 0 {
		return 0, b.err
	}
	time.Sleep(b.delay)
	b.readTimes = append(b.readTimes, time.Now())
	n := copy(p, b.chunks[0])
	b.chunks[0] = b.chunks[0][n:]
	if b.chunks[0] == "" {
		b.chunks = b.chunks[1:]
	}
	if n > 0 && b.firstAt.IsZero() {
		b.firstAt = time.Now()
	}
	if len(b.chunks) == 0 {
		return n, b.err
	}
	return n, nil
}

func (b *excelFirstByteBody) Close() error { return nil }

func TestExcelFirstByteAcrossIngress(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%v", ingress, stream), func(t *testing.T) {
				wire := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{})})
				body := &excelFirstByteBody{chunks: []string{": upstream heartbeat\n\n", wire}, delay: 60 * time.Millisecond, err: io.EOF}
				var requestAt time.Time
				transport := &excelTestHTTP{do: func(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					requestAt = time.Now()
					time.Sleep(30 * time.Millisecond)
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: body}, nil
				}}
				s := excelPublicTestService(t, transport)
				raw := excelJSON(t, excelPublicRequest(ingress, stream))
				c, w := excelTestContext(string(raw))
				result, err := excelPublicForward(s, c, excelTestAccount(), raw, ingress)
				require.NoError(t, err, w.Body.String())
				require.NotNil(t, result.FirstByteMs)
				require.Nil(t, result.FirstTokenMs, "empty output cannot supply a token")
				require.Nil(t, result.StreamFirstEventMs)
				require.GreaterOrEqual(t, *result.FirstByteMs, 90, "include response header wait")
				require.InDelta(t, body.firstAt.Sub(requestAt).Milliseconds(), *result.FirstByteMs, 20, "use the raw comment, not the later adapted event")
				usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
				usageService := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
				usageService.accountRepo = &excelResourceAccountRepo{parent: excelTestParent(), route: excelTestAccount()}
				require.NoError(t, usageService.RecordUsage(context.Background(), &OpenAIRecordUsageInput{Result: result, APIKey: &APIKey{ID: 12}, User: &User{ID: 11}, Account: excelTestAccount(), OriginalModel: result.Model, UpstreamEndpoint: result.UpstreamEndpoint}))
				require.NotNil(t, usageRepo.lastLog)
				require.Equal(t, result.FirstByteMs, usageRepo.lastLog.FirstByteMs)
			})
		}
	}
}

func TestExcelTTFTSelectedAttemptAcrossIngress(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, retry := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/retry=%v", ingress, retry), func(t *testing.T) {
				created := excelFrame(t, map[string]any{"type": "response.created", "response": map[string]any{"id": "resp_excel", "status": "in_progress"}})
				empty := excelFrame(t, map[string]any{"type": "response.output_text.delta", "output_index": 0, "item_id": "msg", "content_index": 0, "delta": ""})
				delta := excelFrame(t, map[string]any{"type": "response.output_text.delta", "output_index": 0, "item_id": "msg", "content_index": 0, "delta": "first text"})
				message := map[string]any{"type": "message", "id": "msg", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": "first text"}}}
				completed := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{message})})
				attempts := 0
				var selected *excelFirstByteBody
				var selectedAt time.Time
				transport := &excelTestHTTP{do: func(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					attempts++
					if retry && attempts == 1 {
						time.Sleep(100 * time.Millisecond)
						limited := excelFrame(t, map[string]any{"type": "error", "error": map[string]any{"code": "rate_limit_exceeded"}})
						return &http.Response{StatusCode: 200, Header: http.Header{"Retry-After-Ms": []string{"30"}}, Body: io.NopCloser(strings.NewReader(limited))}, nil
					}
					selectedAt = time.Now()
					time.Sleep(20 * time.Millisecond)
					selected = &excelFirstByteBody{chunks: []string{": heartbeat\n\n", created, empty, delta, completed}, delay: 30 * time.Millisecond, err: io.EOF}
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: selected}, nil
				}}
				s := excelPublicTestService(t, transport)
				if retry {
					s.settingService = excelRuntimeSettings(t, "[1]", "50", "error")
				}
				raw := excelJSON(t, excelPublicRequest(ingress, true))
				c, w := excelTestContext(string(raw))
				result, err := excelPublicForward(s, c, excelTestAccount(), raw, ingress)
				require.NoError(t, err, w.Body.String())
				require.NotNil(t, result.FirstByteMs)
				require.NotNil(t, result.FirstTokenMs)
				require.NotNil(t, result.StreamFirstEventMs)
				require.GreaterOrEqual(t, *result.FirstTokenMs, 135)
				require.Len(t, selected.readTimes, 5)
				require.InDelta(t, selected.readTimes[3].Sub(selectedAt).Milliseconds(), *result.FirstTokenMs, 25, "use selected attempt output, excluding prior attempts and backoff")
				require.GreaterOrEqual(t, *result.StreamFirstEventMs, 85, "ignore created and empty delta")
				require.InDelta(t, *result.FirstTokenMs, *result.FirstByteMs+*result.StreamFirstEventMs, 1)
				usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
				usageService := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
				usageService.accountRepo = &excelResourceAccountRepo{parent: excelTestParent(), route: excelTestAccount()}
				require.NoError(t, usageService.RecordUsage(context.Background(), &OpenAIRecordUsageInput{Result: result, APIKey: &APIKey{ID: 12}, User: &User{ID: 11}, Account: excelTestAccount(), OriginalModel: result.Model, UpstreamEndpoint: result.UpstreamEndpoint}))
				require.Equal(t, result.FirstTokenMs, usageRepo.lastLog.FirstTokenMs)
				require.Equal(t, result.StreamFirstEventMs, usageRepo.lastLog.StreamFirstEventMs)
			})
		}
	}
}

func TestExcelTTFTModes(t *testing.T) {
	for _, mode := range []string{OpenAITTFTModeSemantic, OpenAITTFTModeVisible} {
		for _, wire := range []string{
			`{"type":"response.created"}`,
			`{"type":"response.output_text.delta","delta":""}`,
			`{"type":"response.completed","response":{"output":[]}}`,
			`{"type":"response.failed"}`,
		} {
			event := excelObject(t, []byte(wire))
			require.False(t, excelStreamDataStartsTTFT([]byte(wire), event["type"].(string), mode), wire)
		}
		wire := []byte(`{"type":"response.output_text.delta","delta":"hello"}`)
		require.True(t, excelStreamDataStartsTTFT(wire, "response.output_text.delta", mode))
		structural := []byte(`{"type":"response.output_item.added","item":{"type":"function_call","arguments":""}}`)
		require.Equal(t, mode == OpenAITTFTModeSemantic, excelStreamDataStartsTTFT(structural, "response.output_item.added", mode))
	}
}

func TestExcelResponsesStreamingTimingAndFirstEvents(t *testing.T) {
	created := map[string]any{"type": "response.created", "response": map[string]any{"id": "resp_excel", "status": "in_progress"}}
	delta := map[string]any{"type": "response.output_text.delta", "output_index": 0, "item_id": "msg", "content_index": 0, "delta": "first text"}
	message := map[string]any{"type": "message", "id": "msg", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": "first text"}}}
	completed := map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{message})}
	body := &excelFirstByteBody{chunks: []string{excelFrame(t, created), excelFrame(t, delta), excelFrame(t, completed)}, err: io.EOF}
	transport := &excelTestHTTP{do: func(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: body}, nil
	}}
	raw := excelJSON(t, excelPublicRequest("responses", true))
	c, w := excelTestContext(string(raw))
	result, err := excelPublicForward(excelPublicTestService(t, transport), c, excelTestAccount(), raw, "responses")
	require.NoError(t, err, w.Body.String())
	require.NotNil(t, result)

	var firstEvents []string
	for _, line := range strings.Split(w.Body.String(), "\n") {
		if !strings.HasPrefix(line, "data: ") || strings.TrimPrefix(line, "data: ") == "[DONE]" {
			continue
		}
		event := excelObject(t, []byte(strings.TrimPrefix(line, "data: ")))
		switch event["type"] {
		case "response.created":
			firstEvents = append(firstEvents, "response.created")
			require.Equal(t, "resp_excel", event["response"].(map[string]any)["id"])
		case "response.output_text.delta":
			firstEvents = append(firstEvents, "response.output_text.delta")
			require.Equal(t, "first text", event["delta"])
		}
	}
	require.Equal(t, []string{"response.created", "response.output_text.delta"}, firstEvents, "preserve the first events in order, exactly once")
	require.Equal(t, "resp_excel", result.ResponseID)
	require.NotNil(t, result.FirstTokenMs)
	require.NotNil(t, result.StreamFirstEventMs)
}

func TestExcelFirstByteSelectedRetry(t *testing.T) {
	cases := []struct {
		ingress string
		stream  bool
		outcome string
	}{
		{ingress: "responses", stream: false, outcome: "success"},
		{ingress: "chat", stream: true, outcome: "empty"},
		{ingress: "messages", stream: false, outcome: "http_error"},
		{ingress: "responses", stream: true, outcome: "transport_error"},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("%s/stream=%v/%s", tc.ingress, tc.stream, tc.outcome), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				excelTestFirstByteSelectedRetry(t, tc.ingress, tc.stream, tc.outcome)
			})
		})
	}
}

func excelTestFirstByteSelectedRetry(t *testing.T, ingress string, stream bool, outcome string) {
	t.Helper()
	completed := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{})})
	limited := excelFrame(t, map[string]any{"type": "error", "error": map[string]any{"code": "rate_limit_exceeded"}})
	var selected *excelFirstByteBody
	var selectedAt time.Time
	attempts := 0
	transport := &excelTestHTTP{do: func(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
		attempts++
		at := time.Now()
		status, wire := 200, completed
		if attempts == 1 {
			time.Sleep(60 * time.Millisecond)
			status, wire = 429, `{"error":{"code":"rate_limit_exceeded"}}`
		} else if attempts == 2 {
			time.Sleep(60 * time.Millisecond)
			wire = limited
		} else {
			switch outcome {
			case "empty":
				wire = ""
			case "http_error":
				status, wire = 400, `{"error":{"message":"invalid request"}}`
			case "transport_error":
				return nil, errors.New("fixture transport failure")
			}
		}
		b := &excelFirstByteBody{delay: 5 * time.Millisecond, err: io.EOF}
		if wire != "" {
			b.chunks = []string{wire}
		}
		selected, selectedAt = b, at
		return &http.Response{StatusCode: status, Header: http.Header{"X-Request-Id": []string{fmt.Sprintf("attempt-%d", attempts)}, "Retry-After-Ms": []string{"30"}}, Body: b}, nil
	}}
	s := excelPublicTestService(t, transport)
	s.settingService = excelRuntimeSettings(t, "[1,1]", "50", "error")
	raw := excelJSON(t, excelPublicRequest(ingress, stream))
	c, w := excelTestContext(string(raw))
	result, err := excelPublicForward(s, c, excelTestAccount(), raw, ingress)
	if outcome == "success" {
		require.NoError(t, err, w.Body.String())
	} else {
		require.Error(t, err)
	}
	require.Equal(t, 3, attempts)
	require.NotNil(t, result)
	expectedID := "attempt-3"
	if outcome == "transport_error" {
		expectedID = "attempt-2"
	}
	require.Equal(t, expectedID, result.RequestID)
	if outcome == "empty" {
		require.Nil(t, result.FirstByteMs, "discard the previous attempt and synthetic adapter error bytes")
	} else {
		require.NotNil(t, result.FirstByteMs)
		require.InDelta(t, selected.firstAt.Sub(selectedAt).Milliseconds(), *result.FirstByteMs, 20, "exclude previous attempts and retry delays")
	}
}

func TestExcelFirstByteReadBoundaries(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, stream := range []bool{false, true} {
			for _, readErr := range []error{io.EOF, errors.New("fixture body error")} {
				for _, hasBytes := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s/stream=%v/%v/bytes=%v", ingress, stream, readErr, hasBytes), func(t *testing.T) {
						b := &excelFirstByteBody{err: readErr}
						if hasBytes {
							b.chunks = []string{": raw comment\n\n"}
						}
						transport := &excelTestHTTP{do: func(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
							return &http.Response{StatusCode: 200, Header: http.Header{}, Body: b}, nil
						}}
						raw := excelJSON(t, excelPublicRequest(ingress, stream))
						c, _ := excelTestContext(string(raw))
						result, err := excelPublicForward(excelPublicTestService(t, transport), c, excelTestAccount(), raw, ingress)
						require.Error(t, err)
						require.NotNil(t, result)
						if hasBytes {
							require.NotNil(t, result.FirstByteMs)
						} else {
							require.Nil(t, result.FirstByteMs)
						}
					})
				}
			}
		}
	}
}

func TestExcelFirstByteIgnoresAdapterKeepalive(t *testing.T) {
	reader, writer := io.Pipe()
	defer writer.Close()
	resp := &http.Response{Header: http.Header{}, Body: reader}
	tracker := trackResponseFirstByte(resp, time.Now())
	adapter := newExcelStreamBodyWithOptions(context.Background(), resp.Body, nil, t.Name(), time.Millisecond, false, excelToolOptions{Protocol: ExcelToolProtocolJSON})
	defer adapter.Close()
	buf := make([]byte, len(": keepalive\n\n"))
	_, err := io.ReadFull(adapter, buf)
	require.NoError(t, err)
	require.Equal(t, ": keepalive\n\n", string(buf))
	require.Nil(t, tracker.Value())
	require.NoError(t, writer.Close())
	_, _ = io.Copy(io.Discard, adapter)
	<-adapter.done
	require.Nil(t, tracker.Value(), "synthetic failure events cannot supply upstream bytes")
}

func TestExcelFirstByteEncryptedRecovery(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprint(stream), func(t *testing.T) {
			wire := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{})})
			var selectedAt time.Time
			selected := &excelFirstByteBody{chunks: []string{wire}, delay: 5 * time.Millisecond, err: io.EOF}
			attempts := 0
			transport := &excelTestHTTP{do: func(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				attempts++
				if attempts == 1 {
					time.Sleep(60 * time.Millisecond)
					return &http.Response{StatusCode: 400, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"error":{"code":"invalid_encrypted_content"}}`))}, nil
				}
				selectedAt = time.Now()
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: selected}, nil
			}}
			payload := excelPublicRequest("responses", stream)
			payload["input"] = excelReasoningHistory()
			raw := excelJSON(t, payload)
			c, w := excelTestContext(string(raw))
			result, err := excelPublicForward(excelPublicTestService(t, transport), c, excelTestAccount(), raw, "responses")
			require.NoError(t, err, w.Body.String())
			require.Equal(t, 2, attempts)
			require.NotNil(t, result.FirstByteMs)
			require.InDelta(t, selected.firstAt.Sub(selectedAt).Milliseconds(), *result.FirstByteMs, 20)
		})
	}
}
