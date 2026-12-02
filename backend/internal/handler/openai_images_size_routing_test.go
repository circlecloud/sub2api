//go:build unit

package handler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

type openAIImagesSizeRoutingAccountRepo struct {
	openAIImagesFailoverAccountRepo
}

func (r openAIImagesSizeRoutingAccountRepo) ListModelAvailabilityCandidates(_ context.Context, _ *int64, platforms []string, _ bool) ([]service.Account, error) {
	var out []service.Account
	for _, platform := range platforms {
		out = append(out, r.accountsForPlatform(platform)...)
	}
	return out, nil
}

func newOpenAIImagesSizeRoutingTestHandler(t *testing.T, accounts []service.Account, upstream service.HTTPUpstream) *OpenAIGatewayHandler {
	t.Helper()
	return newOpenAIImagesSizeRoutingTestHandlerWithRepo(t, openAIImagesSizeRoutingAccountRepo{openAIImagesFailoverAccountRepo{accounts: accounts}}, upstream)
}

func newOpenAIImagesSizeRoutingTestHandlerWithRepo(t *testing.T, repo service.AccountRepository, upstream service.HTTPUpstream, caches ...*concurrencyCacheMock) *OpenAIGatewayHandler {
	t.Helper()
	cfg := &config.Config{RunMode: config.RunModeSimple}
	cache := newOpenAIImageSlotTestConcurrencyCache()
	if len(caches) > 0 {
		cache = caches[0]
	}
	concurrencyService := service.NewConcurrencyService(cache)
	billingService := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billingService.Stop)
	gatewayService := service.NewOpenAIGatewayService(
		repo,
		nil, nil, nil, nil, nil, nil,
		cfg,
		nil, concurrencyService, service.NewBillingService(cfg, nil), nil, billingService,
		upstream,
		&service.DeferredService{}, nil, nil, nil, nil,
	)
	handler := NewOpenAIGatewayHandler(
		gatewayService,
		concurrencyService,
		billingService,
		service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg),
		nil, nil, nil, nil,
		cfg,
	)
	handler.maxAccountSwitches = 10
	return handler
}

func serveOpenAIImagesSizeRoutingRequest(handler *OpenAIGatewayHandler, groupID int64, body string) (*httptest.ResponseRecorder, *gin.Context) {
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		ID:      99,
		GroupID: &groupID,
		Group:   &service.Group{ID: groupID, AllowImageGeneration: true},
		User:    &service.User{ID: 100},
	})
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 100, Concurrency: 0})
	handler.Images(c)
	return rec, c
}

func newOpenAIImagesSizeRoutingAccount(id int64, tiers ...any) service.Account {
	return service.Account{
		ID:          id,
		Name:        fmt.Sprintf("image-size-account-%d", id),
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeOAuth,
		Status:      service.StatusActive,
		Schedulable: true,
		Priority:    int(id),
		Credentials: map[string]any{"access_token": fmt.Sprintf("token-%d", id), "plan_type": "plus"},
		Extra:       map[string]any{service.AccountExtraOpenAIImageSizeTiers: tiers},
	}
}

func TestOpenAIGatewayHandlerImages_SizeTierMissingFromGroupReturns400(t *testing.T) {
	gin.SetMode(gin.TestMode)
	upstream := &openAIImagesFailoverHTTPUpstream{}
	handler := newOpenAIImagesSizeRoutingTestHandler(t, []service.Account{
		newOpenAIImagesSizeRoutingAccount(1, "1K", "2K"),
	}, upstream)

	rec, c := serveOpenAIImagesSizeRoutingRequest(handler, 3140, `{"model":"gpt-image-2","prompt":"draw a cat","size":"3840x2160"}`)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Equal(t, "invalid_request_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").String())
	require.Contains(t, gjson.GetBytes(rec.Body.Bytes(), "error.message").String(), "4K")
	require.Empty(t, upstream.calls())
	reason, _ := c.Get(service.OpsClientBusinessLimitedReasonKey)
	require.Equal(t, service.OpsClientBusinessLimitedReasonLocalModelConfiguration, reason)
}

func TestOpenAIGatewayHandlerImages_SizeTierRoutesToAllowedAccounts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	upstream := &openAIImagesFailoverHTTPUpstream{}
	handler := newOpenAIImagesSizeRoutingTestHandler(t, []service.Account{
		newOpenAIImagesSizeRoutingAccount(1, "1K", "2K"),
		newOpenAIImagesSizeRoutingAccount(2, "4K"),
		newOpenAIImagesSizeRoutingAccount(3, "4K"),
	}, upstream)

	rec, _ := serveOpenAIImagesSizeRoutingRequest(handler, 3141, `{"model":"gpt-image-1","prompt":"draw a cat","size":"2880x2880"}`)

	require.Equal(t, http.StatusBadGateway, rec.Code, "the stub upstream fails every attempt")
	require.Equal(t, []int64{2, 3}, upstream.calls(), "4K requests fail over only across 4K accounts")
}

