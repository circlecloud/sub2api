package service

import (
	"context"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultOpenAIStreamRectifierStatsWindowDuration   = 120 * time.Second
	defaultOpenAIStreamRectifierStatsWindowMaxSamples = 300
)

type OpenAIStreamRectifierStatsMemoryOptions struct {
	WindowDuration   time.Duration
	WindowMaxSamples int
	Now              func() time.Time
}

type MemoryOpenAIStreamRectifierStatsRecorder struct {
	mu               sync.RWMutex
	windowDuration   time.Duration
	windowMaxSamples int
	now              func() time.Time
	samples          map[openAIStreamRectifierStatsKey][]OpenAIStreamRectifierStatsSample
}

type openAIStreamRectifierStatsKey struct {
	platform string
	endpoint string
	model    string
	phase    string
}

func NewMemoryOpenAIStreamRectifierStatsRecorder(options OpenAIStreamRectifierStatsMemoryOptions) *MemoryOpenAIStreamRectifierStatsRecorder {
	windowDuration := options.WindowDuration
	if windowDuration <= 0 {
		windowDuration = defaultOpenAIStreamRectifierStatsWindowDuration
	}
	windowMaxSamples := options.WindowMaxSamples
	if windowMaxSamples <= 0 {
		windowMaxSamples = defaultOpenAIStreamRectifierStatsWindowMaxSamples
	}
	now := options.Now
	if now == nil {
		now = time.Now
	}
	return &MemoryOpenAIStreamRectifierStatsRecorder{
		windowDuration:   windowDuration,
		windowMaxSamples: windowMaxSamples,
		now:              now,
		samples:          make(map[openAIStreamRectifierStatsKey][]OpenAIStreamRectifierStatsSample),
	}
}

func (r *MemoryOpenAIStreamRectifierStatsRecorder) UpdateOptions(options OpenAIStreamRectifierStatsMemoryOptions) {
	if r == nil {
		return
	}
	windowDuration := options.WindowDuration
	if windowDuration <= 0 {
		windowDuration = defaultOpenAIStreamRectifierStatsWindowDuration
	}
	windowMaxSamples := options.WindowMaxSamples
	if windowMaxSamples <= 0 {
		windowMaxSamples = defaultOpenAIStreamRectifierStatsWindowMaxSamples
	}
	r.mu.Lock()
	r.windowDuration = windowDuration
	r.windowMaxSamples = windowMaxSamples
	r.mu.Unlock()
}

func (r *MemoryOpenAIStreamRectifierStatsRecorder) RecordOpenAIStreamRectifierSample(ctx context.Context, sample OpenAIStreamRectifierStatsSample) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if sample.At.IsZero() {
		sample.At = r.now()
	}
	keys := dedupeOpenAIStreamRectifierStatsKeys([]openAIStreamRectifierStatsKey{
		openAIStreamRectifierStatsKeyFromScope(sample.Scope, sample.Phase),
		openAIStreamRectifierStatsKeyFromScope(OpenAIStreamRectifierGlobalStatsScope(), sample.Phase),
	})
	if IsOpenAIStreamRectifierGlobalStatsScope(sample.Scope) {
		keys = []openAIStreamRectifierStatsKey{openAIStreamRectifierStatsKeyFromScope(OpenAIStreamRectifierGlobalStatsScope(), sample.Phase)}
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	cutoff := r.now().Add(-r.windowDuration)
	for _, key := range keys {
		kept := append(append([]OpenAIStreamRectifierStatsSample(nil), r.samples[key]...), sample)
		r.samples[key] = trimOpenAIStreamRectifierStatsSamples(kept, cutoff, r.windowMaxSamples)
	}
	return nil
}

func (r *MemoryOpenAIStreamRectifierStatsRecorder) SnapshotOpenAIStreamRectifierStats(ctx context.Context, scope OpenAIStreamRectifierStatsScope) (OpenAIStreamRectifierStatsSnapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return OpenAIStreamRectifierStatsSnapshot{}, err
	}
	cutoff := r.now().Add(-r.windowDuration)
	responseHeaderKey := openAIStreamRectifierStatsKeyFromScope(scope, OpenAIStreamRectifierPhaseResponseHeader)
	firstTokenKey := openAIStreamRectifierStatsKeyFromScope(scope, OpenAIStreamRectifierPhaseFirstToken)

	r.mu.Lock()
	responseHeaderSamples := trimOpenAIStreamRectifierStatsSamples(r.samples[responseHeaderKey], cutoff, r.windowMaxSamples)
	firstTokenSamples := trimOpenAIStreamRectifierStatsSamples(r.samples[firstTokenKey], cutoff, r.windowMaxSamples)
	r.samples[responseHeaderKey] = responseHeaderSamples
	r.samples[firstTokenKey] = firstTokenSamples
	r.mu.Unlock()

	normalizedScope := scope
	normalizedScope.Platform = responseHeaderKey.platform
	normalizedScope.Model = responseHeaderKey.model
	snapshot := OpenAIStreamRectifierStatsSnapshot{
		Scope:          normalizedScope,
		ResponseHeader: buildOpenAIStreamRectifierPhaseMetrics(responseHeaderSamples),
		FirstToken:     buildOpenAIStreamRectifierPhaseMetrics(firstTokenSamples),
	}
	snapshot.Request = buildOpenAIStreamRectifierRequestMetrics(responseHeaderSamples, firstTokenSamples)
	return snapshot, nil
}

