//go:build unit

package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"

	"net/http"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func intelligenceChatTestSample(text string) string {
	chunk, _ := json.Marshal(map[string]any{"id": "chat-1", "model": "returned-model", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": text}, "finish_reason": "stop"}}})
	return "data: " + string(chunk) + "\n\ndata: {\"id\":\"chat-1\",\"choices\":[],\"usage\":{\"prompt_tokens\":2,\"completion_tokens\":3,\"total_tokens\":5}}\n\ndata: [DONE]\n\n"
}

func TestIntelligenceProbeWebLoginPreservesChatGPTTransport(t *testing.T) {
	bank, outputs := intelligenceLMFixture(t)
	for _, kind := range []string{AccountTypeWeb} {
		t.Run(kind, func(t *testing.T) {
			var responses []*http.Response
			for _, output := range outputs {
				responses = append(responses, newJSONResponse(http.StatusOK, "data: "+intelligenceTestSample("model", output.Text)+"\n\n"))
			}
			upstream := &queuedHTTPUpstream{responses: responses}
			svc := &AccountTestService{httpUpstream: upstream}
			account := &Account{ID: 94, Platform: PlatformOpenAI, Type: kind, Credentials: map[string]any{"access_token": "web-token"}}
			result := svc.probeLMForTest(context.Background(), account, "actual", OpenAIIntelligenceDetectionRule{Model: bank.Metadata().Models[0].ID, samplingConfigResolved: true, matchPassRate: 100, mismatchPassRate: 100, requestErrorRetryCount: 1}, bank)
			require.Equal(t, 3, result.UsedOutputs)
			require.Len(t, upstream.requests, 3)
			for _, req := range upstream.requests {
				require.Equal(t, chatgptCodexAPIURL, req.URL.String())
				require.Equal(t, "chatgpt.com", req.Host)
				require.Equal(t, "Bearer web-token", req.Header.Get("Authorization"))
				require.True(t, HTTPUpstreamRedirectsDisabled(req.Context()))
			}
		})
	}
}

func TestIntelligenceProbeAPIKeyProtocols(t *testing.T) {
	bank, outputs := intelligenceLMFixture(t)
	for _, mode := range []string{"force_responses", "force_chat_completions"} {
		t.Run(mode, func(t *testing.T) {
			var responses []*http.Response
			for _, output := range outputs {
				body := "data: " + intelligenceTestSample("returned-model", output.Text) + "\n\n"
				if mode == "force_chat_completions" {
					body = intelligenceChatTestSample(output.Text)
				}
				responses = append(responses, newJSONResponse(http.StatusOK, body))
			}
			upstream := &queuedHTTPUpstream{responses: responses}
			svc := &AccountTestService{cfg: &config.Config{}, httpUpstream: upstream}
			account := &Account{ID: 93, Platform: PlatformOpenAI, Type: "apikey", Extra: map[string]any{"openai_responses_mode": mode}, Credentials: map[string]any{
				"api_key": "test-key", "access_token": "wrong-token", "user_agent": "probe-test", "base_url": "https://probe.example/v1", "chatgpt_account_id": "oauth-account", "header_override_enabled": true,
				"header_overrides": map[string]any{"X-Probe": "safe", "Cookie": "secret", "ChatGPT-Account-Id": "forbidden", "Originator": "codex", "X-OpenAI-FedRAMP": "true", "session_id": "session", "conversation_id": "conversation", "X-Conversation-Id": "conversation", "X-Previous-Response-Id": "previous", "X-Codex-Turn-Metadata": "metadata", openAICodexTurnStateHeader: "state"},
			}}
			result := svc.probeLMForTest(context.Background(), account, "actual", OpenAIIntelligenceDetectionRule{Model: bank.Metadata().Models[0].ID, samplingConfigResolved: true, matchPassRate: 100, mismatchPassRate: 100, requestErrorRetryCount: 1}, bank)
			require.Len(t, upstream.requests, 3)
			require.Equal(t, 3, result.UsedOutputs)
			require.Equal(t, "returned-model", result.ResponseModel)
			require.Equal(t, IntelligenceUsage{InputTokens: 6, OutputTokens: 9, TotalTokens: 15}, result.Usage)
			for i, req := range upstream.requests {
				require.Equal(t, "Bearer test-key", req.Header.Get("Authorization"))
				require.Equal(t, "probe.example", req.Host)
				require.True(t, HTTPUpstreamRedirectsDisabled(req.Context()))
				// Overrides preserve raw wire casing. Inspect serialized headers so
				// canonical map lookups cannot hide either a sent or forbidden field.
				var wire bytes.Buffer
				require.NoError(t, req.Header.Write(&wire))
				wire.WriteString("\r\n")
				headers, err := textproto.NewReader(bufio.NewReader(&wire)).ReadMIMEHeader()
				require.NoError(t, err)
				require.Equal(t, []string{"safe"}, headers.Values("X-Probe"))
				require.Equal(t, "probe-test", headers.Get("User-Agent"))
				for _, name := range []string{"Cookie", "ChatGPT-Account-Id", "ChatGPT-User-Id", "X-OpenAI-FedRAMP", "Originator", "OpenAI-Beta", "session_id", "conversation_id", "X-Conversation-Id", "X-Previous-Response-Id", "X-Codex-Turn-Metadata", openAICodexTurnStateHeader} {
					require.Empty(t, headers.Values(name), name)
				}
				body := upstream.requestBodies[i]
				require.Equal(t, "actual", gjson.GetBytes(body, "model").String())
				if mode == "force_chat_completions" {
					require.Equal(t, "/v1/chat/completions", req.URL.Path)
					require.True(t, gjson.GetBytes(body, "stream_options.include_usage").Bool())
					require.NotEmpty(t, gjson.GetBytes(body, "messages.0.content").String())
				} else {
					require.Equal(t, "/v1/responses", req.URL.Path)
					require.NotEmpty(t, gjson.GetBytes(body, "input.0.content.0.text").String())
				}
			}
		})
	}
}

func TestIntelligenceProbeAPIKeyRejectsInvalidConfiguration(t *testing.T) {
	bank, _ := intelligenceLMFixture(t)
	for _, tc := range []struct{ name, key, base, platform, category string }{
		{"missing_key", "", "https://probe.example", PlatformOpenAI, "credentials_unavailable"},
		{"invalid_url", "key", "://invalid", PlatformOpenAI, "request_invalid"},
		{"insecure_url", "key", "http://probe.example", PlatformOpenAI, "request_invalid"},
		{"anthropic_missing_key", "", "https://probe.example", PlatformAnthropic, "credentials_unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := &queuedHTTPUpstream{}
			svc := &AccountTestService{cfg: &config.Config{}, httpUpstream: upstream}
			account := &Account{Platform: tc.platform, Type: "apikey", Credentials: map[string]any{"api_key": tc.key, "base_url": tc.base}}
			result := svc.probeLMForTest(context.Background(), account, "actual", OpenAIIntelligenceDetectionRule{Model: bank.Metadata().Models[0].ID, samplingConfigResolved: true, matchPassRate: 100, mismatchPassRate: 100, requestErrorRetryCount: 1}, bank)
			require.Equal(t, tc.category, result.Category)
			require.Empty(t, upstream.requests)
		})
	}
}

func TestIntelligenceProbeChatErrorUsageAndRetry(t *testing.T) {
	bank, outputs := intelligenceLMFixture(t)
	for _, encoding := range []string{"json", "sse"} {
		for _, status := range []int{http.StatusBadRequest, http.StatusServiceUnavailable} {
			t.Run(fmt.Sprintf("%s/%d", encoding, status), func(t *testing.T) {
				body := `{"error":{"message":"private upstream diagnostic"},"usage":{"prompt_tokens":2,"completion_tokens":3,"total_tokens":5,"prompt_tokens_details":{"cached_tokens":1}}}`
				if encoding == "sse" {
					// Repeated snapshots are not additive usage deltas.
					body = "event: error\ndata: " + body + "\n\ndata: " + body + "\n\ndata: [DONE]\n\n"
				}
				responses := []*http.Response{newJSONResponse(status, body)}
				count := 3
				for _, output := range outputs[1:] {
					responses = append(responses, newJSONResponse(http.StatusOK, intelligenceChatTestSample(output.Text)))
				}
				upstream := &queuedHTTPUpstream{responses: responses}
				svc := &AccountTestService{cfg: &config.Config{}, httpUpstream: upstream, openaiGatewayService: &OpenAIGatewayService{billingService: intelligenceCostBilling()}}
				account := &Account{ID: 95, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "mock", "base_url": "https://probe.example"}, Extra: map[string]any{"openai_responses_mode": "force_chat_completions"}}
				result := svc.probeLMForTest(context.Background(), account, "gpt-5.4", OpenAIIntelligenceDetectionRule{Model: bank.Metadata().Models[0].ID, samplingConfigResolved: true, matchPassRate: 100, mismatchPassRate: 100, requestErrorRetryCount: 1}, bank)
				require.Len(t, upstream.requests, count)
				require.Equal(t, count, result.Samples)
				require.Equal(t, IntelligenceUsage{InputTokens: int64(2 * count), OutputTokens: int64(3 * count), TotalTokens: int64(5 * count)}, result.Usage)
				require.NotNil(t, result.TotalCost)
				require.InDelta(t, 0.0000262+float64(count-1)*0.000028, *result.TotalCost, 1e-12)
				require.Equal(t, intelligenceHTTPFailureReason(status), result.Category)
				require.Equal(t, 2, result.UsedOutputs)
				require.Contains(t, []string{"match", "mismatch"}, result.Comparison.Status)
				require.Equal(t, "failed", result.Execution.Status)
				raw, err := json.Marshal(result)
				require.NoError(t, err)
				require.NotContains(t, string(raw), "private upstream diagnostic")
			})
		}
	}
}

