package service

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func newExcelTestRateLimiter(t *testing.T, repo AccountRepository) *RateLimitService {
	t.Helper()
	return &RateLimitService{accountRepo: repo}
}

type excelTextScopeRepo struct {
	AccountRepository
	ids    []int64
	scopes []string
	until  time.Time
	parent *Account
	route  *Account
}

func (r *excelTextScopeRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	if r.route != nil && r.route.ID == id {
		return r.route, nil
	}
	if r.parent != nil && r.parent.ID == id {
		return r.parent, nil
	}
	return nil, ErrAccountNotFound
}
func (r *excelTextScopeRepo) SetRateLimited(_ context.Context, id int64, until time.Time) error {
	r.ids = append(r.ids, id)
	r.until = until
	if r.route != nil && r.route.ID == id {
		now := time.Now()
		r.route.RateLimitedAt, r.route.RateLimitResetAt = &now, &until
	}
	return nil
}
func (r *excelTextScopeRepo) SetModelRateLimit(_ context.Context, id int64, scope string, until time.Time, _ ...string) error {
	r.ids = append(r.ids, id)
	r.scopes = append(r.scopes, scope)
	r.until = until
	return nil
}

func excelTextQuotaSharedSnapshot(usedPercent float64, reset time.Time) map[string]any {
	return map[string]any{
		"codex_7d_used_percent":  usedPercent,
		"codex_7d_reset_at":      reset.Format(time.RFC3339),
		"codex_usage_updated_at": time.Now().UTC().Format(time.RFC3339),
	}
}

func TestExcelTextScope429Isolation(t *testing.T) {
	parent, route, _ := excelResourceAccounts()
	repo := &excelTextScopeRepo{parent: parent, route: route}
	rate := newExcelTestRateLimiter(t, repo)
	rate.handleExcelUpstreamError(context.Background(), route, parent, http.StatusTooManyRequests, http.Header{"Retry-After": {"120"}}, []byte(`{"error":{"code":"usage_limit_reached"}}`), "")
	require.Equal(t, []int64{route.ID}, repo.ids)
	require.Empty(t, repo.scopes)
	require.NotNil(t, route.RateLimitedAt)
	require.WithinDuration(t, time.Now().Add(120*time.Second), *route.RateLimitResetAt, 2*time.Second)
	require.Nil(t, parent.RateLimitResetAt)
	require.Empty(t, parent.Extra)
}

type excelTextRecoveryRepo struct {
	AccountRepository
	accounts  map[int64]*Account
	getErrors map[int64]error
	reads     []int64
}

func (r *excelTextRecoveryRepo) ClearError(_ context.Context, id int64) error {
	if account := r.accounts[id]; account != nil {
		account.Status, account.ErrorMessage = StatusActive, ""
	}
	return nil
}
func (r *excelTextRecoveryRepo) SetRateLimited(_ context.Context, id int64, until time.Time) error {
	if account := r.accounts[id]; account != nil {
		now := time.Now()
		account.RateLimitedAt, account.RateLimitResetAt = &now, &until
	}
	return nil
}
func (r *excelTextRecoveryRepo) ClearRateLimit(_ context.Context, id int64) error {
	if account := r.accounts[id]; account != nil {
		account.RateLimitedAt, account.RateLimitResetAt, account.OverloadUntil = nil, nil, nil
	}
	return nil
}
func (*excelTextRecoveryRepo) ClearAntigravityQuotaScopes(context.Context, int64) error { return nil }
func (r *excelTextRecoveryRepo) ClearModelRateLimits(_ context.Context, id int64) error {
	if account := r.accounts[id]; account != nil {
		delete(account.Extra, "model_rate_limits")
	}
	return nil
}
func (r *excelTextRecoveryRepo) ClearModelRateLimitsExceptIntelligence(_ context.Context, id int64) error {
	if account := r.accounts[id]; account != nil {
		limits, _ := account.Extra[modelRateLimitsKey].(map[string]any)
		for scope := range limits {
			if !IsIntelligenceCooldownScope(scope) {
				delete(limits, scope)
			}
		}
	}
	return nil
}
func (r *excelTextRecoveryRepo) ClearTempUnschedulable(_ context.Context, id int64) error {
	if account := r.accounts[id]; account != nil {
		account.TempUnschedulableUntil, account.TempUnschedulableReason = nil, ""
	}
	return nil
}
func (r *excelTextRecoveryRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	r.reads = append(r.reads, id)
	return r.accounts[id], r.getErrors[id]
}

