package service

import (
	"encoding/json"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/config"
)

func NormalizeOpenAIStreamRectifierAdaptiveSettings(input OpenAIStreamRectifierAdaptiveSettings) OpenAIStreamRectifierAdaptiveSettings {
	return normalizeOpenAIStreamRectifierAdaptiveSettingsWithDefaults(input, DefaultOpenAIStreamRectifierAdaptiveSettings())
}

func normalizeOpenAIStreamRectifierAdaptiveSettingsWithDefaults(input, defaults OpenAIStreamRectifierAdaptiveSettings) OpenAIStreamRectifierAdaptiveSettings {
	if input == (OpenAIStreamRectifierAdaptiveSettings{}) {
		return defaults
	}
	result := input
	if result.WindowSeconds <= 0 {
		result.WindowSeconds = defaults.WindowSeconds
	}
	if result.WindowMaxSamples <= 0 {
		result.WindowMaxSamples = defaults.WindowMaxSamples
	}
	if result.MinSamples <= 0 {
		result.MinSamples = defaults.MinSamples
	}
	if result.MinSuccessSamples <= 0 {
		result.MinSuccessSamples = defaults.MinSuccessSamples
	}
	if result.ResponseHeaderQuantile <= 0 || result.ResponseHeaderQuantile > 1 {
		result.ResponseHeaderQuantile = defaults.ResponseHeaderQuantile
	}
	if result.FirstTokenQuantile <= 0 || result.FirstTokenQuantile > 1 {
		result.FirstTokenQuantile = defaults.FirstTokenQuantile
	}
	if result.EWMAAlpha <= 0 || result.EWMAAlpha > 1 {
		result.EWMAAlpha = defaults.EWMAAlpha
	}
	if result.ResponseHeaderMinSeconds <= 0 {
		result.ResponseHeaderMinSeconds = defaults.ResponseHeaderMinSeconds
	}
	if result.ResponseHeaderMaxSeconds <= 0 {
		result.ResponseHeaderMaxSeconds = defaults.ResponseHeaderMaxSeconds
	}
	if result.ResponseHeaderMaxSeconds < result.ResponseHeaderMinSeconds {
		if result.ResponseHeaderMinSeconds > defaults.ResponseHeaderMaxSeconds {
			result.ResponseHeaderMinSeconds = defaults.ResponseHeaderMinSeconds
			result.ResponseHeaderMaxSeconds = defaults.ResponseHeaderMaxSeconds
		} else {
			result.ResponseHeaderMaxSeconds = defaults.ResponseHeaderMaxSeconds
		}
	}
	if result.ResponseHeaderHardMaxSeconds <= 0 {
		result.ResponseHeaderHardMaxSeconds = defaults.ResponseHeaderHardMaxSeconds
	}
	if result.ResponseHeaderHardMaxSeconds < result.ResponseHeaderMaxSeconds {
		result.ResponseHeaderHardMaxSeconds = result.ResponseHeaderMaxSeconds
	}
	if result.FirstTokenMinSeconds <= 0 {
		result.FirstTokenMinSeconds = defaults.FirstTokenMinSeconds
	}
	if result.FirstTokenMaxSeconds <= 0 {
		result.FirstTokenMaxSeconds = defaults.FirstTokenMaxSeconds
	}
	if result.FirstTokenMaxSeconds < result.FirstTokenMinSeconds {
		if result.FirstTokenMinSeconds > defaults.FirstTokenMaxSeconds {
			result.FirstTokenMinSeconds = defaults.FirstTokenMinSeconds
			result.FirstTokenMaxSeconds = defaults.FirstTokenMaxSeconds
		} else {
			result.FirstTokenMaxSeconds = defaults.FirstTokenMaxSeconds
		}
	}
	if result.FirstTokenHardMaxSeconds <= 0 {
		result.FirstTokenHardMaxSeconds = defaults.FirstTokenHardMaxSeconds
	}
	if result.FirstTokenHardMaxSeconds < result.FirstTokenMaxSeconds {
		result.FirstTokenHardMaxSeconds = result.FirstTokenMaxSeconds
	}
	if result.MaxIncreaseRatio < 0 || result.MaxIncreaseRatio > 1 {
		result.MaxIncreaseRatio = defaults.MaxIncreaseRatio
	}
	if result.MaxDecreaseRatio < 0 || result.MaxDecreaseRatio > 1 {
		result.MaxDecreaseRatio = defaults.MaxDecreaseRatio
	}
	if result.RetryRateHighWatermark < 0 || result.RetryRateHighWatermark > 1 {
		result.RetryRateHighWatermark = defaults.RetryRateHighWatermark
	}
	if result.RetrySuccessIncreaseThreshold < 0 || result.RetrySuccessIncreaseThreshold > 1 {
		result.RetrySuccessIncreaseThreshold = defaults.RetrySuccessIncreaseThreshold
	}
	if result.RetrySuccessFreezeThreshold < 0 || result.RetrySuccessFreezeThreshold > 1 {
		result.RetrySuccessFreezeThreshold = defaults.RetrySuccessFreezeThreshold
	}
	if result.UpstreamErrorRateGate < 0 || result.UpstreamErrorRateGate > 1 {
		result.UpstreamErrorRateGate = defaults.UpstreamErrorRateGate
	}
	if result.ExhaustedRateGate < 0 || result.ExhaustedRateGate > 1 {
		result.ExhaustedRateGate = defaults.ExhaustedRateGate
	}
	if result.DecisionTTLSeconds <= 0 {
		result.DecisionTTLSeconds = defaults.DecisionTTLSeconds
	}
	if result.FreezeMinSeconds <= 0 {
		result.FreezeMinSeconds = defaults.FreezeMinSeconds
	}
	if result.FreezeBadWindows <= 0 {
		result.FreezeBadWindows = defaults.FreezeBadWindows
	}
	if result.RecoveryGoodWindows <= 0 {
		result.RecoveryGoodWindows = defaults.RecoveryGoodWindows
	}
	if result.ProbationSeconds <= 0 {
		result.ProbationSeconds = defaults.ProbationSeconds
	}
	if result.MinRetrySamplesForGate <= 0 {
		result.MinRetrySamplesForGate = defaults.MinRetrySamplesForGate
	}
	return result
}

