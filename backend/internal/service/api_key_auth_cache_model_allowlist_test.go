package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAPIKeyAuthCacheRequestLimitsRoundTripAndIsolation(t *testing.T) {
	svc := &APIKeyService{}
	for _, limits := range [][2]int{{0, 0}, {3, 40}, {MaxAPIKeyRequestLimit, MaxAPIKeyRequestLimit}} {
		key := &APIKey{ID: 1, UserID: 7, User: &User{ID: 7}, RequestLimitsLoaded: true, ConcurrencyLimit: limits[0], RPMLimit: limits[1]}
		snapshot := svc.snapshotFromAPIKey(context.Background(), key)
		require.NotNil(t, snapshot.ConcurrencyLimit)
		require.NotNil(t, snapshot.RPMLimit)
		key.ConcurrencyLimit, key.RPMLimit = 1, 1
		require.Equal(t, limits[0], *snapshot.ConcurrencyLimit)
		require.Equal(t, limits[1], *snapshot.RPMLimit)
		raw, err := json.Marshal(&APIKeyAuthCacheEntry{Snapshot: snapshot})
		require.NoError(t, err)
		var cached APIKeyAuthCacheEntry
		require.NoError(t, json.Unmarshal(raw, &cached))
		loaded, used, err := svc.applyAuthCacheEntry("sk-limits", &cached)
		require.NoError(t, err)
		require.True(t, used)
		require.True(t, loaded.RequestLimitsLoaded)
		require.Equal(t, limits[0], loaded.ConcurrencyLimit)
		require.Equal(t, limits[1], loaded.RPMLimit)
		loaded.ConcurrencyLimit, loaded.RPMLimit = 1, 1
		require.Equal(t, limits[0], *cached.Snapshot.ConcurrencyLimit)
		require.Equal(t, limits[1], *cached.Snapshot.RPMLimit)
	}
	shallow := svc.snapshotFromAPIKey(context.Background(), &APIKey{ID: 1, User: &User{ID: 7}})
	require.Nil(t, shallow.ConcurrencyLimit)
	require.Nil(t, shallow.RPMLimit)
	_, used, err := svc.applyAuthCacheEntry("sk-shallow", &APIKeyAuthCacheEntry{Snapshot: shallow})
	require.NoError(t, err)
	require.False(t, used, "unloaded limits cannot become an unlimited authentication snapshot")
}

func TestAPIKeyAuthCacheRequestLimitsRequireFreshCompleteValidSnapshot(t *testing.T) {
	svc := &APIKeyService{}
	zero, negative, overflow := 0, -1, MaxAPIKeyRequestLimit+1
	for _, snapshot := range []*APIKeyAuthSnapshot{
		{Version: 34, ConcurrencyLimit: &zero, RPMLimit: &zero},
		{Version: apiKeyAuthSnapshotVersion},
		{Version: apiKeyAuthSnapshotVersion, ConcurrencyLimit: &zero},
		{Version: apiKeyAuthSnapshotVersion, RPMLimit: &zero},
		{Version: apiKeyAuthSnapshotVersion, ConcurrencyLimit: &negative, RPMLimit: &zero},
		{Version: apiKeyAuthSnapshotVersion, ConcurrencyLimit: &zero, RPMLimit: &negative},
		{Version: apiKeyAuthSnapshotVersion, ConcurrencyLimit: &overflow, RPMLimit: &zero},
		{Version: apiKeyAuthSnapshotVersion, ConcurrencyLimit: &zero, RPMLimit: &overflow},
	} {
		snapshot.ModelAllowlist = &APIKeyModelAllowlist{Models: []string{}}
		loaded, used, err := svc.applyAuthCacheEntry("sk-limits", &APIKeyAuthCacheEntry{Snapshot: snapshot})
		require.NoError(t, err)
		require.False(t, used)
		require.Nil(t, loaded)
	}
	for _, raw := range []string{
		`{"version":35,"model_allowlist":{"enabled":false,"models":[]},"concurrency_limit":null,"rpm_limit":0}`,
		`{"version":35,"model_allowlist":{"enabled":false,"models":[]},"concurrency_limit":0,"rpm_limit":null}`,
	} {
		var snapshot APIKeyAuthSnapshot
		require.NoError(t, json.Unmarshal([]byte(raw), &snapshot))
		loaded, used, err := svc.applyAuthCacheEntry("sk-limits", &APIKeyAuthCacheEntry{Snapshot: &snapshot})
		require.NoError(t, err)
		require.False(t, used)
		require.Nil(t, loaded)
	}
	for _, raw := range []string{`{"concurrency_limit":"1"}`, `{"rpm_limit":1.5}`} {
		var snapshot APIKeyAuthSnapshot
		require.Error(t, json.Unmarshal([]byte(raw), &snapshot))
	}
}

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
