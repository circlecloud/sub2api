//go:build unit

package repository

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func siwcSchedulerParent() *service.Account {
	parent := &service.Account{ID: 119, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Credentials: map[string]any{
		"access_token": "synthetic-scheduler-parent-access", "plan_type": "free",
	}}
	account.Extra = map[string]any{service.OpenAISiwcModelCatalogExtraKey: service.OpenAISiwcModelCatalogSnapshot{Version: 1, CredentialEpoch: service.OpenAISiwcCredentialEpoch(&account), SyncedAt: time.Now().UTC().Format(time.RFC3339), Models: []string{"account-visible"}}}
	service.RecordOpenAIAuthorizedIdentity(parent.Credentials, "parent@example.invalid")
	return parent
}

func siwcSchedulerFixture(t *testing.T, parent *service.Account) service.Account {
	t.Helper()
	identity, err := service.SIWCShadowParentIdentity(parent)
	require.NoError(t, err)
	account := service.Account{ID: 19, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true,
		ParentAccountID: &parent.ID, QuotaDimension: service.QuotaDimensionGlobal, UpstreamProtocol: service.UpstreamProtocolSIWC, Credentials: map[string]any{
			service.SIWCShadowParentIdentityCredentialKey: identity,
			"oauth_flow": "siwc", "client_id": "synthetic-issued-client", "ext_agent_host_id": "synthetic-host",
			"verified_issuer": openai.SIWCIssuer, "verified_subject": "synthetic-subject", "siwc_authorization_status": "authorized",
			"scope": openai.SIWCScopes, "access_token": "synthetic-secret-access", "refresh_token": "synthetic-secret-refresh", "id_token": "synthetic-secret-id",
			"expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339), "_token_version": int64(1),
		}}
	return account
}

func TestSIWCSchedulerOrdinaryAndCompactProjectionParity(t *testing.T) {
	for _, state := range []string{"authorized", "revoked", "scope_insufficient", "pending", "unknown"} {
		for _, enabled := range []bool{false, true} {
			account := siwcSchedulerFixture(t, siwcSchedulerParent())
			account.Credentials["siwc_authorization_status"] = state
			account.Schedulable = enabled
			metadata := buildSchedulerMetadataAccount(account)
			payload, err := encodeCompactOpenAIChunk([]service.Account{account})
			require.NoError(t, err)
			compact, err := decodeCompactOpenAIChunk(payload)
			require.NoError(t, err)
			require.Len(t, compact, 1)
			for _, projected := range []*service.Account{&metadata, compact[0]} {
				require.Equal(t, enabled && state == "authorized", projected.IsSchedulable())
				require.Equal(t, enabled, projected.Schedulable)
				require.Equal(t, service.OpenAISiwcCredentialEpoch(&account), service.OpenAISiwcCredentialEpoch(projected))
				require.Equal(t, account.ParentAccountID, projected.ParentAccountID)
				require.False(t, projected.UsesOpenAICodexProtocol())
				for _, key := range []string{"access_token", "refresh_token", "id_token", "client_id", "ext_agent_host_id", "verified_issuer", "verified_subject", "scope", service.SIWCShadowParentIdentityCredentialKey} {
					require.NotContains(t, projected.Credentials, key)
				}
				if state == "authorized" {
					require.True(t, projected.IsModelSupported("account-visible"))
				} else {
					require.False(t, projected.IsModelSupported("account-visible"))
				}
			}
		}
	}
	legacyProjection := &service.Account{Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Credentials: map[string]any{"oauth_flow": "siwc", "has_refresh_token": true}}
	require.False(t, legacyProjection.IsSchedulable(), "missing eligibility fields fail closed")
}

func TestSIWCSchedulerOldCacheRecordsRequireReload(t *testing.T) {
	cache, mr := newSchedulerCacheUnitWithRedis(t)
	require.NoError(t, mr.Set("sched:meta:v2:19", `{"ID":19,"Credentials":{"oauth_flow":"siwc"},"Schedulable":true}`))
	_, err := cache.rdb.Get(context.Background(), schedulerAccountMetaKey("19")).Result()
	require.ErrorIs(t, err, redis.Nil)
	bucket := service.SchedulerBucket{Platform: service.PlatformOpenAI}
	meta, err := json.Marshal(compactSnapshotMeta{Encoding: "openai_compact_v3", Count: 0, ChunkCount: 0})
	require.NoError(t, err)
	require.NoError(t, mr.Set(schedulerCompactSnapshotMetaKey(bucket, "old"), string(meta)))
	accounts, found, ready, err := cache.getCompactSnapshot(context.Background(), bucket, "old")
	require.ErrorContains(t, err, "unexpected compact snapshot encoding")
	require.True(t, found)
	require.False(t, ready)
	require.Nil(t, accounts)
}
