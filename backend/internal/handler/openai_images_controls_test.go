package handler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestOpenAIGatewayHandlerImages_DisabledGroupRejectsBeforeScheduling(t *testing.T) {
	gin.SetMode(gin.TestMode)

	body := []byte(`{"model":"gpt-image-2","prompt":"draw","size":"1024x1024"}`)
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req
	groupID := int64(111)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		ID:      222,
		GroupID: &groupID,
		Group: &service.Group{
			ID:                   groupID,
			AllowImageGeneration: false,
		},
		User: &service.User{ID: 333},
	})
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 333, Concurrency: 1})

	h := &OpenAIGatewayHandler{
		gatewayService:      &service.OpenAIGatewayService{},
		billingCacheService: &service.BillingCacheService{},
		apiKeyService:       &service.APIKeyService{},
		concurrencyHelper:   &ConcurrencyHelper{concurrencyService: &service.ConcurrencyService{}},
	}

	h.Images(c)

	require.Equal(t, http.StatusForbidden, rec.Code)
	require.Equal(t, "permission_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").String())
	require.Contains(t, rec.Body.String(), service.ImageGenerationPermissionMessage())
}

func TestOpenAIGatewayHandlerImages_DisabledGroupRejectsEditsBeforeScheduling(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	require.NoError(t, writer.WriteField("model", "gpt-image-2"))
	require.NoError(t, writer.WriteField("prompt", "edit this image"))
	part, err := writer.CreateFormFile("image", "input.png")
	require.NoError(t, err)
	_, err = part.Write(newOpenAIImagesPreuploadPNG(t))
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(body.Bytes()))
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req
	groupID := int64(113)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		ID:      224,
		GroupID: &groupID,
		Group: &service.Group{
			ID:                   groupID,
			AllowImageGeneration: false,
		},
		User: &service.User{ID: 335},
	})
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 335, Concurrency: 1})

	h := &OpenAIGatewayHandler{
		gatewayService:      &service.OpenAIGatewayService{},
		billingCacheService: &service.BillingCacheService{},
		apiKeyService:       &service.APIKeyService{},
		concurrencyHelper:   &ConcurrencyHelper{concurrencyService: &service.ConcurrencyService{}},
	}

	h.Images(c)

	require.Equal(t, http.StatusForbidden, rec.Code)
	require.Equal(t, "permission_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").String())
	require.Contains(t, rec.Body.String(), service.ImageGenerationPermissionMessage())
}

func TestOpenAIGatewayHandlerImages_UserQueueFullTakesPrecedenceOverImageLimiter(t *testing.T) {
	gin.SetMode(gin.TestMode)

	body := []byte(`{"model":"gpt-image-2","prompt":"draw"}`)
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req
	groupID := int64(112)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		ID:      223,
		GroupID: &groupID,
		Group: &service.Group{
			ID:                   groupID,
			AllowImageGeneration: true,
		},
		User: &service.User{ID: 334},
	})
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 334, Concurrency: 1})

	cache := &helperConcurrencyCacheStub{userSeq: []bool{false}, waitQueueFull: true}
	cfg := &config.Config{}
	cfg.Gateway.ImageConcurrency.Enabled = true
	cfg.Gateway.ImageConcurrency.MaxConcurrentRequests = 1
	cfg.Gateway.ImageConcurrency.OverflowMode = config.ImageConcurrencyOverflowModeReject
	limiter := &imageConcurrencyLimiter{}
	imageRelease, imageAcquired := limiter.Acquire(context.Background(), true, 1, false, 0, 0)
	require.True(t, imageAcquired)
	defer imageRelease()

	h := &OpenAIGatewayHandler{
		gatewayService:      &service.OpenAIGatewayService{},
		billingCacheService: &service.BillingCacheService{},
		apiKeyService:       &service.APIKeyService{},
		concurrencyHelper:   NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, time.Second),
		imageLimiter:        limiter,
		cfg:                 cfg,
	}

	h.Images(c)

	require.Equal(t, http.StatusTooManyRequests, rec.Code)
	require.Contains(t, rec.Body.String(), "Too many pending requests")
	require.Contains(t, rec.Body.String(), "user wait queue full")
}

func openAIImageQualityPolicyRoutes(options string) []struct{ path, body string } {
	return []struct{ path, body string }{
		{"/v1/images/generations", `{"model":"gpt-image-2","prompt":"draw"` + options + `}`},
		{"/v1/chat/completions", `{"model":"gpt-image-2","messages":[{"role":"user","content":"draw"}]` + options + `}`},
		{"/v1/responses", `{"model":"gpt-image-2","input":"draw","tools":[{"type":"image_generation"}]` + options + `}`},
	}
}

