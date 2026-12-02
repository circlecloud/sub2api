//go:build unit

package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

func TestOpenAIOAuthRecoveryQueue_TryEnqueueNonBlockingDedupAndStop(t *testing.T) {
	repo := newOpenAIOAuthRecoveryQueueRepo(openAIOAuthRecoveryQueueTestAccount(42, "rt-42"))
	entered := make(chan struct{})
	release := make(chan struct{})
	repo.getByIDHook = func(ctx context.Context, id int64) {
		if id == 42 {
			select {
			case <-entered:
			default:
				close(entered)
			}
			<-release
		}
	}

	q := NewOpenAIOAuthRecoveryQueue(repo, nil, nil, nil, nil, nil, nil, nil, 1, 1)
	defer q.Stop()

	require.NoError(t, q.TryEnqueueOpenAIOAuthRecovery(42, "test"))
	require.Eventually(t, func() bool { return repo.getByIDCallsFor(42) == 1 }, time.Second, 10*time.Millisecond)

	// 同一 accountID 在处理中时应去重，不阻塞、不 panic。
	require.NoError(t, q.TryEnqueueOpenAIOAuthRecovery(42, "duplicate"))

	// worker 被第一个任务占住，buffer=1；第二个不同账号入队成功，第三个应立即返回 queue full。
	require.NoError(t, q.TryEnqueueOpenAIOAuthRecovery(43, "fill-buffer"))
	start := time.Now()
	err := q.TryEnqueueOpenAIOAuthRecovery(44, "queue-full")
	require.Error(t, err)
	require.Less(t, time.Since(start), 100*time.Millisecond)

	close(release)
	q.Stop()

	require.Equal(t, 1, repo.getByIDCallsFor(42), "duplicate accountID must not enqueue a second task")
	require.Error(t, q.TryEnqueueOpenAIOAuthRecovery(45, "after-stop"))
}

func TestOpenAIOAuthRecoveryQueue_StopZeroValueDoesNotPanic(t *testing.T) {
	var q OpenAIOAuthRecoveryQueue
	require.NotPanics(t, q.Stop)
}

func TestOpenAIOAuthRecoveryQueue_StopReturnsErrorForQueuedDuplicate(t *testing.T) {
	repo := newOpenAIOAuthRecoveryQueueRepo(openAIOAuthRecoveryQueueTestAccount(46, "rt-46"))
	q := NewOpenAIOAuthRecoveryQueue(repo, nil, nil, nil, nil, nil, nil, nil, 1, 1)
	q.queued.Store(int64(46), struct{}{})
	q.Stop()

	require.Error(t, q.TryEnqueueOpenAIOAuthRecovery(46, "after-stop-duplicate"))
}

func TestOpenAIOAuthRecoveryQueue_StopCancelsInFlightTaskContext(t *testing.T) {
	repo := newOpenAIOAuthRecoveryQueueRepo(openAIOAuthRecoveryQueueTestAccount(47, "rt-47"))
	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	defer func() { releaseOnce.Do(func() { close(release) }) }()
	repo.getByIDHook = func(ctx context.Context, id int64) {
		if id != 47 {
			return
		}
		select {
		case <-entered:
		default:
			close(entered)
		}
		select {
		case <-ctx.Done():
		case <-release:
		}
	}

	q := NewOpenAIOAuthRecoveryQueue(repo, nil, nil, nil, nil, nil, nil, nil, 1, 1)
	require.NoError(t, q.TryEnqueueOpenAIOAuthRecovery(47, "stop-cancel"))
	require.Eventually(t, func() bool { return repo.getByIDCallsFor(47) == 1 }, time.Second, 10*time.Millisecond)

	done := make(chan struct{})
	go func() {
		q.Stop()
		close(done)
	}()

	require.Eventually(t, func() bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	}, time.Second, 10*time.Millisecond, "Stop must cancel in-flight recovery task context")
}

func TestOpenAIOAuthRecoveryQueue_MissingRefreshAPIRepoKeepsTempWithoutPanic(t *testing.T) {
	account := openAIOAuthRecoveryQueueTestAccount(48, "rt-48")
	repo := newOpenAIOAuthRecoveryQueueRepo(account)
	q := NewOpenAIOAuthRecoveryQueue(repo, &OAuthRefreshAPI{}, &openAIOAuthRecoveryQueueRefresher{}, nil, nil, nil, nil, nil, 1, 1)
	defer q.Stop()

	require.NotPanics(t, func() {
		err := q.process(context.Background(), openAIOAuthRecoveryTask{accountID: 48, trigger: "missing-refresh-repo"})
		require.NoError(t, err)
	})
	require.Equal(t, 1, repo.setTempCallsFor(48))
	require.Equal(t, 0, repo.setErrorCallsFor(48))
	require.Equal(t, 0, repo.clearTempCallsFor(48))
}

