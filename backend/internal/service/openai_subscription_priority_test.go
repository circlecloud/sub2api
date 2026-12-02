package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func subscriptionPriorityTestAccount(id int64, now time.Time, reset, expiry time.Duration) Account {
	return Account{ID: id, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1,
		Credentials: map[string]any{"plan_type": "plus", "refresh_token": "test", "subscription_expires_at": now.Add(expiry).Format(time.RFC3339Nano)},
		Extra:       map[string]any{"codex_usage_updated_at": now.Format(time.RFC3339Nano), "codex_5h_reset_at": now.Add(reset).Format(time.RFC3339Nano)}}
}

func TestSubscriptionPriorityCanonicalTimes(t *testing.T) {
	now := time.Date(2026, 9, 7, 0, 0, 0, 0, time.UTC)
	a := subscriptionPriorityTestAccount(1, now, 10*time.Minute, 24*time.Hour)
	for _, tc := range []struct {
		name         string
		change       func(*Account)
		subscription bool
		reset        time.Duration
	}{
		{"canonical5h", func(a *Account) {}, true, 10 * time.Minute},
		{"webSubscription", func(a *Account) { a.Type = AccountTypeWeb }, true, 10 * time.Minute},
		{"invalidExpiry", func(a *Account) { a.Credentials["subscription_expires_at"] = "invalid" }, true, 10 * time.Minute},
		{"otherPlatform", func(a *Account) { a.Platform = PlatformAnthropic }, false, 0},
		{"nearest7d", func(a *Account) { a.Extra["codex_7d_reset_at"] = now.Add(time.Minute).Format(time.RFC3339) }, true, time.Minute},
		{"past5hUses7d", func(a *Account) {
			a.Extra["codex_5h_reset_at"] = now.Format(time.RFC3339)
			a.Extra["codex_7d_reset_at"] = now.Add(time.Hour).Format(time.RFC3339)
		}, true, time.Hour},
		{"noUpdated", func(a *Account) { delete(a.Extra, "codex_usage_updated_at") }, true, 0},
		{"stale", func(a *Account) {
			a.Extra["codex_usage_updated_at"] = now.Add(-openAIQuotaHeadroomSnapshotStaleAfter).Format(time.RFC3339)
		}, true, 0},
		{"invalid", func(a *Account) { a.Extra["codex_5h_reset_at"] = "broken" }, true, 0},
		{"past", func(a *Account) { a.Extra["codex_5h_reset_at"] = now.Add(-time.Second).Format(time.RFC3339) }, true, 0},
		{"expiryNow", func(a *Account) { a.Credentials["subscription_expires_at"] = now.Format(time.RFC3339) }, false, 0},
		{"free", func(a *Account) { a.Credentials["plan_type"] = "free" }, false, 0},
		{"apiKey", func(a *Account) { a.Type = AccountTypeAPIKey }, false, 0},
		{"unknownPlan", func(a *Account) { a.Credentials["plan_type"] = "unknown" }, true, 10 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := subscriptionPriorityTestAccount(1, now, 10*time.Minute, 24*time.Hour)
			tc.change(&b)
			key := openAISubscriptionKey(&b, now)
			require.Equal(t, tc.subscription, key.subscription)
			if tc.reset == 0 {
				require.True(t, key.reset.IsZero())
			} else {
				require.Equal(t, tc.reset, key.reset.Sub(now))
			}
		})
	}
	delete(a.Credentials, "subscription_expires_at")
	a.Credentials["expires_at"] = now.Add(time.Hour).Format(time.RFC3339)
	a.ExpiresAt = &now
	require.True(t, openAISubscriptionKey(&a, now).expiry.IsZero())
	require.True(t, openAISubscriptionKey(&a, now).subscription)
	a.Credentials["subscription_expires_at"] = "2026-09-08T08:00:00+08:00"
	require.True(t, openAISubscriptionKey(&a, now).expiry.Equal(now.Add(24*time.Hour)))
}

