package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type proxyResolverLifecycleRepo struct {
	proxyResolverMemberRepoStub
}

func (r *proxyResolverLifecycleRepo) ListPersistedReadyMembers(ctx context.Context, input ProxyPoolPersistedReadyQuery) ([]ProxyPoolMember, error) {
	return nil, nil
}

func (r *proxyResolverLifecycleRepo) ListCandidateProbeMembers(ctx context.Context, input ProxyPoolCandidateProbeQuery) ([]ProxyPoolMember, error) {
	return nil, nil
}

func (r *proxyResolverLifecycleRepo) RecordProxyPoolMemberProbeSuccess(ctx context.Context, input ProxyPoolMemberProbeSuccessInput) error {
	return nil
}

func (r *proxyResolverLifecycleRepo) RecordProxyPoolMemberProbeFailure(ctx context.Context, input ProxyPoolMemberProbeFailureInput) error {
	return nil
}

func TestProxyResolverStopStopsOwnedCandidateService(t *testing.T) {
	repo := &proxyResolverLifecycleRepo{}
	resolver := NewProxyResolverWithProxyRepository(repo, nil)

	require.NotNil(t, resolver.candidates)
	candidateSvc, ok := resolver.candidates.(*ProxyPoolCandidateService)
	require.True(t, ok)

	resolver.Stop()

	select {
	case <-candidateSvc.stopCh:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("candidate service was not stopped")
	}
}
