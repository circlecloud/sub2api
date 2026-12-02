package service

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// DefaultOpenAIResponsesDeveloperPrefixModels applies only when storage has no
// valid list. A stored empty array explicitly keeps top-level instructions.
func DefaultOpenAIResponsesDeveloperPrefixModels() []string {
	return []string{"gpt-6.2-sol", "gpt-6.2-astra"}
}

func NormalizeOpenAIResponsesDeveloperPrefixModels(models []string) []string {
	result := make([]string, 0, len(models))
	seen := make(map[string]struct{}, len(models))
	for _, model := range models {
		model = strings.TrimSpace(model)
		if model == "" {
			continue
		}
		if _, exists := seen[model]; !exists {
			seen[model] = struct{}{}
			result = append(result, model)
		}
	}
	return result
}

func parseOpenAIResponsesDeveloperPrefixModels(raw string) []string {
	var models []string
	if err := json.Unmarshal([]byte(raw), &models); err != nil || models == nil {
		return DefaultOpenAIResponsesDeveloperPrefixModels()
	}
	return NormalizeOpenAIResponsesDeveloperPrefixModels(models)
}

// Platform and protocol boundaries are checked before consulting the cached list.
func (s *SettingService) migrateOpenAIResponsesInstructions(ctx context.Context, account *Account, body []byte, fallbackModel string) ([]byte, error) {
	if account == nil || !account.IsOpenAI() || account.IsBasispointsExcelShadow() {
		return body, nil
	}
	return migrateOpenAIResponsesInstructions(body, fallbackModel, s.GetOpenAIResponsesDeveloperPrefixModels(ctx))
}

// HideGroupNameInErrors only controls user-facing OpenAI errors.
func (s *OpenAIGatewayService) HideGroupNameInErrors(ctx context.Context) bool {
	return s != nil && s.settingService.OpenAIHideGroupNameInErrors(ctx)
}

