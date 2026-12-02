package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
)

func TestOpenAIImageBackendFailoverPreservesFailureOrigin(t *testing.T) {
	for _, origin := range []GatewayFailureOrigin{GatewayFailureOriginLocal, GatewayFailureOriginUpstream, GatewayFailureOriginUnknown} {
		svc := &OpenAIGatewayService{}
		account := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		statusErr := newOpenAIImageSyntheticStatusError(origin, http.StatusBadGateway, "image backend failure", "https://example.com/backend-api")
		err := svc.wrapOpenAIImageBackendError(context.Background(), c, account, statusErr)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		require.Equal(t, origin, failoverErr.Origin)
		require.True(t, failoverErr.ShouldRetryNextAccount())
		require.Equal(t, origin == GatewayFailureOriginUpstream, failoverErr.ShouldRetryNextBillingGroup())
	}
}

func TestOpenAIImageBackendTimezoneSnapshot(t *testing.T) {
	winter := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	summer := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		name   string
		now    time.Time
		offset int
	}{
		{"Asia/Shanghai", winter, -480},
		{"UTC", winter, 0},
		{"America/New_York", winter, 300},
		{"America/New_York", summer, 240},
		{"Asia/Kathmandu", winter, -345},
	} {
		t.Run(tt.name+tt.now.Format("01"), func(t *testing.T) {
			zone, err := newOpenAIImageBackendTimezone(tt.now, tt.name)
			require.NoError(t, err)
			require.Equal(t, tt.offset, zone.OffsetMinutes)
			require.Equal(t, tt.now, zone.Time)
		})
	}
	for _, invalid := range []string{"", "Local", "Not/A_Zone"} {
		_, err := newOpenAIImageBackendTimezone(winter, invalid)
		require.Error(t, err)
	}

	svc := &OpenAIGatewayService{cfg: &config.Config{Timezone: "Asia/Kathmandu"}}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	zone, err := svc.resolveOpenAIImageBackendTimezone(context.Background(), c, DefaultOpenAIImageBackendConfig())
	require.NoError(t, err)
	require.Equal(t, "America/New_York", zone.Name)
	require.NotEqual(t, -345, zone.OffsetMinutes)
	// A subsequent account attempt keeps the first resolved snapshot even if settings change.
	retry, err := svc.resolveOpenAIImageBackendTimezone(context.Background(), c, OpenAIImageBackendConfig{Timezone: "UTC"})
	require.NoError(t, err)
	require.Same(t, zone, retry)
	ctx := context.WithValue(context.Background(), openAIImageBackendTimezoneContextKey{}, zone)
	inherited, err := svc.resolveOpenAIImageBackendTimezone(ctx, nil, OpenAIImageBackendConfig{Timezone: "UTC"})
	require.NoError(t, err)
	require.Same(t, zone, inherited)
	explicit, err := svc.resolveOpenAIImageBackendTimezone(context.Background(), nil, OpenAIImageBackendConfig{Timezone: "UTC"})
	require.NoError(t, err)
	require.Equal(t, "UTC", explicit.Name)
	require.Zero(t, explicit.OffsetMinutes)
	empty, err := svc.resolveOpenAIImageBackendTimezone(context.Background(), nil, OpenAIImageBackendConfig{})
	require.NoError(t, err)
	require.Equal(t, "America/New_York", empty.Name)
}

func TestOpenAIImageBackendOpsErrorCapture(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprint(enabled), func(t *testing.T) {
			svc := &OpenAIGatewayService{cfg: &config.Config{}}
			svc.cfg.Gateway.LogUpstreamErrorBody = enabled
			svc.cfg.Gateway.LogUpstreamErrorBodyMaxBytes = 512
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			account := &Account{ID: 12, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
			_ = svc.wrapOpenAIImageBackendError(context.Background(), c, account, &openAIImageStatusError{
				StatusCode: http.StatusNotFound, Message: "not found", Phase: "prepare",
				RequestID: "request-123", URL: openAIChatGPTConversationPrepareURL,
				ResponseBody: []byte(`{"message":"not found","access_token":"secret-token"}`),
			})
			value, ok := c.Get(OpsUpstreamErrorsKey)
			require.True(t, ok)
			events := value.([]*OpsUpstreamErrorEvent)
			require.NotEmpty(t, events)
			for _, event := range events {
				require.Equal(t, http.StatusNotFound, event.UpstreamStatusCode)
				require.Equal(t, "request-123", event.UpstreamRequestID)
				require.Equal(t, "prepare", event.Stage)
				if enabled {
					require.Contains(t, event.UpstreamResponseBody, "not found")
					require.NotContains(t, event.UpstreamResponseBody, "secret-token")
					require.LessOrEqual(t, len(event.UpstreamResponseBody), 512)
				} else {
					require.Empty(t, event.UpstreamResponseBody)
				}
			}
		})
	}
}