func TestSubscriptionPrioritySubscriptionPredicateAndExpiry(t *testing.T) {
	now := time.Date(2026, 9, 7, 0, 0, 0, 0, time.UTC)
	for _, accountType := range []string{AccountTypeOAuth, AccountTypeWeb, AccountTypeAPIKey} {
		for _, plan := range []string{"student", "future_paid_plan", "free", "abnormal", ""} {
			for _, expiry := range []struct {
				name string
				raw  string
				past bool
			}{
				{"valid", now.Add(time.Hour).Format(time.RFC3339Nano), false},
				{"expired", now.Add(-time.Second).Format(time.RFC3339Nano), true},
				{"expiresNow", now.Format(time.RFC3339Nano), true},
				{"missing", "", false},
				{"invalid", "invalid", false},
			} {
				t.Run(fmt.Sprintf("%s/plan=%s/%s", accountType, plan, expiry.name), func(t *testing.T) {
					a := subscriptionPriorityTestAccount(1, now, 10*time.Minute, time.Hour)
					a.Type = accountType
					a.Credentials["plan_type"] = plan
					delete(a.Credentials, "subscription_expires_at")
					if expiry.raw != "" {
						a.Credentials["subscription_expires_at"] = expiry.raw
					}
					// Local and token expiry must not replace subscription expiry.
					a.ExpiresAt = &now
					a.Credentials["expires_at"] = now.Add(-time.Hour).Format(time.RFC3339Nano)
					paid := accountType != AccountTypeAPIKey && (plan == "student" || plan == "future_paid_plan")
					require.Equal(t, paid, a.IsOpenAIChatGPTSubscription(), "global predicate must remain expiry-independent")
					key := openAISubscriptionKey(&a, now)
					require.Equal(t, paid && !expiry.past, key.subscription)
					if !paid || expiry.past {
						require.Equal(t, openAISubscriptionPriorityKey{}, key)
					} else {
						require.Equal(t, now.Add(10*time.Minute), key.reset)
						if expiry.name == "valid" {
							require.Equal(t, now.Add(time.Hour), key.expiry)
						} else {
							require.True(t, key.expiry.IsZero())
						}
					}
				})
			}
		}
	}
}

func TestSubscriptionPrioritySelectionOrderBeforeTopK(t *testing.T) {
	now := time.Now()
	a := subscriptionPriorityTestAccount(1, now, 10*time.Minute, 20*24*time.Hour)
	b := subscriptionPriorityTestAccount(2, now, 30*time.Minute, 24*time.Hour)
	a.Priority = 999
	cfg := &config.Config{}
	cfg.Gateway.OpenAIWS.LBTopK = 1
	scheduler := newDefaultOpenAIAccountScheduler(&OpenAIGatewayService{cfg: cfg}, nil).(*defaultOpenAIAccountScheduler)
	for _, tc := range []struct {
		reset, expiry bool
		want          int64
	}{{true, true, 1}, {true, false, 1}, {false, true, 2}, {false, false, 2}} {
		req := OpenAIAccountScheduleRequest{Platform: PlatformOpenAI, SessionSchedulingMode: OpenAISchedulingSubscriptionPriority, LegacyLoadAwareness: true, subscriptionPriorityNow: now,
			subscriptionPrioritySettings: OpenAISessionSchedulingSettings{SubscriptionPriorityResetEnabled: tc.reset, SubscriptionPriorityExpiryEnabled: tc.expiry}}
		plan := openAIAccountLoadPlan{topK: 1, candidates: []openAIAccountCandidateScore{{account: &b, score: 100, loadInfo: &AccountLoadInfo{}}, {account: &a, score: 1, loadInfo: &AccountLoadInfo{}}}}
		order := scheduler.buildOpenAISelectionOrder(req, plan)
		require.Len(t, order, 2)
		require.Equal(t, tc.want, order[0].account.ID)
	}
}

