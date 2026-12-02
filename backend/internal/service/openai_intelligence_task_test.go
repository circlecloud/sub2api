//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestIntelligenceTaskCountsSurviveInterruptedSample(t *testing.T) {
	task := newIntelligenceTask(91, "model", "manual")
	require.NoError(t, task.emit("progress", IntelligenceProgress{Index: 1, Total: 3, Prompt: "numbers", ExpectedCount: 3, ReceivedCount: 1, Delta: "47,"}))
	require.NoError(t, task.emit("progress", IntelligenceProgress{Index: 1, Total: 3, Prompt: "numbers", ExpectedCount: 3, ReceivedCount: 2}))
	running := task.copy().Samples[0]
	require.Equal(t, "47,", running.Answer, "count-only updates preserve streamed text")
	require.Equal(t, 2, running.ReceivedCount)
	running.Status, running.Reason = "failed", "cancelled"
	require.NoError(t, task.emit("sample", running.IntelligenceSample))
	task.complete(context.Canceled)
	finished := task.copy().Samples[0]
	require.Equal(t, 3, finished.ExpectedCount)
	require.Equal(t, 2, finished.ReceivedCount)
	require.Equal(t, "failed", finished.Status)
}

func TestIntelligenceTaskDiscardFinalFlushKeepsOnlyTerminalReceipt(t *testing.T) {
	for _, replacedPeriod := range []bool{false, true} {
		t.Run(map[bool]string{false: "owned_period", true: "newer_period"}[replacedPeriod], func(t *testing.T) {
			svc, _, target := lmTestFixture(t)
			defer svc.Stop()
			ctx := context.Background()
			target.Target.LinkedGroupID = "discard-test"
			task := newIntelligenceTask(target.Account.ID, target.Rule.Model, "manual")
			task.setTarget(target)
			task.snapshot.LinkedRequestModel = "linked-alias"
			task.snapshot.TriggerRequestModel = "trigger-alias"
			run, cancel := context.WithCancelCause(context.WithValue(ctx, intelligenceTaskKey{}, task))
			defer cancel(nil)
			run, release, ok := svc.acquireIntelligenceRoute(run, target.Target)
			require.True(t, ok)
			defer release()
			stop := task.activate(run, svc, cancel)
			defer stop()
			<-task.ready
			require.NoError(t, task.emit("progress", IntelligenceProgress{Index: 1, Total: 3, Delta: "partial"}))
			task.publish(svc)
			key := intelligenceTaskKeyName(task.snapshot.TaskID)
			require.NoError(t, svc.store.client.Set(ctx, key+":cancel", "1", time.Minute).Err())
			periodID := task.snapshot.TaskID
			other := newIntelligenceTask(target.Account.ID, target.Rule.Model, "background")
			other.setTarget(target)
			other.publish(svc)
			otherKey := intelligenceTaskKeyName(other.snapshot.TaskID)
			otherRaw, err := svc.store.client.Get(ctx, otherKey).Result()
			require.NoError(t, err)
			if replacedPeriod {
				periodID = other.snapshot.TaskID
			}
			periodKey := intelligenceLinkedPeriodKey(target.Account.ID, target.Target.LinkedGroupID)
			periodRaw, err := json.Marshal(IntelligenceLinkedPeriod{GroupID: target.Target.LinkedGroupID, TaskID: periodID, Status: "running", NextAllowedAt: time.Now().Add(time.Hour)})
			require.NoError(t, err)
			require.NoError(t, svc.store.client.Set(ctx, periodKey, periodRaw, time.Hour).Err())
			preservedKeys := []string{lmResultKey(target.Target), lmPolicyResultKey(target.Target), lmCooldownKey(target.Target)}
			for _, preservedKey := range preservedKeys {
				require.NoError(t, svc.store.client.Set(ctx, preservedKey, "previous-value", 2*time.Hour).Err())
			}
			require.NoError(t, svc.store.client.RPush(ctx, lmHistoryKey(target.Account.ID), "previous-history").Err())
			require.NoError(t, svc.store.client.Expire(ctx, lmHistoryKey(target.Account.ID), 2*time.Hour).Err())
			account, err := svc.accounts.GetByID(ctx, target.Account.ID)
			require.NoError(t, err)
			until := time.Now().Add(time.Hour)
			account.RateLimitResetAt = &until
			svc.accounts.(*intelligenceMemoryAccounts).set(account)
			discarded := IntelligenceManualResult{Result: IntelligenceResult{LMDetector: &LMDetectorResult{Engine: IntelligenceEngineLMDetector, Execution: LMDetectorExecution{Status: "discarded", Reason: "account_rate_limited"}}}, Reason: "account_rate_limited"}
			require.NoError(t, task.emit("result", discarded))
			task.complete(nil)
			task.publish(svc)
			stop()
			version := task.copy().Version
			require.NoError(t, task.emit("progress", IntelligenceProgress{Index: 1, Total: 3, Delta: "late"}))
			require.NoError(t, task.emit("sample", IntelligenceSample{Index: 1, Answer: "late", Valid: true}))
			require.NoError(t, task.emit("done", IntelligenceManualResult{Saved: true}))
			task.publish(svc)
			require.Equal(t, version, task.copy().Version)
			require.Zero(t, svc.store.client.Exists(ctx, key, key+":cancel").Val())
			receipt, err := svc.store.client.Get(ctx, key+":discarded").Result()
			require.NoError(t, err)
			var envelope map[string]any
			require.NoError(t, json.Unmarshal([]byte(receipt), &envelope))
			require.Equal(t, true, envelope["discarded"])
			require.NotContains(t, envelope, "samples")
			require.NotContains(t, envelope, "result")
			require.Equal(t, intelligenceTaskDiscardTTL, svc.store.client.TTL(ctx, key+":discarded").Val())
			observer := NewOpenAIIntelligenceService(svc.settings, svc.store, svc.tests, svc.accounts)
			defer observer.Stop()
			terminal, err := observer.IntelligenceTask(ctx, target.Account.ID, task.snapshot.TaskID)
			require.NoError(t, err)
			require.Equal(t, "completed", terminal.Status)
			require.True(t, terminal.Discarded)
			require.Equal(t, target.Target.LinkedGroupID, terminal.LinkedGroupID)
			require.Equal(t, "linked-alias", terminal.LinkedRequestModel)
			require.Equal(t, "trigger-alias", terminal.TriggerRequestModel)
			require.Equal(t, "manual", terminal.Source)
			require.Equal(t, target.Rule.Model, terminal.RequestModel)
			require.Equal(t, target.Target.Model, terminal.UpstreamModel)
			require.False(t, terminal.Saved)
			require.Nil(t, terminal.Result)
			require.Empty(t, terminal.Samples)
			_, err = svc.IntelligenceTask(ctx, target.Account.ID+1, task.snapshot.TaskID)
			require.ErrorIs(t, err, ErrIntelligenceTaskNotFound)
			if replacedPeriod {
				require.Equal(t, string(periodRaw), svc.store.client.Get(ctx, periodKey).Val())
				require.Equal(t, time.Hour, svc.store.client.TTL(ctx, periodKey).Val())
			} else {
				require.Zero(t, svc.store.client.Exists(ctx, periodKey).Val())
			}
			require.Equal(t, otherRaw, svc.store.client.Get(ctx, otherKey).Val())
			for _, preservedKey := range preservedKeys {
				require.Equal(t, "previous-value", svc.store.client.Get(ctx, preservedKey).Val())
				require.Equal(t, 2*time.Hour, svc.store.client.TTL(ctx, preservedKey).Val())
			}
			require.Equal(t, []string{"previous-history"}, svc.store.client.LRange(ctx, lmHistoryKey(target.Account.ID), 0, -1).Val())
			require.Equal(t, 2*time.Hour, svc.store.client.TTL(ctx, lmHistoryKey(target.Account.ID)).Val())
			fresh, err := svc.accounts.GetByID(ctx, account.ID)
			require.NoError(t, err)
			require.Equal(t, &until, fresh.RateLimitResetAt)
		})
	}
}

