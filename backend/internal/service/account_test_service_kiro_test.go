package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/kiro"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAccountTestService_KiroAPIKeyModelTestUsesGatewayAndClientDisguise(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var seenAuth atomic.Value
	var seenModel atomic.Value
	var seenTokenType atomic.Value
	var seenAmzUserAgent atomic.Value

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth.Store(r.Header.Get("Authorization"))
		seenTokenType.Store(r.Header.Get("tokentype"))
		seenAmzUserAgent.Store(r.Header.Get("X-Amz-User-Agent"))
		var payload kiro.KiroPayload

		require.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
		seenModel.Store(payload.ConversationState.CurrentMessage.UserInputMessage.ModelID)
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("assistantResponseEvent", `{"content":"api key ok"}`),
		))
	}))
	defer upstream.Close()

	account := &Account{
		ID:       124,
		Platform: PlatformKiro,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key": "kiro-api-key",
		},
	}
	repo := &kiroAccountTestRepo{accountsByID: map[int64]*Account{account.ID: account}}
	httpUpstream := &kiroFailHTTPUpstream{}
	svc := &AccountTestService{
		accountRepo:        repo,
		httpUpstream:       httpUpstream,
		kiroGatewayService: newTestKiroGatewayService(upstream.URL),
	}
	c, recorder := newKiroAccountTestContext(account.ID)

	err := svc.TestAccountConnection(c, account.ID, "claude-sonnet-4.6", "", "")
	require.NoError(t, err)
	require.Zero(t, httpUpstream.calls, "Kiro 探测不应走 Anthropic/httpUpstream")
	require.Equal(t, "Bearer kiro-api-key", seenAuth.Load())
	require.Equal(t, "API_KEY", seenTokenType.Load())
	require.Contains(t, seenAmzUserAgent.Load(), resolveKiroMachineID(account))
	require.Equal(t, "claude-sonnet-4.6", seenModel.Load())
	requireAccountTestEvents(t, recorder.Body.String(), []string{"test_start", "content", "test_complete"})
}

func TestAccountTestService_KiroMissingGatewayServiceReturnsConfigError(t *testing.T) {
	gin.SetMode(gin.TestMode)

	account := newTestKiroAccount()
	repo := &kiroAccountTestRepo{accountsByID: map[int64]*Account{account.ID: account}}
	httpUpstream := &kiroFailHTTPUpstream{}
	svc := &AccountTestService{
		accountRepo:  repo,
		httpUpstream: httpUpstream,
	}
	c, recorder := newKiroAccountTestContext(account.ID)

	err := svc.TestAccountConnection(c, account.ID, "", "", "")
	require.Error(t, err)
	require.Zero(t, httpUpstream.calls, "Kiro 探测依赖漏注入时也不应回落到 Anthropic/httpUpstream")
	require.Contains(t, recorder.Body.String(), "Kiro gateway service not configured")
}

func newKiroAccountTestContext(accountID int64) (*gin.Context, *httptest.ResponseRecorder) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/admin/accounts/%d/test", accountID), nil)
	return c, recorder
}

func requireAccountTestEvents(t *testing.T, body string, eventTypes []string) {
	t.Helper()
	last := -1
	for _, eventType := range eventTypes {
		needle := `"type":"` + eventType + `"`
		idx := strings.Index(body, needle)
		require.NotEqualf(t, -1, idx, "missing account test event %s in body: %s", eventType, body)
		require.Greaterf(t, idx, last, "account test event %s is out of order in body: %s", eventType, body)
		last = idx
	}
}

type kiroFailHTTPUpstream struct {
	calls int
}

func (u *kiroFailHTTPUpstream) Do(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	u.calls++
	return nil, fmt.Errorf("unexpected httpUpstream Do call")
}

func (u *kiroFailHTTPUpstream) DoWithTLS(_ *http.Request, _ string, _ int64, _ int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	u.calls++
	return nil, fmt.Errorf("unexpected httpUpstream DoWithTLS call")
}

type kiroAccountTestRepo struct {
	accountsByID map[int64]*Account
}

