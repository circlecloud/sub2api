//go:build unit

package repository

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func siwcSchedulerParent() *service.Account {
	parent := &service.Account{ID: 119, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Credentials: map[string]any{
		"access_token": "synthetic-scheduler-parent-access", "plan_type": "free",
	}}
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
			"model_mapping":         map[string]any{"public-model": "configured-model", "legacy-alias": "legacy-model"},
			"compact_model_mapping": map[string]any{"compact-alias": "compact-target"},
		}}
	account.Extra = map[string]any{
		service.OpenAISiwcModelCatalogExtraKey: map[string]any{
			"version": 1, "credential_epoch": service.OpenAISiwcCredentialEpoch(&account),
			"synced_at": time.Now().UTC().Format(time.RFC3339), "models": []string{"legacy-model"},
		},
		service.OpenAISiwcModelCatalogRevisionExtraKey: 1,
		"openai_ws_force_http":                         true,
	}
	return account
}

func TestSIWCSchedulerOrdinaryAndCompactProjectionParity(t *testing.T) {
	for _, state := range []string{"authorized", "revoked", "scope_insufficient", "pending", "unknown"} {
		for _, enabled := range []bool{false, true} {
			account := siwcSchedulerFixture(t, siwcSchedulerParent())
			account.Credentials["siwc_authorization_status"] = state
			account.Schedulable = enabled
			full, metadata, err := marshalSchedulerCacheAccount(account)
			require.NoError(t, err)
			ordinary, err := decodeCachedAccount(metadata)
			require.NoError(t, err)
			payload, err := encodeCompactOpenAIChunk([]service.Account{account})
			require.NoError(t, err)
			compact, err := decodeCompactOpenAIChunk(payload)
			require.NoError(t, err)
			require.Len(t, compact, 1)
			for _, key := range []string{service.OpenAISiwcModelCatalogExtraKey, service.OpenAISiwcModelCatalogRevisionExtraKey} {
				require.Contains(t, account.Extra, key)
				for _, encoded := range [][]byte{full, metadata, payload} {
					require.NotContains(t, string(encoded), `"`+key+`"`)
				}
			}
			for _, projected := range []*service.Account{ordinary, compact[0]} {
				require.Equal(t, enabled && state == "authorized", projected.IsSchedulable())
				require.Equal(t, enabled, projected.Schedulable)
				require.Equal(t, service.OpenAISiwcCredentialEpoch(&account), service.OpenAISiwcCredentialEpoch(projected))
				require.Equal(t, account.ParentAccountID, projected.ParentAccountID)
				require.Equal(t, account.GetModelMapping(), projected.GetModelMapping())
				require.Equal(t, account.GetCompactModelMapping(), projected.GetCompactModelMapping())
				require.Equal(t, true, projected.Extra["openai_ws_force_http"])
				require.False(t, projected.UsesOpenAICodexProtocol())
				for _, key := range []string{"access_token", "refresh_token", "id_token", "client_id", "ext_agent_host_id", "verified_issuer", "verified_subject", "scope", service.SIWCShadowParentIdentityCredentialKey} {
					require.NotContains(t, projected.Credentials, key)
				}
				require.False(t, projected.IsModelSupported("legacy-alias"))
			}
		}
	}
	legacyProjection := &service.Account{Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Credentials: map[string]any{"oauth_flow": "siwc", "has_refresh_token": true}}
	require.False(t, legacyProjection.IsSchedulable(), "missing eligibility fields fail closed")
}

