package service

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func codexAdmissionTestAccount(t *testing.T, id int64) *Account {
	t.Helper()
	return &Account{ID: id, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Credentials: map[string]any{"access_token": t.Name()}, Extra: map[string]any{"auto_pause_5h_disabled": true, "auto_pause_7d_disabled": true}}
}

// Repository snapshots are independent of the selected account and WS pointers.
type codexQuotaStateRepo struct {
	stubOpenAIAccountRepo
	mu           sync.Mutex
	rows         map[int64]*Account
	sets, clears int
	extraWrites  int
	sessionEnds  []time.Time

	beforeRateLimitExtend func()
}

func newCodexQuotaStateRepo(accounts ...*Account) *codexQuotaStateRepo {
	r := &codexQuotaStateRepo{rows: make(map[int64]*Account)}
	for _, account := range accounts {
		r.rows[account.ID] = cloneCodexQuotaTestAccount(account)
	}
	return r
}

func cloneCodexQuotaTestAccount(account *Account) *Account {
	if account == nil {
		return nil
	}
	copy := *account
	copy.RateLimitedAt = cloneTimePtr(account.RateLimitedAt)
	copy.RateLimitResetAt = cloneTimePtr(account.RateLimitResetAt)
	copy.Extra = make(map[string]any, len(account.Extra))
	for key, value := range account.Extra {
		copy.Extra[key] = value
	}
	copy.Credentials = make(map[string]any, len(account.Credentials))
	for key, value := range account.Credentials {
		copy.Credentials[key] = value
	}
	return &copy
}

