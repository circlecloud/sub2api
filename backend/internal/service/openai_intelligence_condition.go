package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	IntelligenceTriggerInterval              = "interval"
	IntelligenceTriggerCondition             = "condition"
	IntelligenceConditionContinue            = "continue"
	IntelligenceConditionPause               = "pause"
	IntelligenceConditionSource              = "lm-detector"
	intelligenceConditionRecoveryUnconfirmed = "condition_recovery_unconfirmed"
)

type IntelligenceConditionRule struct {
	TempUnschedulableRule
	WindowMinutes int    `json:"window_minutes"`
	Threshold     int    `json:"threshold"`
	OnTrigger     string `json:"on_trigger"`
}

func normalizeIntelligenceConditions(rules []IntelligenceConditionRule) error {
	if len(rules) > 20 {
		return fmt.Errorf("intelligence detection accepts at most 20 condition rules")
	}
	for i := range rules {
		r := &rules[i]
		if r.Scope == "" {
			r.Scope = TempUnschedScopeAccount
		}
		if r.OnTrigger == "" {
			r.OnTrigger = IntelligenceConditionContinue
		}
		if r.ErrorCode < 400 || r.ErrorCode > 599 || r.WindowMinutes < 1 || r.WindowMinutes > 1440 || r.DurationMinutes < 1 || r.DurationMinutes > 1440 || r.Threshold < 1 || r.Threshold > 1000 || (r.Scope != TempUnschedScopeAccount && r.Scope != TempUnschedScopeModel) || (r.OnTrigger != IntelligenceConditionContinue && r.OnTrigger != IntelligenceConditionPause) {
			return fmt.Errorf("invalid intelligence condition rule %d", i+1)
		}
		if len(r.Keywords) > 20 || len(r.Description) > 500 {
			return fmt.Errorf("intelligence condition rule %d: too many keywords or long description", i+1)
		}
		r.Keywords = append([]string{}, r.Keywords...)
		for j, k := range r.Keywords {
			k = strings.TrimSpace(k)
			if k == "" || len([]rune(k)) > 200 {
				return fmt.Errorf("intelligence condition rule %d: invalid keyword", i+1)
			}
			r.Keywords[j] = k
		}
	}
	return nil
}

type intelligenceConditionKey struct{}
type intelligenceConditionRequestModelKey struct{}

// WithIntelligenceConditionRequestModel binds the model used to select this
// forwarding attempt. It carries no error event, so retries retain their counts.
func WithIntelligenceConditionRequestModel(ctx context.Context, model string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, intelligenceConditionRequestModelKey{}, strings.TrimSpace(model))
}

type intelligenceConditionEventKey struct{}
type intelligenceConditionEvent struct {
	seen atomic.Bool
	// WS account handling may use a session model; observation must retain the
	// exact upstream model sent by this physical turn.
	upstreamModel string
}

func withIntelligenceConditionEvent(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Value(intelligenceConditionEventKey{}) == nil {
		ctx = context.WithValue(ctx, intelligenceConditionEventKey{}, &intelligenceConditionEvent{})
	}
	return ctx
}

func withIntelligenceConditionAttempt(ctx context.Context, requestModel, upstreamModel string) context.Context {
	ctx = WithIntelligenceConditionRequestModel(ctx, requestModel)
	event := &intelligenceConditionEvent{upstreamModel: strings.TrimSpace(upstreamModel)}
	if strings.TrimSpace(requestModel) == "" || event.upstreamModel == "" {
		event.seen.Store(true)
	}
	return context.WithValue(ctx, intelligenceConditionEventKey{}, event)
}

type intelligenceConditionRun struct {
	Rule                IntelligenceConditionRule
	Index               int
	RequestModel        string
	UpstreamModel       string
	SampleUpstreamModel string
	SampleRequestModel  string
	LinkedGroupID       string
	TriggerKey          string
	TriggerOwner        string
	Keyword             string
	TaskID              string
	Count               int64
	Paused              bool
	Phase               string
}

var ErrIntelligenceConditionProjection = errors.New("intelligence condition scheduling projection unconfirmed")

// Conditional writes only replace their own task's pause. Empty owner admits a
// new pause only if the existing slot has no active restriction.
type intelligenceConditionRepository interface {
	SetIntelligenceTempUnschedulable(context.Context, int64, string, *TempUnschedState, string) (bool, error)
	ClearIntelligenceTempUnschedulable(context.Context, int64, string, string, ...string) (bool, error)
	ClearTempUnschedulableExceptIntelligence(context.Context, int64) error
	SyncIntelligenceConditionScheduling(context.Context, int64) error
}

