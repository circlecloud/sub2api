package admin

import (
	"encoding/json"
	"log/slog"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type UpdateOpenAISettingsRequest struct {
	OpenAIResponsesDeveloperPrefixModels *[]string                                       `json:"openai_responses_developer_prefix_models"`
	OpenAIExcelToolTransport             service.OpenAIExcelToolTransportInput           `json:"openai_excel_tool_transport"`
	OpenAIExcelJSONRawFields             service.OpenAIExcelJSONRawFieldsInput           `json:"openai_excel_json_raw_fields"`
	OpenAIExcelToolFilter                service.OpenAIExcelToolFilterInput              `json:"openai_excel_tool_filter"`
	OpenAIExcelTempUnschedulableRules    *service.OpenAIExcelTempUnschedulableRulesInput `json:"openai_excel_temp_unschedulable_rules"`

	OpenAIExcelProtocolRepairEnabled            *bool                                         `json:"openai_excel_protocol_repair_enabled"`
	OpenAIExcelCaptureTextEnabled               *bool                                         `json:"openai_excel_capture_text_enabled"`
	OpenAIExcelCaptureImageEnabled              *bool                                         `json:"openai_excel_capture_image_enabled"`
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
	OpenAISIWCFreeModelIDs                      *[]string                                     `json:"openai_siwc_free_model_ids"`
	OpenAISIWCPaidModelIDs                      *[]string                                     `json:"openai_siwc_paid_model_ids"`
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

func adminOpenAIExcelToolTransportConfig(settings *service.SystemSettings) service.OpenAIExcelToolTransportConfig {
	if settings != nil && settings.OpenAIExcelToolTransport != nil {
		return settings.OpenAIExcelToolTransport.Clone()
	}
	return service.DefaultOpenAIExcelToolTransportConfig()
}

func applyAdminOpenAIExcelToolTransportUpdate(target, previous *service.SystemSettings, input service.OpenAIExcelToolTransportInput) {
	value := adminOpenAIExcelToolTransportConfig(previous)
	target.OpenAIExcelToolTransportSet = input.Config != nil
	if input.Config != nil {
		value = input.Config.Clone()
	}
	target.OpenAIExcelToolTransport = &value
}

func appendAdminOpenAIExcelToolTransportDiff(changed []string, before, after *service.SystemSettings) []string {
	if !reflect.DeepEqual(adminOpenAIExcelToolTransportConfig(before), adminOpenAIExcelToolTransportConfig(after)) {
		changed = append(changed, service.SettingKeyOpenAIExcelToolTransport)
	}
	return changed
}

func adminOpenAIExcelJSONRawFieldsConfig(settings *service.SystemSettings) service.OpenAIExcelJSONRawFieldsConfig {
	if settings != nil && settings.OpenAIExcelJSONRawFields != nil {
		return settings.OpenAIExcelJSONRawFields.Clone()
	}
	return service.DefaultOpenAIExcelJSONRawFieldsConfig()
}

func applyAdminOpenAIExcelJSONRawFieldsUpdate(target, previous *service.SystemSettings, input service.OpenAIExcelJSONRawFieldsInput) {
	value := adminOpenAIExcelJSONRawFieldsConfig(previous)
	target.OpenAIExcelJSONRawFieldsSet = input.Config != nil
	if input.Config != nil {
		value = input.Config.Clone()
	}
	target.OpenAIExcelJSONRawFields = &value
}

func appendAdminOpenAIExcelJSONRawFieldsDiff(changed []string, before, after *service.SystemSettings) []string {
	if !reflect.DeepEqual(adminOpenAIExcelJSONRawFieldsConfig(before), adminOpenAIExcelJSONRawFieldsConfig(after)) {
		changed = append(changed, service.SettingKeyOpenAIExcelJSONRawFields)
	}
	return changed
}

func adminOpenAIExcelToolFilterConfig(settings *service.SystemSettings) service.OpenAIExcelToolFilterConfig {
	if settings != nil && settings.OpenAIExcelToolFilter != nil {
		return settings.OpenAIExcelToolFilter.Clone()
	}
	return service.DefaultOpenAIExcelToolFilterConfig()
}

func applyAdminOpenAIExcelToolFilterUpdate(target, previous *service.SystemSettings, input service.OpenAIExcelToolFilterInput) {
	value := adminOpenAIExcelToolFilterConfig(previous)
	target.OpenAIExcelToolFilterSet = input.Config != nil
	if input.Config != nil {
		value = input.Config.Clone()
	}
	target.OpenAIExcelToolFilter = &value
}

func appendAdminOpenAIExcelToolFilterDiff(changed []string, before, after *service.SystemSettings) []string {
	if !reflect.DeepEqual(adminOpenAIExcelToolFilterConfig(before), adminOpenAIExcelToolFilterConfig(after)) {
		changed = append(changed, service.SettingKeyOpenAIExcelToolFilter)
	}
	return changed
}

func cloneAdminOpenAIExcelTempUnschedulableRules(rules []service.TempUnschedulableRule) []service.TempUnschedulableRule {
	cloned := make([]service.TempUnschedulableRule, len(rules))
	for i, rule := range rules {
		cloned[i] = rule
		cloned[i].Keywords = append([]string{}, rule.Keywords...)
	}
	return cloned
}

func equalAdminOpenAIExcelTempUnschedulableRules(before, after []service.TempUnschedulableRule) bool {
	return slices.EqualFunc(before, after, func(a, b service.TempUnschedulableRule) bool {
		return a.ErrorCode == b.ErrorCode && a.DurationMinutes == b.DurationMinutes && a.Description == b.Description && a.Scope == b.Scope && slices.Equal(a.Keywords, b.Keywords)
	})
}

func applyAdminOpenAIExcelSettingsUpdate(target, previous *service.SystemSettings, intervals, statuses *[]int, codes *[]string, threshold *int, action *string, rules *service.OpenAIExcelTempUnschedulableRulesInput, protocolRepairEnabled *bool) {
	value := resolveBoolSetting(protocolRepairEnabled, resolveBoolSetting(previous.OpenAIExcelProtocolRepairEnabled, false))
	target.OpenAIExcelProtocolRepairEnabled = &value
	target.OpenAIExcelTempUnschedulableRules = cloneAdminOpenAIExcelTempUnschedulableRules(previous.OpenAIExcelTempUnschedulableRules)
	if rules != nil {
		target.OpenAIExcelTempUnschedulableRules = cloneAdminOpenAIExcelTempUnschedulableRules(*rules)
	}
	target.OpenAIExcelRetryIntervals = append([]int{}, previous.OpenAIExcelRetryIntervals...)
	if intervals != nil {
		target.OpenAIExcelRetryIntervals = append([]int{}, (*intervals)...)
	}
	target.OpenAIExcelRetryStatusCodes = append([]int{}, previous.OpenAIExcelRetryStatusCodes...)
	if statuses != nil {
		target.OpenAIExcelRetryStatusCodes = append([]int{}, (*statuses)...)
	}
	target.OpenAIExcelRetrySSEErrorCodes = append([]string{}, previous.OpenAIExcelRetrySSEErrorCodes...)
	if codes != nil {
		target.OpenAIExcelRetrySSEErrorCodes = append([]string{}, (*codes)...)
	}
	target.OpenAIExcelBlankDeltaThreshold = previous.OpenAIExcelBlankDeltaThreshold
	if threshold != nil {
		target.OpenAIExcelBlankDeltaThreshold = *threshold
	}
	target.OpenAIExcelBlankDeltaAction = previous.OpenAIExcelBlankDeltaAction
	if action != nil {
		target.OpenAIExcelBlankDeltaAction = *action
	}
}

func applyAdminOpenAIExcelModelSettingsUpdate(target, previous *service.SystemSettings, free, paid *[]string, threshold *int, fastEnabled *bool, fastModels *[]string) {
	target.OpenAIExcelFastBillingEnabled = previous.OpenAIExcelFastBillingEnabled
	if fastEnabled != nil {
		target.OpenAIExcelFastBillingEnabled = *fastEnabled
	}
	target.OpenAIExcelFastBillingModels = append([]string{}, previous.OpenAIExcelFastBillingModels...)
	if fastModels != nil {
		target.OpenAIExcelFastBillingModels = append([]string{}, (*fastModels)...)
	}
	target.OpenAIExcelFreeModels = nil
	if free != nil {
		target.OpenAIExcelFreeModels = append([]string{}, (*free)...)
	}
	target.OpenAIExcelPaidModels = nil
	if paid != nil {
		target.OpenAIExcelPaidModels = append([]string{}, (*paid)...)
	}
	target.OpenAIExcelContextCompactThreshold = previous.OpenAIExcelContextCompactThreshold
	if threshold != nil {
		target.OpenAIExcelContextCompactThreshold = *threshold
	}
}

func applyOpenAISettingsToSystemSettingsDTO(target *dto.SystemSettings, settings *service.SystemSettings) {
	if target == nil {
		return
	}
	openAI := buildOpenAISettingsDTO(settings)
	target.EnableOpenAIStreamRectifier = openAI.EnableOpenAIStreamRectifier
	target.EnableOpenAIStreamResponseHeaderRectifier = openAI.EnableOpenAIStreamResponseHeaderRectifier
	target.EnableOpenAIStreamFirstTokenRectifier = openAI.EnableOpenAIStreamFirstTokenRectifier
	target.EnableOpenAIStreamRectifierAdaptive = openAI.EnableOpenAIStreamRectifierAdaptive
	target.OpenAIStreamRectifierAdaptive = openAI.OpenAIStreamRectifierAdaptive
	target.OpenAIStreamResponseHeaderRectifierTimeouts = openAI.OpenAIStreamResponseHeaderRectifierTimeouts
	target.OpenAIStreamFirstTokenRectifierTimeouts = openAI.OpenAIStreamFirstTokenRectifierTimeouts
	target.OpenAIUsageProbeMethod = openAI.OpenAIUsageProbeMethod
	target.OpenAIIntelligenceDetection = openAI.OpenAIIntelligenceDetection.Clone()
	target.OpenAIModelRouterBlock = openAI.OpenAIModelRouterBlock.Clone()
	target.OpenAIHideGroupNameInErrors = openAI.OpenAIHideGroupNameInErrors
	target.OpenAIExcelToolTransport = openAI.OpenAIExcelToolTransport.Clone()
	target.OpenAIExcelJSONRawFields = openAI.OpenAIExcelJSONRawFields.Clone()
	target.OpenAIExcelToolFilter = openAI.OpenAIExcelToolFilter.Clone()
	target.OpenAIExcelProtocolRepairEnabled = openAI.OpenAIExcelProtocolRepairEnabled
	target.OpenAIExcelFastBillingEnabled = openAI.OpenAIExcelFastBillingEnabled
	target.OpenAIExcelFastBillingModels = append([]string{}, openAI.OpenAIExcelFastBillingModels...)
	target.OpenAIExcelFreeModels = append([]string{}, openAI.OpenAIExcelFreeModels...)
	target.OpenAIExcelPaidModels = append([]string{}, openAI.OpenAIExcelPaidModels...)
	target.OpenAISIWCFreeModelIDs = openAI.OpenAISIWCFreeModelIDs
	target.OpenAISIWCPaidModelIDs = openAI.OpenAISIWCPaidModelIDs
	target.OpenAIExcelContextCompactThreshold = openAI.OpenAIExcelContextCompactThreshold
	target.OpenAIExcelRetryIntervals = append([]int{}, openAI.OpenAIExcelRetryIntervals...)
	target.OpenAIExcelRetryStatusCodes = append([]int{}, openAI.OpenAIExcelRetryStatusCodes...)
	target.OpenAIExcelRetrySSEErrorCodes = append([]string{}, openAI.OpenAIExcelRetrySSEErrorCodes...)
	target.OpenAIExcelTempUnschedulableRules = cloneAdminOpenAIExcelTempUnschedulableRules(openAI.OpenAIExcelTempUnschedulableRules)
	target.OpenAIExcelBlankDeltaThreshold = openAI.OpenAIExcelBlankDeltaThreshold
	target.OpenAIExcelBlankDeltaAction = openAI.OpenAIExcelBlankDeltaAction
	target.OpenAIImageStreamKeepaliveEnabled = openAI.OpenAIImageStreamKeepaliveEnabled
	target.OpenAIImageStreamKeepaliveIntervalSeconds = openAI.OpenAIImageStreamKeepaliveIntervalSeconds
	target.OpenAILoginImageRequestCooldownSeconds = openAI.OpenAILoginImageRequestCooldownSeconds
	target.OpenAISubscriptionPriorityResetEnabled = openAI.OpenAISubscriptionPriorityResetEnabled
	target.OpenAISubscriptionPriorityExpiryEnabled = openAI.OpenAISubscriptionPriorityExpiryEnabled
	target.OpenAISchedulingMode = openAI.OpenAISchedulingMode
	target.OpenAIStickySessionCapacityRatio = openAI.OpenAIStickySessionCapacityRatio
	target.OpenAIStickySessionTTLSeconds = openAI.OpenAIStickySessionTTLSeconds
	target.OpenAIStickySessionRenewalSeconds = openAI.OpenAIStickySessionRenewalSeconds
	target.OpenAIStickySessionNoSlotAction = openAI.OpenAIStickySessionNoSlotAction
	target.OpenAIWarmPoolEnabled = openAI.OpenAIWarmPoolEnabled
	target.OpenAIWarmPoolBucketTargetSize = openAI.OpenAIWarmPoolBucketTargetSize
	target.OpenAIWarmPoolBucketRefillBelow = openAI.OpenAIWarmPoolBucketRefillBelow
	target.OpenAIWarmPoolBucketSyncFillMin = openAI.OpenAIWarmPoolBucketSyncFillMin
	target.OpenAIWarmPoolBucketEntryTTLSeconds = openAI.OpenAIWarmPoolBucketEntryTTLSeconds
	target.OpenAIWarmPoolBucketRefillCooldownSeconds = openAI.OpenAIWarmPoolBucketRefillCooldownSeconds
	target.OpenAIWarmPoolBucketRefillIntervalSeconds = openAI.OpenAIWarmPoolBucketRefillIntervalSeconds
	target.OpenAIWarmPoolGlobalTargetSize = openAI.OpenAIWarmPoolGlobalTargetSize
	target.OpenAIWarmPoolGlobalRefillBelow = openAI.OpenAIWarmPoolGlobalRefillBelow
	target.OpenAIWarmPoolGlobalEntryTTLSeconds = openAI.OpenAIWarmPoolGlobalEntryTTLSeconds
	target.OpenAIWarmPoolGlobalRefillCooldownSeconds = openAI.OpenAIWarmPoolGlobalRefillCooldownSeconds
	target.OpenAIWarmPoolGlobalRefillIntervalSeconds = openAI.OpenAIWarmPoolGlobalRefillIntervalSeconds
	target.OpenAIWarmPoolNetworkErrorPoolSize = openAI.OpenAIWarmPoolNetworkErrorPoolSize
	target.OpenAIWarmPoolNetworkErrorEntryTTLSeconds = openAI.OpenAIWarmPoolNetworkErrorEntryTTLSeconds
	target.OpenAIWarmPoolProbeMaxCandidates = openAI.OpenAIWarmPoolProbeMaxCandidates
	target.OpenAIWarmPoolProbeConcurrency = openAI.OpenAIWarmPoolProbeConcurrency
	target.OpenAIWarmPoolProbeTimeoutSeconds = openAI.OpenAIWarmPoolProbeTimeoutSeconds
	target.OpenAIWarmPoolProbeFailureCooldownSeconds = openAI.OpenAIWarmPoolProbeFailureCooldownSeconds
	target.OpenAIWarmPoolStartupGroupIDs = openAI.OpenAIWarmPoolStartupGroupIDs
	target.OpenAIWarmPoolReleaseInactiveStartupGroups = openAI.OpenAIWarmPoolReleaseInactiveStartupGroups
}

func adminOpenAISIWCModelListSettings(settings *service.SystemSettings) service.OpenAIModelListSettings {
	catalogs := service.DefaultOpenAISIWCModelListSettings()
	if settings == nil {
		return catalogs
	}
	if len(settings.OpenAISIWCFreeModelIDs) > 0 {
		catalogs.FreeModelIDs = slices.Clone(settings.OpenAISIWCFreeModelIDs)
	}
	if len(settings.OpenAISIWCPaidModelIDs) > 0 {
		catalogs.PaidModelIDs = slices.Clone(settings.OpenAISIWCPaidModelIDs)
	}
	return catalogs
}

func buildOpenAISettingsDTO(settings *service.SystemSettings) dto.OpenAISettings {
	defaultBackendModelMapping := defaultOpenAIImageBackendModelMappingSettingsDTO()
	defaultBackendConfig := defaultOpenAIImageBackendConfigSettingsDTO()
	sessionDefaults := service.DefaultOpenAISessionSchedulingSettings()
	excelDefaults := (*service.SettingService)(nil).GetOpenAIExcelSettings(nil)
	siwc := adminOpenAISIWCModelListSettings(settings)
	response := dto.OpenAISettings{
		OpenAISIWCFreeModelIDs:                  siwc.FreeModelIDs,
		OpenAISIWCPaidModelIDs:                  siwc.PaidModelIDs,
		OpenAIExcelToolTransport:                excelDefaults.ToolTransport.Clone(),
		OpenAIExcelJSONRawFields:                excelDefaults.JSONRawFields.Clone(),
		OpenAIExcelToolFilter:                   excelDefaults.ToolFilter.Clone(),
		OpenAIExcelFastBillingModels:            excelDefaults.FastBillingModels,
		OpenAIExcelFreeModels:                   excelDefaults.FreeModels,
		OpenAIExcelPaidModels:                   excelDefaults.PaidModels,
		OpenAIExcelContextCompactThreshold:      excelDefaults.ContextCompactThreshold,
		OpenAIIntelligenceDetection:             service.DefaultOpenAIIntelligenceDetectionConfig(),
		OpenAIModelRouterBlock:                  service.OpenAIModelRouterBlockConfig{}.Clone(),
		OpenAISubscriptionPriorityResetEnabled:  sessionDefaults.SubscriptionPriorityResetEnabled,
		OpenAISubscriptionPriorityExpiryEnabled: sessionDefaults.SubscriptionPriorityExpiryEnabled,
		OpenAISchedulingMode:                    sessionDefaults.Mode,
		OpenAIStickySessionCapacityRatio:        sessionDefaults.CapacityRatio,
		OpenAIStickySessionTTLSeconds:           sessionDefaults.TTLSeconds,
		OpenAIStickySessionRenewalSeconds:       sessionDefaults.RenewalSeconds,
		OpenAIStickySessionNoSlotAction:         service.OpenAIStickySessionNoSlotActionWait,
		OpenAIExcelRetryIntervals:               []int{},
		OpenAIExcelRetryStatusCodes:             excelDefaults.RetryStatusCodes,
		OpenAIExcelRetrySSEErrorCodes:           excelDefaults.RetrySSEErrorCodes,
		OpenAIExcelTempUnschedulableRules:       excelDefaults.TempUnschedulableRules,
		OpenAIExcelBlankDeltaThreshold:          excelDefaults.BlankDeltaThreshold,
		OpenAIExcelBlankDeltaAction:             "complete_tools",
		OpenAIChatImageObjectStorage:            defaultOpenAIChatImageObjectStorageSettingsDTO(),
		OpenAIWebBackendModelMapping:            defaultBackendModelMapping,
		OpenAIWebBackendConfig:                  defaultBackendConfig,
		OpenAIImageBackendModelMapping:          defaultBackendModelMapping,
		OpenAIImageBackendConfig:                defaultBackendConfig,
		OpenAIImageResponsesModelMapping:        defaultOpenAIImageResponsesModelMappingSettingsDTO(),
	}
	if settings == nil {
		response.OpenAIWarmPoolStartupGroupIDs = make([]int64, 0)
		return response
	}

	response.EnableOpenAIStreamRectifier = settings.EnableOpenAIStreamRectifier
	response.EnableOpenAIStreamResponseHeaderRectifier = settings.EnableOpenAIStreamResponseHeaderRectifier
	response.EnableOpenAIStreamFirstTokenRectifier = settings.EnableOpenAIStreamFirstTokenRectifier
	response.EnableOpenAIStreamRectifierAdaptive = settings.EnableOpenAIStreamRectifierAdaptive
	response.OpenAIStreamRectifierAdaptive = openAIStreamRectifierAdaptiveSettingsFromService(settings.OpenAIStreamRectifierAdaptiveSettings)
	response.OpenAIStreamResponseHeaderRectifierTimeouts = append([]int(nil), settings.OpenAIStreamResponseHeaderRectifierTimeouts...)
	response.OpenAIStreamFirstTokenRectifierTimeouts = append([]int(nil), settings.OpenAIStreamFirstTokenRectifierTimeouts...)
	response.OpenAIUsageProbeMethod = settings.OpenAIUsageProbeMethod
	response.OpenAIIntelligenceDetection = settings.OpenAIIntelligenceDetection.Clone()
	response.OpenAIModelRouterBlock = settings.OpenAIModelRouterBlock.Clone()
	response.OpenAIHideGroupNameInErrors = settings.OpenAIHideGroupNameInErrors
	response.OpenAIExcelFreeModels = append([]string{}, settings.OpenAIExcelFreeModels...)
	response.OpenAIExcelPaidModels = append([]string{}, settings.OpenAIExcelPaidModels...)
	response.OpenAIExcelToolTransport = adminOpenAIExcelToolTransportConfig(settings)
	response.OpenAIExcelJSONRawFields = adminOpenAIExcelJSONRawFieldsConfig(settings)
	response.OpenAIExcelToolFilter = adminOpenAIExcelToolFilterConfig(settings)
	response.OpenAIExcelProtocolRepairEnabled = resolveBoolSetting(settings.OpenAIExcelProtocolRepairEnabled, false)
	response.OpenAIExcelCaptureTextEnabled = settings.OpenAIExcelCaptureTextEnabled
	response.OpenAIExcelCaptureImageEnabled = settings.OpenAIExcelCaptureImageEnabled
	response.OpenAIExcelFastBillingEnabled = settings.OpenAIExcelFastBillingEnabled
	response.OpenAIExcelFastBillingModels = append([]string{}, settings.OpenAIExcelFastBillingModels...)
	response.OpenAIExcelContextCompactThreshold = settings.OpenAIExcelContextCompactThreshold
	response.OpenAIExcelRetryIntervals = append([]int{}, settings.OpenAIExcelRetryIntervals...)
	response.OpenAIExcelRetryStatusCodes = append([]int{}, settings.OpenAIExcelRetryStatusCodes...)
	response.OpenAIExcelRetrySSEErrorCodes = append([]string{}, settings.OpenAIExcelRetrySSEErrorCodes...)
	response.OpenAIExcelTempUnschedulableRules = cloneAdminOpenAIExcelTempUnschedulableRules(settings.OpenAIExcelTempUnschedulableRules)
	response.OpenAIExcelBlankDeltaThreshold = settings.OpenAIExcelBlankDeltaThreshold
	response.OpenAIExcelBlankDeltaAction = settings.OpenAIExcelBlankDeltaAction
	response.OpenAIImageStreamKeepaliveEnabled = settings.OpenAIImageStreamKeepaliveEnabled
	response.OpenAIImageStreamKeepaliveIntervalSeconds = settings.OpenAIImageStreamKeepaliveIntervalSeconds
	response.OpenAILoginImageRequestCooldownSeconds = settings.OpenAILoginImageRequestCooldownSeconds
	response.OpenAISubscriptionPriorityResetEnabled = settings.OpenAISubscriptionPriorityResetEnabled
	response.OpenAISubscriptionPriorityExpiryEnabled = settings.OpenAISubscriptionPriorityExpiryEnabled
	response.OpenAISchedulingMode = settings.OpenAISchedulingMode
	response.OpenAIStickySessionCapacityRatio = settings.OpenAIStickySessionCapacityRatio
	response.OpenAIStickySessionTTLSeconds = settings.OpenAIStickySessionTTLSeconds
	response.OpenAIStickySessionRenewalSeconds = settings.OpenAIStickySessionRenewalSeconds
	response.OpenAIStickySessionNoSlotAction = service.NormalizeOpenAIStickySessionNoSlotAction(settings.OpenAIStickySessionNoSlotAction)
	response.OpenAIWarmPoolEnabled = settings.OpenAIWarmPoolEnabled
	response.OpenAIWarmPoolBucketTargetSize = settings.OpenAIWarmPoolBucketTargetSize
	response.OpenAIWarmPoolBucketRefillBelow = settings.OpenAIWarmPoolBucketRefillBelow
	response.OpenAIWarmPoolBucketSyncFillMin = settings.OpenAIWarmPoolBucketSyncFillMin
	response.OpenAIWarmPoolBucketEntryTTLSeconds = settings.OpenAIWarmPoolBucketEntryTTLSeconds
	response.OpenAIWarmPoolBucketRefillCooldownSeconds = settings.OpenAIWarmPoolBucketRefillCooldownSeconds
	response.OpenAIWarmPoolBucketRefillIntervalSeconds = settings.OpenAIWarmPoolBucketRefillIntervalSeconds
	response.OpenAIWarmPoolGlobalTargetSize = settings.OpenAIWarmPoolGlobalTargetSize
	response.OpenAIWarmPoolGlobalRefillBelow = settings.OpenAIWarmPoolGlobalRefillBelow
	response.OpenAIWarmPoolGlobalEntryTTLSeconds = settings.OpenAIWarmPoolGlobalEntryTTLSeconds
	response.OpenAIWarmPoolGlobalRefillCooldownSeconds = settings.OpenAIWarmPoolGlobalRefillCooldownSeconds
	response.OpenAIWarmPoolGlobalRefillIntervalSeconds = settings.OpenAIWarmPoolGlobalRefillIntervalSeconds
	response.OpenAIWarmPoolNetworkErrorPoolSize = settings.OpenAIWarmPoolNetworkErrorPoolSize
	response.OpenAIWarmPoolNetworkErrorEntryTTLSeconds = settings.OpenAIWarmPoolNetworkErrorEntryTTLSeconds
	response.OpenAIWarmPoolProbeMaxCandidates = settings.OpenAIWarmPoolProbeMaxCandidates
	response.OpenAIWarmPoolProbeConcurrency = settings.OpenAIWarmPoolProbeConcurrency
	response.OpenAIWarmPoolProbeTimeoutSeconds = settings.OpenAIWarmPoolProbeTimeoutSeconds
	response.OpenAIWarmPoolProbeFailureCooldownSeconds = settings.OpenAIWarmPoolProbeFailureCooldownSeconds
	response.OpenAIWarmPoolStartupGroupIDs = ensureInt64SliceForJSON(settings.OpenAIWarmPoolStartupGroupIDs)
	response.OpenAIWarmPoolReleaseInactiveStartupGroups = settings.OpenAIWarmPoolReleaseInactiveStartupGroups
	return response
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

func (h *SettingHandler) GetOpenAISettings(c *gin.Context) {
	settings, err := h.settingService.GetAllSettings(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if err := adminOpenAIExcelToolTransportConfig(settings).Validate(); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if err := adminOpenAIExcelJSONRawFieldsConfig(settings).Validate(); err != nil {
		response.ErrorFrom(c, err)
		return
	}

	openAIChatImageObjectStorage, err := h.getOpenAIChatImageObjectStorageSettings(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	openAIImageBackendModelMapping, err := h.getOpenAIImageBackendModelMappingSettings(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	openAIImageBackendConfig, err := h.getOpenAIImageBackendConfigSettings(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	openAIImageResponsesModelMapping, err := h.getOpenAIImageResponsesModelMappingSettings(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	openAIModelLists, err := h.settingService.GetOpenAIModelListSettings(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	payload := buildOpenAISettingsDTO(settings)
	payload.OpenAIResponsesDeveloperPrefixModels = h.settingService.GetOpenAIResponsesDeveloperPrefixModels(c.Request.Context())
	payload.OpenAIChatImageObjectStorage = openAIChatImageObjectStorage
	payload.OpenAIWebBackendModelMapping = openAIImageBackendModelMapping
	payload.OpenAIWebBackendConfig = openAIImageBackendConfig
	payload.OpenAIImageBackendModelMapping = openAIImageBackendModelMapping
	payload.OpenAIImageBackendConfig = openAIImageBackendConfig
	payload.OpenAIImageResponsesModelMapping = openAIImageResponsesModelMapping
	applyOpenAIModelListSettingsToDTO(&payload, openAIModelLists)
	payload.OpenAIWebImageModelIDs = service.OpenAIImageBackendModelIDsForModelsList(c.Request.Context(), h.settingService)
	response.Success(c, payload)
}

func (h *SettingHandler) UpdateOpenAISettings(c *gin.Context) {
	var req UpdateOpenAISettingsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	ctx := c.Request.Context()
	additionalUpdates := make(map[string]string, 7)
	if req.OpenAIExcelCaptureTextEnabled != nil {
		additionalUpdates[service.SettingKeyOpenAIExcelCaptureTextEnabled] = strconv.FormatBool(*req.OpenAIExcelCaptureTextEnabled)
	}
	if req.OpenAIExcelCaptureImageEnabled != nil {
		additionalUpdates[service.SettingKeyOpenAIExcelCaptureImageEnabled] = strconv.FormatBool(*req.OpenAIExcelCaptureImageEnabled)
	}
	if req.OpenAIResponsesDeveloperPrefixModels != nil {
		encoded, err := json.Marshal(service.NormalizeOpenAIResponsesDeveloperPrefixModels(*req.OpenAIResponsesDeveloperPrefixModels))
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		additionalUpdates[service.SettingKeyOpenAIResponsesDeveloperPrefixModels] = string(encoded)
	}

	openAIModelLists, err := h.settingService.GetOpenAIModelListSettings(ctx)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if req.OpenAIFreeModelIDs != nil || req.OpenAIPaidModelIDs != nil {
		candidate := &service.OpenAIModelListSettings{}
		if openAIModelLists != nil {
			candidate.FreeModelIDs = append([]string(nil), openAIModelLists.FreeModelIDs...)
			candidate.PaidModelIDs = append([]string(nil), openAIModelLists.PaidModelIDs...)
		}
		if req.OpenAIFreeModelIDs != nil {
			candidate.FreeModelIDs = append([]string(nil), (*req.OpenAIFreeModelIDs)...)
		}
		if req.OpenAIPaidModelIDs != nil {
			candidate.PaidModelIDs = append([]string(nil), (*req.OpenAIPaidModelIDs)...)
		}
		modelListUpdates, normalizedModelLists, err := service.PrepareOpenAIModelListSettingsUpdates(candidate)
		if err != nil {
			response.BadRequest(c, err.Error())
			return
		}
		for key, value := range modelListUpdates {
			additionalUpdates[key] = value
		}
		openAIModelLists = normalizedModelLists
	}

	openAIChatImageObjectStorage := defaultOpenAIChatImageObjectStorageSettingsDTO()
	if req.OpenAIChatImageObjectStorage != nil {
		if h.openAIChatImageObjectStorageService == nil {
			response.BadRequest(c, "OpenAI chat image object storage service is unavailable")
			return
		}
		cfg := openAIChatImageObjectStorageServiceConfigFromDTO(*req.OpenAIChatImageObjectStorage)
		if err := h.openAIChatImageObjectStorageService.ValidateConfigForUpdate(ctx, cfg); err != nil {
			response.ErrorFrom(c, err)
			return
		}
		encoded, responseCfg, err := h.openAIChatImageObjectStorageService.PrepareConfigValueForUpdate(ctx, cfg)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		additionalUpdates[service.SettingKeyOpenAIChatImageObjectStorageConfig] = encoded
		openAIChatImageObjectStorage = openAIChatImageObjectStorageSettingsFromService(responseCfg)
	} else {
		cfg, err := h.getOpenAIChatImageObjectStorageSettings(ctx)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		openAIChatImageObjectStorage = cfg
	}

	openAIImageBackendModelMapping := defaultOpenAIImageBackendModelMappingSettingsDTO()
	requestedOpenAIBackendModelMapping := req.OpenAIWebBackendModelMapping
	if requestedOpenAIBackendModelMapping == nil {
		requestedOpenAIBackendModelMapping = req.OpenAIImageBackendModelMapping
	}
	if requestedOpenAIBackendModelMapping != nil {
		cfg := service.NormalizeOpenAIImageBackendModelMappingConfig(openAIImageBackendModelMappingServiceConfigFromDTO(*requestedOpenAIBackendModelMapping))
		encoded, err := json.Marshal(cfg)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		additionalUpdates[service.SettingKeyOpenAIWebBackendModelMapping] = string(encoded)
		openAIImageBackendModelMapping = openAIImageBackendModelMappingSettingsFromService(cfg)
	} else {
		cfg, err := h.getOpenAIImageBackendModelMappingSettings(ctx)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		openAIImageBackendModelMapping = cfg
	}

	openAIImageBackendConfig := defaultOpenAIImageBackendConfigSettingsDTO()
	currentOpenAIImageBackendConfig, err := h.settingService.GetOpenAIWebBackendConfig(ctx)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	requestedOpenAIBackendConfig := req.OpenAIWebBackendConfig
	if requestedOpenAIBackendConfig == nil {
		requestedOpenAIBackendConfig = req.OpenAIImageBackendConfig
	}
	if requestedOpenAIBackendConfig != nil {
		cfg := mergeOpenAIImageBackendConfigPatch(currentOpenAIImageBackendConfig, *requestedOpenAIBackendConfig)
		if err := service.ValidateOpenAIImageBackendTimezone(cfg.Timezone); err != nil {
			response.BadRequest(c, err.Error())
			return
		}
		encoded, err := service.MarshalOpenAIImageBackendConfig(cfg)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		additionalUpdates[service.SettingKeyOpenAIWebBackendConfig] = encoded
		openAIImageBackendConfig = openAIImageBackendConfigSettingsFromService(cfg)
	} else {
		openAIImageBackendConfig = openAIImageBackendConfigSettingsFromService(currentOpenAIImageBackendConfig)
	}

	openAIImageResponsesModelMapping := defaultOpenAIImageResponsesModelMappingSettingsDTO()
	if req.OpenAIImageResponsesModelMapping != nil {
		cfg := service.NormalizeOpenAIImageResponsesModelMappingConfig(openAIImageResponsesModelMappingServiceConfigFromDTO(*req.OpenAIImageResponsesModelMapping))
		encoded, err := json.Marshal(cfg)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		additionalUpdates[service.SettingKeyOpenAIImageResponsesModelMappingConfig] = string(encoded)
		openAIImageResponsesModelMapping = openAIImageResponsesModelMappingSettingsFromService(cfg)
	} else {
		cfg, err := h.getOpenAIImageResponsesModelMappingSettings(ctx)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		openAIImageResponsesModelMapping = cfg
	}

	previousSettings, err := h.settingService.GetAllSettings(ctx)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if previousSettings == nil {
		previousSettings = &service.SystemSettings{}
	}
	if req.OpenAIExcelToolTransport.Config == nil {
		if err := adminOpenAIExcelToolTransportConfig(previousSettings).Validate(); err != nil {
			response.ErrorFrom(c, err)
			return
		}
	}
	if req.OpenAIExcelJSONRawFields.Config == nil {
		if err := adminOpenAIExcelJSONRawFieldsConfig(previousSettings).Validate(); err != nil {
			response.ErrorFrom(c, err)
			return
		}
	}
	updatedSettings := *previousSettings
	if err := updatedSettings.SetOpenAISIWCModelListPatch(req.OpenAISIWCFreeModelIDs, req.OpenAISIWCPaidModelIDs); err != nil {
		response.BadRequest(c, err.Error())
		return
	}
	applyAdminOpenAISettingsUpdate(&updatedSettings, previousSettings, req)
	if err := (service.OpenAISessionSchedulingSettings{
		Mode:           updatedSettings.OpenAISchedulingMode,
		CapacityRatio:  updatedSettings.OpenAIStickySessionCapacityRatio,
		TTLSeconds:     updatedSettings.OpenAIStickySessionTTLSeconds,
		RenewalSeconds: updatedSettings.OpenAIStickySessionRenewalSeconds,
	}).Validate(); err != nil {
		response.BadRequest(c, err.Error())
		return
	}

	if err := h.settingService.UpdateOpenAISettingsWithAdditionalUpdates(ctx, &updatedSettings, additionalUpdates); err != nil {
		response.ErrorFrom(c, err)
		return
	}

	excel := h.settingService.GetOpenAIExcelSettings(ctx)
	protocolRepairEnabled := excel.ProtocolRepairEnabled
	toolTransport := excel.ToolTransport.Clone()
	updatedSettings.OpenAIExcelToolTransport = &toolTransport
	updatedSettings.OpenAIExcelToolTransportSet = false
	jsonRawFields := excel.JSONRawFields.Clone()
	updatedSettings.OpenAIExcelJSONRawFields = &jsonRawFields
	updatedSettings.OpenAIExcelJSONRawFieldsSet = false
	toolFilter := excel.ToolFilter.Clone()
	updatedSettings.OpenAIExcelToolFilter = &toolFilter
	updatedSettings.OpenAIExcelToolFilterSet = false
	updatedSettings.OpenAIExcelProtocolRepairEnabled = &protocolRepairEnabled
	updatedSettings.OpenAIExcelCaptureTextEnabled = excel.CaptureTextEnabled
	updatedSettings.OpenAIExcelCaptureImageEnabled = excel.CaptureImageEnabled
	updatedSettings.OpenAIExcelFastBillingEnabled = excel.FastBillingEnabled
	updatedSettings.OpenAIExcelFastBillingModels = excel.FastBillingModels
	updatedSettings.OpenAIExcelFreeModels = excel.FreeModels
	updatedSettings.OpenAIExcelPaidModels = excel.PaidModels
	updatedSettings.OpenAIExcelContextCompactThreshold = excel.ContextCompactThreshold
	updatedSettings.OpenAIExcelRetryIntervals = excel.RetryIntervals
	updatedSettings.OpenAIExcelRetryStatusCodes = excel.RetryStatusCodes
	updatedSettings.OpenAIExcelRetrySSEErrorCodes = excel.RetrySSEErrorCodes
	updatedSettings.OpenAIExcelTempUnschedulableRules = cloneAdminOpenAIExcelTempUnschedulableRules(excel.TempUnschedulableRules)
	h.auditOpenAISettingsUpdate(c, previousSettings, &updatedSettings)
	// Read back both tiers so a concurrent update to the other tier is reflected.
	if siwc, err := h.settingService.GetOpenAISIWCModelListSettings(ctx); err == nil {
		updatedSettings.OpenAISIWCFreeModelIDs = siwc.FreeModelIDs
		updatedSettings.OpenAISIWCPaidModelIDs = siwc.PaidModelIDs
	}

	payload := buildOpenAISettingsDTO(&updatedSettings)
	payload.OpenAIResponsesDeveloperPrefixModels = h.settingService.GetOpenAIResponsesDeveloperPrefixModels(ctx)
	payload.OpenAIChatImageObjectStorage = openAIChatImageObjectStorage
	payload.OpenAIWebBackendModelMapping = openAIImageBackendModelMapping
	payload.OpenAIWebBackendConfig = openAIImageBackendConfig
	payload.OpenAIImageBackendModelMapping = openAIImageBackendModelMapping
	payload.OpenAIImageBackendConfig = openAIImageBackendConfig
	payload.OpenAIImageResponsesModelMapping = openAIImageResponsesModelMapping
	applyOpenAIModelListSettingsToDTO(&payload, openAIModelLists)
	response.Success(c, payload)
}

func (h *SettingHandler) auditOpenAISettingsUpdate(c *gin.Context, before *service.SystemSettings, after *service.SystemSettings) {
	if before == nil || after == nil {
		return
	}
	changed := appendAdminOpenAIDiff(nil, before, after)
	if len(changed) == 0 {
		return
	}
	subject, _ := middleware.GetAuthSubjectFromContext(c)
	role, _ := middleware.GetUserRoleFromContext(c)
	slog.Info("settings updated",
		"audit", true,
		"user_id", subject.UserID,
		"role", role,
		"changed", changed,
	)
}

func applyAdminOpenAISettingsUpdate(target *service.SystemSettings, previous *service.SystemSettings, req UpdateOpenAISettingsRequest) {
	if target == nil {
		return
	}
	if previous == nil {
		previous = &service.SystemSettings{}
	}

	target.EnableOpenAIStreamRectifier = resolveBoolSetting(req.EnableOpenAIStreamRectifier, previous.EnableOpenAIStreamRectifier)
	target.EnableOpenAIStreamResponseHeaderRectifier = resolveBoolSetting(req.EnableOpenAIStreamResponseHeaderRectifier, previous.EnableOpenAIStreamResponseHeaderRectifier)
	target.EnableOpenAIStreamFirstTokenRectifier = resolveBoolSetting(req.EnableOpenAIStreamFirstTokenRectifier, previous.EnableOpenAIStreamFirstTokenRectifier)
	target.EnableOpenAIStreamRectifierAdaptive = resolveBoolSetting(req.EnableOpenAIStreamRectifierAdaptive, previous.EnableOpenAIStreamRectifierAdaptive)
	if req.OpenAIStreamRectifierAdaptive != nil {
		target.OpenAIStreamRectifierAdaptiveSettings = service.NormalizeOpenAIStreamRectifierAdaptiveSettings(openAIStreamRectifierAdaptiveSettingsToService(*req.OpenAIStreamRectifierAdaptive))
	} else {
		target.OpenAIStreamRectifierAdaptiveSettings = service.NormalizeOpenAIStreamRectifierAdaptiveSettings(previous.OpenAIStreamRectifierAdaptiveSettings)
	}
	if req.OpenAIStreamResponseHeaderRectifierTimeouts != nil {
		target.OpenAIStreamResponseHeaderRectifierTimeouts = append([]int(nil), (*req.OpenAIStreamResponseHeaderRectifierTimeouts)...)
	} else {
		target.OpenAIStreamResponseHeaderRectifierTimeouts = append([]int(nil), previous.OpenAIStreamResponseHeaderRectifierTimeouts...)
	}
	if req.OpenAIStreamFirstTokenRectifierTimeouts != nil {
		target.OpenAIStreamFirstTokenRectifierTimeouts = append([]int(nil), (*req.OpenAIStreamFirstTokenRectifierTimeouts)...)
	} else {
		target.OpenAIStreamFirstTokenRectifierTimeouts = append([]int(nil), previous.OpenAIStreamFirstTokenRectifierTimeouts...)
	}
	target.OpenAIIntelligenceDetection = previous.OpenAIIntelligenceDetection.Clone()
	if req.OpenAIIntelligenceDetection != nil {
		target.OpenAIIntelligenceDetection = req.OpenAIIntelligenceDetection.Clone()
	}
	target.OpenAIModelRouterBlock = previous.OpenAIModelRouterBlock.Clone()
	if req.OpenAIModelRouterBlock.Config != nil {
		target.OpenAIModelRouterBlock = req.OpenAIModelRouterBlock.Config.Clone()
	}
	target.OpenAIHideGroupNameInErrors = previous.OpenAIHideGroupNameInErrors
	if req.OpenAIHideGroupNameInErrors != nil {
		target.OpenAIHideGroupNameInErrors = *req.OpenAIHideGroupNameInErrors
	}
	target.OpenAIUsageProbeMethod = previous.OpenAIUsageProbeMethod
	if req.OpenAIUsageProbeMethod != nil {
		target.OpenAIUsageProbeMethod = service.NormalizeOpenAIUsageProbeMethod(*req.OpenAIUsageProbeMethod)
	}
	applyAdminOpenAIExcelToolTransportUpdate(target, previous, req.OpenAIExcelToolTransport)
	applyAdminOpenAIExcelJSONRawFieldsUpdate(target, previous, req.OpenAIExcelJSONRawFields)
	applyAdminOpenAIExcelToolFilterUpdate(target, previous, req.OpenAIExcelToolFilter)
	applyAdminOpenAIExcelModelSettingsUpdate(target, previous, req.OpenAIExcelFreeModels, req.OpenAIExcelPaidModels, req.OpenAIExcelContextCompactThreshold, req.OpenAIExcelFastBillingEnabled, req.OpenAIExcelFastBillingModels)
	applyAdminOpenAIExcelSettingsUpdate(target, previous, req.OpenAIExcelRetryIntervals, req.OpenAIExcelRetryStatusCodes, req.OpenAIExcelRetrySSEErrorCodes, req.OpenAIExcelBlankDeltaThreshold, req.OpenAIExcelBlankDeltaAction, req.OpenAIExcelTempUnschedulableRules, req.OpenAIExcelProtocolRepairEnabled)
	target.OpenAIImageStreamKeepaliveEnabled = resolveBoolSetting(req.OpenAIImageStreamKeepaliveEnabled, previous.OpenAIImageStreamKeepaliveEnabled)
	target.OpenAIImageStreamKeepaliveIntervalSeconds = service.NormalizeOpenAIImageStreamKeepaliveIntervalSeconds(resolveIntSetting(req.OpenAIImageStreamKeepaliveIntervalSeconds, previous.OpenAIImageStreamKeepaliveIntervalSeconds))
	target.OpenAILoginImageRequestCooldownSeconds = service.NormalizeOpenAILoginImageRequestCooldownSeconds(resolveIntSetting(req.OpenAILoginImageRequestCooldownSeconds, previous.OpenAILoginImageRequestCooldownSeconds))
	target.OpenAISubscriptionPriorityResetEnabled = previous.OpenAISubscriptionPriorityResetEnabled
	if req.OpenAISubscriptionPriorityResetEnabled != nil {
		target.OpenAISubscriptionPriorityResetEnabled = *req.OpenAISubscriptionPriorityResetEnabled
	}
	target.OpenAISubscriptionPriorityExpiryEnabled = previous.OpenAISubscriptionPriorityExpiryEnabled
	if req.OpenAISubscriptionPriorityExpiryEnabled != nil {
		target.OpenAISubscriptionPriorityExpiryEnabled = *req.OpenAISubscriptionPriorityExpiryEnabled
	}
	target.OpenAISchedulingMode = previous.OpenAISchedulingMode
	if req.OpenAISchedulingMode != nil {
		target.OpenAISchedulingMode = *req.OpenAISchedulingMode
	}
	target.OpenAIStickySessionCapacityRatio = previous.OpenAIStickySessionCapacityRatio
	if req.OpenAIStickySessionCapacityRatio != nil {
		target.OpenAIStickySessionCapacityRatio = *req.OpenAIStickySessionCapacityRatio
	}
	target.OpenAIStickySessionTTLSeconds = previous.OpenAIStickySessionTTLSeconds
	if req.OpenAIStickySessionTTLSeconds != nil {
		target.OpenAIStickySessionTTLSeconds = *req.OpenAIStickySessionTTLSeconds
	}
	target.OpenAIStickySessionRenewalSeconds = previous.OpenAIStickySessionRenewalSeconds
	if req.OpenAIStickySessionRenewalSeconds != nil {
		target.OpenAIStickySessionRenewalSeconds = *req.OpenAIStickySessionRenewalSeconds
	}
	target.OpenAIStickySessionNoSlotAction = previous.OpenAIStickySessionNoSlotAction
	if req.OpenAIStickySessionNoSlotAction != nil {
		target.OpenAIStickySessionNoSlotAction = service.NormalizeOpenAIStickySessionNoSlotAction(*req.OpenAIStickySessionNoSlotAction)
	} else {
		target.OpenAIStickySessionNoSlotAction = service.NormalizeOpenAIStickySessionNoSlotAction(target.OpenAIStickySessionNoSlotAction)
	}

	warmPoolDefaults := adminOpenAIWarmPoolSettingsFromSystemSettings(previous)
	warmPoolSettings := sanitizeAdminOpenAIWarmPoolSettings(service.OpenAIWarmPoolSettings{
		Enabled:                      resolveBoolSetting(req.OpenAIWarmPoolEnabled, warmPoolDefaults.Enabled),
		BucketTargetSize:             resolveIntSetting(req.OpenAIWarmPoolBucketTargetSize, warmPoolDefaults.BucketTargetSize),
		BucketRefillBelow:            resolveIntSetting(req.OpenAIWarmPoolBucketRefillBelow, warmPoolDefaults.BucketRefillBelow),
		BucketSyncFillMin:            resolveIntSetting(req.OpenAIWarmPoolBucketSyncFillMin, warmPoolDefaults.BucketSyncFillMin),
		BucketEntryTTLSeconds:        resolveIntSetting(req.OpenAIWarmPoolBucketEntryTTLSeconds, warmPoolDefaults.BucketEntryTTLSeconds),
		BucketRefillCooldownSeconds:  resolveIntSetting(req.OpenAIWarmPoolBucketRefillCooldownSeconds, warmPoolDefaults.BucketRefillCooldownSeconds),
		BucketRefillIntervalSeconds:  resolveIntSetting(req.OpenAIWarmPoolBucketRefillIntervalSeconds, warmPoolDefaults.BucketRefillIntervalSeconds),
		GlobalTargetSize:             resolveIntSetting(req.OpenAIWarmPoolGlobalTargetSize, warmPoolDefaults.GlobalTargetSize),
		GlobalRefillBelow:            resolveIntSetting(req.OpenAIWarmPoolGlobalRefillBelow, warmPoolDefaults.GlobalRefillBelow),
		GlobalEntryTTLSeconds:        resolveIntSetting(req.OpenAIWarmPoolGlobalEntryTTLSeconds, warmPoolDefaults.GlobalEntryTTLSeconds),
		GlobalRefillCooldownSeconds:  resolveIntSetting(req.OpenAIWarmPoolGlobalRefillCooldownSeconds, warmPoolDefaults.GlobalRefillCooldownSeconds),
		GlobalRefillIntervalSeconds:  resolveIntSetting(req.OpenAIWarmPoolGlobalRefillIntervalSeconds, warmPoolDefaults.GlobalRefillIntervalSeconds),
		NetworkErrorPoolSize:         resolveIntSetting(req.OpenAIWarmPoolNetworkErrorPoolSize, warmPoolDefaults.NetworkErrorPoolSize),
		NetworkErrorEntryTTLSeconds:  resolveIntSetting(req.OpenAIWarmPoolNetworkErrorEntryTTLSeconds, warmPoolDefaults.NetworkErrorEntryTTLSeconds),
		ProbeMaxCandidates:           resolveIntSetting(req.OpenAIWarmPoolProbeMaxCandidates, warmPoolDefaults.ProbeMaxCandidates),
		ProbeConcurrency:             resolveIntSetting(req.OpenAIWarmPoolProbeConcurrency, warmPoolDefaults.ProbeConcurrency),
		ProbeTimeoutSeconds:          resolveIntSetting(req.OpenAIWarmPoolProbeTimeoutSeconds, warmPoolDefaults.ProbeTimeoutSeconds),
		ProbeFailureCooldownSeconds:  resolveIntSetting(req.OpenAIWarmPoolProbeFailureCooldownSeconds, warmPoolDefaults.ProbeFailureCooldownSeconds),
		StartupGroupIDs:              resolveInt64SliceSetting(req.OpenAIWarmPoolStartupGroupIDs, warmPoolDefaults.StartupGroupIDs),
		ReleaseInactiveStartupGroups: resolveBoolSetting(req.OpenAIWarmPoolReleaseInactiveStartupGroups, warmPoolDefaults.ReleaseInactiveStartupGroups),
	}, warmPoolDefaults)

	target.OpenAIWarmPoolEnabled = warmPoolSettings.Enabled
	target.OpenAIWarmPoolBucketTargetSize = warmPoolSettings.BucketTargetSize
	target.OpenAIWarmPoolBucketRefillBelow = warmPoolSettings.BucketRefillBelow
	target.OpenAIWarmPoolBucketSyncFillMin = warmPoolSettings.BucketSyncFillMin
	target.OpenAIWarmPoolBucketEntryTTLSeconds = warmPoolSettings.BucketEntryTTLSeconds
	target.OpenAIWarmPoolBucketRefillCooldownSeconds = warmPoolSettings.BucketRefillCooldownSeconds
	target.OpenAIWarmPoolBucketRefillIntervalSeconds = warmPoolSettings.BucketRefillIntervalSeconds
	target.OpenAIWarmPoolGlobalTargetSize = warmPoolSettings.GlobalTargetSize
	target.OpenAIWarmPoolGlobalRefillBelow = warmPoolSettings.GlobalRefillBelow
	target.OpenAIWarmPoolGlobalEntryTTLSeconds = warmPoolSettings.GlobalEntryTTLSeconds
	target.OpenAIWarmPoolGlobalRefillCooldownSeconds = warmPoolSettings.GlobalRefillCooldownSeconds
	target.OpenAIWarmPoolGlobalRefillIntervalSeconds = warmPoolSettings.GlobalRefillIntervalSeconds
	target.OpenAIWarmPoolNetworkErrorPoolSize = warmPoolSettings.NetworkErrorPoolSize
	target.OpenAIWarmPoolNetworkErrorEntryTTLSeconds = warmPoolSettings.NetworkErrorEntryTTLSeconds
	target.OpenAIWarmPoolProbeMaxCandidates = warmPoolSettings.ProbeMaxCandidates
	target.OpenAIWarmPoolProbeConcurrency = warmPoolSettings.ProbeConcurrency
	target.OpenAIWarmPoolProbeTimeoutSeconds = warmPoolSettings.ProbeTimeoutSeconds
	target.OpenAIWarmPoolProbeFailureCooldownSeconds = warmPoolSettings.ProbeFailureCooldownSeconds
	target.OpenAIWarmPoolStartupGroupIDs = warmPoolSettings.StartupGroupIDs
	target.OpenAIWarmPoolReleaseInactiveStartupGroups = warmPoolSettings.ReleaseInactiveStartupGroups
}

func appendAdminOpenAISIWCModelListDiff(changed []string, before, after *service.SystemSettings) []string {
	if !slices.Equal(before.OpenAISIWCFreeModelIDs, after.OpenAISIWCFreeModelIDs) {
		changed = append(changed, service.SettingKeyOpenAISIWCFreeModelIDs)
	}
	if !slices.Equal(before.OpenAISIWCPaidModelIDs, after.OpenAISIWCPaidModelIDs) {
		changed = append(changed, service.SettingKeyOpenAISIWCPaidModelIDs)
	}
	return changed
}

func appendAdminOpenAIDiff(changed []string, before *service.SystemSettings, after *service.SystemSettings) []string {
	if before == nil || after == nil {
		return changed
	}
	if !reflect.DeepEqual(before.OpenAIIntelligenceDetection, after.OpenAIIntelligenceDetection) {
		changed = append(changed, "openai_intelligence_detection")
	}
	if before.EnableOpenAIStreamRectifier != after.EnableOpenAIStreamRectifier {
		changed = append(changed, "enable_openai_stream_rectifier")
	}
	if before.EnableOpenAIStreamResponseHeaderRectifier != after.EnableOpenAIStreamResponseHeaderRectifier {
		changed = append(changed, "enable_openai_stream_response_header_rectifier")
	}
	if before.EnableOpenAIStreamFirstTokenRectifier != after.EnableOpenAIStreamFirstTokenRectifier {
		changed = append(changed, "enable_openai_stream_first_token_rectifier")
	}
	if before.EnableOpenAIStreamRectifierAdaptive != after.EnableOpenAIStreamRectifierAdaptive {
		changed = append(changed, "enable_openai_stream_rectifier_adaptive")
	}
	if service.NormalizeOpenAIStreamRectifierAdaptiveSettings(before.OpenAIStreamRectifierAdaptiveSettings) != service.NormalizeOpenAIStreamRectifierAdaptiveSettings(after.OpenAIStreamRectifierAdaptiveSettings) {
		changed = append(changed, "openai_stream_rectifier_adaptive")
	}
	if !slices.Equal(before.OpenAIStreamResponseHeaderRectifierTimeouts, after.OpenAIStreamResponseHeaderRectifierTimeouts) {
		changed = append(changed, "openai_stream_response_header_rectifier_timeouts")
	}
	if !slices.Equal(before.OpenAIStreamFirstTokenRectifierTimeouts, after.OpenAIStreamFirstTokenRectifierTimeouts) {
		changed = append(changed, "openai_stream_first_token_rectifier_timeouts")
	}
	if before.OpenAIUsageProbeMethod != after.OpenAIUsageProbeMethod {
		changed = append(changed, "openai_usage_probe_method")
	}
	changed = appendAdminOpenAISIWCModelListDiff(changed, before, after)
	if !slices.Equal(before.OpenAIExcelFreeModels, after.OpenAIExcelFreeModels) {
		changed = append(changed, service.SettingKeyOpenAIExcelFreeModels)
	}
	if !slices.Equal(before.OpenAIExcelPaidModels, after.OpenAIExcelPaidModels) {
		changed = append(changed, service.SettingKeyOpenAIExcelPaidModels)
	}
	changed = appendAdminOpenAIExcelToolTransportDiff(changed, before, after)
	changed = appendAdminOpenAIExcelJSONRawFieldsDiff(changed, before, after)
	changed = appendAdminOpenAIExcelToolFilterDiff(changed, before, after)
	if before.OpenAIExcelCaptureTextEnabled != after.OpenAIExcelCaptureTextEnabled {
		changed = append(changed, service.SettingKeyOpenAIExcelCaptureTextEnabled)
	}
	if before.OpenAIExcelCaptureImageEnabled != after.OpenAIExcelCaptureImageEnabled {
		changed = append(changed, service.SettingKeyOpenAIExcelCaptureImageEnabled)
	}
	if resolveBoolSetting(before.OpenAIExcelProtocolRepairEnabled, false) != resolveBoolSetting(after.OpenAIExcelProtocolRepairEnabled, false) {
		changed = append(changed, service.SettingKeyOpenAIExcelProtocolRepairEnabled)
	}
	if before.OpenAIExcelFastBillingEnabled != after.OpenAIExcelFastBillingEnabled {
		changed = append(changed, service.SettingKeyOpenAIExcelFastBillingEnabled)
	}
	if !slices.Equal(before.OpenAIExcelFastBillingModels, after.OpenAIExcelFastBillingModels) {
		changed = append(changed, service.SettingKeyOpenAIExcelFastBillingModels)
	}
	if before.OpenAIExcelContextCompactThreshold != after.OpenAIExcelContextCompactThreshold {
		changed = append(changed, service.SettingKeyOpenAIExcelContextCompactThreshold)
	}
	if !slices.Equal(before.OpenAIExcelRetryIntervals, after.OpenAIExcelRetryIntervals) {
		changed = append(changed, service.SettingKeyOpenAIExcelRetryIntervals)
	}
	if !slices.Equal(before.OpenAIExcelRetryStatusCodes, after.OpenAIExcelRetryStatusCodes) {
		changed = append(changed, service.SettingKeyOpenAIExcelRetryStatusCodes)
	}
	if !slices.Equal(before.OpenAIExcelRetrySSEErrorCodes, after.OpenAIExcelRetrySSEErrorCodes) {
		changed = append(changed, service.SettingKeyOpenAIExcelRetrySSEErrorCodes)
	}
	if !equalAdminOpenAIExcelTempUnschedulableRules(before.OpenAIExcelTempUnschedulableRules, after.OpenAIExcelTempUnschedulableRules) {
		changed = append(changed, service.SettingKeyOpenAIExcelTempUnschedulableRules)
	}
	if before.OpenAIExcelBlankDeltaThreshold != after.OpenAIExcelBlankDeltaThreshold {
		changed = append(changed, service.SettingKeyOpenAIExcelBlankDeltaThreshold)
	}
	if before.OpenAIExcelBlankDeltaAction != after.OpenAIExcelBlankDeltaAction {
		changed = append(changed, service.SettingKeyOpenAIExcelBlankDeltaAction)
	}
	if before.OpenAIImageStreamKeepaliveEnabled != after.OpenAIImageStreamKeepaliveEnabled {
		changed = append(changed, "openai_image_stream_keepalive_enabled")
	}
	if before.OpenAIImageStreamKeepaliveIntervalSeconds != after.OpenAIImageStreamKeepaliveIntervalSeconds {
		changed = append(changed, "openai_image_stream_keepalive_interval_seconds")
	}
	if before.OpenAILoginImageRequestCooldownSeconds != after.OpenAILoginImageRequestCooldownSeconds {
		changed = append(changed, "openai_login_image_request_cooldown_seconds")
	}
	if before.OpenAIStickySessionNoSlotAction != after.OpenAIStickySessionNoSlotAction {
		changed = append(changed, "openai_sticky_session_no_slot_action")
	}
	if before.OpenAIWarmPoolEnabled != after.OpenAIWarmPoolEnabled {
		changed = append(changed, "openai_warm_pool_enabled")
	}
	if before.OpenAIWarmPoolBucketTargetSize != after.OpenAIWarmPoolBucketTargetSize {
		changed = append(changed, "openai_warm_pool_bucket_target_size")
	}
	if before.OpenAIWarmPoolBucketRefillBelow != after.OpenAIWarmPoolBucketRefillBelow {
		changed = append(changed, "openai_warm_pool_bucket_refill_below")
	}
	if before.OpenAIWarmPoolBucketSyncFillMin != after.OpenAIWarmPoolBucketSyncFillMin {
		changed = append(changed, "openai_warm_pool_bucket_sync_fill_min")
	}
	if before.OpenAIWarmPoolBucketEntryTTLSeconds != after.OpenAIWarmPoolBucketEntryTTLSeconds {
		changed = append(changed, "openai_warm_pool_bucket_entry_ttl_seconds")
	}
	if before.OpenAIWarmPoolBucketRefillCooldownSeconds != after.OpenAIWarmPoolBucketRefillCooldownSeconds {
		changed = append(changed, "openai_warm_pool_bucket_refill_cooldown_seconds")
	}
	if before.OpenAIWarmPoolBucketRefillIntervalSeconds != after.OpenAIWarmPoolBucketRefillIntervalSeconds {
		changed = append(changed, "openai_warm_pool_bucket_refill_interval_seconds")
	}
	if before.OpenAIWarmPoolGlobalTargetSize != after.OpenAIWarmPoolGlobalTargetSize {
		changed = append(changed, "openai_warm_pool_global_target_size")
	}
	if before.OpenAIWarmPoolGlobalRefillBelow != after.OpenAIWarmPoolGlobalRefillBelow {
		changed = append(changed, "openai_warm_pool_global_refill_below")
	}
	if before.OpenAIWarmPoolGlobalEntryTTLSeconds != after.OpenAIWarmPoolGlobalEntryTTLSeconds {
		changed = append(changed, "openai_warm_pool_global_entry_ttl_seconds")
	}
	if before.OpenAIWarmPoolGlobalRefillCooldownSeconds != after.OpenAIWarmPoolGlobalRefillCooldownSeconds {
		changed = append(changed, "openai_warm_pool_global_refill_cooldown_seconds")
	}
	if before.OpenAIWarmPoolGlobalRefillIntervalSeconds != after.OpenAIWarmPoolGlobalRefillIntervalSeconds {
		changed = append(changed, "openai_warm_pool_global_refill_interval_seconds")
	}
	if before.OpenAIWarmPoolNetworkErrorPoolSize != after.OpenAIWarmPoolNetworkErrorPoolSize {
		changed = append(changed, "openai_warm_pool_network_error_pool_size")
	}
	if before.OpenAIWarmPoolNetworkErrorEntryTTLSeconds != after.OpenAIWarmPoolNetworkErrorEntryTTLSeconds {
		changed = append(changed, "openai_warm_pool_network_error_entry_ttl_seconds")
	}
	if before.OpenAIWarmPoolProbeMaxCandidates != after.OpenAIWarmPoolProbeMaxCandidates {
		changed = append(changed, "openai_warm_pool_probe_max_candidates")
	}
	if before.OpenAIWarmPoolProbeConcurrency != after.OpenAIWarmPoolProbeConcurrency {
		changed = append(changed, "openai_warm_pool_probe_concurrency")
	}
	if before.OpenAIWarmPoolProbeTimeoutSeconds != after.OpenAIWarmPoolProbeTimeoutSeconds {
		changed = append(changed, "openai_warm_pool_probe_timeout_seconds")
	}
	if before.OpenAIWarmPoolProbeFailureCooldownSeconds != after.OpenAIWarmPoolProbeFailureCooldownSeconds {
		changed = append(changed, "openai_warm_pool_probe_failure_cooldown_seconds")
	}
	if !slices.Equal(before.OpenAIWarmPoolStartupGroupIDs, after.OpenAIWarmPoolStartupGroupIDs) {
		changed = append(changed, "openai_warm_pool_startup_group_ids")
	}
	if before.OpenAIWarmPoolReleaseInactiveStartupGroups != after.OpenAIWarmPoolReleaseInactiveStartupGroups {
		changed = append(changed, "openai_warm_pool_release_inactive_startup_groups")
	}
	return changed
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
