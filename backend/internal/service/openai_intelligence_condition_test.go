//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/alicebob/miniredis/v2"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

type conditionAccounts struct {
	*intelligenceMemoryAccounts
	writes, clears             int
	beforeClear                func()
	projectionErr              error
	syncs                      int
	clearExceptIntelligenceIDs []int64
}

func (r *conditionAccounts) SetIntelligenceTempUnschedulable(_ context.Context, id int64, model string, state *TempUnschedState, owner string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a := intelligenceSnapshotAccount(r.rows[id])
	var old TempUnschedState
	active := false
	if model == "" {
		json.Unmarshal([]byte(a.TempUnschedulableReason), &old)
		active = a.TempUnschedulableUntil != nil && a.TempUnschedulableUntil.After(time.Now())
	} else {
		limits, _ := a.Extra[modelRateLimitsKey].(map[string]any)
		entry, _ := limits[model].(map[string]any)
		reason, _ := entry["reason"].(string)
		json.Unmarshal([]byte(reason), &old)
		active = a.isRateLimitActiveForKey(model)
	}
	if owner == "" && active || owner != "" && (!active || old.Source != IntelligenceConditionSource || old.TaskID != owner) {
		return false, nil
	}
	raw, _ := json.Marshal(state)
	until := time.Unix(state.UntilUnix, 0)
	if model == "" {
		a.TempUnschedulableUntil = &until
		a.TempUnschedulableReason = string(raw)
	} else {
		a.Extra = maps.Clone(a.Extra)
		if a.Extra == nil {
			a.Extra = map[string]any{}
		}
		limits, _ := a.Extra[modelRateLimitsKey].(map[string]any)
		limits = maps.Clone(limits)
		if limits == nil {
			limits = map[string]any{}
		}
		limits[model] = map[string]any{"reason": string(raw), "rate_limit_reset_at": until.UTC().Format(time.RFC3339)}
		a.Extra[modelRateLimitsKey] = limits
	}
	r.rows[id] = a
	r.writes++
	return true, nil
}
func (r *conditionAccounts) ClearIntelligenceTempUnschedulable(_ context.Context, id int64, model, task string, expectedReason ...string) (bool, error) {
	if r.beforeClear != nil {
		r.beforeClear()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	a := intelligenceSnapshotAccount(r.rows[id])
	_, reason := intelligenceConditionPauseState(a, model)
	var state TempUnschedState
	json.Unmarshal([]byte(reason), &state)
	if state.Source != IntelligenceConditionSource || state.TaskID != task || len(expectedReason) > 0 && reason != expectedReason[0] {
		return false, nil
	}
	if model == "" {
		a.TempUnschedulableUntil = nil
		a.TempUnschedulableReason = ""
	} else {
		a.Extra = maps.Clone(a.Extra)
		limits := maps.Clone(a.Extra[modelRateLimitsKey].(map[string]any))
		delete(limits, model)
		a.Extra[modelRateLimitsKey] = limits
	}
	r.rows[id] = a
	r.clears++
	if len(expectedReason) > 0 {
		r.syncs++
		return true, r.projectionErr
	}
	return true, nil
}
func (r *conditionAccounts) SyncIntelligenceConditionScheduling(context.Context, int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.syncs++
	return r.projectionErr
}
func (r *conditionAccounts) ClearTempUnschedulableExceptIntelligence(_ context.Context, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.clearExceptIntelligenceIDs = append(r.clearExceptIntelligenceIDs, id)
	return nil
}

func (r *conditionAccounts) ClearRateLimit(context.Context, int64) error              { return nil }
func (r *conditionAccounts) ClearAntigravityQuotaScopes(context.Context, int64) error { return nil }
func (r *conditionAccounts) ClearModelRateLimitsExceptIntelligence(context.Context, int64) error {
	return nil
}

func TestIntelligenceConditionOrdinaryTestUsesProtectedClear(t *testing.T) {
	_, limiter, repo, _, _ := conditionFixture(t, "account", "pause", "synthetic-a", 1)
	ctx := context.Background()
	state := &TempUnschedState{Source: IntelligenceConditionSource, TaskID: "active-task", Phase: "pending", UntilUnix: time.Now().Add(time.Minute).Unix()}
	written, err := repo.SetIntelligenceTempUnschedulable(ctx, 91, "", state, "")
	require.NoError(t, err)
	require.True(t, written)
	_, err = limiter.RecoverAccountAfterSuccessfulTest(ctx, 91)
	require.NoError(t, err)
	repo.mu.Lock()
	ids := append([]int64(nil), repo.clearExceptIntelligenceIDs...)
	repo.mu.Unlock()
	require.Equal(t, []int64{91}, ids)
}

func conditionFixture(t *testing.T, scope, action, expected string, threshold int) (*OpenAIIntelligenceService, *RateLimitService, *conditionAccounts, *miniredis.Miniredis, *atomic.Int64) {
	t.Helper()
	ctx := context.Background()
	store, mr := intelligenceTestStore(t)
	store.initLMDetector(t.TempDir())
	cfg := DefaultOpenAIIntelligenceDetectionConfig()
	cfg.Enabled = true
	cfg.GlobalDefaultEnabled = true
	cfg.TriggerMode = IntelligenceTriggerCondition
	cfg.Revision = "condition-test"
	cfg.DegradedModelRules = []OpenAIIntelligenceDegradedModelRule{{RequestModels: []string{"gpt-5.4", "gpt-5.6-sol"}, TargetModels: []string{}}}
	cfg.Rules = []OpenAIIntelligenceDetectionRule{{Model: "gpt-5.4", Mode: IntelligenceModeEnable}, {Model: "gpt-5.6-sol", Mode: IntelligenceModeEnable}}
	cfg.ModelMappings = []OpenAIIntelligenceModelMapping{{Model: "gpt-5.4", ExpectedModelID: expected}, {Model: "gpt-5.6-sol", ExpectedModelID: expected}}
	rule := IntelligenceConditionRule{TempUnschedulableRule: TempUnschedulableRule{ErrorCode: 429, Scope: scope, DurationMinutes: 10}, WindowMinutes: 5, Threshold: threshold, OnTrigger: action}
	cfg.ConditionRules = []IntelligenceConditionRule{rule}
	second := rule
	second.ErrorCode = 502
	cfg.ConditionRules = append(cfg.ConditionRules, second)
	settings, _ := intelligenceTestSettings(t, store, cfg)
	archive := lmTestZIPWithProbability(t, "2026-11-17T19:37:59Z", true, false, .1)
	_, err := settings.UpdateLMDetectorBank(ctx, bytes.NewReader(archive), int64(len(archive)))
	require.NoError(t, err)
	account := intelligenceSchedulingAccount(91)
	account.Credentials = cloneMap(account.Credentials)
	account.Credentials["model_mapping"] = map[string]any{"gpt-5.4": "gpt-5.5", "gpt-5.6-sol": "gpt-5.6-sol"}
	repo := &conditionAccounts{intelligenceMemoryAccounts: &intelligenceMemoryAccounts{rows: map[int64]*Account{91: account}}}
	counter := &atomic.Int64{}
	upstream := &intelligenceConcurrentHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
		counter.Add(1)
		return newJSONResponse(200, "data: "+intelligenceTestSample("actual", lmTestText())+"\n\n"), nil
	}}
	limiter := NewRateLimitService(repo, nil, nil, nil, nil)
	tests := &AccountTestService{httpUpstream: upstream, accountRepo: repo, rateLimitService: limiter}
	svc := NewOpenAIIntelligenceService(settings, store, tests, repo)
	gateway := &OpenAIGatewayService{accountRepo: repo, settingService: settings, rateLimitService: limiter}
	limiter.SetAccountRuntimeBlocker(gateway)
	tests.openaiGatewayService = gateway
	t.Cleanup(svc.Stop)
	return svc, limiter, repo, mr, counter
}

func manualConditionPausedTarget(t *testing.T, svc *OpenAIIntelligenceService, repo *conditionAccounts, scope string) (IntelligenceAccountTarget, string) {
	t.Helper()
	ctx := context.Background()
	cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
	require.NoError(t, err)
	account, err := repo.GetByID(ctx, 91)
	require.NoError(t, err)
	target := intelligenceSupportedTarget(t, svc.settings, account, cfg)
	task := newIntelligenceTask(account.ID, target.Rule.Model, "condition")
	task.setTarget(target)
	task.snapshot.LinkedGroupID = target.Target.LinkedGroupID
	task.complete(nil)
	task.publish(svc)
	model := ""
	if scope == TempUnschedScopeModel {
		model = target.Target.Model
	}
	state := &TempUnschedState{Source: IntelligenceConditionSource, TaskID: task.snapshot.TaskID, Phase: "confirmed", Scope: scope, Model: target.Target.Model, SampleModel: target.Target.Model, UntilUnix: time.Now().Add(time.Hour).Unix()}
	written, err := repo.SetIntelligenceTempUnschedulable(ctx, account.ID, model, state, "")
	require.NoError(t, err)
	require.True(t, written)
	if model == "" {
		svc.rateLimits.notifyAccountSchedulingBlocked(account, time.Unix(state.UntilUnix, 0), IntelligenceConditionSource)
	}
	target.Account, err = repo.GetByID(ctx, account.ID)
	require.NoError(t, err)
	return target, model
}

func manualConditionResult(ctx context.Context, svc *OpenAIIntelligenceService, accountID int64, model string) (IntelligenceManualResult, error) {
	var result IntelligenceManualResult
	err := svc.ManualTest(ctx, accountID, model, func(event string, data any) error {
		if event == "result" {
			result = data.(IntelligenceManualResult)
		}
		return nil
	})
	return result, err
}

