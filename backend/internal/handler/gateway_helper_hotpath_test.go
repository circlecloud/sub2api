package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type helperConcurrencyCacheStub struct {
	mu sync.Mutex

	accountSeq []bool
	userSeq    []bool

	waitQueueFull    bool
	waitCount        int
	accountWaitCount int
	accountWaitErr   error

	accountAcquireCalls   int
	userAcquireCalls      int
	accountReleaseCalls   int
	userReleaseCalls      int
	waitAllowed           bool
	waitIncrementCalls    int
	waitDecrementCalls    int
	waitMaxWait           int
	waitIncrementHook     func()
	apiKeyTrackCalls      int
	apiKeyReleaseCalls    int
	apiKeyTrackIDs        []int64
	accountWaitIncrements int
	accountWaitDecrements int
	accountWaitMaxWaits   []int
	userWaitIncrements    int
	userWaitDecrements    int
	userWaitMaxWaits      []int
}

func (s *helperConcurrencyCacheStub) AcquireAccountSlot(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.accountAcquireCalls++
	if len(s.accountSeq) == 0 {
		return false, nil
	}
	v := s.accountSeq[0]
	s.accountSeq = s.accountSeq[1:]
	return v, nil
}

func (s *helperConcurrencyCacheStub) ReleaseAccountSlot(ctx context.Context, accountID int64, requestID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.accountReleaseCalls++
	return nil
}

func (s *helperConcurrencyCacheStub) GetAccountConcurrency(ctx context.Context, accountID int64) (int, error) {
	return 0, nil
}

func (s *helperConcurrencyCacheStub) GetAccountConcurrencyBatch(ctx context.Context, accountIDs []int64) (map[int64]int, error) {
	out := make(map[int64]int, len(accountIDs))
	for _, accountID := range accountIDs {
		out[accountID] = 0
	}
	return out, nil
}

func (s *helperConcurrencyCacheStub) IncrementAccountWaitCount(ctx context.Context, accountID int64, maxWait int) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.accountWaitIncrements++
	s.accountWaitMaxWaits = append(s.accountWaitMaxWaits, maxWait)
	if s.accountWaitErr != nil {
		return false, s.accountWaitErr
	}
	if s.waitQueueFull {
		return false, nil
	}
	s.accountWaitCount++
	return true, nil
}

func (s *helperConcurrencyCacheStub) DecrementAccountWaitCount(ctx context.Context, accountID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.accountWaitDecrements++
	if s.accountWaitCount > 0 {
		s.accountWaitCount--
	}
	return nil
}

func (s *helperConcurrencyCacheStub) GetAccountWaitingCount(ctx context.Context, accountID int64) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.accountWaitCount, nil
}

func (s *helperConcurrencyCacheStub) AcquireUserSlot(ctx context.Context, userID int64, maxConcurrency int, requestID string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.userAcquireCalls++
	if len(s.userSeq) == 0 {
		return false, nil
	}
	v := s.userSeq[0]
	s.userSeq = s.userSeq[1:]
	return v, nil
}

func (s *helperConcurrencyCacheStub) ReleaseUserSlot(ctx context.Context, userID int64, requestID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.userReleaseCalls++
	return nil
}

func (s *helperConcurrencyCacheStub) GetUserConcurrency(ctx context.Context, userID int64) (int, error) {
	return 0, nil
}

func (s *helperConcurrencyCacheStub) TrackAPIKeySlot(ctx context.Context, apiKeyID int64, requestID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.apiKeyTrackCalls++
	s.apiKeyTrackIDs = append(s.apiKeyTrackIDs, apiKeyID)
	return nil
}

func (s *helperConcurrencyCacheStub) ReleaseAPIKeySlot(ctx context.Context, apiKeyID int64, requestID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.apiKeyReleaseCalls++
	return nil
}

func (s *helperConcurrencyCacheStub) GetAPIKeyConcurrencyBatch(ctx context.Context, apiKeyIDs []int64) (map[int64]int, error) {
	out := make(map[int64]int, len(apiKeyIDs))
	for _, apiKeyID := range apiKeyIDs {
		out[apiKeyID] = 0
	}
	return out, nil
}

func (s *helperConcurrencyCacheStub) IncrementWaitCount(ctx context.Context, userID int64, maxWait int) (bool, error) {
	s.mu.Lock()
	s.waitIncrementCalls++
	s.userWaitIncrements++
	s.waitMaxWait = maxWait
	s.userWaitMaxWaits = append(s.userWaitMaxWaits, maxWait)
	waitAllowed := s.waitAllowed
	hook := s.waitIncrementHook
	waitQueueFull := s.waitQueueFull
	s.mu.Unlock()
	if hook != nil {
		hook()
	}
	if waitQueueFull {
		return false, nil
	}
	if !waitAllowed {
		return false, nil
	}
	s.mu.Lock()
	s.waitCount++
	s.mu.Unlock()
	return true, nil
}

func (s *helperConcurrencyCacheStub) DecrementWaitCount(ctx context.Context, userID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.waitDecrementCalls++
	s.userWaitDecrements++
	if s.waitCount > 0 {
		s.waitCount--
	}
	return nil
}

