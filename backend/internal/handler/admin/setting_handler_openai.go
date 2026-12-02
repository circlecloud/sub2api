package admin

import (
)

type UpdateOpenAISettingsRequest struct {
	OpenAIResponsesDeveloperPrefixModels *[]string                                       `json:"openai_responses_developer_prefix_models"`
	OpenAIExcelToolTransport             service.OpenAIExcelToolTransportInput           `json:"openai_excel_tool_transport"`
	OpenAIExcelJSONRawFields             service.OpenAIExcelJSONRawFieldsInput           `json:"openai_excel_json_raw_fields"`
	OpenAIExcelToolFilter                service.OpenAIExcelToolFilterInput              `json:"openai_excel_tool_filter"`
	OpenAIExcelTempUnschedulableRules    *service.OpenAIExcelTempUnschedulableRulesInput `json:"openai_excel_temp_unschedulable_rules"`

	OpenAIExcelProtocolRepairEnabled            *bool                                         `json:"openai_excel_protocol_repair_enabled"`
	OpenAIExcelFastBillingEnabled               *bool                                         `json:"openai_excel_fast_billing_enabled"`
	OpenAIExcelFastBillingModels                *[]string                                     `json:"openai_excel_fast_billing_models"`
	OpenAIExcelFreeModels                       *[]string                                     `json:"openai_excel_free_models"`
	OpenAIExcelPaidModels                       *[]string                                     `json:"openai_excel_paid_models"`
	OpenAIExcelContextCompactThreshold          *int                                          `json:"openai_excel_context_compact_threshold" binding:"omitempty,min=1"`
	OpenAIExcelRetryIntervals                   *[]int                                        `json:"openai_excel_retry_intervals" binding:"omitempty,max=10,dive,min=1,max=300"`
	OpenAIExcelRetryStatusCodes                 *[]int                                        `json:"openai_excel_retry_status_codes" binding:"omitempty,max=20,dive,min=400,max=599"`
	OpenAIExcelRetrySSEErrorCodes               *[]string                                     `json:"openai_excel_retry_sse_error_codes" binding:"omitempty,max=20"`
	OpenAIExcelBlankDeltaThreshold              *int                                          `json:"openai_excel_blank_delta_threshold" binding:"omitempty,min=1,max=10000"`
	OpenAIExcelBlankDeltaAction                 *string                                       `json:"openai_excel_blank_delta_action" binding:"omitempty,oneof=error complete_tools"`
	OpenAIIntelligenceDetection                 *service.OpenAIIntelligenceDetectionConfig    `json:"openai_intelligence_detection"`
	OpenAIModelRouterBlock                      openAIModelRouterBlockUpdate                  `json:"openai_model_router_block"`
	OpenAIHideGroupNameInErrors                 *bool                                         `json:"openai_hide_group_name_in_errors"`
	EnableOpenAIStreamRectifier                 *bool                                         `json:"enable_openai_stream_rectifier"`
	EnableOpenAIStreamResponseHeaderRectifier   *bool                                         `json:"enable_openai_stream_response_header_rectifier"`
	EnableOpenAIStreamFirstTokenRectifier       *bool                                         `json:"enable_openai_stream_first_token_rectifier"`
	EnableOpenAIStreamRectifierAdaptive         *bool                                         `json:"enable_openai_stream_rectifier_adaptive"`
	OpenAIStreamRectifierAdaptive               *dto.OpenAIStreamRectifierAdaptiveSettings    `json:"openai_stream_rectifier_adaptive"`
	OpenAIStreamResponseHeaderRectifierTimeouts *[]int                                        `json:"openai_stream_response_header_rectifier_timeouts"`
	OpenAIStreamFirstTokenRectifierTimeouts     *[]int                                        `json:"openai_stream_first_token_rectifier_timeouts"`
	OpenAIUsageProbeMethod                      *string                                       `json:"openai_usage_probe_method"`
	OpenAIImageStreamKeepaliveEnabled           *bool                                         `json:"openai_image_stream_keepalive_enabled"`
	OpenAIImageStreamKeepaliveIntervalSeconds   *int                                          `json:"openai_image_stream_keepalive_interval_seconds"`
	OpenAILoginImageRequestCooldownSeconds      *int                                          `json:"openai_login_image_request_cooldown_seconds"`
	OpenAIFreeModelIDs                          *[]string                                     `json:"openai_free_model_ids"`
	OpenAIPaidModelIDs                          *[]string                                     `json:"openai_paid_model_ids"`
	OpenAISchedulingMode                        *string                                       `json:"openai_scheduling_mode"`
	OpenAISubscriptionPriorityResetEnabled      *bool                                         `json:"openai_subscription_priority_reset_enabled"`
	OpenAISubscriptionPriorityExpiryEnabled     *bool                                         `json:"openai_subscription_priority_expiry_enabled"`
	OpenAIStickySessionCapacityRatio            *float64                                      `json:"openai_sticky_session_capacity_ratio"`
	OpenAIStickySessionTTLSeconds               *int                                          `json:"openai_sticky_session_ttl_seconds"`
	OpenAIStickySessionRenewalSeconds           *int                                          `json:"openai_sticky_session_renewal_seconds"`
	OpenAIStickySessionNoSlotAction             *string                                       `json:"openai_sticky_session_no_slot_action"`
	OpenAIWarmPoolEnabled                       *bool                                         `json:"openai_warm_pool_enabled"`
	OpenAIWarmPoolBucketTargetSize              *int                                          `json:"openai_warm_pool_bucket_target_size"`
	OpenAIWarmPoolBucketRefillBelow             *int                                          `json:"openai_warm_pool_bucket_refill_below"`
	OpenAIWarmPoolBucketSyncFillMin             *int                                          `json:"openai_warm_pool_bucket_sync_fill_min"`
	OpenAIWarmPoolBucketEntryTTLSeconds         *int                                          `json:"openai_warm_pool_bucket_entry_ttl_seconds"`
	OpenAIWarmPoolBucketRefillCooldownSeconds   *int                                          `json:"openai_warm_pool_bucket_refill_cooldown_seconds"`
	OpenAIWarmPoolBucketRefillIntervalSeconds   *int                                          `json:"openai_warm_pool_bucket_refill_interval_seconds"`
	OpenAIWarmPoolGlobalTargetSize              *int                                          `json:"openai_warm_pool_global_target_size"`
	OpenAIWarmPoolGlobalRefillBelow             *int                                          `json:"openai_warm_pool_global_refill_below"`
	OpenAIWarmPoolGlobalEntryTTLSeconds         *int                                          `json:"openai_warm_pool_global_entry_ttl_seconds"`
	OpenAIWarmPoolGlobalRefillCooldownSeconds   *int                                          `json:"openai_warm_pool_global_refill_cooldown_seconds"`
	OpenAIWarmPoolGlobalRefillIntervalSeconds   *int                                          `json:"openai_warm_pool_global_refill_interval_seconds"`
	OpenAIWarmPoolNetworkErrorPoolSize          *int                                          `json:"openai_warm_pool_network_error_pool_size"`
	OpenAIWarmPoolNetworkErrorEntryTTLSeconds   *int                                          `json:"openai_warm_pool_network_error_entry_ttl_seconds"`
	OpenAIWarmPoolProbeMaxCandidates            *int                                          `json:"openai_warm_pool_probe_max_candidates"`
	OpenAIWarmPoolProbeConcurrency              *int                                          `json:"openai_warm_pool_probe_concurrency"`
	OpenAIWarmPoolProbeTimeoutSeconds           *int                                          `json:"openai_warm_pool_probe_timeout_seconds"`
	OpenAIWarmPoolProbeFailureCooldownSeconds   *int                                          `json:"openai_warm_pool_probe_failure_cooldown_seconds"`
	OpenAIWarmPoolStartupGroupIDs               *[]int64                                      `json:"openai_warm_pool_startup_group_ids"`
	OpenAIWarmPoolReleaseInactiveStartupGroups  *bool                                         `json:"openai_warm_pool_release_inactive_startup_groups"`
	OpenAIChatImageObjectStorage                *dto.OpenAIChatImageObjectStorageSettings     `json:"openai_chat_image_object_storage"`
	OpenAIWebBackendModelMapping                *dto.OpenAIWebBackendModelMappingSettings     `json:"openai_web_backend_model_mapping"`
	OpenAIWebBackendConfig                      *openAIImageBackendConfigPatch                `json:"openai_web_backend_config"`
	OpenAIImageBackendModelMapping              *dto.OpenAIImageBackendModelMappingSettings   `json:"openai_image_backend_model_mapping"`
	OpenAIImageBackendConfig                    *openAIImageBackendConfigPatch                `json:"openai_image_backend_config"`
	OpenAIImageResponsesModelMapping            *dto.OpenAIImageResponsesModelMappingSettings `json:"openai_image_responses_model_mapping"`
}