func TestIntelligenceManualConditionMatchRecoversOwnedPause(t *testing.T) {
	for _, scope := range []string{TempUnschedScopeAccount, TempUnschedScopeModel} {
		for _, disabled := range []bool{false, true} {
			for _, linked := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/disabled=%t/linked=%t", scope, disabled, linked), func(t *testing.T) {
					svc, limiter, repo, _, counter := conditionFixture(t, scope, "pause", "synthetic-a", 1)
					ctx := context.Background()
					cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
					require.NoError(t, err)
					if linked {
						cfg.LinkedModelRules = []OpenAIIntelligenceLinkedModelRule{{ID: "manual-group", RequestModels: []string{"gpt-5.4", "gpt-5.6-sol"}, BlockedRequestModels: []string{"gpt-5.4", "gpt-5.6-sol"}}}
						intelligenceSaveTestConfig(t, svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, cfg)
					}
					target, model := manualConditionPausedTarget(t, svc, repo, scope)
					cache := &tempUnschedCacheRecorder{}
					limiter.tempUnschedCache = cache
					gateway := svc.tests.openaiGatewayService
					require.True(t, target.Account.isModelRateLimitedWithContext(ctx, target.Rule.Model) || gateway.isOpenAIAccountRequestRuntimeBlocked(target.Account, target.Rule.Model, false))
					if disabled {
						cfg.Enabled = false
						intelligenceSaveTestConfig(t, svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, cfg)
					}
					// An unrelated model's restriction remains in the scheduling snapshot.
					account, err := repo.GetByID(ctx, 91)
					require.NoError(t, err)
					setAccountModelRateLimitSnapshot(account, "independent-upstream", time.Now().Add(time.Hour), "external", time.Now())
					repo.set(account)
					requireManualConditionProjection(t, svc, account, target.Target, true)
					svc.tests.httpUpstream = &intelligenceConcurrentHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
						counter.Add(1)
						fresh, err := repo.GetByID(ctx, 91)
						require.NoError(t, err)
						active, _ := intelligenceConditionPauseState(fresh, model)
						require.True(t, active, "business scheduling stays blocked during the private probe")
						require.True(t, fresh.isModelRateLimitedWithContext(ctx, target.Rule.Model) || gateway.isOpenAIAccountRequestRuntimeBlocked(fresh, target.Rule.Model, false))
						return newJSONResponse(200, "data: "+intelligenceTestSample("actual", lmTestText())+"\n\n"), nil
					}}
					requested := target.Rule.Model
					if linked {
						requested = "gpt-5.6-sol"
					}
					final, err := manualConditionResult(ctx, svc, 91, requested)
					require.NoError(t, err)
					require.True(t, final.Saved)
					require.Empty(t, final.Reason)
					require.NotNil(t, final.Result.LMDetector)
					require.Equal(t, "match", final.Result.LMDetector.Comparison.Status)
					require.True(t, final.Result.LMDetector.Policy.Applied)
					require.Positive(t, counter.Load())
					require.Equal(t, 1, repo.clears)
					fresh, err := repo.GetByID(ctx, 91)
					require.NoError(t, err)
					active, _ := intelligenceConditionPauseState(fresh, model)
					require.False(t, active)
					require.False(t, fresh.isModelRateLimitedWithContext(ctx, target.Rule.Model) || gateway.isOpenAIAccountRequestRuntimeBlocked(fresh, target.Rule.Model, false))
					require.True(t, fresh.isRateLimitActiveForKey("independent-upstream"))
					requireManualConditionProjection(t, svc, fresh, target.Target, false)
					if model == "" {
						require.Equal(t, []int64{91}, cache.deletedIDs)
						require.False(t, gateway.peekOpenAIAccountRuntimeBlock(fresh).blocked)
					}
					policy, err := svc.store.lmPolicyLatest(ctx, target.Target)
					require.NoError(t, err)
					if disabled {
						require.Nil(t, policy, "record-only recovery never enables an automatic policy")
					} else {
						require.Equal(t, final.Result.LMDetector.RoundID, policy.RoundID)
					}
				})
			}
		}
	}
}

func TestIntelligenceManualConditionExpiredTaskUsesRecordedSource(t *testing.T) {
	for _, scope := range []string{TempUnschedScopeAccount, TempUnschedScopeModel} {
		for _, linked := range []bool{false, true} {
			for _, kind := range []string{"same_source", "changed_source", "legacy_expired"} {
				t.Run(fmt.Sprintf("%s/linked=%t/%s", scope, linked, kind), func(t *testing.T) {
					svc, _, repo, _, counter := conditionFixture(t, scope, "pause", "synthetic-a", 1)
					ctx := context.Background()
					cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
					require.NoError(t, err)
					if linked {
						cfg.LinkedModelRules = []OpenAIIntelligenceLinkedModelRule{{ID: "same-upstream", RequestModels: []string{"gpt-5.4", "gpt-5.6-sol"}, BlockedRequestModels: []string{"gpt-5.4", "gpt-5.6-sol"}}}
						intelligenceSaveTestConfig(t, svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, cfg)
					}
					target, model := manualConditionPausedTarget(t, svc, repo, scope)
					account, err := repo.GetByID(ctx, 91)
					require.NoError(t, err)
					_, reason := intelligenceConditionPauseState(account, model)
					var state TempUnschedState
					require.NoError(t, json.Unmarshal([]byte(reason), &state))
					if kind != "legacy_expired" {
						state.RequestModel, state.LinkedGroupID = target.Target.RequestModel, target.Target.LinkedGroupID
					}
					require.NoError(t, svc.store.client.Del(ctx, intelligenceTaskKeyName(state.TaskID)).Err())
					raw, err := json.Marshal(state)
					require.NoError(t, err)
					if model == "" {
						account.TempUnschedulableReason = string(raw)
					} else {
						account.Extra[modelRateLimitsKey].(map[string]any)[model].(map[string]any)["reason"] = string(raw)
					}
					account.Credentials["model_mapping"] = map[string]any{"gpt-5.4": "gpt-5.5", "gpt-5.6-sol": "gpt-5.5"}
					requested := "gpt-5.4"
					if linked {
						requested = "gpt-5.6-sol"
					}
					if kind == "changed_source" {
						requested = "gpt-5.6-sol"
						cfg.Rules = cfg.Rules[1:]
						if linked {
							cfg.LinkedModelRules[0].RequestModels = []string{"gpt-5.6-sol", "gpt-5.4"}
						}
						intelligenceSaveTestConfig(t, svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, cfg)
					}
					repo.set(account)
					final, err := manualConditionResult(ctx, svc, 91, requested)
					require.NoError(t, err)
					fresh, err := repo.GetByID(ctx, 91)
					require.NoError(t, err)
					active, _ := intelligenceConditionPauseState(fresh, model)
					if kind == "same_source" {
						require.True(t, final.Saved)
						require.NotNil(t, final.Result.LMDetector)
						require.True(t, final.Result.LMDetector.Policy.Applied)
						require.False(t, active)
						require.Positive(t, counter.Load())
					} else {
						require.False(t, final.Saved)
						require.True(t, active)
						require.Zero(t, counter.Load())
						require.Zero(t, repo.clears)
						if kind == "legacy_expired" {
							requireManualConditionProjection(t, svc, fresh, target.Target, true)
						}
					}
				})
			}
		}
	}
}

func requireManualConditionProjection(t *testing.T, svc *OpenAIIntelligenceService, account *Account, target IntelligenceTarget, blocked bool) {
	t.Helper()
	cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(context.Background())
	require.NoError(t, err)
	status := buildLMIntelligenceStatuses(context.Background(), svc.settings, svc.store, []*Account{account}, cfg)[account.ID]
	found := false
	for _, model := range status.Models {
		if model.RequestModel == target.RequestModel && model.UpstreamModel == target.Model && !model.RequireCompact {
			found = true
			require.Equal(t, blocked, model.Blocked)
		}
	}
	require.True(t, found)
}