func (s *helperConcurrencyCacheStub) GetUserWaitingCount(ctx context.Context, userID int64) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.waitCount, nil
}

func (s *helperConcurrencyCacheStub) GetAccountsLoadBatch(ctx context.Context, accounts []service.AccountWithConcurrency) (map[int64]*service.AccountLoadInfo, error) {
	out := make(map[int64]*service.AccountLoadInfo, len(accounts))
	for _, acc := range accounts {
		out[acc.ID] = &service.AccountLoadInfo{AccountID: acc.ID}
	}
	return out, nil
}

func (s *helperConcurrencyCacheStub) GetUsersLoadBatch(ctx context.Context, users []service.UserWithConcurrency) (map[int64]*service.UserLoadInfo, error) {
	out := make(map[int64]*service.UserLoadInfo, len(users))
	for _, user := range users {
		out[user.ID] = &service.UserLoadInfo{UserID: user.ID}
	}
	return out, nil
}

func (s *helperConcurrencyCacheStub) CleanupExpiredActiveAccountSlots(ctx context.Context) error {
	return nil
}

func (s *helperConcurrencyCacheStub) CleanupExpiredAccountSlots(ctx context.Context, accountID int64) error {
	return nil
}

func (s *helperConcurrencyCacheStub) CleanupExpiredAccountSlotKeys(ctx context.Context) error {
	return nil
}

func (s *helperConcurrencyCacheStub) CleanupStaleProcessSlots(ctx context.Context, activeRequestPrefix string) error {
	return nil
}

func newHelperTestContext(method, path string) (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(method, path, nil)
	return c, rec
}

func validClaudeCodeBodyJSON() []byte {
	return []byte(`{
		"model":"claude-3-5-sonnet-20241022",
		"system":[{"text":"You are Claude Code, Anthropic's official CLI for Claude."}],
		"metadata":{"user_id":"user_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa_account__session_aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"}
	}`)
}

func TestSetClaudeCodeClientContext_FastPathAndStrictPath(t *testing.T) {
	t.Run("non_cli_user_agent_sets_false", func(t *testing.T) {
		c, _ := newHelperTestContext(http.MethodPost, "/v1/messages")
		c.Request.Header.Set("User-Agent", "curl/8.6.0")

		SetClaudeCodeClientContext(c, validClaudeCodeBodyJSON(), nil)
		require.False(t, service.IsClaudeCodeClient(c.Request.Context()))
	})

	t.Run("cli_non_messages_path_sets_true", func(t *testing.T) {
		c, _ := newHelperTestContext(http.MethodGet, "/v1/models")
		c.Request.Header.Set("User-Agent", "claude-cli/1.0.1")

		SetClaudeCodeClientContext(c, nil, nil)
		require.True(t, service.IsClaudeCodeClient(c.Request.Context()))
	})

	t.Run("cli_messages_path_valid_body_sets_true", func(t *testing.T) {
		c, _ := newHelperTestContext(http.MethodPost, "/v1/messages")
		c.Request.Header.Set("User-Agent", "claude-cli/1.0.1")
		c.Request.Header.Set("X-App", "claude-code")
		c.Request.Header.Set("anthropic-beta", "message-batches-2024-09-24")
		c.Request.Header.Set("anthropic-version", "2023-06-01")

		SetClaudeCodeClientContext(c, validClaudeCodeBodyJSON(), nil)
		require.True(t, service.IsClaudeCodeClient(c.Request.Context()))
	})

	t.Run("cli_messages_path_invalid_body_sets_false", func(t *testing.T) {
		c, _ := newHelperTestContext(http.MethodPost, "/v1/messages")
		c.Request.Header.Set("User-Agent", "claude-cli/1.0.1")
		// 缺少严格校验所需 header + body 字段
		SetClaudeCodeClientContext(c, []byte(`{"model":"x"}`), nil)
		require.False(t, service.IsClaudeCodeClient(c.Request.Context()))
	})
}

func TestSetClaudeCodeClientContext_ReuseParsedRequest(t *testing.T) {
	t.Run("reuse parsed request without body unmarshal", func(t *testing.T) {
		c, _ := newHelperTestContext(http.MethodPost, "/v1/messages")
		c.Request.Header.Set("User-Agent", "claude-cli/1.0.1")
		c.Request.Header.Set("X-App", "claude-code")
		c.Request.Header.Set("anthropic-beta", "message-batches-2024-09-24")
		c.Request.Header.Set("anthropic-version", "2023-06-01")

		parsedReq, err := service.ParseGatewayRequest(service.NewRequestBodyRef(validClaudeCodeBodyJSON()), "")
		require.NoError(t, err)

		// body 非法 JSON，如果函数复用 parsedReq 成功则仍应判定为 Claude Code。
		SetClaudeCodeClientContext(c, []byte(`{invalid`), parsedReq)
		require.True(t, service.IsClaudeCodeClient(c.Request.Context()))
	})
}

