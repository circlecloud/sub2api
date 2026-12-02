//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravityide"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type ideGatewayTokens struct{ refresh atomic.Int32 }

func (*ideGatewayTokens) GetAccessToken(context.Context, *Account) (string, error) {
	return "access-token", nil
}
func (p *ideGatewayTokens) ForceRefreshAccessToken(context.Context, *Account) (string, error) {
	p.refresh.Add(1)
	return "refreshed-token", nil
}
func (*ideGatewayTokens) GetProjectID(context.Context, *Account) (string, error) {
	return "ide-project", nil
}

type ideGatewayUpstream struct {
	client *http.Client
	do     func(*http.Request, string, int64, int) (*http.Response, error)
}

func (u *ideGatewayUpstream) Do(req *http.Request, proxy string, account int64, concurrency int) (*http.Response, error) {
	if u.do != nil {
		return u.do(req, proxy, account, concurrency)
	}
	return u.client.Do(req)
}
func (u *ideGatewayUpstream) DoWithTLS(req *http.Request, proxy string, account int64, concurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxy, account, concurrency)
}

func ideGatewayAccount(id int64) *Account {
	return &Account{ID: id, Platform: PlatformAntigravity, Type: AccountTypeOAuth, Concurrency: 2,
		Credentials: map[string]any{"access_token": "access-token", "project_id": "ide-project"},
		Extra:       map[string]any{"antigravity_request_mode": "ide"}}
}
func ideGatewayContext(writer http.ResponseWriter) *gin.Context {
	c, _ := gin.CreateTestContext(writer)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c.Set("api_key", &APIKey{ID: 55})
	return c
}
func ideGatewayService(server *httptest.Server) *AntigravityIDEGatewayService {
	s := NewAntigravityIDEGatewayService(&ideGatewayTokens{}, &ideGatewayUpstream{client: server.Client()}, nil)
	s.baseURL = server.URL
	s.sleep = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	return s
}

const ideGatewayFrame1 = `{"response":{"responseId":"reply-ide","modelVersion":"upstream-v1","candidates":[{"content":{"role":"model","parts":[{"text":"reason","thought":true,"thoughtSignature":"signed-thought"}]}}],"usageMetadata":{"promptTokenCount":100,"cachedContentTokenCount":20,"candidatesTokenCount":2,"thoughtsTokenCount":1}}}`
const ideGatewayFrame2 = `{"response":{"responseId":"reply-ide","modelVersion":"upstream-v1","candidates":[{"content":{"role":"model","parts":[{"text":"hello"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":100,"cachedContentTokenCount":20,"candidatesTokenCount":5,"thoughtsTokenCount":3}}}`

func ideGatewayWriteSSE(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Goog-Request-Id", "header-ide-id")
	fmt.Fprintf(w, "data: %s\n\ndata: %s\n\n", ideGatewayFrame1, ideGatewayFrame2)
}

