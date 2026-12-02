//go:build integration

package repository

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestSchedulerCacheSetSnapshotSetsTTLAndPrunesInactiveBucket(t *testing.T) {
	ctx := context.Background()
	rdb := testRedis(t)
	cache := NewSchedulerCache(rdb).(*schedulerCache)
	bucket := service.SchedulerBucket{GroupID: 321, Platform: service.PlatformAnthropic, Mode: service.SchedulerModeSingle}
	account := service.Account{ID: 900001, Name: "ttl-account", Platform: service.PlatformAnthropic, Status: service.StatusActive, Schedulable: true}

	token, err := cache.CaptureBucketWriteToken(ctx, bucket)
	require.NoError(t, err)
	require.NoError(t, cache.SetSnapshot(ctx, bucket, token, []service.Account{account}))

	activeTTL := rdb.TTL(ctx, schedulerBucketKey(schedulerActivePrefix, bucket)).Val()
	readyTTL := rdb.TTL(ctx, schedulerBucketKey(schedulerReadyPrefix, bucket)).Val()
	versionTTL := rdb.TTL(ctx, schedulerBucketKey(schedulerVersionPrefix, bucket)).Val()
	accountTTL := rdb.TTL(ctx, schedulerAccountKey("900001")).Val()
	require.Greater(t, activeTTL, 0*time.Second)
	require.Greater(t, readyTTL, 0*time.Second)
	require.Greater(t, versionTTL, 0*time.Second)
	require.Greater(t, accountTTL, 0*time.Second)

	members := rdb.SMembers(ctx, schedulerBucketSetKey).Val()
	require.Contains(t, members, bucket.String())

	require.NoError(t, rdb.Del(ctx,
		schedulerBucketKey(schedulerActivePrefix, bucket),
		schedulerBucketKey(schedulerReadyPrefix, bucket),
		schedulerBucketKey(schedulerVersionPrefix, bucket),
	).Err())
	require.NoError(t, cache.pruneInactiveBucket(ctx, bucket))
	members = rdb.SMembers(ctx, schedulerBucketSetKey).Val()
	require.NotContains(t, members, bucket.String())
}

func TestSchedulerCacheSetSnapshotReadFlowWithoutSeparateAccountWrite(t *testing.T) {
	ctx := context.Background()
	rdb := testRedis(t)
	cache := NewSchedulerCache(rdb).(*schedulerCache)
	bucket := service.SchedulerBucket{GroupID: 654, Platform: service.PlatformOpenAI, Mode: service.SchedulerModeForced}
	accounts := make([]service.Account, 0, schedulerCompactSnapshotWriteChunkSize+5)
	for i := 0; i < schedulerCompactSnapshotWriteChunkSize+5; i++ {
		accounts = append(accounts, service.Account{
			ID:          900002 + int64(i),
			Name:        fmt.Sprintf("read-flow-account-%d", i),
			Platform:    service.PlatformOpenAI,
			Status:      service.StatusActive,
			Schedulable: true,
		})
	}

	token, err := cache.CaptureBucketWriteToken(ctx, bucket)
	require.NoError(t, err)
	require.NoError(t, cache.SetSnapshot(ctx, bucket, token, accounts))
	accounts[0].Name = "updated-first"
	accounts[len(accounts)-1].Name = "updated-last"
	require.NoError(t, cache.SetSnapshot(ctx, bucket, token, accounts))

	snapshot, hit, err := cache.GetSnapshot(ctx, bucket)
	require.NoError(t, err)
	require.True(t, hit)
	require.Len(t, snapshot, len(accounts))
	require.Equal(t, accounts[0].ID, snapshot[0].ID)
	require.Equal(t, accounts[0].Name, snapshot[0].Name)
	require.Equal(t, accounts[len(accounts)-1].ID, snapshot[len(snapshot)-1].ID)
	require.Equal(t, accounts[len(accounts)-1].Name, snapshot[len(snapshot)-1].Name)
}

func TestSchedulerCacheSetSnapshotOpenAIUsesCompactPayloadWithoutSingleAccountWrite(t *testing.T) {
	ctx := context.Background()
	rdb := testRedis(t)
	cache := NewSchedulerCache(rdb).(*schedulerCache)
	bucket := service.SchedulerBucket{GroupID: 655, Platform: service.PlatformOpenAI, Mode: service.SchedulerModeSingle}
	accounts := []service.Account{{
		ID:          900111,
		Name:        "compact-openai-account",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeOAuth,
		Status:      service.StatusActive,
		Schedulable: true,
		Credentials: map[string]any{
			"model_mapping": map[string]any{"gpt-5.4": "gpt-5.4"},
			"plan_type":     "plus",
			"access_token":  "secret-token",
		},
		Extra: map[string]any{
			"privacy_mode": service.PrivacyModeTrainingOff,
			"openai_oauth_responses_websockets_v2_mode": service.OpenAIWSIngressModeCtxPool,
		},
	}}

	token, err := cache.CaptureBucketWriteToken(ctx, bucket)
	require.NoError(t, err)
	require.NoError(t, cache.SetSnapshot(ctx, bucket, token, accounts))

	metaExists, err := rdb.Exists(ctx, schedulerCompactSnapshotMetaKey(bucket, "1")).Result()
	require.NoError(t, err)
	require.EqualValues(t, 1, metaExists)
	accountExists, err := rdb.Exists(ctx, schedulerAccountKey("900111")).Result()
	require.NoError(t, err)
	require.Zero(t, accountExists, "OpenAI 紧凑快照不应顺手写入完整单账号缓存")

	snapshot, hit, err := cache.GetSnapshot(ctx, bucket)
	require.NoError(t, err)
	require.True(t, hit)
	require.Len(t, snapshot, 1)
	require.True(t, snapshot[0].IsModelSupported("gpt-5.4"))
	require.True(t, snapshot[0].IsPrivacySet())
	require.Equal(t, "plus", snapshot[0].GetCredential("plan_type"))
	require.True(t, snapshot[0].SupportsOpenAIImageCapability(service.OpenAIImagesCapabilityNative))
	require.Empty(t, snapshot[0].GetCredential("access_token"))
}

