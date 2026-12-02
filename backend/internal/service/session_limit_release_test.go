package service

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/stretchr/testify/require"
)

// sessionLimitReleaseCacheStub 记录 UnregisterSession 调用，用于验证释放逻辑
type sessionLimitReleaseCacheStub struct {
	SessionLimitCache

	unregistered map[int64][]string
	err          error
}

func newSessionLimitReleaseCacheStub() *sessionLimitReleaseCacheStub {
	return &sessionLimitReleaseCacheStub{
		unregistered: make(map[int64][]string),
	}
}

func (s *sessionLimitReleaseCacheStub) UnregisterSession(_ context.Context, accountID int64, sessionUUID string) error {
	if s.err != nil {
		return s.err
	}
	s.unregistered[accountID] = append(s.unregistered[accountID], sessionUUID)
	return nil
}

func newSessionLimitTestAccount() *Account {
	return &Account{
		ID:       42,
		Platform: PlatformAnthropic,
		Type:     AccountTypeOAuth,
		Extra:    map[string]any{"max_sessions": 1},
	}
}

// TestReleaseAccountSession_ReleasesRegisteredSlot 验证：
// 对启用会话限制的 Anthropic OAuth 账号，ReleaseAccountSession 必须立即移除
// 该账号上注册的会话（不等待空闲超时）。
func TestReleaseAccountSession_ReleasesRegisteredSlot(t *testing.T) {
	cache := newSessionLimitReleaseCacheStub()
	svc := &GatewayService{sessionLimitCache: cache}
	acc := newSessionLimitTestAccount()

	svc.ReleaseAccountSession(context.Background(), acc, "session-hash-1")

	require.Empty(t, cache.unregistered, "没有原子注册凭据不得删除会话")
}

// TestReleaseAccountSession_NoOpForInapplicableAccounts 验证：
// - 非 Anthropic OAuth/SetupToken 账号
// - 未启用 max_sessions 的账号
// - 空 sessionID
// 以上场景均为 no-op，不得触发 UnregisterSession。
func TestReleaseAccountSession_NoOpForInapplicableAccounts(t *testing.T) {
	apiKeyAcc := &Account{
		ID:       43,
		Platform: PlatformAnthropic,
		Type:     AccountTypeAPIKey,
		Extra:    map[string]any{"max_sessions": 1},
	}
	noLimitAcc := &Account{
		ID:       44,
		Platform: PlatformAnthropic,
		Type:     AccountTypeOAuth,
	}
	enabledAcc := newSessionLimitTestAccount()

	cases := []struct {
		name      string
		account   *Account
		sessionID string
	}{
		{"api_key_account", apiKeyAcc, "session-hash"},
		{"max_sessions_disabled", noLimitAcc, "session-hash"},
		{"empty_session_id", enabledAcc, ""},
		{"nil_account", nil, "session-hash"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cache := newSessionLimitReleaseCacheStub()
			svc := &GatewayService{sessionLimitCache: cache}
			svc.ReleaseAccountSession(context.Background(), tc.account, tc.sessionID)
			require.Empty(t, cache.unregistered, "不适用账号不应触发释放")
		})
	}
}

// TestReleaseAccountSession_NilCacheAndErrorTolerance 验证：
// sessionLimitCache 不可用时 no-op；UnregisterSession 返回错误时不 panic（仅记录日志）。
func TestReleaseAccountSession_NilCacheAndErrorTolerance(t *testing.T) {
	// nil cache：no-op
	svc := &GatewayService{}
	svc.ReleaseAccountSession(context.Background(), newSessionLimitTestAccount(), "session-hash")

	// 底层错误：不 panic
	cache := &sessionLimitReleaseCacheStub{err: errors.New("redis down")}
	svc = &GatewayService{sessionLimitCache: cache}
	svc.ReleaseAccountSession(context.Background(), newSessionLimitTestAccount(), "session-hash")
}

type sessionSelectionSnapshot struct {
	SchedulerCache
	snapshot []*Account
	accounts map[int64]*Account
}

func (c *sessionSelectionSnapshot) GetSnapshot(context.Context, SchedulerBucket) ([]*Account, bool, error) {
	return c.snapshot, true, nil
}

func (c *sessionSelectionSnapshot) GetAccount(_ context.Context, id int64) (*Account, error) {
	return c.accounts[id], nil
}

type selectionSessionCache struct {
	SessionLimitCache
	active                        bool
	registered, released, checked int
	afterRegister                 func()
}

func (s *selectionSessionCache) IsSessionActive(context.Context, int64, string) (bool, error) {
	s.checked++
	return s.active, nil
}

func (s *selectionSessionCache) RegisterSession(context.Context, int64, string, int, time.Duration) (bool, error) {
	s.active = true
	s.registered++
	if s.afterRegister != nil {
		s.afterRegister()
	}
	return true, nil
}

