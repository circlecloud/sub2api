package service

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const aetherWrappedCyberPolicyJSON = `{"error":{"code":"cyber_policy","message":"This content was flagged for possible cybersecurity risk. Please adjust your request and try again.","param":null,"type":"invalid_request","upstream_status":400}}`

func newWrappedErrorTestContext(t *testing.T, path string) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, path, nil)
	return c, rec
}

func newWrappedErrorAPIKeyAccount() *Account {
	return &Account{
		ID:          493,
		Name:        "aether-relay-apikey",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{
			"api_key":  "sk-test-upstream-key",
			"base_url": "https://relay.example.invalid/v1",
		},
	}
}

func TestHandleNonStreamingResponse_Wrapped200CyberPolicyWithHeartbeatWhitespace(t *testing.T) {
	c, rec := newWrappedErrorTestContext(t, "/v1/responses")
	svc := &OpenAIGatewayService{cfg: &config.Config{}}
	account := newWrappedErrorAPIKeyAccount()

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type":      []string{"application/json"},
			"Cache-Control":     []string{"no-cache, no-transform"},
			"X-Accel-Buffering": []string{"no"},
			"Content-Length":    []string{"9999"},
			"X-Request-Id":      []string{"req-aether-hb-1"},
		},
		Body: io.NopCloser(strings.NewReader("\n\n   \n" + aetherWrappedCyberPolicyJSON + "\n")),
	}

	result, err := svc.handleNonStreamingResponse(context.Background(), resp, c, account, "gpt-5.4", "gpt-5.4")
	require.Nil(t, result)
	require.Error(t, err)
	require.Contains(t, err.Error(), "openai cyber_policy")
	require.NotContains(t, err.Error(), "parse response: invalid json response")

	var failoverErr *UpstreamFailoverError
	require.False(t, errors.As(err, &failoverErr), "cyber_policy must not trigger account failover")

	require.Equal(t, http.StatusBadRequest, rec.Code, "wrapped cyber_policy must map to 400 instead of 502")
	require.True(t, IsResponseCommitted(c), "response must be marked committed to prevent 502 fallback")
	require.Contains(t, rec.Header().Get("Content-Type"), "application/json")
	require.Empty(t, rec.Header().Get("Content-Encoding"))

	body := rec.Body.String()
	require.True(t, strings.HasPrefix(body, "{"), "leading heartbeat whitespace must be trimmed")
	require.Equal(t, "cyber_policy", gjson.Get(body, "error.code").String())
	require.Equal(t, "invalid_request", gjson.Get(body, "error.type").String())
	require.Contains(t, gjson.Get(body, "error.message").String(), "cybersecurity risk")
	require.NotContains(t, body, "Upstream request failed")

	mark := GetOpsCyberPolicy(c)
	require.NotNil(t, mark, "cyber_policy security mark must still be recorded")
	require.Equal(t, "cyber_policy", mark.Code)
	require.Equal(t, http.StatusBadRequest, mark.UpstreamStatus)
	require.Contains(t, mark.Message, "cybersecurity risk")
}

func TestHandleNonStreamingResponse_Wrapped200CyberPolicyWithoutOrWith5xxUpstreamStatus(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{
			name: "missing upstream_status defaults to 400",
			body: `{"error":{"code":"cyber_policy","message":"Flagged for cyber policy."}}`,
		},
		{
			name: "5xx upstream_status normalized to 400 for cyber_policy",
			body: `{"error":{"code":"cyber_policy","message":"Flagged for cyber policy.","upstream_status":500}}`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, rec := newWrappedErrorTestContext(t, "/v1/responses")
			svc := &OpenAIGatewayService{cfg: &config.Config{}}
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(tc.body)),
			}

			result, err := svc.handleNonStreamingResponse(context.Background(), resp, c, newWrappedErrorAPIKeyAccount(), "gpt-5.4", "gpt-5.4")
			require.Nil(t, result)
			require.Error(t, err)
			require.Contains(t, err.Error(), "openai cyber_policy")

			var failoverErr *UpstreamFailoverError
			require.False(t, errors.As(err, &failoverErr))
			require.Equal(t, http.StatusBadRequest, rec.Code)
			require.Equal(t, "cyber_policy", gjson.Get(rec.Body.String(), "error.code").String())

			mark := GetOpsCyberPolicy(c)
			require.NotNil(t, mark)
			require.Equal(t, http.StatusBadRequest, mark.UpstreamStatus)
		})
	}
}