// chatgptInitProbeRepoStub 是最小的 AccountRepository 实现，仅捕获 UpdateExtra 调用。
type chatgptInitProbeRepoStub struct {
	AccountRepository
	calls       int32
	last        map[string]any
	modelCalls  int32
	modelID     int64
	modelScope  string
	modelUntil  time.Time
	modelReason string
}

func (r *chatgptInitProbeRepoStub) UpdateExtra(_ context.Context, _ int64, updates map[string]any) error {
	atomic.AddInt32(&r.calls, 1)
	copied := make(map[string]any, len(updates))
	for k, v := range updates {
		copied[k] = v
	}
	r.last = copied
	return nil
}

func (r *chatgptInitProbeRepoStub) SetModelRateLimit(_ context.Context, id int64, scope string, until time.Time, reason ...string) error {
	atomic.AddInt32(&r.modelCalls, 1)
	r.modelID = id
	r.modelScope = scope
	r.modelUntil = until
	if len(reason) > 0 {
		r.modelReason = reason[0]
	}
	return nil
}

func TestChatGPTFreeBlockedForRequest_FileUploadBlocksReferenceFlow(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 5, 10, 5, 0, 0, 0, time.UTC)
	account := &Account{
		ID:       120,
		Platform: PlatformOpenAI,
		Type:     AccountTypeWeb,
		Extra: map[string]any{
			"chatgpt_init_updated_at":               now.Format(time.RFC3339),
			"chatgpt_blocked_file_upload_resets_at": "2026-05-10T05:46:48.275985Z",
			"chatgpt_blocked_file_upload_limit":     3.0,
			"chatgpt_blocked_file_upload_title":     "你的上传限额已用尽",
			"chatgpt_limits_file_upload_remaining":  0.0,
			"chatgpt_limits_image_gen_remaining":    5.0,
			"chatgpt_limits_image_gen_reset_at":     "2026-05-11T04:49:45.268314Z",
		},
	}
	parsed := &OpenAIImagesRequest{
		Endpoint:       openAIImagesGenerationsEndpoint,
		Model:          "gpt-image-2",
		Prompt:         "edit me",
		N:              1,
		SizeTier:       "2K",
		ResponseFormat: "b64_json",
		InputImageURLs: []string{"https://example.com/ref.png"},
	}
	svc := &OpenAIGatewayService{}
	resetAt, reason, description := svc.chatgptFreeBlockedForRequest(account, parsed, now)
	require.Equal(t, chatgptInitFeatureFileUpload, reason)
	require.Equal(t, "你的上传限额已用尽", description)
	require.False(t, resetAt.IsZero())
}

func TestChatGPTFreeBlockedForRequest_ImageGenBlocksTextOnlyFlow(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 5, 10, 5, 0, 0, 0, time.UTC)
	account := &Account{
		ID:       121,
		Platform: PlatformOpenAI,
		Type:     AccountTypeWeb,
		Extra: map[string]any{
			"chatgpt_init_updated_at":               now.Format(time.RFC3339),
			"chatgpt_blocked_image_gen_resets_at":   "2026-05-10T06:00:00Z",
			"chatgpt_blocked_image_gen_description": "image gen limit reached",
			"chatgpt_limits_image_gen_remaining":    0.0,
		},
	}
	parsed := &OpenAIImagesRequest{
		Endpoint:       openAIImagesGenerationsEndpoint,
		Model:          "gpt-image-2",
		Prompt:         "draw a cat",
		N:              1,
		SizeTier:       "2K",
		ResponseFormat: "b64_json",
	}
	svc := &OpenAIGatewayService{}
	resetAt, reason, description := svc.chatgptFreeBlockedForRequest(account, parsed, now)
	require.Equal(t, chatgptInitFeatureImageGen, reason)
	require.Equal(t, "image gen limit reached", description)
	require.False(t, resetAt.IsZero())
}

func TestChatGPTFreeBlockedForRequest_NotBlockedReturnsEmpty(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 5, 10, 5, 0, 0, 0, time.UTC)
	account := &Account{
		ID:       122,
		Platform: PlatformOpenAI,
		Type:     AccountTypeWeb,
		Extra: map[string]any{
			"chatgpt_init_updated_at":            now.Format(time.RFC3339),
			"chatgpt_limits_image_gen_remaining": 12.0,
			"chatgpt_limits_image_gen_reset_at":  "2026-05-11T04:49:45.268314Z",
		},
	}
	parsed := &OpenAIImagesRequest{
		Endpoint:       openAIImagesGenerationsEndpoint,
		Model:          "gpt-image-2",
		Prompt:         "draw a cat",
		N:              1,
		SizeTier:       "2K",
		ResponseFormat: "b64_json",
	}
	svc := &OpenAIGatewayService{}
	resetAt, reason, description := svc.chatgptFreeBlockedForRequest(account, parsed, now)
	require.Empty(t, reason)
	require.Empty(t, description)
	require.True(t, resetAt.IsZero())
}