func TestOpenAIOAuthRecoveryQueue_RefreshTokenSuccessSkipsReauthorizeAndClearsRuntimeState(t *testing.T) {
	account := openAIOAuthRecoveryQueueTestAccount(100, "old-rt")
	account.Status = StatusError
	account.ErrorMessage = "old error"
	repo := newOpenAIOAuthRecoveryQueueRepo(account)
	cache := &openAIOAuthRecoveryQueueTokenCache{lockResult: true}
	refreshAPI := NewOAuthRefreshAPI(repo, cache, time.Second)
	refresher := &openAIOAuthRecoveryQueueRefresher{
		credentials: map[string]any{
			"access_token":  "new-at",
			"refresh_token": "new-rt",
			"expires_at":    time.Now().Add(time.Hour).Unix(),
		},
	}
	reauthorizer := &openAIOAuthRecoveryQueueReauthorizer{}
	invalidator := &openAIOAuthRecoveryQueueInvalidator{}
	schedulerCache := &openAIOAuthRecoveryQueueSchedulerCache{}
	tempCache := &openAIOAuthRecoveryQueueTempCache{}
	blocker := &openAIOAuthRecoveryQueueRuntimeBlocker{}

	q := NewOpenAIOAuthRecoveryQueue(repo, refreshAPI, refresher, reauthorizer, invalidator, schedulerCache, tempCache, blocker, 1, 4)
	defer q.Stop()
	require.NoError(t, q.TryEnqueueOpenAIOAuthRecovery(100, "invalid_grant"))

	requireOpenAIOAuthRecoveryQueueTaskDone(t, q, 100)

	require.Equal(t, 1, repo.clearTempCallsFor(100))
	require.Equal(t, 1, refresher.callCount())
	require.Equal(t, 0, reauthorizer.callCount())
	require.Equal(t, 1, repo.clearErrorCallsFor(100))
	require.Equal(t, 2, invalidator.callsFor(100))
	require.Equal(t, []int64{100}, tempCache.deletedIDs())
	require.Equal(t, []int64{100}, blocker.clearedIDs())
	require.Equal(t, []int64{100}, schedulerCache.setIDs())
	require.Equal(t, "new-at", repo.account(100).GetCredential("access_token"))
}

func TestOpenAIOAuthRecoveryQueue_LockHeldRetriesThenRefreshesAndClearsTemp(t *testing.T) {
	account := openAIOAuthRecoveryQueueTestAccount(105, "rt-105")
	repo := newOpenAIOAuthRecoveryQueueRepo(account)
	cache := &openAIOAuthRecoveryQueueTokenCache{lockResults: []bool{false, true}}
	refreshAPI := NewOAuthRefreshAPI(repo, cache, time.Second)
	refresher := &openAIOAuthRecoveryQueueRefresher{
		credentials: map[string]any{
			"access_token":  "new-at",
			"refresh_token": "new-rt",
			"expires_at":    time.Now().Add(time.Hour).Unix(),
		},
	}
	reauthorizer := &openAIOAuthRecoveryQueueReauthorizer{}

	q := NewOpenAIOAuthRecoveryQueue(repo, refreshAPI, refresher, reauthorizer, nil, nil, nil, nil, 1, 4)
	q.lockRetryBackoff = time.Millisecond
	defer q.Stop()
	require.NoError(t, q.TryEnqueueOpenAIOAuthRecovery(105, "lock-held"))

	requireOpenAIOAuthRecoveryQueueTaskDone(t, q, 105)

	require.Equal(t, 1, refresher.callCount())
	require.Equal(t, 1, repo.clearTempCallsFor(105))
	require.Equal(t, 0, reauthorizer.callCount())
	require.Equal(t, 0, repo.setErrorCallsFor(105))
}