func (r *codexQuotaStateRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.rows[id] == nil {
		return nil, ErrAccountNotFound
	}
	return cloneCodexQuotaTestAccount(r.rows[id]), nil
}
func (r *codexQuotaStateRepo) GetWaitPlanAccount(ctx context.Context, id int64) (*Account, error) {
	return r.GetByID(ctx, id)
}
func (r *codexQuotaStateRepo) UpdateExtra(_ context.Context, id int64, updates map[string]any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	mergeAccountExtra(r.rows[id], updates)
	r.rows[id].UpdatedAt = time.Now()
	r.extraWrites++
	return nil
}
func (r *codexQuotaStateRepo) SetRateLimited(_ context.Context, id int64, reset time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.setLocked(id, reset)
	return nil
}
func (r *codexQuotaStateRepo) SetRateLimitedIfLater(_ context.Context, id int64, reset time.Time) error {
	if r.beforeRateLimitExtend != nil {
		r.beforeRateLimitExtend()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if current := r.rows[id].RateLimitResetAt; current == nil || reset.After(*current) {
		r.setLocked(id, reset)
	}
	return nil
}
func (r *codexQuotaStateRepo) setLocked(id int64, reset time.Time) {
	now := time.Now()
	r.rows[id].RateLimitedAt, r.rows[id].RateLimitResetAt, r.rows[id].UpdatedAt = &now, &reset, now
	r.sets++
}
func (r *codexQuotaStateRepo) ClearRateLimit(_ context.Context, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.clearLocked(id)
	return nil
}
func (r *codexQuotaStateRepo) clearLocked(id int64) {
	r.rows[id].RateLimitedAt, r.rows[id].RateLimitResetAt, r.rows[id].OverloadUntil = nil, nil, nil
	r.rows[id].UpdatedAt = time.Now()
	r.clears++
}
func (r *codexQuotaStateRepo) UpdateSessionWindowEnd(_ context.Context, id int64, end time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rows[id].SessionWindowEnd = &end
	r.sessionEnds = append(r.sessionEnds, end)
	return nil
}
func (r *codexQuotaStateRepo) ClearAntigravityQuotaScopes(context.Context, int64) error { return nil }
func (r *codexQuotaStateRepo) ClearModelRateLimits(context.Context, int64) error        { return nil }
func (r *codexQuotaStateRepo) ClearTempUnschedulable(context.Context, int64) error      { return nil }

func codexQuotaTestLimited(t *testing.T, repo AccountRepository, id int64) bool {
	t.Helper()
	account, err := repo.GetByID(context.Background(), id)
	require.NoError(t, err)
	return account.IsRateLimited()
}

func TestCodexQuotaRateLimitPolicyAndRecovery(t *testing.T) {
	for _, credits := range []string{"disabled", "permission only", "available"} {
		t.Run(credits, func(t *testing.T) {
			a := codexAdmissionTestAccount(t, 98401)
			a.Extra[OpenAIAllowCreditsExtraKey] = credits != "disabled"
			if credits == "available" {
				a.Extra[openaiQuotaCreditsKey] = openAICreditsSnapshot{Credits: codexCreditsTestBalance("2.5"), FetchedAt: time.Now().Unix()}
				bindOpenAICodexCreditsSnapshot(a, a.Extra)
			}
			repo := newCodexQuotaStateRepo(a)
			svc := &OpenAIGatewayService{accountRepo: repo}
			headers := http.Header{"X-Codex-Primary-Used-Percent": {"100"}, "X-Codex-Primary-Reset-After-Seconds": {"3600"}}
			svc.ObserveCodexUsageHeaders(context.Background(), a, headers)
			require.Nil(t, a.RateLimitResetAt, "shared selected pointers remain immutable")
			require.Equal(t, credits == "disabled", codexQuotaTestLimited(t, repo, a.ID))
			if credits != "disabled" {
				return
			}
			result, err := (&RateLimitService{accountRepo: repo}).RecoverAccountState(context.Background(), a.ID, AccountRecoveryOptions{})
			require.NoError(t, err)
			require.True(t, result.ClearedRateLimit)
			fresh, err := repo.GetByID(context.Background(), a.ID)
			require.NoError(t, err)
			require.True(t, isOpenAIDefaultAccountAdmissionEligible(fresh, time.Now()))
			require.NoError(t, svc.PrepareAccountWaitPlan(&AccountWaitPlan{AccountID: a.ID}).Validate(context.Background()))
			svc.ObserveCodexUsageHeaders(context.Background(), a, headers)
			require.True(t, codexQuotaTestLimited(t, repo, a.ID), "new observation re-arms ordinary rate limit even when display writes are throttled")
		})
	}
}

func TestCodexQuotaRateLimitLatestFutureReset(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	past, soon, later := now.Add(-time.Second), now.Add(time.Minute), now.Add(time.Hour)
	for _, tc := range []struct {
		name     string
		snapshot *OpenAICodexUsageSnapshot
		want     *time.Time
	}{
		{"expired weekly retains primary", &OpenAICodexUsageSnapshot{PrimaryUsedPercent: ptrFloat64WS(100), PrimaryResetAt: &later, SecondaryUsedPercent: ptrFloat64WS(100), SecondaryResetAt: &past}, &later},
		{"latest exhausted", &OpenAICodexUsageSnapshot{PrimaryUsedPercent: ptrFloat64WS(100), PrimaryResetAt: &later, SecondaryUsedPercent: ptrFloat64WS(100), SecondaryResetAt: &soon}, &later},
		{"expired", &OpenAICodexUsageSnapshot{PrimaryUsedPercent: ptrFloat64WS(100), PrimaryResetAt: &past}, nil},
		{"below quota", &OpenAICodexUsageSnapshot{PrimaryUsedPercent: ptrFloat64WS(99.999999), PrimaryResetAt: &later}, nil},
		{"missing reset", &OpenAICodexUsageSnapshot{PrimaryUsedPercent: ptrFloat64WS(100)}, nil},
		{"absolute precedence", &OpenAICodexUsageSnapshot{PrimaryUsedPercent: ptrFloat64WS(100), PrimaryResetAt: &past, PrimaryResetAfterSeconds: ptrIntWS(3600)}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) { require.Equal(t, tc.want, codexRateLimitResetAtFromSnapshot(tc.snapshot, now)) })
	}
}

func TestCodexQuotaRateLimitPreservesLongerResetAndSkipsEmptyRecovery(t *testing.T) {
	ctx := context.Background()
	a := codexAdmissionTestAccount(t, 98402)
	repo := newCodexQuotaStateRepo(a)
	require.NoError(t, projectOpenAICodexRateLimit(ctx, repo, a, nil, true))
	require.Zero(t, repo.clears, "healthy accounts need no redundant clear")
	long := time.Now().Add(3 * time.Hour)
	require.NoError(t, repo.SetRateLimited(ctx, a.ID, long))
	short := time.Now().Add(time.Hour)
	current, _ := repo.GetByID(ctx, a.ID)
	require.NoError(t, projectOpenAICodexRateLimit(ctx, repo, current, &short, false))
	current, _ = repo.GetByID(ctx, a.ID)
	require.True(t, long.Equal(*current.RateLimitResetAt))
	require.Equal(t, 1, repo.sets)
}

