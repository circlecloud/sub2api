package service

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type modelRouterBlockRepo struct {
	SettingRepository
	values map[string]string
	err    error
	calls  atomic.Int32
	read   func() (string, error)
}

func (r *modelRouterBlockRepo) GetValue(_ context.Context, key string) (string, error) {
	r.calls.Add(1)
	if r.read != nil {
		return r.read()
	}
	if r.err != nil {
		return "", r.err
	}
	value, exists := r.values[key]
	if !exists {
		return "", ErrSettingNotFound
	}
	return value, nil
}

func (r *modelRouterBlockRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	if len(keys) == 0 {
		return map[string]string{}, nil
	}
	if r.err != nil {
		return nil, r.err
	}
	values := make(map[string]string, len(keys))
	for _, key := range keys {
		if value, exists := r.values[key]; exists {
			values[key] = value
		}
	}
	return values, nil
}

func (r *modelRouterBlockRepo) GetAll(context.Context) (map[string]string, error) {
	return r.values, r.err
}
func (r *modelRouterBlockRepo) SetMultiple(_ context.Context, values map[string]string) error {
	if r.err != nil {
		return r.err
	}
	if r.values == nil {
		r.values = map[string]string{}
	}
	for key, value := range values {
		r.values[key] = value
	}
	return nil
}

func TestModelRouterBlockRepoGetMultiple(t *testing.T) {
	repoErr := errors.New("settings unavailable")
	for _, tc := range []struct {
		name   string
		keys   []string
		err    error
		values map[string]string
	}{
		{name: "selected_values", keys: []string{"stored", "empty", "missing"}, values: map[string]string{"stored": "value", "empty": ""}},
		{name: "missing_values", keys: []string{"missing"}, values: map[string]string{}},
		{name: "empty_keys", values: map[string]string{}},
		{name: "empty_keys_with_repository_error", err: repoErr, values: map[string]string{}},
		{name: "repository_error", keys: []string{"stored"}, err: repoErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &modelRouterBlockRepo{values: map[string]string{"stored": "value", "empty": "", "unrequested": "other"}, err: tc.err}
			values, err := repo.GetMultiple(context.Background(), tc.keys)
			if tc.err != nil && len(tc.keys) > 0 {
				require.ErrorIs(t, err, tc.err)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.values, values)
		})
	}
}

func expireRouterBlockCache(s *SettingService) {
	cached := s.modelRouterBlockCache.Load()
	s.modelRouterBlockCache.Store(&cachedModelRouterBlock{snapshot: cached.snapshot, expiresAt: time.Now().Add(-time.Second)})
}

func TestModelRouterBlockPersistenceAndSnapshot(t *testing.T) {
	ctx := context.Background()
	repo := &modelRouterBlockRepo{values: map[string]string{}}
	svc := NewSettingService(repo, &config.Config{})
	initial := svc.GetOpenAIModelRouterBlockSnapshot(ctx)
	require.False(t, initial.Matches("gpt-6-astra", "gpt-5.6-luna"))
	settings := &SystemSettings{OpenAIModelRouterBlock: routerBlockTestConfig()}
	require.NoError(t, svc.UpdateOpenAISettings(ctx, settings))
	snapshot := svc.GetOpenAIModelRouterBlockSnapshot(ctx)
	require.True(t, snapshot.Matches("gpt-6-astra", "gpt-5.6-luna"))
	require.False(t, initial.Matches("gpt-6-astra", "gpt-5.6-luna"))
	calls := repo.calls.Load()
	for i := 0; i < 100; i++ {
		require.Same(t, snapshot, svc.GetOpenAIModelRouterBlockSnapshot(ctx))
		require.True(t, snapshot.Matches("gpt-6-astra", "gpt-5.6-luna"))
	}
	require.Equal(t, calls, repo.calls.Load())
	var persisted OpenAIModelRouterBlockConfig
	require.NoError(t, json.Unmarshal([]byte(repo.values[SettingKeyOpenAIModelRouterBlock]), &persisted))
	require.Equal(t, settings.OpenAIModelRouterBlock, persisted)
	loaded, err := svc.GetAllSettings(ctx)
	require.NoError(t, err)
	require.Equal(t, persisted, loaded.OpenAIModelRouterBlock)
	var copied SystemSettings
	copyOpenAISettings(&copied, loaded)
	copied.OpenAIModelRouterBlock.Rules[0].ResponseModel = "mutated"
	require.Equal(t, "gpt-5.6-luna", loaded.OpenAIModelRouterBlock.Rules[0].ResponseModel)
	settings.OpenAIModelRouterBlock.Enabled = false
	require.NoError(t, svc.UpdateOpenAISettings(ctx, settings))
	require.False(t, svc.GetOpenAIModelRouterBlockSnapshot(ctx).Matches("gpt-6-astra", "gpt-5.6-luna"))
	require.True(t, snapshot.Matches("gpt-6-astra", "gpt-5.6-luna"))
	settings.OpenAIModelRouterBlock.Rules = []OpenAIModelRouterBlockRule{}
	require.NoError(t, svc.UpdateOpenAISettings(ctx, settings))
	require.JSONEq(t, `{"enabled":false,"rules":[]}`, repo.values[SettingKeyOpenAIModelRouterBlock])
}