func TestAntigravityIDEGatewayEntrypoints(t *testing.T) {
	for _, protocol := range []antigravityIDEProtocol{antigravityIDEMessages, antigravityIDEGemini, antigravityIDEChat, antigravityIDEResponses} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("protocol-%d-stream-%v", protocol, stream), func(t *testing.T) {
				var request []byte
				var headers http.Header
				var path string
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					request, _ = io.ReadAll(r.Body)
					headers, path = r.Header.Clone(), r.URL.Path
					ideGatewayWriteSSE(w)
				}))
				defer server.Close()
				s := ideGatewayService(server)
				w := httptest.NewRecorder()
				c := ideGatewayContext(w)
				model := "gemini-4-hydrogen-low"
				var result *ForwardResult
				var err error
				switch protocol {
				case antigravityIDEMessages:
					body := fmt.Sprintf(`{"model":%q,"max_tokens":1024,"stream":%v,"system":"my system","messages":[{"role":"user","content":"hi"}]}`, model, stream)
					result, err = s.Forward(c.Request.Context(), c, ideGatewayAccount(1), []byte(body), false)
				case antigravityIDEGemini:
					body := []byte(`{"systemInstruction":{"parts":[{"text":"my system"}]},"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
					result, err = s.ForwardGemini(c.Request.Context(), c, ideGatewayAccount(1), model, "generateContent", stream, body, false)
				case antigravityIDEChat:
					body := fmt.Sprintf(`{"model":%q,"stream":%v,"stream_options":{"include_usage":true},"messages":[{"role":"system","content":"my system"},{"role":"user","content":"hi"}]}`, model, stream)
					result, err = s.ForwardAsChatCompletions(c.Request.Context(), c, ideGatewayAccount(1), []byte(body), nil)
				default:
					body := fmt.Sprintf(`{"model":%q,"stream":%v,"instructions":"my system","input":"hi"}`, model, stream)
					result, err = s.ForwardAsResponses(c.Request.Context(), c, ideGatewayAccount(1), []byte(body), nil)
				}
				require.NoError(t, err, w.Body.String())
				require.Equal(t, http.StatusOK, w.Code)
				require.Contains(t, w.Body.String(), "hello")
				require.Equal(t, "ide-project", gjson.GetBytes(request, "project").String())
				require.Contains(t, gjson.GetBytes(request, "request.systemInstruction.parts.0.text").String(), "my system")
				require.NotContains(t, string(request), "You are Antigravity")
				require.Equal(t, "LOW", gjson.GetBytes(request, "request.generationConfig.thinkingConfig.thinkingLevel").String())
				require.Equal(t, "/v1internal:streamGenerateContent", path)
				require.Equal(t, "Bearer access-token", headers.Get("Authorization"))
				require.Equal(t, model, result.Model)
				require.Equal(t, model, result.UpstreamModel)
				require.Equal(t, "upstream-v1", result.UpstreamResponseModel)
				require.Equal(t, "header-ide-id", result.RequestID)
				require.Equal(t, stream, result.Stream)
				require.Equal(t, 80, result.Usage.InputTokens)
				require.Equal(t, 20, result.Usage.CacheReadInputTokens)
				require.Equal(t, 8, result.Usage.OutputTokens)
				require.Equal(t, 3, result.Usage.ThinkingTokens)
				if protocol == antigravityIDEMessages || protocol == antigravityIDEGemini {
					require.NotContains(t, w.Body.String(), `"reasoning_tokens"`)
					require.NotContains(t, w.Body.String(), `"cached_tokens"`)
					require.NotContains(t, w.Body.String(), `"thinking_tokens"`)
				}
				require.NotNil(t, result.FirstByteMs)
				require.NotNil(t, result.FirstTokenMs)
				if stream {
					require.Contains(t, w.Header().Get("Content-Type"), "text/event-stream")
				} else {
					require.True(t, json.Valid(w.Body.Bytes()))
				}
			})
		}
	}
}

func TestAntigravityIDEGatewayOpenAIUsage(t *testing.T) {
	fixture, err := os.ReadFile("../pkg/antigravityide/testdata/response.sse")
	require.NoError(t, err)
	frames := func(values ...string) string {
		return "data: " + strings.Join(values, "\n\ndata: ") + "\n\n"
	}
	first := `{"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"hello"}]}}],"usageMetadata":{"promptTokenCount":100,"cachedContentTokenCount":20,"candidatesTokenCount":10,"thoughtsTokenCount":7}}}`
	stop := `{"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"done"}]},"finishReason":"STOP"}]}}`
	cases := []struct {
		name  string
		sse   string
		usage ClaudeUsage
	}{
		{
			name:  "cache_and_thoughts",
			sse:   frames(first, stop),
			usage: ClaudeUsage{InputTokens: 80, CacheReadInputTokens: 20, OutputTokens: 17, ThinkingTokens: 7},
		},
		{
			name:  "cache_zero",
			sse:   string(fixture),
			usage: ClaudeUsage{InputTokens: 100, OutputTokens: 13, ThinkingTokens: 5},
		},
		{
			name: "net_input_zero",
			sse: frames(first,
				`{"response":{"usageMetadata":{"promptTokenCount":100,"cachedContentTokenCount":100,"candidatesTokenCount":8,"thoughtsTokenCount":0}}}`, stop),
			usage: ClaudeUsage{CacheReadInputTokens: 100, OutputTokens: 8},
		},
		{
			name:  "partial_usage",
			sse:   frames(first, `{"response":{"usageMetadata":{"candidatesTokenCount":11}}}`, stop),
			usage: ClaudeUsage{InputTokens: 80, CacheReadInputTokens: 20, OutputTokens: 18, ThinkingTokens: 7},
		},
		{
			name: "cache_zero_then_partial_usage",
			sse: frames(first, `{"response":{"usageMetadata":{"cachedContentTokenCount":0}}}`,
				`{"response":{"usageMetadata":{"candidatesTokenCount":11}}}`, stop),
			usage: ClaudeUsage{InputTokens: 100, OutputTokens: 18, ThinkingTokens: 7},
		},
		{
			name: "net_input_zero_then_partial_usage",
			sse: frames(first, `{"response":{"usageMetadata":{"cachedContentTokenCount":100}}}`,
				`{"response":{"usageMetadata":{"candidatesTokenCount":11}}}`, stop),
			usage: ClaudeUsage{CacheReadInputTokens: 100, OutputTokens: 18, ThinkingTokens: 7},
		},
		{
			name:  "output_and_thoughts_zero",
			sse:   frames(first, `{"response":{"usageMetadata":{"candidatesTokenCount":0,"thoughtsTokenCount":0}}}`, stop),
			usage: ClaudeUsage{InputTokens: 80, CacheReadInputTokens: 20},
		},
		{
			name:  "no_thoughts",
			sse:   frames(`{"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"hello"}]}}],"usageMetadata":{"promptTokenCount":100,"candidatesTokenCount":8}}}`, stop),
			usage: ClaudeUsage{InputTokens: 100, OutputTokens: 8},
		},
		{name: "no_usage", sse: frames(stop)},
		{
			name:  "done_terminal",
			sse:   frames(first, "[DONE]"),
			usage: ClaudeUsage{InputTokens: 80, CacheReadInputTokens: 20, OutputTokens: 17, ThinkingTokens: 7},
		},
	}
	for _, protocol := range []antigravityIDEProtocol{antigravityIDEResponses, antigravityIDEChat} {
		for _, model := range []string{"gemini-4-hydrogen-low", "claude-sonnet-5-5-high"} {
			for _, tc := range cases {
				t.Run(fmt.Sprintf("protocol-%d/%s/%s", protocol, model, tc.name), func(t *testing.T) {
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
						w.Header().Set("Content-Type", "text/event-stream")
						_, _ = io.WriteString(w, tc.sse)
					}))
					defer server.Close()
					var nonStreamingUsage string
					for _, stream := range []bool{false, true} {
						t.Run(fmt.Sprintf("stream-%v", stream), func(t *testing.T) {
							w := httptest.NewRecorder()
							c := ideGatewayContext(w)
							var result *ForwardResult
							var err error
							if protocol == antigravityIDEResponses {
								body := fmt.Sprintf(`{"model":%q,"stream":%v,"input":"hello"}`, model, stream)
								result, err = ideGatewayService(server).ForwardAsResponses(c.Request.Context(), c, ideGatewayAccount(1), []byte(body), nil)
							} else {
								body := fmt.Sprintf(`{"model":%q,"stream":%v,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"hello"}]}`, model, stream)
								result, err = ideGatewayService(server).ForwardAsChatCompletions(c.Request.Context(), c, ideGatewayAccount(1), []byte(body), nil)
							}
							require.NoError(t, err, w.Body.String())
							require.Equal(t, http.StatusOK, w.Code)
							require.NotNil(t, result)
							require.Equal(t, tc.usage, result.Usage)
							require.Equal(t, model, result.Model)
							require.Equal(t, stream, result.Stream)
							usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
							billing := newGatewayRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{})
							require.NoError(t, billing.RecordUsage(context.Background(), &RecordUsageInput{
								Result: result, APIKey: &APIKey{ID: 55}, User: &User{ID: 56}, Account: ideGatewayAccount(1),
							}))
							require.NotNil(t, usageRepo.lastLog)
							require.Equal(t, tc.usage.InputTokens, usageRepo.lastLog.InputTokens)
							require.Equal(t, tc.usage.OutputTokens, usageRepo.lastLog.OutputTokens)
							require.Equal(t, tc.usage.CacheReadInputTokens, usageRepo.lastLog.CacheReadTokens)
							require.Equal(t, tc.usage.CacheCreationInputTokens, usageRepo.lastLog.CacheCreationTokens)
							require.Equal(t, tc.usage.ThinkingTokens, usageRepo.lastLog.ThinkingTokens)
							require.Equal(t, model, usageRepo.lastLog.Model)
							require.Equal(t, stream, usageRepo.lastLog.Stream)
							usage := gjson.GetBytes(w.Body.Bytes(), "usage")
							if stream {
								terminalCount, textDeltaCount := 0, 0
								for _, line := range strings.Split(w.Body.String(), "\n") {
									if !strings.HasPrefix(line, "data: ") {
										continue
									}
									event := gjson.Parse(strings.TrimPrefix(line, "data: "))
									if protocol == antigravityIDEResponses && event.Get("type").String() == "response.output_text.delta" {
										for _, key := range []string{"output_index", "content_index"} {
											require.True(t, event.Get(key).Exists(), "%s missing: %s", key, event.Raw)
										}
										require.Zero(t, event.Get("content_index").Int(), event.Raw)
										if tc.name != "cache_zero" { // The fixture starts with a reasoning output item.
											require.Zero(t, event.Get("output_index").Int(), event.Raw)
										}
										require.NotEmpty(t, event.Get("item_id").String())
										require.NotEmpty(t, event.Get("delta").String())
										textDeltaCount++
									}
									if protocol == antigravityIDEResponses && event.Get("type").String() == "response.completed" {
										usage = event.Get("response.usage")
										terminalCount++
									} else if protocol == antigravityIDEChat && event.Get("usage").Exists() {
										usage = event.Get("usage")
										terminalCount++
									}
								}
								require.Equal(t, 1, terminalCount, w.Body.String())
								if protocol == antigravityIDEResponses {
									require.Positive(t, textDeltaCount, w.Body.String())
								}
							}
							require.True(t, usage.Exists(), w.Body.String())
							inputKey, outputKey, cacheKey, reasoningKey := "input_tokens", "output_tokens", "input_tokens_details.cached_tokens", "output_tokens_details.reasoning_tokens"
							if protocol == antigravityIDEChat {
								inputKey, outputKey = "prompt_tokens", "completion_tokens"
								cacheKey, reasoningKey = "prompt_tokens_details.cached_tokens", "completion_tokens_details.reasoning_tokens"
							}
							input := tc.usage.InputTokens + tc.usage.CacheReadInputTokens + tc.usage.CacheCreationInputTokens
							for key, want := range map[string]int{inputKey: input, outputKey: tc.usage.OutputTokens, "total_tokens": input + tc.usage.OutputTokens, cacheKey: tc.usage.CacheReadInputTokens, reasoningKey: tc.usage.ThinkingTokens} {
								detail := usage.Get(key)
								if protocol == antigravityIDEResponses || want > 0 {
									require.True(t, detail.Exists(), "%s missing: %s", key, usage.Raw)
								}
								require.EqualValues(t, want, detail.Int(), "%s: %s", key, usage.Raw)
							}
							if !stream {
								nonStreamingUsage = usage.Raw
							} else {
								require.JSONEq(t, nonStreamingUsage, usage.Raw)
							}
						})
					}
				})
			}
		}
	}
}

