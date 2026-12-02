package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/stretchr/testify/require"
)

func TestProxyPoolAssignmentOrdinaryCandidatesKeepGeoSeparate(t *testing.T) {
	pool := &Proxy{ID: 22, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true}
	source := &proxyResolverCandidateSource{members: []ProxyPoolMember{{ID: 1, ProxyID: 22}}}
	geo := &adminAccountProxyPoolGeoCache{err: errors.New("geo unavailable")}
	s := NewProxyPoolAssignmentService(&proxyResolverMemberRepoStub{}, newAdminAccountProxyPoolCache()).WithCandidateSource(source).WithMemberGeoCache(geo)
	members, err := s.assignmentCandidates(t.Context(), pool, time.Now(), ProxyPoolAssignmentCandidateQuery{Limit: 1})
	require.NoError(t, err)
	require.Len(t, members, 1)
	require.Empty(t, members[0].ExitIP)
	require.Zero(t, geo.requestedPoolID)
}

func resolveProxyResolverURL(resolver *ProxyResolver, ctx context.Context, account *Account, targetURL string) (string, error) {
	resolved, err := resolver.Resolve(ctx, ResolveProxyInput{
		Proxy:      account.Proxy,
		Account:    account,
		AccountID:  account.ID,
		TargetURL:  targetURL,
		TargetHost: targetHostFromURL(targetURL),
	})
	if err != nil || resolved == nil || resolved.IsDirect {
		return "", err
	}
	return resolved.ProxyURL, nil
}

type proxyResolverMemberRepoStub struct {
	members      []ProxyPoolMember
	err          error
	failures     []ProxyPoolMemberFailureInput
	successes    []ProxyPoolMemberSuccessInput
	listCalls    int
	failureError error
	successError error
}

func (r *proxyResolverMemberRepoStub) ReplaceMembers(ctx context.Context, poolID int64, members []ProxyPoolMember) error {
	return nil
}

func (r *proxyResolverMemberRepoStub) ListAvailableMembers(ctx context.Context, poolID int64, now time.Time) ([]ProxyPoolMember, error) {
	r.listCalls++
	if r.err != nil {
		return nil, r.err
	}
	out := make([]ProxyPoolMember, 0, len(r.members))
	for _, member := range r.members {
		if member.ProxyID != poolID {
			continue
		}
		if !member.Enabled {
			continue
		}
		if member.Status != "" && member.Status != ProxyPoolMemberStatusActive {
			continue
		}
		if member.DisabledUntil != nil && member.DisabledUntil.After(now) {
			continue
		}
		out = append(out, member)
	}
	return out, nil
}

func (r *proxyResolverMemberRepoStub) ListMembersByProxyID(ctx context.Context, poolID int64) ([]ProxyPoolMember, error) {
	if r.err != nil {
		return nil, r.err
	}
	var members []ProxyPoolMember
	for _, member := range r.members {
		if member.ProxyID == poolID && member.DeletedAt == nil {
			members = append(members, member)
		}
	}
	return members, nil
}

func (r *proxyResolverMemberRepoStub) RecordProxyPoolMemberFailure(ctx context.Context, input ProxyPoolMemberFailureInput) (ProxyPoolMemberFailureResult, error) {
	if r.failureError != nil {
		return ProxyPoolMemberFailureResult{}, r.failureError
	}
	r.failures = append(r.failures, input)
	recoverySeconds := input.RecoverySeconds
	if recoverySeconds <= 0 {
		recoverySeconds = DefaultProxyPoolRecoverySeconds
	}
	now := input.Now
	if now.IsZero() {
		now = time.Now()
	}
	disabledUntil := now.Add(time.Duration(recoverySeconds) * time.Second)
	consecutiveFailures := 1
	for i := range r.members {
		if r.members[i].ProxyID == input.PoolID && r.members[i].ID == input.MemberID {
			if input.StatusCode == http.StatusTooManyRequests {
				r.members[i].ConsecutiveFailures++
			} else {
				r.members[i].ConsecutiveFailures = 0
			}
			consecutiveFailures = r.members[i].ConsecutiveFailures
			if input.StatusCode == http.StatusTooManyRequests && consecutiveFailures >= input.Threshold {
				minimumDisabledUntil := now.Add(24 * time.Hour)
				if minimumDisabledUntil.After(disabledUntil) {
					disabledUntil = minimumDisabledUntil
				}
			}
			r.members[i].DisabledUntil = &disabledUntil
			break
		}
	}
	return ProxyPoolMemberFailureResult{ConsecutiveFailures: consecutiveFailures, DisabledUntil: disabledUntil}, nil
}

func (r *proxyResolverMemberRepoStub) RecordProxyPoolMemberSuccess(ctx context.Context, input ProxyPoolMemberSuccessInput) error {
	if r.successError != nil {
		return r.successError
	}
	r.successes = append(r.successes, input)
	return nil
}

type proxyResolverCandidateSource struct {
	members   []ProxyPoolMember
	err       error
	failures  []ProxyPoolMemberFailureInput
	successes []ProxyPoolMemberSuccessInput
	queries   []ProxyPoolAssignmentCandidateQuery
}

type proxyResolverLogSink struct {
	events []*logger.LogEvent
}

func (s *proxyResolverLogSink) WriteLogEvent(event *logger.LogEvent) {
	if event == nil || event.Component != "service.proxy_pool" {
		return
	}
	s.events = append(s.events, event)
}

func (s *proxyResolverCandidateSource) ReadyMembers(ctx context.Context, proxy *Proxy, now time.Time) ([]ProxyPoolMember, error) {
	return s.AssignmentReadyMembers(ctx, proxy, now, ProxyPoolAssignmentCandidateQuery{})
}

func (s *proxyResolverCandidateSource) AssignmentReadyMembers(_ context.Context, proxy *Proxy, _ time.Time, query ProxyPoolAssignmentCandidateQuery) ([]ProxyPoolMember, error) {
	query.ExistingMemberIDs = append([]int64(nil), query.ExistingMemberIDs...)
	query.ExcludeMemberIDs = append([]int64(nil), query.ExcludeMemberIDs...)
	s.queries = append(s.queries, query)
	if s.err != nil {
		return nil, s.err
	}
	included := make(map[int64]struct{}, len(query.ExistingMemberIDs))
	for _, memberID := range query.ExistingMemberIDs {
		included[memberID] = struct{}{}
	}
	excluded := make(map[int64]struct{}, len(query.ExcludeMemberIDs))
	for _, memberID := range query.ExcludeMemberIDs {
		excluded[memberID] = struct{}{}
	}
	out := make([]ProxyPoolMember, 0, len(s.members))
	for _, member := range s.members {
		if member.ProxyID != proxy.ID {
			continue
		}
		if query.ExistingOnly {
			if _, ok := included[member.ID]; !ok {
				continue
			}
		}
		if _, skip := excluded[member.ID]; skip {
			continue
		}
		out = append(out, member)
		if query.Limit > 0 && len(out) >= query.Limit {
			break
		}
	}
	return out, nil
}

func (s *proxyResolverCandidateSource) ReportMemberFailure(poolID, memberID int64, disabledUntil time.Time) {
	s.failures = append(s.failures, ProxyPoolMemberFailureInput{PoolID: poolID, MemberID: memberID, Now: disabledUntil})
}

func (s *proxyResolverCandidateSource) ReportMemberSuccess(poolID, memberID int64) {
	s.successes = append(s.successes, ProxyPoolMemberSuccessInput{PoolID: poolID, MemberID: memberID})
}

