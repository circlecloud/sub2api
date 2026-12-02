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
	"github.com/stretchr/testify/require"
)

// sparkShadowUsageTestRepo models database ownership: stored values and every
// returned Account/Extra are independent snapshots, with serialized writes.
type sparkShadowUsageTestRepo struct {
	AccountRepository
	mu                  sync.Mutex
	accounts            map[int64]Account
	updateExtraCh       chan context.Context
	beforeUpdateExtra   func()
	clearRateLimitCalls int
}

func newSparkShadowUsageTestRepo(accounts ...*Account) *sparkShadowUsageTestRepo {
	r := &sparkShadowUsageTestRepo{
		accounts:      make(map[int64]Account),
		updateExtraCh: make(chan context.Context, 1),
	}
	for _, account := range accounts {
		r.accounts[account.ID] = sparkShadowUsageAccountSnapshot(*account)
	}
	return r
}

func sparkShadowUsageAccountSnapshot(account Account) Account {
	account.Extra = cloneAnyMap(account.Extra)
	account.Credentials = cloneAnyMap(account.Credentials)
	return account
}

func (r *sparkShadowUsageTestRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if account, ok := r.accounts[id]; ok {
		copied := sparkShadowUsageAccountSnapshot(account)
		return &copied, nil
	}
	return nil, fmt.Errorf("account %d not found", id)
}

func (r *sparkShadowUsageTestRepo) UpdateExtra(ctx context.Context, id int64, updates map[string]any) error {
	if r.beforeUpdateExtra != nil {
		r.beforeUpdateExtra()
	}
	r.mu.Lock()
	account := r.accounts[id]
	mergeAccountExtra(&account, updates)
	r.accounts[id] = account
	r.mu.Unlock()
	r.updateExtraCh <- ctx
	return nil
}

func (r *sparkShadowUsageTestRepo) SetRateLimited(_ context.Context, id int64, resetAt time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	account := r.accounts[id]
	now := time.Now()
	account.RateLimitedAt = &now
	account.RateLimitResetAt = &resetAt
	r.accounts[id] = account
	return nil
}

func (r *sparkShadowUsageTestRepo) ClearRateLimit(_ context.Context, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	account := r.accounts[id]
	account.RateLimitedAt = nil
	account.RateLimitResetAt = nil
	account.OverloadUntil = nil
	r.accounts[id] = account
	r.clearRateLimitCalls++
	return nil
}

func (r *sparkShadowUsageTestRepo) UpdateSessionWindowEnd(_ context.Context, id int64, end time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	account := r.accounts[id]
	account.SessionWindowEnd = &end
	r.accounts[id] = account
	return nil
}

func (r *sparkShadowUsageTestRepo) SetError(_ context.Context, id int64, message string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	account := r.accounts[id]
	account.Status = StatusError
	account.ErrorMessage = message
	r.accounts[id] = account
	return nil
}

func (r *sparkShadowUsageTestRepo) waitForWorker(t *testing.T) {
	t.Helper()
	var workerCtx context.Context
	select {
	case workerCtx = <-r.updateExtraCh:
	case <-time.After(2 * time.Second):
		t.Fatal("snapshot worker did not persist Extra")
	}
	// The worker cancels its context on return, after the database re-read and
	// any rate-limit/session-window writes, not merely after UpdateExtra.
	select {
	case <-workerCtx.Done():
		require.ErrorIs(t, workerCtx.Err(), context.Canceled)
	case <-time.After(2 * time.Second):
		t.Fatal("snapshot worker did not finish")
	}
}