func TestAntigravityIDEResponsesUsagePreservesFields(t *testing.T) {
	percentage := 0.25
	previous := &apicompat.ResponsesUsage{
		InputTokens: 140, OutputTokens: 5, TotalTokens: 145,
		InputTokensDetails:         &apicompat.ResponsesInputTokensDetails{CachedTokens: 40, AudioTokens: 2},
		OutputTokensDetails:        &apicompat.ResponsesOutputTokensDetails{ReasoningTokens: 3, AudioTokens: 4},
		ContextWindow:              1000,
		ContextUsagePercentage:     &percentage,
		CreditCost:                 0.5,
		ServerSideToolUsageDetails: json.RawMessage(`{"web_search":1}`),
	}
	snapshot := &antigravityide.ClaudeUsage{InputTokens: 100, OutputTokens: 13, ThinkingTokens: 5}
	updated := antigravityIDEResponsesUsage(previous, snapshot)
	require.NotSame(t, previous, updated)
	require.NotSame(t, previous.InputTokensDetails, updated.InputTokensDetails)
	require.NotSame(t, previous.OutputTokensDetails, updated.OutputTokensDetails)
	snapshot.InputTokens = 999
	require.Equal(t, 100, updated.InputTokens)
	snapshot.InputTokens = 100
	response := &apicompat.ResponsesResponse{
		ID: "reply-usage", Object: "response", Model: "model", CreatedAt: 123,
		Status: "incomplete", ServiceTier: "priority", Usage: previous,
		IncompleteDetails: &apicompat.ResponsesIncompleteDetails{Reason: "max_output_tokens"},
		Output:            []apicompat.ResponsesOutput{{Type: "message", ID: "message-1", Role: "assistant", Content: []apicompat.ResponsesContentPart{{Type: "output_text", Text: "answer"}}}},
	}
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream-%v", stream), func(t *testing.T) {
			var body []byte
			if stream {
				adapter := newAntigravityIDEStreamAdapter(antigravityIDEResponses, "model", false)
				data := adapter.emitResponses(apicompat.ResponsesStreamEvent{Type: "response.incomplete", SequenceNumber: 7, Response: response}, snapshot)
				frame, err := antigravityide.NewSSEReader(strings.NewReader(string(data)), antigravityide.DefaultMaxSSEFrameBytes).ReadFrame()
				require.NoError(t, err)
				require.Equal(t, "response.incomplete", frame.Event)
				require.EqualValues(t, 7, gjson.Get(frame.Data, "sequence_number").Int())
				body = []byte(gjson.Get(frame.Data, "response").Raw)
			} else {
				copy := *response
				copy.Usage = updated
				var err error
				body, err = json.Marshal(antigravityIDEResponsesWire(&copy))
				require.NoError(t, err)
			}
			for key, want := range map[string]int64{
				"created_at": 123, "usage.input_tokens": 100, "usage.output_tokens": 13, "usage.total_tokens": 113,
				"usage.input_tokens_details.cached_tokens": 0, "usage.output_tokens_details.reasoning_tokens": 5,
				"usage.input_tokens_details.audio_tokens": 2, "usage.output_tokens_details.audio_tokens": 4,
				"usage.context_window": 1000, "usage.server_side_tool_usage_details.web_search": 1,
			} {
				require.True(t, gjson.GetBytes(body, key).Exists(), "%s missing: %s", key, body)
				require.Equal(t, want, gjson.GetBytes(body, key).Int(), key)
			}
			require.Equal(t, 0.25, gjson.GetBytes(body, "usage.context_usage_percentage").Float())
			require.Equal(t, 0.5, gjson.GetBytes(body, "usage.credit_cost").Float())
			require.Equal(t, "priority", gjson.GetBytes(body, "service_tier").String())
			require.Equal(t, "max_output_tokens", gjson.GetBytes(body, "incomplete_details.reason").String())
			require.Equal(t, "answer", gjson.GetBytes(body, "output.0.content.0.text").String())
		})
	}
	require.Same(t, previous, response.Usage)
	require.Equal(t, 140, previous.InputTokens)
	require.Equal(t, 40, previous.InputTokensDetails.CachedTokens)
	require.Equal(t, 3, previous.OutputTokensDetails.ReasoningTokens)
}