func TestProxyResolverAccountAssignedProxyURLsFiltersUnavailableAndUnassignedMembers(t *testing.T) {
	now := time.Now()
	future := now.Add(time.Minute)
	members := []ProxyPoolMember{
		{ID: 1, ProxyID: 9, NormalizedURL: "http://assigned-ready.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 2, ProxyID: 9, NormalizedURL: "http://assigned-disabled.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: false},
		{ID: 3, ProxyID: 9, NormalizedURL: "http://assigned-cooldown.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true, DisabledUntil: &future},
		{ID: 4, ProxyID: 9, NormalizedURL: "http://unassigned-ready.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}
	cache := newAdminAccountProxyPoolCache()
	cache.members[[2]int64{9, 42}] = []int64{1, 2, 3}
	resolver := NewProxyResolverWithAssignmentCache(&adminAccountProxyPoolMemberRepo{members: members}, nil, cache)
	account := adminAccountProxyPoolAccount(42, 9, 3)

	proxyURLs, err := resolver.AccountAssignedProxyURLs(context.Background(), account)

	require.NoError(t, err)
	require.Equal(t, []string{"http://assigned-ready.example:8080"}, proxyURLs)
}

func TestProxyResolverAccountAssignedProxyURLsCandidateModeUsesReadyIntersection(t *testing.T) {
	members := []ProxyPoolMember{
		{ID: 1, ProxyID: 9, NormalizedURL: "http://candidate-not-ready.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 2, ProxyID: 9, NormalizedURL: "http://candidate-ready.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}
	cache := newAdminAccountProxyPoolCache()
	cache.members[[2]int64{9, 42}] = []int64{1, 2}
	candidates := &proxyResolverCandidateSource{members: []ProxyPoolMember{members[1]}}
	resolver := NewProxyResolverWithAssignmentCache(&adminAccountProxyPoolMemberRepo{members: members}, nil, cache).
		WithCandidateSource(candidates)
	account := adminAccountProxyPoolAccount(42, 9, 2)
	account.Proxy.PoolCandidateEnabled = true
	account.Proxy.PoolCandidateEnabledSet = true

	proxyURLs, err := resolver.AccountAssignedProxyURLs(context.Background(), account)

	require.NoError(t, err)
	require.Equal(t, []string{"http://candidate-ready.example:8080"}, proxyURLs)
	require.Len(t, candidates.queries, 1)
	require.Equal(t, []int64{1, 2}, candidates.queries[0].ExistingMemberIDs)
	require.Equal(t, 2, candidates.queries[0].Limit)
	require.Equal(t, 2, candidates.queries[0].Minimum)
	require.False(t, candidates.queries[0].AllowOnDemandProbe)
	require.True(t, candidates.queries[0].ExistingOnly)
}

func TestProxyResolverAccountAssignedProxyURLsCandidateModeReadsAssignedMemberPastOrdinaryWindow(t *testing.T) {
	const poolID int64 = 9
	const accountID int64 = 42
	members := make([]ProxyPoolMember, 0, proxyPoolAssignmentMaxScanBatchSize+1)
	for i := 0; i <= proxyPoolAssignmentMaxScanBatchSize; i++ {
		members = append(members, ProxyPoolMember{
			ID:            int64(i + 1),
			ProxyID:       poolID,
			NormalizedURL: fmt.Sprintf("http://candidate-%04d.example:8080", i+1),
			Scheme:        ProxyProtocolHTTP,
			Status:        ProxyPoolMemberStatusActive,
			Enabled:       true,
		})
	}
	assigned := members[len(members)-1]
	cache := newAdminAccountProxyPoolCache()
	cache.members[[2]int64{poolID, accountID}] = []int64{assigned.ID}
	candidates := &proxyResolverCandidateSource{members: members}
	resolver := NewProxyResolverWithAssignmentCache(&adminAccountProxyPoolMemberRepo{members: members}, nil, cache).
		WithCandidateSource(candidates)
	account := adminAccountProxyPoolAccount(accountID, poolID, 1)
	account.Proxy.PoolCandidateEnabled = true
	account.Proxy.PoolCandidateEnabledSet = true

	proxyURLs, err := resolver.AccountAssignedProxyURLs(context.Background(), account)

	require.NoError(t, err)
	require.Equal(t, []string{assigned.NormalizedURL}, proxyURLs)
	require.Len(t, candidates.queries, 1)
	require.Equal(t, []int64{assigned.ID}, candidates.queries[0].ExistingMemberIDs)
	require.Equal(t, 1, candidates.queries[0].Limit)
	require.True(t, candidates.queries[0].ExistingOnly)
}

func TestProxyResolverAccountAssignedProxyURLsCandidateModeReturnsOnlyAssignedHealthyMembers(t *testing.T) {
	now := time.Now()
	future := now.Add(time.Minute)
	members := []ProxyPoolMember{
		{ID: 1, ProxyID: 9, NormalizedURL: "http://assigned-ready.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 2, ProxyID: 9, NormalizedURL: "http://assigned-disabled.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: false},
		{ID: 3, ProxyID: 9, NormalizedURL: "http://assigned-cooldown.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true, DisabledUntil: &future},
		{ID: 4, ProxyID: 9, NormalizedURL: "http://unassigned-ready.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}
	cache := newAdminAccountProxyPoolCache()
	cache.members[[2]int64{9, 42}] = []int64{1, 2, 3}
	candidates := &proxyResolverCandidateSource{members: members}
	resolver := NewProxyResolverWithAssignmentCache(&adminAccountProxyPoolMemberRepo{members: members}, nil, cache).
		WithCandidateSource(candidates)
	account := adminAccountProxyPoolAccount(42, 9, 3)
	account.Proxy.PoolCandidateEnabled = true
	account.Proxy.PoolCandidateEnabledSet = true

	proxyURLs, err := resolver.AccountAssignedProxyURLs(context.Background(), account)

	require.NoError(t, err)
	require.Equal(t, []string{"http://assigned-ready.example:8080"}, proxyURLs)
}

func TestProxyResolverPlainProxyReturnsURL(t *testing.T) {
	t.Parallel()

	resolver := NewProxyResolver(nil)
	account := &Account{ID: 10, Proxy: &Proxy{ID: 1, Protocol: ProxyProtocolHTTP, Host: "127.0.0.1", Port: 8080}}

	proxyURL, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
	require.NoError(t, err)
	require.Equal(t, "http://127.0.0.1:8080", proxyURL)
}

func TestProxyResolverDirectReturnsEmpty(t *testing.T) {
	t.Parallel()

	resolver := NewProxyResolver(nil)
	account := &Account{ID: 10, Proxy: &Proxy{ID: 1, Protocol: ProxyProtocolDirect}}

	proxyURL, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
	require.NoError(t, err)
	require.Empty(t, proxyURL)
}

func TestProxyResolverUsesCandidateReadyMembersWhenEnabled(t *testing.T) {
	t.Parallel()

	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{{ID: 1, ProxyID: 9, NormalizedURL: "socks5://cold.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true}}}
	candidates := &proxyResolverCandidateSource{members: []ProxyPoolMember{{ID: 2, ProxyID: 9, NormalizedURL: "socks5://ready.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true}}}
	resolver := NewProxyResolver(repo).WithCandidateSource(candidates)
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount}}

	proxyURL, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")

	require.NoError(t, err)
	require.Equal(t, "socks5://ready.example:1080", proxyURL)
	require.Zero(t, repo.listCalls)
}

func TestProxyResolverCandidateExplicitlyDisabledFallsBackToAvailableMembers(t *testing.T) {
	t.Parallel()

	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{{ID: 1, ProxyID: 9, NormalizedURL: "socks5://available.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true}}}
	candidates := &proxyResolverCandidateSource{err: ErrNoProxyPoolMembersAvailable}
	resolver := NewProxyResolver(repo).WithCandidateSource(candidates)
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount, PoolCandidateEnabledSet: true}}

	proxyURL, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")

	require.NoError(t, err)
	require.Equal(t, "socks5://available.example:1080", proxyURL)
	require.Equal(t, 1, repo.listCalls)
	require.Empty(t, candidates.queries)
}

func TestProxyResolverCandidateEnabledNoReadyDoesNotUseLegacyMembers(t *testing.T) {
	t.Parallel()

	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{{ID: 1, ProxyID: 9, NormalizedURL: "socks5://available.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true}}}
	candidates := &proxyResolverCandidateSource{}
	resolver := NewProxyResolver(repo).WithCandidateSource(candidates)
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true}}

	proxyURL, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")

	require.ErrorIs(t, err, ErrNoProxyPoolMembersAvailable)
	require.Empty(t, proxyURL)
	require.Zero(t, repo.listCalls)
	require.Len(t, candidates.queries, 1)
}

func TestProxyResolverReportsFailureToCandidateSource(t *testing.T) {
	t.Parallel()

	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{{ID: 1, ProxyID: 9, NormalizedURL: "socks5://cold.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true}}}
	candidates := &proxyResolverCandidateSource{members: []ProxyPoolMember{{ID: 2, ProxyID: 9, NormalizedURL: "socks5://ready.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true}}}
	resolver := NewProxyResolver(repo).WithCandidateSource(candidates)
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount, PoolSwitchOnStatus: true, PoolFailThreshold: 2, PoolRecoverySeconds: 60}}

	_, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
	require.NoError(t, err)
	resolver.ReportUpstreamStatusForTargetAndRecordFailure(account, "https://api.openai.com/v1/responses", http.StatusTooManyRequests)

	require.Len(t, candidates.failures, 1)
	require.Equal(t, int64(2), candidates.failures[0].MemberID)
}

func TestProxyResolverCacheOnly429KeepsUpstreamObservationWithoutSyntheticCooldown(t *testing.T) {
	t.Parallel()

	cache := &proxyPoolMemberObservabilityCacheStub{}
	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{{ID: 1, ProxyID: 9, NormalizedURL: "socks5://ready.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true}}}
	resolver := NewProxyResolverWithObservabilityCache(repo, nil, nil, cache)
	t.Cleanup(resolver.Stop)
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount, PoolSwitchOnStatus: true, PoolAutoDisableOnFailure: false}}

	_, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
	require.NoError(t, err)
	resolver.ReportUpstreamStatusForTarget(account, "https://api.openai.com/v1/responses", http.StatusTooManyRequests)

	require.Eventually(t, func() bool { return len(cache.UpstreamWrites()) == 1 }, time.Second, time.Millisecond)
	write := cache.UpstreamWrites()[0]
	require.Equal(t, ProxyPoolMemberUpstreamRateLimited, write.state.Status)
	require.Equal(t, http.StatusTooManyRequests, write.state.StatusCode)
	require.Nil(t, write.state.DisabledUntil)
	require.Zero(t, write.state.RetryAfterSeconds)
	require.Equal(t, DefaultProxyPoolMemberUpstreamTTL, write.ttl)
	require.Empty(t, repo.failures)
}

func TestProxyResolverObservabilityWriteDoesNotBlockStatusReporting(t *testing.T) {
	t.Parallel()

	block := make(chan struct{})
	started := make(chan struct{}, 1)
	cache := &proxyPoolMemberObservabilityCacheStub{setStarted: started, setBlock: block}
	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{{ID: 1, ProxyID: 9, NormalizedURL: "socks5://ready.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true}}}
	resolver := NewProxyResolverWithObservabilityCache(repo, nil, nil, cache)
	t.Cleanup(resolver.Stop)
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount, PoolSwitchOnStatus: true}}

	_, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
	require.NoError(t, err)
	began := time.Now()
	resolver.ReportUpstreamStatusForTarget(account, "https://api.openai.com/v1/responses", http.StatusTooManyRequests)
	require.Less(t, time.Since(began), ProxyPoolMemberObservabilityOperationTimeout/2)
	require.Eventually(t, func() bool { return len(started) == 1 }, time.Second, time.Millisecond)
	close(block)
}

func TestProxyResolverObservabilityWriteDoesNotBlockSuccessRecording(t *testing.T) {
	t.Parallel()

	block := make(chan struct{})
	started := make(chan struct{}, 1)
	cache := &proxyPoolMemberObservabilityCacheStub{setStarted: started, setBlock: block}
	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{{ID: 1, ProxyID: 9, Status: ProxyPoolMemberStatusActive, Enabled: true}}}
	resolver := NewProxyResolverWithObservabilityCache(repo, nil, nil, cache)
	t.Cleanup(resolver.Stop)

	began := time.Now()
	resolver.recordProxyPoolMemberSuccess(context.Background(), 9, 1)
	require.Less(t, time.Since(began), ProxyPoolMemberObservabilityOperationTimeout/2)
	require.Len(t, repo.successes, 1)
	require.Eventually(t, func() bool { return len(started) == 1 }, time.Second, time.Millisecond)
	close(block)
}

func TestProxyResolverPoolStickyAccountSelectsStableMember(t *testing.T) {
	t.Parallel()

	resolver := NewProxyResolver(&proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 1, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 2, ProxyID: 9, NormalizedURL: "socks5://b.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}})
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount}}

	first, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
	require.NoError(t, err)
	resolver.ReportUpstreamStatusForTarget(account, "https://api.openai.com/v1/responses", http.StatusTooManyRequests)
	second, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
	require.NoError(t, err)
	require.Equal(t, first, second)
	require.Contains(t, []string{"socks5://a.example:1080", "socks5://b.example:1080"}, first)
}

func TestProxyResolverPoolSwitchOnStatusSelectsDifferentStickyMember(t *testing.T) {
	t.Parallel()

	resolver := NewProxyResolver(&proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 1, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 2, ProxyID: 9, NormalizedURL: "socks5://b.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}})
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount, PoolSwitchOnStatus: true}}

	first, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
	require.NoError(t, err)
	resolver.ReportUpstreamStatusForTarget(account, "https://api.openai.com/v1/responses", http.StatusTooManyRequests)
	second, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
	require.NoError(t, err)
	require.NotEqual(t, first, second)
	require.Contains(t, []string{"socks5://a.example:1080", "socks5://b.example:1080"}, second)
}

func TestProxyResolverPoolSwitchOnStatusIgnoresUnconfiguredStatus(t *testing.T) {
	t.Parallel()

	resolver := NewProxyResolver(&proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 1, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 2, ProxyID: 9, NormalizedURL: "socks5://b.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}})
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount, PoolSwitchOnStatus: true}}

	first, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
	require.NoError(t, err)
	resolver.ReportUpstreamStatusForTarget(account, "https://api.openai.com/v1/responses", http.StatusInternalServerError)
	second, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
	require.NoError(t, err)
	require.Equal(t, first, second)
}

func TestProxyResolverPoolSwitchCustomStatusSelectsDifferentStickyMember(t *testing.T) {
	t.Parallel()

	resolver := NewProxyResolver(&proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 1, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 2, ProxyID: 9, NormalizedURL: "socks5://b.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}})
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount, PoolSwitchOnStatus: true, PoolSwitchStatusCodes: []int{502}}}

	first, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
	require.NoError(t, err)
	resolver.ReportUpstreamStatusForTargetAndRecordFailure(account, "https://api.openai.com/v1/responses", http.StatusBadGateway)
	logs := resolver.Telemetry().Logs(9, 1)
	require.Len(t, logs, 1)
	require.Equal(t, ProxyPoolEventStatusSwitch, logs[0].EventType)
	second, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
	require.NoError(t, err)
	require.NotEqual(t, first, second)
	require.Contains(t, []string{"socks5://a.example:1080", "socks5://b.example:1080"}, second)
}

func TestProxyResolverPoolSwitchCustomStatusOverridesDefault429(t *testing.T) {
	t.Parallel()

	resolver := NewProxyResolver(&proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 1, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 2, ProxyID: 9, NormalizedURL: "socks5://b.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}})
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount, PoolSwitchOnStatus: true, PoolSwitchStatusCodes: []int{502}}}

	first, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
	require.NoError(t, err)
	resolver.ReportUpstreamStatusForTarget(account, "https://api.openai.com/v1/responses", http.StatusTooManyRequests)
	second, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
	require.NoError(t, err)
	require.Equal(t, first, second)
}

func TestProxyResolverPoolRoundRobinSelectsNextMember(t *testing.T) {
	t.Parallel()

	resolver := NewProxyResolver(&proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 1, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 2, ProxyID: 9, NormalizedURL: "socks5://b.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}})
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin}}

	first, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
	require.NoError(t, err)
	second, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
	require.NoError(t, err)
	require.Equal(t, "socks5://a.example:1080", first)
	require.Equal(t, "socks5://b.example:1080", second)
}

func TestProxyResolverPoolNoMembersReturnsError(t *testing.T) {
	t.Parallel()

	resolver := NewProxyResolver(&proxyResolverMemberRepoStub{})
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin}}

	proxyURL, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
	require.Empty(t, proxyURL)
	require.ErrorIs(t, err, ErrNoProxyPoolMembersAvailable)
}

func TestProxyResolverPoolRepositoryError(t *testing.T) {
	t.Parallel()

	repoErr := errors.New("repo failed")
	resolver := NewProxyResolver(&proxyResolverMemberRepoStub{err: repoErr})
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool}}

	_, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
	require.ErrorIs(t, err, repoErr)
}

func TestProxyResolverAutoDisableOnFailureRecordsFailureWhenEnabled(t *testing.T) {
	t.Parallel()

	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 7, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 8, ProxyID: 9, NormalizedURL: "socks5://b.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount, PoolSwitchOnStatus: true, PoolAutoDisableOnFailure: true, PoolFailThreshold: 3, PoolRecoverySeconds: 60}}

	_, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
	require.NoError(t, err)
	resolver.ReportUpstreamStatusForTarget(account, "https://api.openai.com/v1/responses", http.StatusTooManyRequests)

	require.Len(t, repo.failures, 1)
	require.Equal(t, int64(9), repo.failures[0].PoolID)
	require.NotZero(t, repo.failures[0].MemberID)
	require.Equal(t, http.StatusTooManyRequests, repo.failures[0].StatusCode)
	require.Equal(t, 3, repo.failures[0].Threshold)
	require.Equal(t, 60, repo.failures[0].RecoverySeconds)
}

func TestProxyResolverAutoDisableOnFailureDefaultDoesNotRecord(t *testing.T) {
	t.Parallel()

	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 7, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 8, ProxyID: 9, NormalizedURL: "socks5://b.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount, PoolSwitchOnStatus: true}}

	_, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
	require.NoError(t, err)
	resolver.ReportUpstreamStatusForTarget(account, "https://api.openai.com/v1/responses", http.StatusTooManyRequests)

	require.Empty(t, repo.failures)
}

func TestProxyResolverAssignmentCacheWithoutRequestLifecycleFallsBackToSelector(t *testing.T) {
	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 7, ProxyID: 9, NormalizedURL: "http://pool-a.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 8, ProxyID: 9, NormalizedURL: "http://pool-b.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolverWithAssignmentCache(repo, nil, newAdminAccountProxyPoolCache())
	account := adminAccountProxyPoolAccount(123, 9, 1)

	resolved, err := resolver.Resolve(context.Background(), ResolveProxyInput{
		Proxy:      account.Proxy,
		Account:    account,
		AccountID:  account.ID,
		TargetHost: "api.openai.com",
	})

	require.NoError(t, err)
	require.NotNil(t, resolved)
	require.False(t, resolved.assignment)
	require.NotNil(t, resolved.MemberID)
}

func TestProxyResolverPoolSwitchConsumesFailedSelectionWhenAutoDisableOff(t *testing.T) {
	t.Parallel()

	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 7, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 8, ProxyID: 9, NormalizedURL: "socks5://b.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount, PoolSwitchOnStatus: true}}

	first, err := resolver.Resolve(context.Background(), ResolveProxyInput{Proxy: account.Proxy, AccountID: account.ID, TargetHost: "api.openai.com"})
	require.NoError(t, err)
	resolver.ReportUpstreamStatusForTarget(account, "https://api.openai.com/v1/responses", http.StatusTooManyRequests)
	second, err := resolver.Resolve(context.Background(), ResolveProxyInput{Proxy: account.Proxy, AccountID: account.ID, TargetHost: "api.openai.com"})
	require.NoError(t, err)
	require.NotNil(t, first.MemberID)
	require.NotNil(t, second.MemberID)
	require.NotEqual(t, *first.MemberID, *second.MemberID)

	resolver.ReportAccountSuccess(context.Background(), account.ID)

	require.Empty(t, repo.failures)
	require.Len(t, repo.successes, 1)
	require.Equal(t, *second.MemberID, repo.successes[0].MemberID)
}

func TestProxyResolverAutoDisableOnFailureIgnoresNonSwitchStatus(t *testing.T) {
	t.Parallel()

	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 7, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 8, ProxyID: 9, NormalizedURL: "socks5://b.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount, PoolSwitchOnStatus: true, PoolAutoDisableOnFailure: true}}

	_, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
	require.NoError(t, err)
	resolver.ReportUpstreamStatusForTarget(account, "https://api.openai.com/v1/responses", http.StatusInternalServerError)

	require.Empty(t, repo.failures)
}

func TestProxyResolverSuccessPersistenceFailureKeepsCandidateIsolation(t *testing.T) {
	repo := &proxyResolverMemberRepoStub{successError: errors.New("health write failed")}
	resolver := NewProxyResolver(repo)
	candidates := NewProxyPoolCandidateService(&proxyPoolCandidateRepoStub{}, &proxyPoolCandidateProberStub{})
	resolver.candidates = candidates
	until := time.Now().Add(time.Hour)
	candidates.ReportMemberFailure(9, 7, until)
	resolver.recordProxyPoolMemberSuccess(t.Context(), 9, 7)
	require.Equal(t, until, candidates.stateFor(9).disabledUntil[7])
	require.Empty(t, repo.successes)
}

func TestProxyResolverReportAccountSuccessRecordsSuccess(t *testing.T) {
	t.Parallel()

	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 7, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount}}

	_, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
	require.NoError(t, err)
	resolver.ReportAccountSuccess(context.Background(), account.ID)

	require.Len(t, repo.successes, 1)
	require.Equal(t, int64(9), repo.successes[0].PoolID)
	require.Equal(t, int64(7), repo.successes[0].MemberID)
}

func TestProxyResolverReportAccountSuccessConsumesLastSelection(t *testing.T) {
	t.Parallel()

	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 7, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount}}

	_, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
	require.NoError(t, err)
	resolver.ReportAccountSuccess(context.Background(), account.ID)
	resolver.ReportAccountSuccess(context.Background(), account.ID)

	require.Len(t, repo.successes, 1)
}

func TestProxyResolverReportAccountSuccessConsumesSelectionsInOrder(t *testing.T) {
	t.Parallel()

	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 7, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 8, ProxyID: 9, NormalizedURL: "socks5://b.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin}}

	_, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
	require.NoError(t, err)
	_, err = resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
	require.NoError(t, err)
	resolver.ReportAccountSuccess(context.Background(), account.ID)
	resolver.ReportAccountSuccess(context.Background(), account.ID)

	require.Len(t, repo.successes, 2)
	require.Equal(t, int64(7), repo.successes[0].MemberID)
	require.Equal(t, int64(8), repo.successes[1].MemberID)
}

func TestProxyResolverFailureConsumesLastSelectionBeforeSuccess(t *testing.T) {
	t.Parallel()

	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 7, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 8, ProxyID: 9, NormalizedURL: "socks5://b.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount, PoolSwitchOnStatus: true, PoolAutoDisableOnFailure: true}}

	_, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
	require.NoError(t, err)
	resolver.ReportUpstreamStatusForTarget(account, "https://api.openai.com/v1/responses", http.StatusTooManyRequests)
	resolver.ReportAccountSuccess(context.Background(), account.ID)

	require.Len(t, repo.failures, 1)
	require.Empty(t, repo.successes)
}

func TestProxyResolverFailureSkipsSelectionsFromAnotherPool(t *testing.T) {
	t.Parallel()

	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 7, ProxyID: 9, NormalizedURL: "socks5://pool-a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 17, ProxyID: 19, NormalizedURL: "socks5://pool-b.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount, PoolSwitchOnStatus: true, PoolAutoDisableOnFailure: true}}
	otherPoolAccount := &Account{ID: 123, Proxy: &Proxy{ID: 19, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount}}

	_, err := resolveProxyResolverURL(resolver, context.Background(), otherPoolAccount, "https://api.openai.com/v1/responses")
	require.NoError(t, err)
	_, err = resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
	require.NoError(t, err)
	resolver.ReportUpstreamStatusForTarget(account, "https://api.openai.com/v1/responses", http.StatusTooManyRequests)

	require.Len(t, repo.failures, 1)
	require.Equal(t, int64(9), repo.failures[0].PoolID)
	require.Equal(t, int64(7), repo.failures[0].MemberID)
}

type proxyResolverStatusError struct{ statusCode int }

func (e proxyResolverStatusError) Error() string            { return http.StatusText(e.statusCode) }
func (e proxyResolverStatusError) ProxyPoolStatusCode() int { return e.statusCode }

type proxyResolverStatusHeaderError struct {
	statusCode int
	header     http.Header
}

func (e proxyResolverStatusHeaderError) Error() string                         { return http.StatusText(e.statusCode) }
func (e proxyResolverStatusHeaderError) ProxyPoolStatusCode() int              { return e.statusCode }
func (e proxyResolverStatusHeaderError) ProxyPoolResponseHeaders() http.Header { return e.header }
func (e proxyResolverStatusHeaderError) ProxyPoolRetryAfter() time.Duration {
	return retryAfterDurationFromHeader(e.header)
}

type proxyResolverNetworkError struct{}

func (e proxyResolverNetworkError) Error() string               { return "network failed" }
func (e proxyResolverNetworkError) ProxyPoolNetworkError() bool { return true }

type proxyResolverWrappedError struct {
	err error
}

func (e proxyResolverWrappedError) Error() string { return "wrapped: " + e.err.Error() }
func (e proxyResolverWrappedError) Unwrap() error { return e.err }

type proxyResolverMarkedNetworkError struct {
	err       error
	isNetwork bool
}

func (e proxyResolverMarkedNetworkError) Error() string               { return e.err.Error() }
func (e proxyResolverMarkedNetworkError) Unwrap() error               { return e.err }
func (e proxyResolverMarkedNetworkError) ProxyPoolNetworkError() bool { return e.isNetwork }

func TestProxyPoolNetworkErrorFromError(t *testing.T) {
	netErr := &net.DNSError{Err: "lookup failed", Name: "proxy.example.com"}
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "marked wrapped error", err: proxyResolverWrappedError{err: proxyResolverNetworkError{}}, want: true},
		{name: "wrapped net error", err: proxyResolverWrappedError{err: netErr}, want: true},
		{name: "marker overrides wrapped net error", err: proxyResolverMarkedNetworkError{err: netErr, isNetwork: false}, want: false},
		{name: "context canceled", err: context.Canceled, want: false},
		{name: "wrapped context canceled", err: proxyResolverWrappedError{err: context.Canceled}, want: false},
		{name: "context deadline exceeded", err: context.DeadlineExceeded, want: false},
		{name: "wrapped context deadline exceeded", err: proxyResolverWrappedError{err: context.DeadlineExceeded}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, proxyPoolNetworkErrorFromError(tt.err))
		})
	}
}

