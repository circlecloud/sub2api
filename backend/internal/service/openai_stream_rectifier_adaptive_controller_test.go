package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func testOpenAIStreamRectifierAdaptiveControllerSettings() OpenAIStreamRectifierAdaptiveSettings {
	settings := DefaultOpenAIStreamRectifierAdaptiveSettings()
	settings.WindowSeconds = 60
	settings.WindowMaxSamples = 100
	settings.MinSamples = 4
	settings.MinSuccessSamples = 4
	settings.EWMAAlpha = 1
	settings.MaxIncreaseRatio = 10
	settings.MaxDecreaseRatio = 0.90
	settings.ResponseHeaderMinSeconds = 1
	settings.ResponseHeaderMaxSeconds = 30
	settings.FirstTokenMinSeconds = 1
	settings.FirstTokenMaxSeconds = 45
	return settings
}

func testOpenAIStreamRectifierAdaptiveController(enabled bool) *openAIStreamRectifierAdaptiveController {
	settings := testOpenAIStreamRectifierAdaptiveControllerSettings()
	store := NewMemoryOpenAIStreamRectifierStatsRecorder(OpenAIStreamRectifierStatsMemoryOptions{
		WindowDuration:   time.Duration(settings.WindowSeconds) * time.Second,
		WindowMaxSamples: settings.WindowMaxSamples,
	})
	return newOpenAIStreamRectifierAdaptiveController(store, func() bool { return enabled }, func() OpenAIStreamRectifierAdaptiveSettings { return settings })
}

func testOpenAIStreamRectifierAdaptiveScope(model string) OpenAIStreamRectifierStatsScope {
	return OpenAIStreamRectifierStatsScope{Platform: PlatformOpenAI, Endpoint: "/v1/responses", Model: model}
}

func recordOpenAIStreamRectifierAdaptiveSuccessSamples(t *testing.T, controller *openAIStreamRectifierAdaptiveController, scope OpenAIStreamRectifierStatsScope, responseHeaderLatency, firstTokenLatency time.Duration, count int) {
	t.Helper()
	ctx := WithOpenAIStreamRectifierAdaptiveScope(t.Context(), scope)
	for i := 0; i < count; i++ {
		reqID := "req-" + scope.Model + "-" + time.Unix(int64(i), 0).Format(time.RFC3339Nano)
		require.NoError(t, controller.RecordSample(ctx, OpenAIStreamRectifierStatsSample{
			RequestID:          reqID,
			Phase:              OpenAIStreamRectifierPhaseResponseHeader,
			Outcome:            OpenAIStreamRectifierOutcomeSuccess,
			ObservedLatency:    responseHeaderLatency,
			UpstreamStatusCode: 200,
		}))
		require.NoError(t, controller.RecordSample(ctx, OpenAIStreamRectifierStatsSample{
			RequestID:          reqID,
			Phase:              OpenAIStreamRectifierPhaseFirstToken,
			Outcome:            OpenAIStreamRectifierOutcomeSuccess,
			ObservedLatency:    firstTokenLatency,
			UpstreamStatusCode: 200,
		}))
	}
}

func TestOpenAIStreamRectifierAdaptiveController_RefreshesMemoryWindowOptionsFromSettings(t *testing.T) {
	settings := testOpenAIStreamRectifierAdaptiveControllerSettings()
	settings.MinSamples = 1
	settings.MinSuccessSamples = 1
	settings.WindowMaxSamples = 10
	store := NewMemoryOpenAIStreamRectifierStatsRecorder(OpenAIStreamRectifierStatsMemoryOptions{
		WindowDuration:   time.Duration(settings.WindowSeconds) * time.Second,
		WindowMaxSamples: settings.WindowMaxSamples,
	})
	controller := newOpenAIStreamRectifierAdaptiveController(store, func() bool { return true }, func() OpenAIStreamRectifierAdaptiveSettings { return settings })
	scope := testOpenAIStreamRectifierAdaptiveScope("gpt-window")
	recordOpenAIStreamRectifierAdaptiveSuccessSamples(t, controller, scope, time.Second, time.Second, 5)

	settings.WindowMaxSamples = 2
	_ = controller.CurrentDecision(WithOpenAIStreamRectifierAdaptiveScope(t.Context(), scope), scope, OpenAIStreamRectifierPolicy{Enabled: true, ResponseHeaderTimeouts: []time.Duration{8 * time.Second}, FirstTokenTimeouts: []time.Duration{5 * time.Second}})
	snapshot, err := controller.StatsStore().SnapshotOpenAIStreamRectifierStats(t.Context(), scope)

	require.NoError(t, err)
	require.Equal(t, int64(2), snapshot.ResponseHeader.SampleCount)
	require.Equal(t, int64(2), snapshot.FirstToken.SampleCount)
}

