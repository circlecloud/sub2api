package admin

import (
	"context"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func defaultOpenAIImageBackendConfigSettingsDTO() dto.OpenAIImageBackendConfigSettings {
	return openAIImageBackendConfigSettingsFromService(service.DefaultOpenAIImageBackendConfig())
}

func openAIImageBackendConfigSettingsFromService(cfg service.OpenAIImageBackendConfig) dto.OpenAIImageBackendConfigSettings {
	normalized := service.NormalizeOpenAIImageBackendConfig(cfg)
	return dto.OpenAIImageBackendConfigSettings{
		Timezone:               normalized.Timezone,
		PromptMaxLength:        normalized.PromptMaxLength,
		PollTimeoutSeconds:     normalized.PollTimeoutSeconds,
		PollMinIntervalSeconds: normalized.PollMinIntervalSeconds,
	}
}

type openAIImageBackendConfigPatch struct {
	Timezone               *string `json:"timezone"`
	PromptMaxLength        *int    `json:"prompt_max_length"`
	PollTimeoutSeconds     *int    `json:"poll_timeout_seconds"`
	PollMinIntervalSeconds *int    `json:"poll_min_interval_seconds"`
}

func mergeOpenAIImageBackendConfigPatch(base service.OpenAIImageBackendConfig, patch openAIImageBackendConfigPatch) service.OpenAIImageBackendConfig {
	if patch.Timezone != nil {
		base.Timezone = *patch.Timezone
	}
	if patch.PromptMaxLength != nil {
		base.PromptMaxLength = *patch.PromptMaxLength
	}
	if patch.PollTimeoutSeconds != nil {
		base.PollTimeoutSeconds = *patch.PollTimeoutSeconds
	}
	if patch.PollMinIntervalSeconds != nil {
		base.PollMinIntervalSeconds = *patch.PollMinIntervalSeconds
	}
	return service.NormalizeOpenAIImageBackendConfig(base)
}

func (h *SettingHandler) getOpenAIImageBackendConfigSettings(ctx context.Context) (dto.OpenAIImageBackendConfigSettings, error) {
	cfg, err := h.settingService.GetOpenAIImageBackendConfig(ctx)
	if err != nil {
		return dto.OpenAIImageBackendConfigSettings{}, err
	}
	return openAIImageBackendConfigSettingsFromService(cfg), nil
}