func TestProxyResolverRunWithProxyPoolFailoverRecordsFinalSwitchableError(t *testing.T) {
	t.Parallel()

	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 7, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 8, ProxyID: 9, NormalizedURL: "socks5://b.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin, PoolSwitchOnStatus: true, PoolFailThreshold: 2}}
	retryAfter := http.Header{"Retry-After": []string{"7"}}
	attempts := 0

	err := resolver.RunWithProxyPoolFailover(context.Background(), ProxyPoolFailoverInput{Account: account, TargetURL: "https://firefly.test/v2/3p-images/generate-async", Do: func(ctx context.Context) error {
		attempts++
		_, resolveErr := resolveProxyResolverURL(resolver, ctx, account, "https://firefly.test/v2/3p-images/generate-async")
		require.NoError(t, resolveErr)
		return proxyResolverStatusHeaderError{statusCode: http.StatusTooManyRequests, header: retryAfter}
	}})

	require.Error(t, err)
	require.Equal(t, 2, attempts)
	require.Len(t, repo.failures, 2)
	require.Equal(t, int64(7), repo.failures[0].MemberID)
	require.Equal(t, int64(8), repo.failures[1].MemberID)
	logs := resolver.Telemetry().Logs(account.Proxy.ID, 10)
	require.Len(t, logs, 2)
	require.Equal(t, http.StatusTooManyRequests, logs[0].StatusCode)
	require.Equal(t, http.StatusTooManyRequests, logs[1].StatusCode)
	require.Equal(t, "7", logs[1].RetryAfterRaw)
	require.Equal(t, 7, logs[1].RetryAfterSeconds)
}

