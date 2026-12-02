package service

import "time"

const (
	openAIStreamRectifierAdaptiveSourceStatic    = "static"
	openAIStreamRectifierAdaptiveSourceObserve   = "observe"
	openAIStreamRectifierAdaptiveSourceAdaptive  = "adaptive"
	openAIStreamRectifierAdaptiveSourceFallback  = "fallback"
	openAIStreamRectifierAdaptiveSourceFrozen    = "frozen"
	openAIStreamRectifierAdaptiveSourceProbation = "probation"
)

type OpenAIStreamRectifierAdaptiveDecision struct {
	Enabled                         bool
	Applied                         bool
	Source                          string
	Reason                          string
	ResponseHeaderEnabled           bool
	FirstTokenEnabled               bool
	StaticResponseHeaderTimeouts    []time.Duration
	StaticFirstTokenTimeouts        []time.Duration
	SuggestedResponseHeaderTimeouts []time.Duration
	SuggestedFirstTokenTimeouts     []time.Duration
	EffectiveResponseHeaderTimeouts []time.Duration
	EffectiveFirstTokenTimeouts     []time.Duration
	Snapshot                        OpenAIStreamRectifierStatsSnapshot
	UpdatedAt                       time.Time
}

func ResolveOpenAIStreamRectifierAdaptiveDecision(base OpenAIStreamRectifierPolicy, settings OpenAIStreamRectifierAdaptiveSettings, adaptiveEnabled bool, snapshot OpenAIStreamRectifierStatsSnapshot, previous *OpenAIStreamRectifierAdaptiveDecision) OpenAIStreamRectifierAdaptiveDecision {
	settings = NormalizeOpenAIStreamRectifierAdaptiveSettings(settings)
	base = normalizeOpenAIStreamRectifierPolicyPhaseDefaults(base)
	decision := OpenAIStreamRectifierAdaptiveDecision{
		Enabled:                         base.Enabled,
		ResponseHeaderEnabled:           base.ResponseHeaderEnabled,
		FirstTokenEnabled:               base.FirstTokenEnabled,
		Source:                          openAIStreamRectifierAdaptiveSourceStatic,
		Reason:                          "static",
		StaticResponseHeaderTimeouts:    enabledDurationSlice(base.ResponseHeaderEnabled, base.ResponseHeaderTimeouts),
		StaticFirstTokenTimeouts:        enabledDurationSlice(base.FirstTokenEnabled, base.FirstTokenTimeouts),
		EffectiveResponseHeaderTimeouts: enabledDurationSlice(base.ResponseHeaderEnabled, base.ResponseHeaderTimeouts),
		EffectiveFirstTokenTimeouts:     enabledDurationSlice(base.FirstTokenEnabled, base.FirstTokenTimeouts),
		Snapshot:                        snapshot,
		UpdatedAt:                       time.Now(),
	}

	if !base.Enabled {
		decision.Source = openAIStreamRectifierAdaptiveSourceFallback
		decision.Reason = "rectifier_disabled"
		return decision
	}

	if !decision.ResponseHeaderEnabled && !decision.FirstTokenEnabled {
		decision.Source = openAIStreamRectifierAdaptiveSourceFallback
		decision.Reason = "all_phases_disabled"
		return decision
	}

	if !openAIStreamRectifierAdaptiveHasEnoughSamplesForPolicy(snapshot, settings, base) {
		decision.Source = openAIStreamRectifierAdaptiveSourceFallback
		decision.Reason = "insufficient_samples"
		return decision
	}

	responseHeaderPrevious := openAIStreamRectifierAdaptivePreviousValues(previous, OpenAIStreamRectifierPhaseResponseHeader)
	firstTokenPrevious := openAIStreamRectifierAdaptivePreviousValues(previous, OpenAIStreamRectifierPhaseFirstToken)
	responseHeaderCandidate := openAIStreamRectifierAdaptiveCandidate(
		maxDuration(
			durationMul(openAIStreamRectifierAdaptiveQuantile(snapshot.ResponseHeader, settings.ResponseHeaderQuantile), 1.15),
			durationMul(snapshot.ResponseHeader.P50, 1.80),
		),
		decision.StaticResponseHeaderTimeouts,
		responseHeaderPrevious,
		settings,
		OpenAIStreamRectifierPhaseResponseHeader,
		snapshot.Request,
	)
	firstTokenCandidate := openAIStreamRectifierAdaptiveCandidate(
		maxDuration(
			durationMul(openAIStreamRectifierAdaptiveQuantile(snapshot.FirstToken, settings.FirstTokenQuantile), 1.20),
			durationMul(snapshot.FirstToken.P95, 1.05),
		),
		decision.StaticFirstTokenTimeouts,
		firstTokenPrevious,
		settings,
		OpenAIStreamRectifierPhaseFirstToken,
		snapshot.Request,
	)

	decision.SuggestedResponseHeaderTimeouts = openAIStreamRectifierAdaptiveBuildAttempts(responseHeaderCandidate, len(decision.StaticResponseHeaderTimeouts), settings, OpenAIStreamRectifierPhaseResponseHeader)
	decision.SuggestedFirstTokenTimeouts = openAIStreamRectifierAdaptiveBuildAttempts(firstTokenCandidate, len(decision.StaticFirstTokenTimeouts), settings, OpenAIStreamRectifierPhaseFirstToken)

	if !adaptiveEnabled {
		decision.Source = openAIStreamRectifierAdaptiveSourceObserve
		decision.Reason = "disabled_observe_only"
		return decision
	}

	if snapshot.Request.UpstreamErrorRate >= settings.UpstreamErrorRateGate {
		decision.Source = openAIStreamRectifierAdaptiveSourceFallback
		decision.Reason = "high_error_rate"
		openAIStreamRectifierAdaptiveApplyConservativeEffective(&decision, responseHeaderPrevious, firstTokenPrevious)
		return decision
	}
	if snapshot.Request.ExhaustedRate >= settings.ExhaustedRateGate {
		decision.Source = openAIStreamRectifierAdaptiveSourceFallback
		decision.Reason = "high_exhausted_rate"
		openAIStreamRectifierAdaptiveApplyConservativeEffective(&decision, responseHeaderPrevious, firstTokenPrevious)
		return decision
	}
	if openAIStreamRectifierAdaptiveShouldFreezeForRetry(snapshot.Request, settings) {
		decision.Source = openAIStreamRectifierAdaptiveSourceFallback
		decision.Reason = "low_retry_success"
		openAIStreamRectifierAdaptiveApplyConservativeEffective(&decision, responseHeaderPrevious, firstTokenPrevious)
		return decision
	}

	decision.Applied = true
	decision.Source = openAIStreamRectifierAdaptiveSourceAdaptive
	decision.Reason = "ok"
	decision.EffectiveResponseHeaderTimeouts = cloneDurationSlice(decision.SuggestedResponseHeaderTimeouts)
	decision.EffectiveFirstTokenTimeouts = cloneDurationSlice(decision.SuggestedFirstTokenTimeouts)
	return decision
}

