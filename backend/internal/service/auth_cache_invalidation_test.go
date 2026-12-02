//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/dgraph-io/ristretto"
	"github.com/stretchr/testify/require"
)

func TestUsageService_InvalidateUsageCaches(t *testing.T) {
	invalidator := &authCacheInvalidatorStub{}
	svc := &UsageService{authCacheInvalidator: invalidator}

	svc.invalidateUsageCaches(context.Background(), 7, false)
	require.Empty(t, invalidator.userIDs)

	svc.invalidateUsageCaches(context.Background(), 7, true)
	require.Equal(t, []int64{7}, invalidator.userIDs)
}

func TestRedeemService_InvalidateRedeemCaches_AuthAndSubscriptionCaches(t *testing.T) {
	cache, err := ristretto.NewCache(&ristretto.Config{NumCounters: 1_000, MaxCost: 100, BufferItems: 64})
	require.NoError(t, err)
	t.Cleanup(cache.Close)

	invalidator := &authCacheInvalidatorStub{}
	groupID := int64(3)
	key := subCacheKey(11, groupID)
	require.True(t, cache.Set(key, &UserSubscription{ID: 42}, 1))
	cache.Wait()

	svc := &RedeemService{
		authCacheInvalidator: invalidator,
		subscriptionService:  &SubscriptionService{subCacheL1: cache},
	}
	svc.invalidateRedeemCaches(context.Background(), 11, &RedeemCode{Type: RedeemTypeBalance})
	svc.invalidateRedeemCaches(context.Background(), 11, &RedeemCode{Type: RedeemTypeConcurrency})
	svc.invalidateRedeemCaches(context.Background(), 11, &RedeemCode{Type: RedeemTypeSubscription, GroupID: &groupID})
	cache.Wait()

	require.Equal(t, []int64{11, 11, 11}, invalidator.userIDs)
	_, cached := cache.Get(key)
	require.False(t, cached, "subscription redeem must invalidate L1 only after the outer transaction commits")
}
