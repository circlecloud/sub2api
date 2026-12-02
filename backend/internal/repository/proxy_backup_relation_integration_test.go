//go:build integration

package repository

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestProxyRepositoryBackupProxyManyToOne(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := newProxyRepositoryWithSQL(client, integrationDB)
	suffix := time.Now().UnixNano()
	createdIDs := make([]int64, 0, 6)
	t.Cleanup(func() {
		cleanupCtx := context.Background()
		for _, id := range createdIDs {
			_, _ = integrationDB.ExecContext(cleanupCtx, "DELETE FROM proxy_pool_members WHERE proxy_id = $1", id)
			_, _ = integrationDB.ExecContext(cleanupCtx, "UPDATE proxies SET backup_proxy_id = NULL WHERE id = $1", id)
		}
		for i := len(createdIDs) - 1; i >= 0; i-- {
			_, _ = integrationDB.ExecContext(cleanupCtx, "DELETE FROM proxies WHERE id = $1", createdIDs[i])
		}
	})

	createProxy := func(label string, backupProxyID *int64) *service.Proxy {
		t.Helper()
		fallbackMode := service.FallbackModeNone
		if backupProxyID != nil {
			fallbackMode = service.FallbackModeProxy
		}
		proxyIn := &service.Proxy{
			Name:           fmt.Sprintf("backup-relation-%s-%d", label, suffix),
			Protocol:       service.ProxyProtocolHTTP,
			Host:           "127.0.0.1",
			Port:           18080 + len(createdIDs),
			Status:         service.StatusActive,
			FallbackMode:   fallbackMode,
			BackupProxyID:  backupProxyID,
			ExpiryWarnDays: 7,
		}
		require.NoError(t, repo.Create(ctx, proxyIn))
		createdIDs = append(createdIDs, proxyIn.ID)
		return proxyIn
	}
	assertBackup := func(proxyID int64, want *int64) {
		t.Helper()
		got, err := repo.GetByID(ctx, proxyID)
		require.NoError(t, err)
		if want == nil {
			require.Nil(t, got.BackupProxyID)
			return
		}
		require.NotNil(t, got.BackupProxyID)
		require.Equal(t, *want, *got.BackupProxyID)
	}

	q := createProxy("q", nil)
	b := createProxy("b", &q.ID)
	p1 := createProxy("p1", &b.ID)
	p2 := createProxy("p2", &b.ID)

	// 多个源代理可以共享 B，且 B 自己指向 Q 的关系不受影响。
	assertBackup(p1.ID, &b.ID)
	assertBackup(p2.ID, &b.ID)
	assertBackup(b.ID, &q.ID)

	// 重复保存同一个 backup_proxy_id 只更新 P1 自身，不应触发 O2O 约束。
	require.NoError(t, repo.Update(ctx, p1))
	assertBackup(p1.ID, &b.ID)
	assertBackup(b.ID, &q.ID)

	// 清除 P1 的 backup 不得清除其他代理 R 指向 P1 的关系。
	r := createProxy("r", &p1.ID)
	p1.FallbackMode = service.FallbackModeNone
	p1.BackupProxyID = nil
	require.NoError(t, repo.Update(ctx, p1))
	assertBackup(p1.ID, nil)
	assertBackup(r.ID, &p1.ID)
	assertBackup(p2.ID, &b.ID)

	pool := &service.Proxy{
		Name:                     fmt.Sprintf("backup-relation-pool-%d", suffix),
		Protocol:                 service.ProxyProtocolPool,
		Status:                   service.StatusActive,
		FallbackMode:             service.FallbackModeProxy,
		BackupProxyID:            &b.ID,
		ExpiryWarnDays:           7,
		PoolStrategy:             service.PoolStrategyRoundRobin,
		PoolEngine:               service.PoolEngineNative,
		PoolHealthCheckURL:       "https://example.test/create-health",
		PoolCheckIntervalSeconds: 30,
		PoolFailThreshold:        2,
		PoolRecoverySeconds:      60,
		PoolSwitchOnStatus:       true,
		PoolSwitchStatusCodes:    []int{429},
	}
	initialMember := service.ProxyPoolMember{
		RawURL:        "socks5h://127.0.0.1:1080",
		NormalizedURL: "socks5h://127.0.0.1:1080",
		Scheme:        "socks5h",
		Name:          "initial",
		Status:        service.ProxyPoolMemberStatusActive,
		Enabled:       true,
		Weight:        1,
	}
	require.NoError(t, repo.CreateWithPoolMembers(ctx, pool, []service.ProxyPoolMember{initialMember}))
	createdIDs = append(createdIDs, pool.ID)

	pool.PoolStrategy = service.PoolStrategyRandom
	pool.PoolHealthCheckURL = "https://example.test/update-health"
	pool.PoolSwitchStatusCodes = []int{429, 503}
	updatedMember := initialMember
	updatedMember.Name = "updated"
	updatedMember.Priority = 7
	require.NoError(t, repo.UpdateWithPoolMembers(ctx, pool, []service.ProxyPoolMember{updatedMember}))

	updatedPool, err := repo.GetByID(ctx, pool.ID)
	require.NoError(t, err)
	require.NotNil(t, updatedPool.BackupProxyID)
	require.Equal(t, b.ID, *updatedPool.BackupProxyID)
	require.Equal(t, service.PoolStrategyRandom, updatedPool.PoolStrategy)
	require.Equal(t, "https://example.test/update-health", updatedPool.PoolHealthCheckURL)
	require.Equal(t, []int{429, 503}, updatedPool.PoolSwitchStatusCodes)

	var memberName string
	var memberPriority int
	require.NoError(t, integrationDB.QueryRowContext(ctx, `
		SELECT name, priority
		FROM proxy_pool_members
		WHERE proxy_id = $1 AND normalized_url = $2 AND deleted_at IS NULL
	`, pool.ID, updatedMember.NormalizedURL).Scan(&memberName, &memberPriority))
	require.Equal(t, "updated", memberName)
	require.Equal(t, 7, memberPriority)
}
