package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	coderws "github.com/coder/websocket"
	"github.com/tidwall/gjson"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type openAIAdmissionCacheStub struct {
	openAIHandlerStickyCacheStub
	result     service.OpenAISessionAdmission
	err        error
	rejectAll  bool
	stickyID   int64
	admissions []int64
}

func (s *openAIAdmissionCacheStub) GetOpenAISession(context.Context, int64, string) (int64, error) {
	return s.stickyID, nil
}
func (s *openAIAdmissionCacheStub) CountOpenAISessions(context.Context, int64) (int64, error) {
	return 0, nil
}
func (s *openAIAdmissionCacheStub) DeleteOpenAISession(context.Context, int64, string, int64) (bool, error) {
	return true, nil
}
func (s *openAIAdmissionCacheStub) AdmitOpenAISession(_ context.Context, _ int64, _ string, id, _, _ int64, _, _ int) (service.OpenAISessionAdmission, error) {
	s.admissions = append(s.admissions, id)
	if id == 1 || s.rejectAll {
		return s.result, s.err
	}
	return service.OpenAISessionAdmitted, nil
}

type openAIAdmissionConcurrencyStub struct {
	concurrencyCacheMock
	mu       sync.Mutex
	releases map[int64]int
}

func (s *openAIAdmissionConcurrencyStub) ReleaseAccountSlot(_ context.Context, id int64, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.releases[id]++
	return nil
}