func (r *kiroAccountTestRepo) Create(context.Context, *Account) error { return nil }
func (r *kiroAccountTestRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	if account, ok := r.accountsByID[id]; ok {
		return account, nil
	}
	return nil, fmt.Errorf("account %d not found", id)
}
func (r *kiroAccountTestRepo) GetByIDs(_ context.Context, ids []int64) ([]*Account, error) {
	accounts := make([]*Account, 0, len(ids))
	for _, id := range ids {
		if account, ok := r.accountsByID[id]; ok {
			accounts = append(accounts, account)
		}
	}
	return accounts, nil
}
func (r *kiroAccountTestRepo) ExistsByID(_ context.Context, id int64) (bool, error) {
	_, ok := r.accountsByID[id]
	return ok, nil
}
func (r *kiroAccountTestRepo) GetByCRSAccountID(context.Context, string) (*Account, error) {
	return nil, nil
}
func (r *kiroAccountTestRepo) ListCRSAccountIDs(context.Context) (map[string]int64, error) {
	return nil, nil
}
func (r *kiroAccountTestRepo) FindByExtraField(context.Context, string, any) ([]Account, error) {
	return nil, nil
}
func (r *kiroAccountTestRepo) Update(context.Context, *Account) error { return nil }
func (r *kiroAccountTestRepo) Delete(context.Context, int64) error    { return nil }
func (r *kiroAccountTestRepo) List(context.Context, pagination.PaginationParams) ([]Account, *pagination.PaginationResult, error) {
	return nil, nil, nil
}
func (r *kiroAccountTestRepo) ListWithFilters(context.Context, pagination.PaginationParams, AccountListFilters) ([]Account, *pagination.PaginationResult, error) {
	return nil, nil, nil
}
func (r *kiroAccountTestRepo) ListAllWithFilters(context.Context, AccountListFilters) ([]Account, error) {
	return nil, nil
}
func (r *kiroAccountTestRepo) ListByGroup(context.Context, int64) ([]Account, error) { return nil, nil }
func (r *kiroAccountTestRepo) ListActive(context.Context) ([]Account, error)         { return nil, nil }
func (r *kiroAccountTestRepo) ListOAuthRefreshCandidates(context.Context) ([]Account, error) {
	return nil, nil
}
func (r *kiroAccountTestRepo) ListByPlatform(context.Context, string) ([]Account, error) {
	return nil, nil
}
func (r *kiroAccountTestRepo) ListShadowsByParent(context.Context, int64) ([]*Account, error) {
	return nil, nil
}
func (r *kiroAccountTestRepo) UpdateLastUsed(context.Context, int64) error { return nil }
func (r *kiroAccountTestRepo) BatchUpdateLastUsed(context.Context, map[int64]time.Time) error {
	return nil
}
func (r *kiroAccountTestRepo) SetError(context.Context, int64, string) error     { return nil }
func (r *kiroAccountTestRepo) ClearError(context.Context, int64) error           { return nil }
func (r *kiroAccountTestRepo) SetSchedulable(context.Context, int64, bool) error { return nil }
func (r *kiroAccountTestRepo) AutoPauseExpiredAccounts(context.Context, time.Time) (int64, error) {
	return 0, nil
}
func (r *kiroAccountTestRepo) BindGroups(context.Context, int64, []int64) error   { return nil }
func (r *kiroAccountTestRepo) ListSchedulable(context.Context) ([]Account, error) { return nil, nil }
func (r *kiroAccountTestRepo) ListSchedulableByGroupID(context.Context, int64) ([]Account, error) {
	return nil, nil
}
func (r *kiroAccountTestRepo) ListSchedulableByPlatform(context.Context, string) ([]Account, error) {
	return nil, nil
}
func (r *kiroAccountTestRepo) ListSchedulableByGroupIDAndPlatform(context.Context, int64, string) ([]Account, error) {
	return nil, nil
}
func (r *kiroAccountTestRepo) ListSchedulableByPlatforms(context.Context, []string) ([]Account, error) {
	return nil, nil
}
func (r *kiroAccountTestRepo) ListSchedulableByGroupIDAndPlatforms(context.Context, int64, []string) ([]Account, error) {
	return nil, nil
}
func (r *kiroAccountTestRepo) ListSchedulableUngroupedByPlatform(context.Context, string) ([]Account, error) {
	return nil, nil
}
func (r *kiroAccountTestRepo) ListSchedulableUngroupedByPlatforms(context.Context, []string) ([]Account, error) {
	return nil, nil
}
func (r *kiroAccountTestRepo) ListModelAvailabilityCandidates(context.Context, *int64, []string, bool) ([]Account, error) {
	return nil, nil
}
func (r *kiroAccountTestRepo) SetRateLimited(context.Context, int64, time.Time) error { return nil }
func (r *kiroAccountTestRepo) SetModelRateLimit(context.Context, int64, string, time.Time, ...string) error {
	return nil
}
func (r *kiroAccountTestRepo) SetOverloaded(context.Context, int64, time.Time) error { return nil }
func (r *kiroAccountTestRepo) SetTempUnschedulable(context.Context, int64, time.Time, string) error {
	return nil
}
func (r *kiroAccountTestRepo) ClearTempUnschedulable(context.Context, int64) error      { return nil }
func (r *kiroAccountTestRepo) ClearRateLimit(context.Context, int64) error              { return nil }
func (r *kiroAccountTestRepo) ClearAntigravityQuotaScopes(context.Context, int64) error { return nil }
func (r *kiroAccountTestRepo) ClearModelRateLimits(context.Context, int64) error        { return nil }
func (r *kiroAccountTestRepo) ClearModelRateLimit(_ context.Context, id int64, scope string) error {
	scope = strings.TrimSpace(scope)
	if scope == "" {
		return nil
	}
	account := r.accountsByID[id]
	if account == nil {
		return ErrAccountNotFound
	}
	limits, _ := account.Extra[modelRateLimitsKey].(map[string]any)
	delete(limits, scope)
	return nil
}
func (r *kiroAccountTestRepo) UpdateSessionWindow(context.Context, int64, *time.Time, *time.Time, string) error {
	return nil
}
func (r *kiroAccountTestRepo) UpdateSessionWindowEnd(context.Context, int64, time.Time) error {
	return nil
}
func (r *kiroAccountTestRepo) UpdateExtra(context.Context, int64, map[string]any) error { return nil }
func (r *kiroAccountTestRepo) BulkUpdate(context.Context, []int64, AccountBulkUpdate) (int64, error) {
	return 0, nil
}
func (r *kiroAccountTestRepo) IncrementQuotaUsed(context.Context, int64, float64) error { return nil }
func (r *kiroAccountTestRepo) ResetQuotaUsedAndClearRateLimitCooldown(context.Context, int64) error {
	return nil
}
func (r *kiroAccountTestRepo) RevertProxyFallback(context.Context, int64) error { return nil }

