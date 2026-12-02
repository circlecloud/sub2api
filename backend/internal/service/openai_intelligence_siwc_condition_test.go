//go:build unit

package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The repository boundary models the production TaskID compare-and-clear. A
// stale detector may request its own cleanup, never remove another task's pause.
type siwcConditionOwnerTestRepo struct {
	*siwcProbeTestRepo
	clearOwners []string
}

func (*siwcConditionOwnerTestRepo) SetIntelligenceTempUnschedulable(context.Context, int64, string, *TempUnschedState, string) (bool, error) {
	return false, nil
}
func (r *siwcConditionOwnerTestRepo) ClearIntelligenceTempUnschedulable(_ context.Context, id int64, model, owner string, expectedReason ...string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.clearOwners = append(r.clearOwners, owner)
	if model != "" {
		return false, nil
	}
	account := r.accounts[id]
	var state TempUnschedState
	if account == nil || json.Unmarshal([]byte(account.TempUnschedulableReason), &state) != nil || state.Source != IntelligenceConditionSource || state.TaskID != owner {
		return false, nil
	}
	account.TempUnschedulableReason = ""
	account.TempUnschedulableUntil = nil
	return true, nil
}
func (*siwcConditionOwnerTestRepo) SyncIntelligenceConditionScheduling(context.Context, int64) error {
	return nil
}
func (*siwcConditionOwnerTestRepo) ClearTempUnschedulableExceptIntelligence(context.Context, int64) error {
	return nil
}

func TestSIWCIntelligenceCondition429LostLeasePreservesNewPendingOwner(t *testing.T) {
	owner, base, previousTarget, ctx, lease := siwcIntelligenceSavedHistoryFixture(t)
	before, err := owner.store.testLMRecord(ctx, previousTarget.Target)
	require.NoError(t, err)
	require.NotNil(t, before)
	cfg, err := owner.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
	require.NoError(t, err)
	cfg.TriggerMode = IntelligenceTriggerCondition
	cfg.Revision = "fixture-siwc-condition-config"
	intelligenceSaveTestConfig(t, owner.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, cfg)
	account, err := base.GetByID(ctx, previousTarget.Account.ID)
	require.NoError(t, err)
	targets, err := resolveLMIntelligenceTargets(ctx, owner.settings, account, cfg, true, false)
	require.NoError(t, err)
	var target IntelligenceAccountTarget
	for _, candidate := range targets {
		if !candidate.RequireCompact && candidate.Rule.Model == previousTarget.Rule.Model {
			target = candidate
			break
		}
	}
	require.NotNil(t, target.Account)
	repo := &siwcConditionOwnerTestRepo{siwcProbeTestRepo: base}
	owner.accounts = repo
	owner.store.accounts = repo
	task := newIntelligenceTask(target.Account.ID, target.Rule.Model, "condition")
	task.setTarget(target)
	pendingUntil := time.Now().Add(time.Hour)
	realLimit := pendingUntil.Add(time.Hour)
	oldPending, _ := json.Marshal(TempUnschedState{Source: IntelligenceConditionSource, Phase: "pending", TaskID: task.snapshot.TaskID, Scope: TempUnschedScopeAccount, UntilUnix: pendingUntil.Unix()})
	base.mutate(target.Account.ID, func(account *Account) {
		account.TempUnschedulableReason = string(oldPending)
		account.TempUnschedulableUntil = &pendingUntil
		account.RateLimitResetAt = &realLimit
	})
	newPending, _ := json.Marshal(TempUnschedState{Source: IntelligenceConditionSource, Phase: "pending", TaskID: "fixture-new-owner", Scope: TempUnschedScopeAccount, UntilUnix: pendingUntil.Unix(), TriggerCount: 7, ErrorMessage: "new owner's pending state"})
	ctx = context.WithValue(ctx, intelligenceSourceKey{}, "condition")
	ctx = context.WithValue(ctx, intelligenceTaskKey{}, task)
	ctx = context.WithValue(ctx, intelligenceConditionKey{}, &intelligenceConditionRun{TaskID: task.snapshot.TaskID, Paused: true, Phase: "pending", Rule: IntelligenceConditionRule{Scope: TempUnschedScopeAccount}})
	owner.store.client = &siwcLeaseLossAfterGuardClient{UniversalClient: owner.store.client, lease: lease.key, afterGuard: func() {
		base.mutate(target.Account.ID, func(account *Account) { account.TempUnschedulableReason = string(newPending) })
	}}
	result, saved, reason := owner.executeIntelligence(ctx, target, nil, nil)
	require.False(t, saved)
	require.Equal(t, "lease_lost", reason)
	require.Equal(t, "discarded", result.LMDetector.Execution.Status)
	require.Equal(t, "account_rate_limited", result.LMDetector.Execution.Reason)
	require.Zero(t, result.LMDetector.Execution.Requests)
	require.Equal(t, []string{task.snapshot.TaskID}, repo.clearOwners, "cleanup must carry only the original task owner")
	current, err := base.GetByID(ctx, target.Account.ID)
	require.NoError(t, err)
	require.Equal(t, string(newPending), current.TempUnschedulableReason)
	require.Equal(t, &pendingUntil, current.TempUnschedulableUntil)
	require.Equal(t, &realLimit, current.RateLimitResetAt)
	after, err := owner.store.testLMRecord(ctx, previousTarget.Target)
	require.NoError(t, err)
	require.Equal(t, before, after, "the prior history and policy remain intact")
	require.Zero(t, base.healthWrites.Load())
}
