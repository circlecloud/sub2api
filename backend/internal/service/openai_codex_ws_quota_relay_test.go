package service

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type codexQuotaHandshakeDialer struct {
	conn    openAIWSClientConn
	headers http.Header
}

func (d *codexQuotaHandshakeDialer) Dial(context.Context, string, http.Header, string) (openAIWSClientConn, int, http.Header, error) {
	if d.headers != nil {
		return d.conn, http.StatusSwitchingProtocols, cloneHeader(d.headers), nil
	}
	return d.conn, http.StatusSwitchingProtocols, http.Header{
		"X-Codex-Primary-Used-Percent":        {"100"},
		"X-Codex-Primary-Reset-After-Seconds": {"300"},
	}, nil
}

func TestCodexQuotaWSHandshakeConsumedOnce(t *testing.T) {
	for _, preconnect := range []bool{false, true} {
		t.Run(fmt.Sprintf("preconnect=%t", preconnect), func(t *testing.T) {
			account := codexAdmissionTestAccount(t, 98413)
			account.Concurrency = 1
			cfg := newOpenAIWSV2TestConfig()
			cfg.Gateway.OpenAIWS.MaxConnsPerAccount = 1
			cfg.Gateway.OpenAIWS.MinIdlePerAccount = 0
			cfg.Gateway.OpenAIWS.MaxIdlePerAccount = 1
			pool := newOpenAIWSConnPool(cfg)
			pool.setClientDialerForTest(&codexQuotaHandshakeDialer{conn: &openAIWSFakeConn{}})
			req := openAIWSAcquireRequest{Account: account, WSURL: "wss://example.invalid/v1/responses", Headers: http.Header{"Authorization": {"Bearer " + account.GetCredential("access_token")}}}
			if preconnect {
				ap := pool.getOrCreateAccountPool(account.ID)
				ap.lastAcquire = &req
				pool.prewarmConns(account.ID, req, 1)
				require.Len(t, ap.conns, 1)
			}
			lease, err := pool.Acquire(context.Background(), req)
			require.NoError(t, err)
			defer lease.conn.close()
			require.Equal(t, preconnect, lease.Reused())
			repo := newCodexQuotaStateRepo(account)
			require.False(t, codexQuotaTestLimited(t, repo, account.ID))
			gateway := &OpenAIGatewayService{accountRepo: repo}
			headers := lease.ConsumeQuotaHandshakeHeaders()
			require.NotNil(t, headers)
			gateway.ObserveCodexUsageHeaders(context.Background(), lease.conn.quotaObservationAccount, headers)
			require.True(t, codexQuotaTestLimited(t, repo, account.ID))
			scope := openAICodexCreditsScope(account)
			first, err := repo.GetByID(context.Background(), account.ID)
			require.NoError(t, err)
			connID := lease.ConnID()
			// A turn may fail or be canceled before writing any frame. Releasing
			// that lease must not replay its already observed handshake.
			lease.Release()
			second, err := pool.Acquire(context.Background(), req)
			require.NoError(t, err)
			defer second.Release()
			require.True(t, second.Reused())
			require.Equal(t, connID, second.ConnID())
			headers = second.ConsumeQuotaHandshakeHeaders()
			require.Nil(t, headers)
			gateway.ObserveCodexUsageHeaders(context.Background(), second.conn.quotaObservationAccount, headers)
			after, err := repo.GetByID(context.Background(), account.ID)
			require.NoError(t, err)
			require.Equal(t, first.RateLimitResetAt, after.RateLimitResetAt, "reuse does not renew the consumed handshake")
			require.Equal(t, scope, openAICodexCreditsScope(second.conn.quotaObservationAccount))
			require.Nil(t, account.RateLimitResetAt, "selected pointer is independent of repository writes")
			// A broken transport requires a new physical handshake, which has
			// its own observation even when it follows a failed attempt.
			second.MarkBroken()
			second.Release()
			pool.setClientDialerForTest(&codexQuotaHandshakeDialer{conn: &openAIWSFakeConn{}})
			fresh, err := pool.Acquire(context.Background(), req)
			require.NoError(t, err)
			defer fresh.conn.close()
			defer fresh.Release()
			require.False(t, fresh.Reused())
			require.NotEqual(t, connID, fresh.ConnID())
			require.NotNil(t, fresh.ConsumeQuotaHandshakeHeaders())
			require.Nil(t, fresh.ConsumeQuotaHandshakeHeaders())
		})
	}
}

