//go:build unit

package service

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

// This repository stores synthetic settings in memory; no configuration or
// external service is loaded by these tests.
type connectionPoolSettingRepo struct {
	SettingRepository
	mu          sync.Mutex
	values      map[string]string
	readErr     error
	writeErr    error
	getAllErr   error
	reads       int
	readStarted chan struct{}
	readRelease <-chan struct{}
}

func (r *connectionPoolSettingRepo) GetValue(ctx context.Context, key string) (string, error) {
	r.mu.Lock()
	value, exists := r.values[key]
	var readErr error
	var started chan struct{}
	var release <-chan struct{}
	if key == SettingKeyConnectionPoolGroupSharingEnabled {
		r.reads++
		readErr, started, release = r.readErr, r.readStarted, r.readRelease
	}
	r.mu.Unlock()
	if started != nil {
		select {
		case started <- struct{}{}:
		default:
		}
	}
	if release != nil {
		select {
		case <-release:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if readErr != nil {
		return "", readErr
	}
	if !exists {
		return "", ErrSettingNotFound
	}
	return value, nil
}

func (r *connectionPoolSettingRepo) SetMultiple(_ context.Context, updates map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.writeErr != nil {
		return r.writeErr
	}
	if r.values == nil {
		r.values = make(map[string]string)
	}
	for key, value := range updates {
		r.values[key] = value
	}
	return nil
}

func (r *connectionPoolSettingRepo) GetAll(context.Context) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.getAllErr != nil {
		return nil, r.getAllErr
	}
	values := make(map[string]string, len(r.values))
	for key, value := range r.values {
		values[key] = value
	}
	return values, nil
}

func (r *connectionPoolSettingRepo) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	all, err := r.GetAll(ctx)
	if err != nil {
		return nil, err
	}
	values := make(map[string]string, len(keys))
	for _, key := range keys {
		if value, ok := all[key]; ok {
			values[key] = value
		}
	}
	return values, nil
}

func newConnectionPoolSettingService(values map[string]string) (*SettingService, *connectionPoolSettingRepo) {
	repo := &connectionPoolSettingRepo{values: values}
	return NewSettingService(repo, &config.Config{}), repo
}

func expireConnectionPoolSharingCache(s *SettingService) *cachedConnectionPoolGroupSharing {
	cached := *s.connectionPoolGroupSharingCache.Load()
	cached.expiresAt = time.Now().Add(-time.Second).UnixNano()
	s.connectionPoolGroupSharingCache.Store(&cached)
	return &cached
}

func waitConnectionPoolSharingRefresh(t *testing.T, s *SettingService, previous *cachedConnectionPoolGroupSharing) {
	t.Helper()
	require.Eventually(t, func() bool {
		return s.connectionPoolGroupSharingCache.Load() != previous && !s.connectionPoolGroupSharingRefreshing.Load()
	}, time.Second, time.Millisecond)
}

func TestConnectionPoolGroupSharingDefaultsAndWarm(t *testing.T) {
	for _, tc := range []struct {
		name   string
		values map[string]string
		want   bool
	}{
		{name: "missing"},
		{name: "disabled", values: map[string]string{SettingKeyConnectionPoolGroupSharingEnabled: "false"}},
		{name: "enabled", values: map[string]string{SettingKeyConnectionPoolGroupSharingEnabled: "true"}, want: true},
		{name: "invalid", values: map[string]string{SettingKeyConnectionPoolGroupSharingEnabled: "invalid"}},
		{name: "numeric", values: map[string]string{SettingKeyConnectionPoolGroupSharingEnabled: "1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, repo := newConnectionPoolSettingService(tc.values)
			settings, err := s.GetAllSettings(t.Context())
			require.NoError(t, err)
			require.Equal(t, tc.want, settings.ConnectionPoolGroupSharingEnabled)
			require.Equal(t, tc.want, s.WarmConnectionPoolGroupSharingEnabled(t.Context()))
			require.Equal(t, tc.want, s.IsConnectionPoolGroupSharingEnabled(t.Context()))
			require.Equal(t, 1, repo.reads)
			require.InDelta(t, float64(time.Now().Add(connectionPoolGroupSharingCacheTTL).UnixNano()), float64(s.connectionPoolGroupSharingCache.Load().expiresAt), float64(time.Second))
			cold := NewSettingService(repo, &config.Config{})
			require.Equal(t, tc.want, cold.WarmConnectionPoolGroupSharingEnabled(t.Context()))
		})
	}
	var absent *SettingService
	require.False(t, absent.IsConnectionPoolGroupSharingEnabled(t.Context()))
	require.False(t, absent.WarmConnectionPoolGroupSharingEnabled(t.Context()))
	require.False(t, (&SettingService{}).IsConnectionPoolGroupSharingEnabled(t.Context()))
	require.False(t, (&SettingService{}).WarmConnectionPoolGroupSharingEnabled(t.Context()))
}