func appendOpenAISettingsUpdates(updates map[string]string, settings *SystemSettings) error {
	if settings == nil {
		return nil
	}

	if err := appendOpenAIExcelSettingsUpdates(updates, settings); err != nil {
		return err
	}
	settings.appendOpenAISIWCModelListUpdates(updates)
	intelligence, err := NormalizeOpenAIIntelligenceDetectionConfig(settings.OpenAIIntelligenceDetection)
	if err != nil {
		return err
	}
	intelligenceJSON, err := intelligenceStorageJSON(intelligence)
	if err != nil {
		return err
	}
	updates[SettingKeyOpenAIIntelligenceDetection] = string(intelligenceJSON)
	updates[intelligenceEngineSettingsKey(intelligence.engine())] = string(intelligenceJSON)
	if err := settings.OpenAIModelRouterBlock.Validate(); err != nil {
		return err
	}
	routerBlockJSON, err := json.Marshal(settings.OpenAIModelRouterBlock.Clone())
	if err != nil {
		return err
	}
	updates[SettingKeyOpenAIModelRouterBlock] = string(routerBlockJSON)

	updates[SettingKeyEnableOpenAIStreamRectifier] = fmtBool(settings.EnableOpenAIStreamRectifier)
	updates[SettingKeyEnableOpenAIStreamResponseHeaderRectifier] = fmtBool(settings.EnableOpenAIStreamResponseHeaderRectifier)
	updates[SettingKeyEnableOpenAIStreamFirstTokenRectifier] = fmtBool(settings.EnableOpenAIStreamFirstTokenRectifier)
	updates[SettingKeyEnableOpenAIStreamRectifierAdaptive] = fmtBool(settings.EnableOpenAIStreamRectifierAdaptive)
	updates[SettingKeyOpenAIUsageProbeMethod] = normalizeOpenAIUsageProbeMethod(settings.OpenAIUsageProbeMethod)
	updates[SettingKeyOpenAIHideGroupNameInErrors] = fmtBool(settings.OpenAIHideGroupNameInErrors)
	updates[SettingKeyOpenAIImageStreamKeepaliveEnabled] = fmtBool(settings.OpenAIImageStreamKeepaliveEnabled)
	updates[SettingKeyOpenAIImageStreamKeepaliveIntervalSeconds] = fmtInt(NormalizeOpenAIImageStreamKeepaliveIntervalSeconds(settings.OpenAIImageStreamKeepaliveIntervalSeconds))
	updates[SettingKeyOpenAILoginImageRequestCooldownSeconds] = fmtInt(NormalizeOpenAILoginImageRequestCooldownSeconds(settings.OpenAILoginImageRequestCooldownSeconds))
	settingsSnapshot := OpenAISessionSchedulingSettings{Mode: settings.OpenAISchedulingMode, CapacityRatio: settings.OpenAIStickySessionCapacityRatio, TTLSeconds: settings.OpenAIStickySessionTTLSeconds, RenewalSeconds: settings.OpenAIStickySessionRenewalSeconds, SubscriptionPriorityResetEnabled: settings.OpenAISubscriptionPriorityResetEnabled, SubscriptionPriorityExpiryEnabled: settings.OpenAISubscriptionPriorityExpiryEnabled}
	if settingsSnapshot.Mode == "" {
		settingsSnapshot = DefaultOpenAISessionSchedulingSettings()
	}
	if err := settingsSnapshot.Validate(); err != nil {
		return err
	}
	updates[SettingKeyOpenAISubscriptionPriorityResetEnabled] = fmtBool(settings.OpenAISubscriptionPriorityResetEnabled)
	updates[SettingKeyOpenAISubscriptionPriorityExpiryEnabled] = fmtBool(settings.OpenAISubscriptionPriorityExpiryEnabled)
	updates[SettingKeyOpenAISchedulingMode] = settingsSnapshot.Mode
	updates[SettingKeyOpenAIStickySessionCapacityRatio] = fmt.Sprintf("%g", settingsSnapshot.CapacityRatio)
	updates[SettingKeyOpenAIStickySessionTTLSeconds] = fmtInt(settingsSnapshot.TTLSeconds)
	updates[SettingKeyOpenAIStickySessionRenewalSeconds] = fmtInt(settingsSnapshot.RenewalSeconds)
	updates[SettingKeyOpenAIStickySessionNoSlotAction] = NormalizeOpenAIStickySessionNoSlotAction(settings.OpenAIStickySessionNoSlotAction)

	adaptiveConfigJSON, err := json.Marshal(NormalizeOpenAIStreamRectifierAdaptiveSettings(settings.OpenAIStreamRectifierAdaptiveSettings))
	if err != nil {
		return fmt.Errorf("marshal openai adaptive stream rectifier settings: %w", err)
	}
	updates[SettingKeyOpenAIStreamRectifierAdaptiveConfig] = string(adaptiveConfigJSON)

	responseHeaderTimeouts := normalizeOpenAIStreamRectifierTimeouts(
		settings.OpenAIStreamResponseHeaderRectifierTimeouts,
		defaultOpenAIResponseHeaderRectifierTimeouts,
	)
	responseHeaderRectifierTimeoutsJSON, err := json.Marshal(responseHeaderTimeouts)
	if err != nil {
		return fmt.Errorf("marshal openai response header rectifier timeouts: %w", err)
	}
	updates[SettingKeyOpenAIStreamResponseHeaderRectifierTimeouts] = string(responseHeaderRectifierTimeoutsJSON)

	firstTokenTimeouts := normalizeOpenAIStreamRectifierTimeouts(
		settings.OpenAIStreamFirstTokenRectifierTimeouts,
		defaultOpenAIFirstTokenRectifierTimeouts,
	)
	firstTokenRectifierTimeoutsJSON, err := json.Marshal(firstTokenTimeouts)
	if err != nil {
		return fmt.Errorf("marshal openai first token rectifier timeouts: %w", err)
	}
	updates[SettingKeyOpenAIStreamFirstTokenRectifierTimeouts] = string(firstTokenRectifierTimeoutsJSON)

	warmPoolSettings := openAIWarmPoolSettingsFromSystemSettings(settings, defaultOpenAIWarmPoolSettingsFromConfig(nil))
	updates[SettingKeyOpenAIWarmPoolEnabled] = fmtBool(warmPoolSettings.Enabled)
	updates[SettingKeyOpenAIWarmPoolBucketTargetSize] = fmtInt(warmPoolSettings.BucketTargetSize)
	updates[SettingKeyOpenAIWarmPoolBucketRefillBelow] = fmtInt(warmPoolSettings.BucketRefillBelow)
	updates[SettingKeyOpenAIWarmPoolBucketSyncFillMin] = fmtInt(warmPoolSettings.BucketSyncFillMin)
	updates[SettingKeyOpenAIWarmPoolBucketEntryTTLSeconds] = fmtInt(warmPoolSettings.BucketEntryTTLSeconds)
	updates[SettingKeyOpenAIWarmPoolBucketRefillCooldownSeconds] = fmtInt(warmPoolSettings.BucketRefillCooldownSeconds)
	updates[SettingKeyOpenAIWarmPoolBucketRefillIntervalSeconds] = fmtInt(warmPoolSettings.BucketRefillIntervalSeconds)
	updates[SettingKeyOpenAIWarmPoolGlobalTargetSize] = fmtInt(warmPoolSettings.GlobalTargetSize)
	updates[SettingKeyOpenAIWarmPoolGlobalRefillBelow] = fmtInt(warmPoolSettings.GlobalRefillBelow)
	updates[SettingKeyOpenAIWarmPoolGlobalEntryTTLSeconds] = fmtInt(warmPoolSettings.GlobalEntryTTLSeconds)
	updates[SettingKeyOpenAIWarmPoolGlobalRefillCooldownSeconds] = fmtInt(warmPoolSettings.GlobalRefillCooldownSeconds)
	updates[SettingKeyOpenAIWarmPoolGlobalRefillIntervalSeconds] = fmtInt(warmPoolSettings.GlobalRefillIntervalSeconds)
	updates[SettingKeyOpenAIWarmPoolNetworkErrorPoolSize] = fmtInt(warmPoolSettings.NetworkErrorPoolSize)
	updates[SettingKeyOpenAIWarmPoolNetworkErrorEntryTTLSeconds] = fmtInt(warmPoolSettings.NetworkErrorEntryTTLSeconds)
	updates[SettingKeyOpenAIWarmPoolProbeMaxCandidates] = fmtInt(warmPoolSettings.ProbeMaxCandidates)
	updates[SettingKeyOpenAIWarmPoolProbeConcurrency] = fmtInt(warmPoolSettings.ProbeConcurrency)
	updates[SettingKeyOpenAIWarmPoolProbeTimeoutSeconds] = fmtInt(warmPoolSettings.ProbeTimeoutSeconds)
	updates[SettingKeyOpenAIWarmPoolProbeFailureCooldownSeconds] = fmtInt(warmPoolSettings.ProbeFailureCooldownSeconds)
	updates[SettingKeyOpenAIWarmPoolStartupGroupIDs] = encodePositiveInt64CSV(warmPoolSettings.StartupGroupIDs)
	updates[SettingKeyOpenAIWarmPoolReleaseInactiveStartupGroups] = fmtBool(warmPoolSettings.ReleaseInactiveStartupGroups)

	return nil
}

