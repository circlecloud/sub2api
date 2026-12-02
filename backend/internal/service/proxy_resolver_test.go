package service

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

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




func (r *proxyResolverMemberRepoStub) RecordProxyPoolMemberSuccess(ctx context.Context, input ProxyPoolMemberSuccessInput) error {
	if r.successError != nil {
		return r.successError
	}
	r.successes = append(r.successes, input)
	return nil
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