func TestAntigravityIDEStreamAdapterFinalUsage(t *testing.T) {
	adapter := newAntigravityIDEStreamAdapter(antigravityIDEResponses, "model", false)
	adapter.responses.CreatedSent = true
	adapter.responses.ResponseID = "reply-finalize"
	adapter.responses.StopReason = "end_turn"
	adapter.responses.InputTokens, adapter.responses.CacheReadInputTokens = 60, 40
	adapter.responses.OutputTokens = 5
	data := adapter.finish(&antigravityide.ClaudeUsage{InputTokens: 100, OutputTokens: 13})
	frame, err := antigravityide.NewSSEReader(strings.NewReader(string(data)), antigravityide.DefaultMaxSSEFrameBytes).ReadFrame()
	require.NoError(t, err)
	require.Equal(t, "response.completed", frame.Event)
	for key, want := range map[string]int64{
		"input_tokens": 100, "output_tokens": 13, "total_tokens": 113,
		"input_tokens_details.cached_tokens": 0, "output_tokens_details.reasoning_tokens": 0,
	} {
		value := gjson.Get(frame.Data, "response.usage."+key)
		require.True(t, value.Exists(), "%s missing: %s", key, frame.Data)
		require.Equal(t, want, value.Int(), key)
	}
	require.Empty(t, adapter.finish(&antigravityide.ClaudeUsage{InputTokens: 999}))
}