func isIntelligenceConditionReason(reason string) bool {
	var state TempUnschedState
	return json.Unmarshal([]byte(reason), &state) == nil && state.Source == IntelligenceConditionSource && state.TaskID != ""
}

func conditionRun(ctx context.Context) *intelligenceConditionRun {
	if ctx == nil {
		return nil
	}
	run, _ := ctx.Value(intelligenceConditionKey{}).(*intelligenceConditionRun)
	return run
}

func (s *RateLimitService) tryTempUnschedulableWhenApplicable(ctx context.Context, account *Account, status int, body []byte, model string) bool {
	// Business rules use the account's error-code policy; detection observes
	// eligible failures independently through the request's deduplicated event.
	if account != nil && account.ShouldHandleErrorCode(status) && tempUnschedRulesApply(account, status, body, model) {
		return s.tryTempUnschedulable(ctx, account, status, body, model)
	}
	s.observeIntelligenceCondition(ctx, account, status, body, model)
	return false
}

func (s *RateLimitService) observeIntelligenceCondition(ctx context.Context, account *Account, status int, body []byte, model string) {
	if s == nil || s.intelligenceService == nil || account == nil || status < 400 || status > 599 {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Value(intelligenceSourceKey{}) != nil || ctx.Value(accountTestModelAuditKey{}) != nil {
		return
	}
	event, _ := ctx.Value(intelligenceConditionEventKey{}).(*intelligenceConditionEvent)
	if event != nil && event.upstreamModel != "" {
		model = event.upstreamModel
	}
	if model == "" || event != nil && event.seen.Swap(true) {
		return
	}
	svc := s.intelligenceService
	if svc.settings == nil || svc.store == nil || svc.store.client == nil {
		return
	}
	cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
	if err != nil || !cfg.Enabled || cfg.TriggerMode != IntelligenceTriggerCondition || !effectiveIntelligenceAccountEnabled(account, cfg) {
		return
	}
	rules := make([]TempUnschedulableRule, len(cfg.ConditionRules))
	for i, r := range cfg.ConditionRules {
		rules[i] = r.TempUnschedulableRule
	}
	matches := matchTempUnschedulableRuleSet(rules, status, body)
	if len(matches) == 0 {
		return
	}
	match := matches[0]
	r := cfg.ConditionRules[match.ruleIndex]
	// The error entry supplies the actual upstream route, not a display alias.
	raw, _ := json.Marshal(r)
	key := fmt.Sprintf("%scondition:count:%d:%s:%s", intelligenceLMPrefix, account.ID, intelligenceHash([]byte(model)), intelligenceHash(raw))
	count, err := svc.store.client.Incr(ctx, key).Result()
	if err != nil {
		return
	}
	if count == 1 {
		if err = svc.store.client.Expire(ctx, key, time.Duration(r.WindowMinutes)*time.Minute).Err(); err != nil {
			return
		}
	}
	if count != int64(r.Threshold) {
		return
	}
	scope := strconv.FormatInt(account.ID, 10)
	if r.Scope == TempUnschedScopeModel {
		scope += ":" + intelligenceHash([]byte(model))
	}
	ttl, err := svc.store.client.TTL(ctx, key).Result()
	if err != nil {
		return
	}
	// The threshold request may overtake the first hit's EXPIRE. Finish that
	// one missing expiry here without resetting an already running window.
	if ttl == -1 {
		ttl = time.Duration(r.WindowMinutes) * time.Minute
		if err := svc.store.client.Expire(ctx, key, ttl).Err(); err != nil {
			return
		}
	}
	if ttl <= 0 {
		return
	}
	triggerKey := intelligenceLMPrefix + "condition:trigger:" + scope
	triggerOwner, err := intelligenceNewRevision()
	if err != nil {
		return
	}
	ok, err := svc.store.client.SetNX(ctx, triggerKey, triggerOwner, ttl).Result()
	if err != nil || !ok {
		return
	}
	requestModel, _ := ctx.Value(intelligenceConditionRequestModelKey{}).(string)
	run := &intelligenceConditionRun{Rule: r, Index: match.ruleIndex, RequestModel: requestModel, UpstreamModel: model, Keyword: match.matchedKeyword, Count: count, Phase: "pending", TriggerKey: triggerKey, TriggerOwner: triggerOwner}
	svc.mu.Lock()
	if svc.stopped {
		svc.mu.Unlock()
		return
	}
	if svc.serviceCtx == nil {
		svc.serviceCtx, svc.cancel = context.WithCancelCause(context.Background())
	}
	base := svc.serviceCtx
	svc.taskWG.Add(1)
	svc.mu.Unlock()
	go func() { defer svc.taskWG.Done(); svc.runCondition(base, account.ID, cfg, run) }()
}

func (s *OpenAIIntelligenceService) runCondition(ctx context.Context, accountID int64, cfg OpenAIIntelligenceDetectionConfig, run *intelligenceConditionRun) {
	linked := intelligenceLinkedRule(cfg, run.RequestModel) != nil
	registered := false
	if run.TriggerKey != "" {
		defer func() {
			if linked && !registered {
				cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
				defer cancel()
				_ = s.store.client.Eval(cleanup, `if redis.call('GET', KEYS[1]) == ARGV[1] then return redis.call('DEL', KEYS[1]) end return 0`, []string{run.TriggerKey}, run.TriggerOwner).Err()
			}
		}()
	}
	if s.tests == nil || s.accounts == nil {
		return
	}
	ctx, cancelTimeout := context.WithTimeout(ctx, IntelligenceManualTimeout)
	defer cancelTimeout()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	ctx = context.WithValue(ctx, intelligenceSourceKey{}, "condition")
	account, err := s.accounts.GetByID(ctx, accountID)
	if err != nil || account == nil || !effectiveIntelligenceAccountEnabled(account, cfg) {
		return
	}
	cfg = intelligenceLinkedAccountConfig(account, cfg)
	linked = intelligenceLinkedRule(cfg, run.RequestModel) != nil
	targets, err := resolveIntelligenceAccountTargetsWithError(ctx, s.settings, account, cfg, false, false)
	if err != nil {
		return
	}
	var target *IntelligenceAccountTarget
	if linked {
		target = intelligenceLinkedSourceTarget(targets, cfg, run.RequestModel, "")
	} else {
		for _, t := range targets {
			if t.Target.Model != run.UpstreamModel || t.RequireCompact || t.Conflict || t.UnsupportedReason != "" || t.Rule.EffectiveMode() == IntelligenceModeDisabled || intelligenceCredentialAdmissionReason(t) != "" {
				continue
			}
			if run.RequestModel != "" && t.Rule.Model != run.RequestModel {
				continue
			}
			// Without a request-side identity, never guess between route aliases.
			if target != nil {
				return
			}
			copy := t
			target = &copy
		}
	}
	if !linked && target != nil && target.linked != nil {
		run.RequestModel = target.Rule.Model
		linked = true
		target = intelligenceLinkedSourceTarget(targets, cfg, run.RequestModel, "")
	}
	if target == nil || target.Conflict || target.UnsupportedReason != "" || target.Rule.EffectiveMode() == IntelligenceModeDisabled || intelligenceCredentialAdmissionReason(*target) != "" {
		return
	}
	if !linked {
		run.RequestModel = target.Rule.Model
	}
	run.SampleUpstreamModel = target.Target.Model
	run.SampleRequestModel = target.Target.RequestModel
	run.LinkedGroupID = target.Target.LinkedGroupID
	if target.linked != nil {
		period, err := s.store.intelligenceLinkedPeriod(ctx, accountID, target.linked.ID)
		if err != nil || period != nil {
			return
		}
	}
	release, ok := s.acquireAutomaticTarget(target.Target, cfg)
	if !ok {
		return
	}
	defer release()
	task := newIntelligenceTask(accountID, target.Rule.Model, "condition")
	task.setTarget(*target)
	run.TaskID = task.snapshot.TaskID
	ctx = context.WithValue(ctx, intelligenceTaskKey{}, task)
	if run.Rule.Scope == TempUnschedScopeAccount {
		var releaseAccount func()
		var admitted bool
		ctx, releaseAccount, admitted, err = s.tryAcquireIntelligenceLease(ctx, target.Target, fmt.Sprintf("%scondition:account-lease:%d", intelligenceLMPrefix, accountID), intelligenceConditionAccountLeaseKey{})
		if err != nil || !admitted {
			return
		}
		defer releaseAccount()
	}
	ctx, releaseRoute, ok := s.acquireIntelligenceRoute(ctx, target.Target)
	if !ok {
		return
	}
	defer releaseRoute()
	ctx = context.WithValue(ctx, intelligenceConditionKey{}, run)
	current, configErr := s.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
	expectedRule, _ := json.Marshal(run.Rule)
	if configErr != nil || !current.Enabled || current.TriggerMode != IntelligenceTriggerCondition || run.Index >= len(current.ConditionRules) {
		return
	}
	currentRule, _ := json.Marshal(current.ConditionRules[run.Index])
	if string(expectedRule) != string(currentRule) || !effectiveIntelligenceAccountEnabled(account, current) {
		return
	}
	if err = s.intelligenceExecutionGuard(ctx, *target); err != nil {
		return
	}
	if reason := s.tests.intelligenceExcelAdmissionReason(ctx, account); reason != "" {
		return
	}
	if _, admitted, err := s.admitIntelligenceLinkedPeriod(ctx, cfg, *target, run.RequestModel); err != nil || !admitted {
		return
	}
	registered = true
	if target.linked != nil {
		defer func() { task.complete(context.Cause(ctx)); task.publish(s) }()
	}
	if run.Rule.OnTrigger == IntelligenceConditionPause && target.Enforce && target.Rule.EffectiveMode() == IntelligenceModeEnable {
		if s.rateLimits == nil {
			return
		}
		if !s.rateLimits.triggerTempUnschedulable(ctx, target.Account, run.Rule.TempUnschedulableRule, run.Index, run.Rule.ErrorCode, run.Keyword, nil, run.UpstreamModel) {
			return
		}
		run.Paused = true
		target.Rule.requireFullSamples = true
	}
	stop := task.activate(ctx, s, cancel)
	defer stop()
	result, saved, reason := s.executeIntelligence(ctx, *target, nil, task.emit)
	_ = task.emit("result", IntelligenceManualResult{result, saved, reason})
	task.complete(context.Cause(ctx))
}

type intelligenceConditionAccountLeaseKey struct{}

// Only an internal task holding both its route and optional account lease can
// remove pending LM pauses from its private probe snapshot. Business scheduling
// always sees the original account and every independent health restriction.
func (s *OpenAIIntelligenceService) conditionHealthAccount(ctx context.Context, account *Account) *Account {
	run := conditionRun(ctx)
	recovery := manualIntelligenceRecovery(ctx)
	if run == nil && recovery == nil || account == nil || s.checkIntelligenceRoute(ctx) != nil {
		return account
	}
	snapshot := intelligenceSnapshotAccount(account)
	allowed := func(model, reason string) bool {
		if run == nil {
			if recovery.Target.AccountID != account.ID {
				return false
			}
			for _, pause := range recovery.Pauses {
				if pause.Model == model && pause.Reason == reason {
					return true
				}
			}
			return false
		}
		var state TempUnschedState
		if json.Unmarshal([]byte(reason), &state) != nil || state.Source != IntelligenceConditionSource || state.Phase != "pending" || state.TaskID == "" {
			return false
		}
		if state.TaskID == run.TaskID {
			return true
		}
		// A second model's pending pause must have its own live route lease.
		sampleModel := state.SampleModel
		if sampleModel == "" {
			sampleModel = state.Model
		}
		key := intelligenceRouteLeaseKey(IntelligenceTarget{Engine: IntelligenceEngineLMDetector, AccountID: account.ID, Model: sampleModel})
		raw, err := s.store.client.Get(ctx, key).Result()
		if err != nil {
			return false
		}
		var lease intelligenceRouteLeaseValue
		return json.Unmarshal([]byte(raw), &lease) == nil && lease.TaskID == state.TaskID && lease.Source == "condition"
	}
	if allowed("", snapshot.TempUnschedulableReason) {
		snapshot.TempUnschedulableUntil = nil
		snapshot.TempUnschedulableReason = ""
	}
	limits, _ := snapshot.Extra[modelRateLimitsKey].(map[string]any)
	limits = maps.Clone(limits)
	for key, value := range limits {
		entry, _ := value.(map[string]any)
		reason, _ := entry["reason"].(string)
		if allowed(key, reason) {
			delete(limits, key)
		}
	}
	if snapshot.Extra != nil {
		snapshot.Extra = maps.Clone(snapshot.Extra)
		snapshot.Extra[modelRateLimitsKey] = limits
	}
	return snapshot
}

func (s *OpenAIIntelligenceService) discardIntelligenceConditionPause(ctx context.Context, target IntelligenceAccountTarget) error {
	run := conditionRun(ctx)
	if run == nil || !run.Paused {
		return nil
	}
	repo, ok := s.accounts.(intelligenceConditionRepository)
	if !ok {
		return nil
	}
	model := ""
	if run.Rule.Scope == TempUnschedScopeModel {
		model = run.UpstreamModel
		if model == "" && target.linked == nil {
			model = target.Target.Model
		}
		if model == "" {
			return nil
		}
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		cleared, err := repo.ClearIntelligenceTempUnschedulable(cleanup, target.Target.AccountID, model, run.TaskID)
		if err == nil {
			if cleared && model == "" && s.rateLimits != nil {
				s.rateLimits.refreshConditionTempCache(cleanup, target.Target.AccountID)
			}
			return nil
		}
		lastErr = err
		fresh, readErr := s.accounts.GetByID(cleanup, target.Target.AccountID)
		if readErr != nil || fresh == nil {
			break
		}
		active := fresh.TempUnschedulableUntil != nil && fresh.TempUnschedulableUntil.After(time.Now())
		reason := fresh.TempUnschedulableReason
		if model != "" {
			active = fresh.isRateLimitActiveForKey(model)
			limits, _ := fresh.Extra[modelRateLimitsKey].(map[string]any)
			entry, _ := limits[model].(map[string]any)
			reason, _ = entry["reason"].(string)
		}
		var state TempUnschedState
		if !active || json.Unmarshal([]byte(reason), &state) != nil || state.Source != IntelligenceConditionSource || state.TaskID != run.TaskID {
			if model == "" && s.rateLimits != nil {
				s.rateLimits.refreshConditionTempCache(cleanup, target.Target.AccountID)
			}
			return nil
		}
	}
	return fmt.Errorf("condition pause cleanup unconfirmed: %w", lastErr)
}

func (s *OpenAIIntelligenceService) applyConditionResult(ctx context.Context, target IntelligenceAccountTarget, result *LMDetectorResult) {
	run := conditionRun(ctx)
	if run == nil || s.rateLimits == nil {
		result.Policy.Reason = "condition_unavailable"
		return
	}
	triggerModel := run.UpstreamModel
	if triggerModel == "" && target.linked == nil {
		triggerModel = target.Target.Model
	}
	result.Policy = LMDetectorPolicy{Reason: "incomplete_evidence"}
	if !lmPolicyEligible(result) {
		return
	}
	cfg, err := s.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
	if err != nil || !cfg.Enabled || cfg.engine() != IntelligenceEngineLMDetector || cfg.TriggerMode != IntelligenceTriggerCondition || run.Index < 0 || run.Index >= len(cfg.ConditionRules) {
		return
	}
	expected, _ := json.Marshal(run.Rule)
	current, _ := json.Marshal(cfg.ConditionRules[run.Index])
	if string(expected) != string(current) {
		return
	}
	account, err := s.accounts.GetByID(ctx, target.Target.AccountID)
	if err != nil || !effectiveIntelligenceAccountEnabled(account, cfg) {
		return
	}
	targets, err := resolveIntelligenceAccountTargetsWithError(ctx, s.settings, account, cfg, false, false)
	if err != nil {
		return
	}
	matched := false
	for _, t := range targets {
		if t.Target == target.Target && (!target.Enforce || t.Enforce) && t.UnsupportedReason == "" && t.Rule.ExpectedModelID != "" {
			matched = true
			break
		}
	}
	if !matched || s.checkIntelligenceRoute(ctx) != nil {
		return
	}
	if !target.Enforce || target.Rule.EffectiveMode() != IntelligenceModeEnable {
		result.Policy.Reason = "observe_only"
		return
	}
	if target.linked != nil && (lmMismatchBlocks(result) || result.Comparison.Status == "match" || result.Comparison.Status == "mismatch" && result.Comparison.MismatchAction == "warn") {
		var until *time.Time
		if lmMismatchBlocks(result) {
			expiry := time.Now().Add(time.Duration(run.Rule.DurationMinutes) * time.Minute)
			until = &expiry
		}
		defer func() {
			if result.Policy.Reason != "condition_healthy" && result.Policy.Reason != "condition_recovered" && result.Policy.Reason != "condition_degraded" {
				return
			}
			if lmMismatchBlocks(result) && result.Policy.CooldownUntil != nil {
				until = result.Policy.CooldownUntil
			}
			result.Policy.LinkedCooldownApplied = true
			result.Policy.LinkedCooldownUntil = until
		}()
	}
	repo, ok := s.accounts.(intelligenceConditionRepository)
	if !ok {
		return
	}
	model := ""
	if run.Rule.Scope == TempUnschedScopeModel {
		model = triggerModel
	}
	switch {
	case result.Comparison.Status == "match" || result.Comparison.Status == "mismatch" && result.Comparison.MismatchAction == "warn":
		if !run.Paused {
			result.Policy.Reason = "condition_healthy"
			return
		}
		result.Policy = s.clearIntelligenceConditionPause(ctx, repo, account, model, run.TaskID)
	case lmMismatchBlocks(result):
		run.Phase = "confirmed"
		if s.rateLimits.triggerTempUnschedulable(ctx, target.Account, run.Rule.TempUnschedulableRule, run.Index, run.Rule.ErrorCode, run.Keyword, nil, triggerModel) {
			until := time.Now().Add(time.Duration(run.Rule.DurationMinutes) * time.Minute)
			result.Policy = LMDetectorPolicy{Applied: true, Reason: "condition_degraded", CooldownUntil: &until}
		} else {
			result.Policy.Reason = "pause_replaced"
		}
	}
}

func (s *OpenAIIntelligenceService) clearIntelligenceConditionPause(ctx context.Context, repo intelligenceConditionRepository, account *Account, model, owner string, expectedReason ...string) LMDetectorPolicy {
	gateway, _ := s.rateLimits.runtimeBlocker.(*OpenAIGatewayService)
	var runtimeSnapshot openAIAccountRuntimeBlockSnapshot
	if gateway != nil && model == "" {
		runtimeSnapshot = gateway.peekOpenAIAccountRuntimeBlock(account)
	}
	cleared, err := repo.ClearIntelligenceTempUnschedulable(ctx, account.ID, model, owner, expectedReason...)
	if errors.Is(err, ErrIntelligenceConditionProjection) {
		return LMDetectorPolicy{Reason: "policy_unconfirmed", StorageReason: intelligenceConditionRecoveryUnconfirmed}
	}
	if err != nil {
		// A lost database reply can follow a committed owner-checked clear.
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		fresh, readErr := s.accounts.GetByID(readCtx, account.ID)
		if readErr != nil || fresh == nil {
			return LMDetectorPolicy{Reason: "policy_unconfirmed", StorageReason: intelligenceConditionRecoveryUnconfirmed}
		}
		active, reason := intelligenceConditionPauseState(fresh, model)
		if active {
			var state TempUnschedState
			if json.Unmarshal([]byte(reason), &state) == nil && state.Source == IntelligenceConditionSource && state.TaskID == owner && (len(expectedReason) == 0 || reason == expectedReason[0]) {
				return LMDetectorPolicy{Reason: "policy_error"}
			}
			return LMDetectorPolicy{Reason: "pause_replaced"}
		}
		if len(expectedReason) > 0 && repo.SyncIntelligenceConditionScheduling(readCtx, account.ID) != nil {
			return LMDetectorPolicy{Reason: "policy_unconfirmed", StorageReason: intelligenceConditionRecoveryUnconfirmed}
		}
		cleared, ctx = true, readCtx
	}
	if !cleared {
		return LMDetectorPolicy{Reason: "pause_replaced"}
	}
	if model == "" {
		if err := s.rateLimits.refreshConditionTempCache(ctx, account.ID); err != nil {
			return LMDetectorPolicy{Reason: "policy_unconfirmed", StorageReason: intelligenceConditionRecoveryUnconfirmed}
		}
		if gateway != nil {
			gateway.recoverOpenAIIntelligenceRuntimeBlockIfUnchanged(account.ID, runtimeSnapshot)
		}
	}
	return LMDetectorPolicy{Applied: true, Reason: "condition_recovered"}
}

func (s *IntelligenceStore) lmConditionPauseMatches(ctx context.Context, target IntelligenceTarget, state TempUnschedState) bool {
	if state.Source != IntelligenceConditionSource || state.TaskID == "" || (state.Phase != "pending" && state.Phase != "confirmed") || state.SampleModel != target.Model || target.Compact || target.LinkedGroupID == "" && state.Model != target.Model {
		return false
	}
	if state.RequestModel != "" {
		return state.RequestModel == target.RequestModel && state.LinkedGroupID == target.LinkedGroupID
	}
	// Older pauses have no durable request source; only their original task can
	// prove ownership while its existing display snapshot is still available.
	raw, err := s.client.Get(ctx, intelligenceTaskStorageKey(IntelligenceEngineLMDetector, state.TaskID)).Bytes()
	if err != nil || len(raw) > intelligenceTaskMaxBytes {
		return false
	}
	var task IntelligenceTaskSnapshot
	return json.Unmarshal(raw, &task) == nil && task.TaskID == state.TaskID && task.AccountID == target.AccountID && task.Source == "condition" && task.Engine == IntelligenceEngineLMDetector && task.RequestModel == target.RequestModel && task.UpstreamModel == target.Model && task.LinkedGroupID == target.LinkedGroupID
}

func (s *IntelligenceStore) lmConditionPauseUntil(ctx context.Context, account *Account, target IntelligenceTarget) *time.Time {
	var until *time.Time
	capture := func(reason string, expiry *time.Time) {
		if expiry == nil || !expiry.After(time.Now()) {
			return
		}
		var state TempUnschedState
		if json.Unmarshal([]byte(reason), &state) != nil || state.Source != IntelligenceConditionSource {
			return
		}
		if until == nil || expiry.After(*until) {
			value := *expiry
			until = &value
		}
	}
	// Display follows actual scheduling scope. Proving which request owned an
	// older pause is required for clearing it, never for showing its effect.
	capture(account.TempUnschedulableReason, account.TempUnschedulableUntil)
	for _, model := range account.modelRateLimitKeysForRequest(ctx, target.RequestModel) {
		capture(account.modelRateLimitReason(model), account.modelRateLimitResetAt(model))
	}
	return until
}

func intelligenceConditionPauseState(account *Account, model string) (bool, string) {
	if model == "" {
		return account.TempUnschedulableUntil != nil && account.TempUnschedulableUntil.After(time.Now()), account.TempUnschedulableReason
	}
	limits, _ := account.Extra[modelRateLimitsKey].(map[string]any)
	entry, _ := limits[model].(map[string]any)
	reason, _ := entry["reason"].(string)
	return account.isRateLimitActiveForKey(model), reason
}

func (s *OpenAIIntelligenceService) applyManualIntelligenceRecovery(ctx context.Context, target IntelligenceAccountTarget, before []byte, result *LMDetectorResult) {
	recovery := manualIntelligenceRecovery(ctx)
	if recovery == nil || recovery.Target != target.Target || !lmPolicyEligible(result) || result.Comparison.Status != "match" {
		return
	}
	if s.checkIntelligenceRoute(ctx) != nil || s.store.client.Get(ctx, lmResultKey(target.Target)).Val() != string(before) {
		result.Policy = LMDetectorPolicy{Reason: "policy_unconfirmed"}
		return
	}
	if !recovery.blocked() {
		if err := s.syncManualIntelligenceScheduling(ctx, target.Target.AccountID, recovery.PendingSync); err != nil {
			result.Policy = LMDetectorPolicy{Reason: "policy_unconfirmed"}
			if recovery.PendingSync {
				result.Policy.StorageReason = intelligenceConditionRecoveryUnconfirmed
			}
		} else {
			result.Policy.StorageReason = ""
		}
		return
	}
	if len(recovery.Pauses) > 0 {
		repo, ok := s.accounts.(intelligenceConditionRepository)
		if !ok || s.rateLimits == nil {
			result.Policy = LMDetectorPolicy{Reason: "condition_unavailable"}
			return
		}
		for _, pause := range recovery.Pauses {
			account, err := s.accounts.GetByID(ctx, target.Target.AccountID)
			if err != nil || account == nil {
				result.Policy = LMDetectorPolicy{Reason: "policy_unconfirmed"}
				return
			}
			result.Policy = s.clearIntelligenceConditionPause(ctx, repo, account, pause.Model, pause.Owner, pause.Reason)
			if !result.Policy.Applied {
				return
			}
		}
	} else if err := s.syncManualIntelligenceScheduling(ctx, target.Target.AccountID, recovery.PendingSync); err != nil {
		result.Policy = LMDetectorPolicy{Reason: "policy_unconfirmed"}
		return
	}
	// The Lua policy update deletes only the exact cooldown captured at admission.
	// This also recovers an existing restriction when automation is record-only.
	result.Policy = LMDetectorPolicy{Applied: true, Reason: "applied"}
}

// Reusing a linked period can retry an already saved match's projection repair
// without issuing another paid sample or changing the used period.
func (s *OpenAIIntelligenceService) retryManualIntelligenceRecovery(ctx context.Context, target IntelligenceTarget) error {
	ctx, release, owned, err := s.tryAcquireIntelligenceRoute(ctx, target)
	if err != nil {
		return err
	}
	if !owned {
		return errIntelligenceRouteLeaseLost
	}
	defer release()
	before, err := s.store.client.Get(ctx, lmResultKey(target)).Bytes()
	if err != nil {
		return err
	}
	result, err := decodeLMResult(string(before), target)
	if err != nil || result == nil || result.Policy.StorageReason != intelligenceConditionRecoveryUnconfirmed {
		return err
	}
	if !lmPolicyEligible(result) || result.Comparison.Status != "match" {
		return intelligenceRunError("incomplete_evidence")
	}
	if err := s.syncManualIntelligenceScheduling(ctx, target.AccountID, true); err != nil {
		return err
	}
	result.Policy.StorageReason = ""
	publish := false
	if lmPolicyEligible(result) && result.Comparison.Status == "match" {
		cfg, err := s.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
		if err != nil {
			return err
		}
		account, err := s.accounts.GetByID(ctx, target.AccountID)
		if err != nil || account == nil {
			return fmt.Errorf("condition account %d unavailable", target.AccountID)
		}
		result.Policy = LMDetectorPolicy{Applied: true, Reason: "condition_recovered"}
		switch {
		case !cfg.Enabled:
			result.Policy.Reason = "disabled"
		case !effectiveIntelligenceAccountEnabled(account, cfg):
			result.Policy.Reason = "account_disabled"
		default:
			targets, err := resolveLMIntelligenceTargets(ctx, s.settings, account, cfg, true, false)
			if err != nil {
				return err
			}
			result.Policy.Reason = "configuration_changed"
			for _, current := range targets {
				if current.Target == target {
					result.Policy.Reason = "condition_recovered"
					if current.Rule.EffectiveMode() == IntelligenceModeDisabled {
						result.Policy.Reason = "model_disabled"
					} else {
						publish = true
					}
					break
				}
			}
		}
	}
	pipe := s.store.client.TxPipeline()
	defer pipe.Discard()
	return s.store.updateLMPolicy(ctx, target, before, result, pipe, publish)
}

// A repeated manual match can repair a previously cleared PG pause whose cache
// or scheduling projection was unavailable. Synchronize from current PG state.
func (s *OpenAIIntelligenceService) syncManualIntelligenceScheduling(ctx context.Context, id int64, recoverRuntime bool) error {
	repo, ok := s.accounts.(intelligenceConditionRepository)
	if !ok {
		return nil
	}
	account, err := s.accounts.GetByID(ctx, id)
	if err != nil || account == nil {
		return fmt.Errorf("condition account %d unavailable", id)
	}
	var gateway *OpenAIGatewayService
	var runtimeSnapshot openAIAccountRuntimeBlockSnapshot
	if s.rateLimits != nil {
		gateway, _ = s.rateLimits.runtimeBlocker.(*OpenAIGatewayService)
		if gateway != nil {
			runtimeSnapshot = gateway.peekOpenAIAccountRuntimeBlock(account)
		}
	}
	if err := repo.SyncIntelligenceConditionScheduling(ctx, id); err != nil {
		return err
	}
	if s.rateLimits != nil {
		if err := s.rateLimits.refreshConditionTempCache(ctx, id); err != nil {
			return err
		}
	}
	active, _ := intelligenceConditionPauseState(account, "")
	if gateway != nil && recoverRuntime && !active {
		gateway.recoverOpenAIIntelligenceRuntimeBlockIfUnchanged(id, runtimeSnapshot)
	}
	return nil
}

func (s *RateLimitService) refreshConditionTempCache(ctx context.Context, id int64) error {
	if s.tempUnschedCache == nil {
		return nil
	}
	account, err := s.accountRepo.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if account == nil {
		return fmt.Errorf("condition account %d unavailable", id)
	}
	var state TempUnschedState
	if account.TempUnschedulableUntil != nil && json.Unmarshal([]byte(account.TempUnschedulableReason), &state) == nil && state.UntilUnix > time.Now().Unix() {
		return s.tempUnschedCache.SetTempUnsched(ctx, id, &state)
	}
	return s.tempUnschedCache.DeleteTempUnsched(ctx, id)
}