func newOpenAIImageQualityPolicyUpstream(path string) (*openAIHandlerHTTPUpstreamStub, service.Account, string) {
	account := newOpenAIResponsesImagesFallbackAPIKeyAccount(1, 1, 0)
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers:    http.Header{"Content-Type": {"application/json"}},
		body:       `{"created":1710000000,"data":[{"b64_json":"aW1hZ2U=","output_format":"png"}],"usage":{"input_tokens":3,"output_tokens":4,"output_tokens_details":{"image_tokens":4}}}`,
	}
	qualityPath := "quality"
	if path == "/v1/chat/completions" {
		account = newOpenAIResponsesNativeAndImagesAPIKeyAccount(1, 1, []any{"chat_completions", "images_generations"})
		account.Extra = map[string]any{openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceResponses)}
		upstream.body = `{"id":"resp_quality","object":"response","model":"gpt-image-2","output":[{"type":"image_generation_call","result":"aW1hZ2U=","output_format":"png"}],"usage":{"input_tokens":3,"output_tokens":4,"output_tokens_details":{"image_tokens":4}}}`
		qualityPath = "tools.0.quality"
	}
	return upstream, account, qualityPath
}

func TestOpenAIImageQualityPolicy_EntrypointsForwardAndRecordSelectedQuality(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name, options, requested, quality string
		mappings                          []service.ReasoningEffortMapping
	}{
		{"explicit medium", `,"quality":"medium"`, "medium", "medium", nil},
		{"quality precedes reasoning deny", `,"quality":"medium","reasoning":{"effort":"high"}`, "medium", "medium", []service.ReasoningEffortMapping{{From: "high", To: "deny"}}},
		{"high maps once", `,"quality":"high"`, "high", "medium", []service.ReasoningEffortMapping{{From: "high", To: "medium"}, {From: "medium", To: "low"}}},
		{"compatibility reasoning", `,"reasoning":{"effort":"medium"}`, "medium", "medium", nil},
		{"auto precedes reasoning", `,"quality":"auto","reasoning_effort":"high"`, "auto", "auto", []service.ReasoningEffortMapping{{From: "high", To: "deny"}}},
	} {
		for _, route := range openAIImageQualityPolicyRoutes(tc.options) {
			t.Run(route.path+"/"+tc.name, func(t *testing.T) {
				upstream, account, qualityPath := newOpenAIImageQualityPolicyUpstream(route.path)
				usageRepo := &openAIHandlerUsageLogRepoStub{}
				h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, []service.Account{account}, &config.Config{}, upstream, usageRepo)
				w, c := newOpenAIImagesHandlerTestContext(1, route.path, route.body)
				key, _ := middleware2.GetAPIKeyFromContext(c)
				key.Group.Platform = service.PlatformOpenAI
				key.Group.ReasoningEffortMappings = tc.mappings

				invokeOpenAIUpscaleHeaderRoute(h, c)

				require.Equal(t, http.StatusOK, w.Code, w.Body.String())
				require.Len(t, upstream.requests, 1)
				require.Equal(t, tc.quality, gjson.GetBytes(upstream.lastBody, qualityPath).String(), string(upstream.lastBody))
				if route.path == "/v1/chat/completions" {
					// The Responses bridge keeps its orchestration effort independent of image quality.
					require.Equal(t, "medium", gjson.GetBytes(upstream.lastBody, "reasoning.effort").String())
				} else {
					require.False(t, gjson.GetBytes(upstream.lastBody, "reasoning.effort").Exists())
				}
				require.False(t, gjson.GetBytes(upstream.lastBody, "reasoning_effort").Exists())
				usage := usageRepo.snapshot()
				require.Equal(t, 1, usage.calls)
				require.NotNil(t, usage.lastLog)
				require.Equal(t, tc.requested, valueOfOpenAIImagePolicyTestString(usage.lastLog.RequestedReasoningEffort))
				require.Equal(t, tc.quality, valueOfOpenAIImagePolicyTestString(usage.lastLog.ReasoningEffort))
			})
		}
	}
}

