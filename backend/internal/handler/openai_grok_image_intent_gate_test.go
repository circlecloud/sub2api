package handler

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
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

func TestOpenAIGatewayHandlerResponses_TextSVGRequiresImagePermission(t *testing.T) {
	for _, body := range []string{
		`{"model":"auto","input":"draw a vector icon","output_format":"svg"}`,
		`{"model":"gpt-5","input":"draw an animation","output_format":"gif"}`,
		`{"model":"gpt-image-2","input":"draw a vector icon","tools":[{"type":"image_generation","model":"gpt-5","output_format":"svg"}]}`,
	} {
		recorder := runOpenAIResponsesImagePermissionGateTest(t, service.PlatformOpenAI, body)
		require.Equal(t, http.StatusForbidden, recorder.Code)
		require.Contains(t, recorder.Body.String(), service.ImageGenerationPermissionMessage())
		require.NotContains(t, recorder.Body.String(), "Image generation concurrency limit exceeded")
	}
	ordinary := runOpenAIResponsesImagePermissionGateTest(t, service.PlatformOpenAI, `{"model":"gpt-5","input":"explain SVG markup"}`)
	require.NotEqual(t, http.StatusForbidden, ordinary.Code)
	require.NotContains(t, ordinary.Body.String(), service.ImageGenerationPermissionMessage())
}

func TestOpenAIGatewayHandlerResponses_PassiveNamespaceDoesNotTrigger403(t *testing.T) {
	passiveNamespace := `{"model":"gpt-5.5","tools":[{"type":"namespace","name":"image_gen","tools":[{"type":"function","name":"imagegen"}]}],"tool_choice":"auto","input":"write code"}`
	rec := runOpenAIResponsesImagePermissionGateTest(t, service.PlatformOpenAI, passiveNamespace)

	require.Equal(t, http.StatusServiceUnavailable, rec.Code,
		"passive image_gen namespace with tool_choice=auto should reach account selection (#4447)")
	require.NotContains(t, rec.Body.String(), service.ImageGenerationPermissionMessage())
}

func TestOpenAIGatewayHandlerResponses_DisabledGroupForwardsCleanedImageTools(t *testing.T) {
	const functionTool = `{"type":"function","name":"shell","description":"Run a command","strict":true,"parameters":{"type":"object","properties":{"command":{"type":"string"}},"required":["command"],"additionalProperties":false}}`
	for _, tc := range []struct {
		name, format, choice, wantChoice string
	}{
		{"omitted choice", "", "", ""},
		{"auto choice", "", `"auto"`, `"auto"`},
		{"none choice", "", `"none"`, `"none"`},
		{"svg auto", "svg", `"auto"`, `"auto"`},
		{"gif auto", "gif", `"auto"`, `"auto"`},
		{"allowed mixed", "svg", `{"type":"allowed_tools","mode":"required","tools":[{"type":"image_generation"},{"type":"function","name":"shell"}]}`, `{"type":"allowed_tools","mode":"required","tools":[{"type":"function","name":"shell"}]}`},
		{"allowed image only", "gif", `{"type":"allowed_tools","mode":"auto","tools":[{"type":"image_generation"}]}`, `"auto"`},
		{"allowed text only", "svg", `{"type":"allowed_tools","mode":"required","tools":[{"type":"function","name":"shell"}]}`, `{"type":"allowed_tools","mode":"required","tools":[{"type":"function","name":"shell"}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			groupID := int64(6301)
			upstream := &openAIHandlerHTTPUpstreamStub{statusCode: http.StatusOK, headers: http.Header{"Content-Type": {"application/json"}}, body: `{"id":"resp_text","object":"response","status":"completed","model":"gpt-5.5","output":[{"id":"msg_text","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"text response","annotations":[]}]}],"usage":{"input_tokens":1,"output_tokens":1}}`}
			h := newOpenAIHandlerForEndpointCapabilityTestWithUpstream(t, []service.Account{{
				ID: 6304, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
				Status: service.StatusActive, Schedulable: true, Concurrency: 1,
				GroupIDs: []int64{groupID}, Credentials: map[string]any{"api_key": "fixture-key"},
			}}, &config.Config{}, upstream)
			imageTool := `{"type":"image_generation"}`
			if tc.format != "" {
				imageTool = fmt.Sprintf(`{"type":"image_generation","output_format":%q}`, tc.format)
			}
			choiceField := ""
			if tc.choice != "" {
				choiceField = `,"tool_choice":` + tc.choice
			}
			body := fmt.Sprintf(`{"model":"gpt-5.5","input":"write code","stream":false,"tools":[%s,%s]%s}`, imageTool, functionTool, choiceField)
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
				ID: 6303, GroupID: &groupID, User: &service.User{ID: 1, Status: service.StatusActive},
				Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI},
			})
			c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 1, Concurrency: 1})
			h.Responses(c)
			require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
			require.Equal(t, "text response", gjson.Get(recorder.Body.String(), "output.0.content.0.text").String())
			require.Len(t, upstream.bodies, 1)
			require.Equal(t, int64(6304), upstream.lastAccountID)
			require.Equal(t, "/v1/responses", upstream.lastReq.URL.Path)
			require.Equal(t, "Bearer fixture-key", upstream.lastReq.Header.Get("Authorization"))
			require.JSONEq(t, "["+functionTool+"]", gjson.GetBytes(upstream.lastBody, "tools").Raw)
			require.NotContains(t, string(upstream.lastBody), "image_generation")
			choice := gjson.GetBytes(upstream.lastBody, "tool_choice")
			if tc.wantChoice == "" {
				require.False(t, choice.Exists())
			} else {
				require.JSONEq(t, tc.wantChoice, choice.Raw)
			}
			require.False(t, service.IsExplicitImageGenerationIntent("/v1/responses", "gpt-5.5", upstream.lastBody))
		})
	}
}