func TestIntelligenceTaskDiscardPreservesSamplingOutcomeAfterLeaseLoss(t *testing.T) {
	svc, _, target := lmTestFixture(t)
	defer svc.Stop()
	ctx := context.Background()
	task := newIntelligenceTask(target.Account.ID, target.Rule.Model, "manual")
	task.setTarget(target)
	task.publish(svc)
	result := IntelligenceManualResult{Result: IntelligenceResult{LMDetector: &LMDetectorResult{Engine: IntelligenceEngineLMDetector, Execution: LMDetectorExecution{Status: "discarded", Reason: "account_rate_limited"}}}, Reason: "lease_lost"}
	raw, err := json.Marshal(result)
	require.NoError(t, err)
	var envelope map[string]any
	require.NoError(t, json.Unmarshal(raw, &envelope))
	require.Equal(t, true, envelope["discarded"])
	require.Equal(t, "lease_lost", envelope["reason"])
	require.NotContains(t, envelope, "result")
	require.NoError(t, task.emit("result", result))
	task.complete(errIntelligenceRouteLeaseLost)
	task.publish(svc)
	terminal, err := svc.IntelligenceTask(ctx, target.Account.ID, task.snapshot.TaskID)
	require.NoError(t, err)
	require.True(t, terminal.Discarded)
	require.Equal(t, "completed", terminal.Status)
	require.Nil(t, terminal.Result)
	require.Zero(t, svc.store.client.Exists(ctx, intelligenceTaskKeyName(task.snapshot.TaskID)).Val())
}

type intelligenceDiscardReceiptFailure struct{ redis.UniversalClient }

func (c intelligenceDiscardReceiptFailure) Set(ctx context.Context, key string, value any, ttl time.Duration) *redis.StatusCmd {
	if strings.HasSuffix(key, ":discarded") {
		return redis.NewStatusResult("", errors.New("receipt unavailable"))
	}
	return c.UniversalClient.Set(ctx, key, value, ttl)
}

func TestIntelligenceTaskDiscardReceiptFailureRetainsObservableSnapshot(t *testing.T) {
	svc, _, target := lmTestFixture(t)
	defer svc.Stop()
	ctx := context.Background()
	task := newIntelligenceTask(target.Account.ID, target.Rule.Model, "manual")
	task.setTarget(target)
	task.publish(svc)
	key := intelligenceTaskKeyName(task.snapshot.TaskID)
	client := svc.store.client
	svc.store.client = intelligenceDiscardReceiptFailure{client}
	require.NoError(t, task.emit("done", struct {
		Discarded bool   `json:"discarded"`
		Reason    string `json:"reason"`
	}{true, "account_rate_limited"}))
	task.publish(svc)
	require.False(t, task.discardPublished)
	require.EqualValues(t, 1, client.Exists(ctx, key).Val())
	svc.store.client = client
	task.publish(svc)
	require.True(t, task.discardPublished)
	require.Zero(t, client.Exists(ctx, key).Val())
	require.EqualValues(t, 1, client.Exists(ctx, key+":discarded").Val())
}

func TestIntelligenceTaskDiscardDuringSubscription(t *testing.T) {
	svc, _, target := lmTestFixture(t)
	defer svc.Stop()
	task := newIntelligenceTask(target.Account.ID, target.Rule.Model, "background")
	task.setTarget(target)
	ctx := context.WithValue(context.Background(), intelligenceTaskKey{}, task)
	_, release, ok := svc.acquireIntelligenceRoute(ctx, target.Target)
	require.True(t, ok)
	defer release()
	task.publish(svc)
	client := svc.store.client
	svc.store.client = &intelligenceTaskReadCompletion{UniversalClient: client, leaseKey: intelligenceRouteLeaseKey(target.Target), complete: func() {
		_ = task.emit("result", IntelligenceManualResult{Result: IntelligenceResult{LMDetector: &LMDetectorResult{Execution: LMDetectorExecution{Status: "discarded"}}}, Reason: "account_rate_limited"})
		task.publish(svc)
		release()
	}}
	snapshot, err := svc.IntelligenceTask(ctx, target.Account.ID, task.snapshot.TaskID)
	require.NoError(t, err)
	require.Equal(t, "completed", snapshot.Status)
	require.True(t, snapshot.Discarded)
	require.Nil(t, snapshot.Result)
}

func TestIntelligenceTaskRateLimitAfterValidSampleCompletes(t *testing.T) {
	svc, _, target := lmTestFixture(t)
	defer svc.Stop()
	var calls atomic.Int32
	until := time.Now().Add(time.Hour)
	svc.tests.httpUpstream = &intelligenceConcurrentHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
		calls.Add(1)
		account, err := svc.accounts.GetByID(context.Background(), target.Account.ID)
		require.NoError(t, err)
		account.RateLimitResetAt = &until
		svc.accounts.(*intelligenceMemoryAccounts).set(account)
		return newJSONResponse(http.StatusOK, "data: "+intelligenceTestSample("actual", lmTestText())+"\n\n"), nil
	}}
	initial, reason := svc.StartManualTask(context.Background(), target.Account.ID, target.Rule.Model)
	require.Empty(t, reason)
	require.NotNil(t, initial)
	terminal := waitIntelligenceTask(t, svc, target.Account.ID, initial.TaskID, "completed")
	svc.taskWG.Wait()
	require.EqualValues(t, 1, calls.Load())
	require.False(t, terminal.Discarded)
	require.True(t, terminal.Saved)
	require.Empty(t, terminal.Reason)
	require.NotNil(t, terminal.Result)
	require.Equal(t, "completed", terminal.Result.Result.LMDetector.Execution.Status)
	require.Equal(t, 1, terminal.Result.Result.LMDetector.Analysis.ValidSamples)
	fresh, err := svc.accounts.GetByID(context.Background(), target.Account.ID)
	require.NoError(t, err)
	require.Equal(t, &until, fresh.RateLimitResetAt)
}

func TestIntelligenceExecutionGuardClassifiesOnlyExplicitRateLimits(t *testing.T) {
	for _, gate := range []string{"account", "model", "inactive", "expired", "overload", "temporary", "detection_policy"} {
		t.Run(gate, func(t *testing.T) {
			svc, _, target := lmTestFixture(t)
			defer svc.Stop()
			ctx := context.WithValue(context.Background(), intelligenceSourceKey{}, "manual")
			ctx, release, ok := svc.acquireIntelligenceRoute(ctx, target.Target)
			require.True(t, ok)
			defer release()
			account, err := svc.accounts.GetByID(ctx, target.Account.ID)
			require.NoError(t, err)
			until, past := time.Now().Add(time.Hour), time.Now().Add(-time.Hour)
			wantReason := "account_unavailable"
			switch gate {
			case "account":
				account.RateLimitResetAt = &until
				wantReason = "account_rate_limited"
			case "model":
				setAccountModelRateLimitSnapshot(account, account.GetMappedModel(target.Rule.Model), until, "http_429", time.Now())
				wantReason = "account_rate_limited"
			case "inactive":
				account.Status = "disabled"
				account.RateLimitResetAt = &until
			case "expired":
				account.AutoPauseOnExpired, account.ExpiresAt = true, &past
				account.RateLimitResetAt = &until
			case "overload":
				account.OverloadUntil = &until
			case "temporary":
				account.TempUnschedulableUntil = &until
			case "detection_policy":
				setAccountModelRateLimitSnapshot(account, account.GetMappedModel(target.Rule.Model), until, OpenAIModelRouterBlockCooldownReason, time.Now())
				wantReason = ""
			}
			svc.accounts.(*intelligenceMemoryAccounts).set(account)
			err = svc.intelligenceExecutionGuard(ctx, target)
			if wantReason == "" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
				require.Equal(t, wantReason, intelligenceErrorReason(err))
			}
		})
	}
}

