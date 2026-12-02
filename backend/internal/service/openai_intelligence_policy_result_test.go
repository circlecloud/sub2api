//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func lmPolicyTestResult(target IntelligenceTarget, round string, checked time.Time) *LMDetectorResult {
	probability := .99
	return &LMDetectorResult{
		Engine: IntelligenceEngineLMDetector, RoundID: round, CheckedAt: checked,
		RequestModel: target.RequestModel, UpstreamModel: target.Model, RequireCompact: target.Compact,
		ExpectedModelID: target.expectedModelID(), RuleDigest: target.RuleDigest,
		Execution:  LMDetectorExecution{Status: "completed", CompletedSamples: 3, TotalSamples: 3},
		Analysis:   LMDetectorAnalysis{Status: "scored", Calibrated: true, ValidSamples: 3, Probability: &probability, ProbabilityStatus: "reference_calibrated"},
		Comparison: LMDetectorComparison{Status: "mismatch", MismatchAction: "block"},
		Source:     LMDetectorSource{BankHash: target.BankHash},
	}
}

func TestLMDetectorPolicyUsableComparisonsPublish(t *testing.T) {
	for _, samples := range []int{1, 2, 3} {
		for _, status := range []string{"completed", "failed", "cancelled"} {
			for _, comparison := range []string{"match", "mismatch", "warn"} {
				t.Run(fmt.Sprintf("%d/%s/%s", samples, status, comparison), func(t *testing.T) {
					svc, _, target := lmTestFixture(t)
					t.Cleanup(svc.Stop)
					ctx, release, owned := svc.acquireIntelligenceRoute(context.Background(), target.Target)
					require.True(t, owned)
					defer release()
					old := lmPolicyTestResult(target.Target, "old", time.Now().Add(-time.Minute))
					_, saved, _ := svc.finishLMResult(ctx, target, IntelligenceResult{LMDetector: old})
					require.True(t, saved)
					next := lmPolicyTestResult(target.Target, "usable", time.Now())
					next.Execution.Status, next.Execution.CompletedSamples = status, samples
					if status != "completed" {
						next.Execution.Reason = "http_400"
						if status == "cancelled" {
							next.Execution.Reason = "cancelled"
						}
					}
					probability := .4
					next.Analysis = LMDetectorAnalysis{Status: "partial", ValidSamples: samples, Probability: &probability}
					if samples == 3 {
						next.Analysis.Status = "scored"
					}
					next.Comparison.Status = comparison
					if comparison == "warn" {
						next.Comparison = LMDetectorComparison{Status: "mismatch", MismatchAction: "warn"}
					}
					execution := next.Execution
					_, saved, reason := svc.finishLMResult(ctx, target, IntelligenceResult{LMDetector: next})
					require.True(t, saved)
					require.Equal(t, execution.Reason, reason)
					require.Equal(t, execution, next.Execution)
					require.True(t, next.Policy.Applied)
					require.Equal(t, "applied", next.Policy.Reason)
					policy, err := svc.store.lmPolicyLatest(ctx, target.Target)
					require.NoError(t, err)
					require.NotNil(t, policy)
					require.Equal(t, "usable", policy.RoundID)
					require.Equal(t, execution, policy.Execution)
					cooldown := svc.store.lmCooldown(ctx, target.Target)
					if comparison == "mismatch" {
						require.NotNil(t, cooldown)
						require.Equal(t, next.RoundID, cooldown.RoundID)
					} else {
						require.Nil(t, cooldown)
					}
				})
			}
		}
	}
}

func TestLMDetectorRateLimitedDiscardPreservesStoredState(t *testing.T) {
	for _, state := range []string{"empty", "healthy", "blocked"} {
		t.Run(state, func(t *testing.T) {
			svc, _, target := lmTestFixture(t)
			t.Cleanup(svc.Stop)
			ctx, release, owned := svc.acquireIntelligenceRoute(context.Background(), target.Target)
			require.True(t, owned)
			defer release()
			if state != "empty" {
				old := lmPolicyTestResult(target.Target, "old", time.Now().Add(-time.Minute))
				if state == "healthy" {
					old.Comparison.Status = "match"
				}
				_, saved, _ := svc.finishLMResult(ctx, target, IntelligenceResult{LMDetector: old})
				require.True(t, saved)
			}
			keys := []string{lmResultKey(target.Target), lmPolicyResultKey(target.Target), lmCooldownKey(target.Target)}
			values, ttls := map[string]string{}, map[string]time.Duration{}
			for _, key := range keys {
				values[key] = svc.store.client.Get(ctx, key).Val()
				ttls[key] = svc.store.client.PTTL(ctx, key).Val()
			}
			history, err := svc.store.client.LRange(ctx, lmHistoryKey(target.Target.AccountID), 0, -1).Result()
			require.NoError(t, err)
			historyTTL := svc.store.client.PTTL(ctx, lmHistoryKey(target.Target.AccountID)).Val()
			discarded := lmPolicyTestResult(target.Target, "discarded", time.Now())
			discarded.Execution.Status, discarded.Execution.Reason = "discarded", "account_rate_limited"
			discarded.Analysis = LMDetectorAnalysis{Status: "unscorable"}
			discarded.Comparison.Status = "unknown"
			_, saved, reason := svc.finishLMResult(ctx, target, IntelligenceResult{LMDetector: discarded})
			require.False(t, saved)
			require.Equal(t, "account_rate_limited", reason)
			for _, key := range keys {
				require.Equal(t, values[key], svc.store.client.Get(ctx, key).Val())
				require.Equal(t, ttls[key], svc.store.client.PTTL(ctx, key).Val())
			}
			after, err := svc.store.client.LRange(ctx, lmHistoryKey(target.Target.AccountID), 0, -1).Result()
			require.NoError(t, err)
			require.Equal(t, history, after)
			require.Equal(t, historyTTL, svc.store.client.PTTL(ctx, lmHistoryKey(target.Target.AccountID)).Val())
		})
	}
}

func TestLMDetectorPolicyResultPreservesPreviousAcrossAttempts(t *testing.T) {
	for _, kind := range []string{"zero_samples", "failed", "cancelled", "timeout", "unscorable", "not_model", "prediction_only"} {
		t.Run(kind, func(t *testing.T) {
			svc, _, target := lmTestFixture(t)
			t.Cleanup(svc.Stop)
			ctx, release, owned := svc.acquireIntelligenceRoute(context.Background(), target.Target)
			require.True(t, owned)
			defer release()
			old := lmPolicyTestResult(target.Target, "degraded", time.Now().Add(-time.Minute).UTC())
			_, saved, reason := svc.finishLMResult(ctx, target, IntelligenceResult{LMDetector: old})
			require.True(t, saved)
			require.Empty(t, reason)
			require.True(t, old.Policy.Applied)
			cooldownRaw := svc.store.client.Get(ctx, lmCooldownKey(target.Target)).Val()
			cooldownTTL := svc.store.client.PTTL(ctx, lmCooldownKey(target.Target)).Val()
			policyTTL := svc.store.client.PTTL(ctx, lmPolicyResultKey(target.Target)).Val()
			next := lmPolicyTestResult(target.Target, "attempt", time.Now().UTC())
			next.Analysis = LMDetectorAnalysis{Status: "unscorable"}
			next.Comparison.Status = "unknown"
			next.Execution.CompletedSamples = 3
			switch kind {
			case "prediction_only":
				next.Analysis = LMDetectorAnalysis{Status: "partial", ValidSamples: 1}
				next.Comparison.Status = "prediction_only"
			case "failed", "timeout":
				next.Execution.Status, next.Execution.Reason = "failed", kind
			case "cancelled":
				next.Execution.Status, next.Execution.Reason = "cancelled", "cancelled"
			case "unscorable":
				next.Execution.Status, next.Execution.Reason = "failed", "analysis_failed"
				next.Analysis = LMDetectorAnalysis{Status: "unscorable"}
			case "not_model":
				next.Analysis = LMDetectorAnalysis{Status: "not_model", ValidSamples: 3}
				next.Comparison.Status = "unknown"
			}
			_, saved, _ = svc.finishLMResult(ctx, target, IntelligenceResult{LMDetector: next})
			require.True(t, saved)
			policy, err := svc.store.lmPolicyLatest(ctx, target.Target)
			require.NoError(t, err)
			require.Equal(t, "degraded", policy.RoundID)
			attempt, err := svc.store.lmLatest(ctx, target.Target)
			require.NoError(t, err)
			require.Equal(t, "attempt", attempt.RoundID)
			require.Equal(t, next.Analysis, attempt.Analysis)
			previous, err := (lmDetector{}).Previous(ctx, svc.store, target.Target)
			require.NoError(t, err)
			require.True(t, next.CheckedAt.Equal(previous.LastAttemptAt))
			require.Equal(t, cooldownRaw, svc.store.client.Get(ctx, lmCooldownKey(target.Target)).Val())
			require.Equal(t, cooldownTTL, svc.store.client.PTTL(ctx, lmCooldownKey(target.Target)).Val())
			require.Equal(t, policyTTL, svc.store.client.PTTL(ctx, lmPolicyResultKey(target.Target)).Val())
			cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
			require.NoError(t, err)
			cfg.HistoryCount = 1
			status := buildLMIntelligenceStatuses(ctx, svc.settings, svc.store, []*Account{target.Account}, cfg)[target.Account.ID]
			for _, model := range status.Models {
				if model.EvidenceKey != lmResultKey(target.Target) {
					continue
				}
				require.True(t, model.Blocked)
				require.Equal(t, "degraded", model.Latest.RoundID)
				require.Equal(t, "attempt", model.LatestAttempt.RoundID)
				require.True(t, next.CheckedAt.Equal(model.LastAttemptAt))
				raw, err := json.Marshal(model)
				require.NoError(t, err)
				require.Contains(t, string(raw), `"last_attempt_at"`)
				require.Contains(t, string(raw), `"latest_attempt"`)
			}
		})
	}
}

