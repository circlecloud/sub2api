//go:build unit

package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	httppool "github.com/Wei-Shaw/sub2api/internal/pkg/httpclient"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/stretchr/testify/require"
)

func scopedStatisticsServiceContext(action string) context.Context {
	return adminaccess.WithPrincipal(context.Background(), &adminaccess.Principal{Policy: adminaccess.Policy{Rules: []adminaccess.Rule{{Permissions: []string{action}, GroupIDs: []int64{1}, AccountTypes: []string{"oauth"}, Platforms: []string{"openai"}}}}})
}
func TestScopedAdminUsageServiceRechecksScopeBeforeSnapshot(t *testing.T) {
	a := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, GroupIDs: []int64{2}, Extra: map[string]any{"codex_5h_used_percent": 25.0}}
	repo := &stubQuotaAccountRepo{accounts: map[int64]*Account{1: a}}
	svc := &AccountUsageService{accountRepo: repo}
	u, err := svc.getUsageForAccount(scopedStatisticsServiceContext("accounts.usage.read"), a, false)
	require.Nil(t, u)
	require.Equal(t, 404, infraerrors.Code(err))
}
func TestScopedAdminReferralServiceChecksScopeBeforeResolvingParent(t *testing.T) {
	parentID := int64(2)
	shadow := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, GroupIDs: []int64{1}, ParentAccountID: &parentID}
	parent := &Account{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeOAuth, GroupIDs: []int64{2}}
	svc := &OpenAIQuotaService{accountRepo: &stubQuotaAccountRepo{accounts: map[int64]*Account{1: shadow, 2: parent}}}
	a, err := svc.referralAccount(scopedStatisticsServiceContext("openai.referrals.read"), 1, false)
	require.Nil(t, a)
	require.Equal(t, 404, infraerrors.Code(err))
}

func TestScopedAdminQuotaCacheWriteRechecksScope(t *testing.T) {
	a := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, GroupIDs: []int64{2}}
	repo := &stubQuotaAccountRepo{accounts: map[int64]*Account{1: a}}
	svc := &OpenAIQuotaService{accountRepo: repo}
	err := svc.CacheCreditsSnapshot(scopedStatisticsServiceContext("openai.quota.read"), 1, &OpenAIQuotaUsage{})
	require.Equal(t, 404, infraerrors.Code(err))
	require.Zero(t, repo.extraUpdateCalls)
}

type scopedUsageRecoveryRepo struct {
	stubQuotaAccountRepo
	clears int
}

func (r *scopedUsageRecoveryRepo) ClearError(context.Context, int64) error { r.clears++; return nil }

func TestScopedAdminUsageReadDoesNotRecoverAccount(t *testing.T) {
	for _, platform := range []string{PlatformGemini, PlatformAnthropic} {
		t.Run(platform, func(t *testing.T) {
			a := &Account{ID: 1, Platform: platform, Type: AccountTypeOAuth, GroupIDs: []int64{1}, Status: StatusError, ErrorMessage: "unauthenticated", Credentials: map[string]any{"access_token": "token", "scope": "user:profile"}}
			repo := &scopedUsageRecoveryRepo{stubQuotaAccountRepo: stubQuotaAccountRepo{accounts: map[int64]*Account{1: a}}}
			cache := NewUsageCache()
			cache.apiCache.Store(int64(1), &apiUsageCache{response: &ClaudeUsageResponse{}, timestamp: time.Now()})
			svc := &AccountUsageService{accountRepo: repo, usageLogRepo: &usageBatchLogRepoStub{}, cache: cache}
			ctx := scopedStatisticsServiceContext("accounts.usage.read")
			adminaccess.FromContext(ctx).Policy.Rules[0].Platforms = []string{platform}
			_, err := svc.getUsageForAccount(ctx, a, false)
			require.NoError(t, err)
			require.Zero(t, repo.clears)
			require.Equal(t, StatusError, a.Status)
		})
	}
}

type scopedStatisticsBatchRepo struct{ stubQuotaAccountRepo }

