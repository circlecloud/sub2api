package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAPIKeyAuthCacheModelAllowlistRoundTripIsDetached(t *testing.T) {
	svc := &APIKeyService{}
	key := &APIKey{ID: 1, UserID: 2, User: &User{ID: 2}, RequestLimitsLoaded: true, ModelAllowlist: &APIKeyModelAllowlist{Enabled: true, Models: []string{"gpt-x", "gemini-pro"}}}
	snapshot := svc.snapshotFromAPIKey(context.Background(), key)
	require.NotNil(t, snapshot)
	key.ModelAllowlist.Models[0] = "request mutation"
	require.Equal(t, "gpt-x", snapshot.ModelAllowlist.Models[0])
	raw, err := json.Marshal(&APIKeyAuthCacheEntry{Snapshot: snapshot})
	require.NoError(t, err)
	var cached APIKeyAuthCacheEntry
	require.NoError(t, json.Unmarshal(raw, &cached))
	restored, used, err := svc.applyAuthCacheEntry("sk-models", &cached)
	require.NoError(t, err)
	require.True(t, used)
	require.True(t, restored.ModelAllowlist.Allows("gpt-x"))
	require.False(t, restored.ModelAllowlist.Allows("gpt-x-high"))
	restored.ModelAllowlist.Models[0] = "another mutation"
	require.Equal(t, "gpt-x", cached.Snapshot.ModelAllowlist.Models[0])
	restoredAgain, used, err := svc.applyAuthCacheEntry("sk-models", &cached)
	require.NoError(t, err)
	require.True(t, used)
	require.True(t, restoredAgain.ModelAllowlist.Allows("gpt-x"))
}

func TestAPIKeyAuthCacheModelAllowlistRequiresFreshValidSnapshot(t *testing.T) {
	svc := &APIKeyService{}
	for _, snapshot := range []*APIKeyAuthSnapshot{
		{Version: 31},
		{Version: apiKeyAuthSnapshotVersion},
		{Version: apiKeyAuthSnapshotVersion, ModelAllowlist: &APIKeyModelAllowlist{Enabled: true}},
		{Version: apiKeyAuthSnapshotVersion, ModelAllowlist: &APIKeyModelAllowlist{Enabled: true, Models: []string{"*"}}},
	} {
		key, used, err := svc.applyAuthCacheEntry("sk-models", &APIKeyAuthCacheEntry{Snapshot: snapshot})
		require.NoError(t, err)
		require.False(t, used)
		require.Nil(t, key)
	}
	snapshot := svc.snapshotFromAPIKey(context.Background(), &APIKey{ID: 1, User: &User{ID: 2}})
	require.NotNil(t, snapshot.ModelAllowlist)
	require.False(t, snapshot.ModelAllowlist.Enabled)
	require.NotNil(t, snapshot.ModelAllowlist.Models)
}