func TestLMDetectorLegacyAttemptsNeedOriginalPublicationProof(t *testing.T) {
	for _, kind := range []string{"one_sample", "two_samples", "uncalibrated", "failed", "cancelled", "pending", "published"} {
		t.Run(kind, func(t *testing.T) {
			store, mr := intelligenceTestStore(t)
			ctx := context.Background()
			target := IntelligenceTarget{Engine: IntelligenceEngineLMDetector, AccountID: 91, RequestModel: "request", Model: "upstream", RuleDigest: "rule", BankHash: "bank"}
			legacy := lmPolicyTestResult(target, "legacy", time.Now())
			switch kind {
			case "one_sample", "two_samples":
				legacy.Analysis = LMDetectorAnalysis{Status: "partial", ValidSamples: 1}
				if kind == "two_samples" {
					legacy.Analysis.ValidSamples = 2
				}
			case "uncalibrated":
				legacy.Analysis.Calibrated = false
			case "failed", "cancelled":
				legacy.Execution.Status = kind
			case "pending":
				legacy.Policy.Reason = "pending"
			}
			raw, err := json.Marshal(legacy)
			require.NoError(t, err)
			require.NoError(t, store.client.Set(ctx, lmResultKey(target), raw, time.Hour).Err())
			policy, err := store.lmPolicyLatest(ctx, target)
			require.NoError(t, err)
			if kind == "published" {
				require.NotNil(t, policy)
			} else {
				require.Nil(t, policy)
			}
			require.Equal(t, string(raw), store.client.Get(ctx, lmResultKey(target)).Val())
			require.Equal(t, time.Hour, mr.TTL(lmResultKey(target)))
			require.Zero(t, store.client.Exists(ctx, lmPolicyResultKey(target), lmCooldownKey(target)).Val())
			attempt := lmPolicyTestResult(target, "failed-attempt", time.Now())
			attempt.Analysis = LMDetectorAnalysis{Status: "unscorable"}
			attempt.Comparison.Status = "unknown"
			require.NoError(t, store.saveLM(ctx, target, attempt, store.client.TxPipeline(), false))
			policy, err = store.lmPolicyLatest(ctx, target)
			require.NoError(t, err)
			if kind == "published" {
				require.Equal(t, legacy.RoundID, policy.RoundID)
				require.Equal(t, time.Hour, mr.TTL(lmPolicyResultKey(target)))
			} else {
				require.Nil(t, policy)
				require.Zero(t, store.client.Exists(ctx, lmPolicyResultKey(target)).Val())
			}
			require.Zero(t, store.client.Exists(ctx, lmCooldownKey(target)).Val())
		})
	}
}

func TestLMDetectorPolicyResultMigrationRetainsTTLAndIsolation(t *testing.T) {
	store, mr := intelligenceTestStore(t)
	ctx := context.Background()
	target := IntelligenceTarget{Engine: IntelligenceEngineLMDetector, AccountID: 91, RequestModel: "request", Model: "upstream", ExpectedModelID: "expected", RuleDigest: "rule", GlobalVersion: "global", AccountActivationRevision: "account", BankHash: "bank", BankActivationRevision: "activation", Identity: "identity"}
	old := lmPolicyTestResult(target, "legacy", time.Now().Add(-24*time.Hour))
	raw, err := json.Marshal(old)
	require.NoError(t, err)
	require.NoError(t, store.client.Set(ctx, lmResultKey(target), raw, 30*time.Minute).Err())
	partial := lmPolicyTestResult(target, "partial", time.Now())
	partial.Analysis = LMDetectorAnalysis{Status: "partial", ValidSamples: 1}
	require.NoError(t, store.saveLM(ctx, target, partial, store.client.TxPipeline(), false))
	require.Equal(t, 30*time.Minute, mr.TTL(lmPolicyResultKey(target)))
	latest, err := store.lmPolicyLatest(ctx, target)
	require.NoError(t, err)
	require.Equal(t, "legacy", latest.RoundID)
	for _, change := range []func(*IntelligenceTarget){
		func(v *IntelligenceTarget) { v.AccountID++ },
		func(v *IntelligenceTarget) { v.RequestModel += "2" },
		func(v *IntelligenceTarget) { v.Model += "2" },
		func(v *IntelligenceTarget) { v.ExpectedModelID += "2" },
		func(v *IntelligenceTarget) { v.RuleDigest += "2" },
		func(v *IntelligenceTarget) { v.GlobalVersion += "2" },
		func(v *IntelligenceTarget) { v.AccountActivationRevision += "2" },
		func(v *IntelligenceTarget) { v.BankHash += "2" },
		func(v *IntelligenceTarget) { v.BankActivationRevision += "2" },
		func(v *IntelligenceTarget) { v.Identity += "2" },
		func(v *IntelligenceTarget) { v.Compact = true },
		func(v *IntelligenceTarget) { v.PredictionOnly = true },
	} {
		other := target
		change(&other)
		attempt := lmPolicyTestResult(other, "other", time.Now())
		attempt.Analysis = partial.Analysis
		require.NoError(t, store.saveLM(ctx, other, attempt, store.client.TxPipeline(), false))
		policy, err := store.lmPolicyLatest(ctx, other)
		require.NoError(t, err)
		require.Nil(t, policy)
	}
	// SET NX migration never replaces a newer published strategy.
	newer := lmPolicyTestResult(target, "newer", time.Now())
	require.NoError(t, store.saveLM(ctx, target, newer, store.client.TxPipeline()))
	require.NoError(t, store.client.Set(ctx, lmResultKey(target), raw, 30*time.Minute).Err())
	require.NoError(t, store.saveLM(ctx, target, partial, store.client.TxPipeline(), false))
	latest, err = store.lmPolicyLatest(ctx, target)
	require.NoError(t, err)
	require.Equal(t, "newer", latest.RoundID)
}

func TestLMDetectorPolicyHistoryRequiresCooldownProof(t *testing.T) {
	store, _ := intelligenceTestStore(t)
	ctx := context.Background()
	target := IntelligenceTarget{AccountID: 91, RequestModel: "request", Model: "upstream", ExpectedModelID: "expected", RuleDigest: "rule", BankHash: "bank", GlobalVersion: "global"}
	old := lmPolicyTestResult(target, "old", time.Now().UTC())
	cooldown := lmCooldown{Until: time.Now().Add(time.Hour), Evidence: lmResultKey(target), RoundID: old.RoundID, CheckedAt: old.CheckedAt}
	put := func(result *LMDetectorResult, proof lmCooldown) {
		t.Helper()
		raw, err := json.Marshal(result)
		require.NoError(t, err)
		require.NoError(t, store.client.Del(ctx, lmHistoryKey(target.AccountID), lmResultKey(target), lmPolicyResultKey(target)).Err())
		require.NoError(t, store.client.LPush(ctx, lmHistoryKey(target.AccountID), raw).Err())
		raw, err = json.Marshal(proof)
		require.NoError(t, err)
		require.NoError(t, store.client.Set(ctx, lmCooldownKey(target), raw, time.Hour).Err())
	}
	put(old, cooldown)
	latest, err := store.lmPolicyLatest(ctx, target)
	require.NoError(t, err)
	require.Equal(t, old.RoundID, latest.RoundID)
	for _, kind := range []string{"evidence", "round", "checked_at", "rule", "bank", "expected", "compact", "expired", "failed", "pending", "partial", "uncalibrated"} {
		t.Run(kind, func(t *testing.T) {
			candidate, proof := *old, cooldown
			switch kind {
			case "evidence":
				proof.Evidence += "other"
			case "round":
				proof.RoundID += "other"
			case "checked_at":
				proof.CheckedAt = proof.CheckedAt.Add(-time.Second)
			case "rule":
				candidate.RuleDigest += "other"
			case "bank":
				candidate.Source.BankHash += "other"
			case "expected":
				candidate.ExpectedModelID += "other"
			case "compact":
				candidate.RequireCompact = true
			case "expired":
				candidate.CheckedAt = time.Now().Add(-IntelligenceResultTTL - time.Hour)
			case "failed":
				candidate.Execution.Status = "failed"
			case "pending":
				candidate.Policy.Reason = "pending"
			case "partial":
				candidate.Analysis = LMDetectorAnalysis{Status: "partial", ValidSamples: 1}
			case "uncalibrated":
				candidate.Analysis.Calibrated = false
			}
			put(&candidate, proof)
			latest, err := store.lmPolicyLatest(ctx, target)
			require.NoError(t, err)
			require.Nil(t, latest)
		})
	}
}