func TestChatGPTFreeLimitDecision_TextOnlyUsesRequestedImageUnits(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 5, 10, 5, 0, 0, 0, time.UTC)
	for _, remaining := range []float64{1, 9} {
		t.Run(fmt.Sprintf("remaining=%g", remaining), func(t *testing.T) {
			account := &Account{ID: 123, Platform: PlatformOpenAI, Type: AccountTypeWeb, Extra: map[string]any{
				"chatgpt_limits_file_upload_remaining": 0.0,
				"chatgpt_limits_file_upload_reset_at":  "2026-05-10T06:00:00Z",
				"chatgpt_limits_image_gen_remaining":   remaining,
				"chatgpt_limits_image_gen_reset_at":    "2026-05-10T07:00:00Z",
			}}
			parsed := &OpenAIImagesRequest{Endpoint: openAIImagesGenerationsEndpoint, Model: "gpt-image-2", Prompt: "draw", N: 1}
			decision := (&OpenAIGatewayService{}).chatgptFreeLimitDecisionForRequest(account, parsed, now)
			require.Equal(t, openAIChatGPTInitLimitDecision{}, decision)
		})
	}
}

func TestChatGPTFreeLimitDecision_TextOnlyIgnoresFileUploadLimit(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 5, 10, 5, 0, 0, 0, time.UTC)
	account := &Account{ID: 124, Platform: PlatformOpenAI, Type: AccountTypeWeb, Extra: map[string]any{
		"chatgpt_blocked_file_upload_resets_at": "2026-05-10T06:00:00Z",
		"chatgpt_limits_file_upload_remaining":  0.0,
		"chatgpt_limits_image_gen_remaining":    12.0,
		"chatgpt_limits_image_gen_reset_at":     "2026-05-10T07:00:00Z",
	}}
	parsed := &OpenAIImagesRequest{Endpoint: openAIImagesGenerationsEndpoint, Model: "gpt-image-2", Prompt: "draw", N: 1}

	decision := (&OpenAIGatewayService{}).chatgptFreeLimitDecisionForRequest(account, parsed, now)

	require.False(t, decision.ShouldFailover)
	require.False(t, decision.ShouldRateLimit)
	require.Empty(t, decision.Feature)
}

func TestChatGPTFreeLimitDecision_ReferenceRequestFileCountExceedsRemaining(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 5, 10, 5, 0, 0, 0, time.UTC)
	account := &Account{ID: 125, Platform: PlatformOpenAI, Type: AccountTypeWeb, Extra: map[string]any{
		"chatgpt_limits_file_upload_remaining": 12.0,
		"chatgpt_limits_file_upload_reset_at":  "2026-05-10T06:00:00Z",
		"chatgpt_limits_image_gen_remaining":   20.0,
	}}
	parsed := &OpenAIImagesRequest{Endpoint: openAIImagesEditsEndpoint, Model: "gpt-image-2", Prompt: "edit", N: 1}
	for i := 0; i < 13; i++ {
		parsed.InputImageURLs = append(parsed.InputImageURLs, "https://example.com/ref.png")
	}

	decision := (&OpenAIGatewayService{}).chatgptFreeLimitDecisionForRequest(account, parsed, now)

	require.True(t, decision.ShouldFailover)
	require.False(t, decision.ShouldRateLimit)
	require.Equal(t, chatgptInitFeatureFileUpload, decision.Feature)
	require.Equal(t, "request_exceeds_remaining", decision.Reason)
	require.Equal(t, 13, decision.RequestedUnits)
}

func TestChatGPTFreeLimitDecision_ReferenceRequestUsesRequestedUploadUnits(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 5, 10, 5, 0, 0, 0, time.UTC)
	for _, remaining := range []float64{1, 9} {
		t.Run(fmt.Sprintf("remaining=%g", remaining), func(t *testing.T) {
			account := &Account{ID: 126, Platform: PlatformOpenAI, Type: AccountTypeWeb, Extra: map[string]any{
				"chatgpt_limits_file_upload_remaining": remaining,
				"chatgpt_limits_file_upload_reset_at":  "2026-05-10T06:00:00Z",
				"chatgpt_limits_image_gen_remaining":   20.0,
			}}
			parsed := &OpenAIImagesRequest{Endpoint: openAIImagesEditsEndpoint, Model: "gpt-image-2", Prompt: "edit", N: 1, InputImageURLs: []string{"https://example.com/ref.png"}}
			decision := (&OpenAIGatewayService{}).chatgptFreeLimitDecisionForRequest(account, parsed, now)
			require.Equal(t, openAIChatGPTInitLimitDecision{}, decision)
		})
	}
}

