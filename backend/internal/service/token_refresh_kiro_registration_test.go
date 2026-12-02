package service

import (
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestTokenRefreshService_RegistersKiroRefresherAndExecutor(t *testing.T) {
	resolver := &ProxyResolver{}
	kiroOAuthService := NewKiroOAuthService(nil)
	svc := NewTokenRefreshService(nil, nil, nil, nil, nil, kiroOAuthService, nil, nil, &config.Config{}, nil, nil, resolver)

	require.Same(t, resolver, svc.proxyResolver)
	require.Same(t, resolver, kiroOAuthService.proxyResolver)
	require.Len(t, svc.executors, len(svc.refreshers), "OAuth refresh executors must stay aligned with token refreshers")

	var foundRefresher bool
	for _, refresher := range svc.refreshers {
		switch refresher := refresher.(type) {
		case *OpenAITokenRefresher:
			require.Same(t, resolver, refresher.proxyResolver)
		case *KiroTokenRefresher:
			foundRefresher = true
			require.Same(t, resolver, refresher.kiroOAuthService.proxyResolver)
		}
	}
	require.True(t, foundRefresher, "Kiro OAuth accounts must be included in background token refreshers")

	var foundExecutor bool
	for _, executor := range svc.executors {
		if _, ok := executor.(*KiroTokenRefresher); ok {
			foundExecutor = true
			break
		}
	}
	require.True(t, foundExecutor, "Kiro refresher must be registered as OAuthRefreshExecutor so cache keys stay aligned")
}