type lmReplyLossClient struct {
	redis.UniversalClient
	failAt     int32
	execute    bool
	unreadable bool
	calls      atomic.Int32
	failed     atomic.Bool
	afterFirst func()
}
type lmReplyLossPipeline struct {
	redis.Pipeliner
	client *lmReplyLossClient
}

func (c *lmReplyLossClient) TxPipeline() redis.Pipeliner {
	return &lmReplyLossPipeline{Pipeliner: c.UniversalClient.TxPipeline(), client: c}
}
func (p *lmReplyLossPipeline) Exec(ctx context.Context) ([]redis.Cmder, error) {
	call := p.client.calls.Add(1)
	if call != p.client.failAt {
		commands, err := p.Pipeliner.Exec(ctx)
		if call == 1 && p.client.afterFirst != nil {
			p.client.afterFirst()
		}
		return commands, err
	}
	var commands []redis.Cmder
	if p.client.execute {
		commands, _ = p.Pipeliner.Exec(ctx)
	}
	p.client.failed.Store(true)
	return commands, errors.New("EXEC reply lost")
}
func (c *lmReplyLossClient) Get(ctx context.Context, key string) *redis.StringCmd {
	if c.unreadable && c.failed.Load() && (strings.Contains(key, ":result:") || strings.Contains(key, ":cooldown:")) {
		return redis.NewStringResult("", errors.New("readback unavailable"))
	}
	return c.UniversalClient.Get(ctx, key)
}

func TestLMDetectorPolicySaveFailuresPreserveCooldown(t *testing.T) {
	for _, kind := range []string{"exec_failed", "wrong_history_type", "commit_reply_lost", "commit_unknown"} {
		t.Run(kind, func(t *testing.T) {
			svc, _, target := lmTestFixture(t)
			t.Cleanup(svc.Stop)
			ctx, release, owned := svc.acquireIntelligenceRoute(context.Background(), target.Target)
			require.True(t, owned)
			defer release()
			old := lmPolicyTestResult(target.Target, "old", time.Now().Add(-time.Minute))
			_, saved, _ := svc.finishLMResult(ctx, target, IntelligenceResult{LMDetector: old})
			require.True(t, saved)
			client := svc.store.client
			before := client.Get(ctx, lmCooldownKey(target.Target)).Val()
			ttl := client.PTTL(ctx, lmCooldownKey(target.Target)).Val()
			if kind == "wrong_history_type" {
				require.NoError(t, client.Del(ctx, lmHistoryKey(target.Target.AccountID)).Err())
				require.NoError(t, client.Set(ctx, lmHistoryKey(target.Target.AccountID), "invalid", 0).Err())
			} else {
				svc.store.client = &lmReplyLossClient{UniversalClient: client, failAt: 1, execute: kind != "exec_failed", unreadable: kind == "commit_unknown"}
			}
			healthy := lmPolicyTestResult(target.Target, "healthy", time.Now())
			healthy.Comparison.Status = "match"
			result, saved, reason := svc.finishLMResult(ctx, target, IntelligenceResult{LMDetector: healthy})
			if kind == "commit_reply_lost" {
				require.True(t, saved)
				require.Empty(t, reason)
				require.Equal(t, "completed", result.terminalStatus(reason))
				require.Zero(t, client.Exists(ctx, lmCooldownKey(target.Target)).Val())
				return
			}
			require.False(t, saved)
			require.Equal(t, "storage_error", reason)
			require.Equal(t, "failed", result.terminalStatus(reason))
			require.Equal(t, "scored", result.LMDetector.Analysis.Status)
			require.Equal(t, before, client.Get(ctx, lmCooldownKey(target.Target)).Val())
			require.Equal(t, ttl, client.PTTL(ctx, lmCooldownKey(target.Target)).Val())
			svc.store.client = client
			policy, err := svc.store.lmPolicyLatest(ctx, target.Target)
			require.NoError(t, err)
			require.Equal(t, "old", policy.RoundID)
		})
	}
}

func TestIntelligenceConditionPartialComparisonsApply(t *testing.T) {
	for _, status := range []string{"failed", "cancelled"} {
		for _, comparison := range []string{"match", "mismatch", "warn"} {
			t.Run(status+"/"+comparison, func(t *testing.T) {
				svc, _, repo, _, _ := conditionFixture(t, "account", "pause", "synthetic-a", 1)
				ctx := context.Background()
				cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
				require.NoError(t, err)
				account, err := repo.GetByID(ctx, 91)
				require.NoError(t, err)
				target := intelligenceSupportedTarget(t, svc.settings, account, cfg)
				written, err := repo.SetIntelligenceTempUnschedulable(ctx, 91, "", &TempUnschedState{Source: IntelligenceConditionSource, TaskID: "owner", UntilUnix: time.Now().Add(time.Hour).Unix()}, "")
				require.NoError(t, err)
				require.True(t, written)
				run := &intelligenceConditionRun{Rule: cfg.ConditionRules[0], TaskID: "owner", Paused: true, UpstreamModel: target.Target.Model}
				ctx = context.WithValue(ctx, intelligenceConditionKey{}, run)
				ctx, release, owned := svc.acquireIntelligenceRoute(ctx, target.Target)
				require.True(t, owned)
				defer release()
				result := lmPolicyTestResult(target.Target, "partial", time.Now())
				result.Execution.Status, result.Execution.Reason = status, "http_400"
				if status == "cancelled" {
					result.Execution.Reason = "cancelled"
				}
				result.Analysis = LMDetectorAnalysis{Status: "partial", ValidSamples: 1}
				result.Comparison.Status = comparison
				if comparison == "warn" {
					result.Comparison = LMDetectorComparison{Status: "mismatch", MismatchAction: "warn"}
				}
				execution := result.Execution
				_, saved, reason := svc.finishLMResult(ctx, target, IntelligenceResult{LMDetector: result})
				require.True(t, saved)
				require.Equal(t, execution.Reason, reason)
				require.Equal(t, execution, result.Execution)
				require.True(t, result.Policy.Applied)
				if comparison == "mismatch" {
					require.Equal(t, "condition_degraded", result.Policy.Reason)
					require.Zero(t, repo.clears)
					require.Equal(t, 2, repo.writes)
				} else {
					require.Equal(t, "condition_recovered", result.Policy.Reason)
					require.Equal(t, 1, repo.clears)
				}
				policy, err := svc.store.lmPolicyLatest(ctx, target.Target)
				require.NoError(t, err)
				require.Equal(t, result.RoundID, policy.RoundID)
			})
		}
	}
}

