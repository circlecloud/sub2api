package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	httppool "github.com/Wei-Shaw/sub2api/internal/pkg/httpclient"
	"github.com/stretchr/testify/require"
)

// Reads return detached snapshots, just like the repository, so concurrent list
// requests cannot race the persisted Extra updates. No database is involved.
type excelInitialUsageRepo struct {
	AccountRepository
	mu          sync.Mutex
	accounts    map[int64]*Account
	writes      []int64
	writeErr    error
	beforeWrite func(int64, map[string]any)
	clearCalls  int
}

func (r *excelInitialUsageRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a := r.accounts[id]
	if a == nil {
		return nil, ErrAccountNotFound
	}
	copy := *a
	copy.Extra = make(map[string]any, len(a.Extra))
	for k, v := range a.Extra {
		copy.Extra[k] = v
	}
	return &copy, nil
}

func (r *excelInitialUsageRepo) GetByIDs(ctx context.Context, ids []int64) ([]*Account, error) {
	var accounts []*Account
	for _, id := range ids {
		a, err := r.GetByID(ctx, id)
		if err != nil {
			return nil, err
		}
		accounts = append(accounts, a)
	}
	return accounts, nil
}

func (r *excelInitialUsageRepo) UpdateExtra(_ context.Context, id int64, extra map[string]any) error {
	if r.beforeWrite != nil {
		r.beforeWrite(id, extra)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.writeErr != nil {
		return r.writeErr
	}
	a := r.accounts[id]
	if a == nil {
		return ErrAccountNotFound
	}
	if a.Extra == nil {
		a.Extra = make(map[string]any)
	}
	for k, v := range extra {
		a.Extra[k] = v
	}
	r.writes = append(r.writes, id)
	return nil
}

func (r *excelInitialUsageRepo) SetRateLimited(_ context.Context, id int64, resetAt time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.accounts[id].RateLimitResetAt = &resetAt
	return nil
}

func (r *excelInitialUsageRepo) ClearRateLimit(_ context.Context, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.accounts[id].RateLimitedAt, r.accounts[id].RateLimitResetAt = nil, nil
	r.clearCalls++
	return nil
}

func (r *excelInitialUsageRepo) UpdateSessionWindowEnd(_ context.Context, id int64, resetAt time.Time) error {
	return nil
}

func newExcelInitialUsageFixture(t *testing.T, handler http.HandlerFunc) (*AccountUsageService, *excelInitialUsageRepo, *Account, *Account) {
	t.Helper()
	parent := &Account{ID: 100, Platform: PlatformOpenAI, Type: AccountTypeWeb, Status: StatusActive, Credentials: map[string]any{
		"access_token": "oauth-test-token", "chatgpt_account_id": "workspace", "plan_type": "free",
		openAILoginCredentialSessionKey: map[string]any{"access_token": "browser-session-token"},
	}, Extra: map[string]any{"web_usage": 42, webOAuthSnapshotPrefix + "codex_5h_used_percent": 99.0}}
	child := &Account{ID: 200, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, ParentAccountID: &parent.ID, UpstreamProtocol: UpstreamProtocolExcel, QuotaDimension: QuotaDimensionGlobal}
	repo := &excelInitialUsageRepo{accounts: map[int64]*Account{parent.ID: parent, child.ID: child}}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	// Route the parent's original probe through this fixture too, never upstream.
	parent.Proxy = &Proxy{ID: 100, Protocol: "http", Host: "excel-usage-test.invalid", Port: server.Listener.Addr().(*net.TCPAddr).Port}
	client, err := httppool.GetClient(httppool.Options{ProxyURL: parent.Proxy.URL(), Timeout: 15 * time.Second, ResponseHeaderTimeout: 10 * time.Second})
	require.NoError(t, err)
	transport := client.Transport
	t.Cleanup(func() { client.Transport = transport })
	client.Transport = usagePredictionRoundTripper(func(req *http.Request) (*http.Response, error) {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, req)
		return recorder.Result(), nil
	})
	tokens := &stubQuotaTokenCache{tokens: map[string]string{OpenAITokenCacheKey(parent): "oauth-test-token"}}
	quota := NewOpenAIQuotaService(repo, nil, NewOpenAITokenProvider(repo, tokens, nil), newQuotaRedirectingFactory(server))
	return &AccountUsageService{accountRepo: repo, openAIQuotaService: quota, cache: NewUsageCache()}, repo, parent, child
}