func TestOpenAIImageQualityPolicy_MultipartPreservesUploadsAndFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	imageBytes := newOpenAIImagesPreuploadPNG(t)
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for key, value := range map[string]string{"model": "gpt-image-2", "prompt": "edit", "quality": "high", "reasoning_effort": "low", "user": "image-quality-client"} {
		require.NoError(t, writer.WriteField(key, value))
	}
	for _, field := range []string{"image", "mask"} {
		part, err := writer.CreateFormFile(field, field+".png")
		require.NoError(t, err)
		_, err = part.Write(imageBytes)
		require.NoError(t, err)
	}
	require.NoError(t, writer.Close())
	upstream, _, _ := newOpenAIImageQualityPolicyUpstream("/v1/images/edits")
	account := newOpenAIResponsesNativeAndImagesAPIKeyAccount(1, 1, []any{"images_edits"})
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, []service.Account{account}, &config.Config{}, upstream, usageRepo)
	w, c := newOpenAIImagesHandlerTestContext(1, "/v1/images/edits", "")
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(body.Bytes()))
	c.Request.Header.Set("Content-Type", writer.FormDataContentType())
	key, _ := middleware2.GetAPIKeyFromContext(c)
	key.Group.Platform = service.PlatformOpenAI
	key.Group.ReasoningEffortMappings = []service.ReasoningEffortMapping{{From: "high", To: "medium"}, {From: "low", To: "deny"}}

	h.Images(c)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Len(t, upstream.requests, 1)
	require.NoError(t, upstream.lastReq.ParseMultipartForm(1<<20))
	require.Equal(t, "medium", upstream.lastReq.FormValue("quality"))
	require.Empty(t, upstream.lastReq.FormValue("reasoning_effort"))
	require.Equal(t, "image-quality-client", upstream.lastReq.FormValue("user"))
	for _, field := range []string{"image", "mask"} {
		file, _, err := upstream.lastReq.FormFile(field)
		require.NoError(t, err)
		data, err := io.ReadAll(file)
		require.NoError(t, err)
		require.NoError(t, file.Close())
		require.Equal(t, imageBytes, data)
	}
	usage := usageRepo.snapshot()
	require.Equal(t, 1, usage.calls)
	require.Equal(t, "high", valueOfOpenAIImagePolicyTestString(usage.lastLog.RequestedReasoningEffort))
	require.Equal(t, "medium", valueOfOpenAIImagePolicyTestString(usage.lastLog.ReasoningEffort))
}

func valueOfOpenAIImagePolicyTestString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

type openAIImagePolicyAdmissionUserRepo struct {
	service.UserRepository
	calls int
}

func (r *openAIImagePolicyAdmissionUserRepo) GetByID(context.Context, int64) (*service.User, error) {
	r.calls++
	return &service.User{ID: 1, Balance: 100}, nil
}

func TestOpenAIImageQualityPolicy_DenyPrecedesBillingReservationAndUpstream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, route := range openAIImageQualityPolicyRoutes(`,"quality":"high"`) {
		for _, mappingDeny := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/mapping=%t", route.path, mappingDeny), func(t *testing.T) {
				upstream, account, _ := newOpenAIImageQualityPolicyUpstream(route.path)
				users := &openAIImagePolicyAdmissionUserRepo{}
				cfg := &config.Config{RunMode: config.RunModeStandard}
				h := newOpenAIHandlerForEndpointCapabilityTestWithUsageBillingDeps(t, []service.Account{account}, cfg, upstream, nil, nil, users, nil)
				w, c := newOpenAIImagesHandlerTestContext(1, route.path, route.body)
				key, _ := middleware2.GetAPIKeyFromContext(c)
				key.Group.Platform = service.PlatformOpenAI
				if mappingDeny {
					key.Group.ReasoningEffortMappings = []service.ReasoningEffortMapping{{From: "high", To: "deny"}}
				} else {
					key.Group.MaxReasoningEffort = "medium"
					key.Group.MaxReasoningEffortOverLimit = "deny"
				}

				invokeOpenAIUpscaleHeaderRoute(h, c)

				require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
				require.Equal(t, "permission_error", gjson.GetBytes(w.Body.Bytes(), "error.type").String())
				require.Empty(t, upstream.requests)
				require.Zero(t, users.calls, "billing eligibility and balance reservation must not read user funds")
			})
		}
	}
}

func TestOpenAIImageQualityPolicy_AccountRetryReusesMappedTask(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, route := range openAIImageQualityPolicyRoutes(`,"quality":"high"`) {
		t.Run(route.path, func(t *testing.T) {
			upstream, account, qualityPath := newOpenAIImageQualityPolicyUpstream(route.path)
			responseBody := upstream.body
			attempt := 0
			upstream.responder = func(req *http.Request, _ int64) (*http.Response, error) {
				attempt++
				status, body := http.StatusOK, responseBody
				if attempt == 1 {
					status, body = http.StatusServiceUnavailable, `{"error":{"message":"retry image request"}}`
				}
				return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(bytes.NewBufferString(body)), Request: req}, nil
			}
			second := account
			second.ID, second.Priority = 2, account.Priority+10
			h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, []service.Account{account, second}, &config.Config{}, upstream, nil)
			h.maxAccountSwitches = 2
			w, c := newOpenAIImagesHandlerTestContext(1, route.path, route.body)
			key, _ := middleware2.GetAPIKeyFromContext(c)
			key.Group.Platform = service.PlatformOpenAI
			key.Group.ReasoningEffortMappings = []service.ReasoningEffortMapping{{From: "high", To: "medium"}, {From: "medium", To: "low"}}

			invokeOpenAIUpscaleHeaderRoute(h, c)

			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.GreaterOrEqual(t, len(upstream.bodies), 2)
			for _, body := range upstream.bodies {
				require.Equal(t, "medium", gjson.GetBytes(body, qualityPath).String(), string(body))
			}
		})
	}
}