func TestIntelligenceLinkedConditionFailedRecoveryKeepsPolicy(t *testing.T) {
	for _, execution := range []string{"failed", "cancelled"} {
		for _, failure := range []string{"clear_failed", "replaced"} {
			t.Run(execution+"/"+failure, func(t *testing.T) {
				svc, _, repo, _, _ := conditionFixture(t, "account", "pause", "synthetic-a", 1)
				ctx := context.Background()
				cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
				require.NoError(t, err)
				cfg.LinkedModelRules = []OpenAIIntelligenceLinkedModelRule{{ID: "linked", RequestModels: []string{"gpt-5.4", "gpt-5.6-sol"}, BlockedRequestModels: []string{"gpt-5.4", "gpt-5.6-sol"}}}
				intelligenceSaveTestConfig(t, svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, cfg)
				account, err := repo.GetByID(ctx, 91)
				require.NoError(t, err)
				target := intelligenceSupportedTarget(t, svc.settings, account, cfg)
				require.NotNil(t, target.linked)
				written, err := repo.SetIntelligenceTempUnschedulable(ctx, 91, "", &TempUnschedState{Source: IntelligenceConditionSource, TaskID: "owner", UntilUnix: time.Now().Add(time.Hour).Unix()}, "")
				require.NoError(t, err)
				require.True(t, written)
				run := &intelligenceConditionRun{Rule: cfg.ConditionRules[0], TaskID: "owner", Paused: true, UpstreamModel: target.Target.Model}
				ctx = context.WithValue(ctx, intelligenceConditionKey{}, run)
				ctx, release, owned := svc.acquireIntelligenceRoute(ctx, target.Target)
				require.True(t, owned)
				defer release()
				old := lmPolicyTestResult(target.Target, "old", time.Now().Add(-time.Minute))
				require.NoError(t, svc.store.saveLM(ctx, target.Target, old, svc.store.client.TxPipeline()))
				cooldown := lmCooldown{Until: time.Now().Add(time.Hour), Evidence: lmResultKey(target.Target), RoundID: "old", CheckedAt: old.CheckedAt}
				raw, err := json.Marshal(cooldown)
				require.NoError(t, err)
				require.NoError(t, svc.store.client.Set(ctx, lmCooldownKey(target.Target), raw, time.Hour).Err())
				ttl := svc.store.client.PTTL(ctx, lmCooldownKey(target.Target)).Val()
				policyTTL := svc.store.client.PTTL(ctx, lmPolicyResultKey(target.Target)).Val()
				if failure == "clear_failed" {
					svc.accounts = &lmClearReplyLossAccounts{conditionAccounts: repo}
				} else {
					repo.beforeClear = func() {
						repo.mu.Lock()
						defer repo.mu.Unlock()
						current := intelligenceSnapshotAccount(repo.rows[91])
						current.TempUnschedulableReason = `{"source":"lm-detector","task_id":"newer"}`
						repo.rows[91] = current
					}
				}
				healthy := lmPolicyTestResult(target.Target, "healthy", time.Now())
				healthy.Analysis = LMDetectorAnalysis{Status: "partial", ValidSamples: 1}
				healthy.Comparison.Status = "match"
				healthy.Execution.Status, healthy.Execution.Reason = execution, "http_400"
				if execution == "cancelled" {
					healthy.Execution.Reason = "cancelled"
				}
				before := healthy.Execution
				_, saved, reason := svc.finishLMResult(ctx, target, IntelligenceResult{LMDetector: healthy})
				require.True(t, saved)
				require.Equal(t, before.Reason, reason)
				require.Equal(t, before, healthy.Execution)
				require.False(t, healthy.Policy.Applied)
				require.False(t, healthy.Policy.LinkedCooldownApplied)
				require.Equal(t, string(raw), svc.store.client.Get(ctx, lmCooldownKey(target.Target)).Val())
				require.Equal(t, ttl, svc.store.client.PTTL(ctx, lmCooldownKey(target.Target)).Val())
				require.Equal(t, policyTTL, svc.store.client.PTTL(ctx, lmPolicyResultKey(target.Target)).Val())
				policy, err := svc.store.lmPolicyLatest(ctx, target.Target)
				require.NoError(t, err)
				require.Equal(t, "old", policy.RoundID)
			})
		}
	}
}

func TestIntelligenceConditionRecoveryRequiresStoredEvidence(t *testing.T) {
	for _, scope := range []string{"account", "model"} {
		for _, kind := range []string{"save_failed", "commit_unknown", "metadata_failed", "metadata_unknown", "commit_confirmed", "clear_failed", "clear_reply_lost", "clear_unknown"} {
			t.Run(scope+"/"+kind, func(t *testing.T) {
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
				state := &TempUnschedState{Source: IntelligenceConditionSource, TaskID: "owner", UntilUnix: time.Now().Add(time.Hour).Unix()}
				written, err := repo.SetIntelligenceTempUnschedulable(ctx, 91, model, state, "")
				require.NoError(t, err)
				require.True(t, written)
				run := &intelligenceConditionRun{Rule: cfg.ConditionRules[0], TaskID: "owner", Paused: true}
				ctx = context.WithValue(ctx, intelligenceConditionKey{}, run)
				ctx, release, owned := svc.acquireIntelligenceRoute(ctx, target.Target)
				require.True(t, owned)
				defer release()
				client := svc.store.client
				old := lmPolicyTestResult(target.Target, "old", time.Now().Add(-time.Minute))
				require.NoError(t, svc.store.saveLM(ctx, target.Target, old, client.TxPipeline()))
				failAt := int32(1)
				if strings.HasPrefix(kind, "metadata_") {
					failAt = 2
				}
				if strings.HasPrefix(kind, "clear_") {
					failAt = 0
					svc.accounts = &lmClearReplyLossAccounts{conditionAccounts: repo, execute: kind != "clear_failed", unreadable: kind == "clear_unknown"}
				}
				svc.store.client = &lmReplyLossClient{UniversalClient: client, failAt: failAt, execute: kind == "commit_confirmed" || kind == "commit_unknown" || kind == "metadata_unknown", unreadable: strings.HasSuffix(kind, "unknown")}
				healthy := lmPolicyTestResult(target.Target, "healthy", time.Now())
				healthy.Comparison.Status = "match"
				result, saved, reason := svc.finishLMResult(ctx, target, IntelligenceResult{LMDetector: healthy})
				fresh, err := repo.GetByID(context.Background(), 91)
				require.NoError(t, err)
				if kind == "save_failed" || kind == "commit_unknown" {
					require.False(t, saved)
					require.Equal(t, "storage_error", reason)
					require.Equal(t, "failed", result.terminalStatus(reason))
					require.Zero(t, repo.clears)
					if model == "" {
						require.NotNil(t, fresh.TempUnschedulableUntil)
					} else {
						require.True(t, fresh.isRateLimitActiveForKey(model))
					}
				} else if kind == "clear_failed" || kind == "clear_unknown" {
					require.True(t, saved)
					require.False(t, result.LMDetector.Policy.Applied)
					if kind == "clear_failed" {
						require.Equal(t, "policy_error", reason)
						require.Equal(t, "failed", result.terminalStatus(reason))
						require.Equal(t, "completed", result.LMDetector.Execution.Status)
						require.Empty(t, result.LMDetector.Execution.Reason)
						require.NotNil(t, result.LMDetector.Analysis.Probability)
						attempt, err := svc.store.lmLatest(ctx, target.Target)
						require.NoError(t, err)
						require.Equal(t, "completed", attempt.Execution.Status)
						require.Empty(t, attempt.Execution.Reason)
						require.Equal(t, result.LMDetector.Analysis, attempt.Analysis)
						history, err := svc.store.lmHistory(ctx, target.Target.AccountID)
						require.NoError(t, err)
						require.Equal(t, "completed", history[0].Execution.Status)
						require.Empty(t, history[0].Execution.Reason)
						require.Equal(t, attempt.Analysis, history[0].Analysis)
						status := buildLMIntelligenceStatuses(ctx, svc.settings, svc.store, []*Account{fresh}, cfg)[target.Target.AccountID]
						found := false
						for _, projected := range status.Models {
							if projected.EvidenceKey == lmResultKey(target.Target) {
								found = true
								require.Equal(t, "old", projected.Latest.RoundID)
								require.Equal(t, "completed", projected.LatestAttempt.Execution.Status)
								require.Empty(t, projected.LatestAttempt.Execution.Reason)
							}
						}
						require.True(t, found)
						task := newIntelligenceTask(target.Target.AccountID, target.Rule.Model, "manual")
						task.setTarget(target)
						require.NoError(t, task.emit("result", IntelligenceManualResult{Result: result, Saved: saved, Reason: reason}))
						task.complete(nil)
						require.Equal(t, "failed", task.copy().Status)
						require.Zero(t, repo.clears)
						if model == "" {
							require.NotNil(t, fresh.TempUnschedulableUntil)
						} else {
							require.True(t, fresh.isRateLimitActiveForKey(model))
						}
					} else {
						require.Equal(t, "policy_unconfirmed", result.LMDetector.Policy.Reason)
					}
				} else {
					require.True(t, saved)
					require.Empty(t, reason)
					require.Equal(t, "completed", result.terminalStatus(reason))
					require.Equal(t, 1, repo.clears)
					require.True(t, result.LMDetector.Policy.Applied)
					require.Equal(t, "condition_recovered", result.LMDetector.Policy.Reason)
					if strings.HasPrefix(kind, "metadata_") {
						require.Equal(t, "policy_metadata_error", result.LMDetector.Policy.StorageReason)
					}
					if model == "" {
						require.Nil(t, fresh.TempUnschedulableUntil)
					} else {
						require.False(t, fresh.isRateLimitActiveForKey(model))
					}
				}
				svc.store.client = client
				if kind == "save_failed" || kind == "commit_unknown" || kind == "clear_failed" || kind == "clear_unknown" {
					policy, err := svc.store.lmPolicyLatest(context.Background(), target.Target)
					require.NoError(t, err)
					require.Equal(t, "old", policy.RoundID)
				}
			})
		}
	}
}

