package service

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

func TestExcelProxyRuntimeLocalOwnership(t *testing.T) {
	parent, child, spark := excelResourceAccounts()
	parent.Proxy = &Proxy{ID: 71, Protocol: ProxyProtocolPool}
	parent.ProxyID = &parent.Proxy.ID
	parent.Extra, _ = MergeAccountProxyPoolConfig(nil, &AccountProxyPoolConfig{Count: 8, Concurrency: 9})
	for _, mode := range []string{"direct", "fixed", "pool-default", "pool-custom", "pool-cleared"} {
		t.Run(mode, func(t *testing.T) {
			local := *child
			if mode != "direct" {
				local.Proxy = &Proxy{ID: 72, Protocol: ProxyProtocolPool}
				local.ProxyID = &local.Proxy.ID
				local.ProxyFallbackOriginID = &parent.Proxy.ID
				name := "local-fallback"
				local.ProxyFallbackOriginName = &name
			}
			if mode == "fixed" {
				local.Proxy.Protocol = ProxyProtocolHTTP
			}
			if mode == "pool-custom" {
				local.Extra, _ = MergeAccountProxyPoolConfig(nil, &AccountProxyPoolConfig{Count: 2, Concurrency: 3})
			}
			if mode == "pool-cleared" {
				local.Extra = map[string]any{AccountProxyPoolConfigExtraKey: nil}
			}
			runtime, err := ComposeExcelShadowRuntimeAccount(&local, parent)
			require.NoError(t, err)
			require.Equal(t, local.ProxyID, runtime.ProxyID)
			require.Equal(t, local.Proxy, runtime.Proxy)
			require.Equal(t, local.ProxyFallbackOriginID, runtime.ProxyFallbackOriginID)
			require.Equal(t, local.ProxyFallbackOriginName, runtime.ProxyFallbackOriginName)
			require.Equal(t, child.ID, runtime.ProxyPoolBindingAccountID())
			require.Equal(t, parent.ID, runtime.ResourceAccountID())
			require.Equal(t, parent.Concurrency, runtime.Concurrency)
			cfg, pooled := runtime.EffectiveProxyPoolConfig()
			if mode == "pool-custom" {
				require.Equal(t, AccountProxyPoolConfig{Count: 2, Concurrency: 3}, cfg)
			} else {
				require.NotContains(t, runtime.Extra, AccountProxyPoolConfigExtraKey)
				if pooled {
					require.Equal(t, DefaultAccountProxyPoolConfig(), cfg)
				}
			}
			require.Equal(t, mode != "direct" && mode != "fixed", pooled)
		})
	}
	require.Equal(t, parent.ID, spark.ProxyPoolBindingAccountID())
	require.Equal(t, parent.ID, parent.ProxyPoolBindingAccountID())
	cfg, _ := parent.GetProxyPoolConfig()
	require.Equal(t, AccountProxyPoolConfig{Count: 8, Concurrency: 9}, cfg)
}

