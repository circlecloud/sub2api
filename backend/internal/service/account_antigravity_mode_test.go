package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAntigravityRequestModeValidation(t *testing.T) {
	for _, test := range []struct {
		name, platform, kind string
		value                any
		valid                bool
	}{
		{"absent", PlatformAntigravity, AccountTypeOAuth, nil, true},
		{"empty", PlatformAntigravity, AccountTypeOAuth, "", true},
		{"default", PlatformAntigravity, AccountTypeOAuth, "default", true},
		{"ide", PlatformAntigravity, AccountTypeOAuth, "ide", true},
		{"unknown", PlatformAntigravity, AccountTypeOAuth, "other", false},
		{"number", PlatformAntigravity, AccountTypeOAuth, 1, false},
		{"apikey", PlatformAntigravity, AccountTypeAPIKey, "ide", false},
		{"upstream", PlatformAntigravity, AccountTypeUpstream, "ide", false},
		{"other platform", PlatformGemini, AccountTypeOAuth, "ide", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			extra := map[string]any{"preserved": true}
			if test.value != nil {
				extra[AntigravityRequestModeExtraKey] = test.value
			}
			err := ValidateAntigravityRequestMode(test.platform, test.kind, extra)
			require.Equal(t, test.valid, err == nil)
			if test.valid {
				account, err := buildAccountForCreate(&CreateAccountInput{Platform: test.platform, Type: test.kind}, extra)
				require.NoError(t, err)
				require.Equal(t, test.value == "ide", account.UsesAntigravityIDE())
				require.True(t, account.Extra["preserved"].(bool))
			}
		})
	}
}

func TestAntigravityRequestModeUpdateReplacementAndValidation(t *testing.T) {
	account := &Account{ID: 1, Platform: PlatformAntigravity, Type: AccountTypeOAuth, Status: StatusActive, Credentials: map[string]any{}, Extra: map[string]any{AntigravityRequestModeExtraKey: "ide", "custom": true}}
	admin, repo := newIntelligencePolicyAdmin(account)
	updated, err := admin.UpdateAccount(context.Background(), 1, &UpdateAccountInput{Name: "renamed"})
	require.NoError(t, err)
	require.True(t, updated.UsesAntigravityIDE())
	updated, err = admin.UpdateAccount(context.Background(), 1, &UpdateAccountInput{Extra: map[string]any{"replacement": true}})
	require.NoError(t, err)
	require.False(t, updated.UsesAntigravityIDE())
	require.NotContains(t, updated.Extra, "custom")
	_, err = admin.UpdateAccount(context.Background(), 1, &UpdateAccountInput{Extra: map[string]any{AntigravityRequestModeExtraKey: "invalid"}})
	require.Error(t, err)
	require.NotContains(t, repo.accounts[1].Extra, AntigravityRequestModeExtraKey)
	for _, path := range []string{"update", "extra", "bulk"} {
		admin, repo := newIntelligencePolicyAdmin(&Account{ID: 2, Platform: PlatformGemini, Type: AccountTypeOAuth, Status: StatusActive})
		extra := map[string]any{AntigravityRequestModeExtraKey: "ide"}
		switch path {
		case "update":
			_, err = admin.UpdateAccount(context.Background(), 2, &UpdateAccountInput{Extra: extra})
		case "extra":
			err = admin.UpdateAccountExtra(context.Background(), 2, extra)
		case "bulk":
			_, err = admin.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{AccountIDs: []int64{2}, Extra: extra})
		}
		require.Error(t, err, path)
		require.Empty(t, repo.accounts[2].Extra)
	}
}

func TestAntigravityIDEModelSelectionAndDiscovery(t *testing.T) {
	account := &Account{Platform: PlatformAntigravity, Type: AccountTypeOAuth, Extra: map[string]any{AntigravityRequestModeExtraKey: "ide"}, Credentials: map[string]any{}}
	model, err := ResolveAntigravityIDEModel(account, "models/Unknown-Future-Model")
	require.NoError(t, err)
	require.Equal(t, "unknown-future-model", model)
	require.True(t, account.IsModelSupported("gemini-4-hydrogen-high"))
	hydrated, err := hydrateAntigravityModelDefaults(context.Background(), nil, account)
	require.NoError(t, err)
	require.Same(t, account, hydrated)
	require.Nil(t, hydrated.antigravityResolvedModelMapping)
	repo := newKiroTestSettingRepo()
	repo.data[SettingKeyAntigravityModelIDs] = `["gemini-4-hydrogen-high","gemini-4-neon-low"]`
	settings := newKiroTestSettingService(repo)
	ids, err := AntigravityDiscoveryModelIDs(context.Background(), settings, account, PlatformAntigravity)
	require.NoError(t, err)
	require.Contains(t, ids, "gemini-4-hydrogen-high")
	account.Credentials["model_mapping"] = map[string]any{"public": "gemini-3.8-flash", "claude": "claude-sonnet-4-6"}
	require.Equal(t, "gemini-3.8-flash-high", resolveAccountUpstreamModel(account, "public"))
	require.True(t, account.IsModelSupported("public"))
	require.False(t, account.IsModelSupported("unknown"))
	require.True(t, accountModelCanContributeInventory(account, PlatformGemini, "public"))
	require.False(t, accountModelCanContributeInventory(account, PlatformGemini, "claude"))
	ids, err = AntigravityDiscoveryModelIDs(context.Background(), nil, account, PlatformAntigravity)
	require.NoError(t, err)
	require.Equal(t, []string{"claude", "public"}, ids)
	candidates, err := AntigravityModelCandidateDescriptors(context.Background(), settings, account)
	require.NoError(t, err)
	foundHydrogen := false
	for _, item := range candidates {
		if item.ID == "gemini-4-hydrogen-high" {
			foundHydrogen = true
		}
	}
	require.True(t, foundHydrogen, "candidate refresh is independent of the saved whitelist")
	defaultAccount := *account
	defaultAccount.Extra = nil
	require.NotEqual(t, AccountAvailableModelsSignature(&defaultAccount), AccountAvailableModelsSignature(account))
	require.Equal(t, []string{"gemini-3.8-flash-high"}, accountMappedModelsFrom([]Account{*account}, "public"))
	for _, raw := range []any{"invalid", map[string]any{"public": 1}, map[string]any{"public": ""}} {
		account.Credentials["model_mapping"] = raw
		_, err = ResolveAntigravityIDEModel(account, "public")
		require.Error(t, err)
		require.False(t, account.IsModelSupported("public"))
	}
}
