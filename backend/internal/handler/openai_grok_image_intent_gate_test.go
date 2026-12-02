package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestOpenAIGatewayHandlerResponses_GrokPassiveImageToolDeclarationBypassesPermissionGate(t *testing.T) {
	body := `{"model":"grok-4.5","tools":[{"type":"namespace","name":"image_gen","tools":[{"type":"function","name":"imagegen"}]}],"tool_choice":"auto","input":"write code"}`
	rec := runOpenAIResponsesImagePermissionGateTest(t, service.PlatformGrok, body)

	require.Equal(t, http.StatusBadGateway, rec.Code)
	require.NotContains(t, rec.Body.String(), service.ImageGenerationPermissionMessage())
}

func TestOpenAIGatewayHandlerResponses_GrokResponsesLiteImageToolDeclarationBypassesPermissionGate(t *testing.T) {
	body := `{"model":"grok-4.5","tool_choice":"auto","input":[{"type":"additional_tools","tools":[{"type":"namespace","name":"image_gen","tools":[{"type":"function","name":"imagegen"}]}]},{"type":"message","role":"user","content":"write code"}]}`
	rec := runOpenAIResponsesImagePermissionGateTest(t, service.PlatformGrok, body)

	require.Equal(t, http.StatusBadGateway, rec.Code)
	require.NotContains(t, rec.Body.String(), service.ImageGenerationPermissionMessage())
}

func TestOpenAIGatewayHandlerResponses_DisabledGroupSoftensPassiveImageTools(t *testing.T) {
	tests := []struct {
		name       string
		platform   string
		body       string
		wantStatus int
	}{
		{
			name:       "Grok native image_generation declaration",
			platform:   service.PlatformGrok,
			body:       `{"model":"grok-4.5","tools":[{"type":"image_generation"},{"type":"function","name":"shell"}],"tool_choice":"auto","input":"write code"}`,
			wantStatus: http.StatusBadGateway,
		},
		{
			name:       "OpenAI image wording with native image_generation declaration",
			platform:   service.PlatformOpenAI,
			body:       `{"model":"gpt-5.5","tools":[{"type":"image_generation","model":"gpt-image-2"},{"type":"function","name":"shell"}],"tool_choice":"auto","input":"draw a cat"}`,
			wantStatus: http.StatusServiceUnavailable,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := runOpenAIResponsesImagePermissionGateTest(t, tt.platform, tt.body)

			// The image limiter is deliberately saturated by the helper. Reaching
			// account selection proves the passive image tool was removed and the
			// request no longer carries image intent at the handler boundary.
			require.Equal(t, tt.wantStatus, rec.Code)
			require.NotContains(t, rec.Body.String(), service.ImageGenerationPermissionMessage())
			require.NotContains(t, rec.Body.String(), "Image generation concurrency limit exceeded")
		})
	}
}

func TestOpenAIGatewayHandlerResponses_DisabledGroupSoftensImageToolChoice(t *testing.T) {
	tests := []struct {
		name       string
		platform   string
		body       string
		wantStatus int
	}{
		{
			name:       "native tool choice",
			platform:   service.PlatformOpenAI,
			body:       `{"model":"gpt-5.5","tools":[{"type":"image_generation"}],"tool_choice":{"type":"image_generation"},"input":"draw a cat"}`,
			wantStatus: http.StatusServiceUnavailable,
		},
		{
			name:       "namespace tool choice",
			platform:   service.PlatformGrok,
			body:       `{"model":"grok-4.5","tools":[{"type":"namespace","name":"image_gen"}],"tool_choice":{"type":"namespace","name":"image_gen"},"input":"write code"}`,
			wantStatus: http.StatusBadGateway,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := runOpenAIResponsesImagePermissionGateTest(t, tt.platform, tt.body)

			require.Equal(t, tt.wantStatus, rec.Code)
			require.NotContains(t, rec.Body.String(), service.ImageGenerationPermissionMessage())
			require.NotContains(t, rec.Body.String(), "Image generation concurrency limit exceeded")
		})
	}
}

func TestOpenAIGatewayHandlerResponses_DisabledGroupStillRejectsImageModel(t *testing.T) {
	rec := runOpenAIResponsesImagePermissionGateTest(t, service.PlatformOpenAI, `{"model":"gpt-image-2","input":"draw a cat"}`)

	require.Equal(t, http.StatusForbidden, rec.Code)
	require.Contains(t, rec.Body.String(), service.ImageGenerationPermissionMessage())
}

func TestOpenAIGatewayHandlerResponses_PassiveNamespaceDoesNotTrigger403(t *testing.T) {
	passiveNamespace := `{"model":"gpt-5.5","tools":[{"type":"namespace","name":"image_gen","tools":[{"type":"function","name":"imagegen"}]}],"tool_choice":"auto","input":"write code"}`
	rec := runOpenAIResponsesImagePermissionGateTest(t, service.PlatformOpenAI, passiveNamespace)

	require.NotEqual(t, http.StatusForbidden, rec.Code,
		"passive image_gen namespace with tool_choice=auto should not trigger 403 (#4447)")
}

func runOpenAIResponsesImagePermissionGateTest(t *testing.T, platform string, body string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	groupID := int64(6301)
	userID := int64(6302)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		ID:      6303,
		GroupID: &groupID,
		Group: &service.Group{
			ID:                   groupID,
			Platform:             platform,
			AllowImageGeneration: false,
		},
		User: &service.User{ID: userID, Status: service.StatusActive},
	})
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: userID, Concurrency: 1})

	limiter := &imageConcurrencyLimiter{}
	release, acquired := limiter.TryAcquire(true, 1)
	require.True(t, acquired)
	defer release()
	cfg := &config.Config{}
	cfg.Gateway.ImageConcurrency = config.ImageConcurrencyConfig{
		Enabled:               true,
		MaxConcurrentRequests: 1,
		OverflowMode:          config.ImageConcurrencyOverflowModeReject,
	}
	h := &OpenAIGatewayHandler{
		gatewayService:      &service.OpenAIGatewayService{},
		billingCacheService: service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, &config.Config{RunMode: config.RunModeSimple}, nil),
		apiKeyService:       &service.APIKeyService{},
		concurrencyHelper: &ConcurrencyHelper{concurrencyService: service.NewConcurrencyService(
			&helperConcurrencyCacheStub{userSeq: []bool{true}},
		)},
		cfg:          cfg,
		imageLimiter: limiter,
	}

	h.Responses(c)
	return rec
}
