package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestAccountOpenAIImageSizeTiers(t *testing.T) {
	cases := []struct {
		name  string
		extra map[string]any
		want  []string
	}{
		{name: "missing", extra: nil, want: nil},
		{name: "empty", extra: map[string]any{AccountExtraOpenAIImageSizeTiers: []any{}}, want: nil},
		{name: "all tiers", extra: map[string]any{AccountExtraOpenAIImageSizeTiers: []any{"4K", "1K", "2K"}}, want: nil},
		{name: "unknown only", extra: map[string]any{AccountExtraOpenAIImageSizeTiers: []any{"8K", 4}}, want: nil},
		{name: "not a list", extra: map[string]any{AccountExtraOpenAIImageSizeTiers: "4K"}, want: nil},
		{name: "ordered and case-insensitive", extra: map[string]any{AccountExtraOpenAIImageSizeTiers: []any{" 2k", "1K", "2K"}}, want: []string{"1K", "2K"}},
		{name: "string slice", extra: map[string]any{AccountExtraOpenAIImageSizeTiers: []string{"4K"}}, want: []string{"4K"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			account := &Account{Platform: PlatformOpenAI, Extra: tc.extra}
			require.Equal(t, tc.want, account.OpenAIImageSizeTiers())
		})
	}

	lowOnly := &Account{Extra: map[string]any{AccountExtraOpenAIImageSizeTiers: []any{"1K", "2K"}}}
	require.True(t, lowOnly.SupportsOpenAIImageSizeTier("2K"))
	require.False(t, lowOnly.SupportsOpenAIImageSizeTier("4K"))
	require.True(t, (&Account{}).SupportsOpenAIImageSizeTier("4K"))
}

func TestAccountOpenAIImageTestSize(t *testing.T) {
	require.Empty(t, (&Account{}).OpenAIImageTestSize())
	require.Equal(t, "1024x1024", (&Account{Extra: map[string]any{AccountExtraOpenAIImageSizeTiers: []any{"2K", "1K"}}}).OpenAIImageTestSize())
	require.Equal(t, "1536x1024", (&Account{Extra: map[string]any{AccountExtraOpenAIImageSizeTiers: []any{"2K", "4K"}}}).OpenAIImageTestSize())
	require.Equal(t, "3840x2160", (&Account{Extra: map[string]any{AccountExtraOpenAIImageSizeTiers: []any{"4K"}}}).OpenAIImageTestSize())
}

func TestOpenAIResponsesImageRequestSize(t *testing.T) {
	require.Equal(t, "3840x2160", OpenAIResponsesImageRequestSize([]byte(`{"model":"gpt-5.4","tools":[{"type":"web_search"},{"type":"image_generation","size":"3840x2160"}]}`)))
	require.Equal(t, "1024x1024", OpenAIResponsesImageRequestSize([]byte(`{"model":"gpt-5.4","size":"1024x1024","tools":[{"type":"image_generation"}]}`)))
	require.Empty(t, OpenAIResponsesImageRequestSize([]byte(`{"model":"gpt-5.4","tools":[{"type":"image_generation"}]}`)))
}

func newOpenAIImageSizeTestAccount(id int64, priority int, tiers ...string) Account {
	extra := map[string]any{}
	if len(tiers) > 0 {
		values := make([]any, 0, len(tiers))
		for _, tier := range tiers {
			values = append(values, tier)
		}
		extra[AccountExtraOpenAIImageSizeTiers] = values
	}
	return Account{
		ID:          id,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    priority,
		Extra:       extra,
	}
}

type openAIImageSizeSchedulerMode struct {
	name      string
	advanced  bool
	loadBatch bool
}

var openAIImageSizeSchedulerModes = []openAIImageSizeSchedulerMode{
	{name: "advanced", advanced: true, loadBatch: true},
	{name: "legacy_load_batch", loadBatch: true},
	{name: "legacy_sequential"},
}

func newOpenAIImageSizeSchedulerTestService(mode openAIImageSizeSchedulerMode, accounts []Account, cache *schedulerTestGatewayCache, concurrency schedulerTestConcurrencyCache) *OpenAIGatewayService {
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.LoadBatchEnabled = mode.loadBatch
	cfg.Gateway.Scheduling.StickySessionMaxWaiting = 3
	cfg.Gateway.Scheduling.FallbackMaxWaiting = 3
	if cache == nil {
		cache = &schedulerTestGatewayCache{}
	}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              cache,
		cfg:                cfg,
		concurrencyService: NewConcurrencyService(concurrency),
	}
	if mode.advanced {
		svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService("true")
	} else {
		svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService("false")
	}
	return svc
}

func selectOpenAIImageSizeTestAccount(t *testing.T, svc *OpenAIGatewayService, groupID int64, sessionHash string, size string) (*AccountSelectionResult, error) {
	t.Helper()
	ctx := WithOpenAIImageSizeRouting(context.Background(), size)
	selection, _, err := svc.SelectAccountWithSchedulerForImages(ctx, &groupID, sessionHash, "gpt-image-2", nil, OpenAIImagesCapabilityNative)
	return selection, err
}

func TestSelectAccountWithSchedulerForImages_ExplicitSizeFiltersByTier(t *testing.T) {
	for _, mode := range openAIImageSizeSchedulerModes {
		t.Run(mode.name, func(t *testing.T) {
			groupID := int64(93001)
			accounts := []Account{
				newOpenAIImageSizeTestAccount(81001, 0, "1K", "2K"),
				newOpenAIImageSizeTestAccount(81002, 5, "4K"),
			}
			svc := newOpenAIImageSizeSchedulerTestService(mode, accounts, nil, schedulerTestConcurrencyCache{})

			selection, err := selectOpenAIImageSizeTestAccount(t, svc, groupID, "", "3840x2160")
			require.NoError(t, err)
			require.Equal(t, int64(81002), selection.Account.ID)

			selection, err = selectOpenAIImageSizeTestAccount(t, svc, groupID, "", "1536x1024")
			require.NoError(t, err)
			require.Equal(t, int64(81001), selection.Account.ID)

			selection, err = selectOpenAIImageSizeTestAccount(t, svc, groupID, "", "4K")
			require.NoError(t, err)
			require.Equal(t, int64(81002), selection.Account.ID)
		})
	}
}

func TestSelectAccountWithSchedulerForImages_ExplicitSizeWithoutTierAccountFails(t *testing.T) {
	for _, mode := range openAIImageSizeSchedulerModes {
		t.Run(mode.name, func(t *testing.T) {
			groupID := int64(93002)
			accounts := []Account{
				newOpenAIImageSizeTestAccount(81011, 0, "1K", "2K"),
				newOpenAIImageSizeTestAccount(81012, 0, "2K"),
			}
			svc := newOpenAIImageSizeSchedulerTestService(mode, accounts, nil, schedulerTestConcurrencyCache{})

			selection, err := selectOpenAIImageSizeTestAccount(t, svc, groupID, "", "2880x2880")
			require.Error(t, err)
			require.True(t, errors.Is(err, ErrNoAvailableAccounts))
			require.Nil(t, selection)
		})
	}
}

func TestSelectAccountWithSchedulerForImages_UnspecifiedSizePreferenceOrder(t *testing.T) {
	cases := []struct {
		name     string
		accounts []Account
		want     int64
	}{
		{
			name: "unrestricted first",
			accounts: []Account{
				newOpenAIImageSizeTestAccount(81021, 0, "4K"),
				newOpenAIImageSizeTestAccount(81022, 0, "1K", "2K"),
				newOpenAIImageSizeTestAccount(81023, 9),
			},
			want: 81023,
		},
		{
			name: "then 4K",
			accounts: []Account{
				newOpenAIImageSizeTestAccount(81031, 0, "1K", "2K"),
				newOpenAIImageSizeTestAccount(81032, 9, "2K", "4K"),
			},
			want: 81032,
		},
		{
			name: "then 2K",
			accounts: []Account{
				newOpenAIImageSizeTestAccount(81041, 0, "1K"),
				newOpenAIImageSizeTestAccount(81042, 9, "2K"),
			},
			want: 81042,
		},
		{
			name: "then 1K",
			accounts: []Account{
				newOpenAIImageSizeTestAccount(81051, 0, "1K"),
			},
			want: 81051,
		},
	}
	for _, mode := range openAIImageSizeSchedulerModes {
		for _, tc := range cases {
			t.Run(mode.name+"/"+tc.name, func(t *testing.T) {
				svc := newOpenAIImageSizeSchedulerTestService(mode, tc.accounts, nil, schedulerTestConcurrencyCache{})
				for _, size := range []string{"", "auto"} {
					selection, err := selectOpenAIImageSizeTestAccount(t, svc, 93003, "", size)
					require.NoError(t, err, size)
					require.Equal(t, tc.want, selection.Account.ID, size)
				}
			})
		}
	}
}

