package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestMultiGroupRouteActualAccountAndModelFailuresReachClientAndOps(t *testing.T) {
	gin.SetMode(gin.TestMode)
	setupOpsErrorLogTestQueue(t, 1)
	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	groups := []*service.Group{
		{ID: 101, Name: "Pro", Platform: service.PlatformOpenAI, Status: service.StatusActive},
		{ID: 27, Name: "Luna专用分组", Platform: service.PlatformOpenAI, Status: service.StatusActive},
		{ID: 19, Name: "特价Plus", Status: service.StatusDisabled},
		{ID: 21, Name: "福利分组(随时暴毙)", Status: service.StatusDisabled},
		{ID: 4, Name: "Plus", Status: service.StatusDisabled},
	}
	state := service.NewAPIKeyGroupRouteState(groups)
	candidates := []*service.APIKeyGroupSelection{{Group: groups[0], SortOrder: 0}, {Group: groups[1], SortOrder: 1}}
	for i, selection := range candidates {
		state.SetSelectionAt(i, selection)
	}
	for i := 2; i < len(groups); i++ {
		state.RecordFailure(i, service.GroupFailurePhaseSelector, service.GroupFailureCodeDisabled, "", nil)
	}
	router := gin.New()
	router.Use(OpsErrorLoggerMiddleware(ops))
	router.POST("/v1/responses", func(c *gin.Context) {
		key := &service.APIKey{Group: groups[0], GroupID: &groups[0].ID, User: &service.User{ID: 7, Balance: 10}}
		c.Set(string(middleware2.ContextKeyAPIKey), key)
		c.Set(string(middleware2.ContextKeyBillingGroupCandidates), candidates)
		c.Set(string(middleware2.ContextKeyBillingGroupSelection), candidates[0])
		c.Set(string(middleware2.ContextKeyBillingGroupRouteState), state)
		_, done := middleware2.CaptureBillingGroupRequestModels(c)
		require.True(t, done)
		require.True(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, service.ErrNoAvailableAccounts, false, false, nil))
		require.Equal(t, int64(27), key.Group.ID)
		modelErr := service.NewChannelModelRestrictionError(27, groups[1].Name, "gpt-6.1-sol", "mapped-internal-model")
		service.SetOpsOpenAIAccountSelectFailure(c, service.OpenAIAccountScheduleDecision{FailureReason: service.OpenAISelectionFailureReasonChannelModelRestricted}, modelErr, 0)
		require.False(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, modelErr, false, false, nil))
		require.True(t, (&OpenAIGatewayHandler{}).handleOpenAIMultiGroupRouteUnavailable(c, false))
	})
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"gpt-6.1-sol"}`)))
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	parsed := parseOpsErrorResponse(w.Body.Bytes())
	require.Equal(t, "模型 gpt-6.1-sol 无可用分组: 分组 Pro(#101) 无可用账号, 分组 Luna专用分组(#27) 不支持当前模型", parsed.Message)
	require.Len(t, parsed.Metadata["group_failures"], 2)
	for _, disabled := range []string{"特价Plus", "福利分组", "Plus(#4)"} {
		require.NotContains(t, w.Body.String(), disabled)
	}
	require.Equal(t, int64(1), OpsErrorLogQueueLength())
	entry := (<-opsErrorLogQueue).entry
	require.Equal(t, parsed.Message, entry.ErrorMessage)
	require.Contains(t, entry.ErrorBody, "group_route_failures")
	require.Contains(t, entry.ErrorBody, "NO_AVAILABLE_ACCOUNTS")
	require.Contains(t, entry.ErrorBody, "GROUP_REQUEST_NOT_SUPPORTED")
	require.Contains(t, entry.ErrorBody, "GROUP_DISABLED")
}

func TestMultiGroupRouteUnavailableProtocolEnvelopes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	model := "公开\"模型\\\n\t" + strings.Repeat("模", 130)

	t.Run("OpenAI", func(t *testing.T) {
		c, w := multiGroupRouteErrorContext(t, "/v1/chat/completions")
		setOpsRequestContext(c, model, false)
		h := &OpenAIGatewayHandler{}
		require.True(t, h.handleOpenAIMultiGroupRouteUnavailable(c, false))
		require.Equal(t, http.StatusServiceUnavailable, w.Code)
		payload := decodeJSONMap(t, w)
		errorPayload := payload["error"].(map[string]any)
		assertMultiGroupRouteErrorModelAndMetadata(t, c, errorPayload)
		require.Equal(t, "api_error", errorPayload["type"])
		require.Equal(t, "multi_group_route_unavailable", errorPayload["reason"])
		require.Len(t, errorPayload["metadata"].(map[string]any)["group_failures"], 2)
	})

	t.Run("Anthropic", func(t *testing.T) {
		c, w := multiGroupRouteErrorContext(t, "/v1/messages")
		setOpsRequestContext(c, model, false)
		h := &OpenAIGatewayHandler{}
		require.True(t, h.handleAnthropicMultiGroupRouteUnavailable(c, false))
		require.Equal(t, http.StatusServiceUnavailable, w.Code)
		payload := decodeJSONMap(t, w)
		require.Equal(t, "error", payload["type"])
		errorPayload := payload["error"].(map[string]any)
		assertMultiGroupRouteErrorModelAndMetadata(t, c, errorPayload)
		require.Equal(t, "api_error", errorPayload["type"])
		require.Equal(t, "multi_group_route_unavailable", errorPayload["reason"])
	})

	t.Run("Responses", func(t *testing.T) {
		c, w := multiGroupRouteErrorContext(t, "/v1/responses")
		setOpsRequestContext(c, model, false)
		h := &GatewayHandler{}
		h.responsesNoAvailableAccountsResponse(c, http.StatusServiceUnavailable, nil, nil, "gpt-test", service.OpenAIAccountScheduleDecision{}, service.ErrNoAvailableAccounts, 0)
		require.Equal(t, http.StatusServiceUnavailable, w.Code)
		payload := decodeJSONMap(t, w)
		errorPayload := payload["error"].(map[string]any)
		assertMultiGroupRouteErrorModelAndMetadata(t, c, errorPayload)
		require.Equal(t, "api_error", errorPayload["code"])
		require.Equal(t, "multi_group_route_unavailable", errorPayload["reason"])
	})

	t.Run("Gemini", func(t *testing.T) {
		c, w := multiGroupRouteErrorContext(t, "/v1beta/models/gemini:generateContent")
		setOpsRequestContext(c, model, false)
		require.True(t, (&GatewayHandler{}).handleGeminiMultiGroupRouteUnavailable(c, false))
		require.Equal(t, http.StatusServiceUnavailable, w.Code)
		payload := decodeJSONMap(t, w)
		errorPayload := payload["error"].(map[string]any)
		assertMultiGroupRouteErrorModelAndMetadata(t, c, errorPayload)
		require.Equal(t, float64(http.StatusServiceUnavailable), errorPayload["code"])
		require.Equal(t, "INTERNAL", errorPayload["status"])
		require.Equal(t, "multi_group_route_unavailable", errorPayload["reason"])
	})
}

func TestMultiGroupRouteFundingOpsClassificationAcrossProtocols(t *testing.T) {
	for _, protocol := range []struct {
		name  string
		path  string
		write func(*gin.Context) bool
	}{
		{"OpenAI", "/v1/chat/completions", func(c *gin.Context) bool {
			return (&OpenAIGatewayHandler{}).handleOpenAIMultiGroupRouteUnavailable(c, false)
		}},
		{"Responses", "/v1/responses", func(c *gin.Context) bool { return (&GatewayHandler{}).handleMultiGroupRouteUnavailable(c, false) }},
		{"Anthropic", "/v1/messages", func(c *gin.Context) bool {
			return (&OpenAIGatewayHandler{}).handleAnthropicMultiGroupRouteUnavailable(c, false)
		}},
		{"Gemini", "/v1beta/models/gemini:generateContent", func(c *gin.Context) bool { return (&GatewayHandler{}).handleGeminiMultiGroupRouteUnavailable(c, false) }},
	} {
		for _, tc := range []struct {
			name      string
			first     error
			second    string
			wantType  string
			wantQuota bool
		}{
			{"subscription exhausted and disabled", service.ErrInsufficientBalance.WithMetadata(map[string]string{"subscription_quota_exhausted": "true"}), service.GroupFailureCodeDisabled, "subscription_error", true},
			{"balance and disabled", service.ErrInsufficientBalance, service.GroupFailureCodeDisabled, "billing_error", true},
			{"limit and disabled", service.ErrDailyLimitExceeded, service.GroupFailureCodeDisabled, "subscription_error", true},
			{"all disabled", nil, service.GroupFailureCodeDisabled, "api_error", false},
			{"balance and account unavailable", service.ErrInsufficientBalance, service.GroupFailureCodeNoAvailableAccounts, "api_error", false},
			{"balance and service failure", service.ErrInsufficientBalance, service.GroupFailureCodeServiceUnavailable, "api_error", false},
			{"balance and unsupported request", service.ErrInsufficientBalance, service.GroupFailureCodeRequestNotSupported, "api_error", false},
			{"balance and permission denied", service.ErrInsufficientBalance, service.GroupFailureCodeNotAllowed, "api_error", false},
			{"expired subscription and disabled", service.ErrSubscriptionExpired, service.GroupFailureCodeDisabled, "api_error", false},
		} {
			t.Run(protocol.name+"/"+tc.name, func(t *testing.T) {
				setupOpsErrorLogTestQueue(t, 1)
				ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
				router := gin.New()
				router.Use(OpsErrorLoggerMiddleware(ops))
				var state *service.APIKeyGroupRouteState
				router.POST(protocol.path, func(c *gin.Context) {
					state = service.NewAPIKeyGroupRouteState([]*service.Group{{ID: 5, Name: "NarraFork"}, {ID: 21, Name: "福利分组(随时暴毙)"}, {ID: 4, Name: "Plus"}, {ID: 19, Name: "特价 Plus"}})
					if tc.first == nil {
						state.RecordFailure(0, service.GroupFailurePhaseSelector, service.GroupFailureCodeDisabled, "", nil)
					} else {
						state.RecordFailureFromError(0, service.GroupFailurePhaseSelector, tc.first)
					}
					state.RecordFailure(1, service.GroupFailurePhaseHandler, tc.second, "", nil)
					state.RecordFailure(2, service.GroupFailurePhaseSelector, service.GroupFailureCodeDisabled, "", nil)
					state.RecordFailure(3, service.GroupFailurePhaseSelector, service.GroupFailureCodeDisabled, "", nil)
					c.Set(string(middleware2.ContextKeyBillingGroupRouteState), state)
					require.True(t, protocol.write(c))
				})
				w := httptest.NewRecorder()
				router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, protocol.path, nil))
				require.Equal(t, state.HTTPStatus(), w.Code)
				require.Equal(t, int64(1), OpsErrorLogQueueLength())
				entry := (<-opsErrorLogQueue).entry
				require.Equal(t, tc.wantType, entry.ErrorType)
				require.Equal(t, tc.wantQuota, entry.IsBusinessLimited)
				if tc.wantQuota {
					require.Equal(t, http.StatusForbidden, w.Code)
					require.Equal(t, "request", entry.ErrorPhase)
					require.Equal(t, "client", entry.ErrorOwner)
					require.Equal(t, "client_request", entry.ErrorSource)
					require.Equal(t, "P3", entry.Severity)
				}
				parsed := parseOpsErrorResponse(w.Body.Bytes())
				require.Equal(t, "api_error", parsed.ErrorType)
				require.Equal(t, "multi_group_route_unavailable", parsed.Reason)
				require.Len(t, parsed.Metadata["group_failures"], len(state.PublicFailures()))
				require.Contains(t, entry.ErrorBody, "group_route_failures")
				if tc.name == "subscription exhausted and disabled" {
					require.Contains(t, entry.ErrorMessage, "NarraFork(#5) 订阅额度已用完")
				}
			})
		}
	}
}

func TestMultiGroupRouteUnavailableDoesNotWriteAfterStreamStarted(t *testing.T) {
	c, w := multiGroupRouteErrorContext(t, "/v1/responses")
	setOpsRequestContext(c, "public-model", true)
	h := &OpenAIGatewayHandler{}

	require.False(t, h.handleOpenAIMultiGroupRouteUnavailable(c, true))
	require.Equal(t, 0, w.Body.Len())
}

func TestMultiGroupRouteUnavailableStreamingModelMessage(t *testing.T) {
	for _, tc := range []struct {
		name      string
		path      string
		responses bool
		write     func(*gin.Context, int, string, gin.H)
	}{
		{name: "OpenAI", path: "/v1/chat/completions", write: func(c *gin.Context, status int, message string, metadata gin.H) {
			(&OpenAIGatewayHandler{}).handleStreamingAwareErrorWithMetadata(c, status, "api_error", message, "multi_group_route_unavailable", metadata, true)
		}},
		{name: "Anthropic", path: "/v1/messages", write: func(c *gin.Context, status int, message string, metadata gin.H) {
			(&OpenAIGatewayHandler{}).anthropicStreamingAwareErrorWithMetadata(c, status, "api_error", message, "multi_group_route_unavailable", metadata, true)
		}},
		{name: "Responses", path: "/v1/responses", responses: true, write: func(c *gin.Context, status int, message string, metadata gin.H) {
			(&GatewayHandler{}).handleStreamingAwareErrorWithMetadata(c, status, "api_error", message, "multi_group_route_unavailable", metadata, true)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, w := multiGroupRouteErrorContext(t, tc.path)
			setOpsRequestContext(c, "公开\"模型\\\n\t"+strings.Repeat("模", 130), true)
			status, message, metadata, ok := multiGroupRouteUnavailableDetails(c)
			require.True(t, ok)
			tc.write(c, status, message, metadata)
			if tc.responses {
				require.Contains(t, w.Body.String(), "event: response.failed\n")
			} else {
				require.Contains(t, w.Body.String(), "event: error\n")
			}
			var payload map[string]any
			for _, line := range strings.Split(w.Body.String(), "\n") {
				if strings.HasPrefix(line, "data: ") {
					require.NoError(t, json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &payload))
				}
			}
			require.NotNil(t, payload)
			if tc.responses {
				payload = payload["response"].(map[string]any)
			}
			errorPayload := payload["error"].(map[string]any)
			assertMultiGroupRouteErrorModelAndMetadata(t, c, errorPayload)
		})
	}
}

func TestMultiGroupRouteUnavailableCompactKeepaliveWritesModelResponseFailed(t *testing.T) {
	c, w := multiGroupRouteErrorContext(t, EndpointResponses)
	setOpsRequestContext(c, "公开\"模型\\\n\t"+strings.Repeat("模", 130), true)
	service.MarkOpenAICompactClientStream(c)
	stop := service.StartOpenAICompactSSEKeepalive(c, 5*time.Millisecond)
	defer stop()
	require.Eventually(t, c.Writer.Written, time.Second, time.Millisecond)

	require.True(t, (&OpenAIGatewayHandler{}).handleOpenAIMultiGroupRouteUnavailable(c, false))
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, 1, strings.Count(w.Body.String(), "event: response.failed\n"))
	require.NotContains(t, w.Body.String(), "event: error\n")
	var payload map[string]any
	for _, line := range strings.Split(w.Body.String(), "\n") {
		if strings.HasPrefix(line, "data: ") {
			require.NoError(t, json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &payload))
		}
	}
	require.NotNil(t, payload)
	response := payload["response"].(map[string]any)
	errorPayload := response["error"].(map[string]any)
	require.NotContains(t, errorPayload, "type")
	require.Equal(t, "server_error", errorPayload["code"])
	assertMultiGroupRouteErrorModelAndMetadata(t, c, errorPayload)
}

func TestMultiGroupRouteFundingOpsClassificationAfterCompactKeepalive(t *testing.T) {
	for _, tc := range []struct {
		name               string
		cause              error
		second             string
		wantType           string
		wantBusiness       bool
		wantPublicFailures int
	}{
		{"subscription exhausted", service.ErrInsufficientBalance.WithMetadata(map[string]string{"subscription_quota_exhausted": "true"}), service.GroupFailureCodeDisabled, "subscription_error", true, 1},
		{"balance insufficient", service.ErrInsufficientBalance, service.GroupFailureCodeDisabled, "billing_error", true, 1},
		{"all disabled", nil, service.GroupFailureCodeDisabled, "service_unavailable_error", false, 0},
		{"no available accounts", service.ErrInsufficientBalance, service.GroupFailureCodeNoAvailableAccounts, "service_unavailable_error", false, 2},
		{"service unavailable", service.ErrInsufficientBalance, service.GroupFailureCodeServiceUnavailable, "service_unavailable_error", false, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupOpsErrorLogTestQueue(t, 1)
			ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
			router := gin.New()
			router.Use(OpsErrorLoggerMiddleware(ops))
			router.POST(EndpointResponses, func(c *gin.Context) {
				state := service.NewAPIKeyGroupRouteState([]*service.Group{{ID: 5, Name: "NarraFork"}, {ID: 21, Name: "福利分组(随时暴毙)"}})
				if tc.cause != nil {
					state.RecordFailureFromError(0, service.GroupFailurePhaseSelector, tc.cause)
				} else {
					state.RecordFailure(0, service.GroupFailurePhaseSelector, service.GroupFailureCodeDisabled, "", nil)
				}
				state.RecordFailure(1, service.GroupFailurePhaseHandler, tc.second, "", nil)
				c.Set(string(middleware2.ContextKeyBillingGroupRouteState), state)
				setOpsRequestContext(c, "public-model", true)
				service.MarkOpenAICompactClientStream(c)
				stop := service.StartOpenAICompactSSEKeepalive(c, 5*time.Millisecond)
				defer stop()
				require.Eventually(t, c.Writer.Written, time.Second, time.Millisecond)
				require.True(t, (&OpenAIGatewayHandler{}).handleOpenAIMultiGroupRouteUnavailable(c, false))
			})
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, EndpointResponses, nil))
			require.Equal(t, http.StatusOK, w.Code)
			require.Equal(t, 1, strings.Count(w.Body.String(), "event: response.failed\n"))
			require.NotContains(t, w.Body.String(), "event: error\n")
			parsed := parseOpsErrorResponse(w.Body.Bytes())
			require.True(t, parsed.StreamFailure)
			require.Equal(t, "server_error", parsed.Code)
			require.Equal(t, "multi_group_route_unavailable", parsed.Reason)
			require.Len(t, parsed.Metadata["group_failures"], tc.wantPublicFailures)
			require.Equal(t, int64(1), OpsErrorLogQueueLength())
			entry := (<-opsErrorLogQueue).entry
			var diagnostic struct {
				GroupRouteFailures []service.APIKeyGroupFailure `json:"group_route_failures"`
			}
			var logged map[string]json.RawMessage
			if json.Unmarshal([]byte(entry.ErrorBody), &logged) == nil && len(logged["openai_account_select_failure"]) > 0 {
				require.NoError(t, json.Unmarshal(logged["openai_account_select_failure"], &diagnostic))
			} else {
				parts := strings.SplitN(entry.ErrorBody, "\n\nopenai_account_select_failure=", 2)
				require.Len(t, parts, 2)
				require.NoError(t, json.Unmarshal([]byte(parts[1]), &diagnostic))
			}
			require.Len(t, diagnostic.GroupRouteFailures, 2)
			require.Equal(t, int64(5), diagnostic.GroupRouteFailures[0].GroupID)
			require.Equal(t, int64(21), diagnostic.GroupRouteFailures[1].GroupID)
			require.Equal(t, tc.second, diagnostic.GroupRouteFailures[1].Code)
			require.Equal(t, tc.wantType, entry.ErrorType)
			require.Equal(t, tc.wantBusiness, entry.IsBusinessLimited)
			if tc.wantBusiness {
				require.Equal(t, "request", entry.ErrorPhase)
				require.Equal(t, "client", entry.ErrorOwner)
				require.Equal(t, "client_request", entry.ErrorSource)
				require.Equal(t, "P3", entry.Severity)
			}
		})
	}
}

func TestMultiGroupRouteStreamOpsRequiresTrustedLocalFundingClassification(t *testing.T) {
	for _, tc := range []struct {
		name      string
		reason    string
		withRoute bool
		localType string
		localCode string
		upstream  bool
		wantType  string
		wantPhase string
		wantOwner string
	}{
		{"provider terminal", "provider_failure", true, "subscription_error", service.GroupFailureCodeUsageLimitExceeded, true, "service_unavailable_error", "upstream", "provider"},
		{"no route", "multi_group_route_unavailable", false, "subscription_error", service.GroupFailureCodeUsageLimitExceeded, false, "service_unavailable_error", "internal", "platform"},
		{"mismatched local marker", "multi_group_route_unavailable", true, "billing_error", service.GroupFailureCodeInsufficientBalance, false, "service_unavailable_error", "internal", "platform"},
		{"upstream attribution", "multi_group_route_unavailable", true, "subscription_error", service.GroupFailureCodeUsageLimitExceeded, true, "subscription_error", "upstream", "provider"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupOpsErrorLogTestQueue(t, 1)
			ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
			router := gin.New()
			router.Use(OpsErrorLoggerMiddleware(ops))
			router.POST(EndpointResponses, func(c *gin.Context) {
				if tc.withRoute {
					state := service.NewAPIKeyGroupRouteState([]*service.Group{{ID: 5}, {ID: 21}})
					state.RecordFailureFromError(0, service.GroupFailurePhaseSelector, service.ErrInsufficientBalance.WithMetadata(map[string]string{"subscription_quota_exhausted": "true"}))
					state.RecordFailure(1, service.GroupFailurePhaseSelector, service.GroupFailureCodeDisabled, "", nil)
					c.Set(string(middleware2.ContextKeyBillingGroupRouteState), state)
				}
				service.SetOpsLocalErrorType(c, tc.localType, tc.localCode)
				if tc.upstream {
					service.SetOpsUpstreamError(c, http.StatusServiceUnavailable, "provider failed", "")
				}
				setOpsRequestContext(c, "public-model", true)
				c.Status(http.StatusOK)
				c.Writer.Flush()
				require.True(t, writeResponsesFailedSSEWithDetails(c, "api_error", "server_error", "terminal failure", tc.reason, nil))
			})
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, EndpointResponses, nil))
			require.Equal(t, http.StatusOK, w.Code)
			require.Equal(t, int64(1), OpsErrorLogQueueLength())
			entry := (<-opsErrorLogQueue).entry
			require.Equal(t, tc.wantType, entry.ErrorType)
			require.Equal(t, tc.wantPhase, entry.ErrorPhase)
			require.Equal(t, tc.wantOwner, entry.ErrorOwner)
			require.False(t, entry.IsBusinessLimited)
		})
	}
}

func assertMultiGroupRouteErrorModelAndMetadata(t *testing.T, c *gin.Context, errorPayload map[string]any) {
	t.Helper()
	_, message, metadata, ok := multiGroupRouteUnavailableDetails(c)
	require.True(t, ok)
	require.Equal(t, message, errorPayload["message"])
	require.Contains(t, message, `模型 公开\"模型\\\n\t`)
	require.Contains(t, message, "…")
	require.Equal(t, "multi_group_route_unavailable", errorPayload["reason"])
	wantMetadata, err := json.Marshal(metadata)
	require.NoError(t, err)
	gotMetadata, err := json.Marshal(errorPayload["metadata"])
	require.NoError(t, err)
	require.JSONEq(t, string(wantMetadata), string(gotMetadata))
}

func multiGroupRouteErrorContext(t *testing.T, path string) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	first := &service.Group{ID: 5, Name: "分组名称", Status: service.StatusActive}
	second := &service.Group{ID: 3, Name: "按量计费", Status: service.StatusActive}
	state := service.NewAPIKeyGroupRouteState([]*service.Group{first, second})
	state.RecordFailure(0, service.GroupFailurePhaseHandler, service.GroupFailureCodeNoAvailableAccounts, "internal selector error", service.ErrNoAvailableAccounts)
	state.RecordFailure(1, service.GroupFailurePhaseSelector, service.GroupFailureCodeInsufficientBalance, "internal balance error", service.ErrInsufficientBalance)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, path, nil)
	c.Set(string(middleware2.ContextKeyBillingGroupRouteState), state)
	return c, w
}

func decodeJSONMap(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var payload map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
	return payload
}
