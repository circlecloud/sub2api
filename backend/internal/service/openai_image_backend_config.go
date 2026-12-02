package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	_ "time/tzdata"
)

const (
	openAIImageBackendDefaultPollTimeoutSeconds     = 300
	openAIImageBackendMinPollTimeoutSeconds         = 30
	openAIImageBackendMaxPollTimeoutSeconds         = 600
	openAIImageBackendDefaultPollMinIntervalSeconds = 10
	openAIImageBackendMinPollMinIntervalSeconds     = 1
	openAIImageBackendMaxPollMinIntervalSeconds     = 60
)

// OpenAIImageBackendConfig 是 OpenAI Web backend 路径的通用配置。
type OpenAIImageBackendConfig struct {
	// Timezone 使用显式 IANA 时区，默认美东并按日期自动应用夏令时。
	Timezone string `json:"timezone"`
	// PromptMaxLength 文本转文件的阈值（字符数）。超过此长度时将前面的内容转为附件上传。
	// 0 或负数表示使用默认值 1024。
	PromptMaxLength int `json:"prompt_max_length"`
	// PollTimeoutSeconds backend 生图任务轮询的总超时时间。
	// 0 或负数表示使用默认值 300，正数会限制在 30..600。
	PollTimeoutSeconds int `json:"poll_timeout_seconds"`
	// PollMinIntervalSeconds backend 生图任务轮询最小间隔。
	// 0 或负数表示使用默认值 10，正数会限制在 1..60 且必须小于总超时。
	PollMinIntervalSeconds int `json:"poll_min_interval_seconds"`
}

func DefaultOpenAIImageBackendConfig() OpenAIImageBackendConfig {
	return OpenAIImageBackendConfig{
		Timezone:               "America/New_York",
		PromptMaxLength:        openAIImageBackendDefaultMaxPromptLength,
		PollTimeoutSeconds:     openAIImageBackendDefaultPollTimeoutSeconds,
		PollMinIntervalSeconds: openAIImageBackendDefaultPollMinIntervalSeconds,
	}
}

func DefaultOpenAIWebBackendConfig() OpenAIImageBackendConfig {
	return DefaultOpenAIImageBackendConfig()
}

func (s *SettingService) GetOpenAIWebBackendConfig(ctx context.Context) (OpenAIImageBackendConfig, error) {
	cfg, err := s.loadOpenAIWebBackendConfig(ctx)
	if err != nil {
		return DefaultOpenAIWebBackendConfig(), err
	}
	return normalizeOpenAIImageBackendConfig(cfg), nil
}

func (s *SettingService) GetOpenAIImageBackendConfig(ctx context.Context) (OpenAIImageBackendConfig, error) {
	return s.GetOpenAIWebBackendConfig(ctx)
}

func (s *SettingService) UpdateOpenAIWebBackendConfig(ctx context.Context, cfg OpenAIImageBackendConfig) (OpenAIImageBackendConfig, error) {
	if err := ValidateOpenAIImageBackendTimezone(cfg.Timezone); err != nil {
		return OpenAIImageBackendConfig{}, err
	}
	normalized := NormalizeOpenAIImageBackendConfig(cfg)
	if s == nil || s.settingRepo == nil {
		return normalized, nil
	}
	data, err := MarshalOpenAIImageBackendConfig(normalized)
	if err != nil {
		return OpenAIImageBackendConfig{}, fmt.Errorf("marshal openai web backend config: %w", err)
	}
	if err := s.settingRepo.Set(ctx, SettingKeyOpenAIWebBackendConfig, data); err != nil {
		return OpenAIImageBackendConfig{}, fmt.Errorf("save openai web backend config: %w", err)
	}
	s.triggerOnUpdate()
	return normalized, nil
}

func (s *SettingService) UpdateOpenAIImageBackendConfig(ctx context.Context, cfg OpenAIImageBackendConfig) (OpenAIImageBackendConfig, error) {
	return s.UpdateOpenAIWebBackendConfig(ctx, cfg)
}

func (s *SettingService) loadOpenAIWebBackendConfig(ctx context.Context) (OpenAIImageBackendConfig, error) {
	defaults := DefaultOpenAIWebBackendConfig()
	if s == nil || s.settingRepo == nil {
		return defaults, nil
	}

	result, err := loadJSONSettingWithFallbackFunc[OpenAIImageBackendConfig](ctx, s.settingRepo, isUsableOpenAIImageBackendConfig, SettingKeyOpenAIWebBackendConfig, SettingKeyOpenAIImageBackendConfig)
	if err != nil {
		return OpenAIImageBackendConfig{}, fmt.Errorf("get openai web backend config: %w", err)
	}
	if !result.loaded {
		return defaults, nil
	}
	return result.value, nil
}

func (s *SettingService) loadOpenAIImageBackendConfig(ctx context.Context) (OpenAIImageBackendConfig, error) {
	return s.loadOpenAIWebBackendConfig(ctx)
}

func isUsableOpenAIImageBackendConfig(cfg OpenAIImageBackendConfig) bool {
	return strings.TrimSpace(cfg.Timezone) != "" || cfg.PromptMaxLength != 0 || cfg.PollTimeoutSeconds != 0 || cfg.PollMinIntervalSeconds != 0
}