func applyOpenAIModelListSettingsToDTO(target *dto.OpenAISettings, settings *service.OpenAIModelListSettings) {
	if target == nil {
		return
	}
	if settings == nil {
		target.OpenAIFreeModelIDs = []string{}
		target.OpenAIPaidModelIDs = []string{}
		return
	}
	target.OpenAIFreeModelIDs = append([]string(nil), settings.FreeModelIDs...)
	target.OpenAIPaidModelIDs = append([]string(nil), settings.PaidModelIDs...)
}

func (h *SettingHandler) GetOpenAIStreamRectifierAdaptiveStatus(c *gin.Context) {
	scope := service.OpenAIStreamRectifierStatsScope{
		Platform: service.PlatformOpenAI,
		Endpoint: strings.TrimSpace(c.Query("endpoint")),
		Model:    strings.TrimSpace(c.Query("model")),
	}
	if scope.Endpoint == "" && scope.Model == "" {
		scope = service.OpenAIStreamRectifierGlobalStatsScope()
	}
	if groupID := strings.TrimSpace(c.Query("group_id")); groupID != "" {
		scope.GroupID = groupID
	}
	if accountID := strings.TrimSpace(c.Query("account_id")); accountID != "" {
		scope.AccountID = accountID
	}

	if scope.Endpoint == "" {
		scope.Endpoint = "unknown"
	}
	if scope.Model == "" {
		scope.Model = "unknown"
	}
	if h == nil || h.openAIGatewayService == nil {
		response.Success(c, openAIStreamRectifierUnavailableStatus())
		return
	}
	decision := h.openAIGatewayService.GetOpenAIStreamRectifierAdaptiveStatus(c.Request.Context(), scope)
	response.Success(c, openAIStreamRectifierAdaptiveStatusFromService(decision))
}

