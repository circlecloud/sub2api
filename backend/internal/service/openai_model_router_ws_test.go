package service

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"testing"
	"time"

	coderws "github.com/coder/websocket"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestModelRouterHTTPWebSocketDoesNotRetryOrDowngrade(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprint(stream), func(t *testing.T) {
			resetGatewayForwardingSettingsCacheForTest(t)
			cfg := passthroughLifecycleConfig()
			cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = false
			cfg.Gateway.OpenAIWS.MaxConnsPerAccount = 1
			cfg.Gateway.OpenAIWS.MaxIdlePerAccount = 1
			conn := &openAIWSCaptureConn{events: [][]byte{
				[]byte(`{"type":"response.created","response":{"id":"blocked","model":"gpt-6-astra","usage":{"input_tokens":11,"output_tokens":7}}}`),
				[]byte(`{"type":"response.in_progress","response":{"id":"blocked","model":"gpt-5.6-luna","usage":{"input_tokens":999,"output_tokens":999}}}`),
				[]byte(`{"type":"response.completed","response":{"id":"blocked","usage":{"input_tokens":888,"output_tokens":888}}}`),
			}}
			dialer := &openAIWSCaptureDialer{conn: conn}
			pool := newOpenAIWSConnPool(cfg)
			pool.setClientDialerForTest(dialer)
			defer pool.Close()
			upstream := &httpUpstreamRecorder{}
			svc := &OpenAIGatewayService{cfg: cfg, httpUpstream: upstream, cache: &stubGatewayCache{}, openaiWSResolver: NewOpenAIWSProtocolResolver(cfg), toolCorrector: NewCodexToolCorrector(), openaiWSPool: pool}
			cooldownRepo := &modelRouterCooldownRepo{}
			svc.accountRepo = cooldownRepo
			routerConfig := routerBlockTestConfig()
			routerConfig.Rules[0].CooldownMinutes = 10
			raw, err := json.Marshal(routerConfig)
			require.NoError(t, err)
			svc.settingService = NewSettingService(&modelRouterBlockRepo{values: map[string]string{SettingKeyOpenAIModelRouterBlock: string(raw)}}, cfg)
			account := passthroughLifecycleAccount()
			account.Extra = map[string]any{"responses_websockets_v2_enabled": true}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
			result, err := svc.Forward(context.Background(), c, account, []byte(fmt.Sprintf(`{"model":"gpt-6-astra","stream":%t,"input":"hello"}`, stream)))
			require.Nil(t, result, "blocked requests must not produce billable results")
			require.Len(t, conn.events, 1, "blocked frames must stop reading immediately")
			require.True(t, IsModelRouterBlocked(err), "%v", err)
			require.Equal(t, 1, dialer.DialCount())
			require.Len(t, conn.writes, 1)
			require.Empty(t, upstream.requests)
			require.True(t, conn.closed)
			require.Empty(t, rec.Body.String())
			require.Len(t, cooldownRepo.writes, 1)
			require.Equal(t, "gpt-6-astra", cooldownRepo.writes[0].model)
		})
	}
}

