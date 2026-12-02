package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type openAIImageBackendConfigRepoStub struct {
	values map[string]string
}

func newOpenAIImageBackendConfigRepoStub(values map[string]string) *openAIImageBackendConfigRepoStub {
	copied := make(map[string]string, len(values))
	for key, value := range values {
		copied[key] = value
	}
	return &openAIImageBackendConfigRepoStub{values: copied}
}

func (s *openAIImageBackendConfigRepoStub) Get(_ context.Context, key string) (*Setting, error) {
	value, ok := s.values[key]
	if !ok {
		return nil, ErrSettingNotFound
	}
	return &Setting{Key: key, Value: value}, nil
}

func (s *openAIImageBackendConfigRepoStub) GetValue(_ context.Context, key string) (string, error) {
	value, ok := s.values[key]
	if !ok {
		return "", ErrSettingNotFound
	}
	return value, nil
}

func (s *openAIImageBackendConfigRepoStub) Set(_ context.Context, key, value string) error {
	if s.values == nil {
		s.values = make(map[string]string)
	}
	s.values[key] = value
	return nil
}

func (s *openAIImageBackendConfigRepoStub) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	result := make(map[string]string, len(keys))
	for _, key := range keys {
		if value, ok := s.values[key]; ok {
			result[key] = value
		}
	}
	return result, nil
}

func (s *openAIImageBackendConfigRepoStub) SetMultiple(_ context.Context, settings map[string]string) error {
	if s.values == nil {
		s.values = make(map[string]string, len(settings))
	}
	for key, value := range settings {
		s.values[key] = value
	}
	return nil
}

func (s *openAIImageBackendConfigRepoStub) GetAll(_ context.Context) (map[string]string, error) {
	result := make(map[string]string, len(s.values))
	for key, value := range s.values {
		result[key] = value
	}
	return result, nil
}

func (s *openAIImageBackendConfigRepoStub) Delete(_ context.Context, key string) error {
	delete(s.values, key)
	return nil
}

func TestOpenAIImageBackendConfig_Timezone(t *testing.T) {
	for _, timezone := range []string{"", "  ", " America/New_York ", "Asia/Shanghai", "UTC"} {
		t.Run(timezone, func(t *testing.T) {
			repo := newOpenAIImageBackendConfigRepoStub(nil)
			svc := NewSettingService(repo, &config.Config{})
			got, err := svc.UpdateOpenAIWebBackendConfig(context.Background(), OpenAIImageBackendConfig{Timezone: timezone})
			require.NoError(t, err)
			want := strings.TrimSpace(timezone)
			if want == "" {
				want = "America/New_York"
			}
			require.Equal(t, want, got.Timezone)
			loaded, err := svc.GetOpenAIWebBackendConfig(context.Background())
			require.NoError(t, err)
			require.Equal(t, got, loaded)
		})
	}
	for _, timezone := range []string{"Local", " Local ", "Mars/Olympus", "+08:00"} {
		t.Run(timezone, func(t *testing.T) {
			repo := newOpenAIImageBackendConfigRepoStub(nil)
			svc := NewSettingService(repo, &config.Config{})
			_, err := svc.UpdateOpenAIImageBackendConfig(context.Background(), OpenAIImageBackendConfig{Timezone: timezone})
			require.Error(t, err)
			require.Empty(t, repo.values)
			_, err = MarshalOpenAIImageBackendConfig(OpenAIImageBackendConfig{Timezone: timezone})
			require.Error(t, err)
		})
	}
	for _, key := range []string{SettingKeyOpenAIWebBackendConfig, SettingKeyOpenAIImageBackendConfig} {
		repo := newOpenAIImageBackendConfigRepoStub(map[string]string{key: `{"timezone":"Asia/Tokyo"}`})
		svc := NewSettingService(repo, &config.Config{})
		got, err := svc.GetOpenAIWebBackendConfig(context.Background())
		require.NoError(t, err)
		require.Equal(t, "Asia/Tokyo", got.Timezone)
		require.Equal(t, 300, got.PollTimeoutSeconds)
	}
}

