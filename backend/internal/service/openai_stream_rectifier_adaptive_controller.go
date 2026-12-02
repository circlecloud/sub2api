package service

import (
	"context"
	"strings"
	"sync"
	"time"
)

type openAIStreamRectifierAdaptiveScopeContextKey struct{}

type openAIStreamRectifierAdaptiveDecisionKey struct {
	platform string
	model    string
}

type openAIStreamRectifierAdaptiveRuntimeState struct {
	state                    string
	badWindows               int
	goodWindows              int
	frozenAt                 time.Time
	probationUntil           time.Time
	lastStableResponseHeader []time.Duration
	lastStableFirstToken     []time.Duration
}

type openAIStreamRectifierAdaptiveController struct {
	mu                    sync.RWMutex
	store                 OpenAIStreamRectifierStatsStore
	adaptiveEnabled       func() bool
	settings              func() OpenAIStreamRectifierAdaptiveSettings
	last                  map[openAIStreamRectifierAdaptiveDecisionKey]OpenAIStreamRectifierAdaptiveDecision
	runtime               map[openAIStreamRectifierAdaptiveDecisionKey]openAIStreamRectifierAdaptiveRuntimeState
	now                   func() time.Time
	statsWindowDuration   time.Duration
	statsWindowMaxSamples int
}

func newOpenAIStreamRectifierAdaptiveController(store OpenAIStreamRectifierStatsStore, adaptiveEnabled func() bool, settings func() OpenAIStreamRectifierAdaptiveSettings) *openAIStreamRectifierAdaptiveController {
	if store == nil {
		store = NewMemoryOpenAIStreamRectifierStatsRecorder(OpenAIStreamRectifierStatsMemoryOptions{})
	}
	if adaptiveEnabled == nil {
		adaptiveEnabled = func() bool { return false }
	}
	if settings == nil {
		settings = func() OpenAIStreamRectifierAdaptiveSettings { return DefaultOpenAIStreamRectifierAdaptiveSettings() }
	}
	return &openAIStreamRectifierAdaptiveController{
		store:           store,
		adaptiveEnabled: adaptiveEnabled,
		settings:        settings,
		last:            make(map[openAIStreamRectifierAdaptiveDecisionKey]OpenAIStreamRectifierAdaptiveDecision),
		runtime:         make(map[openAIStreamRectifierAdaptiveDecisionKey]openAIStreamRectifierAdaptiveRuntimeState),
		now:             time.Now,
	}
}

func newOpenAIStreamRectifierAdaptiveControllerForService(settingService *SettingService) *openAIStreamRectifierAdaptiveController {
	settings := DefaultOpenAIStreamRectifierAdaptiveSettings()
	if settingService != nil {
		settings = settingService.GetOpenAIStreamRectifierAdaptiveSettings(context.Background())
	}
	settings = NormalizeOpenAIStreamRectifierAdaptiveSettings(settings)
	store := NewMemoryOpenAIStreamRectifierStatsRecorder(OpenAIStreamRectifierStatsMemoryOptions{
		WindowDuration:   time.Duration(settings.WindowSeconds) * time.Second,
		WindowMaxSamples: settings.WindowMaxSamples,
	})
	return newOpenAIStreamRectifierAdaptiveController(store, func() bool {
		if settingService == nil {
			return false
		}
		return settingService.IsOpenAIStreamRectifierAdaptiveEnabled(context.Background())
	}, func() OpenAIStreamRectifierAdaptiveSettings {
		if settingService == nil {
			return DefaultOpenAIStreamRectifierAdaptiveSettings()
		}
		return settingService.GetOpenAIStreamRectifierAdaptiveSettings(context.Background())
	})
}

func WithOpenAIStreamRectifierAdaptiveScope(ctx context.Context, scope OpenAIStreamRectifierStatsScope) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, openAIStreamRectifierAdaptiveScopeContextKey{}, normalizeOpenAIStreamRectifierAdaptiveScope(scope))
}

func OpenAIStreamRectifierAdaptiveScopeFromContext(ctx context.Context) OpenAIStreamRectifierStatsScope {
	if ctx == nil {
		return defaultOpenAIStreamRectifierAdaptiveScope()
	}
	if scope, ok := ctx.Value(openAIStreamRectifierAdaptiveScopeContextKey{}).(OpenAIStreamRectifierStatsScope); ok {
		return normalizeOpenAIStreamRectifierAdaptiveScope(scope)
	}
	return defaultOpenAIStreamRectifierAdaptiveScope()
}

func defaultOpenAIStreamRectifierAdaptiveScope() OpenAIStreamRectifierStatsScope {
	return OpenAIStreamRectifierStatsScope{Platform: PlatformOpenAI, Endpoint: "unknown", Model: "unknown"}
}

