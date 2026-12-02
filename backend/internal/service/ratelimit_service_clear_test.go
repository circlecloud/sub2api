//go:build unit

package service

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type rateLimitClearRepoStub struct {
	mockAccountRepoForGemini
	getByIDAccount            *Account
	getByIDErr                error
	getByIDCalls              int
	clearErrorCalls           int
	clearRateLimitCalls       int
	clearAntigravityCalls     int
	clearModelRateLimitCalls  int
	clearTransientModelCalls  int
	clearTempUnschedCalls     int
	clearErrorErr             error
	clearRateLimitErr         error
	clearAntigravityErr       error
	clearModelRateLimitErr    error
	clearTempUnschedulableErr error
}

func (r *rateLimitClearRepoStub) GetByID(ctx context.Context, id int64) (*Account, error) {
	r.getByIDCalls++
	if r.getByIDErr != nil {
		return nil, r.getByIDErr
	}
	return r.getByIDAccount, nil
}

func (r *rateLimitClearRepoStub) ClearError(ctx context.Context, id int64) error {
	r.clearErrorCalls++
	return r.clearErrorErr
}

func (r *rateLimitClearRepoStub) ClearRateLimit(ctx context.Context, id int64) error {
	r.clearRateLimitCalls++
	return r.clearRateLimitErr
}

func (r *rateLimitClearRepoStub) ClearAntigravityQuotaScopes(ctx context.Context, id int64) error {
	r.clearAntigravityCalls++
	return r.clearAntigravityErr
}

func (r *rateLimitClearRepoStub) ClearModelRateLimits(ctx context.Context, id int64) error {
	r.clearModelRateLimitCalls++
	if r.clearModelRateLimitErr == nil && r.getByIDAccount != nil {
		delete(r.getByIDAccount.Extra, modelRateLimitsKey)
	}
	return r.clearModelRateLimitErr
}

func (r *rateLimitClearRepoStub) ClearModelRateLimitsExceptIntelligence(ctx context.Context, id int64) error {
	r.clearTransientModelCalls++
	if r.clearModelRateLimitErr == nil && r.getByIDAccount != nil {
		limits, _ := r.getByIDAccount.Extra[modelRateLimitsKey].(map[string]any)
		for scope := range limits {
			if !IsIntelligenceCooldownScope(scope) {
				delete(limits, scope)
			}
		}
	}
	return r.clearModelRateLimitErr
}

func (r *rateLimitClearRepoStub) ClearModelRateLimit(ctx context.Context, id int64, scope string) error {
	return nil
}

func (r *rateLimitClearRepoStub) ClearTempUnschedulable(ctx context.Context, id int64) error {
	r.clearTempUnschedCalls++
	return r.clearTempUnschedulableErr
}

type tempUnschedCacheRecorder struct {
	deletedIDs []int64
	deleteErr  error
}

type recoverTokenInvalidatorStub struct {
	accounts []*Account
	err      error
}

func (c *tempUnschedCacheRecorder) SetTempUnsched(ctx context.Context, accountID int64, state *TempUnschedState) error {
	return nil
}

func (c *tempUnschedCacheRecorder) GetTempUnsched(ctx context.Context, accountID int64) (*TempUnschedState, error) {
	return nil, nil
}

func (c *tempUnschedCacheRecorder) DeleteTempUnsched(ctx context.Context, accountID int64) error {
	c.deletedIDs = append(c.deletedIDs, accountID)
	return c.deleteErr
}

func (s *recoverTokenInvalidatorStub) InvalidateToken(ctx context.Context, account *Account) error {
	s.accounts = append(s.accounts, account)
	return s.err
}

func TestRateLimitService_ClearTempUnschedulable_ClearsAccountModelCacheAndRuntime(t *testing.T) {
	repo := &rateLimitClearRepoStub{}
	cache := &tempUnschedCacheRecorder{}
	blocker := &runtimeBlockRecorder{}
	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, cache)
	svc.SetAccountRuntimeBlocker(blocker)

	err := svc.ClearTempUnschedulable(context.Background(), 41)
	require.NoError(t, err)

	require.Equal(t, 1, repo.clearTempUnschedCalls)
	require.Equal(t, 1, repo.clearModelRateLimitCalls)
	require.Equal(t, []int64{41}, cache.deletedIDs)
	require.Equal(t, []int64{41}, blocker.clearedIDs)
}

