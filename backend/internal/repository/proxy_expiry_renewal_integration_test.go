//go:build integration

package repository

import (
	"github.com/Wei-Shaw/sub2api/internal/service"
	"time"
)

type expiryAccountSnapshot struct {
	proxyID     sql.NullInt64
	originID    sql.NullInt64
	updatedAt   time.Time
	extra       string
	outboxCount int64
}

// Reproduce the ordering deterministically without sleeps: scan snapshot,
// administrator edit, then the per-proxy transaction consuming that snapshot.
func (s *ProxyExpirySuite) TestSweep_SkipsChangedSnapshot() {
	for _, mode := range []string{service.FallbackModeDirect, service.FallbackModeNone} {
		s.Run(mode, func() {
			for _, edit := range []string{"renew", "change expired time", "clear expiry", "disable", "change mode", "change backup", "clear backup", "set backup"} {
				s.Run(edit, func() {
					now := time.Now().UTC().Truncate(time.Microsecond)
					past := now.Add(-time.Hour)
					future := now.Add(24 * time.Hour)
					backup := s.mkProxy("snapshot-backup", service.FallbackModeNone, &future, nil)
					source := s.mkProxy("snapshot-source", mode, &past, nil)
					if edit == "change backup" || edit == "clear backup" {
						_, err := s.tx.ExecContext(s.ctx, `UPDATE proxies SET fallback_mode='proxy', backup_proxy_id=$1 WHERE id=$2`, backup, source)
						s.Require().NoError(err)
					}
					snapshot, err := s.repo.GetByID(s.ctx, source)
					s.Require().NoError(err)
					target, change := service.ResolveProxyFallbackTarget(*snapshot, map[int64]service.Proxy{
						backup: {ID: backup, Status: service.StatusActive, ExpiresAt: &future},
					}, now)
					s.Equal(snapshot.FallbackMode != service.FallbackModeNone, change)
					updated := *snapshot
					switch edit {
					case "renew":
						updated.ExpiresAt = &future
					case "change expired time":
						stillExpired := now.Add(-30 * time.Minute)
						updated.ExpiresAt = &stillExpired
					case "clear expiry":
						updated.ExpiresAt = nil
					case "disable":
						updated.Status = service.StatusDisabled
					case "change mode":
						if mode == service.FallbackModeDirect {
							updated.FallbackMode = service.FallbackModeNone
						} else {
							updated.FallbackMode = service.FallbackModeDirect
						}
					case "change backup":
						otherBackup := s.mkProxy("replacement-backup", service.FallbackModeNone, &future, nil)
						updated.BackupProxyID = &otherBackup
					case "clear backup":
						updated.BackupProxyID = nil
					case "set backup":
						updated.BackupProxyID = &backup
					}
					s.Require().NoError(s.repo.Update(s.ctx, &updated))
					// Seed after the administrator edit so only the stale sweep can
					// invalidate this persisted, non-null API-key probe snapshot.
					account := s.mkExpiryProbeAccount(source)
					before := s.accountExpirySnapshot(account)
					s.Contains(before.extra, service.UpstreamBillingProbeExtraKey)
					changed, err := s.repo.sweepOneExpiredProxy(s.ctx, *snapshot, now, target, change)
					s.Require().NoError(err)
					s.Empty(changed)
					got, err := s.repo.GetByID(s.ctx, source)
					s.Require().NoError(err)
					s.Equal(updated.Status, got.Status)
					s.Equal(updated.ExpiresAt, got.ExpiresAt)
					s.Equal(updated.FallbackMode, got.FallbackMode)
					s.Equal(updated.BackupProxyID, got.BackupProxyID)
					s.requireExpiryAccountUnchanged(account, before)
				})
			}
			account := s.mkAccountWithProxy(source)
			snapshot, err := s.repo.GetByID(s.ctx, source)
			s.Require().NoError(err)
			s.Require().NotNil(snapshot.ExpiresAt)
			s.Require().Nil(snapshot.BackupProxyID)
			before := s.accountExpirySnapshot(account)
			now := snapshot.ExpiresAt.Add(tc.delta)
			changed, err := s.repo.sweepOneExpiredProxy(s.ctx, *snapshot, now, nil, true)
			s.Require().NoError(err)
			got, err := s.repo.GetByID(s.ctx, source)
			s.Require().NoError(err)
			s.Equal(updated.Status, got.Status)
			s.Equal(&source, s.accountProxyID(account))
			var origin *int64
			s.Require().NoError(scanSingleRow(s.ctx, s.tx, `SELECT proxy_fallback_origin_id FROM accounts WHERE id=$1`, []any{account}, &origin))
			s.Nil(origin)
			var eventsAfter int64
			s.Require().NoError(scanSingleRow(s.ctx, s.tx, `SELECT COUNT(*) FROM scheduler_outbox`, nil, &eventsAfter))
			s.Equal(eventsBefore, eventsAfter, "stale sweep must not publish account changes")
		})
	}
}

func (s *ProxyExpirySuite) TestSweep_ChangedModeIsUsedOnNextScan() {
	now := time.Now()
	past := now.Add(-time.Hour)
	source := s.mkProxy("mode-source", service.FallbackModeDirect, &past, nil)
	account := s.mkAccountWithProxy(source)
	snapshot, err := s.repo.GetByID(s.ctx, source)
	s.Require().NoError(err)
	updated := *snapshot
	updated.FallbackMode = service.FallbackModeNone
	s.Require().NoError(s.repo.Update(s.ctx, &updated))
	changed, err := s.repo.sweepOneExpiredProxy(s.ctx, *snapshot, now, nil, true)
	s.Require().NoError(err)
	s.Empty(changed)
	_, err = s.repo.SweepExpiredProxies(s.ctx, now)
	s.Require().NoError(err)
	got, err := s.repo.GetByID(s.ctx, source)
	s.Require().NoError(err)
	s.Equal(service.StatusExpired, got.Status)
	s.Equal(&source, s.accountProxyID(account), "new none policy must preserve account binding")
}