func serveOpenAIResponsesSizeRoutingRequest(handler *OpenAIGatewayHandler, groupID int64, body string) (*httptest.ResponseRecorder, *gin.Context) {
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		ID:      99,
		GroupID: &groupID,
		Group:   &service.Group{ID: groupID, Platform: service.PlatformOpenAI, AllowImageGeneration: true},
		User:    &service.User{ID: 100},
	})
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 100, Concurrency: 0})
	handler.Responses(c)
	return rec, c
}

func TestOpenAIGatewayHandlerResponses_ImageToolSizeTierMissingFromGroupReturns400(t *testing.T) {
	gin.SetMode(gin.TestMode)
	upstream := &openAIImagesFailoverHTTPUpstream{}
	handler := newOpenAIImagesSizeRoutingTestHandler(t, []service.Account{
		newOpenAIImagesSizeRoutingAccount(1, "1K", "2K"),
	}, upstream)

	rec, _ := serveOpenAIResponsesSizeRoutingRequest(handler, 3142, `{"model":"gpt-5.4","stream":false,"input":"draw a cat","tools":[{"type":"image_generation","size":"3840x2160"}]}`)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Equal(t, "invalid_request_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").String())
	require.Contains(t, gjson.GetBytes(rec.Body.Bytes(), "error.message").String(), "4K")
	require.Empty(t, upstream.calls())
}

func TestOpenAIGatewayHandlerResponses_TextRequestIgnoresImageSizeTiers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	upstream := &openAIImagesFailoverHTTPUpstream{}
	handler := newOpenAIImagesSizeRoutingTestHandler(t, []service.Account{
		newOpenAIImagesSizeRoutingAccount(1, "4K"),
	}, upstream)

	_, _ = serveOpenAIResponsesSizeRoutingRequest(handler, 3143, `{"model":"gpt-5.4","stream":false,"input":"hello","size":"1024x1024"}`)

	require.NotEmpty(t, upstream.calls())
	require.Equal(t, int64(1), upstream.calls()[0])
}

type openAIImagesSizeSessionCache struct {
	*openAIHandlerMutableStickyCache
	service.OpenAIImagePreuploadStore
	admissions   []int64
	result       service.OpenAISessionAdmission
	admissionErr error
	countErrors  map[int64]error
	onAdmit      func(int64)
}

func (s *openAIImagesSizeSessionCache) GetOpenAISession(ctx context.Context, groupID int64, sessionHash string) (int64, error) {
	return s.GetSessionAccountID(ctx, groupID, sessionHash)
}

func (s *openAIImagesSizeSessionCache) CountOpenAISessions(_ context.Context, accountID int64) (int64, error) {
	return 0, s.countErrors[accountID]
}

func (s *openAIImagesSizeSessionCache) AdmitOpenAISession(_ context.Context, _ int64, _ string, accountID, _, _ int64, _, _ int) (service.OpenAISessionAdmission, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.admissions = append(s.admissions, accountID)
	if s.onAdmit != nil {
		s.onAdmit(accountID)
	}
	if s.admissionErr != nil || s.result != service.OpenAISessionAdmitted {
		return s.result, s.admissionErr
	}
	s.accountID = accountID
	return service.OpenAISessionAdmitted, nil
}

func (s *openAIImagesSizeSessionCache) DeleteOpenAISession(_ context.Context, _ int64, _ string, accountID int64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.accountID != accountID {
		return false, nil
	}
	s.accountID = 0
	return true, nil
}

