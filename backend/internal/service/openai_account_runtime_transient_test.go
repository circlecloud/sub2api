package service

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type transientCooldownAccountRepo struct {
	AccountRepository
}

func (transientCooldownAccountRepo) SetOverloaded(context.Context, int64, time.Time) error {
	return nil
}

func TestHandleOpenAITransientError_BlocksOnlyRequestedModel(t *testing.T) {
	svc := &OpenAIGatewayService{}
	svc.rateLimitService = NewRateLimitService(transientCooldownAccountRepo{}, nil, &config.Config{}, nil, nil)
	account := &Account{
		ID:       5105,
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
	}

	firstShouldDisable := svc.handleOpenAIAccountUpstreamError(context.Background(), account, http.StatusBadGateway, http.Header{}, []byte(`{"error":{"message":"Upstream request failed","type":"upstream_error"}}`), "gpt-5.5")
	secondShouldDisable := svc.handleOpenAIAccountUpstreamError(context.Background(), account, http.StatusBadGateway, http.Header{}, []byte(`{"error":{"message":"Upstream request failed","type":"upstream_error"}}`), "gpt-5.5")

	require.False(t, firstShouldDisable)
	require.False(t, secondShouldDisable)
	require.False(t, svc.isOpenAIAccountRuntimeBlocked(account))
	require.True(t, svc.isOpenAIAccountModelRuntimeBlocked(account, "gpt-5.5"))
	require.False(t, svc.isOpenAIAccountModelRuntimeBlocked(account, "gpt-5.6-terra"))
}

func TestHandleOpenAITransientError_TransientStatusesUseModelScope(t *testing.T) {
	for _, statusCode := range []int{http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout, 520, 521, 522, 523, 524} {
		t.Run(http.StatusText(statusCode), func(t *testing.T) {
			svc := &OpenAIGatewayService{}
			svc.rateLimitService = NewRateLimitService(transientCooldownAccountRepo{}, nil, &config.Config{}, nil, nil)
			account := &Account{
				ID:       int64(5100 + statusCode),
				Platform: PlatformOpenAI,
				Type:     AccountTypeAPIKey,
			}

			firstShouldDisable := svc.handleOpenAIAccountUpstreamError(context.Background(), account, statusCode, http.Header{}, []byte(`{"error":{"message":"temporary upstream failure"}}`), "gpt-5.5")
			secondShouldDisable := svc.handleOpenAIAccountUpstreamError(context.Background(), account, statusCode, http.Header{}, []byte(`{"error":{"message":"temporary upstream failure"}}`), "gpt-5.5")

			require.False(t, firstShouldDisable)
			require.False(t, secondShouldDisable)
			require.False(t, svc.isOpenAIAccountRuntimeBlocked(account), "status %d must not block the whole account", statusCode)
			require.True(t, svc.isOpenAIAccountModelRuntimeBlocked(account, "gpt-5.5"), "status %d should block the failing model", statusCode)
		})
	}
}

func TestHandleOpenAITransientError_DefaultPoolSkipsGenericModelState(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		body       []byte
	}{
		{
			name:       "non-retryable 503",
			statusCode: http.StatusServiceUnavailable,
			body:       []byte(`{"error":{"message":"temporary upstream failure"}}`),
		},
		{
			name:       "transient 400",
			statusCode: http.StatusBadRequest,
			body:       []byte(`{"error":{"code":"server_is_overloaded","message":"Please retry later."}}`),
		},
	}

	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := &OpenAIGatewayService{}
			svc.rateLimitService = NewRateLimitService(transientCooldownAccountRepo{}, nil, &config.Config{}, nil, nil)
			account := &Account{
				ID:          int64(5200 + i),
				Platform:    PlatformOpenAI,
				Type:        AccountTypeAPIKey,
				Credentials: map[string]any{"pool_mode": true},
			}

			for range 2 {
				shouldDisable := svc.handleOpenAIAccountUpstreamError(
					context.Background(), account, tt.statusCode, http.Header{}, tt.body, "gpt-5.5",
				)
				require.False(t, shouldDisable)
			}

			require.False(t, svc.isOpenAIAccountRequestRuntimeBlocked(account, "gpt-5.5"))
			require.Zero(t, svc.getOpenAIAccountModelTransientState().size(), "default pool failures must not write generic model state")
		})
	}
}