func TestOpenAIStreamRectifierAdaptiveScopeContextDefaultsAndRoundTrip(t *testing.T) {
	defaultScope := OpenAIStreamRectifierAdaptiveScopeFromContext(nil)
	require.Equal(t, PlatformOpenAI, defaultScope.Platform)
	require.Equal(t, "unknown", defaultScope.Endpoint)
	require.Equal(t, "unknown", defaultScope.Model)

	scope := OpenAIStreamRectifierStatsScope{Endpoint: "/v1/chat/completions", Model: "gpt-4.1", GroupID: "7", AccountID: "42"}
	ctx := WithOpenAIStreamRectifierAdaptiveScope(t.Context(), scope)
	got := OpenAIStreamRectifierAdaptiveScopeFromContext(ctx)
	require.Equal(t, PlatformOpenAI, got.Platform)
	require.Equal(t, scope.Endpoint, got.Endpoint)
	require.Equal(t, scope.Model, got.Model)
	require.Equal(t, scope.GroupID, got.GroupID)
	require.Equal(t, scope.AccountID, got.AccountID)
}

func TestResolveOpenAIStreamRectifierPolicy_ContextPolicyBypassesAdaptive(t *testing.T) {
	controller := testOpenAIStreamRectifierAdaptiveController(true)
	scope := testOpenAIStreamRectifierAdaptiveScope("gpt-context")
	recordOpenAIStreamRectifierAdaptiveSuccessSamples(t, controller, scope, 12*time.Second, 14*time.Second, 6)

	svc := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{
		OpenAIStreamRectifierEnabled:                true,
		OpenAIStreamResponseHeaderRectifierEnabled:  true,
		OpenAIStreamFirstTokenRectifierEnabled:      true,
		OpenAIStreamResponseHeaderRectifierTimeouts: []int{8, 10, 12},
		OpenAIStreamFirstTokenRectifierTimeouts:     []int{5, 8, 10},
	}}}
	svc.openAIStreamRectifierAdaptive = controller

	injected := OpenAIStreamRectifierPolicy{
		Enabled:                true,
		ResponseHeaderTimeouts: []time.Duration{2 * time.Second},
		FirstTokenTimeouts:     []time.Duration{3 * time.Second},
	}
	ctx := WithOpenAIStreamRectifierPolicy(WithOpenAIStreamRectifierAdaptiveScope(t.Context(), scope), injected)
	policy := svc.ResolveOpenAIStreamRectifierPolicy(ctx)
	require.Equal(t, injected.ResponseHeaderTimeouts, policy.ResponseHeaderTimeouts)
	require.Equal(t, injected.FirstTokenTimeouts, policy.FirstTokenTimeouts)
}