func TestChatGPTFreeLimitDecision_ImageRequestQuotaBoundaries(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 5, 10, 5, 0, 0, 0, time.UTC)
	future := now.Add(time.Hour).Format(time.RFC3339)
	for _, test := range []struct {
		name      string
		remaining any
		reset     string
		blocked   bool
		requested int
		failover  bool
		rateLimit bool
		reason    string
		extra     map[string]any
	}{
		{name: "exactly enough", remaining: 2.0, reset: future, requested: 2},
		{name: "default request count", remaining: 1.0, reset: future},
		{name: "remaining unknown", reset: future, requested: 1},
		{name: "reset unknown with enough balance", remaining: 1.0, requested: 1},
		{name: "request exceeds remaining", remaining: 1.0, reset: future, requested: 2, failover: true, reason: "request_exceeds_remaining"},
		{name: "no remaining", remaining: 0.0, reset: future, requested: 1, failover: true, reason: "request_exceeds_remaining"},
		{name: "insufficient with unknown reset", remaining: 0.0, requested: 1, failover: true, reason: "request_exceeds_remaining"},
		{name: "blocked with future reset", remaining: 9.0, reset: future, blocked: true, requested: 1, failover: true, rateLimit: true, reason: "blocked_feature"},
		{name: "blocked unknown remaining", reset: future, blocked: true, requested: 1, failover: true, rateLimit: true, reason: "blocked_feature"},
		{name: "blocked unknown reset", blocked: true, requested: 1, failover: true, reason: "blocked_feature"},
		{name: "blocked malformed reset", reset: "invalid", blocked: true, requested: 1, failover: true, reason: "blocked_feature"},
		{name: "expired blocked snapshot", remaining: 0.0, reset: now.Add(-time.Second).Format(time.RFC3339), blocked: true, requested: 1},
		{name: "blocked snapshot resets now", remaining: 0.0, reset: now.Format(time.RFC3339), blocked: true, requested: 1},
		{name: "expired remaining snapshot", remaining: 0.0, reset: now.Add(-time.Second).Format(time.RFC3339), requested: 1},
		{name: "remaining snapshot resets now", remaining: 0.0, reset: now.Format(time.RFC3339), requested: 1},
		{name: "inactive historical blocked reset does not date current balance", remaining: 0.0, reset: future, requested: 1, failover: true, reason: "request_exceeds_remaining", extra: map[string]any{
			"chatgpt_blocked_image_gen_resets_at": now.Add(-time.Hour).Format(time.RFC3339), "chatgpt_init_updated_at": now.Format(time.RFC3339),
		}},
		{name: "global freshness does not extend elapsed blocked reset", blocked: true, requested: 1, extra: map[string]any{
			"chatgpt_blocked_image_gen_resets_at": now.Add(-time.Hour).Format(time.RFC3339), "chatgpt_init_updated_at": now.Format(time.RFC3339),
		}},
		{name: "cached active future deadline", blocked: true, reset: future, requested: 1, failover: true, rateLimit: true, reason: "blocked_feature", extra: map[string]any{
			"chatgpt_blocked_image_gen_resets_at": future, "chatgpt_init_updated_at": now.Format(time.RFC3339),
		}},
		{name: "explicit unknown blocks future limits fallback", blocked: true, reset: future, requested: 1, failover: true, reason: "blocked_feature", extra: map[string]any{
			"chatgpt_blocked_image_gen_resets_at": nil,
		}},
		{name: "explicit unknown blocks elapsed limits fallback", blocked: true, reset: now.Add(-time.Hour).Format(time.RFC3339), requested: 1, failover: true, reason: "blocked_feature", extra: map[string]any{
			"chatgpt_blocked_image_gen_resets_at": nil,
		}},
		{name: "active snapshot predates elapsed reset", blocked: true, requested: 1, extra: map[string]any{
			"chatgpt_blocked_image_gen_resets_at": now.Add(-time.Hour).Format(time.RFC3339), "chatgpt_init_updated_at": now.Add(-2 * time.Hour).Format(time.RFC3339),
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			extra := map[string]any{"chatgpt_blocked_image_gen_active": test.blocked}
			if test.remaining != nil {
				extra["chatgpt_limits_image_gen_remaining"] = test.remaining
			}
			if test.reset != "" {
				extra["chatgpt_limits_image_gen_reset_at"] = test.reset
			}
			for key, value := range test.extra {
				extra[key] = value
			}
			account := &Account{Extra: extra}
			parsed := &OpenAIImagesRequest{N: test.requested}
			decision := (&OpenAIGatewayService{}).chatgptFreeLimitDecisionForRequest(account, parsed, now)
			require.Equal(t, test.failover, decision.ShouldFailover)
			require.Equal(t, test.rateLimit, decision.ShouldRateLimit)
			if !test.failover {
				require.Equal(t, openAIChatGPTInitLimitDecision{}, decision)
				return
			}
			require.Equal(t, chatgptInitFeatureImageGen, decision.Feature)
			require.Equal(t, test.reason, decision.Reason)
			require.Equal(t, test.requested, decision.RequestedUnits)
			if test.remaining == nil {
				require.Nil(t, decision.Remaining)
			} else {
				require.NotNil(t, decision.Remaining)
				require.Equal(t, test.remaining, *decision.Remaining)
			}
			_, explicitUnknown := test.extra["chatgpt_blocked_image_gen_resets_at"]
			explicitUnknown = explicitUnknown && test.extra["chatgpt_blocked_image_gen_resets_at"] == nil
			if test.reset == future && !explicitUnknown {
				require.Equal(t, now.Add(time.Hour), decision.ResetAt)
			} else {
				require.True(t, decision.ResetAt.IsZero())
			}
		})
	}
}