func TestHandleNonStreamingResponse_Wrapped200Deterministic400Errors(t *testing.T) {
	tests := []struct {
		name      string
		body      string
		wantType  string
		wantCode  string
		wantParam string
		wantMsg   string
	}{
		{
			name: "explicit upstream_status 400 preserves code and param",
			body: "  \n" + `{"error":{"type":"invalid_request_error","code":"invalid_function_parameters","param":"input[0].tools","message":"Invalid schema for function","upstream_status":400}}`,
			wantType:  "invalid_request_error",
			wantCode:  "invalid_function_parameters",
			wantParam: "input[0].tools",
			wantMsg:   "Invalid schema for function",
		},
		{
			name:     "inferred 400 from invalid_request_error without upstream_status",
			body:     `{"error":{"type":"invalid_request_error","code":"context_length_exceeded","message":"Your input exceeds the context window of this model."}}`,
			wantType: "invalid_request_error",
			wantCode: "context_length_exceeded",
			wantMsg:  "Your input exceeds the context window of this model.",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, rec := newWrappedErrorTestContext(t, "/v1/responses")
			svc := &OpenAIGatewayService{cfg: &config.Config{}}
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(tc.body)),
			}

			result, err := svc.handleNonStreamingResponse(context.Background(), resp, c, newWrappedErrorAPIKeyAccount(), "gpt-5.4", "gpt-5.4")
			require.Nil(t, result)
			require.Error(t, err)
			require.NotContains(t, err.Error(), "parse response: invalid json response")

			var failoverErr *UpstreamFailoverError
			require.False(t, errors.As(err, &failoverErr))

			require.Equal(t, http.StatusBadRequest, rec.Code)
			require.True(t, IsResponseCommitted(c))
			require.Nil(t, GetOpsCyberPolicy(c))

			got := rec.Body.String()
			require.Equal(t, tc.wantType, gjson.Get(got, "error.type").String())
			require.Equal(t, tc.wantCode, gjson.Get(got, "error.code").String())
			require.Equal(t, tc.wantParam, gjson.Get(got, "error.param").String())
			require.Equal(t, tc.wantMsg, gjson.Get(got, "error.message").String())
			require.NotContains(t, got, "Upstream request failed")
		})
	}
}

func TestHandleNonStreamingResponse_Wrapped200Preserves401And403SecurityBoundary(t *testing.T) {
	body401 := `{"error":{"type":"authentication_error","message":"Incorrect API key provided: sk-secret","upstream_status":401}}`

	t.Run("with account triggers failover instead of leaking 401", func(t *testing.T) {
		c, rec := newWrappedErrorTestContext(t, "/v1/responses")
		svc := &OpenAIGatewayService{cfg: &config.Config{}}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body401)),
		}

		result, err := svc.handleNonStreamingResponse(context.Background(), resp, c, newWrappedErrorAPIKeyAccount(), "gpt-5.4", "gpt-5.4")
		require.Nil(t, result)
		require.Error(t, err)
		require.NotContains(t, err.Error(), "parse response: invalid json response")

		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		require.Equal(t, http.StatusUnauthorized, failoverErr.StatusCode)
		require.Equal(t, 0, rec.Body.Len(), "failover must not commit response before account switch")
	})

	t.Run("nil account maps 401 to sanitized 502", func(t *testing.T) {
		c, rec := newWrappedErrorTestContext(t, "/v1/responses")
		svc := &OpenAIGatewayService{cfg: &config.Config{}}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body401)),
		}

		result, err := svc.handleNonStreamingResponse(context.Background(), resp, c, nil, "gpt-5.4", "gpt-5.4")
		require.Nil(t, result)
		require.Error(t, err)
		require.Equal(t, http.StatusBadGateway, rec.Code)
		require.NotContains(t, rec.Body.String(), "sk-secret")
		require.Equal(t, "upstream_error", gjson.Get(rec.Body.String(), "error.type").String())
	})
}