type openAIImagePolicyGroupRPMCache struct {
	openAIImagesUserRPMCacheStub
	failGroupID int64
	groupIDs    []int64
}

func (r *openAIImagePolicyGroupRPMCache) IncrementUserGroupRPM(_ context.Context, _ int64, groupID int64) (int, error) {
	r.groupIDs = append(r.groupIDs, groupID)
	if groupID == r.failGroupID {
		return 2, nil
	}
	return 1, nil
}

func configureOpenAIImagePolicyGroupRPM(t *testing.T, h *OpenAIGatewayHandler, cfg *config.Config, rpm *openAIImagePolicyGroupRPMCache) {
	t.Helper()
	h.billingCacheService.Stop()
	h.billingCacheService = service.NewBillingCacheService(nil, openAIHandlerUserRepoStub{user: &service.User{ID: 1, Balance: 100}}, nil, nil, rpm, nil, cfg)
	t.Cleanup(h.billingCacheService.Stop)
}

func TestOpenAIImageQualityPolicy_CompositePublicAliasFallbackPreservesPolicyModel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, billingFailure := range []bool{false, true} {
		for _, tc := range []struct {
			name, platform, mapped, quality string
			accountID                       int64
		}{
			{"cap", service.PlatformOpenAI, "medium", "medium", 2},
			{"deny", service.PlatformOpenAI, "deny", "high", 3},
			{"provider route", service.PlatformGrok, "medium", "high", 3},
		} {
			for _, route := range openAIImageQualityPolicyRoutes(`,"quality":"high"`) {
				t.Run(fmt.Sprintf("%s/%s/billing=%t", route.path, tc.name, billingFailure), func(t *testing.T) {
					upstream, account, qualityPath := newOpenAIImageQualityPolicyUpstream(route.path)
					account.ID, account.GroupIDs = 2, []int64{2}
					thirdAccount := account
					thirdAccount.ID, thirdAccount.GroupIDs = 3, []int64{3}
					cfg := &config.Config{RunMode: config.RunModeStandard}
					h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, []service.Account{account, thirdAccount}, cfg, upstream, nil)
					h.compositeResolver = service.NewCompositeRouteResolver(&compositeWSRouteRepo{routes: []service.CompositeModelRoute{{
						GroupID: 2, PublicModel: "image-alias", MatchType: service.CompositeRouteMatchExact,
						TargetPlatform: tc.platform, UpstreamModel: "gpt-image-2", Endpoint: service.CompositeRouteEndpointAny, Enabled: true,
					}}})
					rpm := &openAIImagePolicyGroupRPMCache{}
					configureOpenAIImagePolicyGroupRPM(t, h, cfg, rpm)
					w, c := newOpenAIImagesHandlerTestContext(1, route.path, route.body)
					c.Set(middleware2.BillingGroupCompositeResolverKey, h.compositeResolver)
					key, _ := middleware2.GetAPIKeyFromContext(c)
					first := key.Group
					first.Platform, first.Status = service.PlatformComposite, service.StatusActive
					if billingFailure {
						first.RPMLimit, rpm.failGroupID = 1, 1
					}
					c.Request = c.Request.WithContext(service.WithCompositeRouteDecision(c.Request.Context(), service.CompositeRouteDecision{
						Matched: true, GroupID: 1, PublicModel: "image-alias", TargetPlatform: service.PlatformOpenAI, UpstreamModel: "gpt-image-2",
					}))
					second := &service.Group{ID: 2, Platform: service.PlatformComposite, Status: service.StatusActive, AllowImageGeneration: true, RPMLimit: 100,
						ReasoningEffortMappings: []service.ReasoningEffortMapping{{From: "high", To: tc.mapped, Model: "image-alias", MatchType: "exact"}},
					}
					third := &service.Group{ID: 3, Platform: service.PlatformOpenAI, Status: service.StatusActive, AllowImageGeneration: true, RPMLimit: 100}
					c.Set(string(middleware2.ContextKeyBillingGroupSelection), &service.APIKeyGroupSelection{Group: first})
					c.Set(string(middleware2.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{{Group: first}, {Group: second, SortOrder: 1}, {Group: third, SortOrder: 2}})

					invokeOpenAIUpscaleHeaderRoute(h, c)

					require.Equal(t, http.StatusOK, w.Code, w.Body.String())
					require.Len(t, upstream.requests, 1)
					require.Equal(t, tc.accountID, upstream.lastAccountID)
					require.Equal(t, tc.quality, gjson.GetBytes(upstream.lastBody, qualityPath).String())
					if tc.accountID == 3 {
						require.NotContains(t, rpm.groupIDs, int64(2), "rejected alias candidate must not enter billing eligibility")
					}
				})
			}
		}
	}
}