func TestIntelligenceChatErrorUsageRequiresMeasuredCounters(t *testing.T) {
	for _, usage := range []string{`{}`, `{"prompt_tokens":2}`, `{"prompt_tokens":null,"completion_tokens":3}`, `{"prompt_tokens":-2,"completion_tokens":3}`, `{"prompt_tokens":2,"completion_tokens":3,"prompt_tokens_details":{"cached_tokens":4}}`} {
		r := intelligenceResponse{}
		r.consumeChatErrorUsage([]byte(`{"usage":` + usage + `}`))
		require.False(t, r.usageComplete, usage)
	}
}

func TestIntelligenceChatCompletionsRequiresSafeCompletion(t *testing.T) {
	for _, tc := range []struct{ name, body, category string }{
		{"valid", intelligenceChatTestSample("answer"), "sampled"},
		{"truncated", "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"answer\"}}]}\n\n", "missing_terminal"},
		{"upstream_error", "data: {\"error\":{\"message\":\"secret\"}}\n\n", "upstream_error"},
		{"tool", "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{}]}}]}\n\n", "tool_call"},
		{"length", strings.Replace(intelligenceChatTestSample("answer"), "stop", "length", 1), "response_incomplete"},
		{"negative_usage", strings.Replace(intelligenceChatTestSample("answer"), `"prompt_tokens":2`, `"prompt_tokens":-2`, 1), "invalid_usage"},
		{"multiple_choices", "data: {\"choices\":[{\"index\":0},{\"index\":1}]}\n\n", "response_error"},
		{"after_finish", intelligenceChatTestSample("answer") + "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"extra\"}}]}\n\n", "response_error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := intelligenceResponse{}
			r.readChatCompletions(strings.NewReader(tc.body))
			require.Equal(t, tc.category, r.result("").Category)
		})
	}
}

func TestIntelligenceChatCompletionsUsageAndCancellation(t *testing.T) {
	r := intelligenceResponse{}
	r.readChatCompletions(strings.NewReader(strings.Replace(intelligenceChatTestSample("answer"), `"prompt_tokens":2,`, "", 1)))
	require.Equal(t, "sampled", r.result("").Category)
	require.False(t, r.usageComplete)
	r = intelligenceResponse{onDelta: func(string) error { return context.Canceled }}
	r.readChatCompletions(strings.NewReader(intelligenceChatTestSample("answer")))
	require.Equal(t, "cancelled", r.result("").Category)
	require.Empty(t, r.text.String())
}

func TestIntelligenceSharedRequestBuilderPreservesCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	builder := &OpenAIGatewayService{cfg: &config.Config{}}
	account := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	target, err := builder.openAIResponsesTargetURL(account)
	require.NoError(t, err)
	require.Equal(t, "https://api.openai.com/v1/responses", target)
	req, err := builder.buildOpenAIAuthenticatedRequest(ctx, account, target, []byte(`{"model":"test"}`), "test-key")
	require.NoError(t, err)
	require.Equal(t, "Bearer test-key", req.Header.Get("Authorization"))
	require.Equal(t, "api.openai.com", req.Host)
	cancel()
	require.ErrorIs(t, req.Context().Err(), context.Canceled)
}