func TestRateLimitService_ClearTempUnschedulable_ModelClearFailurePropagatesAfterSafeCleanup(t *testing.T) {
	modelClearErr := errors.New("clear model rate limits failed")
	repo := &rateLimitClearRepoStub{clearModelRateLimitErr: modelClearErr}
	cache := &tempUnschedCacheRecorder{}
	blocker := &runtimeBlockRecorder{}
	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, cache)
	svc.SetAccountRuntimeBlocker(blocker)

	err := svc.ClearTempUnschedulable(context.Background(), 42)
	require.ErrorIs(t, err, modelClearErr)

	require.Equal(t, 1, repo.clearTempUnschedCalls)
	require.Equal(t, 1, repo.clearModelRateLimitCalls)
	require.Equal(t, []int64{42}, cache.deletedIDs)
	require.Equal(t, []int64{42}, blocker.clearedIDs)
}

func TestRateLimitService_ClearRateLimit_AlsoClearsTempUnschedulable(t *testing.T) {
	repo := &rateLimitClearRepoStub{}
	cache := &tempUnschedCacheRecorder{}
	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, cache)

	err := svc.ClearRateLimit(context.Background(), 42)
	require.NoError(t, err)

	require.Equal(t, 1, repo.clearRateLimitCalls)
	require.Equal(t, 1, repo.clearAntigravityCalls)
	require.Equal(t, 1, repo.clearModelRateLimitCalls)
	require.Equal(t, 1, repo.clearTempUnschedCalls)
	require.Equal(t, []int64{42}, cache.deletedIDs)
}

func TestRateLimitService_ClearRateLimit_ClearTempUnschedulableFailed(t *testing.T) {
	repo := &rateLimitClearRepoStub{
		clearTempUnschedulableErr: errors.New("clear temp unsched failed"),
	}
	cache := &tempUnschedCacheRecorder{}
	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, cache)

	err := svc.ClearRateLimit(context.Background(), 7)
	require.Error(t, err)

	require.Equal(t, 1, repo.clearTempUnschedCalls)
	require.Empty(t, cache.deletedIDs)
}

func TestRateLimitService_ClearRateLimit_ClearRateLimitFailed(t *testing.T) {
	repo := &rateLimitClearRepoStub{
		clearRateLimitErr: errors.New("clear rate limit failed"),
	}
	cache := &tempUnschedCacheRecorder{}
	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, cache)

	err := svc.ClearRateLimit(context.Background(), 11)
	require.Error(t, err)

	require.Equal(t, 1, repo.clearRateLimitCalls)
	require.Equal(t, 0, repo.clearAntigravityCalls)
	require.Equal(t, 0, repo.clearModelRateLimitCalls)
	require.Equal(t, 0, repo.clearTempUnschedCalls)
	require.Empty(t, cache.deletedIDs)
}

func TestRateLimitService_ClearRateLimit_ClearAntigravityFailed(t *testing.T) {
	repo := &rateLimitClearRepoStub{
		clearAntigravityErr: errors.New("clear antigravity failed"),
	}
	cache := &tempUnschedCacheRecorder{}
	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, cache)

	err := svc.ClearRateLimit(context.Background(), 12)
	require.Error(t, err)

	require.Equal(t, 1, repo.clearRateLimitCalls)
	require.Equal(t, 1, repo.clearAntigravityCalls)
	require.Equal(t, 0, repo.clearModelRateLimitCalls)
	require.Equal(t, 0, repo.clearTempUnschedCalls)
	require.Empty(t, cache.deletedIDs)
}

func TestRateLimitService_ClearRateLimit_ClearModelRateLimitsFailed(t *testing.T) {
	repo := &rateLimitClearRepoStub{
		clearModelRateLimitErr: errors.New("clear model rate limits failed"),
	}
	cache := &tempUnschedCacheRecorder{}
	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, cache)

	err := svc.ClearRateLimit(context.Background(), 13)
	require.Error(t, err)

	require.Equal(t, 1, repo.clearRateLimitCalls)
	require.Equal(t, 1, repo.clearAntigravityCalls)
	require.Equal(t, 1, repo.clearModelRateLimitCalls)
	require.Equal(t, 0, repo.clearTempUnschedCalls)
	require.Empty(t, cache.deletedIDs)
}