func TestCreateExcelShadowProxyContract(t *testing.T) {
	zero, fixedID, poolID, missing, negative := int64(0), int64(7), int64(8), int64(404), int64(-1)
	for _, tc := range []struct {
		name    string
		proxy   *int64
		cfg     *AccountProxyPoolConfig
		wantErr bool
	}{
		{"omitted direct", nil, nil, false}, {"explicit direct", &zero, nil, false},
		{"fixed", &fixedID, nil, false}, {"pool default", &poolID, nil, false},
		{"pool custom", &poolID, &AccountProxyPoolConfig{Count: 2, Concurrency: 3}, false},
		{"pool cleared", &poolID, &AccountProxyPoolConfig{}, false},
		{"maximum", &poolID, &AccountProxyPoolConfig{Count: 256, Concurrency: 256}, false},
		{"missing proxy", &missing, nil, true}, {"negative proxy", &negative, nil, true},
		{"direct with pool settings", nil, &AccountProxyPoolConfig{Count: 1}, true},
		{"fixed with pool settings", &fixedID, &AccountProxyPoolConfig{Count: 1}, true},
		{"negative count", &poolID, &AccountProxyPoolConfig{Count: -1}, true},
		{"large count", &poolID, &AccountProxyPoolConfig{Count: 257}, true},
		{"negative concurrency", &poolID, &AccountProxyPoolConfig{Count: 1, Concurrency: -1}, true},
		{"large concurrency", &poolID, &AccountProxyPoolConfig{Count: 1, Concurrency: 257}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			repo := newExcelLifecycleRepo()
			parent := excelTestParent()
			parent.ProxyID = &fixedID
			require.NoError(t, repo.Create(ctx, parent))
			svc := &adminServiceImpl{accountRepo: repo, proxyRepo: &adminAccountProxyPoolProxyRepo{proxies: map[int64]*Proxy{fixedID: {ID: fixedID, Protocol: ProxyProtocolHTTP}, poolID: {ID: poolID, Protocol: ProxyProtocolPool}}}}
			child, err := svc.CreateShadow(ctx, parent.ID, ShadowOptions{ShadowType: "excel", ProxyID: tc.proxy, ProxyPoolConfig: tc.cfg})
			if tc.wantErr {
				require.Error(t, err)
				require.Len(t, repo.accounts, 1)
				return
			}
			require.NoError(t, err)
			if tc.proxy == nil || *tc.proxy == 0 {
				require.Nil(t, child.ProxyID)
			} else {
				require.Equal(t, tc.proxy, child.ProxyID)
			}
			got, configured := child.GetProxyPoolConfig()
			if tc.cfg != nil && tc.cfg.Count > 0 {
				require.True(t, configured)
				require.Equal(t, *tc.cfg, got)
			} else {
				require.False(t, configured)
			}
			if tc.proxy == &poolID && !configured {
				cfg, pooled := child.EffectiveProxyPoolConfig()
				require.True(t, pooled)
				require.Equal(t, DefaultAccountProxyPoolConfig(), cfg)
			}
			require.Equal(t, &fixedID, repo.accounts[parent.ID].ProxyID)
			require.NotContains(t, child.Credentials, "access_token")
		})
	}
}

