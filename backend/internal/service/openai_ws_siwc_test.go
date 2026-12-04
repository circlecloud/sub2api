package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type siwcWSAccountRepo struct {
	*siwcModelRepo
	pauses atomic.Int32
}

func (r *siwcWSAccountRepo) SetTempUnschedulable(_ context.Context, id int64, until time.Time, reason string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pauses.Add(1)
	r.accounts[id].TempUnschedulableUntil = &until
	r.accounts[id].TempUnschedulableReason = reason
	return nil
}

type siwcWSTestDialer struct {
	localURL string
	calls    atomic.Int32
	mu       sync.Mutex
	urls     []string
	headers  []http.Header
}

func (d *siwcWSTestDialer) Dial(ctx context.Context, target string, headers http.Header, proxy string) (openAIWSClientConn, int, http.Header, error) {
	d.calls.Add(1)
	d.mu.Lock()
	d.urls = append(d.urls, target)
	d.headers = append(d.headers, headers.Clone())
	d.mu.Unlock()
	return newDefaultOpenAIWSClientDialer().Dial(ctx, d.localURL, headers, proxy)
}

func siwcWSAccount(id int64) *Account {
	account := siwcInferenceAccount(id)
	account.Concurrency = 2
	account.Credentials["client_id"] = fmt.Sprintf("siwc_offline_%d", id)
	account.Credentials["ext_agent_host_id"] = "urn:uuid:offline-host"
	account.Credentials["verified_subject"] = fmt.Sprintf("offline-subject-%d", id)
	account.Credentials["access_token"] = "synthetic-siwc-access"
	account.Credentials["refresh_token"] = "synthetic-siwc-refresh"
	account.Extra = map[string]any{"openai_oauth_responses_websockets_v2_mode": OpenAIWSIngressModeOff}
	return account
}

func newSIWCWSService(t *testing.T, upstream http.HandlerFunc, accounts ...*Account) (*OpenAIGatewayService, *siwcWSAccountRepo, *siwcWSTestDialer, *atomic.Int32) {
	t.Helper()
	server := httptest.NewServer(upstream)
	t.Cleanup(server.Close)
	dialer := &siwcWSTestDialer{localURL: "ws" + strings.TrimPrefix(server.URL, "http") + "/v1/responses"}
	repo := &siwcWSAccountRepo{siwcModelRepo: &siwcModelRepo{siwcTestAccountRepo: &siwcTestAccountRepo{accounts: siwcRuntimeTestAccounts(accounts...)}}}
	models := &atomic.Int32{}
	cfg := passthroughLifecycleConfig()
	cfg.Gateway.OpenAIWS.OAuthEnabled = true
	cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.IngressInterTurnIdleTimeoutSeconds = 3
	svc := &OpenAIGatewayService{cfg: cfg, accountRepo: repo, openAITokenProvider: NewOpenAITokenProvider(repo, nil, nil), openaiWSPassthroughDialer: dialer,
		httpUpstream: &codexModelsHTTPUpstreamStub{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
			models.Add(1)
			if req.URL.String() != OpenAISiwcModelsURL {
				return nil, fmt.Errorf("unexpected HTTP request: %s", req.URL)
			}
			return ordinaryModelsUpstreamResponse(`{"models":[{"id":"not-the-slug","slug":"siwc-model","display_name":"SIWC model","visibility":"list"}]}`), nil
		}}}
	return svc, repo, dialer, models
}

func siwcWSClient(t *testing.T, ctx context.Context, svc *OpenAIGatewayService, account *Account, hooks *OpenAIWSIngressHooks) (*coderws.Conn, <-chan error) {
	t.Helper()
	server, done := startPassthroughLifecycleServerWithHooks(t, ctx, svc, account, func(*gin.Context) *OpenAIWSIngressHooks { return hooks })
	t.Cleanup(server.Close)
	conn, _, err := coderws.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), &coderws.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer client-key"}, "Cookie": {"client-cookie"}, "ChatGPT-Account-Id": {"private-account"}, "Originator": {"codex_cli_rs"}, "X-Codex-Turn-State": {"private-turn"}, "X-Client-Request-Id": {"trace-123"}}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.CloseNow() })
	return conn, done
}