func TestIntelligenceManualConditionRetriesProjectionRecovery(t *testing.T) {
	for _, linked := range []bool{false, true} {
		for _, kind := range []string{"projection", "temp_cache", "expired_task", "clear_unknown"} {
			t.Run(fmt.Sprintf("linked=%t/%s", linked, kind), func(t *testing.T) {
				svc, limiter, repo, _, counter := conditionFixture(t, TempUnschedScopeAccount, "pause", "synthetic-a", 1)
				ctx := context.Background()
				if linked {
					cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
					require.NoError(t, err)
					cfg.LinkedModelRules = []OpenAIIntelligenceLinkedModelRule{{ID: "retry-group", RequestModels: []string{"gpt-5.4", "gpt-5.6-sol"}, BlockedRequestModels: []string{"gpt-5.4", "gpt-5.6-sol"}}}
					intelligenceSaveTestConfig(t, svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, cfg)
				}
				target, _ := manualConditionPausedTarget(t, svc, repo, TempUnschedScopeAccount)
				cache := &tempUnschedCacheRecorder{}
				limiter.tempUnschedCache = cache
				switch kind {
				case "temp_cache":
					cache.deleteErr = fmt.Errorf("temp cache unavailable")
				case "clear_unknown":
					svc.accounts = &lmClearReplyLossAccounts{conditionAccounts: repo, execute: true, unreadable: true}
				default:
					repo.projectionErr = ErrIntelligenceConditionProjection
				}
				run := func() *IntelligenceTaskSnapshot {
					snapshot, reason := svc.StartManualTask(ctx, 91, target.Rule.Model)
					require.Empty(t, reason)
					svc.taskWG.Wait()
					if snapshot.Reused {
						return snapshot
					}
					terminal, err := svc.IntelligenceTask(ctx, 91, snapshot.TaskID)
					require.NoError(t, err)
					return terminal
				}
				first := run()
				require.True(t, first.Saved)
				require.Equal(t, "policy_unconfirmed", first.Reason)
				require.False(t, first.Result.Result.LMDetector.Policy.Applied)
				require.Equal(t, intelligenceConditionRecoveryUnconfirmed, first.Result.Result.LMDetector.Policy.StorageReason)
				fresh, err := repo.GetByID(ctx, 91)
				require.NoError(t, err)
				require.Nil(t, fresh.TempUnschedulableUntil)
				require.True(t, svc.tests.openaiGatewayService.peekOpenAIAccountRuntimeBlock(fresh).blocked)
				require.Nil(t, svc.store.lmCooldown(ctx, target.Target))
				requireManualConditionProjection(t, svc, fresh, target.Target, true)
				calls := counter.Load()
				repo.projectionErr, cache.deleteErr = nil, nil
				svc.accounts = repo
				if kind == "expired_task" {
					require.NoError(t, svc.store.client.Del(ctx, intelligenceTaskKeyName(first.TaskID)).Err())
				}
				second := run()
				if linked {
					require.True(t, second.Reused)
					require.Equal(t, first.TaskID, second.TaskID)
					require.Equal(t, calls, counter.Load(), "a shared period retries synchronization without new samples")
				} else {
					require.True(t, second.Saved)
					require.Empty(t, second.Reason)
					require.True(t, second.Result.Result.LMDetector.Policy.Applied)
				}
				require.False(t, svc.tests.openaiGatewayService.peekOpenAIAccountRuntimeBlock(fresh).blocked)
				require.NotEmpty(t, cache.deletedIDs)
				require.GreaterOrEqual(t, repo.syncs, 2)
				require.Equal(t, 1, repo.clears)
				requireManualConditionProjection(t, svc, fresh, target.Target, false)
			})
		}
	}
}

func TestIntelligenceConditionRuntimeRecoveryPreservesIndependentDeadlines(t *testing.T) {
	for _, localFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("local_first=%t", localFirst), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				gateway := &OpenAIGatewayService{}
				account := intelligenceSchedulingAccount(91)
				localUntil, lmUntil := time.Now().Add(2*time.Minute), time.Now().Add(30*time.Minute)
				local := func() { gateway.BlockAccountScheduling(account, localUntil, openAIAccountRuntimeBlockLocalRuleReason) }
				lm := func() { gateway.BlockAccountScheduling(account, lmUntil, IntelligenceConditionSource) }
				if localFirst {
					local()
					lm()
				} else {
					lm()
					local()
				}
				snapshot := gateway.peekOpenAIAccountRuntimeBlock(account)
				require.Equal(t, lmUntil, snapshot.until)
				gateway.recoverOpenAIIntelligenceRuntimeBlockIfUnchanged(account.ID, snapshot)
				remaining := gateway.peekOpenAIAccountRuntimeBlock(account)
				require.True(t, remaining.blocked)
				require.Equal(t, localUntil, remaining.until)
				require.False(t, remaining.discoveryBlockedAt(time.Now()), "the independent local rule retains its discovery classification")
				account.TempUnschedulableUntil = &localUntil
				require.True(t, gateway.isOpenAIAccountRequestRuntimeBlocked(account, "gpt-5.4", false))
				time.Sleep(2*time.Minute + time.Second)
				require.False(t, gateway.peekOpenAIAccountRuntimeBlock(account).blocked, "the removed LM deadline cannot extend the shorter independent block")
				require.False(t, gateway.isOpenAIAccountRequestRuntimeBlocked(account, "gpt-5.4", false))
			})
		})
	}
}

func TestIntelligenceConditionRuntimeRecoveryKeepsOtherSourceAndNewGeneration(t *testing.T) {
	gateway := &OpenAIGatewayService{}
	account := intelligenceSchedulingAccount(91)
	localUntil := time.Now().Add(time.Minute)
	gateway.BlockAccountScheduling(account, localUntil, openAIAccountRuntimeBlockLocalRuleReason)
	snapshot := gateway.peekOpenAIAccountRuntimeBlock(account)
	gateway.recoverOpenAIIntelligenceRuntimeBlockIfUnchanged(account.ID, snapshot)
	require.Equal(t, snapshot, gateway.peekOpenAIAccountRuntimeBlock(account))
	gateway.BlockAccountScheduling(account, time.Now().Add(30*time.Minute), IntelligenceConditionSource)
	snapshot = gateway.peekOpenAIAccountRuntimeBlock(account)
	gateway.BlockAccountScheduling(account, time.Now().Add(2*time.Minute), openAIAccountRuntimeBlockLocalRuleReason)
	current := gateway.peekOpenAIAccountRuntimeBlock(account)
	gateway.recoverOpenAIIntelligenceRuntimeBlockIfUnchanged(account.ID, snapshot)
	require.Equal(t, current, gateway.peekOpenAIAccountRuntimeBlock(account))
}

func TestIntelligenceManualConditionKeepsIndependentRestrictions(t *testing.T) {
	for _, scope := range []string{TempUnschedScopeAccount, TempUnschedScopeModel} {
		for _, kind := range []string{"external", "other_sample", "other_request", "unknown_owner", "wrong_scope", "wrong_model", "disabled", "shared_runtime", "local_runtime"} {
			t.Run(scope+"/"+kind, func(t *testing.T) {
				svc, _, repo, _, counter := conditionFixture(t, scope, "pause", "synthetic-a", 1)
				target, model := manualConditionPausedTarget(t, svc, repo, scope)
				ctx := context.Background()
				account, err := repo.GetByID(ctx, 91)
				require.NoError(t, err)
				_, reason := intelligenceConditionPauseState(account, model)
				var state TempUnschedState
				require.NoError(t, json.Unmarshal([]byte(reason), &state))
				switch kind {
				case "external":
					state.Source = "external"
				case "other_sample":
					state.SampleModel = "another-upstream"
				case "other_request":
					raw, err := svc.store.client.Get(ctx, intelligenceTaskKeyName(state.TaskID)).Bytes()
					require.NoError(t, err)
					var task IntelligenceTaskSnapshot
					require.NoError(t, json.Unmarshal(raw, &task))
					task.RequestModel = "another-request"
					raw, err = json.Marshal(task)
					require.NoError(t, err)
					require.NoError(t, svc.store.client.Set(ctx, intelligenceTaskKeyName(task.TaskID), raw, time.Hour).Err())
				case "unknown_owner":
					state.TaskID = ""
				case "wrong_scope":
					state.Scope = "invalid"
				case "wrong_model":
					state.Model = "another-model"
					if model == "" {
						state.SampleModel = "another-upstream"
					}
				case "disabled":
					account.Status = "disabled"
				case "shared_runtime":
					svc.tests.openaiGatewayService.BlockAccountScheduling(account, time.Now().Add(2*time.Hour), "authentication")
				case "local_runtime":
					svc.tests.openaiGatewayService.BlockAccountScheduling(account, time.Now().Add(time.Minute), openAIAccountRuntimeBlockLocalRuleReason)
				}
				raw, err := json.Marshal(state)
				require.NoError(t, err)
				if model == "" {
					account.TempUnschedulableReason = string(raw)
				} else {
					account.Extra[modelRateLimitsKey].(map[string]any)[model].(map[string]any)["reason"] = string(raw)
				}
				repo.set(account)
				final, err := manualConditionResult(ctx, svc, 91, target.Rule.Model)
				require.NoError(t, err)
				require.False(t, final.Saved)
				require.NotEmpty(t, final.Reason)
				require.Zero(t, counter.Load())
				require.Zero(t, repo.clears)
				fresh, err := repo.GetByID(ctx, 91)
				require.NoError(t, err)
				active, current := intelligenceConditionPauseState(fresh, model)
				require.True(t, active)
				require.Equal(t, string(raw), current)
				requireManualConditionProjection(t, svc, fresh, target.Target, kind != "external")
			})
		}
	}
}

func TestIntelligenceConditionRequestModelSelectsExactSource(t *testing.T) {
	for _, tc := range []struct {
		name, request, upstream string
		writes, clears          int
		wantProbe               bool
	}{
		{name: "first source strict", request: "gpt-5.4", upstream: "gpt-5.5", writes: 2, wantProbe: true},
		{name: "second source warning", request: "gpt-5.6-sol", upstream: "gpt-5.5", writes: 1, clears: 1, wantProbe: true},
		{name: "unknown shared source", upstream: "gpt-5.5"},
		{name: "known source wrong upstream", request: "gpt-5.6-sol", upstream: "different-upstream"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, limiter, repo, _, counter := conditionFixture(t, "model", "pause", "synthetic-b", 1)
			ctx := context.Background()
			cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
			require.NoError(t, err)
			cfg.DegradedModelRules = []OpenAIIntelligenceDegradedModelRule{
				{RequestModels: []string{"gpt-5.4"}, TargetModels: []string{}},
				{RequestModels: []string{"gpt-5.6-sol"}, TargetModels: []string{"gpt-5.6-luna"}},
			}
			intelligenceSaveTestConfig(t, svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, cfg)
			account, err := repo.GetByID(ctx, 91)
			require.NoError(t, err)
			account.Credentials["model_mapping"] = map[string]any{"gpt-5.4": "gpt-5.5", "gpt-5.6-sol": "gpt-5.5"}
			repo.set(account)
			ctx = WithIntelligenceConditionRequestModel(ctx, tc.request)
			stateCtx, done := openAIAccountStateContext(ctx)
			limiter.tryTempUnschedulable(stateCtx, account, 429, nil, tc.upstream)
			done()
			svc.taskWG.Wait()
			require.Equal(t, tc.writes, repo.writes)
			require.Equal(t, tc.clears, repo.clears)
			history, err := svc.store.lmHistory(context.Background(), 91)
			require.NoError(t, err)
			if tc.wantProbe {
				require.EqualValues(t, 3, counter.Load())
				require.Len(t, history, 1)
				require.Equal(t, tc.request, history[0].RequestModel)
				require.Equal(t, tc.upstream, history[0].UpstreamModel)
			} else {
				require.Zero(t, counter.Load())
				require.Empty(t, history)
			}
		})
	}
}

