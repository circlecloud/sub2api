package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type openAIImageBackendModelMappingRepoStub struct {
	values map[string]string
}

func newOpenAIImageBackendModelMappingRepoStub() *openAIImageBackendModelMappingRepoStub {
	return &openAIImageBackendModelMappingRepoStub{values: make(map[string]string)}
}

func (s *openAIImageBackendModelMappingRepoStub) Get(_ context.Context, key string) (*Setting, error) {
	value, ok := s.values[key]
	if !ok {
		return nil, ErrSettingNotFound
	}
	return &Setting{Key: key, Value: value}, nil
}

func (s *openAIImageBackendModelMappingRepoStub) GetValue(_ context.Context, key string) (string, error) {
	value, ok := s.values[key]
	if !ok {
		return "", ErrSettingNotFound
	}
	return value, nil
}

func (s *openAIImageBackendModelMappingRepoStub) Set(_ context.Context, key, value string) error {
	s.values[key] = value
	return nil
}

func (s *openAIImageBackendModelMappingRepoStub) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	result := make(map[string]string, len(keys))
	for _, key := range keys {
		if value, ok := s.values[key]; ok {
			result[key] = value
		}
	}
	return result, nil
}

func (s *openAIImageBackendModelMappingRepoStub) SetMultiple(_ context.Context, settings map[string]string) error {
	for key, value := range settings {
		s.values[key] = value
	}
	return nil
}

func (s *openAIImageBackendModelMappingRepoStub) GetAll(_ context.Context) (map[string]string, error) {
	result := make(map[string]string, len(s.values))
	for key, value := range s.values {
		result[key] = value
	}
	return result, nil
}

func (s *openAIImageBackendModelMappingRepoStub) Delete(_ context.Context, key string) error {
	delete(s.values, key)
	return nil
}

func TestOpenAIImageBackendModelMapping_DefaultConfig(t *testing.T) {
	repo := newOpenAIImageBackendModelMappingRepoStub()
	svc := NewSettingService(repo, &config.Config{})

	defaults := DefaultOpenAIImageBackendModelMappingConfig()
	require.Equal(t, "auto", defaults.DefaultModel)
	require.NotNil(t, defaults.ModelMapping)
	require.Empty(t, defaults.ModelMapping)

	cfg, err := svc.GetOpenAIImageBackendModelMappingConfig(context.Background())
	require.NoError(t, err)
	require.Equal(t, defaults, cfg)

	resolved, err := svc.ResolveOpenAIImageBackendModel(context.Background(), "")
	require.NoError(t, err)
	require.Equal(t, "auto", resolved)
}

func TestOpenAIImageBackendModelMapping_ResolveEmptyTargetFallsBackToAuto(t *testing.T) {
	repo := newOpenAIImageBackendModelMappingRepoStub()
	repo.values[SettingKeyOpenAIWebBackendModelMapping] = `{"default_model":"gpt-4.1-mini","model_mapping":{"gpt-image-2":"   "}}`
	svc := NewSettingService(repo, &config.Config{})

	resolved, err := svc.ResolveOpenAIImageBackendModel(context.Background(), "gpt-image-2")
	require.NoError(t, err)
	require.Equal(t, "auto", resolved)
}

func TestOpenAIImageBackendModelMapping_WebKeyTakesPrecedenceOverLegacyKey(t *testing.T) {
	repo := newOpenAIImageBackendModelMappingRepoStub()
	repo.values[SettingKeyOpenAIWebBackendModelMapping] = `{"default_model":"web-default","model_mapping":{"gpt-image-2":"web-target"}}`
	repo.values[SettingKeyOpenAIImageBackendModelMapping] = `{"default_model":"legacy-default","model_mapping":{"gpt-image-2":"legacy-target"}}`
	svc := NewSettingService(repo, &config.Config{})

	cfg, err := svc.GetOpenAIWebBackendModelMappingConfig(context.Background())
	require.NoError(t, err)
	require.Equal(t, "web-default", cfg.DefaultModel)
	require.Equal(t, map[string]string{"gpt-image-2": "web-target"}, cfg.ModelMapping)

	resolved, err := svc.ResolveOpenAIWebBackendModel(context.Background(), "gpt-image-2")
	require.NoError(t, err)
	require.Equal(t, "web-target", resolved)
}

