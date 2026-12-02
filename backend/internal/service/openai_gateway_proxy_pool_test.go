package service

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestOpenAIChatCompletionsProxyPoolResolvesMemberURL(t *testing.T) {
	gin.SetMode(gin.TestMode)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	body := []byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":"hello"}],"stream":false}`)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_proxy_pool_chat"}},
		Body:       io.NopCloser(strings.NewReader(openAIProxyPoolResponsesSSE("resp_proxy_pool_chat", "gpt-5.4"))),
	}}
	resolver := NewProxyResolver(&proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 11, ProxyID: 7, NormalizedURL: "socks5://pool-a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}})
	account := openAIProxyPoolTestAccount()
	svc := &OpenAIGatewayService{httpUpstream: upstream, proxyResolver: resolver}

	result, err := svc.ForwardAsChatCompletions(context.Background(), c, account, body, "", "gpt-5.1")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, "socks5://pool-a.example:1080", upstream.lastProxyURL)
	require.NotEmpty(t, upstream.lastProxyURL)
}

func TestOpenAIMessagesProxyPoolResolvesMemberURL(t *testing.T) {
	gin.SetMode(gin.TestMode)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	body := []byte(`{"model":"gpt-5.4","max_tokens":16,"messages":[{"role":"user","content":"hello"}],"stream":false}`)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_proxy_pool_messages"}},
		Body:       io.NopCloser(strings.NewReader(openAIProxyPoolResponsesSSE("resp_proxy_pool_messages", "gpt-5.4"))),
	}}
	resolver := NewProxyResolver(&proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 11, ProxyID: 7, NormalizedURL: "socks5://pool-a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}})
	account := openAIProxyPoolTestAccount()
	svc := &OpenAIGatewayService{httpUpstream: upstream, proxyResolver: resolver}

	result, err := svc.ForwardAsAnthropic(context.Background(), c, account, body, "", "gpt-5.1")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, "socks5://pool-a.example:1080", upstream.lastProxyURL)
	require.NotEmpty(t, upstream.lastProxyURL)
}

func TestOpenAIPassthroughFailoverErrorAllowsProxyPoolSameAccountRetry(t *testing.T) {
	gin.SetMode(gin.TestMode)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader([]byte(`{"model":"gpt-5.4","input":"hello"}`)))
	account := &Account{
		ID:       43,
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Proxy: &Proxy{
			ID:                    8,
			Protocol:              ProxyProtocolPool,
			PoolSwitchOnStatus:    true,
			PoolSwitchStatusCodes: []int{http.StatusServiceUnavailable},
		},
		Credentials: map[string]any{"api_key": "sk-test"},
	}
	require.False(t, account.IsPoolMode(), "代理池 API key 不应依赖账号 pool_mode")

	responseBody := []byte(`{"error":{"message":"temporarily unavailable"}}`)
	resp := &http.Response{
		StatusCode: http.StatusServiceUnavailable,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
	}
	svc := &OpenAIGatewayService{cfg: &config.Config{}}

	err := svc.handleFailoverErrorResponsePassthrough(context.Background(), resp, c, account, []byte(`{"model":"gpt-5.4"}`), responseBody, false)

	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusServiceUnavailable, failoverErr.StatusCode)
	require.True(t, failoverErr.RetryableOnSameAccount)
	require.JSONEq(t, string(responseBody), string(failoverErr.ResponseBody))
}

func TestPrepareAccountSelectionProxyPoolNoWaitReleasesAccountSlotWhenProxyUnavailable(t *testing.T) {
	resolver := NewProxyResolverWithAssignmentCache(
		&proxyResolverMemberRepoStub{},
		nil,
		newAdminAccountProxyPoolCache(),
	)
	defer resolver.Stop()
	account := openAIProxyPoolTestAccount()
	releaseCalls := 0

	acquired, release, waitPlan, err := prepareAccountSelectionProxyPool(
		context.Background(),
		resolver,
		account,
		true,
		func() { releaseCalls++ },
		nil,
		5*time.Second,
		10,
		false,
	)

	require.ErrorIs(t, err, ErrProxyPoolAssignedMembersExhausted)
	require.False(t, acquired)
	require.Nil(t, release)
	require.Nil(t, waitPlan)
	require.Equal(t, 1, releaseCalls)
}

func TestPrepareAccountSelectionProxyPoolWaitPathKeepsProxyWaitPlan(t *testing.T) {
	resolver := NewProxyResolverWithAssignmentCache(
		&proxyResolverMemberRepoStub{},
		nil,
		newAdminAccountProxyPoolCache(),
	)
	defer resolver.Stop()
	account := openAIProxyPoolTestAccount()
	releaseCalls := 0

	acquired, release, waitPlan, err := prepareAccountSelectionProxyPool(
		context.Background(),
		resolver,
		account,
		true,
		func() { releaseCalls++ },
		nil,
		5*time.Second,
		10,
		true,
	)

	require.NoError(t, err)
	require.False(t, acquired)
	require.Nil(t, release)
	require.NotNil(t, waitPlan)
	require.Equal(t, "proxy_ip", waitPlan.Scope)
	require.Equal(t, account.ID, waitPlan.AccountID)
	require.NotNil(t, waitPlan.AcquireProxySlot)
	require.Equal(t, 1, releaseCalls)
}

func openAIProxyPoolTestAccount() *Account {
	return &Account{
		ID:          42,
		Name:        "openai-oauth-pool",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Concurrency: 1,
		Proxy: &Proxy{
			ID:                      7,
			Protocol:                ProxyProtocolPool,
			PoolStrategy:            PoolStrategyStickyAccount,
			PoolCandidateEnabled:    false,
			PoolCandidateEnabledSet: true,
		},
		Credentials: map[string]any{
			"access_token":       "oauth-token",
			"chatgpt_account_id": "chatgpt-acc",
		},
	}
}

func openAIProxyPoolResponsesSSE(id, model string) string {
	return strings.Join([]string{
		`data: {"type":"response.completed","response":{"id":"` + id + `","object":"response","model":"` + model + `","status":"completed","output":[{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":5,"output_tokens":2,"total_tokens":7}}}`,
		"",
		"data: [DONE]",
		"",
	}, "\n")
}