func TestIntelligenceConditionStreamFailureRetainsAttemptSource(t *testing.T) {
	svc, _, repo, mr, counter := conditionFixture(t, "model", "pause", "synthetic-b", 2)
	cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(context.Background())
	require.NoError(t, err)
	cfg.DegradedModelRules = []OpenAIIntelligenceDegradedModelRule{
		{RequestModels: []string{"gpt-5.4"}, TargetModels: []string{}},
		{RequestModels: []string{"gpt-5.6-sol"}, TargetModels: []string{"gpt-5.6-luna"}},
	}
	intelligenceSaveTestConfig(t, svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, cfg)
	account, err := repo.GetByID(context.Background(), 91)
	require.NoError(t, err)
	account.Credentials["model_mapping"] = map[string]any{"gpt-5.4": "gpt-5.5", "gpt-5.6-sol": "gpt-5.5"}
	repo.set(account)
	gateway := svc.tests.openaiGatewayService
	gateway.cfg = &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}
	type metadataKey struct{}
	base, cancel := context.WithCancel(context.WithValue(context.Background(), metadataKey{}, "route-metadata"))
	defer cancel()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(base)
	var firstAttempt context.Context
	for _, requestModel := range []string{"gpt-5.4", "gpt-5.6-sol"} {
		c.Request = c.Request.WithContext(WithIntelligenceConditionRequestModel(c.Request.Context(), requestModel))
		forwardCtx := WithIntelligenceConditionRequestModel(base, requestModel)
		if firstAttempt == nil {
			firstAttempt = forwardCtx
		}
		require.Equal(t, "route-metadata", c.Request.Context().Value(metadataKey{}))
		require.Equal(t, requestModel, c.Request.Context().Value(intelligenceConditionRequestModelKey{}))
		require.Nil(t, c.Request.Context().Value(intelligenceConditionEventKey{}))
		stream := "event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"model\":\"untrusted-response-name\",\"error\":{\"status_code\":429,\"type\":\"rate_limit_error\",\"message\":\"slow down\"}}}\n\n"
		response := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(stream))}
		_, streamErr := gateway.handleStreamingResponse(forwardCtx, response, c, account, time.Now(), requestModel, "gpt-5.5")
		require.Error(t, streamErr)
		svc.taskWG.Wait()
	}
	require.Equal(t, "gpt-5.4", firstAttempt.Value(intelligenceConditionRequestModelKey{}))
	require.EqualValues(t, 3, counter.Load())
	require.Equal(t, 1, repo.writes)
	require.Equal(t, 1, repo.clears)
	history, err := svc.store.lmHistory(context.Background(), 91)
	require.NoError(t, err)
	require.Len(t, history, 1)
	require.Equal(t, "gpt-5.6-sol", history[0].RequestModel)
	require.Equal(t, "gpt-5.5", history[0].UpstreamModel)
	require.Equal(t, "warn", history[0].Comparison.MismatchAction)
	for _, key := range mr.Keys() {
		if strings.HasPrefix(key, intelligenceLMPrefix+"condition:count:") {
			value, err := mr.Get(key)
			require.NoError(t, err)
			require.Equal(t, "2", value, "each failed attempt contributes one event")
		}
	}
	cancel()
	require.ErrorIs(t, c.Request.Context().Err(), context.Canceled)
	require.ErrorIs(t, firstAttempt.Err(), context.Canceled)
	stateCtx, done := openAIAccountStateContext(c.Request.Context())
	defer done()
	require.NoError(t, stateCtx.Err())
	require.Equal(t, "gpt-5.6-sol", stateCtx.Value(intelligenceConditionRequestModelKey{}))
}

func TestIntelligenceConditionCustomErrorCodeGatePreservesObservation(t *testing.T) {
	for _, customHit := range []bool{false, true} {
		for _, pool := range []bool{false, true} {
			for _, scope := range []string{TempUnschedScopeModel, TempUnschedScopeAccount} {
				t.Run(fmt.Sprintf("custom=%v/pool=%v/scope=%s", customHit, pool, scope), func(t *testing.T) {
					svc, _, accounts, mr, probes := conditionFixture(t, TempUnschedScopeModel, "continue", "synthetic-a", 3)
					ctx := withIntelligenceConditionEvent(WithIntelligenceConditionRequestModel(context.Background(), "gpt-5.4"))
					account, err := accounts.GetByID(ctx, 91)
					require.NoError(t, err)
					account = intelligenceSnapshotAccount(account)
					account.Type = AccountTypeAPIKey
					codes := []any{float64(http.StatusTooManyRequests)}
					if customHit {
						codes = append(codes, float64(http.StatusBadGateway))
					}
					account.Credentials["custom_error_codes_enabled"] = true
					account.Credentials["custom_error_codes"] = codes
					account.Credentials["pool_mode"] = pool
					account.Credentials["temp_unschedulable_enabled"] = true
					account.Credentials["temp_unschedulable_rules"] = []any{map[string]any{
						"error_code": float64(http.StatusBadGateway), "scope": scope, "keywords": []any{"capacity"}, "duration_minutes": float64(30),
					}}
					business := &errorPolicyRepoStub{}
					limiter := NewRateLimitService(business, nil, &config.Config{}, nil, nil)
					limiter.intelligenceService = svc
					gateway := &OpenAIGatewayService{rateLimitService: limiter}
					body := []byte(`{"error":{"message":"capacity unavailable"}}`)
					disabled := gateway.handleOpenAIAccountUpstreamError(ctx, account, http.StatusBadGateway, http.Header{}, body, "gpt-5.5")
					require.Equal(t, customHit, disabled)
					// The same gateway event may reach another condition entry point.
					limiter.observeIntelligenceCondition(ctx, account, http.StatusBadGateway, body, "gpt-5.5")
					svc.taskWG.Wait()
					conditionCounts := 0
					for _, key := range mr.Keys() {
						if strings.HasPrefix(key, intelligenceLMPrefix+"condition:count:") {
							conditionCounts++
							require.Equal(t, "1", svc.store.client.Get(ctx, key).Val())
						}
					}
					require.Equal(t, 1, conditionCounts)
					require.Zero(t, probes.Load())
					require.Zero(t, business.setErrCalls)
					require.False(t, gateway.isOpenAIAccountRuntimeBlocked(account))
					if customHit && scope == TempUnschedScopeModel {
						require.Len(t, business.modelRateLimitCalls, 1)
						require.Equal(t, "gpt-5.5", business.modelRateLimitCalls[0].scope)
					} else {
						require.Empty(t, business.modelRateLimitCalls)
					}
					wantAccountWrites := 0
					if customHit && scope == TempUnschedScopeAccount {
						wantAccountWrites = 1
					}
					require.Equal(t, wantAccountWrites, business.tempCalls)
				})
			}
		}
	}
}

func TestIntelligenceConditionPoolScopeUsesExistingGates(t *testing.T) {
	account := &Account{ID: 91, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Credentials: map[string]any{"pool_mode": true}}
	until := time.Now().Add(time.Minute)
	account.TempUnschedulableUntil = &until
	account.TempUnschedulableReason = "ordinary transient"
	require.True(t, account.IsSchedulable())
	raw, _ := json.Marshal(TempUnschedState{Source: IntelligenceConditionSource, TaskID: "task", Phase: "pending"})
	account.TempUnschedulableReason = string(raw)
	require.False(t, account.IsSchedulable())
	account.TempUnschedulableUntil = nil
	setAccountModelRateLimitSnapshot(account, "gpt-5.5", until, string(raw), time.Now())
	require.True(t, account.isModelRateLimitedWithContext(context.Background(), "gpt-5.5"))
	require.False(t, account.isModelRateLimitedWithContext(context.Background(), "gpt-5.4"))
}

func TestIntelligenceConditionConfig(t *testing.T) {
	cfg := DefaultOpenAIIntelligenceDetectionConfig()
	require.Equal(t, "interval", cfg.TriggerMode)
	require.Empty(t, cfg.ConditionRules)
	cfg.TriggerMode = "condition"
	cfg.ConditionRules = []IntelligenceConditionRule{{TempUnschedulableRule: TempUnschedulableRule{ErrorCode: 429, DurationMinutes: 10, Keywords: []string{" rate LIMIT "}}, WindowMinutes: 5, Threshold: 10}}
	normalized, err := NormalizeOpenAIIntelligenceDetectionConfig(cfg)
	require.NoError(t, err)
	require.Equal(t, "continue", normalized.ConditionRules[0].OnTrigger)
	require.Equal(t, "account", normalized.ConditionRules[0].Scope)
	require.Equal(t, "rate LIMIT", normalized.ConditionRules[0].Keywords[0])
	require.Equal(t, " rate LIMIT ", cfg.ConditionRules[0].Keywords[0])
	normalized.ConditionRules[0].Threshold = 1001
	require.Error(t, normalized.Validate())
}