func TestOpenAIResponsesWebSocket_ImageGenerationDisabledPolicy(t *testing.T) {
	first := `{"type":"response.create","model":"gpt-5.4","input":"write code","tools":[{"type":"image_generation","output_format":"svg"},{"type":"function","name":"image_search"}],"tool_choice":"auto"}`
	second := `{"type":"response.create","input":"continue","tools":[{"type":"image_generation","output_format":"gif"},{"type":"function","name":"image_search"}],"tool_choice":{"type":"allowed_tools","mode":"required","tools":[{"type":"image_generation"},{"type":"function","name":"image_search"}]}}`
	for _, mode := range []string{service.OpenAIWSIngressModePassthrough, service.OpenAIWSIngressModeDedicated} {
		for _, allowed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/allowed=%t", mode, allowed), func(t *testing.T) {
				got := runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
					firstPayload: first, secondPayload: second, ingressMode: mode,
					group: &service.Group{ID: 4201, Platform: service.PlatformOpenAI, AllowImageGeneration: allowed},
				})
				require.Len(t, got.upstreamPayloads, 2)
				require.Len(t, got.clientEvents, 2)
				for i, payload := range got.upstreamPayloads {
					if allowed {
						original := first
						if i == 1 {
							original = second
						}
						require.JSONEq(t, gjson.Get(original, "tools").Raw, gjson.GetBytes(payload, "tools").Raw)
						require.JSONEq(t, gjson.Get(original, "tool_choice").Raw, gjson.GetBytes(payload, "tool_choice").Raw)
						continue
					}
					require.JSONEq(t, `[{"type":"function","name":"image_search"}]`, gjson.GetBytes(payload, "tools").Raw)
					want := `"auto"`
					if i == 1 {
						want = `{"type":"allowed_tools","mode":"required","tools":[{"type":"function","name":"image_search"}]}`
					}
					require.JSONEq(t, want, gjson.GetBytes(payload, "tool_choice").Raw)
					require.False(t, service.IsExplicitImageGenerationIntent("/v1/responses", "gpt-5.4", payload))
				}
			})
		}
		for _, tc := range []struct {
			name, first, second string
			firstBlocked        bool
		}{
			{"image model", `{"type":"response.create","model":"gpt-image-2","input":"draw"}`, "", true},
			{"explicit format next turn", first, `{"type":"response.create","input":"draw","output_format":"gif"}`, false},
		} {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
					firstPayload: tc.first, secondPayload: tc.second, ingressMode: mode,
					group:                   &service.Group{ID: 4201, Platform: service.PlatformOpenAI},
					firstFrameCloseExpected: tc.firstBlocked, secondTurnCloseExpected: !tc.firstBlocked,
					closeReason: service.ImageGenerationPermissionMessage(),
				})
			})
		}
	}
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