func (r *scopedStatisticsBatchRepo) GetByIDs(ctx context.Context, ids []int64) ([]*Account, error) {
	out := []*Account{}
	for _, id := range ids {
		a, err := r.GetByID(ctx, id)
		if err != nil {
			continue
		}
		out = append(out, a)
	}
	return out, nil
}

type scopedStatisticsLogRepo struct {
	usageBatchLogRepoStub
	reads int
}

func (r *scopedStatisticsLogRepo) GetAccountTodayStats(context.Context, int64) (*usagestats.AccountStats, error) {
	r.reads++
	return &usagestats.AccountStats{Cost: 23}, nil
}
func (r *scopedStatisticsLogRepo) GetAccountWindowStats(context.Context, int64, time.Time) (*usagestats.AccountStats, error) {
	r.reads++
	return &usagestats.AccountStats{Cost: 23}, nil
}

func TestScopedAdminBatchRejectsWholeRequestBeforeData(t *testing.T) {
	for _, action := range []string{"accounts.usage.read", "accounts.stats.read"} {
		for _, id := range []int64{2, 3} {
			t.Run(fmt.Sprintf("%s/id=%d", action, id), func(t *testing.T) {
				repo := &scopedStatisticsBatchRepo{stubQuotaAccountRepo: stubQuotaAccountRepo{accounts: map[int64]*Account{1: {ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, GroupIDs: []int64{1}}, 2: {ID: 2, Platform: PlatformOpenAI, Type: AccountTypeOAuth, GroupIDs: []int64{2}}}}}
				logs := &scopedStatisticsLogRepo{}
				svc := &AccountUsageService{accountRepo: repo, usageLogRepo: logs, cache: NewUsageCache()}
				ctx := scopedStatisticsServiceContext(action)
				var err error
				if action == "accounts.usage.read" {
					_, _, err = svc.GetUsageBatch(ctx, []int64{1, id}, true)
				} else {
					_, err = svc.GetTodayStatsBatch(ctx, []int64{1, id})
				}
				require.Equal(t, 404, infraerrors.Code(err))
				require.Zero(t, logs.reads)
				require.Zero(t, repo.extraUpdateCalls)
			})
		}
	}
}

func TestScopedAdminQuotaReadCachesWithoutSchedulingProjection(t *testing.T) {
	for _, restricted := range []bool{false, true} {
		for _, used := range []float64{25, 100} {
			t.Run(fmt.Sprintf("restricted=%t/used=%.0f", restricted, used), func(t *testing.T) {
				now := time.Now().UTC()
				reset := now.Add(time.Hour)
				account := codexAdmissionTestAccount(t, 1)
				account.GroupIDs = []int64{1}
				if used < 100 {
					account.RateLimitedAt, account.RateLimitResetAt = &now, &reset
				}
				repo := newCodexQuotaStateRepo(account)
				svc := &OpenAIQuotaService{accountRepo: repo}
				balance := "12.50"
				usage := &OpenAIQuotaUsage{
					FetchedAt: now.Unix(), ObservedAtUnixNano: fmt.Sprint(now.UnixNano()),
					creditsScope: openAICodexCreditsScope(account),
					Credits:      &OpenAICredits{HasCredits: true, Balance: &balance},
					RateLimit: &OpenAIRateLimit{PrimaryWindow: &OpenAIRateLimitWindow{
						UsedPercent: used, LimitWindowSeconds: 18000, ResetAt: reset.Unix(),
					}},
				}
				ctx := context.Background()
				if restricted {
					ctx = scopedStatisticsServiceContext("openai.quota.read")
				}
				require.NoError(t, svc.CacheCreditsSnapshot(ctx, account.ID, usage))
				current, err := repo.GetByID(ctx, account.ID)
				require.NoError(t, err)
				require.Equal(t, 1, repo.extraWrites)
				require.Equal(t, used, current.Extra["codex_5h_used_percent"])
				require.Equal(t, openAICreditsSnapshot{Credits: usage.Credits, FetchedAt: usage.FetchedAt, ObservedAtUnixNano: usage.ObservedAtUnixNano}, current.Extra[openaiQuotaCreditsKey])
				if restricted {
					require.Zero(t, repo.sets)
					require.Zero(t, repo.clears)
					require.Equal(t, account.RateLimitedAt, current.RateLimitedAt)
					require.Equal(t, account.RateLimitResetAt, current.RateLimitResetAt)
				} else if used < 100 {
					require.Equal(t, 1, repo.clears)
					require.Zero(t, repo.sets)
				} else {
					require.Equal(t, 1, repo.sets)
					require.Zero(t, repo.clears)
				}
			})
		}
	}
}