func openAIStreamRectifierAdaptiveHasEnoughSamples(snapshot OpenAIStreamRectifierStatsSnapshot, settings OpenAIStreamRectifierAdaptiveSettings) bool {
	return snapshot.ResponseHeader.SampleCount >= int64(settings.MinSamples) &&
		snapshot.FirstToken.SampleCount >= int64(settings.MinSamples) &&
		snapshot.ResponseHeader.SuccessCount >= int64(settings.MinSuccessSamples) &&
		snapshot.FirstToken.SuccessCount >= int64(settings.MinSuccessSamples)
}

func openAIStreamRectifierAdaptiveHasEnoughSamplesForPolicy(snapshot OpenAIStreamRectifierStatsSnapshot, settings OpenAIStreamRectifierAdaptiveSettings, policy OpenAIStreamRectifierPolicy) bool {
	if policy.ResponseHeaderEnabled && (snapshot.ResponseHeader.SampleCount < int64(settings.MinSamples) || snapshot.ResponseHeader.SuccessCount < int64(settings.MinSuccessSamples)) {
		return false
	}
	if policy.FirstTokenEnabled && (snapshot.FirstToken.SampleCount < int64(settings.MinSamples) || snapshot.FirstToken.SuccessCount < int64(settings.MinSuccessSamples)) {
		return false
	}
	return true
}

