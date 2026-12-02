package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func testOpenAIStreamRectifierAdaptiveSettings() OpenAIStreamRectifierAdaptiveSettings {
	settings := DefaultOpenAIStreamRectifierAdaptiveSettings()
	settings.MinSamples = 10
	settings.MinSuccessSamples = 5
	settings.EWMAAlpha = 1
	settings.MaxIncreaseRatio = 0.50
	settings.MaxDecreaseRatio = 0.50
	settings.ResponseHeaderMinSeconds = 1
	settings.ResponseHeaderMaxSeconds = 20
	settings.ResponseHeaderHardMaxSeconds = 120
	settings.FirstTokenMinSeconds = 1
	settings.FirstTokenMaxSeconds = 30
	settings.FirstTokenHardMaxSeconds = 180
	settings.UpstreamErrorRateGate = 0.30
	settings.ExhaustedRateGate = 0.20
	settings.RetryRateHighWatermark = 0.50
	settings.RetrySuccessIncreaseThreshold = 0.60
	settings.MinRetrySamplesForGate = 20
	return settings
}

func testOpenAIStreamRectifierPolicy() OpenAIStreamRectifierPolicy {
	return OpenAIStreamRectifierPolicy{
		Enabled:                true,
		ResponseHeaderEnabled:  true,
		FirstTokenEnabled:      true,
		phaseEnabledExplicit:   true,
		ResponseHeaderTimeouts: []time.Duration{8 * time.Second, 10 * time.Second, 12 * time.Second},
		FirstTokenTimeouts:     []time.Duration{5 * time.Second, 8 * time.Second},
	}
}

func testOpenAIStreamRectifierStatsSnapshot() OpenAIStreamRectifierStatsSnapshot {
	return OpenAIStreamRectifierStatsSnapshot{
		ResponseHeader: OpenAIStreamRectifierPhaseMetrics{
			SampleCount:  20,
			SuccessCount: 12,
			P50:          4 * time.Second,
			P90:          7 * time.Second,
			P95:          8 * time.Second,
		},
		FirstToken: OpenAIStreamRectifierPhaseMetrics{
			SampleCount:  20,
			SuccessCount: 12,
			P50:          4 * time.Second,
			P90:          6 * time.Second,
			P95:          7 * time.Second,
		},
	}
}

func TestOpenAIStreamRectifierAdaptivePolicy_DisabledObserveOnlySuggestsButKeepsStatic(t *testing.T) {
	base := testOpenAIStreamRectifierPolicy()
	settings := testOpenAIStreamRectifierAdaptiveSettings()
	snapshot := testOpenAIStreamRectifierStatsSnapshot()

	decision := ResolveOpenAIStreamRectifierAdaptiveDecision(base, settings, false, snapshot, nil)

	require.True(t, decision.Enabled)
	require.False(t, decision.Applied)
	require.Equal(t, "observe", decision.Source)
	require.Equal(t, "disabled_observe_only", decision.Reason)
	require.Equal(t, base.ResponseHeaderTimeouts, decision.StaticResponseHeaderTimeouts)
	require.Equal(t, base.FirstTokenTimeouts, decision.StaticFirstTokenTimeouts)
	require.NotEmpty(t, decision.SuggestedResponseHeaderTimeouts)
	require.NotEmpty(t, decision.SuggestedFirstTokenTimeouts)
	require.Equal(t, base.ResponseHeaderTimeouts, decision.EffectiveResponseHeaderTimeouts)
	require.Equal(t, base.FirstTokenTimeouts, decision.EffectiveFirstTokenTimeouts)
	require.NotSame(t, &base.ResponseHeaderTimeouts[0], &decision.StaticResponseHeaderTimeouts[0])
}

func TestOpenAIStreamRectifierAdaptivePolicy_EnabledAppliesSuggestion(t *testing.T) {
	base := testOpenAIStreamRectifierPolicy()
	settings := testOpenAIStreamRectifierAdaptiveSettings()
	snapshot := testOpenAIStreamRectifierStatsSnapshot()

	decision := ResolveOpenAIStreamRectifierAdaptiveDecision(base, settings, true, snapshot, nil)

	require.True(t, decision.Applied)
	require.Equal(t, "adaptive", decision.Source)
	require.Equal(t, "ok", decision.Reason)
	require.Equal(t, decision.SuggestedResponseHeaderTimeouts, decision.EffectiveResponseHeaderTimeouts)
	require.Equal(t, decision.SuggestedFirstTokenTimeouts, decision.EffectiveFirstTokenTimeouts)
	require.Len(t, decision.EffectiveResponseHeaderTimeouts, len(base.ResponseHeaderTimeouts))
	require.Len(t, decision.EffectiveFirstTokenTimeouts, len(base.FirstTokenTimeouts))
}