func (h *SettingHandler) GetOpenAIStreamRectifierAdaptiveModelStatuses(c *gin.Context) {
	if h == nil || h.openAIGatewayService == nil {
		unavailable := openAIStreamRectifierModelStatusFromAdaptiveStatus(openAIStreamRectifierUnavailableStatus())
		response.Success(c, dto.OpenAIStreamRectifierModelAdaptiveStatusListResponse{Items: []dto.OpenAIStreamRectifierModelAdaptiveStatus{}, Global: unavailable, Total: 0, UpdatedAt: time.Now()})
		return
	}
	list, err := h.openAIGatewayService.ListOpenAIStreamRectifierAdaptiveModelStatuses(c.Request.Context(), service.OpenAIStreamRectifierModelStatsFilter{Models: parseOpenAIStreamRectifierModelQuery(c), Limit: parseOpenAIStreamRectifierLimitQuery(c)})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	items := make([]dto.OpenAIStreamRectifierModelAdaptiveStatus, 0, len(list.Items))
	for _, decision := range list.Items {
		items = append(items, openAIStreamRectifierModelStatusFromService(decision))
	}
	response.Success(c, dto.OpenAIStreamRectifierModelAdaptiveStatusListResponse{
		Items:     items,
		Global:    openAIStreamRectifierModelStatusFromService(list.Global),
		Total:     list.Total,
		UpdatedAt: list.UpdatedAt,
	})
}