func TestChatGPTFreeLimitDecision_ReferenceQuotaSemantics(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 5, 10, 5, 0, 0, 0, time.UTC)
	future, expired := now.Add(time.Hour).Format(time.RFC3339), now.Format(time.RFC3339)
	for _, test := range []struct {
		name      string
		uploads   any
		images    any
		extra     map[string]any
		feature   string
		reason    string
		rateLimit bool
	}{
		{name: "upload count exactly enough", uploads: 3.0, images: 20.0},
		{name: "upload remaining unknown", images: 20.0},
		{name: "image remaining unknown", uploads: 3.0},
		{name: "image generation remaining does not reject references", uploads: 3.0, images: 0.0},
		{name: "upload count exceeds remaining", uploads: 2.0, images: 20.0, feature: chatgptInitFeatureFileUpload, reason: "request_exceeds_remaining"},
		{name: "upload blocked takes priority", uploads: 3.0, images: 20.0, extra: map[string]any{"chatgpt_blocked_file_upload_active": true, "chatgpt_blocked_image_gen_active": true}, feature: chatgptInitFeatureFileUpload, reason: "blocked_feature", rateLimit: true},
		{name: "upload blocked unknown reset", uploads: 3.0, images: 20.0, extra: map[string]any{"chatgpt_blocked_file_upload_active": true, "chatgpt_limits_file_upload_reset_at": nil}, feature: chatgptInitFeatureFileUpload, reason: "blocked_feature"},
		{name: "image generation explicitly blocked", uploads: 3.0, images: 20.0, extra: map[string]any{"chatgpt_blocked_image_gen_active": true}, feature: chatgptInitFeatureImageGen, reason: "blocked_feature", rateLimit: true},
		{name: "image generation blocked unknown reset", uploads: 3.0, extra: map[string]any{"chatgpt_blocked_image_gen_active": true, "chatgpt_limits_image_gen_reset_at": nil}, feature: chatgptInitFeatureImageGen, reason: "blocked_feature"},
		{name: "expired upload snapshot", uploads: 0.0, images: 20.0, extra: map[string]any{"chatgpt_blocked_file_upload_active": true, "chatgpt_limits_file_upload_reset_at": expired}},
		{name: "expired image generation snapshot", uploads: 3.0, images: 0.0, extra: map[string]any{"chatgpt_blocked_image_gen_active": true, "chatgpt_limits_image_gen_reset_at": expired}},
	} {
		t.Run(test.name, func(t *testing.T) {
			extra := map[string]any{"chatgpt_limits_file_upload_reset_at": future, "chatgpt_limits_image_gen_reset_at": future}
			if test.uploads != nil {
				extra["chatgpt_limits_file_upload_remaining"] = test.uploads
			}
			if test.images != nil {
				extra["chatgpt_limits_image_gen_remaining"] = test.images
			}
			for key, value := range test.extra {
				extra[key] = value
			}
			parsed := &OpenAIImagesRequest{
				N: 1, InputImageURLs: []string{"https://example.com/reference.png"},
				Uploads:      []OpenAIImagesUpload{{FieldName: "image", FileName: "reference.png", ContentType: "image/png", Data: []byte("reference")}},
				MaskImageURL: "https://example.com/mask.png",
			}
			decision := (&OpenAIGatewayService{}).chatgptFreeLimitDecisionForRequest(&Account{Extra: extra}, parsed, now)
			require.Equal(t, test.feature != "", decision.ShouldFailover)
			require.Equal(t, test.rateLimit, decision.ShouldRateLimit)
			require.Equal(t, test.feature, decision.Feature)
			require.Equal(t, test.reason, decision.Reason)
			if test.feature == chatgptInitFeatureFileUpload {
				require.Equal(t, 3, decision.RequestedUnits)
			} else if test.feature == chatgptInitFeatureImageGen {
				require.Equal(t, 1, decision.RequestedUnits)
			}
		})
	}
}

