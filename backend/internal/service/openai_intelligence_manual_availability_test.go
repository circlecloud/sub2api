//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestIntelligenceManualAutomaticSwitchesDoNotGateAdmission(t *testing.T) {
	for _, mode := range []string{"global", "default", "account", "model", "observe", "unschedulable"} {
		t.Run(mode, func(t *testing.T) {
			f := newIntelligenceLimitFixture(t)
			cfg := f.cfg.Clone()
			cfg.ParallelRequests = true
			cfg.Rules = cfg.Rules[:1]
			cfg.Rules[0].Mode = IntelligenceModeEnable
			account, err := f.accounts.GetByID(f.ctx, 91)
			require.NoError(t, err)
			account = intelligenceSnapshotAccount(account)
			if account.Extra == nil {
				account.Extra = map[string]any{}
			}
			wantRecordOnly := ""
			switch mode {
			case "global":
				cfg.Enabled, wantRecordOnly = false, "disabled"
			case "default":
				cfg.GlobalDefaultEnabled, wantRecordOnly = false, "account_disabled"
			case "account":
				account.Extra[IntelligenceDetectionConfigExtraKey] = map[string]any{"mode": "disabled"}
				wantRecordOnly = "account_disabled"
			case "model":
				cfg.Rules[0].Mode, wantRecordOnly = IntelligenceModeDisabled, "model_disabled"
			case "observe":
				cfg.Rules[0].Mode = IntelligenceModeObserve
			case "unschedulable":
				account.Schedulable = false
			}
			f.accounts.mu.Lock()
			f.accounts.rows = map[int64]*Account{account.ID: account}
			f.accounts.mu.Unlock()
			f.writeConfig(t, cfg)
			if wantRecordOnly != "" || mode == "unschedulable" {
				f.svc.runRound(f.ctx)
				f.mu.Lock()
				require.Empty(t, f.calls, "disabled automatic admission performs no sampling")
				f.mu.Unlock()
			}
			first, reason := f.svc.StartManualTask(f.ctx, 91, intelligenceLimitModels[0])
			require.Empty(t, reason)
			require.NotNil(t, first)
			f.waitCalls(t, 91, intelligenceLimitModels[0], 3)
			// Re-enabling automation cannot turn this admitted record-only run into policy.
			if wantRecordOnly != "" {
				cfg.Enabled, cfg.GlobalDefaultEnabled = true, true
				cfg.Rules[0].Mode = IntelligenceModeEnable
				account.Extra[IntelligenceDetectionConfigExtraKey] = map[string]any{"mode": "enabled"}
				f.accounts.set(account)
				f.writeConfig(t, cfg)
			}
			f.finish(91, intelligenceLimitModels[0])
			f.svc.taskWG.Wait()
			terminal, err := f.svc.IntelligenceTask(f.ctx, 91, first.TaskID)
			require.NoError(t, err)
			require.Equal(t, "completed", terminal.Status)
			require.True(t, terminal.Saved)
			require.NotNil(t, terminal.Result.Result.LMDetector)
			result := terminal.Result.Result.LMDetector
			if wantRecordOnly != "" {
				require.Equal(t, wantRecordOnly, result.Policy.Reason)
				require.False(t, result.Policy.Applied)
				require.False(t, result.Policy.LinkedCooldownApplied)
				require.Nil(t, result.Policy.CooldownUntil)
				require.False(t, lmPolicyPublishable(result))
			}
			projected := BuildIntelligenceStatuses(f.ctx, f.svc.settings, f.svc.store, []*Account{account})[91]
			require.NotNil(t, projected)
			found := false
			for _, model := range projected.Models {
				if model.RequestModel == intelligenceLimitModels[0] && !model.RequireCompact {
					if wantRecordOnly != "" {
						require.Nil(t, model.Latest)
						require.True(t, model.LatestAvailable)
						require.Equal(t, "normal", model.SchedulingState)
						require.False(t, model.Blocked)
					}
					for _, history := range model.LMHistory {
						found = found || history.RoundID == result.RoundID
					}
				}
			}
			require.True(t, found, "manual evidence remains visible after account refresh")
		})
	}
}