func TestAntigravityIDEGatewayHTTPErrorBoundaries(t *testing.T) {
	for _, code := range []int{401, 403, 429, 500, 502, 503} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			var calls atomic.Int32
			var requestIDs []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				body, _ := io.ReadAll(r.Body)
				requestIDs = append(requestIDs, gjson.GetBytes(body, "requestId").String())
				w.WriteHeader(code)
				fmt.Fprintf(w, `{"error":{"code":%d,"status":"RESOURCE_EXHAUSTED","message":"private upstream body"}}`, code)
			}))
			defer server.Close()
			s := ideGatewayService(server)
			c := ideGatewayContext(httptest.NewRecorder())
			_, err := s.Forward(context.Background(), c, ideGatewayAccount(1), []byte(`{"model":"gemini-4-hydrogen-low","max_tokens":1024,"messages":[{"role":"user","content":"hi"}]}`), false)
			var failure *UpstreamFailoverError
			require.ErrorAs(t, err, &failure)
			require.Equal(t, code, failure.StatusCode)
			require.False(t, c.Writer.Written())
			if code == 401 {
				require.EqualValues(t, 2, calls.Load())
				require.EqualValues(t, 1, s.provider.(*ideGatewayTokens).refresh.Load())
			}
			if code == 403 || code == 500 {
				require.EqualValues(t, 1, calls.Load())
			}
			if code == 429 {
				require.EqualValues(t, 6, calls.Load())
			}
			if code == 502 || code == 503 {
				require.EqualValues(t, 3, calls.Load())
			}
			for _, id := range requestIDs {
				require.Equal(t, requestIDs[0], id)
			}
		})
	}
}