func TestWaitForSlotWithPingTimeout_AccountAndUserAcquire(t *testing.T) {
	cache := &helperConcurrencyCacheStub{
		accountSeq: []bool{false, true},
		userSeq:    []bool{false, true},
	}
	concurrency := service.NewConcurrencyService(cache)
	helper := NewConcurrencyHelper(concurrency, SSEPingFormatNone, 5*time.Millisecond)

	t.Run("account_slot_acquired_after_retry", func(t *testing.T) {
		c, _ := newHelperTestContext(http.MethodPost, "/v1/messages")
		streamStarted := false
		release, err := helper.waitForSlotWithPingTimeout(c, "account", 101, 2, time.Second, false, &streamStarted, true)
		require.NoError(t, err)
		require.NotNil(t, release)
		require.False(t, streamStarted)
		release()
		require.GreaterOrEqual(t, cache.accountAcquireCalls, 2)
		require.GreaterOrEqual(t, cache.accountReleaseCalls, 1)
	})

	t.Run("user_slot_acquired_after_retry", func(t *testing.T) {
		c, _ := newHelperTestContext(http.MethodPost, "/v1/messages")
		streamStarted := false
		release, err := helper.waitForSlotWithPingTimeout(c, "user", 202, 3, time.Second, false, &streamStarted, true)
		require.NoError(t, err)
		require.NotNil(t, release)
		release()
		require.GreaterOrEqual(t, cache.userAcquireCalls, 2)
		require.GreaterOrEqual(t, cache.userReleaseCalls, 1)
	})
}

func TestWaitForAccountSelectionPlan_RetriesUntilProxySlotAvailable(t *testing.T) {
	cache := &helperConcurrencyCacheStub{accountSeq: []bool{true, true}}
	concurrency := service.NewConcurrencyService(cache)
	helper := NewConcurrencyHelper(concurrency, SSEPingFormatNone, 5*time.Millisecond)
	c, _ := newHelperTestContext(http.MethodPost, "/v1/messages")
	streamStarted := false
	proxyAcquireCalls := 0
	proxyReleaseCalls := 0
	plan := &service.AccountWaitPlan{
		AccountID:      101,
		MaxConcurrency: 2,
		Timeout:        time.Second,
		Scope:          "proxy_ip",
		AcquireProxySlot: func(context.Context) (bool, func(), error) {
			proxyAcquireCalls++
			if proxyAcquireCalls == 1 {
				return false, nil, nil
			}
			return true, func() { proxyReleaseCalls++ }, nil
		},
	}

	release, err := helper.waitForAccountSelectionPlan(c, plan, false, &streamStarted, true)
	require.NoError(t, err)
	require.NotNil(t, release)
	require.Equal(t, 2, proxyAcquireCalls)
	require.Equal(t, 1, cache.accountReleaseCalls, "account slot must be released when the proxy slot is unavailable")

	release()
	require.Equal(t, 2, cache.accountReleaseCalls)
	require.Equal(t, 1, proxyReleaseCalls)
}

func TestAcquireUserSlotWithWait_ImmediateAcquireSkipsWaitQueue(t *testing.T) {
	cache := &helperConcurrencyCacheStub{
		userSeq: []bool{true},
	}
	concurrency := service.NewConcurrencyService(cache)
	helper := NewConcurrencyHelper(concurrency, SSEPingFormatNone, 5*time.Millisecond)
	c, _ := newHelperTestContext(http.MethodPost, "/v1/messages")
	streamStarted := false

	release, err := helper.acquireUserSlotWithWaitTimeout(c, 202, 3, time.Second, false, &streamStarted)
	require.NoError(t, err)
	require.NotNil(t, release)
	release()

	require.Equal(t, 1, cache.userAcquireCalls)
	require.Equal(t, 0, cache.waitIncrementCalls)
	require.Equal(t, 0, cache.waitDecrementCalls)
	require.Equal(t, 1, cache.userReleaseCalls)
}

func TestAcquireUserSlotWithWait_TracksAPIKeySlot(t *testing.T) {
	cache := &helperConcurrencyCacheStub{
		userSeq: []bool{true},
	}
	concurrency := service.NewConcurrencyService(cache)
	helper := NewConcurrencyHelper(concurrency, SSEPingFormatNone, 5*time.Millisecond)
	c, _ := newHelperTestContext(http.MethodPost, "/v1/messages")
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{ID: 77})
	streamStarted := false

	release, err := helper.acquireUserSlotWithWaitTimeout(c, 202, 3, time.Second, false, &streamStarted)
	require.NoError(t, err)
	require.NotNil(t, release)
	require.Equal(t, 1, cache.apiKeyTrackCalls)
	require.Equal(t, []int64{77}, cache.apiKeyTrackIDs)

	release()

	require.Equal(t, 1, cache.userReleaseCalls)
	require.Equal(t, 1, cache.apiKeyReleaseCalls)
}

func TestTryAcquireUserSlotForAPIKey_TracksAPIKeySlot(t *testing.T) {
	cache := &helperConcurrencyCacheStub{
		userSeq: []bool{true},
	}
	concurrency := service.NewConcurrencyService(cache)
	helper := NewConcurrencyHelper(concurrency, SSEPingFormatNone, 5*time.Millisecond)

	release, acquired, err := helper.TryAcquireUserSlotForAPIKey(context.Background(), 202, 3, 77)
	require.NoError(t, err)
	require.True(t, acquired)
	require.NotNil(t, release)
	require.Equal(t, 1, cache.apiKeyTrackCalls)
	require.Equal(t, []int64{77}, cache.apiKeyTrackIDs)

	release()

	require.Equal(t, 1, cache.userReleaseCalls)
	require.Equal(t, 1, cache.apiKeyReleaseCalls)
}

