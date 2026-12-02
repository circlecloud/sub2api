//go:build integration

package repository

import (
	"database/sql"
	"encoding/json"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

type expiryAccountSnapshot struct {
	proxyID     sql.NullInt64
	originID    sql.NullInt64
	updatedAt   time.Time
	extra       string
	outboxCount int64
}

func (s *ProxyExpirySuite) accountExpirySnapshot(accountID int64) expiryAccountSnapshot {
	s.T().Helper()
	var snapshot expiryAccountSnapshot
	s.Require().NoError(scanSingleRow(s.ctx, s.tx, `
		SELECT proxy_id, proxy_fallback_origin_id, updated_at, extra::text
		FROM accounts WHERE id=$1`, []any{accountID},
		&snapshot.proxyID, &snapshot.originID, &snapshot.updatedAt, &snapshot.extra))
	s.Require().NoError(scanSingleRow(s.ctx, s.tx, `SELECT COUNT(*) FROM scheduler_outbox`, nil, &snapshot.outboxCount))
	return snapshot
}

func (s *ProxyExpirySuite) mkExpiryProbeAccount(proxyID int64) int64 {
	s.T().Helper()
	accountID := s.mkAccountWithProxy(proxyID)
	extra, err := json.Marshal(map[string]any{
		service.UpstreamBillingProbeEnabledExtraKey: true,
		service.UpstreamBillingProbeExtraKey: map[string]any{
			"status": service.UpstreamBillingProbeStatusOK,
		},
		"preserve": "account metadata",
	})
	s.Require().NoError(err)
	// A distinct timestamp detects an accidental UPDATE even within a transaction,
	// where NOW() otherwise equals the account creation timestamp.
	updatedAt := time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC)
	_, err = s.tx.ExecContext(s.ctx, `
		UPDATE accounts SET type=$2, extra=$3::jsonb, updated_at=$4 WHERE id=$1`,
		accountID, service.AccountTypeAPIKey, string(extra), updatedAt)
	s.Require().NoError(err)
	return accountID
}

func (s *ProxyExpirySuite) requireExpiryAccountUnchanged(accountID int64, before expiryAccountSnapshot) {
	s.T().Helper()
	after := s.accountExpirySnapshot(accountID)
	s.Equal(before.proxyID, after.proxyID, "zero-row expiry must preserve account binding")
	s.Equal(before.originID, after.originID, "zero-row expiry must preserve fallback origin")
	s.True(before.updatedAt.Equal(after.updatedAt), "zero-row expiry must preserve account updated_at")
	s.Equal(before.extra, after.extra, "zero-row expiry must preserve probe snapshot and all extra fields")
	s.Equal(before.outboxCount, after.outboxCount, "zero-row expiry must not publish account changes")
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
		})
	}
}

func (s *ProxyExpirySuite) TestSweep_ExpiryTimeBoundaryAndNullBackup() {
	for _, tc := range []struct {
		name  string
		delta time.Duration
	}{
		{"before expiry", -time.Microsecond},
		{"at expiry", 0},
		{"after expiry", time.Microsecond},
	} {
		s.Run(tc.name, func() {
			expiresAt := time.Now().UTC().Truncate(time.Microsecond)
			source := s.mkProxy("boundary-source", service.FallbackModeDirect, &expiresAt, nil)
			account := s.mkExpiryProbeAccount(source)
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
			if tc.delta < 0 {
				s.Empty(changed)
				s.Equal(service.StatusActive, got.Status)
				s.requireExpiryAccountUnchanged(account, before)
				return
			}
			s.Equal([]int64{account}, changed, "matching NULL backup IDs must allow expiry at the inclusive boundary")
			s.Equal(service.StatusExpired, got.Status)
			s.True(snapshot.UpdatedAt.Equal(got.UpdatedAt), "availability changes must preserve identity version")
			after := s.accountExpirySnapshot(account)
			s.False(after.proxyID.Valid)
			s.Equal(sql.NullInt64{Int64: source, Valid: true}, after.originID)
			s.False(before.updatedAt.Equal(after.updatedAt))
			var extra map[string]any
			s.Require().NoError(json.Unmarshal([]byte(after.extra), &extra))
			s.NotContains(extra, service.UpstreamBillingProbeExtraKey)
			s.Equal("account metadata", extra["preserve"])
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