func TestOpenAIOAuthRecoveryQueue_InvalidGrantFallsBackToOAuthWithZeroMailbox(t *testing.T) {
	account := openAIOAuthRecoveryQueueTestAccount(101, "bad-rt")
	repo := newOpenAIOAuthRecoveryQueueRepo(account)
	cache := &openAIOAuthRecoveryQueueTokenCache{lockResult: true}
	refreshAPI := NewOAuthRefreshAPI(repo, cache, time.Second)
	refresher := &openAIOAuthRecoveryQueueRefresher{err: errors.New("invalid_grant: token revoked")}
	var input OpenAILoginReauthorizeOAuthInput
	reauthorizer := openAIOAuthRecoveryReauthorizeFunc(func(ctx context.Context, reauthInput OpenAILoginReauthorizeOAuthInput) (*Account, error) {
		input = reauthInput
		previous := repo.account(101)
		updated := cloneOpenAIOAuthRecoveryQueueAccount(previous)
		updated.Credentials["access_token"] = "reauth-at"
		updated.Credentials["refresh_token"] = "new-rt"
		ApplyOpenAIOAuthAuthorizationRecovery(previous, updated)
		return updated, repo.Update(ctx, updated)
	})
	invalidator := &openAIOAuthRecoveryQueueInvalidator{}
	schedulerCache := &openAIOAuthRecoveryQueueSchedulerCache{}
	tempCache := &openAIOAuthRecoveryQueueTempCache{}
	blocker := &openAIOAuthRecoveryQueueRuntimeBlocker{}
	q := NewOpenAIOAuthRecoveryQueue(repo, refreshAPI, refresher, reauthorizer, invalidator, schedulerCache, tempCache, blocker, 1, 4)
	defer q.Stop()
	require.NoError(t, q.process(context.Background(), openAIOAuthRecoveryTask{accountID: 101, trigger: "invalid_grant"}))

	require.Equal(t, int64(101), input.AccountID)
	require.Equal(t, int64(0), input.MailboxID)
	require.Equal(t, int64(7), input.MailProviderID)
	require.Equal(t, "user101@example.com", input.Email)
	require.Zero(t, repo.clearTempCallsFor(101))
	require.Nil(t, repo.account(101).TempUnschedulableUntil)
	require.Equal(t, "reauth-at", repo.account(101).GetCredential("access_token"))
	require.Equal(t, 2, invalidator.callsFor(101))
	require.Equal(t, []int64{101}, tempCache.deletedIDs())
	require.Equal(t, []int64{101}, blocker.clearedIDs())
	require.Equal(t, []int64{101}, schedulerCache.setIDs())
}

func TestOpenAIOAuthRecoveryQueue_ReauthorizationPublishesNewIndependentState(t *testing.T) {
	account := openAIOAuthRecoveryQueueTestAccount(121, "")
	repo := newOpenAIOAuthRecoveryQueueRepo(account)
	reauthorizer := openAIOAuthRecoveryReauthorizeFunc(func(ctx context.Context, input OpenAILoginReauthorizeOAuthInput) (*Account, error) {
		previous := repo.account(input.AccountID)
		authorized := cloneOpenAIOAuthRecoveryQueueAccount(previous)
		authorized.Credentials["access_token"] = "reauth-at"
		ApplyOpenAIOAuthAuthorizationRecovery(previous, authorized)
		require.NoError(t, repo.Update(ctx, authorized))
		latest := cloneOpenAIOAuthRecoveryQueueAccount(authorized)
		latest.Status = StatusError
		latest.Schedulable = false
		latest.ErrorMessage = "independent workspace restriction"
		until := time.Now().Add(time.Hour)
		latest.TempUnschedulableUntil = &until
		latest.TempUnschedulableReason = "a new independent scheduling pause"
		return authorized, repo.Update(ctx, latest)
	})
	invalidator := &openAIOAuthRecoveryQueueInvalidator{}
	schedulerCache := &openAIOAuthRecoveryQueueSchedulerCache{}
	tempCache := &openAIOAuthRecoveryQueueTempCache{}
	blocker := &openAIOAuthRecoveryQueueRuntimeBlocker{}
	q := NewOpenAIOAuthRecoveryQueue(repo, nil, nil, reauthorizer, invalidator, schedulerCache, tempCache, blocker, 1, 4)
	defer q.Stop()
	require.NoError(t, q.process(context.Background(), openAIOAuthRecoveryTask{accountID: account.ID, trigger: "oauth_401"}))

	require.Zero(t, repo.clearTempCallsFor(account.ID))
	require.Zero(t, repo.clearErrorCallsFor(account.ID))
	require.Empty(t, tempCache.deletedIDs())
	require.Empty(t, blocker.clearedIDs())
	require.Equal(t, 2, invalidator.callsFor(account.ID))
	require.Equal(t, []int64{account.ID}, schedulerCache.setIDs())
	latest := repo.account(account.ID)
	require.Equal(t, "reauth-at", latest.GetCredential("access_token"))
	require.Equal(t, StatusError, latest.Status)
	require.Equal(t, "independent workspace restriction", latest.ErrorMessage)
	require.Equal(t, "a new independent scheduling pause", latest.TempUnschedulableReason)
	require.Equal(t, []*Account{latest}, schedulerCache.accounts)
}