func TestModelRouterWebSocketCreatedStopsSession(t *testing.T) {
	for _, mode := range []string{OpenAIWSIngressModePassthrough, OpenAIWSIngressModeCtxPool} {
		t.Run(mode, func(t *testing.T) {
			resetGatewayForwardingSettingsCacheForTest(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			upstream := newStagedPassthroughConn()
			cfg := passthroughLifecycleConfig()
			svc := newPassthroughLifecycleService(cfg, upstream)
			cooldownRepo := &modelRouterCooldownRepo{}
			svc.accountRepo = cooldownRepo
			routerConfig := routerBlockTestConfig()
			routerConfig.Rules[0].CooldownMinutes = 10
			raw, err := json.Marshal(routerConfig)
			require.NoError(t, err)
			svc.settingService = NewSettingService(&modelRouterBlockRepo{values: map[string]string{SettingKeyOpenAIModelRouterBlock: string(raw)}}, cfg)
			account := passthroughLifecycleAccount()
			account.Extra["openai_apikey_responses_websockets_v2_mode"] = mode
			if mode == OpenAIWSIngressModeCtxPool {
				svc.openaiWSPool = newOpenAIWSConnPool(cfg)
				svc.openaiWSPool.setClientDialerForTest(&stagedPassthroughDialer{conn: upstream})
				defer svc.openaiWSPool.Close()
			}
			results := make(chan *OpenAIForwardResult, 1)
			server, done := startPassthroughLifecycleServerWithHooks(t, ctx, svc, account, func(*gin.Context) *OpenAIWSIngressHooks {
				return &OpenAIWSIngressHooks{AfterTurn: func(_ int, result *OpenAIForwardResult, _ error) { results <- result }}
			})
			defer server.Close()
			client := dialPassthroughLifecycleClientWithPayload(t, server, `{"type":"response.create","model":"gpt-6-astra","stream":true}`)
			defer client.CloseNow()
			upstream.Send(`{"type":"response.created","response":{"id":"resp_block","model":"gpt-6-astra","usage":{"input_tokens":11,"output_tokens":7}}}`)
			_, err = readPassthroughLifecycleFrame(t, client, 3*time.Second)
			require.NoError(t, err)
			upstream.Send(`{"type":"response.in_progress","response":{"id":"resp_block","model":"gpt-5.6-luna","usage":{"input_tokens":999,"output_tokens":999}}}`)
			payload, err := readPassthroughLifecycleFrame(t, client, 3*time.Second)
			require.NoError(t, err)
			require.Equal(t, "error", gjson.GetBytes(payload, "type").String())
			require.Equal(t, "invalid_response", gjson.GetBytes(payload, "error.type").String())
			require.Equal(t, "model_router", gjson.GetBytes(payload, "error.code").String())
			_, err = readPassthroughLifecycleFrame(t, client, 3*time.Second)
			require.Error(t, err)
			select {
			case err := <-done:
				require.True(t, IsModelRouterBlocked(err), "%v", err)
			case <-time.After(3 * time.Second):
				t.Fatal("relay did not stop")
			}
			require.Len(t, cooldownRepo.writes, 1)
			require.Equal(t, "gpt-6-astra", cooldownRepo.writes[0].model)
			select {
			case result := <-results:
				require.Nil(t, result, "blocked turns must not produce billable results")
			case <-time.After(time.Second):
				t.Fatal("AfterTurn was not called")
			}
			select {
			case <-upstream.closed:
			case <-time.After(time.Second):
				t.Fatal("upstream connection retained")
			}
		})
	}
}

func TestModelRouterPassthroughBlockedTurnUsage(t *testing.T) {
	for _, observed := range []bool{false, true} {
		t.Run(fmt.Sprintf("observed_usage_%t", observed), func(t *testing.T) {
			resetGatewayForwardingSettingsCacheForTest(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			upstream := newStagedPassthroughConn()
			cfg := passthroughLifecycleConfig()
			svc := newPassthroughLifecycleService(cfg, upstream)
			cooldownRepo := &modelRouterCooldownRepo{}
			svc.accountRepo = cooldownRepo
			routerConfig := routerBlockTestConfig()
			routerConfig.Rules[0].CooldownMinutes = 10
			raw, err := json.Marshal(routerConfig)
			require.NoError(t, err)
			svc.settingService = NewSettingService(&modelRouterBlockRepo{values: map[string]string{SettingKeyOpenAIModelRouterBlock: string(raw)}}, cfg)
			type settlement struct {
				turn   int
				result *OpenAIForwardResult
				err    error
			}
			settlements := make(chan settlement, 4)
			server, done := startPassthroughLifecycleServerWithHooks(t, ctx, svc, passthroughLifecycleAccount(), func(*gin.Context) *OpenAIWSIngressHooks {
				return &OpenAIWSIngressHooks{AfterTurn: func(turn int, result *OpenAIForwardResult, err error) {
					settlements <- settlement{turn, result, err}
				}}
			})
			defer server.Close()
			client := dialPassthroughLifecycleClientWithPayload(t, server, `{"type":"response.create","model":"gpt-6-astra","stream":true}`)
			defer client.CloseNow()
			const settledTurns = 2
			for turn := 1; turn <= settledTurns; turn++ {
				if turn > 1 {
					require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-6-astra","stream":true}`)))
				}
				requirePassthroughUpstreamWrite(t, upstream, time.Second)
				upstream.Send(fmt.Sprintf(`{"type":"response.completed","response":{"id":"settled_%d","model":"gpt-6-astra","usage":{"input_tokens":100,"output_tokens":50}}}`, turn))
				_, err = readPassthroughLifecycleFrame(t, client, time.Second)
				require.NoError(t, err)
				select {
				case settled := <-settlements:
					require.Equal(t, turn, settled.turn)
					require.NoError(t, settled.err)
					require.NotNil(t, settled.result)
					require.Equal(t, OpenAIUsage{InputTokens: 100, OutputTokens: 50}, settled.result.Usage)
				case <-time.After(time.Second):
					t.Fatal("turn was not settled")
				}
			}
			require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-6-astra","stream":true}`)))
			requirePassthroughUpstreamWrite(t, upstream, time.Second)
			if observed {
				upstream.Send(`{"type":"response.created","response":{"id":"second","model":"gpt-6-astra","usage":{"input_tokens":11,"output_tokens":7,"input_tokens_details":{"cached_tokens":3},"output_tokens_details":{"reasoning_tokens":2}}}}`)
				_, err = readPassthroughLifecycleFrame(t, client, time.Second)
				require.NoError(t, err)
			}
			// Replaying completed terminals must not bill earlier turns again.
			for _, id := range []string{"settled_1", fmt.Sprintf("settled_%d", settledTurns)} {
				for _, eventType := range []string{"response.completed", "response.done"} {
					upstream.Send(fmt.Sprintf(`{"type":%q,"response":{"id":%q,"model":"gpt-6-astra","usage":{"input_tokens":100,"output_tokens":50}}}`, eventType, id))
					_, err = readPassthroughLifecycleFrame(t, client, time.Second)
					require.NoError(t, err)
				}
			}
			upstream.Send(`{"type":"response.in_progress","response":{"id":"second","model":"gpt-5.6-luna","usage":{"input_tokens":999,"output_tokens":999}}}`)
			upstream.Send(`{"type":"response.completed","response":{"id":"second","usage":{"input_tokens":888,"output_tokens":888}}}`)
			payload, err := readPassthroughLifecycleFrame(t, client, time.Second)
			require.NoError(t, err)
			require.Equal(t, "model_router", gjson.GetBytes(payload, "error.code").String())
			_, err = readPassthroughLifecycleFrame(t, client, time.Second)
			require.Error(t, err)
			select {
			case err := <-done:
				require.True(t, IsModelRouterBlocked(err), "%v", err)
			case <-time.After(3 * time.Second):
				t.Fatal("relay did not stop")
			}
			require.Len(t, cooldownRepo.writes, 1)
			require.Equal(t, "gpt-6-astra", cooldownRepo.writes[0].model)
			select {
			case second := <-settlements:
				require.Equal(t, settledTurns+1, second.turn)
				require.True(t, IsModelRouterBlocked(second.err))
				require.Nil(t, second.result, "blocked turn is not billable even after observing usage")
			case <-time.After(time.Second):
				t.Fatal("blocked turn was not settled")
			}
			require.Empty(t, settlements, "each turn must settle once")
			require.Len(t, upstream.frames, 1, "router rejection must not drain subsequent frames")
			require.Empty(t, upstream.writes, "router rejection must not retry the request")
		})
	}
}

func TestModelRouterWebSocketRefreshesSnapshotEachTurn(t *testing.T) {
	resetGatewayForwardingSettingsCacheForTest(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	upstream := newStagedPassthroughConn()
	cfg := passthroughLifecycleConfig()
	svc := newPassthroughLifecycleService(cfg, upstream)
	svc.settingService = NewSettingService(&modelRouterBlockRepo{values: map[string]string{}}, cfg)
	server, done := startPassthroughLifecycleServer(t, ctx, svc, passthroughLifecycleAccount())
	defer server.Close()
	client := dialPassthroughLifecycleClientWithPayload(t, server, `{"type":"response.create","model":"gpt-6-astra","stream":true}`)
	defer client.CloseNow()
	requirePassthroughUpstreamWrite(t, upstream, time.Second)
	svc.settingService.refreshModelRouterBlockCache(routerBlockTestConfig())
	upstream.Send(`{"type":"response.completed","response":{"id":"first","model":"gpt-5.6-luna","usage":{"input_tokens":1,"output_tokens":1}}}`)
	payload, err := readPassthroughLifecycleFrame(t, client, time.Second)
	require.NoError(t, err)
	require.Equal(t, "response.completed", gjson.GetBytes(payload, "type").String())
	require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-6-astra","stream":true}`)))
	requirePassthroughUpstreamWrite(t, upstream, time.Second)
	upstream.Send(`{"type":"response.created","response":{"id":"second","model":"gpt-5.6-luna"}}`)
	payload, err = readPassthroughLifecycleFrame(t, client, time.Second)
	require.NoError(t, err)
	require.Equal(t, "model_router", gjson.GetBytes(payload, "error.code").String())
	_, _ = readPassthroughLifecycleFrame(t, client, time.Second)
	select {
	case err := <-done:
		require.True(t, IsModelRouterBlocked(err), "%v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("relay did not stop")
	}
}