func TestAcquireUserSlotWithWait_WaitSuccessDecrementsBeforeReturn(t *testing.T) {
	cache := &helperConcurrencyCacheStub{
		userSeq:     []bool{false, true},
		waitAllowed: true,
	}
	concurrency := service.NewConcurrencyService(cache)
	helper := NewConcurrencyHelper(concurrency, SSEPingFormatNone, 5*time.Millisecond)
	c, _ := newHelperTestContext(http.MethodPost, "/v1/messages")
	streamStarted := false

	release, err := helper.acquireUserSlotWithWaitTimeout(c, 202, 3, time.Second, false, &streamStarted)
	require.NoError(t, err)
	require.NotNil(t, release)

	require.Equal(t, 2, cache.userAcquireCalls)
	require.Equal(t, 1, cache.waitIncrementCalls)
	require.Equal(t, 1, cache.waitMaxWait)
	require.Equal(t, 1, cache.waitDecrementCalls)

	release()
	require.Equal(t, 1, cache.userReleaseCalls)
}

func TestAcquireUserSlotWithWait_TimeoutDecrementsWaitQueue(t *testing.T) {
	cache := &helperConcurrencyCacheStub{
		userSeq:     []bool{false, false, false},
		waitAllowed: true,
	}
	concurrency := service.NewConcurrencyService(cache)
	helper := NewConcurrencyHelper(concurrency, SSEPingFormatNone, 5*time.Millisecond)
	c, _ := newHelperTestContext(http.MethodPost, "/v1/messages")
	streamStarted := false

	release, err := helper.acquireUserSlotWithWaitTimeout(c, 202, 3, 30*time.Millisecond, false, &streamStarted)
	require.Nil(t, release)
	var cErr *ConcurrencyError
	require.ErrorAs(t, err, &cErr)
	require.True(t, cErr.IsTimeout)
	require.Equal(t, 1, cache.waitIncrementCalls)
	require.Equal(t, 1, cache.waitDecrementCalls)
	require.Equal(t, 0, cache.userReleaseCalls)
}

func TestAcquireUserSlotWithWait_RequestCancelDecrementsWaitQueue(t *testing.T) {
	cancelled := make(chan struct{})
	var cancel context.CancelFunc
	cache := &helperConcurrencyCacheStub{
		userSeq:     []bool{false, false},
		waitAllowed: true,
		waitIncrementHook: func() {
			cancel()
			close(cancelled)
		},
	}
	concurrency := service.NewConcurrencyService(cache)
	helper := NewConcurrencyHelper(concurrency, SSEPingFormatNone, 5*time.Millisecond)
	c, _ := newHelperTestContext(http.MethodPost, "/v1/messages")
	reqCtx, cancelFunc := context.WithCancel(c.Request.Context())
	cancel = cancelFunc
	defer cancel()
	c.Request = c.Request.WithContext(reqCtx)
	streamStarted := false

	release, err := helper.acquireUserSlotWithWaitTimeout(c, 202, 3, time.Second, false, &streamStarted)
	<-cancelled
	require.Nil(t, release)
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, 1, cache.waitIncrementCalls)
	require.Equal(t, 1, cache.waitDecrementCalls)
	require.Equal(t, 0, cache.userReleaseCalls)
}

func TestWaitForSlotWithPingTimeout_TimeoutAndStreamPing(t *testing.T) {
	cache := &helperConcurrencyCacheStub{
		accountSeq: []bool{false, false, false},
	}
	concurrency := service.NewConcurrencyService(cache)

	t.Run("timeout_returns_concurrency_error", func(t *testing.T) {
		helper := NewConcurrencyHelper(concurrency, SSEPingFormatNone, 5*time.Millisecond)
		c, _ := newHelperTestContext(http.MethodPost, "/v1/messages")
		streamStarted := false
		release, err := helper.waitForSlotWithPingTimeout(c, "account", 101, 2, 130*time.Millisecond, false, &streamStarted, true)
		require.Nil(t, release)
		var cErr *ConcurrencyError
		require.ErrorAs(t, err, &cErr)
		require.True(t, cErr.IsTimeout)
	})

	t.Run("stream_mode_sends_ping_before_timeout", func(t *testing.T) {
		helper := NewConcurrencyHelper(concurrency, SSEPingFormatComment, 10*time.Millisecond)
		c, rec := newHelperTestContext(http.MethodPost, "/v1/messages")
		streamStarted := false
		release, err := helper.waitForSlotWithPingTimeout(c, "account", 101, 2, 70*time.Millisecond, true, &streamStarted, true)
		require.Nil(t, release)
		var cErr *ConcurrencyError
		require.ErrorAs(t, err, &cErr)
		require.True(t, cErr.IsTimeout)
		require.True(t, streamStarted)
		require.Contains(t, rec.Body.String(), ":\n\n")
	})
}