func excelInitialQuotaHandler(t *testing.T, calls *atomic.Int32, body string) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer oauth-test-token" {
			t.Error("quota must use OAuth token")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/backend-api/wham/usage":
			if r.Method != http.MethodGet {
				t.Errorf("quota must use GET, got %s", r.Method)
			}
			calls.Add(1)
			_, _ = w.Write([]byte(body))
		case "/backend-api/wham/rate-limit-reset-credits":
			_, _ = w.Write([]byte(`{"available_count":0,"credits":[]}`))
		default:
			t.Errorf("unexpected endpoint: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}
}

func TestExcelInitialUsageMissingSnapshot(t *testing.T) {
	for _, state := range []string{"missing", "referral only", "real monthly", "ordinary OAuth parent"} {
		t.Run(state, func(t *testing.T) {
			var calls atomic.Int32
			seconds := 18000
			if state == "real monthly" {
				seconds = 2592000
			}
			reset := time.Now().Add(time.Hour).Unix()
			body := fmt.Sprintf(`{"plan_type":"free","rate_limit":{"primary_window":{"used_percent":35,"limit_window_seconds":%d,"reset_at":%d}}}`, seconds, reset)
			svc, repo, parent, child := newExcelInitialUsageFixture(t, excelInitialQuotaHandler(t, &calls, body))
			if state == "referral only" {
				parent.Extra[webOAuthSnapshotPrefix+openAIReferralSnapshotKey] = map[string]any{"should_show": true}
			}
			if state == "ordinary OAuth parent" {
				parent.Type = AccountTypeOAuth
				parent.Extra = nil
			}
			if state == "disabled parent" {
				parent.Status = StatusDisabled
				parent.Schedulable = false
			}
			credentials := make(map[string]any)
			for k, v := range parent.Credentials {
				credentials[k] = v
			}
			for i := 0; i < 2; i++ {
				result, failures, err := svc.GetUsageBatch(context.Background(), []int64{child.ID, child.ID}, false)
				require.NoError(t, err)
				require.Empty(t, failures)
				usage := result[child.ID]
				require.NotNil(t, usage)
				require.Empty(t, usage.ErrorCode)
				window := usage.FiveHour
				if state == "real monthly" {
					window = usage.SevenDay
					require.Nil(t, usage.FiveHour)
				} else {
					require.Nil(t, usage.SevenDay, "Free does not imply a 30d window")
				}
				require.NotNil(t, window)
				require.Equal(t, 35.0, window.Utilization)
				require.Equal(t, seconds/60, *window.WindowMinutes)
				require.Equal(t, reset, window.ResetsAt.Unix())
			}
			require.EqualValues(t, 1, calls.Load())
			require.Equal(t, []int64{parent.ID}, repo.writes)
			require.Equal(t, credentials, parent.Credentials)
			require.Empty(t, child.Credentials)
			require.Empty(t, child.Extra)
			if parent.Type == AccountTypeWeb {
				require.Equal(t, 42, parent.Extra["web_usage"])
				require.Equal(t, 99.0, parent.Extra[webOAuthSnapshotPrefix+"codex_5h_used_percent"])
				credits, ok := parent.Extra[openaiQuotaCreditsKey].(openAICreditsSnapshot)
				require.True(t, ok, "full WHAM usage persists its canonical credit observation")
				require.Nil(t, credits.Credits, "omitted credits invalidate any prior balance")
				require.Positive(t, credits.FetchedAt)
				require.NotContains(t, parent.Extra, webOAuthSnapshotPrefix+openaiQuotaCreditsKey)
			}
		})
	}
}