func defaultOpenAIStreamRectifierAdaptiveSettingsFromConfig(cfg *config.Config) OpenAIStreamRectifierAdaptiveSettings {
	defaults := DefaultOpenAIStreamRectifierAdaptiveSettings()
	if cfg == nil {
		return defaults
	}
	configured := cfg.Gateway.OpenAIStreamRectifierAdaptive
	if configured == (config.GatewayOpenAIStreamRectifierAdaptiveConfig{}) {
		return defaults
	}
	settings := defaults
	settings.WindowSeconds = configured.WindowSeconds
	settings.WindowMaxSamples = configured.WindowMaxSamples
	settings.MinSamples = configured.MinSamples
	settings.MinSuccessSamples = configured.MinSuccessSamples
	settings.ResponseHeaderQuantile = configured.ResponseHeaderQuantile
	settings.FirstTokenQuantile = configured.FirstTokenQuantile
	settings.EWMAAlpha = configured.EWMAAlpha
	settings.ResponseHeaderMinSeconds = configured.ResponseHeaderMinSeconds
	settings.ResponseHeaderMaxSeconds = configured.ResponseHeaderMaxSeconds
	settings.ResponseHeaderHardMaxSeconds = configured.ResponseHeaderHardMaxSeconds
	settings.FirstTokenMinSeconds = configured.FirstTokenMinSeconds
	settings.FirstTokenMaxSeconds = configured.FirstTokenMaxSeconds
	settings.FirstTokenHardMaxSeconds = configured.FirstTokenHardMaxSeconds
	settings.MaxIncreaseRatio = configured.MaxIncreaseRatio
	settings.MaxDecreaseRatio = configured.MaxDecreaseRatio
	settings.RetryRateHighWatermark = configured.RetryRateHighWatermark
	settings.RetrySuccessIncreaseThreshold = configured.RetrySuccessIncreaseThreshold
	settings.RetrySuccessFreezeThreshold = configured.RetrySuccessFreezeThreshold
	settings.UpstreamErrorRateGate = configured.UpstreamErrorRateGate
	settings.ExhaustedRateGate = configured.ExhaustedRateGate
	return normalizeOpenAIStreamRectifierAdaptiveSettingsWithDefaults(settings, defaults)
}

func parseOpenAIStreamRectifierAdaptiveSettingsSettingOrDefault(raw string, fallback ...OpenAIStreamRectifierAdaptiveSettings) OpenAIStreamRectifierAdaptiveSettings {
	defaults := DefaultOpenAIStreamRectifierAdaptiveSettings()
	if len(fallback) > 0 {
		defaults = normalizeOpenAIStreamRectifierAdaptiveSettingsWithDefaults(fallback[0], defaults)
	}
	if strings.TrimSpace(raw) == "" {
		return defaults
	}
	settings := defaults
	if err := json.Unmarshal([]byte(raw), &settings); err != nil {
		return defaults
	}
	return normalizeOpenAIStreamRectifierAdaptiveSettingsWithDefaults(settings, defaults)
}

func mustMarshalOpenAIStreamRectifierAdaptiveSettings(settings OpenAIStreamRectifierAdaptiveSettings) string {
	encoded, err := json.Marshal(NormalizeOpenAIStreamRectifierAdaptiveSettings(settings))
	if err != nil {
		return "{}"
	}
	return string(encoded)
}