func TestOpenAIStreamRectifierAdaptiveController_DisabledObserveOnlyKeepsStaticPolicy(t *testing.T) {
	controller := testOpenAIStreamRectifierAdaptiveController(false)
	scope := testOpenAIStreamRectifierAdaptiveScope("gpt-disabled")
	recordOpenAIStreamRectifierAdaptiveSuccessSamples(t, controller, scope, 12*time.Second, 14*time.Second, 6)

	svc := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{
		OpenAIStreamRectifierEnabled:                true,
		OpenAIStreamResponseHeaderRectifierEnabled:  true,
		OpenAIStreamFirstTokenRectifierEnabled:      true,
		OpenAIStreamResponseHeaderRectifierTimeouts: []int{8, 10, 12},
		OpenAIStreamFirstTokenRectifierTimeouts:     []int{5, 8, 10},
	}}}
	svc.openAIStreamRectifierAdaptive = controller
	ctx := WithOpenAIStreamRectifierAdaptiveScope(t.Context(), scope)

	policy := svc.ResolveOpenAIStreamRectifierPolicy(ctx)
	// observe 模式不改变 adaptive 建议值，但会追加兜底 attempt
	require.Equal(t, []time.Duration{8 * time.Second, 10 * time.Second, 12 * time.Second, 30 * time.Second}, policy.ResponseHeaderTimeouts)
	require.Equal(t, []time.Duration{5 * time.Second, 8 * time.Second, 10 * time.Second, 45 * time.Second}, policy.FirstTokenTimeouts)

	decision := controller.CurrentDecision(ctx, scope, policy)
	require.False(t, decision.Applied)
	require.Equal(t, "observe", decision.Source)
	require.NotEmpty(t, decision.SuggestedResponseHeaderTimeouts)
	require.NotEmpty(t, decision.SuggestedFirstTokenTimeouts)
}

func TestOpenAIStreamRectifierAdaptiveController_EnabledAppliesSuggestedPolicy(t *testing.T) {
	controller := testOpenAIStreamRectifierAdaptiveController(true)
	scope := testOpenAIStreamRectifierAdaptiveScope("gpt-enabled")
	recordOpenAIStreamRectifierAdaptiveSuccessSamples(t, controller, scope, 12*time.Second, 14*time.Second, 6)

	svc := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{
		OpenAIStreamRectifierEnabled:                true,
		OpenAIStreamResponseHeaderRectifierEnabled:  true,
		OpenAIStreamFirstTokenRectifierEnabled:      true,
		OpenAIStreamResponseHeaderRectifierTimeouts: []int{8, 10, 12},
		OpenAIStreamFirstTokenRectifierTimeouts:     []int{5, 8, 10},
	}}}
	svc.openAIStreamRectifierAdaptive = controller
	ctx := WithOpenAIStreamRectifierAdaptiveScope(t.Context(), scope)

	policy := svc.ResolveOpenAIStreamRectifierPolicy(ctx)
	require.True(t, policy.Enabled)
	// adaptive 应用后，序列前 N 个元素是 adaptive 建议值；末尾可能追加兜底 attempt
	require.GreaterOrEqual(t, len(policy.ResponseHeaderTimeouts), 3)
	require.GreaterOrEqual(t, len(policy.FirstTokenTimeouts), 3)
	require.NotEqual(t, []time.Duration{8 * time.Second, 10 * time.Second, 12 * time.Second}, policy.ResponseHeaderTimeouts[:3])
	require.NotEqual(t, []time.Duration{5 * time.Second, 8 * time.Second, 10 * time.Second}, policy.FirstTokenTimeouts[:3])

	decision := controller.CurrentDecision(ctx, scope, OpenAIStreamRectifierPolicy{Enabled: true, ResponseHeaderTimeouts: []time.Duration{8 * time.Second, 10 * time.Second, 12 * time.Second}, FirstTokenTimeouts: []time.Duration{5 * time.Second, 8 * time.Second, 10 * time.Second}})
	require.True(t, decision.Applied)
	// adaptive 建议值应该与 policy 的前 3 个元素一致
	require.Equal(t, decision.EffectiveResponseHeaderTimeouts, policy.ResponseHeaderTimeouts[:len(decision.EffectiveResponseHeaderTimeouts)])
	require.Equal(t, decision.EffectiveFirstTokenTimeouts, policy.FirstTokenTimeouts[:len(decision.EffectiveFirstTokenTimeouts)])
}

