package admin

import (
)

func TestSettingHandler_OpenAIResponsesDeveloperPrefixModels(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{})
	handler := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), nil, nil, nil, nil, nil)
	router := gin.New()
	router.GET("/api/v1/admin/settings/openai", handler.GetOpenAISettings)
	router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)
	key := service.SettingKeyOpenAIResponsesDeveloperPrefixModels

	read := func() dto.OpenAISettings {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings/openai", nil))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var envelope struct {
			Data dto.OpenAISettings `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &envelope))
		return envelope.Data
	}
	t.Run("missing defaults", func(t *testing.T) {
		got := performUpdateOpenAISettingsRequest(t, router, map[string]any{})
		require.NotContains(t, repo.values, key)
		require.Equal(t, service.DefaultOpenAIResponsesDeveloperPrefixModels(), got.OpenAIResponsesDeveloperPrefixModels)
		require.Equal(t, got.OpenAIResponsesDeveloperPrefixModels, read().OpenAIResponsesDeveloperPrefixModels)
	})
	t.Run("normalized exact list", func(t *testing.T) {
		got := performUpdateOpenAISettingsRequest(t, router, map[string]any{key: []string{" custom ", "", "custom", "Custom", "gpt-6.2-sol"}})
		require.Equal(t, []string{"custom", "Custom", "gpt-6.2-sol"}, got.OpenAIResponsesDeveloperPrefixModels)
		require.JSONEq(t, `["custom","Custom","gpt-6.2-sol"]`, repo.values[key])
		require.Equal(t, got.OpenAIResponsesDeveloperPrefixModels, read().OpenAIResponsesDeveloperPrefixModels)
	})
	t.Run("omission preserves", func(t *testing.T) {
		before := repo.values[key]
		got := performUpdateOpenAISettingsRequest(t, router, map[string]any{"openai_usage_probe_method": "responses"})
		require.Equal(t, before, repo.values[key])
		require.Equal(t, []string{"custom", "Custom", "gpt-6.2-sol"}, got.OpenAIResponsesDeveloperPrefixModels)
	})
	t.Run("empty disables", func(t *testing.T) {
		got := performUpdateOpenAISettingsRequest(t, router, map[string]any{key: []string{}})
		require.Equal(t, []string{}, got.OpenAIResponsesDeveloperPrefixModels)
		require.Equal(t, `[]`, repo.values[key])
		require.Equal(t, []string{}, read().OpenAIResponsesDeveloperPrefixModels)
		got = performUpdateOpenAISettingsRequest(t, router, map[string]any{})
		require.Equal(t, []string{}, got.OpenAIResponsesDeveloperPrefixModels)
		require.Equal(t, `[]`, repo.values[key])
	})
	for _, invalid := range []string{`"gpt-6.2-sol"`, `[1]`, `{}`} {
		t.Run("invalid "+invalid, func(t *testing.T) {
			before := repo.setMultipleCalls
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/settings/openai", strings.NewReader(`{"`+key+`":`+invalid+`}`))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(rec, req)
			require.Equal(t, http.StatusBadRequest, rec.Code)
			require.Equal(t, before, repo.setMultipleCalls)
		})
	}
}


func TestSettingHandler_GetOpenAISettings_ReturnsStickySessionNoSlotAction(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{
		service.SettingKeyOpenAIStickySessionNoSlotAction: service.OpenAIStickySessionNoSlotActionSwitchAccount,
	})
	handler := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), nil, nil, nil, nil, nil)
	router := gin.New()
	router.GET("/api/v1/admin/settings/openai", handler.GetOpenAISettings)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings/openai", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	settings := decodeOpenAISettingsResponse(t, rec.Body.Bytes())
	require.Equal(t, service.OpenAIStickySessionNoSlotActionSwitchAccount, settings.OpenAIStickySessionNoSlotAction)
}

func TestSettingHandler_SubscriptionPriorityRoundTrip(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{})
	settings := service.NewSettingService(repo, &config.Config{})
	handler := NewSettingHandler(settings, nil, nil, nil, nil, nil)
	router := gin.New()
	router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)
	router.GET("/api/v1/admin/settings/openai", handler.GetOpenAISettings)
	initial := performUpdateOpenAISettingsRequest(t, router, map[string]any{"openai_scheduling_mode": "subscription_priority"})
	require.True(t, initial.OpenAISubscriptionPriorityResetEnabled)
	require.True(t, initial.OpenAISubscriptionPriorityExpiryEnabled)
	for _, enabled := range []bool{false, true, false} {
		updated := performUpdateOpenAISettingsRequest(t, router, map[string]any{"openai_subscription_priority_reset_enabled": enabled, "openai_subscription_priority_expiry_enabled": false})
		require.Equal(t, enabled, updated.OpenAISubscriptionPriorityResetEnabled)
		require.False(t, updated.OpenAISubscriptionPriorityExpiryEnabled)
		updated = performUpdateOpenAISettingsRequest(t, router, map[string]any{"openai_usage_probe_method": "wham"})
		require.Equal(t, "subscription_priority", updated.OpenAISchedulingMode)
		require.Equal(t, enabled, updated.OpenAISubscriptionPriorityResetEnabled)
		require.False(t, updated.OpenAISubscriptionPriorityExpiryEnabled)
		runtime := settings.GetOpenAISessionSchedulingSettings(context.Background())
		require.Equal(t, enabled, runtime.SubscriptionPriorityResetEnabled)
		require.False(t, runtime.SubscriptionPriorityExpiryEnabled)
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings/openai", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var response struct {
		Data dto.OpenAISettings `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
	require.Equal(t, "subscription_priority", response.Data.OpenAISchedulingMode)
	require.False(t, response.Data.OpenAISubscriptionPriorityResetEnabled)
	require.False(t, response.Data.OpenAISubscriptionPriorityExpiryEnabled)
}