func enabledDurationSlice(enabled bool, values []time.Duration) []time.Duration {
	if !enabled {
		return nil
	}
	return cloneDurationSlice(values)
}

func normalizeOpenAIStreamRectifierPolicyPhaseDefaults(policy OpenAIStreamRectifierPolicy) OpenAIStreamRectifierPolicy {
	if policy.Enabled && !policy.phaseEnabledExplicit && !policy.ResponseHeaderEnabled && !policy.FirstTokenEnabled {
		policy.ResponseHeaderEnabled = len(policy.ResponseHeaderTimeouts) > 0
		policy.FirstTokenEnabled = len(policy.FirstTokenTimeouts) > 0
	}
	return policy
}

func openAIStreamRectifierAdaptiveQuantile(metrics OpenAIStreamRectifierPhaseMetrics, quantile float64) time.Duration {
	if len(metrics.SuccessLatencies) > 0 {
		return percentileOpenAIStreamRectifierLatency(metrics.SuccessLatencies, quantile)
	}
	if quantile <= 0.50 {
		return metrics.P50
	}
	if quantile <= 0.90 {
		return metrics.P90
	}
	return metrics.P95
}

func openAIStreamRectifierAdaptiveCandidate(candidate time.Duration, staticValues, previousValues []time.Duration, settings OpenAIStreamRectifierAdaptiveSettings, phase string, request OpenAIStreamRectifierRequestMetrics) time.Duration {
	if len(staticValues) == 0 {
		return 0
	}
	staticAttempt0 := staticValues[0]
	if openAIStreamRectifierAdaptiveShouldIncreaseForRetry(request, settings) {
		candidate = maxDuration(candidate, durationMul(staticAttempt0, 1.15))
	}
	if len(previousValues) > 0 && previousValues[0] > 0 {
		candidate = openAIStreamRectifierAdaptiveEWMA(candidate, previousValues[0], settings.EWMAAlpha)
	}
	anchor := staticAttempt0
	if len(previousValues) > 0 && previousValues[0] > 0 {
		anchor = previousValues[0]
	}
	candidate = openAIStreamRectifierAdaptiveLimitStep(candidate, anchor, settings)
	return openAIStreamRectifierAdaptiveClamp(candidate, settings, phase)
}

func openAIStreamRectifierAdaptiveShouldIncreaseForRetry(request OpenAIStreamRectifierRequestMetrics, settings OpenAIStreamRectifierAdaptiveSettings) bool {
	return request.RetryRate >= settings.RetryRateHighWatermark && request.RetrySuccessRate >= settings.RetrySuccessIncreaseThreshold
}

func openAIStreamRectifierAdaptiveShouldFreezeForRetry(request OpenAIStreamRectifierRequestMetrics, settings OpenAIStreamRectifierAdaptiveSettings) bool {
	return request.RetryCount >= int64(settings.MinRetrySamplesForGate) && request.RetryRate >= settings.RetryRateHighWatermark && request.RetrySuccessRate < settings.RetrySuccessFreezeThreshold
}

func openAIStreamRectifierAdaptivePreviousValues(previous *OpenAIStreamRectifierAdaptiveDecision, phase string) []time.Duration {
	if previous == nil {
		return nil
	}
	switch phase {
	case OpenAIStreamRectifierPhaseResponseHeader:
		if len(previous.SuggestedResponseHeaderTimeouts) > 0 {
			return previous.SuggestedResponseHeaderTimeouts
		}
		return previous.EffectiveResponseHeaderTimeouts
	}
	if len(previous.SuggestedFirstTokenTimeouts) > 0 {
		return previous.SuggestedFirstTokenTimeouts
	}
	return previous.EffectiveFirstTokenTimeouts
}

