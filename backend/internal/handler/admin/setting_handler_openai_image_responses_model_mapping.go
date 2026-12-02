package admin

import (
	"context"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func defaultOpenAIImageResponsesModelMappingSettingsDTO() dto.OpenAIImageResponsesModelMappingSettings {
	defaults := service.DefaultOpenAIImageResponsesModelMappingConfig()
	return openAIImageResponsesModelMappingSettingsFromService(defaults)
}

func openAIImageResponsesModelMappingSettingsFromService(cfg service.OpenAIImageResponsesModelMappingConfig) dto.OpenAIImageResponsesModelMappingSettings {
	normalized := service.NormalizeOpenAIImageResponsesModelMappingConfig(cfg)
	return dto.OpenAIImageResponsesModelMappingSettings{
		DefaultModel: normalized.DefaultModel,
		ModelMapping: cloneOpenAIImageResponsesModelMapping(normalized.ModelMapping),
	}
}

func openAIImageResponsesModelMappingServiceConfigFromDTO(cfg dto.OpenAIImageResponsesModelMappingSettings) service.OpenAIImageResponsesModelMappingConfig {
	return service.OpenAIImageResponsesModelMappingConfig{
		DefaultModel: cfg.DefaultModel,
		ModelMapping: cloneOpenAIImageResponsesModelMapping(cfg.ModelMapping),
	}
}

func (h *SettingHandler) getOpenAIImageResponsesModelMappingSettings(ctx context.Context) (dto.OpenAIImageResponsesModelMappingSettings, error) {
	cfg, err := h.settingService.GetOpenAIImageResponsesModelMappingConfig(ctx)
	if err != nil {
		return dto.OpenAIImageResponsesModelMappingSettings{}, err
	}
	return openAIImageResponsesModelMappingSettingsFromService(cfg), nil
}

func cloneOpenAIImageResponsesModelMapping(input map[string]string) map[string]string {
	if len(input) == 0 {
		return map[string]string{}
	}
	cloned := make(map[string]string, len(input))
	for key, value := range input {
		cloned[key] = value
	}
	return cloned
}
