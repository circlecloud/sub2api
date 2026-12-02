//go:build unit

package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/proberequest"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/stretchr/testify/require"
)

// This adapter sends real HTTP through the same bounded transport as production.
// URL rewriting only directs provider URLs to the local test upstream.
type accountProbeBudgetUpstream struct {
	client *http.Client
	local  *url.URL
}

func (u *accountProbeBudgetUpstream) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	wire := req.Clone(req.Context())
	wire.URL.Scheme, wire.URL.Host = u.local.Scheme, u.local.Host
	return proberequest.Client(u.client, req.Context()).Do(wire)
}
func (u *accountProbeBudgetUpstream) DoWithTLS(req *http.Request, proxy string, id int64, n int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxy, id, n)
}
func newAccountProbeBudgetUpstream(t *testing.T, handler http.HandlerFunc) *accountProbeBudgetUpstream {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	local, err := url.Parse(server.URL)
	require.NoError(t, err)
	return &accountProbeBudgetUpstream{client: server.Client(), local: local}
}

func TestAntigravityProbeBudgetNoNestedRetries(t *testing.T) {
	for _, mode := range []string{"gateway", "ide"} {
		for _, status := range []int{429, 529} {
			t.Run(fmt.Sprintf("%s/%d", mode, status), func(t *testing.T) {
				var sends atomic.Int32
				upstream := newAccountProbeBudgetUpstream(t, func(w http.ResponseWriter, r *http.Request) {
					sends.Add(1)
					w.Header().Set("Retry-After", "4")
					w.WriteHeader(status)
					_, _ = fmt.Fprintf(w, `{"error":{"code":%d}}`, status)
				})
				gateway := &AntigravityGatewayService{tokenProvider: &AntigravityTokenProvider{}, httpUpstream: upstream}
				ide := NewAntigravityIDEGatewayService(&ideGatewayTokens{}, upstream, nil)
				ide.sleep = func(context.Context, time.Duration) error {
					t.Error("detection must return status retries to the sampler")
					return nil
				}
				probe := gateway.TestConnectionWithPrompt
				if mode == "ide" {
					probe = ide.TestConnectionWithPrompt
				}
				account := ideGatewayAccount(9)
				account.Credentials["model_mapping"] = map[string]any{"probe": "gemini-4-hydrogen-low"}
				ctx, budget := proberequest.WithBudget(t.Context(), 2)
				for call := 0; call < 2; call++ {
					_, err := probe(ctx, account, "probe", "numbers")
					require.Error(t, err)
					require.EqualValues(t, call+1, sends.Load())
					actual, headers := budget.LastResponse()
					require.Equal(t, status, actual)
					require.Equal(t, "4", headers.Get("Retry-After"))
				}
				_, err := probe(ctx, account, "probe", "numbers")
				require.Error(t, err)
				require.EqualValues(t, 2, sends.Load())
				require.Equal(t, 2, budget.Used())
			})
		}
	}
}

func TestAntigravityIDEOrdinaryGatewayRetainsTransientRetries(t *testing.T) {
	var sends atomic.Int32
	upstream := newAccountProbeBudgetUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		sends.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = fmt.Fprint(w, `{"error":{"code":429}}`)
	})
	ide := NewAntigravityIDEGatewayService(&ideGatewayTokens{}, upstream, nil)
	ide.sleep = func(context.Context, time.Duration) error { return nil }
	c, _ := newTestContext()
	_, err := ide.Forward(t.Context(), c, ideGatewayAccount(9), []byte(`{"model":"gemini-4-hydrogen-low","max_tokens":256,"messages":[{"role":"user","content":"hi"}]}`), false)
	require.Error(t, err)
	require.EqualValues(t, 6, sends.Load())
}