func TestWaitForSlotWithPingTimeout_ParentContextCanceled(t *testing.T) {
	cache := &helperConcurrencyCacheStub{
		accountSeq: []bool{false},
	}
	concurrency := service.NewConcurrencyService(cache)
	helper := NewConcurrencyHelper(concurrency, SSEPingFormatNone, 5*time.Millisecond)
	c, _ := newHelperTestContext(http.MethodPost, "/v1/messages")
	reqCtx, cancel := context.WithCancel(c.Request.Context())
	c.Request = c.Request.WithContext(reqCtx)
	cancel()

	streamStarted := false
	release, err := helper.waitForSlotWithPingTimeout(c, "account", 101, 2, time.Second, false, &streamStarted, true)
	require.Nil(t, release)
	require.ErrorIs(t, err, context.Canceled)
	var cErr *ConcurrencyError
	require.False(t, errors.As(err, &cErr))
}

func TestWaitForSlotWithPingTimeout_AcquireError(t *testing.T) {
	errCache := &helperConcurrencyCacheStubWithError{
		err: errors.New("redis unavailable"),
	}
	concurrency := service.NewConcurrencyService(errCache)
	helper := NewConcurrencyHelper(concurrency, SSEPingFormatNone, 5*time.Millisecond)
	c, _ := newHelperTestContext(http.MethodPost, "/v1/messages")
	streamStarted := false
	release, err := helper.waitForSlotWithPingTimeout(c, "account", 1, 1, 200*time.Millisecond, false, &streamStarted, true)
	require.Nil(t, release)
	require.Error(t, err)
	require.Contains(t, err.Error(), "redis unavailable")
}

func TestAcquireAccountSlotWithWaitTimeout_ImmediateAttemptBeforeBackoff(t *testing.T) {
	cache := &helperConcurrencyCacheStub{
		accountSeq: []bool{false},
	}
	concurrency := service.NewConcurrencyService(cache)
	helper := NewConcurrencyHelper(concurrency, SSEPingFormatNone, 5*time.Millisecond)
	c, _ := newHelperTestContext(http.MethodPost, "/v1/messages")
	streamStarted := false

	release, err := helper.AcquireAccountSlotWithWaitTimeout(c, 301, 1, 30*time.Millisecond, false, &streamStarted)
	require.Nil(t, release)
	var cErr *ConcurrencyError
	require.ErrorAs(t, err, &cErr)
	require.True(t, cErr.IsTimeout)
	require.GreaterOrEqual(t, cache.accountAcquireCalls, 1)
}

func TestConcurrencyHelper_AcquireUserSlotWithQueue_ImmediateAcquireDoesNotIncrementWaitCount(t *testing.T) {
	cache := &helperConcurrencyCacheStub{userSeq: []bool{true}}
	helper := NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, 5*time.Millisecond)
	c, _ := newHelperTestContext(http.MethodPost, "/v1/messages")
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{ID: 77})
	streamStarted := false

	release, err := helper.AcquireUserSlotWithQueue(c, 101, 3, false, &streamStarted)
	require.NoError(t, err)
	require.NotNil(t, release)
	require.Equal(t, 1, cache.apiKeyTrackCalls)
	require.Equal(t, []int64{77}, cache.apiKeyTrackIDs)
	release()

	require.Equal(t, 1, cache.userAcquireCalls)
	require.Equal(t, 0, cache.userWaitIncrements)
	require.Equal(t, 0, cache.userWaitDecrements)
	require.Equal(t, 1, cache.apiKeyReleaseCalls)
}

func TestConcurrencyHelper_AcquireUserSlotWithQueue_WaitsWithConcurrencySizedQueue(t *testing.T) {
	cache := &helperConcurrencyCacheStub{userSeq: []bool{false, true}, waitAllowed: true}
	helper := NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, 5*time.Millisecond)
	c, _ := newHelperTestContext(http.MethodPost, "/v1/messages")
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{ID: 88})
	streamStarted := false

	release, err := helper.AcquireUserSlotWithQueue(c, 202, 2, false, &streamStarted)
	require.NoError(t, err)
	require.NotNil(t, release)
	require.Equal(t, 1, cache.apiKeyTrackCalls)
	require.Equal(t, []int64{88}, cache.apiKeyTrackIDs)
	release()

	require.GreaterOrEqual(t, cache.userAcquireCalls, 2)
	require.Equal(t, []int{2}, cache.userWaitMaxWaits)
	require.Equal(t, 1, cache.userWaitIncrements)
	require.Equal(t, 1, cache.userWaitDecrements)
	require.Equal(t, 0, cache.waitCount)
	require.Equal(t, 1, cache.apiKeyReleaseCalls)
}