func applyOpenAISettingsFromMap(result *SystemSettings, settings map[string]string, cfg *config.Config) {
	if result == nil {
		return
	}

	excel := parseOpenAIExcelSettings(settings)
	toolTransport := excel.ToolTransport.Clone()
	result.OpenAIExcelToolTransport = &toolTransport
	result.OpenAIExcelToolTransportSet = false
	jsonRawFields := excel.JSONRawFields.Clone()
	result.OpenAIExcelJSONRawFields = &jsonRawFields
	result.OpenAIExcelJSONRawFieldsSet = false
	toolFilter := excel.ToolFilter.Clone()
	result.OpenAIExcelToolFilter = &toolFilter
	result.OpenAIExcelToolFilterSet = false
	protocolRepairEnabled := excel.ProtocolRepairEnabled
	result.OpenAIExcelProtocolRepairEnabled = &protocolRepairEnabled
	result.OpenAIExcelCaptureTextEnabled = excel.CaptureTextEnabled
	result.OpenAIExcelCaptureImageEnabled = excel.CaptureImageEnabled
	result.OpenAIExcelFastBillingEnabled = excel.FastBillingEnabled
	result.OpenAIExcelFastBillingModels = excel.FastBillingModels
	result.OpenAIExcelFreeModels = excel.FreeModels
	result.OpenAIExcelPaidModels = excel.PaidModels
	siwc := openAISIWCModelListSettingsFromMap(settings)
	result.OpenAISIWCFreeModelIDs = siwc.FreeModelIDs
	result.OpenAISIWCPaidModelIDs = siwc.PaidModelIDs
	result.OpenAIExcelContextCompactThreshold = excel.ContextCompactThreshold
	result.OpenAIExcelRetryIntervals = excel.RetryIntervals
	result.OpenAIExcelRetryStatusCodes = excel.RetryStatusCodes
	result.OpenAIExcelRetrySSEErrorCodes = excel.RetrySSEErrorCodes
	result.OpenAIExcelTempUnschedulableRules = cloneOpenAIExcelTempUnschedulableRules(excel.TempUnschedulableRules)
	result.OpenAIExcelBlankDeltaThreshold = excel.BlankDeltaThreshold
	result.OpenAIExcelBlankDeltaAction = excel.BlankDeltaAction
	result.OpenAIIntelligenceDetection = parseIntelligenceConfig(settings[SettingKeyOpenAIIntelligenceDetection])
	result.OpenAIModelRouterBlock = OpenAIModelRouterBlockConfig{}.Clone()
	if raw, exists := settings[SettingKeyOpenAIModelRouterBlock]; exists {
		if err := json.Unmarshal([]byte(raw), &result.OpenAIModelRouterBlock); err != nil {
			result.OpenAIModelRouterBlock.parseError = err
			slog.Error("[Setting] invalid openai_model_router_block configuration", "error", err)
		}
	}
	result.EnableOpenAIStreamRectifier = parseBoolSettingOrDefault(settings, SettingKeyEnableOpenAIStreamRectifier, defaultOpenAIStreamRectifierEnabledFromConfig(cfg))
	result.EnableOpenAIStreamResponseHeaderRectifier = parseBoolSettingOrDefault(settings, SettingKeyEnableOpenAIStreamResponseHeaderRectifier, defaultOpenAIStreamResponseHeaderRectifierEnabledFromConfig(cfg))
	result.EnableOpenAIStreamFirstTokenRectifier = parseBoolSettingOrDefault(settings, SettingKeyEnableOpenAIStreamFirstTokenRectifier, defaultOpenAIStreamFirstTokenRectifierEnabledFromConfig(cfg))
	result.EnableOpenAIStreamRectifierAdaptive = parseBoolSettingOrDefault(settings, SettingKeyEnableOpenAIStreamRectifierAdaptive, defaultOpenAIStreamRectifierAdaptiveEnabledFromConfig(cfg))
	result.OpenAIStreamRectifierAdaptiveSettings = parseOpenAIStreamRectifierAdaptiveSettingsSettingOrDefault(
		settings[SettingKeyOpenAIStreamRectifierAdaptiveConfig],
		defaultOpenAIStreamRectifierAdaptiveSettingsFromConfig(cfg),
	)
	result.OpenAIStreamResponseHeaderRectifierTimeouts = parseOpenAIStreamRectifierTimeoutsSettingOrDefault(
		settings,
		SettingKeyOpenAIStreamResponseHeaderRectifierTimeouts,
		defaultOpenAIResponseHeaderRectifierTimeoutsFromConfig(cfg),
	)
	result.OpenAIStreamFirstTokenRectifierTimeouts = parseOpenAIStreamRectifierTimeoutsSettingOrDefault(
		settings,
		SettingKeyOpenAIStreamFirstTokenRectifierTimeouts,
		defaultOpenAIFirstTokenRectifierTimeoutsFromConfig(cfg),
	)
	result.OpenAIUsageProbeMethod = normalizeOpenAIUsageProbeMethod(settings[SettingKeyOpenAIUsageProbeMethod])
	result.OpenAIHideGroupNameInErrors = parseBoolSettingOrDefault(settings, SettingKeyOpenAIHideGroupNameInErrors, false)
	result.OpenAIImageStreamKeepaliveEnabled = parseBoolSettingOrDefault(settings, SettingKeyOpenAIImageStreamKeepaliveEnabled, defaultOpenAIImageStreamKeepaliveEnabledFromConfig(cfg))
	result.OpenAIImageStreamKeepaliveIntervalSeconds = NormalizeOpenAIImageStreamKeepaliveIntervalSeconds(parseIntSettingOrDefault(settings, SettingKeyOpenAIImageStreamKeepaliveIntervalSeconds, defaultOpenAIImageStreamKeepaliveIntervalFromConfig(cfg)))
	result.OpenAILoginImageRequestCooldownSeconds = NormalizeOpenAILoginImageRequestCooldownSeconds(parseIntSettingOrDefault(settings, SettingKeyOpenAILoginImageRequestCooldownSeconds, defaultOpenAILoginImageRequestCooldownSeconds()))
	sessionDefaults := DefaultOpenAISessionSchedulingSettings()
	result.OpenAISubscriptionPriorityResetEnabled = parseBoolSettingOrDefault(settings, SettingKeyOpenAISubscriptionPriorityResetEnabled, true)
	result.OpenAISubscriptionPriorityExpiryEnabled = parseBoolSettingOrDefault(settings, SettingKeyOpenAISubscriptionPriorityExpiryEnabled, true)
	result.OpenAISchedulingMode = settings[SettingKeyOpenAISchedulingMode]
	if result.OpenAISchedulingMode == "" {
		result.OpenAISchedulingMode = sessionDefaults.Mode
	}
	result.OpenAIStickySessionCapacityRatio = parseFloatSettingOrDefault(settings, SettingKeyOpenAIStickySessionCapacityRatio, sessionDefaults.CapacityRatio)
	result.OpenAIStickySessionTTLSeconds = parseIntSettingOrDefault(settings, SettingKeyOpenAIStickySessionTTLSeconds, sessionDefaults.TTLSeconds)
	result.OpenAIStickySessionRenewalSeconds = parseIntSettingOrDefault(settings, SettingKeyOpenAIStickySessionRenewalSeconds, sessionDefaults.RenewalSeconds)
	result.OpenAIStickySessionNoSlotAction = parseOpenAIStickySessionNoSlotActionSettingOrDefault(settings, defaultOpenAIStickySessionNoSlotActionFromConfig(cfg))

	warmPoolDefaults := defaultOpenAIWarmPoolSettingsFromConfig(cfg)
	result.OpenAIWarmPoolEnabled = parseBoolSettingOrDefault(settings, SettingKeyOpenAIWarmPoolEnabled, warmPoolDefaults.Enabled)
	result.OpenAIWarmPoolBucketTargetSize = parseIntSettingOrDefault(settings, SettingKeyOpenAIWarmPoolBucketTargetSize, warmPoolDefaults.BucketTargetSize)
	result.OpenAIWarmPoolBucketRefillBelow = parseIntSettingOrDefault(settings, SettingKeyOpenAIWarmPoolBucketRefillBelow, warmPoolDefaults.BucketRefillBelow)
	result.OpenAIWarmPoolBucketSyncFillMin = parseIntSettingOrDefault(settings, SettingKeyOpenAIWarmPoolBucketSyncFillMin, warmPoolDefaults.BucketSyncFillMin)
	result.OpenAIWarmPoolBucketEntryTTLSeconds = parseIntSettingOrDefault(settings, SettingKeyOpenAIWarmPoolBucketEntryTTLSeconds, warmPoolDefaults.BucketEntryTTLSeconds)
	result.OpenAIWarmPoolBucketRefillCooldownSeconds = parseIntSettingOrDefault(settings, SettingKeyOpenAIWarmPoolBucketRefillCooldownSeconds, warmPoolDefaults.BucketRefillCooldownSeconds)
	result.OpenAIWarmPoolBucketRefillIntervalSeconds = parseIntSettingOrDefault(settings, SettingKeyOpenAIWarmPoolBucketRefillIntervalSeconds, warmPoolDefaults.BucketRefillIntervalSeconds)
	result.OpenAIWarmPoolGlobalTargetSize = parseIntSettingOrDefault(settings, SettingKeyOpenAIWarmPoolGlobalTargetSize, warmPoolDefaults.GlobalTargetSize)
	result.OpenAIWarmPoolGlobalRefillBelow = parseIntSettingOrDefault(settings, SettingKeyOpenAIWarmPoolGlobalRefillBelow, warmPoolDefaults.GlobalRefillBelow)
	result.OpenAIWarmPoolGlobalEntryTTLSeconds = parseIntSettingOrDefault(settings, SettingKeyOpenAIWarmPoolGlobalEntryTTLSeconds, warmPoolDefaults.GlobalEntryTTLSeconds)
	result.OpenAIWarmPoolGlobalRefillCooldownSeconds = parseIntSettingOrDefault(settings, SettingKeyOpenAIWarmPoolGlobalRefillCooldownSeconds, warmPoolDefaults.GlobalRefillCooldownSeconds)
	result.OpenAIWarmPoolGlobalRefillIntervalSeconds = parseIntSettingOrDefault(settings, SettingKeyOpenAIWarmPoolGlobalRefillIntervalSeconds, warmPoolDefaults.GlobalRefillIntervalSeconds)
	result.OpenAIWarmPoolNetworkErrorPoolSize = parseIntSettingOrDefault(settings, SettingKeyOpenAIWarmPoolNetworkErrorPoolSize, warmPoolDefaults.NetworkErrorPoolSize)
	result.OpenAIWarmPoolNetworkErrorEntryTTLSeconds = parseIntSettingOrDefault(settings, SettingKeyOpenAIWarmPoolNetworkErrorEntryTTLSeconds, warmPoolDefaults.NetworkErrorEntryTTLSeconds)
	result.OpenAIWarmPoolProbeMaxCandidates = parseIntSettingOrDefault(settings, SettingKeyOpenAIWarmPoolProbeMaxCandidates, warmPoolDefaults.ProbeMaxCandidates)
	result.OpenAIWarmPoolProbeConcurrency = parseIntSettingOrDefault(settings, SettingKeyOpenAIWarmPoolProbeConcurrency, warmPoolDefaults.ProbeConcurrency)
	result.OpenAIWarmPoolProbeTimeoutSeconds = parseIntSettingOrDefault(settings, SettingKeyOpenAIWarmPoolProbeTimeoutSeconds, warmPoolDefaults.ProbeTimeoutSeconds)
	result.OpenAIWarmPoolProbeFailureCooldownSeconds = parseIntSettingOrDefault(settings, SettingKeyOpenAIWarmPoolProbeFailureCooldownSeconds, warmPoolDefaults.ProbeFailureCooldownSeconds)
	result.OpenAIWarmPoolStartupGroupIDs = parsePositiveInt64CSV(settings[SettingKeyOpenAIWarmPoolStartupGroupIDs])
	result.OpenAIWarmPoolReleaseInactiveStartupGroups = parseBoolSettingOrDefault(settings, SettingKeyOpenAIWarmPoolReleaseInactiveStartupGroups, warmPoolDefaults.ReleaseInactiveStartupGroups)
	applyOpenAIWarmPoolSanitizationToSystemSettings(result, warmPoolDefaults)
}