func TestCNAdaptiveProbeBudgetEndpointSelection(t *testing.T) {
	for _, tc := range []struct {
		name            string
		protocol        string
		chatStatus      int
		responsesStatus int
		limit           int
		wantSends       int
		wantError       bool
	}{
		{name: "chat completion", protocol: APIProtocolAdaptive, chatStatus: 200, limit: 2, wantSends: 1},
		{name: "responses compatibility fallback", protocol: APIProtocolAdaptive, chatStatus: 404, limit: 2, wantSends: 2},
		{name: "anthropic compatibility fallback", protocol: APIProtocolAdaptive, chatStatus: 404, responsesStatus: 404, limit: 3, wantSends: 3},
		{name: "fallback bounded", protocol: APIProtocolAdaptive, chatStatus: 404, limit: 1, wantSends: 1, wantError: true},
		{name: "rate limit stops fallback", protocol: APIProtocolAdaptive, chatStatus: 429, limit: 2, wantSends: 1, wantError: true},
		{name: "responses only", protocol: APIProtocolResponses, chatStatus: 404, limit: 2, wantSends: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sends atomic.Int32
			upstream := newAccountProbeBudgetUpstream(t, func(w http.ResponseWriter, r *http.Request) {
				sends.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				if strings.HasSuffix(r.URL.Path, "/chat/completions") {
					w.WriteHeader(tc.chatStatus)
					if tc.chatStatus == 200 {
						_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"1, 2, 3\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
					}
					return
				}
				if strings.HasSuffix(r.URL.Path, "/messages") {
					_, _ = fmt.Fprint(w, "data: {\"type\":\"content_block_delta\",\"delta\":{\"text\":\"1, 2, 3\"}}\n\ndata: {\"type\":\"message_stop\"}\n\n")
					return
				}
				if tc.responsesStatus != 0 {
					w.WriteHeader(tc.responsesStatus)
					return
				}
				_, _ = fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"1, 2, 3\"}\n\ndata: {\"type\":\"response.completed\"}\n\n")
			})
			account := adaptiveCNAccountTestAccount(19, PlatformDeepseek)
			account.Credentials["api_protocol"] = tc.protocol
			service := &AccountTestService{httpUpstream: upstream, cfg: rawChatCompletionsTestConfig()}
			ctx, budget := proberequest.WithBudget(t.Context(), tc.limit)
			var terminalErrors, completions int
			ctx = context.WithValue(ctx, intelligenceTextEventKey{}, func(event TestEvent) {
				if event.Type == "error" {
					terminalErrors++
				}
				if event.Type == "test_complete" && event.Success {
					completions++
				}
			})
			c, _ := newTestContext()
			c.Request = c.Request.WithContext(ctx)
			err := service.TestAccountConnection(c, account.ID, "deepseek-chat", "numbers", AccountTestModeDefault, AccountTestOptions{accountSnapshot: account})
			if tc.wantError {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				require.Zero(t, terminalErrors, "a rejected compatibility endpoint must not mark the final sample as failed")
				require.Equal(t, 1, completions, "a successful endpoint must complete exactly one sample")
			}
			require.EqualValues(t, tc.wantSends, sends.Load())
			require.Equal(t, tc.wantSends, budget.Used())
		})
	}
}

func TestCNAdaptiveProbeBudgetAnthropicCompletesTextSample(t *testing.T) {
	upstream := newAccountProbeBudgetUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/messages") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"content_block_delta\",\"delta\":{\"text\":\"1, 2, 3\"}}\n\ndata: {\"type\":\"message_stop\"}\n\n")
	})
	service := &AccountTestService{httpUpstream: upstream, cfg: rawChatCompletionsTestConfig()}
	account := adaptiveCNAccountTestAccount(19, PlatformDeepseek)
	ctx, budget := proberequest.WithBudget(t.Context(), 3)
	observed := &intelligenceResponse{}
	service.sampleIntelligenceAccountText(ctx, account, "deepseek-chat", "numbers", observed)
	require.True(t, observed.complete)
	require.Empty(t, observed.failure)
	require.Equal(t, "1, 2, 3", observed.text.String())
	require.Equal(t, http.StatusOK, observed.httpStatus)
	require.Equal(t, 3, budget.Used())
}

func TestOpenAIPluginProbeBudgetGuard(t *testing.T) {
	manager := &PluginManager{}
	manager.route.Store(&pluginRoute{pluginID: 1, rolloutPercent: 100, unavailable: "fixture plugin unavailable"})
	upstream := &pluginRoutingHTTPUpstream{}
	service := &AccountTestService{pluginManager: manager, httpUpstream: upstream}
	account := &Account{ID: 29, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Concurrency: 1}
	ctx, budget := proberequest.WithBudget(t.Context(), 2)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://upstream.invalid/responses", nil)
	require.NoError(t, err)
	_, err = service.doOpenAIAccountTestUpstream(req, "", account, false)
	require.ErrorIs(t, err, proberequest.ErrUnsupportedTransport)
	require.Zero(t, budget.Used())
	require.Zero(t, upstream.doCalls)
	ordinary := req.Clone(t.Context())
	_, err = service.doOpenAIAccountTestUpstream(ordinary, "", account, false)
	require.ErrorContains(t, err, "fixture plugin unavailable")
	require.NotErrorIs(t, err, proberequest.ErrUnsupportedTransport)
	account.Type = AccountTypeAPIKey
	resp, err := service.doOpenAIAccountTestUpstream(ordinary, "", account, false)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, 1, upstream.doCalls)
}