func intelligenceTestSample(model, text string) string {
	raw, _ := json.Marshal(map[string]any{"type": "response.completed", "response": map[string]any{"model": model, "status": "completed", "usage": map[string]any{"input_tokens": 2, "output_tokens": 3, "total_tokens": 5}, "output": []any{map[string]any{"id": "msg", "type": "message", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": text}}}}}})
	done, _ := json.Marshal(map[string]any{"type": "response.output_item.done", "output_index": 0, "item": gjson.ParseBytes(raw).Get("response.output.0").Value()})
	return string(done) + "\n\ndata: " + string(raw)
}

func TestIntelligencePreviewBeforeTerminal(t *testing.T) {
	reader, writer := io.Pipe()
	progress := make(chan string, 2)
	finished := make(chan struct{})
	r := intelligenceResponse{onDelta: func(delta string) error { progress <- delta; return nil }}
	go func() { r.read(reader); close(finished) }()
	t.Cleanup(func() { reader.Close(); writer.Close() })
	_, err := io.WriteString(writer, "data: {\"type\":\"response.output_item.added\",\"response_id\":\"r\",\"output_index\":0,\"item\":{\"id\":\"msg\",\"type\":\"message\",\"role\":\"assistant\"}}\n\n")
	require.NoError(t, err)
	for _, delta := range []string{"first ", "second"} {
		raw, _ := json.Marshal(map[string]any{"type": "response.output_text.delta", "response_id": "r", "item_id": "msg", "output_index": 0, "delta": delta})
		_, err = io.WriteString(writer, "data: "+string(raw)+"\n\n")
		require.NoError(t, err)
		select {
		case got := <-progress:
			require.Equal(t, delta, got)
		case <-time.After(time.Second):
			t.Fatal("preview buffered until terminal")
		}
		select {
		case <-finished:
			t.Fatal("stream ended before terminal")
		default:
		}
	}
	_, err = io.WriteString(writer, "data: "+intelligenceTestSample("model", "final only")+"\n\n")
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	<-finished
	require.Equal(t, "first second", r.preview.String())
	require.Equal(t, "final only", r.text.String())
	require.Equal(t, "sampled", r.result("").Category)
}

func TestIntelligencePreviewSafety(t *testing.T) {
	for _, tc := range []struct{ name, kind, role, id, delta, failure string }{
		{"assistant", "message", "assistant", "msg", "preview", ""},
		{"user", "message", "user", "msg", "", ""},
		{"tool", "function_call", "assistant", "msg", "", ""},
		{"reasoning", "reasoning", "assistant", "msg", "", ""},
		{"identity", "message", "assistant", "other", "", "response_error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			r := intelligenceResponse{onDelta: func(delta string) error { got += delta; return nil }}
			added, _ := json.Marshal(map[string]any{"type": "response.output_item.added", "output_index": 0, "item": map[string]any{"id": "msg", "type": tc.kind, "role": tc.role}})
			r.consume(added)
			delta, _ := json.Marshal(map[string]any{"type": "response.output_text.delta", "output_index": 0, "item_id": tc.id, "delta": "preview"})
			r.consume(delta)
			require.Equal(t, tc.delta, got)
			require.Empty(t, r.text.String())
			require.Equal(t, tc.failure, r.failure)
			require.NotEqual(t, "sampled", r.result("").Category)
		})
	}
	r := intelligenceResponse{}
	r.consume([]byte(`{"type":"response.output_text.delta","delta":"unidentified"}`))
	require.Empty(t, r.preview.String())
	r.consume([]byte(`{"type":"response.output_item.added","output_index":0,"item":{"id":"msg","type":"message","role":"assistant"}}`))
	large, _ := json.Marshal(map[string]any{"type": "response.output_text.delta", "item_id": "msg", "output_index": 0, "delta": strings.Repeat("x", (256<<10)+1)})
	r.consume(large)
	require.Equal(t, "output_budget_exceeded", r.failure)
	require.Empty(t, r.preview.String())
}

func TestIntelligenceTimeoutBudgets(t *testing.T) {
	require.Equal(t, 120*time.Second, intelligenceSampleTimeout)
	require.Equal(t, 180*time.Second, intelligenceSampleExtendedTimeout)
	require.Equal(t, 3, intelligenceSamples)
	require.Equal(t, 600*time.Second, intelligenceRoundTimeout)
	require.Equal(t, 630*time.Second, IntelligenceManualTimeout)
}

func TestIntelligenceSampleContextBudgets(t *testing.T) {
	t.Run("initial timeout", func(t *testing.T) {
		ctx, progress, cancel := intelligenceSampleContext(context.Background(), intelligenceSampleBudget{20 * time.Millisecond, time.Second})
		defer cancel()
		<-ctx.Done()
		require.ErrorIs(t, context.Cause(ctx), context.DeadlineExceeded)
		require.ErrorIs(t, ctx.Err(), context.Canceled, "the initial timer expires before the hard deadline")
		progress()
		require.ErrorIs(t, context.Cause(ctx), context.DeadlineExceeded)
	})
	t.Run("one extension with fixed deadline", func(t *testing.T) {
		ctx, progress, cancel := intelligenceSampleContext(context.Background(), intelligenceSampleBudget{40 * time.Millisecond, 160 * time.Millisecond})
		defer cancel()
		deadline, ok := ctx.Deadline()
		require.True(t, ok)
		progress()
		select {
		case <-ctx.Done():
			t.Fatal("valid progress must preserve the sample past its initial budget")
		case <-time.After(80 * time.Millisecond):
		}
		for i := 0; i < 100; i++ {
			progress()
		}
		after, _ := ctx.Deadline()
		require.Equal(t, deadline, after)
		<-ctx.Done()
		require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
	})
	t.Run("parent cancellation", func(t *testing.T) {
		parent, cancelParent := context.WithCancel(context.Background())
		ctx, progress, cancel := intelligenceSampleContext(parent, intelligenceSampleBudget{time.Second, 2 * time.Second})
		defer cancel()
		progress()
		cancelParent()
		<-ctx.Done()
		require.ErrorIs(t, context.Cause(ctx), context.Canceled)
	})
	t.Run("parent deadline", func(t *testing.T) {
		parent, cancelParent := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancelParent()
		ctx, progress, cancel := intelligenceSampleContext(parent, intelligenceSampleBudget{time.Second, 2 * time.Second})
		defer cancel()
		progress()
		want, _ := parent.Deadline()
		got, _ := ctx.Deadline()
		require.Equal(t, want, got)
		<-ctx.Done()
		require.ErrorIs(t, context.Cause(ctx), context.DeadlineExceeded)
	})
	t.Run("concurrent progress and cancellation", func(t *testing.T) {
		ctx, progress, cancel := intelligenceSampleContext(context.Background(), intelligenceSampleBudget{time.Millisecond, 10 * time.Millisecond})
		defer cancel()
		var workers sync.WaitGroup
		for i := 0; i < 20; i++ {
			workers.Add(1)
			go func() {
				defer workers.Done()
				progress()
				cancel()
			}()
		}
		workers.Wait()
		require.Error(t, ctx.Err())
	})
	t.Run("cleanup is final", func(t *testing.T) {
		ctx, progress, cancel := intelligenceSampleContext(context.Background(), intelligenceSampleBudget{20 * time.Millisecond, 40 * time.Millisecond})
		cancel()
		progress()
		require.ErrorIs(t, context.Cause(ctx), context.Canceled)
	})
}

func TestIntelligenceProgressRequiresValidatedOutput(t *testing.T) {
	added := `{"type":"response.output_item.added","output_index":0,"item":{"id":"msg","type":"message","role":"assistant"}}`
	for _, tc := range []struct {
		name, setup, event string
		want               int
	}{
		{"assistant item", "", added, 1},
		{"reasoning item", "", `{"type":"response.output_item.added","output_index":0,"item":{"id":"reason","type":"reasoning","status":"in_progress"}}`, 1},
		{"matched text", added, `{"type":"response.output_text.delta","item_id":"msg","output_index":0,"delta":"text"}`, 1},
		{"completed text", "", `{"type":"response.output_item.done","output_index":0,"item":{"id":"msg","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"text"}]}}`, 1},
		{"created", "", `{"type":"response.created","response":{"id":"r"}}`, 0},
		{"heartbeat", "", `{"type":"ping"}`, 0},
		{"unidentified item", "", `{"type":"response.output_item.added","item":{"type":"message","role":"assistant"}}`, 0},
		{"bad index", "", `{"type":"response.output_item.added","output_index":"bad","item":{"type":"message","role":"assistant"}}`, 0},
		{"negative index", "", `{"type":"response.output_item.added","output_index":-1,"item":{"id":"msg","type":"message","role":"assistant"}}`, 0},
		{"numeric identity", "", `{"type":"response.output_item.added","output_index":0,"item":{"id":42,"type":"message","role":"assistant"}}`, 0},
		{"tool item", "", `{"type":"response.output_item.added","output_index":0,"item":{"id":"tool","type":"function_call"}}`, 0},
		{"wrong role", "", `{"type":"response.output_item.added","output_index":0,"item":{"id":"msg","type":"message","role":"user"}}`, 0},
		{"failed item", "", `{"type":"response.output_item.added","output_index":0,"item":{"id":"msg","type":"message","role":"assistant","status":"failed"}}`, 0},
		{"duplicate item", added, added, 0},
		{"empty delta", added, `{"type":"response.output_text.delta","item_id":"msg","output_index":0,"delta":""}`, 0},
		{"unknown delta", "", `{"type":"response.output_text.delta","item_id":"msg","output_index":0,"delta":"text"}`, 0},
		{"conflicting delta", added, `{"type":"response.output_text.delta","item_id":"other","output_index":0,"delta":"text"}`, 0},
		{"malformed", "", `{`, 0},
		{"incomplete text", "", `{"type":"response.output_item.done","output_index":0,"item":{"id":"msg","type":"message","role":"assistant","status":"in_progress","content":[{"type":"output_text","text":"text"}]}}`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := intelligenceResponse{}
			if tc.setup != "" {
				r.consume([]byte(tc.setup))
			}
			count := 0
			r.onProgress = func() { count++ }
			r.consume([]byte(tc.event))
			require.Equal(t, tc.want, count)
		})
	}
}

func TestIntelligenceCompletedProgressRequiresTypedIdentityAndText(t *testing.T) {
	for _, terminal := range []bool{false, true} {
		for _, tc := range []struct {
			name            string
			id, index, text any
			valid           bool
		}{
			{"valid", "msg", 0, "text", true},
			{"numeric identity", 42, 0, "text", false},
			{"negative index", "msg", -1, "text", false},
			{"string index", "msg", "0", "text", false},
			{"fractional index", "msg", 0.5, "text", false},
			{"numeric text", "msg", 0, 123, false},
			{"boolean text", "msg", 0, true, false},
			{"null text", "msg", 0, nil, false},
			{"empty text", "msg", 0, "", false},
		} {
			t.Run(fmt.Sprintf("terminal_%t/%s", terminal, tc.name), func(t *testing.T) {
				item := map[string]any{"id": tc.id, "type": "message", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": tc.text}}}
				event := map[string]any{"type": "response.output_item.done", "output_index": tc.index, "item": item}
				if terminal {
					event = map[string]any{"type": "response.completed", "response": map[string]any{"status": "completed", "output": []any{item}}}
				}
				payload, err := json.Marshal(event)
				require.NoError(t, err)
				progress := 0
				r := intelligenceResponse{onProgress: func() { progress++ }}
				r.consume(payload)
				if tc.valid && !terminal {
					require.Equal(t, 1, progress)
					require.Equal(t, "text", r.text.String())
				} else {
					require.Zero(t, progress)
				}
				if _, ok := tc.text.(string); !ok {
					require.Equal(t, "invalid_response", r.failure)
					require.Empty(t, r.text.String(), "non-string output must not become evidence")
				}
				if terminal {
					require.Empty(t, r.text.String(), "terminal metadata does not supply completed-item text")
				}
			})
		}
	}
}

func TestIntelligenceResponseCancellationReadPriority(t *testing.T) {
	for _, terminal := range []struct {
		name, frame string
		cancelled   bool
	}{
		{"cancel_event", "event: response.cancelled\ndata: {}\n\n", true},
		{"cancel_status", "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"cancelled\"}}\n\n", true},
		{"completed", "data: {\"type\":\"response.completed\"}\n\n", false},
		{"failed", "data: {\"type\":\"response.failed\"}\n\n", false},
		{"incomplete", "data: {\"type\":\"response.incomplete\"}\n\n", false},
	} {
		for _, read := range []struct {
			name string
			err  error
		}{
			{"cancelled", context.Canceled},
			{"wrapped_cancelled", errors.Join(errors.New("fixture body closed"), context.Canceled)},
			{"unexpected_eof", io.ErrUnexpectedEOF},
		} {
			t.Run(terminal.name+"/"+read.name, func(t *testing.T) {
				observed := intelligenceResponse{}
				observed.read(io.MultiReader(strings.NewReader(terminal.frame), intelligenceProbeReadFailure{err: read.err}))
				want := "stream_error"
				// Only an explicit cancellation outranks a later canceled read.
				if terminal.cancelled && errors.Is(read.err, context.Canceled) {
					want = "cancelled"
				}
				require.Equal(t, want, observed.result("").Category)
				require.ErrorIs(t, observed.readError, read.err)
			})
		}
	}
}

func TestIntelligenceResponseTerminalFixtures(t *testing.T) {
	final := intelligenceTestSample("upstream", "final secret")
	empty := `{"type":"response.done","response":{"status":"completed","output":[]}}`
	for _, tc := range []struct {
		name           string
		frames         []string
		category, text string
	}{
		{"normal", []string{final}, "sampled", "final secret"},
		{"reasoning only", []string{`{"type":"response.completed","response":{"output":[{"type":"reasoning","summary":[{"text":"reasoning secret"}]}]}}`}, "missing_text", ""},
		{"empty", []string{empty}, "missing_text", ""},
		{"absent output", []string{`{"type":"response.completed","response":{}}`}, "missing_text", ""},
		{"missing role", []string{`{"type":"response.completed","response":{"output":[{"type":"message","content":[{"type":"output_text","text":"secret"}]}]}}`}, "missing_text", ""},
		{"duplicate", []string{final, final}, "sampled", "final secret"},
		{"duplicate empty", []string{final, empty}, "sampled", "final secret"},
		{"duplicate absent output", []string{final, `{"type":"response.done","response":{"status":"completed"}}`}, "sampled", "final secret"},
		{"empty then complete", []string{empty, final}, "sampled", "final secret"},
		{"conflicting answer", []string{final, intelligenceTestSample("upstream", "different secret")}, "response_error", "final secret"},
		{"conflicting status", []string{final, `{"type":"response.failed","response":{"status":"failed"}}`}, "response_error", "final secret"},
		{"different response", []string{`{"type":"response.created","response":{"id":"response-a"}}`, final, `{"type":"response.done","response":{"id":"response-b","output":[]}}`}, "response_error", "final secret"},
		{"delta not final", []string{`{"type":"response.output_text.delta","delta":"delta secret"}`, empty}, "missing_text", ""},
		{"truncated", []string{`{"type":"response.output_text.delta","delta":"delta secret"}`}, "missing_terminal", ""},
		{"truncated JSON", []string{`{"type":"response.completed","response":`}, "invalid_response", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var input strings.Builder
			for _, frame := range tc.frames {
				input.WriteString("data: " + frame + "\n\n")
			}
			var response intelligenceResponse
			response.read(strings.NewReader(input.String()))
			require.Equal(t, tc.category, response.result("").Category)
			require.Equal(t, tc.text, response.text.String())
			if strings.HasPrefix(tc.name, "duplicate") {
				require.Equal(t, 2, response.terminalCount)
				require.Equal(t, int64(5), response.usage.TotalTokens)
			}
		})
	}
}

func TestIntelligenceSampleLogWhitelist(t *testing.T) {
	var response intelligenceResponse
	response.consume([]byte(`{"type":"response.completed","response":{"id":"private-response-id","model":"private-model","status":"private-status","output":[{"type":"private-kind","role":"private-role","content":[{"text":"private-answer"}]}],"headers":{"Authorization":"private-token"}}}`))
	response.read(strings.NewReader("data: " + intelligenceTestSample("private-model", "private-final") + "\n\n"))
	var out bytes.Buffer
	response.logSample(context.Background(), slog.New(slog.NewJSONHandler(&out, nil)), "round-1", "manual", 91, 2, 25*time.Millisecond, "response_incomplete")
	for _, secret := range []string{"private-", "Authorization", "prompt", "headers", "data:"} {
		require.NotContains(t, out.String(), secret)
	}
	var logged map[string]any
	require.NoError(t, json.Unmarshal(out.Bytes(), &logged))
	require.Equal(t, "round-1", logged["round_id"])
	require.Equal(t, "manual", logged["trigger"])
	require.Equal(t, float64(2), logged["sample_index"])
	require.Equal(t, float64(25), logged["duration_ms"])
	require.Equal(t, float64(2), logged["terminal_count"])
	require.Equal(t, map[string]any{"other": float64(1), "completed": float64(1)}, logged["terminal_statuses"])
	require.Equal(t, map[string]any{"other": float64(1), "message": float64(1)}, logged["output_types"])
	require.Equal(t, map[string]any{"other": float64(1), "assistant": float64(1)}, logged["output_roles"])
	require.Equal(t, float64(len("private-final")), logged["final_text_length"])
}

type intelligenceTimeoutFixture struct{ cancel context.CancelFunc }

func (r intelligenceTimeoutFixture) Read([]byte) (int, error) {
	r.cancel()
	return 0, context.DeadlineExceeded
}
func (r intelligenceTimeoutFixture) Close() error { return nil }

func TestIntelligenceProbeTimeoutRetainsPreview(t *testing.T) {
	bank, _ := intelligenceLMFixture(t)
	ctx, stop := context.WithCancelCause(context.Background())
	defer stop(nil)
	cancel := func() { stop(context.DeadlineExceeded) }
	frames := "data: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"id\":\"msg\",\"type\":\"message\",\"role\":\"assistant\"}}\n\ndata: {\"type\":\"response.output_text.delta\",\"item_id\":\"msg\",\"output_index\":0,\"delta\":\"partial\"}\n\n"
	upstream := &queuedHTTPUpstream{responses: []*http.Response{{StatusCode: 200, Body: io.NopCloser(io.MultiReader(strings.NewReader(frames), intelligenceTimeoutFixture{cancel: cancel}))}}}
	svc := &AccountTestService{httpUpstream: upstream}
	var sample IntelligenceSample
	started := time.Now()
	result := svc.probeLMEventsForTest(ctx, &Account{ID: 91, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"access_token": "private-token"}}, "actual", OpenAIIntelligenceDetectionRule{Model: "gpt-5.4"}, func(name string, data any) error {
		if name == "sample" {
			sample = *data.(*IntelligenceSample)
		}
		return nil
	}, bank)
	require.Equal(t, "timeout", result.Category)
	require.Equal(t, "partial", sample.Answer)
	require.Equal(t, "failed", sample.Status)
	require.False(t, sample.Valid)
	deadline, ok := upstream.requests[0].Context().Deadline()
	require.True(t, ok)
	require.WithinDuration(t, started.Add(180*time.Second), deadline, time.Second)
}

func TestIntelligenceProbeTimeoutFixture(t *testing.T) {
	bank, _ := intelligenceLMFixture(t)
	ctx, stop := context.WithCancelCause(context.Background())
	defer stop(nil)
	cancel := func() { stop(context.DeadlineExceeded) }
	upstream := &queuedHTTPUpstream{responses: []*http.Response{{StatusCode: 200, Body: intelligenceTimeoutFixture{cancel: cancel}}}}
	svc := &AccountTestService{httpUpstream: upstream}
	result := svc.probeLMForTest(ctx, &Account{ID: 91, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"access_token": "private-token"}}, "actual", OpenAIIntelligenceDetectionRule{Model: "gpt-5.4"}, bank)
	require.Equal(t, "timeout", result.Category)
	require.NotEmpty(t, result.RoundID)
	require.Len(t, upstream.requests, 1)
}

func TestIntelligenceResponseVerdicts(t *testing.T) {
	for _, tc := range []struct{ name, model, text, category string }{
		{"sample", "gpt-5", " OK\n", "sampled"},
		{"answer diagnostic", "gpt-5", "ok", "sampled"},
		{"model diagnostic", "GPT-5", "OK", "sampled"},
		{"suffix diagnostic", "gpt-5-2026-01-01", "OK", "sampled"},
		{"missing model", "", "OK", "sampled"},
		{"empty answer", "gpt-5", "", "missing_text"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := intelligenceResponse{model: "gpt-5"}
			r.read(strings.NewReader("data: " + intelligenceTestSample(tc.model, tc.text) + "\n\n"))
			result := r.result("OK")
			require.Equal(t, tc.category, result.Category)
		})
	}
}
func TestIntelligenceResponseModelCannotOverrideFailure(t *testing.T) {
	r := intelligenceResponse{model: "gpt-5"}
	r.consume([]byte(`{"type":"response.created","response":{"model":"other"}}`))
	r.read(strings.NewReader("data: " + intelligenceTestSample("gpt-5", "OK") + "\n\n"))
	r.failure = "stream_error"
	result := r.result("OK")
	require.Equal(t, "stream_error", result.Category)
}
func TestIntelligenceResponseFailurePreservesVerdict(t *testing.T) {
	for _, input := range []string{
		`data: {"type":"response.output_text.delta","delta":"wrong"}` + "\n\n",
		`data: {"type":"error","model":"other","error":{"message":"no"}}` + "\n\n",
		`data: {"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"}}}` + "\n\n",
		"data: {broken}\n\n",
	} {
		r := intelligenceResponse{model: "gpt-5"}
		r.read(strings.NewReader(input))
		result := r.result("OK")
		require.NotEqual(t, "sampled", result.Category)
	}
}
func TestIntelligenceResponseEOFOutputBudget(t *testing.T) {
	for _, model := range []string{"gpt-5", "other"} {
		t.Run(model, func(t *testing.T) {
			r := intelligenceResponse{model: "gpt-5"}
			r.read(strings.NewReader("data: " + intelligenceTestSample(model, strings.Repeat(" ", 256<<10+1)+"OK")))
			result := r.result("")
			require.Equal(t, "output_budget_exceeded", result.Category)
		})
	}
}
func TestIntelligenceResponseSSEAssembly(t *testing.T) {
	r := intelligenceResponse{model: "gpt-5"}
	input := "event: response.created\r\ndata: {\"response\":{\"model\":\"gpt-5\"}}\r\n\r\n" +
		"data: {\"type\":\"response.output_text.delta\",\"delta\":\"999\"}\n\n" +
		"data: " + intelligenceTestSample("other", "OK") + "\n\n"
	r.read(strings.NewReader(input))
	require.Equal(t, "sampled", r.result("").Category)
	require.Equal(t, "OK", r.text.String())
}
func TestIntelligenceResponseOnlyFinalAssistantText(t *testing.T) {
	for _, tc := range []struct{ name, output, text, category string }{
		{"reasoning", `[{"type":"reasoning","summary":[{"text":"999"}]},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"123"}]}]`, "123", "sampled"},
		{"user", `[{"type":"message","role":"user","content":[{"type":"output_text","text":"999"}]}]`, "", "missing_text"},
		{"missing role", `[{"type":"message","content":[{"type":"output_text","text":"999"}]}]`, "", "missing_text"},
		{"tool", `[{"type":"function_call","arguments":"999"}]`, "", "tool_call"},
		{"refusal", `[{"type":"message","role":"assistant","content":[{"type":"refusal","refusal":"999"}]}]`, "", "refusal"},
		{"incomplete", `[{"type":"message","role":"assistant","status":"incomplete","content":[{"type":"output_text","text":"123"}]}]`, "", "incomplete_output"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := intelligenceResponse{}
			for index, item := range gjson.Parse(tc.output).Array() {
				raw, err := json.Marshal(map[string]any{"type": "response.output_item.done", "output_index": index, "item": item.Value()})
				require.NoError(t, err)
				r.consume(raw)
			}
			r.consume([]byte(`{"type":"response.completed","response":{"status":"completed","output":[]}}`))
			require.Equal(t, tc.text, r.text.String())
			require.Equal(t, tc.category, r.result("").Category)
		})
	}
}