func TestRateLimitService_ClearRateLimit_CacheDeleteFailedShouldNotFail(t *testing.T) {
	repo := &rateLimitClearRepoStub{}
	cache := &tempUnschedCacheRecorder{
		deleteErr: errors.New("cache delete failed"),
	}
	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, cache)

	err := svc.ClearRateLimit(context.Background(), 14)
	require.NoError(t, err)

	require.Equal(t, 1, repo.clearRateLimitCalls)
	require.Equal(t, 1, repo.clearAntigravityCalls)
	require.Equal(t, 1, repo.clearModelRateLimitCalls)
	require.Equal(t, 1, repo.clearTempUnschedCalls)
	require.Equal(t, []int64{14}, cache.deletedIDs)
}

func TestRateLimitService_ClearRateLimit_WithoutTempUnschedCache(t *testing.T) {
	repo := &rateLimitClearRepoStub{}
	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)

	err := svc.ClearRateLimit(context.Background(), 15)
	require.NoError(t, err)

	require.Equal(t, 1, repo.clearRateLimitCalls)
	require.Equal(t, 1, repo.clearAntigravityCalls)
	require.Equal(t, 1, repo.clearModelRateLimitCalls)
	require.Equal(t, 1, repo.clearTempUnschedCalls)
}

func TestRateLimitService_RecoverAccountAfterSuccessfulTest_ClearsErrorAndRateLimitRelatedState(t *testing.T) {
	now := time.Now()
	repo := &rateLimitClearRepoStub{
		getByIDAccount: &Account{
			ID:                     42,
			Status:                 StatusError,
			RateLimitedAt:          &now,
			TempUnschedulableUntil: &now,
			Extra: map[string]any{
				"model_rate_limits": map[string]any{
					"claude-sonnet-4-5": map[string]any{
						"rate_limit_reset_at": now.Format(time.RFC3339),
					},
				},
				"antigravity_quota_scopes": map[string]any{"gemini": true},
			},
		},
	}
	cache := &tempUnschedCacheRecorder{}
	blocker := &runtimeBlockRecorder{}
	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, cache)
	svc.SetAccountRuntimeBlocker(blocker)

	result, err := svc.RecoverAccountAfterSuccessfulTest(context.Background(), 42)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.True(t, result.ClearedError)
	require.True(t, result.ClearedRateLimit)

	require.Equal(t, 1, repo.getByIDCalls)
	require.Equal(t, 1, repo.clearErrorCalls)
	require.Equal(t, 1, repo.clearRateLimitCalls)
	require.Equal(t, 1, repo.clearAntigravityCalls)
	require.Zero(t, repo.clearModelRateLimitCalls)
	require.Equal(t, 1, repo.clearTransientModelCalls)
	require.Equal(t, 1, repo.clearTempUnschedCalls)
	require.Equal(t, []int64{42}, cache.deletedIDs)
	require.Equal(t, []int64{42}, blocker.clearedIDs)
}

func TestRateLimitService_SuccessfulTestRecoveryPreservesIntelligenceSources(t *testing.T) {
	ctx := context.Background()
	now, until := time.Now().UTC(), time.Now().UTC().Add(time.Hour)
	store := intelligenceConfiguredStore(t)
	target := IntelligenceAccountTarget{Target: IntelligenceTarget{Engine: IntelligenceEngineLMDetector, AccountID: 42, RequestModel: "M", Model: "upstream-M"}}
	cfg := DefaultOpenAIIntelligenceDetectionConfig()
	seedLMTestCooldown(t, store, target, cfg)
	account := &Account{ID: 42, Status: StatusError, RateLimitedAt: &now, TempUnschedulableUntil: &until, Extra: map[string]any{"unrelated": true}}
	setAccountModelRateLimitSnapshot(account, "N", until, "429", now)
	repo := &rateLimitClearRepoStub{getByIDAccount: account}
	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
	result, err := svc.RecoverAccountAfterSuccessfulTest(ctx, 42)
	require.NoError(t, err)
	require.True(t, result.ClearedError)
	require.True(t, result.ClearedRateLimit)
	require.Zero(t, repo.clearModelRateLimitCalls)
	require.Equal(t, 1, repo.clearTransientModelCalls)
	require.NotNil(t, store.lmCooldown(ctx, target.Target))
	require.True(t, account.Extra["unrelated"].(bool))
}
func TestScheduledAutoRecoverPreservesIntelligenceForOtherModel(t *testing.T) {
	ctx := context.Background()
	now, until := time.Now().UTC(), time.Now().UTC().Add(time.Hour)
	store := intelligenceConfiguredStore(t)
	target := IntelligenceAccountTarget{Target: IntelligenceTarget{Engine: IntelligenceEngineLMDetector, AccountID: 42, RequestModel: "M", Model: "upstream-M"}}
	seedLMTestCooldown(t, store, target, DefaultOpenAIIntelligenceDetectionConfig())
	account := &Account{ID: 42, Status: StatusActive, Extra: map[string]any{}}
	setAccountModelRateLimitSnapshot(account, "N", until, "429", now)
	repo := &rateLimitClearRepoStub{getByIDAccount: account}
	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
	runner := &ScheduledTestRunnerService{rateLimitSvc: svc}
	runner.tryRecoverAccount(ctx, 42, 7)
	require.Equal(t, 1, repo.clearTransientModelCalls)
	require.Zero(t, repo.clearModelRateLimitCalls)
	require.NotNil(t, store.lmCooldown(ctx, target.Target))
}