func TestOpenAIStreamRectifierAdaptivePolicy_InsufficientSamplesFallsBackStatic(t *testing.T) {
	base := testOpenAIStreamRectifierPolicy()
	settings := testOpenAIStreamRectifierAdaptiveSettings()
	snapshot := testOpenAIStreamRectifierStatsSnapshot()
	snapshot.ResponseHeader.SampleCount = 9

	decision := ResolveOpenAIStreamRectifierAdaptiveDecision(base, settings, true, snapshot, nil)

	require.False(t, decision.Applied)
	require.Equal(t, "fallback", decision.Source)
	require.Equal(t, "insufficient_samples", decision.Reason)
	require.Empty(t, decision.SuggestedResponseHeaderTimeouts)
	require.Empty(t, decision.SuggestedFirstTokenTimeouts)
	require.Equal(t, base.ResponseHeaderTimeouts, decision.EffectiveResponseHeaderTimeouts)
	require.Equal(t, base.FirstTokenTimeouts, decision.EffectiveFirstTokenTimeouts)
}

func TestOpenAIStreamRectifierAdaptivePolicy_HighErrorAndExhaustedGateUseConservativeEffective(t *testing.T) {
	base := testOpenAIStreamRectifierPolicy()
	settings := testOpenAIStreamRectifierAdaptiveSettings()
	settings.MaxIncreaseRatio = 10

	errorSnapshot := testOpenAIStreamRectifierStatsSnapshot()
	errorSnapshot.ResponseHeader.P50 = 30 * time.Second
	errorSnapshot.ResponseHeader.P90 = 40 * time.Second
	errorSnapshot.FirstToken.P90 = 45 * time.Second
	errorSnapshot.FirstToken.P95 = 50 * time.Second
	errorSnapshot.Request.UpstreamErrorRate = settings.UpstreamErrorRateGate
	errorDecision := ResolveOpenAIStreamRectifierAdaptiveDecision(base, settings, true, errorSnapshot, nil)
	require.True(t, errorDecision.Applied)
	require.Equal(t, "fallback", errorDecision.Source)
	require.Equal(t, "high_error_rate", errorDecision.Reason)
	require.NotEmpty(t, errorDecision.SuggestedResponseHeaderTimeouts)
	require.Equal(t, errorDecision.SuggestedResponseHeaderTimeouts, errorDecision.EffectiveResponseHeaderTimeouts)
	require.Greater(t, errorDecision.EffectiveResponseHeaderTimeouts[0], base.ResponseHeaderTimeouts[0])

	exhaustedSnapshot := testOpenAIStreamRectifierStatsSnapshot()
	exhaustedSnapshot.ResponseHeader.P50 = 30 * time.Second
	exhaustedSnapshot.ResponseHeader.P90 = 40 * time.Second
	exhaustedSnapshot.FirstToken.P90 = 45 * time.Second
	exhaustedSnapshot.FirstToken.P95 = 50 * time.Second
	exhaustedSnapshot.Request.ExhaustedRate = settings.ExhaustedRateGate
	exhaustedDecision := ResolveOpenAIStreamRectifierAdaptiveDecision(base, settings, true, exhaustedSnapshot, nil)
	require.True(t, exhaustedDecision.Applied)
	require.Equal(t, "fallback", exhaustedDecision.Source)
	require.Equal(t, "high_exhausted_rate", exhaustedDecision.Reason)
	require.NotEmpty(t, exhaustedDecision.SuggestedFirstTokenTimeouts)
	require.Equal(t, exhaustedDecision.SuggestedFirstTokenTimeouts, exhaustedDecision.EffectiveFirstTokenTimeouts)
	require.Greater(t, exhaustedDecision.EffectiveFirstTokenTimeouts[0], base.FirstTokenTimeouts[0])
}

