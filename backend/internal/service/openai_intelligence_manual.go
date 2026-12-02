package service

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"
)

// IntelligenceEventSink receives synchronous events. Service tasks use an isolated snapshot publisher.
type IntelligenceEventSink func(string, any) error

// One shared round budget covers LM samples and request retries.
const (
	intelligenceSampleTimeout         = 120 * time.Second
	intelligenceSampleExtendedTimeout = 180 * time.Second
	intelligenceRoundTimeout          = 600 * time.Second
	intelligenceMaxAttempts           = intelligenceSamples + 2
	IntelligenceManualTimeout         = intelligenceRoundTimeout + 30*time.Second
)

type IntelligenceProgress struct {
	Status        string `json:"status,omitempty"`
	Index         int    `json:"index"`
	Total         int    `json:"total"`
	Prompt        string `json:"prompt"`
	Delta         string `json:"delta,omitempty"` // Preview only; sample.answer is the final snapshot.
	ExpectedCount int    `json:"expected_count"`
	ReceivedCount int    `json:"received_count"`
}
type IntelligenceSample struct {
	Index         int    `json:"index"`
	Prompt        string `json:"prompt"`
	Answer        string `json:"answer"`
	Status        string `json:"status"`
	Valid         bool   `json:"valid"`
	Reason        string `json:"reason"`
	ExpectedCount int    `json:"expected_count"`
	ReceivedCount int    `json:"received_count"`
}
type IntelligenceManualResult struct {
	Result IntelligenceResult `json:"result"`
	Saved  bool               `json:"saved"`
	Reason string             `json:"reason"`
}

func (r IntelligenceManualResult) MarshalJSON() ([]byte, error) {
	var native *IntelligenceResult
	discarded := r.Result.LMDetector != nil && r.Result.LMDetector.Execution.Status == "discarded"
	if r.Result.LMDetector != nil && !discarded {
		native = &r.Result
	}
	return json.Marshal(struct {
		Result    *IntelligenceResult `json:"result,omitempty"`
		Saved     bool                `json:"saved"`
		Reason    string              `json:"reason"`
		Discarded bool                `json:"discarded,omitempty"`
	}{native, r.Saved && !discarded, r.Reason, discarded})
}

type intelligenceRequestedRouteKey struct{}
type intelligenceManualRecordOnlyKey struct{}
type intelligenceManualRecoveryKey struct{}

type intelligenceManualPause struct {
	Model  string
	Reason string
	Owner  string
}

// Recovery is pinned to the restrictions observed before this manual probe.
// The original owner and value remain the only authority for removing a pause.
type intelligenceManualRecovery struct {
	Target          IntelligenceTarget
	Cooldown        string
	CooldownBlocked bool
	PendingSync     bool
	Pauses          []intelligenceManualPause
	PeriodTaskID    string
}

func manualIntelligenceRecovery(ctx context.Context) *intelligenceManualRecovery {
	recovery, _ := ctx.Value(intelligenceManualRecoveryKey{}).(*intelligenceManualRecovery)
	return recovery
}

func (r *intelligenceManualRecovery) blocked() bool {
	return r != nil && (r.CooldownBlocked || len(r.Pauses) > 0)
}
func (s *OpenAIIntelligenceService) prepareManualIntelligenceRecovery(ctx context.Context, target IntelligenceAccountTarget) (*intelligenceManualRecovery, error) {
	recovery := &intelligenceManualRecovery{Target: target.Target}
	raw, err := s.store.client.Get(ctx, lmCooldownKey(target.Target)).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return nil, err
	}
	if err == nil {
		var cooldown lmCooldown
		if err := json.Unmarshal([]byte(raw), &cooldown); err != nil {
			return nil, err
		}
		recovery.Cooldown = raw
		recovery.CooldownBlocked = cooldown.Evidence == lmResultKey(target.Target) && cooldown.Until.After(time.Now())
	}
	// The original native task identifies the request source. A current route
	// alias cannot establish which source owned an older pause.
	capture := func(model, reason string) {
		var state TempUnschedState
		if json.Unmarshal([]byte(reason), &state) != nil || state.Source != IntelligenceConditionSource || state.TaskID == "" || (state.Phase != "pending" && state.Phase != "confirmed") || state.SampleModel != target.Target.Model {
			return
		}
		if model == "" && state.Scope != TempUnschedScopeAccount || model != "" && (state.Scope != TempUnschedScopeModel || state.Model != model) {
			return
		}
		if !s.store.lmConditionPauseMatches(ctx, target.Target, state) {
			return
		}
		recovery.Pauses = append(recovery.Pauses, intelligenceManualPause{Model: model, Reason: reason, Owner: state.TaskID})
	}
	account := target.Account
	if account.TempUnschedulableUntil != nil && account.TempUnschedulableUntil.After(time.Now()) {
		capture("", account.TempUnschedulableReason)
	}
	limits, _ := account.Extra[modelRateLimitsKey].(map[string]any)
	for model, value := range limits {
		if !account.isRateLimitActiveForKey(model) {
			continue
		}
		entry, _ := value.(map[string]any)
		reason, _ := entry["reason"].(string)
		capture(model, reason)
	}
	previous, err := s.store.lmLatest(ctx, target.Target)
	if err != nil {
		return nil, err
	}
	recovery.PendingSync = previous != nil && previous.Policy.StorageReason == intelligenceConditionRecoveryUnconfirmed
	return recovery, nil
}