func TestOpenAIGatewayHandlerImages_SizeSpilloverSessionAdmission(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const pngBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aD1sAAAAASUVORK5CYII="
	for _, endpoint := range []string{"images", "responses"} {
		for _, tc := range []struct {
			name, mode string
			initial    int64
			forced     bool
			queued     bool
			result     service.OpenAISessionAdmission
			admitErr   error
			countErr   error
		}{
			{name: "default_unbound", mode: service.OpenAISchedulingDefault},
			{name: "default_bound", mode: service.OpenAISchedulingDefault, initial: 1},
			{name: "lru_unbound", mode: service.OpenAISchedulingLRU},
			{name: "lru_bound", mode: service.OpenAISchedulingLRU, initial: 1},
			{name: "lru_all_queued", mode: service.OpenAISchedulingLRU, queued: true},
			{name: "lru_capacity_full", mode: service.OpenAISchedulingLRU, result: service.OpenAISessionCapacityFull},
			{name: "lru_admission_error", mode: service.OpenAISchedulingLRU, admitErr: errors.New("session admission unavailable")},
			{name: "lru_count_error", mode: service.OpenAISchedulingLRU, countErr: errors.New("session count unavailable")},
			{name: "default_forced_preupload_unbound", mode: service.OpenAISchedulingDefault, forced: true},
			{name: "default_forced_preupload_bound", mode: service.OpenAISchedulingDefault, initial: 1, forced: true},
			{name: "lru_forced_preupload_unbound", mode: service.OpenAISchedulingLRU, forced: true},
			{name: "lru_forced_preupload_bound", mode: service.OpenAISchedulingLRU, initial: 1, forced: true},
			{name: "lru_forced_preupload_capacity", mode: service.OpenAISchedulingLRU, forced: true, result: service.OpenAISessionCapacityFull},
			{name: "lru_forced_preupload_cache_error", mode: service.OpenAISchedulingLRU, forced: true, admitErr: errors.New("ordinary session cache unavailable"), countErr: errors.New("ordinary session count unavailable")},
		} {
			if endpoint == "responses" && tc.forced {
				continue
			}
			t.Run(endpoint+"/"+tc.name, func(t *testing.T) {
				cfg := &config.Config{RunMode: config.RunModeSimple}
				cfg.Gateway.Scheduling.LoadBatchEnabled = true
				cfg.Gateway.Scheduling.StickySessionMaxWaiting = 1
				cfg.Gateway.Scheduling.FallbackMaxWaiting = 1
				settings := service.NewSettingService(&contentModerationHandlerSettingRepo{values: map[string]string{}}, cfg)
				original, err := settings.GetAllSettings(context.Background())
				require.NoError(t, err)
				updated := *original
				updated.OpenAISchedulingMode = tc.mode
				updated.OpenAIStickySessionCapacityRatio = 1.5
				updated.OpenAIStickySessionTTLSeconds = 3600
				updated.OpenAIStickySessionRenewalSeconds = 3600
				updated.OpenAIStickySessionNoSlotAction = service.OpenAIStickySessionNoSlotActionWait
				require.NoError(t, settings.UpdateOpenAISettings(context.Background(), &updated))
				t.Cleanup(func() {
					restore := service.NewSettingService(&contentModerationHandlerSettingRepo{values: map[string]string{}}, cfg)
					require.NoError(t, restore.UpdateOpenAISettings(context.Background(), original))
				})
				cache := &openAIImagesSizeSessionCache{
					openAIHandlerMutableStickyCache: &openAIHandlerMutableStickyCache{
						openAIHandlerStickyCacheStub: &openAIHandlerStickyCacheStub{}, accountID: tc.initial,
					},
					result: tc.result, admissionErr: tc.admitErr, countErrors: map[int64]error{2: tc.countErr},
				}
				var slotMu sync.Mutex
				slotAcquired := map[int64]bool{}
				slots := &concurrencyCacheMock{
					acquireUserSlotFn: func(context.Context, int64, int, string) (bool, error) { return true, nil },
					acquireAccountSlotFn: func(_ context.Context, id int64, _ int, _ string) (bool, error) {
						acquired := id == 2 && !tc.queued
						slotMu.Lock()
						slotAcquired[id] = acquired
						slotMu.Unlock()
						return acquired, nil
					},
					incrementAccountWaitCountFn: func(context.Context, int64, int) (bool, error) { return false, nil },
					getAccountWaitingCountFn:    func(context.Context, int64) (int, error) { return 1, nil },
					getAccountsLoadBatchFn: func(_ context.Context, accounts []service.AccountWithConcurrency) (map[int64]*service.AccountLoadInfo, error) {
						loads := make(map[int64]*service.AccountLoadInfo, len(accounts))
						for _, account := range accounts {
							load := &service.AccountLoadInfo{AccountID: account.ID}
							if account.ID == 1 || tc.queued {
								load.CurrentConcurrency, load.LoadRate, load.WaitingCount = 1, 100, 1
							}
							loads[account.ID] = load
						}
						return loads, nil
					},
				}
				cache.onAdmit = func(id int64) {
					slotMu.Lock()
					defer slotMu.Unlock()
					require.True(t, slotAcquired[id], "session admission follows a real account slot")
				}
				concurrency := service.NewConcurrencyService(slots)
				billing := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg)
				t.Cleanup(billing.Stop)
				groupID := int64(3144)
				accounts := []service.Account{
					{ID: 1, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, GroupIDs: []int64{groupID}, Credentials: map[string]any{"api_key": "sk-size-1"}},
					{ID: 2, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Concurrency: 1, Priority: 10, GroupIDs: []int64{groupID}, Credentials: map[string]any{"api_key": "sk-size-2"}, Extra: map[string]any{service.AccountExtraOpenAIImageSizeTiers: []any{"4K"}}},
				}
				if tc.forced {
					accounts[1] = newOpenAIImagesPreuploadBackendAccount(2, groupID, true)
					// Stop backend forwarding at token lookup after real slot admission.
					delete(accounts[1].Credentials, "access_token")
					store := newOpenAIImagesPreuploadMemoryCache()
					store.files["imgref_size_pinned"] = service.OpenAIImagePreuploadFile{
						RefID: "imgref_size_pinned", Owner: "user:100", Account: "2", UpstreamFileID: "file-size-pinned",
						Status: service.OpenAIImagePreuploadStatusReady, Expires: time.Now().Add(time.Hour),
						Metadata: map[string]any{"mime_type": "image/png", "width": 1, "height": 1, "size_bytes": 64},
					}
					cache.OpenAIImagePreuploadStore = store
				}
				upstream := &openAIHandlerHTTPUpstreamStub{
					statusCode: http.StatusOK, headers: http.Header{"Content-Type": {"application/json"}},
					body: `{"id":"resp_image_size","object":"response","model":"gpt-image-2","output":[{"type":"image_generation_call","result":"` + pngBase64 + `","output_format":"png"}],"data":[{"b64_json":"` + pngBase64 + `"}],"usage":{"input_tokens":1,"output_tokens":1}}`,
				}
				gateway := service.NewOpenAIGatewayService(openAIImagesSizeRoutingAccountRepo{openAIImagesFailoverAccountRepo{accounts: accounts}}, nil, nil, nil, nil, nil, cache, cfg, nil, concurrency, service.NewBillingService(cfg, nil), nil, billing, upstream, &service.DeferredService{}, nil, nil, nil, nil, settings)
				handler := NewOpenAIGatewayHandler(gateway, nil, concurrency, billing, &service.APIKeyService{}, nil, nil, nil, nil, cfg)
				handler.maxAccountSwitches = 2
				body, path := `{"model":"gpt-image-2","prompt":"draw","size":"auto"}`, "/v1/images/generations"
				if endpoint == "responses" {
					body, path = `{"model":"gpt-5.4","input":"draw","stream":false,"tools":[{"type":"image_generation","size":"auto"}]}`, "/v1/responses"
				} else if tc.forced {
					body, path = `{"model":"gpt-image-2","prompt":"edit","image":"sub2api-image-ref://imgref_size_pinned"}`, "/v1/images/edits"
				}
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(http.MethodPost, path, bytes.NewReader([]byte(body)))
				c.Request.Header.Set("Content-Type", "application/json")
				c.Request.Header.Set("session_id", "image-size-admission")
				c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{ID: 99, GroupID: &groupID, Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, AllowImageGeneration: true}, User: &service.User{ID: 100}})
				c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 100, Concurrency: 1})
				if endpoint == "responses" {
					handler.Responses(c)
				} else {
					handler.Images(c)
				}
				if tc.forced {
					require.True(t, slotAcquired[2], recorder.Body.String())
					require.GreaterOrEqual(t, recorder.Code, 400, recorder.Body.String())
					require.Equal(t, tc.initial, cache.accountID, "preupload ownership does not create or move an ordinary session")
					require.Empty(t, cache.admissions)
					return
				}
				rejected := tc.queued || tc.result != service.OpenAISessionAdmitted || tc.admitErr != nil || tc.countErr != nil
				if rejected {
					require.GreaterOrEqual(t, recorder.Code, 400, recorder.Body.String())
					require.Empty(t, upstream.accountIDs)
					require.Zero(t, cache.accountID)
					if tc.queued || tc.countErr != nil {
						require.Empty(t, cache.admissions, "queued or failed capacity checks do not admit sessions")
					} else {
						require.Equal(t, []int64{2}, cache.admissions)
					}
					return
				}
				require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
				require.Equal(t, []int64{2}, upstream.accountIDs)
				if tc.initial > 0 {
					require.Equal(t, tc.initial, cache.accountID, "post-slot admission keeps the live original binding")
					require.Empty(t, cache.admissions)
				} else {
					require.Equal(t, int64(2), cache.accountID)
					if tc.mode != service.OpenAISchedulingDefault {
						require.Equal(t, []int64{2}, cache.admissions)
					}
				}
			})
		}
	}
}