func TestHandleNonStreamingResponse_Wrapped200Upstream503TriggersFailoverInsteadOfParseError(t *testing.T) {
	c, rec := newWrappedErrorTestContext(t, "/v1/responses")
	svc := &OpenAIGatewayService{cfg: &config.Config{}}
	body503 := "\n\n" + `{"error":{"type":"upstream_error","message":"Codex is at capacity","code":503,"upstream_status":503}}`
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body503)),
	}

	result, err := svc.handleNonStreamingResponse(context.Background(), resp, c, newWrappedErrorAPIKeyAccount(), "gpt-5.4", "gpt-5.4")
	require.Nil(t, result)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "parse response: invalid json response")

	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusServiceUnavailable, failoverErr.StatusCode)
	require.Equal(t, 0, rec.Body.Len())
}

func TestHandleNonStreamingResponse_GenuineSuccessWithNullErrorUnchanged(t *testing.T) {
	c, rec := newWrappedErrorTestContext(t, "/v1/responses")
	svc := &OpenAIGatewayService{cfg: &config.Config{}}

	successBody := "\n\n" + `{"id":"resp_ok_1","object":"response","model":"gpt-5.4","status":"completed","error":null,"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hello"}]}],"usage":{"input_tokens":12,"output_tokens":8,"total_tokens":20}}`
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(successBody)),
	}

	result, err := svc.handleNonStreamingResponse(context.Background(), resp, c, newWrappedErrorAPIKeyAccount(), "gpt-5.4", "gpt-5.4")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, 12, result.InputTokens)
	require.Equal(t, 8, result.OutputTokens)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "resp_ok_1", gjson.Get(rec.Body.String(), "id").String())
	require.Nil(t, GetOpsCyberPolicy(c))
}

func TestHandleNonStreamingResponse_EmptyWhitespaceAndMalformedBodiesKeepParseError(t *testing.T) {
	var rawGzip bytes.Buffer
	gz := gzip.NewWriter(&rawGzip)
	_, err := gz.Write([]byte(aetherWrappedCyberPolicyJSON))
	require.NoError(t, err)
	require.NoError(t, gz.Close())

	cases := []struct {
		name string
		body []byte
	}{
		{name: "empty body", body: nil},
		{name: "whitespace only heartbeat", body: []byte("  \n\n\r\n   ")},
		{name: "truncated malformed json", body: []byte(`{"error":{"code":"cyber_policy"`)},
		{name: "missing usage with null error", body: []byte(`{"id":"resp_no_usage","status":"completed","error":null,"output":[]}`)},
		{name: "empty error object", body: []byte(`{"error":{}}`)},
		{name: "raw undecompressed gzip bytes", body: rawGzip.Bytes()},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, rec := newWrappedErrorTestContext(t, "/v1/responses")
			svc := &OpenAIGatewayService{cfg: &config.Config{}}
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewReader(tc.body)),
			}

			result, handleErr := svc.handleNonStreamingResponse(context.Background(), resp, c, newWrappedErrorAPIKeyAccount(), "gpt-5.4", "gpt-5.4")
			require.Nil(t, result)
			require.EqualError(t, handleErr, "parse response: invalid json response")
			require.Equal(t, 0, rec.Body.Len())
			require.Nil(t, GetOpsCyberPolicy(c))
		})
	}
}

func TestHandleNonStreamingResponse_GzippedWrapped200CyberPolicyViaHTTPTransport(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Encoding", "gzip")
		w.WriteHeader(http.StatusOK)
		gz := gzip.NewWriter(w)
		_, _ = gz.Write([]byte("\n\n  " + aetherWrappedCyberPolicyJSON))
		_ = gz.Close()
	}))
	defer server.Close()

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, server.URL, nil)
	require.NoError(t, err)
	// No explicit Accept-Encoding header (matches OpenAI gateway allowlist):
	// net/http.Transport auto-requests and transparently decompresses gzip.
	resp, err := server.Client().Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	c, rec := newWrappedErrorTestContext(t, "/v1/responses")
	svc := &OpenAIGatewayService{cfg: &config.Config{}}

	result, handleErr := svc.handleNonStreamingResponse(context.Background(), resp, c, newWrappedErrorAPIKeyAccount(), "gpt-5.4", "gpt-5.4")
	require.Nil(t, result)
	require.Error(t, handleErr)
	require.Contains(t, handleErr.Error(), "openai cyber_policy")
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Equal(t, "cyber_policy", gjson.Get(rec.Body.String(), "error.code").String())
	require.Empty(t, rec.Header().Get("Content-Encoding"))
	require.NotNil(t, GetOpsCyberPolicy(c))
}