func TestCodexQuotaWSHandshakeConcurrentConsume(t *testing.T) {
	conn := newOpenAIWSConn("quota-consume", 1, nil, http.Header{"X-Codex-Primary-Used-Percent": {"100"}})
	var consumed atomic.Int32
	var wg sync.WaitGroup
	for range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			lease := &openAIWSConnLease{conn: conn, reused: true}
			if lease.ConsumeQuotaHandshakeHeaders() != nil {
				consumed.Add(1)
			}
		}()
	}
	wg.Wait()
	require.Equal(t, int32(1), consumed.Load())
	var nilLease *openAIWSConnLease
	require.Nil(t, nilLease.ConsumeQuotaHandshakeHeaders())
}

func TestCodexQuotaWSRelayPreservesEventAndCurrentTurn(t *testing.T) {
	for _, tc := range []struct {
		name               string
		exhaustedHandshake bool
		allowCredits       bool
		rateLimited        bool
	}{
		{name: "event"},
		{name: "handshake-before-first-frame", exhaustedHandshake: true},
		{name: "event-with-credits", allowCredits: true},
		{name: "handshake-with-credits", exhaustedHandshake: true, allowCredits: true},
		{name: "event-with-credits-and-real-rate-limit", allowCredits: true, rateLimited: true},
		{name: "handshake-with-credits-and-real-rate-limit", exhaustedHandshake: true, allowCredits: true, rateLimited: true},
	} {
		t.Run(tc.name, func(t *testing.T) { testCodexQuotaWSRelay(t, tc.exhaustedHandshake, tc.allowCredits, tc.rateLimited) })
	}
}