func TestOpenAIImageHTTPSizeRouting_EntrypointsKeepOriginalSize(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name, path, body string
		chatOnly         bool
		async            bool
	}{
		{"images shorthand", "/v1/images/generations", `{"model":"gpt-image-2","prompt":"draw","size":"4k"}`, false, false},
		{"responses image model", "/v1/responses", `{"model":"gpt-image-2","input":"draw","size":"3840x2160"}`, false, false},
		{"chat image model", "/v1/chat/completions", `{"model":"gpt-image-2","messages":[{"role":"user","content":"draw"}],"size":"3840x2160"}`, false, false},
		{"chat image passthrough", "/v1/chat/completions", `{"model":"gpt-image-2","messages":[{"role":"user","content":"draw"}],"size":"3840x2160"}`, true, false},
		{"chat native tool", "/v1/chat/completions", `{"model":"gpt-5.4","messages":[{"role":"user","content":"draw"}],"tools":[{"type":"image_generation","size":"3840x2160"}]}`, true, false},
		{"async images shorthand", "/v1/images/generations/async", `{"model":"gpt-image-2","prompt":"draw","size":"4k"}`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const groupID = int64(3145)
			account := newOpenAIResponsesNativeAndImagesAPIKeyAccount(1, groupID, []any{"chat_completions", "images_generations"})
			delete(account.Credentials, "model_mapping")
			account.Extra = map[string]any{
				service.AccountExtraOpenAIImageSizeTiers: []any{"1K"},
				openai_compat.ExtraKeyResponsesMode:      string(openai_compat.ResponsesSupportModeForceResponses),
			}
			if tc.chatOnly {
				account.Extra[openai_compat.ExtraKeyResponsesMode] = string(openai_compat.ResponsesSupportModeForceChatCompletions)
			}
			upstream := &openAIHandlerHTTPUpstreamStub{}
			h := newOpenAIImagesSizeRoutingTestHandler(t, []service.Account{account}, upstream)
			w, c := newOpenAIImagesHandlerTestContext(groupID, tc.path, tc.body)
			key, _ := middleware2.GetAPIKeyFromContext(c)
			key.Group.Platform = service.PlatformOpenAI
			if tc.async {
				taskCtx, recorder, cancel, err := newAsyncImageContext(c, []byte(tc.body), time.Minute)
				require.NoError(t, err)
				defer cancel()
				(&AsyncImageHandler{openAI: h}).executeWithGateway(service.PlatformOpenAI, taskCtx)
				w, c = recorder, taskCtx
			} else if tc.path == "/v1/responses" {
				h.Responses(c)
			} else if tc.path == "/v1/chat/completions" {
				h.ChatCompletions(c)
			} else {
				h.Images(c)
			}
			require.Empty(t, upstream.requests, "a configured size rejection must precede every upstream side effect; response=%s", w.Body.String())
			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			plan := service.OpenAIImageRoutePlan{Upstream: service.OpenAIImageProtocolResponses}
			require.True(t, service.IsOpenAIImageSizePolicyRejection(service.ValidateOpenAIImageSizeForAccount(c.Request.Context(), &account, nil, plan)), "the entrypoint must retain the original 4K requirement")
		})
	}
}