func TestExcelProxySingleAndBulkTypedUpdates(t *testing.T) {
	for _, bulk := range []bool{false, true} {
		t.Run(fmt.Sprintf("bulk=%t", bulk), func(t *testing.T) {
			ctx := context.Background()
			parent, child := excelTestParent(), excelTestAccount()
			parent.Status, child.Status = StatusActive, StatusActive
			child.Extra = map[string]any{"local-sentinel": true}
			pool := &Proxy{ID: 8, Protocol: ProxyProtocolPool}
			fixed := &Proxy{ID: 7, Protocol: ProxyProtocolHTTP}
			parent.Proxy, parent.ProxyID = fixed, &fixed.ID
			repo := &adminAccountProxyPoolRepo{accounts: map[int64]*Account{parent.ID: parent, child.ID: child}}
			svc := &adminServiceImpl{accountRepo: repo, cfg: &config.Config{}, proxyRepo: &adminAccountProxyPoolProxyRepo{proxies: map[int64]*Proxy{pool.ID: pool, fixed.ID: fixed}}}
			update := func(proxy *int64, cfg *AccountProxyPoolConfig, extra, credentials map[string]any) error {
				if bulk {
					input := &BulkUpdateAccountsInput{AccountIDs: []int64{child.ID}, ProxyID: proxy, ProxyPoolConfig: cfg, Extra: extra, Credentials: credentials}
					_, err := svc.BulkUpdateAccounts(ctx, input)
					require.Equal(t, extra, input.Extra)
					return err
				}
				input := &UpdateAccountInput{ProxyID: proxy, ProxyPoolConfig: cfg, Extra: extra, Credentials: credentials}
				_, err := svc.UpdateAccount(ctx, child.ID, input)
				require.Equal(t, extra, input.Extra)
				return err
			}
			require.NoError(t, update(&pool.ID, &AccountProxyPoolConfig{Count: 2, Concurrency: 3}, nil, nil))
			require.Equal(t, &pool.ID, repo.accounts[child.ID].ProxyID)
			// Hydrate the relation as the production repository does.
			repo.accounts[child.ID].Proxy = pool
			require.NoError(t, update(nil, nil, nil, nil))
			cfg, ok := repo.accounts[child.ID].GetProxyPoolConfig()
			require.True(t, ok)
			require.Equal(t, AccountProxyPoolConfig{Count: 2, Concurrency: 3}, cfg)
			t.Run("empty extra with typed proxy config", func(t *testing.T) {
				localRepo := &adminAccountProxyPoolRepo{accounts: map[int64]*Account{
					parent.ID: cloneAdminAccountProxyPoolAccount(repo.accounts[parent.ID]),
					child.ID:  cloneAdminAccountProxyPoolAccount(repo.accounts[child.ID]),
				}}
				localRepo.accounts[child.ID].Extra[openAILongContextBillingEnabledKey] = true
				localSvc := *svc
				localSvc.accountRepo = localRepo
				parentBefore := cloneAdminAccountProxyPoolAccount(localRepo.accounts[parent.ID])
				childBefore := cloneAdminAccountProxyPoolAccount(localRepo.accounts[child.ID])
				typedConfig := &AccountProxyPoolConfig{Count: 4, Concurrency: 5}
				if bulk {
					input := &BulkUpdateAccountsInput{AccountIDs: []int64{child.ID}, ProxyPoolConfig: typedConfig, Extra: map[string]any{}}
					_, err := localSvc.BulkUpdateAccounts(ctx, input)
					require.NoError(t, err)
					require.Equal(t, map[string]any{}, input.Extra)
				} else {
					input := &UpdateAccountInput{ProxyPoolConfig: typedConfig, Extra: map[string]any{}}
					_, err := localSvc.UpdateAccount(ctx, child.ID, input)
					require.NoError(t, err)
					require.Equal(t, map[string]any{}, input.Extra)
				}
				updated := cloneAdminAccountProxyPoolAccount(localRepo.accounts[child.ID])
				cfg, configured := updated.GetProxyPoolConfig()
				require.True(t, configured)
				require.Equal(t, AccountProxyPoolConfig{Count: 4, Concurrency: 5}, cfg)
				require.Equal(t, parentBefore, localRepo.accounts[parent.ID])
				delete(childBefore.Extra, AccountProxyPoolConfigExtraKey)
				delete(updated.Extra, AccountProxyPoolConfigExtraKey)
				require.Equal(t, childBefore, updated)
			})
			for _, extra := range []map[string]any{{"arbitrary": true}, {AccountProxyPoolConfigExtraKey: map[string]any{"count": 4}}} {
				err := update(nil, &AccountProxyPoolConfig{Count: 2}, extra, nil)
				require.Equal(t, "SPARK_SHADOW_EXTRA_INHERITED", infraerrors.Reason(err))
			}
			require.Error(t, update(nil, nil, nil, map[string]any{"access_token": "forbidden"}))
			require.Error(t, update(nil, &AccountProxyPoolConfig{Count: 257}, nil, nil))
			require.NoError(t, update(nil, &AccountProxyPoolConfig{}, nil, nil))
			require.Equal(t, &pool.ID, repo.accounts[child.ID].ProxyID)
			_, ok = repo.accounts[child.ID].GetProxyPoolConfig()
			require.False(t, ok)
			require.NoError(t, update(&fixed.ID, &AccountProxyPoolConfig{}, nil, nil))
			zero := int64(0)
			require.NoError(t, update(&zero, &AccountProxyPoolConfig{}, nil, nil))
			require.Nil(t, repo.accounts[child.ID].ProxyID)
			require.Equal(t, &fixed.ID, repo.accounts[parent.ID].ProxyID)
			require.Empty(t, repo.accounts[parent.ID].Extra)
			require.Equal(t, true, repo.accounts[child.ID].Extra["local-sentinel"])
			require.NotContains(t, repo.accounts[child.ID].Extra, openAILongContextBillingEnabledKey)
		})
	}
}

func TestExcelProxyAdmissionRejectsChangedSelection(t *testing.T) {
	for _, change := range []string{"proxy-id", "pool-count", "pool-concurrency", "disabled", "expired", "host", "sharing", "parent-proxy", "equivalent-default"} {
		t.Run(change, func(t *testing.T) {
			repo := newExcelAdmissionRepo()
			child := &repo.accounts[1]
			child.Proxy = &Proxy{ID: 7, Protocol: ProxyProtocolPool, Status: StatusActive}
			child.ProxyID = &child.Proxy.ID
			svc := &OpenAIGatewayService{accountRepo: repo, rateLimitService: newExcelTestRateLimiter(t, repo)}
			selected, err := ComposeExcelShadowRuntimeAccount(child, &repo.accounts[0])
			require.NoError(t, err)
			proxyCopy := *child.Proxy
			child.Proxy = &proxyCopy
			switch change {
			case "proxy-id":
				child.Proxy.ID = 8
				child.ProxyID = &child.Proxy.ID
			case "pool-count":
				child.Extra, _ = MergeAccountProxyPoolConfig(nil, &AccountProxyPoolConfig{Count: 2})
			case "pool-concurrency":
				child.Extra, _ = MergeAccountProxyPoolConfig(nil, &AccountProxyPoolConfig{Count: 1, Concurrency: 2})
			case "disabled":
				child.Proxy.Status = StatusDisabled
			case "expired":
				past := time.Now().Add(-time.Second)
				child.Proxy.ExpiresAt = &past
			case "host":
				child.Proxy.Host = "changed"
			case "sharing":
				child.Proxy.PoolAllowSharedAccountsSet = true
				child.Proxy.PoolAllowSharedAccounts = false
			case "parent-proxy":
				repo.accounts[0].Proxy = &Proxy{ID: 99, Protocol: ProxyProtocolPool}
			case "equivalent-default":
				child.Extra, _ = MergeAccountProxyPoolConfig(nil, &AccountProxyPoolConfig{Count: 1})
			}
			_, err = svc.recheckExcelSelectionForAdmission(context.Background(), selected, selected.Concurrency)
			if change == "parent-proxy" || change == "equivalent-default" {
				require.NoError(t, err)
			} else {
				require.True(t, IsAccountWaitPlanInvalid(err), "%v", err)
			}
		})
	}
}