func normalizeOpenAIStreamRectifierAdaptiveScope(scope OpenAIStreamRectifierStatsScope) OpenAIStreamRectifierStatsScope {
	scope.Platform = strings.TrimSpace(scope.Platform)
	scope.Endpoint = strings.TrimSpace(scope.Endpoint)
	scope.Model = NormalizeOpenAIStreamRectifierModel(scope.Model)
	scope.GroupID = strings.TrimSpace(scope.GroupID)
	scope.AccountID = strings.TrimSpace(scope.AccountID)
	if scope.Platform == "" {
		scope.Platform = PlatformOpenAI
	}
	if scope.Endpoint == "" {
		scope.Endpoint = "unknown"
	}
	return scope
}

func openAIStreamRectifierAdaptiveDecisionKeyFromScope(scope OpenAIStreamRectifierStatsScope) openAIStreamRectifierAdaptiveDecisionKey {
	scope = normalizeOpenAIStreamRectifierAdaptiveScope(scope)
	return openAIStreamRectifierAdaptiveDecisionKey{platform: scope.Platform, model: scope.Model}
}

func (c *openAIStreamRectifierAdaptiveController) ResolvePolicy(ctx context.Context, base OpenAIStreamRectifierPolicy) OpenAIStreamRectifierPolicy {
	if c == nil {
		return cloneOpenAIStreamRectifierPolicy(base)
	}
	base = normalizeOpenAIStreamRectifierPolicyPhaseDefaults(base)
	scope := OpenAIStreamRectifierAdaptiveScopeFromContext(ctx)
	decision := c.CurrentDecision(ctx, scope, base)
	policy := cloneOpenAIStreamRectifierPolicy(base)
	if !base.Enabled || !decision.Applied {
		return policy
	}
	if len(decision.EffectiveResponseHeaderTimeouts) == len(policy.ResponseHeaderTimeouts) {
		policy.ResponseHeaderTimeouts = cloneDurationSlice(decision.EffectiveResponseHeaderTimeouts)
	}
	if len(decision.EffectiveFirstTokenTimeouts) == len(policy.FirstTokenTimeouts) {
		policy.FirstTokenTimeouts = cloneDurationSlice(decision.EffectiveFirstTokenTimeouts)
	}
	return policy
}

func (c *openAIStreamRectifierAdaptiveController) CurrentDecision(ctx context.Context, scope OpenAIStreamRectifierStatsScope, base OpenAIStreamRectifierPolicy) OpenAIStreamRectifierAdaptiveDecision {
	if c == nil {
		return ResolveOpenAIStreamRectifierAdaptiveDecision(base, DefaultOpenAIStreamRectifierAdaptiveSettings(), false, OpenAIStreamRectifierStatsSnapshot{Scope: normalizeOpenAIStreamRectifierAdaptiveScope(scope)}, nil)
	}
	settings := NormalizeOpenAIStreamRectifierAdaptiveSettings(c.settings())
	c.refreshStatsStoreOptions(settings)
	scope = normalizeOpenAIStreamRectifierAdaptiveScope(scope)
	key := openAIStreamRectifierAdaptiveDecisionKeyFromScope(scope)
	now := c.currentTime()
	var previous *OpenAIStreamRectifierAdaptiveDecision
	var runtimeState openAIStreamRectifierAdaptiveRuntimeState
	ttlFresh := false
	c.mu.RLock()
	if last, ok := c.last[key]; ok {
		copy := cloneOpenAIStreamRectifierAdaptiveDecision(last)
		if ttl := time.Duration(settings.DecisionTTLSeconds) * time.Second; ttl > 0 && !copy.UpdatedAt.IsZero() && now.Sub(copy.UpdatedAt) < ttl {
			ttlFresh = true
		}
		previous = &copy
	}
	if state, ok := c.runtime[key]; ok {
		runtimeState = cloneOpenAIStreamRectifierAdaptiveRuntimeState(state)
	}
	c.mu.RUnlock()

	snapshot, err := c.store.SnapshotOpenAIStreamRectifierStats(ctx, scope)
	if err != nil {
		if previous != nil {
			return cloneOpenAIStreamRectifierAdaptiveDecision(*previous)
		}
		snapshot = OpenAIStreamRectifierStatsSnapshot{Scope: scope}
	}
	adaptiveEnabled := c.adaptiveEnabled()
	decision := ResolveOpenAIStreamRectifierAdaptiveDecision(base, settings, adaptiveEnabled, snapshot, previous)
	if ttlFresh && previous != nil && !openAIStreamRectifierAdaptiveIsBadWindow(decision) {
		return cloneOpenAIStreamRectifierAdaptiveDecision(*previous)
	}
	decision.UpdatedAt = now
	decision = c.applyRuntimeState(key, runtimeState, decision, settings, adaptiveEnabled, now)

	c.mu.Lock()
	c.last[key] = cloneOpenAIStreamRectifierAdaptiveDecision(decision)
	c.mu.Unlock()
	return decision
}