func parseOpenAIStreamRectifierModelQuery(c *gin.Context) []string {
	values := c.QueryArray("model")
	if len(values) == 0 {
		values = []string{c.Query("model")}
	}
	models := make([]string, 0, len(values))
	for _, value := range values {
		for _, part := range strings.Split(value, ",") {
			if model := strings.TrimSpace(part); model != "" {
				models = append(models, model)
			}
		}
	}
	return models
}

func parseOpenAIStreamRectifierLimitQuery(c *gin.Context) int {
	limit := 50
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			limit = parsed
		}
	}
	if limit > 200 {
		limit = 200
	}
	return limit
}

func openAIStreamRectifierUnavailableStatus() dto.OpenAIStreamRectifierAdaptiveStatus {
	return dto.OpenAIStreamRectifierAdaptiveStatus{
		Source:                          "fallback",
		Reason:                          "unavailable",
		UpdatedAt:                       time.Now(),
		StaticResponseHeaderTimeouts:    []int64{},
		StaticFirstTokenTimeouts:        []int64{},
		SuggestedResponseHeaderTimeouts: []int64{},
		SuggestedFirstTokenTimeouts:     []int64{},
		EffectiveResponseHeaderTimeouts: []int64{},
		EffectiveFirstTokenTimeouts:     []int64{},
		ResponseHeader:                  &dto.OpenAIStreamRectifierPhaseMetrics{},
		FirstToken:                      &dto.OpenAIStreamRectifierPhaseMetrics{},
	}
}

func openAIStreamRectifierAdaptiveStatusFromService(decision service.OpenAIStreamRectifierAdaptiveDecision) dto.OpenAIStreamRectifierAdaptiveStatus {
	model := service.NormalizeOpenAIStreamRectifierModel(decision.Snapshot.Scope.Model)
	return dto.OpenAIStreamRectifierAdaptiveStatus{
		Model:                           model,
		UpstreamModel:                   model,
		Enabled:                         decision.Enabled,
		ResponseHeaderEnabled:           decision.ResponseHeaderEnabled,
		FirstTokenEnabled:               decision.FirstTokenEnabled,
		Applied:                         decision.Applied,
		Source:                          decision.Source,
		Reason:                          decision.Reason,
		UpdatedAt:                       decision.UpdatedAt,
		StaticResponseHeaderTimeouts:    durationsToMilliseconds(decision.StaticResponseHeaderTimeouts),
		StaticFirstTokenTimeouts:        durationsToMilliseconds(decision.StaticFirstTokenTimeouts),
		SuggestedResponseHeaderTimeouts: durationsToMilliseconds(decision.SuggestedResponseHeaderTimeouts),
		SuggestedFirstTokenTimeouts:     durationsToMilliseconds(decision.SuggestedFirstTokenTimeouts),
		EffectiveResponseHeaderTimeouts: durationsToMilliseconds(decision.EffectiveResponseHeaderTimeouts),
		EffectiveFirstTokenTimeouts:     durationsToMilliseconds(decision.EffectiveFirstTokenTimeouts),
		ResponseHeader:                  openAIStreamRectifierPhaseMetricsFromService(decision.Snapshot.ResponseHeader),
		FirstToken:                      openAIStreamRectifierPhaseMetricsFromService(decision.Snapshot.FirstToken),
		Request: dto.OpenAIStreamRectifierRequestMetrics{
			RequestCount:      decision.Snapshot.Request.RequestCount,
			RetryCount:        decision.Snapshot.Request.RetryCount,
			RetryRate:         decision.Snapshot.Request.RetryRate,
			RetrySuccessRate:  decision.Snapshot.Request.RetrySuccessRate,
			ExhaustedRate:     decision.Snapshot.Request.ExhaustedRate,
			UpstreamErrorRate: decision.Snapshot.Request.UpstreamErrorRate,
		},
	}
}

func openAIStreamRectifierModelStatusFromService(decision service.OpenAIStreamRectifierAdaptiveDecision) dto.OpenAIStreamRectifierModelAdaptiveStatus {
	status := openAIStreamRectifierAdaptiveStatusFromService(decision)
	return openAIStreamRectifierModelStatusFromAdaptiveStatus(status)
}