func TestOpenAIGatewayService_GetOpenAIStreamRectifierAdaptiveStatusKeepsStaticTimeouts(t *testing.T) {
	controller := testOpenAIStreamRectifierAdaptiveController(true)
	scope := testOpenAIStreamRectifierAdaptiveScope("gpt-status")
	recordOpenAIStreamRectifierAdaptiveSuccessSamples(t, controller, scope, 12*time.Second, 14*time.Second, 6)

	svc := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{
		OpenAIStreamRectifierEnabled:                true,
		OpenAIStreamResponseHeaderRectifierEnabled:  true,
		OpenAIStreamFirstTokenRectifierEnabled:      true,
		OpenAIStreamResponseHeaderRectifierTimeouts: []int{8, 10, 12},
		OpenAIStreamFirstTokenRectifierTimeouts:     []int{5, 8, 10},
	}}}
	svc.openAIStreamRectifierAdaptive = controller

	status := svc.GetOpenAIStreamRectifierAdaptiveStatus(t.Context(), scope)

	require.True(t, status.Applied)
	require.Equal(t, []time.Duration{8 * time.Second, 10 * time.Second, 12 * time.Second}, status.StaticResponseHeaderTimeouts)
	require.Equal(t, []time.Duration{5 * time.Second, 8 * time.Second, 10 * time.Second}, status.StaticFirstTokenTimeouts)
	require.NotEqual(t, status.StaticResponseHeaderTimeouts, status.SuggestedResponseHeaderTimeouts)
	require.NotEqual(t, status.StaticFirstTokenTimeouts, status.SuggestedFirstTokenTimeouts)
	require.Equal(t, status.SuggestedResponseHeaderTimeouts, status.EffectiveResponseHeaderTimeouts)
	require.Equal(t, status.SuggestedFirstTokenTimeouts, status.EffectiveFirstTokenTimeouts)
}

func TestOpenAIStreamRectifierAdaptiveController_InsufficientSamplesKeepsStaticPolicy(t *testing.T) {
	controller := testOpenAIStreamRectifierAdaptiveController(true)
	scope := testOpenAIStreamRectifierAdaptiveScope("gpt-cold")
	recordOpenAIStreamRectifierAdaptiveSuccessSamples(t, controller, scope, 12*time.Second, 14*time.Second, 2)

	base := OpenAIStreamRectifierPolicy{Enabled: true, ResponseHeaderTimeouts: []time.Duration{8 * time.Second, 10 * time.Second, 12 * time.Second}, FirstTokenTimeouts: []time.Duration{5 * time.Second, 8 * time.Second, 10 * time.Second}}
	policy := controller.ResolvePolicy(WithOpenAIStreamRectifierAdaptiveScope(t.Context(), scope), base)
	require.Equal(t, base.ResponseHeaderTimeouts, policy.ResponseHeaderTimeouts)
	require.Equal(t, base.FirstTokenTimeouts, policy.FirstTokenTimeouts)

	decision := controller.CurrentDecision(t.Context(), scope, base)
	require.False(t, decision.Applied)
	require.Equal(t, "fallback", decision.Source)
	require.Equal(t, "insufficient_samples", decision.Reason)
}

func TestOpenAIStreamRectifierAdaptiveController_SameModelSharesDecisionAcrossEndpoints(t *testing.T) {
	controller := testOpenAIStreamRectifierAdaptiveController(true)
	scopeResponses := OpenAIStreamRectifierStatsScope{Platform: PlatformOpenAI, Endpoint: "/v1/responses", Model: "gpt-shared"}
	scopeChat := OpenAIStreamRectifierStatsScope{Platform: PlatformOpenAI, Endpoint: "/v1/chat/completions", Model: "gpt-shared"}
	recordOpenAIStreamRectifierAdaptiveSuccessSamples(t, controller, scopeResponses, 4*time.Second, 4*time.Second, 3)
	recordOpenAIStreamRectifierAdaptiveSuccessSamples(t, controller, scopeChat, 12*time.Second, 14*time.Second, 3)

	base := OpenAIStreamRectifierPolicy{Enabled: true, ResponseHeaderTimeouts: []time.Duration{8 * time.Second, 10 * time.Second, 12 * time.Second}, FirstTokenTimeouts: []time.Duration{5 * time.Second, 8 * time.Second, 10 * time.Second}}
	responses := controller.ResolvePolicy(WithOpenAIStreamRectifierAdaptiveScope(t.Context(), scopeResponses), base)
	chat := controller.ResolvePolicy(WithOpenAIStreamRectifierAdaptiveScope(t.Context(), scopeChat), base)

	require.Equal(t, responses.ResponseHeaderTimeouts, chat.ResponseHeaderTimeouts)
	require.Equal(t, responses.FirstTokenTimeouts, chat.FirstTokenTimeouts)
}

