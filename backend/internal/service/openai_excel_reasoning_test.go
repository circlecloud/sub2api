package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func excelReasoningHistory() []any {
	return []any{
		map[string]any{"type": "reasoning", "id": "imported-reasoning", "encrypted_content": "imported-ciphertext", "summary": []any{map[string]any{"type": "summary_text", "text": "old summary"}}},
		map[string]any{"role": "user", "content": "original question"},
		map[string]any{"type": "function_call", "name": "lookup", "call_id": "imported-call", "arguments": `{"n":9007199254740993}`},
		map[string]any{"type": "function_call_output", "call_id": "imported-call", "output": "explicit result"},
		map[string]any{"role": "assistant", "content": "prior answer"},
		map[string]any{"role": "user", "content": "continue"},
	}
}

func TestExcelReasoningPortableHistory(t *testing.T) {
	for _, encrypted := range []any{"normal ciphertext", " \n\t", "", nil, 1} {
		t.Run(fmt.Sprint(encrypted), func(t *testing.T) {
			history := excelReasoningHistory()
			history[0].(map[string]any)["encrypted_content"] = encrypted
			before := excelJSON(t, history)
			for _, scope := range []string{t.Name(), t.Name() + "/imported-parent"} {
				out, err := replayExcelInputPrepared(history, scope, &excelPreparedTools{Protocol: ExcelToolProtocolJSON})
				require.NoError(t, err)
				text, _ := encrypted.(string)
				if text != "" {
					require.Len(t, out, len(history))
					require.Equal(t, map[string]any{"type": "reasoning", "summary": []any{}, "encrypted_content": text}, out[0])
				} else {
					require.Len(t, out, len(history)-1)
				}
				require.Equal(t, before, excelJSON(t, history))
			}
		})
	}
}

func TestExcelReasoningNormalCiphertextForward(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprint(stream), func(t *testing.T) {
			transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				raw, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				input := excelObject(t, raw)["input"].([]any)
				found := false
				for _, value := range input {
					item := value.(map[string]any)
					if item["type"] == "reasoning" {
						require.Equal(t, map[string]any{"type": "reasoning", "summary": []any{}, "encrypted_content": "imported-ciphertext"}, item)
						found = true
					}
				}
				require.True(t, found)
				wire := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{})})
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(wire))}, nil
			}}
			payload := excelPublicRequest("responses", stream)
			payload["input"] = excelReasoningHistory()
			raw := excelJSON(t, payload)
			c, _ := excelTestContext(string(raw))
			result, err := excelPublicForward(excelPublicTestService(t, transport), c, excelTestAccount(), raw, "responses")
			require.NoError(t, err)
			require.True(t, result.StreamCompleted)
			require.Equal(t, 1, transport.calls)
		})
	}
}

func TestExcelReasoningFilterPreservesExplicitHistory(t *testing.T) {
	body := map[string]any{"input": append(excelReasoningHistory(),
		map[string]any{"type": "reasoning", "summary": []any{}},
		map[string]any{"type": "message", "encrypted_content": "not reasoning"}),
		"metadata": map[string]any{"task_id": "task", "turn_id": "turn"}}
	before := excelJSON(t, body)
	kept, changed := excelWithoutEncryptedReasoning(body)
	require.True(t, changed)
	require.Equal(t, body["input"].([]any)[1:], kept["input"])
	require.Equal(t, body["metadata"], kept["metadata"])
	require.Equal(t, before, excelJSON(t, body))
	_, changed = excelWithoutEncryptedReasoning(kept)
	require.False(t, changed)
	for _, input := range []any{nil, "question", []any{}} {
		request := map[string]any{"input": input}
		out, changed := excelWithoutEncryptedReasoning(request)
		require.False(t, changed)
		require.Equal(t, request, out)
	}
}