func TestAntigravityIDEGatewayRefreshAndProxyContract(t *testing.T) {
	var attempts int
	var firstID string
	u := &ideGatewayUpstream{do: func(req *http.Request, proxy string, account int64, concurrency int) (*http.Response, error) {
		attempts++
		require.Equal(t, int64(88), account)
		require.Equal(t, 2, concurrency)
		require.Equal(t, "", proxy)
		require.Equal(t, HTTPUpstreamProfileAntigravityIDE, HTTPUpstreamProfileFromContext(req.Context()))
		require.True(t, HTTPUpstreamRedirectsDisabled(req.Context()))
		body, _ := io.ReadAll(req.Body)
		id := gjson.GetBytes(body, "requestId").String()
		if attempts == 1 {
			firstID = id
			return &http.Response{StatusCode: 401, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"error":{"code":401}}`))}, nil
		}
		require.Equal(t, firstID, id)
		require.Equal(t, "Bearer refreshed-token", req.Header.Get("Authorization"))
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(ideGatewayFrame2))}, nil
	}}
	s := NewAntigravityIDEGatewayService(&ideGatewayTokens{}, u, nil)
	c := ideGatewayContext(httptest.NewRecorder())
	result, err := s.Forward(context.Background(), c, ideGatewayAccount(88), []byte(`{"model":"gemini-4-hydrogen-low","max_tokens":1024,"messages":[{"role":"user","content":"hi"}]}`), false)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, 2, attempts)
}

func TestAntigravityIDEGatewayQuotaDoesNotShortRetry(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(429)
		io.WriteString(w, `{"error":{"code":429,"details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"QUOTA_EXHAUSTED","metadata":{"quotaResetDelay":"3600s"}}]}}`)
	}))
	defer server.Close()
	s := ideGatewayService(server)
	c := ideGatewayContext(httptest.NewRecorder())
	_, err := s.Forward(context.Background(), c, ideGatewayAccount(1), []byte(`{"model":"gemini-4-hydrogen-low","max_tokens":1024,"messages":[{"role":"user","content":"hi"}]}`), false)
	var failure *UpstreamFailoverError
	require.ErrorAs(t, err, &failure)
	require.False(t, failure.RequestScopedTransient)
	require.EqualValues(t, 1, calls.Load())
}

func TestAntigravityIDEGatewayPartialAndEmptyStream(t *testing.T) {
	for _, partial := range []bool{false, true} {
		t.Run(fmt.Sprint(partial), func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				if partial {
					fmt.Fprintf(w, "data: %s\n\n", ideGatewayFrame1)
				}
			}))
			defer server.Close()
			s := ideGatewayService(server)
			w := httptest.NewRecorder()
			c := ideGatewayContext(w)
			result, err := s.Forward(context.Background(), c, ideGatewayAccount(1), []byte(`{"model":"gemini-4-hydrogen-low","max_tokens":1024,"stream":true,"messages":[{"role":"user","content":"hi"}]}`), false)
			require.Error(t, err)
			var failure *UpstreamFailoverError
			if partial {
				require.NotNil(t, result)
				require.False(t, errors.As(err, &failure))
				require.Contains(t, w.Body.String(), "event: error")
				require.NotContains(t, w.Body.String(), "message_stop")
			} else {
				require.ErrorAs(t, err, &failure)
				require.False(t, c.Writer.Written())
			}
			require.EqualValues(t, 1, calls.Load())
		})
	}
}