var _ AccountRepository = (*kiroAccountTestRepo)(nil)

func TestKiroAccountReposClearModelRateLimit(t *testing.T) {
	for _, tc := range []struct {
		name    string
		newRepo func(*Account) AccountRepository
	}{
		{"account test", func(account *Account) AccountRepository {
			return &kiroAccountTestRepo{accountsByID: map[int64]*Account{account.ID: account}}
		}},
		{"token provider", func(account *Account) AccountRepository {
			return &kiroAccountRepoStub{account: account}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			limits := map[string]any{"model-a": "limit-a", "model-b": "limit-b"}
			account := &Account{ID: 1, Extra: map[string]any{modelRateLimitsKey: limits, "other": "value"}}
			repo := tc.newRepo(account)
			ctx := context.Background()

			require.NoError(t, repo.ClearModelRateLimit(ctx, 999, " \t "))
			require.ErrorIs(t, repo.ClearModelRateLimit(ctx, 999, "model-a"), ErrAccountNotFound)
			require.Len(t, limits, 2)
			require.NoError(t, repo.ClearModelRateLimit(ctx, account.ID, " model-a "))
			require.Equal(t, map[string]any{"model-b": "limit-b"}, account.Extra[modelRateLimitsKey])
			require.Equal(t, "value", account.Extra["other"])
			require.NoError(t, repo.ClearModelRateLimit(ctx, account.ID, "model-a"))
			require.Equal(t, map[string]any{"model-b": "limit-b"}, account.Extra[modelRateLimitsKey])

			account.Extra = nil
			require.NoError(t, repo.ClearModelRateLimit(ctx, account.ID, "model-b"))
		})
	}
}