func openAIStreamRectifierModelStatusFromAdaptiveStatus(status dto.OpenAIStreamRectifierAdaptiveStatus) dto.OpenAIStreamRectifierModelAdaptiveStatus {
	model := service.NormalizeOpenAIStreamRectifierModel(status.UpstreamModel)
	if model == "unknown" && strings.TrimSpace(status.Model) != "" {
		model = service.NormalizeOpenAIStreamRectifierModel(status.Model)
	}
	return dto.OpenAIStreamRectifierModelAdaptiveStatus{
		Model:                           model,
		UpstreamModel:                   model,
		Enabled:                         status.Enabled,
		ResponseHeaderEnabled:           status.ResponseHeaderEnabled,
		FirstTokenEnabled:               status.FirstTokenEnabled,
		Applied:                         status.Applied,
		Source:                          status.Source,
		Reason:                          status.Reason,
		UpdatedAt:                       status.UpdatedAt,
		StaticResponseHeaderTimeouts:    append([]int64(nil), status.StaticResponseHeaderTimeouts...),
		StaticFirstTokenTimeouts:        append([]int64(nil), status.StaticFirstTokenTimeouts...),
		SuggestedResponseHeaderTimeouts: append([]int64(nil), status.SuggestedResponseHeaderTimeouts...),
		SuggestedFirstTokenTimeouts:     append([]int64(nil), status.SuggestedFirstTokenTimeouts...),
		EffectiveResponseHeaderTimeouts: append([]int64(nil), status.EffectiveResponseHeaderTimeouts...),
		EffectiveFirstTokenTimeouts:     append([]int64(nil), status.EffectiveFirstTokenTimeouts...),
		ResponseHeader:                  status.ResponseHeader,
		FirstToken:                      status.FirstToken,
		Request:                         status.Request,
	}
}

func durationsToMilliseconds(values []time.Duration) []int64 {
	if len(values) == 0 {
		return []int64{}
	}
	result := make([]int64, len(values))
	for i, value := range values {
		result[i] = value.Milliseconds()
	}
	return result
}

func openAIStreamRectifierPhaseMetricsFromService(metrics service.OpenAIStreamRectifierPhaseMetrics) *dto.OpenAIStreamRectifierPhaseMetrics {
	return &dto.OpenAIStreamRectifierPhaseMetrics{
		SampleCount:         metrics.SampleCount,
		SuccessCount:        metrics.SuccessCount,
		TimeoutCount:        metrics.TimeoutCount,
		FailureCount:        metrics.FailureCount,
		RetrySucceededCount: metrics.RetrySucceededCount,
		ExhaustedCount:      metrics.ExhaustedCount,
		P50Ms:               metrics.P50.Milliseconds(),
		P90Ms:               metrics.P90.Milliseconds(),
		P95Ms:               metrics.P95.Milliseconds(),
		AvgMs:               metrics.Avg.Milliseconds(),
		TimeoutRate:         metrics.TimeoutRate,
		RetryRate:           metrics.RetryRate,
		RetrySuccessRate:    metrics.RetrySuccessRate,
	}
}