func TestOpenAIImageQualityPolicy_CompositeFallbackResolvesTargetBeforePolicyAndBilling(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, billingFailure := range []bool{false, true} {
		for _, deny := range []bool{false, true} {
			for _, route := range openAIImageQualityPolicyRoutes(`,"quality":"high"`) {
				t.Run(fmt.Sprintf("%s/billing=%t/deny=%t", route.path, billingFailure, deny), func(t *testing.T) {
					upstream, account, qualityPath := newOpenAIImageQualityPolicyUpstream(route.path)
					account.ID, account.GroupIDs = 2, []int64{2}
					thirdAccount := account
					thirdAccount.ID, thirdAccount.GroupIDs = 3, []int64{3}
					cfg := &config.Config{RunMode: config.RunModeStandard}
					h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, []service.Account{account, thirdAccount}, cfg, upstream, nil)
					rpm := &openAIImagePolicyGroupRPMCache{}
					configureOpenAIImagePolicyGroupRPM(t, h, cfg, rpm)
					w, c := newOpenAIImagesHandlerTestContext(1, route.path, route.body)
					key, _ := middleware2.GetAPIKeyFromContext(c)
					first := key.Group
					first.Platform, first.Status = service.PlatformOpenAI, service.StatusActive
					c.Set(middleware2.BillingGroupCompositeResolverKey, service.NewCompositeRouteResolver(nil))
					if billingFailure {
						first.RPMLimit, rpm.failGroupID = 1, 1
					}
					second := &service.Group{ID: 2, Platform: service.PlatformComposite, Status: service.StatusActive, AllowImageGeneration: true, RPMLimit: 100, MaxReasoningEffort: "medium"}
					if deny {
						second.MaxReasoningEffortOverLimit = "deny"
					}
					third := &service.Group{ID: 3, Platform: service.PlatformOpenAI, Status: service.StatusActive, AllowImageGeneration: true, RPMLimit: 100}
					c.Set(string(middleware2.ContextKeyBillingGroupSelection), &service.APIKeyGroupSelection{Group: first})
					c.Set(string(middleware2.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{{Group: first}, {Group: second, SortOrder: 1}, {Group: third, SortOrder: 2}})

					invokeOpenAIUpscaleHeaderRoute(h, c)

					require.Equal(t, http.StatusOK, w.Code, w.Body.String())
					require.Len(t, upstream.requests, 1)
					if deny {
						require.Equal(t, int64(3), upstream.lastAccountID)
						require.Equal(t, "high", gjson.GetBytes(upstream.lastBody, qualityPath).String())
						require.NotContains(t, rpm.groupIDs, int64(2), "denied Composite group must not enter billing eligibility")
					} else {
						require.Equal(t, int64(2), upstream.lastAccountID)
						require.Equal(t, "medium", gjson.GetBytes(upstream.lastBody, qualityPath).String())
						target, ok := service.ResolvedTargetPlatformFromContext(c.Request.Context())
						require.True(t, ok)
						require.Equal(t, service.PlatformOpenAI, target)
					}
				})
			}
		}
	}
}

func TestOpenAIImageQualityPolicy_MappedTaskFallbackPreservesReplayBoundaries(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name, platform, target string
	}{
		{"different Composite task model", service.PlatformComposite, "gpt-image-2.5-sunburst"},
		{"concrete Grok", service.PlatformGrok, "gpt-image-2"},
		{"concrete Anthropic", service.PlatformAnthropic, "gpt-image-2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const path = "/v1/images/generations"
			upstream, account, qualityPath := newOpenAIImageQualityPolicyUpstream(path)
			account.ID, account.GroupIDs = 2, []int64{2}
			thirdAccount := account
			thirdAccount.ID, thirdAccount.GroupIDs = 3, []int64{3}
			cfg := &config.Config{RunMode: config.RunModeStandard}
			h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, []service.Account{account, thirdAccount}, cfg, upstream, nil)
			h.compositeResolver = service.NewCompositeRouteResolver(&compositeWSRouteRepo{routes: []service.CompositeModelRoute{{
				GroupID: 2, PublicModel: "image-alias", MatchType: service.CompositeRouteMatchExact,
				TargetPlatform: service.PlatformOpenAI, UpstreamModel: tc.target, Endpoint: service.CompositeRouteEndpointImages, Enabled: true,
			}}})
			rpm := &openAIImagePolicyGroupRPMCache{}
			configureOpenAIImagePolicyGroupRPM(t, h, cfg, rpm)
			w, c := newOpenAIImagesHandlerTestContext(1, path, `{"model":"gpt-image-2","prompt":"draw","quality":"high"}`)
			c.Set(middleware2.BillingGroupCompositeResolverKey, h.compositeResolver)
			key, _ := middleware2.GetAPIKeyFromContext(c)
			first := key.Group
			first.Platform, first.Status = service.PlatformComposite, service.StatusActive
			c.Request = c.Request.WithContext(service.WithCompositeRouteDecision(c.Request.Context(), service.CompositeRouteDecision{
				Matched: true, GroupID: 1, PublicModel: "image-alias", TargetPlatform: service.PlatformOpenAI, UpstreamModel: "gpt-image-2",
			}))
			second := &service.Group{ID: 2, Platform: tc.platform, Status: service.StatusActive, AllowImageGeneration: true, RPMLimit: 100,
				ReasoningEffortMappings: []service.ReasoningEffortMapping{{From: "high", To: "medium"}},
			}
			third := &service.Group{ID: 3, Platform: service.PlatformOpenAI, Status: service.StatusActive, AllowImageGeneration: true, RPMLimit: 100}
			c.Set(string(middleware2.ContextKeyBillingGroupSelection), &service.APIKeyGroupSelection{Group: first})
			c.Set(string(middleware2.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{{Group: first}, {Group: second, SortOrder: 1}, {Group: third, SortOrder: 2}})

			h.Images(c)

			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.Len(t, upstream.requests, 1)
			require.Equal(t, int64(3), upstream.lastAccountID)
			require.Equal(t, "gpt-image-2", gjson.GetBytes(upstream.lastBody, "model").String())
			require.Equal(t, "high", gjson.GetBytes(upstream.lastBody, qualityPath).String())
			require.NotContains(t, rpm.groupIDs, int64(2), "incompatible task/endpoint candidate must not enter billing eligibility")
		})
	}

	t.Run("mapped resource retains replay guard", func(t *testing.T) {
		c, _, key := newBillingGroupFailoverTestContext(t)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/responses/resp_original", nil)
		key.Group.Platform = service.PlatformComposite
		c.Request = c.Request.WithContext(service.WithCompositeRouteDecision(c.Request.Context(), service.CompositeRouteDecision{
			Matched: true, GroupID: 1, PublicModel: "image-alias", TargetPlatform: service.PlatformOpenAI, UpstreamModel: "gpt-image-2",
		}))
		next, _, switched := advanceAPIKeyToNextBillingGroup(c, key)
		require.False(t, switched)
		require.Same(t, key, next)
	})
}