func TestModelRouterCooldownSettingsReload(t *testing.T) {
	ctx := context.Background()
	repo := &modelRouterBlockRepo{values: map[string]string{}}
	svc := NewSettingService(repo, &config.Config{})
	settings := &SystemSettings{OpenAIModelRouterBlock: routerBlockTestConfig()}
	settings.OpenAIModelRouterBlock.Rules[0].CooldownMinutes = 25
	settings.OpenAIModelRouterBlock.Rules[1].CooldownMinutes = 37
	require.NoError(t, svc.UpdateOpenAISettings(ctx, settings))
	reopened := NewSettingService(repo, &config.Config{})
	loaded, err := reopened.GetAllSettings(ctx)
	require.NoError(t, err)
	require.Equal(t, settings.OpenAIModelRouterBlock, loaded.OpenAIModelRouterBlock)
	snapshot := reopened.GetOpenAIModelRouterBlockSnapshot(ctx)
	require.Equal(t, 25*time.Minute, snapshot.Check("gpt-6-astra", "gpt-5.6-luna", "", "").(*ModelRouterBlockedError).cooldown)
	settings.OpenAIModelRouterBlock.Rules[0].CooldownMinutes = 0
	require.NoError(t, reopened.UpdateOpenAISettings(ctx, settings))
	loaded, err = NewSettingService(repo, &config.Config{}).GetAllSettings(ctx)
	require.NoError(t, err)
	require.Zero(t, loaded.OpenAIModelRouterBlock.Rules[0].CooldownMinutes)
	require.Equal(t, 37, loaded.OpenAIModelRouterBlock.Rules[1].CooldownMinutes)
	require.Zero(t, reopened.GetOpenAIModelRouterBlockSnapshot(ctx).Check("gpt-6-astra", "gpt-5.6-luna", "", "").(*ModelRouterBlockedError).cooldown)
	require.Equal(t, 25*time.Minute, snapshot.Check("gpt-6-astra", "gpt-5.6-luna", "", "").(*ModelRouterBlockedError).cooldown)
}

func TestModelRouterBlockCacheRetainsLastValid(t *testing.T) {
	repo := &modelRouterBlockRepo{values: map[string]string{}}
	svc := NewSettingService(repo, &config.Config{})
	raw, err := json.Marshal(routerBlockTestConfig())
	require.NoError(t, err)
	repo.values[SettingKeyOpenAIModelRouterBlock] = string(raw)
	snapshot := svc.GetOpenAIModelRouterBlockSnapshot(context.Background())
	require.True(t, snapshot.Matches("gpt-6-astra", "gpt-5.6-luna"))
	for _, failure := range []string{"database", "json", "validation"} {
		expireRouterBlockCache(svc)
		repo.err = nil
		switch failure {
		case "database":
			repo.err = errors.New("unavailable")
		case "json":
			repo.values[SettingKeyOpenAIModelRouterBlock] = `{`
		case "validation":
			repo.values[SettingKeyOpenAIModelRouterBlock] = `{"enabled":true,"rules":[{"request_model":"a","response_model":" b"}]}`
		}
		require.Same(t, snapshot, svc.GetOpenAIModelRouterBlockSnapshot(context.Background()))
	}
	repo.err = nil
	loaded, err := svc.GetAllSettings(context.Background())
	require.NoError(t, err)
	require.Error(t, loaded.OpenAIModelRouterBlock.Validate())
	svc.refreshCachedSettings(loaded)
	require.Same(t, snapshot, svc.GetOpenAIModelRouterBlockSnapshot(context.Background()))
	require.Error(t, svc.UpdateOpenAISettings(context.Background(), loaded))
	expireRouterBlockCache(svc)
	repo.values[SettingKeyOpenAIModelRouterBlock] = `{"enabled":false,"rules":[]}`
	require.False(t, svc.GetOpenAIModelRouterBlockSnapshot(context.Background()).Matches("gpt-6-astra", "gpt-5.6-luna"))
}

func TestModelRouterBlockInitialFailure(t *testing.T) {
	svc := &SettingService{settingRepo: &modelRouterBlockRepo{err: errors.New("database unavailable")}}
	require.False(t, svc.GetOpenAIModelRouterBlockSnapshot(context.Background()).Matches("a", "b"))
	require.False(t, (*SettingService)(nil).GetOpenAIModelRouterBlockSnapshot(context.Background()).Matches("a", "b"))
}

func TestModelRouterBlockInFlightReadCannotOverwriteSave(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	repo := &modelRouterBlockRepo{read: func() (string, error) {
		close(started)
		<-release
		return `{"enabled":false,"rules":[]}`, nil
	}}
	svc := &SettingService{settingRepo: repo}
	result := make(chan *ModelRouterBlockSnapshot, 1)
	go func() { result <- svc.GetOpenAIModelRouterBlockSnapshot(context.Background()) }()
	<-started
	svc.refreshModelRouterBlockCache(routerBlockTestConfig())
	close(release)
	require.True(t, (<-result).Matches("gpt-6-astra", "gpt-5.6-luna"))
	require.True(t, svc.GetOpenAIModelRouterBlockSnapshot(context.Background()).Matches("gpt-6-astra", "gpt-5.6-luna"))
}

func TestModelRouterBlockConcurrentLoad(t *testing.T) {
	repo := &modelRouterBlockRepo{values: map[string]string{SettingKeyOpenAIModelRouterBlock: `{"enabled":true,"rules":[{"request_model":"a","response_model":"b"}]}`}}
	svc := &SettingService{settingRepo: repo}
	var wg sync.WaitGroup
	results := make(chan *ModelRouterBlockSnapshot, 32)
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); results <- svc.GetOpenAIModelRouterBlockSnapshot(context.Background()) }()
	}
	wg.Wait()
	close(results)
	for snapshot := range results {
		require.True(t, snapshot.Matches("a", "b"))
	}
	require.EqualValues(t, 1, repo.calls.Load())
}