func TestIntelligenceTaskLinkedPeriodFallbackRespectsOAuthGate(t *testing.T) {
	svc, _, target := lmTestFixture(t)
	defer svc.Stop()
	ctx := context.Background()
	cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
	require.NoError(t, err)
	cfg.LinkedModelRulesOAuthOnly = true
	cfg.LinkedModelRules = []OpenAIIntelligenceLinkedModelRule{{ID: "oauth-only", RequestModels: []string{target.Rule.Model, "alias-model"}, BlockedRequestModels: []string{"alias-model"}}}
	intelligenceSaveTestConfig(t, svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, cfg)
	task := newIntelligenceTask(target.Account.ID, target.Rule.Model, "manual")
	period := IntelligenceLinkedPeriod{GroupID: "oauth-only", TaskID: task.snapshot.TaskID, RequestModel: target.Rule.Model, UpstreamModel: target.Target.Model, Status: "completed", NextAllowedAt: time.Now().Add(time.Hour)}
	raw, err := json.Marshal(period)
	require.NoError(t, err)
	key := intelligenceLinkedPeriodKey(target.Account.ID, period.GroupID)
	require.NoError(t, svc.store.client.Set(ctx, key, raw, time.Hour).Err())
	linked, err := svc.IntelligenceTask(ctx, target.Account.ID, task.snapshot.TaskID)
	require.NoError(t, err)
	require.Equal(t, period.GroupID, linked.LinkedGroupID)
	account, err := svc.accounts.GetByID(ctx, target.Account.ID)
	require.NoError(t, err)
	account.Type = AccountTypeAPIKey
	svc.accounts.(*intelligenceMemoryAccounts).set(account)
	_, err = svc.IntelligenceTask(ctx, target.Account.ID, task.snapshot.TaskID)
	require.ErrorIs(t, err, ErrIntelligenceTaskNotFound)
	require.Equal(t, string(raw), svc.store.client.Get(ctx, key).Val())
}

func TestIntelligenceExecutionGuardZeroSampleRateLimitDiscards(t *testing.T) {
	for _, source := range []string{"manual", "background"} {
		t.Run(source, func(t *testing.T) {
			svc, upstream, target := lmTestFixture(t)
			defer svc.Stop()
			ctx := context.WithValue(context.Background(), intelligenceSourceKey{}, source)
			ctx, release, ok := svc.acquireIntelligenceRoute(ctx, target.Target)
			require.True(t, ok)
			defer release()
			account, err := svc.accounts.GetByID(ctx, target.Account.ID)
			require.NoError(t, err)
			until := time.Now().Add(time.Hour)
			account.RateLimitResetAt = &until
			svc.accounts.(*intelligenceMemoryAccounts).set(account)
			result, saved, reason := svc.executeIntelligence(ctx, target, nil, nil)
			require.False(t, saved)
			require.Equal(t, "account_rate_limited", reason)
			require.NotNil(t, result.LMDetector)
			require.Equal(t, "discarded", result.LMDetector.Execution.Status)
			require.Empty(t, upstream.requests)
			require.Zero(t, svc.store.client.Exists(ctx, lmResultKey(target.Target), lmPolicyResultKey(target.Target), lmHistoryKey(target.Account.ID), lmCooldownKey(target.Target)).Val())
		})
	}
}

type intelligenceTaskHeldUpstream struct {
	*queuedHTTPUpstream
	entered chan struct{}
	proceed chan struct{}
	once    sync.Once
	calls   atomic.Int32
}

func (u *intelligenceTaskHeldUpstream) DoWithTLS(req *http.Request, proxy string, id int64, n int, p *tlsfingerprint.Profile) (*http.Response, error) {
	u.calls.Add(1)
	u.once.Do(func() { close(u.entered) })
	select {
	case <-req.Context().Done():
		return nil, req.Context().Err()
	case <-u.proceed:
	}
	return u.queuedHTTPUpstream.DoWithTLS(req, proxy, id, n, p)
}
func holdIntelligenceTask(s *OpenAIIntelligenceService, u *queuedHTTPUpstream) *intelligenceTaskHeldUpstream {
	held := &intelligenceTaskHeldUpstream{queuedHTTPUpstream: u, entered: make(chan struct{}), proceed: make(chan struct{})}
	s.tests.httpUpstream = held
	return held
}
func waitIntelligenceTask(t *testing.T, s *OpenAIIntelligenceService, account int64, id string, status string) *IntelligenceTaskSnapshot {
	t.Helper()
	var snapshot *IntelligenceTaskSnapshot
	require.Eventually(t, func() bool {
		value, err := s.IntelligenceTask(context.Background(), account, id)
		if err == nil && value.Status == status {
			snapshot = value
			return true
		}
		return false
	}, 5*time.Second, 10*time.Millisecond)
	return snapshot
}

func TestIntelligenceTaskStoppedAccountCompletes(t *testing.T) {
	for _, before := range []bool{false, true} {
		t.Run(map[bool]string{true: "before", false: "during"}[before], func(t *testing.T) {
			svc, upstream, target := intelligenceManualFullSamplingFixture(t)
			defer svc.Stop()
			ctx := context.Background()
			stopScheduling := func() {
				account, err := svc.accounts.GetByID(ctx, target.Target.AccountID)
				require.NoError(t, err)
				account.Schedulable = false
				svc.accounts.(*intelligenceMemoryAccounts).set(account)
			}
			if before {
				stopScheduling()
				svc.runRound(ctx)
				require.Empty(t, upstream.requests)
			}
			held := holdIntelligenceTask(svc, upstream)
			initial, reason := svc.StartManualTask(ctx, target.Target.AccountID, target.Rule.Model)
			require.Empty(t, reason)
			require.NotNil(t, initial)
			select {
			case <-held.entered:
			case <-time.After(5 * time.Second):
				t.Fatal("manual task did not start")
			}
			if !before {
				stopScheduling()
			}
			close(held.proceed)
			terminal := waitIntelligenceTask(t, svc, target.Target.AccountID, initial.TaskID, "completed")
			require.True(t, terminal.Saved)
			require.Equal(t, "manual", terminal.Source)
			require.Len(t, terminal.Samples, intelligenceSamples)
			svc.taskWG.Wait()
			account, err := svc.accounts.GetByID(ctx, target.Target.AccountID)
			require.NoError(t, err)
			require.False(t, account.Schedulable)
			svc.runRound(ctx)
			require.Equal(t, int32(intelligenceSamples), held.calls.Load())
		})
	}
}

