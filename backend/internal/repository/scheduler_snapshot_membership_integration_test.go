//go:build integration

package repository

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/ent/account"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestSchedulerSnapshotConfiguredMembership(t *testing.T) {
	for _, tc := range []struct {
		platform   string
		capability service.AccountInterfaceCapability
		mixed      bool
	}{
		{service.PlatformOpenAI, service.AccountInterfaceCapabilityText, false},
		{service.PlatformAnthropic, service.AccountInterfaceCapabilityAnthropicMessages, true},
		{service.PlatformGemini, service.AccountInterfaceCapabilityText, true},
	} {
		platform := tc.platform
		t.Run(platform, func(t *testing.T) {
			ctx := context.Background()
			tx := testEntTx(t)
			client := tx.Client()
			// Simple and ungrouped queries can see fixtures committed by other tests.
			// Pause those accounts inside this transaction before creating our fixtures.
			_, err := tx.ExecContext(ctx, "SET TRANSACTION ISOLATION LEVEL REPEATABLE READ")
			require.NoError(t, err)
			_, err = client.Account.Update().
				Where(account.PlatformIn(platform, service.PlatformAntigravity), account.StatusEQ(service.StatusActive), account.SchedulableEQ(true), account.DeletedAtIsNil()).
				SetSchedulable(false).
				Save(ctx)
			require.NoError(t, err)
			repo := newAccountRepositoryWithSQL(client, tx, nil)
			group := mustCreateGroup(t, client, &service.Group{Name: "snapshot-pool", Platform: platform})
			other := mustCreateGroup(t, client, &service.Group{Name: "snapshot-other", Platform: platform})
			future, past := time.Now().Add(time.Hour), time.Now().Add(-time.Hour)
			ids := make(map[int64]map[string]int64)
			for _, gid := range []int64{0, group.ID, other.ID} {
				ids[gid] = make(map[string]int64)
				for _, kind := range []string{"ready", "cooling", "expired", "manual", "disabled", "deleted", "other_platform", "mixed_on", "mixed_off"} {
					accountPlatform := platform
					if kind == "mixed_on" || kind == "mixed_off" {
						accountPlatform = service.PlatformAntigravity
					}
					if kind == "other_platform" {
						accountPlatform = service.PlatformGrok
						if platform == accountPlatform {
							accountPlatform = service.PlatformOpenAI
						}
					}
					create := client.Account.Create().SetName(fmt.Sprintf("%s-%d", kind, gid)).
						SetPlatform(accountPlatform).SetType(service.AccountTypeAPIKey).
						SetCredentials(map[string]any{}).SetExtra(map[string]any{"mixed_scheduling": kind == "mixed_on"}).
						SetStatus(service.StatusActive).SetSchedulable(kind != "manual")
					switch kind {
					case "cooling":
						create.SetRateLimitResetAt(future).SetOverloadUntil(future).SetTempUnschedulableUntil(future)
					case "expired":
						create.SetExpiresAt(past).SetAutoPauseOnExpired(true)
					case "disabled":
						create.SetStatus(service.StatusDisabled)
					case "deleted":
						create.SetDeletedAt(past)
					}
					account, err := create.Save(ctx)
					require.NoError(t, err)
					ids[gid][kind] = account.ID
					if gid > 0 {
						_, err = client.AccountGroup.Create().SetAccountID(account.ID).SetGroupID(gid).Save(ctx)
						require.NoError(t, err)
					}
				}
			}

			for _, scope := range []string{"simple", "group", "ungrouped"} {
				for _, forced := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s/forced=%t", scope, forced), func(t *testing.T) {
						cfg := &config.Config{RunMode: config.RunModeStandard}
						cfg.Gateway.Scheduling.DbFallbackEnabled = true
						var groupID *int64
						groups := []int64{0}
						if scope == "group" {
							groupID, groups = &group.ID, []int64{group.ID}
						}
						if scope == "simple" {
							cfg.RunMode = config.RunModeSimple
							groupID, groups = &group.ID, []int64{0, group.ID, other.ID}
						}
						mixed := tc.mixed && !forced
						var wantReady, wantMembers []int64
						for _, gid := range groups {
							wantReady = append(wantReady, ids[gid]["ready"])
							wantMembers = append(wantMembers, ids[gid]["ready"], ids[gid]["cooling"], ids[gid]["expired"])
							if mixed {
								wantReady = append(wantReady, ids[gid]["mixed_on"])
								wantMembers = append(wantMembers, ids[gid]["mixed_on"])
							}
						}
						bucket := service.SchedulerBucket{Platform: platform, Mode: service.SchedulerModeSingle, Capability: tc.capability}
						if scope == "group" {
							bucket.GroupID = group.ID
						}
						if forced {
							bucket.Mode = service.SchedulerModeForced
						} else if mixed {
							bucket.Mode = service.SchedulerModeMixed
						}
						rdb := testRedis(t)
						cache := NewSchedulerCache(rdb)
						svc := service.NewSchedulerSnapshotService(cache, nil, repo, nil, cfg)
						_, hit, err := cache.GetSnapshot(ctx, bucket)
						require.NoError(t, err)
						require.False(t, hit, "the fallback must start with an empty cache")

						accounts, useMixed, err := svc.ListSchedulableAccounts(ctx, groupID, platform, forced)
						require.NoError(t, err)
						require.Equal(t, mixed, useMixed)
						require.ElementsMatch(t, wantReady, accountIDs(accounts), "DB fallback eligibility")

						// A fresh cache instance with fallback disabled must read the Redis snapshot.
						cache = NewSchedulerCache(rdb)
						cacheOnly := service.NewSchedulerSnapshotService(cache, nil, nil, nil, &config.Config{RunMode: cfg.RunMode})
						accounts, useMixed, err = cacheOnly.ListSchedulableAccounts(ctx, groupID, platform, forced)
						require.NoError(t, err)
						require.Equal(t, mixed, useMixed)
						require.ElementsMatch(t, wantReady, accountIDs(accounts), "cache hit eligibility")

						members, hit, err := cache.GetSnapshot(ctx, bucket)
						require.NoError(t, err)
						require.True(t, hit, "expected snapshot for bucket %s", bucket.String())
						memberIDs := make([]int64, len(members))
						for i := range members {
							memberIDs[i] = members[i].ID
						}
						require.ElementsMatch(t, wantMembers, memberIDs, "the stored pool retains timed blocks without widening platform/group or manual eligibility")
					})
				}
			}
		})
	}
}
