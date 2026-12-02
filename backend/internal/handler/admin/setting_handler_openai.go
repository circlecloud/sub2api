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
