//go:build unit

package handler

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type routerSettingsRepo struct{ service.SettingRepository }

func (*routerSettingsRepo) GetValue(_ context.Context, key string) (string, error) {
	if key == service.SettingKeyOpenAIModelRouterBlock {
		return `{"enabled":true,"rules":[{"request_model":"gpt-5.4","response_model":"gpt-5.6-luna"}]}`, nil
	}
	return "", service.ErrSettingNotFound
}

func (r *routerSettingsRepo) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	values := map[string]string{}
	for _, key := range keys {
		if v, err := r.GetValue(ctx, key); err == nil {
			values[key] = v
		}
	}
	return values, nil
}

type routerHandlerUpstream struct {
	service.HTTPUpstream
	calls  atomic.Int32
	second atomic.Int32
	model  string
	late   bool
}

func (u *routerHandlerUpstream) Do(req *http.Request, _ string, id int64, _ int) (*http.Response, error) {
	u.calls.Add(1)
	if id == 2 {
		u.second.Add(1)
	}
	body, _ := io.ReadAll(req.Body)
	u.model = gjson.GetBytes(body, "model").String()
	prefix := ""
	if u.late {
		prefix = "data: {\"type\":\"response.created\",\"response\":{\"id\":\"blocked\",\"model\":\"gpt-5.4\",\"usage\":{\"input_tokens\":11,\"output_tokens\":7}}}\n\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"partial\"}\n\n"
	}
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(bytes.NewBufferString(prefix + "data: {\"type\":\"response.in_progress\",\"response\":{\"id\":\"blocked\",\"model\":\"gpt-5.6-luna\"}}\n\n"))}, nil
}
func TestModelRouterWebSocketBillsOnlySuccessfulTurns(t *testing.T) {
	for _, mode := range []string{service.OpenAIWSIngressModePassthrough, service.OpenAIWSIngressModeCtxPool} {
		for _, late := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/late_%t", mode, late), func(t *testing.T) {
				setupOpsErrorLogTestQueue(t, 4)
				var requests, billingCalls atomic.Int32
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					conn, err := coderws.Accept(w, r, nil)
					if err != nil {
						return
					}
					defer conn.CloseNow()
					for turn := 1; turn <= 2; turn++ {
						if _, _, err := conn.Read(r.Context()); err != nil {
							return
						}
						requests.Add(1)
						if turn == 1 {
							_ = conn.Write(r.Context(), coderws.MessageText, []byte(`{"type":"response.completed","response":{"id":"success","model":"gpt-5.4","usage":{"input_tokens":2,"output_tokens":1}}}`))
							continue
						}
						if late {
							_ = conn.Write(r.Context(), coderws.MessageText, []byte(`{"type":"response.created","response":{"id":"blocked","model":"gpt-5.4","usage":{"input_tokens":11,"output_tokens":7}}}`))
							_ = conn.Write(r.Context(), coderws.MessageText, []byte(`{"type":"response.output_text.delta","delta":"partial"}`))
						}
						_ = conn.Write(r.Context(), coderws.MessageText, []byte(`{"type":"response.completed","response":{"id":"blocked","model":"gpt-5.6-luna","usage":{"input_tokens":99,"output_tokens":99}}}`))
						_, _, _ = conn.Read(r.Context())
					}
				}))
				defer upstream.Close()
				cfg := &config.Config{}
				cfg.Default.RateMultiplier = 1
				cfg.Security.URLAllowlist.AllowInsecureHTTP = true
				cfg.Gateway.OpenAIWS.Enabled = true
				cfg.Gateway.OpenAIWS.APIKeyEnabled = true
				cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
				cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true
				cfg.Gateway.OpenAIWS.DialTimeoutSeconds = 3
				cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 3
				cfg.Gateway.OpenAIWS.WriteTimeoutSeconds = 3
				groupID := int64(4201)
				account := service.Account{ID: 9901, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID}, Credentials: map[string]any{"api_key": "sk-test", "base_url": upstream.URL}, Extra: map[string]any{"openai_apikey_responses_websockets_v2_enabled": true, "openai_apikey_responses_websockets_v2_mode": mode}}
				user := &service.User{ID: 1701, Status: service.StatusActive, Balance: 100}
				usageRepo := &openAIWSUsageHandlerUsageLogRepoStub{created: make(chan *service.UsageLog, 4)}
				billingRepo := &openAIWSUsageHandlerBillingRepoStub{applyFn: func(context.Context, *service.UsageBillingCommand) (*service.UsageBillingApplyResult, error) {
					billingCalls.Add(1)
					return &service.UsageBillingApplyResult{Applied: true}, nil
				}}
				cache := &concurrencyCacheMock{acquireUserSlotFn: func(context.Context, int64, int, string) (bool, error) { return true, nil }, acquireAccountSlotFn: func(context.Context, int64, int, string) (bool, error) { return true, nil }}
				concurrency := service.NewConcurrencyService(cache)
				billingCache := service.NewBillingCacheService(nil, openAIHandlerUserRepoStub{user: user}, nil, nil, nil, nil, cfg, nil)
				defer billingCache.Stop()
				settings := service.NewSettingService(&routerSettingsRepo{}, cfg)
				gateway := service.NewOpenAIGatewayService(&openAIWSUsageHandlerAccountRepoStub{account: account}, usageRepo, billingRepo, nil, nil, nil, nil, cfg, nil, concurrency, service.NewBillingService(cfg, nil), nil, billingCache, nil, &service.DeferredService{}, nil, nil, nil, nil, settings)
				h := &OpenAIGatewayHandler{gatewayService: gateway, billingCacheService: billingCache, apiKeyService: &service.APIKeyService{}, concurrencyHelper: NewConcurrencyHelper(concurrency, SSEPingFormatNone, time.Second), cfg: cfg}
				key := &service.APIKey{ID: 1801, GroupID: &groupID, User: user, Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, RateMultiplier: 1}}
				done := make(chan struct{})
				router := gin.New()
				router.Use(func(c *gin.Context) { defer close(done); c.Next() })
				router.Use(OpsErrorLoggerMiddleware(service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)))
				router.Use(func(c *gin.Context) {
					c.Set(string(middleware.ContextKeyAPIKey), key)
					c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: user.ID, Concurrency: 1})
					c.Next()
				})
				router.GET("/openai/v1/responses", h.ResponsesWebSocket)
				server := httptest.NewServer(router)
				defer server.Close()
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				client, _, err := coderws.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/openai/v1/responses", &coderws.DialOptions{HTTPHeader: http.Header{"User-Agent": []string{"NarraFork test"}}})
				require.NoError(t, err)
				defer client.CloseNow()
				for turn := 1; turn <= 2; turn++ {
					require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-5.4","stream":true}`)))
					for {
						_, frame, readErr := client.Read(ctx)
						require.NoError(t, readErr)
						kind := gjson.GetBytes(frame, "type").String()
						if turn == 1 && kind == "response.completed" {
							break
						}
						if turn == 2 && kind == "error" {
							require.Equal(t, "model_router", gjson.GetBytes(frame, "error.code").String())
							break
						}
					}
				}
				_, _, _ = client.Read(ctx)
				select {
				case <-done:
				case <-ctx.Done():
					t.Fatal("handler did not terminate")
				}
				require.Equal(t, int32(2), requests.Load())
				require.Equal(t, int32(1), billingCalls.Load(), "only the successful turn may bill")
				require.Len(t, usageRepo.created, 1)
				require.Equal(t, "success", (<-usageRepo.created).RequestID)
				require.Equal(t, int64(1), OpsErrorLogQueueLength())
				job := <-opsErrorLogQueue
				require.Contains(t, job.entry.ErrorBody, `"code":"model_router"`)
			})
		}
	}
}