func TestConnectionPoolGroupSharingInitializeDefault(t *testing.T) {
	s, repo := newConnectionPoolSettingService(nil)
	require.NoError(t, s.InitializeDefaultSettings(t.Context()))
	require.Equal(t, "false", repo.values[SettingKeyConnectionPoolGroupSharingEnabled])
}

func TestConnectionPoolGroupSharingSaveRoundTrip(t *testing.T) {
	for _, withAuthDefaults := range []bool{false, true} {
		t.Run(strconv.FormatBool(withAuthDefaults), func(t *testing.T) {
			s, repo := newConnectionPoolSettingService(nil)
			for _, enabled := range []bool{true, false} {
				settings := &SystemSettings{ConnectionPoolGroupSharingEnabled: enabled}
				var err error
				if withAuthDefaults {
					err = s.UpdateSettingsWithAuthSourceDefaults(t.Context(), settings, &AuthSourceDefaultSettings{})
				} else {
					err = s.UpdateSettings(t.Context(), settings)
				}
				require.NoError(t, err)
				require.Equal(t, strconv.FormatBool(enabled), repo.values[SettingKeyConnectionPoolGroupSharingEnabled])
				require.Equal(t, enabled, s.IsConnectionPoolGroupSharingEnabled(t.Context()))
				stored, err := s.GetAllSettings(t.Context())
				require.NoError(t, err)
				require.Equal(t, enabled, stored.ConnectionPoolGroupSharingEnabled)
				cold := NewSettingService(repo, &config.Config{})
				require.Equal(t, enabled, cold.WarmConnectionPoolGroupSharingEnabled(t.Context()))
			}
		})
	}
}

func TestConnectionPoolGroupSharingOmittedPreservesCache(t *testing.T) {
	for _, withAuthDefaults := range []bool{false, true} {
		for _, readFails := range []bool{false, true} {
			t.Run(strconv.FormatBool(withAuthDefaults)+"/read_error="+strconv.FormatBool(readFails), func(t *testing.T) {
				s, repo := newConnectionPoolSettingService(map[string]string{SettingKeyConnectionPoolGroupSharingEnabled: "true"})
				require.True(t, s.WarmConnectionPoolGroupSharingEnabled(t.Context()))
				before := s.connectionPoolGroupSharingCache.Load()
				if readFails {
					repo.getAllErr = errors.New("read unavailable")
				}
				omitted := OmittedSettingKeys{SettingKeyConnectionPoolGroupSharingEnabled: {}}
				var err error
				if withAuthDefaults {
					err = s.UpdateSettingsWithAuthSourceDefaultsOmitting(t.Context(), &SystemSettings{SiteName: "updated"}, &AuthSourceDefaultSettings{}, omitted)
				} else {
					err = s.UpdateSettingsOmitting(t.Context(), &SystemSettings{SiteName: "updated"}, omitted)
				}
				require.NoError(t, err)
				require.Equal(t, "true", repo.values[SettingKeyConnectionPoolGroupSharingEnabled])
				require.Same(t, before, s.connectionPoolGroupSharingCache.Load())
				require.True(t, s.IsConnectionPoolGroupSharingEnabled(t.Context()))
			})
		}
	}
	t.Run("unwarmed", func(t *testing.T) {
		s, _ := newConnectionPoolSettingService(map[string]string{SettingKeyConnectionPoolGroupSharingEnabled: "true"})
		require.NoError(t, s.UpdateSettingsOmitting(t.Context(), &SystemSettings{}, OmittedSettingKeys{SettingKeyConnectionPoolGroupSharingEnabled: {}}))
		require.Nil(t, s.connectionPoolGroupSharingCache.Load())
		require.True(t, s.WarmConnectionPoolGroupSharingEnabled(t.Context()))
	})
}