type openAIImageHTTPAdmissionSnapshotRepo struct {
	openAIImagesSizeRoutingAccountRepo
	latest *service.Account
	reads  int
}

func (r *openAIImageHTTPAdmissionSnapshotRepo) GetByID(context.Context, int64) (*service.Account, error) {
	r.reads++
	copy := *r.latest
	return &copy, nil
}

func TestOpenAIImageHTTPSizeAdmission_RechecksOneSnapshotAndReleasesRejectedSlot(t *testing.T) {
	gin.SetMode(gin.TestMode)
	account := newOpenAIResponsesNativeAndImagesAPIKeyAccount(1, 3146, []any{"chat_completions", "images_generations"})
	delete(account.Credentials, "model_mapping")
	account.Extra = map[string]any{service.AccountExtraOpenAIImageSizeTiers: []any{"4K"}}
	latest := account
	latest.Extra = map[string]any{service.AccountExtraOpenAIImageSizeTiers: []any{"1K"}}
	repo := &openAIImageHTTPAdmissionSnapshotRepo{latest: &latest}
	h := newOpenAIImagesSizeRoutingTestHandlerWithRepo(t, repo, nil)
	body := []byte(`{"model":"gpt-image-2","input":"draw","size":"3840x2160"}`)
	task, err := service.ParseOpenAIResponsesImageTask(body)
	require.NoError(t, err)
	plan, err := service.PlanOpenAIImageRoute(service.OpenAIImageRoutePlanInput{Task: task, Account: &account})
	require.NoError(t, err)
	_, c := newOpenAIImagesHandlerTestContext(3146, "/v1/responses", string(body))
	ctx := service.WithOpenAIImageRequestRetryState(c.Request.Context())
	ctx = service.WithOpenAIImageHTTPSizeAdmission(service.PrepareOpenAIImageSizeRouting(ctx, task))
	c.Request = c.Request.WithContext(ctx)
	released := 0
	selection := &service.AccountSelectionResult{Account: &account, Acquired: true, ReleaseFunc: func() { released++ }}
	started := false
	release, status, err := h.acquireResponsesAccountSlotWithDecisionOptions(c, nil, "", selection, service.OpenAIAccountScheduleDecision{}, false, &started, zap.NewNop(), openAIAccountSlotAcquireOptions{
		validateAccountAdmission: true,
		imageAdmissionTask:       task,
		imageAdmissionPlan:       &plan,
	})
	require.Nil(t, release)
	require.Equal(t, openAIAccountSlotAcquireRetrySelection, status)
	require.True(t, service.IsOpenAIImageSizePolicyRejection(err), "%v", err)
	require.Equal(t, 1, released)
	require.Equal(t, 1, repo.reads, "health, credits, profit and size checks share one authoritative account snapshot")
	require.Equal(t, ctx, service.WithOpenAIImageRequestRetryState(c.Request.Context()))
}

