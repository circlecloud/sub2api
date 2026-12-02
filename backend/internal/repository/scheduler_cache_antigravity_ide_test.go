package repository

import (
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestSchedulerMetadataAccountKeepsAntigravityIDEMode(t *testing.T) {
	for _, mode := range []string{"", "default", "ide"} {
		account := service.Account{ID: 7, Platform: service.PlatformAntigravity, Type: service.AccountTypeOAuth, Credentials: map[string]any{"access_token": "secret"}, Extra: map[string]any{"large_unrelated": "drop"}}
		if mode != "" {
			account.Extra[service.AntigravityRequestModeExtraKey] = mode
		}
		metadata := buildSchedulerMetadataAccount(account)
		encoded, err := json.Marshal(metadata)
		require.NoError(t, err)
		var restored service.Account
		require.NoError(t, json.Unmarshal(encoded, &restored))
		require.Equal(t, mode == "ide", restored.UsesAntigravityIDE())
		require.NotContains(t, restored.Extra, "large_unrelated")
		require.Empty(t, restored.GetCredential("access_token"))
		if mode == "ide" {
			require.True(t, restored.IsModelSupported("gemini-4-hydrogen-high"))
		}
		if mode == "" {
			require.NotContains(t, restored.Extra, service.AntigravityRequestModeExtraKey)
		}
	}
}