func TestMaybeProbeChatGPTInitForRequestNormalizesCachedReset(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	past, future := now.Add(-time.Hour), now.Add(time.Hour)
	for _, test := range []struct {
		name          string
		oldReset      time.Time
		active        bool
		blockedReset  *time.Time
		limitsReset   *time.Time
		remaining     float64
		streamed      bool
		streamedReset *time.Time
		failover      bool
		rateLimit     bool
		reason        string
	}{
		{name: "inactive uses current limits reset", oldReset: past, limitsReset: &future, failover: true, reason: "request_exceeds_remaining"},
		{name: "inactive available balance", oldReset: past, limitsReset: &future, remaining: 1},
		{name: "active without new reset ignores historical past", oldReset: past, active: true, failover: true, reason: "blocked_feature"},
		{name: "active without new reset ignores historical future", oldReset: future, active: true, failover: true, reason: "blocked_feature"},
		{name: "active explicit elapsed reset", oldReset: future, active: true, blockedReset: &past},
		{name: "active uses current feature limits reset", oldReset: past, active: true, limitsReset: &future, failover: true, rateLimit: true, reason: "blocked_feature"},
		{name: "active explicit future reset", oldReset: past, active: true, blockedReset: &future, failover: true, rateLimit: true, reason: "blocked_feature"},
		{name: "merged streamed remaining stays authoritative", oldReset: past, limitsReset: &future, remaining: 9, streamed: true, failover: true, reason: "request_exceeds_remaining"},
		{name: "active unknown reset ignores expired streamed deadline", oldReset: past, active: true, streamed: true, streamedReset: &past, failover: true, reason: "blocked_feature"},
		{name: "active unknown reset ignores future streamed deadline", oldReset: future, active: true, streamed: true, streamedReset: &future, failover: true, reason: "blocked_feature"},
	} {
		t.Run(test.name, func(t *testing.T) {
			account := &Account{ID: 1301, Platform: PlatformOpenAI, Type: AccountTypeWeb, Extra: map[string]any{
				"chatgpt_blocked_image_gen_resets_at": test.oldReset.Format(time.RFC3339),
				"chatgpt_blocked_image_gen_active":    true,
			}}
			if test.streamed {
				streamedReset := future
				if test.streamedReset != nil {
					streamedReset = *test.streamedReset
				}
				account.Extra["chatgpt_limits_image_gen_remaining"] = 0.0
				account.Extra["chatgpt_limits_image_gen_reset_at"] = streamedReset.Format(time.RFC3339)
				account.Extra["chatgpt_limits_image_gen_observed_at"] = now.Format(time.RFC3339)
			}
			response := map[string]any{"type": "conversation_detail_metadata"}
			if test.active {
				blocked := map[string]any{"name": "image_gen"}
				if test.blockedReset != nil {
					blocked["resets_after"] = test.blockedReset.Format(time.RFC3339)
				}
				response["blocked_features"] = []any{blocked}
			}
			limits := map[string]any{"feature_name": "image_gen", "remaining": test.remaining}
			if test.limitsReset != nil {
				limits["reset_after"] = test.limitsReset.Format(time.RFC3339)
			}
			response["limits_progress"] = []any{limits}
			body := marshalOpenAIImagesTestJSON(t, response)
			calls := 0
			client := newOpenAIImageTestReqClient(t, func(request *http.Request) (*http.Response, error) {
				require.Equal(t, openAIChatGPTConversationInitRequestURL(), request.URL.String())
				calls++
				if calls > 1 {
					return nil, fmt.Errorf("init fixture unavailable")
				}
				return newOpenAIImageTestHTTPResponse(request, http.StatusOK, nil, body), nil
			})
			repo := &chatgptInitProbeRepoStub{}
			svc := &OpenAIGatewayService{accountRepo: repo}
			parsed := &OpenAIImagesRequest{N: 1}
			svc.maybeProbeChatGPTInitForRequest(context.Background(), client, make(http.Header), account, parsed)
			require.Equal(t, 1, calls)
			require.NotNil(t, account.ChatGPTFreeInitUpdatedAt())
			if test.active && test.blockedReset == nil && test.limitsReset == nil {
				require.Contains(t, repo.last, "chatgpt_blocked_image_gen_resets_at")
				require.Nil(t, repo.last["chatgpt_blocked_image_gen_resets_at"])
			} else if !test.active {
				require.Equal(t, test.oldReset.Format(time.RFC3339), account.Extra["chatgpt_blocked_image_gen_resets_at"])
			}
			decision := svc.chatgptFreeLimitDecisionForRequest(account, parsed, now)
			require.Equal(t, test.failover, decision.ShouldFailover)
			require.Equal(t, test.rateLimit, decision.ShouldRateLimit)
			require.Equal(t, test.reason, decision.Reason)
			if test.failover && !test.rateLimit && test.active {
				require.True(t, decision.ResetAt.IsZero())
			}
			if test.rateLimit {
				require.Equal(t, future, decision.ResetAt)
			}
			if test.streamed {
				require.NotNil(t, decision.Remaining)
				require.Zero(t, *decision.Remaining)
				require.Equal(t, 0.0, account.Extra["chatgpt_limits_image_gen_remaining"])
			}
			// JSON reload preserves the difference between a missing legacy reset
			// and an explicit unknown deadline for the current active block.
			persisted, err := json.Marshal(account.Extra)
			require.NoError(t, err)
			reloaded := &Account{ID: account.ID}
			require.NoError(t, json.Unmarshal(persisted, &reloaded.Extra))
			if test.active && test.blockedReset == nil && test.limitsReset == nil {
				value, present := reloaded.Extra["chatgpt_blocked_image_gen_resets_at"]
				require.True(t, present)
				require.Nil(t, value)
			}
			svc.maybeProbeChatGPTInitForRequest(context.Background(), client, make(http.Header), reloaded, parsed)
			require.Equal(t, 1, calls, "the second request uses the same throttled snapshot")
			require.Equal(t, decision, svc.chatgptFreeLimitDecisionForRequest(reloaded, parsed, now))
			otherFeature := []byte(fmt.Sprintf(`{"type":"conversation_detail_metadata","limits_progress":[{"feature_name":"file_upload","remaining":9,"reset_after":%q}]}`, future.Format(time.RFC3339)))
			mergeAccountExtra(reloaded, chatGPTLimitsProgressUpdates(otherFeature, now.Add(time.Minute)))
			require.Equal(t, decision, svc.chatgptFreeLimitDecisionForRequest(reloaded, parsed, now.Add(time.Minute)))
			// A later failed probe keeps the same normalized persisted decision.
			failedProbeService := &OpenAIGatewayService{accountRepo: repo}
			failedProbeService.maybeProbeChatGPTInitForRequest(context.Background(), client, make(http.Header), reloaded, parsed)
			require.Equal(t, 2, calls)
			require.Equal(t, decision, failedProbeService.chatgptFreeLimitDecisionForRequest(reloaded, parsed, now.Add(time.Minute)))
		})
	}
}