func TestSchedulerCacheSnapshotUsesSlimMetadataButKeepsFullAccount(t *testing.T) {
	ctx := context.Background()
	rdb := testRedis(t)
	cache := NewSchedulerCache(rdb)

	bucket := service.SchedulerBucket{GroupID: 2, Platform: service.PlatformGemini, Mode: service.SchedulerModeSingle}
	now := time.Now().UTC().Truncate(time.Second)
	limitReset := now.Add(10 * time.Minute)
	overloadUntil := now.Add(2 * time.Minute)
	tempUnschedUntil := now.Add(3 * time.Minute)
	windowEnd := now.Add(5 * time.Hour)

	account := service.Account{
		ID:          101,
		Name:        "gemini-heavy",
		Platform:    service.PlatformGemini,
		Type:        service.AccountTypeOAuth,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 3,
		Priority:    7,
		LastUsedAt:  &now,
		Credentials: map[string]any{
			"api_key":       "gemini-api-key",
			"access_token":  "secret-access-token",
			"project_id":    "proj-1",
			"oauth_type":    "ai_studio",
			"model_mapping": map[string]any{"gemini-2.5-pro": "gemini-2.5-pro"},
			"huge_blob":     strings.Repeat("x", 4096),
		},
		Extra: map[string]any{
			"mixed_scheduling":             true,
			"window_cost_limit":            12.5,
			"window_cost_sticky_reserve":   8.0,
			"max_sessions":                 4,
			"session_idle_timeout_minutes": 11,
			"unused_large_field":           strings.Repeat("y", 4096),
		},
		RateLimitResetAt:       &limitReset,
		OverloadUntil:          &overloadUntil,
		TempUnschedulableUntil: &tempUnschedUntil,
		SessionWindowStart:     &now,
		SessionWindowEnd:       &windowEnd,
		SessionWindowStatus:    "active",
		GroupIDs:               []int64{bucket.GroupID},
		Groups:                 []*service.Group{{ID: bucket.GroupID, Description: strings.Repeat("unused group configuration", 1024)}},
		AccountGroups: []service.AccountGroup{
			{
				AccountID: 101,
				GroupID:   bucket.GroupID,
				Priority:  5,
				Group:     &service.Group{ID: bucket.GroupID, Name: "gemini-group"},
			},
		},
	}

	token, err := cache.CaptureBucketWriteToken(ctx, bucket)
	require.NoError(t, err)
	require.NoError(t, cache.SetSnapshot(ctx, bucket, token, []service.Account{account}))

	snapshot, hit, err := cache.GetSnapshot(ctx, bucket)
	require.NoError(t, err)
	require.True(t, hit)
	require.Len(t, snapshot, 1)

	got := snapshot[0]
	require.NotNil(t, got)
	require.Equal(t, "gemini-api-key", got.GetCredential("api_key"))
	require.Equal(t, "proj-1", got.GetCredential("project_id"))
	require.Equal(t, "ai_studio", got.GetCredential("oauth_type"))
	require.NotEmpty(t, got.GetModelMapping())
	require.Empty(t, got.GetCredential("access_token"))
	require.Empty(t, got.GetCredential("huge_blob"))
	require.Equal(t, true, got.Extra["mixed_scheduling"])
	require.Equal(t, 12.5, got.GetWindowCostLimit())
	require.Equal(t, 8.0, got.GetWindowCostStickyReserve())
	require.Equal(t, 4, got.GetMaxSessions())
	require.Equal(t, 11, got.GetSessionIdleTimeoutMinutes())
	require.Nil(t, got.Extra["unused_large_field"])
	require.Equal(t, []int64{bucket.GroupID}, got.GroupIDs)
	require.Len(t, got.AccountGroups, 1)
	require.Equal(t, account.ID, got.AccountGroups[0].AccountID)
	require.Equal(t, bucket.GroupID, got.AccountGroups[0].GroupID)
	require.Nil(t, got.AccountGroups[0].Group)

	full, err := cache.GetAccount(ctx, account.ID)
	require.NoError(t, err)
	require.NotNil(t, full)
	require.Equal(t, "secret-access-token", full.GetCredential("access_token"))
	require.Equal(t, strings.Repeat("x", 4096), full.GetCredential("huge_blob"))
	require.Equal(t, account.GroupIDs, full.GroupIDs)
	require.Empty(t, full.Groups)
	require.Len(t, full.AccountGroups, 1)
	require.Equal(t, account.ID, full.AccountGroups[0].AccountID)
	require.Equal(t, bucket.GroupID, full.AccountGroups[0].GroupID)
	require.Equal(t, 5, full.AccountGroups[0].Priority)
	require.Nil(t, full.AccountGroups[0].Group)
	require.Nil(t, full.AccountGroups[0].Account)
}

