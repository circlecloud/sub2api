package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/model"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type excelHandlerHTTPErrorRepo struct {
	openAIHandlerAccountRepoStub
	rateLimitedIDs    []int64
	overloadedIDs     []int64
	modelRateLimitIDs []int64
	extraUpdateIDs    []int64
}

func (r *excelHandlerHTTPErrorRepo) SetModelRateLimit(_ context.Context, id int64, _ string, _ time.Time, _ ...string) error {
	r.modelRateLimitIDs = append(r.modelRateLimitIDs, id)
	return nil
}

func (r *excelHandlerHTTPErrorRepo) UpdateExtra(_ context.Context, id int64, _ map[string]any) error {
	r.extraUpdateIDs = append(r.extraUpdateIDs, id)
	return nil
}

func (r *excelHandlerHTTPErrorRepo) SetOverloaded(_ context.Context, id int64, until time.Time) error {
	r.overloadedIDs = append(r.overloadedIDs, id)
	for i := range r.accounts {
		if r.accounts[i].ID == id {
			r.accounts[i].OverloadUntil = &until
		}
	}
	return nil
}

type excelHandlerErrorRulesRepo struct {
	service.ErrorPassthroughRepository
	rule *model.ErrorPassthroughRule
}

func (r excelHandlerErrorRulesRepo) List(context.Context) ([]*model.ErrorPassthroughRule, error) {
	return []*model.ErrorPassthroughRule{r.rule}, nil
}

func (r *excelHandlerHTTPErrorRepo) SetRateLimited(_ context.Context, id int64, resetAt time.Time) error {
	r.rateLimitedIDs = append(r.rateLimitedIDs, id)
	for i := range r.accounts {
		if r.accounts[i].ID == id {
			now := time.Now()
			r.accounts[i].RateLimitedAt = &now
			r.accounts[i].RateLimitResetAt = &resetAt
		}
	}
	return nil
}

func (r *excelHandlerHTTPErrorRepo) ClearRateLimit(_ context.Context, id int64) error {
	for i := range r.accounts {
		if r.accounts[i].ID == id {
			r.accounts[i].RateLimitedAt = nil
			r.accounts[i].RateLimitResetAt = nil
		}
	}
	return nil
}

func newExcelHTTPErrorHandler(t *testing.T, repo *excelHandlerHTTPErrorRepo, cfg *config.Config, upstream service.HTTPUpstream, usage *openAIHandlerUsageLogRepoStub, billing *openAIHandlerUsageBillingRepoStub, user *service.User) *OpenAIGatewayHandler {
	t.Helper()
	concurrency := service.NewConcurrencyService(&concurrencyCacheMock{
		acquireUserSlotFn:    func(context.Context, int64, int, string) (bool, error) { return true, nil },
		acquireAccountSlotFn: func(context.Context, int64, int, string) (bool, error) { return true, nil },
	})
	users := &openAIHandlerUserRepoStub{user: user}
	subscriptions := &openAIHandlerUserSubscriptionRepoStub{}
	cache := service.NewBillingCacheService(nil, users, subscriptions, nil, nil, nil, cfg)
	t.Cleanup(cache.Stop)
	rateLimit := service.NewRateLimitService(repo, nil, cfg, nil, nil)
	gateway := service.NewOpenAIGatewayService(
		repo, usage, billing, users, subscriptions, nil, nil, cfg, nil, concurrency,
		service.NewBillingService(cfg, nil), rateLimit,
		cache, upstream, &service.DeferredService{}, nil, nil, nil, nil,
	)
	return NewOpenAIGatewayHandler(gateway, nil, concurrency, cache, &service.APIKeyService{}, nil, nil, nil, nil, cfg)
}

func assertExcelHTTPShadowCooldownIsolation(t *testing.T, repo *excelHandlerHTTPErrorRepo, cfg *config.Config, upstream service.HTTPUpstream, usage *openAIHandlerUsageLogRepoStub, billing *openAIHandlerUsageBillingRepoStub, user *service.User, groupID int64) {
	t.Helper()
	ctx := context.Background()
	sibling := repo.accounts[1]
	sibling.ID += 10
	sibling.Name = "excel-sibling"
	sibling.RateLimitedAt, sibling.RateLimitResetAt = nil, nil
	repo.accounts = append(repo.accounts, sibling)
	// A fresh handler reads the route cooldown from the account repository.
	h := newExcelHTTPErrorHandler(t, repo, cfg, upstream, usage, billing, user)
	selected, err := h.gatewayService.SelectAccountForModelWithExclusions(ctx, &groupID, "", "gpt-5.6-sol", nil)
	require.NoError(t, err, "a sibling route has independent scheduling state")
	require.NotNil(t, selected)
	require.Equal(t, sibling.ID, selected.ID)
	cooled, err := repo.GetByID(ctx, repo.accounts[1].ID)
	require.NoError(t, err)
	require.NotNil(t, cooled.RateLimitResetAt)
	require.True(t, cooled.RateLimitResetAt.After(time.Now()))
	require.NoError(t, repo.ClearRateLimit(ctx, cooled.ID))
	selected, err = h.gatewayService.SelectAccountForModelWithExclusions(ctx, &groupID, "", "gpt-5.6-sol", map[int64]struct{}{sibling.ID: {}})
	require.NoError(t, err, "ordinary recovery restores the shadow without changing its parent")
	require.NotNil(t, selected)
	require.Equal(t, cooled.ID, selected.ID)
	require.NotNil(t, repo.accounts[0].RateLimitResetAt)
}