func TestIntelligenceConditionThresholdAndConcurrentWindow(t *testing.T) {
	svc, limiter, repo, mr, counter := conditionFixture(t, TempUnschedScopeModel, "continue", "synthetic-b", 10)
	account, _ := repo.GetByID(context.Background(), 91)
	for range 9 {
		require.False(t, limiter.tryTempUnschedulable(context.Background(), account, 429, nil, "gpt-5.5"))
	}
	svc.taskWG.Wait()
	require.Zero(t, counter.Load())
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			limiter.tryTempUnschedulable(context.Background(), account, 429, nil, "gpt-5.5")
		}()
	}
	wg.Wait()
	svc.taskWG.Wait()
	require.EqualValues(t, 3, counter.Load())
	// Finishing quickly does not admit later counts in this fixed window.
	limiter.tryTempUnschedulable(context.Background(), account, 429, nil, "gpt-5.5")
	svc.taskWG.Wait()
	require.EqualValues(t, 3, counter.Load())
	history, err := svc.store.lmHistory(context.Background(), 91)
	require.NoError(t, err)
	require.Len(t, history, 1)
	keys := mr.Keys()
	counts := 0
	for _, key := range keys {
		if strings.HasPrefix(key, intelligenceLMPrefix+"condition:count:") {
			counts++
			value, err := mr.Get(key)
			require.NoError(t, err)
			require.Equal(t, "30", value)
		}
	}
	require.Equal(t, 1, counts)
}

type conditionDelayedExpiry struct {
	redis.UniversalClient
	delayed atomic.Bool
	started chan struct{}
	release chan struct{}
}

func (c *conditionDelayedExpiry) Expire(ctx context.Context, key string, ttl time.Duration) *redis.BoolCmd {
	if strings.HasPrefix(key, intelligenceLMPrefix+"condition:count:") && !c.delayed.Swap(true) {
		close(c.started)
		select {
		case <-c.release:
		case <-ctx.Done():
			return redis.NewBoolResult(false, ctx.Err())
		}
	}
	return c.UniversalClient.Expire(ctx, key, ttl)
}

func TestIntelligenceConditionThresholdOvertakesFirstExpiry(t *testing.T) {
	svc, limiter, repo, mr, counter := conditionFixture(t, "model", "continue", "synthetic-b", 10)
	client := &conditionDelayedExpiry{UniversalClient: svc.store.client, started: make(chan struct{}), release: make(chan struct{})}
	svc.store.client = client
	var unblock sync.Once
	defer unblock.Do(func() { close(client.release) })
	account, _ := repo.GetByID(context.Background(), 91)
	firstDone := make(chan struct{})
	go func() {
		defer close(firstDone)
		limiter.tryTempUnschedulable(context.Background(), account, 429, nil, "gpt-5.5")
	}()
	select {
	case <-client.started:
	case <-time.After(3 * time.Second):
		t.Fatal("first EXPIRE was not reached")
	}
	var wg sync.WaitGroup
	for range 19 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			limiter.tryTempUnschedulable(context.Background(), account, 429, nil, "gpt-5.5")
		}()
	}
	wg.Wait()
	svc.taskWG.Wait()
	require.EqualValues(t, 3, counter.Load(), "the sole threshold request must trigger before the first EXPIRE finishes")
	unblock.Do(func() { close(client.release) })
	<-firstDone
	for _, key := range mr.Keys() {
		if strings.HasPrefix(key, intelligenceLMPrefix+"condition:count:") {
			value, err := mr.Get(key)
			require.NoError(t, err)
			require.Equal(t, "20", value)
			require.Greater(t, mr.TTL(key), time.Duration(0))
		}
	}
}

func TestIntelligenceConditionScopesAcrossInstances(t *testing.T) {
	for _, scope := range []string{TempUnschedScopeAccount, TempUnschedScopeModel} {
		t.Run(scope, func(t *testing.T) {
			svc, limiter, repo, _, counter := conditionFixture(t, scope, "continue", "synthetic-b", 1)
			otherLimiter := NewRateLimitService(repo, nil, nil, nil, nil)
			otherTests := *svc.tests
			otherTests.rateLimitService = otherLimiter
			other := NewOpenAIIntelligenceService(svc.settings, svc.store, &otherTests, repo)
			t.Cleanup(other.Stop)
			account, _ := repo.GetByID(context.Background(), 91)
			var wg sync.WaitGroup
			for i := range 20 {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					rate := limiter
					if i%2 == 0 {
						rate = otherLimiter
					}
					status, model := 429, "gpt-5.5"
					if i%3 == 0 {
						status, model = 502, "gpt-5.6-sol"
					}
					rate.tryTempUnschedulable(context.Background(), account, status, nil, model)
				}(i)
			}
			wg.Wait()
			svc.taskWG.Wait()
			other.taskWG.Wait()
			expected := int64(3)
			if scope == TempUnschedScopeModel {
				expected = 6
			}
			require.Equal(t, expected, counter.Load())
		})
	}
}

func TestIntelligenceConditionAccountLeaseSurvivesWindow(t *testing.T) {
	svc, limiter, repo, mr, counter := conditionFixture(t, TempUnschedScopeAccount, "continue", "synthetic-b", 1)
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	svc.tests.httpUpstream = &intelligenceConcurrentHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
		counter.Add(1)
		once.Do(func() { close(started) })
		select {
		case <-release:
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
		return newJSONResponse(200, "data: "+intelligenceTestSample("actual", lmTestText())+"\n\n"), nil
	}}
	otherLimiter := NewRateLimitService(repo, nil, nil, nil, nil)
	otherTests := *svc.tests
	otherTests.rateLimitService = otherLimiter
	other := NewOpenAIIntelligenceService(svc.settings, svc.store, &otherTests, repo)
	t.Cleanup(other.Stop)
	account, _ := repo.GetByID(context.Background(), 91)
	limiter.tryTempUnschedulable(context.Background(), account, 429, nil, "gpt-5.5")
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("no condition probe")
	}
	mr.FastForward(6 * time.Minute)
	otherLimiter.tryTempUnschedulable(context.Background(), account, 502, nil, "gpt-5.6-sol")
	other.taskWG.Wait()
	require.EqualValues(t, 1, counter.Load())
	close(release)
	svc.taskWG.Wait()
	require.EqualValues(t, 3, counter.Load())
}

func TestIntelligenceConditionDiscardClearsOnlyOwnedPause(t *testing.T) {
	for _, scope := range []string{"account", "model"} {
		for _, tc := range []struct {
			name, clearFailure  string
			replaced, leaseLost bool
		}{
			{name: "owned"},
			{name: "replaced", replaced: true},
			{name: "owned_lease_lost", leaseLost: true},
			{name: "replaced_lease_lost", replaced: true, leaseLost: true},
			{name: "clear_failed", clearFailure: "failed"},
			{name: "clear_reply_lost", clearFailure: "committed"},
		} {
			t.Run(fmt.Sprintf("%s/%s", scope, tc.name), func(t *testing.T) {
				svc, _, repo, _, _ := conditionFixture(t, scope, "pause", "synthetic-a", 1)
				ctx := context.Background()
				cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
				require.NoError(t, err)
				account, err := repo.GetByID(ctx, 91)
				require.NoError(t, err)
				target := intelligenceSupportedTarget(t, svc.settings, account, cfg)
				model := ""
				if scope == "model" {
					model = target.Target.Model
				}
				owner := "owner"
				if tc.replaced {
					owner = "newer"
				}
				written, err := repo.SetIntelligenceTempUnschedulable(ctx, 91, model, &TempUnschedState{Source: IntelligenceConditionSource, TaskID: owner, UntilUnix: time.Now().Add(time.Hour).Unix()}, "")
				require.NoError(t, err)
				require.True(t, written)
				reset := time.Now().Add(time.Hour)
				repo.mu.Lock()
				limited := intelligenceSnapshotAccount(repo.rows[91])
				limited.RateLimitResetAt = &reset
				repo.rows[91] = limited
				repo.mu.Unlock()
				run := &intelligenceConditionRun{Rule: cfg.ConditionRules[0], TaskID: "owner", Paused: true, UpstreamModel: target.Target.Model}
				ctx = context.WithValue(ctx, intelligenceConditionKey{}, run)
				ctx, release, owned := svc.acquireIntelligenceRoute(ctx, target.Target)
				require.True(t, owned)
				defer release()
				if tc.leaseLost {
					require.NoError(t, svc.store.client.Set(ctx, intelligenceRouteLeaseKey(target.Target), "new-owner", time.Hour).Err())
				}
				if tc.clearFailure != "" {
					svc.accounts = &lmClearReplyLossAccounts{conditionAccounts: repo, execute: tc.clearFailure == "committed"}
				}
				result := lmPolicyTestResult(target.Target, "discarded", time.Now())
				result.Execution.Status, result.Execution.Reason = "discarded", "account_rate_limited"
				result.Analysis = LMDetectorAnalysis{Status: "unscorable"}
				result.Comparison.Status = "unknown"
				_, saved, reason := svc.finishLMResult(ctx, target, IntelligenceResult{LMDetector: result})
				require.False(t, saved)
				wantReason := "account_rate_limited"
				if tc.leaseLost {
					wantReason = "lease_lost"
				} else if tc.clearFailure == "failed" {
					wantReason = "condition_cleanup_unconfirmed"
					require.Equal(t, wantReason, result.Policy.StorageReason)
				}
				require.Equal(t, wantReason, reason)
				require.Equal(t, "discarded", result.Execution.Status)
				require.Equal(t, "account_rate_limited", result.Execution.Reason)
				fresh, err := repo.GetByID(ctx, 91)
				require.NoError(t, err)
				require.True(t, fresh.IsRateLimited())
				require.True(t, fresh.RateLimitResetAt.Equal(reset))
				if tc.replaced || tc.clearFailure == "failed" {
					require.Zero(t, repo.clears)
				} else {
					require.Equal(t, 1, repo.clears)
				}
				require.Zero(t, svc.store.client.Exists(ctx, lmResultKey(target.Target), lmPolicyResultKey(target.Target), lmHistoryKey(91)).Val())
			})
		}
	}
}