func TestScopedAdminQuotaReadPreservesObservationValidation(t *testing.T) {
	for _, rejection := range []string{"identity", "older observation"} {
		t.Run(rejection, func(t *testing.T) {
			account := codexAdmissionTestAccount(t, 1)
			account.GroupIDs = []int64{1}
			observed := time.Now().Add(-2 * time.Second).Truncate(time.Second).Add(2 * time.Millisecond)
			account.Extra[openaiQuotaCreditsKey] = openAICreditsSnapshot{FetchedAt: observed.Unix(), ObservedAtUnixNano: fmt.Sprint(observed.UnixNano())}
			usage := &OpenAIQuotaUsage{
				FetchedAt: observed.Unix(), ObservedAtUnixNano: fmt.Sprint(observed.Add(-time.Millisecond).UnixNano()),
				creditsScope: openAICodexCreditsScope(account),
			}
			if rejection == "identity" {
				usage.creditsScope = "different-identity"
				usage.ObservedAtUnixNano = fmt.Sprint(observed.Add(time.Millisecond).UnixNano())
			}
			repo := newCodexQuotaStateRepo(account)
			svc := &OpenAIQuotaService{accountRepo: repo}
			require.NoError(t, svc.CacheCreditsSnapshot(scopedStatisticsServiceContext("openai.quota.read"), account.ID, usage))
			require.Zero(t, repo.extraWrites)
			require.Zero(t, repo.sets)
			require.Zero(t, repo.clears)
		})
	}
}

func TestScopedAdminDisabledUsageChecksScopeBeforeCachedReads(t *testing.T) {
	for _, method := range []string{"GetUsage", "GetPassiveUsage"} {
		for _, tc := range []struct {
			name                  string
			excel, allowed        bool
			rowGroup, parentGroup int64
		}{
			{name: "row outside scope", rowGroup: 2, parentGroup: 1},
			{name: "parent outside scope", excel: true, rowGroup: 1, parentGroup: 2},
			{name: "row in scope", allowed: true, rowGroup: 1, parentGroup: 1},
			{name: "parent in scope", excel: true, allowed: true, rowGroup: 1, parentGroup: 1},
		} {
			t.Run(method+"/"+tc.name, func(t *testing.T) {
				parentID := int64(2)
				account := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusError, GroupIDs: []int64{tc.rowGroup}, Extra: map[string]any{"codex_5h_used_percent": 25.0}}
				parent := &Account{ID: parentID, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, GroupIDs: []int64{tc.parentGroup}, Extra: map[string]any{"codex_5h_used_percent": 37.0}}
				if tc.excel {
					account.ParentAccountID, account.UpstreamProtocol = &parentID, UpstreamProtocolExcel
				}
				repo := &stubQuotaAccountRepo{accounts: map[int64]*Account{account.ID: account, parentID: parent}}
				logs := &scopedStatisticsLogRepo{}
				svc := &AccountUsageService{accountRepo: repo, usageLogRepo: logs, cache: NewUsageCache()}
				ctx := scopedStatisticsServiceContext("accounts.usage.read")
				var usage *UsageInfo
				var err error
				if method == "GetUsage" {
					usage, err = svc.GetUsage(ctx, account.ID, true)
				} else {
					usage, err = svc.GetPassiveUsage(ctx, account.ID)
				}
				if tc.allowed {
					require.NoError(t, err)
					require.NotNil(t, usage.FiveHour)
					expected := 25.0
					if tc.excel {
						expected = 37.0
					}
					require.Equal(t, expected, usage.FiveHour.Utilization)
					require.Equal(t, 1, logs.reads)
				} else {
					require.Nil(t, usage)
					require.Equal(t, 404, infraerrors.Code(err))
					require.Zero(t, logs.reads)
				}
				require.Zero(t, repo.extraUpdateCalls)
				require.Equal(t, StatusError, account.Status)
			})
		}
	}
}