func TestIntelligenceResponseDoneItems(t *testing.T) {
	done := func(id string, index int, text string) string {
		event := map[string]any{"type": "response.output_item.done", "response_id": "response-a", "item": map[string]any{"id": id, "type": "message", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": text}}}}
		if index >= 0 {
			event["output_index"] = index
		}
		raw, err := json.Marshal(event)
		require.NoError(t, err)
		return string(raw)
	}
	first := done("message-a", 0, "first")
	completed := `{"type":"response.completed","response":{"id":"response-a","status":"completed","output":[]}}`
	terminalText := `{"type":"response.completed","response":{"id":"response-a","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"terminal text"}]}]}}`
	for _, tc := range []struct {
		name, category, text string
		frames               []string
	}{
		{"empty terminal output", "sampled", "first", []string{first, completed}},
		{"terminal text cannot supply answer", "missing_text", "", []string{terminalText}},
		{"terminal text cannot replace answer", "sampled", "first", []string{first, terminalText}},
		{"text done cannot supply answer", "missing_text", "", []string{`{"type":"response.output_text.done","text":"partial"}`, terminalText}},
		{"missing terminal", "missing_terminal", "first", []string{first}},
		{"failed terminal", "response_error", "first", []string{first, `{"type":"response.failed","response":{"status":"failed"}}`}},
		{"incomplete terminal", "response_incomplete", "first", []string{first, `{"type":"response.incomplete","response":{"status":"incomplete"}}`}},
		{"response identity conflict", "response_error", "first", []string{first, strings.ReplaceAll(done("message-b", 1, "second"), "response-a", "response-b"), completed}},
		{"terminal identity conflict", "response_error", "first", []string{first, strings.ReplaceAll(completed, "response-a", "response-b")}},
		{"duplicate done", "sampled", "first", []string{first, first, completed}},
		{"duplicate by id", "sampled", "first", []string{first, done("message-a", -1, "first"), completed}},
		{"duplicate by index", "sampled", "first", []string{first, done("", 0, "first"), completed}},
		{"late index alias", "sampled", "first", []string{done("message-a", -1, "first"), first, done("", 0, "first"), completed}},
		{"legacy index zero", "sampled", "first", []string{done("", -1, "first"), done("", 0, "first"), completed}},
		{"conflicting done text", "response_error", "first", []string{first, done("message-a", 0, "changed"), completed}},
		{"conflicting item identity", "response_error", "first", []string{first, done("message-b", 0, "first"), completed}},
		{"conflicting item index", "response_error", "first", []string{first, done("message-a", 1, "first"), completed}},
		{"multiple items", "sampled", "first\nsecond", []string{first, done("message-b", 1, "second"), first, completed}},
		{"first seen ordering", "sampled", "second\nfirst", []string{done("message-b", 1, "second"), first, completed}},
		{"id only ordering", "sampled", "first\nsecond", []string{done("message-a", -1, "first"), done("message-b", -1, "second"), completed}},
		{"user done with terminal answer", "missing_text", "", []string{strings.Replace(first, `"role":"assistant"`, `"role":"user"`, 1), terminalText}},
		{"tool role with terminal answer", "missing_text", "", []string{strings.Replace(first, `"role":"assistant"`, `"role":"tool"`, 1), terminalText}},
		{"non output text", "missing_text", "", []string{strings.Replace(first, `"type":"output_text"`, `"type":"text"`, 1), terminalText}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var r intelligenceResponse
			r.read(strings.NewReader("data: " + strings.Join(tc.frames, "\n\ndata: ") + "\n\n"))
			require.Equal(t, tc.category, r.result("").Category)
			require.Equal(t, tc.text, r.text.String())
		})
	}
	t.Run("bounded empty items", func(t *testing.T) {
		var r intelligenceResponse
		for i := 0; i <= 1024; i++ {
			r.consume([]byte(done("", i, "")))
		}
		require.Equal(t, "output_budget_exceeded", r.result("").Category)
		require.Len(t, r.items, 1024)
	})
	t.Run("cumulative text budget", func(t *testing.T) {
		var r intelligenceResponse
		r.consume([]byte(done("message-a", 0, strings.Repeat("x", 128<<10))))
		r.consume([]byte(done("message-b", 1, strings.Repeat("x", 128<<10))))
		r.consume([]byte(completed))
		require.Equal(t, "output_budget_exceeded", r.result("").Category)
		require.Equal(t, 128<<10, r.text.Len())
	})
}

type intelligenceWaitingBody struct {
	ctx    context.Context
	frames *strings.Reader
}

func (r *intelligenceWaitingBody) Read(p []byte) (int, error) {
	if r.ctx.Err() != nil {
		return 0, r.ctx.Err()
	}
	n, err := r.frames.Read(p)
	if err != io.EOF {
		return n, err
	}
	<-r.ctx.Done()
	return 0, r.ctx.Err()
}

func (*intelligenceWaitingBody) Close() error { return nil }

type intelligenceDelayedBody struct {
	ctx                context.Context
	initial, completed *strings.Reader
	timer              *time.Timer
}

func (r *intelligenceDelayedBody) Read(p []byte) (int, error) {
	if r.initial != nil {
		n, err := r.initial.Read(p)
		if err != io.EOF {
			return n, err
		}
		r.initial = nil
		select {
		case <-r.ctx.Done():
			return 0, r.ctx.Err()
		case <-r.timer.C:
		}
	}
	return r.completed.Read(p)
}

func (r *intelligenceDelayedBody) Close() error {
	r.timer.Stop()
	return nil
}

func TestIntelligenceProbeProgressExtendsBothModes(t *testing.T) {
	bank, outputs := intelligenceLMFixture(t)
	for _, manual := range []bool{false, true} {
		for _, valid := range []bool{false, true} {
			t.Run(fmt.Sprintf("manual_%t_progress_%t", manual, valid), func(t *testing.T) {
				calls := 0
				var sampleCtx context.Context
				upstream := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					calls++
					if calls == 1 {
						return newJSONResponse(200, "data: "+intelligenceTestSample("actual", outputs[0].Text)+"\n\n"), nil
					}
					sampleCtx = req.Context()
					frames := "data: {\"type\":\"response.created\",\"response\":{\"id\":\"r\"}}\n\n"
					if valid {
						frames += "data: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"id\":\"msg\",\"type\":\"message\",\"role\":\"assistant\"}}\n\n"
						frames += "data: {\"type\":\"response.output_text.delta\",\"item_id\":\"msg\",\"output_index\":0,\"delta\":\"partial\"}\n\n"
					}
					return &http.Response{StatusCode: 200, Body: &intelligenceWaitingBody{sampleCtx, strings.NewReader(frames)}}, nil
				}}
				var emit IntelligenceEventSink
				if manual {
					emit = func(string, any) error { return nil }
				}
				svc := &AccountTestService{httpUpstream: upstream}
				result := svc.probeLMBudgetForTest(context.Background(), &Account{ID: 93, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"access_token": "token"}}, "actual", OpenAIIntelligenceDetectionRule{Model: "gpt-5.4"}, emit, nil, intelligenceSampleBudget{30 * time.Millisecond, 100 * time.Millisecond}, bank)
				require.Equal(t, 3, calls)
				require.Equal(t, 1, result.UsedOutputs, "unfinished extended streams are not evidence")
				require.Equal(t, "sample_timeout", result.Reason)
				require.ErrorIs(t, context.Cause(sampleCtx), context.DeadlineExceeded)
				if valid {
					require.ErrorIs(t, sampleCtx.Err(), context.DeadlineExceeded, "valid progress reaches the fixed extended deadline")
				} else {
					require.ErrorIs(t, sampleCtx.Err(), context.Canceled, "non-output events retain the initial timer")
				}
			})
		}
	}
}