func TestIntelligenceTaskDuplicateAfterRevisionChangeKeepsAcceptedTarget(t *testing.T) {
	svc, upstream, target := intelligenceManualFullSamplingFixture(t)
	defer svc.Stop()
	ctx := context.Background()
	held := holdIntelligenceTask(svc, upstream)
	initial, reason := svc.StartManualTask(ctx, target.Target.AccountID, target.Rule.Model)
	require.Empty(t, reason)
	<-held.entered
	cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
	require.NoError(t, err)
	cfg.Revision = "next-version"
	intelligenceSaveTestConfig(t, svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, cfg)
	other := NewOpenAIIntelligenceService(svc.settings, svc.store, svc.tests, svc.accounts)
	defer other.Stop()
	duplicate, reason := other.StartManualTask(ctx, target.Target.AccountID, target.Rule.Model)
	require.Empty(t, reason)
	require.Equal(t, initial.TaskID, duplicate.TaskID)
	require.Equal(t, initial.RequestModel, duplicate.RequestModel)
	require.Equal(t, initial.UpstreamModel, duplicate.UpstreamModel)
	close(held.proceed)
	terminal := waitIntelligenceTask(t, svc, target.Target.AccountID, initial.TaskID, "completed")
	require.True(t, terminal.Saved)
	record, err := svc.store.testLMRecord(ctx, target.Target)
	require.NoError(t, err)
	require.NotNil(t, record)
	require.Equal(t, int32(intelligenceSamples), held.calls.Load())
}

func TestIntelligenceTaskOverrideSurvivesGlobalConfigNotification(t *testing.T) {
	svc, upstream, original := intelligenceManualFullSamplingFixture(t)
	defer svc.Stop()
	ctx := context.Background()
	cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
	require.NoError(t, err)
	cfg.PolicyActivationRevision = "policy"
	account := svc.accounts.(*intelligenceMemoryAccounts).rows[original.Account.ID]
	account.Extra = map[string]any{IntelligenceDetectionConfigExtraKey: map[string]any{"mode": "enabled", "activation_revision": "local", "rules": intelligenceAccountRulesJSON(cfg.Rules)}}
	intelligenceSaveTestConfig(t, svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, cfg)
	held := holdIntelligenceTask(svc, upstream)
	initial, reason := svc.StartManualTask(ctx, account.ID, original.Rule.Model)
	require.Empty(t, reason)
	<-held.entered
	cfg.Revision = "global-model-update"
	cfg.Rules = nil
	intelligenceSaveTestConfig(t, svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, cfg)
	svc.NotifyConfigChanged()
	close(held.proceed)
	terminal := waitIntelligenceTask(t, svc, account.ID, initial.TaskID, "completed")
	require.True(t, terminal.Saved)
	require.Equal(t, int32(3), held.calls.Load())
}

// Real settings saves run concurrently with the task monitor.
type intelligenceTaskSettingsRepo struct {
	SettingRepository
	mu     sync.Mutex
	values map[string]string
}