func TestModelRouterHandlerDoesNotRetryOrSwitchAccounts(t *testing.T) {
	for _, tc := range []struct{ stream, late bool }{{false, false}, {true, false}, {false, true}, {true, true}} {
		stream := tc.stream
		t.Run(fmt.Sprintf("stream_%t_late_%t", stream, tc.late), func(t *testing.T) {
			upstream := &routerHandlerUpstream{late: tc.late}
			h := newOpenAIResponsesFailoverTestHandler(t, upstream)
			pool := newUsageRecordTestPool(t)
			h.usageRecordWorkerPool = pool
			cfg := &config.Config{RunMode: config.RunModeSimple}
			accounts := []service.Account{
				{ID: 1, Name: "first", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Priority: 0, Credentials: map[string]any{"access_token": "first"}},
				{ID: 2, Name: "second", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Priority: 1, Credentials: map[string]any{"access_token": "second"}},
			}
			h.gatewayService = service.NewOpenAIGatewayService(openAIImagesFailoverAccountRepo{accounts: accounts}, nil, nil, nil, nil, nil, nil, cfg, nil, nil, nil, nil, nil, upstream, nil, nil, nil, nil, nil, service.NewSettingService(&routerSettingsRepo{}, cfg))
			c, rec := newOpenAIResponsesFailoverTestContext(t, context.Background())
			if stream {
				c.Request.Body = io.NopCloser(bytes.NewBufferString(`{"model":"gpt-5.1","stream":true,"input":"hello"}`))
			}
			h.Responses(c)
			require.Equal(t, int32(1), upstream.calls.Load())
			require.Zero(t, upstream.second.Load())
			require.Equal(t, "gpt-5.4", upstream.model)
			require.Zero(t, pool.Stats().SubmittedTasks, "blocked requests must never submit billing")
			require.NotNil(t, service.GetOpenAIModelRouterBlocked(c))
			if stream && tc.late {
				require.Equal(t, http.StatusOK, rec.Code)
				require.Contains(t, rec.Body.String(), `"code":"model_router"`)
				require.Contains(t, rec.Body.String(), `"type":"invalid_response"`)
			} else {
				require.Equal(t, http.StatusBadGateway, rec.Code, rec.Body.String())
				require.Equal(t, "model_router", gjson.Get(rec.Body.String(), "error.code").String())
				require.Equal(t, "invalid_response", gjson.Get(rec.Body.String(), "error.type").String())
				require.NotContains(t, rec.Body.String(), "response.created")
			}
		})
	}
}