func TestExcelReasoningRejectionClassification(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		want       bool
	}{
		{"code", `{"error":{"code":" invalid_encrypted_content ","message":"rejected"}}`, 400, true},
		{"underscore", `{"error":{"message":"Invalid ENCRYPTED_CONTENT"}}`, 400, true},
		{"hyphen", `{"detail":"invalid encrypted-content"}`, 400, true},
		{"plain text", "invalid encrypted content", 400, true},
		{"ordinary", `{"error":{"message":"invalid input"}}`, 400, false},
		{"echoed field", `{"error":{"message":"invalid model"},"input":{"encrypted_content":"cipher"}}`, 400, false},
		{"wrong separator", `{"error":{"message":"encrypted  content"}}`, 400, false},
		{"unprocessable", `{"error":{"code":"invalid_encrypted_content"}}`, 422, false},
		{"server error", "encrypted_content", 500, false},
		{"accepted stream", "invalid_encrypted_content", 200, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, excelEncryptedContentRejected(tc.status, []byte(tc.body)))
		})
	}
}

type excelReasoningBody struct {
	io.Reader
	closed  atomic.Bool
	onClose func()
}

func (b *excelReasoningBody) Close() error {
	if b.closed.CompareAndSwap(false, true) && b.onClose != nil {
		b.onClose()
	}
	return nil
}

func TestExcelReasoningHTTPRecovery(t *testing.T) {
	for _, stream := range []bool{false, true} {
		for _, tc := range []struct {
			name                                     string
			status                                   int
			errorBody                                string
			retry, failAgain, noCipher, precommitted bool
		}{
			{name: "code", status: 400, errorBody: `{"error":{"code":"invalid_encrypted_content","message":"rejected"}}`, retry: true},
			{name: "message", status: 400, errorBody: `{"error":{"message":"Invalid ENCRYPTED-CONTENT"}}`, retry: true},
			{name: "once", status: 400, errorBody: `{"error":{"code":"invalid_encrypted_content","message":"recovery rejected"}}`, retry: true, failAgain: true},
			{name: "ordinary", status: 400, errorBody: `{"error":{"code":"invalid_input","message":"ordinary rejection"}}`},
			{name: "422", status: 422, errorBody: `{"error":{"code":"invalid_encrypted_content","message":"encrypted_content rejected"}}`},
			{name: "no ciphertext", status: 400, errorBody: `{"error":{"code":"invalid_encrypted_content","message":"rejected"}}`, noCipher: true},
			{name: "control SSE committed", status: 400, errorBody: `{"error":{"code":"invalid_encrypted_content"}}`, retry: true, precommitted: true},
		} {
			t.Run(fmt.Sprintf("%s/stream=%v", tc.name, stream), func(t *testing.T) {
				if tc.precommitted && !stream {
					t.Skip("control SSE applies to streaming delivery")
				}
				var sent []map[string]any
				var bodies []*excelReasoningBody
				transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					raw, err := io.ReadAll(req.Body)
					require.NoError(t, err)
					sent = append(sent, excelObject(t, raw))
					status, wire := tc.status, tc.errorBody
					if len(sent) > 1 && !tc.failAgain {
						status = 200
						wire = excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{})})
					}
					b := &excelReasoningBody{Reader: strings.NewReader(wire)}
					bodies = append(bodies, b)
					return &http.Response{StatusCode: status, Header: http.Header{"X-Request-Id": []string{fmt.Sprintf("attempt-%d", len(sent))}}, Body: b}, nil
				}}
				payload := excelPublicRequest("responses", stream)
				history := excelReasoningHistory()
				if tc.noCipher {
					history = history[1:]
				}
				payload["input"] = history
				raw := excelJSON(t, payload)
				before := append([]byte(nil), raw...)
				c, w := excelTestContext(string(raw))
				if tc.precommitted {
					c.Header("Content-Type", "text/event-stream")
					_, err := c.Writer.WriteString(": keepalive\n\n")
					require.NoError(t, err)
					c.Writer.Flush()
				}
				s := excelPublicTestService(t, transport)
				s.settingService = excelRuntimeSettings(t, "[]", "50", "error")
				result, err := excelPublicForward(s, c, excelTestAccount(), raw, "responses")
				expected := 1
				if tc.retry {
					expected++
				}
				require.Len(t, sent, expected)
				if tc.retry && !tc.failAgain {
					require.NoError(t, err, w.Body.String())
					require.True(t, result.StreamCompleted)
					require.Equal(t, "attempt-2", result.RequestID)
				} else {
					require.Error(t, err)
					original := excelObject(t, []byte(tc.errorBody))["error"].(map[string]any)["message"].(string)
					require.Contains(t, w.Body.String(), original)
					requireExcelDiagnostic(t, c, original, tc.status)
				}
				if tc.retry {
					kept, changed := excelWithoutEncryptedReasoning(sent[0])
					require.True(t, changed)
					require.Equal(t, kept, sent[1], "only encrypted reasoning may change, including task/turn/iteration metadata")
				}
				require.Equal(t, before, raw)
				require.Equal(t, before, excelJSON(t, payload))
				for _, b := range bodies {
					require.True(t, b.closed.Load())
				}
			})
		}
	}
}