func TestConcurrencyHelper_AcquireUserSlotWithQueue_CancelReleasesWaitCount(t *testing.T) {
	cache := &helperConcurrencyCacheStub{userSeq: []bool{false}, waitAllowed: true}
	helper := NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, 5*time.Millisecond)
	c, _ := newHelperTestContext(http.MethodPost, "/v1/messages")
	ctx, cancel := context.WithCancel(c.Request.Context())
	c.Request = c.Request.WithContext(ctx)
	streamStarted := false

	done := make(chan error, 1)
	go func() {
		release, err := helper.AcquireUserSlotWithQueue(c, 707, 1, false, &streamStarted)
		if release != nil {
			release()
		}
		done <- err
	}()

	require.Eventually(t, func() bool {
		cache.mu.Lock()
		defer cache.mu.Unlock()
		return cache.waitCount == 1
	}, time.Second, 5*time.Millisecond)

	cancel()
	require.Error(t, <-done)
	require.Eventually(t, func() bool {
		cache.mu.Lock()
		defer cache.mu.Unlock()
		return cache.waitCount == 0 && cache.userWaitDecrements == 1
	}, time.Second, 5*time.Millisecond)
}

func TestConcurrencyHelper_AcquireAccountSlotWithWaitTimeout_CancelReleasesExternalWaitCount(t *testing.T) {
	cache := &helperConcurrencyCacheStub{accountSeq: []bool{false}}
	helper := NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, 5*time.Millisecond)
	c, _ := newHelperTestContext(http.MethodPost, "/openai/v1/responses")
	ctx, cancel := context.WithCancel(c.Request.Context())
	c.Request = c.Request.WithContext(ctx)
	streamStarted := false
	canWait, err := helper.IncrementAccountWaitCount(c.Request.Context(), 808, 1)
	require.NoError(t, err)
	require.True(t, canWait)

	done := make(chan error, 1)
	go func() {
		waitCounted := true
		defer func() {
			if waitCounted {
				helper.DecrementAccountWaitCount(c.Request.Context(), 808)
			}
		}()
		release, err := helper.AcquireAccountSlotWithWaitTimeout(c, 808, 1, time.Second, false, &streamStarted)
		if release != nil {
			release()
			waitCounted = false
		}
		done <- err
	}()

	require.Eventually(t, func() bool {
		cache.mu.Lock()
		defer cache.mu.Unlock()
		return cache.accountWaitCount == 1
	}, time.Second, 5*time.Millisecond)

	cancel()
	require.Error(t, <-done)
	require.Eventually(t, func() bool {
		cache.mu.Lock()
		defer cache.mu.Unlock()
		return cache.accountWaitCount == 0 && cache.accountWaitDecrements == 1
	}, time.Second, 5*time.Millisecond)
}

func TestConcurrencyHelper_AcquireUserSlotWithQueue_QueueFull(t *testing.T) {
	cache := &helperConcurrencyCacheStub{userSeq: []bool{false}, waitQueueFull: true}
	helper := NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, 5*time.Millisecond)
	c, _ := newHelperTestContext(http.MethodPost, "/v1/messages")
	streamStarted := false

	release, err := helper.AcquireUserSlotWithQueue(c, 303, 4, false, &streamStarted)
	require.Nil(t, release)
	var queueErr *WaitQueueFullError
	require.ErrorAs(t, err, &queueErr)
	require.Equal(t, "user", queueErr.Scope)
	require.Equal(t, []int{4}, cache.userWaitMaxWaits)
	require.Equal(t, 0, cache.userWaitDecrements)
}

func TestConcurrencyHelper_AcquireAccountSelectionPlanWithQueue_UsesEffectiveMaxWaitingAndReleasesCounter(t *testing.T) {
	cache := &helperConcurrencyCacheStub{accountSeq: []bool{false, true}}
	helper := NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, 5*time.Millisecond)
	c, _ := newHelperTestContext(http.MethodPost, "/v1/responses")
	streamStarted := false
	plan := &service.AccountWaitPlan{
		AccountID:      606,
		MaxConcurrency: 3,
		Timeout:        time.Second,
	}

	release, err := helper.AcquireAccountSelectionPlanWithQueue(c, plan, false, &streamStarted, true)
	require.NoError(t, err)
	require.NotNil(t, release)
	require.Equal(t, []int{3}, cache.accountWaitMaxWaits, "unset MaxWaiting must fall back to account concurrency")
	require.Equal(t, 1, cache.accountWaitIncrements)
	require.Equal(t, 1, cache.accountWaitDecrements)
	require.Zero(t, cache.accountWaitCount)

	release()
	require.Equal(t, 1, cache.accountReleaseCalls)
}

func TestConcurrencyHelper_AcquireAccountSelectionPlanWithQueue_FailOpenIncrementDoesNotDecrementPhantomCounter(t *testing.T) {
	cache := &helperConcurrencyCacheStub{
		accountSeq:     []bool{false, true},
		accountWaitErr: errors.New("redis unavailable"),
	}
	helper := NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, 5*time.Millisecond)
	c, _ := newHelperTestContext(http.MethodPost, "/v1/responses")
	streamStarted := false
	plan := &service.AccountWaitPlan{
		AccountID:      608,
		MaxConcurrency: 1,
		MaxWaiting:     1,
		Timeout:        time.Second,
	}

	release, err := helper.AcquireAccountSelectionPlanWithQueue(c, plan, false, &streamStarted, true)
	require.NoError(t, err)
	require.NotNil(t, release)
	require.Equal(t, 1, cache.accountWaitIncrements)
	require.Equal(t, 0, cache.accountWaitDecrements, "failed increments must not be compensated with a decrement")
	require.Zero(t, cache.accountWaitCount)

	release()
	require.Equal(t, 1, cache.accountReleaseCalls)
}