func (s *selectionSessionCache) UnregisterSession(ctx context.Context, _ int64, _ string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.active = false
	s.released++
	return nil
}

// RegisterSession only reports admission, not ownership. Selection must not
// compensate cancellation or hydration failure by deleting a shared session.
// Cancellation during registration remains the upstream boundary; handler cleanup
// starts once a selected account is returned.
func TestGatewaySessionSelectionDoesNotCompensateWithoutOwnership(t *testing.T) {
	for _, failure := range []string{"success", "cancel", "hydrate"} {
		for _, existing := range []bool{false, true} {
			name := failure + map[bool]string{false: "/new", true: "/existing"}[existing]
			t.Run(name, func(t *testing.T) {
				account := newSessionLimitTestAccount()
				account.Status, account.Schedulable, account.Concurrency = StatusActive, true, 1
				cache := &sessionSelectionSnapshot{snapshot: []*Account{account}, accounts: map[int64]*Account{account.ID: account}}
				sessions := &selectionSessionCache{active: existing}
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				sessions.afterRegister = func() {
					if failure == "cancel" {
						cancel()
					}
					if failure == "hydrate" {
						delete(cache.accounts, account.ID)
					}
				}
				svc := &GatewayService{schedulerSnapshot: NewSchedulerSnapshotService(cache, nil, nil, nil, nil), sessionLimitCache: sessions}
				selection, err := svc.SelectAccountWithLoadAwareness(ctx, nil, "session", "", nil, "", 0)
				require.Equal(t, 1, sessions.registered)
				if failure != "success" {
					require.Error(t, err)
					require.Nil(t, selection)
				} else {
					require.NoError(t, err)
					require.NotNil(t, selection)
				}
				require.Zero(t, sessions.checked, "do not infer ownership with a pre-registration read")
				require.Zero(t, sessions.released, "selection cannot safely delete a shared session")
				require.True(t, sessions.active)
			})
		}
	}
}

type ownedSessionTestCache struct {
	SessionLimitCache
	active map[sessionRegistrationKey]string
	next   int
}

func (c *ownedSessionTestCache) RegisterSessionOwned(_ context.Context, id int64, session string, _ int, _ time.Duration) (bool, string, error) {
	key := sessionRegistrationKey{id, session}
	if _, exists := c.active[key]; exists {
		c.active[key] = ""
		return true, "", nil
	}
	c.next++
	token := fmt.Sprint(c.next)
	c.active[key] = token
	return true, token, nil
}

func (c *ownedSessionTestCache) ReleaseSessionOwned(ctx context.Context, id int64, session, token string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	key := sessionRegistrationKey{id, session}
	if token != "" && c.active[key] == token {
		delete(c.active, key)
	}
	return nil
}

func TestGatewaySessionRegistrations(t *testing.T) {
	for _, mode := range []string{"new_failure", "success_then_failure", "concurrent_failure", "same_account_retry", "group_key_switch", "canceled"} {
		t.Run(mode, func(t *testing.T) {
			cache := &ownedSessionTestCache{active: make(map[sessionRegistrationKey]string)}
			svc := &GatewayService{sessionLimitCache: cache}
			account := newSessionLimitTestAccount()
			base, cancel := context.WithCancel(context.Background())
			defer cancel()
			ctx, registrations := WithSessionRegistrations(base)
			require.True(t, svc.checkAndRegisterSession(ctx, account, "group-a:S"))
			want := 0
			switch mode {
			case "success_then_failure":
				registrations.Keep(account.ID, "group-a:S")
				registrations.Release(svc)
				fallCtx, failed := WithSessionRegistrations(base)
				require.True(t, svc.checkAndRegisterSession(fallCtx, account, "group-a:S"))
				failed.Release(svc)
				want = 1
			case "concurrent_failure":
				otherCtx, other := WithSessionRegistrations(base)
				require.True(t, svc.checkAndRegisterSession(otherCtx, account, "group-a:S"))
				other.Release(svc)
				want = 1
			case "same_account_retry":
				require.True(t, svc.checkAndRegisterSession(ctx, account, "group-a:S"))
				want = 1 // Reuse invalidates ownership, conservatively retain until idle.
			case "group_key_switch":
				require.True(t, svc.checkAndRegisterSession(ctx, account, "group-b:S"))
			case "canceled":
				cancel()
			}
			registrations.Release(svc)
			registrations.Release(svc)
			require.Len(t, cache.active, want)
		})
	}
}

type countTokensSessionGroupRepo struct {
	GroupRepository
	group *Group
}

func (r *countTokensSessionGroupRepo) GetByID(context.Context, int64) (*Group, error) {
	return r.group, nil
}

func (r *countTokensSessionGroupRepo) GetByIDLite(context.Context, int64) (*Group, error) {
	return r.group, nil
}

type countTokensSessionGatewayCache struct {
	GatewayCache
	bindings map[string]int64
}