func (r *intelligenceTaskSettingsRepo) GetValue(_ context.Context, key string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.values[key]
	if !ok {
		return "", ErrSettingNotFound
	}
	return v, nil
}
func (r *intelligenceTaskSettingsRepo) GetAll(context.Context) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]string{}
	for k, v := range r.values {
		out[k] = v
	}
	return out, nil
}
func (r *intelligenceTaskSettingsRepo) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	all, _ := r.GetAll(ctx)
	out := map[string]string{}
	for _, k := range keys {
		if v, ok := all[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}
func (r *intelligenceTaskSettingsRepo) SetMultiple(_ context.Context, values map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k, v := range values {
		r.values[k] = v
	}
	return nil
}

func TestIntelligenceTaskSettingsSaveCallbackLifecycle(t *testing.T) {
	for _, source := range []string{"manual", "background"} {
		for _, change := range []string{"global_models", "account_rules", "global_disabled", "inherited_models"} {
			t.Run(source+"/"+change, func(t *testing.T) {
				ctx := context.Background()
				svc, upstream, original := intelligenceManualFullSamplingFixture(t)
				defer svc.Stop()
				cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
				require.NoError(t, err)
				cfg.PolicyActivationRevision = "stable-policy"
				raw, err := json.Marshal(cfg)
				require.NoError(t, err)
				repo := &intelligenceTaskSettingsRepo{values: map[string]string{SettingKeyOpenAIIntelligenceDetection: string(raw)}}
				svc.settings = NewSettingService(repo, &config.Config{})
				svc.settings.SetIntelligenceStore(svc.store)
				svc.settings.SetOnUpdateCallback(svc.NotifyConfigChanged)
				accounts := svc.accounts.(*intelligenceMemoryAccounts)
				account, err := accounts.GetByID(ctx, original.Account.ID)
				require.NoError(t, err)
				if change != "inherited_models" {
					patch := map[string]any{IntelligenceDetectionConfigExtraKey: map[string]any{"mode": "enabled", "rules": intelligenceAccountRulesJSON(cfg.Rules)}}
					account.Extra, err = normalizeIntelligenceAccountPolicyExtra(account, patch, patch)
					require.NoError(t, err)
					accounts.set(account)
				}
				target := intelligenceSupportedTarget(t, svc.settings, account, cfg)
				held := holdIntelligenceTask(svc, upstream)
				var taskID string
				done := make(chan struct{})
				if source == "manual" {
					task, reason := svc.StartManualTask(ctx, account.ID, target.Rule.Model)
					require.Empty(t, reason)
					taskID = task.TaskID
					close(done)
				} else {
					go func() { defer close(done); svc.probe(ctx, cfg, target, nil) }()
				}
				<-held.entered
				if source == "background" {
					require.Eventually(t, func() bool {
						task := svc.runningTask(ctx, target.Target)
						if task == nil {
							return false
						}
						taskID = task.TaskID
						return true
					}, time.Second, 10*time.Millisecond)
				}
				if change == "account_rules" {
					fresh, err := accounts.GetByID(ctx, account.ID)
					require.NoError(t, err)
					patch := map[string]any{IntelligenceDetectionConfigExtraKey: map[string]any{"rules": []any{map[string]any{"model": "replacement-model", "mode": "observe"}}}}
					fresh.Extra, err = normalizeIntelligenceAccountPolicyExtra(fresh, patch, patch)
					require.NoError(t, err)
					accounts.set(fresh)
				} else {
					settings, err := svc.settings.GetAllSettings(ctx)
					require.NoError(t, err)
					if change == "global_disabled" {
						settings.OpenAIIntelligenceDetection.Enabled = false
					} else {
						settings.OpenAIIntelligenceDetection.Rules = []OpenAIIntelligenceDetectionRule{{Model: "new-global-model", Mode: IntelligenceModeObserve}}
					}
					require.NoError(t, svc.settings.UpdateSettings(ctx, settings))
					select {
					case <-svc.wake:
					default:
						t.Fatal("actual settings save did not invoke registered callback")
					}
				}
				require.Never(t, func() bool {
					snapshot, err := svc.IntelligenceTask(ctx, account.ID, taskID)
					return err != nil || snapshot.Status != "running"
				}, 1100*time.Millisecond, 20*time.Millisecond, "configuration edits do not stop accepted work")
				close(held.proceed)
				terminal := waitIntelligenceTask(t, svc, account.ID, taskID, "completed")
				require.True(t, terminal.Saved)
				wantReason := "configuration_changed"
				if change == "global_models" {
					// This account overrides global rules; editing those rules
					// leaves its complete detection target and application valid.
					wantReason = "applied"
					latest, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
					require.NoError(t, err)
					fresh, err := accounts.GetByID(ctx, account.ID)
					require.NoError(t, err)
					current, err := resolveIntelligenceAccountTargetsWithError(ctx, svc.settings, fresh, latest, true, false)
					require.NoError(t, err)
					unchanged := false
					for _, candidate := range current {
						unchanged = unchanged || candidate.Target == target.Target
					}
					require.True(t, unchanged)
				}
				require.Empty(t, terminal.Reason)
				require.Equal(t, wantReason, terminal.Result.Result.LMDetector.Policy.Reason)
				require.NotNil(t, terminal.Result)
				require.True(t, intelligenceHasLMTestConclusion(observeLMProbe(terminal.Result.Result)))
				require.Equal(t, observeLMProbe(terminal.Result.Result).Category, observeLMProbe(terminal.Result.Result).Verdict)
				require.Equal(t, target.Rule.Model, terminal.RequestModel)
				require.Equal(t, target.Target.Model, terminal.UpstreamModel)
				record, err := svc.store.testLMRecord(ctx, target.Target)
				require.NoError(t, err)
				require.NotNil(t, record)
				require.Len(t, record.History, 1)
				require.Equal(t, observeLMProbe(terminal.Result.Result).RoundID, record.History[0].RoundID)
				require.Equal(t, 3, record.History[0].UsedOutputs)
				<-done
			})
		}
	}
}

func TestIntelligenceTaskCancellationReasons(t *testing.T) {
	const engine = IntelligenceEngineLMDetector
	for _, tc := range []struct {
		name, reason, status string
	}{
		{"upstream_event", "upstream_cancelled", "failed"},
		{"upstream_status", "upstream_cancelled", "failed"},
		// An explicit upstream cancellation outranks a later canceled body read.
		{"upstream_event_read", "upstream_cancelled", "failed"},
		{"upstream_event_read_wrapped", "upstream_cancelled", "failed"},
		{"upstream_status_read", "upstream_cancelled", "failed"},
		{"upstream_status_read_wrapped", "upstream_cancelled", "failed"},
		{"transport", "request_cancelled", "failed"},
		{"wrapped_transport", "request_cancelled", "failed"},
		{"read_transport", "request_cancelled", "failed"},
		{"wrapped_read_transport", "request_cancelled", "failed"},
		{"manual", "cancelled", "cancelled"},
		{"stop", "service_stopped", "failed"},
	} {
		t.Run(engine+"/"+tc.name, func(t *testing.T) {
			svc, _, target := lmTestFixture(t)
			defer svc.Stop()
			entered, proceed := make(chan struct{}), make(chan struct{})
			var requests atomic.Int32
			var enteredOnce sync.Once
			var requestCtx context.Context
			svc.tests.httpUpstream = &intelligenceConcurrentHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				requests.Add(1)
				enteredOnce.Do(func() {
					requestCtx = req.Context()
					close(entered)
				})
				select {
				case <-req.Context().Done():
					return nil, req.Context().Err()
				case <-proceed:
				}
				switch tc.name {
				case "transport":
					return nil, context.Canceled
				case "wrapped_transport":
					return nil, &url.Error{Op: "Post", URL: "https://fixture.invalid", Err: context.Canceled}
				case "read_transport", "wrapped_read_transport", "upstream_event_read", "upstream_event_read_wrapped", "upstream_status_read", "upstream_status_read_wrapped":
					readErr := context.Canceled
					if strings.Contains(tc.name, "wrapped") {
						readErr = &url.Error{Op: "Read", URL: "https://fixture.invalid", Err: readErr}
					}
					response := newJSONResponse(200, "")
					prefix := "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":2,\"output_tokens\":3,\"total_tokens\":5}}}\n\n"
					if strings.HasPrefix(tc.name, "upstream_event_read") {
						prefix = "event: response.cancelled\ndata: {\"response\":{\"usage\":{\"input_tokens\":2,\"output_tokens\":3,\"total_tokens\":5}}}\n\n"
					} else if strings.HasPrefix(tc.name, "upstream_status_read") {
						prefix = "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"cancelled\",\"usage\":{\"input_tokens\":2,\"output_tokens\":3,\"total_tokens\":5}}}\n\n"
					}
					response.Body = io.NopCloser(io.MultiReader(strings.NewReader(prefix), intelligenceProbeReadFailure{err: readErr}))
					return response, nil
				case "upstream_event":
					return newJSONResponse(200, "event: response.cancelled\ndata: {}\n\n"), nil
				default:
					return newJSONResponse(200, "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"cancelled\"}}\n\n"), nil
				}
			}}
			initial, reason := svc.StartManualTask(context.Background(), target.Account.ID, target.Rule.Model)
			require.Empty(t, reason)
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("sample was not dispatched")
			}
			require.NoError(t, requestCtx.Err())
			switch tc.name {
			case "manual":
				require.NoError(t, svc.CancelIntelligenceTask(context.Background(), target.Account.ID, initial.TaskID))
			case "stop":
				svc.Stop()
			default:
				close(proceed)
			}
			snapshot := waitIntelligenceTask(t, svc, target.Account.ID, initial.TaskID, tc.status)
			svc.taskWG.Wait()
			wantRequests := intelligenceSamples
			if tc.name == "manual" || tc.name == "stop" {
				wantRequests = 1
			}
			require.EqualValues(t, wantRequests, requests.Load(), "isolated request cancellation fails one slot without retrying it; parent cancellation stops the round")
			require.Equal(t, tc.reason, snapshot.Reason)
			require.True(t, snapshot.Saved)
			require.Len(t, snapshot.Samples, intelligenceSamples)
			sample := snapshot.Samples[0]
			require.Equal(t, "failed", sample.Status)
			require.Equal(t, tc.reason, sample.Reason)
			require.False(t, sample.Valid)
			require.NotNil(t, snapshot.Result)
			require.Equal(t, tc.reason, snapshot.Result.Reason)
			require.Equal(t, tc.reason, snapshot.Result.Result.reason())
			native := snapshot.Result.Result.LMDetector
			require.NotNil(t, native)
			if strings.Contains(tc.name, "read") {
				usage := IntelligenceUsage{InputTokens: 2 * int64(wantRequests), OutputTokens: 3 * int64(wantRequests), TotalTokens: 5 * int64(wantRequests)}
				require.Equal(t, usage, native.Usage)
			}
			require.Equal(t, tc.status, native.Execution.Status)
			require.Equal(t, tc.reason, native.Execution.Reason)
			require.Equal(t, wantRequests, native.Execution.Requests)
			require.Len(t, native.Samples, wantRequests)
			for _, failedSample := range native.Samples {
				require.False(t, failedSample.Valid)
				require.Equal(t, tc.reason, failedSample.Reason)
			}
			require.Equal(t, sample.IntelligenceSample, native.Samples[0].IntelligenceSample)
			require.Equal(t, "interrupted", native.Samples[0].Completion)
			history, err := svc.store.lmHistory(context.Background(), target.Account.ID)
			require.NoError(t, err)
			require.Len(t, history, 1)
			require.Equal(t, tc.reason, history[0].Execution.Reason)
			if tc.name != "stop" {
				require.NoError(t, svc.serviceCtx.Err(), "a sample cancellation must not stop the service")
			}
		})
	}
}