func TestExcelInitialUsageProbeCooldownIsolation(t *testing.T) {
	for _, parentFirst := range []bool{false, true} {
		t.Run(fmt.Sprint(parentFirst), func(t *testing.T) {
			var calls atomic.Int32
			svc, _, parent, child := newExcelInitialUsageFixture(t, excelInitialQuotaHandler(t, &calls, `{}`))
			parent.Type = AccountTypeOAuth
			parent.Extra = nil
			if parentFirst {
				require.True(t, svc.shouldProbeOpenAICodexSnapshot(parent.ID, time.Now()))
			}
			_, err := svc.GetUsageForAccount(context.Background(), child, false)
			require.NoError(t, err)
			expected := int32(1)
			require.Equal(t, expected, calls.Load(), "a refresh timestamp cannot block discovery")
			require.False(t, svc.shouldProbeOpenAICodexSnapshot(parent.ID, time.Now()), "a real empty response reserves the shared failure backoff")
			_, err = svc.GetUsageForAccount(context.Background(), child, false)
			require.NoError(t, err)
			require.Equal(t, expected, calls.Load())
		})
	}
}

func TestExcelInitialUsageBypassesResidualProbeTimestamp(t *testing.T) {
	for _, parentType := range []string{AccountTypeOAuth, AccountTypeWeb} {
		for _, entry := range []string{"single", "loaded", "batch"} {
			t.Run(parentType+"/"+entry, func(t *testing.T) {
				var calls atomic.Int32
				reset := time.Now().Add(time.Hour).Unix()
				body := fmt.Sprintf(`{"rate_limit":{"primary_window":{"used_percent":0,"limit_window_seconds":18000,"reset_at":%d}}}`, reset)
				svc, repo, parent, child := newExcelInitialUsageFixture(t, excelInitialQuotaHandler(t, &calls, body))
				parent.Type = parentType
				parent.Extra["codex_usage_updated_at"] = time.Now().Format(time.RFC3339)
				parent.Extra["codex_usage_complete_at"] = time.Now().Format(time.RFC3339)
				parent.Extra["codex_5h_used_percent"] = "invalid"
				svc.cache.openAIProbeCache.Store(parent.ID, time.Now())
				for i := 0; i < 2; i++ {
					var usage *UsageInfo
					var err error
					switch entry {
					case "single":
						usage, err = svc.GetUsage(context.Background(), child.ID)
					case "loaded":
						usage, err = svc.GetUsageForAccount(context.Background(), child)
					case "batch":
						var result map[int64]*UsageInfo
						var failures map[int64]string
						result, failures, err = svc.GetUsageBatch(context.Background(), []int64{child.ID}, false)
						require.Empty(t, failures)
						usage = result[child.ID]
					}
					require.NoError(t, err)
					require.NotNil(t, usage)
					require.Empty(t, usage.ErrorCode)
					require.NotNil(t, usage.FiveHour, "zero usage is a real window")
					require.Zero(t, usage.FiveHour.Utilization)
					require.Equal(t, reset, usage.FiveHour.ResetsAt.Unix())
					require.Nil(t, usage.SevenDay)
				}
				require.EqualValues(t, 1, calls.Load())
				require.Equal(t, []int64{parent.ID}, repo.writes)
			})
		}
	}
}

func TestExcelInitialUsageReusesAvailableWindow(t *testing.T) {
	for _, window := range []string{"5h", "7d"} {
		t.Run(window, func(t *testing.T) {
			var calls atomic.Int32
			svc, repo, parent, child := newExcelInitialUsageFixture(t, excelInitialQuotaHandler(t, &calls, `{}`))
			parent.Extra["codex_"+window+"_used_percent"] = 0.0
			parent.Extra["codex_usage_updated_at"] = time.Now().Format(time.RFC3339)
			parent.Extra["codex_usage_complete_at"] = time.Now().Format(time.RFC3339)
			usage, err := svc.GetUsageForAccount(context.Background(), child, false)
			require.NoError(t, err)
			if window == "5h" {
				require.NotNil(t, usage.FiveHour)
			} else {
				require.NotNil(t, usage.SevenDay)
			}
			require.Zero(t, calls.Load(), "fresh complete single-window snapshots are reusable")
			require.Empty(t, repo.writes)
		})
	}
}