func TestOpenAIOAuthRecoveryQueue_ManualChallengeSetsErrorWithRefreshAndReauthDetails(t *testing.T) {
	account := openAIOAuthRecoveryQueueTestAccount(102, "bad-rt")
	account.ErrorMessage = "previous error"
	repo := newOpenAIOAuthRecoveryQueueRepo(account)
	cache := &openAIOAuthRecoveryQueueTokenCache{lockResult: true}
	refreshAPI := NewOAuthRefreshAPI(repo, cache, time.Second)
	refreshErr := errors.New("invalid_grant: token revoked")
	refresher := &openAIOAuthRecoveryQueueRefresher{err: refreshErr}
	reauthErr := infraerrors.New(http.StatusConflict, OpenAILoginToOAuthPhoneVerificationRequiredReason, "phone required").WithMetadata(map[string]string{
		"page_type":    "add_phone",
		"upstream_url": "https://auth.openai.com/add-phone",
	})
	reauthorizer := &openAIOAuthRecoveryQueueReauthorizer{err: reauthErr}

	q := NewOpenAIOAuthRecoveryQueue(repo, refreshAPI, refresher, reauthorizer, nil, nil, nil, nil, 1, 4)
	defer q.Stop()
	require.NoError(t, q.TryEnqueueOpenAIOAuthRecovery(102, "invalid_grant"))

	require.Eventually(t, func() bool { return repo.setErrorCallsFor(102) == 1 }, time.Second, 10*time.Millisecond)
	msg := repo.account(102).ErrorMessage
	require.Contains(t, msg, "previous error")
	require.Contains(t, msg, "invalid_grant")
	require.Contains(t, msg, "reason=OPENAI_LOGIN_TO_OAUTH_PHONE_VERIFICATION_REQUIRED")
	require.Contains(t, msg, "page_type=add_phone")
	require.Contains(t, msg, "upstream_url=https://auth.openai.com/add-phone")
}

func TestOpenAIOAuthRecoveryQueue_EmailFallbackUnavailablePreservesOriginalError(t *testing.T) {
	cases := []struct {
		name    string
		account *Account
	}{
		{
			name: "missing email recovery input",
			account: &Account{
				ID:           106,
				Platform:     PlatformOpenAI,
				Type:         AccountTypeOAuth,
				Status:       StatusError,
				ErrorMessage: "original refresh failure",
				Credentials: map[string]any{
					"access_token": "old-at",
				},
			},
		},
		{
			name: "missing email reauthorizer",
			account: &Account{
				ID:           107,
				Platform:     PlatformOpenAI,
				Type:         AccountTypeOAuth,
				Status:       StatusError,
				ErrorMessage: "original refresh failure",
				Credentials: map[string]any{
					"access_token":     "old-at",
					"email":            "user107@example.com",
					"mail_provider_id": int64(7),
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newOpenAIOAuthRecoveryQueueRepo(tc.account)
			q := NewOpenAIOAuthRecoveryQueue(repo, nil, nil, nil, nil, nil, nil, nil, 1, 4)
			defer q.Stop()

			require.NoError(t, q.process(context.Background(), openAIOAuthRecoveryTask{accountID: tc.account.ID, trigger: "unavailable-email-fallback"}))

			require.Equal(t, 0, repo.setErrorCallsFor(tc.account.ID))
			require.Equal(t, 1, repo.setTempCallsFor(tc.account.ID))
			updated := repo.account(tc.account.ID)
			require.Equal(t, StatusError, updated.Status)
			require.Equal(t, "original refresh failure", updated.ErrorMessage)
		})
	}
}

func TestOpenAIOAuthRecoveryQueue_TemporaryRefreshAndMailErrorsKeepTempWithoutSetError(t *testing.T) {
	cases := []struct {
		name       string
		account    *Account
		refreshErr error
		reauthErr  error
		wantReauth bool
	}{
		{
			name:       "refresh network error",
			account:    openAIOAuthRecoveryQueueTestAccount(103, "rt"),
			refreshErr: errors.New("dial tcp timeout"),
		},
		{
			name:       "mail temporary error",
			account:    openAIOAuthRecoveryQueueTestAccount(104, ""),
			reauthErr:  errors.New("mail provider temporary unavailable"),
			wantReauth: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newOpenAIOAuthRecoveryQueueRepo(tc.account)
			cache := &openAIOAuthRecoveryQueueTokenCache{lockResult: true}
			refreshAPI := NewOAuthRefreshAPI(repo, cache, time.Second)
			refresher := &openAIOAuthRecoveryQueueRefresher{err: tc.refreshErr}
			reauthorizer := &openAIOAuthRecoveryQueueReauthorizer{err: tc.reauthErr}

			q := NewOpenAIOAuthRecoveryQueue(repo, refreshAPI, refresher, reauthorizer, nil, nil, nil, nil, 1, 4)
			defer q.Stop()
			require.NoError(t, q.TryEnqueueOpenAIOAuthRecovery(tc.account.ID, "temporary"))

			require.Eventually(t, func() bool {
				if tc.wantReauth {
					return reauthorizer.callCount() == 1
				}
				return refresher.callCount() == 1
			}, time.Second, 10*time.Millisecond)

			requireOpenAIOAuthRecoveryQueueTaskDone(t, q, tc.account.ID)

			require.Equal(t, 0, repo.setErrorCallsFor(tc.account.ID))
			require.Equal(t, 0, repo.clearTempCallsFor(tc.account.ID))
			require.Equal(t, 1, repo.setTempCallsFor(tc.account.ID))
		})
	}
}