func TestIntelligenceConditionActionsAndOwnership(t *testing.T) {
	cases := []struct {
		name, scope, action, expected string
		failure, replaced, warn       bool
		writes, clears                int
	}{
		{name: "continue healthy", scope: "model", action: "continue", expected: "synthetic-a"},
		{name: "continue abnormal", scope: "model", action: "continue", expected: "synthetic-b", writes: 1},
		{name: "pause account healthy", scope: "account", action: "pause", expected: "synthetic-a", writes: 1, clears: 1},
		{name: "pause model abnormal", scope: "model", action: "pause", expected: "synthetic-b", writes: 2},
		{name: "pause failed", scope: "account", action: "pause", expected: "synthetic-a", failure: true, writes: 1},
		{name: "pause replaced", scope: "account", action: "pause", expected: "synthetic-a", replaced: true, writes: 1},
		{name: "continue warning", scope: "model", action: "continue", expected: "synthetic-b", warn: true},
		{name: "pause account warning", scope: "account", action: "pause", expected: "synthetic-b", warn: true, writes: 1, clears: 1},
		{name: "pause model warning", scope: "model", action: "pause", expected: "synthetic-b", warn: true, writes: 1, clears: 1},
		{name: "warning pause replaced", scope: "account", action: "pause", expected: "synthetic-b", warn: true, replaced: true, writes: 1},
		{name: "warning evidence failed", scope: "account", action: "pause", expected: "synthetic-b", warn: true, failure: true, writes: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, limiter, repo, _, counter := conditionFixture(t, tc.scope, tc.action, tc.expected, 1)
			if tc.warn {
				cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(context.Background())
				require.NoError(t, err)
				cfg.DegradedModelRules = []OpenAIIntelligenceDegradedModelRule{{RequestModels: []string{"gpt-5.4", "gpt-5.6-sol"}, TargetModels: []string{"gpt-5.6-luna"}}}
				intelligenceSaveTestConfig(t, svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, cfg)
			}
			if tc.failure {
				svc.tests.httpUpstream = &intelligenceConcurrentHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
					counter.Add(1)
					return newJSONResponse(400, `{"error":{"message":"invalid"}}`), nil
				}}
			}
			if tc.replaced {
				repo.beforeClear = func() {
					repo.mu.Lock()
					defer repo.mu.Unlock()
					a := *repo.rows[91]
					until := time.Now().Add(time.Hour)
					a.TempUnschedulableUntil = &until
					a.TempUnschedulableReason = `{"source":"external","task_id":"newer","phase":"pending"}`
					if tc.warn {
						a.TempUnschedulableReason = `{"source":"lm-detector","task_id":"newer","phase":"pending"}`
					}
					repo.rows[91] = &a
				}
			}
			account, _ := repo.GetByID(context.Background(), 91)
			limiter.tryTempUnschedulable(context.Background(), account, 429, nil, "gpt-5.5")
			svc.taskWG.Wait()
			require.Equal(t, tc.writes, repo.writes)
			require.Equal(t, tc.clears, repo.clears)
			if tc.action == "pause" && !tc.failure {
				require.EqualValues(t, 3, counter.Load(), "this fixture remains below the early-stop thresholds")
			}
			fresh, _ := repo.GetByID(context.Background(), 91)
			if tc.replaced {
				if tc.warn {
					require.Contains(t, fresh.TempUnschedulableReason, IntelligenceConditionSource)
					require.Contains(t, fresh.TempUnschedulableReason, "newer")
				} else {
					require.Contains(t, fresh.TempUnschedulableReason, "external")
				}
			}
			if tc.warn && !tc.failure {
				history, err := svc.store.lmHistory(context.Background(), 91)
				require.NoError(t, err)
				require.NotEmpty(t, history)
				require.Equal(t, LMDetectorComparison{Status: "mismatch", MismatchAction: "warn"}, history[0].Comparison)
				if tc.action == "continue" {
					require.False(t, history[0].Policy.Applied)
				}
			}
			if tc.clears > 0 {
				require.Nil(t, fresh.TempUnschedulableUntil)
				require.False(t, fresh.isRateLimitActiveForKey("gpt-5.5"))
				require.True(t, fresh.IsSchedulable())
			}
			if tc.failure {
				var state TempUnschedState
				require.NoError(t, json.Unmarshal([]byte(fresh.TempUnschedulableReason), &state))
				require.Equal(t, "pending", state.Phase)
				require.EqualValues(t, 600, state.UntilUnix-state.TriggeredAtUnix)
			}
		})
	}
}

func TestIntelligenceConditionExcelPauseRecovers(t *testing.T) {
	svc, limiter, repo, _, counter := conditionFixture(t, "account", "pause", "synthetic-a", 1)
	ctx := context.Background()
	account, _ := repo.GetByID(ctx, 91)
	parent := intelligenceSchedulingAccount(92)
	account.ParentAccountID = &parent.ID
	account.UpstreamProtocol = UpstreamProtocolExcel
	repo.set(parent)
	repo.set(account)
	require.False(t, limiter.tryExcelLocalTempUnschedulable(ctx, account, 429, nil, "gpt-5.5"))
	svc.taskWG.Wait()
	require.EqualValues(t, 3, counter.Load())
	require.Equal(t, 1, repo.writes)
	require.Equal(t, 1, repo.clears)
	fresh, _ := repo.GetByID(ctx, 91)
	require.Nil(t, fresh.TempUnschedulableUntil)
}

func conditionCapacityRule(t *testing.T, svc *OpenAIIntelligenceService) {
	t.Helper()
	cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(context.Background())
	require.NoError(t, err)
	rule := cfg.ConditionRules[0]
	rule.ErrorCode = 529
	rule.Keywords = []string{"capacity overloaded"}
	cfg.ConditionRules = []IntelligenceConditionRule{rule}
	intelligenceSaveTestConfig(t, svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, cfg)
}

func conditionCapacityCounts(t *testing.T, mr *miniredis.Miniredis) map[string]string {
	t.Helper()
	counts := map[string]string{}
	for _, key := range mr.Keys() {
		if strings.HasPrefix(key, intelligenceLMPrefix+"condition:count:") {
			value, err := mr.Get(key)
			require.NoError(t, err)
			counts[key] = value
		}
	}
	return counts
}

func TestIntelligenceConditionCapacityHTTP(t *testing.T) {
	svc, _, repo, mr, counter := conditionFixture(t, "model", "continue", "synthetic-a", 2)
	conditionCapacityRule(t, svc)
	account, err := repo.GetByID(context.Background(), 91)
	require.NoError(t, err)
	gateway := svc.tests.openaiGatewayService
	for i, body := range []string{
		`{"error":{"code":"server_is_overloaded","message":"try again"},"metadata":{"message":"capacity overloaded"}}`,
		`{"error":{"code":"server_is_overloaded","message":"capacity overloaded"}}`,
		`{"error":{"code":"server_is_overloaded","message":"capacity overloaded"}}`,
		`{"error":{"code":"server_is_overloaded","message":"capacity overloaded"}}`,
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx := WithIntelligenceConditionRequestModel(context.Background(), "gpt-5.4")
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)
		err := gateway.handleFailoverErrorResponsePassthrough(ctx,
			&http.Response{StatusCode: 529, Header: http.Header{}}, c, account,
			[]byte(`{"model":"gpt-5.5"}`), []byte(body), false)
		var failover *UpstreamFailoverError
		require.ErrorAs(t, err, &failover)
		require.Equal(t, 529, failover.StatusCode)
		require.Equal(t, 529, c.GetInt(OpsUpstreamStatusCodeKey))
		require.True(t, failover.RequestScopedTransient)
		require.True(t, failover.RetryableOnSameAccount)
		require.False(t, gateway.isOpenAIAccountRuntimeBlocked(account))
		require.False(t, c.Writer.Written())
		svc.taskWG.Wait()
		if i < 2 {
			require.Zero(t, counter.Load())
		} else {
			require.EqualValues(t, 3, counter.Load())
		}
	}
	for _, count := range conditionCapacityCounts(t, mr) {
		require.Equal(t, "3", count)
	}
	require.Len(t, conditionCapacityCounts(t, mr), 1)
	require.Zero(t, repo.writes)
}

func TestIntelligenceConditionCapacityAttempt(t *testing.T) {
	svc, limiter, repo, mr, counter := conditionFixture(t, "model", "continue", "synthetic-b", 10)
	conditionCapacityRule(t, svc)
	account, err := repo.GetByID(context.Background(), 91)
	require.NoError(t, err)
	account.Credentials["temp_unschedulable_enabled"] = true
	account.Credentials["temp_unschedulable_rules"] = []any{map[string]any{
		"error_code": 529, "keywords": []any{"capacity overloaded"},
		"duration_minutes": 5, "scope": TempUnschedScopeModel,
	}}
	rulesRepo := &modelNotFoundAccountRepoStub{}
	limiter.accountRepo = rulesRepo
	gateway := svc.tests.openaiGatewayService
	body := []byte(`{"error":{"code":"server_is_overloaded","message":"capacity overloaded"}}`)
	base, cancel := context.WithCancel(WithIntelligenceConditionRequestModel(context.Background(), "gpt-5.4"))
	cancel()
	for range 2 {
		// Separate actual HTTP attempts independently create their bounded state context.
		outcome := gateway.handleOpenAIAccountUpstreamErrorOutcome(base, account, 529, nil, body, false, "gpt-5.5")
		require.True(t, outcome.shouldDisable, "the existing explicit model cooldown still applies")
		require.False(t, gateway.isOpenAIAccountRuntimeBlocked(account))
	}
	require.Len(t, rulesRepo.modelRateLimitCalls, 2)
	require.Zero(t, rulesRepo.tempCalls)
	counts := conditionCapacityCounts(t, mr)
	require.Len(t, counts, 1)
	for _, count := range counts {
		require.Equal(t, "2", count, "capacity observation and the legacy model-rule entry share one event")
	}
	svc.taskWG.Wait()
	require.Zero(t, counter.Load())
	stateCtx, done := openAIAccountStateContext(base)
	defer done()
	require.NoError(t, stateCtx.Err())
	require.Equal(t, "gpt-5.4", stateCtx.Value(intelligenceConditionRequestModelKey{}))
	deadline, bounded := stateCtx.Deadline()
	require.True(t, bounded)
	require.WithinDuration(t, time.Now().Add(openAIAccountStateUpdateTimeout), deadline, time.Second)
}