func TestSchedulerCacheRetireAndReopenFencesOldEpochIntegration(t *testing.T) {
	ctx := context.Background()
	rdb := testRedis(t)
	cache := NewSchedulerCache(rdb)
	bucket := service.SchedulerBucket{GroupID: 77, Platform: service.PlatformAntigravity, Mode: service.SchedulerModeForced}
	account := service.Account{ID: 7701, Platform: service.PlatformAntigravity, Type: service.AccountTypeOAuth}

	oldToken, err := cache.CaptureBucketWriteToken(ctx, bucket)
	require.NoError(t, err)
	require.NoError(t, cache.SetSnapshot(ctx, bucket, oldToken, []service.Account{account}))
	require.NoError(t, cache.RetireBucket(ctx, bucket))
	require.NoError(t, cache.RetireBucket(ctx, bucket))

	_, hit, err := cache.GetSnapshot(ctx, bucket)
	require.NoError(t, err)
	require.False(t, hit)
	_, err = cache.CaptureBucketWriteToken(ctx, bucket)
	require.ErrorIs(t, err, service.ErrSchedulerBucketRetired)
	require.ErrorIs(t, cache.SetSnapshot(ctx, bucket, oldToken, []service.Account{account}), service.ErrSchedulerBucketRetired)

	newToken, err := cache.ReopenBucket(ctx, bucket)
	require.NoError(t, err)
	require.Greater(t, newToken.Epoch, oldToken.Epoch)
	require.ErrorIs(t, cache.SetSnapshot(ctx, bucket, oldToken, []service.Account{account}), service.ErrSchedulerBucketWriteFenced)
	require.NoError(t, cache.SetSnapshot(ctx, bucket, newToken, []service.Account{account}))

	snapshot, hit, err := cache.GetSnapshot(ctx, bucket)
	require.NoError(t, err)
	require.True(t, hit)
	require.Len(t, snapshot, 1)
	require.Equal(t, account.ID, snapshot[0].ID)
}

func TestSchedulerCacheGroupLifecycleLeaseOwnerAndTTLIntegration(t *testing.T) {
	ctx := context.Background()
	rdb := testRedis(t)
	cache := NewSchedulerCache(rdb)
	const groupID int64 = 78
	const ttl = 500 * time.Millisecond

	first, acquired, err := cache.TryAcquireGroupLifecycleLease(ctx, groupID, ttl)
	require.NoError(t, err)
	require.True(t, acquired)
	pttl, err := rdb.PTTL(ctx, schedulerGroupLifecycleLockKey(groupID)).Result()
	require.NoError(t, err)
	require.Positive(t, pttl)
	require.LessOrEqual(t, pttl, ttl)

	var second service.SchedulerGroupLifecycleLease
	require.Eventually(t, func() bool {
		var acquireErr error
		second, acquired, acquireErr = cache.TryAcquireGroupLifecycleLease(ctx, groupID, time.Minute)
		return acquireErr == nil && acquired
	}, 5*time.Second, 20*time.Millisecond)
	require.NotEqual(t, first.OwnerToken, second.OwnerToken)

	require.ErrorIs(t, cache.ReleaseGroupLifecycleLease(ctx, first), service.ErrSchedulerGroupLifecycleLeaseLost)
	_, acquired, err = cache.TryAcquireGroupLifecycleLease(ctx, groupID, time.Minute)
	require.NoError(t, err)
	require.False(t, acquired, "a stale release must not delete the successor lease")

	require.NoError(t, cache.ReleaseGroupLifecycleLease(ctx, second))
	require.ErrorIs(t, cache.ReleaseGroupLifecycleLease(ctx, second), service.ErrSchedulerGroupLifecycleLeaseLost)
	third, acquired, err := cache.TryAcquireGroupLifecycleLease(ctx, groupID, time.Minute)
	require.NoError(t, err)
	require.True(t, acquired)
	require.True(t, third.ValidFor(groupID))
	require.NoError(t, cache.ReleaseGroupLifecycleLease(ctx, third))
}

func TestSchedulerCacheSetOutboxWatermarkSetsTTL(t *testing.T) {
	ctx := context.Background()
	rdb := testRedis(t)
	cache := NewSchedulerCache(rdb).(*schedulerCache)

	require.NoError(t, cache.SetOutboxWatermark(ctx, 12345))
	ttl := rdb.TTL(ctx, schedulerOutboxWatermarkKey).Val()
	require.Greater(t, ttl, 0*time.Second)
}