func readSIWCWSEvent(t *testing.T, ctx context.Context, conn *coderws.Conn) []byte {
	t.Helper()
	_, payload, err := conn.Read(ctx)
	require.NoError(t, err)
	return payload
}

func TestOpenAISiwcEligibilityWebSocketHandshakeUsesBoundedErrorBody(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		body   string
	}{
		{"code", 403, `{"error":{"code":"subscription_sharing_user_not_eligible","message":"private upstream diagnostic"}}`},
		{"type", 403, `{"error":{"type":"subscription_sharing_user_not_eligible","message":"private upstream diagnostic"}}`},
		{"wrapped", 502, `{"error":{"upstream_error":{"code":"subscription_sharing_user_not_eligible","message":"private upstream diagnostic"}}}`},
		{"legacy", 403, `{"error":{"message":"User is not eligible for subscription sharing."}}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			account := siwcWSAccount(73)
			svc, repo, dialer, _ := newSIWCWSService(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("X-Request-Id", "req_handshake")
				w.WriteHeader(test.status)
				_, _ = io.WriteString(w, test.body)
			}, account)
			var turns atomic.Int32
			hooks := &OpenAIWSIngressHooks{AfterTurn: func(_ int, result *OpenAIForwardResult, err error) {
				turns.Add(1)
				if result != nil || !IsOpenAISiwcEligibilityError(err) {
					t.Error("handshake must retain its typed rejection without an inference result")
				}
			}}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			client, done := siwcWSClient(t, ctx, svc, account, hooks)
			require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"type":"response.create","model":"siwc-model","input":[]}`)))
			event := readSIWCWSEvent(t, ctx, client)
			require.Equal(t, "subscription_sharing_user_not_eligible", gjson.GetBytes(event, "response.error.code").String())
			require.Equal(t, "req_handshake", gjson.GetBytes(event, "response.error.request_id").String())
			require.NotContains(t, string(event), "private")
			_, _, _ = client.Read(ctx)
			select {
			case err := <-done:
				require.True(t, IsOpenAISiwcEligibilityError(err))
			case <-ctx.Done():
				t.Fatal("handshake rejection did not finish")
			}
			require.EqualValues(t, 1, turns.Load())
			require.EqualValues(t, 1, dialer.calls.Load())
			require.Zero(t, repo.pauses.Load())
			require.Equal(t, StatusActive, account.Status)
			require.True(t, account.Schedulable)
		})
	}
}