func TestScopedAdminWebPassiveUsageChecksScope(t *testing.T) {
	for _, allowed := range []bool{false, true} {
		t.Run(fmt.Sprintf("allowed=%t", allowed), func(t *testing.T) {
			groupID := int64(2)
			if allowed {
				groupID = 1
			}
			account := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeWeb, Status: StatusActive, GroupIDs: []int64{groupID}}
			svc := &AccountUsageService{accountRepo: &stubQuotaAccountRepo{accounts: map[int64]*Account{1: account}}}
			ctx := scopedStatisticsServiceContext("accounts.usage.read")
			adminaccess.FromContext(ctx).Policy.Rules[0].AccountTypes = []string{AccountTypeWeb}
			usage, err := svc.GetPassiveUsage(ctx, account.ID)
			if allowed {
				require.NoError(t, err)
				require.Equal(t, "passive", usage.Source)
			} else {
				require.Nil(t, usage)
				require.Equal(t, 404, infraerrors.Code(err))
			}
		})
	}
}

func TestScopedAdminExcelTodayStatsBatchChecksParentScope(t *testing.T) {
	for _, batchSQL := range []bool{false, true} {
		for _, parentScope := range []string{"allowed", "outside scope", "missing"} {
			t.Run(fmt.Sprintf("batch=%t/parent=%s", batchSQL, parentScope), func(t *testing.T) {
				parentID := int64(2)
				parent := &Account{ID: parentID, Platform: PlatformOpenAI, Type: AccountTypeOAuth, GroupIDs: []int64{1}}
				accounts := map[int64]*Account{
					1: {ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, GroupIDs: []int64{1}, ParentAccountID: &parentID, UpstreamProtocol: UpstreamProtocolExcel},
					2: parent,
					3: {ID: 3, Platform: PlatformOpenAI, Type: AccountTypeOAuth, GroupIDs: []int64{1}},
				}
				if parentScope == "outside scope" {
					parent.GroupIDs = []int64{2}
				} else if parentScope == "missing" {
					delete(accounts, parentID)
				}
				logs := &excelTodayLogRepo{stats: map[int64]*usagestats.AccountStats{parentID: {Cost: 23}, 3: {Cost: 11}}}
				batchLogs := &excelTodayBatchLogRepo{excelTodayLogRepo: logs}
				svc := &AccountUsageService{accountRepo: &excelTodayAccountRepo{accounts: accounts}, usageLogRepo: logs}
				if batchSQL {
					svc.usageLogRepo = batchLogs
				}
				ctx := scopedStatisticsServiceContext("accounts.stats.read")
				single, singleErr := svc.GetTodayStats(ctx, 1)
				batch, batchErr := svc.GetTodayStatsBatch(ctx, []int64{3, 1})
				if parentScope == "allowed" {
					require.NoError(t, singleErr)
					require.NoError(t, batchErr)
					require.Len(t, batch, 2)
					require.Equal(t, 23.0, single.Cost)
					require.Equal(t, single, batch[1])
					require.Equal(t, 11.0, batch[3].Cost)
					if batchSQL {
						require.ElementsMatch(t, []int64{3, parentID}, batchLogs.batchIDs)
					} else {
						require.ElementsMatch(t, []int64{parentID, 3, parentID}, logs.singleIDs)
					}
				} else {
					require.Nil(t, single)
					require.Nil(t, batch)
					require.Equal(t, 404, infraerrors.Code(singleErr))
					require.Equal(t, 404, infraerrors.Code(batchErr))
					require.Empty(t, logs.singleIDs)
					require.Empty(t, batchLogs.batchIDs)
				}
			})
		}
	}
}