func openAIStreamRectifierAdaptiveSettingsFromService(settings service.OpenAIStreamRectifierAdaptiveSettings) dto.OpenAIStreamRectifierAdaptiveSettings {
	settings = service.NormalizeOpenAIStreamRectifierAdaptiveSettings(settings)
	return dto.OpenAIStreamRectifierAdaptiveSettings{
		WindowSeconds:                 settings.WindowSeconds,
		WindowMaxSamples:              settings.WindowMaxSamples,
		MinSamples:                    settings.MinSamples,
		MinSuccessSamples:             settings.MinSuccessSamples,
		ResponseHeaderQuantile:        settings.ResponseHeaderQuantile,
		FirstTokenQuantile:            settings.FirstTokenQuantile,
		EWMAAlpha:                     settings.EWMAAlpha,
		ResponseHeaderMinSeconds:      settings.ResponseHeaderMinSeconds,
		ResponseHeaderMaxSeconds:      settings.ResponseHeaderMaxSeconds,
		ResponseHeaderHardMaxSeconds:  settings.ResponseHeaderHardMaxSeconds,
		FirstTokenMinSeconds:          settings.FirstTokenMinSeconds,
		FirstTokenMaxSeconds:          settings.FirstTokenMaxSeconds,
		FirstTokenHardMaxSeconds:      settings.FirstTokenHardMaxSeconds,
		MaxIncreaseRatio:              settings.MaxIncreaseRatio,
		MaxDecreaseRatio:              settings.MaxDecreaseRatio,
		RetryRateHighWatermark:        settings.RetryRateHighWatermark,
		RetrySuccessIncreaseThreshold: settings.RetrySuccessIncreaseThreshold,
		RetrySuccessFreezeThreshold:   settings.RetrySuccessFreezeThreshold,
		UpstreamErrorRateGate:         settings.UpstreamErrorRateGate,
		ExhaustedRateGate:             settings.ExhaustedRateGate,
		DecisionTTLSeconds:            settings.DecisionTTLSeconds,
		FreezeMinSeconds:              settings.FreezeMinSeconds,
		FreezeBadWindows:              settings.FreezeBadWindows,
		RecoveryGoodWindows:           settings.RecoveryGoodWindows,
		ProbationSeconds:              settings.ProbationSeconds,
		MinRetrySamplesForGate:        settings.MinRetrySamplesForGate,
	}
}

func openAIStreamRectifierAdaptiveSettingsToService(settings dto.OpenAIStreamRectifierAdaptiveSettings) service.OpenAIStreamRectifierAdaptiveSettings {
	return service.OpenAIStreamRectifierAdaptiveSettings{
		WindowSeconds:                 settings.WindowSeconds,
		WindowMaxSamples:              settings.WindowMaxSamples,
		MinSamples:                    settings.MinSamples,
		MinSuccessSamples:             settings.MinSuccessSamples,
		ResponseHeaderQuantile:        settings.ResponseHeaderQuantile,
		FirstTokenQuantile:            settings.FirstTokenQuantile,
		EWMAAlpha:                     settings.EWMAAlpha,
		ResponseHeaderMinSeconds:      settings.ResponseHeaderMinSeconds,
		ResponseHeaderMaxSeconds:      settings.ResponseHeaderMaxSeconds,
		ResponseHeaderHardMaxSeconds:  settings.ResponseHeaderHardMaxSeconds,
		FirstTokenMinSeconds:          settings.FirstTokenMinSeconds,
		FirstTokenMaxSeconds:          settings.FirstTokenMaxSeconds,
		FirstTokenHardMaxSeconds:      settings.FirstTokenHardMaxSeconds,
		MaxIncreaseRatio:              settings.MaxIncreaseRatio,
		MaxDecreaseRatio:              settings.MaxDecreaseRatio,
		RetryRateHighWatermark:        settings.RetryRateHighWatermark,
		RetrySuccessIncreaseThreshold: settings.RetrySuccessIncreaseThreshold,
		RetrySuccessFreezeThreshold:   settings.RetrySuccessFreezeThreshold,
		UpstreamErrorRateGate:         settings.UpstreamErrorRateGate,
		ExhaustedRateGate:             settings.ExhaustedRateGate,
		DecisionTTLSeconds:            settings.DecisionTTLSeconds,
		FreezeMinSeconds:              settings.FreezeMinSeconds,
		FreezeBadWindows:              settings.FreezeBadWindows,
		RecoveryGoodWindows:           settings.RecoveryGoodWindows,
		ProbationSeconds:              settings.ProbationSeconds,
		MinRetrySamplesForGate:        settings.MinRetrySamplesForGate,
	}
}

