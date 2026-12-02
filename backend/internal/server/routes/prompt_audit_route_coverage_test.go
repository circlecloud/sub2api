package routes

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/securityaudit"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestEveryGatewayPOSTRouteIsClassifiedForPromptAuditCoverage(t *testing.T) {
	routeSource, err := os.ReadFile("gateway.go")
	require.NoError(t, err)
	pattern := regexp.MustCompile(`(?:gateway|gemini|r|codexDirect|antigravityV1|antigravityV1Beta)\.POST\("([^"]+)"`)
	matches := pattern.FindAllStringSubmatch(string(routeSource), -1)
	actual := map[string]struct{}{}
	for _, match := range matches {
		actual[match[1]] = struct{}{}
	}

	audited := map[string][]string{
		"/messages":                 {"gateway_handler.go", "openai_gateway_handler.go"},
		"/systemone":                {"gateway_systemone.go"},
		"/responses":                {"gateway_handler_responses.go", "openai_gateway_handler.go"},
		"/responses/*subpath":       {"gateway_handler_responses.go", "openai_gateway_handler.go"},
		"/chat/completions":         {"gateway_handler_chat_completions.go", "openai_chat_completions.go"},
		"/embeddings":               {"openai_embeddings.go"},
		"/alpha/search":             {"openai_alpha_search.go"},
		"/live":                     {"openai_live.go"},
		"/realtime/calls":           {"openai_live.go"},
		"/search":                   {"openai_web_tasks.go"},
		"/ppt/generations":          {"openai_web_tasks.go"},
		"/psd/generations":          {"openai_web_tasks.go"},
		"/images/generations":       {"openai_images.go", "grok_media.go"},
		"/images/edits":             {"openai_images.go", "grok_media.go"},
		"/images/generations/async": {"image_task_handler.go"},
		"/images/edits/async":       {"image_task_handler.go"},
		"/images/batches":           {"batch_image_handler.go"},
		"/videos":                   {"grok_media.go"},
		"/videos/generations":       {"grok_media.go"},
		"/videos/edits":             {"grok_media.go"},
		"/videos/extensions":        {"grok_media.go"},
		"/models/*modelAction":      {"gemini_v1beta_handler.go"},
		"/cachedContents":           {"gemini_cached_contents_handler.go"},
		"/tts":                      {"grok_audio.go"},
		"/web_search":               {"gateway_web_search.go"},
		"/x_search":                 {"gateway_web_search.go"},
	}
	excluded := map[string]string{
		"/messages/count_tokens":     "tokenization only; it does not execute a model request",
		"/files":                     "multipart asset upload accepts only opaque file bytes plus purpose metadata; this request does not execute those bytes as a model prompt",
		"/images/preuploads":         "asset preupload accepts model routing plus opaque image/file bytes or URLs; it has no prompt field and does not execute uploaded content",
		"/images/batches/:id/cancel": "control-plane cancellation with no user prompt",
		"/stt":                       "speech transcription is not a text-generation prompt",
		"/custom-voices":             "voice profile management has no model prompt",
	}

	unclassified := make([]string, 0)
	for route := range actual {
		if _, ok := audited[route]; ok {
			continue
		}
		if _, ok := excluded[route]; ok {
			continue
		}
		unclassified = append(unclassified, route)
	}
	sort.Strings(unclassified)
	require.Empty(t, unclassified, "new gateway POST routes must be audited or explicitly classified with a no-prompt reason")

	for route, files := range audited {
		_, exists := actual[route]
		require.Truef(t, exists, "stale prompt-audit route manifest entry %s", route)
		for _, filename := range files {
			source, readErr := os.ReadFile(filepath.Join("..", "..", "handler", filename))
			require.NoError(t, readErr)
			require.Containsf(t, string(source), "checkSecurityAudit", "%s route handler %s bypasses Coordinator", route, filename)
		}
	}

	for route, reason := range excluded {
		require.NotEmpty(t, strings.TrimSpace(reason))
		_, exists := actual[route]
		require.Truef(t, exists, "stale excluded route %s", route)
	}
}