// The upstream has not sent SSE when the queue keepalive commits downstream.
// Exercise the real public handlers, including their fallback and usage paths.
func TestExcelHandlerHTTPValidationError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, stream := range []bool{false, true} {
			for _, committed := range []bool{false, true} {
				for _, scenario := range []struct {
					status     int
					policy     bool
					quotaReset bool
				}{
					{status: 400}, {status: 422}, {status: 403}, {status: 429}, {status: 529},
					{status: 401, policy: true}, {status: 402, policy: true}, {status: 429, policy: true}, {status: 529, policy: true},
					{status: 429, quotaReset: true},
				} {
					status, policy := scenario.status, scenario.policy
					t.Run(fmt.Sprintf("%s/stream=%t/committed=%t/status=%d/policy=%t/quota=%t", ingress, stream, committed, status, policy, scenario.quotaReset), func(t *testing.T) {
						wantStatus := status
						if policy {
							wantStatus = http.StatusTeapot
						}
						parentID, shadowID, groupID := int64(99201), int64(99202), int64(99203)
						accounts := []service.Account{
							{ID: parentID, Name: "excel-parent", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Concurrency: 2, Credentials: map[string]any{"access_token": "test-token", "chatgpt_account_id": "test-parent"}},
							{ID: shadowID, Name: "excel-route", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Concurrency: 2, GroupIDs: []int64{groupID}, ParentAccountID: &parentID, UpstreamProtocol: service.UpstreamProtocolExcel, QuotaDimension: service.QuotaDimensionGlobal, Credentials: map[string]any{"model_mapping": map[string]any{"gpt-5.6-sol": "gpt-5.6-sol"}}},
						}
						webReset := time.Now().Add(time.Hour)
						accounts[0].RateLimitResetAt = &webReset
						usageRepo := &openAIHandlerUsageLogRepoStub{}
						billingRepo := &openAIHandlerUsageBillingRepoStub{}
						user := &service.User{ID: 1, Balance: 100, Concurrency: 1}
						cfg := &config.Config{RunMode: config.RunModeStandard, Excel: config.DefaultExcelConfig()}
						cfg.Default.RateMultiplier = 1
						w := httptest.NewRecorder()
						c, _ := gin.CreateTestContext(w)
						upstream := &openAIHandlerHTTPUpstreamStub{responder: func(req *http.Request, accountID int64) (*http.Response, error) {
							require.Equal(t, committed, c.Writer.Written())
							require.False(t, service.IsResponseCommitted(c), "keepalive is not a terminal error")
							body := `{"error":{"code":"invalid_body","message":"422: Invalid request body. Authorization: Bearer EXCEL_HANDLER_PRIVATE_SENTINEL","param":"input","reason":"workbook_locked","type":"server_error"},"rawbody":"EXCEL_HANDLER_PRIVATE_SENTINEL","input":"EXCEL_HANDLER_PRIVATE_SENTINEL"}`
							if status == 422 {
								body = `{"error":{"code":null,"message":"422: Invalid request body. Authorization: Bearer EXCEL_HANDLER_PRIVATE_SENTINEL","param":null,"cause":"EXCEL_HANDLER_PRIVATE_SENTINEL","type":"server_error"}}`
							}
							headers := http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {"handler-request"}, "Set-Cookie": {"session=EXCEL_HANDLER_PRIVATE_SENTINEL"}, "Authorization": {"Bearer EXCEL_HANDLER_PRIVATE_SENTINEL"}, "Connection": {"X-Hop-Secret"}, "X-Hop-Secret": {"EXCEL_HANDLER_PRIVATE_SENTINEL"}}
							if status == http.StatusTooManyRequests && !policy {
								// No reset signal is intentional for ordinary 429: Excel has no
								// OAuth same-account retry loop to defer persistent cooldown.
								body = `{"error":{"code":"rate_limit_exceeded","message":"Too many requests. Authorization: Bearer EXCEL_HANDLER_PRIVATE_SENTINEL","type":"rate_limit_error","reason":"retry_later"}}`
								if scenario.quotaReset {
									headers.Set("X-Codex-Primary-Used-Percent", "100")
									headers.Set("X-Codex-Primary-Window-Minutes", "300")
									headers.Set("X-Codex-Primary-Reset-After-Seconds", "120")
								}
							}
							return &http.Response{StatusCode: status, Header: headers, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
						}}
						repo := &excelHandlerHTTPErrorRepo{openAIHandlerAccountRepoStub: openAIHandlerAccountRepoStub{accounts: accounts}}
						h := newExcelHTTPErrorHandler(t, repo, cfg, upstream, usageRepo, billingRepo, user)
						if policy {
							message := "policy denied"
							h.errorPassthroughService = service.NewErrorPassthroughService(excelHandlerErrorRulesRepo{rule: &model.ErrorPassthroughRule{
								ID: 1, Name: "excel-http-policy", Enabled: true, Priority: 1, ErrorCodes: []int{status},
								Keywords: []string{"Invalid request body"}, MatchMode: model.MatchModeAll, ResponseCode: &wantStatus, CustomMessage: &message,
							}}, nil)
						}
						path := "/v1/" + ingress
						payload := fmt.Sprintf(`{"model":"gpt-5.6-sol","messages":[{"role":"user","content":"hello"}],"max_tokens":10,"stream":%t}`, stream)
						if ingress == "responses" {
							payload = fmt.Sprintf(`{"model":"gpt-5.6-sol","input":"hello","stream":%t}`, stream)
						}
						if ingress == "chat" {
							path = "/v1/chat/completions"
						}
						c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(payload))
						c.Request.Header.Set("Content-Type", "application/json")
						c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 99204, UserID: user.ID, User: user, GroupID: &groupID, Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, Status: service.StatusActive, RateMultiplier: 1, AllowMessagesDispatch: true}, Status: service.StatusActive})
						c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: user.ID, Concurrency: 1})
						if committed {
							// Run the real account queue heartbeat before Forward takes its
							// writer-size snapshot, not after upstream SSE has begun.
							queue := NewConcurrencyHelper(service.NewConcurrencyService(&concurrencyCacheMock{acquireAccountSlotFn: func(context.Context, int64, int, string) (bool, error) { return c.Writer.Written(), nil }}), SSEPingFormatComment, time.Millisecond)
							started := false
							release, err := queue.waitForSlotWithPingTimeout(c, "account", parentID, 2, time.Second, true, &started, false)
							require.NoError(t, err)
							defer release()
							require.True(t, started)
							require.True(t, gatewayStreamHasOnlyHeartbeats(c))
						}
						switch ingress {
						case "responses":
							h.Responses(c)
						case "chat":
							h.ChatCompletions(c)
						default:
							h.Messages(c)
						}
						require.Equal(t, []int64{parentID}, upstream.accountIDs, "HTTP validation must not replay upstream: status=%d body=%s", w.Code, w.Body.String())
						require.Zero(t, usageRepo.snapshot().calls)
						require.Zero(t, billingRepo.calls)
						require.Equal(t, service.StatusActive, accounts[0].Status)
						require.Equal(t, &webReset, accounts[0].RateLimitResetAt, "parent cooldown remains unchanged")
						require.Empty(t, repo.modelRateLimitIDs, "Excel text cooldown does not write account model scopes")
						require.Empty(t, repo.extraUpdateIDs, "Excel text cooldown does not persist account Extra")
						require.Empty(t, accounts[0].Extra)
						require.Empty(t, accounts[1].Extra)
						if status == http.StatusTooManyRequests && !policy {
							require.Equal(t, []int64{shadowID}, repo.rateLimitedIDs)
							require.NotNil(t, accounts[1].RateLimitedAt)
							require.NotNil(t, accounts[1].RateLimitResetAt)
							require.True(t, accounts[1].RateLimitResetAt.After(time.Now()))
							if scenario.quotaReset {
								require.True(t, accounts[1].RateLimitResetAt.After(time.Now().Add(time.Minute)), "use the upstream reset rather than the short fallback cooldown")
							}
						} else {
							require.Empty(t, repo.rateLimitedIDs)
							require.Nil(t, accounts[1].RateLimitResetAt)
						}
						if status == 529 && !policy {
							require.Equal(t, []int64{shadowID}, repo.overloadedIDs)
							require.NotNil(t, accounts[1].OverloadUntil)
						} else {
							require.Empty(t, repo.overloadedIDs)
							require.Nil(t, accounts[1].OverloadUntil)
						}
						require.Nil(t, accounts[0].OverloadUntil)
						require.Equal(t, status, c.GetInt(service.OpsUpstreamStatusCodeKey))
						require.True(t, service.IsResponseCommitted(c))
						require.NotEmpty(t, w.Body.String())
						if committed {
							streamErrors := service.GetOpsStreamErrors(c)
							require.Len(t, streamErrors, 1)
							require.Equal(t, wantStatus, streamErrors[0].IntendedStatus)
							require.Equal(t, status, streamErrors[0].UpstreamStatus)
							require.True(t, streamErrors[0].CountTowardsSLA)
							if ingress != "chat" {
								parsed, ok := parseOpsSSEFailure(w.Body.Bytes())
								require.True(t, ok)
								require.Equal(t, wantStatus, inferStreamFailureStatus(c, parsed), "SSE carries the policy-mapped client status; Ops retains the original upstream status")
							}
						}
						for _, success := range []string{"[DONE]", "response.completed", "message_stop", "finish_reason"} {
							require.NotContains(t, w.Body.String(), success)
						}
						var payloadOut map[string]any
						if committed {
							require.Equal(t, http.StatusOK, w.Code)
							require.Contains(t, w.Result().Header.Get("Content-Type"), "text/event-stream")
							require.True(t, w.Flushed)
							frames := 0
							for _, frame := range strings.Split(w.Body.String(), "\n\n") {
								if strings.TrimSpace(frame) == "" || strings.HasPrefix(frame, ":") {
									continue
								}
								data := ""
								for _, line := range strings.Split(frame, "\n") {
									if strings.HasPrefix(line, "data: ") {
										data = strings.TrimPrefix(line, "data: ")
									}
								}
								require.NotEmpty(t, data, "must be an SSE event, not bare JSON: %s", frame)
								require.NoError(t, json.Unmarshal([]byte(data), &payloadOut))
								frames++
								if ingress == "responses" {
									require.Contains(t, frame, "event: response.failed\n")
									require.Equal(t, "response.failed", payloadOut["type"])
									require.Equal(t, "failed", payloadOut["response"].(map[string]any)["status"])
								} else if ingress == "messages" {
									require.Contains(t, frame, "event: error\n")
									require.Equal(t, "error", payloadOut["type"])
								}
							}
							require.Equal(t, 1, frames, "one error, no fallback duplication")
						} else {
							require.Equal(t, wantStatus, w.Code, w.Body.String())
							require.Contains(t, w.Result().Header.Get("Content-Type"), "application/json")
							require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payloadOut))
						}
						errorOut := payloadOut
						if committed && ingress == "responses" {
							errorOut = payloadOut["response"].(map[string]any)["error"].(map[string]any)
						} else {
							errorOut = payloadOut["error"].(map[string]any)
						}
						if policy {
							require.Equal(t, "policy denied", errorOut["message"])
						} else {
							message := "422: Invalid request body."
							if status == 429 {
								message = "Too many requests."
							}
							require.Contains(t, errorOut["message"], message)
							require.Contains(t, errorOut["message"], "[redacted]")
						}
						if status == 400 || status == 422 {
							require.Equal(t, "server_error", errorOut["type"])
							if status == 422 {
								require.Nil(t, errorOut["code"])
								require.Nil(t, errorOut["param"])
							} else {
								require.Equal(t, "invalid_body", errorOut["code"])
								require.Equal(t, "input", errorOut["param"])
							}
						}
						if status == 429 && !policy {
							require.Equal(t, "rate_limit_exceeded", errorOut["code"])
						}
						for _, key := range []string{"cause", "rawbody", "input"} {
							require.NotContains(t, errorOut, key)
						}
						for _, header := range []string{"Set-Cookie", "Authorization", "Connection", "X-Hop-Secret"} {
							require.Empty(t, w.Header().Get(header))
						}
						if !policy && !committed {
							require.Equal(t, "handler-request", w.Header().Get("X-Request-Id"))
						}
						for _, private := range []string{"EXCEL_HANDLER_PRIVATE_SENTINEL", "excel2api.probe.", "private.invalid"} {
							require.NotContains(t, w.Body.String(), private)
						}
						if scenario.quotaReset && ingress == "responses" && !stream && !committed {
							assertExcelHTTPShadowCooldownIsolation(t, repo, cfg, upstream, usageRepo, billingRepo, user, groupID)
						}
					})
				}
			}
		}
	}
}