func TestIntelligenceProbeSharedRoundBudget(t *testing.T) {
	bank, _ := intelligenceLMFixture(t)
	for _, extended := range []bool{false, true} {
		t.Run(fmt.Sprint(extended), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				started := time.Now()
				calls := 0
				upstream := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					calls++
					frames := ""
					if extended {
						frames = "data: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"id\":\"msg\",\"type\":\"message\",\"role\":\"assistant\"}}\n\n"
					}
					return &http.Response{StatusCode: 200, Body: &intelligenceWaitingBody{req.Context(), strings.NewReader(frames)}}, nil
				}}
				svc := &AccountTestService{httpUpstream: upstream}
				result := svc.probeLMEventsForTest(context.Background(), &Account{ID: 93, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"access_token": "token"}}, "actual", OpenAIIntelligenceDetectionRule{Model: "gpt-5.4"}, nil, bank)
				budget := intelligenceSampleTimeout
				if extended {
					budget = intelligenceSampleExtendedTimeout
				}
				require.Equal(t, intelligenceSamples*budget, time.Since(started))
				want := intelligenceSamples
				require.Equal(t, want, calls)
				require.Equal(t, calls, result.Samples)
				require.Len(t, result.Diagnostics, calls)
			})
		})
	}
}

func TestIntelligenceProbeEventCancellationRetainsCompletedEvidence(t *testing.T) {
	bank, outputs := intelligenceLMFixture(t)
	frames := "data: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"id\":\"msg\",\"type\":\"message\",\"role\":\"assistant\"}}\n\ndata: {\"type\":\"response.output_text.delta\",\"item_id\":\"msg\",\"output_index\":0,\"delta\":\"partial\"}\n\n"
	upstream := &queuedHTTPUpstream{responses: []*http.Response{
		newJSONResponse(200, "data: "+intelligenceTestSample("actual", outputs[0].Text)+"\n\n"),
		newJSONResponse(200, frames),
	}}
	svc := &AccountTestService{httpUpstream: upstream}
	result := svc.probeLMEventsForTest(context.Background(), &Account{ID: 93, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"access_token": "token"}}, "actual", OpenAIIntelligenceDetectionRule{Model: "gpt-5.4"}, func(event string, data any) error {
		if progress, ok := data.(IntelligenceProgress); event == "progress" && ok && progress.Index == 2 && progress.Delta != "" {
			return context.Canceled
		}
		return nil
	}, bank)
	require.Equal(t, 1, result.UsedOutputs)
	require.Equal(t, "unknown", result.Reason)
}