func TestOpenAIImageBackendModelMapping_FallsBackToLegacyKey(t *testing.T) {
	repo := newOpenAIImageBackendModelMappingRepoStub()
	repo.values[SettingKeyOpenAIImageBackendModelMapping] = `{"default_model":"legacy-default","model_mapping":{"gpt-image-2":"legacy-target"}}`
	svc := NewSettingService(repo, &config.Config{})

	cfg, err := svc.GetOpenAIWebBackendModelMappingConfig(context.Background())
	require.NoError(t, err)
	require.Equal(t, "legacy-default", cfg.DefaultModel)
	require.Equal(t, map[string]string{"gpt-image-2": "legacy-target"}, cfg.ModelMapping)
}

func TestOpenAIImageBackendModelMapping_FallsBackToLegacyConfigKey(t *testing.T) {
	repo := newOpenAIImageBackendModelMappingRepoStub()
	repo.values[SettingKeyOpenAIImageBackendModelMappingConfig] = `{"default_model":"legacy-config-default","model_mapping":{"gpt-image-2":"legacy-config-target"}}`
	svc := NewSettingService(repo, &config.Config{})

	cfg, err := svc.GetOpenAIWebBackendModelMappingConfig(context.Background())
	require.NoError(t, err)
	require.Equal(t, "legacy-config-default", cfg.DefaultModel)
	require.Equal(t, map[string]string{"gpt-image-2": "legacy-config-target"}, cfg.ModelMapping)
}