type openAIOAuthRecoveryReauthorizeFunc func(context.Context, OpenAILoginReauthorizeOAuthInput) (*Account, error)

func (f openAIOAuthRecoveryReauthorizeFunc) ReauthorizeOAuthFromEmailOTP(ctx context.Context, input OpenAILoginReauthorizeOAuthInput) (*Account, error) {
	return f(ctx, input)
}

func TestOpenAIOAuthRecoveryQueuePasswordTOTPRetainsLifecycle(t *testing.T) {
	for _, scenario := range []string{"no_refresh", "refresh_success", "invalid_grant", "permanent_refresh", "refresh_network", "wrong_password", "manual_totp", "manual_email", "extra_verification", "rate_limited", "network"} {
		t.Run(scenario, func(t *testing.T) {
			account := openAIOAuthRecoveryQueueTestAccount(811, "")
			delete(account.Credentials, "mail_provider_id")
			account.Credentials["login_method"] = OpenAILoginMethodPasswordTOTP
			account.Credentials["password"] = "  fixture!$  "
			account.Credentials["totp_secret"] = "JBSWY3DPEHPK3PXP"
			account.Credentials["chatgpt_account_id"] = "original-workspace"
			refresher := &openAIOAuthRecoveryQueueRefresher{credentials: map[string]any{"access_token": "refreshed"}}
			if scenario == "refresh_success" || scenario == "invalid_grant" || scenario == "permanent_refresh" || scenario == "refresh_network" {
				account.Credentials["refresh_token"] = "old-rt"
				switch scenario {
				case "invalid_grant":
					refresher.err = errors.New("invalid_grant")
				case "permanent_refresh":
					refresher.err = errors.New("account_deactivated")
				case "refresh_network":
					refresher.err = errors.New("dial tcp timeout")
				}
			}
			repo := newOpenAIOAuthRecoveryQueueRepo(account)
			calls := 0
			reauthorizer := openAIOAuthRecoveryReauthorizeFunc(func(ctx context.Context, input OpenAILoginReauthorizeOAuthInput) (*Account, error) {
				calls++
				workspace, unattended := openAILoginUnattendedWorkspace(ctx)
				require.True(t, unattended)
				require.Equal(t, "original-workspace", workspace)
				require.Equal(t, OpenAILoginMethodPasswordTOTP, input.LoginMethod)
				require.Equal(t, "auto", input.TOTPMode)
				require.Equal(t, account.GetCredential("password"), input.Password.Password)
				require.Zero(t, input.MailProviderID)
				svc := &OpenAILoginToOAuthService{}
				switch scenario {
				case "wrong_password":
					return nil, infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_PASSWORD_REJECTED", "password verification rejected")
				case "manual_totp":
					_, err := svc.WaitForOpenAITOTP(ctx)
					return nil, err
				case "manual_email":
					_, err := svc.WaitForOpenAIEmailOTP(ctx)
					return nil, err
				case "extra_verification":
					return nil, infraerrors.New(http.StatusConflict, "OPENAI_LOGIN_MFA_UNSUPPORTED", "verification required")
				case "rate_limited":
					return nil, infraerrors.New(http.StatusTooManyRequests, "OPENAI_LOGIN_RATE_LIMITED", "rate limited")
				case "network":
					return nil, errors.New("dial tcp timeout")
				}
				previous := repo.account(account.ID)
				updated := cloneOpenAIOAuthRecoveryQueueAccount(previous)
				ApplyOpenAIOAuthAuthorizationRecovery(previous, updated)
				return updated, repo.Update(ctx, updated)
			})
			refreshAPI := NewOAuthRefreshAPI(repo, &openAIOAuthRecoveryQueueTokenCache{lockResult: true}, time.Second)
			q := NewOpenAIOAuthRecoveryQueue(repo, refreshAPI, refresher, reauthorizer, nil, nil, nil, nil, 1, 4)
			defer q.Stop()
			ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
			defer cancel()
			require.NoError(t, q.process(ctx, openAIOAuthRecoveryTask{accountID: account.ID, trigger: "oauth_401"}))
			require.NoError(t, ctx.Err())
			wantCalls := 1
			if scenario == "refresh_success" || scenario == "permanent_refresh" || scenario == "refresh_network" {
				wantCalls = 0
			}
			require.Equal(t, wantCalls, calls)
			manual := scenario == "wrong_password" || scenario == "manual_totp" || scenario == "manual_email" || scenario == "extra_verification"
			if manual {
				require.Equal(t, 1, repo.setErrorCallsFor(account.ID))
				require.NotContains(t, repo.account(account.ID).ErrorMessage, "fixture!$")
				require.NotContains(t, repo.account(account.ID).ErrorMessage, account.GetCredential("totp_secret"))
			} else {
				require.Zero(t, repo.setErrorCallsFor(account.ID))
			}
			if scenario == "refresh_success" {
				require.Equal(t, 1, repo.clearTempCallsFor(account.ID))
			} else {
				require.Zero(t, repo.clearTempCallsFor(account.ID))
			}
			switch scenario {
			case "no_refresh", "invalid_grant", "refresh_success":
				require.Nil(t, repo.account(account.ID).TempUnschedulableUntil)
			default:
				require.NotNil(t, repo.account(account.ID).TempUnschedulableUntil)
			}
		})
	}
}