func TestSettingHandler_OpenAISessionSchedulingRoundTrip(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{})
	handler := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), nil, nil, nil, nil, nil)
	router := gin.New()
	router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)
	router.GET("/api/v1/admin/settings/openai", handler.GetOpenAISettings)
	updated := performUpdateOpenAISettingsRequest(t, router, map[string]any{
		"openai_scheduling_mode": "lru", "openai_sticky_session_capacity_ratio": 2.5,
		"openai_sticky_session_ttl_seconds": 123, "openai_sticky_session_renewal_seconds": 0,
	})
	require.Equal(t, "lru", updated.OpenAISchedulingMode)
	require.Equal(t, 2.5, updated.OpenAIStickySessionCapacityRatio)
	require.Equal(t, 123, updated.OpenAIStickySessionTTLSeconds)
	require.Zero(t, updated.OpenAIStickySessionRenewalSeconds)
	updated = performUpdateOpenAISettingsRequest(t, router, map[string]any{"openai_scheduling_mode": "default"})
	require.Equal(t, "default", updated.OpenAISchedulingMode)
	require.Equal(t, 2.5, updated.OpenAIStickySessionCapacityRatio)
	require.Equal(t, 123, updated.OpenAIStickySessionTTLSeconds)
	require.Zero(t, updated.OpenAIStickySessionRenewalSeconds)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings/openai", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var result struct {
		Data dto.OpenAISettings `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	require.Equal(t, updated.OpenAISchedulingMode, result.Data.OpenAISchedulingMode)
	require.Equal(t, 2.5, result.Data.OpenAIStickySessionCapacityRatio)
	require.Equal(t, 123, result.Data.OpenAIStickySessionTTLSeconds)
	require.Zero(t, result.Data.OpenAIStickySessionRenewalSeconds)
	for _, payload := range []string{
		`{"openai_scheduling_mode":"invalid"}`, `{"openai_sticky_session_capacity_ratio":0}`,
		`{"openai_sticky_session_capacity_ratio":-1}`, `{"openai_sticky_session_ttl_seconds":0}`,
		`{"openai_sticky_session_ttl_seconds":604801}`, `{"openai_sticky_session_ttl_seconds":1.5}`,
		`{"openai_sticky_session_renewal_seconds":-1}`, `{"openai_sticky_session_renewal_seconds":604801}`,
	} {
		t.Run(payload, func(t *testing.T) {
			before := repo.setMultipleCalls
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/settings/openai", bytes.NewBufferString(payload))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(w, req)
			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			require.Equal(t, before, repo.setMultipleCalls)
		})
	}
}

type stubOpenAIStreamRectifierAdaptiveStatusProvider struct {
	decision service.OpenAIStreamRectifierAdaptiveDecision
}

func (s stubOpenAIStreamRectifierAdaptiveStatusProvider) GetOpenAIStreamRectifierAdaptiveStatus(ctx context.Context, scope service.OpenAIStreamRectifierStatsScope) service.OpenAIStreamRectifierAdaptiveDecision {
	decision := s.decision
	decision.Snapshot.Scope = scope
	return decision
}

func (s stubOpenAIStreamRectifierAdaptiveStatusProvider) ListOpenAIStreamRectifierAdaptiveModelStatuses(ctx context.Context, filter service.OpenAIStreamRectifierModelStatsFilter) (service.OpenAIStreamRectifierAdaptiveModelStatusList, error) {
	decision := s.decision
	if decision.Snapshot.Scope.Model == "" {
		decision.Snapshot.Scope = service.OpenAIStreamRectifierStatsScope{Platform: service.PlatformOpenAI, Model: "gpt-test"}
	}
	return service.OpenAIStreamRectifierAdaptiveModelStatusList{Items: []service.OpenAIStreamRectifierAdaptiveDecision{decision}, Global: decision, Total: 1, UpdatedAt: decision.UpdatedAt}, nil
}

func TestSettingHandler_GetOpenAIStreamRectifierAdaptiveStatus_ReturnsContractAndDurationMilliseconds(t *testing.T) {
	gin.SetMode(gin.TestMode)
	updatedAt := time.Date(2026, 5, 3, 10, 11, 12, 0, time.UTC)
	handler := NewSettingHandler(service.NewSettingService(newSettingHandlerRepoStub(map[string]string{}), &config.Config{}), nil, nil, nil, nil, nil)
	handler.SetOpenAIGatewayService(stubOpenAIStreamRectifierAdaptiveStatusProvider{decision: service.OpenAIStreamRectifierAdaptiveDecision{
		Enabled:                         true,
		Applied:                         true,
		Source:                          "adaptive",
		Reason:                          "ok",
		UpdatedAt:                       updatedAt,
		ResponseHeaderEnabled:           true,
		FirstTokenEnabled:               true,
		StaticResponseHeaderTimeouts:    []time.Duration{8 * time.Second, 10 * time.Second},
		StaticFirstTokenTimeouts:        []time.Duration{5 * time.Second},
		SuggestedResponseHeaderTimeouts: []time.Duration{8500 * time.Millisecond, 11 * time.Second},
		SuggestedFirstTokenTimeouts:     []time.Duration{6500 * time.Millisecond},
		EffectiveResponseHeaderTimeouts: []time.Duration{8500 * time.Millisecond, 11 * time.Second},
		EffectiveFirstTokenTimeouts:     []time.Duration{6500 * time.Millisecond},
		Snapshot: service.OpenAIStreamRectifierStatsSnapshot{
			ResponseHeader: service.OpenAIStreamRectifierPhaseMetrics{SampleCount: 10, SuccessCount: 9, P50: 1500 * time.Millisecond, P90: 2500 * time.Millisecond, P95: 2750 * time.Millisecond, Avg: 1750 * time.Millisecond, TimeoutRate: 0.1, RetryRate: 0.2, RetrySuccessRate: 0.5},
			FirstToken:     service.OpenAIStreamRectifierPhaseMetrics{SampleCount: 8, SuccessCount: 8, P50: 2200 * time.Millisecond, P90: 3300 * time.Millisecond, P95: 4400 * time.Millisecond, Avg: 3000 * time.Millisecond, RetryRate: 0.3, RetrySuccessRate: 0.75},
			Request:        service.OpenAIStreamRectifierRequestMetrics{RetryRate: 0.2, RetrySuccessRate: 0.75, ExhaustedRate: 0.01, UpstreamErrorRate: 0.02},
		},
	}})
	router := gin.New()
	router.GET("/api/v1/admin/settings/openai/stream-rectifier/adaptive-status", handler.GetOpenAIStreamRectifierAdaptiveStatus)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings/openai/stream-rectifier/adaptive-status?endpoint=/v1/chat/completions&model=gpt-4.1", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var resp response.Response
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	payloadBytes, err := json.Marshal(resp.Data)
	require.NoError(t, err)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(payloadBytes, &payload))

	require.Equal(t, true, payload["enabled"])
	require.Equal(t, true, payload["applied"])
	require.Equal(t, "adaptive", payload["source"])
	require.Equal(t, "ok", payload["reason"])
	require.Equal(t, updatedAt.Format(time.RFC3339), payload["updated_at"])
	require.Equal(t, true, payload["response_header_enabled"])
	require.Equal(t, true, payload["first_token_enabled"])
	require.NotContains(t, payload, "first_byte_enabled")
	require.Equal(t, []any{float64(8000), float64(10000)}, payload["static_response_header_timeouts"])
	require.Equal(t, []any{float64(5000)}, payload["static_first_token_timeouts"])
	require.Equal(t, []any{float64(8500), float64(11000)}, payload["suggested_response_header_timeouts"])
	require.NotContains(t, payload, "suggested_first_byte_timeouts")
	require.NotContains(t, payload, "effective_first_byte_timeouts")
	require.Equal(t, []any{float64(6500)}, payload["effective_first_token_timeouts"])
	responseHeader := payload["response_header"].(map[string]any)
	require.Equal(t, float64(1500), responseHeader["p50_ms"])
	require.Equal(t, float64(2500), responseHeader["p90_ms"])
	require.Equal(t, float64(2750), responseHeader["p95_ms"])
	require.Equal(t, float64(1750), responseHeader["avg_ms"])
	require.Equal(t, 0.2, responseHeader["retry_rate"])
	require.Equal(t, 0.5, responseHeader["retry_success_rate"])
	firstToken := payload["first_token"].(map[string]any)
	require.Equal(t, 0.3, firstToken["retry_rate"])
	require.Equal(t, 0.75, firstToken["retry_success_rate"])
	require.NotContains(t, payload, "first_byte")
	requestMetrics := payload["request"].(map[string]any)
	require.Equal(t, 0.2, requestMetrics["retry_rate"])
}

type capturingOpenAIStreamRectifierAdaptiveStatusProvider struct {
	decision service.OpenAIStreamRectifierAdaptiveDecision
	scope    service.OpenAIStreamRectifierStatsScope
}

func (s *capturingOpenAIStreamRectifierAdaptiveStatusProvider) GetOpenAIStreamRectifierAdaptiveStatus(ctx context.Context, scope service.OpenAIStreamRectifierStatsScope) service.OpenAIStreamRectifierAdaptiveDecision {
	s.scope = scope
	decision := s.decision
	decision.Snapshot.Scope = scope
	return decision
}

func (s *capturingOpenAIStreamRectifierAdaptiveStatusProvider) ListOpenAIStreamRectifierAdaptiveModelStatuses(ctx context.Context, filter service.OpenAIStreamRectifierModelStatsFilter) (service.OpenAIStreamRectifierAdaptiveModelStatusList, error) {
	decision := s.GetOpenAIStreamRectifierAdaptiveStatus(ctx, service.OpenAIStreamRectifierStatsScope{Platform: service.PlatformOpenAI, Model: "gpt-capture"})
	return service.OpenAIStreamRectifierAdaptiveModelStatusList{Items: []service.OpenAIStreamRectifierAdaptiveDecision{decision}, Global: decision, Total: 1, UpdatedAt: decision.UpdatedAt}, nil
}

func TestSettingHandler_GetOpenAIStreamRectifierAdaptiveStatus_DefaultsToGlobalScope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	provider := &capturingOpenAIStreamRectifierAdaptiveStatusProvider{decision: service.OpenAIStreamRectifierAdaptiveDecision{Source: "observe", Reason: "disabled_observe_only"}}
	handler := NewSettingHandler(service.NewSettingService(newSettingHandlerRepoStub(map[string]string{}), &config.Config{}), nil, nil, nil, nil, nil)
	handler.SetOpenAIGatewayService(provider)
	router := gin.New()
	router.GET("/api/v1/admin/settings/openai/stream-rectifier/adaptive-status", handler.GetOpenAIStreamRectifierAdaptiveStatus)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings/openai/stream-rectifier/adaptive-status", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, service.OpenAIStreamRectifierGlobalStatsScope(), provider.scope)
}

func TestSettingHandler_GetOpenAIStreamRectifierAdaptiveModelStatuses_ReturnsModels(t *testing.T) {
	gin.SetMode(gin.TestMode)
	updatedAt := time.Date(2026, 5, 4, 10, 11, 12, 0, time.UTC)
	provider := &capturingOpenAIStreamRectifierAdaptiveStatusProvider{decision: service.OpenAIStreamRectifierAdaptiveDecision{Enabled: true, Applied: false, Source: "fallback", Reason: "low_retry_success", UpdatedAt: updatedAt}}
	handler := NewSettingHandler(service.NewSettingService(newSettingHandlerRepoStub(map[string]string{}), &config.Config{}), nil, nil, nil, nil, nil)
	handler.SetOpenAIGatewayService(provider)
	router := gin.New()
	router.GET("/api/v1/admin/settings/openai/stream-rectifier/adaptive-model-statuses", handler.GetOpenAIStreamRectifierAdaptiveModelStatuses)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings/openai/stream-rectifier/adaptive-model-statuses?model=gpt-5.5", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var envelope map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &envelope))
	data := envelope["data"].(map[string]any)
	require.Equal(t, float64(1), data["total"])
	items := data["items"].([]any)
	require.Len(t, items, 1)
	item := items[0].(map[string]any)
	require.Equal(t, "gpt-capture", item["model"])
	require.Equal(t, "low_retry_success", item["reason"])
}

func TestSettingHandler_GetOpenAIStreamRectifierAdaptiveStatus_NilGatewayReturnsUnavailable(t *testing.T) {
	gin.SetMode(gin.TestMode)
	handler := NewSettingHandler(service.NewSettingService(newSettingHandlerRepoStub(map[string]string{}), &config.Config{}), nil, nil, nil, nil, nil)
	router := gin.New()
	router.GET("/api/v1/admin/settings/openai/stream-rectifier/adaptive-status", handler.GetOpenAIStreamRectifierAdaptiveStatus)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings/openai/stream-rectifier/adaptive-status", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var resp response.Response
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	payloadBytes, err := json.Marshal(resp.Data)
	require.NoError(t, err)
	var status dto.OpenAIStreamRectifierAdaptiveStatus
	require.NoError(t, json.Unmarshal(payloadBytes, &status))
	require.Equal(t, "unavailable", status.Reason)
	require.Equal(t, "fallback", status.Source)
	require.False(t, status.Applied)
	require.NotNil(t, status.StaticResponseHeaderTimeouts)
	require.NotNil(t, status.ResponseHeader)
}

func TestSettingHandler_GetOpenAIStreamRectifierAdaptiveStatus_ObserveOnlyFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	handler := NewSettingHandler(service.NewSettingService(newSettingHandlerRepoStub(map[string]string{}), &config.Config{}), nil, nil, nil, nil, nil)
	handler.SetOpenAIGatewayService(stubOpenAIStreamRectifierAdaptiveStatusProvider{decision: service.OpenAIStreamRectifierAdaptiveDecision{
		Enabled:                         true,
		Applied:                         false,
		Source:                          "observe",
		Reason:                          "disabled_observe_only",
		StaticResponseHeaderTimeouts:    []time.Duration{8 * time.Second},
		StaticFirstTokenTimeouts:        []time.Duration{5 * time.Second},
		SuggestedResponseHeaderTimeouts: []time.Duration{9 * time.Second},
		SuggestedFirstTokenTimeouts:     []time.Duration{6 * time.Second},
		EffectiveResponseHeaderTimeouts: []time.Duration{8 * time.Second},
		EffectiveFirstTokenTimeouts:     []time.Duration{5 * time.Second},
	}})
	router := gin.New()
	router.GET("/api/v1/admin/settings/openai/stream-rectifier/adaptive-status", handler.GetOpenAIStreamRectifierAdaptiveStatus)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings/openai/stream-rectifier/adaptive-status", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var resp response.Response
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	payloadBytes, err := json.Marshal(resp.Data)
	require.NoError(t, err)
	var status dto.OpenAIStreamRectifierAdaptiveStatus
	require.NoError(t, json.Unmarshal(payloadBytes, &status))
	require.True(t, status.Enabled)
	require.False(t, status.Applied)
	require.Equal(t, "observe", status.Source)
	require.Equal(t, "disabled_observe_only", status.Reason)
	require.Equal(t, []int64{9000}, status.SuggestedResponseHeaderTimeouts)
	require.Equal(t, []int64{8000}, status.EffectiveResponseHeaderTimeouts)
}
