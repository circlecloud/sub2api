package service

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

type OpenAIImageBackendModelMappingConfig struct {
	DefaultModel string            `json:"default_model"`
	ModelMapping map[string]string `json:"model_mapping"`
}

func DefaultOpenAIImageBackendModelMappingConfig() OpenAIImageBackendModelMappingConfig {
	return OpenAIImageBackendModelMappingConfig{
		DefaultModel: "auto",
		ModelMapping: map[string]string{},
	}
}

func DefaultOpenAIWebBackendModelMappingConfig() OpenAIImageBackendModelMappingConfig {
	return DefaultOpenAIImageBackendModelMappingConfig()
}

func isUsableOpenAIImageBackendModelMappingConfig(cfg OpenAIImageBackendModelMappingConfig) bool {
	normalized := normalizeOpenAIImageBackendModelMappingConfigForResolve(cfg)
	return fallbackOpenAIImageBackendModel(normalized.DefaultModel) != "auto" || len(normalized.ModelMapping) > 0
}

func NormalizeOpenAIImageBackendModelMappingConfig(cfg OpenAIImageBackendModelMappingConfig) OpenAIImageBackendModelMappingConfig {
	normalized := DefaultOpenAIImageBackendModelMappingConfig()
	normalized.DefaultModel = normalizeOpenAIImageBackendModelTarget(cfg.DefaultModel)
	if normalized.DefaultModel == "" {
		normalized.DefaultModel = "auto"
	}
	if len(cfg.ModelMapping) == 0 {
		return normalized
	}

	normalized.ModelMapping = make(map[string]string, len(cfg.ModelMapping))
	for rawKey, rawValue := range cfg.ModelMapping {
		key := strings.TrimSpace(rawKey)
		if key == "" {
			continue
		}
		value := normalizeOpenAIImageBackendModelTarget(rawValue)
		if value == "" {
			value = "auto"
		}
		normalized.ModelMapping[key] = value
	}
	return normalized
}

func (s *SettingService) GetOpenAIWebBackendModelMappingConfig(ctx context.Context) (OpenAIImageBackendModelMappingConfig, error) {
	cfg, err := s.loadOpenAIWebBackendModelMappingConfig(ctx)
	if err != nil {
		return OpenAIImageBackendModelMappingConfig{}, err
	}
	return NormalizeOpenAIImageBackendModelMappingConfig(cfg), nil
}

func (s *SettingService) GetOpenAIImageBackendModelMappingConfig(ctx context.Context) (OpenAIImageBackendModelMappingConfig, error) {
	return s.GetOpenAIWebBackendModelMappingConfig(ctx)
}

func (s *SettingService) UpdateOpenAIWebBackendModelMappingConfig(ctx context.Context, cfg OpenAIImageBackendModelMappingConfig) (OpenAIImageBackendModelMappingConfig, error) {
	normalized := NormalizeOpenAIImageBackendModelMappingConfig(cfg)
	if s == nil || s.settingRepo == nil {
		return normalized, nil
	}

	data, err := json.Marshal(normalized)
	if err != nil {
		return OpenAIImageBackendModelMappingConfig{}, fmt.Errorf("marshal openai web backend model mapping config: %w", err)
	}
	if err := s.settingRepo.Set(ctx, SettingKeyOpenAIWebBackendModelMapping, string(data)); err != nil {
		return OpenAIImageBackendModelMappingConfig{}, fmt.Errorf("save openai web backend model mapping config: %w", err)
	}
	s.triggerOnUpdate()
	return normalized, nil
}

func (s *SettingService) UpdateOpenAIImageBackendModelMappingConfig(ctx context.Context, cfg OpenAIImageBackendModelMappingConfig) (OpenAIImageBackendModelMappingConfig, error) {
	return s.UpdateOpenAIWebBackendModelMappingConfig(ctx, cfg)
}