func TestOpenAIImageQualityPolicy_MappedTaskFallbackRecomputesChannelWireModel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const target = "gpt-image-2.5-sunburst"
	channelService := service.NewChannelService(openAIHandlerChannelRepoStub{
		channels: []service.Channel{{ID: 2, Name: "fallback image channel", Status: service.StatusActive, GroupIDs: []int64{2},
			ModelMapping: map[string]map[string]string{service.PlatformOpenAI: {"gpt-image-2": target}},
		}},
		groupPlatforms: map[int64]string{1: service.PlatformComposite, 2: service.PlatformComposite},
	}, nil, nil, nil, nil)
	upstream, account, qualityPath := newOpenAIImageQualityPolicyUpstream("/v1/images/generations")
	account.ID, account.GroupIDs = 2, []int64{2}
	cfg := &config.Config{RunMode: config.RunModeStandard}
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	h := newOpenAIHandlerForEndpointCapabilityTestWithOptionalDeps(t, []service.Account{account}, cfg, upstream, usageRepo, channelService)
	h.compositeResolver = service.NewCompositeRouteResolver(&compositeWSRouteRepo{routes: []service.CompositeModelRoute{{
		GroupID: 2, PublicModel: "image-alias", MatchType: service.CompositeRouteMatchExact,
		TargetPlatform: service.PlatformOpenAI, UpstreamModel: "gpt-image-2", Endpoint: service.CompositeRouteEndpointImages, Enabled: true,
	}}})
	w, c := newOpenAIImagesHandlerTestContext(1, "/v1/images/generations", `{"model":"gpt-image-2","prompt":"draw","quality":"high"}`)
	c.Set(middleware2.BillingGroupCompositeResolverKey, h.compositeResolver)
	key, _ := middleware2.GetAPIKeyFromContext(c)
	first := key.Group
	first.Platform, first.Status = service.PlatformComposite, service.StatusActive
	c.Request = c.Request.WithContext(service.WithCompositeRouteDecision(c.Request.Context(), service.CompositeRouteDecision{
		Matched: true, GroupID: 1, PublicModel: "image-alias", TargetPlatform: service.PlatformOpenAI, UpstreamModel: "gpt-image-2",
	}))
	second := &service.Group{ID: 2, Platform: service.PlatformComposite, Status: service.StatusActive, AllowImageGeneration: true,
		ReasoningEffortMappings: []service.ReasoningEffortMapping{{From: "high", To: "medium", Model: "image-alias", MatchType: "exact"}},
	}
	c.Set(string(middleware2.ContextKeyBillingGroupSelection), &service.APIKeyGroupSelection{Group: first})
	c.Set(string(middleware2.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{{Group: first}, {Group: second, SortOrder: 1}})

	h.Images(c)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Len(t, upstream.requests, 1)
	require.Equal(t, int64(2), upstream.lastAccountID)
	require.Equal(t, target, gjson.GetBytes(upstream.lastBody, "model").String(), "channel mapping materializes the final wire model independently of the task model")
	require.Equal(t, "medium", gjson.GetBytes(upstream.lastBody, qualityPath).String())
	resolved, ok := service.ResolvedUpstreamModelFromContext(c.Request.Context())
	require.True(t, ok)
	require.Equal(t, "gpt-image-2", resolved)
	usage := usageRepo.snapshot()
	require.Equal(t, 1, usage.calls)
	require.Equal(t, "high", valueOfOpenAIImagePolicyTestString(usage.lastLog.RequestedReasoningEffort))
	require.Equal(t, "medium", valueOfOpenAIImagePolicyTestString(usage.lastLog.ReasoningEffort))
	require.Equal(t, target, valueOfOpenAIImagePolicyTestString(usage.lastLog.UpstreamModel))
	require.Equal(t, int64(2), *usage.lastLog.GroupID)
}