func TestConnectionPoolGroupSharingSaveFailureRetainsCache(t *testing.T) {
	s, repo := newConnectionPoolSettingService(map[string]string{SettingKeyConnectionPoolGroupSharingEnabled: "false"})
	require.False(t, s.WarmConnectionPoolGroupSharingEnabled(t.Context()))
	before := s.connectionPoolGroupSharingCache.Load()
	repo.writeErr = errors.New("write unavailable")
	err := s.UpdateSettings(t.Context(), &SystemSettings{ConnectionPoolGroupSharingEnabled: true})
	require.ErrorIs(t, err, repo.writeErr)
	require.Same(t, before, s.connectionPoolGroupSharingCache.Load())
	require.False(t, s.IsConnectionPoolGroupSharingEnabled(t.Context()))
	require.Equal(t, "false", repo.values[SettingKeyConnectionPoolGroupSharingEnabled])
}

func TestConnectionPoolGroupSharingFirstFailureRetries(t *testing.T) {
	s, repo := newConnectionPoolSettingService(map[string]string{SettingKeyConnectionPoolGroupSharingEnabled: "true"})
	repo.readErr = errors.New("read unavailable")
	require.False(t, s.WarmConnectionPoolGroupSharingEnabled(t.Context()))
	require.InDelta(t, float64(time.Now().Add(connectionPoolGroupSharingErrorTTL).UnixNano()), float64(s.connectionPoolGroupSharingCache.Load().expiresAt), float64(time.Second))
	repo.readErr = nil
	previous := expireConnectionPoolSharingCache(s)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.False(t, s.IsConnectionPoolGroupSharingEnabled(ctx))
	waitConnectionPoolSharingRefresh(t, s, previous)
	require.True(t, s.IsConnectionPoolGroupSharingEnabled(t.Context()))
	require.Equal(t, 2, repo.reads)
}

func TestConnectionPoolGroupSharingRefreshFailureRetainsLastSuccess(t *testing.T) {
	s, repo := newConnectionPoolSettingService(map[string]string{SettingKeyConnectionPoolGroupSharingEnabled: "true"})
	require.True(t, s.WarmConnectionPoolGroupSharingEnabled(t.Context()))
	repo.readErr = errors.New("read unavailable")
	previous := expireConnectionPoolSharingCache(s)
	require.True(t, s.IsConnectionPoolGroupSharingEnabled(t.Context()))
	waitConnectionPoolSharingRefresh(t, s, previous)
	require.True(t, s.IsConnectionPoolGroupSharingEnabled(t.Context()))
	require.InDelta(t, float64(time.Now().Add(connectionPoolGroupSharingErrorTTL).UnixNano()), float64(s.connectionPoolGroupSharingCache.Load().expiresAt), float64(time.Second))
	require.Equal(t, 2, repo.reads)
}

func TestConnectionPoolGroupSharingAsyncSingleflight(t *testing.T) {
	s, repo := newConnectionPoolSettingService(map[string]string{SettingKeyConnectionPoolGroupSharingEnabled: "true"})
	require.True(t, s.WarmConnectionPoolGroupSharingEnabled(t.Context()))
	release := make(chan struct{})
	repo.readStarted, repo.readRelease = make(chan struct{}, 1), release
	repo.values[SettingKeyConnectionPoolGroupSharingEnabled] = "false"
	previous := expireConnectionPoolSharingCache(s)
	require.True(t, s.IsConnectionPoolGroupSharingEnabled(t.Context()))
	select {
	case <-repo.readStarted:
	case <-time.After(time.Second):
		t.Fatal("background refresh did not start")
	}
	var readers sync.WaitGroup
	for range 20 {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for range 10 {
				if !s.IsConnectionPoolGroupSharingEnabled(t.Context()) {
					t.Error("blocked refresh changed the published snapshot")
				}
			}
		}()
	}
	readers.Wait()
	repo.mu.Lock()
	require.Equal(t, 2, repo.reads, "expired readers must share one storage access")
	repo.mu.Unlock()
	close(release)
	waitConnectionPoolSharingRefresh(t, s, previous)
	require.False(t, s.IsConnectionPoolGroupSharingEnabled(t.Context()))
}