func TestProxyResolverRunWithProxyPoolFailoverTracksInUseDuringAttempt(t *testing.T) {
	t.Parallel()

	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 7, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin}}
	selected := make(chan int64, 1)
	releaseAttempt := make(chan struct{})
	done := make(chan error, 1)

	go func() {
		done <- resolver.RunWithProxyPoolFailover(context.Background(), ProxyPoolFailoverInput{Account: account, TargetURL: "https://api.openai.com/v1/responses", Do: func(ctx context.Context) error {
			resolved, err := resolver.Resolve(ctx, ResolveProxyInput{Proxy: account.Proxy, AccountID: account.ID, TargetHost: "api.openai.com"})
			require.NoError(t, err)
			require.NotNil(t, resolved.MemberID)
			selected <- *resolved.MemberID
			<-releaseAttempt
			return nil
		}})
	}()

	memberID := <-selected
	require.Eventually(t, func() bool {
		return resolver.Telemetry().MemberRuntime(9, memberID).InUse == 1
	}, time.Second, 10*time.Millisecond)
	close(releaseAttempt)
	require.NoError(t, <-done)
	require.Equal(t, 0, resolver.Telemetry().MemberRuntime(9, memberID).InUse)
}

func TestProxyResolverRunWithProxyPoolFailoverRecordsTelemetryLogWithRetryAfterHeaders(t *testing.T) {
	t.Parallel()

	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 7, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 8, ProxyID: 9, NormalizedURL: "socks5://b.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin, PoolSwitchOnStatus: true, PoolFailThreshold: 2, PoolRecoverySeconds: 60}}
	targetURL := "https://api.openai.com/v1/responses"
	header := http.Header{"retry-after": []string{"45"}, "RateLimit-Remaining": []string{"0"}, "X-Ignored": []string{"secret"}}
	used := []string{}

	err := resolver.RunWithProxyPoolFailover(context.Background(), ProxyPoolFailoverInput{Account: account, TargetURL: targetURL, Do: func(ctx context.Context) error {
		proxyURL, err := resolveProxyResolverURL(resolver, ctx, account, targetURL)
		require.NoError(t, err)
		used = append(used, proxyURL)
		if len(used) == 1 {
			return &UpstreamFailoverError{StatusCode: http.StatusTooManyRequests, ResponseHeaders: header}
		}
		return nil
	}})

	require.NoError(t, err)
	logs := resolver.Telemetry().Logs(9, 10)
	require.Len(t, logs, 1)
	entry := logs[0]
	require.Equal(t, int64(9), entry.PoolID)
	require.Equal(t, int64(123), entry.AccountID)
	require.Equal(t, "https://api.openai.com", entry.TargetURL)
	require.Equal(t, "api.openai.com", entry.TargetHost)
	require.Equal(t, int64(7), entry.FromMemberID)
	require.Equal(t, http.StatusTooManyRequests, entry.StatusCode)
	require.Equal(t, "status", entry.Reason)
	require.Equal(t, "45", entry.RetryAfterRaw)
	require.Equal(t, 45, entry.RetryAfterSeconds)
	require.True(t, entry.DisabledUntil.After(time.Now().Add(44*time.Second)))
	require.Equal(t, map[string]string{"Retry-After": "45", "RateLimit-Remaining": "0"}, entry.ResponseHeaders)
}