func TestChatGPTFreeLimitDecision_UnrelatedSSEDoesNotExtendExpiredBlock(t *testing.T) {
	now := time.Date(2026, 5, 10, 10, 6, 0, 0, time.UTC)
	account := &Account{Extra: map[string]any{
		"chatgpt_blocked_file_upload_active":    true,
		"chatgpt_blocked_file_upload_resets_at": now.Add(-6 * time.Minute).Format(time.RFC3339),
		"chatgpt_limits_file_upload_remaining":  0.0,
		"chatgpt_limits_file_upload_reset_at":   now.Add(-6 * time.Minute).Format(time.RFC3339),
	}}
	update := []byte(fmt.Sprintf(`{"type":"conversation_detail_metadata","limits_progress":[{"feature_name":"image_gen","remaining":9,"reset_after":%q}]}`, now.Add(time.Hour).Format(time.RFC3339)))
	mergeAccountExtra(account, chatGPTLimitsProgressUpdates(update, now.Add(-time.Minute)))
	require.Equal(t, true, account.Extra["chatgpt_blocked_file_upload_active"])
	require.Equal(t, now.Add(-time.Minute), *account.ChatGPTFreeInitUpdatedAt())
	parsed := &OpenAIImagesRequest{N: 1, InputImageURLs: []string{"https://example.com/reference.png"}}
	decision := (&OpenAIGatewayService{}).chatgptFreeLimitDecisionForRequest(account, parsed, now)
	require.Equal(t, openAIChatGPTInitLimitDecision{}, decision)
}

func TestOpenAIChatGPTInitLimitDecisionClientMessage(t *testing.T) {
	t.Parallel()
	remaining := 0.0
	reset := time.Date(2026, 5, 10, 6, 0, 0, 0, time.UTC)
	decision := openAIChatGPTInitLimitDecision{
		Feature: chatgptInitFeatureImageGen, RequestedUnits: 1, Remaining: &remaining, ResetAt: reset, Reason: "blocked_feature",
	}
	require.Equal(t, "本地配额预检: feature=image_gen requested=1 remaining=0 reset=2026-05-10T06:00:00Z reason=blocked_feature", decision.clientMessage())
	decision.Remaining, decision.ResetAt = nil, time.Time{}
	unknown := decision.clientMessage()
	require.Contains(t, unknown, "remaining=unknown reset=unknown")
	decision.Description = "Bearer quota-description-secret\n" + strings.Repeat("补充说明", 100)
	message := decision.clientMessage()
	require.Contains(t, message, "description=")
	require.NotContains(t, message, "quota-description-secret")
	require.NotContains(t, message, "\n")
	require.LessOrEqual(t, len(message), len(unknown)+len(" description=")+256)
}