type openAIImageHTTPChangedSizeRepo struct {
	openAIImagesSizeRoutingAccountRepo
	changed        service.Account
	admissionReads int
	onAdmission    func()
}

func (r *openAIImageHTTPChangedSizeRepo) GetByID(ctx context.Context, id int64) (*service.Account, error) {
	if id == r.changed.ID {
		// The selector may hydrate candidates after acquiring a slot. Change the
		// policy only after its recorded selection, at HTTP terminal admission.
		if diagnostics := service.OpenAIImageSchedulingDiagnosticSnapshot(ctx); diagnostics != nil {
			for _, attempt := range diagnostics.Attempts {
				if attempt.AccountID == id && attempt.Outcome == "selected" {
					if r.admissionReads == 0 && r.onAdmission != nil {
						r.onAdmission()
					}
					r.admissionReads++
					copy := r.changed
					return &copy, nil
				}
			}
		}
	}
	return r.openAIImagesSizeRoutingAccountRepo.GetByID(ctx, id)
}

func TestOpenAIImageHTTPSizeAdmission_BudgetExhaustionDoesNotClassifyOneAccountAsPoolRejection(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name, path, body string
		chatOnly         bool
	}{
		{"images", "/v1/images/generations", `{"model":"gpt-image-2","prompt":"draw","size":"3840x2160"}`, false},
		{"responses image", "/v1/responses", `{"model":"gpt-image-2","input":"draw","size":"3840x2160"}`, false},
		{"chat image", "/v1/chat/completions", `{"model":"gpt-image-2","messages":[{"role":"user","content":"draw"}],"size":"3840x2160"}`, false},
		{"chat image passthrough", "/v1/chat/completions", `{"model":"gpt-image-2","messages":[{"role":"user","content":"draw"}],"size":"3840x2160"}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const groupID = int64(3147)
			first := newOpenAIResponsesNativeAndImagesAPIKeyAccount(1, groupID, []any{"chat_completions", "images_generations"})
			delete(first.Credentials, "model_mapping")
			first.Extra = map[string]any{
				service.AccountExtraOpenAIImageSizeTiers: []any{"4K"},
				openai_compat.ExtraKeyResponsesMode:      string(openai_compat.ResponsesSupportModeForceResponses),
			}
			if tc.chatOnly {
				first.Extra[openai_compat.ExtraKeyResponsesMode] = string(openai_compat.ResponsesSupportModeForceChatCompletions)
			}
			second := first
			second.ID, second.Priority = 2, 10
			changed := first
			changed.Extra = map[string]any{
				service.AccountExtraOpenAIImageSizeTiers: []any{"1K"},
				openai_compat.ExtraKeyResponsesMode:      first.Extra[openai_compat.ExtraKeyResponsesMode],
			}
			repo := &openAIImageHTTPChangedSizeRepo{
				openAIImagesSizeRoutingAccountRepo: openAIImagesSizeRoutingAccountRepo{openAIImagesFailoverAccountRepo{accounts: []service.Account{first, second}}},
				changed:                            changed,
			}
			var acquiredIDs []int64
			var acquiresBeforeAdmission int
			var releasesBeforeAdmission int32
			cache := newOpenAIImageSlotTestConcurrencyCache()
			cache.acquireAccountSlotFn = func(_ context.Context, id int64, _ int, _ string) (bool, error) {
				acquiredIDs = append(acquiredIDs, id)
				return true, nil
			}
			repo.onAdmission = func() {
				acquiresBeforeAdmission = len(acquiredIDs)
				releasesBeforeAdmission = cache.releaseAccountCalled
			}
			upstream := &openAIHandlerHTTPUpstreamStub{}
			h := newOpenAIImagesSizeRoutingTestHandlerWithRepo(t, repo, upstream, cache)
			h.maxAccountSwitches = 0
			w, c := newOpenAIImagesHandlerTestContext(groupID, tc.path, tc.body)
			key, _ := middleware2.GetAPIKeyFromContext(c)
			key.Group.Platform = service.PlatformOpenAI

			if tc.path == "/v1/responses" {
				h.Responses(c)
			} else if tc.path == "/v1/chat/completions" {
				h.ChatCompletions(c)
			} else {
				h.Images(c)
			}

			require.Empty(t, upstream.requests, w.Body.String())
			require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
			require.Equal(t, "api_error", gjson.GetBytes(w.Body.Bytes(), "error.type").String())
			require.Equal(t, 1, repo.admissionReads, "the changed policy is first observed by terminal HTTP admission")
			require.Positive(t, acquiresBeforeAdmission)
			require.Equal(t, first.ID, acquiredIDs[acquiresBeforeAdmission-1])
			require.Equal(t, acquiresBeforeAdmission-1, int(releasesBeforeAdmission), "all preselection probes are released except the selected slot")
			require.Len(t, acquiredIDs, acquiresBeforeAdmission, "exhausted handler retry budget starts no new selection after terminal admission")
			require.Equal(t, releasesBeforeAdmission+1, cache.releaseAccountCalled, "terminal rejection releases the selected slot exactly once")
			plan := service.OpenAIImageRoutePlan{Upstream: service.OpenAIImageProtocolResponses}
			require.True(t, service.IsOpenAIImageSizePolicyRejection(service.ValidateOpenAIImageSizeForAccount(c.Request.Context(), &changed, nil, plan)))
			require.NoError(t, service.ValidateOpenAIImageSizeForAccount(c.Request.Context(), &second, nil, plan), "a second 4K account still proves the request is pool-compatible")
		})
	}
}

func TestOpenAIResponsesImageSizeRouting_InvalidSizeReturns400(t *testing.T) {
	gin.SetMode(gin.TestMode)
	account := newOpenAIResponsesNativeAndImagesAPIKeyAccount(1, 1, []any{"chat_completions", "images_generations"})
	delete(account.Credentials, "model_mapping")
	upstream := &openAIHandlerHTTPUpstreamStub{}
	h := newOpenAIImagesSizeRoutingTestHandler(t, []service.Account{account}, upstream)
	w, c := newOpenAIImagesHandlerTestContext(1, "/v1/responses", `{"model":"gpt-image-2","input":"draw","size":"unsupported-size"}`)
	key, _ := middleware2.GetAPIKeyFromContext(c)
	key.Group.Platform = service.PlatformOpenAI

	h.Responses(c)

	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Equal(t, "invalid_request_error", gjson.GetBytes(w.Body.Bytes(), "error.type").String())
	require.Contains(t, gjson.GetBytes(w.Body.Bytes(), "error.message").String(), "unsupported-size")
	require.Empty(t, upstream.requests)
}

func TestOpenAIResponsesImageSizeRouting_ChannelAliasPreparesBeforeDedicatedRoute(t *testing.T) {
	gin.SetMode(gin.TestMode)
	channelService := service.NewChannelService(openAIHandlerChannelRepoStub{
		channels:       []service.Channel{{ID: 1, Name: "image channel", Status: service.StatusActive, GroupIDs: []int64{1}, ModelMapping: map[string]map[string]string{service.PlatformOpenAI: {"image-alias": "gpt-image-2"}}}},
		groupPlatforms: map[int64]string{1: service.PlatformOpenAI},
	}, nil, nil, nil, nil)
	account := newOpenAIResponsesNativeAndImagesAPIKeyAccount(1, 1, []any{"chat_completions", "images_generations"})
	delete(account.Credentials, "model_mapping")
	account.Extra = map[string]any{service.AccountExtraOpenAIImageSizeTiers: []any{"1K"}}
	upstream := &openAIHandlerHTTPUpstreamStub{}
	h := newOpenAIHandlerForEndpointCapabilityTestWithOptionalDeps(t, []service.Account{account}, &config.Config{RunMode: config.RunModeSimple}, upstream, nil, channelService)
	w, c := newOpenAIImagesHandlerTestContext(1, "/v1/responses", `{"model":"image-alias","input":"draw","size":"3840x2160"}`)
	key, _ := middleware2.GetAPIKeyFromContext(c)
	key.Group.Platform = service.PlatformOpenAI

	h.Responses(c)

	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Equal(t, "invalid_request_error", gjson.GetBytes(w.Body.Bytes(), "error.type").String())
	require.Contains(t, gjson.GetBytes(w.Body.Bytes(), "error.message").String(), "4K")
	require.Empty(t, upstream.requests)
	require.True(t, service.IsOpenAIImageSizePolicyRejection(service.ValidateOpenAIImageSizeForAccount(c.Request.Context(), &account, nil, service.OpenAIImageRoutePlan{Upstream: service.OpenAIImageProtocolResponses})))
}

func TestOpenAIResponsesImageSizeRouting_StrippedToolsClearStateAndKeepRequestBookkeeping(t *testing.T) {
	gin.SetMode(gin.TestMode)
	account := newOpenAIResponsesNativeAndImagesAPIKeyAccount(1, 1, []any{"chat_completions", "images_generations"})
	delete(account.Credentials, "model_mapping")
	account.Extra = map[string]any{
		service.AccountExtraOpenAIImageSizeTiers: []any{"1K"},
		openai_compat.ExtraKeyResponsesMode:      string(openai_compat.ResponsesSupportModeForceResponses),
	}
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers:    http.Header{"Content-Type": {"application/json"}},
		body:       `{"id":"resp_text","object":"response","model":"gpt-5.4","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hello"}]}],"usage":{"input_tokens":1,"output_tokens":1}}`,
	}
	h := newOpenAIImagesSizeRoutingTestHandler(t, []service.Account{account}, upstream)
	w, c := newOpenAIImagesHandlerTestContext(1, "/v1/responses", `{"model":"gpt-5.4","input":"hello","tools":[{"type":"image_generation","size":"3840x2160"}]}`)
	key, _ := middleware2.GetAPIKeyFromContext(c)
	key.Group.Platform, key.Group.AllowImageGeneration = service.PlatformOpenAI, false
	previousTask, err := service.ParseOpenAIResponsesImageTask([]byte(`{"model":"gpt-image-2","input":"draw","size":"3840x2160"}`))
	require.NoError(t, err)
	ctx := service.WithOpenAIImageRequestRetryState(service.WithOpenAIImageGenerationIntent(c.Request.Context()))
	ctx = service.WithOpenAIImageSchedulingDiagnostics(ctx, previousTask)
	ctx = service.WithOpenAIImageGenerationToolMode(ctx, service.OpenAIImageGenerationToolForced)
	ctx = service.WithOpenAIForcedImageToolTask(ctx, previousTask)
	ctx = service.WithOpenAIImageHTTPSizeAdmission(service.PrepareOpenAIImageSizeRouting(ctx, previousTask))
	c.Request = c.Request.WithContext(ctx)
	before := service.OpenAIImageSchedulingDiagnosticSnapshot(ctx)

	h.Responses(c)

	require.Len(t, upstream.requests, 1, w.Body.String())
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.False(t, gjson.GetBytes(upstream.lastBody, "tools.0").Exists())
	require.False(t, service.OpenAIImageGenerationToolForcedFromContext(c.Request.Context()))
	require.False(t, service.OpenAIImageGenerationIntentFromContext(c.Request.Context()))
	require.NoError(t, service.ValidateOpenAIImageSizeForAccount(c.Request.Context(), &account, nil, service.OpenAIImageRoutePlan{Upstream: service.OpenAIImageProtocolResponses}))
	require.Equal(t, before.Request, service.OpenAIImageSchedulingDiagnosticSnapshot(c.Request.Context()).Request)
	require.Equal(t, c.Request.Context(), service.WithOpenAIImageRequestRetryState(c.Request.Context()))
}