func TestResponsesWebSocketHasFirstAndSubsequentTurnPromptGates(t *testing.T) {
	routeSource, err := os.ReadFile("gateway.go")
	require.NoError(t, err)
	require.GreaterOrEqual(t, strings.Count(string(routeSource), `.GET("/responses"`), 2)
	handlerSource, err := os.ReadFile(filepath.Join("..", "..", "handler", "openai_gateway_handler.go"))
	require.NoError(t, err)
	wsStart := strings.Index(string(handlerSource), `func (h *OpenAIGatewayHandler) ResponsesWebSocket`)
	require.NotEqual(t, -1, wsStart)
	wsSource := string(handlerSource)[wsStart:]
	requireSourceAnchorsInOrder(t, wsSource,
		"the first response.create prompt gate must run before turn slots and any upstream proxy",
		`h.checkSecurityAuditStage(c, reqLog, apiKey, subject, service.ContentModerationProtocolOpenAIResponses, reqModel, firstMessage, "first_turn")`,
		`h.acquireOpenAIWSGenerationSlot(`,
		`if !ensureUserSlotHeld()`,
		`BeforeRequest: func(turn int, payload []byte, originalModel string) (hookErr error)`,
		`h.checkSecurityAuditStage(c, reqLog, apiKey, subject, service.ContentModerationProtocolOpenAIResponses, model, payload, "subsequent_turn")`,
		`BeforeTurn: func(turn int) (hookErr error)`,
		`attemptHooks.BeforeTurn = func(turn int) (hookErr error)`,
		`if err := hooks.BeforeTurn(turn); err != nil`,
		`h.acquireOpenAIWSGenerationSlot(`,
		`h.acquireOpenAIWSAccountSlotWithQueue(`,
		`ProxyResponsesWebSocketFromClient(`,
	)

	ingressSource, err := os.ReadFile(filepath.Join("..", "..", "service", "openai_ws_forwarder_ingress.go"))
	require.NoError(t, err)
	requireSourceAnchorsInOrder(t, string(ingressSource),
		"HTTP-bridge subsequent turns must pass the prompt gate before dispatch",
		`if turn > 1 && hooks != nil && hooks.BeforeRequest != nil`,
		`hooks.BeforeRequest(turn, currentBridgePayload.rawForHash, currentBridgePayload.originalModel)`,
		`hooks.BeforeTurn(turn)`,
		`result, bridgeErr := s.proxyOpenAIWSHTTPBridgeTurn(`,
	)
	requireSourceAnchorsInOrder(t, string(ingressSource),
		"pooled WebSocket subsequent turns must pass the prompt gate before send-and-relay",
		`if turn > 1 && !skipBeforeTurn && hooks != nil && hooks.BeforeRequest != nil`,
		`hooks.BeforeRequest(turn, currentClientPayload, currentOriginalModel)`,
		`hooks.BeforeTurn(turn)`,
		`result, relayErr := sendAndRelay(`,
	)

	passthroughSource, err := os.ReadFile(filepath.Join("..", "..", "service", "openai_ws_v2_passthrough_adapter.go"))
	require.NoError(t, err)
	requireSourceAnchorsInOrder(t, string(passthroughSource),
		"passthrough subsequent response.create frames must be filtered by the prompt gate before relay",
		`policyClientConn := &openAIWSPolicyEnforcingFrameConn{`,
		`hooks.BeforeRequest(turnNo, payload, requestModelForThisFrame)`,
		`hooks.BeforeTurn(turnNo)`,
		`relayResult, relayExit := openaiwsv2.RunEntry(`,
		`policyClientConn,`,
	)
}

func requireSourceAnchorsInOrder(t *testing.T, source, message string, anchors ...string) {
	t.Helper()
	cursor := 0
	for _, anchor := range anchors {
		relative := strings.Index(source[cursor:], anchor)
		require.NotEqualf(t, -1, relative, "%s: missing semantic anchor %q", message, anchor)
		cursor += relative + len(anchor)
	}
}

func TestPromptAuditAdminRoutesRejectUnauthenticatedAndNonAdminRequests(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	handlers := &handler.Handlers{Admin: &handler.AdminHandlers{
		PromptAudit: securityaudit.NewPromptAdminHandler(nil),
	}}
	adminAuth := servermiddleware.AdminAuthMiddleware(func(c *gin.Context) {
		if c.GetHeader("Authorization") == "" {
			servermiddleware.AbortWithError(c, http.StatusUnauthorized, "UNAUTHORIZED", "Authorization required")
			return
		}
		servermiddleware.AbortWithError(c, http.StatusForbidden, "FORBIDDEN", "Admin access required")
	})
	auditLog := servermiddleware.AuditLogMiddleware(func(c *gin.Context) { c.Next() })
	stepUp := servermiddleware.StepUpAuthMiddleware(func(c *gin.Context) { c.Next() })
	RegisterAdminRoutes(router.Group("/api/v1"), handlers, adminAuth, auditLog, stepUp, nil, nil)

	for _, tc := range []struct {
		name       string
		auth       string
		wantStatus int
	}{
		{name: "unauthenticated", wantStatus: http.StatusUnauthorized},
		{name: "non-admin", auth: "Bearer user-token", wantStatus: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, "/api/v1/admin/prompt-audit/config", nil)
			if tc.auth != "" {
				request.Header.Set("Authorization", tc.auth)
			}
			router.ServeHTTP(recorder, request)
			require.Equal(t, tc.wantStatus, recorder.Code)
		})
	}
}
