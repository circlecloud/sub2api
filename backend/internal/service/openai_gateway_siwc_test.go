package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type siwcHTTPFixtureRepo struct {
	AccountRepository
	catalogRevision int64
	account     *Account
	parent      *Account
	reads       int
	pauseCalls  int
	pauseUntil  time.Time
	pauseReason string
	onRead      func(int, *Account)
}

func (r *siwcHTTPFixtureRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	if r.parent != nil && id == r.parent.ID {
		copy := *r.parent
		copy.Credentials = maps.Clone(r.parent.Credentials)
		return &copy, nil
	}
	if r.parent == nil && id == r.account.ID+siwcRuntimeFixtureParentIDBase {
		return siwcInferenceParent(r.account.ID), nil
	}
	if id != r.account.ID {
		return nil, ErrAccountNotFound
	}
	r.reads++
	if r.onRead != nil {
		r.onRead(r.reads, r.account)
	}
	copy := *r.account
	copy.Credentials = maps.Clone(r.account.Credentials)
	copy.Extra = maps.Clone(r.account.Extra)
	return &copy, nil
}
func (r *siwcHTTPFixtureRepo) SetTempUnschedulable(_ context.Context, _ int64, until time.Time, reason string) error {
	r.pauseCalls++
	r.pauseUntil = until
	r.pauseReason = reason
	return nil
}

func (r *siwcHTTPFixtureRepo) BeginOpenAISiwcModelCatalogRefresh(_ context.Context, _ int64, epoch string) (int64, error) {
	if OpenAISiwcCredentialEpoch(r.account) != epoch {
		return 0, nil
	}
	r.catalogRevision++
	if r.account.Extra == nil {
		r.account.Extra = map[string]any{}
	}
	r.account.Extra[OpenAISiwcModelCatalogRevisionExtraKey] = r.catalogRevision
	return r.catalogRevision, nil
}
func (r *siwcHTTPFixtureRepo) UpdateOpenAISiwcModelCatalogIfUnchanged(_ context.Context, _ int64, epoch string, snapshot OpenAISiwcModelCatalogSnapshot) (bool, error) {
	if OpenAISiwcCredentialEpoch(r.account) != epoch || snapshot.RefreshRevision != r.catalogRevision {
		return false, nil
	}
	r.account.Extra[OpenAISiwcModelCatalogExtraKey] = snapshot
	return true, nil
}

func siwcHTTPAccountFixture() *Account {
	account := siwcInferenceAccount(731)
	account.Name, account.Concurrency = "synthetic subscription", 3
	maps.Copy(account.Credentials, map[string]any{
		"client_id": "app_synthetic_registered", "ext_agent_host_id": "synthetic_host", "access_token": "synthetic_access", "refresh_token": "synthetic_refresh", "verified_subject": "synthetic_subject",
		"base_url": "https://private.invalid/backend-api/codex/responses", "model_mapping": map[string]any{"alias": "visible"}, "user_agent": "private-agent", "header_overrides": map[string]any{"Cookie": "private"},
	})
	return account
}