func TestSubscriptionPriorityRuntimeSwitches(t *testing.T) {
	for _, tc := range []struct {
		reset, expiry bool
		want          int64
	}{{true, true, 101}, {true, false, 101}, {false, true, 102}, {false, false, 102}} {
		t.Run(fmt.Sprintf("reset=%t/expiry=%t", tc.reset, tc.expiry), func(t *testing.T) {
			gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
			t.Cleanup(func() { gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil)) })
			now := time.Now()
			a := subscriptionPriorityTestAccount(101, now, 10*time.Minute, 20*24*time.Hour)
			b := subscriptionPriorityTestAccount(102, now, 30*time.Minute, 24*time.Hour)
			a.Priority = 999
			cfg := &config.Config{}
			cfg.Gateway.OpenAIWS.LBTopK = 1
			settings := NewSettingService(&gatewayForwardingSettingRepoStub{values: map[string]string{
				SettingKeyOpenAISchedulingMode:                    OpenAISchedulingSubscriptionPriority,
				SettingKeyOpenAISubscriptionPriorityResetEnabled:  fmt.Sprint(tc.reset),
				SettingKeyOpenAISubscriptionPriorityExpiryEnabled: fmt.Sprint(tc.expiry),
			}}, cfg)
			svc := &OpenAIGatewayService{cfg: cfg, settingService: settings, accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{b, a}}, concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{})}
			selection, _, err := newDefaultOpenAIAccountScheduler(svc, nil).Select(context.Background(), OpenAIAccountScheduleRequest{Platform: PlatformOpenAI, RequestedModel: "gpt-5.1", LegacyLoadAwareness: true})
			require.NoError(t, err)
			require.NotNil(t, selection)
			defer releaseOpenAIAccountSelection(selection)
			require.Equal(t, tc.want, selection.Account.ID)
		})
	}
}

func TestSubscriptionPriorityBusyFallbackAndFreshRetry(t *testing.T) {
	for _, tc := range []struct {
		name    string
		results map[int64]bool
		seq     map[int64][]bool
		want    int64
		wait    bool
	}{
		{"nextSubscriptionAfterRace", map[int64]bool{101: false}, nil, 102, false},
		{"ordinaryImmediateBeforeSubscriptionWait", map[int64]bool{101: false, 102: false}, nil, 103, false},
		{"subscriptionWaitBeforeOrdinary", map[int64]bool{101: false, 102: false, 103: false}, nil, 101, true},
		{"freshRetryKeepsDateOrder", map[int64]bool{101: false, 102: false}, map[int64][]bool{101: {false, true}}, 101, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now()
			a := subscriptionPriorityTestAccount(101, now, 10*time.Minute, 20*24*time.Hour)
			b := subscriptionPriorityTestAccount(102, now, 30*time.Minute, 24*time.Hour)
			regular := Account{ID: 103, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1}
			svc := &OpenAIGatewayService{cfg: &config.Config{}, accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{regular, b, a}}, concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{acquireResults: tc.results, acquireResultSeq: tc.seq})}
			selection, _, err := newDefaultOpenAIAccountScheduler(svc, nil).Select(context.Background(), OpenAIAccountScheduleRequest{Platform: PlatformOpenAI, RequestedModel: "gpt-5.1", SessionSchedulingMode: OpenAISchedulingSubscriptionPriority})
			require.NoError(t, err)
			require.NotNil(t, selection)
			defer releaseOpenAIAccountSelection(selection)
			require.Equal(t, tc.want, selection.Account.ID)
			require.Equal(t, !tc.wait, selection.Acquired)
		})
	}
}

type subscriptionPrioritySessionCache struct {
	schedulerTestGatewayCache
	counts map[int64]int64
}

func (c *subscriptionPrioritySessionCache) GetOpenAISession(context.Context, int64, string) (int64, error) {
	return 0, nil
}
func (c *subscriptionPrioritySessionCache) CountOpenAISessions(_ context.Context, id int64) (int64, error) {
	return c.counts[id], nil
}
func (c *subscriptionPrioritySessionCache) AdmitOpenAISession(context.Context, int64, string, int64, int64, int64, int, int) (OpenAISessionAdmission, error) {
	return OpenAISessionAdmitted, nil
}
func (c *subscriptionPrioritySessionCache) DeleteOpenAISession(context.Context, int64, string, int64) (bool, error) {
	return true, nil
}