func TestSelectAccountWithSchedulerForImages_UnspecifiedSizeSkipsBusyPreferredAccount(t *testing.T) {
	for _, mode := range openAIImageSizeSchedulerModes {
		t.Run(mode.name, func(t *testing.T) {
			accounts := []Account{
				newOpenAIImageSizeTestAccount(81061, 0),
				newOpenAIImageSizeTestAccount(81062, 9, "4K"),
			}
			concurrency := schedulerTestConcurrencyCache{acquireResults: map[int64]bool{81061: false}}
			svc := newOpenAIImageSizeSchedulerTestService(mode, accounts, nil, concurrency)

			selection, err := selectOpenAIImageSizeTestAccount(t, svc, 93004, "", "")
			require.NoError(t, err)
			require.Equal(t, int64(81062), selection.Account.ID)
			require.True(t, selection.Acquired)
		})
	}
}

func TestSelectAccountWithSchedulerForImages_UnspecifiedSizeSkipsBusyPreferredAccountWithSession(t *testing.T) {
	for _, mode := range openAIImageSizeSchedulerModes {
		t.Run(mode.name, func(t *testing.T) {
			groupID := int64(93009)
			accounts := []Account{
				newOpenAIImageSizeTestAccount(81111, 0),
				newOpenAIImageSizeTestAccount(81112, 9, "4K"),
			}
			for i := range accounts {
				accounts[i].GroupIDs = []int64{groupID}
			}
			cache := &schedulerTestGatewayCache{}
			concurrency := schedulerTestConcurrencyCache{acquireResults: map[int64]bool{81111: false}}
			svc := newOpenAIImageSizeSchedulerTestService(mode, accounts, cache, concurrency)

			selection, err := selectOpenAIImageSizeTestAccount(t, svc, groupID, "image-size-busy-session", "")
			require.NoError(t, err)
			require.Equal(t, int64(81112), selection.Account.ID)
			require.True(t, selection.Acquired)
		})
	}
}

func TestSelectAccountWithSchedulerForImages_SpilloverToRestrictedAccountKeepsStickyBinding(t *testing.T) {
	for _, mode := range openAIImageSizeSchedulerModes {
		t.Run(mode.name, func(t *testing.T) {
			groupID := int64(93011)
			sessionHash := "image-size-spillover"
			accounts := []Account{
				newOpenAIImageSizeTestAccount(81131, 0),
				newOpenAIImageSizeTestAccount(81132, 9, "4K"),
			}
			for i := range accounts {
				accounts[i].GroupIDs = []int64{groupID}
			}
			cache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:" + sessionHash: 81131}}
			concurrency := schedulerTestConcurrencyCache{
				acquireResults: map[int64]bool{81131: false},
				waitCounts:     map[int64]int{81131: 3},
				loadMap:        map[int64]*AccountLoadInfo{81131: {AccountID: 81131, LoadRate: 100, WaitingCount: 3}},
			}
			svc := newOpenAIImageSizeSchedulerTestService(mode, accounts, cache, concurrency)

			selection, err := selectOpenAIImageSizeTestAccount(t, svc, groupID, sessionHash, "")
			require.NoError(t, err)
			require.NotNil(t, selection.Account)
			require.Equal(t, int64(81131), cache.sessionBindings["openai:"+sessionHash], "a spillover pick must not rebind the session")
			if mode.loadBatch {
				require.Equal(t, int64(81132), selection.Account.ID)
				require.True(t, selection.Acquired)
			}
		})
	}
}

func TestSelectAccountWithSchedulerForImages_SpilloverWithoutBindingBindsServedAccount(t *testing.T) {
	for _, mode := range openAIImageSizeSchedulerModes {
		t.Run(mode.name, func(t *testing.T) {
			groupID := int64(93012)
			sessionHash := "image-size-spillover-unbound"
			accounts := []Account{
				newOpenAIImageSizeTestAccount(81141, 0),
				newOpenAIImageSizeTestAccount(81142, 9, "4K"),
			}
			for i := range accounts {
				accounts[i].GroupIDs = []int64{groupID}
			}
			cache := &schedulerTestGatewayCache{}
			concurrency := schedulerTestConcurrencyCache{
				acquireResults: map[int64]bool{81141: false},
				waitCounts:     map[int64]int{81141: 3},
				loadMap:        map[int64]*AccountLoadInfo{81141: {AccountID: 81141, LoadRate: 100, WaitingCount: 3}},
			}
			svc := newOpenAIImageSizeSchedulerTestService(mode, accounts, cache, concurrency)

			selection, err := selectOpenAIImageSizeTestAccount(t, svc, groupID, sessionHash, "")
			require.NoError(t, err)
			require.Equal(t, int64(81142), selection.Account.ID)
			require.Equal(t, int64(81142), cache.sessionBindings["openai:"+sessionHash])
		})
	}
}

func TestSelectAccountWithSchedulerForImages_SpilloverReplacesClearedStaleBinding(t *testing.T) {
	for _, mode := range openAIImageSizeSchedulerModes {
		t.Run(mode.name, func(t *testing.T) {
			groupID := int64(93014)
			sessionHash := "image-size-spillover-stale"
			accounts := []Account{
				newOpenAIImageSizeTestAccount(81161, 0),
				newOpenAIImageSizeTestAccount(81162, 9, "4K"),
				newOpenAIImageSizeTestAccount(81163, 0),
			}
			accounts[2].Schedulable = false
			for i := range accounts {
				accounts[i].GroupIDs = []int64{groupID}
			}
			cache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:" + sessionHash: 81163}}
			concurrency := schedulerTestConcurrencyCache{
				acquireResults: map[int64]bool{81161: false},
				waitCounts:     map[int64]int{81161: 3},
				loadMap:        map[int64]*AccountLoadInfo{81161: {AccountID: 81161, LoadRate: 100, WaitingCount: 3}},
			}
			svc := newOpenAIImageSizeSchedulerTestService(mode, accounts, cache, concurrency)

			selection, err := selectOpenAIImageSizeTestAccount(t, svc, groupID, sessionHash, "")
			require.NoError(t, err)
			require.Equal(t, int64(81162), selection.Account.ID)
			require.True(t, selection.Acquired)
			require.Equal(t, int64(81162), cache.sessionBindings["openai:"+sessionHash], "a binding that is no longer usable is replaced by the served account")
		})
	}
}

func TestSelectAccountWithSchedulerForImages_AllPassesQueuedKeepBindingOnReturnedAccount(t *testing.T) {
	for _, mode := range openAIImageSizeSchedulerModes {
		t.Run(mode.name, func(t *testing.T) {
			groupID := int64(93015)
			sessionHash := "image-size-all-queued"
			accounts := []Account{
				newOpenAIImageSizeTestAccount(81171, 0),
				newOpenAIImageSizeTestAccount(81172, 9, "4K"),
			}
			for i := range accounts {
				accounts[i].GroupIDs = []int64{groupID}
			}
			cache := &schedulerTestGatewayCache{}
			concurrency := schedulerTestConcurrencyCache{
				acquireResults: map[int64]bool{81171: false, 81172: false},
				waitCounts:     map[int64]int{81171: 3, 81172: 3},
				loadMap: map[int64]*AccountLoadInfo{
					81171: {AccountID: 81171, LoadRate: 100, WaitingCount: 3},
					81172: {AccountID: 81172, LoadRate: 100, WaitingCount: 3},
				},
			}
			svc := newOpenAIImageSizeSchedulerTestService(mode, accounts, cache, concurrency)

			selection, err := selectOpenAIImageSizeTestAccount(t, svc, groupID, sessionHash, "")
			require.NoError(t, err)
			require.Equal(t, int64(81171), selection.Account.ID)
			require.NotNil(t, selection.WaitPlan)
			bound, ok := cache.sessionBindings["openai:"+sessionHash]
			if mode.loadBatch {
				require.False(t, ok, "a queued selection does not bind the session")
			} else {
				require.Equal(t, int64(81171), bound, "eager sequential binding stays on the returned queued account")
			}
		})
	}
}