func TestOpenAIOAuthRecoveryQueueMissingPasswordCredentialsRequireManual(t *testing.T) {
	for _, missing := range []string{"password", "totp_secret"} {
		t.Run(missing, func(t *testing.T) {
			account := openAIOAuthRecoveryQueueTestAccount(812, "invalid-refresh")
			account.Credentials["login_method"] = OpenAILoginMethodPasswordTOTP
			account.Credentials["password"] = "fixture-password"
			account.Credentials["totp_secret"] = "JBSWY3DPEHPK3PXP"
			delete(account.Credentials, missing)
			repo := newOpenAIOAuthRecoveryQueueRepo(account)
			refreshAPI := NewOAuthRefreshAPI(repo, &openAIOAuthRecoveryQueueTokenCache{lockResult: true}, time.Second)
			reauthorizer := &openAIOAuthRecoveryQueueReauthorizer{}
			q := NewOpenAIOAuthRecoveryQueue(repo, refreshAPI, &openAIOAuthRecoveryQueueRefresher{err: errors.New("invalid_grant")}, reauthorizer, nil, nil, nil, nil, 1, 4)
			defer q.Stop()
			require.NoError(t, q.process(context.Background(), openAIOAuthRecoveryTask{accountID: account.ID, trigger: "oauth_401"}))
			require.Zero(t, reauthorizer.callCount())
			require.Equal(t, 1, repo.setErrorCallsFor(account.ID))
			require.Contains(t, repo.account(account.ID).ErrorMessage, OpenAILoginManualRequiredReason)
			require.Equal(t, "old-at", repo.account(account.ID).GetCredential("access_token"))
		})
	}
}

func openAIOAuthRecoveryQueueTestAccount(id int64, refreshToken string) *Account {
	return &Account{
		ID:          id,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{
			"access_token":     "old-at",
			"refresh_token":    refreshToken,
			"email":            fmt.Sprintf("user%d@example.com", id),
			"mail_provider_id": int64(7),
		},
	}
}

type openAIOAuthRecoveryQueueRepo struct {
	AccountRepository

	mu          sync.Mutex
	accounts    map[int64]*Account
	getCalls    map[int64]int
	setTemp     map[int64]int
	clearTemp   map[int64]int
	setError    map[int64]int
	clearError  map[int64]int
	updateCreds map[int64]int
	getByIDHook func(ctx context.Context, id int64)
}

func newOpenAIOAuthRecoveryQueueRepo(accounts ...*Account) *openAIOAuthRecoveryQueueRepo {
	r := &openAIOAuthRecoveryQueueRepo{
		accounts:    map[int64]*Account{},
		getCalls:    map[int64]int{},
		setTemp:     map[int64]int{},
		clearTemp:   map[int64]int{},
		setError:    map[int64]int{},
		clearError:  map[int64]int{},
		updateCreds: map[int64]int{},
	}
	for _, account := range accounts {
		r.accounts[account.ID] = cloneOpenAIOAuthRecoveryQueueAccount(account)
	}
	return r
}

func (r *openAIOAuthRecoveryQueueRepo) GetByID(ctx context.Context, id int64) (*Account, error) {
	r.mu.Lock()
	r.getCalls[id]++
	hook := r.getByIDHook
	account := cloneOpenAIOAuthRecoveryQueueAccount(r.accounts[id])
	r.mu.Unlock()
	if hook != nil {
		hook(ctx, id)
	}
	return account, nil
}