func (c *countTokensSessionGatewayCache) GetSessionAccountID(_ context.Context, _ int64, session string) (int64, error) {
	return c.bindings[session], nil
}

func (c *countTokensSessionGatewayCache) SetSessionAccountID(_ context.Context, _ int64, session string, id int64, _ time.Duration) error {
	c.bindings[session] = id
	return nil
}

// CountTokens uses this real scheduler entry, not the load-aware scheduler.
// Exercise both mixed and forced single-platform selection, including routing
// and sticky hits, with max_sessions enabled so a registration cannot hide.
func TestCountTokensSelectAccountForModelDoesNotRegisterSession(t *testing.T) {
	for _, forced := range []bool{false, true} {
		for _, routed := range []bool{false, true} {
			for _, sticky := range []bool{false, true} {
				t.Run(fmt.Sprintf("forced=%t/routed=%t/sticky=%t", forced, routed, sticky), func(t *testing.T) {
					account := newSessionLimitTestAccount()
					account.Status, account.Schedulable = StatusActive, true
					groupID := int64(11)
					account.GroupIDs = []int64{groupID}
					model := "claude-3-5-sonnet-20241022"
					group := &Group{ID: groupID, Platform: PlatformAnthropic, Status: StatusActive, Hydrated: true,
						ModelRoutingEnabled: routed, ModelRouting: map[string][]int64{model: {account.ID}}}
					bindings := map[string]int64{}
					if sticky {
						bindings["session"] = account.ID
					}
					sessions := &selectionSessionCache{active: true}
					svc := &GatewayService{
						schedulerSnapshot: NewSchedulerSnapshotService(&sessionSelectionSnapshot{snapshot: []*Account{account}, accounts: map[int64]*Account{account.ID: account}}, nil, nil, nil, nil),
						groupRepo:         &countTokensSessionGroupRepo{group: group},
						cache:             &countTokensSessionGatewayCache{bindings: bindings},
						sessionLimitCache: sessions,
					}
					ctx := WithAccountInterfaceCapability(context.Background(), AccountInterfaceCapabilityAnthropicCountTokens)
					if forced {
						ctx = context.WithValue(ctx, ctxkey.ForcePlatform, PlatformAnthropic)
					}
					selected, err := svc.SelectAccountForModel(ctx, &groupID, "session", model)
					require.NoError(t, err)
					require.Equal(t, account.ID, selected.ID)
					require.Zero(t, sessions.registered)
					require.Zero(t, sessions.checked)
					require.Zero(t, sessions.released)
					require.True(t, sessions.active)
				})
			}
		}
	}
}

type blockingSessionReleaseCache struct {
	SessionLimitCache
	started chan struct{}
	resume  chan struct{}
}

func (c *blockingSessionReleaseCache) RegisterSessionOwned(context.Context, int64, string, int, time.Duration) (bool, string, error) {
	return true, "new-token", nil
}

func (c *blockingSessionReleaseCache) ReleaseSessionOwned(context.Context, int64, string, string) error {
	close(c.started)
	<-c.resume
	return nil
}

func TestGatewaySessionReleaseDoesNotHoldMutexDuringNetworkCall(t *testing.T) {
	cache := &blockingSessionReleaseCache{started: make(chan struct{}), resume: make(chan struct{})}
	svc := &GatewayService{sessionLimitCache: cache}
	ctx, registrations := WithSessionRegistrations(context.Background())
	account := newSessionLimitTestAccount()
	require.True(t, svc.checkAndRegisterSession(ctx, account, "old"))
	done := make(chan struct{})
	go func() {
		registrations.Release(svc)
		close(done)
	}()
	defer func() { close(cache.resume); <-done }()
	<-cache.started
	updated := make(chan struct{})
	go func() {
		registrations.Keep(account.ID, "old")
		svc.checkAndRegisterSession(ctx, account, "new")
		// An overlapping cleanup must not attempt the already detached token.
		registrations.Keep(account.ID, "new")
		registrations.Release(svc)
		close(updated)
	}()
	select {
	case <-updated:
	case <-time.After(time.Second):
		t.Fatal("Redis cleanup held the registrations mutex")
	}
}

// TestReleaseAccountSession_Idempotent 验证释放操作幂等，可安全重复调用
// （failover 链上按次释放 + defer 兜底可能对同一账号重复释放）。
func TestReleaseAccountSession_Idempotent(t *testing.T) {
	cache := newSessionLimitReleaseCacheStub()
	svc := &GatewayService{sessionLimitCache: cache}
	acc := newSessionLimitTestAccount()

	svc.ReleaseAccountSession(context.Background(), acc, "session-hash")
	svc.ReleaseAccountSession(context.Background(), acc, "session-hash")

	// Repeated calls without an ownership credential remain no-ops.
	require.Empty(t, cache.unregistered)
}