func TestExcelShadowOrdinaryRecoveryOwnership(t *testing.T) {
	ctx := context.Background()
	parent, route, _ := excelResourceAccounts()
	sibling := *route
	sibling.ID++
	until := time.Now().Add(time.Hour)
	parent.RateLimitResetAt, sibling.RateLimitResetAt = &until, &until
	parent.Extra = excelTextQuotaSharedSnapshot(100, until)
	repo := &excelTextRecoveryRepo{accounts: map[int64]*Account{parent.ID: parent, route.ID: route, sibling.ID: &sibling}}
	rate := newExcelTestRateLimiter(t, repo)
	for _, recover := range []func() error{
		func() error { return rate.ClearRateLimit(ctx, route.ID) },
		func() error { _, err := rate.RecoverAccountState(ctx, route.ID, AccountRecoveryOptions{}); return err },
		func() error { _, err := rate.RecoverAccountAfterSuccessfulTest(ctx, route.ID); return err },
	} {
		require.NoError(t, repo.SetRateLimited(ctx, route.ID, until))
		route.TempUnschedulableUntil, route.TempUnschedulableReason = &until, "local pause"
		require.NoError(t, recover())
		require.Nil(t, route.RateLimitedAt)
		require.Nil(t, route.RateLimitResetAt)
		require.Nil(t, route.TempUnschedulableUntil)
		require.Equal(t, &until, parent.RateLimitResetAt)
		require.Equal(t, &until, sibling.RateLimitResetAt)
	}
	// Recovery only needs the route, even when its credential parent was removed.
	delete(repo.accounts, parent.ID)
	require.NoError(t, repo.SetRateLimited(ctx, route.ID, until))
	_, err := rate.RecoverAccountState(ctx, route.ID, AccountRecoveryOptions{})
	require.NoError(t, err)
	require.Nil(t, route.RateLimitResetAt)
}

func TestExcelTextScopeAccountTest429(t *testing.T) {
	parent, route := excelTestParent(), excelTestAccount()
	repo := &excelTextScopeRepo{parent: parent, route: route}
	transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
		return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {"60"}}, Body: io.NopCloser(strings.NewReader(`{"error":{"code":"usage_limit_reached"}}`))}, nil
	}}
	svc := &AccountTestService{accountRepo: repo, httpUpstream: transport, rateLimitService: newExcelTestRateLimiter(t, repo)}
	c, _ := excelTestContext("{}")
	require.Error(t, svc.testExcelAccountConnection(c, route, "gpt-5.6-sol", "hello", "default"))
	require.Equal(t, 1, transport.calls)
	require.Equal(t, []int64{route.ID}, repo.ids)
	require.NotNil(t, route.RateLimitResetAt)
	require.True(t, route.RateLimitResetAt.After(time.Now()))
	require.Nil(t, parent.RateLimitResetAt)
}

func TestExcelTextScopeBodyResetAndExpiredFallback(t *testing.T) {
	for _, future := range []bool{true, false} {
		parent, route, _ := excelResourceAccounts()
		repo := &excelTextScopeRepo{parent: parent, route: route}
		rate := newExcelTestRateLimiter(t, repo)
		reset := time.Now().Add(-time.Hour).Unix()
		if future {
			reset = time.Now().Add(time.Hour).Unix()
		}
		rate.handleExcelTextQuota(context.Background(), route, parent, nil, []byte(`{"error":{"type":"usage_limit_reached","resets_at":`+strconv.FormatInt(reset, 10)+`}}`))
		require.NotNil(t, route.RateLimitResetAt)
		if future {
			require.Equal(t, reset, route.RateLimitResetAt.Unix())
		} else {
			require.True(t, route.RateLimitResetAt.After(time.Now()))
		}
		require.Nil(t, parent.RateLimitResetAt)
	}
}