func TestOpenAISiwcWebSocketDedicatedRoundTrip(t *testing.T) {
	account := siwcWSAccount(71)
	account.Credentials["model_mapping"] = map[string]any{"public-model": "siwc-model"}
	wire := make(chan []byte, 2)
	var requests atomic.Int32
	svc, repo, dialer, models := newSIWCWSService(t, func(w http.ResponseWriter, r *http.Request) {
		conn, err := coderws.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		for {
			_, payload, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			wire <- payload
			turn := requests.Add(1)
			output := `[{"type":"function_call","call_id":"call_original","name":"weather","namespace":"tools","arguments":"{}"}]`
			if turn > 1 {
				output = `[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"done"}]}]`
			}
			terminal := fmt.Sprintf(`{"type":"response.completed","response":{"id":"resp_siwc_%d","status":"completed","model":"siwc-model","output":%s,"usage":{"input_tokens":3,"output_tokens":2}}}`, turn, output)
			if conn.Write(r.Context(), coderws.MessageText, []byte(terminal)) != nil {
				return
			}
		}
	}, account)
	initialRate, nextRate := 1.25, 2.5
	repo.accounts[*account.ParentAccountID].RateMultiplier = &initialRate
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	results := make(chan *OpenAIForwardResult, 2)
	var generations, before, after atomic.Int32
	client, done := siwcWSClient(t, ctx, svc, account, &OpenAIWSIngressHooks{ClientGenerationReceived: func() error { generations.Add(1); return nil }, BeforeTurn: func(int) error { before.Add(1); return nil }, AfterTurn: func(_ int, result *OpenAIForwardResult, err error) {
		after.Add(1)
		if err == nil {
			results <- result
		}
	}})
	first := []byte(`{"type":"response.create","model":"public-model","input":[{"role":"system","content":"be helpful"},{"role":"user","content":"weather"}],"tools":[{"type":"namespace","name":"tools","tools":[{"type":"function","name":"weather","parameters":{"type":"object"}}]}]}`)
	require.NoError(t, client.Write(ctx, coderws.MessageText, first))
	completed := readSIWCWSEvent(t, ctx, client)
	require.Equal(t, "response.completed", gjson.GetBytes(completed, "type").String())
	require.Equal(t, "completed", gjson.GetBytes(completed, "response.status").String())
	require.Equal(t, "public-model", gjson.GetBytes(completed, "response.model").String())
	firstWire := <-wire
	require.Equal(t, "siwc-model", gjson.GetBytes(firstWire, "model").String())
	require.False(t, gjson.GetBytes(firstWire, "store").Bool())
	require.True(t, gjson.GetBytes(firstWire, "stream").Bool())
	require.Equal(t, "developer", gjson.GetBytes(firstWire, "input.0.role").String())
	require.Equal(t, "tools", gjson.GetBytes(firstWire, "tools.0.name").String())
	repo.mu.Lock()
	repo.accounts[*account.ParentAccountID].RateMultiplier = &nextRate
	repo.mu.Unlock()
	second := []byte(`{"type":"response.create","previous_response_id":"resp_siwc_1","input":[{"type":"function_call","call_id":"call_original","name":"weather","namespace":"tools","arguments":"{}"},{"type":"function_call_output","call_id":"call_original","output":"sunny"}]}`)
	require.NoError(t, client.Write(ctx, coderws.MessageText, second))
	completed = readSIWCWSEvent(t, ctx, client)
	require.Equal(t, "resp_siwc_2", gjson.GetBytes(completed, "response.id").String())
	secondWire := <-wire
	require.Equal(t, "resp_siwc_1", gjson.GetBytes(secondWire, "previous_response_id").String())
	require.Equal(t, "function_call", gjson.GetBytes(secondWire, "input.0.type").String())
	require.Equal(t, "tools", gjson.GetBytes(secondWire, "input.0.namespace").String())
	require.Equal(t, "call_original", gjson.GetBytes(secondWire, "input.1.call_id").String())
	require.Equal(t, "sunny", gjson.GetBytes(secondWire, "input.1.output").String())
	for _, rate := range []float64{initialRate, nextRate} {
		result := <-results
		require.NotNil(t, result.siwcUsageLedger)
		require.Equal(t, *account.ParentAccountID, result.siwcUsageLedger.owner.ID)
		require.Equal(t, rate, result.siwcUsageLedger.owner.BillingRateMultiplier())
		require.Equal(t, 3, result.Usage.InputTokens)
		require.Equal(t, 2, result.Usage.OutputTokens)
		require.True(t, result.StreamCompleted)
		require.Equal(t, "siwc-model", result.UpstreamModel)
	}
	require.EqualValues(t, 2, before.Load())
	require.EqualValues(t, 2, after.Load())
	require.EqualValues(t, 1, generations.Load())
	require.EqualValues(t, 1, dialer.calls.Load())
	require.EqualValues(t, 1, models.Load())
	require.Nil(t, svc.openaiWSPool)
	dialer.mu.Lock()
	require.Equal(t, []string{"wss://api.openai.com/v1/responses"}, dialer.urls)
	h := dialer.headers[0]
	dialer.mu.Unlock()
	require.Equal(t, "Bearer synthetic-siwc-access", h.Get("Authorization"))
	require.Equal(t, "trace-123", h.Get("X-Client-Request-Id"))
	for _, name := range []string{"Cookie", "ChatGPT-Account-Id", "Originator", "X-Codex-Turn-State", "Session-Id", "Openai-Beta"} {
		require.Empty(t, h.Get(name))
	}
	_ = client.CloseNow()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("relay did not release its connection")
	}
}