func (c *openAIStreamRectifierAdaptiveController) applyRuntimeState(key openAIStreamRectifierAdaptiveDecisionKey, state openAIStreamRectifierAdaptiveRuntimeState, decision OpenAIStreamRectifierAdaptiveDecision, settings OpenAIStreamRectifierAdaptiveSettings, adaptiveEnabled bool, now time.Time) OpenAIStreamRectifierAdaptiveDecision {
	if !decision.Enabled || !adaptiveEnabled {
		return decision
	}
	if state.state == "" {
		state.state = openAIStreamRectifierAdaptiveSourceAdaptive
	}
	badWindow := openAIStreamRectifierAdaptiveIsBadWindow(decision)
	goodWindow := openAIStreamRectifierAdaptiveIsGoodWindow(decision)

	switch state.state {
	case openAIStreamRectifierAdaptiveSourceFrozen:
		if badWindow {
			state.frozenAt = now
			state.goodWindows = 0
		} else if now.Sub(state.frozenAt) >= time.Duration(settings.FreezeMinSeconds)*time.Second && goodWindow {
			state.goodWindows++
			if state.goodWindows >= settings.RecoveryGoodWindows {
				state.state = openAIStreamRectifierAdaptiveSourceProbation
				state.goodWindows = 0
				state.badWindows = 0
				state.probationUntil = now.Add(time.Duration(settings.ProbationSeconds) * time.Second)
			}
		}
	case openAIStreamRectifierAdaptiveSourceProbation:
		if badWindow {
			state.state = openAIStreamRectifierAdaptiveSourceFrozen
			state.frozenAt = now
			state.badWindows = 1
			state.goodWindows = 0
		} else if goodWindow && !state.probationUntil.IsZero() && !now.Before(state.probationUntil) {
			state.state = openAIStreamRectifierAdaptiveSourceAdaptive
			state.badWindows = 0
			state.goodWindows = 0
		}
	default:
		state.state = openAIStreamRectifierAdaptiveSourceAdaptive
		if badWindow {
			state.badWindows++
			if state.badWindows >= settings.FreezeBadWindows {
				state.state = openAIStreamRectifierAdaptiveSourceFrozen
				state.frozenAt = now
				state.goodWindows = 0
			}
		} else if goodWindow {
			state.badWindows = 0
		}
	}

	if goodWindow && decision.Applied && decision.Reason == "ok" {
		state.lastStableResponseHeader = cloneDurationSlice(decision.EffectiveResponseHeaderTimeouts)
		state.lastStableFirstToken = cloneDurationSlice(decision.EffectiveFirstTokenTimeouts)
	}

	if state.state == openAIStreamRectifierAdaptiveSourceFrozen || state.state == openAIStreamRectifierAdaptiveSourceProbation {
		decision.Source = state.state
		if decision.Reason == "ok" {
			decision.Reason = openAIStreamRectifierAdaptiveRuntimeHoldReason(state.state)
		}
		decision.EffectiveResponseHeaderTimeouts = openAIStreamRectifierAdaptiveConservativeEffectiveTimeouts(decision.StaticResponseHeaderTimeouts, decision.SuggestedResponseHeaderTimeouts, state.lastStableResponseHeader)
		decision.EffectiveFirstTokenTimeouts = openAIStreamRectifierAdaptiveConservativeEffectiveTimeouts(decision.StaticFirstTokenTimeouts, decision.SuggestedFirstTokenTimeouts, state.lastStableFirstToken)
		decision.Applied = true
	}

	c.mu.Lock()
	if c.runtime == nil {
		c.runtime = make(map[openAIStreamRectifierAdaptiveDecisionKey]openAIStreamRectifierAdaptiveRuntimeState)
	}
	c.runtime[key] = cloneOpenAIStreamRectifierAdaptiveRuntimeState(state)
	c.mu.Unlock()
	return decision
}

func openAIStreamRectifierAdaptiveRuntimeHoldReason(state string) string {
	switch state {
	case openAIStreamRectifierAdaptiveSourceFrozen:
		return "freeze_hold"
	case openAIStreamRectifierAdaptiveSourceProbation:
		return "probation_hold"
	default:
		return state
	}
}

func openAIStreamRectifierAdaptiveIsBadWindow(decision OpenAIStreamRectifierAdaptiveDecision) bool {
	switch decision.Reason {
	case "high_error_rate", "high_exhausted_rate", "low_retry_success":
		return true
	default:
		return false
	}
}