func TestOpenAIStreamRectifierAdaptivePolicy_UsesConfiguredQuantileWhenLatenciesAvailable(t *testing.T) {
	base := testOpenAIStreamRectifierPolicy()
	settings := testOpenAIStreamRectifierAdaptiveSettings()
	settings.MaxIncreaseRatio = 10
	settings.ResponseHeaderQuantile = 0.50
	snapshot := testOpenAIStreamRectifierStatsSnapshot()
	snapshot.ResponseHeader.P50 = time.Second
	snapshot.ResponseHeader.P90 = 4 * time.Second
	snapshot.ResponseHeader.P95 = 10 * time.Second
	snapshot.ResponseHeader.SuccessLatencies = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 10 * time.Second}

	medianDecision := ResolveOpenAIStreamRectifierAdaptiveDecision(base, settings, true, snapshot, nil)

	settings.ResponseHeaderQuantile = 0.95
	tailDecision := ResolveOpenAIStreamRectifierAdaptiveDecision(base, settings, true, snapshot, nil)

	require.True(t, medianDecision.Applied)
	require.True(t, tailDecision.Applied)
	require.Less(t, medianDecision.SuggestedResponseHeaderTimeouts[0], tailDecision.SuggestedResponseHeaderTimeouts[0])
}

func TestOpenAIStreamRectifierAdaptivePolicy_LowRetrySuccessUsesConservativeEffective(t *testing.T) {
	base := testOpenAIStreamRectifierPolicy()
	settings := testOpenAIStreamRectifierAdaptiveSettings()
	settings.RetrySuccessFreezeThreshold = 0.30
	snapshot := testOpenAIStreamRectifierStatsSnapshot()
	snapshot.Request.RequestCount = 100
	snapshot.Request.RetryCount = int64(settings.MinRetrySamplesForGate)
	snapshot.Request.RetryRate = settings.RetryRateHighWatermark
	snapshot.Request.RetrySuccessRate = 0.29

	decision := ResolveOpenAIStreamRectifierAdaptiveDecision(base, settings, true, snapshot, nil)

	require.True(t, decision.Applied)
	require.Equal(t, "fallback", decision.Source)
	require.Equal(t, "low_retry_success", decision.Reason)
	require.Equal(t, decision.SuggestedResponseHeaderTimeouts, decision.EffectiveResponseHeaderTimeouts)
	require.Equal(t, decision.SuggestedFirstTokenTimeouts, decision.EffectiveFirstTokenTimeouts)
	require.GreaterOrEqual(t, decision.EffectiveResponseHeaderTimeouts[0], base.ResponseHeaderTimeouts[0])
	require.Greater(t, decision.EffectiveFirstTokenTimeouts[0], base.FirstTokenTimeouts[0])
}

func TestOpenAIStreamRectifierAdaptivePolicy_LowRetrySuccessRequiresMinRetrySamples(t *testing.T) {
	base := testOpenAIStreamRectifierPolicy()
	settings := testOpenAIStreamRectifierAdaptiveSettings()
	settings.RetrySuccessFreezeThreshold = 0.30
	snapshot := testOpenAIStreamRectifierStatsSnapshot()
	snapshot.Request.RequestCount = 100
	snapshot.Request.RetryCount = int64(settings.MinRetrySamplesForGate - 1)
	snapshot.Request.RetryRate = settings.RetryRateHighWatermark
	snapshot.Request.RetrySuccessRate = 0.0

	decision := ResolveOpenAIStreamRectifierAdaptiveDecision(base, settings, true, snapshot, nil)

	require.True(t, decision.Applied)
	require.Equal(t, "adaptive", decision.Source)
	require.Equal(t, "ok", decision.Reason)
}