func openAIStreamRectifierStatsKeyFromScope(scope OpenAIStreamRectifierStatsScope, phase string) openAIStreamRectifierStatsKey {
	platform := strings.TrimSpace(scope.Platform)
	if platform == "" {
		platform = PlatformOpenAI
	}
	return openAIStreamRectifierStatsKey{
		platform: platform,
		model:    NormalizeOpenAIStreamRectifierModel(scope.Model),
		phase:    strings.TrimSpace(phase),
	}
}

func dedupeOpenAIStreamRectifierStatsKeys(keys []openAIStreamRectifierStatsKey) []openAIStreamRectifierStatsKey {
	seen := make(map[openAIStreamRectifierStatsKey]struct{}, len(keys))
	result := make([]openAIStreamRectifierStatsKey, 0, len(keys))
	for _, key := range keys {
		if strings.TrimSpace(key.phase) == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, key)
	}
	return result
}

func (r *MemoryOpenAIStreamRectifierStatsRecorder) ListOpenAIStreamRectifierModelStatsScopes(ctx context.Context, filter OpenAIStreamRectifierModelStatsFilter) ([]OpenAIStreamRectifierStatsScope, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	wanted := make(map[string]struct{}, len(filter.Models))
	for _, model := range filter.Models {
		wanted[NormalizeOpenAIStreamRectifierModel(model)] = struct{}{}
	}
	cutoff := r.now().Add(-r.windowDuration)
	type modelEntry struct {
		scope OpenAIStreamRectifierStatsScope
		last  time.Time
	}
	entries := make(map[string]modelEntry)
	r.mu.Lock()
	for key, samples := range r.samples {
		if strings.TrimSpace(key.phase) == "" || key.model == "" || key.model == "all" {
			continue
		}
		if len(wanted) > 0 {
			if _, ok := wanted[key.model]; !ok {
				continue
			}
		}
		trimmed := trimOpenAIStreamRectifierStatsSamples(samples, cutoff, r.windowMaxSamples)
		r.samples[key] = trimmed
		if len(trimmed) == 0 {
			continue
		}
		last := trimmed[len(trimmed)-1].At
		entry := entries[key.model]
		if entry.scope.Model == "" || last.After(entry.last) {
			entry = modelEntry{scope: OpenAIStreamRectifierStatsScope{Platform: key.platform, Model: key.model}, last: last}
		}
		entries[key.model] = entry
	}
	r.mu.Unlock()

	ordered := make([]modelEntry, 0, len(entries))
	for _, entry := range entries {
		ordered = append(ordered, entry)
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		if !ordered[i].last.Equal(ordered[j].last) {
			return ordered[i].last.After(ordered[j].last)
		}
		return ordered[i].scope.Model < ordered[j].scope.Model
	})
	if len(ordered) > limit {
		ordered = ordered[:limit]
	}
	result := make([]OpenAIStreamRectifierStatsScope, 0, len(ordered))
	for _, entry := range ordered {
		result = append(result, entry.scope)
	}
	return result, nil
}

func trimOpenAIStreamRectifierStatsSamples(samples []OpenAIStreamRectifierStatsSample, cutoff time.Time, maxSamples int) []OpenAIStreamRectifierStatsSample {
	if len(samples) == 0 || maxSamples <= 0 {
		return nil
	}
	trimmed := make([]OpenAIStreamRectifierStatsSample, 0, len(samples))
	for _, sample := range samples {
		if sample.At.Before(cutoff) {
			continue
		}
		trimmed = append(trimmed, sample)
	}
	sort.SliceStable(trimmed, func(i, j int) bool { return trimmed[i].At.Before(trimmed[j].At) })
	if len(trimmed) > maxSamples {
		trimmed = trimmed[len(trimmed)-maxSamples:]
	}
	return trimmed
}