func TestOpenAISiwcWebSocketRejectsForeignContinuation(t *testing.T) {
	for _, differentAccount := range []bool{false, true} {
		t.Run(fmt.Sprint(differentAccount), func(t *testing.T) {
			firstAccount, secondAccount := siwcWSAccount(72), siwcWSAccount(73)
			var requests atomic.Int32
			svc, _, dialer, _ := newSIWCWSService(t, func(w http.ResponseWriter, r *http.Request) {
				conn, err := coderws.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer conn.CloseNow()
				for {
					_, _, err := conn.Read(r.Context())
					if err != nil {
						return
					}
					requests.Add(1)
					if conn.Write(r.Context(), coderws.MessageText, []byte(`{"type":"response.completed","response":{"id":"resp_other_client","status":"completed","output":[]}}`)) != nil {
						return
					}
				}
			}, firstAccount, secondAccount)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			first, firstDone := siwcWSClient(t, ctx, svc, firstAccount, nil)
			require.NoError(t, first.Write(ctx, coderws.MessageText, []byte(`{"model":"siwc-model","input":[]}`)))
			require.Equal(t, "response.completed", gjson.GetBytes(readSIWCWSEvent(t, ctx, first), "type").String())
			_ = first.CloseNow()
			select {
			case <-firstDone:
			case <-ctx.Done():
				t.Fatal("first relay did not end")
			}
			account := firstAccount
			if differentAccount {
				account = secondAccount
			}
			second, done := siwcWSClient(t, ctx, svc, account, nil)
			require.NoError(t, second.Write(ctx, coderws.MessageText, []byte(`{"model":"siwc-model","previous_response_id":"resp_other_client","input":[]}`)))
			terminal := readSIWCWSEvent(t, ctx, second)
			require.Equal(t, "response.failed", gjson.GetBytes(terminal, "type").String())
			require.Equal(t, "previous_response_id", gjson.GetBytes(terminal, "response.error.param").String())
			_, _, _ = second.Read(ctx)
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal("second relay did not end")
			}
			require.EqualValues(t, 1, dialer.calls.Load())
			require.EqualValues(t, 1, requests.Load())
		})
	}
}

func TestOpenAISiwcWebSocketCredentialChangesTerminate(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		mutate     func(*Account)
	}{
		{"rotation", "OPENAI_SIWC_CREDENTIAL_CHANGED", func(a *Account) { a.Credentials["access_token"] = "synthetic-rotated-access" }},
		{"revocation", "OPENAI_SIWC_REVOKED", func(a *Account) { a.Credentials["siwc_authorization_status"] = "revoked" }},
		{"disabled", "OPENAI_SIWC_SCHEDULING_DISABLED", func(a *Account) { a.Schedulable = false }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := siwcWSAccount(74)
			var requests atomic.Int32
			svc, repo, dialer, _ := newSIWCWSService(t, func(w http.ResponseWriter, r *http.Request) {
				conn, err := coderws.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer conn.CloseNow()
				for {
					_, _, err := conn.Read(r.Context())
					if err != nil {
						return
					}
					requests.Add(1)
					if conn.Write(r.Context(), coderws.MessageText, []byte(`{"type":"response.completed","response":{"id":"resp_before_change","status":"completed","output":[]}}`)) != nil {
						return
					}
				}
			}, account)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var after atomic.Int32
			client, done := siwcWSClient(t, ctx, svc, account, &OpenAIWSIngressHooks{AfterTurn: func(int, *OpenAIForwardResult, error) { after.Add(1) }})
			require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"model":"siwc-model","input":[]}`)))
			_ = readSIWCWSEvent(t, ctx, client)
			repo.mu.Lock()
			tc.mutate(repo.accounts[account.ID])
			repo.mu.Unlock()
			require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"previous_response_id":"resp_before_change","input":[]}`)))
			terminal := readSIWCWSEvent(t, ctx, client)
			require.Equal(t, "response.failed", gjson.GetBytes(terminal, "type").String())
			require.Equal(t, tc.code, gjson.GetBytes(terminal, "response.error.code").String())
			_, _, _ = client.Read(ctx)
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal("relay did not terminate")
			}
			require.EqualValues(t, 1, dialer.calls.Load())
			require.EqualValues(t, 1, requests.Load())
			require.EqualValues(t, 2, after.Load())
		})
	}
}