func TestIntelligenceTaskCrossInstanceCancelAndStop(t *testing.T) {
	for _, action := range []string{"cancel", "stop", "lease", "config"} {
		t.Run(action, func(t *testing.T) {
			svc, upstream, target := intelligenceManualFullSamplingFixture(t)
			defer svc.Stop()
			held := holdIntelligenceTask(svc, upstream)
			initial, reason := svc.StartManualTask(context.Background(), target.Target.AccountID, target.Rule.Model)
			require.Empty(t, reason)
			<-held.entered
			other := NewOpenAIIntelligenceService(svc.settings, svc.store, svc.tests, svc.accounts)
			waitIntelligenceTask(t, other, target.Target.AccountID, initial.TaskID, "running")
			switch action {
			case "cancel":
				require.ErrorIs(t, other.CancelIntelligenceTask(context.Background(), target.Target.AccountID+1, initial.TaskID), ErrIntelligenceTaskNotFound)
				require.NoError(t, other.CancelIntelligenceTask(context.Background(), target.Target.AccountID, initial.TaskID))
			case "stop":
				svc.Stop()
			case "lease":
				require.NoError(t, svc.store.client.Del(context.Background(), intelligenceRouteLeaseKey(target.Target)).Err())
			case "config":
				cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(context.Background())
				require.NoError(t, err)
				cfg.Enabled = false
				intelligenceSaveTestConfig(t, svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, cfg)
				svc.NotifyConfigChanged()
				close(held.proceed)
			}
			status, stopReason := "failed", "lease_lost"
			if action == "cancel" {
				status, stopReason = "cancelled", "cancelled"
			}
			if action == "stop" {
				stopReason = "service_stopped"
			}
			if action == "config" {
				status, stopReason = "completed", ""
			}
			snapshot := waitIntelligenceTask(t, other, target.Target.AccountID, initial.TaskID, status)
			require.Equal(t, stopReason, snapshot.Reason)
			require.Equal(t, action != "lease", snapshot.Saved)
			svc.taskWG.Wait()
			record, err := svc.store.testLMRecord(context.Background(), target.Target)
			require.NoError(t, err)
			if action == "lease" {
				require.Nil(t, record)
			} else {
				require.NotNil(t, record)
			}
			wantCalls := int32(1)
			if action == "config" {
				wantCalls = 3
				require.NotNil(t, snapshot.Result)
				require.True(t, intelligenceHasLMTestConclusion(observeLMProbe(snapshot.Result.Result)))
				require.Equal(t, observeLMProbe(snapshot.Result.Result).Category, observeLMProbe(snapshot.Result.Result).Verdict)
				require.Len(t, record.History, 1)
				require.Equal(t, observeLMProbe(snapshot.Result.Result).RoundID, record.History[0].RoundID)
			}
			require.Equal(t, wantCalls, held.calls.Load())
			require.Zero(t, len(svc.taskCancels))
		})
	}
}

func TestIntelligenceTaskBackgroundSnapshotAndSource(t *testing.T) {
	svc, upstream, target := intelligenceManualFullSamplingFixture(t)
	held := holdIntelligenceTask(svc, upstream)
	cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(context.Background())
	require.NoError(t, err)
	done := make(chan struct{})
	go func() { defer close(done); svc.probe(context.Background(), cfg, target, nil) }()
	<-held.entered
	var task *IntelligenceTaskSnapshot
	require.Eventually(t, func() bool { task = svc.runningTask(context.Background(), target.Target); return task != nil }, time.Second, 10*time.Millisecond)
	require.Equal(t, "background", task.Source)
	record, err := svc.store.testLMRecord(context.Background(), target.Target)
	require.NoError(t, err)
	require.NotNil(t, record)
	require.Equal(t, task.TaskID, record.TaskID)
	require.Equal(t, "background", record.TaskSource)
	require.Equal(t, target.Rule.Model, record.TaskRequestModel)
	close(held.proceed)
	<-done
	terminal := waitIntelligenceTask(t, svc, target.Target.AccountID, task.TaskID, "completed")
	require.Len(t, terminal.Samples, 3)
	raw, err := json.Marshal(terminal)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "owner")
}

func TestIntelligenceTaskBoundedCopiesTTLAndObservers(t *testing.T) {
	svc, _, target := intelligenceManualFixture(t)
	ctx := context.Background()
	task := newIntelligenceTask(target.Target.AccountID, target.Rule.Model, "manual")
	task.setTarget(target)
	source := IntelligenceSample{Index: 1, Prompt: "question", Answer: "answer", Status: "completed", Valid: true}
	require.NoError(t, task.emit("sample", &source))
	source.Answer = "mutated"
	require.Equal(t, "answer", task.copy().Samples[0].Answer)
	copy := task.copy()
	copy.Samples[0].Answer = "observer mutation"
	require.Equal(t, "answer", task.copy().Samples[0].Answer)
	for index := 1; index <= 8; index++ {
		require.NoError(t, task.emit("sample", &IntelligenceSample{Index: index, Prompt: "prompt", Answer: strings.Repeat("\x00", intelligenceTaskSampleBytes+1)}))
	}
	snapshot := task.copy()
	require.Len(t, snapshot.Samples, 5)
	require.True(t, snapshot.Truncated)
	encoded, err := json.Marshal(snapshot)
	require.NoError(t, err)
	require.LessOrEqual(t, len(encoded), intelligenceTaskMaxBytes)
	for _, sample := range snapshot.Samples {
		require.LessOrEqual(t, len(sample.Prompt)+len(sample.Answer), intelligenceTaskSampleBytes)
		require.True(t, sample.Truncated)
	}
	task.publish(svc)
	ttl, err := svc.store.client.TTL(ctx, intelligenceTaskKeyName(snapshot.TaskID)).Result()
	require.NoError(t, err)
	require.Equal(t, intelligenceTaskRunningTTL, ttl)
	task.complete(errors.New("cancelled"))
	task.publish(svc)
	ttl, err = svc.store.client.TTL(ctx, intelligenceTaskKeyName(snapshot.TaskID)).Result()
	require.NoError(t, err)
	require.Equal(t, intelligenceTaskTerminalTTL, ttl)
	_, err = svc.IntelligenceTask(ctx, target.Target.AccountID+1, snapshot.TaskID)
	require.ErrorIs(t, err, ErrIntelligenceTaskNotFound)
	releases := []func(){}
	for i := 0; i < 8; i++ {
		release, err := svc.ObserveIntelligenceTask(snapshot.TaskID)
		require.NoError(t, err)
		releases = append(releases, release)
	}
	_, err = svc.ObserveIntelligenceTask(snapshot.TaskID)
	require.ErrorIs(t, err, ErrIntelligenceObservers)
	for _, release := range releases {
		release()
		release()
	}
	require.Empty(t, svc.observers)
	require.NoError(t, svc.store.client.Del(ctx, intelligenceTaskKeyName(snapshot.TaskID)).Err())
	_, err = svc.IntelligenceTask(ctx, target.Target.AccountID, snapshot.TaskID)
	require.ErrorIs(t, err, ErrIntelligenceTaskNotFound)
}

type intelligenceTaskReadCompletion struct {
	redis.UniversalClient
	leaseKey string
	complete func()
	once     sync.Once
}

func (c *intelligenceTaskReadCompletion) Get(ctx context.Context, key string) *redis.StringCmd {
	if key == c.leaseKey {
		c.once.Do(c.complete)
	}
	return c.UniversalClient.Get(ctx, key)
}
func TestIntelligenceTaskCompletionDuringSubscription(t *testing.T) {
	svc, _, target := intelligenceManualFixture(t)
	task := newIntelligenceTask(target.Target.AccountID, target.Rule.Model, "background")
	task.setTarget(target)
	ctx := context.WithValue(context.Background(), intelligenceTaskKey{}, task)
	_, release, ok := svc.acquireIntelligenceRoute(ctx, target.Target)
	require.True(t, ok)
	task.publish(svc)
	client := svc.store.client
	svc.store.client = &intelligenceTaskReadCompletion{UniversalClient: client, leaseKey: intelligenceRouteLeaseKey(target.Target), complete: func() {
		_ = task.emit("result", IntelligenceManualResult{Result: IntelligenceResult{LMDetector: &LMDetectorResult{Engine: IntelligenceEngineLMDetector, Execution: LMDetectorExecution{Status: "completed"}, Comparison: LMDetectorComparison{Status: "match"}, Prediction: target.Rule.ExpectedModelID, Analysis: LMDetectorAnalysis{ValidSamples: 1}}}, Saved: true})
		task.complete(nil)
		task.publish(svc)
		release()
	}}
	snapshot, err := svc.IntelligenceTask(ctx, target.Target.AccountID, task.snapshot.TaskID)
	require.NoError(t, err)
	require.Equal(t, "completed", snapshot.Status)
	require.True(t, snapshot.Saved)
}