func TestProxyResolverRunWithProxyPoolFailoverWritesServiceLogOnSwitch(t *testing.T) {
	require.NoError(t, logger.Init(logger.InitOptions{Level: "info", Format: "json", Output: logger.OutputOptions{ToStdout: false, ToFile: false}, Sampling: logger.SamplingOptions{Enabled: false}}))
	sink := &proxyResolverLogSink{}
	logger.SetSink(sink)
	t.Cleanup(func() { logger.SetSink(nil) })

	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 7, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 8, ProxyID: 9, NormalizedURL: "socks5://b.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin, PoolSwitchOnStatus: true, PoolFailThreshold: 3, PoolRecoverySeconds: 60}}
	used := []string{}

	err := resolver.RunWithProxyPoolFailover(context.Background(), ProxyPoolFailoverInput{Account: account, TargetURL: "https://firefly.test/v2/ims/token", Do: func(ctx context.Context) error {
		proxyURL, resolveErr := resolveProxyResolverURL(resolver, ctx, account, "https://firefly.test/v2/ims/token")
		require.NoError(t, resolveErr)
		used = append(used, proxyURL)
		if len(used) == 1 {
			return proxyResolverStatusError{statusCode: http.StatusTooManyRequests}
		}
		return nil
	}})

	require.NoError(t, err)
	require.Len(t, sink.events, 1)
	event := sink.events[0]
	require.Contains(t, event.Message, "代理池成员切换")
	require.Equal(t, "service.proxy_pool", event.Component)
	require.EqualValues(t, 9, event.Fields["pool_id"])
	require.EqualValues(t, 123, event.Fields["account_id"])
	require.EqualValues(t, 7, event.Fields["from_member_id"])
	require.EqualValues(t, 8, event.Fields["to_member_id"])
	require.EqualValues(t, http.StatusTooManyRequests, event.Fields["status_code"])
	require.Equal(t, "https://firefly.test", event.Fields["target_url"])

	logs := resolver.Telemetry().Logs(9, 10)
	require.Len(t, logs, 1)
	require.EqualValues(t, 7, logs[0].FromMemberID)
	require.EqualValues(t, 8, logs[0].ToMemberID)
	require.Equal(t, "https://firefly.test", logs[0].TargetURL)
}

func TestProxyResolverCompletesTelemetrySwitchLogToMemberOnNextResolve(t *testing.T) {
	t.Parallel()

	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 7, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 8, ProxyID: 9, NormalizedURL: "socks5://b.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin, PoolSwitchOnStatus: true, PoolFailThreshold: 2, PoolRecoverySeconds: 60}}
	targetURL := "https://api.openai.com/v1/responses"

	_, err := resolveProxyResolverURL(resolver, context.Background(), account, targetURL)
	require.NoError(t, err)
	resolver.ReportUpstreamErrorForTargetAndRecordFailure(account, targetURL, http.StatusTooManyRequests, &UpstreamFailoverError{StatusCode: http.StatusTooManyRequests, ResponseHeaders: http.Header{"Retry-After": []string{"5"}}})
	require.Equal(t, int64(0), resolver.Telemetry().Logs(9, 1)[0].ToMemberID)

	resolved, err := resolver.Resolve(context.Background(), ResolveProxyInput{Proxy: account.Proxy, AccountID: account.ID, TargetHost: "api.openai.com"})
	require.NoError(t, err)
	require.NotNil(t, resolved.MemberID)
	logs := resolver.Telemetry().Logs(9, 1)
	require.Len(t, logs, 1)
	require.Equal(t, *resolved.MemberID, logs[0].ToMemberID)
}

