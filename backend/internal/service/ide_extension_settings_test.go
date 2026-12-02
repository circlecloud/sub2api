package service

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

type ideExtensionSettingRepo struct {
	mu             sync.Mutex
	values         map[string]string
	getValueCalls  int
	getValueErrors []error
	setErr         error
}

func newIDEExtensionSettingRepo(values map[string]string) *ideExtensionSettingRepo {
	if values == nil {
		values = make(map[string]string)
	}
	return &ideExtensionSettingRepo{values: values}
}

func (r *ideExtensionSettingRepo) Get(_ context.Context, key string) (*Setting, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	value, ok := r.values[key]
	if !ok {
		return nil, ErrSettingNotFound
	}
	return &Setting{Key: key, Value: value}, nil
}

func (r *ideExtensionSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.getValueCalls++
	if len(r.getValueErrors) > 0 {
		err := r.getValueErrors[0]
		r.getValueErrors = r.getValueErrors[1:]
		return "", err
	}
	value, ok := r.values[key]
	if !ok {
		return "", ErrSettingNotFound
	}
	return value, nil
}

func (r *ideExtensionSettingRepo) Set(_ context.Context, key, value string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.setErr != nil {
		return r.setErr
	}
	r.values[key] = value
	return nil
}

func (r *ideExtensionSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	result := make(map[string]string, len(keys))
	for _, key := range keys {
		if value, ok := r.values[key]; ok {
			result[key] = value
		}
	}
	return result, nil
}

func (r *ideExtensionSettingRepo) SetMultiple(_ context.Context, values map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.setErr != nil {
		return r.setErr
	}
	for key, value := range values {
		r.values[key] = value
	}
	return nil
}

func (r *ideExtensionSettingRepo) GetAll(_ context.Context) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	result := make(map[string]string, len(r.values))
	for key, value := range r.values {
		result[key] = value
	}
	return result, nil
}

func (r *ideExtensionSettingRepo) Delete(_ context.Context, key string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.values, key)
	return nil
}

func (r *ideExtensionSettingRepo) getCalls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.getValueCalls
}

func (r *ideExtensionSettingRepo) value(key string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.values[key]
}

func (r *ideExtensionSettingRepo) setSetError(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.setErr = err
}

func TestIDEExtensionEventUserAgentKeywords_Normalize(t *testing.T) {
	got := NormalizeIDEExtensionEventUserAgentKeywords([]string{" NarraFork ", "myIDE", "narrafork", "", " MYIDE "})
	require.Equal(t, []string{"NarraFork", "myIDE"}, got)
}

func TestIDEExtensionEventUserAgentAllowed(t *testing.T) {
	keywords := []string{"NarraFork", "myIDE"}
	require.True(t, IDEExtensionEventUserAgentAllowed("Mozilla/5.0 NarraFork-IDE", keywords))
	require.True(t, IDEExtensionEventUserAgentAllowed("myide extension", keywords))
	require.False(t, IDEExtensionEventUserAgentAllowed("plain browser", keywords))
	require.False(t, IDEExtensionEventUserAgentAllowed("NarraFork", nil))
}

func TestIDEExtensionEventUserAgentKeywords_DefaultAndRoundTrip(t *testing.T) {
	repo := newKiroTestSettingRepo()
	svc := newKiroTestSettingService(repo)
	ctx := context.Background()

	require.Equal(t, []string{"NarraFork"}, svc.GetIDEExtensionEventUserAgentKeywords(ctx))
	require.True(t, svc.ShouldSendIDEExtensionEvents(ctx, "narrafork-extension/1.0"))
	require.False(t, svc.ShouldSendIDEExtensionEvents(ctx, "plain browser"))

	updated, err := svc.UpdateIDEExtensionEventUserAgentKeywords(ctx, []string{" NarraFork ", "myIDE", "narrafork", ""})
	require.NoError(t, err)
	require.Equal(t, []string{"NarraFork", "myIDE"}, updated)

	var persisted []string
	require.NoError(t, json.Unmarshal([]byte(repo.data[SettingKeyIDEExtensionEventUserAgentKeywords]), &persisted))
	require.Equal(t, []string{"NarraFork", "myIDE"}, persisted)
	require.Equal(t, []string{"NarraFork", "myIDE"}, svc.GetIDEExtensionEventUserAgentKeywords(ctx))
	require.True(t, svc.ShouldSendIDEExtensionEvents(ctx, "client myide/2.0"))

	require.NoError(t, svc.UpdateIDEExtensionUpstreamEventsBlock(ctx, true))
	require.True(t, svc.IsIDEExtensionUpstreamEventsBlocked(ctx))
	// The switch only filters upstream lifecycle events; local IDE event
	// generation remains controlled by the User-Agent keyword policy.
	require.True(t, svc.ShouldSendIDEExtensionEvents(ctx, "client myide/2.0"))
}