func TestOpenAIStreamRectifierAdaptiveController_ScopeIsolationByModel(t *testing.T) {
	controller := testOpenAIStreamRectifierAdaptiveController(true)
	scopeFast := testOpenAIStreamRectifierAdaptiveScope("gpt-fast")
	scopeSlow := testOpenAIStreamRectifierAdaptiveScope("gpt-slow")
	recordOpenAIStreamRectifierAdaptiveSuccessSamples(t, controller, scopeFast, 4*time.Second, 4*time.Second, 6)
	recordOpenAIStreamRectifierAdaptiveSuccessSamples(t, controller, scopeSlow, 12*time.Second, 14*time.Second, 6)

	base := OpenAIStreamRectifierPolicy{Enabled: true, ResponseHeaderTimeouts: []time.Duration{8 * time.Second, 10 * time.Second, 12 * time.Second}, FirstTokenTimeouts: []time.Duration{5 * time.Second, 8 * time.Second, 10 * time.Second}}
	fast := controller.ResolvePolicy(WithOpenAIStreamRectifierAdaptiveScope(t.Context(), scopeFast), base)
	slow := controller.ResolvePolicy(WithOpenAIStreamRectifierAdaptiveScope(t.Context(), scopeSlow), base)

	require.NotEqual(t, fast.ResponseHeaderTimeouts[0], slow.ResponseHeaderTimeouts[0])
	require.NotEqual(t, fast.FirstTokenTimeouts[0], slow.FirstTokenTimeouts[0])
}

type queuedOpenAIStreamRectifierStatsStore struct {
	snapshots []OpenAIStreamRectifierStatsSnapshot
}

func (s *queuedOpenAIStreamRectifierStatsStore) RecordOpenAIStreamRectifierSample(context.Context, OpenAIStreamRectifierStatsSample) error {
	return nil
}

func (s *queuedOpenAIStreamRectifierStatsStore) SnapshotOpenAIStreamRectifierStats(_ context.Context, scope OpenAIStreamRectifierStatsScope) (OpenAIStreamRectifierStatsSnapshot, error) {
	if len(s.snapshots) == 0 {
		return OpenAIStreamRectifierStatsSnapshot{Scope: scope}, nil
	}
	snapshot := s.snapshots[0]
	if len(s.snapshots) > 1 {
		s.snapshots = s.snapshots[1:]
	}
	snapshot.Scope = scope
	return snapshot, nil
}

func testAdaptiveControllerStateMachineSnapshot(bad bool) OpenAIStreamRectifierStatsSnapshot {
	snapshot := testOpenAIStreamRectifierStatsSnapshot()
	snapshot.ResponseHeader.P50 = 18 * time.Second
	snapshot.ResponseHeader.P90 = 24 * time.Second
	snapshot.FirstToken.P90 = 26 * time.Second
	snapshot.FirstToken.P95 = 28 * time.Second
	snapshot.Request.RequestCount = 100
	if bad {
		snapshot.Request.UpstreamErrorRate = 0.9
	}
	return snapshot
}