func TestIntelligenceManualConditionRecoveryRequiresOwnedStoredMatch(t *testing.T) {
	for _, scope := range []string{TempUnschedScopeAccount, TempUnschedScopeModel} {
		for _, kind := range []string{"partial_failed", "partial_cancelled", "zero_samples", "mismatch", "save_failed", "metadata_failed", "clear_failed", "clear_reply_lost", "clear_unknown", "owner_replaced", "value_replaced", "cooldown_replaced", "lease_lost", "round_replaced", "runtime_replaced"} {
			t.Run(scope+"/"+kind, func(t *testing.T) {
				svc, _, repo, _, _ := conditionFixture(t, scope, "pause", "synthetic-a", 1)
				target, model := manualConditionPausedTarget(t, svc, repo, scope)
				ctx := context.Background()
				client := svc.store.client
				old := lmPolicyTestResult(target.Target, "blocked", time.Now().Add(-time.Minute))
				require.NoError(t, svc.store.saveLM(ctx, target.Target, old, client.TxPipeline()))
				cooldown, err := json.Marshal(lmCooldown{Until: time.Now().Add(time.Hour), Evidence: lmResultKey(target.Target), RoundID: old.RoundID, CheckedAt: old.CheckedAt})
				require.NoError(t, err)
				require.NoError(t, client.Set(ctx, lmCooldownKey(target.Target), cooldown, time.Hour).Err())
				recovery, err := svc.prepareManualIntelligenceRecovery(ctx, target)
				require.NoError(t, err)
				require.Len(t, recovery.Pauses, 1)
				ctx = context.WithValue(ctx, intelligenceManualRecoveryKey{}, recovery)
				ctx, release, owned := svc.acquireIntelligenceRoute(ctx, target.Target)
				require.True(t, owned)
				defer release()
				result := lmPolicyTestResult(target.Target, "manual", time.Now())
				result.Comparison.Status = "match"
				switch kind {
				case "partial_failed", "partial_cancelled":
					result.Analysis = LMDetectorAnalysis{Status: "partial", ValidSamples: 1}
					result.Execution.Status, result.Execution.Reason = strings.TrimPrefix(kind, "partial_"), "http_400"
				case "zero_samples":
					result.Analysis = LMDetectorAnalysis{Status: "unscorable"}
					result.Comparison.Status = "unknown"
				case "mismatch":
					result.Comparison = LMDetectorComparison{Status: "mismatch", MismatchAction: "block"}
				case "save_failed", "metadata_failed":
					failAt := int32(1)
					if kind == "metadata_failed" {
						failAt = 2
					}
					svc.store.client = &lmReplyLossClient{UniversalClient: client, failAt: failAt}
				case "clear_failed", "clear_reply_lost", "clear_unknown":
					svc.accounts = &lmClearReplyLossAccounts{conditionAccounts: repo, execute: kind != "clear_failed", unreadable: kind == "clear_unknown"}
				case "owner_replaced", "value_replaced":
					repo.beforeClear = func() {
						repo.mu.Lock()
						defer repo.mu.Unlock()
						account := intelligenceSnapshotAccount(repo.rows[91])
						_, reason := intelligenceConditionPauseState(account, model)
						var state TempUnschedState
						require.NoError(t, json.Unmarshal([]byte(reason), &state))
						if kind == "owner_replaced" {
							state.TaskID = "new-owner"
						} else {
							state.SampleModel = "new-upstream"
						}
						raw, err := json.Marshal(state)
						require.NoError(t, err)
						if model == "" {
							account.TempUnschedulableReason = string(raw)
						} else {
							account.Extra[modelRateLimitsKey].(map[string]any)[model].(map[string]any)["reason"] = string(raw)
						}
						repo.rows[91] = account
					}
				case "cooldown_replaced":
					cooldown, err = json.Marshal(lmCooldown{Until: time.Now().Add(2 * time.Hour), Evidence: lmResultKey(target.Target), RoundID: "newer", CheckedAt: time.Now()})
					require.NoError(t, err)
					require.NoError(t, client.Set(ctx, lmCooldownKey(target.Target), cooldown, time.Hour).Err())
				case "lease_lost":
					lease, _ := ctx.Value(intelligenceRouteLeaseContextKey{}).(intelligenceRouteLease)
					require.NoError(t, client.Set(ctx, lease.key, "new-lease", time.Minute).Err())
				case "round_replaced":
					svc.store.client = &lmRoundReplacementClient{UniversalClient: client, key: lmResultKey(target.Target)}
				case "runtime_replaced":
					repo.beforeClear = func() {
						gateway := svc.tests.openaiGatewayService
						gateway.BlockAccountScheduling(target.Account, time.Now().Add(2*time.Hour), "authentication")
					}
				}
				raw, saved, reason := svc.finishLMResult(ctx, target, IntelligenceResult{LMDetector: result})
				fresh, err := repo.GetByID(context.Background(), 91)
				require.NoError(t, err)
				active, _ := intelligenceConditionPauseState(fresh, model)
				switch kind {
				case "partial_failed", "partial_cancelled", "clear_reply_lost", "runtime_replaced":
					require.True(t, saved)
					require.True(t, result.Policy.Applied)
					require.False(t, active)
					require.Nil(t, svc.store.lmCooldown(context.Background(), target.Target))
					if strings.HasPrefix(kind, "partial_") {
						require.Equal(t, "http_400", reason)
						require.Equal(t, strings.TrimPrefix(kind, "partial_"), raw.LMDetector.Execution.Status)
					}
					if kind == "runtime_replaced" {
						require.True(t, svc.tests.openaiGatewayService.peekOpenAIAccountRuntimeBlock(fresh).blocked)
					}
				case "metadata_failed", "clear_unknown", "cooldown_replaced":
					require.True(t, saved)
					require.False(t, result.Policy.Applied)
					require.NotEmpty(t, reason)
					require.Equal(t, string(cooldown), client.Get(context.Background(), lmCooldownKey(target.Target)).Val())
				case "zero_samples", "mismatch":
					require.True(t, saved)
					require.True(t, active)
					require.Zero(t, repo.clears)
					require.NotNil(t, svc.store.lmCooldown(context.Background(), target.Target))
				default:
					require.True(t, active)
					require.Zero(t, repo.clears)
					require.False(t, result.Policy.Applied)
					require.NotEmpty(t, reason)
					require.Equal(t, string(cooldown), client.Get(context.Background(), lmCooldownKey(target.Target)).Val())
				}
			})
		}
	}
}

type lmRoundReplacementClient struct {
	redis.UniversalClient
	key string
}

func (c *lmRoundReplacementClient) Get(ctx context.Context, key string) *redis.StringCmd {
	value := c.UniversalClient.Get(ctx, key)
	if key == c.key && strings.Contains(value.Val(), `"round_id":"manual"`) {
		return redis.NewStringResult("new-round", nil)
	}
	return value
}

type lmClearReplyLossAccounts struct {
	*conditionAccounts
	execute, unreadable bool
	called              atomic.Bool
}

func (r *lmClearReplyLossAccounts) ClearIntelligenceTempUnschedulable(ctx context.Context, id int64, model, owner string, expectedReason ...string) (bool, error) {
	if r.execute {
		_, _ = r.conditionAccounts.ClearIntelligenceTempUnschedulable(ctx, id, model, owner, expectedReason...)
	}
	r.called.Store(true)
	return false, errors.New("database clear reply lost")
}

func (r *lmClearReplyLossAccounts) GetByID(ctx context.Context, id int64) (*Account, error) {
	if r.unreadable && r.called.Load() {
		return nil, errors.New("database readback unavailable")
	}
	return r.conditionAccounts.GetByID(ctx, id)
}

func TestLMDetectorPolicySchedulingManualHistory(t *testing.T) {
	svc, _, target := lmTestFixture(t)
	t.Cleanup(svc.Stop)
	ctx := context.Background()
	cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
	require.NoError(t, err)
	cfg.HistoryCount = 2
	for i, comparison := range []string{"match", "mismatch"} {
		result := lmPolicyTestResult(target.Target, comparison, time.Now().Add(time.Duration(i-2)*time.Minute))
		result.Comparison.Status = comparison
		result.Policy.Reason = "model_disabled"
		require.NoError(t, svc.store.saveLM(ctx, target.Target, result, svc.store.client.TxPipeline(), false))
	}
	client := svc.store.client
	for _, state := range []string{"normal", "unknown"} {
		t.Run(state, func(t *testing.T) {
			svc.store.client = client
			if state == "unknown" {
				svc.store.client = lmResultReadFailureClient{UniversalClient: client, key: lmCooldownKey(target.Target)}
			}
			status := buildLMIntelligenceStatuses(ctx, svc.settings, svc.store, []*Account{target.Account}, cfg)[target.Target.AccountID]
			found := false
			for _, model := range status.Models {
				if model.EvidenceKey != lmResultKey(target.Target) {
					continue
				}
				found = true
				require.Nil(t, model.Latest)
				require.True(t, model.LatestAvailable)
				require.Len(t, model.LMHistory, 2)
				require.Equal(t, "match", model.LMHistory[0].Comparison.Status)
				require.Equal(t, "mismatch", model.LMHistory[1].Comparison.Status)
				require.False(t, model.Blocked)
				raw, err := json.Marshal(model)
				require.NoError(t, err)
				var decoded map[string]any
				require.NoError(t, json.Unmarshal(raw, &decoded))
				require.Equal(t, state, decoded["scheduling_state"])
			}
			require.True(t, found)
		})
	}
}

