//go:build integration

package repository

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

// Exercises the actual Ent and SQL proxy identity update paths.
// All addresses are inert: this test never makes a proxy/upstream request.
func TestProxyIdentityAvailabilityRecovery(t *testing.T) {
	ctx := t.Context()
	repo := newProxyRepositoryWithSQL(integrationEntClient, integrationDB)
	members := &proxyPoolMemberRepository{db: integrationDB}
	p := &service.Proxy{Name: "binding-recovery", Protocol: service.ProxyProtocolPool, Status: service.StatusActive}
	member := service.ProxyPoolMember{RawURL: "http://user:pass@route.invalid:8080", NormalizedURL: "http://user:pass@route.invalid:8080", Scheme: "http", Enabled: true, Status: service.ProxyPoolMemberStatusActive, Weight: 1}
	require.NoError(t, repo.CreateWithPoolMembers(ctx, p, []service.ProxyPoolMember{member}))
	t.Cleanup(func() {
		_, _ = integrationDB.ExecContext(context.Background(), "DELETE FROM proxies WHERE id=$1", p.ID)
	})
	load := func() (*service.Proxy, service.ProxyPoolMember) {
		t.Helper()
		current, err := repo.GetByID(ctx, p.ID)
		require.NoError(t, err)
		rows, err := members.ListMembersByProxyID(ctx, p.ID)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		return current, rows[0]
	}
	p, member = load()
	originalProxyAt, originalMemberAt := p.UpdatedAt, member.UpdatedAt
	assertIdentity := func() {
		t.Helper()
		current, m := load()
		require.True(t, originalProxyAt.Equal(current.UpdatedAt))
		require.True(t, originalMemberAt.Equal(m.UpdatedAt))
	}
	for _, status := range []string{service.StatusDisabled, service.StatusActive} {
		p.Status = status
		p.Name = "renamed-" + status
		p.PoolCheckIntervalSeconds++
		require.NoError(t, repo.UpdateWithPoolMembers(ctx, p, []service.ProxyPoolMember{member}))
		assertIdentity()
	}
	for _, enabled := range []bool{false, true} {
		member.Enabled = enabled
		member.Name = "renamed member"
		member.Weight++
		member.Priority++
		member.SortOrder++
		if enabled {
			member.Status = service.ProxyPoolMemberStatusActive
		} else {
			member.Status = service.StatusDisabled
		}
		require.NoError(t, members.ReplaceMembers(ctx, p.ID, []service.ProxyPoolMember{member}))
		available, err := members.ListAvailableMembers(ctx, p.ID, time.Now())
		require.NoError(t, err)
		if enabled {
			require.Len(t, available, 1)
		} else {
			require.Empty(t, available)
		}
		assertIdentity()
	}
	_, err := members.RecordProxyPoolMemberFailure(ctx, service.ProxyPoolMemberFailureInput{PoolID: p.ID, MemberID: member.ID, StatusCode: 503, Now: time.Now()})
	require.NoError(t, err)
	available, err := members.ListAvailableMembers(ctx, p.ID, time.Now())
	require.NoError(t, err)
	require.Empty(t, available)
	assertIdentity()
	require.NoError(t, members.RecordProxyPoolMemberSuccess(ctx, service.ProxyPoolMemberSuccessInput{PoolID: p.ID, MemberID: member.ID, Now: time.Now()}))
	assertIdentity()

}

func TestProxyIdentityConcurrentUpdates(t *testing.T) {
	ctx := t.Context()
	repo := newProxyRepositoryWithSQL(integrationEntClient, integrationDB)
	p := &service.Proxy{Name: "concurrent-identity", Protocol: "http", Host: "route.invalid", Port: 8080, Status: service.StatusActive}
	require.NoError(t, repo.Create(ctx, p))
	t.Cleanup(func() {
		_, _ = integrationDB.ExecContext(context.Background(), "DELETE FROM proxies WHERE id=$1", p.ID)
	})
	var wg sync.WaitGroup
	type result struct {
		version int64
		err     error
	}
	for _, identityChange := range []bool{true, false} {
		current, err := repo.GetByID(ctx, p.ID)
		require.NoError(t, err)
		results := make(chan result, 8)
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				edit := *current
				if identityChange {
					edit.Username = string(rune('a' + i))
				} else {
					edit.Name = string(rune('a' + i))
				}
				err := repo.Update(ctx, &edit)
				results <- result{edit.UpdatedAt.UnixMilli(), err}
			}(i)
		}
		wg.Wait()
		close(results)
		seen := map[int64]bool{}
		for got := range results {
			require.NoError(t, got.err)
			if identityChange {
				require.Greater(t, got.version, current.UpdatedAt.UnixMilli())
				require.False(t, seen[got.version], "serialized identity updates must have unique binding versions")
			} else {
				require.Equal(t, current.UpdatedAt.UnixMilli(), got.version)
			}
			seen[got.version] = true
		}
	}
}

func (s *ProxyRepoSuite) TestIdentityVersionPreservesAvailabilityAndAdvancesWithinTransaction() {
	now := time.Now()
	past := now.Add(-time.Hour)
	p := &service.Proxy{Name: "identity-version", Protocol: "http", Host: "route.invalid", Port: 8080, Status: service.StatusActive, ExpiresAt: &past}
	s.Require().NoError(s.repo.Create(s.ctx, p))
	var err error
	p, err = s.repo.GetByID(s.ctx, p.ID)
	s.Require().NoError(err)
	initial := p.UpdatedAt
	_, err = s.repo.sweepOneExpiredProxyOnExec(s.ctx, s.tx, *p, now, nil, false)
	s.Require().NoError(err)
	expired, err := s.repo.GetByID(s.ctx, p.ID)
	s.Require().NoError(err)
	s.Require().Equal(service.StatusExpired, expired.Status)
	s.Require().True(initial.Equal(expired.UpdatedAt))
	for _, status := range []string{service.StatusDisabled, service.StatusActive} {
		p.Name = "renamed"
		p.Status = status
		s.Require().NoError(s.repo.Update(s.ctx, p))
		s.Require().True(initial.Equal(p.UpdatedAt))
	}
	for _, mutate := range []func(){func() { p.Password = "secret" }, func() { p.Password = "" }, func() { p.Host = "other.invalid" }, func() { p.Port++ }, func() { p.Protocol = "socks5" }, func() { p.Username = "user" }} {
		before := p.UpdatedAt
		mutate()
		s.Require().NoError(s.repo.Update(s.ctx, p))
		s.Require().Greater(p.UpdatedAt.UnixMilli(), before.UnixMilli())
	}
}