func TestOpenAIStreamRectifierAdaptiveController_BadGoodAlternatingKeepsFrozen(t *testing.T) {
	settings := testOpenAIStreamRectifierAdaptiveControllerSettings()
	settings.ResponseHeaderHardMaxSeconds = 120
	settings.FirstTokenHardMaxSeconds = 180
	settings.DecisionTTLSeconds = 1
	settings.FreezeBadWindows = 2
	settings.FreezeMinSeconds = 10
	settings.RecoveryGoodWindows = 2
	settings.ProbationSeconds = 30
	store := &queuedOpenAIStreamRectifierStatsStore{snapshots: []OpenAIStreamRectifierStatsSnapshot{
		testAdaptiveControllerStateMachineSnapshot(false),
		testAdaptiveControllerStateMachineSnapshot(true),
		testAdaptiveControllerStateMachineSnapshot(true),
		testAdaptiveControllerStateMachineSnapshot(false),
		testAdaptiveControllerStateMachineSnapshot(true),
		testAdaptiveControllerStateMachineSnapshot(false),
	}}
	now := time.Date(2026, 5, 14, 12, 0, 0, 0, time.UTC)
	controller := newOpenAIStreamRectifierAdaptiveController(store, func() bool { return true }, func() OpenAIStreamRectifierAdaptiveSettings { return settings })
	controller.now = func() time.Time { return now }
	scope := testOpenAIStreamRectifierAdaptiveScope("gpt-frozen")
	base := OpenAIStreamRectifierPolicy{Enabled: true, ResponseHeaderTimeouts: []time.Duration{8 * time.Second, 10 * time.Second}, FirstTokenTimeouts: []time.Duration{5 * time.Second, 8 * time.Second}}

	decision := controller.CurrentDecision(t.Context(), scope, base)
	require.Equal(t, "adaptive", decision.Source)
	for i := 0; i < 2; i++ {
		now = now.Add(2 * time.Second)
		decision = controller.CurrentDecision(t.Context(), scope, base)
	}
	require.Equal(t, "frozen", decision.Source)
	require.True(t, decision.Applied)

	for i := 0; i < 3; i++ {
		now = now.Add(11 * time.Second)
		decision = controller.CurrentDecision(t.Context(), scope, base)
		require.Equal(t, "frozen", decision.Source)
		require.True(t, decision.Applied)
	}
}

func TestOpenAIStreamRectifierAdaptiveController_FrozenHoldReasonDoesNotDuplicateSource(t *testing.T) {
	settings := testOpenAIStreamRectifierAdaptiveControllerSettings()
	settings.DecisionTTLSeconds = 1
	settings.FreezeBadWindows = 1
	settings.FreezeMinSeconds = 180
	settings.RecoveryGoodWindows = 2
	store := &queuedOpenAIStreamRectifierStatsStore{snapshots: []OpenAIStreamRectifierStatsSnapshot{
		testAdaptiveControllerStateMachineSnapshot(true),
		testAdaptiveControllerStateMachineSnapshot(false),
	}}
	now := time.Date(2026, 5, 14, 14, 0, 0, 0, time.UTC)
	controller := newOpenAIStreamRectifierAdaptiveController(store, func() bool { return true }, func() OpenAIStreamRectifierAdaptiveSettings { return settings })
	controller.now = func() time.Time { return now }
	scope := testOpenAIStreamRectifierAdaptiveScope("gpt-freeze-hold")
	base := OpenAIStreamRectifierPolicy{Enabled: true, ResponseHeaderTimeouts: []time.Duration{8 * time.Second, 10 * time.Second}, FirstTokenTimeouts: []time.Duration{5 * time.Second, 8 * time.Second}}

	decision := controller.CurrentDecision(t.Context(), scope, base)
	require.Equal(t, "frozen", decision.Source)
	require.Equal(t, "high_error_rate", decision.Reason)

	now = now.Add(2 * time.Second)
	decision = controller.CurrentDecision(t.Context(), scope, base)
	require.Equal(t, "frozen", decision.Source)
	require.Equal(t, "freeze_hold", decision.Reason)
}