func TestAntigravityIDEGatewayCancellation(t *testing.T) {
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		close(started)
		<-r.Context().Done()
	}))
	defer server.Close()
	s := ideGatewayService(server)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := ideGatewayContext(httptest.NewRecorder())
	result := make(chan error, 1)
	go func() {
		_, err := s.Forward(ctx, c, ideGatewayAccount(1), []byte(`{"model":"gemini-4-hydrogen-low","max_tokens":1024,"stream":true,"messages":[{"role":"user","content":"hi"}]}`), false)
		result <- err
	}()
	<-started
	cancel()
	select {
	case err := <-result:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled IDE stream did not stop")
	}
}

func TestAntigravityIDEGatewaySessionIsolationAndExpiry(t *testing.T) {
	var store antigravityIDESessions
	c := ideGatewayContext(httptest.NewRecorder())
	call := antigravityIDECall{originalBody: []byte(`{"metadata":{"user_id":"chat-1"}}`)}
	plan := antigravityide.V1InternalPlan{Model: "gemini-4-hydrogen-low"}
	now := time.Now()
	a := store.prepare(c, ideGatewayAccount(1), call, plan, now)
	b := store.prepare(c, ideGatewayAccount(1), call, plan, now.Add(time.Second))
	require.Equal(t, a.SessionID, b.SessionID)
	require.Equal(t, a.TrajectoryID, b.TrajectoryID)
	require.Equal(t, "2", b.Labels["last_step_index"])
	require.NotEmpty(t, b.Labels["last_execution_id"])
	otherAccount := store.prepare(c, ideGatewayAccount(2), call, plan, now)
	require.NotEqual(t, a.SessionID, otherAccount.SessionID)
	require.NotEqual(t, a.TrajectoryID, otherAccount.TrajectoryID)
	c.Set("api_key", &APIKey{ID: 56})
	otherUser := store.prepare(c, ideGatewayAccount(1), call, plan, now)
	require.Equal(t, a.SessionID, otherUser.SessionID)
	require.NotEqual(t, a.TrajectoryID, otherUser.TrajectoryID)
	expired := store.prepare(c, ideGatewayAccount(1), call, plan, now.Add(antigravityIDESessionTTL+time.Second))
	require.NotEqual(t, otherUser.TrajectoryID, expired.TrajectoryID)
	require.Len(t, store.entries, 1)
}

func TestAntigravityIDEGatewayConcurrentSessions(t *testing.T) {
	var store antigravityIDESessions
	var group sync.WaitGroup
	for i := range 32 {
		group.Go(func() {
			c := ideGatewayContext(httptest.NewRecorder())
			store.prepare(c, ideGatewayAccount(int64(i%2+1)), antigravityIDECall{conversation: fmt.Sprint(i)}, antigravityide.V1InternalPlan{Model: "gemini-4-hydrogen-low"}, time.Now())
		})
	}
	group.Wait()
	require.Len(t, store.entries, 32)
}

func TestAntigravityIDEGatewayRequestLimit(t *testing.T) {
	s := NewAntigravityIDEGatewayService(&ideGatewayTokens{}, &ideGatewayUpstream{}, &SettingService{cfg: &config.Config{Gateway: config.GatewayConfig{MaxBodySize: 8}}})
	w := httptest.NewRecorder()
	c := ideGatewayContext(w)
	_, err := s.Forward(context.Background(), c, ideGatewayAccount(1), []byte(`{"model":"gemini-4-hydrogen-low","messages":[]}`), false)
	require.Error(t, err)
	require.Equal(t, 413, w.Code)
}