func TestRecordOpenAIAccountModelTransientFailure_DefaultPoolSkipsGenericModelState(t *testing.T) {
	svc := &OpenAIGatewayService{}
	account := &Account{
		ID:          5203,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"pool_mode": true},
	}

	first := svc.recordOpenAIAccountModelTransientFailure(account, "gpt-5.5", time.Now())
	second := svc.recordOpenAIAccountModelTransientFailure(account, "gpt-5.5", time.Now().Add(time.Second))

	require.Zero(t, first.FailureStreak)
	require.Zero(t, second.FailureStreak)
	require.Zero(t, svc.getOpenAIAccountModelTransientState().size())
}

func TestHandleOpenAITransientError_PoolExplicitTempPolicyKeepsGenericModelState(t *testing.T) {
	svc := &OpenAIGatewayService{}
	svc.rateLimitService = NewRateLimitService(transientCooldownAccountRepo{}, nil, &config.Config{}, nil, nil)
	account := &Account{
		ID:       5202,
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"pool_mode":                  true,
			"temp_unschedulable_enabled": true,
		},
	}

	require.False(t, account.IgnoresOpenAITransientSchedulingState())
	for range 2 {
		shouldDisable := svc.handleOpenAIAccountUpstreamError(
			context.Background(), account, http.StatusServiceUnavailable, http.Header{},
			[]byte(`{"error":{"message":"temporary upstream failure"}}`), "gpt-5.5",
		)
		require.False(t, shouldDisable)
	}

	require.True(t, svc.isOpenAIAccountRequestRuntimeBlocked(account, "gpt-5.5"))
}

func TestHandleOpenAITransientError_529RemainsOverloadOnly(t *testing.T) {
	require.False(t, shouldCooldownOpenAITransientUpstreamError(529, []byte(`{"error":{"message":"overloaded"}}`)))
}

func TestHandleOpenAITransientError_CanonicalModelIsNotMappedTwice(t *testing.T) {
	svc := &OpenAIGatewayService{}
	svc.rateLimitService = NewRateLimitService(transientCooldownAccountRepo{}, nil, &config.Config{}, nil, nil)
	account := &Account{
		ID:       5107,
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"model_mapping": map[string]any{
				"public-alias": "upstream-a",
				"upstream-a":   "upstream-b",
			},
		},
	}
	canonicalModel := account.GetMappedModel("public-alias")
	require.Equal(t, "upstream-a", canonicalModel)

	for range 2 {
		svc.handleOpenAIAccountUpstreamError(context.Background(), account, http.StatusBadGateway, http.Header{}, []byte(`{"error":{"message":"temporary upstream failure"}}`), canonicalModel)
	}

	require.True(t, svc.isOpenAIAccountModelRuntimeBlocked(account, "public-alias"))
	svc.ReportOpenAIAccountScheduleResult(account, canonicalModel, true, nil)
	require.False(t, svc.isOpenAIAccountModelRuntimeBlocked(account, "public-alias"))
}

func TestHandleOpenAITransientError_DoesNotBlockParameter400(t *testing.T) {
	svc := &OpenAIGatewayService{}
	svc.rateLimitService = NewRateLimitService(transientCooldownAccountRepo{}, nil, &config.Config{}, nil, nil)
	account := &Account{
		ID:       5103,
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
	}

	shouldDisable := svc.handleOpenAIAccountUpstreamError(context.Background(), account, http.StatusBadRequest, http.Header{}, []byte(`{"error":{"message":"Invalid type for input[0].arguments"}}`), "gpt-5.5")

	require.False(t, shouldDisable)
	require.False(t, svc.isOpenAIAccountRuntimeBlocked(account))
	require.False(t, svc.isOpenAIAccountModelRuntimeBlocked(account, "gpt-5.5"))
}

