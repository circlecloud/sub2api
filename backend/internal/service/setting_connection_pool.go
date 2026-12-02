package service

import (
	"context"
	"errors"
	"time"
)

const (
	connectionPoolGroupSharingCacheTTL  = 60 * time.Second
	connectionPoolGroupSharingErrorTTL  = 5 * time.Second
	connectionPoolGroupSharingDBTimeout = 5 * time.Second
)

type cachedConnectionPoolGroupSharing struct {
	enabled   bool
	expiresAt int64
}

// IsConnectionPoolGroupSharingEnabled reads the current snapshot without waiting
// for storage. Expired snapshots trigger one background refresh per instance.
func (s *SettingService) IsConnectionPoolGroupSharingEnabled(ctx context.Context) bool {
	if s == nil || s.settingRepo == nil {
		return false
	}
	cached := s.connectionPoolGroupSharingCache.Load()
	if (cached == nil || time.Now().UnixNano() >= cached.expiresAt) && s.connectionPoolGroupSharingRefreshing.CompareAndSwap(false, true) {
		go func() {
			defer s.connectionPoolGroupSharingRefreshing.Store(false)
			s.connectionPoolGroupSharingSF.Do(SettingKeyConnectionPoolGroupSharingEnabled, func() (any, error) {
				s.refreshConnectionPoolGroupSharing(ctx)
				return nil, nil
			})
		}()
	}
	return cached != nil && cached.enabled
}

// WarmConnectionPoolGroupSharingEnabled loads the saved policy during startup.
// Both storage access and the caller's wait are bounded, including a shared refresh.
func (s *SettingService) WarmConnectionPoolGroupSharingEnabled(ctx context.Context) bool {
	if s == nil || s.settingRepo == nil {
		return false
	}
	if cached := s.connectionPoolGroupSharingCache.Load(); cached != nil && time.Now().UnixNano() < cached.expiresAt {
		return cached.enabled
	}
	warmCtx, cancel := context.WithTimeout(ctx, connectionPoolGroupSharingDBTimeout)
	defer cancel()
	result := s.connectionPoolGroupSharingSF.DoChan(SettingKeyConnectionPoolGroupSharingEnabled, func() (any, error) {
		s.refreshConnectionPoolGroupSharing(warmCtx)
		return nil, nil
	})
	select {
	case <-result:
	case <-warmCtx.Done():
	}
	cached := s.connectionPoolGroupSharingCache.Load()
	return cached != nil && cached.enabled
}

func (s *SettingService) refreshConnectionPoolGroupSharing(ctx context.Context) {
	previous := s.connectionPoolGroupSharingCache.Load()
	if previous != nil && time.Now().UnixNano() < previous.expiresAt {
		return
	}
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), connectionPoolGroupSharingDBTimeout)
	defer cancel()
	raw, err := s.settingRepo.GetValue(dbCtx, SettingKeyConnectionPoolGroupSharingEnabled)
	next := &cachedConnectionPoolGroupSharing{enabled: err == nil && raw == "true"}
	ttl := connectionPoolGroupSharingCacheTTL
	if err != nil && !errors.Is(err, ErrSettingNotFound) {
		ttl = connectionPoolGroupSharingErrorTTL
		next.enabled = previous != nil && previous.enabled
	}
	next.expiresAt = time.Now().Add(ttl).UnixNano()
	// A successful save publishes a new pointer. An older read must never replace it.
	s.connectionPoolGroupSharingCache.CompareAndSwap(previous, next)
}

// persistSystemSettings publishes only an explicitly written connection-pool
// policy, and serializes its writes so publication follows persistence order.
func (s *SettingService) persistSystemSettings(ctx context.Context, updates map[string]string) error {
	raw, written := updates[SettingKeyConnectionPoolGroupSharingEnabled]
	if !written {
		return s.settingRepo.SetMultiple(ctx, updates)
	}
	s.connectionPoolGroupSharingWriteMu.Lock()
	defer s.connectionPoolGroupSharingWriteMu.Unlock()
	if err := s.settingRepo.SetMultiple(ctx, updates); err != nil {
		return err
	}
	s.connectionPoolGroupSharingCache.Store(&cachedConnectionPoolGroupSharing{
		enabled:   raw == "true",
		expiresAt: time.Now().Add(connectionPoolGroupSharingCacheTTL).UnixNano(),
	})
	return nil
}