func TestIntelligenceConditionCapacitySSE(t *testing.T) {
	for _, tc := range []struct {
		name, payload string
		want, written bool
	}{
		{"explicit", `{"type":"response.failed","response":{"error":{"status_code":529,"code":"server_is_overloaded","message":"capacity overloaded"}}}`, true, false},
		{"implicit", `{"type":"response.failed","response":{"error":{"code":"server_is_overloaded","message":"capacity overloaded"}}}`, true, false},
		{"written", `{"type":"response.failed","response":{"error":{"code":"server_is_overloaded","message":"capacity overloaded"}}}`, true, true},
		{"explicit_503_capacity", `{"type":"response.failed","response":{"error":{"status_code":503,"code":"server_is_overloaded","message":"capacity overloaded"}}}`, false, false},
		{"non_capacity_503", `{"type":"response.failed","response":{"error":{"status_code":503,"code":"server_error","message":"unavailable"}}}`, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, _, repo, mr, counter := conditionFixture(t, "model", "continue", "synthetic-a", 1)
			conditionCapacityRule(t, svc)
			account, err := repo.GetByID(context.Background(), 91)
			require.NoError(t, err)
			gateway := svc.tests.openaiGatewayService
			gateway.cfg = &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			ctx := WithIntelligenceConditionRequestModel(context.Background(), "gpt-5.4")
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)
			stream := "data: " + tc.payload + "\n\n"
			if tc.written {
				stream = "data: {\"type\":\"response.output_text.delta\",\"delta\":\"visible output\"}\n\n" + stream
			}
			response := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(stream))}
			_, streamErr := gateway.handleStreamingResponse(ctx, response, c, account, time.Now(), "gpt-5.4", "gpt-5.5")
			require.Error(t, streamErr)
			svc.taskWG.Wait()
			if tc.want {
				require.EqualValues(t, 3, counter.Load())
				require.Len(t, conditionCapacityCounts(t, mr), 1)
			} else {
				require.Zero(t, counter.Load())
				require.Empty(t, conditionCapacityCounts(t, mr))
			}
			require.False(t, gateway.isOpenAIAccountRuntimeBlocked(account))
			if tc.written {
				require.Equal(t, http.StatusOK, recorder.Code)
				require.Contains(t, recorder.Body.String(), "visible output")
				require.Contains(t, recorder.Body.String(), "response.failed")
			} else {
				var failover *UpstreamFailoverError
				require.ErrorAs(t, streamErr, &failover)
				if tc.want || tc.name == "explicit_503_capacity" {
					require.True(t, failover.RequestScopedTransient)
					require.True(t, failover.RetryableOnSameAccount)
					require.Equal(t, http.StatusServiceUnavailable, failover.ClientStatusCode)
				}
			}
		})
	}
}

type conditionWSConn struct{ *stagedPassthroughConn }

func (c *conditionWSConn) WriteJSON(ctx context.Context, value any) error {
	body, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return c.WriteFrame(ctx, coderws.MessageText, body)
}

type conditionWSDialer struct{}

func (*conditionWSDialer) Dial(context.Context, string, http.Header, string) (openAIWSClientConn, int, http.Header, error) {
	return nil, 529, http.Header{}, &openAIWSHandshakeError{Body: []byte(`{"error":{"code":"server_is_overloaded","message":"capacity overloaded"}}`), Err: fmt.Errorf("HTTP 529")}
}

func TestIntelligenceConditionCapacityWS(t *testing.T) {
	for _, mode := range []string{OpenAIWSIngressModeCtxPool, OpenAIWSIngressModePassthrough} {
		t.Run(mode+"_handshake", func(t *testing.T) {
			svc, limiter, repo, mr, counter := conditionFixture(t, "model", "continue", "synthetic-a", 2)
			conditionCapacityRule(t, svc)
			account, err := repo.GetByID(context.Background(), 91)
			require.NoError(t, err)
			account.Type = AccountTypeAPIKey
			account.Concurrency = 1
			account.Credentials["api_key"] = "sk-test"
			account.Credentials["model_mapping"] = map[string]any{"gpt-5.4": "gpt-5.5", "gpt-5.6-sol": "gpt-5.5"}
			account.Extra = map[string]any{"openai_apikey_responses_websockets_v2_mode": mode}
			repo.set(account)
			gateway := newPassthroughLifecycleService(passthroughLifecycleConfig(), newStagedPassthroughConn())
			gateway.accountRepo, gateway.rateLimitService, gateway.settingService = repo, limiter, svc.settings
			gateway.openaiWSPassthroughDialer = &conditionWSDialer{}
			gateway.openaiWSPool = newOpenAIWSConnPool(gateway.cfg)
			gateway.openaiWSPool.setClientDialerForTest(&conditionWSDialer{})
			defer gateway.openaiWSPool.Close()
			for i := range 2 {
				ctx, cancel := context.WithCancel(context.Background())
				server, serverDone := startPassthroughHookRecordingServer(t, ctx, gateway, account, &OpenAIWSIngressHooks{
					MapRequestModel: func(int, string) (string, error) { return "gpt-5.5", nil },
				})
				client := dialPassthroughLifecycleClientWithPayload(t, server, `{"type":"response.create","model":"gpt-5.6-sol","stream":false}`)
				select {
				case err := <-serverDone:
					var failover *UpstreamFailoverError
					require.ErrorAs(t, err, &failover)
					require.Equal(t, 529, failover.StatusCode)
					require.False(t, failover.RetryableOnSameAccount, "the existing dial retry policy is preserved")
				case <-time.After(3 * time.Second):
					t.Fatal("WS handshake failure was not returned")
				}
				_ = client.CloseNow()
				cancel()
				server.Close()
				svc.taskWG.Wait()
				if i == 0 {
					require.Zero(t, counter.Load())
				} else {
					require.EqualValues(t, 3, counter.Load())
				}
			}
			counts := conditionCapacityCounts(t, mr)
			require.Len(t, counts, 1)
			for key, count := range counts {
				require.Contains(t, key, intelligenceHash([]byte("gpt-5.5")))
				require.Equal(t, "2", count)
			}
			history, err := svc.store.lmHistory(context.Background(), 91)
			require.NoError(t, err)
			require.Len(t, history, 1)
			require.Equal(t, "gpt-5.6-sol", history[0].RequestModel)
			require.Equal(t, "gpt-5.5", history[0].UpstreamModel)
			require.Zero(t, repo.writes)
		})
		t.Run(mode, func(t *testing.T) {
			svc, limiter, repo, mr, counter := conditionFixture(t, "model", "continue", "synthetic-a", 2)
			conditionCapacityRule(t, svc)
			account, err := repo.GetByID(context.Background(), 91)
			require.NoError(t, err)
			// The actual per-turn wire model differs from the session's first model.
			account.Type = AccountTypeAPIKey
			account.Concurrency = 1
			account.Credentials["api_key"] = "sk-test"
			account.Extra = map[string]any{"openai_apikey_responses_websockets_v2_mode": mode}
			repo.set(account)
			upstream := &conditionWSConn{newStagedPassthroughConn()}
			gateway := newPassthroughLifecycleService(passthroughLifecycleConfig(), upstream.stagedPassthroughConn)
			gateway.openaiWSPassthroughDialer = &stagedPassthroughDialer{conn: upstream}
			gateway.cfg.Gateway.OpenAIWS.MaxConnsPerAccount = 1
			gateway.cfg.Gateway.OpenAIWS.MaxIdlePerAccount = 1
			gateway.accountRepo, gateway.rateLimitService, gateway.settingService = repo, limiter, svc.settings
			gateway.openaiWSPool = newOpenAIWSConnPool(gateway.cfg)
			gateway.openaiWSPool.setClientDialerForTest(&stagedPassthroughDialer{conn: upstream})
			defer gateway.openaiWSPool.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			turnDone := make(chan struct{}, 4)
			server, serverDone := startPassthroughHookRecordingServer(t, ctx, gateway, account, &OpenAIWSIngressHooks{
				MapRequestModel: func(_ int, model string) (string, error) { return account.GetMappedModel(model), nil },
				AfterTurn:       func(int, *OpenAIForwardResult, error) { turnDone <- struct{}{} },
			})
			defer server.Close()
			client, _, err := coderws.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
			require.NoError(t, err)
			defer client.CloseNow()
			observeMarker := func(marker string) {
				upstream.Send(fmt.Sprintf(`{"type":"response.metadata","condition_marker":%q}`, marker))
				for range 4 {
					body, err := readPassthroughLifecycleFrame(t, client, 3*time.Second)
					require.NoError(t, err)
					if strings.Contains(string(body), marker) {
						return
					}
				}
				t.Fatal("WS observation marker was not delivered")
			}
			for i, requestModel := range []string{"gpt-5.4", "gpt-5.6-sol", "gpt-5.4", "gpt-5.6-sol"} {
				writeCtx, done := context.WithTimeout(ctx, 3*time.Second)
				err := client.Write(writeCtx, coderws.MessageText, []byte(fmt.Sprintf(`{"type":"response.create","model":%q}`, requestModel)))
				done()
				require.NoError(t, err)
				select {
				case wire := <-upstream.writes:
					require.Contains(t, string(wire), account.GetMappedModel(requestModel))
				case err := <-serverDone:
					t.Fatalf("WS failed before upstream write: %v", err)
				case <-time.After(3 * time.Second):
					t.Fatal("WS request was not forwarded upstream")
				}
				id := fmt.Sprintf("resp_condition_%d", i)
				if i == 1 && mode == OpenAIWSIngressModePassthrough {
					upstream.Send(`{"type":"error","response":{"id":"resp_condition_0"},"error":{"status_code":529,"code":"server_is_overloaded","message":"capacity overloaded"}}`)
					observeMarker("late-previous-response")
					counts := conditionCapacityCounts(t, mr)
					require.Len(t, counts, 1, "a previous response cannot count under the accepted turn before response.created")
					for _, count := range counts {
						require.Equal(t, "1", count)
					}
				}
				if mode == OpenAIWSIngressModePassthrough {
					upstream.Send(fmt.Sprintf(`{"type":"response.created","response":{"id":%q}}`, id))
				}
				if i == 1 && mode == OpenAIWSIngressModePassthrough {
					upstream.Send(`{"type":"error","response":{"id":"resp_unknown"},"error":{"status_code":529,"code":"server_is_overloaded","message":"capacity overloaded"}}`)
					observeMarker("unrelated-response")
					counts := conditionCapacityCounts(t, mr)
					require.Len(t, counts, 1, "an unrelated response cannot consume the current event")
					for _, count := range counts {
						require.Equal(t, "1", count)
					}
				}
				status := `"status_code":529,`
				if i == 3 {
					status = ""
				}
				if i == 0 {
					upstream.Send(fmt.Sprintf(`{"type":"error","response":{"id":%q},"error":{"status_code":529,"code":"server_error","message":"capacity overloaded"}}`, id))
					frames := 1
					if mode == OpenAIWSIngressModePassthrough {
						frames = 2
					}
					for range frames {
						_, err := readPassthroughLifecycleFrame(t, client, 3*time.Second)
						require.NoError(t, err)
					}
					counts := conditionCapacityCounts(t, mr)
					require.Len(t, counts, 1, "a bare error is observed without response.failed")
					for _, count := range counts {
						require.Equal(t, "1", count)
					}
					if mode == OpenAIWSIngressModePassthrough {
						upstream.Send(fmt.Sprintf(`{"type":"response.completed","response":{"id":%q,"usage":{"input_tokens":0,"output_tokens":0}}}`, id))
						_, err := readPassthroughLifecycleFrame(t, client, 3*time.Second)
						require.NoError(t, err)
					}
				} else {
					upstream.Send(fmt.Sprintf(`{"type":"error","response":{"id":%q},"error":{%s"code":"server_is_overloaded","message":"capacity overloaded"}}`, id, status))
					upstream.Send(fmt.Sprintf(`{"type":"response.failed","response":{"id":%q,"error":{%s"code":"server_is_overloaded","message":"capacity overloaded"}}}`, id, status))
					frames := 1
					if mode == OpenAIWSIngressModePassthrough {
						frames = 3
						if i == 1 {
							frames = 2
						}
					}
					for range frames {
						_, err := readPassthroughLifecycleFrame(t, client, 3*time.Second)
						require.NoError(t, err)
					}
				}
				select {
				case <-turnDone:
				case <-time.After(3 * time.Second):
					t.Fatal("WS turn did not complete")
				}
				svc.taskWG.Wait()
				if i < 2 {
					require.Zero(t, counter.Load(), "paired frames and adjacent models cannot consume another attempt's threshold")
				} else {
					require.EqualValues(t, 3, counter.Load())
				}
			}
			counts := conditionCapacityCounts(t, mr)
			require.Len(t, counts, 2)
			for key, count := range counts {
				if strings.Contains(key, intelligenceHash([]byte("gpt-5.5"))) {
					require.Equal(t, "2", count)
				} else {
					require.Contains(t, key, intelligenceHash([]byte("gpt-5.6-sol")))
					require.Equal(t, "1", count, "implicit WS overload keeps its existing status semantics")
				}
			}
			history, err := svc.store.lmHistory(ctx, 91)
			require.NoError(t, err)
			require.Len(t, history, 1)
			require.Equal(t, "gpt-5.4", history[0].RequestModel)
			require.Equal(t, "gpt-5.5", history[0].UpstreamModel)
			require.Zero(t, repo.writes)
			require.False(t, gateway.isOpenAIAccountRuntimeBlocked(account))
			_ = client.CloseNow()
			select {
			case <-serverDone:
			case <-time.After(3 * time.Second):
				t.Fatal("WS server did not exit")
			}
		})
	}
}