func TestOpenAIImageBackendConfig_DefaultsAndEmptyJSON(t *testing.T) {
	want := OpenAIImageBackendConfig{
		Timezone:               "America/New_York",
		PromptMaxLength:        1024,
		PollTimeoutSeconds:     300,
		PollMinIntervalSeconds: 10,
	}
	require.Equal(t, want, DefaultOpenAIImageBackendConfig())

	for _, tc := range []struct {
		name   string
		values map[string]string
	}{
		{name: "missing", values: map[string]string{}},
		{name: "blank", values: map[string]string{SettingKeyOpenAIImageBackendConfig: "   "}},
		{name: "empty json", values: map[string]string{SettingKeyOpenAIImageBackendConfig: `{}`}},
		{name: "malformed json", values: map[string]string{SettingKeyOpenAIImageBackendConfig: `{malformed`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := NewSettingService(newOpenAIImageBackendConfigRepoStub(tc.values), &config.Config{})
			got, err := svc.GetOpenAIImageBackendConfig(context.Background())
			require.NoError(t, err)
			require.Equal(t, want, got)
		})
	}
}

func TestOpenAIImageBackendConfig_NormalizePollSettings(t *testing.T) {
	cases := []struct {
		name string
		in   OpenAIImageBackendConfig
		want OpenAIImageBackendConfig
	}{
		{
			name: "non-positive values fall back to defaults",
			in: OpenAIImageBackendConfig{
				PromptMaxLength:        -1,
				PollTimeoutSeconds:     -1,
				PollMinIntervalSeconds: 0,
			},
			want: OpenAIImageBackendConfig{Timezone: "America/New_York", PromptMaxLength: 1024, PollTimeoutSeconds: 300, PollMinIntervalSeconds: 10},
		},
		{
			name: "poll interval stays below clamped timeout",
			in: OpenAIImageBackendConfig{
				PromptMaxLength:        2048,
				PollTimeoutSeconds:     1,
				PollMinIntervalSeconds: 99,
			},
			want: OpenAIImageBackendConfig{Timezone: "America/New_York", PromptMaxLength: 2048, PollTimeoutSeconds: 30, PollMinIntervalSeconds: 29},
		},
		{
			name: "safe values pass through",
			in: OpenAIImageBackendConfig{
				PromptMaxLength:        4096,
				PollTimeoutSeconds:     45,
				PollMinIntervalSeconds: 2,
			},
			want: OpenAIImageBackendConfig{Timezone: "America/New_York", PromptMaxLength: 4096, PollTimeoutSeconds: 45, PollMinIntervalSeconds: 2},
		},
		{
			name: "timeout clamps high",
			in: OpenAIImageBackendConfig{
				PromptMaxLength:        512,
				PollTimeoutSeconds:     999,
				PollMinIntervalSeconds: -3,
			},
			want: OpenAIImageBackendConfig{Timezone: "America/New_York", PromptMaxLength: 512, PollTimeoutSeconds: 600, PollMinIntervalSeconds: 10},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, NormalizeOpenAIImageBackendConfig(tc.in))
		})
	}
}

func TestOpenAIImageBackendConfig_UpdateRoundTrip(t *testing.T) {
	repo := newOpenAIImageBackendConfigRepoStub(nil)
	svc := NewSettingService(repo, &config.Config{})

	updated, err := svc.UpdateOpenAIWebBackendConfig(context.Background(), OpenAIImageBackendConfig{
		PromptMaxLength:        2048,
		PollTimeoutSeconds:     1,
		PollMinIntervalSeconds: 99,
	})
	require.NoError(t, err)
	require.Equal(t, OpenAIImageBackendConfig{Timezone: "America/New_York", PromptMaxLength: 2048, PollTimeoutSeconds: 30, PollMinIntervalSeconds: 29}, updated)

	storedRaw := repo.values[SettingKeyOpenAIWebBackendConfig]
	var stored OpenAIImageBackendConfig
	require.NoError(t, json.Unmarshal([]byte(storedRaw), &stored))
	require.Equal(t, updated, stored)
	require.NotContains(t, repo.values, SettingKeyOpenAIImageBackendConfig)

	loaded, err := svc.GetOpenAIWebBackendConfig(context.Background())
	require.NoError(t, err)
	require.Equal(t, updated, loaded)
}