// TestGetOpenAIUsage_SparkShadow_WritesExtraAndReturnsNonEmptyWindows covers
// two assertions required by Task 3.2:
//
// A) After getOpenAIUsage on a spark shadow account the shadow row's
// Extra["codex_5h_used_percent"] is persisted, and the upstream call carried
// the PARENT account's chatgpt-account-id (not the shadow's empty one).
//
// B) (P1-b regression guard) The UsageInfo RETURNED by the same call has
// non-nil FiveHour AND SevenDay windows — proving that the rebuild happened
// and not just the DB write.
func TestGetOpenAIUsage_SparkShadow_WritesExtraAndReturnsNonEmptyWindows(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	pid := int64(100)
	shadow := &Account{
		ID:              200,
		ParentAccountID: &pid,
		Platform:        PlatformOpenAI,
		Type:            AccountTypeOAuth,
		Status:          StatusActive,
		QuotaDimension:  QuotaDimensionSpark,
		Extra: map[string]any{
			"codex_5h_used_percent": 5.0,
		},
	}
	parent := &Account{
		ID:       100,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Status:   StatusActive,
		Credentials: map[string]any{
			"chatgpt_account_id": "org-spark-parent",
		},
	}

	// Repo shared by both the OpenAIQuotaService (needs shadow+parent for resolve)
	// and the AccountUsageService (needs UpdateExtra for persist).
	repo := newSparkShadowUsageTestRepo(shadow, parent)

	// Token cache: return a fake token for the parent account key.
	tokenCache := &stubQuotaTokenCache{tokens: map[string]string{
		OpenAITokenCacheKey(parent): "fake-access-token",
	}}
	tokenProvider := NewOpenAITokenProvider(repo, tokenCache, nil)

	// Capture the WHAM identity once; the separate reset-credit request has its
	// own response and must not block on the single-observation channel.
	capturedAccountID := make(chan string, 1)
	var usageCalls, creditCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("quota method = %s, want GET", r.Method)
		}
		w.Header().Set("content-type", "application/json")
		switch r.URL.Path {
		case "/backend-api/wham/usage":
			usageCalls.Add(1)
			select {
			case capturedAccountID <- r.Header.Get("chatgpt-account-id"):
			default:
				t.Error("unexpected duplicate WHAM request")
			}
		case "/backend-api/wham/rate-limit-reset-credits":
			creditCalls.Add(1)
			_, _ = w.Write([]byte(`{"available_count":0,"credits":[]}`))
			return
		default:
			t.Errorf("unexpected quota endpoint: %s", r.URL)
			http.NotFound(w, r)
			return
		}
		resp := OpenAIQuotaUsage{
			AdditionalRateLimits: []OpenAIAdditionalRateLimit{
				{
					MeteredFeature: "codex_bengalfox",
					RateLimit: &OpenAIRateLimit{
						// Primary window → 5h (18000 s = 300 min)
						PrimaryWindow: &OpenAIRateLimitWindow{
							UsedPercent:        42.5,
							ResetAfterSeconds:  3600,
							LimitWindowSeconds: 18000,
						},
						// Secondary window → 7d (604800 s = 10080 min)
						SecondaryWindow: &OpenAIRateLimitWindow{
							UsedPercent:        10.0,
							ResetAfterSeconds:  86400,
							LimitWindowSeconds: 604800,
						},
					},
				},
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	quotaService := NewOpenAIQuotaService(repo, nil, tokenProvider, newQuotaRedirectingFactory(srv), nil)
	svc := &AccountUsageService{
		accountRepo:        repo,
		openAIQuotaService: quotaService,
	}

	usage, err := svc.getOpenAIUsage(ctx, shadow, true /*force*/)
	require.NoError(t, err)

	require.EqualValues(t, 1, usageCalls.Load())
	require.EqualValues(t, 1, creditCalls.Load())
	// Assertion A-1: upstream received the PARENT's chatgpt-account-id.
	require.Equal(t, "org-spark-parent", <-capturedAccountID,
		"QueryUsage must use parent's chatgpt-account-id for spark shadow accounts")

	repo.waitForWorker(t)
	persisted, err := repo.GetByID(ctx, shadow.ID)
	require.NoError(t, err)
	require.Equal(t, 42.5, persisted.Extra["codex_5h_used_percent"])
	require.Equal(t, 10.0, persisted.Extra["codex_7d_used_percent"])

	// Assertion B (P1-b regression guard): returned UsageInfo must have
	// non-nil windows. This FAILS if the code only writes Extra without
	// rebuilding the returned UsageInfo.
	require.NotNil(t, usage.FiveHour,
		"returned UsageInfo.FiveHour must be non-nil (rebuild from merged Extra must happen)")
	require.NotNil(t, usage.SevenDay,
		"returned UsageInfo.SevenDay must be non-nil (rebuild from merged Extra must happen)")

	require.Equal(t, 42.5, shadow.Extra["codex_5h_used_percent"])
	require.Equal(t, 10.0, shadow.Extra["codex_7d_used_percent"])
	require.Equal(t, persisted.Extra["codex_5h_used_percent"], usage.FiveHour.Utilization)
	require.Equal(t, persisted.Extra["codex_7d_used_percent"], usage.SevenDay.Utilization)
	require.Equal(t, "active", usage.Source)
	require.Empty(t, usage.Error)
	require.NotNil(t, usage.UpdatedAt)
	stamp, ok := shadow.Extra["codex_usage_updated_at"].(string)
	require.True(t, ok, "snapshot observation time must be stored as a string")
	observedAt, err := time.Parse(time.RFC3339, stamp)
	require.NoError(t, err)
	require.True(t, usage.UpdatedAt.Equal(observedAt))
}

func TestGetOpenAIUsage_SparkShadow_FailedOrEmptyQueryDoesNotRefreshSnapshot(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"expired token", http.StatusUnauthorized, `{"error":{"code":"token_expired"}}`},
		{"empty quota", http.StatusOK, `{}`},
		{"empty windows", http.StatusOK, `{"additional_rate_limits":[{"metered_feature":"codex_bengalfox","rate_limit":{}}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			observedAt := time.Now().Add(-24 * time.Hour).UTC().Truncate(time.Second)
			parentID := int64(100)
			parent := &Account{ID: parentID, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive}
			shadow := &Account{
				ID: 200, ParentAccountID: &parentID,
				Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive,
				QuotaDimension: QuotaDimensionSpark,
				Extra: map[string]any{
					"codex_7d_used_percent":  100.0,
					"codex_usage_updated_at": observedAt.Format(time.RFC3339),
				},
			}
			repo := newSparkShadowUsageTestRepo(parent, shadow)
			tokens := &stubQuotaTokenCache{tokens: map[string]string{OpenAITokenCacheKey(parent): "fake-access-token"}}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			svc := &AccountUsageService{
				accountRepo:        repo,
				openAIQuotaService: NewOpenAIQuotaService(repo, nil, NewOpenAITokenProvider(repo, tokens, nil), newQuotaRedirectingFactory(srv), nil),
			}
			usage, err := svc.getOpenAIUsage(context.Background(), shadow, true)
			require.NoError(t, err)
			require.Equal(t, "quota_refresh_failed", usage.ErrorCode)
			require.NotEmpty(t, usage.Error)
			require.Equal(t, "passive", usage.Source)
			require.NotNil(t, usage.UpdatedAt)
			require.True(t, usage.UpdatedAt.Equal(observedAt))
			require.NotNil(t, usage.SevenDay)
			require.Equal(t, 100.0, usage.SevenDay.Utilization)
			require.Equal(t, observedAt.Format(time.RFC3339), shadow.Extra["codex_usage_updated_at"])
			select {
			case <-repo.updateExtraCh:
				t.Fatal("failed or empty queries must not persist a fresh snapshot")
			case <-time.After(100 * time.Millisecond):
			}
		})
	}
}

func TestSparkShadowUsageRepoIndependentSnapshots(t *testing.T) {
	t.Parallel()
	original := &Account{ID: 1, Status: StatusActive, Extra: map[string]any{"value": 1.0}}
	repo := newSparkShadowUsageTestRepo(original)
	original.Extra["value"] = 2.0
	first, err := repo.GetByID(context.Background(), original.ID)
	require.NoError(t, err)
	require.Equal(t, 1.0, first.Extra["value"])
	first.Status = StatusError
	first.Extra["value"] = 3.0
	second, err := repo.GetByID(context.Background(), original.ID)
	require.NoError(t, err)
	require.NotSame(t, first, second)
	require.Equal(t, StatusActive, second.Status)
	require.Equal(t, 1.0, second.Extra["value"])
}

func installCallerUsageProbe(t *testing.T, account *Account, status int, body string) {
	t.Helper()
	// A dedicated proxy cache key isolates this transport from other usage tests.
	account.Proxy = &Proxy{Protocol: "http", Host: strings.ReplaceAll(t.Name(), "/", "-") + ".invalid", Port: 18751}
	client, err := httppool.GetClient(httppool.Options{
		ProxyURL: account.Proxy.URL(), Timeout: 15 * time.Second, ResponseHeaderTimeout: 10 * time.Second,
	})
	require.NoError(t, err)
	original := client.Transport
	t.Cleanup(func() { client.Transport = original })
	client.Transport = usagePredictionRoundTripper(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != chatgptWhamUsageURL {
			return nil, fmt.Errorf("unexpected usage probe URL: %s", req.URL)
		}
		return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
	})
}

func TestGetOpenAIUsage_CallerSnapshotAndPersistedRateLimit(t *testing.T) {
	for _, force := range []bool{true, false} {
		for _, tc := range []struct {
			name             string
			exhausted        bool
			initialRateLimit bool
			newRateLimit     bool
		}{
			{name: "available_clears_existing", initialRateLimit: true},
			{name: "available_preserves_later_database_limit", newRateLimit: true},
			{name: "exhausted_sets_limit", exhausted: true},
		} {
			t.Run(fmt.Sprintf("force_%t/%s", force, tc.name), func(t *testing.T) {
				now := time.Now().UTC().Truncate(time.Second)
				oldReset, reset := now.Add(2*time.Hour), now.Add(time.Hour)
				account := &Account{
					ID: 201, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true,
					Credentials: map[string]any{"access_token": "test-token", "chatgpt_account_id": "test-account"},
					Extra:       map[string]any{"codex_5h_used_percent": 5.0},
				}
				if tc.initialRateLimit {
					account.RateLimitedAt = &now
					account.RateLimitResetAt = &oldReset
					account.OverloadUntil = &oldReset
				}
				used := 42.5
				if tc.exhausted {
					used = 100
				}
				body := fmt.Sprintf(`{"rate_limit":{"primary_window":{"used_percent":%g,"limit_window_seconds":18000,"reset_at":%d},"secondary_window":{"used_percent":10,"limit_window_seconds":604800,"reset_at":%d}}}`, used, reset.Unix(), now.Add(24*time.Hour).Unix())
				installCallerUsageProbe(t, account, http.StatusOK, body)
				repo := newSparkShadowUsageTestRepo(account)
				if tc.newRateLimit {
					// A new cooldown arrives after the healthy observation's state
					// projection, while its display snapshot is being persisted.
					repo.beforeUpdateExtra = func() {
						_ = repo.SetRateLimited(context.Background(), account.ID, oldReset)
					}
				}
				svc := &AccountUsageService{accountRepo: repo}
				usage, err := svc.getOpenAIUsage(context.Background(), account, force)
				require.NoError(t, err)
				if !force {
					repo.waitForWorker(t)
				}
				require.Empty(t, usage.Error)
				require.NotNil(t, usage.FiveHour)
				require.NotNil(t, usage.SevenDay)
				persisted, err := repo.GetByID(context.Background(), account.ID)
				require.NoError(t, err)
				require.Equal(t, used, account.Extra["codex_5h_used_percent"])
				require.Equal(t, 10.0, account.Extra["codex_7d_used_percent"])
				require.Equal(t, used, usage.FiveHour.Utilization)
				require.Equal(t, 10.0, usage.SevenDay.Utilization)
				for _, key := range []string{"codex_5h_used_percent", "codex_7d_used_percent", "codex_5h_reset_at", "codex_7d_reset_at"} {
					require.Equal(t, account.Extra[key], persisted.Extra[key], key)
				}
				if tc.exhausted {
					require.Equal(t, &reset, account.RateLimitResetAt)
					require.Equal(t, &reset, persisted.RateLimitResetAt)
					require.Equal(t, &reset, persisted.SessionWindowEnd)
					require.Zero(t, repo.clearRateLimitCalls)
				} else if tc.newRateLimit {
					require.Equal(t, &oldReset, persisted.RateLimitResetAt)
					require.NotNil(t, persisted.RateLimitedAt)
					require.Zero(t, repo.clearRateLimitCalls, "an observation cannot clear a cooldown written after its projection")
					gateway := &OpenAIGatewayService{accountRepo: repo}
					var invalid *AccountWaitPlanInvalidError
					require.ErrorAs(t, gateway.PrepareAccountWaitPlan(&AccountWaitPlan{AccountID: account.ID}).Validate(context.Background()), &invalid)
					require.Equal(t, AccountWaitPlanInvalidUnschedulable, invalid.Reason)
				} else {
					require.Nil(t, account.RateLimitedAt)
					require.Nil(t, account.RateLimitResetAt)
					require.Nil(t, account.OverloadUntil)
					require.Nil(t, persisted.RateLimitResetAt)
					require.Equal(t, 1, repo.clearRateLimitCalls)
				}
			})
		}
	}
}

func TestGetOpenAIUsage_ProbeErrorsUpdateCallerStatus(t *testing.T) {
	for _, force := range []bool{true, false} {
		for _, status := range []int{http.StatusUnauthorized, http.StatusPaymentRequired} {
			t.Run(fmt.Sprintf("force_%t/status_%d", force, status), func(t *testing.T) {
				account := &Account{
					ID: 202, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive,
					Credentials: map[string]any{"access_token": "test-token", "chatgpt_account_id": "test-account"},
					Extra:       map[string]any{"codex_5h_used_percent": 5.0},
				}
				installCallerUsageProbe(t, account, status, `{"error":{"message":"probe rejected"}}`)
				repo := newSparkShadowUsageTestRepo(account)
				svc := &AccountUsageService{accountRepo: repo}
				usage, err := svc.getOpenAIUsage(context.Background(), account, force)
				require.NoError(t, err)
				require.Equal(t, StatusError, account.Status)
				require.Contains(t, account.ErrorMessage, fmt.Sprintf("(%d)", status))
				require.Contains(t, account.ErrorMessage, "probe rejected")
				persisted, err := repo.GetByID(context.Background(), account.ID)
				require.NoError(t, err)
				require.Equal(t, account.Status, persisted.Status)
				require.Equal(t, account.ErrorMessage, persisted.ErrorMessage)
				require.Equal(t, map[string]any{"codex_5h_used_percent": 5.0}, account.Extra)
				require.Equal(t, 5.0, usage.FiveHour.Utilization)
				if force && status == http.StatusUnauthorized {
					require.True(t, usage.NeedsReauth)
					require.Equal(t, errorCodeUnauthenticated, usage.ErrorCode)
				}
				if force && status == http.StatusPaymentRequired {
					require.Equal(t, errorCodeForbidden, usage.ErrorCode)
				}
			})
		}
	}
}
