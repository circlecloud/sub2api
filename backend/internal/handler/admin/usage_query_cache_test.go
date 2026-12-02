package admin

import (
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/stretchr/testify/require"
)

func TestUsageStatsCacheKey_StableAndDistinct(t *testing.T) {
	start := time.Date(2026, 5, 29, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 5, 31, 0, 0, 0, 0, time.UTC)
	base := usagestats.UsageLogFilters{StartTime: &start, EndTime: &end, Model: "claude-3"}

	k1 := usageStatsCacheKey(base)
	k2 := usageStatsCacheKey(base)
	require.NotEmpty(t, k1)
	require.Equal(t, k1, k2, "same filters must produce same key")

	withDisplayCost := base
	withDisplayCost.AdminDisplayCost = true
	require.NotEqual(t, k1, usageStatsCacheKey(withDisplayCost), "display and raw costs must not share a cache key")
	withDisplayCost.AdminDisplayCost = false
	require.Equal(t, k1, usageStatsCacheKey(withDisplayCost), "explicit false preserves default cost scope")

	other := base
	other.Model = "gpt-4o"
	require.NotEqual(t, k1, usageStatsCacheKey(other), "different model must change key")

	withPayer := base
	withPayer.SubscriptionGroupID = 5
	require.NotEqual(t, k1, usageStatsCacheKey(withPayer), "payer group must change key")
	otherPayer := withPayer
	otherPayer.SubscriptionGroupID = 6
	require.NotEqual(t, usageStatsCacheKey(withPayer), usageStatsCacheKey(otherPayer))

	withUser := base
	withUser.UserID = 7
	require.NotEqual(t, k1, usageStatsCacheKey(withUser), "different user must change key")
}