func TestExcelProxyBulkMixedTargetsGuard(t *testing.T) {
	for _, kind := range []string{"ordinary", "spark", "unknown", "invalid-excel-platform", "invalid-excel-type", "invalid-excel-quota", "missing"} {
		t.Run(kind, func(t *testing.T) {
			parent, child := excelTestParent(), excelTestAccount()
			other := &Account{ID: 43, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
			if kind == "spark" || kind == "unknown" {
				other.ParentAccountID = &parent.ID
				other.QuotaDimension = QuotaDimensionSpark
			}
			if kind == "unknown" {
				other.UpstreamProtocol = "unknown"
			}
			switch kind {
			case "invalid-excel-platform", "invalid-excel-type", "invalid-excel-quota":
				other.ParentAccountID, other.UpstreamProtocol = &parent.ID, UpstreamProtocolExcel
				if kind == "invalid-excel-platform" {
					other.Platform = PlatformAnthropic
				}
				if kind == "invalid-excel-type" {
					other.Type = AccountTypeAPIKey
				}
				if kind == "invalid-excel-quota" {
					other.QuotaDimension = QuotaDimensionSpark
				}
			}
			repo := &adminAccountProxyPoolRepo{accounts: map[int64]*Account{parent.ID: parent, child.ID: child, other.ID: other}}
			if kind == "missing" {
				delete(repo.accounts, other.ID)
			}
			fixed := &Proxy{ID: 7, Protocol: ProxyProtocolHTTP}
			svc := &adminServiceImpl{accountRepo: repo, proxyRepo: &adminAccountProxyPoolProxyRepo{proxies: map[int64]*Proxy{fixed.ID: fixed}}}
			_, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{AccountIDs: []int64{child.ID, other.ID}, ProxyID: &fixed.ID})
			if kind == "ordinary" {
				require.NoError(t, err)
				require.Equal(t, 1, repo.bulkUpdateCall)
				require.Equal(t, &fixed.ID, repo.accounts[child.ID].ProxyID)
				require.Equal(t, &fixed.ID, repo.accounts[other.ID].ProxyID)
			} else {
				require.Error(t, err)
				require.Zero(t, repo.bulkUpdateCall)
				require.Nil(t, repo.accounts[child.ID].ProxyID)
			}
		})
	}
}