func TestIntelligenceProbeExcelPreservesParentHealth(t *testing.T) {
	bank, _ := intelligenceLMFixture(t)
	parent := excelTestParent()
	shadow := excelTestAccount()
	shadow.Credentials["model_mapping"] = map[string]any{"gpt-5.4": "gpt-5.6-sol"}
	runtime, err := ComposeExcelShadowRuntimeAccount(shadow, parent)
	require.NoError(t, err)
	repo := &openAIAccountTestRepo{mockAccountRepoForGemini: mockAccountRepoForGemini{accountsByID: map[int64]*Account{parent.ID: parent, shadow.ID: shadow}}}
	transport := &excelTestHTTP{do: func(req *http.Request, _ string, id int64, _ int) (*http.Response, error) {
		require.Equal(t, parent.ID, id)
		require.Equal(t, "Bearer parent-token", req.Header.Get("Authorization"))
		body, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		require.NotContains(t, string(body), "legacy question")
		require.NotContains(t, string(body), "input_file")
		require.Equal(t, "explicit", gjson.GetBytes(body, "model_selection").String())
		return newJSONResponse(401, `{"model":"wrong","error":"denied"}`), nil
	}}
	svc := &AccountTestService{accountRepo: repo, httpUpstream: transport, openaiGatewayService: &OpenAIGatewayService{httpUpstream: transport, rateLimitService: newExcelTestRateLimiter(t, repo)}}
	result := svc.probeLMForTest(context.Background(), runtime, "gpt-5.6-sol", OpenAIIntelligenceDetectionRule{Model: "gpt-5.4", ExpectedModelID: "gpt-5.4", Question: "legacy question", Attachments: []OpenAIIntelligenceDetectionAttachment{{Filename: "a.pdf", MIMEType: "application/pdf", DataBase64: "cGRm"}}}, bank)
	require.Equal(t, "http_401", result.Category)
	require.Equal(t, intelligenceSamples, transport.calls)
	require.Zero(t, repo.errorID)
	require.Zero(t, repo.tempUnschedID)
	require.Nil(t, repo.updatedExtra)
}
func TestIntelligenceProbeExcelParentCooldownStopsRequest(t *testing.T) {
	bank, _ := intelligenceLMFixture(t)
	for _, field := range []string{"rate_limit", "overload", "credential_error"} {
		t.Run(field, func(t *testing.T) {
			parent := excelTestParent()
			until := time.Now().Add(time.Hour)
			switch field {
			case "rate_limit":
				parent.RateLimitResetAt = &until
			case "overload":
				parent.OverloadUntil = &until
			case "credential_error":
				parent.Status, parent.ErrorMessage = StatusError, "credential unavailable"
			}
			shadow := excelTestAccount()
			shadow.Credentials["model_mapping"] = map[string]any{"gpt-5.4": "gpt-5.6-sol"}
			runtime, err := ComposeExcelShadowRuntimeAccount(shadow, parent)
			require.NoError(t, err)
			initialStatus, initialError := parent.Status, parent.ErrorMessage
			initialRateLimit, initialOverload := parent.RateLimitResetAt, parent.OverloadUntil
			repo := &openAIAccountTestRepo{mockAccountRepoForGemini: mockAccountRepoForGemini{accountsByID: map[int64]*Account{parent.ID: parent, shadow.ID: shadow}}}
			transport := &excelTestHTTP{do: func(request *http.Request, _ string, id int64, _ int) (*http.Response, error) {
				require.NotEqual(t, "credential_error", field, "unusable credentials must stop before upstream dispatch")
				require.Equal(t, parent.ID, id)
				require.Equal(t, "Bearer parent-token", request.Header.Get("Authorization"))
				return newJSONResponse(401, `{"error":"denied"}`), nil
			}}
			svc := &AccountTestService{accountRepo: repo, httpUpstream: transport, openaiGatewayService: &OpenAIGatewayService{httpUpstream: transport, rateLimitService: newExcelTestRateLimiter(t, repo)}}
			result := svc.probeLMForTest(context.Background(), runtime, "gpt-5.6-sol", OpenAIIntelligenceDetectionRule{Model: "gpt-5.4", ExpectedModelID: "gpt-5.4"}, bank)
			if field == "credential_error" {
				require.Equal(t, "credentials_unavailable", result.Category)
				require.Zero(t, transport.calls)
			} else {
				require.Equal(t, "http_401", result.Category, "parent business cooldowns do not restrict the shadow route")
				require.Equal(t, intelligenceSamples, transport.calls)
			}
			require.Equal(t, initialStatus, parent.Status)
			require.Equal(t, initialError, parent.ErrorMessage)
			require.Equal(t, initialRateLimit, parent.RateLimitResetAt)
			require.Equal(t, initialOverload, parent.OverloadUntil)
			require.Zero(t, repo.errorID)
			require.Zero(t, repo.rateLimitedID)
			require.Zero(t, repo.tempUnschedID)
			require.Nil(t, repo.updatedExtra)
		})
	}
}