func TestOpenAIImageBackendConfig_WebKeyTakesPrecedenceOverLegacyKey(t *testing.T) {
	repo := newOpenAIImageBackendConfigRepoStub(map[string]string{
		SettingKeyOpenAIWebBackendConfig:   `{"prompt_max_length":2048,"poll_timeout_seconds":45,"poll_min_interval_seconds":3}`,
		SettingKeyOpenAIImageBackendConfig: `{"prompt_max_length":1536,"poll_timeout_seconds":90,"poll_min_interval_seconds":5}`,
	})
	svc := NewSettingService(repo, &config.Config{})

	got, err := svc.GetOpenAIWebBackendConfig(context.Background())
	require.NoError(t, err)
	require.Equal(t, OpenAIImageBackendConfig{Timezone: "America/New_York", PromptMaxLength: 2048, PollTimeoutSeconds: 45, PollMinIntervalSeconds: 3}, got)
}

func TestOpenAIImageBackendConfig_FallsBackToLegacyKey(t *testing.T) {
	repo := newOpenAIImageBackendConfigRepoStub(map[string]string{
		SettingKeyOpenAIImageBackendConfig: `{"prompt_max_length":1536,"poll_timeout_seconds":90,"poll_min_interval_seconds":5}`,
	})
	svc := NewSettingService(repo, &config.Config{})

	got, err := svc.GetOpenAIWebBackendConfig(context.Background())
	require.NoError(t, err)
	require.Equal(t, OpenAIImageBackendConfig{Timezone: "America/New_York", PromptMaxLength: 1536, PollTimeoutSeconds: 90, PollMinIntervalSeconds: 5}, got)
}

func TestOpenAIImageBackendConfig_FallsBackWhenCanonicalEmptyOrInvalid(t *testing.T) {
	for _, tc := range []struct {
		name         string
		canonicalRaw string
	}{
		{name: "empty string", canonicalRaw: ""},
		{name: "blank string", canonicalRaw: " \n\t "},
		{name: "bad json", canonicalRaw: `{malformed`},
		{name: "empty json", canonicalRaw: `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := newOpenAIImageBackendConfigRepoStub(map[string]string{
				SettingKeyOpenAIWebBackendConfig:   tc.canonicalRaw,
				SettingKeyOpenAIImageBackendConfig: `{"prompt_max_length":1536,"poll_timeout_seconds":90,"poll_min_interval_seconds":5}`,
			})
			svc := NewSettingService(repo, &config.Config{})

			got, err := svc.GetOpenAIWebBackendConfig(context.Background())
			require.NoError(t, err)
			require.Equal(t, OpenAIImageBackendConfig{Timezone: "America/New_York", PromptMaxLength: 1536, PollTimeoutSeconds: 90, PollMinIntervalSeconds: 5}, got)
		})
	}
}

func TestSettingService_InitializeDefaultSettingsIncludesOpenAIImageBackendConfig(t *testing.T) {
	repo := newOpenAIImageBackendConfigRepoStub(nil)
	svc := NewSettingService(repo, &config.Config{})

	require.NoError(t, svc.InitializeDefaultSettings(context.Background()))
	require.JSONEq(t, `{"timezone":"America/New_York","prompt_max_length":1024,"poll_timeout_seconds":300,"poll_min_interval_seconds":10}`, repo.values[SettingKeyOpenAIWebBackendConfig])
	require.JSONEq(t, `{"timezone":"America/New_York","prompt_max_length":1024,"poll_timeout_seconds":300,"poll_min_interval_seconds":10}`, repo.values[SettingKeyOpenAIImageBackendConfig])
}