func (s *SettingService) loadOpenAIWebBackendModelMappingConfig(ctx context.Context) (OpenAIImageBackendModelMappingConfig, error) {
	defaults := DefaultOpenAIWebBackendModelMappingConfig()
	if s == nil || s.settingRepo == nil {
		return defaults, nil
	}

	result, err := loadJSONSettingWithFallbackFunc[OpenAIImageBackendModelMappingConfig](ctx, s.settingRepo, isUsableOpenAIImageBackendModelMappingConfig, SettingKeyOpenAIWebBackendModelMapping, SettingKeyOpenAIImageBackendModelMapping, SettingKeyOpenAIImageBackendModelMappingConfig)
	if err != nil {
		return OpenAIImageBackendModelMappingConfig{}, fmt.Errorf("get openai web backend model mapping config: %w", err)
	}
	if !result.loaded {
		return defaults, nil
	}
	if result.value.ModelMapping == nil {
		result.value.ModelMapping = map[string]string{}
	}
	return result.value, nil
}

func (s *SettingService) loadOpenAIImageBackendModelMappingConfig(ctx context.Context) (OpenAIImageBackendModelMappingConfig, error) {
	return s.loadOpenAIWebBackendModelMappingConfig(ctx)
}

func (s *SettingService) ResolveOpenAIWebBackendModel(ctx context.Context, requestedModel string) (string, error) {
	cfg, err := s.loadOpenAIWebBackendModelMappingConfig(ctx)
	if err != nil {
		return "", err
	}
	return resolveOpenAIImageBackendModel(normalizeOpenAIImageBackendModelMappingConfigForResolve(cfg), requestedModel), nil
}

func (s *SettingService) ResolveOpenAIImageBackendModel(ctx context.Context, requestedModel string) (string, error) {
	return s.ResolveOpenAIWebBackendModel(ctx, requestedModel)
}

func normalizeOpenAIImageBackendModelMappingConfigForResolve(cfg OpenAIImageBackendModelMappingConfig) OpenAIImageBackendModelMappingConfig {
	normalized := OpenAIImageBackendModelMappingConfig{
		DefaultModel: normalizeOpenAIImageBackendModelTarget(cfg.DefaultModel),
		ModelMapping: make(map[string]string, len(cfg.ModelMapping)),
	}
	for rawKey, rawValue := range cfg.ModelMapping {
		key := strings.TrimSpace(rawKey)
		if key == "" {
			continue
		}
		value := normalizeOpenAIImageBackendModelTarget(rawValue)
		if value == "" {
			value = "auto"
		}
		normalized.ModelMapping[key] = value
	}
	return normalized
}

func resolveOpenAIImageBackendModel(cfg OpenAIImageBackendModelMappingConfig, requestedModel string) string {
	requestedModel = strings.TrimSpace(requestedModel)
	if requestedModel == "" {
		return "auto"
	}

	cfg = normalizeOpenAIImageBackendModelMappingConfigForResolve(cfg)
	if target, ok := cfg.ModelMapping[requestedModel]; ok {
		return fallbackOpenAIImageBackendModel(target)
	}
	if target, ok := resolveOpenAIImageBackendWildcardModel(cfg.ModelMapping, requestedModel); ok {
		return fallbackOpenAIImageBackendModel(target)
	}
	return fallbackOpenAIImageBackendModel(cfg.DefaultModel)
}

func resolveOpenAIImageBackendWildcardModel(mapping map[string]string, requestedModel string) (string, bool) {
	type wildcardMatch struct {
		pattern string
		target  string
	}
	matches := make([]wildcardMatch, 0, len(mapping))
	for pattern, target := range mapping {
		if !strings.HasSuffix(pattern, "*") {
			continue
		}
		if matchWildcard(pattern, requestedModel) {
			matches = append(matches, wildcardMatch{pattern: pattern, target: target})
		}
	}
	if len(matches) == 0 {
		return "", false
	}
	sort.Slice(matches, func(i, j int) bool {
		if len(matches[i].pattern) != len(matches[j].pattern) {
			return len(matches[i].pattern) > len(matches[j].pattern)
		}
		return matches[i].pattern < matches[j].pattern
	})
	return matches[0].target, true
}

func normalizeOpenAIImageBackendModelTarget(value string) string {
	trimmed := strings.TrimSpace(value)
	if strings.EqualFold(trimmed, "auto") {
		return "auto"
	}
	return trimmed
}

func fallbackOpenAIImageBackendModel(model string) string {
	model = normalizeOpenAIImageBackendModelTarget(model)
	if model == "" {
		return "auto"
	}
	return model
}