func TestSelectAccountWithSchedulerForImages_UnspecifiedSizePrefersHealthyProxyOverQuarantinedUnrestricted(t *testing.T) {
	for _, mode := range openAIImageSizeSchedulerModes {
		t.Run(mode.name, func(t *testing.T) {
			quarantinedProxy := int64(71)
			healthyProxy := int64(72)
			unrestricted := newOpenAIImageSizeTestAccount(81121, 0)
			unrestricted.ProxyID = &quarantinedProxy
			highOnly := newOpenAIImageSizeTestAccount(81122, 9, "4K")
			highOnly.ProxyID = &healthyProxy
			svc := newOpenAIImageSizeSchedulerTestService(mode, []Account{unrestricted, highOnly}, nil, schedulerTestConcurrencyCache{})
			svc.openaiProxyStreamCircuit = newOpenAIProxyStreamCircuit(openAIProxyStreamCircuitSettings{
				failureThreshold: 1,
				failureWindow:    time.Minute,
				quarantineTTL:    10 * time.Minute,
				maxEntries:       16,
			})
			svc.openaiProxyStreamCircuit.recordFailure(quarantinedProxy, time.Now())

			selection, err := selectOpenAIImageSizeTestAccount(t, svc, 93010, "", "")
			require.NoError(t, err)
			require.Equal(t, int64(81122), selection.Account.ID, "a restricted account on a healthy proxy beats the quarantine fail-open")

			svc.accountRepo = schedulerTestOpenAIAccountRepo{accounts: []Account{unrestricted}}
			selection, err = selectOpenAIImageSizeTestAccount(t, svc, 93010, "", "")
			require.NoError(t, err)
			require.Equal(t, int64(81121), selection.Account.ID, "fail-open still serves when nothing else can")
		})
	}
}

func TestSelectAccountWithSchedulerForImages_StickyAccountUnderSizeRouting(t *testing.T) {
	for _, mode := range openAIImageSizeSchedulerModes {
		t.Run(mode.name, func(t *testing.T) {
			groupID := int64(93005)
			sessionHash := "image-size-sticky"
			accounts := []Account{
				newOpenAIImageSizeTestAccount(81071, 0),
				newOpenAIImageSizeTestAccount(81072, 9, "1K", "2K"),
			}
			for i := range accounts {
				accounts[i].GroupIDs = []int64{groupID}
			}
			cache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{
				"openai:" + sessionHash: 81072,
			}}
			svc := newOpenAIImageSizeSchedulerTestService(mode, accounts, cache, schedulerTestConcurrencyCache{})

			selection, err := selectOpenAIImageSizeTestAccount(t, svc, groupID, sessionHash, "")
			require.NoError(t, err)
			require.Equal(t, int64(81072), selection.Account.ID, "unspecified size keeps the sticky account")

			cache.sessionBindings["openai:"+sessionHash] = 81072
			selection, err = selectOpenAIImageSizeTestAccount(t, svc, groupID, sessionHash, "3840x2160")
			require.NoError(t, err)
			require.Equal(t, int64(81071), selection.Account.ID, "explicit 4K leaves a 1K/2K-only sticky account")
		})
	}
}

func TestSelectAccountWithSchedulerForImages_EndpointSizeContextKeepsSticky(t *testing.T) {
	for _, mode := range openAIImageSizeSchedulerModes {
		t.Run(mode.name, func(t *testing.T) {
			groupID := int64(93016)
			sessionHash := "endpoint-image-size-sticky"
			accounts := []Account{newOpenAIImageSizeTestAccount(81201, 0), newOpenAIImageSizeTestAccount(81202, 10, "1K")}
			for i := range accounts {
				accounts[i].GroupIDs = []int64{groupID}
			}
			cache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:" + sessionHash: 81202}}
			svc := newOpenAIImageSizeSchedulerTestService(mode, accounts, cache, schedulerTestConcurrencyCache{})
			ctx := WithOpenAIImageSizeRouting(context.Background(), "auto")
			selection, decision, err := svc.SelectAccountWithSchedulerForEndpointAndImages(ctx, &groupID, "", sessionHash, "gpt-image-2", nil, OpenAIUpstreamTransportHTTPSSE, OpenAIEndpointCapabilityResponsesNative, OpenAIImagesCapabilityNative)
			require.NoError(t, err)
			require.NotNil(t, selection)
			require.Equal(t, int64(81202), selection.Account.ID)
			require.True(t, decision.StickySessionHit)
			require.Equal(t, int64(81202), cache.sessionBindings["openai:"+sessionHash])
		})
	}
}

func TestSelectAccountWithSchedulerForImages_TaskStickyWithinPriority(t *testing.T) {
	for _, mode := range openAIImageSizeSchedulerModes {
		for _, tc := range []struct {
			name           string
			stickyPriority int
			wantAccount    int64
		}{
			{name: "same_priority_affinity", wantAccount: 81212},
			{name: "administrator_priority_first", stickyPriority: 10, wantAccount: 81211},
		} {
			t.Run(mode.name+"/"+tc.name, func(t *testing.T) {
				groupID := int64(93017)
				sessionHash := "task-priority-sticky"
				accounts := []Account{newOpenAIImageSizeTestAccount(81211, 0), newOpenAIImageSizeTestAccount(81212, tc.stickyPriority)}
				for i := range accounts {
					accounts[i].GroupIDs = []int64{groupID}
				}
				cache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:" + sessionHash: 81212}}
				svc := newOpenAIImageSizeSchedulerTestService(mode, accounts, cache, schedulerTestConcurrencyCache{})
				task := &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, Model: "gpt-image-2", Prompt: "draw", Endpoint: openAIImagesGenerationsEndpoint, N: 1}
				requirements := NewOpenAIImageSchedulingRequirements(task, "", false, nil)
				selection, decision, _, err := svc.SelectAccountWithSchedulerForImageTask(context.Background(), &groupID, sessionHash, task.Model, nil, requirements)
				require.NoError(t, err)
				require.NotNil(t, selection)
				require.Equal(t, tc.wantAccount, selection.Account.ID)
				require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
				require.Positive(t, cache.getSessionCalls["openai:"+sessionHash])
			})
		}
	}
}

func TestSelectAccountWithSchedulerForImages_TaskQueueDefersStickyBinding(t *testing.T) {
	for _, mode := range openAIImageSizeSchedulerModes {
		t.Run(mode.name, func(t *testing.T) {
			groupID := int64(93018)
			sessionHash := "task-queued-sticky"
			account := newOpenAIImageSizeTestAccount(81221, 0)
			account.GroupIDs = []int64{groupID}
			cache := &schedulerTestGatewayCache{}
			svc := newOpenAIImageSizeSchedulerTestService(mode, []Account{account}, cache, schedulerTestConcurrencyCache{acquireResults: map[int64]bool{account.ID: false}})
			task := &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, Model: "gpt-image-2", Prompt: "draw", Endpoint: openAIImagesGenerationsEndpoint, N: 1}
			ctx := WithOpenAIImageSizeRouting(context.Background(), "auto")
			selection, _, _, err := svc.SelectAccountWithSchedulerForImageTask(ctx, &groupID, sessionHash, task.Model, nil, NewOpenAIImageSchedulingRequirements(task, "", false, nil))
			require.NoError(t, err)
			require.NotNil(t, selection)
			require.NotNil(t, selection.WaitPlan)
			require.Equal(t, account.ID, selection.Account.ID)
			require.Zero(t, cache.sessionBindings["openai:"+sessionHash])
			require.Zero(t, cache.setSessionCalls["openai:"+sessionHash])
		})
	}
}