func openAIStreamRectifierAdaptiveIsGoodWindow(decision OpenAIStreamRectifierAdaptiveDecision) bool {
	return decision.Source == openAIStreamRectifierAdaptiveSourceAdaptive && decision.Reason == "ok" && decision.Applied
}

func (c *openAIStreamRectifierAdaptiveController) RecordSample(ctx context.Context, sample OpenAIStreamRectifierStatsSample) error {
	if c == nil || c.store == nil {
		return nil
	}
	c.refreshStatsStoreOptions(NormalizeOpenAIStreamRectifierAdaptiveSettings(c.settings()))
	if strings.TrimSpace(sample.Scope.Platform) == "" && strings.TrimSpace(sample.Scope.Endpoint) == "" && strings.TrimSpace(sample.Scope.Model) == "" {
		sample.Scope = OpenAIStreamRectifierAdaptiveScopeFromContext(ctx)
	} else {
		sample.Scope = normalizeOpenAIStreamRectifierAdaptiveScope(sample.Scope)
	}
	return c.store.RecordOpenAIStreamRectifierSample(ctx, sample)
}

func (c *openAIStreamRectifierAdaptiveController) StatsStore() OpenAIStreamRectifierStatsStore {
	if c == nil {
		return nil
	}
	return c.store
}

func (c *openAIStreamRectifierAdaptiveController) refreshStatsStoreOptions(settings OpenAIStreamRectifierAdaptiveSettings) {
	if c == nil || c.store == nil {
		return
	}
	windowDuration := time.Duration(settings.WindowSeconds) * time.Second
	windowMaxSamples := settings.WindowMaxSamples

	c.mu.Lock()
	if c.statsWindowDuration == windowDuration && c.statsWindowMaxSamples == windowMaxSamples {
		c.mu.Unlock()
		return
	}
	c.statsWindowDuration = windowDuration
	c.statsWindowMaxSamples = windowMaxSamples
	c.mu.Unlock()

	updater, ok := c.store.(interface {
		UpdateOptions(OpenAIStreamRectifierStatsMemoryOptions)
	})
	if !ok {
		return
	}
	updater.UpdateOptions(OpenAIStreamRectifierStatsMemoryOptions{
		WindowDuration:   windowDuration,
		WindowMaxSamples: windowMaxSamples,
	})
}

func (c *openAIStreamRectifierAdaptiveController) currentTime() time.Time {
	if c == nil || c.now == nil {
		return time.Now()
	}
	return c.now()
}

func cloneOpenAIStreamRectifierPolicy(policy OpenAIStreamRectifierPolicy) OpenAIStreamRectifierPolicy {
	policy.ResponseHeaderTimeouts = cloneDurationSlice(policy.ResponseHeaderTimeouts)
	policy.FirstTokenTimeouts = cloneDurationSlice(policy.FirstTokenTimeouts)
	return policy
}

func cloneOpenAIStreamRectifierAdaptiveDecision(decision OpenAIStreamRectifierAdaptiveDecision) OpenAIStreamRectifierAdaptiveDecision {
	decision.StaticResponseHeaderTimeouts = cloneDurationSlice(decision.StaticResponseHeaderTimeouts)
	decision.StaticFirstTokenTimeouts = cloneDurationSlice(decision.StaticFirstTokenTimeouts)
	decision.SuggestedResponseHeaderTimeouts = cloneDurationSlice(decision.SuggestedResponseHeaderTimeouts)
	decision.SuggestedFirstTokenTimeouts = cloneDurationSlice(decision.SuggestedFirstTokenTimeouts)
	decision.EffectiveResponseHeaderTimeouts = cloneDurationSlice(decision.EffectiveResponseHeaderTimeouts)
	decision.EffectiveFirstTokenTimeouts = cloneDurationSlice(decision.EffectiveFirstTokenTimeouts)
	decision.Snapshot.ResponseHeader.SuccessLatencies = cloneDurationSlice(decision.Snapshot.ResponseHeader.SuccessLatencies)
	decision.Snapshot.FirstToken.SuccessLatencies = cloneDurationSlice(decision.Snapshot.FirstToken.SuccessLatencies)
	return decision
}

func cloneOpenAIStreamRectifierAdaptiveRuntimeState(state openAIStreamRectifierAdaptiveRuntimeState) openAIStreamRectifierAdaptiveRuntimeState {
	state.lastStableResponseHeader = cloneDurationSlice(state.lastStableResponseHeader)
	state.lastStableFirstToken = cloneDurationSlice(state.lastStableFirstToken)
	return state
}