func copyOpenAISettings(target *SystemSettings, source *SystemSettings) {
	if target == nil || source == nil {
		return
	}
	target.OpenAIIntelligenceDetection = source.OpenAIIntelligenceDetection.Clone()
	target.OpenAIModelRouterBlock = source.OpenAIModelRouterBlock.Clone()
	target.EnableOpenAIStreamRectifier = source.EnableOpenAIStreamRectifier
	target.EnableOpenAIStreamResponseHeaderRectifier = source.EnableOpenAIStreamResponseHeaderRectifier
	target.EnableOpenAIStreamFirstTokenRectifier = source.EnableOpenAIStreamFirstTokenRectifier
	target.EnableOpenAIStreamRectifierAdaptive = source.EnableOpenAIStreamRectifierAdaptive
	target.OpenAIStreamRectifierAdaptiveSettings = NormalizeOpenAIStreamRectifierAdaptiveSettings(source.OpenAIStreamRectifierAdaptiveSettings)
	target.OpenAIStreamResponseHeaderRectifierTimeouts = cloneIntSlice(source.OpenAIStreamResponseHeaderRectifierTimeouts)
	target.OpenAIStreamFirstTokenRectifierTimeouts = cloneIntSlice(source.OpenAIStreamFirstTokenRectifierTimeouts)
	target.OpenAIUsageProbeMethod = normalizeOpenAIUsageProbeMethod(source.OpenAIUsageProbeMethod)
	target.OpenAIHideGroupNameInErrors = source.OpenAIHideGroupNameInErrors
	if source.OpenAIExcelToolTransport != nil || source.OpenAIExcelToolTransportSet {
		value := DefaultOpenAIExcelToolTransportConfig()
		if source.OpenAIExcelToolTransport != nil {
			value = source.OpenAIExcelToolTransport.Clone()
		}
		target.OpenAIExcelToolTransport = &value
	} else if target.OpenAIExcelToolTransport != nil {
		value := target.OpenAIExcelToolTransport.Clone()
		target.OpenAIExcelToolTransport = &value
	}
	target.OpenAIExcelToolTransportSet = false
	if source.OpenAIExcelJSONRawFields != nil || source.OpenAIExcelJSONRawFieldsSet {
		value := DefaultOpenAIExcelJSONRawFieldsConfig()
		if source.OpenAIExcelJSONRawFields != nil {
			value = source.OpenAIExcelJSONRawFields.Clone()
		}
		target.OpenAIExcelJSONRawFields = &value
	} else if target.OpenAIExcelJSONRawFields != nil {
		value := target.OpenAIExcelJSONRawFields.Clone()
		target.OpenAIExcelJSONRawFields = &value
	}
	target.OpenAIExcelJSONRawFieldsSet = false
	if source.OpenAIExcelToolFilter != nil || source.OpenAIExcelToolFilterSet {
		value := DefaultOpenAIExcelToolFilterConfig()
		if source.OpenAIExcelToolFilter != nil {
			value = source.OpenAIExcelToolFilter.Clone()
		}
		target.OpenAIExcelToolFilter = &value
	} else if target.OpenAIExcelToolFilter != nil {
		value := target.OpenAIExcelToolFilter.Clone()
		target.OpenAIExcelToolFilter = &value
	}
	target.OpenAIExcelToolFilterSet = false
	target.OpenAIExcelCaptureTextEnabled = source.OpenAIExcelCaptureTextEnabled
	target.OpenAIExcelCaptureImageEnabled = source.OpenAIExcelCaptureImageEnabled
	if source.OpenAIExcelProtocolRepairEnabled != nil {
		value := *source.OpenAIExcelProtocolRepairEnabled
		target.OpenAIExcelProtocolRepairEnabled = &value
	}
	if source.OpenAIExcelFastBillingEnabled || source.OpenAIExcelFastBillingModels != nil {
		target.OpenAIExcelFastBillingEnabled = source.OpenAIExcelFastBillingEnabled
	}
	if source.OpenAIExcelFastBillingModels != nil {
		target.OpenAIExcelFastBillingModels = append([]string{}, source.OpenAIExcelFastBillingModels...)
	}
	if source.OpenAIExcelFreeModels != nil {
		target.OpenAIExcelFreeModels = append([]string{}, source.OpenAIExcelFreeModels...)
	}
	if source.OpenAIExcelPaidModels != nil {
		target.OpenAIExcelPaidModels = append([]string{}, source.OpenAIExcelPaidModels...)
	}
	if source.OpenAISIWCFreeModelIDs != nil {
		target.OpenAISIWCFreeModelIDs = append([]string(nil), source.OpenAISIWCFreeModelIDs...)
	}
	if source.OpenAISIWCPaidModelIDs != nil {
		target.OpenAISIWCPaidModelIDs = append([]string(nil), source.OpenAISIWCPaidModelIDs...)
	}
	if source.OpenAIExcelContextCompactThreshold != 0 {
		target.OpenAIExcelContextCompactThreshold = source.OpenAIExcelContextCompactThreshold
	}
	if source.OpenAIExcelRetryIntervals != nil {
		target.OpenAIExcelRetryIntervals = append([]int{}, source.OpenAIExcelRetryIntervals...)
	}
	if source.OpenAIExcelRetryStatusCodes != nil {
		target.OpenAIExcelRetryStatusCodes = append([]int{}, source.OpenAIExcelRetryStatusCodes...)
	}
	if source.OpenAIExcelRetrySSEErrorCodes != nil {
		target.OpenAIExcelRetrySSEErrorCodes = append([]string{}, source.OpenAIExcelRetrySSEErrorCodes...)
	}
	if source.OpenAIExcelTempUnschedulableRules != nil {
		target.OpenAIExcelTempUnschedulableRules = cloneOpenAIExcelTempUnschedulableRules(source.OpenAIExcelTempUnschedulableRules)
	}
	if source.OpenAIExcelBlankDeltaThreshold != 0 {
		target.OpenAIExcelBlankDeltaThreshold = source.OpenAIExcelBlankDeltaThreshold
	}
	if source.OpenAIExcelBlankDeltaAction != "" {
		target.OpenAIExcelBlankDeltaAction = source.OpenAIExcelBlankDeltaAction
	}
	target.OpenAIImageStreamKeepaliveEnabled = source.OpenAIImageStreamKeepaliveEnabled
	target.OpenAIImageStreamKeepaliveIntervalSeconds = NormalizeOpenAIImageStreamKeepaliveIntervalSeconds(source.OpenAIImageStreamKeepaliveIntervalSeconds)
	target.OpenAILoginImageRequestCooldownSeconds = NormalizeOpenAILoginImageRequestCooldownSeconds(source.OpenAILoginImageRequestCooldownSeconds)
	target.OpenAISubscriptionPriorityResetEnabled = source.OpenAISubscriptionPriorityResetEnabled
	target.OpenAISubscriptionPriorityExpiryEnabled = source.OpenAISubscriptionPriorityExpiryEnabled
	target.OpenAISchedulingMode = source.OpenAISchedulingMode
	target.OpenAIStickySessionCapacityRatio = source.OpenAIStickySessionCapacityRatio
	target.OpenAIStickySessionTTLSeconds = source.OpenAIStickySessionTTLSeconds
	target.OpenAIStickySessionRenewalSeconds = source.OpenAIStickySessionRenewalSeconds
	target.OpenAIStickySessionNoSlotAction = NormalizeOpenAIStickySessionNoSlotAction(source.OpenAIStickySessionNoSlotAction)
	target.OpenAIWarmPoolEnabled = source.OpenAIWarmPoolEnabled
	target.OpenAIWarmPoolBucketTargetSize = source.OpenAIWarmPoolBucketTargetSize
	target.OpenAIWarmPoolBucketRefillBelow = source.OpenAIWarmPoolBucketRefillBelow
	target.OpenAIWarmPoolBucketSyncFillMin = source.OpenAIWarmPoolBucketSyncFillMin
	target.OpenAIWarmPoolBucketEntryTTLSeconds = source.OpenAIWarmPoolBucketEntryTTLSeconds
	target.OpenAIWarmPoolBucketRefillCooldownSeconds = source.OpenAIWarmPoolBucketRefillCooldownSeconds
	target.OpenAIWarmPoolBucketRefillIntervalSeconds = source.OpenAIWarmPoolBucketRefillIntervalSeconds
	target.OpenAIWarmPoolGlobalTargetSize = source.OpenAIWarmPoolGlobalTargetSize
	target.OpenAIWarmPoolGlobalRefillBelow = source.OpenAIWarmPoolGlobalRefillBelow
	target.OpenAIWarmPoolGlobalEntryTTLSeconds = source.OpenAIWarmPoolGlobalEntryTTLSeconds
	target.OpenAIWarmPoolGlobalRefillCooldownSeconds = source.OpenAIWarmPoolGlobalRefillCooldownSeconds
	target.OpenAIWarmPoolGlobalRefillIntervalSeconds = source.OpenAIWarmPoolGlobalRefillIntervalSeconds
	target.OpenAIWarmPoolNetworkErrorPoolSize = source.OpenAIWarmPoolNetworkErrorPoolSize
	target.OpenAIWarmPoolNetworkErrorEntryTTLSeconds = source.OpenAIWarmPoolNetworkErrorEntryTTLSeconds
	target.OpenAIWarmPoolProbeMaxCandidates = source.OpenAIWarmPoolProbeMaxCandidates
	target.OpenAIWarmPoolProbeConcurrency = source.OpenAIWarmPoolProbeConcurrency
	target.OpenAIWarmPoolProbeTimeoutSeconds = source.OpenAIWarmPoolProbeTimeoutSeconds
	target.OpenAIWarmPoolProbeFailureCooldownSeconds = source.OpenAIWarmPoolProbeFailureCooldownSeconds
	target.OpenAIWarmPoolStartupGroupIDs = cloneInt64Slice(source.OpenAIWarmPoolStartupGroupIDs)
	target.OpenAIWarmPoolReleaseInactiveStartupGroups = source.OpenAIWarmPoolReleaseInactiveStartupGroups
}