func TestRateLimitService_SuccessfulTestRecoveryRequiresAtomicSourcePreservation(t *testing.T) {
	until := time.Now().Add(time.Hour)
	repo := &rateLimitClearRepoStub{getByIDAccount: &Account{ID: 42, Status: StatusActive, RateLimitResetAt: &until}}
	// Hide the optional extension behind the original repository interface.
	wrapped := struct{ AccountRepository }{repo}
	svc := NewRateLimitService(wrapped, nil, &config.Config{}, nil, nil)
	result, err := svc.RecoverAccountAfterSuccessfulTest(context.Background(), 42)
	require.ErrorContains(t, err, "source-preserving")
	require.Nil(t, result)
	require.Zero(t, repo.clearRateLimitCalls)
	require.Zero(t, repo.clearModelRateLimitCalls)
}

type quotaResetRecoverySourceSpy struct {
	service *RateLimitService
	options AccountRecoveryOptions
	phases  []string
	usage   *OpenAIQuotaUsage
}

func (s *quotaResetRecoverySourceSpy) RecoverAccountState(ctx context.Context, id int64, options AccountRecoveryOptions) (*SuccessfulTestRecoveryResult, error) {
	s.phases = append(s.phases, "recover")
	s.options = options
	return s.service.RecoverAccountState(ctx, id, options)
}

func (s *quotaResetRecoverySourceSpy) InvalidateToken(context.Context, *Account) error {
	s.phases = append(s.phases, "token")
	return nil
}

func (s *quotaResetRecoverySourceSpy) QueryUsage(context.Context, int64) (*OpenAIQuotaUsage, error) {
	s.phases = append(s.phases, "query")
	return s.usage, nil
}

func (s *quotaResetRecoverySourceSpy) CachePostResetSnapshot(context.Context, int64, *OpenAIQuotaUsage) error {
	s.phases = append(s.phases, "cache")
	return nil
}

func TestQuotaResetWorkflowPreservesIntelligenceSourcesAndRecoveryOrder(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprintf("legacy_%t", legacy), func(t *testing.T) {
			ctx := context.Background()
			now, until := time.Now().UTC(), time.Now().UTC().Add(time.Hour)
			target := IntelligenceTarget{AccountID: 42, RequestModel: "M", Model: "upstream-M", RuleDigest: "current"}
			account := &Account{ID: 42, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusError, RateLimitResetAt: &until, Extra: map[string]any{}}
			store := intelligenceConfiguredStore(t)
			seedLMTestCooldown(t, store, IntelligenceAccountTarget{Target: target}, DefaultOpenAIIntelligenceDetectionConfig())
			setAccountModelRateLimitSnapshot(account, "N", until, "429", now)
			limits := account.Extra[modelRateLimitsKey].(map[string]any)

			repo := &rateLimitClearRepoStub{getByIDAccount: account}
			svc := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
			spy := &quotaResetRecoverySourceSpy{service: svc, usage: &OpenAIQuotaUsage{}}
			svc.SetTokenCacheInvalidator(spy)
			result := RunOpenAIQuotaResetPostProcess(ctx, 42, spy, spy, func(ctx context.Context, id int64) (*Account, error) {
				spy.phases = append(spy.phases, "load")
				return repo.GetByID(ctx, id)
			})
			require.Empty(t, result.WarningCode)
			require.True(t, result.AccountStateRecovered)
			require.True(t, result.CacheRefreshed)
			require.Equal(t, account, result.Account)
			require.Equal(t, spy.usage, result.Quota)
			require.True(t, spy.options.InvalidateToken)
			require.True(t, spy.options.PreserveIntelligenceCooldown)
			require.Equal(t, []string{"recover", "token", "query", "cache", "load"}, spy.phases)
			require.Equal(t, 1, repo.clearTransientModelCalls)
			require.Zero(t, repo.clearModelRateLimitCalls)
			require.NotContains(t, limits, "N")
			require.NotNil(t, store.lmCooldown(ctx, target))
			_, err := svc.RecoverAccountState(ctx, 42, AccountRecoveryOptions{})
			require.NoError(t, err)
			require.Equal(t, 1, repo.clearModelRateLimitCalls)
			require.NotNil(t, store.lmCooldown(ctx, target))
		})
	}
}