func TestOpenAIImageBackendModelMapping_FallsBackWhenCanonicalEmptyOrInvalid(t *testing.T) {
	for _, tc := range []struct {
		name         string
		canonicalRaw string
	}{
		{name: "empty string", canonicalRaw: ""},
		{name: "blank string", canonicalRaw: " \n\t "},
		{name: "bad json", canonicalRaw: `{malformed`},
		{name: "empty json", canonicalRaw: `{}`},
		{name: "blank default and empty mapping", canonicalRaw: `{"default_model":"   ","model_mapping":{}}`},
		{name: "auto default and normalized-empty mapping", canonicalRaw: `{"default_model":" auto ","model_mapping":{"   ":"gpt-5"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := newOpenAIImageBackendModelMappingRepoStub()
			repo.values[SettingKeyOpenAIWebBackendModelMapping] = tc.canonicalRaw
			repo.values[SettingKeyOpenAIImageBackendModelMapping] = `{"default_model":"legacy-default","model_mapping":{"gpt-image-2":"legacy-target"}}`
			svc := NewSettingService(repo, &config.Config{})

			cfg, err := svc.GetOpenAIWebBackendModelMappingConfig(context.Background())
			require.NoError(t, err)
			require.Equal(t, "legacy-default", cfg.DefaultModel)
			require.Equal(t, map[string]string{"gpt-image-2": "legacy-target"}, cfg.ModelMapping)
		})
	}
}

func TestOpenAIImageBackendModelMapping_FallsBackToLegacyConfigWhenLegacyInvalid(t *testing.T) {
	repo := newOpenAIImageBackendModelMappingRepoStub()
	repo.values[SettingKeyOpenAIWebBackendModelMapping] = `{"bad json"`
	repo.values[SettingKeyOpenAIImageBackendModelMapping] = `{malformed`
	repo.values[SettingKeyOpenAIImageBackendModelMappingConfig] = `{"default_model":"legacy-config-default","model_mapping":{"gpt-image-2":"legacy-config-target"}}`
	svc := NewSettingService(repo, &config.Config{})

	cfg, err := svc.GetOpenAIWebBackendModelMappingConfig(context.Background())
	require.NoError(t, err)
	require.Equal(t, "legacy-config-default", cfg.DefaultModel)
	require.Equal(t, map[string]string{"gpt-image-2": "legacy-config-target"}, cfg.ModelMapping)
}

func TestOpenAIImageBackendModelMapping_FallsBackToLegacyConfigWhenEarlierKeysSemanticEmpty(t *testing.T) {
	repo := newOpenAIImageBackendModelMappingRepoStub()
	repo.values[SettingKeyOpenAIWebBackendModelMapping] = `{}`
	repo.values[SettingKeyOpenAIImageBackendModelMapping] = `{"default_model":"auto","model_mapping":{}}`
	repo.values[SettingKeyOpenAIImageBackendModelMappingConfig] = `{"default_model":"legacy-config-default","model_mapping":{"gpt-image-2":"legacy-config-target"}}`
	svc := NewSettingService(repo, &config.Config{})

	cfg, err := svc.GetOpenAIWebBackendModelMappingConfig(context.Background())
	require.NoError(t, err)
	require.Equal(t, "legacy-config-default", cfg.DefaultModel)
	require.Equal(t, map[string]string{"gpt-image-2": "legacy-config-target"}, cfg.ModelMapping)
}

func TestOpenAIImageBackendModelMapping_SaveReadAndResolve(t *testing.T) {
	repo := newOpenAIImageBackendModelMappingRepoStub()
	svc := NewSettingService(repo, &config.Config{})

	updated, err := svc.UpdateOpenAIWebBackendModelMappingConfig(context.Background(), OpenAIImageBackendModelMappingConfig{
		DefaultModel: "  gpt-4.1-mini  ",
		ModelMapping: map[string]string{
			" gpt-image-2 ":     " gpt-5.4 ",
			" gpt-image-* ":     " auto ",
			" gpt-image-pro-* ": " gpt-5.5 ",
			"   ":               "ignored",
			"gpt-image-empty":   "   ",
		},
	})
	require.NoError(t, err)
	require.Equal(t, OpenAIImageBackendModelMappingConfig{
		DefaultModel: "gpt-4.1-mini",
		ModelMapping: map[string]string{
			"gpt-image-2":     "gpt-5.4",
			"gpt-image-*":     "auto",
			"gpt-image-pro-*": "gpt-5.5",
			"gpt-image-empty": "auto",
		},
	}, updated)

	storedRaw := repo.values[SettingKeyOpenAIWebBackendModelMapping]
	var stored OpenAIImageBackendModelMappingConfig
	require.NoError(t, json.Unmarshal([]byte(storedRaw), &stored))
	require.Equal(t, updated, stored)
	require.NotContains(t, repo.values, SettingKeyOpenAIImageBackendModelMapping)
	require.NotContains(t, repo.values, SettingKeyOpenAIImageBackendModelMappingConfig)

	loaded, err := svc.GetOpenAIWebBackendModelMappingConfig(context.Background())
	require.NoError(t, err)
	require.Equal(t, updated, loaded)

	resolved, err := svc.ResolveOpenAIImageBackendModel(context.Background(), "gpt-image-2")
	require.NoError(t, err)
	require.Equal(t, "gpt-5.4", resolved)

	resolved, err = svc.ResolveOpenAIImageBackendModel(context.Background(), "gpt-image-1.5")
	require.NoError(t, err)
	require.Equal(t, "auto", resolved)

	resolved, err = svc.ResolveOpenAIImageBackendModel(context.Background(), "gpt-image-pro-v2")
	require.NoError(t, err)
	require.Equal(t, "gpt-5.5", resolved)

	resolved, err = svc.ResolveOpenAIImageBackendModel(context.Background(), "gpt-image-empty")
	require.NoError(t, err)
	require.Equal(t, "auto", resolved)

	resolved, err = svc.ResolveOpenAIImageBackendModel(context.Background(), "dall-e-3")
	require.NoError(t, err)
	require.Equal(t, "gpt-4.1-mini", resolved)
}