func TestSelectAccountWithSchedulerForImages_BusyStickyAccountMatchesUnroutedSelection(t *testing.T) {
	for _, mode := range openAIImageSizeSchedulerModes {
		t.Run(mode.name, func(t *testing.T) {
			groupID := int64(93013)
			sessionHash := "image-size-busy-sticky"
			selectWith := func(ctx context.Context) (int64, bool) {
				accounts := []Account{
					newOpenAIImageSizeTestAccount(81151, 0),
					newOpenAIImageSizeTestAccount(81152, 9, "4K"),
				}
				for i := range accounts {
					accounts[i].GroupIDs = []int64{groupID}
				}
				cache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:" + sessionHash: 81151}}
				concurrency := schedulerTestConcurrencyCache{
					acquireResults: map[int64]bool{81151: false},
					loadMap:        map[int64]*AccountLoadInfo{81151: {AccountID: 81151, LoadRate: 100}},
				}
				svc := newOpenAIImageSizeSchedulerTestService(mode, accounts, cache, concurrency)
				var selection *AccountSelectionResult
				var err error
				if _, sizeRouted := openAIImageSizeRoutingFromContext(ctx); sizeRouted {
					selection, _, err = svc.SelectAccountWithSchedulerForImages(ctx, &groupID, sessionHash, "gpt-image-2", nil, OpenAIImagesCapabilityNative)
				} else {
					// The generic scheduler is the ordinary sticky baseline; Images
					// without a size-routing context opts out of generic affinity.
					selection, _, err = svc.SelectAccountWithScheduler(ctx, &groupID, "", sessionHash, "gpt-image-2", nil, OpenAIUpstreamTransportHTTPSSE, false)
				}
				require.NoError(t, err)
				require.NotNil(t, selection.Account)
				return selection.Account.ID, selection.Acquired
			}
			routedID, routedAcquired := selectWith(WithOpenAIImageSizeRouting(context.Background(), ""))
			unroutedID, unroutedAcquired := selectWith(context.Background())
			require.Equal(t, unroutedID, routedID, "a busy sticky account is waited on or escaped exactly as without size routing")
			require.Equal(t, unroutedAcquired, routedAcquired)
		})
	}
}

func TestSelectAccountWithScheduler_PreviousResponseAccountUnderSizeRouting(t *testing.T) {
	for _, mode := range openAIImageSizeSchedulerModes {
		t.Run(mode.name, func(t *testing.T) {
			groupID := int64(93008)
			accounts := []Account{
				newOpenAIImageSizeTestAccount(81101, 0),
				newOpenAIImageSizeTestAccount(81102, 9, "1K", "2K"),
			}
			for i := range accounts {
				accounts[i].GroupIDs = []int64{groupID}
			}
			svc := newOpenAIImageSizeSchedulerTestService(mode, accounts, nil, schedulerTestConcurrencyCache{})
			require.NoError(t, svc.getOpenAIWSStateStore().BindResponseAccount(context.Background(), groupID, "resp_image_size", 81102, time.Hour))

			selectWithSize := func(size string) int64 {
				ctx := WithOpenAIImageSizeRouting(context.Background(), size)
				selection, _, err := svc.SelectAccountWithScheduler(ctx, &groupID, "resp_image_size", "", "gpt-5.4", nil, OpenAIUpstreamTransportAny, false)
				require.NoError(t, err)
				if selection.ReleaseFunc != nil {
					selection.ReleaseFunc()
				}
				return selection.Account.ID
			}
			require.Equal(t, int64(81102), selectWithSize(""), "unspecified size keeps the previous_response account")
			require.Equal(t, int64(81101), selectWithSize("3840x2160"), "explicit 4K leaves a 1K/2K-only previous_response account")
		})
	}
}

func TestSelectAccountWithScheduler_TextRequestIgnoresImageSizeTiers(t *testing.T) {
	for _, mode := range openAIImageSizeSchedulerModes {
		t.Run(mode.name, func(t *testing.T) {
			groupID := int64(93006)
			accounts := []Account{newOpenAIImageSizeTestAccount(81081, 0, "4K")}
			svc := newOpenAIImageSizeSchedulerTestService(mode, accounts, nil, schedulerTestConcurrencyCache{})

			selection, _, err := svc.SelectAccountWithScheduler(context.Background(), &groupID, "", "", "gpt-5.4", nil, OpenAIUpstreamTransportAny, false)
			require.NoError(t, err)
			require.Equal(t, int64(81081), selection.Account.ID)
		})
	}
}

func TestSelectOpenAIAccountByImageSizePasses_StopsWhenNoAccountVetoed(t *testing.T) {
	restricted := newOpenAIImageSizeTestAccount(1, 0, "4K")
	unrestricted := newOpenAIImageSizeTestAccount(2, 0)

	calls := 0
	_, _, err := selectOpenAIAccountByImageSizePasses(WithOpenAIImageSizeRouting(context.Background(), ""), func(ctx context.Context) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
		calls++
		vetoed, _ := openAIImageSizeVetoReason(ctx, &unrestricted)
		require.False(t, vetoed)
		return nil, OpenAIAccountScheduleDecision{}, ErrNoAvailableAccounts
	})
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Equal(t, 1, calls)

	calls = 0
	_, _, err = selectOpenAIAccountByImageSizePasses(WithOpenAIImageSizeRouting(context.Background(), ""), func(ctx context.Context) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
		calls++
		_, _ = openAIImageSizeVetoReason(ctx, &restricted)
		return nil, OpenAIAccountScheduleDecision{}, ErrNoAvailableAccounts
	})
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Equal(t, 2, calls, "the 4K pass admits the 4K-only account, so the 2K and 1K passes are skipped")
}

func TestSelectOpenAIAccountByImageSizePasses_ReturnsEarliestWaitPlan(t *testing.T) {
	restricted := newOpenAIImageSizeTestAccount(1, 0, "1K")
	calls := 0
	selection, _, err := selectOpenAIAccountByImageSizePasses(WithOpenAIImageSizeRouting(context.Background(), "auto"), func(ctx context.Context) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
		calls++
		_, _ = openAIImageSizeVetoReason(ctx, &restricted)
		if calls == 1 {
			return &AccountSelectionResult{Account: &Account{ID: 10}, WaitPlan: &AccountWaitPlan{AccountID: 10}}, OpenAIAccountScheduleDecision{}, nil
		}
		if calls == 2 {
			return &AccountSelectionResult{Account: &Account{ID: 11}, WaitPlan: &AccountWaitPlan{AccountID: 11}}, OpenAIAccountScheduleDecision{}, nil
		}
		return nil, OpenAIAccountScheduleDecision{}, ErrNoAvailableAccounts
	})
	require.NoError(t, err)
	require.Equal(t, int64(10), selection.Account.ID)
	require.Equal(t, 2, calls, "the unrestricted pass jumps straight to the 1K-only rank")
}

func TestOpenAIImageSizeTierUnsupported(t *testing.T) {
	groupID := int64(93007)
	lowOnly := newOpenAIImageSizeTestAccount(81091, 0, "1K", "2K")
	highOnly := newOpenAIImageSizeTestAccount(81092, 0, "4K")
	textOnly := newOpenAIImageSizeTestAccount(81093, 0)
	textOnly.Credentials = map[string]any{"model_mapping": map[string]any{"gpt-5.4": "gpt-5.4"}}

	svc := &OpenAIGatewayService{accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{lowOnly, textOnly}}}
	tier, unsupported := svc.OpenAIImageSizeTierUnsupported(context.Background(), &groupID, "gpt-image-2", "3840x2160", "", OpenAIImagesCapabilityNative)
	require.True(t, unsupported)
	require.Equal(t, "4K", tier)

	_, unsupported = svc.OpenAIImageSizeTierUnsupported(context.Background(), &groupID, "gpt-image-2", "1024x1024", "", OpenAIImagesCapabilityNative)
	require.False(t, unsupported)
	_, unsupported = svc.OpenAIImageSizeTierUnsupported(context.Background(), &groupID, "gpt-image-2", "auto", "", OpenAIImagesCapabilityNative)
	require.False(t, unsupported)

	svc.accountRepo = schedulerTestOpenAIAccountRepo{accounts: []Account{lowOnly, highOnly}}
	_, unsupported = svc.OpenAIImageSizeTierUnsupported(context.Background(), &groupID, "gpt-image-2", "3840x2160", "", OpenAIImagesCapabilityNative)
	require.False(t, unsupported)

	svc.accountRepo = schedulerTestOpenAIAccountRepo{accounts: []Account{textOnly}}
	_, unsupported = svc.OpenAIImageSizeTierUnsupported(context.Background(), &groupID, "gpt-image-2", "3840x2160", "", OpenAIImagesCapabilityNative)
	require.False(t, unsupported, "no account serves the model: leave classification to model_not_found")

	chatOnly := newOpenAIImageSizeTestAccount(81094, 0)
	chatOnly.Extra["openai_responses_supported"] = false
	svc.accountRepo = schedulerTestOpenAIAccountRepo{accounts: []Account{chatOnly, lowOnly}}
	_, unsupported = svc.OpenAIImageSizeTierUnsupported(context.Background(), &groupID, "gpt-5.4", "3840x2160", OpenAIEndpointCapabilityResponsesNative, "")
	require.True(t, unsupported, "an unrestricted chat-only account cannot serve native Responses")
	_, unsupported = svc.OpenAIImageSizeTierUnsupported(context.Background(), &groupID, "gpt-5.4", "3840x2160", OpenAIEndpointCapabilityResponses, "")
	require.False(t, unsupported, "ordinary Responses can use the chat compatibility bridge")
	_, unsupported = svc.OpenAIImageSizeTierUnsupported(context.Background(), &groupID, "gpt-5.4", "3840x2160", OpenAIEndpointCapabilityChatCompletions, "")
	require.False(t, unsupported)
}