func TestIDEExtensionEventUserAgentKeywords_RepeatedReadsUseCache(t *testing.T) {
	repo := newIDEExtensionSettingRepo(map[string]string{
		SettingKeyIDEExtensionEventUserAgentKeywords: `[" NarraFork ","myIDE","narrafork"]`,
	})
	svc := NewSettingService(repo, nil)
	ctx := context.Background()

	require.Equal(t, []string{"NarraFork", "myIDE"}, svc.GetIDEExtensionEventUserAgentKeywords(ctx))
	require.Equal(t, []string{"NarraFork", "myIDE"}, svc.GetIDEExtensionEventUserAgentKeywords(ctx))
	require.Equal(t, 1, repo.getCalls())
}

func TestIDEExtensionEventUserAgentKeywords_ConcurrentColdReadsUseSingleRepoQuery(t *testing.T) {
	repo := newIDEExtensionSettingRepo(map[string]string{
		SettingKeyIDEExtensionEventUserAgentKeywords: `["NarraFork","myIDE"]`,
	})
	svc := NewSettingService(repo, nil)
	ctx := context.Background()

	const workers = 64
	start := make(chan struct{})
	results := make([][]string, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(index int) {
			defer wg.Done()
			<-start
			results[index] = svc.GetIDEExtensionEventUserAgentKeywords(ctx)
		}(i)
	}
	close(start)
	wg.Wait()

	for _, result := range results {
		require.Equal(t, []string{"NarraFork", "myIDE"}, result)
	}
	require.Equal(t, 1, repo.getCalls())
}

func TestIDEExtensionEventUserAgentKeywords_DefaultFallbacksAreCached(t *testing.T) {
	tests := []struct {
		name   string
		values map[string]string
	}{
		{name: "setting not found", values: map[string]string{}},
		{name: "empty value", values: map[string]string{SettingKeyIDEExtensionEventUserAgentKeywords: " \t\n"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newIDEExtensionSettingRepo(tt.values)
			svc := NewSettingService(repo, nil)
			ctx := context.Background()

			require.Equal(t, []string{"NarraFork"}, svc.GetIDEExtensionEventUserAgentKeywords(ctx))
			require.Equal(t, []string{"NarraFork"}, svc.GetIDEExtensionEventUserAgentKeywords(ctx))
			require.Equal(t, 1, repo.getCalls())
		})
	}
}

func TestIDEExtensionEventUserAgentKeywords_InvalidJSONFallbackIsCached(t *testing.T) {
	repo := newIDEExtensionSettingRepo(map[string]string{
		SettingKeyIDEExtensionEventUserAgentKeywords: `{not-json}`,
	})
	svc := NewSettingService(repo, nil)
	ctx := context.Background()

	require.Equal(t, []string{"NarraFork"}, svc.GetIDEExtensionEventUserAgentKeywords(ctx))
	require.Equal(t, []string{"NarraFork"}, svc.GetIDEExtensionEventUserAgentKeywords(ctx))
	require.Equal(t, 1, repo.getCalls())
}

