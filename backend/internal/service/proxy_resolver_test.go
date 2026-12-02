package service

import (
	"context"
	"errors"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/stretchr/testify/require"
)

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



func (r *proxyResolverMemberRepoStub) RecordProxyPoolMemberSuccess(ctx context.Context, input ProxyPoolMemberSuccessInput) error {
	if r.successError != nil {
		return r.successError
	}
	r.successes = append(r.successes, input)
	return nil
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


func (s *proxyResolverCandidateSource) ReportMemberFailure(poolID, memberID int64, disabledUntil time.Time) {
	s.failures = append(s.failures, ProxyPoolMemberFailureInput{PoolID: poolID, MemberID: memberID, Now: disabledUntil})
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
