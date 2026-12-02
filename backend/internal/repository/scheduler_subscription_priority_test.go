package repository

import (

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)


func TestSchedulerSubscriptionPriorityProjection(t *testing.T) {
	account := service.Account{ID: 1, Platform: service.PlatformOpenAI, Credentials: map[string]any{"plan_type": "plus", "subscription_expires_at": "2026-10-01T00:00:00Z", "expires_at": "token-expiry"}, Extra: map[string]any{"codex_5h_reset_at": "2026-09-07T01:00:00Z", "codex_7d_reset_at": "2026-09-08T01:00:00Z", "codex_usage_updated_at": "2026-09-07T00:00:00Z"}}
	normalCredentials := filterSchedulerCredentials(account.Credentials)
	require.Equal(t, account.Credentials["subscription_expires_at"], normalCredentials["subscription_expires_at"])
	require.NotContains(t, normalCredentials, "expires_at")
	for key, value := range account.Extra {
		require.Equal(t, value, filterSchedulerExtra(account.Extra)[key])
	}
	encoded, err := encodeCompactOpenAIChunk([]service.Account{account})
	require.NoError(t, err)
	decoded, err := decodeCompactOpenAIChunk(string(encoded))
	require.NoError(t, err)
	require.Len(t, decoded, 1)
	require.Equal(t, account.Credentials["subscription_expires_at"], decoded[0].Credentials["subscription_expires_at"])
	for key, value := range account.Extra {
		require.Equal(t, value, decoded[0].Extra[key])
	}
}