func TestProxyResolverResolveURLDoesNotHoldExplicitLease(t *testing.T) {
	t.Parallel()

	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 7, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin}}

	proxyURL, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
	require.NoError(t, err)
	require.Equal(t, "socks5://a.example:1080", proxyURL)
	require.Equal(t, 0, resolver.Telemetry().MemberRuntime(9, 7).InUse)
}

func TestProxyResolverUpstreamErrorsExposeProxyPoolResponseHeaders(t *testing.T) {
	t.Parallel()

	header := http.Header{"Retry-After": []string{"12"}}
	fireflyErr := fireFlyImageUpstreamError(http.StatusTooManyRequests, header, []byte(`{"error":"rate limited"}`))
	failoverErr := &UpstreamFailoverError{StatusCode: http.StatusTooManyRequests, ResponseHeaders: header}

	var fireflyHeaderErr proxyPoolResponseHeaderError = fireflyErr
	var failoverHeaderErr proxyPoolResponseHeaderError = failoverErr
	require.Equal(t, "12", fireflyHeaderErr.ProxyPoolResponseHeaders().Get("Retry-After"))
	require.Equal(t, "12", failoverHeaderErr.ProxyPoolResponseHeaders().Get("Retry-After"))
}

func TestProxyResolverRunWithProxyPoolFailoverRotatesMemberOnFireFlyRateLimit(t *testing.T) {
	t.Parallel()

	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 7, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 8, ProxyID: 9, NormalizedURL: "socks5://b.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin, PoolSwitchOnStatus: true, PoolFailThreshold: 2, PoolRecoverySeconds: 60}}
	targetURL := "https://firefly.test/v2/3p-images/generate-async"
	started := time.Now()
	used := []string{}

	err := resolver.RunWithProxyPoolFailover(context.Background(), ProxyPoolFailoverInput{Account: account, TargetURL: targetURL, Do: func(ctx context.Context) error {
		proxyURL, err := resolveProxyResolverURL(resolver, ctx, account, targetURL)
		require.NoError(t, err)
		used = append(used, proxyURL)
		if len(used) == 1 {
			return fireFlyImageUpstreamError(http.StatusTooManyRequests, http.Header{"Retry-After": []string{"120"}}, []byte(`{"error":{"type":"rate_limit_error","message":"rate limited"}}`))
		}
		return nil
	}})

	require.NoError(t, err)
	require.Equal(t, []string{"socks5://a.example:1080", "socks5://b.example:1080"}, used)
	require.Len(t, repo.failures, 1)
	require.Equal(t, int64(7), repo.failures[0].MemberID)
	require.Equal(t, http.StatusTooManyRequests, repo.failures[0].StatusCode)
	require.Equal(t, 120, repo.failures[0].RecoverySeconds)
	require.NotNil(t, repo.members[0].DisabledUntil)
	require.True(t, repo.members[0].DisabledUntil.After(started.Add(119*time.Second)), "disabled_until should honor Retry-After")
}

func TestProxyPoolErrorOnlyAssignedMembersExhausted(t *testing.T) {
	t.Parallel()

	infrastructureErr := errors.New("redis lock release failed")
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "direct", err: ErrProxyPoolAssignedMembersExhausted, want: true},
		{name: "ordinary wrapping", err: fmt.Errorf("resolve proxy: %w", ErrProxyPoolAssignedMembersExhausted), want: true},
		{name: "single element join", err: errors.Join(ErrProxyPoolAssignedMembersExhausted), want: true},
		{name: "wrapped single element join", err: fmt.Errorf("resolve proxy: %w", errors.Join(ErrProxyPoolAssignedMembersExhausted)), want: true},
		{name: "joined infrastructure error", err: errors.Join(ErrProxyPoolAssignedMembersExhausted, infrastructureErr), want: false},
		{name: "wrapped joined infrastructure error", err: fmt.Errorf("resolve proxy: %w", errors.Join(ErrProxyPoolAssignedMembersExhausted, infrastructureErr)), want: false},
		{name: "unrelated", err: infrastructureErr, want: false},
		{name: "nil", err: nil, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, proxyPoolErrorOnlyAssignedMembersExhausted(tt.err))
		})
	}
}

func TestProxyResolverRunWithProxyPoolFailoverReturnsInitialAssignmentExhaustion(t *testing.T) {
	t.Parallel()

	repo := &proxyResolverMemberRepoStub{}
	resolver := NewProxyResolverWithAssignmentCache(repo, nil, newAdminAccountProxyPoolCache())
	account := adminAccountProxyPoolAccount(123, 9, 1)
	account.Proxy.PoolSwitchOnStatus = true
	account.Proxy.PoolFailThreshold = 2
	ctx := context.WithValue(context.Background(), ctxkey.RequestID, "initial-assignment-exhaustion")
	attempts := 0

	err := resolver.RunWithProxyPoolFailover(ctx, ProxyPoolFailoverInput{
		Account:   account,
		TargetURL: "https://firefly.test/v2/storage/image",
		MaxTries:  2,
		Do: func(attemptCtx context.Context) error {
			attempts++
			_, resolveErr := resolveProxyResolverURL(resolver, attemptCtx, account, "https://firefly.test/v2/storage/image")
			return resolveErr
		},
	})

	require.Equal(t, ErrProxyPoolAssignedMembersExhausted, err)
	require.Equal(t, 1, attempts)
	require.Empty(t, repo.failures)
	require.Empty(t, resolver.Telemetry().Logs(account.Proxy.ID, 10))
}

func TestProxyResolverRunWithProxyPoolFailoverPreservesUpstreamErrorWhenAssignmentExhaustsDuringSwitch(t *testing.T) {
	t.Parallel()

	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 7, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolverWithAssignmentCache(repo, nil, newAdminAccountProxyPoolCache())
	account := adminAccountProxyPoolAccount(123, 9, 1)
	account.Proxy.PoolSwitchOnStatus = true
	account.Proxy.PoolFailThreshold = 2
	account.Proxy.PoolRecoverySeconds = 60
	targetURL := "https://firefly.test/v2/storage/image"
	ctx := context.WithValue(context.Background(), ctxkey.RequestID, "switch-assignment-exhaustion")
	upstreamErr := fireFlyImageUpstreamError(http.StatusTooManyRequests, nil, []byte(`{"error":{"message":"rate limited while uploading"}}`))
	attempts := 0

	err := resolver.RunWithProxyPoolFailover(ctx, ProxyPoolFailoverInput{
		Account:   account,
		TargetURL: targetURL,
		MaxTries:  2,
		Do: func(attemptCtx context.Context) error {
			attempts++
			_, resolveErr := resolveProxyResolverURL(resolver, attemptCtx, account, targetURL)
			if resolveErr != nil {
				return resolveErr
			}
			return upstreamErr
		},
	})

	require.Same(t, upstreamErr, err)
	require.Equal(t, 2, attempts)
	require.Len(t, repo.failures, 1)
	require.Equal(t, int64(7), repo.failures[0].MemberID)
	require.Equal(t, http.StatusTooManyRequests, repo.failures[0].StatusCode)
	logs := resolver.Telemetry().Logs(account.Proxy.ID, 10)
	require.Len(t, logs, 1, "assignment exhaustion must not be recorded as a synthetic member 503")
	require.Equal(t, http.StatusTooManyRequests, logs[0].StatusCode)
	require.NotContains(t, logs[0].Error, "PROXY_POOL_ASSIGNED_MEMBERS_EXHAUSTED")
}

func TestProxyResolverRunWithProxyPoolFailoverReturnsJoinedAssignmentInfrastructureErrorDuringSwitch(t *testing.T) {
	t.Parallel()

	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 7, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin, PoolSwitchOnStatus: true, PoolFailThreshold: 2, PoolRecoverySeconds: 60}}
	targetURL := "https://firefly.test/v2/storage/image"
	upstreamErr := fireFlyImageUpstreamError(http.StatusTooManyRequests, nil, []byte(`{"error":{"message":"rate limited while uploading"}}`))
	infrastructureErr := errors.New("redis lock release failed")
	joinedErr := errors.Join(ErrProxyPoolAssignedMembersExhausted, infrastructureErr)
	attempts := 0

	err := resolver.RunWithProxyPoolFailover(context.Background(), ProxyPoolFailoverInput{
		Account:   account,
		TargetURL: targetURL,
		MaxTries:  2,
		Do: func(attemptCtx context.Context) error {
			attempts++
			if attempts == 1 {
				_, resolveErr := resolveProxyResolverURL(resolver, attemptCtx, account, targetURL)
				require.NoError(t, resolveErr)
				return upstreamErr
			}
			return fmt.Errorf("resolve firefly proxy: %w", joinedErr)
		},
	})

	require.ErrorIs(t, err, ErrProxyPoolAssignedMembersExhausted)
	require.ErrorIs(t, err, infrastructureErr)
	require.NotSame(t, upstreamErr, err)
	require.Equal(t, 2, attempts)
	require.Len(t, repo.failures, 1)
	require.Len(t, resolver.Telemetry().Logs(account.Proxy.ID, 10), 1, "joined allocation errors must not create synthetic member telemetry")
}