func TestScopedAdminSnapshotWriteDoesNotNotifyAutomaticReset(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, GroupIDs: []int64{1}}
		repo := &stubQuotaAccountRepo{accounts: map[int64]*Account{1: a}}
		svc := &AccountUsageService{accountRepo: repo}
		notifier := NewOpenAIQuotaAutoResetService(nil, nil, nil, nil, nil, nil, nil)
		openAIAutoResetNotifierRegistry.Lock()
		previous := openAIAutoResetNotifierRegistry.service
		openAIAutoResetNotifierRegistry.service = notifier
		openAIAutoResetNotifierRegistry.Unlock()
		defer func() {
			openAIAutoResetNotifierRegistry.Lock()
			openAIAutoResetNotifierRegistry.service = previous
			openAIAutoResetNotifierRegistry.Unlock()
			notifier.cancel()
		}()
		svc.persistOpenAICodexProbeSnapshotContext(scopedStatisticsServiceContext("accounts.usage.read"), 1, map[string]any{"codex_5h_used_percent": 25.0})
		synctest.Wait()
		require.Equal(t, 1, repo.extraUpdateCalls)
		require.Empty(t, notifier.queue)
	})
}

func TestScopedAdminQuotaHeaderReloadRechecksScope(t *testing.T) {
	a := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, GroupIDs: []int64{2}}
	svc := &OpenAIQuotaService{accountRepo: &stubQuotaAccountRepo{accounts: map[int64]*Account{1: a}}}
	headers, _, err := svc.buildCodexQuotaHeaders(scopedStatisticsServiceContext("openai.quota.read"), 1, "token", "upstream-id", false)
	require.Nil(t, headers)
	require.Equal(t, 404, infraerrors.Code(err))
}

func TestScopedAdminGrokQuotaReloadRechecksScope(t *testing.T) {
	a := &Account{ID: 1, Platform: PlatformGrok, Type: AccountTypeOAuth, GroupIDs: []int64{2}}
	svc := &GrokQuotaService{accountRepo: &stubQuotaAccountRepo{accounts: map[int64]*Account{1: a}}}
	ctx := scopedStatisticsServiceContext("accounts.usage.read")
	adminaccess.FromContext(ctx).Policy.Rules[0].Platforms = []string{PlatformGrok}
	account, err := svc.loadGrokOAuthAccount(ctx, 1)
	require.Nil(t, account)
	require.Equal(t, 404, infraerrors.Code(err))
}

func TestScopedAdminGrokBillingChecksScopeBeforeJoiningFlight(t *testing.T) {
	a := &Account{ID: 1, Platform: PlatformGrok, Type: AccountTypeOAuth, GroupIDs: []int64{2}}
	svc := &GrokQuotaService{accountRepo: &stubQuotaAccountRepo{accounts: map[int64]*Account{1: a}}}
	ctx := scopedStatisticsServiceContext("accounts.usage.read")
	adminaccess.FromContext(ctx).Policy.Rules[0].Platforms = []string{PlatformGrok}
	result, err := svc.ProbeBilling(ctx, 1)
	require.Nil(t, result)
	require.Equal(t, 404, infraerrors.Code(err))
}
func TestScopedAdminGrokSharedFlightPreservesPrincipal(t *testing.T) {
	svc := &GrokQuotaService{}
	ctx := scopedStatisticsServiceContext("accounts.usage.read")
	_, err := svc.runProbeFlight(ctx, "context", func(shared context.Context) (*GrokQuotaProbeResult, error) {
		if adminaccess.FromContext(ctx) != adminaccess.FromContext(shared) {
			return nil, fmt.Errorf("共享任务丢失授权身份")
		}
		return &GrokQuotaProbeResult{}, nil
	})
	require.NoError(t, err)
}

type scopedQuotaParentDisappears struct {
	AccountRepository
	shadow, parent *Account
	parentReads    int
}

func (r *scopedQuotaParentDisappears) GetByID(_ context.Context, id int64) (*Account, error) {
	if id == r.shadow.ID {
		return r.shadow, nil
	}
	r.parentReads++
	if r.parentReads == 1 {
		return r.parent, nil
	}
	return nil, fmt.Errorf("母账户读取失败")
}
func TestScopedAdminQuotaHeaderParentResolveFailureFailsClosed(t *testing.T) {
	parentID := int64(2)
	repo := &scopedQuotaParentDisappears{shadow: &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, GroupIDs: []int64{1}, ParentAccountID: &parentID}, parent: &Account{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeOAuth, GroupIDs: []int64{1}}}
	svc := &OpenAIQuotaService{accountRepo: repo}
	headers, _, err := svc.buildCodexQuotaHeaders(scopedStatisticsServiceContext("openai.quota.read"), 1, "old-token", "old-account-id", false)
	require.Nil(t, headers)
	require.Equal(t, 404, infraerrors.Code(err))
}