func TestSIWCSchedulerReadsStaleSnapshotsWithLocalModelSettings(t *testing.T) {
	ctx := t.Context()
	client := newSIWCSQLiteTestClient(t)
	accountRepo := newAccountRepositoryWithSQL(client, nil, nil)
	settingRepo := NewSettingRepository(client)
	require.NoError(t, settingRepo.SetMultiple(ctx, map[string]string{
		service.SettingKeyOpenAISIWCFreeModelIDs: `["configured-model"]`,
		service.SettingKeyOpenAISIWCPaidModelIDs: `["legacy-model"]`,
	}))
	settings := service.NewSettingService(settingRepo, nil)

	parent := siwcSchedulerParent()
	parentRow, err := client.Account.Create().SetName("OpenAI parent").SetPlatform(parent.Platform).SetType(parent.Type).
		SetCredentials(parent.Credentials).Save(ctx)
	require.NoError(t, err)
	parent.ID = parentRow.ID
	account := siwcSchedulerFixture(t, parent)
	childRow, err := client.Account.Create().SetName("SIWC child").SetPlatform(account.Platform).SetType(account.Type).
		SetStatus(account.Status).SetSchedulable(account.Schedulable).SetParentAccountID(parent.ID).
		SetUpstreamProtocol(dbaccount.UpstreamProtocolSiwc).SetCredentials(account.Credentials).SetExtra(account.Extra).Save(ctx)
	require.NoError(t, err)
	account.ID = childRow.ID
	id := strconv.FormatInt(account.ID, 10)

	for _, encoding := range []string{"metadata", "compact"} {
		t.Run(encoding, func(t *testing.T) {
			cache := newSchedulerCacheUnit(t)
			bucket := service.SchedulerBucket{Platform: service.PlatformOpenAI, Mode: service.SchedulerModeSingle}
			const version = "1"
			require.NoError(t, cache.rdb.Set(ctx, schedulerBucketKey(schedulerActivePrefix, bucket), version, 0).Err())
			require.NoError(t, cache.rdb.Set(ctx, schedulerBucketKey(schedulerReadyPrefix, bucket), "1", 0).Err())
			if encoding == "metadata" {
				legacy := buildSchedulerMetadataAccount(account)
				legacy.Extra = account.Extra
				payload, err := json.Marshal(legacy)
				require.NoError(t, err)
				require.NoError(t, cache.rdb.Set(ctx, schedulerAccountMetaKey(id), payload, 0).Err())
				require.NoError(t, cache.rdb.ZAdd(ctx, schedulerSnapshotKey(bucket, version), schedulerSnapshotMembers([]int64{account.ID})...).Err())
			} else {
				meta, err := json.Marshal(compactSnapshotMeta{Encoding: "openai_compact_v4", Count: 1, ChunkCount: 1})
				require.NoError(t, err)
				legacy := newCompactOpenAIAccount(account)
				legacy.Extra = account.Extra
				payload, err := json.Marshal([]compactOpenAIAccount{legacy})
				require.NoError(t, err)
				require.NoError(t, cache.rdb.Set(ctx, schedulerCompactSnapshotMetaKey(bucket, version), meta, 0).Err())
				require.NoError(t, cache.rdb.Set(ctx, schedulerCompactSnapshotChunkKey(bucket, version, 0), payload, 0).Err())
			}
			full, err := json.Marshal(account)
			require.NoError(t, err)
			require.NoError(t, cache.rdb.Set(ctx, schedulerAccountKey(id), full, 0).Err())
			hydrated, err := cache.GetAccount(ctx, account.ID)
			require.NoError(t, err)
			cached, hit, err := cache.GetSnapshot(ctx, bucket)
			require.NoError(t, err)
			require.True(t, hit)
			require.Len(t, cached, 1)
			for _, got := range []*service.Account{cached[0], hydrated} {
				require.Equal(t, account.ParentAccountID, got.ParentAccountID)
				require.Equal(t, account.GetModelMapping(), got.GetModelMapping())
				require.NotContains(t, got.Extra, service.OpenAISiwcModelCatalogExtraKey)
				require.NotContains(t, got.Extra, service.OpenAISiwcModelCatalogRevisionExtraKey)
				models, err := service.ResolveSIWCModelIDs(ctx, accountRepo, settings, got)
				require.NoError(t, err)
				require.Equal(t, []string{"public-model"}, models)
			}
		})
	}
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