func TestProxyResolverAssignmentFailoverReplacesFailedBindingFromGlobalReadyMembers(t *testing.T) {
	t.Parallel()

	members := []ProxyPoolMember{
		{ID: 7, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 8, ProxyID: 9, NormalizedURL: "socks5://b.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 9, ProxyID: 9, NormalizedURL: "socks5://c.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}
	repo := &proxyResolverMemberRepoStub{members: append([]ProxyPoolMember(nil), members...)}
	candidates := &proxyResolverCandidateSource{members: append([]ProxyPoolMember(nil), members...)}
	cache := newAdminAccountProxyPoolCache()
	resolver := NewProxyResolverWithAssignmentCache(repo, nil, cache).WithCandidateSource(candidates)
	account := adminAccountProxyPoolAccount(123, 9, 2)
	account.Proxy.PoolCandidateEnabled = true
	account.Proxy.PoolCandidateEnabledSet = true
	account.Proxy.PoolSwitchOnStatus = true
	account.Proxy.PoolFailThreshold = 2
	account.Proxy.PoolRecoverySeconds = 60
	targetURL := "https://firefly.test/v2/3p-images/generate-async"
	selected := make([]int64, 0, 2)
	ctx := context.WithValue(context.Background(), ctxkey.RequestID, "assignment-member-replacement")

	err := resolver.RunWithProxyPoolFailover(ctx, ProxyPoolFailoverInput{Account: account, TargetURL: targetURL, MaxTries: 2, Do: func(ctx context.Context) error {
		resolved, resolveErr := resolver.Resolve(ctx, ResolveProxyInput{Proxy: account.Proxy, Account: account, AccountID: account.ID, TargetURL: targetURL, TargetHost: targetHostFromURL(targetURL)})
		require.NoError(t, resolveErr)
		require.NotNil(t, resolved.MemberID)
		selected = append(selected, *resolved.MemberID)
		if len(selected) == 1 {
			return fireFlyImageUpstreamError(http.StatusTooManyRequests, nil, []byte(`{"error":{"type":"rate_limit_error","message":"rate limited"}}`))
		}
		return nil
	}})

	require.NoError(t, err)
	require.Len(t, selected, 2)
	require.NotEqual(t, selected[0], selected[1])
	bindings := cache.accountMembers(9, account.ID)
	require.Len(t, bindings, 2)
	require.NotContains(t, bindings, selected[0], "the failed IP must be replaced instead of retained for this request")
	require.Contains(t, bindings, selected[1])
	require.Len(t, repo.failures, 1)
	require.Equal(t, selected[0], repo.failures[0].MemberID)
}

func TestProxyResolverRunWithProxyPoolFailoverUsesRetryAfterFromFailoverHeaders(t *testing.T) {
	t.Parallel()

	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 7, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 8, ProxyID: 9, NormalizedURL: "socks5://b.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin, PoolSwitchOnStatus: true, PoolFailThreshold: 2, PoolRecoverySeconds: 60}}
	used := []string{}

	err := resolver.RunWithProxyPoolFailover(context.Background(), ProxyPoolFailoverInput{Account: account, TargetURL: "https://api.openai.com/v1/responses", Do: func(ctx context.Context) error {
		proxyURL, err := resolveProxyResolverURL(resolver, ctx, account, "https://api.openai.com/v1/responses")
		require.NoError(t, err)
		used = append(used, proxyURL)
		if len(used) == 1 {
			return &UpstreamFailoverError{StatusCode: http.StatusTooManyRequests, ResponseHeaders: http.Header{"Retry-After": []string{"45"}}}
		}
		return nil
	}})

	require.NoError(t, err)
	require.Equal(t, []string{"socks5://a.example:1080", "socks5://b.example:1080"}, used)
	require.Len(t, repo.failures, 1)
	require.Equal(t, 60, repo.failures[0].RecoverySeconds, "persistence must retain max(config recovery, Retry-After)")
}

func TestProxyResolverRunWithProxyPoolFailoverSwitchesConfiguredStatusAcrossDistinctMembers(t *testing.T) {
	t.Parallel()

	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 7, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 8, ProxyID: 9, NormalizedURL: "socks5://b.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin, PoolSwitchOnStatus: true, PoolFailThreshold: 2, PoolRecoverySeconds: 60}}
	used := []string{}

	err := resolver.RunWithProxyPoolFailover(context.Background(), ProxyPoolFailoverInput{Account: account, TargetURL: "https://api.openai.com/v1/responses", Do: func(ctx context.Context) error {
		proxyURL, err := resolveProxyResolverURL(resolver, ctx, account, "https://api.openai.com/v1/responses")
		require.NoError(t, err)
		used = append(used, proxyURL)
		if len(used) == 1 {
			return proxyResolverStatusError{statusCode: http.StatusTooManyRequests}
		}
		return nil
	}})

	require.NoError(t, err)
	require.Equal(t, []string{"socks5://a.example:1080", "socks5://b.example:1080"}, used)
	require.Len(t, repo.failures, 1)
	require.Equal(t, int64(7), repo.failures[0].MemberID)
	require.Equal(t, 2, repo.failures[0].Threshold)
	require.Equal(t, 60, repo.failures[0].RecoverySeconds)
}

func TestProxyResolverRunWithProxyPoolFailoverAttributesFailureToAttemptContext(t *testing.T) {
	t.Parallel()

	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 7, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 8, ProxyID: 9, NormalizedURL: "socks5://b.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin, PoolSwitchOnStatus: true, PoolFailThreshold: 2, PoolRecoverySeconds: 60}}
	attempts := 0

	err := resolver.RunWithProxyPoolFailover(context.Background(), ProxyPoolFailoverInput{Account: account, TargetURL: "https://api.openai.com/v1/responses", Do: func(ctx context.Context) error {
		attempts++
		_, resolveErr := resolveProxyResolverURL(resolver, ctx, account, "https://api.openai.com/v1/responses")
		require.NoError(t, resolveErr)
		if attempts == 1 {
			_, unrelatedErr := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
			require.NoError(t, unrelatedErr)
			return proxyResolverStatusError{statusCode: http.StatusTooManyRequests}
		}
		return nil
	}})

	require.NoError(t, err)
	require.Len(t, repo.failures, 1)
	require.Equal(t, int64(7), repo.failures[0].MemberID)
}

func TestProxyResolverRunWithProxyPoolFailoverDoesNotSwitchUnconfiguredStatus(t *testing.T) {
	t.Parallel()

	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 7, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 8, ProxyID: 9, NormalizedURL: "socks5://b.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount, PoolSwitchOnStatus: true, PoolSwitchStatusCodes: []int{502}, PoolFailThreshold: 2}}
	calls := 0

	err := resolver.RunWithProxyPoolFailover(context.Background(), ProxyPoolFailoverInput{Account: account, TargetURL: "https://api.openai.com/v1/responses", Do: func(ctx context.Context) error {
		_, resolveErr := resolveProxyResolverURL(resolver, ctx, account, "https://api.openai.com/v1/responses")
		require.NoError(t, resolveErr)
		calls++
		return proxyResolverStatusError{statusCode: http.StatusTooManyRequests}
	}})

	require.Error(t, err)
	require.Equal(t, 1, calls)
	require.Empty(t, repo.failures)
}

func TestProxyResolverRunWithProxyPoolFailoverCancellationDoesNotSwitchMember(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "canceled", err: context.Canceled},
		{name: "deadline exceeded", err: context.DeadlineExceeded},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
				{ID: 7, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
				{ID: 8, ProxyID: 9, NormalizedURL: "socks5://b.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
			}}
			resolver := NewProxyResolver(repo)
			account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount, PoolSwitchOnStatus: true, PoolFailThreshold: 2}}
			targetURL := "https://api.openai.com/v1/responses"
			var first string

			err := resolver.RunWithProxyPoolFailover(context.Background(), ProxyPoolFailoverInput{Account: account, TargetURL: targetURL, Do: func(ctx context.Context) error {
				var resolveErr error
				first, resolveErr = resolveProxyResolverURL(resolver, ctx, account, targetURL)
				require.NoError(t, resolveErr)
				return tc.err
			}})

			require.ErrorIs(t, err, tc.err)
			require.Empty(t, repo.failures)
			require.Empty(t, resolver.Telemetry().Logs(account.Proxy.ID, 10))
			second, resolveErr := resolveProxyResolverURL(resolver, context.Background(), account, targetURL)
			require.NoError(t, resolveErr)
			require.Equal(t, first, second)
		})
	}
}