func TestIDEExtensionEventUserAgentKeywords_TransientErrorIsNotCached(t *testing.T) {
	repo := newIDEExtensionSettingRepo(map[string]string{
		SettingKeyIDEExtensionEventUserAgentKeywords: `["myIDE"]`,
	})
	repo.getValueErrors = []error{context.Canceled}
	svc := NewSettingService(repo, nil)
	ctx := context.Background()

	require.Equal(t, []string{"NarraFork"}, svc.GetIDEExtensionEventUserAgentKeywords(ctx))
	require.Equal(t, []string{"myIDE"}, svc.GetIDEExtensionEventUserAgentKeywords(ctx))
	require.Equal(t, []string{"myIDE"}, svc.GetIDEExtensionEventUserAgentKeywords(ctx))
	require.Equal(t, 2, repo.getCalls())
}

func TestIDEExtensionEventUserAgentKeywords_UpdateRefreshesCache(t *testing.T) {
	repo := newIDEExtensionSettingRepo(map[string]string{
		SettingKeyIDEExtensionEventUserAgentKeywords: `["oldIDE"]`,
	})
	svc := NewSettingService(repo, nil)
	ctx := context.Background()
	updates := 0
	svc.SetOnUpdateCallback(func() { updates++ })

	require.Equal(t, []string{"oldIDE"}, svc.GetIDEExtensionEventUserAgentKeywords(ctx))
	require.Equal(t, 1, repo.getCalls())

	updated, err := svc.UpdateIDEExtensionEventUserAgentKeywords(ctx, []string{" newIDE ", "NEWIDE", "otherIDE"})
	require.NoError(t, err)
	require.Equal(t, []string{"newIDE", "otherIDE"}, updated)
	require.Equal(t, `["newIDE","otherIDE"]`, repo.value(SettingKeyIDEExtensionEventUserAgentKeywords))
	require.Equal(t, 1, updates)

	updated[0] = "mutated"
	require.Equal(t, []string{"newIDE", "otherIDE"}, svc.GetIDEExtensionEventUserAgentKeywords(ctx))
	require.Equal(t, 1, repo.getCalls())
}

func TestIDEExtensionEventUserAgentKeywords_UpdateFailurePreservesCache(t *testing.T) {
	repo := newIDEExtensionSettingRepo(map[string]string{
		SettingKeyIDEExtensionEventUserAgentKeywords: `["oldIDE"]`,
	})
	svc := NewSettingService(repo, nil)
	ctx := context.Background()
	updates := 0
	svc.SetOnUpdateCallback(func() { updates++ })

	require.Equal(t, []string{"oldIDE"}, svc.GetIDEExtensionEventUserAgentKeywords(ctx))
	repo.setSetError(errors.New("temporary write failure"))

	updated, err := svc.UpdateIDEExtensionEventUserAgentKeywords(ctx, []string{"newIDE"})
	require.ErrorContains(t, err, "temporary write failure")
	require.Nil(t, updated)
	require.Equal(t, []string{"oldIDE"}, svc.GetIDEExtensionEventUserAgentKeywords(ctx))
	require.Equal(t, 1, repo.getCalls())
	require.Equal(t, 0, updates)
}

func TestIDEExtensionEventUserAgentKeywords_ReturnsCacheCopy(t *testing.T) {
	repo := newIDEExtensionSettingRepo(map[string]string{
		SettingKeyIDEExtensionEventUserAgentKeywords: `["NarraFork","myIDE"]`,
	})
	svc := NewSettingService(repo, nil)
	ctx := context.Background()

	keywords := svc.GetIDEExtensionEventUserAgentKeywords(ctx)
	keywords[0] = "mutated"
	keywords = append(keywords, "extra")

	require.Equal(t, []string{"NarraFork", "myIDE"}, svc.GetIDEExtensionEventUserAgentKeywords(ctx))
	require.Equal(t, 1, repo.getCalls())
}

func TestIDEExtensionEventUserAgentKeywords_NilRepositoryUsesDefault(t *testing.T) {
	svc := NewSettingService(nil, nil)
	require.Equal(t, []string{"NarraFork"}, svc.GetIDEExtensionEventUserAgentKeywords(context.Background()))
	require.Equal(t, []string{"NarraFork"}, svc.GetIDEExtensionEventUserAgentKeywords(context.Background()))
}