func TestWaitForAccountSelectionPlan_ZeroTimeoutUsesDefaultUntilParentCancellation(t *testing.T) {
	cache := &helperConcurrencyCacheStub{accountSeq: []bool{false}}
	helper := NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, 5*time.Millisecond)
	c, _ := newHelperTestContext(http.MethodPost, "/v1/responses")
	ctx, cancel := context.WithCancel(c.Request.Context())
	c.Request = c.Request.WithContext(ctx)
	streamStarted := false
	result := make(chan error, 1)

	go func() {
		release, err := helper.waitForAccountSelectionPlan(c, &service.AccountWaitPlan{
			AccountID:      609,
			MaxConcurrency: 1,
		}, false, &streamStarted, false)
		if release != nil {
			release()
		}
		result <- err
	}()

	select {
	case err := <-result:
		t.Fatalf("zero plan timeout must use the default wait duration, returned early: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	cancel()
	require.ErrorIs(t, <-result, context.Canceled)
}

func TestConcurrencyHelper_OpenAIQueueEvent_StreamWritesQueueAndClear(t *testing.T) {
	cache := &helperConcurrencyCacheStub{userSeq: []bool{false, true}, waitAllowed: true}
	helper := NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, 5*time.Millisecond)
	helper.EnableOpenAIQueueEvents()
	c, rec := newHelperTestContext(http.MethodPost, "/openai/v1/responses")
	setOpenAIIDEExtensionEventsAllowed(c, true)
	streamStarted := false

	release, err := helper.AcquireUserSlotWithQueue(c, 404, 1, true, &streamStarted)
	require.NoError(t, err)
	require.NotNil(t, release)
	release()

	body := rec.Body.String()
	require.True(t, streamStarted)
	require.Contains(t, body, "event: queueEvent")
	require.Contains(t, body, "queueMessage")
	require.Contains(t, body, "请求排队中 当前 1 队列 1 请稍候...")
	require.Equal(t, 1, strings.Count(body, "请求排队中 当前 1 队列 1 请稍候..."), "unchanged queue position must not emit duplicate events, body=%q", body)
	require.True(t, strings.Contains(body, `"queueMessage":""`), "expected clear queue event, body=%q", body)
}

func TestConcurrencyHelper_OpenAIQueueEvent_ProxyIPWaitWritesAndClears(t *testing.T) {
	cache := &helperConcurrencyCacheStub{accountSeq: []bool{false, true}, accountWaitCount: 1}
	helper := NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, 5*time.Millisecond)
	helper.EnableOpenAIQueueEvents()
	c, rec := newHelperTestContext(http.MethodPost, "/openai/v1/responses")
	setOpenAIIDEExtensionEventsAllowed(c, true)
	streamStarted := false

	release, err := helper.waitForSlotWithPingTimeout(c, "proxy_ip", 405, 1, time.Second, true, &streamStarted, true)
	require.NoError(t, err)
	require.NotNil(t, release)
	release()

	body := rec.Body.String()
	require.True(t, streamStarted)
	require.Contains(t, body, "代理 IP 排队中 当前 1 队列 1 请稍候...")
	require.True(t, strings.Contains(body, `"queueMessage":""`), "expected clear queue event, body=%q", body)
}

func TestConcurrencyHelper_OpenAIQueueEvent_UnauthorizedClientStillQueuesWithoutControlEvents(t *testing.T) {
	cache := &helperConcurrencyCacheStub{userSeq: []bool{false, true}, waitAllowed: true}
	helper := NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, 5*time.Millisecond)
	helper.EnableOpenAIQueueEvents()
	c, rec := newHelperTestContext(http.MethodPost, "/openai/v1/responses")
	streamStarted := false

	release, err := helper.AcquireUserSlotWithQueue(c, 405, 1, true, &streamStarted)
	require.NoError(t, err)
	require.NotNil(t, release)
	release()

	require.False(t, streamStarted)
	require.Empty(t, rec.Body.String())
	require.Equal(t, 2, cache.userAcquireCalls)
	require.Equal(t, 1, cache.userWaitIncrements)
	require.Equal(t, 1, cache.userWaitDecrements)
}