func TestProxyResolverRunWithProxyPoolFailoverNetworkErrorUsesDistinctMembers(t *testing.T) {
	t.Parallel()

	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 7, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 8, ProxyID: 9, NormalizedURL: "socks5://b.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 9, ProxyID: 9, NormalizedURL: "socks5://c.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin, PoolFailThreshold: 3}}
	used := []string{}

	err := resolver.RunWithProxyPoolFailover(context.Background(), ProxyPoolFailoverInput{Account: account, TargetURL: "https://api.openai.com/v1/responses", Do: func(ctx context.Context) error {
		proxyURL, resolveErr := resolveProxyResolverURL(resolver, ctx, account, "https://api.openai.com/v1/responses")
		require.NoError(t, resolveErr)
		used = append(used, proxyURL)
		if len(used) < 3 {
			return proxyResolverNetworkError{}
		}
		return nil
	}})

	require.NoError(t, err)
	require.Len(t, used, 3)
	require.ElementsMatch(t, []string{"socks5://a.example:1080", "socks5://b.example:1080", "socks5://c.example:1080"}, used)
	require.Len(t, repo.failures, 2)
	require.Equal(t, int64(7), repo.failures[0].MemberID)
	require.NotEqual(t, repo.failures[0].MemberID, repo.failures[1].MemberID)
}

func TestProxyResolverRunWithProxyPoolFailoverHonorsMaxDistinctMembers(t *testing.T) {
	t.Parallel()

	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 7, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 8, ProxyID: 9, NormalizedURL: "socks5://b.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount, PoolSwitchOnStatus: true, PoolFailThreshold: 1}}
	calls := 0

	err := resolver.RunWithProxyPoolFailover(context.Background(), ProxyPoolFailoverInput{Account: account, TargetURL: "https://api.openai.com/v1/responses", Do: func(ctx context.Context) error {
		_, resolveErr := resolveProxyResolverURL(resolver, ctx, account, "https://api.openai.com/v1/responses")
		require.NoError(t, resolveErr)
		calls++
		return proxyResolverStatusError{statusCode: http.StatusTooManyRequests}
	}})

	require.Error(t, err)
	require.Equal(t, 1, calls)
	require.Len(t, repo.failures, 1)
	require.Equal(t, int64(7), repo.failures[0].MemberID)
	require.Len(t, resolver.Telemetry().Logs(account.Proxy.ID, 10), 1)
}

func TestProxyResolverCachesAvailableMembersAndSkipsLocallyCooledMember(t *testing.T) {
	t.Parallel()

	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 7, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 8, ProxyID: 9, NormalizedURL: "socks5://b.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	account := &Account{ID: 123, Proxy: &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount, PoolSwitchOnStatus: true, PoolFailThreshold: 2, PoolRecoverySeconds: 60}}

	first, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
	require.NoError(t, err)
	second, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
	require.NoError(t, err)
	require.Equal(t, first, second)
	require.Equal(t, 1, repo.listCalls)

	resolver.ReportUpstreamStatusForTargetAndRecordFailure(account, "https://api.openai.com/v1/responses", http.StatusTooManyRequests)
	third, err := resolveProxyResolverURL(resolver, context.Background(), account, "https://api.openai.com/v1/responses")
	require.NoError(t, err)
	require.NotEqual(t, first, third)
}

func TestProxyResolverUsesAuthoritativeLongCooldownFromFailureRecorder(t *testing.T) {
	t.Parallel()

	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{{
		ID: 7, ProxyID: 9, NormalizedURL: "socks5://a.example:1080", Scheme: ProxyProtocolSOCKS5,
		Status: ProxyPoolMemberStatusActive, Enabled: true, ConsecutiveFailures: 2,
	}}}
	candidates := &proxyResolverCandidateSource{}
	resolver := NewProxyResolver(repo).WithCandidateSource(candidates)
	resolver.cache[9] = proxyPoolAvailableCacheEntry{members: append([]ProxyPoolMember(nil), repo.members...), loadedAt: time.Now()}
	proxy := &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolFailThreshold: 3, PoolRecoverySeconds: 60}
	started := time.Now()

	disabledUntil, retryAfterSeconds := resolver.recordPoolMemberFailure(context.Background(), proxy, 7, http.StatusTooManyRequests, 0)

	require.True(t, disabledUntil.After(started.Add(23*time.Hour+59*time.Minute)))
	require.Equal(t, 60, retryAfterSeconds, "local 24h isolation must retain only the base retry-after")
	require.Len(t, candidates.failures, 1)
	require.Equal(t, disabledUntil, candidates.failures[0].Now)
	require.Equal(t, disabledUntil, *resolver.cache[9].members[0].DisabledUntil)
}

func TestProxyResolverThresholdIsolationKeepsRetryAfterBeyond24Hours(t *testing.T) {
	t.Parallel()

	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{{
		ID: 7, ProxyID: 9, Status: ProxyPoolMemberStatusActive, Enabled: true, ConsecutiveFailures: 2,
	}}}
	resolver := NewProxyResolver(repo)
	proxy := &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolFailThreshold: 3, PoolRecoverySeconds: 60}
	started := time.Now()

	disabledUntil, cooldownSeconds := resolver.recordPoolMemberFailure(context.Background(), proxy, 7, http.StatusTooManyRequests, 48*time.Hour)

	require.True(t, disabledUntil.After(started.Add(48*time.Hour-time.Second)))
	require.Equal(t, int((48*time.Hour)/time.Second), cooldownSeconds)
	require.Len(t, repo.failures, 1)
	require.Equal(t, int((48*time.Hour)/time.Second), repo.failures[0].RecoverySeconds)
}

func TestProxyResolverFailureRecorderErrorKeepsLongRetryAfterFallback(t *testing.T) {
	t.Parallel()

	repo := &proxyResolverMemberRepoStub{
		members:      []ProxyPoolMember{{ID: 7, ProxyID: 9, Status: ProxyPoolMemberStatusActive, Enabled: true}},
		failureError: errors.New("database unavailable"),
	}
	candidates := &proxyResolverCandidateSource{}
	resolver := NewProxyResolver(repo).WithCandidateSource(candidates)
	resolver.cache[9] = proxyPoolAvailableCacheEntry{members: append([]ProxyPoolMember(nil), repo.members...), loadedAt: time.Now()}
	proxy := &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolRecoverySeconds: 60}
	started := time.Now()

	disabledUntil, retryAfterSeconds := resolver.recordPoolMemberFailure(context.Background(), proxy, 7, http.StatusTooManyRequests, 2*time.Hour)

	require.True(t, disabledUntil.After(started.Add(2*time.Hour-time.Second)))
	require.Equal(t, 7200, retryAfterSeconds)
	require.Equal(t, disabledUntil, *resolver.cache[9].members[0].DisabledUntil)
	require.Len(t, candidates.failures, 1)
	require.Equal(t, disabledUntil, candidates.failures[0].Now)
}

func TestProxyResolverSuccessClearsFailureRuntimeStateAndLocalCooldown(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 29, 12, 0, 0, 0, time.UTC)
	disabledUntil := now.Add(time.Hour)
	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{{ID: 7, ProxyID: 9, Status: ProxyPoolMemberStatusActive, Enabled: true}}}
	candidates := &proxyResolverCandidateSource{}
	resolver := NewProxyResolver(repo).WithCandidateSource(candidates)
	resolver.cache[9] = proxyPoolAvailableCacheEntry{members: []ProxyPoolMember{{ID: 7, ProxyID: 9, Status: ProxyPoolMemberStatusActive, Enabled: true, DisabledUntil: &disabledUntil}}, loadedAt: now}
	resolver.telemetry.RecordEvent(ProxyPoolSwitchLogEntry{CreatedAt: now, PoolID: 9, MemberID: 7, EventType: ProxyPoolEventRateLimitSwitch, StatusCode: http.StatusTooManyRequests, DisabledUntil: disabledUntil})

	resolver.recordProxyPoolMemberSuccess(context.Background(), 9, 7)

	require.Len(t, repo.successes, 1)
	require.Len(t, candidates.successes, 1)
	require.Nil(t, resolver.cache[9].members[0].DisabledUntil)
	state := resolver.telemetry.MemberRuntime(9, 7)
	require.Zero(t, state.LastFailureAt)
	require.Zero(t, state.LastStatusCode)
	require.Empty(t, state.LastEventType)
	require.Zero(t, state.LastDisabledUntil)
	require.Len(t, resolver.telemetry.Logs(9, 10), 1, "success must not delete historical telemetry logs")
}