func TestOpenAIImageSizeStaticDiagnosisUsesPreparedTask(t *testing.T) {
	account := newOpenAIImageSizeTestAccount(925, 0, "1K")
	svc := &OpenAIGatewayService{accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{account}}}
	original := "4k"
	task := &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, Model: "gpt-image-2", Prompt: "draw", Endpoint: openAIImagesGenerationsEndpoint, N: 1, Size: "auto", originalSize: &original}
	ctx := PrepareOpenAIImageSizeRouting(context.Background(), task)
	groupID := int64(93022)
	tier, rejected := svc.OpenAIImageSizeTierUnsupported(ctx, &groupID, task.Model, "auto", OpenAIEndpointCapabilityAny, OpenAIImagesCapabilityBasic)
	require.True(t, rejected)
	require.Equal(t, "4K", tier)
	ctx = WithOpenAIImageSizeRouting(context.Background(), "3:2")
	tier, rejected = svc.OpenAIImageSizeTierUnsupported(ctx, &groupID, task.Model, "auto", OpenAIEndpointCapabilityAny, OpenAIImagesCapabilityBasic)
	require.True(t, rejected)
	require.Equal(t, openAIImageSizeInvalidDiagnostic, tier)
	require.Contains(t, OpenAIImageSizeTierUnsupportedMessage("3:2", tier), "cannot be interpreted")
	requestErr := &OpenAIImageSizeRequestError{Size: "3:2", Tier: tier}
	message, classified := OpenAIImageSizeRequestErrorDetail(requestErr)
	require.True(t, classified)
	require.Contains(t, message, "3:2")
	require.ErrorIs(t, requestErr, ErrNoAvailableAccounts)
}

func TestOpenAIImageSizePreparationLifecycle(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx = WithOpenAIImageRequestRetryState(ctx)
	budget := openAIImageRouteAttemptBudgetFromContext(ctx)
	original := "4k"
	task := &OpenAIImageTask{Size: "auto", originalSize: &original, imageUpscaleSize: "4k"}
	ctx = PrepareOpenAIImageSizeRouting(ctx, task)
	ctx = PrepareOpenAIImageSizeRouting(ctx, task)
	size, active := openAIImageSizeRoutingFromContext(ctx)
	require.True(t, active)
	require.Equal(t, "4k", size)
	require.Same(t, budget, openAIImageRouteAttemptBudgetFromContext(ctx))
	ctx = WithOpenAIImageHTTPSizeAdmission(ctx)
	ctx = PrepareOpenAIImageSizeRouting(ctx, nil)
	_, active = openAIImageSizeRoutingFromContext(ctx)
	require.False(t, active)
	require.False(t, openAIImageHTTPSizeAdmission(ctx))
	require.Same(t, budget, openAIImageRouteAttemptBudgetFromContext(ctx))
	cancel()
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	request := &OpenAIImageTask{Size: "1024x1024", imageUpscaleSize: "4k"}
	ctx = PrepareOpenAIImageSizeRouting(context.Background(), request)
	size, _ = openAIImageSizeRoutingFromContext(ctx)
	require.Equal(t, "1024x1024", size)
}

func TestOpenAIImageSizeRoutePolicyContract(t *testing.T) {
	account := newOpenAIImageSizeTestAccount(1, 0, "1K")
	for _, tc := range []struct{ size, tier string }{{"1024x512", "1K"}, {"512x1025", "2K"}, {"2048x1024", "2K"}, {"2049x1024", "4K"}} {
		tier, ok := classifyOpenAIImageRoutingTier(tc.size)
		require.True(t, ok)
		require.Equal(t, tc.tier, tier)
	}
	for _, tc := range []struct {
		tiers []string
		rank  int
	}{{nil, 2}, {[]string{"1K"}, 0}, {[]string{"1K", "2K"}, 1}, {[]string{"1K", "4K"}, 2}, {[]string{"2K"}, 1}} {
		candidate := newOpenAIImageSizeTestAccount(1, 0, tc.tiers...)
		require.Equal(t, tc.rank, openAIImageHighestAllowedRank(&candidate))
	}
	plan := OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolImages}
	seedream := account
	seedream.Credentials = map[string]any{openAIEndpointCapabilitiesCredentialKey: []string{"seedream"}}
	task := &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, RequestModel: "seedream-4-5", Size: "1K", ExplicitSize: true}
	resolved, tier, err := resolveOpenAIImageRouteSize(&seedream, task, plan, task.imageInputSize())
	require.NoError(t, err)
	require.Equal(t, "1K", tier)
	require.Equal(t, "2K", resolved.ImageGenerationSizeTier)
	err = ValidateOpenAIImageSizeForAccount(context.Background(), &seedream, task, plan)
	require.True(t, IsOpenAIImageSizePolicyRejection(err))
	require.Contains(t, err.Error(), "generated")
	seedream.Extra = map[string]any{AccountExtraOpenAIImageSizeTiers: []string{"2K"}}
	err = ValidateOpenAIImageSizeForAccount(context.Background(), &seedream, task, plan)
	require.Contains(t, err.Error(), "requested")
	seedream.Extra = map[string]any{AccountExtraOpenAIImageSizeTiers: []string{"1K", "2K"}}
	require.NoError(t, ValidateOpenAIImageSizeForAccount(context.Background(), &seedream, task, plan))
	for _, tc := range []struct{ size, model, want string }{{"1.5K", "seedream-5-0-pro", "2K"}, {"3K", "seedream-5-0-lite", "4K"}} {
		task.Size, task.RequestModel = tc.size, tc.model
		resolved, tier, err = resolveOpenAIImageRouteSize(&seedream, task, plan, tc.size)
		require.NoError(t, err)
		require.Equal(t, tc.want, tier)
		require.Equal(t, tc.want, resolved.ImageGenerationSizeTier)
	}
	ctx := WithOpenAIImageSizeRouting(context.Background(), "auto")
	for _, protocol := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses, OpenAIImageProtocolChatCompletions, OpenAIImageProtocolExcel, OpenAIImageProtocolBackend} {
		resolved, _, err = resolveOpenAIImageRouteSize(&account, nil, OpenAIImageRoutePlan{Upstream: protocol}, "auto")
		require.NoError(t, err)
		require.Empty(t, resolved.ImageGenerationSizeTier)
	}
	firefly := OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolFireFly}
	resolved, _, err = resolveOpenAIImageRouteSize(&account, nil, firefly, "auto")
	require.NoError(t, err)
	require.Equal(t, "1K", resolved.ImageGenerationSizeTier)
	account.Extra = map[string]any{AccountExtraOpenAIImageSizeTiers: []string{"4K"}}
	require.True(t, IsOpenAIImageSizePolicyRejection(ValidateOpenAIImageSizeForAccount(ctx, &account, nil, firefly)))
	require.NoError(t, ValidateOpenAIImageSizeForAccount(WithOpenAIImageSizePolicyProbe(ctx), &account, nil, firefly))
	invalid := WithOpenAIImageSizeRouting(context.Background(), "3:2")
	err = ValidateOpenAIImageSizeForAccount(WithOpenAIImageSizePolicyProbe(invalid), &account, nil, plan)
	require.Error(t, err)
	require.False(t, IsOpenAIImageSizePolicyRejection(err))
	require.False(t, openAIImageSizeRoutingUsesPreference(invalid))
}