type lmResultReadFailureClient struct {
	redis.UniversalClient
	key   string
	reads map[string]int
}

func (c lmResultReadFailureClient) Get(ctx context.Context, key string) *redis.StringCmd {
	if c.reads != nil {
		c.reads[key]++
	}
	if key == c.key {
		return redis.NewStringResult("", errors.New("result read unavailable"))
	}
	return c.UniversalClient.Get(ctx, key)
}

func TestLMDetectorCooldownReadState(t *testing.T) {
	for _, kind := range []string{"hit", "miss", "expired", "evidence_changed", "network", "malformed", "empty_object", "null", "missing_evidence", "missing_until", "unavailable"} {
		t.Run(kind, func(t *testing.T) {
			store, _ := intelligenceTestStore(t)
			ctx := context.Background()
			target := IntelligenceTarget{Engine: IntelligenceEngineLMDetector, AccountID: 91, RequestModel: "request", Model: "upstream", RuleDigest: "current"}
			cooldown := lmCooldown{Until: time.Now().Add(time.Hour), Evidence: lmResultKey(target), RoundID: "round"}
			if kind == "expired" {
				cooldown.Until = time.Now().Add(-time.Minute)
			}
			if kind == "evidence_changed" {
				cooldown.Evidence += "changed"
			}
			if kind != "miss" {
				raw, err := json.Marshal(cooldown)
				require.NoError(t, err)
				switch kind {
				case "malformed":
					raw = []byte("{")
				case "empty_object":
					raw = []byte("{}")
				case "null":
					raw = []byte("null")
				case "missing_evidence":
					raw, err = json.Marshal(map[string]any{"until": cooldown.Until})
					require.NoError(t, err)
				case "missing_until":
					raw, err = json.Marshal(map[string]any{"evidence": cooldown.Evidence})
					require.NoError(t, err)
				}
				require.NoError(t, store.client.Set(ctx, lmCooldownKey(target), raw, time.Hour).Err())
			}
			reads := map[string]int{}
			client := lmResultReadFailureClient{UniversalClient: store.client, reads: reads}
			if kind == "network" {
				client.key = lmCooldownKey(target)
			}
			store.client = client
			if kind == "unavailable" {
				store.client = nil
			}
			result, err := store.lmReadCooldown(ctx, target)
			if kind == "network" || kind == "malformed" || kind == "empty_object" || kind == "null" || kind == "missing_evidence" || kind == "missing_until" || kind == "unavailable" {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			if kind == "hit" {
				require.NotNil(t, result)
				require.Equal(t, cooldown.RoundID, result.RoundID)
			} else {
				require.Nil(t, result)
			}
			if kind != "unavailable" {
				require.Equal(t, 1, reads[lmCooldownKey(target)])
			}
			require.Equal(t, kind == "hit", store.lmCooldown(ctx, target) != nil, "gateway wrapper retains its existing result contract")
		})
	}
}

func TestLMDetectorPolicySchedulingCooldownProjection(t *testing.T) {
	for _, tc := range []struct {
		name, cooldown, policy, failure, want string
	}{
		{name: "hit", cooldown: "hit", want: "blocked"},
		{name: "miss", want: "normal"},
		{name: "expired", cooldown: "expired", want: "normal"},
		{name: "evidence_changed", cooldown: "evidence_changed", want: "normal"},
		{name: "network", failure: "cooldown", want: "unknown"},
		{name: "malformed", cooldown: "malformed", want: "unknown"},
		{name: "empty_object", cooldown: "empty_object", want: "unknown"},
		{name: "null", cooldown: "null", want: "unknown"},
		{name: "missing_evidence", cooldown: "missing_evidence", want: "unknown"},
		{name: "missing_until", cooldown: "missing_until", want: "unknown"},
		{name: "published_mismatch", policy: "mismatch", want: "observation"},
		{name: "published_match", policy: "match", want: "normal"},
		{name: "mismatch_cooldown_unavailable", policy: "mismatch", failure: "cooldown", want: "unknown"},
		{name: "blocked_policy_unavailable", cooldown: "hit", failure: "policy", want: "blocked"},
		{name: "empty_policy_unavailable", failure: "policy", want: "unknown"},
		{name: "empty_attempt_unavailable", failure: "attempt", want: "unknown"},
		{name: "legacy_mismatch", policy: "legacy_mismatch", want: "observation"},
		{name: "legacy_mismatch_unavailable", policy: "legacy_mismatch", failure: "attempt", want: "unknown"},
		{name: "published_mismatch_attempt_unavailable", policy: "mismatch", failure: "attempt", want: "observation"},
		{name: "published_match_attempt_unavailable", policy: "match", failure: "attempt", want: "normal"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, _, target := lmTestFixture(t)
			t.Cleanup(svc.Stop)
			ctx := context.Background()
			cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
			require.NoError(t, err)
			if tc.policy != "" {
				result := lmPolicyTestResult(target.Target, "published", time.Now())
				result.Comparison.Status = tc.policy
				if tc.policy == "legacy_mismatch" {
					result.Comparison.Status = "mismatch"
				}
				require.NoError(t, svc.store.saveLM(ctx, target.Target, result, svc.store.client.TxPipeline()))
				if tc.policy == "legacy_mismatch" {
					require.True(t, lmLegacyPolicyPublishable(result))
					require.NoError(t, svc.store.client.Del(ctx, lmPolicyResultKey(target.Target)).Err())
					require.Equal(t, int64(1), svc.store.client.Exists(ctx, lmResultKey(target.Target)).Val())
				}
			}
			if tc.cooldown != "" {
				cooldown := lmCooldown{Until: time.Now().Add(time.Hour), Evidence: lmResultKey(target.Target)}
				if tc.cooldown == "expired" {
					cooldown.Until = time.Now().Add(-time.Minute)
				}
				if tc.cooldown == "evidence_changed" {
					cooldown.Evidence += "changed"
				}
				raw, err := json.Marshal(cooldown)
				require.NoError(t, err)
				switch tc.cooldown {
				case "malformed":
					raw = []byte("{")
				case "empty_object":
					raw = []byte("{}")
				case "null":
					raw = []byte("null")
				case "missing_evidence":
					raw, err = json.Marshal(map[string]any{"until": cooldown.Until})
					require.NoError(t, err)
				case "missing_until":
					raw, err = json.Marshal(map[string]any{"evidence": cooldown.Evidence})
					require.NoError(t, err)
				}
				require.NoError(t, svc.store.client.Set(ctx, lmCooldownKey(target.Target), raw, time.Hour).Err())
			}
			reads := map[string]int{}
			client := lmResultReadFailureClient{UniversalClient: svc.store.client, reads: reads}
			switch tc.failure {
			case "cooldown":
				client.key = lmCooldownKey(target.Target)
			case "policy":
				client.key = lmPolicyResultKey(target.Target)
			case "attempt":
				client.key = lmResultKey(target.Target)
			}
			svc.store.client = client
			status := buildLMIntelligenceStatuses(ctx, svc.settings, svc.store, []*Account{target.Account}, cfg)[target.Target.AccountID]
			found := false
			for _, model := range status.Models {
				if model.EvidenceKey != lmResultKey(target.Target) {
					continue
				}
				found = true
				require.Equal(t, tc.want, model.SchedulingState)
				require.Equal(t, tc.want == "blocked", model.Blocked)
				if tc.failure == "attempt" {
					require.True(t, model.LatestAvailable, "the published-policy availability contract is preserved")
					require.Nil(t, model.LatestAttempt)
				}
				if model.Blocked {
					require.NotNil(t, model.CooldownUntil)
					require.Equal(t, IntelligenceDegradedCooldownReason, model.CooldownReason)
				} else {
					require.Nil(t, model.CooldownUntil)
					require.Empty(t, model.CooldownReason)
				}
			}
			require.True(t, found)
			for _, key := range []string{lmCooldownKey(target.Target), lmPolicyResultKey(target.Target), lmResultKey(target.Target)} {
				require.Equal(t, 1, reads[key], "projection reads %s once", key)
			}
		})
	}
}