func adminOpenAIWarmPoolSettingsFromSystemSettings(settings *service.SystemSettings) service.OpenAIWarmPoolSettings {
	if settings == nil {
		return service.OpenAIWarmPoolSettings{}
	}
	return service.OpenAIWarmPoolSettings{
		Enabled:                      settings.OpenAIWarmPoolEnabled,
		BucketTargetSize:             settings.OpenAIWarmPoolBucketTargetSize,
		BucketRefillBelow:            settings.OpenAIWarmPoolBucketRefillBelow,
		BucketSyncFillMin:            settings.OpenAIWarmPoolBucketSyncFillMin,
		BucketEntryTTLSeconds:        settings.OpenAIWarmPoolBucketEntryTTLSeconds,
		BucketRefillCooldownSeconds:  settings.OpenAIWarmPoolBucketRefillCooldownSeconds,
		BucketRefillIntervalSeconds:  settings.OpenAIWarmPoolBucketRefillIntervalSeconds,
		GlobalTargetSize:             settings.OpenAIWarmPoolGlobalTargetSize,
		GlobalRefillBelow:            settings.OpenAIWarmPoolGlobalRefillBelow,
		GlobalEntryTTLSeconds:        settings.OpenAIWarmPoolGlobalEntryTTLSeconds,
		GlobalRefillCooldownSeconds:  settings.OpenAIWarmPoolGlobalRefillCooldownSeconds,
		GlobalRefillIntervalSeconds:  settings.OpenAIWarmPoolGlobalRefillIntervalSeconds,
		NetworkErrorPoolSize:         settings.OpenAIWarmPoolNetworkErrorPoolSize,
		NetworkErrorEntryTTLSeconds:  settings.OpenAIWarmPoolNetworkErrorEntryTTLSeconds,
		ProbeMaxCandidates:           settings.OpenAIWarmPoolProbeMaxCandidates,
		ProbeConcurrency:             settings.OpenAIWarmPoolProbeConcurrency,
		ProbeTimeoutSeconds:          settings.OpenAIWarmPoolProbeTimeoutSeconds,
		ProbeFailureCooldownSeconds:  settings.OpenAIWarmPoolProbeFailureCooldownSeconds,
		StartupGroupIDs:              ensureInt64SliceForJSON(settings.OpenAIWarmPoolStartupGroupIDs),
		ReleaseInactiveStartupGroups: settings.OpenAIWarmPoolReleaseInactiveStartupGroups,
	}
}

func ensureInt64SliceForJSON(values []int64) []int64 {
	if len(values) == 0 {
		return make([]int64, 0)
	}
	return append([]int64(nil), values...)
}

func resolveBoolSetting(value *bool, fallback bool) bool {
	if value != nil {
		return *value
	}
	return fallback
}

func resolveIntSetting(value *int, fallback int) int {
	if value != nil {
		return *value
	}
	return fallback
}

func resolveInt64SliceSetting(value *[]int64, fallback []int64) []int64 {
	if value == nil {
		return append([]int64(nil), fallback...)
	}
	result := make([]int64, 0, len(*value))
	seen := make(map[int64]struct{}, len(*value))
	for _, item := range *value {
		if item <= 0 {
			continue
		}
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		result = append(result, item)
	}
	slices.Sort(result)
	return result
}