func buildOpenAIStreamRectifierPhaseMetrics(samples []OpenAIStreamRectifierStatsSample) OpenAIStreamRectifierPhaseMetrics {
	metrics := OpenAIStreamRectifierPhaseMetrics{SampleCount: int64(len(samples))}
	latencies := make([]time.Duration, 0, len(samples))
	var latencyTotal time.Duration
	var retryCount int64
	for _, sample := range samples {
		switch sample.Outcome {
		case OpenAIStreamRectifierOutcomeSuccess:
			metrics.SuccessCount++
			if sample.ObservedLatency > 0 {
				latencies = append(latencies, sample.ObservedLatency)
				latencyTotal += sample.ObservedLatency
			}
		case OpenAIStreamRectifierOutcomeRetrySucceeded:
			metrics.SuccessCount++
			metrics.RetrySucceededCount++
			if sample.ObservedLatency > 0 {
				latencies = append(latencies, sample.ObservedLatency)
				latencyTotal += sample.ObservedLatency
			}
		case OpenAIStreamRectifierOutcomeTimeout:
			metrics.TimeoutCount++
		case OpenAIStreamRectifierOutcomeFailure:
			metrics.FailureCount++
		case OpenAIStreamRectifierOutcomeExhausted:
			metrics.ExhaustedCount++
		}
		if sample.RetryCount > 0 || sample.Outcome == OpenAIStreamRectifierOutcomeRetrySucceeded {
			retryCount++
		}
		if sample.Exhausted && sample.Outcome != OpenAIStreamRectifierOutcomeExhausted {
			metrics.ExhaustedCount++
		}
	}
	if metrics.SampleCount > 0 {
		metrics.TimeoutRate = float64(metrics.TimeoutCount) / float64(metrics.SampleCount)
		metrics.RetryRate = float64(retryCount) / float64(metrics.SampleCount)
	}
	if retryCount > 0 {
		metrics.RetrySuccessRate = float64(metrics.RetrySucceededCount) / float64(retryCount)
	}
	if len(latencies) > 0 {
		sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
		metrics.SuccessLatencies = append([]time.Duration(nil), latencies...)
		metrics.P50 = percentileOpenAIStreamRectifierLatency(latencies, 0.50)
		metrics.P90 = percentileOpenAIStreamRectifierLatency(latencies, 0.90)
		metrics.P95 = percentileOpenAIStreamRectifierLatency(latencies, 0.95)
		metrics.Avg = latencyTotal / time.Duration(len(latencies))
	}
	return metrics
}

func percentileOpenAIStreamRectifierLatency(values []time.Duration, percentile float64) time.Duration {
	if len(values) == 0 {
		return 0
	}
	index := int(math.Ceil(percentile*float64(len(values)))) - 1
	if index < 0 {
		index = 0
	}
	if index >= len(values) {
		index = len(values) - 1
	}
	return values[index]
}

func buildOpenAIStreamRectifierRequestMetrics(groups ...[]OpenAIStreamRectifierStatsSample) OpenAIStreamRectifierRequestMetrics {
	type requestAggregate struct {
		retried        bool
		retrySucceeded bool
		exhausted      bool
		upstreamError  bool
	}

	requests := make(map[string]requestAggregate)
	eventIndex := 0
	for _, samples := range groups {
		for _, sample := range samples {
			key := strings.TrimSpace(sample.RequestID)
			if key == "" {
				eventIndex++
				key = "event:" + sample.Phase + ":" + strconv.Itoa(eventIndex)
			}
			agg := requests[key]
			if sample.RetryCount > 0 || sample.Outcome == OpenAIStreamRectifierOutcomeRetrySucceeded {
				agg.retried = true
			}
			if sample.Outcome == OpenAIStreamRectifierOutcomeRetrySucceeded {
				agg.retrySucceeded = true
			}
			if sample.Exhausted || sample.Outcome == OpenAIStreamRectifierOutcomeExhausted {
				agg.exhausted = true
			}
			if sample.UpstreamStatusCode >= 500 || (sample.Outcome == OpenAIStreamRectifierOutcomeFailure && sample.UpstreamStatusCode == 0) {
				agg.upstreamError = true
			}
			requests[key] = agg
		}
	}

	var total, retryCount, retrySucceededCount, exhaustedCount, upstreamErrorCount int64
	for _, agg := range requests {
		total++
		if agg.retried {
			retryCount++
		}
		if agg.retrySucceeded {
			retrySucceededCount++
		}
		if agg.exhausted {
			exhaustedCount++
		}
		if agg.upstreamError {
			upstreamErrorCount++
		}
	}
	if total == 0 {
		return OpenAIStreamRectifierRequestMetrics{}
	}
	metrics := OpenAIStreamRectifierRequestMetrics{
		RequestCount:      total,
		RetryCount:        retryCount,
		RetryRate:         float64(retryCount) / float64(total),
		ExhaustedRate:     float64(exhaustedCount) / float64(total),
		UpstreamErrorRate: float64(upstreamErrorCount) / float64(total),
	}
	if retryCount > 0 {
		metrics.RetrySuccessRate = float64(retrySucceededCount) / float64(retryCount)
	}
	return metrics
}
