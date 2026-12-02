package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	httppool "github.com/Wei-Shaw/sub2api/internal/pkg/httpclient"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func codexCreditsTestBalance(balance string) *OpenAICredits {
	return &OpenAICredits{Balance: &balance}
}

func codexCreditsTestAccount(now time.Time) *Account {
	account := &Account{ID: 901, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true,
		Credentials: map[string]any{"access_token": "token", "chatgpt_account_id": "workspace"},
		Extra: map[string]any{OpenAIAllowCreditsExtraKey: true,
			"codex_5h_used_percent": 100.0, "codex_7d_used_percent": 100.0,
			"codex_5h_reset_at": now.Add(time.Hour).Format(time.RFC3339), "codex_7d_reset_at": now.Add(24 * time.Hour).Format(time.RFC3339),
			"codex_usage_updated_at": now.Format(time.RFC3339),
			openaiQuotaCreditsKey:    openAICreditsSnapshot{Credits: codexCreditsTestBalance("2.5"), FetchedAt: now.Unix()},
		},
	}
	bindOpenAICodexCreditsSnapshot(account, account.Extra)
	return account
}

func TestCodexCreditsWhamExhaustion(t *testing.T) {
	for _, tc := range []struct {
		name, credits string
		available     bool
	}{
		{"has credits", `,"credits":{"has_credits":true,"unlimited":false,"balance":"2.5"}`, true},
		{"unlimited", `,"credits":{"unlimited":true,"balance":null}`, false},
		{"no credits", `,"credits":{"has_credits":true,"balance":"0"}`, false},
		{"balance alone", `,"credits":{"balance":"100"}`, true}, {"missing", ``, false}, {"null", `,"credits":null`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"rate_limit":{"primary_window":{"used_percent":100,"limit_window_seconds":18000,"reset_after_seconds":3600}}` + tc.credits + `}`
			updates, reset, _, err := extractOpenAIWhamUsageSnapshot(&http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
			require.NoError(t, err)
			require.NotNil(t, reset, "the raw observation preserves plan exhaustion")
			account := codexCreditsTestAccount(time.Now())
			account.Extra[openaiQuotaCreditsKey] = updates[openaiQuotaCreditsKey]
			require.Equal(t, tc.available, hasOpenAICodexCreditsBalance(account))
			require.Nil(t, codexObservationRateLimitResetAt(account, reset), "enabled credits observations never create plan cooldowns")
			require.False(t, codexSnapshotProvesAvailable(updates), "credits alone do not recover a real rate limit")
		})
	}
}

func TestCodexCreditsPermissionWhamAndSnapshot(t *testing.T) {
	client, err := httppool.GetClient(httppool.Options{Timeout: 15 * time.Second, ResponseHeaderTimeout: 10 * time.Second})
	require.NoError(t, err)
	original := client.Transport
	t.Cleanup(func() { client.Transport = original })
	for _, allowed := range []any{nil, false, true, "true", 1} {
		for _, used := range []int{20, 100} {
			t.Run(fmt.Sprintf("%v/%d", allowed, used), func(t *testing.T) {
				a := codexCreditsTestAccount(time.Now())
				delete(a.Extra, OpenAIAllowCreditsExtraKey)
				if allowed != nil {
					a.Extra[OpenAIAllowCreditsExtraKey] = allowed
				}
				client.Transport = usagePredictionRoundTripper(func(req *http.Request) (*http.Response, error) {
					body := fmt.Sprintf(`{"rate_limit":{"primary_window":{"used_percent":%d,"limit_window_seconds":18000,"reset_after_seconds":3600},"secondary_window":{"used_percent":%d,"limit_window_seconds":604800,"reset_after_seconds":86400}},"credits":{"has_credits":true}}`, used, used)
					return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
				})
				repo := newCodexQuotaStateRepo(a)
				updates, reset, err := (&AccountUsageService{accountRepo: repo}).probeOpenAICodexSnapshotViaWham(context.Background(), a)
				require.NoError(t, err)
				require.Equal(t, used == 100 && allowed != true, reset != nil)
				require.Equal(t, used == 100 && allowed != true, codexQuotaTestLimited(t, repo, a.ID))
				require.Equal(t, openAICodexCreditsScope(a), updates[openAICodexCreditsScopeKey])
			})
		}
	}
}

func TestCodexCreditsBalanceAdmission(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	for _, tc := range []struct {
		name      string
		mutate    func(*Account)
		available bool
	}{
		{"current", func(*Account) {}, true},
		{"permission missing", func(a *Account) { delete(a.Extra, OpenAIAllowCreditsExtraKey) }, false},
		{"permission disabled", func(a *Account) { a.Extra[OpenAIAllowCreditsExtraKey] = false }, false},
		{"permission string", func(a *Account) { a.Extra[OpenAIAllowCreditsExtraKey] = "true" }, false},
		{"permission number", func(a *Account) { a.Extra[OpenAIAllowCreditsExtraKey] = 1 }, false},
		{"expired", func(a *Account) {
			a.Extra[openaiQuotaCreditsKey] = openAICreditsSnapshot{Credits: codexCreditsTestBalance("2.5"), FetchedAt: now.Add(-openAIProbeCacheTTL - time.Second).Unix()}
		}, true},
		{"future", func(a *Account) {
			a.Extra[openaiQuotaCreditsKey] = openAICreditsSnapshot{Credits: codexCreditsTestBalance("2.5"), FetchedAt: now.Add(time.Minute).Unix()}
		}, true},
		{"metadata independent", func(a *Account) {
			a.Extra[openaiQuotaCreditsKey] = map[string]any{"fetched_at": "legacy", "credits": map[string]any{"balance": "2.5", "has_credits": "legacy"}}
		}, true},
		{"unbound", func(a *Account) { delete(a.Extra, openAICodexCreditsScopeKey) }, true},
		{"copied row", func(a *Account) { a.ID++ }, true},
		{"workspace", func(a *Account) { a.Credentials["chatgpt_account_id"] = "other" }, true},
		{"zero", func(a *Account) {
			a.Extra[openaiQuotaCreditsKey] = openAICreditsSnapshot{Credits: codexCreditsTestBalance("0")}
		}, false},
		{"unknown", func(a *Account) {
			a.Extra[openaiQuotaCreditsKey] = openAICreditsSnapshot{Credits: &OpenAICredits{HasCredits: true, Unlimited: true}}
		}, false},
		{"shadow", func(a *Account) { id := int64(100); a.ParentAccountID = &id }, false},
		{"Excel", func(a *Account) { a.UpstreamProtocol = UpstreamProtocolExcel }, false},
		{"Spark", func(a *Account) { a.QuotaDimension = QuotaDimensionSpark }, false},
		{"malformed", func(a *Account) { a.Extra[openaiQuotaCreditsKey] = "bad" }, false},
		{"null", func(a *Account) { a.Extra[openaiQuotaCreditsKey] = nil }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := codexCreditsTestAccount(now)
			tc.mutate(a)
			raw, err := json.Marshal(a.Extra)
			require.NoError(t, err)
			require.NoError(t, json.Unmarshal(raw, &a.Extra))
			require.Equal(t, tc.available, hasOpenAICodexCreditsBalance(a))
		})
	}
	a := codexCreditsTestAccount(now)
	delete(a.Credentials, "chatgpt_account_id")
	bindOpenAICodexCreditsSnapshot(a, a.Extra)
	require.True(t, hasOpenAICodexCreditsBalance(a))
	a.Credentials["access_token"] = "new identity"
	require.True(t, hasOpenAICodexCreditsBalance(a))
}

func TestCodexCreditsSuccessfulHeadersAndReal429(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusTooManyRequests} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			a := codexCreditsTestAccount(time.Now())
			headers := http.Header{"X-Codex-Primary-Used-Percent": {"100"}, "X-Codex-Primary-Reset-After-Seconds": {"3600"}, "X-Codex-Primary-Window-Minutes": {"300"}}
			updates, reset, err := extractOpenAICodexProbeSnapshotForAccount(&http.Response{StatusCode: status, Header: headers}, a)
			require.NoError(t, err)
			require.Equal(t, status == http.StatusOK, reset == nil)
			require.NotContains(t, updates, openaiQuotaCreditsKey)
			repo := newCodexQuotaStateRepo(a)
			if status == http.StatusTooManyRequests {
				(&RateLimitService{accountRepo: repo, openAICodexBalanceRefresh: func(context.Context, *Account) (int, bool) { return 0, true }}).handle429(context.Background(), a, headers, nil)
			} else {
				(&OpenAIGatewayService{accountRepo: repo}).ObserveCodexUsageHeaders(context.Background(), a, headers)
			}
			require.Equal(t, status == http.StatusTooManyRequests, codexQuotaTestLimited(t, repo, a.ID))
			require.Zero(t, repo.clears)
		})
	}
}

func TestCodexCreditsRefreshAfterManualRecovery(t *testing.T) {
	client, err := httppool.GetClient(httppool.Options{Timeout: 15 * time.Second, ResponseHeaderTimeout: 10 * time.Second})
	require.NoError(t, err)
	original := client.Transport
	t.Cleanup(func() { client.Transport = original })
	for _, tc := range []struct {
		name, credits string
		fail          bool
	}{
		{name: "positive balance", credits: `,"credits":{"balance":"2.5"}`},
		{name: "unlimited", credits: `,"credits":{"unlimited":true}`},
		{name: "missing credits"}, {name: "null credits", credits: `,"credits":null`},
		{name: "zero balance", credits: `,"credits":{"has_credits":true,"balance":"0"}`}, {name: "failed refresh", fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := codexCreditsTestAccount(time.Now())
			a.Extra[openaiQuotaCreditsKey] = openAICreditsSnapshot{Credits: codexCreditsTestBalance("2.5"), FetchedAt: time.Now().Add(-openAIProbeCacheTTL - time.Minute).Unix()}
			client.Transport = usagePredictionRoundTripper(func(req *http.Request) (*http.Response, error) {
				if tc.fail {
					return nil, fmt.Errorf("offline probe failure")
				}
				body := `{"rate_limit":{"primary_window":{"used_percent":100,"limit_window_seconds":18000,"reset_after_seconds":3600},"secondary_window":{"used_percent":100,"limit_window_seconds":604800,"reset_after_seconds":86400}}` + tc.credits + `}`
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
			})
			repo := newCodexQuotaStateRepo(a)
			svc := &AccountUsageService{accountRepo: repo, cache: NewUsageCache()}
			_, err := svc.getOpenAIUsage(context.Background(), a, true)
			require.NoError(t, err)
			require.False(t, codexQuotaTestLimited(t, repo, a.ID))
			require.False(t, a.IsRateLimited())
			require.Zero(t, repo.clears)
			require.Empty(t, repo.sessionEnds)
		})
	}
}

func TestCodexCreditsCancelledRefreshPreservesRecovery(t *testing.T) {
	client, err := httppool.GetClient(httppool.Options{Timeout: 15 * time.Second, ResponseHeaderTimeout: 10 * time.Second})
	require.NoError(t, err)
	original := client.Transport
	t.Cleanup(func() { client.Transport = original })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client.Transport = usagePredictionRoundTripper(func(req *http.Request) (*http.Response, error) { cancel(); return nil, req.Context().Err() })
	a := codexCreditsTestAccount(time.Now())
	repo := newCodexQuotaStateRepo(a)
	_, err = (&AccountUsageService{accountRepo: repo, cache: NewUsageCache()}).getOpenAIUsage(ctx, a, true)
	require.NoError(t, err)
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	require.False(t, codexQuotaTestLimited(t, repo, a.ID))
	require.Zero(t, repo.sets)
}

func TestCodexCreditsCachedDisplayPreservesRecovery(t *testing.T) {
	a := codexCreditsTestAccount(time.Now())
	repo := newCodexQuotaStateRepo(a)
	cache := NewUsageCache()
	cache.openAIProbeCache.Store(a.ID, time.Now())
	svc := &AccountUsageService{accountRepo: repo, cache: cache}
	_, err := svc.getOpenAIUsage(context.Background(), a, false)
	require.NoError(t, err)
	require.False(t, codexQuotaTestLimited(t, repo, a.ID))
	require.Zero(t, repo.sets)
}

func queryCodexCreditsWhamUsage(t *testing.T, repo AccountRepository, account *Account, bodies ...string) (*OpenAIQuotaService, []*OpenAIQuotaUsage) {
	t.Helper()
	responses := make(chan string, len(bodies))
	for _, body := range bodies {
		responses <- body
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/backend-api/wham/usage" {
			_, _ = w.Write([]byte(<-responses))
		} else {
			_, _ = w.Write([]byte(`{"available_count":0,"credits":[]}`))
		}
	}))
	t.Cleanup(server.Close)
	tokens := &stubQuotaTokenCache{tokens: map[string]string{OpenAITokenCacheKey(account): account.GetOpenAIAccessToken()}}
	svc := NewOpenAIQuotaService(repo, nil, NewOpenAITokenProvider(repo, tokens, nil), newQuotaRedirectingFactory(server), nil)
	usages := make([]*OpenAIQuotaUsage, 0, len(bodies))
	for range bodies {
		usage, err := svc.QueryUsage(context.Background(), account.ID)
		require.NoError(t, err)
		usages = append(usages, usage)
	}
	return svc, usages
}

func TestCodexCreditsWhamProducersUseOrdinaryRateLimit(t *testing.T) {
	for _, producer := range []string{"credits", "post reset", "auto reset"} {
		for _, allow := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/allow=%v", producer, allow), func(t *testing.T) {
				a := codexAdmissionTestAccount(t, 98503)
				a.Credentials["chatgpt_account_id"] = t.Name()
				a.Extra[OpenAIAllowCreditsExtraKey] = allow
				repo := newCodexQuotaStateRepo(a)
				svc, usages := queryCodexCreditsWhamUsage(t, repo, a, `{"rate_limit":{"primary_window":{"used_percent":100,"limit_window_seconds":18000,"reset_after_seconds":3600}},"credits":{"has_credits":true}}`)
				switch producer {
				case "credits":
					require.NoError(t, svc.CacheCreditsSnapshot(context.Background(), a.ID, usages[0]))
				case "post reset":
					require.NoError(t, svc.CachePostResetSnapshot(context.Background(), a.ID, usages[0]))
				case "auto reset":
					current, _ := repo.GetByID(context.Background(), a.ID)
					accepted, err := (&OpenAIQuotaAutoResetService{accountRepo: repo, quota: svc}).persistFreshUsage(context.Background(), current, usages[0], time.Now())
					require.NoError(t, err)
					require.True(t, accepted)
				}
				require.Equal(t, !allow, codexQuotaTestLimited(t, repo, a.ID))
				// Configuration reads never replay stored exhausted display values.
				require.NoError(t, repo.UpdateExtra(context.Background(), a.ID, map[string]any{OpenAIAllowCreditsExtraKey: !allow}))
				require.Equal(t, !allow, codexQuotaTestLimited(t, repo, a.ID))
				require.Zero(t, repo.clears)
			})
		}
	}
}

func TestCodexCreditsWhamAccountChangePolicy(t *testing.T) {
	for _, change := range []string{"timestamp", "identity"} {
		t.Run(change, func(t *testing.T) {
			a := codexAdmissionTestAccount(t, 98504)
			a.Credentials["chatgpt_account_id"] = t.Name()
			reset := time.Now().Add(time.Hour)
			a.RateLimitResetAt = &reset
			repo := newCodexQuotaStateRepo(a)
			svc, usages := queryCodexCreditsWhamUsage(t, repo, a, `{"rate_limit":{"primary_window":{"used_percent":100,"limit_window_seconds":18000,"reset_after_seconds":7200}}}`)
			repo.mu.Lock()
			if change == "identity" {
				repo.rows[a.ID].Credentials["chatgpt_account_id"] = "new"
			}
			repo.rows[a.ID].UpdatedAt = time.Now()
			repo.mu.Unlock()
			require.NoError(t, svc.CacheCreditsSnapshot(context.Background(), a.ID, usages[0]))
			current, _ := repo.GetByID(context.Background(), a.ID)
			require.NotNil(t, current.RateLimitResetAt)
			if change == "timestamp" {
				require.True(t, current.RateLimitResetAt.After(reset))
				require.Equal(t, 100.0, current.Extra["codex_5h_used_percent"])
				require.Equal(t, 1, repo.sets)
			} else {
				require.True(t, reset.Equal(*current.RateLimitResetAt))
				require.Zero(t, repo.sets)
			}
		})
	}
}

func TestCodexCreditsWhamProbeAppliesValidObservationAfterRecovery(t *testing.T) {
	client, err := httppool.GetClient(httppool.Options{Timeout: 15 * time.Second, ResponseHeaderTimeout: 10 * time.Second})
	require.NoError(t, err)
	original := client.Transport
	t.Cleanup(func() { client.Transport = original })
	a := codexAdmissionTestAccount(t, 98505)
	reset := time.Now().Add(time.Hour)
	a.RateLimitResetAt = &reset
	repo := newCodexQuotaStateRepo(a)
	client.Transport = usagePredictionRoundTripper(func(req *http.Request) (*http.Response, error) {
		require.NoError(t, repo.ClearRateLimit(context.Background(), a.ID))
		body := `{"rate_limit":{"primary_window":{"used_percent":100,"limit_window_seconds":18000,"reset_after_seconds":7200}}}`
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
	})
	_, err = (&AccountUsageService{accountRepo: repo, cache: NewUsageCache()}).getOpenAIUsage(context.Background(), a, true)
	require.NoError(t, err)
	require.True(t, codexQuotaTestLimited(t, repo, a.ID))
	current, err := repo.GetByID(context.Background(), a.ID)
	require.NoError(t, err)
	require.False(t, isOpenAIDefaultAccountAdmissionEligible(current, time.Now()))
	gateway := &OpenAIGatewayService{accountRepo: repo}
	require.True(t, IsAccountWaitPlanInvalid(gateway.PrepareAccountWaitPlan(&AccountWaitPlan{AccountID: a.ID}).Validate(context.Background())))
	require.Equal(t, 100.0, current.Extra["codex_5h_used_percent"])
	require.Len(t, repo.sessionEnds, 1)
	require.True(t, a.IsRateLimited())
	require.True(t, a.RateLimitResetAt.After(reset))
}

func TestCodexCreditsRejectedWhamDisplaysCurrentSnapshotWithoutWrites(t *testing.T) {
	testRejectedWhamCurrentDisplay(t, false)
}

func TestExcelUsageRejectedWhamKeepsCurrentParentWindow(t *testing.T) {
	testRejectedWhamCurrentDisplay(t, true)
}

func testRejectedWhamCurrentDisplay(t *testing.T, excel bool) {
	t.Helper()
	client, err := httppool.GetClient(httppool.Options{Timeout: 15 * time.Second, ResponseHeaderTimeout: 10 * time.Second})
	require.NoError(t, err)
	original := client.Transport
	t.Cleanup(func() { client.Transport = original })
	account := codexAdmissionTestAccount(t, 98516)
	account.Credentials["chatgpt_account_id"] = t.Name()
	child := &Account{ID: 98517, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, ParentAccountID: &account.ID, UpstreamProtocol: UpstreamProtocolExcel, QuotaDimension: QuotaDimensionGlobal}
	repo := newCodexQuotaStateRepo(account, child)
	client.Transport = usagePredictionRoundTripper(func(request *http.Request) (*http.Response, error) {
		observed := time.Now()
		newer := &OpenAIQuotaUsage{FetchedAt: observed.Unix(), ObservedAtUnixNano: fmt.Sprint(observed.UnixNano()), creditsScope: openAICodexCreditsScope(account),
			RateLimit: &OpenAIRateLimit{PrimaryWindow: &OpenAIRateLimitWindow{UsedPercent: 25, LimitWindowSeconds: 18000, ResetAfterSeconds: 3600}}}
		require.NoError(t, (&OpenAIQuotaService{accountRepo: repo}).CacheCreditsSnapshot(context.Background(), account.ID, newer))
		body := `{"rate_limit":{"primary_window":{"used_percent":100,"limit_window_seconds":18000,"reset_after_seconds":7200}}}`
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: request}, nil
	})
	svc := &AccountUsageService{accountRepo: repo}
	var usage *UsageInfo
	if excel {
		usage, err = svc.GetUsageForAccount(context.Background(), child, true)
	} else {
		usage, err = svc.getOpenAIUsage(context.Background(), account, true)
	}
	require.NoError(t, err)
	require.NotNil(t, usage.FiveHour)
	require.Equal(t, 25.0, usage.FiveHour.Utilization)
	require.Nil(t, usage.SevenDay, "the authoritative single-window snapshot keeps the absent window unknown")
	require.Empty(t, child.Extra)
	require.NotContains(t, account.Extra, "codex_5h_used_percent", "the caller's captured snapshot stays unchanged")
	current, err := repo.GetByID(context.Background(), account.ID)
	require.NoError(t, err)
	require.Equal(t, 25.0, current.Extra["codex_5h_used_percent"])
	require.Equal(t, 1, repo.extraWrites, "only the newer accepted observation is persisted")
	require.Zero(t, repo.sets)
	require.Zero(t, repo.clears)
	require.Empty(t, repo.sessionEnds)
}

func TestCodexCreditsOlderWhamDoesNotOverwriteHealthyThresholdSnapshot(t *testing.T) {
	for _, producer := range []string{"credits", "post reset", "auto reset"} {
		t.Run(producer, func(t *testing.T) {
			a := codexAdmissionTestAccount(t, 98509)
			a.Credentials["chatgpt_account_id"] = t.Name()
			delete(a.Extra, "auto_pause_5h_disabled")
			delete(a.Extra, "auto_pause_7d_disabled")
			a.Extra["auto_pause_5h_threshold"] = 0.9
			reset := time.Now().Add(time.Hour)
			a.RateLimitResetAt = &reset
			repo := newCodexQuotaStateRepo(a)
			svc, usages := queryCodexCreditsWhamUsage(t, repo, a,
				`{"rate_limit":{"primary_window":{"used_percent":100,"limit_window_seconds":18000,"reset_after_seconds":3600}}}`,
				`{"rate_limit":{"primary_window":{"used_percent":20,"limit_window_seconds":18000,"reset_after_seconds":3600}}}`)
			require.NoError(t, svc.CacheCreditsSnapshot(context.Background(), a.ID, usages[1]))
			switch producer {
			case "credits":
				require.NoError(t, svc.CacheCreditsSnapshot(context.Background(), a.ID, usages[0]))
			case "post reset":
				require.NoError(t, svc.CachePostResetSnapshot(context.Background(), a.ID, usages[0]))
			case "auto reset":
				current, _ := repo.GetByID(context.Background(), a.ID)
				accepted, err := (&OpenAIQuotaAutoResetService{accountRepo: repo, quota: svc}).persistFreshUsage(context.Background(), current, usages[0], time.Now())
				require.NoError(t, err)
				require.False(t, accepted)
			}
			current, err := repo.GetByID(context.Background(), a.ID)
			require.NoError(t, err)
			require.Equal(t, 20.0, current.Extra["codex_5h_used_percent"])
			paused, _ := shouldAutoPauseOpenAIAccountByQuota(context.Background(), current)
			require.False(t, paused)
			require.True(t, isOpenAIDefaultAccountAdmissionEligible(current, time.Now()))
			require.Equal(t, 1, repo.clears)
			require.Zero(t, repo.sets)
		})
	}
}

func TestCodexCreditsWhamHealthyRecoveryIndependentOfResetDetails(t *testing.T) {
	a := codexAdmissionTestAccount(t, 98507)
	a.Credentials["chatgpt_account_id"] = t.Name()
	reset := time.Now().Add(2 * time.Hour)
	a.RateLimitResetAt = &reset
	repo := newCodexQuotaStateRepo(a)
	svc, usages := queryCodexCreditsWhamUsage(t, repo, a, `{"rate_limit":{"primary_window":{"used_percent":20,"limit_window_seconds":18000,"reset_after_seconds":3600}},"credits":{"has_credits":true}}`)
	usages[0].RateLimitResetCredits = nil
	require.Error(t, svc.CachePostResetSnapshot(context.Background(), a.ID, usages[0]))
	require.False(t, codexQuotaTestLimited(t, repo, a.ID))
	require.Equal(t, 1, repo.clears)
}

func TestCodexCreditsWhamExcelOwnerRateLimit(t *testing.T) {
	a := codexAdmissionTestAccount(t, 98510)
	a.Credentials["chatgpt_account_id"] = t.Name()
	child := &Account{ID: 98511, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, ParentAccountID: &a.ID, UpstreamProtocol: UpstreamProtocolExcel}
	repo := newCodexQuotaStateRepo(a, child)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/backend-api/wham/usage" {
			_, _ = w.Write([]byte(`{"rate_limit":{"primary_window":{"used_percent":100,"limit_window_seconds":18000,"reset_after_seconds":3600}}}`))
		} else {
			_, _ = w.Write([]byte(`{"available_count":0,"credits":[]}`))
		}
	}))
	defer server.Close()
	tokens := &stubQuotaTokenCache{tokens: map[string]string{OpenAITokenCacheKey(a): a.GetOpenAIAccessToken()}}
	svc := NewOpenAIQuotaService(repo, nil, NewOpenAITokenProvider(repo, tokens, nil), newQuotaRedirectingFactory(server), nil)
	usage, err := svc.QueryUsage(context.Background(), child.ID)
	require.NoError(t, err)
	require.Equal(t, openAICodexCreditsScope(a), usage.creditsScope)
	require.NoError(t, svc.CacheCreditsSnapshot(context.Background(), child.ID, usage))
	require.True(t, codexQuotaTestLimited(t, repo, a.ID))
	require.False(t, codexQuotaTestLimited(t, repo, child.ID))
	freshChild, _ := repo.GetByID(context.Background(), child.ID)
	require.Empty(t, freshChild.Extra)
}

func TestCodexCreditsPreserveExistingBlocksAndExplicitThreshold(t *testing.T) {
	now := time.Now()
	a := codexCreditsTestAccount(now)
	reset := now.Add(time.Hour)
	a.RateLimitResetAt = &reset
	repo := newCodexQuotaStateRepo(a)
	snapshot := &OpenAICodexUsageSnapshot{PrimaryUsedPercent: ptrFloat64WS(100), PrimaryResetAfterSeconds: ptrIntWS(7200)}
	(&OpenAIGatewayService{accountRepo: repo}).updateCodexUsageSnapshot(context.Background(), a.ID, snapshot, a)
	fresh, _ := repo.GetByID(context.Background(), a.ID)
	require.NotNil(t, fresh.RateLimitResetAt)
	require.True(t, reset.Equal(*fresh.RateLimitResetAt))
	require.Zero(t, repo.clears)
	require.True(t, EvaluateAccountSchedulingThreshold(a, map[string]int{PlatformOpenAI: 90}, now).ShouldPause)
	require.False(t, EvaluateAccountSchedulingThreshold(a, map[string]int{PlatformOpenAI: 100}, now).ShouldPause)
}

func TestCodexCreditsDecimalBalance(t *testing.T) {
	for _, tc := range []struct {
		balance string
		sign    int
		known   bool
	}{
		{"0", 0, true}, {"-0.000", 0, true}, {"0e999999", 0, true},
		{"1e-999999", 1, true}, {"0.0000000000000000000000001", 1, true},
		{"-0.0000000000000000000000001", -1, true}, {"+12.50", 1, true},
		{"", 0, false}, {"NaN", 0, false}, {"Infinity", 0, false},
		{"1/2", 0, false}, {"0x10", 0, false}, {"1e", 0, false},
	} {
		t.Run(tc.balance, func(t *testing.T) {
			sign, known := openAICodexCreditsBalance(codexCreditsTestBalance(tc.balance))
			require.Equal(t, tc.sign, sign)
			require.Equal(t, tc.known, known)
		})
	}
	_, known := openAICodexCreditsBalance(&OpenAICredits{HasCredits: true, Unlimited: true})
	require.False(t, known)
}

func TestCodexCreditsWhamRefreshPreservesExistingCooldown(t *testing.T) {
	client, err := httppool.GetClient(httppool.Options{Timeout: 15 * time.Second, ResponseHeaderTimeout: 10 * time.Second})
	require.NoError(t, err)
	original := client.Transport
	t.Cleanup(func() { client.Transport = original })
	for _, used := range []int{20, 100} {
		t.Run(fmt.Sprint(used), func(t *testing.T) {
			a := codexCreditsTestAccount(time.Now())
			reset := time.Now().Add(24 * time.Hour)
			a.RateLimitResetAt = &reset
			a.Schedulable = false
			a.Status = StatusError
			a.ErrorMessage = "authentication unavailable"
			repo := newCodexQuotaStateRepo(a)
			gateway := &OpenAIGatewayService{accountRepo: repo}
			gateway.BlockAccountScheduling(a, reset, "oauth_401")
			client.Transport = usagePredictionRoundTripper(func(req *http.Request) (*http.Response, error) {
				body := fmt.Sprintf(`{"rate_limit":{"primary_window":{"used_percent":%d,"limit_window_seconds":18000,"reset_after_seconds":3600}},"credits":{"balance":"10"}}`, used)
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
			})
			usage := &AccountUsageService{accountRepo: repo, cache: NewUsageCache()}
			usage.cache.openAIProbeCache.Store(a.ID, time.Now())
			sign, known := usage.refreshOpenAICodexCreditsBalance(context.Background(), a)
			require.True(t, known)
			require.Equal(t, 1, sign)
			current, err := repo.GetByID(context.Background(), a.ID)
			require.NoError(t, err)
			require.True(t, reset.Equal(*current.RateLimitResetAt))
			require.Equal(t, StatusError, current.Status)
			require.False(t, current.Schedulable)
			require.True(t, gateway.isOpenAIAccountRuntimeBlocked(current))
			require.False(t, isOpenAIDefaultAccountAdmissionEligible(current, time.Now()))
			require.Zero(t, repo.clears)
			require.Zero(t, repo.sets)
			require.True(t, hasOpenAICodexCreditsBalance(current))
		})
	}
}

func TestCodexCreditsReal429SharesBalanceDecision(t *testing.T) {
	client, err := httppool.GetClient(httppool.Options{Timeout: 15 * time.Second, ResponseHeaderTimeout: 10 * time.Second})
	require.NoError(t, err)
	original := client.Transport
	t.Cleanup(func() { client.Transport = original })
	for _, tc := range []struct{ entry, balance string }{
		{"HTTP", "2.5"}, {"HTTP", "0"}, {"HTTP", "unknown"}, {"HTTP", "failure"},
		{"WS event", "2.5"}, {"WS event", "0"},
		{"WS handshake", "0"}, {"rate limit service", "2.5"},
	} {
		entry, balance := tc.entry, tc.balance
		t.Run(entry+"/"+balance, func(t *testing.T) {
			a := codexCreditsTestAccount(time.Now())
			repo := newCodexQuotaStateRepo(a)
			usage := &AccountUsageService{accountRepo: repo, cache: NewUsageCache()}
			usage.cache.openAIProbeCache.Store(a.ID, time.Now())
			calls := 0
			client.Transport = usagePredictionRoundTripper(func(req *http.Request) (*http.Response, error) {
				calls++
				if balance == "failure" {
					return nil, fmt.Errorf("offline")
				}
				credits := `{"balance":"` + balance + `"}`
				if balance == "unknown" {
					credits = `{"has_credits":true}`
				}
				body := `{"rate_limit":{"primary_window":{"used_percent":100,"limit_window_seconds":18000,"reset_after_seconds":3600}},"credits":` + credits + `}`
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
			})
			limits := &RateLimitService{accountRepo: repo, openAICodexBalanceRefresh: usage.refreshOpenAICodexCreditsBalance}
			gateway := &OpenAIGatewayService{accountRepo: repo, rateLimitService: limits}
			limits.SetAccountRuntimeBlocker(gateway)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/responses", nil)
			ctx := withOpenAICodex429BalanceState(context.Background(), c)
			headers := http.Header{"X-Codex-Primary-Used-Percent": {"100"}, "X-Codex-Primary-Reset-After-Seconds": {"3600"}, "X-Codex-Primary-Window-Minutes": {"300"}}
			body := []byte(fmt.Sprintf(`{"type":"error","error":{"code":"rate_limit_exceeded","type":"usage_limit_reached","message":"usage exhausted","resets_at":%d}}`, time.Now().Add(time.Hour).Unix()))
			handle := func() {
				switch entry {
				case "HTTP":
					require.False(t, gateway.handleOpenAIAccountUpstreamError(ctx, a, 429, headers, body))
				case "WS handshake":
					effect := gateway.handleOpenAIWSAccountUpstreamErrorOnce(openAIWSAccountUpstreamErrorEffect{}, ctx, a, 429, headers, body, "gpt-5.1")
					require.True(t, effect.Handled)
				case "WS event":
					effect := gateway.handleOpenAIWSErrorEventTransientFailure(ctx, a, "gpt-5.1", headers, body)
					require.True(t, effect.Handled)
				default:
					require.False(t, limits.HandleUpstreamError(ctx, a, 429, headers, body))
				}
			}
			handle()
			require.Equal(t, 1, calls, "runtime and persistence share the forced WHAM observation")
			require.Equal(t, balance == "0", codexQuotaTestLimited(t, repo, a.ID))
			require.Equal(t, balance == "0", gateway.isOpenAIAccountRuntimeBlocked(a))
			require.Equal(t, balance != "0", gateway.ShouldRetryOpenAIOAuth429(a, headers, body, ctx))
			failure := gateway.newOpenAIAccountFailoverError(a, 429, headers, body, "usage exhausted", false, false, ctx)
			require.Equal(t, 429, failure.StatusCode)
			require.Equal(t, body, failure.ResponseBody)
			require.Equal(t, balance != "0", failure.RetryableOnSameAccount)
			if balance != "failure" {
				current, err := repo.GetByID(ctx, a.ID)
				require.NoError(t, err)
				sign, known := openAICodexCreditsBalanceFromExtra(current.Extra)
				require.Equal(t, balance != "unknown", known)
				if balance == "0" {
					require.Zero(t, sign)
				}
			}
			// A new attempt context built from the same client request reuses the decision.
			ctx = withOpenAICodex429BalanceState(context.Background(), c)
			handle()
			require.Equal(t, 1, calls)
			if balance != "0" {
				gateway.openaiOAuth429RetryStartedAt.Store(a.ID, time.Now().Add(-openAIOAuth429RetryWindow-time.Second))
				handle()
				current, err := repo.GetByID(ctx, a.ID)
				require.NoError(t, err)
				require.NotNil(t, current.RateLimitResetAt)
				require.WithinDuration(t, time.Now().Add(openAIOAuth429FallbackCooldown), *current.RateLimitResetAt, 2*time.Second)
				require.False(t, gateway.ShouldRetryOpenAIOAuth429(a, headers, body))
				require.False(t, gateway.newOpenAIAccountFailoverError(a, 429, headers, body, "usage exhausted", false, false, ctx).RetryableOnSameAccount)
			}
			require.Equal(t, 1, calls, "expired retry windows remain bounded without re-querying WHAM")
		})
	}
}

func TestCodexCredits429KeepsOtherAccountPolicy(t *testing.T) {
	t.Run("credits fallback preserves concurrent long cooldown", func(t *testing.T) {
		a := codexCreditsTestAccount(time.Now())
		repo := newCodexQuotaStateRepo(a)
		limits := &RateLimitService{accountRepo: repo, openAICodexBalanceRefresh: func(context.Context, *Account) (int, bool) { return 1, true }}
		gateway := &OpenAIGatewayService{accountRepo: repo, rateLimitService: limits}
		limits.SetAccountRuntimeBlocker(gateway)
		gateway.openaiOAuth429RetryStartedAt.Store(a.ID, time.Now().Add(-openAIOAuth429RetryWindow-time.Second))
		longReset := time.Now().Add(time.Hour)
		extended := false
		repo.beforeRateLimitExtend = func() {
			extended = true
			// A competing quota response finishes immediately before the atomic write.
			require.NoError(t, repo.SetRateLimited(context.Background(), a.ID, longReset))
			gateway.BlockAccountScheduling(a, longReset, "429")
		}
		gateway.handleOpenAIAccountUpstreamError(context.Background(), a, 429, nil, nil)
		require.True(t, extended)
		current, err := repo.GetByID(context.Background(), a.ID)
		require.NoError(t, err)
		require.NotNil(t, current.RateLimitResetAt)
		require.True(t, longReset.Equal(*current.RateLimitResetAt))
		until, ok := gateway.openaiAccountRuntimeBlockUntil.Load(a.ID)
		require.True(t, ok)
		require.True(t, longReset.Equal(until.(time.Time)))
		require.Zero(t, repo.clears)
	})
	for _, accountType := range []string{AccountTypeOAuth, AccountTypeAPIKey} {
		t.Run(accountType, func(t *testing.T) {
			a := codexCreditsTestAccount(time.Now())
			a.Type = accountType
			a.Extra[OpenAIAllowCreditsExtraKey] = accountType == AccountTypeAPIKey
			repo := newCodexQuotaStateRepo(a)
			calls := 0
			limits := &RateLimitService{accountRepo: repo, openAICodexBalanceRefresh: func(context.Context, *Account) (int, bool) {
				calls++
				return 1, true
			}}
			gateway := &OpenAIGatewayService{accountRepo: repo, rateLimitService: limits}
			limits.SetAccountRuntimeBlocker(gateway)
			headers := http.Header{"X-Codex-Primary-Used-Percent": {"100"}, "X-Codex-Primary-Reset-After-Seconds": {"3600"}, "X-Codex-Primary-Window-Minutes": {"300"}}
			gateway.handleOpenAIAccountUpstreamError(context.Background(), a, 429, headers, nil)
			require.Zero(t, calls)
			current, err := repo.GetByID(context.Background(), a.ID)
			require.NoError(t, err)
			require.NotNil(t, current.RateLimitResetAt)
			require.WithinDuration(t, time.Now().Add(time.Hour), *current.RateLimitResetAt, 2*time.Second)
		})
	}
}

func TestCodexCredits429ConcurrentRefresh(t *testing.T) {
	a := codexCreditsTestAccount(time.Now())
	var calls atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	limits := &RateLimitService{openAICodexBalanceRefresh: func(context.Context, *Account) (int, bool) {
		if calls.Add(1) == 1 {
			close(entered)
		}
		<-release
		return 1, true
	}}
	var workers sync.WaitGroup
	workers.Add(8)
	ready := make(chan struct{}, 8)
	for range 8 {
		go func() {
			defer workers.Done()
			ctx := withOpenAICodex429BalanceState(context.Background(), nil)
			ready <- struct{}{}
			result := limits.refreshOpenAICodex429Balance(ctx, a)
			if !result.known || result.sign != 1 {
				t.Error("concurrent refresh lost its balance")
			}
		}()
	}
	<-entered
	for range 8 {
		<-ready
	}
	require.Never(t, func() bool { return calls.Load() > 1 }, 30*time.Millisecond, time.Millisecond)
	close(release)
	workers.Wait()
	require.EqualValues(t, 1, calls.Load())
}