func TestConnectionPoolGroupSharingInstancesConvergeAfterExpiry(t *testing.T) {
	first, repo := newConnectionPoolSettingService(map[string]string{SettingKeyConnectionPoolGroupSharingEnabled: "true"})
	second := NewSettingService(repo, &config.Config{})
	require.True(t, first.WarmConnectionPoolGroupSharingEnabled(t.Context()))
	require.True(t, second.WarmConnectionPoolGroupSharingEnabled(t.Context()))
	require.NoError(t, first.UpdateSettings(t.Context(), &SystemSettings{ConnectionPoolGroupSharingEnabled: false}))
	require.False(t, first.IsConnectionPoolGroupSharingEnabled(t.Context()))
	require.True(t, second.IsConnectionPoolGroupSharingEnabled(t.Context()))
	previous := expireConnectionPoolSharingCache(second)
	require.True(t, second.IsConnectionPoolGroupSharingEnabled(t.Context()))
	waitConnectionPoolSharingRefresh(t, second, previous)
	require.False(t, second.IsConnectionPoolGroupSharingEnabled(t.Context()))
}

func TestConnectionPoolGroupSharingStaleRefreshCannotOverrideSave(t *testing.T) {
	for _, staleReadError := range []bool{false, true} {
		t.Run(strconv.FormatBool(staleReadError), func(t *testing.T) {
			s, repo := newConnectionPoolSettingService(map[string]string{SettingKeyConnectionPoolGroupSharingEnabled: "false"})
			require.False(t, s.WarmConnectionPoolGroupSharingEnabled(t.Context()))
			release := make(chan struct{})
			repo.readStarted, repo.readRelease = make(chan struct{}, 1), release
			if staleReadError {
				repo.readErr = errors.New("stale read failed")
			}
			expireConnectionPoolSharingCache(s)
			require.False(t, s.IsConnectionPoolGroupSharingEnabled(t.Context()))
			select {
			case <-repo.readStarted:
			case <-time.After(time.Second):
				t.Fatal("background refresh did not start")
			}
			require.NoError(t, s.UpdateSettings(t.Context(), &SystemSettings{ConnectionPoolGroupSharingEnabled: true}))
			saved := s.connectionPoolGroupSharingCache.Load()
			require.True(t, s.IsConnectionPoolGroupSharingEnabled(t.Context()))
			close(release)
			require.Eventually(t, func() bool { return !s.connectionPoolGroupSharingRefreshing.Load() }, time.Second, time.Millisecond)
			require.Same(t, saved, s.connectionPoolGroupSharingCache.Load())
			require.True(t, s.IsConnectionPoolGroupSharingEnabled(t.Context()))
		})
	}
}

func TestConnectionPoolGroupSharingWarmHonorsCallerDeadline(t *testing.T) {
	s, repo := newConnectionPoolSettingService(map[string]string{SettingKeyConnectionPoolGroupSharingEnabled: "true"})
	release := make(chan struct{})
	repo.readStarted, repo.readRelease = make(chan struct{}, 1), release
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan bool, 1)
	go func() { result <- s.WarmConnectionPoolGroupSharingEnabled(ctx) }()
	select {
	case <-repo.readStarted:
	case <-time.After(time.Second):
		t.Fatal("warmup did not start")
	}
	cancel()
	select {
	case enabled := <-result:
		require.False(t, enabled)
	case <-time.After(time.Second):
		t.Fatal("warmup ignored caller cancellation")
	}
	close(release)
	s.connectionPoolGroupSharingSF.Do(SettingKeyConnectionPoolGroupSharingEnabled, func() (any, error) { return nil, nil })
	require.True(t, s.IsConnectionPoolGroupSharingEnabled(t.Context()))
}

func TestConnectionPoolGroupSharingConcurrentPublication(t *testing.T) {
	s, repo := newConnectionPoolSettingService(map[string]string{SettingKeyConnectionPoolGroupSharingEnabled: "false"})
	require.False(t, s.WarmConnectionPoolGroupSharingEnabled(t.Context()))
	var writers sync.WaitGroup
	for i := range 20 {
		writers.Add(1)
		go func() {
			defer writers.Done()
			for range 10 {
				err := s.persistSystemSettings(t.Context(), map[string]string{SettingKeyConnectionPoolGroupSharingEnabled: strconv.FormatBool(i%2 == 0)})
				if err != nil {
					t.Error(err)
				}
				s.IsConnectionPoolGroupSharingEnabled(t.Context())
			}
		}()
	}
	writers.Wait()
	require.Equal(t, repo.values[SettingKeyConnectionPoolGroupSharingEnabled] == "true", s.IsConnectionPoolGroupSharingEnabled(t.Context()))
}