func TestExcelInitialUsageFailureCooldown(t *testing.T) {
	for _, state := range []string{"upstream failure", "empty response", "cache failure"} {
		t.Run(state, func(t *testing.T) {
			var calls atomic.Int32
			body := `{"rate_limit":{"primary_window":{"used_percent":35,"limit_window_seconds":18000}}}`
			if state == "empty response" {
				body = `{"plan_type":"free"}`
			}
			handler := excelInitialQuotaHandler(t, &calls, body)
			svc, repo, parent, child := newExcelInitialUsageFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if state == "upstream failure" {
					calls.Add(1)
					http.Error(w, "unavailable", http.StatusServiceUnavailable)
					return
				}
				handler(w, r)
			})
			if state == "cache failure" {
				repo.writeErr = errors.New("mock cache write failure")
			}
			for i := 0; i < 3; i++ {
				usage, err := svc.GetUsageForAccount(context.Background(), child, false)
				require.NoError(t, err)
				require.Nil(t, usage.FiveHour)
				require.Nil(t, usage.SevenDay)
			}
			require.EqualValues(t, 1, calls.Load())
			svc.cache.openAIProbeCache.Store(parent.ID, openAIProbeFailure{at: time.Now().Add(-apiErrorCacheTTL - time.Second)})
			_, err := svc.GetUsageForAccount(context.Background(), child, false)
			require.NoError(t, err)
			require.EqualValues(t, 2, calls.Load())
		})
	}
}

func TestExcelInitialUsageFailureRetriesAfterBackoff(t *testing.T) {
	for _, parentType := range []string{AccountTypeOAuth, AccountTypeWeb} {
		for _, failure := range []string{"upstream", "empty", "persistence"} {
			t.Run(parentType+"/"+failure, func(t *testing.T) {
				var calls atomic.Int32
				failing := true
				handler := excelInitialQuotaHandler(t, &calls, `{"rate_limit":{"primary_window":{"used_percent":0,"limit_window_seconds":18000}}}`)
				svc, repo, parent, child := newExcelInitialUsageFixture(t, func(w http.ResponseWriter, r *http.Request) {
					if failing && failure != "persistence" {
						calls.Add(1)
						if failure == "upstream" {
							http.Error(w, "unavailable", http.StatusServiceUnavailable)
						} else {
							_, _ = w.Write([]byte(`{"plan_type":"free"}`))
						}
						return
					}
					handler(w, r)
				})
				parent.Type = parentType
				if failure == "persistence" {
					repo.writeErr = errors.New("snapshot store unavailable")
				}
				svc.cache.openAIProbeCache.Store(parent.ID, time.Now())
				for i := 0; i < 2; i++ {
					result, failures, err := svc.GetUsageBatch(context.Background(), []int64{child.ID}, false)
					require.NoError(t, err)
					require.Empty(t, failures)
					require.Nil(t, result[child.ID].FiveHour)
					require.Nil(t, result[child.ID].SevenDay)
				}
				require.EqualValues(t, 1, calls.Load(), "real failures must back off")
				cached, ok := svc.cache.openAIProbeCache.Load(parent.ID)
				require.True(t, ok)
				attempt, ok := cached.(openAIProbeFailure)
				require.True(t, ok)
				require.False(t, svc.shouldInitializeOpenAICodexSnapshot(parent.ID, attempt.at.Add(apiErrorCacheTTL-time.Nanosecond)))
				require.True(t, svc.shouldInitializeOpenAICodexSnapshot(parent.ID, attempt.at.Add(apiErrorCacheTTL)))
				writesBeforeRetry := len(repo.writes)
				if failure == "empty" {
					require.Equal(t, []int64{parent.ID}, repo.writes, "a successful windowless response still replaces the credit observation")
					credits, ok := parent.Extra[openaiQuotaCreditsKey].(openAICreditsSnapshot)
					require.True(t, ok)
					require.Nil(t, credits.Credits)
					require.Positive(t, credits.FetchedAt)
				} else {
					require.Empty(t, repo.writes, "failed requests or persistence must not record a successful snapshot")
				}
				failing, repo.writeErr = false, nil
				svc.cache.openAIProbeCache.Store(parent.ID, openAIProbeFailure{at: time.Now().Add(-apiErrorCacheTTL)})
				usage, err := svc.GetUsage(context.Background(), child.ID)
				require.NoError(t, err)
				require.Empty(t, usage.ErrorCode)
				require.NotNil(t, usage.FiveHour)
				require.Zero(t, usage.FiveHour.Utilization)
				require.Nil(t, usage.FiveHour.ResetsAt, "missing upstream reset must stay unknown")
				require.Nil(t, usage.SevenDay)
				require.EqualValues(t, 2, calls.Load())
				require.Equal(t, []int64{parent.ID}, repo.writes[writesBeforeRetry:], "successful retry persists exactly one parent snapshot")
				require.Equal(t, 0.0, parent.Extra["codex_5h_used_percent"])
				credits, ok := parent.Extra[openaiQuotaCreditsKey].(openAICreditsSnapshot)
				require.True(t, ok)
				require.Nil(t, credits.Credits)
				require.Positive(t, credits.FetchedAt)
			})
		}
	}
}