func TestIntelligencePayloadOnlyChallenge(t *testing.T) {
	payload, err := intelligencePayload("actual", OpenAIIntelligenceDetectionRule{Question: "challenge", Attachments: []OpenAIIntelligenceDetectionAttachment{{Filename: "a.pdf", MIMEType: "application/pdf"}}})
	require.NoError(t, err)
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	require.Equal(t, "actual", gjson.GetBytes(raw, "model").String())
	require.Equal(t, "challenge", gjson.GetBytes(raw, "input.0.content.0.text").String())
	require.Len(t, gjson.GetBytes(raw, "input.0.content").Array(), 1)
	require.False(t, gjson.GetBytes(raw, "store").Bool())
	require.False(t, gjson.GetBytes(raw, "previous_response_id").Exists())
}

func TestIntelligenceHTTPRetryAfter(t *testing.T) {
	now := time.Date(2026, time.October, 30, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		value   string
		retries int
		want    time.Duration
	}{
		{"0", 0, 0}, {"7", 1, 7 * time.Second},
		{now.Add(9 * time.Second).Format(http.TimeFormat), 2, 9 * time.Second},
		{now.Add(-time.Second).Format(http.TimeFormat), 0, 0},
		{"", 0, 2 * time.Second}, {"invalid", 1, 4 * time.Second},
		{"-1", 2, 8 * time.Second}, {"1.5", 0, 2 * time.Second},
		{"999999999999999999999999", 2, 8 * time.Second},
	} {
		require.Equal(t, tc.want, intelligenceHTTPRetryDelay(tc.value, tc.retries, now), tc.value)
	}
}

func TestIntelligenceManualHTTPRetrySameQuestion(t *testing.T) {
	bank, outputs := intelligenceLMFixture(t)
	for _, status := range []int{529} {
		for _, protocol := range []string{"responses", "chat"} {
			t.Run(fmt.Sprintf("%d/%s", status, protocol), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					started := time.Now()
					var bodies [][]byte
					var sent []time.Duration
					upstream := &excelTestHTTP{do: func(req *http.Request, _ string, id int64, _ int) (*http.Response, error) {
						require.Equal(t, int64(93), id)
						body, err := io.ReadAll(req.Body)
						require.NoError(t, err)
						bodies = append(bodies, body)
						sent = append(sent, time.Since(started))
						if len(bodies) == 1 {
							body := `{"type":"error","usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}`
							if protocol == "chat" {
								body = `{"error":{"message":"private"},"usage":{"prompt_tokens":2,"completion_tokens":3,"total_tokens":5}}`
							}
							return newJSONResponse(status, body), nil
						}
						text := outputs[len(bodies)-2].Text
						bodyText := "data: " + intelligenceTestSample("actual", text) + "\n\n"
						if protocol == "chat" {
							bodyText = intelligenceChatTestSample(text)
						}
						return newJSONResponse(200, bodyText), nil
					}}
					account := &Account{ID: 93, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"access_token": "token"}}
					if protocol == "chat" {
						account.Type = AccountTypeAPIKey
						account.Credentials = map[string]any{"api_key": "token", "base_url": "https://probe.example"}
						account.Extra = map[string]any{"openai_responses_mode": "force_chat_completions"}
					}
					svc := &AccountTestService{cfg: &config.Config{}, httpUpstream: upstream, openaiGatewayService: &OpenAIGatewayService{billingService: intelligenceCostBilling()}}
					var samples []IntelligenceSample
					ctx := context.WithValue(context.Background(), intelligenceSourceKey{}, "manual")
					result := svc.probeLMEventsForTest(ctx, account, "gpt-5.4", OpenAIIntelligenceDetectionRule{Model: "gpt-5.4"}, func(event string, data any) error {
						if event == "sample" {
							samples = append(samples, *data.(*IntelligenceSample))
						}
						return nil
					}, bank)
					require.Equal(t, []time.Duration{0, 2 * time.Second, 2 * time.Second, 2 * time.Second}, sent)
					require.Equal(t, bodies[0], bodies[1])
					require.NotEqual(t, bodies[0], bodies[2])
					require.NotEqual(t, bodies[2], bodies[3])
					require.Equal(t, 3, result.Samples)
					require.Equal(t, 3, result.UsedOutputs)
					require.Len(t, result.Diagnostics, 3)
					require.Len(t, samples, 3)
					for i, sample := range samples {
						require.True(t, sample.Valid)
						require.Equal(t, outputs[i].Text, sample.Answer)
					}
					require.Equal(t, 4, result.Execution.Requests)
					require.Equal(t, IntelligenceUsage{InputTokens: 8, OutputTokens: 12, TotalTokens: 20}, result.Usage)
					require.NotNil(t, result.TotalCost)
					require.InDelta(t, 4*0.000028, *result.TotalCost, 1e-12)
				})
			})
		}
	}
}

func TestIntelligenceManualHTTPRetryExhaustion(t *testing.T) {
	bank, outputs := intelligenceLMFixture(t)
	for _, status := range []int{529} {
		for completed := 0; completed <= 2; completed++ {
			t.Run(fmt.Sprintf("%d/completed_%d", status, completed), func(t *testing.T) {
				var responses []*http.Response
				for i := 0; i < completed; i++ {
					responses = append(responses, newJSONResponse(200, "data: "+intelligenceTestSample("actual", outputs[i].Text)+"\n\n"))
				}
				for i := 0; i < 2*(intelligenceSamples-completed); i++ {
					response := newJSONResponse(status, `{}`)
					response.Header.Set("Retry-After", "0")
					responses = append(responses, response)
				}
				upstream := &queuedHTTPUpstream{responses: responses}
				svc := &AccountTestService{httpUpstream: upstream, openaiGatewayService: &OpenAIGatewayService{billingService: intelligenceCostBilling()}}
				ctx := context.WithValue(context.Background(), intelligenceSourceKey{}, "manual")
				var samples []IntelligenceSample
				result := svc.probeLMEventsForTest(ctx, &Account{ID: 93, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"access_token": "token"}}, "gpt-5.4", OpenAIIntelligenceDetectionRule{Model: "gpt-5.4"}, func(event string, data any) error {
					if event == "sample" {
						samples = append(samples, *data.(*IntelligenceSample))
					}
					return nil
				}, bank)
				require.Len(t, upstream.requests, completed+2*(intelligenceSamples-completed))
				require.Equal(t, len(upstream.requests), result.Execution.Requests)
				require.Equal(t, intelligenceSamples, result.Samples)
				require.Len(t, result.Diagnostics, intelligenceSamples)
				require.Len(t, samples, intelligenceSamples)
				require.Equal(t, completed, result.UsedOutputs)
				require.Equal(t, fmt.Sprintf("http_%d_retry_exhausted", status), result.Reason)
				require.Nil(t, result.TotalCost, "unmeasured failed attempts cannot establish zero cost")
				for i := completed; i < len(upstream.requestBodies); i += 2 {
					require.Equal(t, upstream.requestBodies[i], upstream.requestBodies[i+1])
					if i > completed {
						require.NotEqual(t, upstream.requestBodies[i-2], upstream.requestBodies[i])
					}
				}
				if completed > 0 {
					require.NotEmpty(t, result.Prediction)
					require.Equal(t, "partial", result.Analysis.Status)
				}
			})
		}
	}
}