func defaultOpenAIStickySessionNoSlotActionFromConfig(cfg *config.Config) string {
	if cfg == nil {
		return OpenAIStickySessionNoSlotActionWait
	}
	return NormalizeOpenAIStickySessionNoSlotAction(cfg.Gateway.OpenAIWS.StickySessionNoSlotAction)
}

func parseOpenAIStickySessionNoSlotActionSettingOrDefault(settings map[string]string, defaultValue string) string {
	if value, ok := settings[SettingKeyOpenAIStickySessionNoSlotAction]; ok {
		return NormalizeOpenAIStickySessionNoSlotAction(value)
	}
	return NormalizeOpenAIStickySessionNoSlotAction(defaultValue)
}

func defaultOpenAIImageStreamKeepaliveEnabledFromConfig(cfg *config.Config) bool {
	return defaultOpenAIImageStreamKeepaliveIntervalFromConfig(cfg) > 0
}

func defaultOpenAIImageStreamKeepaliveIntervalFromConfig(cfg *config.Config) int {
	if cfg == nil || cfg.Gateway.ImageStreamKeepaliveInterval <= 0 {
		return 10
	}
	return NormalizeOpenAIImageStreamKeepaliveIntervalSeconds(cfg.Gateway.ImageStreamKeepaliveInterval)
}

