//go:build unit

package handler

import (
	"context"
	"fmt"
	"maps"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	coderws "github.com/coder/websocket"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

// Keep selection snapshots eligible. Only a read after an actual pool lease
// acquisition sees the new price, so the handler must perform the final veto.
type siwcWSCandidateProfitCache struct {
	*fakeSchedulerCache
	firstAccountID int64
	leaseAcquired  atomic.Bool
	postLeaseReads atomic.Int32
}

func (c *siwcWSCandidateProfitCache) GetAccount(ctx context.Context, id int64) (*service.Account, error) {
	account, err := c.fakeSchedulerCache.GetAccount(ctx, id)
	if err != nil || account == nil {
		return account, err
	}
	latest := *account
	if id == c.firstAccountID && c.leaseAcquired.Load() {
		rate := 0.75
		latest.RateMultiplier = &rate
		latest.UpdatedAt = latest.UpdatedAt.Add(time.Second)
		c.postLeaseReads.Add(1)
	}
	return &latest, nil
}

func TestSIWCWSRejectedCandidateReleasesPoolLeaseBeforeIdleSuccess(t *testing.T) {
	for _, advanced := range []bool{false, true} {
		t.Run(fmt.Sprintf("advanced=%t", advanced), func(t *testing.T) {
			const (
				firstID  int64 = 91
				secondID int64 = 92
				poolID   int64 = 7391
				memberID int64 = 7491
			)
			upstreamConnections := make(chan *coderws.Conn, 1)
			f := newSIWCWSHandlerFixture(t, advanced, func(conn *coderws.Conn, ctx context.Context, _ []byte) {
				upstreamConnections <- conn
				_ = conn.Write(ctx, coderws.MessageText, []byte(`{"type":"response.completed","response":{"id":"resp_candidate_accepted","status":"completed","output":[],"usage":{"input_tokens":4,"output_tokens":2}}}`))
			})
			require.NoError(t, f.keyRepo.adminUpdate(f.keyService, func(_ *service.APIKey, group *service.Group) {
				group.ProfitControlEnabled = true
				group.ProfitMinMargin = 0.5
			}))
			key, err := f.keyService.GetByKey(context.Background(), wsGroupPricingKey)
			require.NoError(t, err)
			cfg := f.h.cfg
			cfg.Gateway.OpenAIWS.IngressInterTurnIdleTimeoutSeconds = 60
			proxy := &service.Proxy{
				ID:                         poolID,
				Protocol:                   service.ProxyProtocolPool,
				PoolAllowSharedAccounts:    true,
				PoolAllowSharedAccountsSet: true,
				PoolCandidateEnabledSet:    true,
			}
			newCandidate := func(id int64, priority int) service.Account {
				account := siwcHandlerAccount(id, priority)
				account.GroupIDs = []int64{wsGroupPricingGroupID}
				account.ProxyID = &proxy.ID
				account.Proxy = proxy
				rate := 0.25
				account.RateMultiplier = &rate
				account.UpdatedAt = time.Now().UTC()
				account.Credentials["model_mapping"] = map[string]any{"gpt-4o-mini": "gpt-4o-mini"}
				account.Extra[service.AccountProxyPoolConfigExtraKey] = service.AccountProxyPoolConfig{Count: 1, Concurrency: 1}
				account.Extra[service.OpenAISiwcModelCatalogExtraKey] = service.OpenAISiwcModelCatalogSnapshot{
					Version: 1, CredentialEpoch: service.OpenAISiwcCredentialEpoch(&account),
					SyncedAt: time.Now().UTC().Format(time.RFC3339), Models: []string{"gpt-4o-mini"},
				}
				return account
			}
			first, second := newCandidate(firstID, 0), newCandidate(secondID, 1)
			accountRepo := &siwcHandlerAccountRepo{
				openAIHandlerAccountRepoStub: &openAIHandlerAccountRepoStub{accounts: []service.Account{first, second}},
				revisions:                    map[int64]int64{},
			}
			schedulerCache := &siwcWSCandidateProfitCache{
				fakeSchedulerCache: &fakeSchedulerCache{accounts: []*service.Account{&first, &second}},
				firstAccountID:     firstID,
			}
			snapshot := service.NewSchedulerSnapshotService(schedulerCache, nil, accountRepo, openAIHandlerGroupRepoStub{group: key.Group}, cfg)
			members := &openAIHandlerProxyPoolMemberRepoStub{members: []service.ProxyPoolMember{{
				ID: memberID, ProxyID: poolID, NormalizedURL: "direct://", Scheme: service.ProxyProtocolDirect,
				Enabled: true, Status: service.ProxyPoolMemberStatusActive,
			}}}
			mr := miniredis.RunT(t)
			rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
			t.Cleanup(func() { _ = rdb.Close() })
			var leaseMu sync.Mutex
			createdLeases := make(map[openAIWSProxyLeaseKey]int)
			releasedLeases := make(map[openAIWSProxyLeaseKey]int)
			type acquisition struct {
				key           openAIWSProxyLeaseKey
				active        int
				firstActive   int
				firstReleases int
				err           error
			}
			acquisitions := make(chan acquisition, 4)
			var assignmentCache *openAIWSProxyLeaseTrackingCache
			assignmentCache = &openAIWSProxyLeaseTrackingCache{
				openAIHandlerCountingProxyPoolAssignmentCache: &openAIHandlerCountingProxyPoolAssignmentCache{
					ProxyPoolAssignmentCache: repository.NewProxyPoolAssignmentCache(rdb),
				},
				onAcquire: func(lease openAIWSProxyLeaseKey, created bool) {
					if !created {
						return
					}
					leaseMu.Lock()
					createdLeases[lease]++
					firstReleases := 0
					for prior, count := range releasedLeases {
						if prior.accountID == firstID {
							firstReleases += count
						}
					}
					leaseMu.Unlock()
					counts, err := assignmentCache.GetActiveMemberCounts(context.Background(), poolID, lease.accountID, []int64{memberID})
					observed := acquisition{key: lease, active: counts[memberID], firstReleases: firstReleases, err: err}
					if lease.accountID == firstID {
						// Change only after Redis confirms a real occupied pool slot.
						schedulerCache.leaseAcquired.Store(true)
					} else {
						counts, err = assignmentCache.GetActiveMemberCounts(context.Background(), poolID, firstID, []int64{memberID})
						observed.firstActive = counts[memberID]
						if observed.err == nil {
							observed.err = err
						}
					}
					acquisitions <- observed
				},
				onRelease: func(lease openAIWSProxyLeaseKey) {
					leaseMu.Lock()
					releasedLeases[lease]++
					leaseMu.Unlock()
				},
			}
			resolver := service.NewProxyResolverWithAssignmentCache(members, nil, assignmentCache)
			t.Cleanup(resolver.Stop)
			settings := service.NewSettingService(&siwcHandlerSettingRepo{}, cfg)
			require.NoError(t, settings.UpdateSettings(context.Background(), &service.SystemSettings{
				OpenAIAdvancedSchedulerEnabled: advanced, OpenAIAdvancedSchedulerLBTopK: "1",
			}))
			t.Cleanup(func() { _ = settings.UpdateSettings(context.Background(), &service.SystemSettings{}) })
			billingRepo := &openAIWSUsageHandlerBillingRepoStub{applyFn: func(_ context.Context, cmd *service.UsageBillingCommand) (*service.UsageBillingApplyResult, error) {
				f.applied <- cmd
				return &service.UsageBillingApplyResult{Applied: true}, nil
			}}
			concurrency := service.NewConcurrencyService(f.slots)
			f.gateway = service.NewOpenAIGatewayService(
				accountRepo, f.usage, billingRepo, nil, nil, nil, nil, cfg, snapshot, concurrency,
				service.NewBillingService(cfg, nil), nil, f.h.billingCacheService, f.http, &service.DeferredService{},
				service.NewOpenAITokenProvider(accountRepo, nil, nil), nil, nil, nil, settings, resolver,
			)
			f.gateway.SetOpenAIWSClientDialer(f.dialer)
			f.h.gatewayService = f.gateway

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			client, handlerDone := siwcHandlerWSClient(t, ctx, f)
			require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-4o-mini","input":[]}`)))
			observed := make([]acquisition, 0, 2)
			for len(observed) < 2 {
				select {
				case lease := <-acquisitions:
					observed = append(observed, lease)
				case <-ctx.Done():
					t.Fatal("handler did not acquire both candidate leases")
				}
			}
			firstLease, secondLease := observed[0], observed[1]
			require.NoError(t, firstLease.err)
			require.Equal(t, firstID, firstLease.key.accountID, "the first candidate must reach pool admission before the profit change")
			require.Equal(t, 1, firstLease.active, "the rejected candidate must actually occupy a Redis pool slot")
			require.NoError(t, secondLease.err)
			require.Equal(t, secondID, secondLease.key.accountID)
			require.Equal(t, 1, secondLease.active)
			require.Equal(t, 1, secondLease.firstReleases, "the rejected lease must be released before the next candidate is acquired")
			require.Zero(t, secondLease.firstActive, "the rejected candidate must leave no occupied pool slot")
			require.Positive(t, schedulerCache.postLeaseReads.Load(), "the handler must read the changed price after pool admission")
			readOpenAIWSClientEventOfType(t, client, "response.completed")
			var upstream *coderws.Conn
			select {
			case upstream = <-upstreamConnections:
			case <-ctx.Done():
				t.Fatal("accepted candidate did not reach the fake websocket upstream")
			}
			select {
			case log := <-f.usage.created:
				require.Equal(t, *second.ParentAccountID, log.AccountID)
			case <-ctx.Done():
				t.Fatal("accepted turn usage was not recorded")
			}
			select {
			case <-f.applied:
			case <-ctx.Done():
				t.Fatal("accepted turn usage was not billed")
			}

			leaseCounts := func() (map[openAIWSProxyLeaseKey]int, map[openAIWSProxyLeaseKey]int) {
				leaseMu.Lock()
				defer leaseMu.Unlock()
				return maps.Clone(createdLeases), maps.Clone(releasedLeases)
			}
			wantCreated := map[openAIWSProxyLeaseKey]int{firstLease.key: 1, secondLease.key: 1}
			created, released := leaseCounts()
			require.Equal(t, wantCreated, created)
			require.Equal(t, map[openAIWSProxyLeaseKey]int{firstLease.key: 1}, released, "idle upstream retains only its own adopted lease")
			for _, lease := range []acquisition{firstLease, secondLease} {
				state, err := assignmentCache.GetRequest(ctx, poolID, lease.key.accountID, lease.key.requestID)
				require.NoError(t, err)
				if lease.key.accountID == firstID {
					require.Nil(t, state)
				} else {
					require.NotNil(t, state, "the accepted lease must survive turn completion and idle time")
					require.Equal(t, lease.key.leaseToken, state.LeaseToken)
				}
			}
			counts, err := assignmentCache.GetActiveMemberCounts(ctx, poolID, secondID, []int64{memberID})
			require.NoError(t, err)
			require.Equal(t, 1, counts[memberID])
			require.EqualValues(t, 2, atomic.LoadInt32(&f.slots.releaseAccountCalled), "veto and completed turn both release their account slots")
			require.EqualValues(t, 1, f.dialer.calls.Load(), "only the finally admitted candidate may open an upstream socket")
			select {
			case <-handlerDone:
				t.Fatal("the accepted connection ended before its idle lease was checked")
			default:
			}

			// Closing the fake upstream ends the retained connection lease.
			require.NoError(t, upstream.CloseNow())
			for {
				if _, _, err := client.Read(ctx); err != nil {
					break
				}
			}
			select {
			case <-handlerDone:
			case <-ctx.Done():
				t.Fatal("handler did not finish after its upstream socket closed")
			}
			created, released = leaseCounts()
			require.Equal(t, wantCreated, created)
			require.Equal(t, wantCreated, released, "each physical candidate lease must be released exactly once")
			require.EqualValues(t, 2, assignmentCache.releaseCalls.Load())
			for _, lease := range []acquisition{firstLease, secondLease} {
				counts, err := assignmentCache.GetActiveMemberCounts(ctx, poolID, lease.key.accountID, []int64{memberID})
				require.NoError(t, err)
				require.Zero(t, counts[memberID])
				state, err := assignmentCache.GetRequest(ctx, poolID, lease.key.accountID, lease.key.requestID)
				require.NoError(t, err)
				require.Nil(t, state)
			}
			require.EqualValues(t, 1, f.requests.Load())
			require.Equal(t, 1, f.usage.snapshot().calls)
		})
	}
}
