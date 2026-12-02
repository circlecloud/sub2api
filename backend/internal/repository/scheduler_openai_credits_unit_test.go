//go:build unit

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestSchedulerCacheOpenAICreditsRefresh(t *testing.T) {
	ctx := context.Background()
	cache := newSchedulerCacheUnit(t)
	bucket := service.SchedulerBucket{GroupID: 8, Platform: service.PlatformOpenAI, Mode: service.SchedulerModeSingle}
	snapshot := map[string]any{"credits": map[string]any{"has_credits": true}, "fetched_at": float64(time.Now().Unix())}
	account := service.Account{
		ID: 3, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
		Status: service.StatusActive, Schedulable: true,
		Credentials: map[string]any{"chatgpt_account_id": "workspace", "access_token": "secret"},
		Extra:       map[string]any{service.OpenAIAllowCreditsExtraKey: false, "codex_credits_snapshot": snapshot, "codex_credits_scope": "3:workspace"},
	}
	token, err := cache.CaptureBucketWriteToken(ctx, bucket)
	require.NoError(t, err)
	require.NoError(t, cache.SetSnapshot(ctx, bucket, token, []service.Account{account}))
	for _, allowed := range []bool{false, true, false} {
		require.True(t, shouldEnqueueSchedulerOutboxForExtraUpdates(map[string]any{service.OpenAIAllowCreditsExtraKey: allowed}))
		account.Extra[service.OpenAIAllowCreditsExtraKey] = allowed
		// Production first synchronizes the full account, then account-changed
		// outbox events rebuild immutable OpenAI compact buckets.
		require.NoError(t, cache.SetAccount(ctx, &account))
		token, err := cache.CaptureBucketWriteToken(ctx, bucket)
		require.NoError(t, err)
		require.NoError(t, cache.SetSnapshot(ctx, bucket, token, []service.Account{account}))
		candidates, hit, err := cache.GetSnapshot(ctx, bucket)
		require.NoError(t, err)
		require.True(t, hit)
		require.Len(t, candidates, 1)
		require.NotContains(t, candidates[0].Credentials, "access_token")
		full, err := cache.GetAccount(ctx, account.ID)
		require.NoError(t, err)
		require.NotNil(t, full)
		for _, cached := range []*service.Account{candidates[0], full} {
			require.Equal(t, allowed, cached.Extra[service.OpenAIAllowCreditsExtraKey])
			require.Equal(t, snapshot, cached.Extra["codex_credits_snapshot"])
			require.Equal(t, "3:workspace", cached.Extra["codex_credits_scope"])
			require.Equal(t, "workspace", cached.Credentials["chatgpt_account_id"])
		}
	}
}