func NormalizeOpenAIImageStreamKeepaliveIntervalSeconds(value int) int {
	if value <= 0 {
		return 0
	}
	if value < 5 {
		return 5
	}
	return value
}

func defaultOpenAILoginImageRequestCooldownSeconds() int {
	return 60
}

func NormalizeOpenAILoginImageRequestCooldownSeconds(value int) int {
	if value <= 0 {
		return 0
	}
	if value > 3600 {
		return 3600
	}
	return value
}

func (s *SettingService) GetOpenAILoginImageRequestCooldownSeconds(ctx context.Context) int {
	if s == nil || s.settingRepo == nil {
		return defaultOpenAILoginImageRequestCooldownSeconds()
	}
	value, err := s.settingRepo.GetValue(ctx, SettingKeyOpenAILoginImageRequestCooldownSeconds)
	if err != nil {
		return defaultOpenAILoginImageRequestCooldownSeconds()
	}
	return NormalizeOpenAILoginImageRequestCooldownSeconds(parseIntSettingOrDefault(
		map[string]string{SettingKeyOpenAILoginImageRequestCooldownSeconds: value},
		SettingKeyOpenAILoginImageRequestCooldownSeconds,
		defaultOpenAILoginImageRequestCooldownSeconds(),
	))
}

func ParseOpenAIChatImageObjectStorageConfig(raw string) OpenAIChatImageObjectStorageConfig {
	if strings.TrimSpace(raw) == "" {
		return normalizeOpenAIChatImageObjectStorageConfig(OpenAIChatImageObjectStorageConfig{})
	}
	var cfg OpenAIChatImageObjectStorageConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return normalizeOpenAIChatImageObjectStorageConfig(OpenAIChatImageObjectStorageConfig{})
	}
	return normalizeOpenAIChatImageObjectStorageConfig(cfg)
}

