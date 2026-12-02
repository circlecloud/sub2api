package admin

import (
	"context"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func defaultOpenAIImageBackendModelMappingSettingsDTO() dto.OpenAIImageBackendModelMappingSettings {
	defaults := service.DefaultOpenAIImageBackendModelMappingConfig()
	return openAIImageBackendModelMappingSettingsFromService(defaults)
}

func openAIImageBackendModelMappingSettingsFromService(cfg service.OpenAIImageBackendModelMappingConfig) dto.OpenAIImageBackendModelMappingSettings {
	normalized := service.NormalizeOpenAIImageBackendModelMappingConfig(cfg)
	return dto.OpenAIImageBackendModelMappingSettings{
		DefaultModel: normalized.DefaultModel,
		ModelMapping: cloneOpenAIImageBackendModelMapping(normalized.ModelMapping),
	}
}

func openAIImageBackendModelMappingServiceConfigFromDTO(cfg dto.OpenAIImageBackendModelMappingSettings) service.OpenAIImageBackendModelMappingConfig {
	return service.OpenAIImageBackendModelMappingConfig{
		DefaultModel: cfg.DefaultModel,
		ModelMapping: cloneOpenAIImageBackendModelMapping(cfg.ModelMapping),
	}
}

func (h *SettingHandler) getOpenAIImageBackendModelMappingSettings(ctx context.Context) (dto.OpenAIImageBackendModelMappingSettings, error) {
	cfg, err := h.settingService.GetOpenAIImageBackendModelMappingConfig(ctx)
	if err != nil {
		return dto.OpenAIImageBackendModelMappingSettings{}, err
	}
	return openAIImageBackendModelMappingSettingsFromService(cfg), nil
}

func cloneOpenAIImageBackendModelMapping(input map[string]string) map[string]string {
	if len(input) == 0 {
		return map[string]string{}
	}
	cloned := make(map[string]string, len(input))
	for key, value := range input {
		cloned[key] = value
	}
	return cloned
}