func sanitizeAdminOpenAIWarmPoolSettings(input service.OpenAIWarmPoolSettings, fallback service.OpenAIWarmPoolSettings) service.OpenAIWarmPoolSettings {
	result := input
	if result.BucketTargetSize <= 0 {
		result.BucketTargetSize = fallback.BucketTargetSize
	}
	if result.BucketTargetSize <= 0 {
		result.BucketTargetSize = 10
	}
	if result.BucketRefillBelow <= 0 {
		result.BucketRefillBelow = fallback.BucketRefillBelow
	}
	if result.BucketRefillBelow <= 0 {
		result.BucketRefillBelow = 3
	}
	if result.BucketRefillBelow >= result.BucketTargetSize {
		result.BucketRefillBelow = result.BucketTargetSize - 1
	}
	if result.BucketRefillBelow <= 0 {
		result.BucketRefillBelow = 1
	}
	if result.BucketSyncFillMin < 0 {
		result.BucketSyncFillMin = fallback.BucketSyncFillMin
	}
	if result.BucketSyncFillMin < 0 {
		result.BucketSyncFillMin = 0
	}
	if result.BucketSyncFillMin > result.BucketTargetSize {
		result.BucketSyncFillMin = result.BucketTargetSize
	}
	if result.BucketEntryTTLSeconds <= 0 {
		result.BucketEntryTTLSeconds = fallback.BucketEntryTTLSeconds
	}
	if result.BucketEntryTTLSeconds <= 0 {
		result.BucketEntryTTLSeconds = 30
	}
	if result.BucketRefillCooldownSeconds < 0 {
		result.BucketRefillCooldownSeconds = fallback.BucketRefillCooldownSeconds
	}
	if result.BucketRefillCooldownSeconds < 0 {
		result.BucketRefillCooldownSeconds = 15
	}
	if result.BucketRefillIntervalSeconds < 0 {
		result.BucketRefillIntervalSeconds = fallback.BucketRefillIntervalSeconds
	}
	if result.BucketRefillIntervalSeconds < 0 {
		result.BucketRefillIntervalSeconds = 30
	}
	if result.GlobalTargetSize <= 0 {
		result.GlobalTargetSize = fallback.GlobalTargetSize
	}
	if result.GlobalTargetSize <= 0 {
		result.GlobalTargetSize = 30
	}
	if result.GlobalRefillBelow <= 0 {
		result.GlobalRefillBelow = fallback.GlobalRefillBelow
	}
	if result.GlobalRefillBelow <= 0 {
		result.GlobalRefillBelow = 10
	}
	if result.GlobalRefillBelow > result.GlobalTargetSize {
		result.GlobalRefillBelow = result.GlobalTargetSize
	}
	if result.GlobalEntryTTLSeconds <= 0 {
		result.GlobalEntryTTLSeconds = fallback.GlobalEntryTTLSeconds
	}
	if result.GlobalEntryTTLSeconds <= 0 {
		result.GlobalEntryTTLSeconds = 300
	}
	if result.GlobalRefillCooldownSeconds < 0 {
		result.GlobalRefillCooldownSeconds = fallback.GlobalRefillCooldownSeconds
	}
	if result.GlobalRefillCooldownSeconds < 0 {
		result.GlobalRefillCooldownSeconds = 60
	}
	if result.GlobalRefillIntervalSeconds < 0 {
		result.GlobalRefillIntervalSeconds = fallback.GlobalRefillIntervalSeconds
	}
	if result.GlobalRefillIntervalSeconds < 0 {
		result.GlobalRefillIntervalSeconds = 300
	}
	if result.NetworkErrorPoolSize < 0 {
		result.NetworkErrorPoolSize = fallback.NetworkErrorPoolSize
	}
	if result.NetworkErrorPoolSize < 0 {
		result.NetworkErrorPoolSize = 3
	}
	if result.NetworkErrorEntryTTLSeconds < 0 {
		result.NetworkErrorEntryTTLSeconds = fallback.NetworkErrorEntryTTLSeconds
	}
	if result.NetworkErrorEntryTTLSeconds < 0 {
		result.NetworkErrorEntryTTLSeconds = 120
	}
	if result.ProbeMaxCandidates <= 0 {
		result.ProbeMaxCandidates = fallback.ProbeMaxCandidates
	}
	if result.ProbeMaxCandidates <= 0 {
		result.ProbeMaxCandidates = 24
	}
	if result.ProbeConcurrency <= 0 {
		result.ProbeConcurrency = fallback.ProbeConcurrency
	}
	if result.ProbeConcurrency <= 0 {
		result.ProbeConcurrency = 4
	}
	if result.ProbeTimeoutSeconds <= 0 {
		result.ProbeTimeoutSeconds = fallback.ProbeTimeoutSeconds
	}
	if result.ProbeTimeoutSeconds <= 0 {
		result.ProbeTimeoutSeconds = 15
	}
	if result.ProbeFailureCooldownSeconds < 0 {
		result.ProbeFailureCooldownSeconds = fallback.ProbeFailureCooldownSeconds
	}
	if result.ProbeFailureCooldownSeconds < 0 {
		result.ProbeFailureCooldownSeconds = 120
	}
	return result
}