// ValidateOpenAIImageBackendTimezone accepts an explicit IANA zone or the default.
func ValidateOpenAIImageBackendTimezone(timezone string) error {
	timezone = strings.TrimSpace(timezone)
	if timezone == "" {
		return nil
	}
	if timezone == "Local" {
		return fmt.Errorf("backend timezone must be an explicit IANA timezone, not Local")
	}
	if _, err := time.LoadLocation(timezone); err != nil {
		return fmt.Errorf("invalid backend IANA timezone %q: %w", timezone, err)
	}
	return nil
}

func NormalizeOpenAIImageBackendConfig(cfg OpenAIImageBackendConfig) OpenAIImageBackendConfig {
	cfg.Timezone = strings.TrimSpace(cfg.Timezone)
	if cfg.Timezone == "" {
		cfg.Timezone = DefaultOpenAIImageBackendConfig().Timezone
	}
	if cfg.PromptMaxLength <= 0 {
		cfg.PromptMaxLength = openAIImageBackendDefaultMaxPromptLength
	}
	if cfg.PollTimeoutSeconds <= 0 {
		cfg.PollTimeoutSeconds = openAIImageBackendDefaultPollTimeoutSeconds
	} else if cfg.PollTimeoutSeconds < openAIImageBackendMinPollTimeoutSeconds {
		cfg.PollTimeoutSeconds = openAIImageBackendMinPollTimeoutSeconds
	} else if cfg.PollTimeoutSeconds > openAIImageBackendMaxPollTimeoutSeconds {
		cfg.PollTimeoutSeconds = openAIImageBackendMaxPollTimeoutSeconds
	}
	if cfg.PollMinIntervalSeconds <= 0 {
		cfg.PollMinIntervalSeconds = openAIImageBackendDefaultPollMinIntervalSeconds
	} else if cfg.PollMinIntervalSeconds < openAIImageBackendMinPollMinIntervalSeconds {
		cfg.PollMinIntervalSeconds = openAIImageBackendMinPollMinIntervalSeconds
	} else if cfg.PollMinIntervalSeconds > openAIImageBackendMaxPollMinIntervalSeconds {
		cfg.PollMinIntervalSeconds = openAIImageBackendMaxPollMinIntervalSeconds
	}
	maxIntervalSeconds := openAIImageBackendMaxPollMinIntervalSeconds
	if timeoutBound := cfg.PollTimeoutSeconds - 1; timeoutBound < maxIntervalSeconds {
		maxIntervalSeconds = timeoutBound
	}
	if cfg.PollMinIntervalSeconds > maxIntervalSeconds {
		cfg.PollMinIntervalSeconds = maxIntervalSeconds
	}
	return cfg
}

func normalizeOpenAIImageBackendConfig(cfg OpenAIImageBackendConfig) OpenAIImageBackendConfig {
	return NormalizeOpenAIImageBackendConfig(cfg)
}

func MarshalOpenAIImageBackendConfig(cfg OpenAIImageBackendConfig) (string, error) {
	if err := ValidateOpenAIImageBackendTimezone(cfg.Timezone); err != nil {
		return "", err
	}
	data, err := json.Marshal(NormalizeOpenAIImageBackendConfig(cfg))
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func mustMarshalOpenAIImageBackendConfig(cfg OpenAIImageBackendConfig) string {
	encoded, err := MarshalOpenAIImageBackendConfig(cfg)
	if err != nil {
		return "{}"
	}
	return encoded
}

func getSettingValueWithFallback(ctx context.Context, repo SettingRepository, primaryKey string, fallbackKeys ...string) (string, error) {
	if repo == nil {
		return "", ErrSettingNotFound
	}
	value, err := repo.GetValue(ctx, primaryKey)
	if err == nil {
		return value, nil
	}
	if !errors.Is(err, ErrSettingNotFound) {
		return "", err
	}
	for _, key := range fallbackKeys {
		value, fallbackErr := repo.GetValue(ctx, key)
		if fallbackErr == nil {
			return value, nil
		}
		if !errors.Is(fallbackErr, ErrSettingNotFound) {
			return "", fallbackErr
		}
	}
	return "", nil
}

type fallbackJSONSetting[T any] struct {
	value                T
	loaded               bool
	skippedSemanticEmpty bool
}

func loadJSONSettingWithFallback[T any](ctx context.Context, repo SettingRepository, primaryKey string, fallbackKeys ...string) (fallbackJSONSetting[T], error) {
	return loadJSONSettingWithFallbackFunc[T](ctx, repo, nil, primaryKey, fallbackKeys...)
}

func loadJSONSettingWithFallbackFunc[T any](ctx context.Context, repo SettingRepository, isUsable func(T) bool, primaryKey string, fallbackKeys ...string) (fallbackJSONSetting[T], error) {
	var result fallbackJSONSetting[T]
	if repo == nil {
		return result, ErrSettingNotFound
	}
	keys := append([]string{primaryKey}, fallbackKeys...)
	for _, key := range keys {
		raw, err := repo.GetValue(ctx, key)
		if err != nil {
			if errors.Is(err, ErrSettingNotFound) {
				continue
			}
			return result, err
		}
		if strings.TrimSpace(raw) == "" {
			continue
		}

		var value T
		if err := json.Unmarshal([]byte(raw), &value); err != nil {
			continue
		}
		if isUsable != nil && !isUsable(value) {
			result.skippedSemanticEmpty = true
			continue
		}
		result.value = value
		result.loaded = true
		return result, nil
	}
	return result, nil
}