func TestOpenAISiwcWebSocketStrictTerminalAndNoReplay(t *testing.T) {
	for _, tc := range []struct {
		name, payload string
		pause         int32
	}{
		{"failed", `{"type":"response.failed","response":{"status":"failed","error":{"code":"denied","message":"denied"}}}`, 0},
		{"incomplete", `{"type":"response.incomplete","response":{"status":"incomplete"}}`, 0},
		{"cancelled", `{"type":"response.cancelled","response":{"status":"cancelled","usage":{"input_tokens":3,"output_tokens":1}}}`, 0},
		{"response_error", `{"type":"response.error","error":{"code":"denied","message":"denied"}}`, 0},
		{"wrong_completed", `{"type":"response.completed","response":{"status":"incomplete","id":"resp_bad"}}`, 0},
		{"legacy_done", `{"type":"response.done","response":{"status":"completed"}}`, 0},
		{"eof", "", 0},
		{"transient", `{"type":"error","error":{"status_code":503,"code":"subscription_sharing_usage_unavailable","message":"try later"}}`, 0},
		{"quota", `{"type":"error","error":{"code":"subscription_sharing_usage_limit_exceeded","message":"limit"}}`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := siwcWSAccount(75)
			var requests, successes, afters atomic.Int32
			svc, repo, dialer, models := newSIWCWSService(t, func(w http.ResponseWriter, r *http.Request) {
				conn, err := coderws.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer conn.CloseNow()
				_, _, err = conn.Read(r.Context())
				if err != nil {
					return
				}
				requests.Add(1)
				if tc.payload != "" {
					_ = conn.Write(r.Context(), coderws.MessageText, []byte(tc.payload))
					_, _, _ = conn.Read(r.Context())
				}
			}, account)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			client, done := siwcWSClient(t, ctx, svc, account, &OpenAIWSIngressHooks{AfterTurn: func(_ int, result *OpenAIForwardResult, err error) {
				afters.Add(1)
				if result != nil && err == nil {
					successes.Add(1)
				}
			}})
			require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"model":"siwc-model","input":[]}`)))
			require.Equal(t, "response.failed", gjson.GetBytes(readSIWCWSEvent(t, ctx, client), "type").String())
			_, _, _ = client.Read(ctx)
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal("relay did not terminate")
			}
			require.EqualValues(t, 1, dialer.calls.Load())
			require.EqualValues(t, 1, requests.Load())
			require.EqualValues(t, 1, models.Load())
			require.Zero(t, successes.Load())
			require.EqualValues(t, 1, afters.Load())
			require.Equal(t, tc.pause, repo.pauses.Load())
		})
	}
}

func TestOpenAISiwcWebSocketKeyRejectionBeforeSecondSend(t *testing.T) {
	account := siwcWSAccount(76)
	var requests atomic.Int32
	svc, _, dialer, _ := newSIWCWSService(t, func(w http.ResponseWriter, r *http.Request) {
		conn, err := coderws.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		for {
			_, _, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			requests.Add(1)
			if conn.Write(r.Context(), coderws.MessageText, []byte(`{"type":"response.completed","response":{"id":"resp_key_turn","status":"completed","output":[]}}`)) != nil {
				return
			}
		}
	}, account)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var releases atomic.Int32
	client, done := siwcWSClient(t, ctx, svc, account, &OpenAIWSIngressHooks{ClientGenerationReceived: func() error {
		return NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, "API key is disabled", errors.New("key disabled"))
	}, AfterTurn: func(int, *OpenAIForwardResult, error) { releases.Add(1) }})
	require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"model":"siwc-model","input":[]}`)))
	_ = readSIWCWSEvent(t, ctx, client)
	require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"input":[]}`)))
	require.Equal(t, "response.failed", gjson.GetBytes(readSIWCWSEvent(t, ctx, client), "type").String())
	_, _, _ = client.Read(ctx)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("relay did not terminate")
	}
	require.EqualValues(t, 1, requests.Load())
	require.EqualValues(t, 1, dialer.calls.Load())
	require.EqualValues(t, 2, releases.Load())
}

func TestOpenAISiwcWebSocketRevalidatesAfterModelLookup(t *testing.T) {
	account := siwcWSAccount(77)
	svc, repo, dialer, _ := newSIWCWSService(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected websocket dial") }, account)
	svc.httpUpstream = &codexModelsHTTPUpstreamStub{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
		repo.mu.Lock()
		repo.accounts[77].Credentials["access_token"] = "synthetic-new-token"
		repo.mu.Unlock()
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"models":[{"slug":"siwc-model","visibility":"list"}]}`))}, nil
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, done := siwcWSClient(t, ctx, svc, account, nil)
	require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"model":"siwc-model","input":[]}`)))
	terminal := readSIWCWSEvent(t, ctx, client)
	require.Equal(t, "OPENAI_SIWC_CREDENTIAL_CHANGED", gjson.GetBytes(terminal, "response.error.code").String())
	_, _, _ = client.Read(ctx)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("relay did not terminate")
	}
	require.Zero(t, dialer.calls.Load())
}

func TestOpenAISiwcWebSocketIdleAndStreamingRevocation(t *testing.T) {
	for _, streaming := range []bool{false, true} {
		t.Run(fmt.Sprint(streaming), func(t *testing.T) {
			account := siwcWSAccount(79)
			var requests, afters atomic.Int32
			svc, repo, dialer, _ := newSIWCWSService(t, func(w http.ResponseWriter, r *http.Request) {
				conn, err := coderws.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer conn.CloseNow()
				for {
					_, _, err := conn.Read(r.Context())
					if err != nil {
						return
					}
					n := requests.Add(1)
					payload := fmt.Sprintf(`{"type":"response.completed","response":{"id":"resp_idle_%d","status":"completed","output":[]}}`, n)
					if streaming {
						payload = `{"type":"response.in_progress","response":{"id":"resp_streaming","status":"in_progress","usage":{"input_tokens":7,"output_tokens":2}}}`
					}
					if conn.Write(r.Context(), coderws.MessageText, []byte(payload)) != nil {
						return
					}
				}
			}, account)
			svc.cfg.Gateway.OpenAIWS.IngressInterTurnIdleTimeoutSeconds = 0
			svc.cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 15
			ctx, cancel := context.WithTimeout(context.Background(), 9*time.Second)
			defer cancel()
			client, done := siwcWSClient(t, ctx, svc, account, &OpenAIWSIngressHooks{AfterTurn: func(_ int, result *OpenAIForwardResult, err error) {
				afters.Add(1)
				if streaming && err != nil {
					if result == nil || !result.BillableFailure || result.StreamCompleted || result.Usage.InputTokens != 7 {
						t.Error("streaming revocation lost failure usage")
					}
				}
			}})
			require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"model":"siwc-model","input":[]}`)))
			_ = readSIWCWSEvent(t, ctx, client)
			if !streaming {
				require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"previous_response_id":"resp_idle_1","input":[]}`)))
				require.Equal(t, "resp_idle_2", gjson.GetBytes(readSIWCWSEvent(t, ctx, client), "response.id").String())
			}
			repo.mu.Lock()
			repo.accounts[account.ID].Credentials["siwc_authorization_status"] = "revoked"
			repo.mu.Unlock()
			terminal := readSIWCWSEvent(t, ctx, client)
			require.Equal(t, "response.failed", gjson.GetBytes(terminal, "type").String())
			require.Equal(t, "OPENAI_SIWC_REVOKED", gjson.GetBytes(terminal, "response.error.code").String())
			_, _, _ = client.Read(ctx)
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal("revoked relay did not end")
			}
			want := int32(2)
			if streaming {
				want = 1
			}
			require.Equal(t, want, requests.Load())
			require.Equal(t, want, afters.Load())
			require.EqualValues(t, 1, dialer.calls.Load())
		})
	}
}

func TestOpenAISiwcWebSocketDownstreamWriteFailureFinalizesOnce(t *testing.T) {
	for _, completed := range []bool{false, true} {
		t.Run(fmt.Sprint(completed), func(t *testing.T) {
			account := siwcWSAccount(82)
			svc, _, dialer, _ := newSIWCWSService(t, func(w http.ResponseWriter, r *http.Request) {
				conn, err := coderws.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer conn.CloseNow()
				_, _, err = conn.Read(r.Context())
				if err != nil {
					return
				}
				payload := `{"type":"response.output_text.delta","delta":"hello","response":{"id":"resp_write_failure","usage":{"input_tokens":5,"output_tokens":2}}}`
				if completed {
					payload = `{"type":"response.completed","response":{"id":"resp_write_failure","status":"completed","output":[],"usage":{"input_tokens":5,"output_tokens":2}}}`
				}
				_ = conn.Write(r.Context(), coderws.MessageText, []byte(payload))
				_, _, _ = conn.Read(r.Context())
			}, account)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var calls, successes atomic.Int32
			var captured *gin.Context
			server, done := startWSFailureServer(t, ctx, svc, account, func(c *gin.Context) *OpenAIWSIngressHooks {
				captured = c
				return &OpenAIWSIngressHooks{AfterTurn: func(_ int, result *OpenAIForwardResult, err error) {
					calls.Add(1)
					if err == nil {
						successes.Add(1)
					}
					if result == nil || result.Usage.InputTokens != 5 || result.StreamCompleted != completed || result.BillableFailure == completed {
						t.Error("downstream failure lost or repeated measured usage")
					}
				}}
			}, func(*gin.Context, *coderws.Conn) func(context.Context, coderws.MessageType, []byte) error {
				return func(context.Context, coderws.MessageType, []byte) error {
					return errors.New("synthetic ordinary downstream I/O failure")
				}
			})
			t.Cleanup(server.Close)
			client, _, err := coderws.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
			require.NoError(t, err)
			defer client.CloseNow()
			require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"model":"siwc-model","input":[]}`)))
			select {
			case err := <-done:
				require.ErrorContains(t, err, "synthetic ordinary downstream I/O failure")
			case <-ctx.Done():
				t.Fatal("write-failed relay did not end")
			}
			require.EqualValues(t, 1, calls.Load())
			wantSuccess := int32(0)
			if completed {
				wantSuccess = 1
			}
			require.Equal(t, wantSuccess, successes.Load())
			require.False(t, OpenAISiwcWSAccountFailure(captured))
			require.EqualValues(t, 1, dialer.calls.Load())
		})
	}
}