func TestOpenAIImageQualityPolicy_CandidatePolicyFailuresRemainGroupScoped(t *testing.T) {
	policyCause := &service.ReasoningEffortOverLimitError{Requested: "high", Max: "medium"}
	policyFailure := &billingGroupImagePolicyError{groupID: 2, cause: policyCause}
	for _, tc := range []struct {
		name       string
		failure    error
		wantSwitch bool
	}{
		{"candidate policy", policyFailure, true},
		{"wrapped candidate policy", fmt.Errorf("candidate: %w", policyFailure), true},
		{"unattributed policy", policyCause, false},
		{"another group's policy", &billingGroupImagePolicyError{groupID: 3, cause: policyCause}, false},
		{"unknown validation", errors.New("unknown validation failure"), false},
		{"authentication", &service.UpstreamFailoverError{Origin: service.GatewayFailureOriginUpstream, StatusCode: http.StatusUnauthorized}, false},
		{"downstream", &service.UpstreamFailoverError{Origin: service.GatewayFailureOriginUpstream, StatusCode: http.StatusBadGateway}, false},
		{"joined policy and unknown", errors.Join(policyFailure, errors.New("unknown validation failure")), false},
		{"invalid policy cause", &billingGroupImagePolicyError{groupID: 2, cause: errors.New("unknown policy failure")}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _, key := newBillingGroupFailoverTestContext(t)
			var checked []int64
			switched := tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, service.ErrNoAvailableAccounts, false, false, func(next *service.APIKey, _ *service.UserSubscription) error {
				checked = append(checked, next.Group.ID)
				if next.Group.ID == 2 {
					return tc.failure
				}
				return nil
			})
			require.Equal(t, tc.wantSwitch, switched)
			if tc.wantSwitch {
				require.Equal(t, []int64{2, 3}, checked)
				require.Equal(t, int64(3), key.Group.ID)
				require.Nil(t, billingGroupValidationFailure(c))
			} else {
				require.Equal(t, []int64{2}, checked)
				require.Equal(t, int64(1), key.Group.ID)
				require.ErrorIs(t, billingGroupValidationFailure(c), tc.failure)
			}
			var attributedPolicy *billingGroupImagePolicyError
			if errors.As(tc.failure, &attributedPolicy) {
				state, _ := middleware2.GetBillingGroupRouteStateFromContext(c)
				if tc.wantSwitch {
					require.NotNil(t, state.Statuses[1].Failure)
					require.Equal(t, int64(2), state.Statuses[1].Failure.GroupID)
					require.Equal(t, service.GroupFailureCodeRequestNotSupported, state.Statuses[1].Failure.Code)
				} else {
					require.Nil(t, state.Statuses[1].Failure, "invalid or differently attributed policy evidence must not change this candidate's route state")
				}
			}
		})
	}
	groupID := int64(2)
	require.True(t, billingGroupQualificationFailure(policyFailure, &groupID))
	require.False(t, billingGroupQualificationFailure(policyFailure, nil))
}