// Exercise the public handlers, real scheduler, terminal binding and forwarding,
// not a hand-written simulation of their retry loops. No profit gate is installed.
func TestOpenAISessionAdmissionIngressLifecycle(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, endpoint := range []string{"responses", "chat/completions", "websocket"} {
		for _, tc := range []struct {
			name         string
			result       service.OpenAISessionAdmission
			err          error
			mode         string
			budget       int
			previous     bool
			rejectAll    bool
			stickySwitch bool
			userReject   bool
		}{
			{name: "user_admission_rejected", userReject: true},
			{name: "sticky_switch_single_first", mode: service.OpenAISchedulingSingleFirst, budget: 2, stickySwitch: true},
			{name: "sticky_switch_lru", mode: service.OpenAISchedulingLRU, budget: 2, stickySwitch: true},
			{name: "capacity", result: service.OpenAISessionCapacityFull, budget: 2},
			{name: "subscription_capacity", result: service.OpenAISessionCapacityFull, mode: service.OpenAISchedulingSubscriptionPriority, budget: 2},
			{name: "subscription_fixed_previous", result: service.OpenAISessionCapacityFull, mode: service.OpenAISchedulingSubscriptionPriority, budget: 2, previous: true},
			{name: "conflict", result: service.OpenAISessionBindingConflict, budget: 2},
			{name: "redis_error", err: errors.New("redis unavailable"), budget: 2},
			{name: "ordinary_binding", budget: 2},
			{name: "default_unchanged", result: service.OpenAISessionCapacityFull, mode: service.OpenAISchedulingDefault, budget: 2},
			{name: "budget_exhausted", result: service.OpenAISessionCapacityFull, budget: 1, rejectAll: true},
			{name: "fixed_previous", result: service.OpenAISessionCapacityFull, budget: 2, previous: true},
		} {
			if (tc.previous && endpoint == "chat/completions") || (tc.userReject && endpoint == "websocket") {
				continue
			}
			t.Run(endpoint+"/"+tc.name, func(t *testing.T) {
				cfg := &config.Config{RunMode: config.RunModeSimple}
				cfg.Gateway.OpenAIWS.Enabled = true
				cfg.Gateway.OpenAIWS.APIKeyEnabled = true
				cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
				cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true
				cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 3
				cfg.Gateway.OpenAIWS.WriteTimeoutSeconds = 3
				cfg.Gateway.OpenAIWS.IngressInterTurnIdleTimeoutSeconds = 3
				cfg.Gateway.OpenAIWS.LBTopK = 1
				cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Priority = 1
				settings := service.NewSettingService(&contentModerationHandlerSettingRepo{values: map[string]string{}}, cfg)
				original, err := settings.GetAllSettings(context.Background())
				require.NoError(t, err)
				updated := *original
				updated.OpenAISchedulingMode = service.OpenAISchedulingLRU
				if tc.mode != "" {
					updated.OpenAISchedulingMode = tc.mode
				}
				updated.OpenAIStickySessionCapacityRatio = 1.5
				updated.OpenAIStickySessionTTLSeconds = 3600
				updated.OpenAIStickySessionRenewalSeconds = 3600
				if tc.stickySwitch {
					updated.OpenAIStickySessionNoSlotAction = service.OpenAIStickySessionNoSlotActionSwitchAccount
				}
				require.NoError(t, settings.UpdateOpenAISettings(context.Background(), &updated))
				require.Equal(t, updated.OpenAISchedulingMode, settings.GetOpenAISessionSchedulingSettings(context.Background()).Mode)
				t.Cleanup(func() {
					// Background runtime-settings refreshes can still read the request's
					// repository. Restore global settings using a separate immutable fixture.
					restore := service.NewSettingService(&contentModerationHandlerSettingRepo{values: map[string]string{}}, cfg)
					require.NoError(t, restore.UpdateOpenAISettings(context.Background(), original))
				})
				cache := &openAIAdmissionCacheStub{result: tc.result, err: tc.err, rejectAll: tc.rejectAll}
				if tc.stickySwitch {
					cache.stickyID = 1
				}
				var accountAcquires []int64
				slots := &openAIAdmissionConcurrencyStub{releases: map[int64]int{}}
				var userAcquires atomic.Int32
				slots.acquireUserSlotFn = func(context.Context, int64, int, string) (bool, error) {
					userAcquires.Add(1)
					if tc.userReject {
						return false, errors.New("user admission unavailable")
					}
					return true, nil
				}
				slots.acquireAccountSlotFn = func(_ context.Context, id int64, _ int, _ string) (bool, error) {
					require.Equal(t, int32(1), userAcquires.Load(), "user admission must precede every account attempt without reacquiring the user slot")
					accountAcquires = append(accountAcquires, id)
					return !tc.stickySwitch || id == 3, nil
				}
				concurrency := service.NewConcurrencyService(slots)
				billing := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg)
				groupID := int64(7100)
				accounts := []service.Account{}
				for _, id := range []int64{1, 2, 3} {
					accounts = append(accounts, service.Account{ID: id, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Concurrency: 2, Priority: int(id), GroupIDs: []int64{groupID}, Credentials: map[string]any{"api_key": "sk-test"}})
				}
				upstream := &openAIHandlerHTTPUpstreamStub{statusCode: http.StatusOK, headers: http.Header{"Content-Type": []string{"application/json"}}, body: `{"id":"resp_ok","object":"response","model":"gpt-5.4","output":[],"usage":{"input_tokens":1,"output_tokens":1}}`}
				body := `{"model":"gpt-5.4","input":"hi","stream":false}`
				if endpoint == "chat/completions" {
					for i := range accounts {
						accounts[i].Extra = map[string]any{openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions)}
					}
					body = `{"model":"gpt-5.4","messages":[{"role":"user","content":"hi"}],"stream":false}`
					upstream.body = `{"id":"chatcmpl_ok","object":"chat.completion","model":"gpt-5.4","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`
				}
				if tc.previous {
					body = `{"model":"gpt-5.4","input":"hi","previous_response_id":"resp_fixed","stream":false}`
				}
				if endpoint == "websocket" {
					for i := range accounts {
						accounts[i].Extra = map[string]any{
							"openai_apikey_responses_websockets_v2_enabled": true,
							"openai_apikey_responses_websockets_v2_mode":    service.OpenAIWSIngressModeHTTPBridge,
						}
					}
					upstream.headers.Set("Content-Type", "text/event-stream")
					upstream.body = "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_ok\",\"output\":[],\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n"
					body = `{"type":"response.create","model":"gpt-5.4","input":[{"role":"user","content":"hi"}]}`
					if tc.previous {
						body = `{"type":"response.create","model":"gpt-5.4","previous_response_id":"resp_fixed","input":[{"type":"function_call_output","call_id":"call_fixed","output":"ok"}]}`
					}
				}
				gateway := service.NewOpenAIGatewayService(openAIHandlerAccountRepoStub{accounts: accounts}, nil, nil, nil, nil, nil, cache, cfg, nil, concurrency, service.NewBillingService(cfg, nil), nil, billing, upstream, &service.DeferredService{}, nil, nil, nil, nil, settings)
				if tc.previous {
					require.NoError(t, gateway.BindOpenAIHTTPResponseOwner(context.Background(), groupID, "resp_fixed", 1, 710))
				}
				h := NewOpenAIGatewayHandler(gateway, nil, concurrency, billing, &service.APIKeyService{}, nil, nil, nil, nil, cfg)
				h.maxAccountSwitches = tc.budget
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/"+endpoint, strings.NewReader(body))
				c.Request.Header.Set("Content-Type", "application/json")
				c.Request.Header.Set("session_id", "admission-session")
				c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 710, GroupID: &groupID, User: &service.User{ID: 1}})
				c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})
				if endpoint == "websocket" {
					done := make(chan struct{})
					router := gin.New()
					router.GET("/responses", func(wsContext *gin.Context) {
						wsContext.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 710, GroupID: &groupID, User: &service.User{ID: 1}, Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, Status: service.StatusActive}})
						wsContext.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})
						defer close(done)
						h.ResponsesWebSocket(wsContext)
					})
					server := httptest.NewServer(router)
					defer server.Close()
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					conn, _, err := coderws.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/responses", &coderws.DialOptions{HTTPHeader: http.Header{"Session_id": []string{"admission-session"}}})
					require.NoError(t, err)
					defer conn.CloseNow()
					require.NoError(t, conn.Write(ctx, coderws.MessageText, []byte(body)))
					_, reply, readErr := conn.Read(ctx)
					if (tc.result != service.OpenAISessionAdmitted || tc.err != nil) && (tc.previous || tc.rejectAll) {
						require.Error(t, readErr)
						require.Equal(t, coderws.StatusTryAgainLater, coderws.CloseStatus(readErr))
					} else {
						require.NoError(t, readErr)
						require.Equal(t, "response.completed", gjson.GetBytes(reply, "type").String(), string(reply))
					}
					_ = conn.CloseNow()
					select {
					case <-done:
					case <-ctx.Done():
						t.Fatal("websocket handler failed to finish")
					}
				} else if endpoint == "responses" {
					h.Responses(c)
				} else {
					h.ChatCompletions(c)
				}
				require.Equal(t, int32(1), userAcquires.Load(), "account retries must share the original user admission")
				if tc.userReject {
					require.GreaterOrEqual(t, w.Code, 400, w.Body.String())
					require.Empty(t, accountAcquires, "failed user admission must not start account scheduling")
					require.Empty(t, cache.admissions)
					require.Empty(t, upstream.accountIDs)
					require.Zero(t, atomic.LoadInt32(&slots.releaseUserCalled))
					return
				}
				require.Equal(t, int32(1), atomic.LoadInt32(&slots.releaseUserCalled), "completion or WebSocket disconnect must release the user slot once")
				failed := tc.result != service.OpenAISessionAdmitted || tc.err != nil
				slots.mu.Lock()
				defer slots.mu.Unlock()
				if tc.stickySwitch {
					if endpoint != "websocket" {
						require.Equal(t, http.StatusOK, w.Code, w.Body.String())
					}
					require.Equal(t, []int64{1, 2, 3}, accountAcquires)
					require.Equal(t, []int64{3}, upstream.accountIDs)
					require.Equal(t, map[int64]int{3: 1}, slots.releases)
					require.Equal(t, int64(1), cache.stickyID)
					require.NotContains(t, cache.admissions, int64(3), "temporary alternate must not establish a new session binding")
					require.Zero(t, atomic.LoadInt32(&slots.accountWaitCount))
				} else if tc.mode == service.OpenAISchedulingDefault {
					if endpoint != "websocket" {
						require.Equal(t, http.StatusOK, w.Code, w.Body.String())
					}
					require.Empty(t, cache.admissions)
					require.Equal(t, []int64{1}, upstream.accountIDs)
					require.Positive(t, cache.setSessionCalls)
					require.Equal(t, map[int64]int{1: 1}, slots.releases)
				} else if failed && (tc.previous || tc.rejectAll) {
					if endpoint != "websocket" {
						require.GreaterOrEqual(t, w.Code, 400, w.Body.String())
					}
					if tc.rejectAll {
						require.Equal(t, []int64{1, 2}, cache.admissions)
						require.Equal(t, map[int64]int{1: 1, 2: 1}, slots.releases)
					} else {
						require.Equal(t, []int64{1}, cache.admissions)
						require.Equal(t, map[int64]int{1: 1}, slots.releases)
					}
					require.Empty(t, upstream.accountIDs, "rejected account must never reach upstream")
				} else if failed {
					if endpoint != "websocket" {
						require.Equal(t, http.StatusOK, w.Code, w.Body.String())
					}
					require.Equal(t, []int64{1, 2}, cache.admissions)
					require.Equal(t, []int64{2}, upstream.accountIDs, "only successfully admitted account may forward")
					require.Equal(t, map[int64]int{1: 1, 2: 1}, slots.releases)
				} else {
					if endpoint != "websocket" {
						require.Equal(t, http.StatusOK, w.Code, w.Body.String())
					}
					require.Equal(t, []int64{1}, cache.admissions, "ordinary no-profit requests must bind after admission")
					require.Equal(t, []int64{1}, upstream.accountIDs)
					require.Equal(t, map[int64]int{1: 1}, slots.releases)
				}
			})
		}
	}
}
