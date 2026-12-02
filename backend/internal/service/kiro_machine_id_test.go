package service

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestResolveKiroMachineID_PrefersValidImportedMachineID(t *testing.T) {
	oauth := &Account{ID: 11, Type: AccountTypeOAuth, Credentials: map[string]any{
		"refresh_token": "refresh-token-1",
		"machine_id":    "2582956e-cc88-4669-b546-07adbffcb894",
	}}
	require.Equal(t, "2582956ecc884669b54607adbffcb8942582956ecc884669b54607adbffcb894", resolveKiroMachineID(oauth))

	apiKey := &Account{ID: 12, Type: AccountTypeAPIKey, Credentials: map[string]any{
		"api_key":    "ksk_api_key_1",
		"machine_id": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
	}}
	require.Equal(t, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", resolveKiroMachineID(apiKey))
}

func TestResolveKiroMachineID_DerivesFromCredentialMaterialWhenImportedMachineIDInvalid(t *testing.T) {
	oauth := &Account{ID: 13, Type: AccountTypeOAuth, Credentials: map[string]any{
		"refresh_token": "refresh-token-1",
		"machine_id":    "manual-value-must-not-win",
	}}
	require.Equal(t, sha256HexForTest("KotlinNativeAPI/refresh-token-1"), resolveKiroMachineID(oauth))

	apiKey := &Account{ID: 14, Type: AccountTypeAPIKey, Credentials: map[string]any{
		"api_key":    "ksk_api_key_1",
		"machine_id": "manual-value-must-not-win",
	}}
	require.Equal(t, sha256HexForTest("KiroAPIKey/ksk_api_key_1"), resolveKiroMachineID(apiKey))
}

func TestResolveKiroMachineID_FallbackStableByAccountID(t *testing.T) {
	accountA := &Account{ID: 21, Type: AccountTypeOAuth, Credentials: map[string]any{}}
	accountB := &Account{ID: 22, Type: AccountTypeOAuth, Credentials: map[string]any{}}

	first := resolveKiroMachineID(accountA)
	second := resolveKiroMachineID(accountA)
	other := resolveKiroMachineID(accountB)

	require.Len(t, first, 64)
	require.Equal(t, first, second)
	require.NotEqual(t, first, other)
}

func TestBuildKiroRequestOptions_GeneratesMachineIDAndEndpoint(t *testing.T) {
	account := &Account{
		ID:   31,
		Type: AccountTypeOAuth,
		Credentials: map[string]any{
			"refresh_token": "refresh-token-2",
			"endpoint":      "ide",
		},
	}

	opts := buildKiroRequestOptions(account)

	require.Equal(t, sha256HexForTest("KotlinNativeAPI/refresh-token-2"), opts.MachineID)
	require.Equal(t, "ide", opts.Endpoint)
}

func TestResolveKiroMachineID_UsesValidImportedMachineIDWhenCredentialMaterialMissing(t *testing.T) {
	hexID := "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	account := &Account{ID: 1, Type: AccountTypeOAuth, Credentials: map[string]any{"machine_id": hexID}}
	require.Equal(t, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", resolveKiroMachineID(account))

	uuidAccount := &Account{ID: 2, Type: AccountTypeOAuth, Credentials: map[string]any{"machine_id": "2582956e-cc88-4669-b546-07adbffcb894"}}
	require.Equal(t, "2582956ecc884669b54607adbffcb8942582956ecc884669b54607adbffcb894", resolveKiroMachineID(uuidAccount))
}

func TestResolveKiroMachineID_IgnoresArbitraryManualValue(t *testing.T) {
	account := &Account{ID: 3, Type: AccountTypeOAuth, Credentials: map[string]any{"machine_id": "manual-value"}}

	result := resolveKiroMachineID(account)

	require.Equal(t, sha256HexForTest("KiroFallback/3"), result)
}

func TestResolveKiroMachineID_IgnoresNonCanonicalUUIDWithoutCredentialMaterial(t *testing.T) {
	account := &Account{ID: 4, Type: AccountTypeOAuth, Credentials: map[string]any{"machine_id": "2582956ecc884669b54607adbffcb894"}}

	result := resolveKiroMachineID(account)

	require.Equal(t, sha256HexForTest("KiroFallback/4"), result)
}

func TestNormalizeOrDeriveKiroOAuthMachineID_PrefersValidImportedMachineID(t *testing.T) {
	importedID := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	result := normalizeOrDeriveKiroOAuthMachineID(importedID, "refresh-token-imported-machine")

	require.Equal(t, importedID, result)
}

func TestNormalizeOrDeriveKiroOAuthMachineID_DerivesWhenImportedMachineIDInvalid(t *testing.T) {
	result := normalizeOrDeriveKiroOAuthMachineID("manual-value-must-not-win", "refresh-token-invalid-machine")

	require.Equal(t, sha256HexForTest("KotlinNativeAPI/refresh-token-invalid-machine"), result)
}

func sha256HexForTest(input string) string {
	sum := sha256.Sum256([]byte(input))
	return hex.EncodeToString(sum[:])
}