func TestExcelProxyPoolOwnersLeasesAndClearStayLocal(t *testing.T) {
	for _, shared := range []bool{false, true} {
		for _, samePool := range []bool{false, true} {
			t.Run(fmt.Sprintf("shared=%t/samePool=%t", shared, samePool), func(t *testing.T) {
				parent := adminAccountProxyPoolAccount(41, 7, 1)
				child := adminAccountProxyPoolAccount(42, 8, 1)
				if samePool {
					child = adminAccountProxyPoolAccount(42, 7, 1)
				}
				parent.Platform, parent.Type = PlatformOpenAI, AccountTypeOAuth
				child.Platform, child.Type, child.UpstreamProtocol, child.ParentAccountID = PlatformOpenAI, AccountTypeOAuth, UpstreamProtocolExcel, &parent.ID
				for _, account := range []*Account{parent, child} {
					account.Proxy.PoolAllowSharedAccountsSet = true
					account.Proxy.PoolAllowSharedAccounts = shared
				}
				members := append(adminAccountProxyPoolMembers(7, 2), adminAccountProxyPoolMembers(8, 2)...)
				cache := newAdminAccountProxyPoolCache()
				resolver := NewProxyResolverWithAssignmentCache(&adminAccountProxyPoolMemberRepo{members: members}, nil, cache)
				pctx, pcancel := context.WithCancel(context.Background())
				defer pcancel()
				cctx, ccancel := context.WithCancel(context.Background())
				defer ccancel()
				_, acquired, parentRelease, err := resolver.PrepareAccountProxyPoolRequest(pctx, parent)
				require.NoError(t, err)
				require.True(t, acquired)
				defer parentRelease()
				_, acquired, childRelease, err := resolver.PrepareAccountProxyPoolRequest(cctx, child)
				require.NoError(t, err)
				require.True(t, acquired)
				defer childRelease()
				pm := cache.accountMembers(parent.Proxy.ID, parent.ID)
				cm := cache.accountMembers(child.Proxy.ID, child.ID)
				require.Len(t, pm, 1)
				require.Len(t, cm, 1)
				if samePool && !shared {
					require.NotEqual(t, pm, cm)
					require.Equal(t, child.ID, cache.owner(child.Proxy.ID, cm[0]))
				}
				require.Equal(t, 1, cache.activeCount(child.Proxy.ID, child.ID, cm[0]))
				fullctx, fullcancel := context.WithCancel(context.Background())
				defer fullcancel()
				_, acquired, releaseFull, err := resolver.PrepareAccountProxyPoolRequest(fullctx, child)
				releaseFull()
				require.NoError(t, err)
				require.False(t, acquired)
				ccancel()
				childRelease()
				require.Zero(t, cache.activeCount(child.Proxy.ID, child.ID, cm[0]))
				resolver.ClearAccountProxyPoolAssignment(context.Background(), child.ProxyPoolBindingAccountID())
				require.Empty(t, cache.accountMembers(child.Proxy.ID, child.ID))
				require.Equal(t, pm, cache.accountMembers(parent.Proxy.ID, parent.ID))
				require.Equal(t, 1, cache.activeCount(parent.Proxy.ID, parent.ID, pm[0]))
				parentRelease()
				require.Zero(t, cache.activeCount(parent.Proxy.ID, parent.ID, pm[0]))
			})
		}
	}
}

func TestExcelProxyPoolAdmissionReleasesShadowSlot(t *testing.T) {
	for _, allowWait := range []bool{false, true} {
		t.Run(fmt.Sprintf("wait=%t", allowWait), func(t *testing.T) {
			parent, child := excelTestParent(), excelTestAccount()
			child.Concurrency = 2
			pool := adminAccountProxyPoolAccount(child.ID, 7, 1)
			child.Proxy, child.ProxyID, child.Extra = pool.Proxy, pool.ProxyID, pool.Extra
			selected, err := ComposeExcelShadowRuntimeAccount(child, parent)
			require.NoError(t, err)
			cache := newAdminAccountProxyPoolCache()
			resolver := NewProxyResolverWithAssignmentCache(&adminAccountProxyPoolMemberRepo{members: adminAccountProxyPoolMembers(7, 1)}, nil, cache)
			busyCtx, busyCancel := context.WithCancel(context.Background())
			defer busyCancel()
			_, acquired, busyRelease, err := resolver.PrepareAccountProxyPoolRequest(busyCtx, selected)
			require.NoError(t, err)
			require.True(t, acquired)
			defer busyRelease()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			slots := &excelSharedSlotCache{active: map[int64]int{parent.ID: 1}}
			repo := &excelRuntimeProbeRepo{parent: parent, child: child}
			svc := &OpenAIGatewayService{cfg: &config.Config{}, proxyResolver: resolver, accountRepo: repo, rateLimitService: newExcelTestRateLimiter(t, repo), concurrencyService: NewConcurrencyService(slots)}
			childSlot, err := svc.tryAcquireAccountSlot(ctx, selected.SchedulingAccountID(), selected.Concurrency)
			require.NoError(t, err)
			require.True(t, childSlot.Acquired)
			require.Equal(t, 1, slots.active[child.ID])
			selection, err := svc.newSelectionResult(ctx, selected, true, childSlot.ReleaseFunc, nil, allowWait)
			require.Zero(t, slots.active[child.ID])
			require.Equal(t, 1, slots.active[parent.ID], "proxy exhaustion releases only the shadow slot")
			if allowWait {
				require.NoError(t, err)
				require.False(t, selection.Acquired)
				require.Equal(t, child.ID, selection.WaitPlan.AccountID)
				require.Equal(t, "proxy_ip", selection.WaitPlan.Scope)
				child.ProxyID = nil
				child.Proxy = nil
				require.True(t, IsAccountWaitPlanInvalid(selection.WaitPlan.Validate(ctx)))
			} else {
				require.ErrorIs(t, err, ErrProxyPoolAssignedMembersExhausted)
				require.Nil(t, selection)
			}
			cancel()
			busyRelease()
			require.Zero(t, cache.activeCount(7, child.ID, cache.accountMembers(7, child.ID)[0]))
		})
	}
}