func TestLMDetectorPolicySchedulingInactiveProjection(t *testing.T) {
	for _, kind := range []string{"global", "default", "account", "model", "observe", "unsupported"} {
		t.Run(kind, func(t *testing.T) {
			svc, _, initial := lmTestFixture(t)
			t.Cleanup(svc.Stop)
			ctx := context.Background()
			cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
			require.NoError(t, err)
			account := intelligenceSnapshotAccount(initial.Account)
			if account.Extra == nil {
				account.Extra = map[string]any{}
			}
			switch kind {
			case "global":
				cfg.Enabled = false
			case "default":
				cfg.GlobalDefaultEnabled = false
			case "account":
				account.Extra[IntelligenceDetectionConfigExtraKey] = map[string]any{"mode": "disabled"}
			case "model":
				cfg.Rules[0].Mode = IntelligenceModeDisabled
			case "observe":
				cfg.Rules[0].Mode = IntelligenceModeObserve
			case "unsupported":
				account.Credentials["model_mapping"] = map[string]any{"unrelated": "unrelated"}
			}
			targets, err := resolveLMIntelligenceTargets(ctx, svc.settings, account, cfg, true, true)
			require.NoError(t, err)
			var target IntelligenceAccountTarget
			for _, candidate := range targets {
				if !candidate.RequireCompact {
					target = candidate
				}
			}
			require.NotEmpty(t, target.Target.Model)
			result := lmPolicyTestResult(target.Target, "old-policy", time.Now())
			require.NoError(t, svc.store.saveLM(ctx, target.Target, result, svc.store.client.TxPipeline()))
			raw, err := json.Marshal(lmCooldown{Until: time.Now().Add(time.Hour), Evidence: lmResultKey(target.Target)})
			require.NoError(t, err)
			require.NoError(t, svc.store.client.Set(ctx, lmCooldownKey(target.Target), raw, time.Hour).Err())
			reads := map[string]int{}
			svc.store.client = lmResultReadFailureClient{UniversalClient: svc.store.client, key: lmCooldownKey(target.Target), reads: reads}
			status := buildLMIntelligenceStatuses(ctx, svc.settings, svc.store, []*Account{account}, cfg)[account.ID]
			want := "normal"
			if kind == "observe" {
				want = "observation"
			}
			if kind == "unsupported" {
				want = "unknown"
			}
			found := false
			for _, model := range status.Models {
				if model.EvidenceKey != lmResultKey(target.Target) {
					continue
				}
				found = true
				require.Equal(t, want, model.SchedulingState)
				require.False(t, model.Blocked)
				require.Nil(t, model.CooldownUntil)
				require.Empty(t, model.CooldownReason)
			}
			require.True(t, found)
			require.Zero(t, reads[lmCooldownKey(target.Target)], "inactive restrictions do not read old cooldowns")
		})
	}
}

func TestLMDetectorPolicyProjectionMarksResultReadFailure(t *testing.T) {
	for _, kind := range []string{"policy", "attempt"} {
		t.Run(kind, func(t *testing.T) {
			svc, _, target := lmTestFixture(t)
			t.Cleanup(svc.Stop)
			ctx := context.Background()
			cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
			require.NoError(t, err)
			old := lmPolicyTestResult(target.Target, "old", time.Now())
			require.NoError(t, svc.store.saveLM(ctx, target.Target, old, svc.store.client.TxPipeline()))
			client := svc.store.client
			key := lmPolicyResultKey(target.Target)
			if kind == "attempt" {
				key = lmResultKey(target.Target)
			}
			svc.store.client = lmResultReadFailureClient{UniversalClient: client, key: key}
			status := buildLMIntelligenceStatuses(ctx, svc.settings, svc.store, []*Account{target.Account}, cfg)[target.Target.AccountID]
			require.True(t, status.HistoryAvailable)
			require.False(t, status.RuntimeAvailable)
			found := false
			for _, model := range status.Models {
				if model.EvidenceKey != lmResultKey(target.Target) {
					continue
				}
				found = true
				require.NotEmpty(t, model.EvidenceKey)
				require.Equal(t, kind != "policy", model.LatestAvailable)
				require.Equal(t, kind != "attempt", model.LatestAttemptAvailable)
				require.Len(t, model.LMHistory, 1)
				want := "observation"
				if kind == "policy" {
					want = "unknown"
				}
				require.Equal(t, want, model.SchedulingState)
				if kind == "policy" {
					require.Nil(t, model.Latest, "readable history cannot replace unavailable policy evidence")
					require.Equal(t, old.RoundID, model.LatestAttempt.RoundID)
				} else {
					require.Equal(t, old.RoundID, model.Latest.RoundID)
					require.Nil(t, model.LatestAttempt)
				}
			}
			require.True(t, found)
			svc.store.client = client
			available := buildLMIntelligenceStatuses(ctx, svc.settings, svc.store, []*Account{target.Account}, cfg)[target.Target.AccountID]
			require.True(t, available.RuntimeAvailable)
		})
	}
}

func TestLMDetectorPolicyExpiredProjectionRemainsAuthoritativeEmpty(t *testing.T) {
	for _, failure := range []string{"attempt", "other_model"} {
		t.Run(failure, func(t *testing.T) {
			svc, _, original := lmTestFixture(t)
			t.Cleanup(svc.Stop)
			ctx := context.Background()
			store, mr := intelligenceTestStore(t)
			bankMetadata, err := svc.store.client.Get(ctx, intelligenceLMPrefix+"bankMetadata").Result()
			require.NoError(t, err)
			require.NoError(t, store.client.Set(ctx, intelligenceLMPrefix+"bankMetadata", bankMetadata, 0).Err())
			svc.store.client = store.client
			cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
			require.NoError(t, err)
			cfg.HistoryCount = 5
			otherRequest := "gpt-5.6-sol"
			cfg.Rules = append(cfg.Rules, OpenAIIntelligenceDetectionRule{Model: otherRequest, Mode: IntelligenceModeEnable})
			cfg.ModelMappings = append(cfg.ModelMappings, OpenAIIntelligenceModelMapping{Model: otherRequest, ExpectedModelID: original.Rule.ExpectedModelID})
			intelligenceSaveTestConfig(t, svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, cfg)
			targets, err := resolveLMIntelligenceTargets(ctx, svc.settings, original.Account, cfg, true, true)
			require.NoError(t, err)
			var current, other IntelligenceAccountTarget
			for _, target := range targets {
				if target.RequireCompact {
					continue
				}
				if target.Rule.Model == original.Rule.Model {
					current = target
				}
				if target.Rule.Model == otherRequest {
					other = target
				}
			}
			require.NotEmpty(t, current.Target.Model)
			require.NotEmpty(t, other.Target.Model)
			old := lmPolicyTestResult(current.Target, "old", time.Now().Add(-time.Minute))
			require.NoError(t, svc.store.saveLM(ctx, current.Target, old, svc.store.client.TxPipeline()))
			partial := lmPolicyTestResult(current.Target, "partial", time.Now())
			partial.Analysis = LMDetectorAnalysis{Status: "partial", ValidSamples: 1}
			require.NoError(t, svc.store.saveLM(ctx, current.Target, partial, svc.store.client.TxPipeline()))
			require.NoError(t, svc.store.client.Expire(ctx, lmPolicyResultKey(current.Target), time.Second).Err())
			mr.FastForward(2 * time.Second)
			require.False(t, mr.Exists(lmPolicyResultKey(current.Target)))
			key := lmResultKey(current.Target)
			if failure == "other_model" {
				key = lmPolicyResultKey(other.Target)
			}
			svc.store.client = lmResultReadFailureClient{UniversalClient: svc.store.client, key: key}
			status := buildLMIntelligenceStatuses(ctx, svc.settings, svc.store, []*Account{original.Account}, cfg)[original.Target.AccountID]
			require.True(t, status.HistoryAvailable)
			require.False(t, status.RuntimeAvailable)
			found := false
			for _, model := range status.Models {
				if model.EvidenceKey != lmResultKey(current.Target) {
					continue
				}
				found = true
				require.True(t, model.LatestAvailable, "successful empty policy reads remain authoritative during unrelated read errors")
				want := "normal"
				if failure == "attempt" {
					want = "unknown"
				}
				require.Equal(t, want, model.SchedulingState)
				require.Nil(t, model.Latest, "expired strategy cannot be recovered from a different field's availability")
				require.Len(t, model.LMHistory, 2, "the expired strategy remains audit history only")
				require.Equal(t, failure != "attempt", model.LatestAttemptAvailable)
				if failure == "attempt" {
					require.Nil(t, model.LatestAttempt)
				} else {
					require.Equal(t, "partial", model.LatestAttempt.RoundID)
				}
				raw, err := json.Marshal(model)
				require.NoError(t, err)
				require.Contains(t, string(raw), `"latest_available":true`)
			}
			require.True(t, found)
		})
	}
}