func TestRateLimitService_RecoverAccountAfterSuccessfulTest_NoRecoverableStateIsNoop(t *testing.T) {
	repo := &rateLimitClearRepoStub{
		getByIDAccount: &Account{
			ID:          7,
			Status:      StatusActive,
			Schedulable: true,
			Extra:       map[string]any{},
		},
	}
	cache := &tempUnschedCacheRecorder{}
	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, cache)

	result, err := svc.RecoverAccountAfterSuccessfulTest(context.Background(), 7)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.False(t, result.ClearedError)
	require.False(t, result.ClearedRateLimit)

	require.Equal(t, 1, repo.getByIDCalls)
	require.Equal(t, 0, repo.clearErrorCalls)
	require.Equal(t, 0, repo.clearRateLimitCalls)
	require.Equal(t, 0, repo.clearAntigravityCalls)
	require.Equal(t, 0, repo.clearModelRateLimitCalls)
	require.Equal(t, 0, repo.clearTempUnschedCalls)
	require.Empty(t, cache.deletedIDs)
}

func TestRateLimitService_RecoverAccountAfterSuccessfulTest_ClearErrorFailed(t *testing.T) {
	repo := &rateLimitClearRepoStub{
		getByIDAccount: &Account{
			ID:     9,
			Status: StatusError,
		},
		clearErrorErr: errors.New("clear error failed"),
	}
	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)

	result, err := svc.RecoverAccountAfterSuccessfulTest(context.Background(), 9)
	require.Error(t, err)
	require.Nil(t, result)
	require.Equal(t, 1, repo.getByIDCalls)
	require.Equal(t, 1, repo.clearErrorCalls)
	require.Equal(t, 0, repo.clearRateLimitCalls)
}

func TestRateLimitService_RecoverAccountState_InvalidatesOAuthTokenOnErrorRecovery(t *testing.T) {
	repo := &rateLimitClearRepoStub{
		getByIDAccount: &Account{
			ID:     21,
			Type:   AccountTypeOAuth,
			Status: StatusError,
		},
	}
	invalidator := &recoverTokenInvalidatorStub{}
	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
	svc.SetTokenCacheInvalidator(invalidator)

	result, err := svc.RecoverAccountState(context.Background(), 21, AccountRecoveryOptions{
		InvalidateToken: true,
	})
	require.NoError(t, err)
	require.NotNil(t, result)
	require.True(t, result.ClearedError)
	require.False(t, result.ClearedRateLimit)
	require.Equal(t, 1, repo.clearErrorCalls)
	require.Len(t, invalidator.accounts, 1)
	require.Equal(t, int64(21), invalidator.accounts[0].ID)
}

func TestRateLimitService_RecoverAccountState_InvalidatesOpenAIWebTokenOnErrorRecovery(t *testing.T) {
	repo := &rateLimitClearRepoStub{
		getByIDAccount: &Account{
			ID:       22,
			Platform: PlatformOpenAI,
			Type:     AccountTypeWeb,
			Status:   StatusError,
		},
	}
	invalidator := &recoverTokenInvalidatorStub{}
	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
	svc.SetTokenCacheInvalidator(invalidator)

	result, err := svc.RecoverAccountState(context.Background(), 22, AccountRecoveryOptions{
		InvalidateToken: true,
	})
	require.NoError(t, err)
	require.NotNil(t, result)
	require.True(t, result.ClearedError)
	require.False(t, result.ClearedRateLimit)
	require.Equal(t, 1, repo.clearErrorCalls)
	require.Len(t, invalidator.accounts, 1)
	require.Equal(t, int64(22), invalidator.accounts[0].ID)
}