func TestConcurrencyHelper_OpenAIQueueEvent_UserPositionMessages(t *testing.T) {
	for _, tc := range []struct {
		name          string
		queuePosition int
		queueLength   int
		want          string
	}{
		{
			name:          "third_in_five",
			queuePosition: 3,
			queueLength:   5,
			want:          "请求排队中 当前 3 队列 5 请稍候...",
		},
		{
			name:          "someone_enters_after_this_request",
			queuePosition: 3,
			queueLength:   6,
			want:          "请求排队中 当前 3 队列 6 请稍候...",
		},
		{
			name:          "someone_ahead_leaves",
			queuePosition: 2,
			queueLength:   5,
			want:          "请求排队中 当前 2 队列 5 请稍候...",
		},
		{
			name:          "someone_behind_leaves",
			queuePosition: 3,
			queueLength:   5,
			want:          "请求排队中 当前 3 队列 5 请稍候...",
		},
		{
			name:          "negative_counts_are_clamped",
			queuePosition: -2,
			queueLength:   -3,
			want:          "请求排队中 当前 0 队列 0 请稍候...",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cache := &helperConcurrencyCacheStub{waitCount: tc.queueLength}
			helper := NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, 5*time.Millisecond)
			helper.EnableOpenAIQueueEvents()
			c, rec := newHelperTestContext(http.MethodPost, "/openai/v1/responses")
			setOpenAIIDEExtensionEventsAllowed(c, true)
			streamStarted := false
			queueState := &queueEventState{position: tc.queuePosition}

			written := helper.writeUserQueueEvent(c, 909, true, &streamStarted, queueState)

			require.True(t, written)
			require.True(t, streamStarted)
			require.Contains(t, rec.Body.String(), tc.want)
		})
	}
}

func TestConcurrencyHelper_OpenAIQueueEvent_AccountWaitWritesQueueAndClear(t *testing.T) {
	cache := &helperConcurrencyCacheStub{accountSeq: []bool{false, true}, accountWaitCount: 4}
	helper := NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, 5*time.Millisecond)
	helper.EnableOpenAIQueueEvents()
	c, rec := newHelperTestContext(http.MethodPost, "/openai/v1/responses")
	setOpenAIIDEExtensionEventsAllowed(c, true)
	streamStarted := false

	release, err := helper.AcquireAccountSlotWithWaitTimeout(c, 606, 10, 300*time.Millisecond, true, &streamStarted)
	require.NoError(t, err)
	require.NotNil(t, release)
	release()

	body := rec.Body.String()
	require.True(t, streamStarted)
	require.Contains(t, body, "event: queueEvent")
	require.Contains(t, body, "账号排队中 当前 4 队列 4 请稍候...")
	require.Equal(t, 1, strings.Count(body, "账号排队中 当前 4 队列 4 请稍候..."), "unchanged account queue position must not emit duplicate events, body=%q", body)
	require.True(t, strings.Contains(body, `"queueMessage":""`), "expected clear queue event, body=%q", body)
}

func TestConcurrencyHelper_OpenAIQueueEvent_RefreshesWaitingCountBeforeRetry(t *testing.T) {
	cache := &helperConcurrencyCacheStub{userSeq: []bool{false, false, true}, waitAllowed: true, waitCount: 2}
	helper := NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, time.Hour)
	helper.EnableOpenAIQueueEvents()
	c, rec := newHelperTestContext(http.MethodPost, "/openai/v1/responses")
	setOpenAIIDEExtensionEventsAllowed(c, true)
	streamStarted := false
	time.AfterFunc(20*time.Millisecond, func() {
		cache.mu.Lock()
		cache.waitCount = 2
		cache.mu.Unlock()
	})

	release, err := helper.AcquireUserSlotWithQueue(c, 505, 3, true, &streamStarted)
	require.NoError(t, err)
	require.NotNil(t, release)
	release()

	body := rec.Body.String()
	require.True(t, streamStarted)
	require.Contains(t, body, "请求排队中 当前 3 队列 3 请稍候...")
	require.Contains(t, body, "请求排队中 当前 2 队列 2 请稍候...")
	require.Equal(t, 1, strings.Count(body, "请求排队中 当前 2 队列 2 请稍候..."), "unchanged refreshed position must not be repeated, body=%q", body)
	require.Less(t,
		strings.Index(body, "请求排队中 当前 3 队列 3 请稍候..."),
		strings.Index(body, "请求排队中 当前 2 队列 2 请稍候..."),
	)
	require.True(t, strings.Contains(body, `"queueMessage":""`), "expected clear queue event, body=%q", body)
}

type helperConcurrencyCacheStubWithError struct {
	helperConcurrencyCacheStub
	err error
}

func (s *helperConcurrencyCacheStubWithError) AcquireAccountSlot(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
	return false, s.err
}

func TestSetClaudeCodeClientContext_ParsedRequestProbeWithoutSystemPrompt(t *testing.T) {
	c, _ := newHelperTestContext(http.MethodPost, "/v1/messages")
	c.Request.Header.Set("User-Agent", "claude-cli/2.1.260 (external, cli)")

	// The hot path reuses ParsedRequest instead of re-parsing the body; the probe
	// marker must survive that projection or the exemption only works cold.
	parsed := &service.ParsedRequest{Model: "claude-sonnet-4-5", MaxTokens: 1}
	SetClaudeCodeClientContext(c, nil, parsed)
	require.True(t, service.IsClaudeCodeClient(c.Request.Context()))

	c2, _ := newHelperTestContext(http.MethodPost, "/v1/messages")
	c2.Request.Header.Set("User-Agent", "claude-cli/2.1.260 (external, cli)")
	SetClaudeCodeClientContext(c2, nil, &service.ParsedRequest{Model: "claude-sonnet-4-5", MaxTokens: 64})
	require.False(t, service.IsClaudeCodeClient(c2.Request.Context()))
}