func siwcHTTPFixture(t *testing.T, sse string) (*OpenAIGatewayService, *siwcHTTPFixtureRepo, *httpUpstreamRecorder) {
	t.Helper()
	account := siwcHTTPAccountFixture()
	repo := &siwcHTTPFixtureRepo{account: account, parent: siwcInferenceParent(account.ID)}
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"models":[{"id":"different-id","slug":"visible","visibility":"list","display_name":"Visible model"}]}`))},
		{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}, "X-Request-Id": {"req_synthetic"}}, Body: io.NopCloser(strings.NewReader(sse))},
	}}
	svc := &OpenAIGatewayService{cfg: &config.Config{}, accountRepo: repo, openAITokenProvider: &OpenAITokenProvider{accountRepo: repo}, httpUpstream: upstream}
	return svc, repo, upstream
}

func siwcHTTPContext(body []byte, path string) (*gin.Context, *httptest.ResponseRecorder) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	for _, key := range []string{"Authorization", "Cookie", "Chatgpt-Account-Id", "session_id", "conversation_id", "x-codex-turn-state", "OpenAI-Beta", "originator", "User-Agent"} {
		c.Request.Header.Set(key, "caller-private")
	}
	c.Request.Header.Set("X-Client-Request-Id", "trace-731")
	return c, recorder
}

func siwcCompletedTextSSE() string {
	return "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_synthetic\",\"model\":\"visible\",\"status\":\"in_progress\"}}\n\n" +
		"data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\n" +
		"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_synthetic\",\"object\":\"response\",\"status\":\"completed\",\"model\":\"visible\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"hello\"}]}],\"usage\":{\"input_tokens\":11,\"output_tokens\":3,\"input_tokens_details\":{\"cached_tokens\":4}}}}\n\n"
}

func runSIWCHTTP(t *testing.T, svc *OpenAIGatewayService, c *gin.Context, account *Account, body []byte, protocol string) (*OpenAIForwardResult, error) {
	t.Helper()
	switch protocol {
	case "chat":
		return svc.ForwardAsChatCompletions(context.Background(), c, account, body, "client-session", "")
	case "messages":
		return svc.ForwardAsAnthropic(context.Background(), c, account, body, "client-session", "")
	default:
		return svc.Forward(context.Background(), c, account, body)
	}
}

func TestOpenAISiwcHTTPThreeProtocolsBothStreamModes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, protocol := range []string{"responses", "chat", "messages"} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%t", protocol, stream), func(t *testing.T) {
				svc, repo, upstream := siwcHTTPFixture(t, siwcCompletedTextSSE())
				var body []byte
				switch protocol {
				case "responses":
					body = []byte(fmt.Sprintf(`{"model":"alias","stream":%t,"input":[{"role":"system","content":"be brief"},{"role":"user","content":"hello"}]}`, stream))
				case "chat":
					body = []byte(fmt.Sprintf(`{"model":"alias","stream":%t,"max_tokens":19,"temperature":0.2,"messages":[{"role":"system","content":"be brief"},{"role":"user","content":"hello"}]}`, stream))
				case "messages":
					body = []byte(fmt.Sprintf(`{"model":"alias","stream":%t,"max_tokens":19,"temperature":0.2,"system":"be brief","messages":[{"role":"user","content":"hello"}]}`, stream))
				}
				c, recorder := siwcHTTPContext(body, "/v1/"+protocol)
				result, err := runSIWCHTTP(t, svc, c, repo.account, body, protocol)
				require.NoError(t, err)
				require.NotNil(t, result)
				require.Equal(t, stream, result.Stream)
				require.NotNil(t, result.siwcUsageLedger)
				require.Equal(t, *repo.account.ParentAccountID, result.siwcUsageLedger.owner.ID)
				require.Equal(t, 11, result.Usage.InputTokens)
				require.Equal(t, 3, result.Usage.OutputTokens)
				require.Equal(t, 4, result.Usage.CacheReadInputTokens)
				require.Equal(t, "visible", result.UpstreamModel)
				require.Equal(t, "req_synthetic", result.RequestID)
				require.Len(t, upstream.requests, 2, "one catalog GET and one inference POST")
				require.Equal(t, "https://api.openai.com/v1/models", upstream.requests[0].URL.String())
				require.Equal(t, http.MethodGet, upstream.requests[0].Method)
				req := upstream.requests[1]
				out := upstream.lastBody
				require.Equal(t, OpenAISiwcResponsesURL, req.URL.String())
				require.Equal(t, http.MethodPost, req.Method)
				require.Equal(t, "api.openai.com", req.URL.Host)
				require.Equal(t, "Bearer synthetic_access", req.Header.Get("Authorization"))
				require.Len(t, req.Header, 4)
				require.Equal(t, "text/event-stream", req.Header.Get("Accept"))
				require.Empty(t, req.Header.Get("Cookie"))
				require.Empty(t, req.Header.Get("session_id"))
				require.Empty(t, req.Header.Get("OpenAI-Beta"))
				require.Empty(t, req.Header.Get("x-codex-turn-state"))
				require.Empty(t, req.Header.Get("originator"))
				require.Equal(t, "visible", gjson.GetBytes(out, "model").String())
				require.True(t, gjson.GetBytes(out, "stream").Bool())
				require.True(t, gjson.GetBytes(out, "store").Exists())
				require.False(t, gjson.GetBytes(out, "store").Bool())
				require.True(t, gjson.GetBytes(out, "input").IsArray())
				require.NotContains(t, string(out), `"role":"system"`)
				for _, field := range []string{"max_tokens", "max_output_tokens", "temperature", "previous_response_id", "client_metadata"} {
					require.False(t, gjson.GetBytes(out, field).Exists(), field)
				}
				if protocol != "responses" {
					require.Equal(t, "max_tokens, temperature", recorder.Header().Get("X-Sub2api-Ignored-Parameters"))
				}
				if stream {
					require.Contains(t, recorder.Header().Get("Content-Type"), "text/event-stream")
					require.Contains(t, recorder.Body.String(), "hello")
				} else {
					require.Contains(t, recorder.Header().Get("Content-Type"), "application/json")
					require.True(t, json.Valid(recorder.Body.Bytes()))
					require.Contains(t, recorder.Body.String(), "hello")
				}
				require.Zero(t, repo.pauseCalls)
				require.False(t, repo.account.UsesOpenAICodexProtocol())
			})
		}
	}
}

func TestOpenAISiwcHTTPRejectsParentRebindingBeforeUpstream(t *testing.T) {
	svc, repo, upstream := siwcHTTPFixture(t, siwcCompletedTextSSE())
	RecordOpenAIAuthorizedIdentity(repo.parent.Credentials, "changed@example.invalid")
	body := []byte(`{"model":"alias","input":"hello"}`)
	c, recorder := siwcHTTPContext(body, "/v1/responses")
	result, err := svc.Forward(t.Context(), c, repo.account, body)
	require.Error(t, err)
	require.Nil(t, result)
	require.Empty(t, upstream.requests)
	require.Equal(t, "OPENAI_SIWC_PARENT_IDENTITY_MISMATCH", gjson.GetBytes(recorder.Body.Bytes(), "error.code").String())
}

func TestOpenAISiwcHTTPNativeParameterFailureMakesNoUpstreamCall(t *testing.T) {
	for _, field := range []string{"max_output_tokens", "temperature", "previous_response_id", "background"} {
		t.Run(field, func(t *testing.T) {
			svc, repo, upstream := siwcHTTPFixture(t, siwcCompletedTextSSE())
			body, _ := json.Marshal(map[string]any{"model": "alias", "input": "hello", field: "explicit"})
			c, recorder := siwcHTTPContext(body, "/v1/responses")
			_, err := svc.Forward(context.Background(), c, repo.account, body)
			require.Error(t, err)
			require.Equal(t, 400, recorder.Code)
			require.Equal(t, field, gjson.GetBytes(recorder.Body.Bytes(), "error.param").String())
			require.Empty(t, upstream.requests)
		})
	}
}

func TestOpenAISiwcHTTPFailureDoesNotRetryOrChangeCredentialFlow(t *testing.T) {
	for _, protocol := range []string{"responses", "chat", "messages"} {
		for _, status := range []int{400, 401, 403, 429, 503} {
			t.Run(fmt.Sprintf("%s/%d", protocol, status), func(t *testing.T) {
				svc, repo, upstream := siwcHTTPFixture(t, "")
				code := "subscription_sharing_unsupported_capability"
				switch status {
				case 401:
					code = "subscription_sharing_invalid_user"
				case 403:
					code = "chatpass_v2_scope_not_authorized"
				case 429:
					code = "subscription_sharing_usage_limit_exceeded"
				case 503:
					code = "subscription_sharing_usage_unavailable"
				}
				upstream.responses[1] = &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {"req_http_failure"}}, Body: io.NopCloser(strings.NewReader(fmt.Sprintf(`{"error":{"code":%q,"param":"model","message":"synthetic rejection"}}`, code)))}
				body := []byte(`{"model":"alias","input":"hello"}`)
				if protocol != "responses" {
					body = []byte(`{"model":"alias","max_tokens":12,"messages":[{"role":"user","content":"hello"}]}`)
				}
				c, recorder := siwcHTTPContext(body, "/v1/"+protocol)
				_, err := runSIWCHTTP(t, svc, c, repo.account, body, protocol)
				require.Error(t, err)
				require.Len(t, upstream.requests, 2)
				require.Equal(t, "synthetic_access", repo.account.GetCredential("access_token"))
				require.Equal(t, "synthetic_refresh", repo.account.GetCredential("refresh_token"))
				require.Equal(t, "authorized", repo.account.GetCredential("siwc_authorization_status"))
				require.Equal(t, "parent-bearer", repo.parent.GetCredential("access_token"))
				require.Equal(t, "parent-refresh", repo.parent.GetCredential("refresh_token"))
				require.Equal(t, StatusError, repo.parent.Status)
				require.True(t, OpenAISiwcRequestSelected(c))
				if status == 503 {
					var retry *UpstreamFailoverError
					require.ErrorAs(t, err, &retry)
					require.Equal(t, status, retry.StatusCode)
					require.Equal(t, 1, retry.SameAccountRetryMax)
					require.Empty(t, recorder.Body.String())
				} else {
					require.Equal(t, status, recorder.Code)
					require.Equal(t, code, gjson.GetBytes(recorder.Body.Bytes(), "error.code").String())
					require.Equal(t, "model", gjson.GetBytes(recorder.Body.Bytes(), "error.param").String())
					require.Equal(t, "req_http_failure", recorder.Header().Get("x-request-id"))
				}
			})
		}
	}
}

func TestOpenAISiwcCompatContentValidationDistinguishesTextAndParts(t *testing.T) {
	for _, mode := range []OpenAISiwcRequestMode{OpenAISiwcChatRequest, OpenAISiwcMessagesRequest} {
		for _, content := range []string{`"hello"`, `null`, `[]`, `[{"type":"text","text":"hello"}]`, `[{"type":"tool_result","tool_use_id":"call_exact","content":"result text"}]`, `[{"type":"tool_result","tool_use_id":"call_exact","content":[{"type":"text","text":"result text"}]}]`} {
			body := []byte(`{"messages":[{"role":"user","content":` + content + `}]}`)
			require.NoError(t, validateSiwcCompatCapabilities(body, mode), "mode=%s content=%s", mode, content)
		}
		for _, content := range []string{`123`, `{"type":"text","text":"malformed singleton"}`, `[{"type":"input_audio"}]`, `[{"type":"tool_result","tool_use_id":"call_exact","content":[{"type":"video"}]}]`} {
			body := []byte(`{"messages":[{"role":"user","content":` + content + `}]}`)
			require.Error(t, validateSiwcCompatCapabilities(body, mode), "mode=%s content=%s", mode, content)
		}
	}
}

func TestOpenAISiwcMessagesPreservesEntireHistoryBeforeContinuation(t *testing.T) {
	svc, repo, upstream := siwcHTTPFixture(t, siwcCompletedTextSSE())
	messages := []map[string]any{}
	for i := 0; i < 20; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		messages = append(messages, map[string]any{"role": role, "content": fmt.Sprintf("turn-%02d", i)})
	}
	body, _ := json.Marshal(map[string]any{"model": "alias", "max_tokens": 100, "messages": messages})
	c, _ := siwcHTTPContext(body, "/v1/messages")
	_, err := svc.ForwardAsAnthropic(context.Background(), c, repo.account, body, "session-preexisting", "")
	require.NoError(t, err)
	require.NotContains(t, string(upstream.lastBody), "previous_response_id")
	for i := 0; i < 20; i++ {
		require.Contains(t, string(upstream.lastBody), fmt.Sprintf("turn-%02d", i))
	}
}

func TestOpenAISiwcStrictResponseTerminalMatrix(t *testing.T) {
	for _, protocol := range []string{"responses", "chat", "messages"} {
		for _, stream := range []bool{false, true} {
			for _, terminal := range []string{"failed", "incomplete", "done", "eof", "sentinel", "bad-completed"} {
				t.Run(fmt.Sprintf("%s/%t/%s", protocol, stream, terminal), func(t *testing.T) {
					body := ""
					switch terminal {
					case "eof":
						body = "data: {\"type\":\"response.created\"}\n\n"
					case "sentinel":
						body = "data: [DONE]\n\n"
					case "bad-completed":
						body = "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"in_progress\"}}\n\n"
					default:
						body = fmt.Sprintf("data: {\"type\":\"response.%s\",\"response\":{\"status\":%q}}\n\n", terminal, terminal)
					}
					svc := &OpenAIGatewayService{}
					account := siwcHTTPAccountFixture()
					c, recorder := siwcHTTPContext(nil, "/v1/"+protocol)
					result, err := svc.handleOpenAISiwcResponse(context.Background(), &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, c, account, protocol, stream, "alias", "visible", "visible", time.Now())
					require.Error(t, err)
					if stream && terminal == "eof" {
						require.Equal(t, 200, recorder.Code, "the created/role prelude has already committed SSE response headers")
						require.Contains(t, recorder.Header().Get("Content-Type"), "text/event-stream")
					} else {
						require.Equal(t, 502, recorder.Code)
					}
					require.Contains(t, recorder.Body.String(), `"error"`)
					require.NotNil(t, result)
					require.True(t, result.UpstreamError)
					require.False(t, result.StreamCompleted)
					require.NotContains(t, recorder.Body.String(), `"type":"response.completed"`)
					require.NotContains(t, recorder.Body.String(), "[DONE]")
					require.NotContains(t, recorder.Body.String(), `"finish_reason":"stop"`)
					require.NotContains(t, recorder.Body.String(), "message_stop")
				})
			}
		}
	}
}

func TestOpenAISiwcStreamingErrorsKeepCodeParamRequestIDAndBoundRetries(t *testing.T) {
	for _, protocol := range []string{"responses", "chat", "messages"} {
		for _, status := range []int{429, 503} {
			for _, started := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%d/%t", protocol, status, started), func(t *testing.T) {
					code := "subscription_sharing_usage_limit_exceeded"
					if status == 503 {
						code = "subscription_sharing_usage_unavailable"
					}
					body := ""
					if started {
						body = "data: {\"type\":\"response.output_text.delta\",\"delta\":\"partial\"}\n\n"
					}
					body += fmt.Sprintf("data: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"code\":%q,\"param\":\"tools[0].type\",\"message\":\"upstream failure\"}}}\n\n", code)
					account := siwcHTTPAccountFixture()
					repo := &siwcHTTPFixtureRepo{account: account}
					svc := &OpenAIGatewayService{accountRepo: repo}
					c, recorder := siwcHTTPContext(nil, "/v1/"+protocol)
					_, err := svc.handleOpenAISiwcResponse(context.Background(), &http.Response{StatusCode: 200, Header: http.Header{"X-Request-Id": {"req_error"}}, Body: io.NopCloser(strings.NewReader(body))}, c, account, protocol, true, "alias", "visible", "visible", time.Now())
					require.Error(t, err)
					var failover *UpstreamFailoverError
					if status == 503 && !started {
						require.ErrorAs(t, err, &failover)
						require.True(t, failover.RetryableOnSameAccount)
						require.Equal(t, 1, failover.SameAccountRetryMax)
						require.Empty(t, recorder.Body.String())
						require.False(t, c.Writer.Written())
					} else {
						require.False(t, errors.As(err, &failover))
						require.Contains(t, recorder.Body.String(), code)
						require.Contains(t, recorder.Body.String(), "tools[0].type")
						require.Equal(t, "req_error", recorder.Header().Get("x-request-id"))
						require.NotContains(t, recorder.Body.String(), "message_stop")
						require.NotContains(t, recorder.Body.String(), "[DONE]")
					}
					if status == 429 {
						require.Equal(t, 1, repo.pauseCalls)
						require.Contains(t, repo.pauseReason, "local_usage_retry_pause")
						require.WithinDuration(t, time.Now().Add(time.Minute), repo.pauseUntil, 2*time.Second)
						require.Nil(t, account.RateLimitResetAt)
					} else {
						require.Zero(t, repo.pauseCalls)
						require.Equal(t, "synthetic_refresh", account.GetCredential("refresh_token"))
						require.Equal(t, "authorized", account.GetCredential("siwc_authorization_status"))
					}
				})
			}
		}
	}
}

func TestOpenAISiwcContentTypeAndToolOnlyCompletion(t *testing.T) {
	for _, protocol := range []string{"responses", "chat", "messages"} {
		for _, stream := range []bool{false, true} {
			for _, contentType := range []string{"", "text/event-stream", "application/json"} {
				t.Run(fmt.Sprintf("%s/%t/%s", protocol, stream, contentType), func(t *testing.T) {
					body := "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_tools\",\"status\":\"completed\",\"output\":[{\"type\":\"function_call\",\"name\":\"send\",\"call_id\":\"call_exact\",\"arguments\":\"{\\\"x\\\":1}\"}],\"usage\":{\"input_tokens\":1,\"output_tokens\":2}}}\n\n"
					c, recorder := siwcHTTPContext(nil, "/v1/"+protocol)
					svc := &OpenAIGatewayService{}
					result, err := svc.handleOpenAISiwcResponse(context.Background(), &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {contentType}}, Body: io.NopCloser(strings.NewReader(body))}, c, siwcHTTPAccountFixture(), protocol, stream, "alias", "visible", "visible", time.Now())
					if contentType == "application/json" {
						require.Error(t, err)
						require.Equal(t, 502, recorder.Code)
					} else {
						require.NoError(t, err)
						require.NotNil(t, result)
						require.Equal(t, 2, result.Usage.OutputTokens)
						require.Contains(t, recorder.Body.String(), "call_exact")
						require.Contains(t, recorder.Body.String(), "send")
					}
				})
			}
		}
	}
}

func TestOpenAISiwcChatCustomToolTwoRoundTrip(t *testing.T) {
	original := []byte(`{"model":"alias","tools":[{"type":"custom","custom":{"name":"patch","format":{"type":"text"}}}],"tool_choice":{"type":"custom","custom":{"name":"patch"}},"messages":[{"role":"assistant","tool_calls":[{"id":"call_custom","type":"custom","custom":{"name":"patch","input":"patch body"}}]},{"role":"tool","tool_call_id":"call_custom","content":"applied"},{"role":"user","content":"next"}]}`)
	var parsed apicompat.ChatCompletionsRequest
	require.NoError(t, json.Unmarshal(original, &parsed))
	converted, err := apicompat.ChatCompletionsToResponses(&parsed)
	require.NoError(t, err)
	raw, err := json.Marshal(converted)
	require.NoError(t, err)
	raw, err = adaptSiwcChatTools(original, raw)
	require.NoError(t, err)
	raw, err = NormalizeOpenAISiwcRequest(raw, OpenAISiwcInternalRequest)
	require.NoError(t, err)
	require.Equal(t, "custom", gjson.GetBytes(raw, "input.0.tools.0.type").String())
	require.Equal(t, "custom_tool_call", gjson.GetBytes(raw, "input.1.type").String())
	require.Equal(t, "call_custom", gjson.GetBytes(raw, "input.1.call_id").String())
	require.Equal(t, "patch body", gjson.GetBytes(raw, "input.1.input").String())
	require.Equal(t, "custom_tool_call_output", gjson.GetBytes(raw, "input.2.type").String())
	require.Equal(t, "call_custom", gjson.GetBytes(raw, "input.2.call_id").String())
	require.Equal(t, "applied", gjson.GetBytes(raw, "input.2.output").String())
	require.Equal(t, "custom", gjson.GetBytes(raw, "tool_choice.type").String())
	response := &apicompat.ResponsesResponse{Status: "completed", RenderCustomToolCalls: true, Output: []apicompat.ResponsesOutput{{Type: "custom_tool_call", CallID: "call_custom", Name: "patch", Input: "patch body"}}}
	raw, err = json.Marshal(apicompat.ResponsesToChatCompletions(response, "alias"))
	require.NoError(t, err)
	raw, err = restoreSiwcChatBufferedTools(raw, response)
	require.NoError(t, err)
	require.Equal(t, "custom", gjson.GetBytes(raw, "choices.0.message.tool_calls.0.type").String())
	require.Equal(t, "patch body", gjson.GetBytes(raw, "choices.0.message.tool_calls.0.custom.input").String())
	require.Equal(t, "call_custom", gjson.GetBytes(raw, "choices.0.message.tool_calls.0.id").String())
}

func TestOpenAISiwcHTTPUsesAuthoritativeCredentialAndAccountProxy(t *testing.T) {
	svc, repo, upstream := siwcHTTPFixture(t, siwcCompletedTextSSE())
	proxyID := int64(27)
	repo.account.ProxyID = &proxyID
	repo.account.Proxy = &Proxy{ID: proxyID, Protocol: ProxyProtocolHTTP, Host: "proxy.example.invalid", Port: 8080, Status: StatusActive}
	stale := *repo.account
	stale.Credentials = maps.Clone(repo.account.Credentials)
	stale.Credentials["access_token"] = "stale_token"
	stale.Proxy = &Proxy{Protocol: ProxyProtocolHTTP, Host: "stale.invalid", Port: 9999}
	body := []byte(`{"model":"alias","input":"hello"}`)
	c, _ := siwcHTTPContext(body, "/v1/responses")
	_, err := svc.Forward(context.Background(), c, &stale, body)
	require.NoError(t, err)
	require.Len(t, upstream.requests, 2)
	require.Equal(t, "Bearer synthetic_access", upstream.lastReq.Header.Get("Authorization"))
	require.Equal(t, []string{repo.account.Proxy.URL(), repo.account.Proxy.URL()}, upstream.proxyURLs)
}

func TestOpenAISiwcHTTPRevalidatesAfterModelSettingsRead(t *testing.T) {
	svc, repo, upstream := siwcHTTPFixture(t, siwcCompletedTextSSE())
	svc.settingService.settingRepo = &siwcSettingsOnRead{
		SettingRepository: svc.settingService.settingRepo,
		onRead: func() {
			repo.account.Credentials["access_token"] = "synthetic-new-token"
		},
	}
	body := []byte(`{"model":"alias","input":"hello"}`)
	c, recorder := siwcHTTPContext(body, "/v1/responses")
	_, err := svc.Forward(t.Context(), c, repo.account, body)
	require.Error(t, err)
	require.Equal(t, "OPENAI_SIWC_CREDENTIAL_CHANGED", gjson.GetBytes(recorder.Body.Bytes(), "error.code").String())
	require.Empty(t, upstream.requests)
}

func TestOpenAISiwcHTTPNativeToolHistoryTwoRoundTrip(t *testing.T) {
	toolResponse := `{"id":"resp_tools","status":"completed","model":"visible","output":[{"type":"function_call","call_id":"call_original","namespace":"team","name":"send","arguments":"{\"x\":1}"}],"usage":{"input_tokens":2,"output_tokens":3}}`
	sse := "data: {\"type\":\"response.completed\",\"response\":" + toolResponse + "}\n\n"
	svc, repo, upstream := siwcHTTPFixture(t, sse)
	upstream.responses = append(upstream.responses, &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(siwcCompletedTextSSE()))})
	tools := `[{"type":"namespace","name":"team","tools":[{"type":"function","name":"send","parameters":{"type":"object"}}]}]`
	first := []byte(`{"model":"alias","input":"hello","tools":` + tools + `,"tool_choice":{"type":"function","namespace":"team","name":"send"}}`)
	c, recorder := siwcHTTPContext(first, "/v1/responses")
	_, err := svc.Forward(context.Background(), c, repo.account, first)
	require.NoError(t, err)
	call := gjson.GetBytes(recorder.Body.Bytes(), "output.0").Raw
	require.Equal(t, "call_original", gjson.Get(call, "call_id").String())
	require.Equal(t, "team", gjson.Get(call, "namespace").String())
	require.Equal(t, "team", gjson.GetBytes(upstream.lastBody, "tool_choice.namespace").String())
	second := []byte(`{"model":"alias","tools":` + tools + `,"input":[{"role":"user","content":"hello"},` + call + `,{"type":"function_call_output","call_id":"call_original","output":"result payload"},{"role":"user","content":"continue"}]}`)
	c, _ = siwcHTTPContext(second, "/v1/responses")
	_, err = svc.Forward(context.Background(), c, repo.account, second)
	require.NoError(t, err)
	require.Len(t, upstream.requests, 3)
	require.Equal(t, "call_original", gjson.GetBytes(upstream.lastBody, "input.1.call_id").String())
	require.Equal(t, "team", gjson.GetBytes(upstream.lastBody, "input.1.namespace").String())
	require.Equal(t, "call_original", gjson.GetBytes(upstream.lastBody, "input.2.call_id").String())
	require.Equal(t, "result payload", gjson.GetBytes(upstream.lastBody, "input.2.output").String())
}

func TestOpenAISiwcCodexClientTextDoesNotInjectHostedImageTool(t *testing.T) {
	svc, repo, upstream := siwcHTTPFixture(t, siwcCompletedTextSSE())
	svc.cfg.Gateway.CodexImageGenerationBridgeEnabled = true
	require.False(t, svc.isCodexImageGenerationBridgeEnabled(context.Background(), repo.account, nil))
	require.True(t, svc.isCodexImageGenerationBridgeEnabled(context.Background(), &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth}, nil))
	body := []byte(`{"model":"alias","input":"hello","stream":false}`)
	c, _ := siwcHTTPContext(body, "/v1/responses")
	c.Request.Header.Set("User-Agent", CodexCanonicalUserAgent())
	c.Request.Header.Set("originator", "codex_cli_rs")
	result, err := svc.Forward(context.Background(), c, repo.account, body)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Len(t, upstream.requests, 2)
	require.NotContains(t, string(upstream.lastBody), "image_generation")
	require.Equal(t, OpenAISiwcResponsesURL, upstream.lastReq.URL.String())
	require.True(t, HTTPUpstreamRedirectsDisabled(upstream.lastReq.Context()))
}

func TestOpenAISiwcNativeMultilineSSEOutputIsACompleteEvent(t *testing.T) {
	original := `{"type":"response.completed",` + "\n" + `"response":{"id":"resp_multiline","status":"completed","output":[],"usage":{"input_tokens":3,"output_tokens":1}}}`
	upstream := "event: response.completed\ndata: " + strings.ReplaceAll(original, "\n", "\ndata: ") + "\n\n"
	c, recorder := siwcHTTPContext(nil, "/v1/responses")
	svc := &OpenAIGatewayService{}
	_, err := svc.handleOpenAISiwcResponse(context.Background(), &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(upstream))}, c, siwcHTTPAccountFixture(), "responses", true, "visible", "visible", "visible", time.Now())
	require.NoError(t, err)
	payload, err := ReadOpenAISiwcSSE(context.Background(), strings.NewReader(recorder.Body.String()), 4096, nil)
	require.NoError(t, err)
	require.JSONEq(t, original, string(payload))
}

func TestOpenAISiwcHTTPFailedTerminalKeepsMeasuredUsage(t *testing.T) {
	for _, typ := range []string{"response.failed", "response.incomplete", "error"} {
		body := fmt.Sprintf("data: {\"type\":%q,\"response\":{\"id\":\"resp_failed_usage\",\"status\":\"failed\",\"usage\":{\"input_tokens\":13,\"output_tokens\":4},\"error\":{\"code\":\"subscription_sharing_usage_limit_exceeded\"}}}\n\n", typ)
		c, _ := siwcHTTPContext(nil, "/v1/responses")
		svc := &OpenAIGatewayService{}
		result, err := svc.handleOpenAISiwcResponse(context.Background(), &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, c, siwcHTTPAccountFixture(), "responses", false, "visible", "visible", "visible", time.Now())
		require.Error(t, err)
		require.NotNil(t, result)
		require.Equal(t, 13, result.Usage.InputTokens)
		require.Equal(t, 4, result.Usage.OutputTokens)
		require.Equal(t, "resp_failed_usage", result.ResponseID)
	}
}

func TestOpenAISiwcMessagesToolRoundTripPreservesCallIDAndNamespace(t *testing.T) {
	for _, stream := range []bool{false, true} {
		response := `{"id":"resp_tool","status":"completed","output":[{"type":"function_call","call_id":"fc_call_original","namespace":"team","name":"send","arguments":"{\"x\":1}"}]}`
		body := "data: {\"type\":\"response.completed\",\"response\":" + response + "}\n\n"
		c, recorder := siwcHTTPContext(nil, "/v1/messages")
		svc := &OpenAIGatewayService{}
		_, err := svc.handleOpenAISiwcResponse(context.Background(), &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, c, siwcHTTPAccountFixture(), "messages", stream, "alias", "visible", "visible", time.Now())
		require.NoError(t, err)
		require.Contains(t, recorder.Body.String(), "fc_call_original")
		require.Contains(t, recorder.Body.String(), `"namespace":"team"`)
	}
	original := []byte(`{"model":"alias","max_tokens":32,"tools":[{"name":"send","input_schema":{"type":"object"}}],"tool_choice":{"type":"tool","name":"send"},"messages":[{"role":"assistant","content":[{"type":"tool_use","id":"fc_call_original","namespace":"team","name":"send","input":{"x":1}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"fc_call_original","content":"result"}]}]}`)
	var req apicompat.AnthropicRequest
	require.NoError(t, json.Unmarshal(original, &req))
	converted, err := apicompat.AnthropicToResponsesWithOptions(&req, apicompat.AnthropicToResponsesOptions{DeferReasoningEffortValidation: true})
	require.NoError(t, err)
	raw, err := json.Marshal(converted)
	require.NoError(t, err)
	raw, err = adaptSiwcMessagesToolHistory(original, raw)
	require.NoError(t, err)
	raw, err = NormalizeOpenAISiwcRequest(raw, OpenAISiwcInternalRequest)
	require.NoError(t, err)
	require.Equal(t, "fc_call_original", gjson.GetBytes(raw, "input.1.call_id").String())
	require.Equal(t, "team", gjson.GetBytes(raw, "input.1.namespace").String())
	require.Equal(t, "fc_call_original", gjson.GetBytes(raw, "input.2.call_id").String())
	require.Equal(t, "result", gjson.GetBytes(raw, "input.2.output").String())
	require.Equal(t, "send", gjson.GetBytes(raw, "tool_choice.name").String())
}

func TestOpenAISiwcChatCustomToolStreamingKeepsCustomShape(t *testing.T) {
	response := `{"id":"resp_custom","status":"completed","output":[{"type":"custom_tool_call","call_id":"call_custom_exact","name":"patch","input":"patch contents"}]}`
	body := "data: {\"type\":\"response.completed\",\"response\":" + response + "}\n\n"
	c, recorder := siwcHTTPContext(nil, "/v1/chat/completions")
	svc := &OpenAIGatewayService{}
	_, err := svc.handleOpenAISiwcResponse(context.Background(), &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, c, siwcHTTPAccountFixture(), "chat", true, "alias", "visible", "visible", time.Now())
	require.NoError(t, err)
	require.Contains(t, recorder.Body.String(), `"type":"custom"`)
	require.Contains(t, recorder.Body.String(), `"input":"patch contents"`)
	require.Contains(t, recorder.Body.String(), "call_custom_exact")
}

func TestOpenAISiwcMessagesKeepsDocumentsAndURLImages(t *testing.T) {
	svc, repo, upstream := siwcHTTPFixture(t, siwcCompletedTextSSE())
	body := []byte(`{"model":"alias","max_tokens":10,"messages":[{"role":"user","content":[{"type":"text","text":"read the attachments"},{"type":"document","title":"report.pdf","source":{"type":"base64","media_type":"application/pdf","data":"c3ludGhldGlj"}},{"type":"image","source":{"type":"url","url":"https://images.example.invalid/synthetic.png"}}]}]}`)
	c, _ := siwcHTTPContext(body, "/v1/messages")
	_, err := svc.ForwardAsAnthropic(context.Background(), c, repo.account, body, "", "")
	require.NoError(t, err)
	require.Len(t, upstream.requests, 2)
	require.Contains(t, string(upstream.lastBody), `"type":"input_file"`)
	require.Contains(t, string(upstream.lastBody), `"filename":"report.pdf"`)
	require.Contains(t, string(upstream.lastBody), `data:application/pdf;base64,c3ludGhldGlj`)
	require.Contains(t, string(upstream.lastBody), `"type":"input_image"`)
	require.Contains(t, string(upstream.lastBody), "https://images.example.invalid/synthetic.png")
	require.Contains(t, string(upstream.lastBody), "read the attachments")
}

func TestOpenAISiwcBufferedCustomToolEventsKeepNativeType(t *testing.T) {
	body := "data: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"type\":\"custom_tool_call\",\"call_id\":\"custom_exact\",\"name\":\"patch\",\"input\":\"\"}}\n\n" +
		"data: {\"type\":\"response.custom_tool_call_input.delta\",\"output_index\":0,\"delta\":\"patch text\"}\n\n" +
		"data: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"type\":\"custom_tool_call\",\"call_id\":\"custom_exact\",\"name\":\"patch\",\"input\":\"patch text\"}}\n\n" +
		"data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[]}}\n\n"
	for _, protocol := range []string{"responses", "chat"} {
		c, recorder := siwcHTTPContext(nil, "/v1/"+protocol)
		svc := &OpenAIGatewayService{}
		_, err := svc.handleOpenAISiwcResponse(context.Background(), &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, c, siwcHTTPAccountFixture(), protocol, false, "alias", "visible", "visible", time.Now())
		require.NoError(t, err)
		require.Contains(t, recorder.Body.String(), "custom_exact")
		require.Contains(t, recorder.Body.String(), "patch text")
		if protocol == "responses" {
			require.Equal(t, "custom_tool_call", gjson.GetBytes(recorder.Body.Bytes(), "output.0.type").String())
		} else {
			require.Equal(t, "custom", gjson.GetBytes(recorder.Body.Bytes(), "choices.0.message.tool_calls.0.type").String())
		}
	}
}

func TestOpenAILegacyCodexBuilderRetainsPrivateProtocol(t *testing.T) {
	svc := &OpenAIGatewayService{cfg: &config.Config{}}
	body := []byte(`{"model":"gpt-5.4","input":[{"role":"user","content":"hello"}],"stream":true,"store":false}`)
	c, _ := siwcHTTPContext(body, "/v1/responses")
	account := &Account{ID: 732, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"access_token": "legacy-token", "chatgpt_account_id": "legacy-account"}}
	req, err := svc.buildUpstreamRequest(context.Background(), c, account, body, "legacy-token", true, "", false)
	require.NoError(t, err)
	require.Equal(t, chatgptCodexURL, req.URL.String())
	require.Equal(t, "chatgpt.com", req.Host)
	require.Equal(t, "Bearer legacy-token", req.Header.Get("Authorization"))
	require.NotEmpty(t, req.Header.Get("originator"))
	require.True(t, account.UsesOpenAICodexProtocol())
	require.NotEqual(t, OpenAISiwcResponsesURL, req.URL.String())
}

type siwcHTTPReadHook struct {
	io.ReadCloser
	beforeRead func()
}

func (r *siwcHTTPReadHook) Read(p []byte) (int, error) {
	if r.beforeRead != nil {
		r.beforeRead()
		r.beforeRead = nil
	}
	return r.ReadCloser.Read(p)
}

func TestOpenAISiwcHTTPErrorMeasuredUsageIsBillableOnceWithoutReplay(t *testing.T) {
	for _, protocol := range []string{"responses", "chat", "messages"} {
		for _, status := range []int{429, 503} {
			t.Run(fmt.Sprintf("%s/%d", protocol, status), func(t *testing.T) {
				svc, repo, upstream := siwcHTTPFixture(t, "")
				code := "subscription_sharing_usage_limit_exceeded"
				if status == 503 {
					code = "subscription_sharing_usage_unavailable"
				}
				rate := 1.75
				repo.parent.RateMultiplier = &rate
				parentID := repo.parent.ID
				wire := fmt.Sprintf(`{"error":{"code":%q,"message":"failure with usage"},"response":{"id":"resp_error_usage","usage":{"input_tokens":17,"output_tokens":6}}}`, code)
				upstream.responses[0] = &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Request: httptest.NewRequest(http.MethodPost, "/adapter-request", nil), Body: &siwcHTTPReadHook{
					ReadCloser: io.NopCloser(strings.NewReader(wire)),
					beforeRead: func() {
						rate = 9
						RecordOpenAIAuthorizedIdentity(repo.parent.Credentials, "changed@example.invalid")
					},
				}}
				body := []byte(`{"model":"alias","input":"hello"}`)
				if protocol != "responses" {
					body = []byte(`{"model":"alias","max_tokens":12,"messages":[{"role":"user","content":"hello"}]}`)
				}
				c, recorder := siwcHTTPContext(body, "/v1/"+protocol)
				result, err := runSIWCHTTP(t, svc, c, repo.account, body, protocol)
				require.Error(t, err)
				require.NotNil(t, result)
				require.True(t, result.BillableFailure)
				require.NotNil(t, result.siwcUsageLedger)
				require.Equal(t, repo.account.ID, result.siwcUsageLedger.routeID)
				require.Equal(t, parentID, result.siwcUsageLedger.owner.ID)
				require.Equal(t, 1.75, result.siwcUsageLedger.owner.BillingRateMultiplier())
				require.Empty(t, result.siwcUsageLedger.owner.Credentials)
				require.True(t, result.UpstreamError)
				require.False(t, result.SucceededForScheduling())
				require.Equal(t, 17, result.Usage.InputTokens)
				require.Equal(t, 6, result.Usage.OutputTokens)
				require.Equal(t, "resp_error_usage", result.ResponseID)
				require.Len(t, upstream.requests, 2)
				require.Equal(t, status, recorder.Code)
				var retry *UpstreamFailoverError
				require.False(t, errors.As(err, &retry))
			})
		}
	}
}

func TestOpenAISiwcMessagesMediaOrderAndToolResultOwnership(t *testing.T) {
	original := []byte(`{"model":"alias","tools":[{"name":"send","input_schema":{"type":"object"}}],"messages":[{"role":"assistant","content":[{"type":"tool_use","id":"call_order","namespace":"team","name":"send","input":{}}]},{"role":"user","content":[{"type":"text","text":"first"},{"type":"document","title":"a.txt","source":{"type":"text","data":"file text"}},{"type":"text","text":"second"},{"type":"image","source":{"type":"url","url":"https://images.example.invalid/a.png"}},{"type":"tool_result","tool_use_id":"call_order","content":[{"type":"text","text":"result before"},{"type":"image","source":{"type":"url","url":"https://images.example.invalid/result.png"}},{"type":"text","text":"result after"}]}]}]}`)
	var req apicompat.AnthropicRequest
	require.NoError(t, json.Unmarshal(original, &req))
	converted, err := apicompat.AnthropicToResponsesWithOptions(&req, apicompat.AnthropicToResponsesOptions{DeferReasoningEffortValidation: true})
	require.NoError(t, err)
	raw, err := json.Marshal(converted)
	require.NoError(t, err)
	raw, err = adaptSiwcMessagesToolHistory(original, raw)
	require.NoError(t, err)
	raw, err = NormalizeOpenAISiwcRequest(raw, OpenAISiwcInternalRequest)
	require.NoError(t, err)
	require.Equal(t, "function_call", gjson.GetBytes(raw, "input.1.type").String())
	require.Equal(t, "team", gjson.GetBytes(raw, "input.1.namespace").String())
	content := gjson.GetBytes(raw, "input.2.content")
	require.Equal(t, "first", content.Get("0.text").String())
	require.Equal(t, "input_file", content.Get("1.type").String())
	require.Equal(t, "second", content.Get("2.text").String())
	require.Equal(t, "input_image", content.Get("3.type").String())
	result := gjson.GetBytes(raw, "input.3")
	require.Equal(t, "function_call_output", result.Get("type").String())
	require.Equal(t, "call_order", result.Get("call_id").String())
	require.False(t, result.Get("namespace").Exists())
	require.Equal(t, "result before", result.Get("output.0.text").String())
	require.Equal(t, "https://images.example.invalid/result.png", result.Get("output.1.image_url").String())
	require.Equal(t, "result after", result.Get("output.2.text").String())
	require.Len(t, gjson.GetBytes(raw, "input").Array(), 4)
}

func TestOpenAISiwcMessagesCustomToolTwoRoundTrip(t *testing.T) {
	freeText := "patch text\n{\"json-looking\":true}"
	response := map[string]any{"id": "resp_custom_messages", "status": "completed", "output": []any{map[string]any{"type": "custom_tool_call", "name": "patch", "namespace": "team", "call_id": "custom_call_exact", "input": freeText}}}
	responseJSON, _ := json.Marshal(response)
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprint(stream), func(t *testing.T) {
			body := "data: {\"type\":\"response.completed\",\"response\":" + string(responseJSON) + "}\n\n"
			c, recorder := siwcHTTPContext(nil, "/v1/messages")
			svc := &OpenAIGatewayService{}
			_, err := svc.handleOpenAISiwcResponse(context.Background(), &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, c, siwcHTTPAccountFixture(), "messages", stream, "alias", "visible", "visible", time.Now())
			require.NoError(t, err)
			var block map[string]any
			if !stream {
				require.NoError(t, json.Unmarshal([]byte(gjson.GetBytes(recorder.Body.Bytes(), "content.0").Raw), &block))
			} else {
				var parser openAICompatSSEFrameParser
				var input strings.Builder
				for _, line := range strings.Split(recorder.Body.String(), "\n") {
					frame, ok := parser.AddLine(line)
					if !ok {
						continue
					}
					event := gjson.Parse(frame.Data)
					if event.Get("type").String() == "content_block_start" && event.Get("content_block.type").String() == "tool_use" {
						require.NoError(t, json.Unmarshal([]byte(event.Get("content_block").Raw), &block))
					}
					if event.Get("delta.type").String() == "input_json_delta" {
						input.WriteString(event.Get("delta.partial_json").String())
					}
				}
				var decoded map[string]any
				require.NoError(t, json.Unmarshal([]byte(input.String()), &decoded))
				block["input"] = decoded
			}
			require.Equal(t, "custom_call_exact", block["id"])
			require.Equal(t, "team", block["namespace"])
			input, _ := block["input"].(map[string]any)
			require.Equal(t, freeText, input["input"])
			next := map[string]any{"model": "alias", "tools": []any{map[string]any{"type": "namespace", "name": "team", "tools": []any{map[string]any{"type": "custom", "name": "patch", "format": map[string]any{"type": "text"}}}}}, "tool_choice": map[string]any{"type": "tool", "namespace": "team", "name": "patch"}, "messages": []any{map[string]any{"role": "assistant", "content": []any{block}}, map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": "custom_call_exact", "content": "applied exactly"}}}}}
			original, _ := json.Marshal(next)
			var req apicompat.AnthropicRequest
			require.NoError(t, json.Unmarshal(original, &req))
			converted, err := apicompat.AnthropicToResponsesWithOptions(&req, apicompat.AnthropicToResponsesOptions{DeferReasoningEffortValidation: true})
			require.NoError(t, err)
			raw, _ := json.Marshal(converted)
			raw, err = adaptSiwcMessagesToolHistory(original, raw)
			require.NoError(t, err)
			raw, err = NormalizeOpenAISiwcRequest(raw, OpenAISiwcInternalRequest)
			require.NoError(t, err)
			require.Equal(t, "custom_tool_call", gjson.GetBytes(raw, "input.0.type").String())
			require.Equal(t, freeText, gjson.GetBytes(raw, "input.0.input").String())
			require.Equal(t, "team", gjson.GetBytes(raw, "input.0.namespace").String())
			require.Equal(t, "custom_call_exact", gjson.GetBytes(raw, "input.0.call_id").String())
			require.Equal(t, "custom_tool_call_output", gjson.GetBytes(raw, "input.1.type").String())
			require.Equal(t, "applied exactly", gjson.GetBytes(raw, "input.1.output").String())
			require.False(t, gjson.GetBytes(raw, "input.1.namespace").Exists())
			require.Equal(t, "custom", gjson.GetBytes(raw, "tool_choice.type").String())
		})
	}
}

func TestOpenAISiwcEndpointCapabilitiesFailClosedBeforeOAuthDefaults(t *testing.T) {
	account := siwcHTTPAccountFixture()
	for _, capability := range []OpenAIEndpointCapability{OpenAIEndpointCapabilityResponses, OpenAIEndpointCapabilityResponsesNative, OpenAIEndpointCapabilityChatCompletions, OpenAIEndpointCapabilityMessages, OpenAIEndpointCapabilityResponsesWebSocket} {
		require.True(t, account.SupportsOpenAIEndpointCapability(capability))
		require.Equal(t, OpenAIEndpointSupportSupported, account.OpenAIEndpointCapabilitySupport(capability))
	}
	for _, capability := range []OpenAIEndpointCapability{OpenAIEndpointCapabilityLive, OpenAIEndpointCapabilityFiles, OpenAIEndpointCapabilityResponsesCompact, OpenAIEndpointCapabilityImagesGenerations, OpenAIEndpointCapabilityImagesEdits, OpenAIEndpointCapabilityEmbeddings, OpenAIEndpointCapabilityAlphaSearch} {
		require.False(t, account.SupportsOpenAIEndpointCapability(capability))
		require.Equal(t, OpenAIEndpointSupportUnsupported, account.OpenAIEndpointCapabilitySupport(capability))
	}
}