type intelligenceTaskWriteRecorder struct {
	redis.UniversalClient
	mu       sync.Mutex
	writes   []time.Time
	statuses []string
}

func (c *intelligenceTaskWriteRecorder) Set(ctx context.Context, key string, value any, ttl time.Duration) *redis.StatusCmd {
	if strings.HasPrefix(key, "intelligence:engines:lm-detector:task:") {
		var task IntelligenceTaskSnapshot
		if raw, ok := value.([]byte); ok && json.Unmarshal(raw, &task) == nil {
			c.mu.Lock()
			c.writes = append(c.writes, time.Now())
			c.statuses = append(c.statuses, task.Status)
			c.mu.Unlock()
		}
	}
	return c.UniversalClient.Set(ctx, key, value, ttl)
}
func TestIntelligenceTaskPublicationThrottleAndImmediateTerminal(t *testing.T) {
	svc, _, target := intelligenceManualFixture(t)
	client := &intelligenceTaskWriteRecorder{UniversalClient: svc.store.client}
	svc.store.client = client
	task := newIntelligenceTask(target.Target.AccountID, target.Rule.Model, "background")
	task.setTarget(target)
	ctx, cancel := context.WithCancelCause(context.WithValue(context.Background(), intelligenceTaskKey{}, task))
	defer cancel(nil)
	ctx, release, ok := svc.acquireIntelligenceRoute(ctx, target.Target)
	require.True(t, ok)
	defer release()
	stop := task.activate(ctx, svc, cancel)
	defer stop()
	<-task.ready
	for i := 0; i < 100; i++ {
		require.NoError(t, task.emit("progress", IntelligenceProgress{Index: 1, Total: 3, Delta: "x"}))
	}
	require.Eventually(t, func() bool { client.mu.Lock(); defer client.mu.Unlock(); return len(client.writes) >= 2 }, 2*time.Second, 10*time.Millisecond)
	client.mu.Lock()
	require.GreaterOrEqual(t, client.writes[1].Sub(client.writes[0]), 450*time.Millisecond)
	client.mu.Unlock()
	started := time.Now()
	_ = task.emit("result", IntelligenceManualResult{Result: IntelligenceResult{LMDetector: &LMDetectorResult{Engine: IntelligenceEngineLMDetector, Execution: LMDetectorExecution{Status: "completed"}, Comparison: LMDetectorComparison{Status: "match"}, Prediction: target.Rule.ExpectedModelID, Analysis: LMDetectorAnalysis{ValidSamples: 1}}}, Saved: true})
	task.complete(nil)
	stop()
	client.mu.Lock()
	defer client.mu.Unlock()
	require.Equal(t, "completed", client.statuses[len(client.statuses)-1])
	require.Less(t, client.writes[len(client.writes)-1].Sub(started), 500*time.Millisecond)
	require.Len(t, client.writes, 3)
}

type intelligenceTaskProjectionFailure struct{ redis.UniversalClient }

func (c intelligenceTaskProjectionFailure) MGet(ctx context.Context, keys ...string) *redis.SliceCmd {
	return redis.NewSliceResult(nil, errors.New("runtime observation unavailable"))
}

func TestLMDetectorTaskResultTrimming(t *testing.T) {
	for _, layer := range []string{"complete", "samples", "candidates", "summary"} {
		t.Run(layer, func(t *testing.T) {
			svc, _, target := lmTestFixture(t)
			defer svc.Stop()
			ctx := context.Background()
			probability, other := .972, .028
			result := newLMResult(target.LMBank.Metadata(), target.Rule, target.Target.Model, time.Now(), "trim")
			result.Execution = LMDetectorExecution{Status: "completed", CompletedSamples: 1, TotalSamples: 3, Requests: 1}
			result.Prediction = "synthetic-a"
			result.Analysis = LMDetectorAnalysis{Status: "partial", ValidSamples: 1, Probability: &probability, ProbabilityStatus: "partial_estimated", Candidates: []LMDetectorCandidate{{ModelID: "synthetic-a", Rank: 1, Score: 1, Probability: &probability}, {ModelID: "synthetic-b", Rank: 2, Score: 0, Probability: &other}}}
			result.Samples = []LMDetectorSample{{IntelligenceSample: IntelligenceSample{Index: 1, Answer: lmTestText(), Valid: true}}}
			switch layer {
			case "samples":
				result.Samples[0].Answer = strings.Repeat("47,", 70*1024)
			case "candidates":
				result.Analysis.Candidates[0].ModelName = strings.Repeat("candidate", 25*1024)
			case "summary":
				result.RequestParameters["large"] = strings.Repeat("metadata", 25*1024)
			}
			result.EvidenceKey = lmResultKey(target.Target)
			original, err := json.Marshal(result)
			require.NoError(t, err)
			pipe := svc.store.client.TxPipeline()
			defer pipe.Discard()
			require.NoError(t, svc.store.saveLM(ctx, target.Target, result, pipe))
			task := newIntelligenceTask(target.Account.ID, target.Rule.Model, "manual")
			task.setTarget(target)
			require.NoError(t, task.emit("result", IntelligenceManualResult{Result: IntelligenceResult{LMDetector: result}, Saved: true}))
			task.complete(nil)
			snapshot := task.copy()
			require.Equal(t, "completed", snapshot.Status)
			require.True(t, snapshot.Saved)
			require.Empty(t, snapshot.Reason)
			require.Equal(t, layer != "complete", snapshot.Truncated)
			if layer == "summary" {
				require.Nil(t, snapshot.Result)
			} else {
				require.NotNil(t, snapshot.Result)
				visible := snapshot.Result.Result.LMDetector
				require.Equal(t, result.Analysis.Probability, visible.Analysis.Probability)
				require.Equal(t, result.Analysis.ProbabilityStatus, visible.Analysis.ProbabilityStatus)
				require.Equal(t, 1, visible.Analysis.ValidSamples)
				require.False(t, visible.Analysis.Calibrated)
				if layer == "complete" {
					require.Equal(t, result.Samples, visible.Samples)
				} else {
					require.Empty(t, visible.Samples)
				}
				if layer == "candidates" {
					require.Empty(t, visible.Analysis.Candidates)
				} else {
					require.Equal(t, result.Analysis.Candidates, visible.Analysis.Candidates)
				}
				raw, err := json.Marshal(snapshot.Result)
				require.NoError(t, err)
				require.Less(t, len(raw), 128*1024)
				*visible.Analysis.Probability = 0
			}
			after, err := json.Marshal(result)
			require.NoError(t, err)
			require.Equal(t, original, after)
			persisted, err := svc.store.lmLatest(ctx, target.Target)
			require.NoError(t, err)
			stored, err := json.Marshal(persisted)
			require.NoError(t, err)
			require.JSONEq(t, string(original), string(stored))
			history, err := svc.store.lmHistory(ctx, target.Account.ID)
			require.NoError(t, err)
			require.Len(t, history, 1)
			require.Equal(t, result.Analysis, history[0].Analysis)
			require.Equal(t, result.Samples, history[0].Samples)
		})
	}
}