func TestHandleNonStreamingResponse_SSEResponseFailedCyberPolicyMapsTo400(t *testing.T) {
	c, rec := newWrappedErrorTestContext(t, "/v1/responses")
	svc := &OpenAIGatewayService{cfg: &config.Config{}}

	sseBody := strings.Join([]string{
		`event: response.failed`,
		`data: {"type":"response.failed","response":{"id":"resp_sse_cyber","status":"failed","error":{"code":"cyber_policy","type":"invalid_request","message":"Blocked by cyber policy in SSE"}}}`,
		``,
	}, "\n")
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(sseBody)),
	}

	result, err := svc.handleNonStreamingResponse(context.Background(), resp, c, newWrappedErrorAPIKeyAccount(), "gpt-5.4", "gpt-5.4")
	require.Nil(t, result)
	require.Error(t, err)
	require.Contains(t, err.Error(), "openai cyber_policy")
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Header().Get("Content-Type"), "application/json")
	require.Equal(t, "cyber_policy", gjson.Get(rec.Body.String(), "error.code").String())
	require.NotNil(t, GetOpsCyberPolicy(c))
}

func TestHandleNonStreamingResponsePassthrough_Wrapped200CyberPolicyAndSuccess(t *testing.T) {
	t.Run("wrapped 200 cyber_policy maps to 400 and marks cyber policy", func(t *testing.T) {
		c, rec := newWrappedErrorTestContext(t, "/v1/responses")
		svc := &OpenAIGatewayService{cfg: &config.Config{}}
		account := newWrappedErrorAPIKeyAccount()
		account.Extra = map[string]any{"openai_passthrough": true}

		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader("\n " + aetherWrappedCyberPolicyJSON)),
		}

		result, err := svc.handleNonStreamingResponsePassthrough(context.Background(), resp, c, account, "gpt-5.4", "gpt-5.4")
		require.Nil(t, result)
		require.Error(t, err)
		require.Equal(t, http.StatusBadRequest, rec.Code, "passthrough must not emit 200 or 502 for wrapped cyber_policy")
		require.True(t, IsResponseCommitted(c))

		var failoverErr *UpstreamFailoverError
		require.False(t, errors.As(err, &failoverErr))

		mark := GetOpsCyberPolicy(c)
		require.NotNil(t, mark)
		require.Equal(t, "cyber_policy", mark.Code)
		require.Equal(t, http.StatusBadRequest, mark.UpstreamStatus)
	})

	t.Run("genuine success with error null remains 200", func(t *testing.T) {
		c, rec := newWrappedErrorTestContext(t, "/v1/responses")
		svc := &OpenAIGatewayService{cfg: &config.Config{}}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"resp_pt_ok","status":"completed","error":null,"usage":{"input_tokens":5,"output_tokens":3}}`)),
		}

		result, err := svc.handleNonStreamingResponsePassthrough(context.Background(), resp, c, newWrappedErrorAPIKeyAccount(), "gpt-5.4", "gpt-5.4")
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, 5, result.InputTokens)
		require.Equal(t, 3, result.OutputTokens)
		require.Nil(t, GetOpsCyberPolicy(c))
	})
}

func TestBufferRawChatCompletions_Wrapped200CyberPolicy(t *testing.T) {
	c, rec := newWrappedErrorTestContext(t, "/v1/chat/completions")
	svc := &OpenAIGatewayService{cfg: &config.Config{}}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader("\n\n" + aetherWrappedCyberPolicyJSON)),
	}

	result, err := svc.bufferRawChatCompletions(c, resp, newWrappedErrorAPIKeyAccount(), "gpt-5.4", "gpt-5.4", "gpt-5.4", nil, nil, time.Now())
	require.Nil(t, result)
	require.Error(t, err)
	require.Contains(t, err.Error(), "openai cyber_policy")
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Equal(t, "invalid_request_error", gjson.Get(rec.Body.String(), "error.type").String())
	require.Contains(t, gjson.Get(rec.Body.String(), "error.message").String(), "cybersecurity risk")
	require.NotNil(t, GetOpsCyberPolicy(c))
}

func TestForward_NonStreamingWrapped200CyberPolicyEndToEnd(t *testing.T) {
	c, rec := newWrappedErrorTestContext(t, "/v1/responses")
	reqBody := []byte(`{"model":"gpt-5.4","stream":false,"input":"test"}`)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(reqBody))
	c.Request.Header.Set("Content-Type", "application/json")

	upstream := &httpUpstreamRecorder{
		resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type":      []string{"application/json"},
				"Cache-Control":     []string{"no-cache, no-transform"},
				"X-Accel-Buffering": []string{"no"},
			},
			Body: io.NopCloser(strings.NewReader("\n\n\n" + aetherWrappedCyberPolicyJSON)),
		},
	}
	svc := &OpenAIGatewayService{
		cfg:          &config.Config{},
		httpUpstream: upstream,
	}

	result, err := svc.Forward(context.Background(), c, newWrappedErrorAPIKeyAccount(), reqBody)
	require.Nil(t, result)
	require.Error(t, err)
	require.Contains(t, err.Error(), "openai cyber_policy")

	var failoverErr *UpstreamFailoverError
	require.False(t, errors.As(err, &failoverErr))

	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.True(t, IsResponseCommitted(c))
	require.Equal(t, "cyber_policy", gjson.Get(rec.Body.String(), "error.code").String())
	require.NotContains(t, rec.Body.String(), "Upstream request failed")
	require.NotNil(t, GetOpsCyberPolicy(c))
}

func TestExtractOpenAIWrappedHTTPError_SuccessChoicesWithoutUsageNotMisclassified(t *testing.T) {
	body := []byte(`{"id":"chatcmpl-1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"}}],"error":null}`)
	status, normalized, ok := extractOpenAIWrappedHTTPError(body)
	require.False(t, ok)
	require.Zero(t, status)
	require.Nil(t, normalized)
}

func TestHandleNonStreamingResponse_Wrapped200RespectsAdminErrorPassthroughRule(t *testing.T) {
	c, rec := newWrappedErrorTestContext(t, "/v1/responses")
	ruleSvc := &ErrorPassthroughService{}
	ruleSvc.setLocalCache([]*model.ErrorPassthroughRule{
		{
			ID:              1,
			Name:            "passthrough-422",
			Enabled:         true,
			ErrorCodes:      []int{http.StatusUnprocessableEntity},
			MatchMode:       model.MatchModeAny,
			Platforms:       []string{PlatformOpenAI},
			PassthroughCode: true,
			PassthroughBody: true,
		},
	})
	BindErrorPassthroughService(c, ruleSvc)

	svc := &OpenAIGatewayService{cfg: &config.Config{}}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader("\n" + `{"error":{"type":"invalid_request_error","message":"Unprocessable tool schema","upstream_status":422}}`)),
	}

	result, err := svc.handleNonStreamingResponse(context.Background(), resp, c, newWrappedErrorAPIKeyAccount(), "gpt-5.4", "gpt-5.4")
	require.Nil(t, result)
	require.Error(t, err)
	require.Contains(t, err.Error(), "passthrough rule matched")
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	require.Contains(t, rec.Body.String(), "Unprocessable tool schema")
}

func TestHandleNonStreamingResponse_Wrapped200StringErrorDoesNotHitParseError(t *testing.T) {
	c, rec := newWrappedErrorTestContext(t, "/v1/responses")
	svc := &OpenAIGatewayService{cfg: &config.Config{}}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"error":"upstream gateway rejected request","upstream_status":400}`)),
	}

	result, err := svc.handleNonStreamingResponse(context.Background(), resp, c, newWrappedErrorAPIKeyAccount(), "gpt-5.4", "gpt-5.4")
	require.Nil(t, result)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "parse response: invalid json response")
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Equal(t, "upstream gateway rejected request", gjson.Get(rec.Body.String(), "error.message").String())
}