func TestMarkOpenAIImageBackendLoginRequestCooldown_DefaultsToSixtySecondsAndOnlyBlocksImages(t *testing.T) {
	repo := &chatgptInitProbeRepoStub{}
	svc := &OpenAIGatewayService{accountRepo: repo}
	account := &Account{ID: 127, Platform: PlatformOpenAI, Type: AccountTypeWeb}
	before := time.Now()

	svc.markOpenAIImageBackendLoginRequestCooldown(context.Background(), account)

	require.EqualValues(t, 1, atomic.LoadInt32(&repo.modelCalls))
	require.Equal(t, account.ID, repo.modelID)
	require.Equal(t, openAIImageGenerationRateLimitKey, repo.modelScope)
	require.Contains(t, repo.modelReason, "openai login image request cooldown")
	require.True(t, repo.modelUntil.After(before.Add(55*time.Second)), "until=%s", repo.modelUntil)
	require.True(t, repo.modelUntil.Before(before.Add(65*time.Second)), "until=%s", repo.modelUntil)
	require.Nil(t, account.TempUnschedulableUntil)
	require.Zero(t, account.GetModelRateLimitRemainingTimeWithContext(context.Background(), "gpt-5.4"))
	require.Greater(t, account.GetModelRateLimitRemainingTimeWithContext(WithOpenAIImageGenerationIntent(context.Background()), "gpt-5.4"), 55*time.Second)
}

func TestMarkOpenAIImageBackendWebCooldownExcludesAgentIdentity(t *testing.T) {
	repo := &chatgptInitProbeRepoStub{}
	svc := &OpenAIGatewayService{accountRepo: repo}
	account := &Account{ID: 128, Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{"auth_mode": OpenAIAuthModeAgentIdentity}}
	svc.markOpenAIImageBackendLoginRequestCooldown(context.Background(), account)
	svc.markOpenAIImageBackendLoginRateLimited(context.Background(), account)
	svc.markOpenAIImageBackendLoginRateLimitedByInit(context.Background(), account, time.Now().Add(time.Hour))
	require.Zero(t, atomic.LoadInt32(&repo.modelCalls))
	require.Zero(t, account.GetModelRateLimitRemainingTimeWithContext(WithOpenAIImageGenerationIntent(context.Background()), "gpt-image-2"))
}

func TestMaybeProbeChatGPTInit_PersistsAndUpdatesExtra(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(chatgptInitSampleBody))
	}))
	defer server.Close()

	restore := openAIChatGPTConversationInitURLForTest(server.URL + "/backend-api/conversation/init")
	defer restore()

	repo := &chatgptInitProbeRepoStub{}
	svc := &OpenAIGatewayService{accountRepo: repo}
	account := &Account{ID: 130, Platform: PlatformOpenAI, Type: AccountTypeWeb, Extra: map[string]any{}}

	client := req.C()
	svc.maybeProbeChatGPTInit(context.Background(), client, http.Header{"Authorization": []string{"Bearer test"}}, account)

	require.EqualValues(t, 1, atomic.LoadInt32(&repo.calls))
	require.Contains(t, repo.last, "chatgpt_init_updated_at")
	require.Equal(t, 0.0, repo.last["chatgpt_limits_file_upload_remaining"])
	require.Equal(t, 5.0, repo.last["chatgpt_limits_image_gen_remaining"])
	// Account extra 也应被同步
	require.Equal(t, 0.0, account.Extra["chatgpt_limits_file_upload_remaining"])
}

func TestMaybeProbeChatGPTInit_NilContextPersistsAndUpdatesExtra(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(chatgptInitSampleBody))
	}))
	defer server.Close()

	restore := openAIChatGPTConversationInitURLForTest(server.URL + "/backend-api/conversation/init")
	defer restore()

	repo := &chatgptInitProbeRepoStub{}
	svc := &OpenAIGatewayService{accountRepo: repo}
	account := &Account{ID: 132, Platform: PlatformOpenAI, Type: AccountTypeWeb, Extra: map[string]any{}}
	client := req.C()

	require.NotPanics(t, func() {
		svc.maybeProbeChatGPTInit(nil, client, http.Header{"Authorization": []string{"Bearer test"}}, account)
	})
	require.EqualValues(t, 1, atomic.LoadInt32(&repo.calls))
	require.Contains(t, repo.last, "chatgpt_init_updated_at")
	require.Equal(t, 0.0, account.Extra["chatgpt_limits_file_upload_remaining"])
}

func TestMaybeProbeChatGPTInit_ThrottleSkipsSecondCall(t *testing.T) {
	var requestCount int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&requestCount, 1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(chatgptInitSampleBody))
	}))
	defer server.Close()

	restore := openAIChatGPTConversationInitURLForTest(server.URL + "/backend-api/conversation/init")
	defer restore()

	svc := &OpenAIGatewayService{chatgptInitProbeThrottle: newAccountWriteThrottle(chatgptInitProbeMinInterval)}
	account := &Account{ID: 131, Platform: PlatformOpenAI, Type: AccountTypeWeb, Extra: map[string]any{}}
	client := req.C()

	svc.maybeProbeChatGPTInit(context.Background(), client, http.Header{}, account)
	svc.maybeProbeChatGPTInit(context.Background(), client, http.Header{}, account)
	require.Equal(t, int32(1), atomic.LoadInt32(&requestCount))
}