func TestOpenAIImageExcelLargeDimensionsRemainKnownRequestHints(t *testing.T) {
	account := newOpenAIImageSizeTestAccount(926, 0, "4K")
	plan := OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolExcel}
	for _, size := range []string{"18446744073709551616x18446744073709551616", "24000000000000000000x13500000000000000000", "18446744073709551617x18446744073709551616"} {
		t.Run(size, func(t *testing.T) {
			task := &OpenAIImageTask{Size: size}
			resolved, requestTier, err := resolveOpenAIImageRouteSize(&account, task, plan, size)
			require.NoError(t, err)
			require.Equal(t, ImageBillingSize4K, requestTier)
			require.Empty(t, resolved.ImageGenerationSizeTier, "Excel prompt hints do not determine generation resolution")
			require.NoError(t, ValidateOpenAIImageSizeForAccount(context.Background(), &account, task, plan))
			limited := newOpenAIImageSizeTestAccount(927, 0, "1K")
			err = ValidateOpenAIImageSizeForAccount(context.Background(), &limited, task, plan)
			require.True(t, IsOpenAIImageSizePolicyRejection(err))
			require.Contains(t, err.Error(), "requested")
			require.Equal(t, size, task.Size)
		})
	}
}

func TestOpenAIImageSizeStaticDiagnosisPreservesExcelRejectedRequestTier(t *testing.T) {
	parent, shadow, _ := excelResourceAccounts()
	shadow.Credentials = excelImageAccountFixture().Credentials
	shadow.Extra = map[string]any{AccountExtraOpenAIImageSizeTiers: []string{ImageBillingSize1K}}
	repo := &imageSizeLegacyParentRecheckRepo{schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{*shadow}}, parent: parent}
	svc := &OpenAIGatewayService{accountRepo: repo}
	task := excelImageTaskFixture()
	task.Size = "18446744073709551616x18446744073709551616"
	groupID := int64(93025)
	for _, tc := range []struct {
		name string
		ctx  context.Context
	}{
		{"task", PrepareOpenAIImageSizeRouting(context.Background(), task)},
		{"native_tool", WithOpenAIImageSizeRouting(context.Background(), task.Size)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tier, rejected := svc.OpenAIImageSizeTierUnsupported(tc.ctx, &groupID, task.Model, task.Size, OpenAIEndpointCapabilityAny, OpenAIImagesCapabilityBasic)
			require.True(t, rejected)
			require.Equal(t, ImageBillingSize4K, tier)
			require.Contains(t, OpenAIImageSizeTierUnsupportedMessage(task.Size, tier), "4K tier")
		})
	}
	runtime, err := svc.resolveOpenAIExcelSchedulingAccount(context.Background(), shadow)
	require.NoError(t, err)
	var rejectedRoute OpenAIImageRouteDiagnostic
	plan, reason := evaluateOpenAIImageAccount(NewOpenAIImageSchedulingRequirements(task, "", false, nil), runtime, func(route OpenAIImageRouteDiagnostic) { rejectedRoute = route })
	require.Equal(t, openAIImageSizeTierUnsupportedReason, reason)
	require.Equal(t, ImageBillingSize4K, rejectedRoute.RequestSizeTier)
	require.Equal(t, "requested", rejectedRoute.SizeStage)
	require.False(t, rejectedRoute.GenerationSizeKnown)
	require.Empty(t, rejectedRoute.GenerationSizeTier)
	require.Empty(t, plan.ImageGenerationSizeTier)
}

func TestOpenAIImageSizeDiagnosticsRecordCompatibilityAfterBucketSkips(t *testing.T) {
	_, shadow, _ := excelResourceAccounts()
	task := &OpenAIImageTask{Downstream: OpenAIImageProtocolResponses, Model: "gpt-image-2", Prompt: "draw", Size: "2048x2048", OutputFormat: "jpeg", Background: "transparent", N: 1}
	ctx := WithOpenAIImageSchedulingDiagnostics(context.Background(), task)
	collector := imageDiagnosticCollector(ctx)
	for _, reason := range []string{"image_size_bucket_mismatch", "image_size_scan_excluded", "image_size_preference_mismatch"} {
		collector.account(shadow, reason, OpenAIImageRoutePlan{}, task)
	}
	collector.account(shadow, "", OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolExcel}, task)
	diagnostic := OpenAIImageSchedulingDiagnosticSnapshot(ctx)
	require.Equal(t, 1, diagnostic.Total)
	require.Equal(t, 1, diagnostic.Compatible)
	require.Empty(t, diagnostic.Reasons)
	require.Len(t, diagnostic.Accounts, 1)
	require.NotEmpty(t, diagnostic.Accounts[0].Adaptations)
}

func TestOpenAIImageExplicitBestFitSchedulerContract(t *testing.T) {
	for _, mode := range openAIImageSizeSchedulerModes {
		for _, tc := range []struct {
			name, size string
			busy       []int64
			want       []int64
			waiting    bool
		}{
			{"lowest_bucket", "1K", nil, []int64{901, 902}, false},
			{"same_bucket_continues", "1K", []int64{901}, []int64{902}, false},
			{"higher_bucket_after_exhaustion", "1K", []int64{901, 902}, []int64{903}, false},
			{"second_tier", "2K", nil, []int64{903}, false},
			{"all_busy_waits_lowest", "1K", []int64{901, 902, 903, 904}, []int64{901, 902}, true},
		} {
			t.Run(mode.name+"/"+tc.name, func(t *testing.T) {
				accounts := []Account{newOpenAIImageSizeTestAccount(901, 10, "1K"), newOpenAIImageSizeTestAccount(902, 20, "1K"), newOpenAIImageSizeTestAccount(903, 0, "1K", "2K"), newOpenAIImageSizeTestAccount(904, -10)}
				results := make(map[int64]bool)
				for _, id := range tc.busy {
					results[id] = false
				}
				var acquiredIDs []int64
				svc := newOpenAIImageSizeSchedulerTestService(mode, accounts, nil, schedulerTestConcurrencyCache{acquireResults: results, acquiredIDs: &acquiredIDs})
				selection, err := selectOpenAIImageSizeTestAccount(t, svc, 93020, "", tc.size)
				require.NoError(t, err)
				require.NotNil(t, selection)
				require.NotNil(t, selection.Account)
				require.Contains(t, tc.want, selection.Account.ID)
				if tc.waiting {
					require.False(t, selection.Acquired)
					require.NotNil(t, selection.WaitPlan)
					require.Equal(t, selection.Account.ID, selection.WaitPlan.AccountID)
				} else {
					require.True(t, selection.Acquired)
					require.Nil(t, selection.WaitPlan)
				}
				switch tc.name {
				case "lowest_bucket", "same_bucket_continues":
					require.NotContains(t, acquiredIDs, int64(903))
					require.NotContains(t, acquiredIDs, int64(904))
				case "higher_bucket_after_exhaustion", "all_busy_waits_lowest":
					firstProbe := make(map[int64]int)
					for i, id := range acquiredIDs {
						if _, seen := firstProbe[id]; !seen {
							firstProbe[id] = i
						}
					}
					require.Contains(t, firstProbe, int64(901))
					require.Contains(t, firstProbe, int64(902))
					require.Contains(t, firstProbe, int64(903))
					require.Less(t, firstProbe[901], firstProbe[903], "both busy lower-bucket accounts must be probed before promotion")
					require.Less(t, firstProbe[902], firstProbe[903], "lower-bucket probe order remains scheduler-owned")
				}

			})
		}
	}
}