func TestCodexQuotaRateLimitEventsAndPartitions(t *testing.T) {
	for _, bucket := range []string{"", "codex", "codex_bengalfox"} {
		t.Run("bucket="+bucket, func(t *testing.T) {
			a := codexAdmissionTestAccount(t, 98404)
			repo := newCodexQuotaStateRepo(a)
			svc := &OpenAIGatewayService{accountRepo: repo}
			payload := []byte(fmt.Sprintf(`{"type":"codex.rate_limits","metered_limit_name":%q,"rate_limits":{"primary":{"used_percent":100,"reset_at":%d,"window_minutes":300}},"credits":{"has_credits":true}}`, bucket, time.Now().Add(time.Hour).Unix()))
			original := string(payload)
			svc.observeCodexQuotaEvent(context.Background(), a, payload)
			require.Equal(t, original, string(payload))
			require.Equal(t, bucket != "codex_bengalfox", codexQuotaTestLimited(t, repo, a.ID))
		})
	}
}

func TestCodexQuotaRateLimitWHAMHealthyWindows(t *testing.T) {
	for _, tc := range []struct {
		name, payload string
		healthy       bool
	}{
		{"primary", `{"primary_window":{"used_percent":0,"limit_window_seconds":18000},"secondary_window":null}`, true},
		{"secondary", `{"primary_window":null,"secondary_window":{"used_percent":20,"limit_window_seconds":604800}}`, true},
		{"both", `{"primary_window":{"used_percent":0,"limit_window_seconds":18000},"secondary_window":{"used_percent":20,"limit_window_seconds":604800}}`, true},
		{"absent", `{}`, false},
		{"null", `{"primary_window":null,"secondary_window":null}`, false},
		{"missing primary usage", `{"primary_window":{},"secondary_window":{"used_percent":0,"limit_window_seconds":604800}}`, false},
		{"missing secondary usage", `{"primary_window":{"used_percent":0,"limit_window_seconds":18000},"secondary_window":{}}`, false},
		{"exhausted", `{"primary_window":{"used_percent":100,"limit_window_seconds":18000}}`, false},
		{"negative", `{"primary_window":{"used_percent":-1,"limit_window_seconds":18000}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := codexAdmissionTestAccount(t, 98408)
			reset := time.Now().Add(time.Hour)
			a.RateLimitResetAt = &reset
			repo := newCodexQuotaStateRepo(a)
			usage := &OpenAIQuotaUsage{FetchedAt: time.Now().Unix(), creditsScope: openAICodexCreditsScope(a), RateLimit: &OpenAIRateLimit{}, RateLimitResetCredits: &OpenAIRateLimitResetCredits{}}
			require.NoError(t, json.Unmarshal([]byte(tc.payload), usage.RateLimit))
			require.NoError(t, (&OpenAIQuotaService{accountRepo: repo}).CachePostResetSnapshot(context.Background(), a.ID, usage))
			require.Equal(t, !tc.healthy, codexQuotaTestLimited(t, repo, a.ID))
		})
	}
}

func TestCodexQuotaRateLimitWHAMRejectsInvalidObservation(t *testing.T) {
	for _, tc := range []struct {
		name     string
		used     float64
		observed time.Time
	}{
		{"nan", math.NaN(), time.Now()}, {"infinite", math.Inf(1), time.Now()},
		{"stale", 0, time.Now().Add(-openAIProbeCacheTTL - time.Minute)}, {"future", 0, time.Now().Add(time.Minute)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := codexAdmissionTestAccount(t, 98414)
			reset := time.Now().Add(time.Hour)
			a.RateLimitResetAt = &reset
			repo := newCodexQuotaStateRepo(a)
			usage := &OpenAIQuotaUsage{FetchedAt: tc.observed.Unix(), creditsScope: openAICodexCreditsScope(a), RateLimit: &OpenAIRateLimit{PrimaryWindow: &OpenAIRateLimitWindow{UsedPercent: tc.used, LimitWindowSeconds: 18000}}}
			updates := buildOpenAIAutoResetUsageUpdates(usage, time.Now())
			_, err := projectOpenAIWhamUsage(context.Background(), repo, a, usage, updates)
			require.NoError(t, err)
			require.True(t, codexQuotaTestLimited(t, repo, a.ID))
		})
	}
}

func TestCodexQuotaWSIdentityCompatibility(t *testing.T) {
	account := codexAdmissionTestAccount(t, 98409)
	first, second := http.Header{"Authorization": {"Bearer first"}}, http.Header{"Authorization": {"Bearer second"}}
	require.NotEqual(t, normalizeOpenAIWSHandshakeCompatibility(account, first), normalizeOpenAIWSHandshakeCompatibility(account, second))
	first.Set("ChatGPT-Account-ID", "workspace-a")
	second.Set("ChatGPT-Account-ID", "workspace-a")
	require.Equal(t, normalizeOpenAIWSHandshakeCompatibility(account, first), normalizeOpenAIWSHandshakeCompatibility(account, second))
	second.Set("ChatGPT-Account-ID", "workspace-b")
	require.NotEqual(t, normalizeOpenAIWSHandshakeCompatibility(account, first), normalizeOpenAIWSHandshakeCompatibility(account, second))
}

func TestCodexQuotaRateLimitSchedulerSelection(t *testing.T) {
	for _, mode := range []string{"sticky", "batch"} {
		t.Run(mode, func(t *testing.T) {
			exhausted, healthy := codexAdmissionTestAccount(t, 98410), codexAdmissionTestAccount(t, 98411)
			groupID := int64(1)
			for _, a := range []*Account{exhausted, healthy} {
				a.Concurrency, a.Priority, a.GroupIDs = 6, 1, []int64{groupID}
			}
			reset := time.Now().Add(time.Hour)
			exhausted.RateLimitResetAt = &reset
			repo := stubOpenAIAccountRepo{accounts: []Account{*exhausted, *healthy}}
			cache := &stubGatewayCache{sessionBindings: map[string]int64{}}
			if mode == "sticky" {
				cache.sessionBindings["openai:quota-state"] = exhausted.ID
			}
			cfg := &config.Config{RunMode: config.RunModeStandard}
			cfg.Gateway.Scheduling.LoadBatchEnabled = true
			concurrency := stubConcurrencyCache{acquireResults: map[int64]bool{exhausted.ID: true, healthy.ID: true}, loadMap: map[int64]*AccountLoadInfo{exhausted.ID: {AccountID: exhausted.ID, LoadRate: 0}, healthy.ID: {AccountID: healthy.ID, LoadRate: 50}}}
			svc := &OpenAIGatewayService{accountRepo: repo, cache: cache, cfg: cfg, concurrencyService: NewConcurrencyService(concurrency)}
			selection, err := svc.SelectAccountWithLoadAwareness(context.Background(), &groupID, "quota-state", "gpt-5", nil)
			require.NoError(t, err)
			require.NotNil(t, selection)
			require.Equal(t, healthy.ID, selection.Account.ID)
			if selection.ReleaseFunc != nil {
				selection.ReleaseFunc()
			}
		})
	}
}

func TestCodexQuotaRateLimitWaitPlanAndLegacyExtra(t *testing.T) {
	for _, knownReset := range []bool{false, true} {
		t.Run(strconv.FormatBool(knownReset), func(t *testing.T) {
			a := codexAdmissionTestAccount(t, 98415)
			a.Extra["codex_quota_admission_scope"] = openAICodexCreditsScope(a)
			a.Extra["codex_quota_admission_until"] = time.Now().Add(24 * time.Hour).Format(time.RFC3339Nano)
			a.Extra["codex_quota_admission_observed_at"] = time.Now().Format(time.RFC3339Nano)
			a.Extra["codex_quota_admission_reset_at"] = time.Now().Format(time.RFC3339Nano)
			a.Extra["codex_quota_admission_reset_scope"] = openAICodexCreditsScope(a)
			repo := newCodexQuotaStateRepo(a)
			plan := attachAccountWaitPlanValidator(repo, &AccountWaitPlan{AccountID: a.ID}, isOpenAIDefaultAccountAdmissionEligible)
			require.NoError(t, plan.Validate(context.Background()))
			headers := http.Header{"X-Codex-Primary-Used-Percent": {"100"}}
			if knownReset {
				headers.Set("X-Codex-Primary-Reset-After-Seconds", "3600")
			}
			(&OpenAIGatewayService{accountRepo: repo}).ObserveCodexUsageHeaders(context.Background(), a, headers)
			err := plan.Validate(context.Background())
			if knownReset {
				var invalid *AccountWaitPlanInvalidError
				require.ErrorAs(t, err, &invalid)
				require.Equal(t, AccountWaitPlanInvalidUnschedulable, invalid.Reason)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestCodexQuotaRateLimitIdentityAndExcelOwner(t *testing.T) {
	ctx := context.Background()
	parent := codexAdmissionTestAccount(t, 98420)
	parent.Credentials["chatgpt_account_id"] = "owner"
	child := &Account{ID: 98421, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, ParentAccountID: &parent.ID, UpstreamProtocol: UpstreamProtocolExcel}
	repo := newCodexQuotaStateRepo(parent, child)
	svc := &OpenAIGatewayService{accountRepo: repo}
	headers := http.Header{"X-Codex-Primary-Used-Percent": {"100"}, "X-Codex-Primary-Reset-After-Seconds": {"3600"}}
	old := cloneCodexQuotaTestAccount(parent)
	old.Credentials["chatgpt_account_id"] = "previous"
	svc.ObserveCodexUsageHeaders(ctx, old, headers)
	require.False(t, codexQuotaTestLimited(t, repo, parent.ID), "mismatched outbound identity is rejected")
	svc.UpdateCodexUsageSnapshotFromHeaders(ctx, child.ID, headers)
	require.True(t, codexQuotaTestLimited(t, repo, parent.ID))
	require.False(t, codexQuotaTestLimited(t, repo, child.ID))
	require.Nil(t, parent.RateLimitResetAt)
	require.Nil(t, child.RateLimitResetAt)
}

func TestCodexQuotaRateLimitRawSnapshotDoesNotReuseDisplayReset(t *testing.T) {
	a := codexAdmissionTestAccount(t, 98439)
	a.Extra["codex_7d_reset_at"] = time.Now().Add(24 * time.Hour).Format(time.RFC3339)
	a.Extra["codex_7d_used_percent"] = 1.0
	repo := newCodexQuotaStateRepo(a)
	(&OpenAIGatewayService{accountRepo: repo}).ObserveCodexUsageHeaders(context.Background(), a, http.Header{"X-Codex-Primary-Used-Percent": {"100"}})
	require.False(t, codexQuotaTestLimited(t, repo, a.ID))
	require.Zero(t, repo.sets)
}

func TestCodexQuotaRateLimitWHAMResponseResetBase(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	usage := &OpenAIQuotaUsage{FetchedAt: now.Add(-30 * time.Second).Unix(), ObservedAtUnixNano: strconv.FormatInt(now.Add(-time.Minute).UnixNano(), 10), RateLimit: &OpenAIRateLimit{PrimaryWindow: &OpenAIRateLimitWindow{UsedPercent: 100, LimitWindowSeconds: 18000, ResetAfterSeconds: 3600}}}
	updates := buildOpenAIAutoResetUsageUpdates(usage, now)
	expected := now.Add(-30 * time.Second).Add(time.Hour)
	require.Equal(t, &expected, codexRateLimitResetAtFromExtra(updates, now))
	require.True(t, now.Add(-time.Minute).Equal(openAIWhamUsageObservedAt(usage)))
	usage.RateLimit.PrimaryWindow.resetAfterMissing = true
	updates = buildOpenAIAutoResetUsageUpdates(usage, now)
	require.Nil(t, codexRateLimitResetAtFromExtra(updates, now))
}

func TestCodexQuotaRateLimitPartialHealthyHeadersDoNotRecover(t *testing.T) {
	a := codexAdmissionTestAccount(t, 98440)
	reset := time.Now().Add(time.Hour)
	a.RateLimitResetAt = &reset
	repo := newCodexQuotaStateRepo(a)
	svc := &OpenAIGatewayService{accountRepo: repo}
	svc.ObserveCodexUsageHeaders(context.Background(), a, http.Header{"X-Codex-Primary-Used-Percent": {"0"}, "X-Codex-Secondary-Used-Percent": {"0"}})
	svc.observeCodexQuotaEvent(context.Background(), a, []byte(`{"type":"codex.rate_limits","rate_limits":{"primary":{"used_percent":0},"secondary":{"used_percent":0}}}`))
	require.True(t, codexQuotaTestLimited(t, repo, a.ID))
	require.Zero(t, repo.clears)
}

func TestCodexQuotaRateLimitScopeExclusions(t *testing.T) {
	for _, kind := range []string{"apikey", "other platform", "shadow", "web", "excel", "spark"} {
		t.Run(kind, func(t *testing.T) {
			a := codexAdmissionTestAccount(t, 98406)
			switch kind {
			case "apikey":
				a.Type = AccountTypeAPIKey
			case "other platform":
				a.Platform = PlatformAnthropic
			case "shadow":
				parent := int64(1)
				a.ParentAccountID = &parent
			case "web":
				a.Type = AccountTypeWeb
			case "excel":
				a.UpstreamProtocol = UpstreamProtocolExcel
			case "spark":
				a.QuotaDimension = QuotaDimensionSpark
			}
			repo := newCodexQuotaStateRepo(a)
			(&OpenAIGatewayService{accountRepo: repo}).ObserveCodexUsageHeaders(context.Background(), a, http.Header{"X-Codex-Primary-Used-Percent": {"100"}, "X-Codex-Primary-Reset-After-Seconds": {"3600"}})
			require.False(t, codexQuotaTestLimited(t, repo, a.ID))
			require.NoError(t, attachAccountWaitPlanValidator(repo, &AccountWaitPlan{AccountID: a.ID}, isOpenAIDefaultAccountAdmissionEligible).Validate(context.Background()))
		})
	}
}