type scopedUsageRoundTripper func(*http.Request) (*http.Response, error)

func (f scopedUsageRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestScopedAdminOpenAIUsageRefreshNeverGeneratesModelRequests(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		restricted, shadow, full bool
		wantProbe                int
		wantUsage                float64
	}{
		{"受限普通账户", true, false, false, 0, 37}, {"受限影子账户", true, true, false, 0, 67},
		{"JWT普通账户", false, false, false, 1, 98}, {"全权密钥普通账户", false, false, true, 1, 98},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parentID := int64(2)
			a := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, GroupIDs: []int64{1}, Credentials: map[string]any{"access_token": "test-token", "chatgpt_account_id": "test-account"}}
			parent := &Account{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeOAuth, GroupIDs: []int64{1}, Credentials: a.Credentials}
			if tc.shadow {
				a.ParentAccountID = &parentID
				a.QuotaDimension = QuotaDimensionSpark
			}
			repo := newSparkShadowUsageTestRepo(a, parent)
			updates := repo.updateExtraCh
			var quotaCalls, nonReadCalls int
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					nonReadCalls++
				}
				if strings.HasSuffix(r.URL.Path, "/usage") {
					quotaCalls++
				}
				w.Header().Set("Content-Type", "application/json")
				if !strings.HasSuffix(r.URL.Path, "/usage") {
					_, _ = w.Write([]byte(`[]`))
					return
				}
				_, _ = w.Write([]byte(`{"rate_limit":{"primary_window":{"used_percent":37,"limit_window_seconds":18000,"reset_after_seconds":3600}},"additional_rate_limits":[{"metered_feature":"codex_bengalfox","rate_limit":{"primary_window":{"used_percent":67,"limit_window_seconds":18000,"reset_after_seconds":3600}}}],"rate_limit_reset_credits":{"available_count":0}}`))
			}))
			defer upstream.Close()
			quota := NewOpenAIQuotaService(repo, nil, NewOpenAITokenProvider(repo, nil, nil), newQuotaRedirectingFactory(upstream), nil)
			client, err := httppool.GetClient(httppool.Options{Timeout: 15 * time.Second, ResponseHeaderTimeout: 10 * time.Second})
			require.NoError(t, err)
			previous := client.Transport
			defer func() { client.Transport = previous }()
			probeCalls := 0
			client.Transport = scopedUsageRoundTripper(func(r *http.Request) (*http.Response, error) {
				probeCalls++
				require.Equal(t, http.MethodGet, r.Method)
				require.True(t, strings.HasSuffix(r.URL.Path, "/usage"))
				body := `{"rate_limit":{"primary_window":{"used_percent":98,"limit_window_seconds":18000,"reset_after_seconds":3600}}}`
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
			})
			svc := &AccountUsageService{accountRepo: repo, openAIQuotaService: quota, cache: NewUsageCache()}
			ctx := context.Background()
			if tc.restricted {
				ctx = scopedStatisticsServiceContext("accounts.usage.read")
			}
			if tc.full {
				ctx = adminaccess.WithPrincipal(ctx, &adminaccess.Principal{Policy: adminaccess.Policy{FullAccess: true}})
			}
			usage, err := svc.GetUsageForAccount(ctx, a, true)
			require.NoError(t, err)
			require.Equal(t, tc.wantProbe, probeCalls, "额度探测应使用预期传输")
			if tc.restricted {
				require.Equal(t, 1, quotaCalls)
				require.Zero(t, nonReadCalls)
			} else {
				require.Zero(t, quotaCalls)
			}
			require.NotNil(t, usage.FiveHour)
			require.Equal(t, tc.wantUsage, usage.FiveHour.Utilization)
			select {
			case <-updates:
			case <-time.After(time.Second):
				t.Fatal("展示快照未写入")
			}
		})
	}
}