func (r *openAIOAuthRecoveryQueueRepo) SetTempUnschedulable(_ context.Context, id int64, until time.Time, reason string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.setTemp[id]++
	if account := r.accounts[id]; account != nil {
		account.TempUnschedulableUntil = &until
		account.TempUnschedulableReason = reason
	}
	return nil
}

func (r *openAIOAuthRecoveryQueueRepo) ClearTempUnschedulable(_ context.Context, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.clearTemp[id]++
	if account := r.accounts[id]; account != nil {
		account.TempUnschedulableUntil = nil
		account.TempUnschedulableReason = ""
	}
	return nil
}

func (r *openAIOAuthRecoveryQueueRepo) SetError(_ context.Context, id int64, errorMsg string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.setError[id]++
	if account := r.accounts[id]; account != nil {
		account.Status = StatusError
		account.ErrorMessage = errorMsg
	}
	return nil
}

func (r *openAIOAuthRecoveryQueueRepo) ClearError(_ context.Context, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.clearError[id]++
	if account := r.accounts[id]; account != nil {
		account.Status = StatusActive
		account.ErrorMessage = ""
	}
	return nil
}

func (r *openAIOAuthRecoveryQueueRepo) Update(_ context.Context, account *Account) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.accounts[account.ID] = cloneOpenAIOAuthRecoveryQueueAccount(account)
	return nil
}

func (r *openAIOAuthRecoveryQueueRepo) UpdateCredentials(_ context.Context, id int64, credentials map[string]any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.updateCreds[id]++
	if r.accounts[id] == nil {
		r.accounts[id] = &Account{ID: id}
	}
	r.accounts[id].Credentials = shallowCopyMap(credentials)
	return nil
}

func (r *openAIOAuthRecoveryQueueRepo) account(id int64) *Account {
	r.mu.Lock()
	defer r.mu.Unlock()
	return cloneOpenAIOAuthRecoveryQueueAccount(r.accounts[id])
}

func (r *openAIOAuthRecoveryQueueRepo) getByIDCallsFor(id int64) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.getCalls[id]
}

func (r *openAIOAuthRecoveryQueueRepo) setTempCallsFor(id int64) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.setTemp[id]
}

func (r *openAIOAuthRecoveryQueueRepo) clearTempCallsFor(id int64) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.clearTemp[id]
}

func (r *openAIOAuthRecoveryQueueRepo) setErrorCallsFor(id int64) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.setError[id]
}

func (r *openAIOAuthRecoveryQueueRepo) clearErrorCallsFor(id int64) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.clearError[id]
}

type openAIOAuthRecoveryQueueRefresher struct {
	mu          sync.Mutex
	calls       int
	credentials map[string]any
	err         error
}

func (r *openAIOAuthRecoveryQueueRefresher) CanRefresh(account *Account) bool { return true }
func (r *openAIOAuthRecoveryQueueRefresher) NeedsRefresh(account *Account, refreshWindow time.Duration) bool {
	return true
}
func (r *openAIOAuthRecoveryQueueRefresher) Refresh(ctx context.Context, account *Account) (map[string]any, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	if r.err != nil {
		return nil, r.err
	}
	return shallowCopyMap(r.credentials), nil
}
func (r *openAIOAuthRecoveryQueueRefresher) CacheKey(account *Account) string {
	return fmt.Sprintf("openai:test:%d", account.ID)
}
func (r *openAIOAuthRecoveryQueueRefresher) callCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

type openAIOAuthRecoveryQueueTokenCache struct {
	mu          sync.Mutex
	lockResult  bool
	lockResults []bool
}

func (c *openAIOAuthRecoveryQueueTokenCache) GetAccessToken(context.Context, string) (string, error) {
	return "", nil
}
func (c *openAIOAuthRecoveryQueueTokenCache) SetAccessToken(context.Context, string, string, time.Duration) error {
	return nil
}
func (c *openAIOAuthRecoveryQueueTokenCache) DeleteAccessToken(context.Context, string) error {
	return nil
}
func (c *openAIOAuthRecoveryQueueTokenCache) AcquireRefreshLock(context.Context, string, time.Duration) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.lockResults) > 0 {
		result := c.lockResults[0]
		c.lockResults = c.lockResults[1:]
		return result, nil
	}
	return c.lockResult, nil
}
func (c *openAIOAuthRecoveryQueueTokenCache) ReleaseRefreshLock(context.Context, string) error {
	return nil
}