func TestIntelligenceConditionCapacityAdmission(t *testing.T) {
	for _, gate := range []string{"detector", "account_test", "concurrency", "linked_period", "health", "proxy_pool_member"} {
		t.Run(gate, func(t *testing.T) {
			svc, _, repo, mr, counter := conditionFixture(t, "model", "pause", "synthetic-b", 1)
			conditionCapacityRule(t, svc)
			account, err := repo.GetByID(context.Background(), 91)
			require.NoError(t, err)
			ctx := WithIntelligenceConditionRequestModel(context.Background(), "gpt-5.4")
			switch gate {
			case "detector":
				ctx = context.WithValue(ctx, intelligenceSourceKey{}, "condition")
			case "account_test":
				ctx = context.WithValue(ctx, accountTestModelAuditKey{}, &accountTestModelAudit{})
			case "proxy_pool_member":
				account.Proxy = &Proxy{Protocol: ProxyProtocolPool, PoolSwitchOnStatus: true, PoolSwitchStatusCodes: []int{529}}
			case "concurrency":
				cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
				require.NoError(t, err)
				cfg.AutoMaxTasksPerAccount = 1
				intelligenceSaveTestConfig(t, svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, cfg)
				svc.autoRunning = map[int64]int{91: 1}
			case "linked_period":
				cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
				require.NoError(t, err)
				cfg.LinkedModelRules = []OpenAIIntelligenceLinkedModelRule{{ID: "capacity-group", RequestModels: []string{"gpt-5.4", "gpt-5.6-sol"}}}
				intelligenceSaveTestConfig(t, svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, cfg)
				period, err := json.Marshal(IntelligenceLinkedPeriod{GroupID: "capacity-group", TaskID: "existing", Status: "completed", NextAllowedAt: time.Now().Add(time.Hour)})
				require.NoError(t, err)
				require.NoError(t, svc.store.client.Set(ctx, intelligenceLinkedPeriodKey(91, "capacity-group"), period, time.Hour).Err())
			case "health":
				fresh := *account
				fresh.Status = StatusError
				repo.set(&fresh)
			}
			outcome := svc.tests.openaiGatewayService.handleOpenAIAccountUpstreamErrorOutcome(ctx, account, 529, nil,
				[]byte(`{"error":{"code":"server_is_overloaded","message":"capacity overloaded"}}`), false, "gpt-5.5")
			require.False(t, outcome.shouldDisable)
			svc.taskWG.Wait()
			require.Zero(t, counter.Load())
			require.Zero(t, repo.writes)
			require.Zero(t, repo.clears)
			counts := conditionCapacityCounts(t, mr)
			if gate == "detector" || gate == "account_test" || gate == "proxy_pool_member" {
				require.Empty(t, counts)
			} else {
				require.Len(t, counts, 1)
				for _, count := range counts {
					require.Equal(t, "1", count, "the threshold is reached before the original admission gate rejects")
				}
			}
			history, err := svc.store.lmHistory(context.Background(), 91)
			require.NoError(t, err)
			require.Empty(t, history)
		})
	}
}

func TestIntelligenceConditionEntriesAndExclusions(t *testing.T) {
	svc, limiter, repo, mr, counter := conditionFixture(t, "model", "continue", "synthetic-b", 10)
	account, _ := repo.GetByID(context.Background(), 91)
	ctx := withIntelligenceConditionEvent(context.Background())
	limiter.tryTempUnschedulable(ctx, account, 429, nil, "gpt-5.5")
	limiter.tryTempUnschedulable(ctx, account, 429, nil, "gpt-5.5")
	parentID := int64(92)
	excel := *account
	excel.ParentAccountID = &parentID
	excel.UpstreamProtocol = UpstreamProtocolExcel
	limiter.tryExcelLocalTempUnschedulable(context.Background(), &excel, 429, nil, "gpt-5.5")
	limiter.tryTempUnschedulable(context.WithValue(context.Background(), intelligenceSourceKey{}, "condition"), account, 429, nil, "gpt-5.5")
	limiter.tryTempUnschedulable(context.WithValue(context.Background(), accountTestModelAuditKey{}, &accountTestModelAudit{}), account, 429, nil, "gpt-5.5")
	mr.SetError("Redis unavailable")
	limiter.tryTempUnschedulable(context.Background(), account, 429, nil, "gpt-5.5")
	mr.SetError("")
	svc.runRound(context.Background())
	svc.taskWG.Wait()
	require.Zero(t, counter.Load())
	require.Zero(t, repo.lists)
	for _, key := range mr.Keys() {
		if strings.HasPrefix(key, intelligenceLMPrefix+"condition:count:") {
			value, err := mr.Get(key)
			require.NoError(t, err)
			require.Equal(t, "2", value)
		}
	}
}