func TestHandleOpenAITransientError_HardDisableStillBlocksWholeAccount(t *testing.T) {
	svc := &OpenAIGatewayService{}
	account := &Account{ID: 5106, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

	svc.BlockAccountScheduling(account, time.Now().Add(time.Minute), "upstream_disable")

	require.True(t, svc.isOpenAIAccountRuntimeBlocked(account))
	require.False(t, svc.isOpenAIAccountRequestRuntimeBlocked(account, "gpt-5.5", false))
	require.False(t, svc.isOpenAIAccountRequestRuntimeBlocked(account, "gpt-5.6-sol", false))
	require.False(t, svc.isOpenAIAccountRuntimeBlocked(account))
}

func TestClearAccountSchedulingBlockClearsAccountAndAllModelTransientState(t *testing.T) {
	svc := &OpenAIGatewayService{}
	account := &Account{ID: 5107, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	otherAccount := &Account{ID: 5108, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	now := time.Now()

	until := now.Add(time.Minute)
	account.TempUnschedulableUntil = &until
	svc.BlockAccountScheduling(account, until, "upstream_disable")
	for _, model := range []string{"gpt-5.5", "gpt-5.6-sol"} {
		svc.recordOpenAIAccountModelTransientFailure(account, model, now)
		svc.recordOpenAIAccountModelTransientFailure(account, model, now.Add(time.Second))
	}
	svc.recordOpenAIAccountModelTransientFailure(otherAccount, "gpt-5.5", now)
	svc.recordOpenAIAccountModelTransientFailure(otherAccount, "gpt-5.5", now.Add(time.Second))

	require.Equal(t, openAIAccountRequestRuntimeBlockAccount, svc.openAIAccountRequestRuntimeBlockReason(account, "gpt-5.5"))
	require.Equal(t, openAIAccountRequestRuntimeBlockModel, svc.openAIAccountRequestRuntimeBlockReason(otherAccount, "gpt-5.5"))

	svc.ClearAccountSchedulingBlock(account.ID)

	require.Equal(t, openAIAccountRequestRuntimeBlockNone, svc.openAIAccountRequestRuntimeBlockReason(account, "gpt-5.5"))
	require.False(t, svc.isOpenAIAccountModelRuntimeBlocked(account, "gpt-5.6-sol"))
	require.Equal(t, openAIAccountRequestRuntimeBlockModel, svc.openAIAccountRequestRuntimeBlockReason(otherAccount, "gpt-5.5"))
}

func TestOpenAIRuntimeBlock_ClearSerializesAndRejectsPreClearModelTransientFailure(t *testing.T) {
	svc := &OpenAIGatewayService{}
	account := &Account{ID: 49, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	model := "gpt-5.5"
	now := time.Now()

	staleRequestAccount := snapshotOpenAIModelTransientRequestAccount(account, svc.openaiAccountRuntimeBlockSequence.Load())
	svc.recordOpenAIAccountModelTransientFailure(account, model, now)
	state := svc.getOpenAIAccountModelTransientState()
	require.NotNil(t, state)

	// Hold the inner state mutex so ClearAccountSchedulingBlock is forced to wait
	// while owning the per-account runtime mutex. The stale write must queue behind
	// the clear and then be rejected by its request sequence.
	state.mu.Lock()
	stateLocked := true
	defer func() {
		if stateLocked {
			state.mu.Unlock()
		}
	}()
	clearDone := make(chan struct{})
	go func() {
		svc.ClearAccountSchedulingBlock(account.ID)
		close(clearDone)
	}()

	runtimeMu := svc.openAIAccountRuntimeBlockLock(account.ID)
	require.Eventually(t, func() bool {
		if runtimeMu.TryLock() {
			runtimeMu.Unlock()
			return false
		}
		return true
	}, time.Second, time.Millisecond, "clear did not acquire the account runtime mutex")

	staleWriteDone := make(chan openAIAccountModelTransientDecision, 1)
	go func() {
		staleWriteDone <- svc.recordOpenAIAccountModelTransientFailure(staleRequestAccount, model, now.Add(time.Second))
	}()
	state.mu.Unlock()
	stateLocked = false

	select {
	case <-clearDone:
	case <-time.After(time.Second):
		t.Fatal("clear did not finish")
	}
	var staleDecision openAIAccountModelTransientDecision
	select {
	case staleDecision = <-staleWriteDone:
	case <-time.After(time.Second):
		t.Fatal("stale model transient write did not finish")
	}
	require.Zero(t, staleDecision.FailureStreak)
	require.Zero(t, state.size(), "pre-clear request must not recreate model transient state")

	freshRequestAccount := snapshotOpenAIModelTransientRequestAccount(account, svc.openaiAccountRuntimeBlockSequence.Load())
	svc.recordOpenAIAccountModelTransientFailure(freshRequestAccount, model, now.Add(2*time.Second))
	freshDecision := svc.recordOpenAIAccountModelTransientFailure(freshRequestAccount, model, now.Add(3*time.Second))
	require.Equal(t, 2, freshDecision.FailureStreak)
	require.True(t, svc.isOpenAIAccountModelRuntimeBlocked(account, model))
}

func TestOpenAIPoolModeProtectionKeepsGenericModelTransientState(t *testing.T) {
	now := time.Now()
	future := now.Add(30 * time.Minute)
	account := &Account{
		ID:                     5108,
		Platform:               PlatformOpenAI,
		Type:                   AccountTypeAPIKey,
		Status:                 StatusActive,
		Schedulable:            true,
		TempUnschedulableUntil: &future,
		RateLimitResetAt:       &future,
		OverloadUntil:          &future,
		Extra: map[string]any{
			modelRateLimitsKey: map[string]any{
				"gpt-5.5": map[string]any{
					"rate_limit_reset_at": future.Format(time.RFC3339),
				},
			},
		},
	}
	svc := &OpenAIGatewayService{}
	svc.rateLimitService = NewRateLimitService(transientCooldownAccountRepo{}, nil, &config.Config{}, nil, nil)

	svc.BlockAccountScheduling(account, future, "existing_runtime_block")
	for range 2 {
		svc.handleOpenAIAccountUpstreamError(context.Background(), account, http.StatusBadGateway, http.Header{}, []byte(`{"error":{"message":"temporary upstream failure"}}`), "gpt-5.5")
	}

	require.False(t, account.IsSchedulableAt(now))
	require.Greater(t, account.GetRateLimitRemainingTimeWithContext(context.Background(), "gpt-5.5"), time.Duration(0))
	require.True(t, svc.isOpenAIAccountRuntimeBlocked(account))
	require.True(t, svc.isOpenAIAccountModelRuntimeBlocked(account, "gpt-5.5"))

	account.Credentials = map[string]any{"pool_mode": true}
	req := OpenAIAccountScheduleRequest{RequestedModel: "gpt-5.5"}

	require.True(t, account.IgnoresOpenAITransientSchedulingState())
	require.True(t, account.IsSchedulableAt(now), "stored account-level cooldowns remain covered by local pool-mode protection")
	require.True(t, isOpenAIAccountSchedulableForScheduleRequest(account, req, now))
	require.Zero(t, account.GetRateLimitRemainingTimeWithContext(context.Background(), req.RequestedModel))
	require.True(t, isOpenAIAccountModelRateLimitCompatible(context.Background(), account, req))
	require.False(t, svc.isOpenAIAccountRuntimeBlocked(account))
	require.True(t, svc.isOpenAIAccountModelRuntimeBlocked(account, req.RequestedModel), "generic account+model transient cooldown remains authoritative")
	require.True(t, svc.isOpenAIAccountRequestRuntimeBlocked(account, req.RequestedModel))

	account.Status = StatusError
	require.False(t, account.IsSchedulableAt(now), "permanent account error status must remain authoritative")
	account.Status = StatusActive
	account.Schedulable = false
	require.False(t, account.IsSchedulableAt(now), "manual scheduling disable must remain authoritative")
}