func TestExcelProxyConnectionPoolLeaseRelease(t *testing.T) {
	for _, outcome := range []string{"complete", "failure", "cancel"} {
		t.Run(outcome, func(t *testing.T) {
			parent, child := excelTestParent(), excelTestAccount()
			pool := adminAccountProxyPoolAccount(child.ID, 7, 1)
			child.Proxy, child.ProxyID, child.Extra = pool.Proxy, pool.ProxyID, pool.Extra
			members := adminAccountProxyPoolMembers(7, 1)
			cache := newAdminAccountProxyPoolCache()
			resolver := NewProxyResolverWithAssignmentCache(&adminAccountProxyPoolMemberRepo{members: members}, nil, cache)
			c, _ := excelTestContext("{}")
			requestCtx, cancel := context.WithCancel(c.Request.Context())
			defer cancel()
			c.Request = c.Request.WithContext(requestCtx)
			transport := &excelTestHTTP{do: func(req *http.Request, proxy string, id int64, n int) (*http.Response, error) {
				require.Equal(t, parent.ID, id)
				require.Equal(t, parent.Concurrency, n)
				require.Equal(t, 1, cache.activeCount(7, child.ID, members[0].ID))
				require.Equal(t, "Bearer parent-token", req.Header.Get("Authorization"))
				if outcome == "cancel" {
					cancel()
					return nil, context.Canceled
				}
				if outcome == "failure" {
					return nil, fmt.Errorf("transport unavailable")
				}
				return excelTestSSE(t), nil
			}}
			repo := &excelTestRepo{parent: parent, route: child}
			svc := &AccountTestService{accountRepo: repo, rateLimitService: newExcelTestRateLimiter(t, repo), proxyResolver: resolver, httpUpstream: transport}
			err := svc.testExcelAccountConnection(c, child, "gpt-5.6-sol", "hello", "default")
			if outcome == "complete" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
			require.Equal(t, 1, transport.calls)
			require.Zero(t, cache.activeCount(7, child.ID, members[0].ID))
			require.Empty(t, cache.accountMembers(7, parent.ID))
		})
	}
}

func TestExcelProxyBusinessAndConnectionUseChild(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages", "connection"} {
		t.Run(ingress, func(t *testing.T) {
			parent, child := excelTestParent(), excelTestAccount()
			parent.Proxy = &Proxy{ID: 7, Protocol: ProxyProtocolHTTP, Host: "parent.proxy", Port: 8080}
			parent.ProxyID = &parent.Proxy.ID
			child.Proxy = &Proxy{ID: 8, Protocol: ProxyProtocolHTTP, Host: "child.proxy", Port: 9090}
			child.ProxyID = &child.Proxy.ID
			transport := &excelTestHTTP{do: func(req *http.Request, proxy string, id int64, concurrency int) (*http.Response, error) {
				require.Equal(t, child.Proxy.URL(), proxy)
				require.Equal(t, parent.ID, id)
				require.Equal(t, parent.Concurrency, concurrency)
				require.Equal(t, "Bearer parent-token", req.Header.Get("Authorization"))
				require.Equal(t, "parent-account", req.Header.Get("ChatGPT-Account-ID"))
				return excelTestSSE(t), nil
			}}
			if ingress == "connection" {
				repo := &excelTestRepo{parent: parent, route: child}
				svc := &AccountTestService{accountRepo: repo, rateLimitService: newExcelTestRateLimiter(t, repo), httpUpstream: transport}
				c, _ := excelTestContext("{}")
				require.NoError(t, svc.testExcelAccountConnection(c, child, "gpt-5.6-sol", "hello", "default"))
			} else {
				svc := excelPublicTestService(t, transport)
				svc.accountRepo = &excelTestRepo{parent: parent, route: child}
				raw := excelJSON(t, excelPublicRequest(ingress, false))
				c, _ := excelTestContext(string(raw))
				_, err := excelPublicForward(svc, c, child, raw, ingress)
				require.NoError(t, err)
			}
			require.Equal(t, 1, transport.calls)
		})
	}
}