func TestOpenAISiwcWarmPoolFallbackEligibility(t *testing.T) {
	siwc := siwcWSAccount(80)
	codex := &Account{ID: 81, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1}
	for _, mixed := range []bool{false, true} {
		t.Run(fmt.Sprint(mixed), func(t *testing.T) {
			accounts := []Account{*siwc}
			if mixed {
				accounts = append(accounts, *codex)
			}
			warm := filterWarmPoolEligibleAccounts(accounts)
			if mixed {
				require.Len(t, warm, 1)
				require.Equal(t, codex.ID, warm[0].ID)
			} else {
				require.Empty(t, warm)
			}
			fallback := openAIWarmPoolNonEligibleFallbackCandidates(accounts)
			require.Len(t, fallback, 1)
			require.Equal(t, siwc.ID, fallback[0].ID)
			require.False(t, isWarmPoolEligibleAccount(siwc))
			require.True(t, isWarmPoolEligibleAccount(codex))
		})
	}
}

func TestOpenAISiwcWarmPoolEnabledSelectsWithoutUsageProbe(t *testing.T) {
	for _, mixed := range []bool{false, true} {
		t.Run(fmt.Sprint(mixed), func(t *testing.T) {
			group := &Group{ID: 8128, Platform: PlatformOpenAI}
			siwc := siwcWSAccount(81281)
			siwc.Groups = []*Group{group}
			siwc.GroupIDs = []int64{group.ID}
			siwc.Extra[OpenAISiwcModelCatalogExtraKey] = OpenAISiwcModelCatalogSnapshot{Version: 1, CredentialEpoch: OpenAISiwcCredentialEpoch(siwc), SyncedAt: time.Now().UTC().Format(time.RFC3339), Models: []string{"siwc-model"}}
			accounts := []Account{*siwc, *siwcInferenceParent(siwc.ID)}
			excluded := map[int64]struct{}{}
			if mixed {
				accounts = append(accounts, Account{ID: 81282, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Groups: []*Group{group}, GroupIDs: []int64{group.ID}, Credentials: map[string]any{"refresh_token": "synthetic-codex-rt"}})
				excluded[81282] = struct{}{}
			}
			svc := newOpenAIWarmPoolTestService(newOpenAIWarmPoolTestConfig(), accounts, stubConcurrencyCache{acquireResults: map[int64]bool{81281: true}})
			reader := &openAIWarmPoolUsageReaderStub{}
			svc.SetOpenAIWarmPoolUsageReader(reader)
			pool := svc.getOpenAIWarmPool()
			t.Cleanup(pool.Stop)
			scheduler := newDefaultOpenAIAccountScheduler(svc, newOpenAIAccountRuntimeStats())
			// An empty image requirement represents a text request. SIWC remains
			// eligible for text while both explicit image capabilities are denied.
			require.True(t, siwc.SupportsOpenAIImageCapability(""))
			require.False(t, siwc.SupportsOpenAIImageCapability(OpenAIImagesCapabilityBasic))
			require.False(t, siwc.SupportsOpenAIImageCapability(OpenAIImagesCapabilityNative))
			textRequest := OpenAIAccountScheduleRequest{GroupID: &group.ID, RequestedModel: "siwc-model", ExcludedIDs: excluded, RequiredCapability: OpenAIEndpointCapabilityResponsesNative, RequiredAccountPlatform: PlatformOpenAI, RequiredImageCapability: ""}
			selection, _, err := scheduler.Select(context.Background(), textRequest)
			require.NoError(t, err)
			require.NotNil(t, selection)
			require.NotNil(t, selection.Account)
			require.Equal(t, siwc.ID, selection.Account.ID)
			releaseOpenAIAccountSelection(selection)
			for _, capability := range []OpenAIImagesCapability{OpenAIImagesCapabilityBasic, OpenAIImagesCapabilityNative} {
				imageRequest := textRequest
				imageRequest.RequiredImageCapability = capability
				imageSelection, _, imageErr := scheduler.Select(context.Background(), imageRequest)
				require.ErrorContains(t, imageErr, "image_capability_mismatch")
				require.Nil(t, imageSelection)
			}
			require.Zero(t, reader.CallCount())
		})
	}
}

func TestOpenAISiwcWSResolverUsesPublicConnectionPolicy(t *testing.T) {
	account := siwcWSAccount(78)
	cfg := passthroughLifecycleConfig()
	cfg.Gateway.OpenAIWS.OAuthEnabled = true
	svc := &OpenAIGatewayService{cfg: cfg}
	require.True(t, svc.isOpenAIAccountTransportCompatible(account, OpenAIUpstreamTransportResponsesWebsocketV2Ingress))
	require.Equal(t, "siwc_authenticated_connection", NewOpenAIWSProtocolResolver(cfg).Resolve(account).Reason)
	cfg.Gateway.OpenAIWS.ForceHTTP = true
	require.False(t, svc.isOpenAIAccountTransportCompatible(account, OpenAIUpstreamTransportResponsesWebsocketV2Ingress))
	cfg.Gateway.OpenAIWS.ForceHTTP = false
	cfg.Gateway.OpenAIWS.OAuthEnabled = false
	require.False(t, svc.isOpenAIAccountTransportCompatible(account, OpenAIUpstreamTransportResponsesWebsocketV2Ingress))
}