func testCodexQuotaWSRelay(t *testing.T, exhaustedHandshake, allowCredits, rateLimited bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	upstream := newStagedPassthroughConn()
	defer upstream.Close()
	cfg := passthroughLifecycleConfig()
	cfg.Gateway.OpenAIWS.OAuthEnabled = true
	svc := newPassthroughLifecycleService(cfg, upstream)
	if exhaustedHandshake {
		svc.openaiWSPassthroughDialer = &codexQuotaHandshakeDialer{conn: upstream}
	}
	account := passthroughLifecycleAccount()
	account.Type = AccountTypeOAuth
	account.Credentials = map[string]any{"access_token": t.Name(), "chatgpt_account_id": t.Name()}
	account.Extra = map[string]any{
		"openai_oauth_responses_websockets_v2_mode": OpenAIWSIngressModePassthrough,
		OpenAIAllowCreditsExtraKey:                  allowCredits,
	}
	if allowCredits {
		account.Extra[openaiQuotaCreditsKey] = openAICreditsSnapshot{Credits: codexCreditsTestBalance("2.5"), FetchedAt: time.Now().Unix()}
		bindOpenAICodexCreditsSnapshot(account, account.Extra)
	}
	repo := newCodexQuotaStateRepo(account)
	svc.accountRepo = repo
	plan := attachAccountWaitPlanValidator(repo, &AccountWaitPlan{AccountID: account.ID}, isOpenAIDefaultAccountAdmissionEligible)
	require.NoError(t, plan.Validate(ctx))
	type completedTurn struct {
		turn   int
		result *OpenAIForwardResult
		err    error
	}
	turns := make(chan completedTurn, 2)
	server, done := startPassthroughLifecycleServerWithHooks(t, ctx, svc, account, func(*gin.Context) *OpenAIWSIngressHooks {
		return &OpenAIWSIngressHooks{
			BeforeTurn: func(int) error { return plan.Validate(ctx) },
			AfterTurn: func(turn int, result *OpenAIForwardResult, err error) {
				turns <- completedTurn{turn: turn, result: result, err: err}
			},
		}
	})
	defer server.Close()
	client := dialPassthroughLifecycleClient(t, server)
	defer client.CloseNow()
	requirePassthroughUpstreamWrite(t, upstream, 3*time.Second)
	require.Equal(t, exhaustedHandshake && !allowCredits, codexQuotaTestLimited(t, repo, account.ID), "fresh handshake quota must be observed before the first upstream frame")

	// The relay must observe this global window without rewriting or suppressing
	// the frame, and without terminating the already-admitted turn.
	quota := fmt.Sprintf(`{ "type": "codex.rate_limits", "rate_limits": {"limit_id":"codex","primary":{"used_percent":100,"window_minutes":300,"reset_at":%d}}, "opaque":"retain-me" }`, time.Now().Add(5*time.Minute).Unix())
	upstream.Send(quota)
	payload, err := readPassthroughLifecycleFrame(t, client, 3*time.Second)
	require.NoError(t, err)
	require.Equal(t, quota, string(payload))
	require.Equal(t, !allowCredits, codexQuotaTestLimited(t, repo, account.ID), "later admission must honor the credits policy as soon as the quota frame is relayed")
	select {
	case <-turns:
		t.Fatal("quota evidence terminated the in-flight turn")
	default:
	}

	completed := `{"type":"response.completed","response":{"id":"resp_quota_observed","status":"completed","usage":{"input_tokens":7,"output_tokens":3}}}`
	upstream.Send(completed)
	payload, err = readPassthroughLifecycleFrame(t, client, 3*time.Second)
	require.NoError(t, err)
	require.Equal(t, completed, string(payload))
	select {
	case turn := <-turns:
		require.Equal(t, 1, turn.turn)
		require.NoError(t, turn.err)
		require.NotNil(t, turn.result)
		require.True(t, turn.result.SucceededForScheduling())
		require.Equal(t, 7, turn.result.Usage.InputTokens)
		require.Equal(t, 3, turn.result.Usage.OutputTokens)
	case <-time.After(3 * time.Second):
		t.Fatal("successful turn was not recorded")
	}
	require.Equal(t, !allowCredits, codexQuotaTestLimited(t, repo, account.ID))
	require.Nil(t, account.RateLimitResetAt, "the live WS selected pointer remains immutable")
	if rateLimited {
		reset := time.Now().Add(time.Hour)
		require.NoError(t, repo.SetRateLimited(ctx, account.ID, reset))
	}
	followUp := `{"type":"response.create","model":"gpt-5.1"}`
	writeCtx, cancelWrite := context.WithTimeout(ctx, time.Second)
	err = client.Write(writeCtx, coderws.MessageText, []byte(followUp))
	cancelWrite()
	require.NoError(t, err)
	if !allowCredits || rateLimited {
		select {
		case err = <-done:
			var invalid *AccountWaitPlanInvalidError
			require.ErrorAs(t, err, &invalid)
			require.Equal(t, account.ID, invalid.AccountID)
			require.Equal(t, AccountWaitPlanInvalidUnschedulable, invalid.Reason)
		case <-time.After(3 * time.Second):
			t.Fatal("relay did not propagate the rejected follow-up")
		}
		select {
		case payload := <-upstream.writes:
			t.Fatalf("rejected follow-up was forwarded upstream: %s", payload)
		default:
		}
		select {
		case turn := <-turns:
			require.Equal(t, 2, turn.turn)
			var invalid *AccountWaitPlanInvalidError
			require.ErrorAs(t, turn.err, &invalid)
			require.Equal(t, AccountWaitPlanInvalidUnschedulable, invalid.Reason)
		case <-time.After(3 * time.Second):
			t.Fatal("rejected follow-up was not finalized")
		}
		return
	}

	requirePassthroughUpstreamWrite(t, upstream, 3*time.Second)
	followUpCompleted := `{"type":"response.completed","response":{"id":"resp_quota_follow_up","status":"completed","usage":{"input_tokens":7,"output_tokens":3}}}`
	upstream.Send(followUpCompleted)
	payload, err = readPassthroughLifecycleFrame(t, client, 3*time.Second)
	require.NoError(t, err)
	require.Equal(t, followUpCompleted, string(payload))
	select {
	case turn := <-turns:
		require.Equal(t, 2, turn.turn)
		require.NoError(t, turn.err)
		require.NotNil(t, turn.result)
		require.True(t, turn.result.SucceededForScheduling())
	case <-time.After(3 * time.Second):
		t.Fatal("credits-enabled follow-up was not recorded")
	}
	cancel()
	_ = client.CloseNow()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("relay did not stop after cancellation")
	}
}