func TestIntelligenceManualHTTPRetryWaitingAndBudget(t *testing.T) {
	bank, outputs := intelligenceLMFixture(t)
	for _, mode := range []string{"seconds", "date", "cancel", "budget", "outer_budget"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				started := time.Now()
				ctx := context.WithValue(context.Background(), intelligenceSourceKey{}, "manual")
				ctx, cancel := context.WithCancel(ctx)
				defer cancel()
				if mode == "outer_budget" {
					var c context.CancelFunc
					ctx, c = context.WithTimeout(ctx, 3*time.Second)
					defer c()
				}
				calls := 0
				upstream := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
					calls++
					if calls == 1 {
						return newJSONResponse(200, "data: "+intelligenceTestSample("actual", outputs[0].Text)+"\n\n"), nil
					}
					if calls == 2 {
						response := newJSONResponse(529, `{}`)
						value := "7"
						switch mode {
						case "date":
							value = time.Now().Add(7 * time.Second).Format(http.TimeFormat)
						case "cancel":
							time.AfterFunc(time.Second, cancel)
						case "budget":
							value = "600"
						}
						response.Header.Set("Retry-After", value)
						return response, nil
					}
					return newJSONResponse(200, "data: "+intelligenceTestSample("actual", outputs[calls-2].Text)+"\n\n"), nil
				}}
				svc := &AccountTestService{httpUpstream: upstream}
				result := svc.probeLMEventsForTest(ctx, &Account{ID: 93, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"access_token": "token"}}, "actual", OpenAIIntelligenceDetectionRule{Model: "gpt-5.4"}, nil, bank)
				if mode == "seconds" || mode == "date" {
					require.Equal(t, 7*time.Second, time.Since(started))
					require.Equal(t, 4, calls)
					require.Equal(t, 3, result.UsedOutputs)
				} else {
					require.Equal(t, 2, calls)
					require.Equal(t, 1, result.UsedOutputs)
					if mode == "cancel" {
						require.Equal(t, "unknown", result.Reason)
						require.Equal(t, time.Second, time.Since(started))
					} else {
						require.Equal(t, "timeout", result.Reason)
						require.Zero(t, time.Since(started))
					}
				}
			})
		})
	}
}

func TestIntelligenceGenericTextSampling(t *testing.T) {
	bank, outputs := intelligenceLMFixture(t)
	for _, platform := range []string{PlatformAnthropic, PlatformGemini, PlatformDeepseek} {
		t.Run(platform, func(t *testing.T) {
			responses := make([]*http.Response, 3)
			for i, output := range outputs {
				var body string
				switch platform {
				case PlatformAnthropic:
					delta, _ := json.Marshal(map[string]any{"type": "content_block_delta", "delta": map[string]any{"text": output.Text}})
					body = "data: {\"type\":\"message_start\",\"message\":{\"model\":\"reported-model\",\"usage\":{\"input_tokens\":2}}}\n\ndata: " + string(delta) + "\n\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":3}}\n\ndata: {\"type\":\"message_stop\"}\n\n"
				case PlatformGemini:
					data, _ := json.Marshal(map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"parts": []any{map[string]any{"text": output.Text}}}, "finishReason": "STOP"}}, "usageMetadata": map[string]any{"promptTokenCount": 2, "candidatesTokenCount": 3}})
					body = "data: " + string(data) + "\n\n"
				default:
					body = intelligenceChatTestSample(output.Text)
				}
				responses[i] = newJSONResponse(http.StatusOK, body)
			}
			upstream := &queuedHTTPUpstream{responses: responses}
			svc := &AccountTestService{cfg: &config.Config{}, httpUpstream: upstream}
			account := &Account{ID: 72, Platform: platform, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "mock-key", "base_url": "https://probe.example", "model_mapping": map[string]any{"configured-model": "actual-model"}}}
			if platform == PlatformDeepseek {
				account.Credentials["api_protocol"] = APIProtocolChatCompletions
			}
			var prompts []string
			result := svc.probeLMEventsForTest(context.Background(), account, "actual-model", OpenAIIntelligenceDetectionRule{Model: "configured-model"}, func(event string, data any) error {
				if event == "progress" {
					progress := data.(IntelligenceProgress)
					if progress.Delta == "" && progress.ReceivedCount == 0 && progress.Status != "pending" {
						prompts = append(prompts, progress.Prompt)
					}
				}
				return nil
			}, bank)
			require.Equal(t, "prediction_only", result.Category)
			require.Equal(t, 3, result.UsedOutputs)
			require.Equal(t, int64(6), result.Usage.InputTokens)
			require.Equal(t, int64(9), result.Usage.OutputTokens)
			require.Nil(t, result.TotalCost)
			require.Len(t, upstream.requests, 3)
			require.Len(t, prompts, 3)
			for i, body := range upstream.requestBodies {
				switch platform {
				case PlatformAnthropic:
					require.Equal(t, prompts[i], gjson.GetBytes(body, "messages.0.content.0.text").String())
					require.Equal(t, int64(intelligenceTextMaxTokens), gjson.GetBytes(body, "max_tokens").Int())
				case PlatformGemini:
					require.Equal(t, prompts[i], gjson.GetBytes(body, "contents.0.parts.0.text").String())
				default:
					require.Contains(t, string(body), prompts[i])
				}
			}
		})
	}
}

func TestIntelligenceGenericTextRejectsIncompleteAndMedia(t *testing.T) {
	bank, outputs := intelligenceLMFixture(t)
	delta, _ := json.Marshal(map[string]any{"type": "content_block_delta", "delta": map[string]any{"text": outputs[0].Text}})
	upstream := &queuedHTTPUpstream{responses: []*http.Response{newJSONResponse(http.StatusOK, "data: "+string(delta)+"\n\n")}}
	svc := &AccountTestService{cfg: &config.Config{}, httpUpstream: upstream}
	account := &Account{ID: 72, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "mock-key"}}
	result := svc.probeLMForTest(context.Background(), account, "claude-sonnet-4-6", OpenAIIntelligenceDetectionRule{Model: "claude-sonnet-4-6"}, bank)
	require.Equal(t, "missing_terminal", result.Category)
	upstream.requests = nil
	for _, model := range []string{"gpt-image-1", "grok-imagine-image", "gemini-3.1-flash-image", "grok-tts", "text-embedding-3-large"} {
		result := svc.probeLMForTest(context.Background(), account, model, OpenAIIntelligenceDetectionRule{Model: model}, bank)
		require.Equal(t, "unsupported_model", result.Category, model)
	}
	require.Empty(t, upstream.requests)
}

func TestIntelligenceHTTPRetryBackgroundAndSSEContract(t *testing.T) {
	bank, _ := intelligenceLMFixture(t)
	for _, tc := range []struct {
		source       string
		status       int
		body, reason string
	}{
		{"background", 429, `{}`, "account_rate_limited"}, {"background", 529, `{}`, "http_529_retry_exhausted"},
		{"manual", 200, "data: {\"type\":\"error\",\"error\":{\"code\":429}}\n\n", "upstream_error"},
	} {
		requests := intelligenceSamples
		if tc.status == 429 {
			requests = 1
		} else if tc.status == 529 {
			requests *= 2
		}
		upstream := &queuedHTTPUpstream{}
		for range requests {
			response := newJSONResponse(tc.status, tc.body)
			response.Header.Set("Retry-After", "0")
			upstream.responses = append(upstream.responses, response)
		}
		svc := &AccountTestService{httpUpstream: upstream}
		result := svc.probeLMEventsForTest(context.WithValue(context.Background(), intelligenceSourceKey{}, tc.source), &Account{ID: 93, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"access_token": "token"}}, "actual", OpenAIIntelligenceDetectionRule{Model: "gpt-5.4"}, nil, bank)
		require.Len(t, upstream.requests, requests)
		require.Equal(t, requests, result.Execution.Requests)
		require.Equal(t, tc.reason, result.Reason)
	}
}