// Bridge only recovers HTTP rejections, not errors inside an accepted SSE.
func TestExcelReasoningAcceptedStreamDoesNotRetry(t *testing.T) {
	for _, stream := range []bool{false, true} {
		for _, business := range []bool{false, true} {
			for _, kind := range []string{"error", "response.failed"} {
				t.Run(fmt.Sprintf("%s/stream=%v/business=%v", kind, stream, business), func(t *testing.T) {
					wire := excelFrame(t, map[string]any{"type": "response.created", "response": map[string]any{"id": "accepted"}})
					if business {
						wire += excelFrame(t, map[string]any{"type": "response.output_text.delta", "item_id": "a", "delta": "visible answer"})
					}
					failure := map[string]any{"code": "invalid_encrypted_content", "message": "encrypted_content rejected", "status_code": 400}
					if kind == "error" {
						wire += excelFrame(t, map[string]any{"type": kind, "error": failure})
					} else {
						wire += excelFrame(t, map[string]any{"type": kind, "response": map[string]any{"id": "accepted", "status": "failed", "error": failure}})
					}
					b := &excelReasoningBody{Reader: strings.NewReader(wire)}
					transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
						return &http.Response{StatusCode: 200, Header: http.Header{}, Body: b}, nil
					}}
					s := excelPublicTestService(t, transport)
					s.settingService = excelRuntimeSettings(t, "[1]", "50", "error")
					payload := excelPublicRequest("responses", stream)
					payload["input"] = excelReasoningHistory()
					raw := excelJSON(t, payload)
					c, _ := excelTestContext(string(raw))
					result, err := excelPublicForward(s, c, excelTestAccount(), raw, "responses")
					require.Error(t, err)
					require.False(t, result.StreamCompleted)
					require.Equal(t, 1, transport.calls)
					require.True(t, b.closed.Load())
				})
			}
		}
	}
}



func TestExcelReasoningRecoveryCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := &excelReasoningBody{Reader: strings.NewReader(`{"error":{"code":"invalid_encrypted_content"}}`), onClose: cancel}
	transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
		return &http.Response{StatusCode: 400, Header: http.Header{}, Body: b}, nil
	}}
	payload := excelPublicRequest("responses", false)
	payload["input"] = excelReasoningHistory()
	raw := excelJSON(t, payload)
	c, _ := excelTestContext(string(raw))
	c.Request = c.Request.WithContext(ctx)
	_, err := excelPublicForward(excelPublicTestService(t, transport), c, excelTestAccount(), raw, "responses")
	require.Error(t, err)
	require.Equal(t, 1, transport.calls)
	require.True(t, b.closed.Load())
}