func TestOpenAIImageSizeLegacySlotBudgetDoesNotPromoteUnexhaustedBucket(t *testing.T) {
	for _, mode := range openAIImageSizeSchedulerModes[1:] {
		t.Run(mode.name, func(t *testing.T) {
			groupID := int64(93023)
			accounts := make([]Account, 0, openAIAccountSelectionProbeLimit+2)
			busy := make(map[int64]bool)
			for i := 0; i <= openAIAccountSelectionProbeLimit; i++ {
				account := newOpenAIImageSizeTestAccount(int64(94000+i), i, "1K")
				accounts = append(accounts, account)
				busy[account.ID] = false
			}
			higher := newOpenAIImageSizeTestAccount(95000, -100, "1K", "2K")
			accounts = append(accounts, higher)
			var acquiredIDs []int64
			svc := newOpenAIImageSizeSchedulerTestService(mode, accounts, nil, schedulerTestConcurrencyCache{acquireResults: busy, acquiredIDs: &acquiredIDs})
			ctx := WithOpenAIImageSizeRouting(context.Background(), "1024x1024")
			selection, err := svc.SelectAccountWithLoadAwareness(ctx, &groupID, "", "gpt-image-2", nil)
			require.NoError(t, err)
			require.NotNil(t, selection.WaitPlan)
			require.Equal(t, accounts[0].ID, selection.Account.ID)
			require.Len(t, acquiredIDs, openAIAccountSelectionProbeLimit, "the real legacy acquisition path shares the finite request budget")
			require.NotContains(t, acquiredIDs, higher.ID)
			require.NotContains(t, acquiredIDs, accounts[openAIAccountSelectionProbeLimit].ID)
		})
	}
}

type imageSizeLegacyParentRecheckRepo struct {
	schedulerTestOpenAIAccountRepo
	parent                    *Account
	failure                   error
	parentReadsInSecondBucket int
}

func (repo *imageSizeLegacyParentRecheckRepo) GetByID(ctx context.Context, id int64) (*Account, error) {
	if id != repo.parent.ID {
		return repo.schedulerTestOpenAIAccountRepo.GetByID(ctx, id)
	}
	if pass, _ := ctx.Value(openAIImageSizePassCtxKey{}).(*openAIImageSizePass); pass != nil && pass.explicit && pass.rank == 1 {
		repo.parentReadsInSecondBucket++
		if repo.parentReadsInSecondBucket > 1 {
			return nil, repo.failure
		}
	}
	return repo.parent, nil
}

func TestOpenAIImageSizeLegacyParentRecheckErrorOverridesEarlierWait(t *testing.T) {
	groupID := int64(93024)
	parent, shadow, _ := excelResourceAccounts()
	low := newOpenAIImageSizeTestAccount(95100, 0, "1K")
	shadow.Extra = map[string]any{AccountExtraOpenAIImageSizeTiers: []string{"1K", "2K"}}
	failure := errors.New("parent database recheck failed")
	repo := &imageSizeLegacyParentRecheckRepo{schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{low, *shadow}}, parent: parent, failure: failure}
	var acquiredIDs []int64
	svc := newOpenAIImageSizeSchedulerTestService(openAIImageSizeSchedulerModes[1], []Account{low, *shadow}, nil, schedulerTestConcurrencyCache{acquireResults: map[int64]bool{low.ID: false}, acquiredIDs: &acquiredIDs})
	svc.accountRepo = repo
	ctx := WithOpenAIImageSizeRouting(context.Background(), "1024x1024")
	selection, err := svc.SelectAccountWithLoadAwareness(ctx, &groupID, "", "gpt-5.6-sol", nil)
	require.Nil(t, selection)
	require.ErrorIs(t, err, failure)
	require.Equal(t, 2, repo.parentReadsInSecondBucket, "Excel hydration succeeds before the actual L2 parent-health recheck fails")
	require.Contains(t, acquiredIDs, low.ID, "the lower bucket already produced a busy wait candidate")
}

func TestOpenAIImageAdmissionRejectsChangedChatOnlyRoute(t *testing.T) {
	for _, tc := range []struct {
		name, previousMode, currentMode string
		upstream                        OpenAIImageProtocol
	}{
		{"chat_to_responses", "force_chat_completions", "force_responses", OpenAIImageProtocolChatCompletions},
		{"responses_to_chat", "force_responses", "force_chat_completions", OpenAIImageProtocolResponses},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selected := newOpenAIImageSizeTestAccount(95200, 0)
			selected.Extra = map[string]any{"openai_responses_mode": tc.previousMode, "openai_responses_supported": false}
			latest := selected
			latest.Extra = map[string]any{"openai_responses_mode": tc.currentMode, "openai_responses_supported": false}
			require.True(t, latest.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityChatCompletions))
			require.NotEqual(t, IsOpenAIAPIKeyChatCompletionsOnlyUpstream(&selected), IsOpenAIAPIKeyChatCompletionsOnlyUpstream(&latest))
			repo := &imageSizeAdmissionSnapshotRepo{account: &latest}
			svc := &OpenAIGatewayService{accountRepo: repo}
			task := &OpenAIImageTask{Downstream: OpenAIImageProtocolChatCompletions, Model: "gpt-image-2", Prompt: "draw", Size: "1024x1024", N: 1}
			ctx := WithOpenAIImageHTTPSizeAdmission(PrepareOpenAIImageSizeRouting(context.Background(), task))
			plan := OpenAIImageRoutePlan{Downstream: OpenAIImageProtocolChatCompletions, Upstream: tc.upstream}
			fresh, err := svc.RecheckOpenAIImageAdmission(ctx, &selected, task, plan)
			require.Nil(t, fresh)
			require.ErrorContains(t, err, "route changed")
			require.Equal(t, 1, repo.reads)
		})
	}
}

func TestOpenAIImageAdmissionChatModeDoesNotChangeOtherDownstreams(t *testing.T) {
	for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		t.Run(string(downstream), func(t *testing.T) {
			selected := newOpenAIImageSizeTestAccount(95201, 0)
			selected.Extra = map[string]any{"openai_responses_mode": "force_responses"}
			latest := selected
			latest.Extra = map[string]any{"openai_responses_mode": "force_chat_completions"}
			task := &OpenAIImageTask{Downstream: downstream, Model: "gpt-image-2", Prompt: "draw", Endpoint: openAIImagesGenerationsEndpoint, Size: "1024x1024", N: 1}
			plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: cloneOpenAIImageTask(task), Account: &selected, ResponsesImagesFallback: downstream == OpenAIImageProtocolResponses})
			require.NoError(t, err)
			repo := &imageSizeAdmissionSnapshotRepo{account: &latest}
			svc := &OpenAIGatewayService{accountRepo: repo}
			ctx := WithOpenAIImageHTTPSizeAdmission(PrepareOpenAIImageSizeRouting(context.Background(), task))
			fresh, err := svc.RecheckOpenAIImageAdmission(ctx, &selected, task, plan)
			require.NoError(t, err)
			require.Equal(t, latest.Extra, fresh.Extra)
			require.Equal(t, 1, repo.reads)
		})
	}
}

func TestOpenAIImageTaskPreparesOriginalSizeAndDefersHTTPSticky(t *testing.T) {
	for _, mode := range openAIImageSizeSchedulerModes {
		t.Run(mode.name, func(t *testing.T) {
			groupID := int64(93021)
			accounts := []Account{newOpenAIImageSizeTestAccount(911, 10, "1K"), newOpenAIImageSizeTestAccount(912, 0, "4K")}
			for i := range accounts {
				accounts[i].GroupIDs = []int64{groupID}
			}
			cache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:best-fit": 912}}
			svc := newOpenAIImageSizeSchedulerTestService(mode, accounts, cache, schedulerTestConcurrencyCache{})
			original := "1k"
			task := &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, Model: "gpt-image-2", Prompt: "draw", Endpoint: openAIImagesGenerationsEndpoint, N: 1, Size: "auto", originalSize: &original}
			ctx := WithOpenAIImageHTTPSizeAdmission(context.Background())
			selection, _, _, err := svc.SelectAccountWithSchedulerForImageTask(ctx, &groupID, "best-fit", task.Model, nil, NewOpenAIImageSchedulingRequirements(task, "", false, nil))
			require.NoError(t, err)
			require.Equal(t, int64(911), selection.Account.ID)
			require.Equal(t, int64(912), cache.sessionBindings["openai:best-fit"])
			require.Zero(t, cache.setSessionCalls["openai:best-fit"])
		})
	}
}