func (s *OpenAIIntelligenceService) activeManualIntelligenceRecovery(ctx context.Context, recovery *intelligenceManualRecovery) (bool, bool, error) {
	cooldownActive, pauseActive := false, false
	if recovery.CooldownBlocked {
		raw, err := s.store.client.Get(ctx, lmCooldownKey(recovery.Target)).Result()
		if err != nil && !errors.Is(err, redis.Nil) {
			return false, false, err
		}
		var cooldown lmCooldown
		cooldownActive = err == nil && raw == recovery.Cooldown && json.Unmarshal([]byte(raw), &cooldown) == nil && cooldown.Until.After(time.Now())
	}
	if len(recovery.Pauses) > 0 {
		account, err := s.accounts.GetByID(ctx, recovery.Target.AccountID)
		if err != nil || account == nil {
			return false, false, errors.New("intelligence recovery account unavailable")
		}
		for _, pause := range recovery.Pauses {
			active, reason := intelligenceConditionPauseState(account, pause.Model)
			pauseActive = pauseActive || active && reason == pause.Reason
		}
	}
	return cooldownActive, pauseActive, nil
}

func intelligencePrivateHealthProbe(ctx context.Context) bool {
	return conditionRun(ctx) != nil || manualIntelligenceRecovery(ctx) != nil
}

type intelligenceRunKey struct {
	account        int64
	request, route string
	compact        bool
}

func (s *OpenAIIntelligenceService) acquireTarget(t IntelligenceTarget) (func(), bool) {
	release, reason := s.acquireTargetWithReason(t)
	return release, reason == ""
}

func (s *OpenAIIntelligenceService) acquireTargetWithReason(t IntelligenceTarget) (func(), string) {
	return s.acquireIntelligenceTarget(t, nil)
}

// The caller supplies its scheduling snapshot; admission performs no config reads.
func (s *OpenAIIntelligenceService) acquireAutomaticTarget(t IntelligenceTarget, cfg OpenAIIntelligenceDetectionConfig) (func(), bool) {
	release, reason := s.acquireIntelligenceTarget(t, &cfg)
	return release, reason == ""
}

func (s *OpenAIIntelligenceService) acquireIntelligenceTarget(t IntelligenceTarget, automatic *OpenAIIntelligenceDetectionConfig) (func(), string) {
	key := intelligenceRunKey{t.AccountID, t.RequestModel, t.Model, t.Compact}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return nil, "service_unavailable"
	}
	if s.running[key] {
		return nil, "busy"
	}
	if automatic != nil {
		maxAccounts, maxTasks := automatic.AutoMaxAccounts, automatic.AutoMaxTasksPerAccount
		if maxAccounts == 0 {
			maxAccounts = intelligenceDefaultAutoMaxAccounts
		}
		if maxTasks == 0 {
			maxTasks = intelligenceDefaultAutoMaxTasksPerAccount
		}
		count := s.autoRunning[t.AccountID]
		if count >= maxTasks || count == 0 && len(s.autoRunning) >= maxAccounts {
			return nil, "concurrency_full"
		}
		if s.autoRunning == nil {
			s.autoRunning = make(map[int64]int)
		}
		s.autoRunning[t.AccountID] = count + 1
	}
	if s.running == nil {
		s.running = make(map[intelligenceRunKey]bool)
	}
	s.running[key] = true
	released := false
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if released {
			return
		}
		released = true
		delete(s.running, key)
		if automatic != nil {
			if count := s.autoRunning[t.AccountID]; count > 1 {
				s.autoRunning[t.AccountID] = count - 1
			} else {
				delete(s.autoRunning, t.AccountID)
			}
		}
	}, ""
}