type openAIOAuthRecoveryQueueReauthorizer struct {
	mu      sync.Mutex
	calls   int
	inputs  []OpenAILoginReauthorizeOAuthInput
	account *Account
	err     error
}

func (r *openAIOAuthRecoveryQueueReauthorizer) ReauthorizeOAuthFromEmailOTP(ctx context.Context, input OpenAILoginReauthorizeOAuthInput) (*Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	r.inputs = append(r.inputs, input)
	if r.err != nil {
		return nil, r.err
	}
	return cloneOpenAIOAuthRecoveryQueueAccount(r.account), nil
}
func (r *openAIOAuthRecoveryQueueReauthorizer) callCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}
func (r *openAIOAuthRecoveryQueueReauthorizer) inputAt(index int) OpenAILoginReauthorizeOAuthInput {
	r.mu.Lock()
	defer r.mu.Unlock()
	if index < 0 || index >= len(r.inputs) {
		return OpenAILoginReauthorizeOAuthInput{}
	}
	return r.inputs[index]
}

type openAIOAuthRecoveryQueueInvalidator struct {
	mu       sync.Mutex
	accounts []*Account
}

func (i *openAIOAuthRecoveryQueueInvalidator) InvalidateToken(ctx context.Context, account *Account) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.accounts = append(i.accounts, cloneOpenAIOAuthRecoveryQueueAccount(account))
	return nil
}

func (i *openAIOAuthRecoveryQueueInvalidator) callsFor(accountID int64) int {
	i.mu.Lock()
	defer i.mu.Unlock()
	calls := 0
	for _, account := range i.accounts {
		if account != nil && account.ID == accountID {
			calls++
		}
	}
	return calls
}

type openAIOAuthRecoveryQueueSchedulerCache struct {
	SchedulerCache
	mu       sync.Mutex
	accounts []*Account
}

func (c *openAIOAuthRecoveryQueueSchedulerCache) SetAccount(ctx context.Context, account *Account) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.accounts = append(c.accounts, cloneOpenAIOAuthRecoveryQueueAccount(account))
	return nil
}

func (c *openAIOAuthRecoveryQueueSchedulerCache) setIDs() []int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	ids := make([]int64, 0, len(c.accounts))
	for _, account := range c.accounts {
		ids = append(ids, account.ID)
	}
	return ids
}

type openAIOAuthRecoveryQueueTempCache struct {
	mu      sync.Mutex
	deleted []int64
}

func (c *openAIOAuthRecoveryQueueTempCache) SetTempUnsched(ctx context.Context, accountID int64, state *TempUnschedState) error {
	return nil
}
func (c *openAIOAuthRecoveryQueueTempCache) GetTempUnsched(ctx context.Context, accountID int64) (*TempUnschedState, error) {
	return nil, nil
}
func (c *openAIOAuthRecoveryQueueTempCache) DeleteTempUnsched(ctx context.Context, accountID int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deleted = append(c.deleted, accountID)
	return nil
}
func (c *openAIOAuthRecoveryQueueTempCache) deletedIDs() []int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]int64(nil), c.deleted...)
}

type openAIOAuthRecoveryQueueRuntimeBlocker struct {
	mu      sync.Mutex
	blocked []int64
	cleared []int64
}

func (b *openAIOAuthRecoveryQueueRuntimeBlocker) BlockAccountScheduling(account *Account, until time.Time, reason string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.blocked = append(b.blocked, account.ID)
}
func (b *openAIOAuthRecoveryQueueRuntimeBlocker) ClearAccountSchedulingBlock(accountID int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.cleared = append(b.cleared, accountID)
}
func (b *openAIOAuthRecoveryQueueRuntimeBlocker) clearedIDs() []int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]int64(nil), b.cleared...)
}

func cloneOpenAIOAuthRecoveryQueueAccount(account *Account) *Account {
	if account == nil {
		return nil
	}
	cloned := *account
	cloned.Credentials = shallowCopyMap(account.Credentials)
	if account.Extra != nil {
		cloned.Extra = make(map[string]any, len(account.Extra))
		for k, v := range account.Extra {
			cloned.Extra[k] = v
		}
	}
	return &cloned
}

func requireOpenAIOAuthRecoveryQueueTaskDone(t *testing.T, q *OpenAIOAuthRecoveryQueue, accountID int64) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, ok := q.queued.Load(accountID)
		return !ok
	}, time.Second, 10*time.Millisecond)
}

func requireOpenAIOAuthRecoveryQueueErrorContains(t *testing.T, err error, parts ...string) {
	t.Helper()
	require.Error(t, err)
	for _, part := range parts {
		require.True(t, strings.Contains(err.Error(), part), "expected %q to contain %q", err.Error(), part)
	}
}