func (s *SettingService) GetOpenAIChatImageObjectStorageConfig(ctx context.Context) (OpenAIChatImageObjectStorageConfig, error) {
	if s == nil || s.settingRepo == nil {
		return normalizeOpenAIChatImageObjectStorageConfig(OpenAIChatImageObjectStorageConfig{}), nil
	}
	raw, err := s.settingRepo.GetValue(ctx, SettingKeyOpenAIChatImageObjectStorageConfig)
	if err != nil {
		return normalizeOpenAIChatImageObjectStorageConfig(OpenAIChatImageObjectStorageConfig{}), nil
	}
	return ParseOpenAIChatImageObjectStorageConfig(raw), nil
}

func (s *SettingService) UpdateOpenAISettings(ctx context.Context, settings *SystemSettings) error {
	return s.UpdateOpenAISettingsWithAdditionalUpdates(ctx, settings, nil)
}

func (s *SettingService) UpdateOpenAISettingsWithAdditionalUpdates(ctx context.Context, settings *SystemSettings, additionalUpdates map[string]string) error {
	if settings == nil {
		return nil
	}
	callerSettings := settings
	normalizedSettings := *settings
	intelligence, err := s.prepareIntelligenceConfig(ctx, settings.OpenAIIntelligenceDetection)
	if err != nil {
		return err
	}
	normalizedSettings.OpenAIIntelligenceDetection = intelligence
	adaptiveDefaults := defaultOpenAIStreamRectifierAdaptiveSettingsFromConfig(s.cfg)
	normalizedSettings.OpenAIStreamRectifierAdaptiveSettings = normalizeOpenAIStreamRectifierAdaptiveSettingsWithDefaults(
		normalizedSettings.OpenAIStreamRectifierAdaptiveSettings,
		adaptiveDefaults,
	)
	normalizedSettings.OpenAIStreamResponseHeaderRectifierTimeouts = normalizeOpenAIStreamRectifierTimeouts(
		normalizedSettings.OpenAIStreamResponseHeaderRectifierTimeouts,
		defaultOpenAIResponseHeaderRectifierTimeoutsFromConfig(s.cfg),
	)
	normalizedSettings.OpenAIStreamFirstTokenRectifierTimeouts = normalizeOpenAIStreamRectifierTimeouts(
		normalizedSettings.OpenAIStreamFirstTokenRectifierTimeouts,
		defaultOpenAIFirstTokenRectifierTimeoutsFromConfig(s.cfg),
	)
	normalizedSettings.OpenAIImageStreamKeepaliveIntervalSeconds = NormalizeOpenAIImageStreamKeepaliveIntervalSeconds(normalizedSettings.OpenAIImageStreamKeepaliveIntervalSeconds)
	normalizedSettings.OpenAILoginImageRequestCooldownSeconds = NormalizeOpenAILoginImageRequestCooldownSeconds(normalizedSettings.OpenAILoginImageRequestCooldownSeconds)
	applyOpenAIWarmPoolSanitizationToSystemSettings(&normalizedSettings, defaultOpenAIWarmPoolSettingsFromConfig(s.cfg))
	settings = &normalizedSettings

	updates := map[string]string{}
	if err := appendOpenAISettingsUpdates(updates, settings); err != nil {
		return err
	}
	for key, value := range additionalUpdates {
		if key == SettingKeyOpenAIResponsesDeveloperPrefixModels {
			var models []string
			if err := json.Unmarshal([]byte(value), &models); err != nil || models == nil {
				return infraerrors.BadRequest("OPENAI_RESPONSES_DEVELOPER_PREFIX_MODELS_INVALID", "models must be a JSON string array")
			}
			encoded, err := json.Marshal(NormalizeOpenAIResponsesDeveloperPrefixModels(models))
			if err != nil {
				return err
			}
			value = string(encoded)
		}
		updates[key] = value
	}
	// Serialize explicit writes through publication. The two keys stay independent
	// in storage, so requests that omit one cannot overwrite it with an old value.
	_, writesTextCapture := updates[SettingKeyOpenAIExcelCaptureTextEnabled]
	_, writesImageCapture := updates[SettingKeyOpenAIExcelCaptureImageEnabled]
	if writesTextCapture || writesImageCapture {
		s.openAIExcelCaptureWriteMu.Lock()
		defer s.openAIExcelCaptureWriteMu.Unlock()
	}
	previousSettings, err := s.GetAllSettings(ctx)
	if err != nil {
		return err
	}
	if err := s.settingRepo.SetMultiple(ctx, updates); err != nil {
		return err
	}
	s.refreshOpenAIExcelToolFilterAfterWrite(ctx, updates)
	if previousSettings == nil {
		previousSettings = &SystemSettings{}
	}
	if writesTextCapture || writesImageCapture {
		s.refreshOpenAIExcelCaptureAfterWrite(previousSettings, updates)
	}
	refreshedSettings := *previousSettings
	copyOpenAISettings(&refreshedSettings, settings)
	refreshedSettings.OpenAIExcelToolTransportSet = settings.OpenAIExcelToolTransportSet
	refreshedSettings.OpenAIExcelJSONRawFieldsSet = settings.OpenAIExcelJSONRawFieldsSet
	refreshedSettings.OpenAIExcelToolFilterSet = settings.OpenAIExcelToolFilterSet
	s.refreshCachedSettingsWithGatewayInvalidation(&refreshedSettings, !settings.OpenAIExcelToolTransportSet || !settings.OpenAIExcelJSONRawFieldsSet || !settings.OpenAIExcelToolFilterSet)
	// Additional OpenAI fields are not represented in SystemSettings. Reload the
	// shared batch snapshot instead of publishing a partially reconstructed list.
	expireGatewayForwardingSettingsCache()
	gatewayForwardingSF.Forget("gateway_forwarding")
	callerSettings.OpenAIIntelligenceDetection = s.annotateIntelligenceAvailability(ctx, settings.OpenAIIntelligenceDetection)
	return nil
}

func fmtBool(value bool) string {
	if value {
		return "true"
	}
	return "false"
}

func fmtInt(value int) string {
	return fmt.Sprintf("%d", value)
}
