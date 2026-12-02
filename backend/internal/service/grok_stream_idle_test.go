//go:build unit

package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestResolveGrokStreamIdleTimeout(t *testing.T) {
	require.Equal(t, 90*time.Second, resolveGrokStreamIdleTimeout(90))
	require.Equal(t, defaultGrokStreamIdleTimeout, resolveGrokStreamIdleTimeout(0))
	require.Equal(t, defaultGrokStreamIdleTimeout, resolveGrokStreamIdleTimeout(-1))
}

func TestGrokStreamIdleFailoverError(t *testing.T) {
	tests := []struct {
		name    string
		account *Account
	}{
		{name: "dedicated OAuth account", account: &Account{ID: 1, Platform: PlatformGrok, Type: AccountTypeOAuth}},
		{name: "non-pool API key account", account: &Account{ID: 2, Platform: PlatformGrok, Type: AccountTypeAPIKey}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := grokStreamIdleFailoverError(tt.account, 180*time.Second)
			require.NotNil(t, err)
			require.Equal(t, 502, err.StatusCode)
			require.True(t, err.SafeToFailoverAfterWrite)
			require.True(t, err.RetryableOnSameAccount)
			require.True(t, err.RequestScopedTransient)
			require.Equal(t, 1, err.SameAccountRetryMax)
			require.WithinDuration(t, time.Now().Add(180*time.Second), err.SameAccountRetryDeadline, 2*time.Second)
			require.Contains(t, string(err.ResponseBody), "empty_upstream")
		})
	}
}

func TestGrokStreamIdleFailoverErrorRequiresGrokAccount(t *testing.T) {
	account := &Account{ID: 3, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	err := grokStreamIdleFailoverError(account, time.Second)
	require.False(t, err.RetryableOnSameAccount)
	require.True(t, err.RequestScopedTransient)
}