func TestOpenAIImageSizePassesPropagateErrorsAndFreezeAdmission(t *testing.T) {
	for _, failure := range []error{context.Canceled, context.DeadlineExceeded, errors.New("repository unavailable")} {
		t.Run(failure.Error(), func(t *testing.T) {
			ctx := WithOpenAIImageSizeRouting(context.Background(), "1024x1024")
			account := newOpenAIImageSizeTestAccount(1, 0, "1K")
			calls := 0
			var admission context.Context
			selection, _, err := selectOpenAIAccountByImageSizePasses(ctx, func(passCtx context.Context) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
				calls++
				if calls == 1 {
					admission = openAIImageSizeAdmissionContext(passCtx)
					return &AccountSelectionResult{Account: &account, WaitPlan: &AccountWaitPlan{AccountID: account.ID}}, OpenAIAccountScheduleDecision{}, nil
				}
				require.Empty(t, openAIImageSizeHardVetoReason(admission, &account))
				vetoed, reason := openAIImageSizeVetoReason(passCtx, &account)
				require.True(t, vetoed)
				require.Equal(t, "image_size_scan_excluded", reason)
				return nil, OpenAIAccountScheduleDecision{}, failure
			})
			require.Nil(t, selection)
			require.ErrorIs(t, err, failure)
			require.Equal(t, 2, calls)
		})
	}
}

func TestOpenAIImageSizePassesKeepLegacyErrorsAndBudgetBoundary(t *testing.T) {
	ctx := WithOpenAIImageSizeRouting(context.Background(), "1024x1024")
	account := newOpenAIImageSizeTestAccount(1, 0, "1K")
	failure := errors.New("legacy repository unavailable")
	calls := 0
	selection, _, err := selectOpenAIAccountByImageSizePasses(ctx, func(passCtx context.Context) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
		calls++
		if calls == 1 {
			return &AccountSelectionResult{Account: &account, WaitPlan: &AccountWaitPlan{AccountID: 1}}, OpenAIAccountScheduleDecision{}, nil
		}
		recordOpenAIImageSizeScanError(passCtx, failure)
		return nil, OpenAIAccountScheduleDecision{}, ErrNoAvailableAccounts
	})
	require.Nil(t, selection)
	require.ErrorIs(t, err, failure)
	calls = 0
	selection, _, err = selectOpenAIAccountByImageSizePasses(ctx, func(passCtx context.Context) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
		calls++
		budget := openAIImageSizeSelectionBudget(passCtx)
		budget.rechecks = openAIAccountSelectionProbeLimit
		return &AccountSelectionResult{Account: &account, WaitPlan: &AccountWaitPlan{AccountID: 1}}, OpenAIAccountScheduleDecision{}, nil
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), selection.Account.ID)
	require.Equal(t, 1, calls, "a defensive budget stop must not masquerade as bucket exhaustion")
}

type imageSizeAdmissionSnapshotRepo struct {
	AccountRepository
	account *Account
	reads   int
}

func (repo *imageSizeAdmissionSnapshotRepo) GetByID(_ context.Context, _ int64) (*Account, error) {
	repo.reads++
	if repo.account == nil {
		return nil, ErrAccountNotFound
	}
	latest := *repo.account
	return &latest, nil
}

func TestOpenAIImageSizeWaitAndFinalAdmissionShareSnapshots(t *testing.T) {
	selected := newOpenAIImageSizeTestAccount(920, 0, "1K")
	repo := &imageSizeAdmissionSnapshotRepo{account: &selected}
	svc := &OpenAIGatewayService{accountRepo: repo}
	ctx := WithOpenAIImageSizeRouting(context.Background(), "1024x1024")
	selection, err := svc.newSelectionResult(ctx, &selected, false, nil, &AccountWaitPlan{AccountID: selected.ID, MaxConcurrency: 1})
	require.NoError(t, err)
	require.NoError(t, selection.WaitPlan.ValidateAccountForWait(ctx))
	require.Equal(t, 1, repo.reads)
	latest := selected
	latest.Extra = map[string]any{AccountExtraOpenAIImageSizeTiers: []string{"4K"}}
	repo.account = &latest
	require.Error(t, selection.WaitPlan.ValidateAccountForWait(ctx))
	require.Equal(t, 2, repo.reads)
	_, err = svc.RecheckOpenAIImageAdmission(ctx, &selected, nil, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolImages})
	require.True(t, IsOpenAIImageSizePolicyRejection(err))
	require.Equal(t, 3, repo.reads, "the terminal health, credits, profit and size checks share one fresh account")
	repo.account = &selected
	fresh, err := svc.RecheckOpenAIImageAdmission(ctx, &selected, nil, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolImages})
	require.NoError(t, err)
	require.NotSame(t, &selected, fresh)
	require.Equal(t, 4, repo.reads)
}

func TestOpenAIImageAdmissionConstrainedChatRetainsTextQuota(t *testing.T) {
	selected := newOpenAIImagePreuploadBindingBackendAccount(928, 42, true)
	resetAt := time.Now().Add(time.Hour)
	selected.RateLimitResetAt = &resetAt
	require.True(t, isOpenAIBackendImageAccountAdmissionEligible(selected, time.Now()))
	require.False(t, isOpenAIDefaultAccountAdmissionEligible(selected, time.Now()))
	repo := &imageSizeAdmissionSnapshotRepo{account: selected}
	svc := &OpenAIGatewayService{accountRepo: repo}
	task := &OpenAIImageTask{Downstream: OpenAIImageProtocolChatCompletions, Model: "gpt-image-2", Prompt: strings.Repeat("x", fireFlyPromptMaxCharacters+1), Size: "1024x1024", N: 1}
	require.True(t, ComputeFireFlyImageConstraintsForTask(task).Avoid)
	ctx := WithOpenAIImageHTTPSizeAdmission(PrepareOpenAIImageSizeRouting(context.Background(), task))
	fresh, err := svc.RecheckOpenAIImageAdmission(ctx, selected, task, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolBackend, Downstream: OpenAIImageProtocolChatCompletions})
	require.Nil(t, fresh)
	require.True(t, IsAccountWaitPlanInvalid(err))
	require.Equal(t, 1, repo.reads)
}

func TestOpenAIImageSizeHTTPStickyMarkerScope(t *testing.T) {
	account := newOpenAIImageSizeTestAccount(921, 0)
	cache := &schedulerTestGatewayCache{}
	svc := newOpenAIImageSizeSchedulerTestService(openAIImageSizeSchedulerModes[0], []Account{account}, cache, schedulerTestConcurrencyCache{})
	ctx := WithOpenAIImageSizeRouting(context.Background(), "auto")
	require.NoError(t, svc.bindOpenAIStickySessionDuringSelection(WithOpenAIImageHTTPSizeAdmission(ctx), nil, "http", account.ID))
	require.Zero(t, cache.setSessionCalls["openai:http"])
	require.NoError(t, svc.BindStickySessionAfterProfitAdmission(WithOpenAIImageHTTPSizeAdmission(ctx), nil, "http", account.ID))
	require.Equal(t, account.ID, cache.sessionBindings["openai:http"])
	require.NoError(t, svc.bindOpenAIStickySessionDuringSelection(ctx, nil, "shared", account.ID))
	require.Equal(t, account.ID, cache.sessionBindings["openai:shared"])
	cache.sessionBindings["openai:http-switch"] = account.ID + 1
	require.NoError(t, svc.BindStickySessionAfterProfitAdmission(WithOpenAIImageHTTPSizeAdmission(ctx), nil, "http-switch", account.ID))
	require.Equal(t, account.ID, cache.sessionBindings["openai:http-switch"], "HTTP admission delays a normal successful switch without pinning the previous target")
	cache.sessionBindings["openai:http-preserve"] = account.ID + 1
	preserved := context.WithValue(WithOpenAIImageHTTPSizeAdmission(ctx), openAIPreserveStickyBindingCtxKey{}, true)
	require.NoError(t, svc.BindStickySessionAfterProfitAdmission(preserved, nil, "http-preserve", account.ID))
	require.Equal(t, account.ID+1, cache.sessionBindings["openai:http-preserve"])
}