// ManualTest uses the same admission, sampling and native result store as the worker.
func (s *OpenAIIntelligenceService) ManualTest(ctx context.Context, accountID int64, model string, sink IntelligenceEventSink) error {
	ctx = context.WithValue(ctx, intelligenceSourceKey{}, "manual")
	ctx, timeout := context.WithTimeout(ctx, IntelligenceManualTimeout)
	defer timeout()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	emit := func(event string, data any) error {
		if ctx.Err() != nil {
			// Finalize owned sample state even when sampling cancellation prevents
			// delivery to observers. This path performs no IO or new probe work.
			if event == "sample" {
				if task, _ := ctx.Value(intelligenceTaskKey{}).(*intelligenceTask); task != nil {
					_ = task.emit(event, data)
				}
			}
			return ctx.Err()
		}
		if sink == nil {
			return nil
		}
		if err := sink(event, data); err != nil {
			cancel(err)
			return err
		}
		return nil
	}
	engine := IntelligenceEngineLMDetector
	var releaseCompletedRoute func()
	finish := func(result IntelligenceResult, saved bool, reason string) error {
		if task, _ := ctx.Value(intelligenceTaskKey{}).(*intelligenceTask); task != nil {
			_ = task.emit("result", IntelligenceManualResult{result, saved, reason})
			task.complete(nil)
			task.mu.Lock()
			active, discarded := task.active, task.snapshot.Discarded
			task.mu.Unlock()
			if active || discarded {
				task.publish(s)
			}
		}
		// Summary persistence is complete before clients refresh on result/done.
		if releaseCompletedRoute != nil {
			releaseCompletedRoute()
			releaseCompletedRoute = nil
		}
		if err := emit("result", IntelligenceManualResult{result, saved, reason}); err != nil {
			return err
		}
		return emit("done", IntelligenceManualResult{result, saved, reason})
	}
	reject := func(reason string) error {
		result := intelligenceRejectedResult(engine, model, reason)
		if reason == "account_rate_limited" && result.LMDetector != nil {
			result.LMDetector.Execution.Status = "discarded"
		}
		return finish(result, false, reason)
	}
	if s == nil || s.settings == nil || s.store == nil || s.store.client == nil || s.tests == nil || s.accounts == nil {
		return reject("service_unavailable")
	}
	cfg, err := s.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
	if err != nil {
		return reject("configuration_unavailable")
	}
	engine = cfg.engine()
	account, err := s.accounts.GetByID(ctx, accountID)
	if err != nil || account == nil {
		return reject("account_unavailable")
	}
	cfg = intelligenceLinkedAccountConfig(account, cfg)
	linkedRule := intelligenceLinkedRule(cfg, model)
	if _, valid := IntelligenceAccountMode(intelligenceAccountForEngine(account, cfg.engine())); !valid {
		return reject("configuration_invalid")
	}
	if linkedRule != nil {
		if task, _ := ctx.Value(intelligenceTaskKey{}).(*intelligenceTask); task == nil {
			ctx = context.WithValue(ctx, intelligenceTaskKey{}, newIntelligenceTask(accountID, linkedRule.RequestModels[0], "manual"))
		}
	}
	reuseUnavailableSource := func() (bool, error) {
		if linkedRule == nil || !intelligenceSupportsModel(intelligenceSupportedModels(ctx, s.settings, account), model) {
			return false, nil
		}
		return s.reuseIntelligenceLinkedGroup(ctx, accountID, linkedRule.ID, model)
	}
	resolvedTargets, err := resolveIntelligenceAccountTargetsWithError(ctx, s.settings, account, cfg, true, false)
	if err != nil {
		if reused, reuseErr := reuseUnavailableSource(); reuseErr != nil {
			return reject("storage_unavailable")
		} else if reused {
			return emit("done", s.linkedReuseSnapshot(ctx))
		}
		return reject(LMDetectorBankErrorCode(err))
	}
	route, _ := ctx.Value(intelligenceRequestedRouteKey{}).(string)
	target := intelligenceLinkedSourceTarget(resolvedTargets, cfg, model, route)
	if target == nil {
		if reused, reuseErr := reuseUnavailableSource(); reuseErr != nil {
			return reject("storage_unavailable")
		} else if reused {
			return emit("done", s.linkedReuseSnapshot(ctx))
		}
		return reject("unsupported_model")
	}
	if target.Target.Engine == IntelligenceEngineLMDetector {
		recovery, err := s.prepareManualIntelligenceRecovery(ctx, *target)
		if err != nil {
			return reject("storage_unavailable")
		}
		ctx = context.WithValue(ctx, intelligenceManualRecoveryKey{}, recovery)
	}
	if target.linked != nil {
		if reused, err := s.reuseIntelligenceLinkedPeriod(ctx, *target, model); err != nil {
			return reject("storage_unavailable")
		} else if reused {
			return emit("done", s.linkedReuseSnapshot(ctx))
		}
	}
	// A task admitted with automatic detection disabled stays record-only even
	// when configuration is enabled again while its samples are running.
	recordOnly := ""
	if !cfg.Enabled {
		recordOnly = "disabled"
	} else if !effectiveIntelligenceAccountEnabled(account, cfg) {
		recordOnly = "account_disabled"
	} else if target.Rule.EffectiveMode() == IntelligenceModeDisabled {
		recordOnly = "model_disabled"
	}
	if recordOnly != "" {
		ctx = context.WithValue(ctx, intelligenceManualRecordOnlyKey{}, recordOnly)
	}
	if target.Conflict {
		return reject("configuration_conflict")
	}
	if target.UnsupportedReason != "" {
		return reject(target.UnsupportedReason)
	}
	if reason := intelligenceCredentialAdmissionReason(*target); reason != "" {
		return reject(reason)
	}
	busy := func(reason string) error {
		return emit("done", struct {
			Saved  bool   `json:"saved"`
			Reason string `json:"reason"`
			Status string `json:"status"`
		}{false, reason, "busy"})
	}
	if task, _ := ctx.Value(intelligenceTaskKey{}).(*intelligenceTask); task != nil {
		task.setTarget(*target)
	}
	release, admissionReason := s.acquireTargetWithReason(target.Target)
	if admissionReason != "" {
		if reused, _ := s.reuseIntelligenceLinkedPeriod(ctx, *target, model); reused {
			return emit("done", s.linkedReuseSnapshot(ctx))
		}
		return busy(admissionReason)
	}
	defer release()
	ctx, releaseRoute, ok, err := s.tryAcquireIntelligenceRoute(ctx, target.Target)
	if err != nil {
		return reject("storage_unavailable")
	}
	if !ok {
		if reused, _ := s.reuseIntelligenceLinkedPeriod(ctx, *target, model); reused {
			return emit("done", s.linkedReuseSnapshot(ctx))
		}
		return busy("busy")
	}
	defer releaseRoute()
	releaseCompletedRoute = releaseRoute
	health := s.conditionHealthAccount(ctx, target.Account)
	if reason := intelligenceAccountAvailabilityReason(ctx, health); reason != "" {
		return reject(reason)
	}
	if intelligenceAccountRateLimited(ctx, health, target.Rule.Model) {
		return reject("account_rate_limited")
	}
	if s.tests.intelligenceAccountRuntimeBlocked(ctx, health, target.Rule.Model, target.RequireCompact) {
		return reject("account_unavailable")
	}
	previous, err := intelligenceDetector(target.Target.Engine).Previous(ctx, s.store, target.Target)
	if err != nil {
		return reject("storage_unavailable")
	}
	if reason := s.tests.intelligenceExcelAdmissionReason(ctx, account); reason != "" {
		return reject(reason)
	}
	if period, admitted, err := s.admitIntelligenceLinkedPeriod(ctx, cfg, *target, model); err != nil {
		return reject("storage_unavailable")
	} else if !admitted {
		if period != nil {
			_, _ = s.reuseIntelligenceLinkedPeriod(ctx, *target, model)
			return emit("done", s.linkedReuseSnapshot(ctx))
		}
		return busy("busy")
	}
	if task, _ := ctx.Value(intelligenceTaskKey{}).(*intelligenceTask); task != nil {
		stop := task.activate(ctx, s, cancel)
		defer stop()
	}
	startErr := emit("start", struct {
		AccountID       int64  `json:"account_id"`
		RequestModel    string `json:"request_model"`
		UpstreamModel   string `json:"upstream_model"`
		ExpectedModelID string `json:"expected_model_id"`
		Mode            string `json:"mode"`
		Total           int    `json:"total"`
	}{accountID, target.Rule.Model, target.Target.Model, target.Rule.ExpectedModelID, target.Rule.EffectiveMode(), intelligenceSamples})
	result, saved, reason := s.executeIntelligence(ctx, *target, previous, emit)
	finishErr := finish(result, saved, reason)
	if startErr != nil {
		return startErr
	}
	return finishErr
}