func TestOpenAIStreamRectifierAdaptiveController_ProbationHoldReasonDoesNotDuplicateSource(t *testing.T) {
	settings := testOpenAIStreamRectifierAdaptiveControllerSettings()
	settings.DecisionTTLSeconds = 1
	settings.FreezeBadWindows = 1
	settings.FreezeMinSeconds = 1
	settings.RecoveryGoodWindows = 1
	settings.ProbationSeconds = 30
	store := &queuedOpenAIStreamRectifierStatsStore{snapshots: []OpenAIStreamRectifierStatsSnapshot{
		testAdaptiveControllerStateMachineSnapshot(true),
		testAdaptiveControllerStateMachineSnapshot(false),
	}}
	now := time.Date(2026, 5, 14, 14, 30, 0, 0, time.UTC)
	controller := newOpenAIStreamRectifierAdaptiveController(store, func() bool { return true }, func() OpenAIStreamRectifierAdaptiveSettings { return settings })
	controller.now = func() time.Time { return now }
	scope := testOpenAIStreamRectifierAdaptiveScope("gpt-probation-hold")
	base := OpenAIStreamRectifierPolicy{Enabled: true, ResponseHeaderTimeouts: []time.Duration{8 * time.Second, 10 * time.Second}, FirstTokenTimeouts: []time.Duration{5 * time.Second, 8 * time.Second}}

	decision := controller.CurrentDecision(t.Context(), scope, base)
	require.Equal(t, "frozen", decision.Source)
	require.Equal(t, "high_error_rate", decision.Reason)

	now = now.Add(2 * time.Second)
	decision = controller.CurrentDecision(t.Context(), scope, base)
	require.Equal(t, "probation", decision.Source)
	require.Equal(t, "probation_hold", decision.Reason)
}

func TestOpenAIStreamRectifierAdaptiveController_ResolvePolicyAppliesFrozenAndProbationEffectiveTimeouts(t *testing.T) {
	settings := testOpenAIStreamRectifierAdaptiveControllerSettings()
	settings.ResponseHeaderHardMaxSeconds = 120
	settings.FirstTokenHardMaxSeconds = 180
	settings.DecisionTTLSeconds = 1
	settings.FreezeBadWindows = 1
	settings.FreezeMinSeconds = 10
	settings.RecoveryGoodWindows = 1
	settings.ProbationSeconds = 30
	store := &queuedOpenAIStreamRectifierStatsStore{snapshots: []OpenAIStreamRectifierStatsSnapshot{
		testAdaptiveControllerStateMachineSnapshot(true),
		testAdaptiveControllerStateMachineSnapshot(false),
	}}
	now := time.Date(2026, 5, 14, 13, 0, 0, 0, time.UTC)
	controller := newOpenAIStreamRectifierAdaptiveController(store, func() bool { return true }, func() OpenAIStreamRectifierAdaptiveSettings { return settings })
	controller.now = func() time.Time { return now }
	scope := testOpenAIStreamRectifierAdaptiveScope("gpt-resolve-frozen")
	ctx := WithOpenAIStreamRectifierAdaptiveScope(t.Context(), scope)
	base := OpenAIStreamRectifierPolicy{Enabled: true, ResponseHeaderTimeouts: []time.Duration{8 * time.Second, 10 * time.Second}, FirstTokenTimeouts: []time.Duration{5 * time.Second, 8 * time.Second}}

	frozenPolicy := controller.ResolvePolicy(ctx, base)
	require.Greater(t, frozenPolicy.ResponseHeaderTimeouts[0], base.ResponseHeaderTimeouts[0])
	require.Greater(t, frozenPolicy.FirstTokenTimeouts[0], base.FirstTokenTimeouts[0])
	frozenDecision := controller.CurrentDecision(ctx, scope, base)
	require.Equal(t, "frozen", frozenDecision.Source)

	now = now.Add(11 * time.Second)
	probationPolicy := controller.ResolvePolicy(ctx, base)
	require.Greater(t, probationPolicy.ResponseHeaderTimeouts[0], base.ResponseHeaderTimeouts[0])
	require.Greater(t, probationPolicy.FirstTokenTimeouts[0], base.FirstTokenTimeouts[0])
	probationDecision := controller.CurrentDecision(ctx, scope, base)
	require.Equal(t, "probation", probationDecision.Source)
	require.True(t, probationDecision.Applied)
}