func TestOpenAIStreamRectifierAdaptivePolicy_RetrySuccessFeedbackRaisesCandidate(t *testing.T) {
	base := testOpenAIStreamRectifierPolicy()
	settings := testOpenAIStreamRectifierAdaptiveSettings()
	snapshot := testOpenAIStreamRectifierStatsSnapshot()
	snapshot.ResponseHeader.P50 = 2 * time.Second
	snapshot.ResponseHeader.P90 = 3 * time.Second
	snapshot.FirstToken.P90 = 2 * time.Second
	snapshot.FirstToken.P95 = 3 * time.Second
	snapshot.Request.RetryRate = settings.RetryRateHighWatermark
	snapshot.Request.RetrySuccessRate = settings.RetrySuccessIncreaseThreshold

	decision := ResolveOpenAIStreamRectifierAdaptiveDecision(base, settings, true, snapshot, nil)

	require.True(t, decision.Applied)
	require.GreaterOrEqual(t, decision.SuggestedResponseHeaderTimeouts[0], time.Duration(float64(base.ResponseHeaderTimeouts[0])*1.15))
	require.GreaterOrEqual(t, decision.SuggestedFirstTokenTimeouts[0], time.Duration(float64(base.FirstTokenTimeouts[0])*1.15))
}

func TestOpenAIStreamRectifierAdaptivePolicy_ClampAndKeepsArrayLength(t *testing.T) {
	base := OpenAIStreamRectifierPolicy{
		Enabled:                true,
		ResponseHeaderTimeouts: []time.Duration{8 * time.Second, 10 * time.Second, 12 * time.Second, 14 * time.Second},
		FirstTokenTimeouts:     []time.Duration{5 * time.Second, 8 * time.Second, 10 * time.Second},
	}
	settings := testOpenAIStreamRectifierAdaptiveSettings()
	settings.ResponseHeaderMaxSeconds = 9
	settings.ResponseHeaderHardMaxSeconds = 60
	settings.FirstTokenMaxSeconds = 6
	settings.FirstTokenHardMaxSeconds = 90
	settings.MaxIncreaseRatio = 1
	snapshot := testOpenAIStreamRectifierStatsSnapshot()
	snapshot.ResponseHeader.P50 = 80 * time.Second
	snapshot.ResponseHeader.P90 = 80 * time.Second
	snapshot.FirstToken.P90 = 120 * time.Second
	snapshot.FirstToken.P95 = 120 * time.Second

	decision := ResolveOpenAIStreamRectifierAdaptiveDecision(base, settings, true, snapshot, nil)

	require.True(t, decision.Applied)
	require.Len(t, decision.SuggestedResponseHeaderTimeouts, len(base.ResponseHeaderTimeouts))
	require.Len(t, decision.SuggestedFirstTokenTimeouts, len(base.FirstTokenTimeouts))
	require.Len(t, decision.EffectiveResponseHeaderTimeouts, base.MaxAttemptsForPhase(OpenAIStreamRectifierPhaseResponseHeader))
	require.Len(t, decision.EffectiveFirstTokenTimeouts, base.MaxAttemptsForPhase(OpenAIStreamRectifierPhaseFirstToken))
	require.Greater(t, decision.SuggestedResponseHeaderTimeouts[0], time.Duration(settings.ResponseHeaderMaxSeconds)*time.Second)
	require.Greater(t, decision.SuggestedFirstTokenTimeouts[0], time.Duration(settings.FirstTokenMaxSeconds)*time.Second)
	for _, timeout := range decision.SuggestedResponseHeaderTimeouts {
		require.LessOrEqual(t, timeout, time.Duration(settings.ResponseHeaderHardMaxSeconds)*time.Second)
	}
	for _, timeout := range decision.SuggestedFirstTokenTimeouts {
		require.LessOrEqual(t, timeout, time.Duration(settings.FirstTokenHardMaxSeconds)*time.Second)
	}
}

func TestOpenAIStreamRectifierAdaptivePolicy_RectifierDisabledDoesNotApply(t *testing.T) {
	base := testOpenAIStreamRectifierPolicy()
	base.Enabled = false
	settings := testOpenAIStreamRectifierAdaptiveSettings()
	snapshot := testOpenAIStreamRectifierStatsSnapshot()

	decision := ResolveOpenAIStreamRectifierAdaptiveDecision(base, settings, true, snapshot, nil)

	require.False(t, decision.Enabled)
	require.False(t, decision.Applied)
	require.Equal(t, "fallback", decision.Source)
	require.Equal(t, "rectifier_disabled", decision.Reason)
	require.Equal(t, base.ResponseHeaderTimeouts, decision.EffectiveResponseHeaderTimeouts)
	require.Equal(t, base.FirstTokenTimeouts, decision.EffectiveFirstTokenTimeouts)
	require.Equal(t, snapshot, decision.Snapshot)
}