func TestExcelInitialUsageParentSingleflight(t *testing.T) {
	for _, failure := range []bool{false, true} {
		t.Run(fmt.Sprint(failure), func(t *testing.T) {
			var calls atomic.Int32
			started, release := make(chan struct{}), make(chan struct{})
			handler := excelInitialQuotaHandler(t, &calls, `{"rate_limit":{"primary_window":{"used_percent":35,"limit_window_seconds":18000}}}`)
			var once sync.Once
			svc, repo, parent, child := newExcelInitialUsageFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/backend-api/wham/usage" {
					once.Do(func() { close(started) })
					<-release
					if failure {
						calls.Add(1)
						http.Error(w, "failed", 503)
						return
					}
				}
				handler(w, r)
			})
			parent.Type = AccountTypeOAuth
			other := *child
			other.ID++
			repo.accounts[other.ID] = &other
			results := make(chan error, 24)
			for i := 0; i < cap(results); i++ {
				go func() {
					result, failures, err := svc.GetUsageBatch(context.Background(), []int64{child.ID, other.ID}, false)
					if err == nil && len(failures) != 0 {
						err = fmt.Errorf("batch failures: %v", failures)
					}
					if err == nil && !failure && (result[child.ID] == nil || result[child.ID].FiveHour == nil || result[other.ID] == nil || result[other.ID].FiveHour == nil) {
						err = errors.New("concurrent list returned an empty snapshot")
					}
					results <- err
				}()
			}
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				close(release)
				t.Fatal("query did not start")
			}
			close(release)
			for i := 0; i < cap(results); i++ {
				require.NoError(t, <-results)
			}
			require.EqualValues(t, 1, calls.Load())
			if failure {
				require.Empty(t, repo.writes)
			} else {
				require.Equal(t, []int64{parent.ID}, repo.writes)
			}
		})
	}
}