func TestIntelligenceManualDisabledLinkedMemberKeepsGroupIdentityAndPeriod(t *testing.T) {
	for _, mode := range []string{"global", "account", "model"} {
		t.Run(mode, func(t *testing.T) {
			f := newIntelligenceLimitFixture(t)
			cfg := linkedLimitConfig(t, f)
			// The clicked member is supported and intentionally has no independent rule.
			cfg.Rules = cfg.Rules[:1]
			account, err := f.accounts.GetByID(f.ctx, 91)
			require.NoError(t, err)
			account = intelligenceSnapshotAccount(account)
			if account.Extra == nil {
				account.Extra = map[string]any{}
			}
			wantReason := "disabled"
			switch mode {
			case "global":
				cfg.Enabled = false
			case "account":
				account.Extra[IntelligenceDetectionConfigExtraKey] = map[string]any{"mode": "disabled"}
				wantReason = "account_disabled"
			case "model":
				cfg.Rules[0].Mode = IntelligenceModeDisabled
				wantReason = "model_disabled"
			}
			f.accounts.set(account)
			f.writeConfig(t, cfg)
			member := intelligenceLimitModels[1]
			first, reason := f.svc.StartManualTask(f.ctx, 91, member)
			require.Empty(t, reason)
			require.Equal(t, intelligenceLimitModels[0], first.RequestModel)
			require.Equal(t, member, first.TriggerRequestModel)
			require.Equal(t, member, first.LinkedRequestModel)
			require.Equal(t, "stable-group", first.LinkedGroupID)
			require.NotNil(t, first.NextAllowedAt)
			f.waitCalls(t, 91, intelligenceLimitModels[0], 3)
			reused, reason := f.svc.StartManualTask(f.ctx, 91, member)
			require.Empty(t, reason)
			require.True(t, reused.Reused)
			require.Equal(t, first.TaskID, reused.TaskID)
			f.finish(91, intelligenceLimitModels[0])
			f.svc.taskWG.Wait()
			terminal, err := f.svc.IntelligenceTask(f.ctx, 91, first.TaskID)
			require.NoError(t, err)
			require.True(t, terminal.Saved)
			require.Equal(t, wantReason, terminal.Result.Result.LMDetector.Policy.Reason)
			require.False(t, terminal.Result.Result.LMDetector.Policy.Applied)
			require.False(t, terminal.Result.Result.LMDetector.Policy.LinkedCooldownApplied)
			reused, reason = f.svc.StartManualTask(f.ctx, 91, intelligenceLimitModels[2])
			require.Empty(t, reason)
			require.Equal(t, first.TaskID, reused.TaskID)
			require.Equal(t, intelligenceLimitModels[2], reused.LinkedRequestModel)
			f.mu.Lock()
			require.Equal(t, 3, f.calls[intelligenceLimitRoute{91, intelligenceLimitModels[0]}])
			require.Zero(t, f.calls[intelligenceLimitRoute{91, member}])
			f.mu.Unlock()
			projected := BuildIntelligenceStatuses(f.ctx, f.svc.settings, f.svc.store, []*Account{account})[91]
			found := false
			for _, model := range projected.Models {
				if model.RequestModel == member && !model.RequireCompact {
					require.NotEmpty(t, model.LinkedSources)
					attempt := model.LinkedSources[0].LatestAttempt
					require.NotNil(t, attempt)
					require.Equal(t, first.TaskID, model.LinkedSources[0].Period.TaskID)
					require.Equal(t, intelligenceLimitModels[0], attempt.RequestModel)
					found = true
				}
			}
			require.True(t, found)
		})
	}
}

func TestIntelligenceManualDisabledStillRejectsInvalidConfigurationAndCredentials(t *testing.T) {
	for _, gate := range []string{"mode", "credentials", "unsupported", "inactive"} {
		t.Run(gate, func(t *testing.T) {
			f := newIntelligenceLimitFixture(t)
			cfg := f.cfg.Clone()
			cfg.Enabled = false
			f.writeConfig(t, cfg)
			account, err := f.accounts.GetByID(f.ctx, 91)
			require.NoError(t, err)
			account = intelligenceSnapshotAccount(account)
			if account.Extra == nil {
				account.Extra = map[string]any{}
			}
			request, expected := intelligenceLimitModels[0], "configuration_invalid"
			switch gate {
			case "mode":
				account.Extra[IntelligenceDetectionConfigExtraKey] = map[string]any{"mode": "broken"}
			case "credentials":
				delete(account.Credentials, "access_token")
				expected = "credentials_unavailable"
			case "unsupported":
				request, expected = "not-supported", "unsupported_model"
			case "inactive":
				account.Status, expected = "disabled", "account_unavailable"
			}
			f.accounts.set(account)
			snapshot, reason := f.svc.StartManualTask(f.ctx, 91, request)
			require.Nil(t, snapshot)
			require.Equal(t, expected, reason)
			require.Empty(t, f.calls)
		})
	}
}

func TestIntelligenceManualRecordOnlyKeepsExistingPolicy(t *testing.T) {
	svc, _, target := lmTestFixture(t)
	t.Cleanup(svc.Stop)
	ctx, release, owned := svc.acquireIntelligenceRoute(context.Background(), target.Target)
	require.True(t, owned)
	defer release()
	old := lmPolicyTestResult(target.Target, "existing-policy", time.Now().Add(-time.Minute))
	_, saved, _ := svc.finishLMResult(ctx, target, IntelligenceResult{LMDetector: old})
	require.True(t, saved)
	require.True(t, old.Policy.Applied)
	record := lmPolicyTestResult(target.Target, "manual-record", time.Now())
	record.Comparison.Status = "match"
	ctx = context.WithValue(ctx, intelligenceManualRecordOnlyKey{}, "disabled")
	_, saved, reason := svc.finishLMResult(ctx, target, IntelligenceResult{LMDetector: record})
	require.True(t, saved)
	require.Empty(t, reason)
	require.False(t, record.Policy.Applied)
	latest, err := svc.store.lmLatest(ctx, target.Target)
	require.NoError(t, err)
	require.Equal(t, record.RoundID, latest.RoundID)
	policy, err := svc.store.lmPolicyLatest(ctx, target.Target)
	require.NoError(t, err)
	require.Equal(t, old.RoundID, policy.RoundID)
	require.Equal(t, old.RoundID, svc.store.lmCooldown(ctx, target.Target).RoundID)
}