func openAIStreamRectifierAdaptiveApplyConservativeEffective(decision *OpenAIStreamRectifierAdaptiveDecision, lastStableResponseHeader, lastStableFirstToken []time.Duration) {
	if decision == nil {
		return
	}
	decision.EffectiveResponseHeaderTimeouts = openAIStreamRectifierAdaptiveConservativeEffectiveTimeouts(decision.StaticResponseHeaderTimeouts, decision.SuggestedResponseHeaderTimeouts, lastStableResponseHeader)
	decision.EffectiveFirstTokenTimeouts = openAIStreamRectifierAdaptiveConservativeEffectiveTimeouts(decision.StaticFirstTokenTimeouts, decision.SuggestedFirstTokenTimeouts, lastStableFirstToken)
	decision.Applied = !durationSlicesEqual(decision.EffectiveResponseHeaderTimeouts, decision.StaticResponseHeaderTimeouts) || !durationSlicesEqual(decision.EffectiveFirstTokenTimeouts, decision.StaticFirstTokenTimeouts)
}

func openAIStreamRectifierAdaptiveConservativeEffectiveTimeouts(static, suggested, lastStable []time.Duration) []time.Duration {
	if len(static) == 0 {
		return nil
	}
	result := cloneDurationSlice(static)
	for i := range result {
		if i < len(suggested) && suggested[i] > result[i] {
			result[i] = suggested[i]
		}
		if i < len(lastStable) && lastStable[i] > result[i] {
			result[i] = lastStable[i]
		}
	}
	return result
}

func durationSlicesEqual(a, b []time.Duration) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func openAIStreamRectifierAdaptiveEWMA(candidate, previous time.Duration, alpha float64) time.Duration {
	if alpha <= 0 {
		return previous
	}
	if alpha >= 1 {
		return candidate
	}
	return time.Duration(float64(candidate)*alpha + float64(previous)*(1-alpha))
}

func openAIStreamRectifierAdaptiveLimitStep(candidate, anchor time.Duration, settings OpenAIStreamRectifierAdaptiveSettings) time.Duration {
	if anchor <= 0 {
		return candidate
	}
	maxValue := durationMul(anchor, 1+settings.MaxIncreaseRatio)
	minValue := durationMul(anchor, 1-settings.MaxDecreaseRatio)
	if candidate > maxValue {
		return maxValue
	}
	if candidate < minValue {
		return minValue
	}
	return candidate
}

func openAIStreamRectifierAdaptiveBuildAttempts(attempt0 time.Duration, length int, settings OpenAIStreamRectifierAdaptiveSettings, phase string) []time.Duration {
	if length == 0 || attempt0 <= 0 {
		return nil
	}
	step := 0.40
	if phase == OpenAIStreamRectifierPhaseResponseHeader {
		step = 0.25
	}
	result := make([]time.Duration, length)
	for i := range result {
		result[i] = openAIStreamRectifierAdaptiveClamp(durationMul(attempt0, 1+step*float64(i)), settings, phase)
	}
	return result
}

func openAIStreamRectifierAdaptiveClamp(value time.Duration, settings OpenAIStreamRectifierAdaptiveSettings, phase string) time.Duration {
	minSeconds := settings.FirstTokenMinSeconds
	maxSeconds := settings.FirstTokenHardMaxSeconds
	switch phase {
	case OpenAIStreamRectifierPhaseResponseHeader:
		minSeconds = settings.ResponseHeaderMinSeconds
		maxSeconds = settings.ResponseHeaderHardMaxSeconds
	}
	minValue := time.Duration(minSeconds) * time.Second
	maxValue := time.Duration(maxSeconds) * time.Second
	if value < minValue {
		return minValue
	}
	if value > maxValue {
		return maxValue
	}
	return value
}

func durationMul(value time.Duration, multiplier float64) time.Duration {
	return time.Duration(float64(value) * multiplier)
}

func maxDuration(a, b time.Duration) time.Duration {
	if a > b {
		return a
	}
	return b
}