func TestExcelUsageRefreshParentUsesUnifiedHealthyRecovery(t *testing.T) {
	for _, parentType := range []string{AccountTypeOAuth, AccountTypeWeb} {
		for _, tc := range []struct {
			name        string
			force       bool
			usedPercent float64
		}{
			{"initial exhausted", false, 100},
			{"force exhausted", true, 100},
			{"initial available", false, 25},
			{"force available", true, 25},
		} {
			t.Run(parentType+"/"+tc.name, func(t *testing.T) {
				var calls atomic.Int32
				reset := time.Now().UTC().Truncate(time.Second).Add(24 * time.Hour)
				limitedAt := time.Now().Add(-time.Hour)
				body := fmt.Sprintf(`{"rate_limit":{"primary_window":{"used_percent":%g,"limit_window_seconds":18000,"reset_at":%d},"secondary_window":{"used_percent":%g,"limit_window_seconds":604800,"reset_at":%d}}}`, tc.usedPercent, reset.Add(-time.Hour).Unix(), tc.usedPercent, reset.Add(-time.Hour).Unix())
				svc, repo, parent, child := newExcelInitialUsageFixture(t, excelInitialQuotaHandler(t, &calls, body))
				parent.Type = parentType
				parent.RateLimitedAt, parent.RateLimitResetAt = &limitedAt, &reset
				usage, err := svc.GetUsageForAccount(context.Background(), child, tc.force)
				require.NoError(t, err)
				require.NotNil(t, usage.SevenDay)
				require.Equal(t, tc.usedPercent, usage.SevenDay.Utilization)
				require.EqualValues(t, 1, calls.Load())
				stored, err := repo.GetByID(context.Background(), parent.ID)
				require.NoError(t, err)
				require.Equal(t, tc.usedPercent, stored.Extra["codex_7d_used_percent"])
				if parentType == AccountTypeOAuth && tc.usedPercent < 100 {
					require.Nil(t, stored.RateLimitResetAt)
					require.Nil(t, stored.RateLimitedAt)
					require.Equal(t, 1, repo.clearCalls, "one accepted WHAM observation clears ordinary state once")
				} else {
					require.Equal(t, &reset, stored.RateLimitResetAt)
					require.Equal(t, &limitedAt, stored.RateLimitedAt)
					require.Zero(t, repo.clearCalls)
				}
				require.Empty(t, child.Extra)
				for _, owner := range repo.writes {
					require.Equal(t, parent.ID, owner)
				}
				writes := append([]int64(nil), repo.writes...)
				rate := newExcelTestRateLimiter(t, repo)
				gateway := &OpenAIGatewayService{accountRepo: repo, rateLimitService: rate}
				ctx := context.Background()
				selected, reason, err := gateway.resolveOpenAIExcelSchedulingAccountWithReason(ctx, child)
				require.NoError(t, err)
				_, forwarded, forwardErr := gateway.resolveExcelForwardAccount(ctx, child)
				require.NotNil(t, selected, "parent WHAM does not cool down an independent shadow")
				require.Empty(t, reason)
				require.Nil(t, selected.RateLimitResetAt)
				require.NoError(t, forwardErr)
				require.NotNil(t, forwarded)
				selected, _, err = gateway.resolveOpenAIExcelSchedulingAccountWithReason(WithExcelImageAdmissionTask(ctx, excelImageTaskFixture()), child)
				require.NoError(t, err)
				require.NotNil(t, selected)
				require.Equal(t, writes, repo.writes, "quota admission and projection are read-only")
				require.EqualValues(t, 1, calls.Load(), "quota admission does not probe WHAM again")
			})
		}
	}
}

func TestExcelInitialUsageCredentialAndBusinessStateBoundaries(t *testing.T) {
	for _, state := range []string{"child disabled", "child error", "child empty status", "parent error", "parent cooldown", "parent auth cooldown", "parent expired", "parent overloaded", "missing parent", "shadow parent", "wrong parent type"} {
		t.Run(state, func(t *testing.T) {
			var calls atomic.Int32
			svc, repo, parent, child := newExcelInitialUsageFixture(t, excelInitialQuotaHandler(t, &calls, `{}`))
			future, past := time.Now().Add(time.Hour), time.Now().Add(-time.Hour)
			switch state {
			case "child disabled":
				child.Status = StatusDisabled
			case "child error":
				child.Status = StatusError
			case "child empty status":
				child.Status = ""
			case "parent error":
				parent.Status = StatusError
			case "parent cooldown":
				parent.TempUnschedulableUntil = &future
			case "parent auth cooldown":
				parent.TempUnschedulableUntil = &future
				parent.TempUnschedulableReason = "Authentication failed (401): token refresh pending"
			case "parent expired":
				parent.AutoPauseOnExpired = true
				parent.ExpiresAt = &past
			case "parent overloaded":
				parent.OverloadUntil = &future
			case "missing parent":
				delete(repo.accounts, parent.ID)
			case "shadow parent":
				parent.ParentAccountID = &child.ID
			case "wrong parent type":
				parent.Type = AccountTypeAPIKey
			}
			for _, force := range []bool{false, true} {
				_, err := svc.GetUsageForAccount(context.Background(), child, force)
				if state == "missing parent" || state == "shadow parent" || state == "wrong parent type" {
					require.Error(t, err)
				} else {
					require.NoError(t, err)
				}
			}
			if state == "parent cooldown" || state == "parent expired" {
				require.EqualValues(t, 2, calls.Load(), "parent business state does not block WHAM requests")
				for _, id := range repo.writes {
					require.Equal(t, parent.ID, id)
				}
				require.Empty(t, child.Extra)
			} else {
				require.Zero(t, calls.Load())
				require.Empty(t, repo.writes)
			}
		})
	}
}