func TestSubscriptionPriorityFullSessionCapacityCannotWait(t *testing.T) {
	for _, busy := range []bool{false, true} {
		t.Run(fmt.Sprintf("busy=%t", busy), func(t *testing.T) {
			now := time.Now()
			a := subscriptionPriorityTestAccount(101, now, time.Minute, time.Hour)
			regular := Account{ID: 103, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1}
			cache := &subscriptionPrioritySessionCache{counts: map[int64]int64{101: 1}}
			svc := &OpenAIGatewayService{cfg: &config.Config{}, cache: cache, accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{a, regular}}, concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{acquireResults: map[int64]bool{101: !busy, 103: !busy}})}
			selection, _, err := newDefaultOpenAIAccountScheduler(svc, nil).Select(context.Background(), OpenAIAccountScheduleRequest{Platform: PlatformOpenAI, RequestedModel: "gpt-5.1", SessionHash: "new-session", SessionSchedulingMode: OpenAISchedulingSubscriptionPriority})
			require.NoError(t, err)
			require.NotNil(t, selection)
			defer releaseOpenAIAccountSelection(selection)
			require.Equal(t, int64(103), selection.Account.ID)
			require.Equal(t, !busy, selection.Acquired)
		})
	}
}

func TestSubscriptionPriorityWarmPoolLayers(t *testing.T) {
	for _, warmSubscription := range []bool{false, true} {
		t.Run(fmt.Sprintf("warmSubscription=%t", warmSubscription), func(t *testing.T) {
			resetOpenAIAdvancedSchedulerSettingCacheForTest()
			now := time.Now()
			groupID := int64(81701)
			a := subscriptionPriorityTestAccount(101, now, 10*time.Minute, 20*24*time.Hour)
			b := subscriptionPriorityTestAccount(102, now, 30*time.Minute, 24*time.Hour)
			regular := subscriptionPriorityTestAccount(103, now, time.Minute, time.Hour)
			regular.Credentials["plan_type"] = "free"
			accounts := []Account{regular, b, a}
			for i := range accounts {
				accounts[i].GroupIDs = []int64{groupID}
				accounts[i].Groups = []*Group{{ID: groupID, Platform: PlatformOpenAI}}
			}
			cfg := newOpenAIWarmPoolTestConfig()
			svc := newOpenAIWarmPoolTestService(cfg, accounts, stubConcurrencyCache{})
			pool := svc.getOpenAIWarmPool()
			defer pool.Stop()
			pool.accountState(103).finishSuccess(now, pool.config().GlobalEntryTTL)
			require.True(t, pool.bucketState(groupID).promote(103, now, pool.config().BucketEntryTTL))
			want := int64(101)
			if warmSubscription {
				pool.accountState(102).finishSuccess(now, pool.config().GlobalEntryTTL)
				require.True(t, pool.bucketState(groupID).promote(102, now, pool.config().BucketEntryTTL))
				want = 102
			}
			selection, _, err := newDefaultOpenAIAccountScheduler(svc, nil).Select(context.Background(), OpenAIAccountScheduleRequest{GroupID: &groupID, Platform: PlatformOpenAI, RequestedModel: "gpt-5.1", SessionSchedulingMode: OpenAISchedulingSubscriptionPriority})
			require.NoError(t, err)
			require.NotNil(t, selection)
			defer releaseOpenAIAccountSelection(selection)
			require.Equal(t, want, selection.Account.ID)
		})
	}
}

func TestSubscriptionPrioritySchedulerSelect(t *testing.T) {
	now := time.Now()
	a := subscriptionPriorityTestAccount(101, now, 10*time.Minute, 20*24*time.Hour)
	b := subscriptionPriorityTestAccount(102, now, 30*time.Minute, 24*time.Hour)
	a.Priority = 999
	regular := Account{ID: 103, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1}
	for _, legacy := range []bool{false, true} {
		for _, oldSubscription := range []bool{false, true} {
			t.Run(fmt.Sprintf("legacy=%t/oldSubscription=%t", legacy, oldSubscription), func(t *testing.T) {
				cfg := &config.Config{}
				cfg.Gateway.OpenAIWS.LBTopK = 1
				svc := &OpenAIGatewayService{cfg: cfg, accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{regular, b, a}}, concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{})}
				scheduler := newDefaultOpenAIAccountScheduler(svc, nil)
				selection, _, err := scheduler.Select(context.Background(), OpenAIAccountScheduleRequest{Platform: PlatformOpenAI, RequestedModel: "gpt-5.1", SessionSchedulingMode: OpenAISchedulingSubscriptionPriority, LegacyLoadAwareness: legacy, SubscriptionPriority: oldSubscription})
				require.NoError(t, err)
				require.NotNil(t, selection)
				defer releaseOpenAIAccountSelection(selection)
				require.Equal(t, a.ID, selection.Account.ID)
			})
		}
	}
}