func TestOpenAIImageQualityPolicy_ExhaustedCandidatesRetainPermissionError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, route := range openAIImageQualityPolicyRoutes(`,"quality":"high"`) {
		t.Run(route.path, func(t *testing.T) {
			upstream, account, _ := newOpenAIImageQualityPolicyUpstream(route.path)
			account.ID, account.GroupIDs = 2, []int64{2}
			cfg := &config.Config{RunMode: config.RunModeStandard}
			h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, []service.Account{account}, cfg, upstream, nil)
			rpm := &openAIImagePolicyGroupRPMCache{}
			configureOpenAIImagePolicyGroupRPM(t, h, cfg, rpm)
			w, c := newOpenAIImagesHandlerTestContext(1, route.path, route.body)
			c.Set(middleware2.BillingGroupCompositeResolverKey, service.NewCompositeRouteResolver(nil))
			key, _ := middleware2.GetAPIKeyFromContext(c)
			first := key.Group
			first.Platform, first.Status = service.PlatformOpenAI, service.StatusActive
			second := &service.Group{ID: 2, Platform: service.PlatformComposite, Status: service.StatusActive, AllowImageGeneration: true,
				MaxReasoningEffort: "medium", MaxReasoningEffortOverLimit: "deny", RPMLimit: 100,
			}
			c.Set(string(middleware2.ContextKeyBillingGroupSelection), &service.APIKeyGroupSelection{Group: first})
			c.Set(string(middleware2.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{{Group: first}, {Group: second, SortOrder: 1}})

			invokeOpenAIUpscaleHeaderRoute(h, c)

			require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
			require.Equal(t, "permission_error", gjson.GetBytes(w.Body.Bytes(), "error.type").String())
			require.Equal(t, (&service.ReasoningEffortOverLimitError{Requested: "high", Max: "medium"}).Error(), gjson.GetBytes(w.Body.Bytes(), "error.message").String())
			require.Empty(t, upstream.requests)
			require.NotContains(t, rpm.groupIDs, int64(2))
		})
	}
}

func TestOpenAIImageQualityPolicy_ForcedTextToolPreservesRequestModelOnFallback(t *testing.T) {
	for _, route := range []struct {
		protocol service.OpenAIImageProtocol
		body     string
	}{
		{service.OpenAIImageProtocolResponses, `{"model":"gpt-5.4","input":"draw","tools":[{"type":"image_generation"}],"tool_choice":{"type":"image_generation"}}`},
		{service.OpenAIImageProtocolChatCompletions, chatImageSlotForcedBody},
	} {
		t.Run(string(route.protocol), func(t *testing.T) {
			c, _, key := newBillingGroupFailoverTestContext(t)
			key.Group.AllowImageGeneration = true
			h := &OpenAIGatewayHandler{}
			ctx := h.withOpenAIImageGenerationToolContext(c, key, route.protocol, "gpt-5.4", []byte(route.body))
			require.True(t, service.OpenAIImageGenerationToolForcedFromContext(ctx))
			require.Empty(t, c.GetString(billingGroupImageTaskModelKey), "the forced tool's auxiliary task must not pin the enclosing text request")
			c.Request = c.Request.WithContext(ctx)
			next, _, switched := advanceAPIKeyToNextBillingGroup(c, key)
			require.True(t, switched)
			model, body := rebindBillingGroupRequestModel(c, next, "gpt-5.4", []byte(route.body))
			require.Equal(t, "gpt-5.4", model)
			require.Equal(t, "gpt-5.4", gjson.GetBytes(body, "model").String())
		})
	}
}

func TestOpenAIImageQualityPolicy_GroupFallbackRecomputesOriginalQuality(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name, options, quality string
		first, second          []service.ReasoningEffortMapping
	}{
		{"remaps original high", `,"quality":"high"`, "low", []service.ReasoningEffortMapping{{From: "high", To: "medium"}}, []service.ReasoningEffortMapping{{From: "high", To: "low"}, {From: "medium", To: "deny"}}},
		{"none becomes native", `,"reasoning_effort":"none"`, "medium", nil, []service.ReasoningEffortMapping{{From: "none", To: "medium"}}},
		{"unconfigured group restores high", `,"quality":"high"`, "high", []service.ReasoningEffortMapping{{From: "high", To: "medium"}}, nil},
	} {
		for _, route := range openAIImageQualityPolicyRoutes(tc.options) {
			t.Run(route.path+"/"+tc.name, func(t *testing.T) {
				upstream, account, qualityPath := newOpenAIImageQualityPolicyUpstream(route.path)
				account.GroupIDs = []int64{2}
				h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, []service.Account{account}, &config.Config{RunMode: config.RunModeStandard}, upstream, nil)
				w, c := newOpenAIImagesHandlerTestContext(1, route.path, route.body)
				key, _ := middleware2.GetAPIKeyFromContext(c)
				first := key.Group
				first.Platform, first.Status = service.PlatformOpenAI, service.StatusActive
				first.ReasoningEffortMappings = tc.first
				second := &service.Group{ID: 2, Platform: service.PlatformOpenAI, Status: service.StatusActive, AllowImageGeneration: true, ReasoningEffortMappings: tc.second}
				c.Set(string(middleware2.ContextKeyBillingGroupSelection), &service.APIKeyGroupSelection{Group: first})
				c.Set(string(middleware2.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{{Group: first}, {Group: second, SortOrder: 1}})

				invokeOpenAIUpscaleHeaderRoute(h, c)

				require.Equal(t, http.StatusOK, w.Code, w.Body.String())
				require.Len(t, upstream.requests, 1)
				require.Equal(t, tc.quality, gjson.GetBytes(upstream.lastBody, qualityPath).String(), string(upstream.lastBody))
				key, _ = middleware2.GetAPIKeyFromContext(c)
				require.Equal(t, int64(2), *key.GroupID)
			})
		}
	}
}
