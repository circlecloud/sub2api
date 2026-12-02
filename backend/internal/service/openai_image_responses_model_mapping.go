package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

type OpenAIImageResponsesModelMappingConfig struct {
	DefaultModel string            `json:"default_model"`
	ModelMapping map[string]string `json:"model_mapping"`
}

func DefaultOpenAIImageResponsesModelMappingConfig() OpenAIImageResponsesModelMappingConfig {
	return OpenAIImageResponsesModelMappingConfig{
		// Empty means inherit the code default at request time.
		DefaultModel: "",
		ModelMapping: map[string]string{},
	}
}

func NormalizeOpenAIImageResponsesModelMappingConfig(cfg OpenAIImageResponsesModelMappingConfig) OpenAIImageResponsesModelMappingConfig {
	normalized := DefaultOpenAIImageResponsesModelMappingConfig()
	normalized.DefaultModel = normalizeOpenAIImageResponsesModelTarget(cfg.DefaultModel)
	if len(cfg.ModelMapping) == 0 {
		return normalized
	}

	normalized.ModelMapping = make(map[string]string, len(cfg.ModelMapping))
	for rawKey, rawValue := range cfg.ModelMapping {
		key := strings.TrimSpace(rawKey)
		if key == "" {
			continue
		}
		value := normalizeOpenAIImageResponsesModelTarget(rawValue)
		normalized.ModelMapping[key] = value
	}
	return normalized
}

func (s *SettingService) GetOpenAIImageResponsesModelMappingConfig(ctx context.Context) (OpenAIImageResponsesModelMappingConfig, error) {
	cfg, err := s.loadOpenAIImageResponsesModelMappingConfig(ctx)
	if err != nil {
		return OpenAIImageResponsesModelMappingConfig{}, err
	}
	return NormalizeOpenAIImageResponsesModelMappingConfig(cfg), nil
}

func (s *SettingService) UpdateOpenAIImageResponsesModelMappingConfig(ctx context.Context, cfg OpenAIImageResponsesModelMappingConfig) (OpenAIImageResponsesModelMappingConfig, error) {
	normalized := NormalizeOpenAIImageResponsesModelMappingConfig(cfg)
	if s == nil || s.settingRepo == nil {
		return normalized, nil
	}

	data, err := json.Marshal(normalized)
	if err != nil {
		return OpenAIImageResponsesModelMappingConfig{}, fmt.Errorf("marshal openai image responses model mapping config: %w", err)
	}
	if err := s.settingRepo.Set(ctx, SettingKeyOpenAIImageResponsesModelMappingConfig, string(data)); err != nil {
		return OpenAIImageResponsesModelMappingConfig{}, fmt.Errorf("save openai image responses model mapping config: %w", err)
	}
	s.triggerOnUpdate()
	return normalized, nil
}

func (s *SettingService) loadOpenAIImageResponsesModelMappingConfig(ctx context.Context) (OpenAIImageResponsesModelMappingConfig, error) {
	defaults := DefaultOpenAIImageResponsesModelMappingConfig()
	if s == nil || s.settingRepo == nil {
		return defaults, nil
	}

	raw, err := s.settingRepo.GetValue(ctx, SettingKeyOpenAIImageResponsesModelMappingConfig)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			return defaults, nil
		}
		return OpenAIImageResponsesModelMappingConfig{}, fmt.Errorf("get openai image responses model mapping config: %w", err)
	}
	if strings.TrimSpace(raw) == "" {
		return defaults, nil
	}

	var cfg OpenAIImageResponsesModelMappingConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return OpenAIImageResponsesModelMappingConfig{}, fmt.Errorf("parse openai image responses model mapping config: %w", err)
	}
	if cfg.ModelMapping == nil {
		cfg.ModelMapping = map[string]string{}
	}
	return cfg, nil
}

func (s *SettingService) ResolveOpenAIImageResponsesMainModel(ctx context.Context, requestedImageModel string) (string, error) {
	cfg, err := s.loadOpenAIImageResponsesModelMappingConfig(ctx)
	if err != nil {
		return "", err
	}
	return resolveOpenAIImageResponsesMainModelFromConfig(normalizeOpenAIImageResponsesModelMappingConfigForResolve(cfg), requestedImageModel), nil
}

func normalizeOpenAIImageResponsesModelMappingConfigForResolve(cfg OpenAIImageResponsesModelMappingConfig) OpenAIImageResponsesModelMappingConfig {
	normalized := OpenAIImageResponsesModelMappingConfig{
		DefaultModel: normalizeOpenAIImageResponsesModelTarget(cfg.DefaultModel),
		ModelMapping: make(map[string]string, len(cfg.ModelMapping)),
	}
	for rawKey, rawValue := range cfg.ModelMapping {
		key := strings.TrimSpace(rawKey)
		if key == "" {
			continue
		}
		value := normalizeOpenAIImageResponsesModelTarget(rawValue)
		normalized.ModelMapping[key] = value
	}
	return normalized
}

func resolveOpenAIImageResponsesMainModelFromConfig(cfg OpenAIImageResponsesModelMappingConfig, requestedModel string) string {
	requestedModel = strings.TrimSpace(requestedModel)
	if requestedModel == "" {
		return fallbackOpenAIImageResponsesModel(cfg.DefaultModel)
	}

	cfg = normalizeOpenAIImageResponsesModelMappingConfigForResolve(cfg)
	if target, ok := cfg.ModelMapping[requestedModel]; ok {
		return fallbackOpenAIImageResponsesModel(target)
	}
	if target, ok := resolveOpenAIImageResponsesWildcardModel(cfg.ModelMapping, requestedModel); ok {
		return fallbackOpenAIImageResponsesModel(target)
	}
	return fallbackOpenAIImageResponsesModel(cfg.DefaultModel)
}

func resolveOpenAIImageResponsesWildcardModel(mapping map[string]string, requestedModel string) (string, bool) {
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

func normalizeOpenAIImageResponsesModelTarget(value string) string {
	return strings.TrimSpace(value)
}

func fallbackOpenAIImageResponsesModel(model string) string {
	model = normalizeOpenAIImageResponsesModelTarget(model)
	if model == "" {
		return openAIImagesResponsesMainModel
	}
	return model
}