func TestLMDetectorTaskOversizeSummaryPreservesTerminalStatus(t *testing.T) {
	for _, source := range []string{"manual", "background"} {
		for _, tc := range []struct {
			status string
			saved  bool
		}{{"completed", true}, {"completed", false}, {"failed", true}, {"failed", false}, {"cancelled", true}, {"cancelled", false}} {
			status := tc.status
			name := source + "/" + status + "/unsaved"
			if tc.saved {
				name = source + "/" + status + "/saved"
			}
			t.Run(name, func(t *testing.T) {
				task := newIntelligenceTask(1, "model", source)
				task.snapshot.Engine = IntelligenceEngineLMDetector
				reason := ""
				if status == "failed" {
					reason = "http_400"
				}
				if status == "cancelled" {
					reason = "cancelled"
				}
				result := LMDetectorResult{Engine: IntelligenceEngineLMDetector, Execution: LMDetectorExecution{Status: status, Reason: reason}, RequestParameters: map[string]any{"large": strings.Repeat("metadata", 25*1024)}}
				original, err := json.Marshal(result)
				require.NoError(t, err)
				metadataReason := ""
				if status == "completed" && !tc.saved {
					metadataReason = "storage_error"
				}
				require.NoError(t, task.emit("result", IntelligenceManualResult{Result: IntelligenceResult{LMDetector: &result}, Saved: tc.saved, Reason: metadataReason}))
				require.NoError(t, task.emit("done", map[string]any{"saved": tc.saved, "reason": metadataReason}))
				task.complete(context.Canceled)
				snapshot := task.copy()
				expectedStatus := status
				if metadataReason != "" {
					expectedStatus = "failed"
				}
				require.Equal(t, expectedStatus, snapshot.Status)
				if metadataReason != "" {
					reason = metadataReason
				}
				require.Equal(t, reason, snapshot.Reason)
				require.Equal(t, tc.saved, snapshot.Saved)
				require.True(t, snapshot.Truncated)
				require.Nil(t, snapshot.Result)
				payload, err := json.Marshal(snapshot)
				require.NoError(t, err)
				require.Less(t, len(payload), 128*1024)
				require.NotContains(t, string(payload), "native_result")
				after, err := json.Marshal(result)
				require.NoError(t, err)
				require.Equal(t, original, after)
			})
		}
	}
	for _, status := range []string{"", "running", "unknown"} {
		task := newIntelligenceTask(1, "model", "manual")
		result := LMDetectorResult{Execution: LMDetectorExecution{Status: status}, RequestParameters: map[string]any{"large": strings.Repeat("metadata", 25*1024)}}
		require.NoError(t, task.emit("result", IntelligenceManualResult{Result: IntelligenceResult{LMDetector: &result}}))
		task.complete(context.DeadlineExceeded)
		require.Equal(t, "failed", task.copy().Status)
		require.Equal(t, "timeout", task.copy().Reason)
	}
}

func TestLMDetectorTaskReasonBoundAndCopyFallback(t *testing.T) {
	longReason := strings.Repeat("reason-", 20*1024)
	for _, status := range []string{"completed", "failed", "cancelled"} {
		t.Run(status, func(t *testing.T) {
			task := newIntelligenceTask(1, "model", "manual")
			task.snapshot.Engine = IntelligenceEngineLMDetector
			native := &LMDetectorResult{Engine: IntelligenceEngineLMDetector, Execution: LMDetectorExecution{Status: status, Reason: longReason}}
			manual := IntelligenceManualResult{Result: IntelligenceResult{LMDetector: native}, Saved: status == "completed", Reason: longReason}
			require.NoError(t, task.emit("result", manual))
			require.NoError(t, task.emit("done", map[string]any{"saved": manual.Saved, "reason": longReason}))
			task.complete(context.Canceled)
			snapshot := task.copy()
			expectedStatus := "failed"
			if status == "cancelled" {
				expectedStatus = "cancelled"
			}
			require.Equal(t, expectedStatus, snapshot.Status)
			require.Equal(t, longReason[:512], snapshot.Reason)
			require.LessOrEqual(t, len(snapshot.Reason), 512)
			if snapshot.Result != nil {
				require.LessOrEqual(t, len(snapshot.Result.Reason), 512)
				require.LessOrEqual(t, len(snapshot.Result.Result.LMDetector.Execution.Reason), 512)
			}
		})
	}

	task := newIntelligenceTask(1, "model", "manual")
	task.snapshot.Status = "completed"
	task.snapshot.Saved = true
	task.snapshot.Reason = "completed"
	large := strings.Repeat("payload-", 400*1024)
	task.snapshot.Result = &IntelligenceManualResult{Result: IntelligenceResult{LMDetector: &LMDetectorResult{Engine: IntelligenceEngineLMDetector, Execution: LMDetectorExecution{Status: "completed"}, RequestParameters: map[string]any{"large": large}}}, Saved: true}
	before, err := json.Marshal(task.snapshot.Result)
	require.NoError(t, err)
	snapshot := task.copy()
	require.True(t, snapshot.Truncated)
	require.Equal(t, "completed", snapshot.Status)
	require.True(t, snapshot.Saved)
	require.Equal(t, "completed", snapshot.Reason)
	require.Nil(t, snapshot.Result)
	after, err := json.Marshal(task.snapshot.Result)
	require.NoError(t, err)
	require.Equal(t, before, after)
	raw, err := json.Marshal(snapshot)
	require.NoError(t, err)
	require.Less(t, len(raw), intelligenceTaskMaxBytes)
}

func TestIntelligenceTaskManualRetryProgressResetsAnswer(t *testing.T) {
	for _, source := range []string{"manual", "background"} {
		task := newIntelligenceTask(1, "model", source)
		for _, delta := range []string{"", "old attempt", "", "new attempt"} {
			require.NoError(t, task.emit("progress", IntelligenceProgress{Index: 1, Total: 3, Prompt: "same question", Delta: delta}))
		}
		want := "new attempt"
		if source == "background" {
			want = "old attemptnew attempt"
		}
		require.Equal(t, want, task.copy().Samples[0].Answer)
	}
}

type intelligenceTaskFailingCache struct{ redis.UniversalClient }

func (c intelligenceTaskFailingCache) Set(ctx context.Context, key string, value any, ttl time.Duration) *redis.StatusCmd {
	if strings.HasPrefix(key, "intelligence:engines:lm-detector:task:") {
		return redis.NewStatusResult("", errors.New("observation cache unavailable"))
	}
	return c.UniversalClient.Set(ctx, key, value, ttl)
}
func TestIntelligenceTaskObservationFailurePreservesPaidResult(t *testing.T) {
	svc, upstream, target := intelligenceManualFullSamplingFixture(t)
	svc.store.client = intelligenceTaskFailingCache{svc.store.client}
	initial, reason := svc.StartManualTask(context.Background(), target.Target.AccountID, target.Rule.Model)
	require.Empty(t, reason)
	require.NotNil(t, initial)
	svc.taskWG.Wait()
	require.Len(t, upstream.requests, 3)
	record, err := svc.store.testLMRecord(context.Background(), target.Target)
	require.NoError(t, err)
	require.NotNil(t, record)
	require.Len(t, record.History, 1)
	svc.Stop()
}