type lmUnavailableSettings struct{ SettingRepository }

func (r lmUnavailableSettings) GetValue(context.Context, string) (string, error) {
	return "", errors.New("configuration unavailable")
}

func TestLMDetectorPolicyPublicationRequiresCurrentDecision(t *testing.T) {
	for _, kind := range []string{"configuration_unavailable", "global_disabled", "configuration_changed", "execution_unavailable", "observe_only", "observe_configuration_changed", "observe_execution_unavailable"} {
		t.Run(kind, func(t *testing.T) {
			svc, _, target := lmTestFixture(t)
			t.Cleanup(svc.Stop)
			ctx, release, owned := svc.acquireIntelligenceRoute(context.Background(), target.Target)
			require.True(t, owned)
			defer release()
			old := lmPolicyTestResult(target.Target, "old", time.Now().Add(-time.Minute))
			_, saved, _ := svc.finishLMResult(ctx, target, IntelligenceResult{LMDetector: old})
			require.True(t, saved)
			client := svc.store.client
			before := client.Get(ctx, lmCooldownKey(target.Target)).Val()
			ttl := client.PTTL(ctx, lmCooldownKey(target.Target)).Val()
			switch kind {
			case "configuration_unavailable":
				svc.settings.settingRepo = lmUnavailableSettings{svc.settings.settingRepo}
			case "global_disabled":
				cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
				require.NoError(t, err)
				cfg.Enabled = false
				intelligenceSaveTestConfig(t, svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, cfg)
			case "configuration_changed", "observe_configuration_changed":
				target.Enforce = kind != "observe_configuration_changed"
				cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
				require.NoError(t, err)
				cfg.MatchPassRate--
				intelligenceSaveTestConfig(t, svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, cfg)
			case "execution_unavailable", "observe_execution_unavailable":
				target.Enforce = kind != "observe_execution_unavailable"
				svc.store.client = &lmReplyLossClient{UniversalClient: client, afterFirst: func() {
					require.NoError(t, client.Del(ctx, intelligenceRouteLeaseKey(target.Target)).Err())
				}}
			case "observe_only":
				target.Enforce = false
			}
			healthy := lmPolicyTestResult(target.Target, "healthy", time.Now())
			healthy.Comparison.Status = "match"
			_, saved, _ = svc.finishLMResult(ctx, target, IntelligenceResult{LMDetector: healthy})
			require.True(t, saved)
			svc.store.client = client
			policy, err := svc.store.lmPolicyLatest(ctx, target.Target)
			require.NoError(t, err)
			if kind == "observe_only" {
				require.Equal(t, "healthy", policy.RoundID)
				require.Equal(t, "observe_only", policy.Policy.Reason)
			} else {
				require.Equal(t, "old", policy.RoundID)
			}
			require.Equal(t, before, client.Get(ctx, lmCooldownKey(target.Target)).Val())
			require.Equal(t, ttl, client.PTTL(ctx, lmCooldownKey(target.Target)).Val())
		})
	}
}

func TestLMDetectorPolicyOldRoundCannotClearNewCooldown(t *testing.T) {
	for _, replacement := range []string{"round", "owner"} {
		t.Run(replacement, func(t *testing.T) {
			svc, _, target := lmTestFixture(t)
			t.Cleanup(svc.Stop)
			ctx, release, owned := svc.acquireIntelligenceRoute(context.Background(), target.Target)
			require.True(t, owned)
			defer release()
			old := lmPolicyTestResult(target.Target, "old", time.Now().Add(-time.Minute))
			old.Comparison.Status = "match"
			old.Policy.Reason = "pending"
			require.NoError(t, svc.store.saveLM(ctx, target.Target, old, svc.store.client.TxPipeline(), false))
			before, err := json.Marshal(old)
			require.NoError(t, err)
			old.Policy = LMDetectorPolicy{Applied: true, Reason: "applied"}
			newer := lmPolicyTestResult(target.Target, "newer", time.Now())
			if replacement == "round" {
				require.NoError(t, svc.store.saveLM(context.Background(), target.Target, newer, svc.store.client.TxPipeline()))
			} else {
				require.NoError(t, svc.store.client.Set(ctx, intelligenceRouteLeaseKey(target.Target), "new-owner", time.Hour).Err())
			}
			cooldown := lmCooldown{Until: time.Now().Add(time.Hour), Evidence: lmResultKey(target.Target), RoundID: newer.RoundID, CheckedAt: newer.CheckedAt}
			raw, err := json.Marshal(cooldown)
			require.NoError(t, err)
			require.NoError(t, svc.store.client.Set(ctx, lmCooldownKey(target.Target), raw, time.Hour).Err())
			ttl := svc.store.client.PTTL(ctx, lmCooldownKey(target.Target)).Val()
			require.Error(t, svc.store.updateLMPolicy(ctx, target.Target, before, old, svc.store.client.TxPipeline(), true))
			require.Equal(t, string(raw), svc.store.client.Get(ctx, lmCooldownKey(target.Target)).Val())
			require.Equal(t, ttl, svc.store.client.PTTL(ctx, lmCooldownKey(target.Target)).Val())
			if replacement == "round" {
				policy, err := svc.store.lmPolicyLatest(ctx, target.Target)
				require.NoError(t, err)
				require.Equal(t, "newer", policy.RoundID)
			}
		})
	}
}

func TestLMDetectorTruncatedTaskDoneStorageError(t *testing.T) {
	task := newIntelligenceTask(91, "model", "manual")
	result := &LMDetectorResult{Engine: IntelligenceEngineLMDetector, Execution: LMDetectorExecution{Status: "completed"}, RequestParameters: map[string]any{"large": strings.Repeat("metadata", 25*1024)}}
	require.NoError(t, task.emit("result", IntelligenceManualResult{Result: IntelligenceResult{LMDetector: result}, Saved: true}))
	require.NoError(t, task.emit("done", map[string]any{"saved": false, "reason": "storage_error"}))
	task.complete(nil)
	snapshot := task.copy()
	require.True(t, snapshot.Truncated)
	require.Nil(t, snapshot.Result)
	require.Equal(t, "failed", snapshot.Status)
	require.Equal(t, "storage_error", snapshot.Reason)
	require.False(t, snapshot.Saved)
}

func TestLMDetectorPolicyUnconfirmedCommitPreservesSamplingSuccess(t *testing.T) {
	for _, execute := range []bool{false, true} {
		name := "not_committed"
		if execute {
			name = "committed"
		}
		t.Run(name, func(t *testing.T) {
			svc, _, target := lmTestFixture(t)
			t.Cleanup(svc.Stop)
			ctx, release, owned := svc.acquireIntelligenceRoute(context.Background(), target.Target)
			require.True(t, owned)
			defer release()
			old := lmPolicyTestResult(target.Target, "old", time.Now().Add(-time.Minute))
			_, saved, reason := svc.finishLMResult(ctx, target, IntelligenceResult{LMDetector: old})
			require.True(t, saved)
			require.Empty(t, reason)
			client := svc.store.client
			before := client.Get(ctx, lmCooldownKey(target.Target)).Val()
			ttl := client.PTTL(ctx, lmCooldownKey(target.Target)).Val()
			svc.store.client = &lmReplyLossClient{UniversalClient: client, failAt: 2, execute: execute, unreadable: true}
			healthy := lmPolicyTestResult(target.Target, "healthy", time.Now())
			healthy.Comparison.Status = "match"
			result, saved, reason := svc.finishLMResult(ctx, target, IntelligenceResult{LMDetector: healthy})
			require.True(t, saved, "the first-stage evidence write was confirmed")
			require.Empty(t, reason)
			require.Equal(t, "completed", result.terminalStatus(reason))
			require.False(t, result.LMDetector.Policy.Applied)
			require.Equal(t, "policy_unconfirmed", result.LMDetector.Policy.Reason)
			task := newIntelligenceTask(target.Target.AccountID, target.Rule.Model, "manual")
			task.setTarget(target)
			require.NoError(t, task.emit("result", IntelligenceManualResult{Result: result, Saved: saved, Reason: reason}))
			task.complete(nil)
			require.Equal(t, "completed", task.copy().Status)
			svc.store.client = client
			policy, err := svc.store.lmPolicyLatest(ctx, target.Target)
			require.NoError(t, err)
			if execute {
				require.Zero(t, client.Exists(ctx, lmCooldownKey(target.Target)).Val())
				require.Equal(t, "healthy", policy.RoundID, "a later successful read confirms the atomically committed strategy")
			} else {
				require.Equal(t, before, client.Get(ctx, lmCooldownKey(target.Target)).Val())
				require.Equal(t, ttl, client.PTTL(ctx, lmCooldownKey(target.Target)).Val())
				require.Equal(t, "old", policy.RoundID)
			}
		})
	}
}
