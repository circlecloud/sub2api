package service

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestMemoryOpenAIStreamRectifierStatsRecorderAcceptsNilContext(t *testing.T) {
	now := time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC)
	recorder := NewMemoryOpenAIStreamRectifierStatsRecorder(OpenAIStreamRectifierStatsMemoryOptions{WindowDuration: time.Minute, WindowMaxSamples: 10, Now: func() time.Time { return now }})
	scope := OpenAIStreamRectifierStatsScope{Platform: "openai", Endpoint: "/v1/responses", Model: "gpt-4.1"}

	require.NotPanics(t, func() {
		require.NoError(t, recorder.RecordOpenAIStreamRectifierSample(nil, OpenAIStreamRectifierStatsSample{At: now, Scope: scope, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeSuccess, ObservedLatency: time.Second}))
	})
	require.NotPanics(t, func() {
		snapshot, err := recorder.SnapshotOpenAIStreamRectifierStats(nil, scope)
		require.NoError(t, err)
		require.Equal(t, int64(1), snapshot.FirstToken.SuccessCount)
	})
}

func TestOpenAIStreamRectifierAdaptiveHasEnoughSamplesIgnoresFirstByte(t *testing.T) {
	settings := NormalizeOpenAIStreamRectifierAdaptiveSettings(OpenAIStreamRectifierAdaptiveSettings{MinSamples: 2, MinSuccessSamples: 2})
	snapshot := OpenAIStreamRectifierStatsSnapshot{
		ResponseHeader: OpenAIStreamRectifierPhaseMetrics{SampleCount: 2, SuccessCount: 2},
		FirstToken:     OpenAIStreamRectifierPhaseMetrics{SampleCount: 2, SuccessCount: 2},
	}

	require.True(t, openAIStreamRectifierAdaptiveHasEnoughSamples(snapshot, settings))
}

func TestOpenAIStreamRectifierStatsLatencyExcludesUnsuccessfulOutcomes(t *testing.T) {
	now := time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC)
	recorder := NewMemoryOpenAIStreamRectifierStatsRecorder(OpenAIStreamRectifierStatsMemoryOptions{
		WindowDuration:   time.Minute,
		WindowMaxSamples: 10,
		Now:              func() time.Time { return now },
	})
	scope := OpenAIStreamRectifierStatsScope{Platform: "openai", Endpoint: "/v1/chat/completions", Model: "gpt-4.1"}

	recordSamples(t, recorder,
		OpenAIStreamRectifierStatsSample{At: now, Scope: scope, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeSuccess, ObservedLatency: 100 * time.Millisecond},
		OpenAIStreamRectifierStatsSample{At: now, Scope: scope, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeRetrySucceeded, ObservedLatency: 300 * time.Millisecond, RetryCount: 1},
		OpenAIStreamRectifierStatsSample{At: now, Scope: scope, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeTimeout, ObservedLatency: time.Second},
		OpenAIStreamRectifierStatsSample{At: now, Scope: scope, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeFailure, ObservedLatency: 2 * time.Second},
		OpenAIStreamRectifierStatsSample{At: now, Scope: scope, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeExhausted, ObservedLatency: 3 * time.Second, Exhausted: true},
	)

	snapshot, err := recorder.SnapshotOpenAIStreamRectifierStats(context.Background(), scope)
	require.NoError(t, err)
	metrics := snapshot.FirstToken
	require.Equal(t, int64(5), metrics.SampleCount)
	require.Equal(t, int64(2), metrics.SuccessCount)
	require.Equal(t, int64(1), metrics.RetrySucceededCount)
	require.Equal(t, int64(1), metrics.TimeoutCount)
	require.Equal(t, int64(1), metrics.FailureCount)
	require.Equal(t, int64(1), metrics.ExhaustedCount)
	require.Equal(t, 100*time.Millisecond, metrics.P50)
	require.Equal(t, 300*time.Millisecond, metrics.P90)
	require.Equal(t, 300*time.Millisecond, metrics.P95)
	require.Equal(t, 200*time.Millisecond, metrics.Avg)
	require.InDelta(t, 0.2, metrics.TimeoutRate, 0.0001)
	require.InDelta(t, 0.2, snapshot.Request.RetryRate, 0.0001)
	require.InDelta(t, 1.0, snapshot.Request.RetrySuccessRate, 0.0001)
	require.InDelta(t, 0.2, snapshot.Request.ExhaustedRate, 0.0001)
}

func TestOpenAIStreamRectifierStatsPhaseRetryMetricsAreIsolated(t *testing.T) {
	now := time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC)
	recorder := NewMemoryOpenAIStreamRectifierStatsRecorder(OpenAIStreamRectifierStatsMemoryOptions{WindowDuration: time.Minute, WindowMaxSamples: 10, Now: func() time.Time { return now }})
	scope := OpenAIStreamRectifierStatsScope{Platform: "openai", Endpoint: "/v1/responses", Model: "gpt-4.1"}

	recordSamples(t, recorder,
		OpenAIStreamRectifierStatsSample{At: now, Scope: scope, RequestID: "header-ok", Phase: OpenAIStreamRectifierPhaseResponseHeader, Outcome: OpenAIStreamRectifierOutcomeSuccess, ObservedLatency: 100 * time.Millisecond},
		OpenAIStreamRectifierStatsSample{At: now, Scope: scope, RequestID: "header-retry", Phase: OpenAIStreamRectifierPhaseResponseHeader, Outcome: OpenAIStreamRectifierOutcomeRetrySucceeded, ObservedLatency: 200 * time.Millisecond, RetryCount: 1},
		OpenAIStreamRectifierStatsSample{At: now, Scope: scope, RequestID: "token-retry", Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeRetrySucceeded, ObservedLatency: 300 * time.Millisecond, RetryCount: 1},
		OpenAIStreamRectifierStatsSample{At: now, Scope: scope, RequestID: "token-exhausted", Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeExhausted, Exhausted: true, RetryCount: 2},
	)

	snapshot, err := recorder.SnapshotOpenAIStreamRectifierStats(context.Background(), scope)
	require.NoError(t, err)
	require.InDelta(t, 0.5, snapshot.ResponseHeader.RetryRate, 0.0001)
	require.InDelta(t, 1.0, snapshot.ResponseHeader.RetrySuccessRate, 0.0001)
	require.InDelta(t, 1.0, snapshot.FirstToken.RetryRate, 0.0001)
	require.InDelta(t, 0.5, snapshot.FirstToken.RetrySuccessRate, 0.0001)
}

func TestOpenAIStreamRectifierStatsPhaseIsolation(t *testing.T) {
	now := time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC)
	recorder := NewMemoryOpenAIStreamRectifierStatsRecorder(OpenAIStreamRectifierStatsMemoryOptions{WindowDuration: time.Minute, WindowMaxSamples: 10, Now: func() time.Time { return now }})
	scope := OpenAIStreamRectifierStatsScope{Platform: "openai", Endpoint: "/v1/responses", Model: "gpt-4.1"}

	recordSamples(t, recorder,
		OpenAIStreamRectifierStatsSample{At: now, Scope: scope, Phase: OpenAIStreamRectifierPhaseResponseHeader, Outcome: OpenAIStreamRectifierOutcomeTimeout, Timeout: 8 * time.Second},
		OpenAIStreamRectifierStatsSample{At: now, Scope: scope, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeSuccess, ObservedLatency: 120 * time.Millisecond},
	)

	snapshot, err := recorder.SnapshotOpenAIStreamRectifierStats(context.Background(), scope)
	require.NoError(t, err)
	require.Equal(t, int64(1), snapshot.ResponseHeader.SampleCount)
	require.Equal(t, int64(1), snapshot.ResponseHeader.TimeoutCount)
	require.Zero(t, snapshot.ResponseHeader.SuccessCount)
	require.Equal(t, int64(1), snapshot.FirstToken.SampleCount)
	require.Equal(t, int64(1), snapshot.FirstToken.SuccessCount)
	require.Zero(t, snapshot.FirstToken.TimeoutCount)
}

func TestOpenAIStreamRectifierStatsWritesGlobalAggregateScope(t *testing.T) {
	now := time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC)
	recorder := NewMemoryOpenAIStreamRectifierStatsRecorder(OpenAIStreamRectifierStatsMemoryOptions{WindowDuration: time.Minute, WindowMaxSamples: 10, Now: func() time.Time { return now }})
	scope := OpenAIStreamRectifierStatsScope{Platform: "openai", Endpoint: "/v1/responses", Model: "gpt-4.1"}

	recordSamples(t, recorder,
		OpenAIStreamRectifierStatsSample{At: now, Scope: scope, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeSuccess, ObservedLatency: 100 * time.Millisecond},
	)

	snapshot, err := recorder.SnapshotOpenAIStreamRectifierStats(context.Background(), OpenAIStreamRectifierGlobalStatsScope())
	require.NoError(t, err)
	require.Equal(t, int64(1), snapshot.FirstToken.SampleCount)
	require.Equal(t, int64(1), snapshot.FirstToken.SuccessCount)
}

func TestOpenAIStreamRectifierStatsScopeIsolation(t *testing.T) {
	now := time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC)
	recorder := NewMemoryOpenAIStreamRectifierStatsRecorder(OpenAIStreamRectifierStatsMemoryOptions{WindowDuration: time.Minute, WindowMaxSamples: 10, Now: func() time.Time { return now }})
	scopeA := OpenAIStreamRectifierStatsScope{Platform: "openai", Endpoint: "/v1/responses", Model: "gpt-4.1"}
	scopeB := OpenAIStreamRectifierStatsScope{Platform: "openai", Endpoint: "/v1/chat/completions", Model: "gpt-4.1"}
	scopeC := OpenAIStreamRectifierStatsScope{Platform: "openai", Endpoint: "/v1/responses", Model: "gpt-4o"}

	recordSamples(t, recorder,
		OpenAIStreamRectifierStatsSample{At: now, Scope: scopeA, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeSuccess, ObservedLatency: 100 * time.Millisecond},
		OpenAIStreamRectifierStatsSample{At: now, Scope: scopeB, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeTimeout},
		OpenAIStreamRectifierStatsSample{At: now, Scope: scopeC, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeFailure},
	)

	snapshot, err := recorder.SnapshotOpenAIStreamRectifierStats(context.Background(), scopeA)
	require.NoError(t, err)
	require.Equal(t, int64(2), snapshot.FirstToken.SampleCount)
	require.Equal(t, int64(1), snapshot.FirstToken.SuccessCount)
	require.Equal(t, int64(1), snapshot.FirstToken.TimeoutCount)
	require.Zero(t, snapshot.FirstToken.FailureCount)
}

func TestOpenAIStreamRectifierStatsAccountIDDoesNotPartitionScope(t *testing.T) {
	now := time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC)
	recorder := NewMemoryOpenAIStreamRectifierStatsRecorder(OpenAIStreamRectifierStatsMemoryOptions{WindowDuration: time.Minute, WindowMaxSamples: 10, Now: func() time.Time { return now }})
	baseScope := OpenAIStreamRectifierStatsScope{Platform: "openai", Endpoint: "/v1/responses", Model: "gpt-4.1"}
	scopeA := baseScope
	scopeA.AccountID = "acct-a"
	scopeB := baseScope
	scopeB.AccountID = "acct-b"

	recordSamples(t, recorder,
		OpenAIStreamRectifierStatsSample{At: now, Scope: scopeA, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeSuccess, ObservedLatency: 100 * time.Millisecond},
		OpenAIStreamRectifierStatsSample{At: now, Scope: scopeB, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeTimeout},
	)

	snapshot, err := recorder.SnapshotOpenAIStreamRectifierStats(context.Background(), baseScope)
	require.NoError(t, err)
	require.Equal(t, int64(2), snapshot.FirstToken.SampleCount)
	require.Equal(t, int64(1), snapshot.FirstToken.SuccessCount)
	require.Equal(t, int64(1), snapshot.FirstToken.TimeoutCount)
}

func TestOpenAIStreamRectifierStatsMaxSamplesTrimsOldSamples(t *testing.T) {
	now := time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC)
	recorder := NewMemoryOpenAIStreamRectifierStatsRecorder(OpenAIStreamRectifierStatsMemoryOptions{WindowDuration: time.Minute, WindowMaxSamples: 2, Now: func() time.Time { return now }})
	scope := OpenAIStreamRectifierStatsScope{Platform: "openai", Endpoint: "/v1/responses", Model: "gpt-4.1"}

	recordSamples(t, recorder,
		OpenAIStreamRectifierStatsSample{At: now.Add(-3 * time.Second), Scope: scope, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeSuccess, ObservedLatency: 100 * time.Millisecond},
		OpenAIStreamRectifierStatsSample{At: now.Add(-2 * time.Second), Scope: scope, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeSuccess, ObservedLatency: 200 * time.Millisecond},
		OpenAIStreamRectifierStatsSample{At: now.Add(-1 * time.Second), Scope: scope, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeSuccess, ObservedLatency: 300 * time.Millisecond},
	)

	snapshot, err := recorder.SnapshotOpenAIStreamRectifierStats(context.Background(), scope)
	require.NoError(t, err)
	require.Equal(t, int64(2), snapshot.FirstToken.SampleCount)
	require.Equal(t, 200*time.Millisecond, snapshot.FirstToken.P50)
	require.Equal(t, 250*time.Millisecond, snapshot.FirstToken.Avg)
}

func TestOpenAIStreamRectifierStatsOutOfOrderSamplesTrimByTimestamp(t *testing.T) {
	now := time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC)
	recorder := NewMemoryOpenAIStreamRectifierStatsRecorder(OpenAIStreamRectifierStatsMemoryOptions{WindowDuration: 10 * time.Second, WindowMaxSamples: 2, Now: func() time.Time { return now }})
	scope := OpenAIStreamRectifierStatsScope{Platform: "openai", Endpoint: "/v1/responses", Model: "gpt-4.1"}

	recordSamples(t, recorder,
		OpenAIStreamRectifierStatsSample{At: now.Add(-2 * time.Second), Scope: scope, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeSuccess, ObservedLatency: 200 * time.Millisecond},
		OpenAIStreamRectifierStatsSample{At: now.Add(-1 * time.Second), Scope: scope, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeSuccess, ObservedLatency: 300 * time.Millisecond},
		OpenAIStreamRectifierStatsSample{At: now.Add(-11 * time.Second), Scope: scope, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeFailure},
		OpenAIStreamRectifierStatsSample{At: now.Add(-3 * time.Second), Scope: scope, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeSuccess, ObservedLatency: 100 * time.Millisecond},
	)

	snapshot, err := recorder.SnapshotOpenAIStreamRectifierStats(context.Background(), scope)
	require.NoError(t, err)
	require.Equal(t, int64(2), snapshot.FirstToken.SampleCount)
	require.Equal(t, int64(2), snapshot.FirstToken.SuccessCount)
	require.Zero(t, snapshot.FirstToken.FailureCount)
	require.Equal(t, 200*time.Millisecond, snapshot.FirstToken.P50)
	require.Equal(t, 250*time.Millisecond, snapshot.FirstToken.Avg)
}

func TestOpenAIStreamRectifierStatsWindowExcludesExpiredSamples(t *testing.T) {
	now := time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC)
	recorder := NewMemoryOpenAIStreamRectifierStatsRecorder(OpenAIStreamRectifierStatsMemoryOptions{WindowDuration: 10 * time.Second, WindowMaxSamples: 10, Now: func() time.Time { return now }})
	scope := OpenAIStreamRectifierStatsScope{Platform: "openai", Endpoint: "/v1/responses", Model: "gpt-4.1"}

	recordSamples(t, recorder,
		OpenAIStreamRectifierStatsSample{At: now.Add(-11 * time.Second), Scope: scope, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeFailure},
		OpenAIStreamRectifierStatsSample{At: now.Add(-9 * time.Second), Scope: scope, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeSuccess, ObservedLatency: 150 * time.Millisecond},
	)

	snapshot, err := recorder.SnapshotOpenAIStreamRectifierStats(context.Background(), scope)
	require.NoError(t, err)
	require.Equal(t, int64(1), snapshot.FirstToken.SampleCount)
	require.Equal(t, int64(1), snapshot.FirstToken.SuccessCount)
	require.Zero(t, snapshot.FirstToken.FailureCount)
}

func TestOpenAIStreamRectifierStatsRetrySucceededAffectsRequestMetrics(t *testing.T) {
	now := time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC)
	recorder := NewMemoryOpenAIStreamRectifierStatsRecorder(OpenAIStreamRectifierStatsMemoryOptions{WindowDuration: time.Minute, WindowMaxSamples: 10, Now: func() time.Time { return now }})
	scope := OpenAIStreamRectifierStatsScope{Platform: "openai", Endpoint: "/v1/responses", Model: "gpt-4.1"}

	recordSamples(t, recorder,
		OpenAIStreamRectifierStatsSample{At: now, Scope: scope, Phase: OpenAIStreamRectifierPhaseResponseHeader, Outcome: OpenAIStreamRectifierOutcomeSuccess, ObservedLatency: 50 * time.Millisecond},
		OpenAIStreamRectifierStatsSample{At: now, Scope: scope, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeRetrySucceeded, ObservedLatency: 250 * time.Millisecond, RetryCount: 2},
		OpenAIStreamRectifierStatsSample{At: now, Scope: scope, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeTimeout, RetryCount: 1},
		OpenAIStreamRectifierStatsSample{At: now, Scope: scope, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeFailure, UpstreamStatusCode: 502},
	)

	snapshot, err := recorder.SnapshotOpenAIStreamRectifierStats(context.Background(), scope)
	require.NoError(t, err)
	require.Equal(t, int64(1), snapshot.FirstToken.RetrySucceededCount)
	require.Equal(t, 250*time.Millisecond, snapshot.FirstToken.P50)
	require.InDelta(t, 0.5, snapshot.Request.RetryRate, 0.0001)
	require.InDelta(t, 0.5, snapshot.Request.RetrySuccessRate, 0.0001)
	require.InDelta(t, 0.25, snapshot.Request.UpstreamErrorRate, 0.0001)
}

func TestOpenAIStreamRectifierStatsRequestMetricsDeduplicateRequestID(t *testing.T) {
	now := time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC)
	recorder := NewMemoryOpenAIStreamRectifierStatsRecorder(OpenAIStreamRectifierStatsMemoryOptions{WindowDuration: time.Minute, WindowMaxSamples: 10, Now: func() time.Time { return now }})
	scope := OpenAIStreamRectifierStatsScope{Platform: "openai", Endpoint: "/v1/responses", Model: "gpt-4.1"}

	recordSamples(t, recorder,
		OpenAIStreamRectifierStatsSample{RequestID: "req-retry", At: now, Scope: scope, Phase: OpenAIStreamRectifierPhaseResponseHeader, Outcome: OpenAIStreamRectifierOutcomeSuccess, RetryCount: 1},
		OpenAIStreamRectifierStatsSample{RequestID: "req-retry", At: now, Scope: scope, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeRetrySucceeded, RetryCount: 1},
		OpenAIStreamRectifierStatsSample{RequestID: "req-exhausted", At: now, Scope: scope, Phase: OpenAIStreamRectifierPhaseResponseHeader, Outcome: OpenAIStreamRectifierOutcomeExhausted, Exhausted: true, RetryCount: 2},
		OpenAIStreamRectifierStatsSample{RequestID: "req-exhausted", At: now, Scope: scope, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeFailure, Exhausted: true, RetryCount: 2, UpstreamStatusCode: 502},
	)

	snapshot, err := recorder.SnapshotOpenAIStreamRectifierStats(context.Background(), scope)
	require.NoError(t, err)
	require.InDelta(t, 1.0, snapshot.Request.RetryRate, 0.0001)
	require.InDelta(t, 0.5, snapshot.Request.RetrySuccessRate, 0.0001)
	require.InDelta(t, 0.5, snapshot.Request.ExhaustedRate, 0.0001)
	require.InDelta(t, 0.5, snapshot.Request.UpstreamErrorRate, 0.0001)
}

func TestOpenAIStreamRectifierStatsRequestMetricsFallbackToEventKeysWithoutRequestID(t *testing.T) {
	now := time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC)
	recorder := NewMemoryOpenAIStreamRectifierStatsRecorder(OpenAIStreamRectifierStatsMemoryOptions{WindowDuration: time.Minute, WindowMaxSamples: 10, Now: func() time.Time { return now }})
	scope := OpenAIStreamRectifierStatsScope{Platform: "openai", Endpoint: "/v1/responses", Model: "gpt-4.1"}

	recordSamples(t, recorder,
		OpenAIStreamRectifierStatsSample{At: now, Scope: scope, Phase: OpenAIStreamRectifierPhaseResponseHeader, Outcome: OpenAIStreamRectifierOutcomeSuccess, RetryCount: 1},
		OpenAIStreamRectifierStatsSample{At: now, Scope: scope, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeRetrySucceeded, RetryCount: 1},
		OpenAIStreamRectifierStatsSample{At: now, Scope: scope, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeFailure, UpstreamStatusCode: 0},
	)

	snapshot, err := recorder.SnapshotOpenAIStreamRectifierStats(context.Background(), scope)
	require.NoError(t, err)
	require.InDelta(t, 2.0/3.0, snapshot.Request.RetryRate, 0.0001)
	require.InDelta(t, 0.5, snapshot.Request.RetrySuccessRate, 0.0001)
	require.InDelta(t, 1.0/3.0, snapshot.Request.UpstreamErrorRate, 0.0001)
}

func TestOpenAIStreamRectifierStatsAggregatesSameModelAcrossEndpoints(t *testing.T) {
	now := time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC)
	recorder := NewMemoryOpenAIStreamRectifierStatsRecorder(OpenAIStreamRectifierStatsMemoryOptions{WindowDuration: time.Minute, WindowMaxSamples: 10, Now: func() time.Time { return now }})
	scopeResponses := OpenAIStreamRectifierStatsScope{Platform: "openai", Endpoint: "/v1/responses", Model: "gpt-5.5"}
	scopeChat := OpenAIStreamRectifierStatsScope{Platform: "openai", Endpoint: "/v1/chat/completions", Model: "gpt-5.5"}
	scopeMini := OpenAIStreamRectifierStatsScope{Platform: "openai", Endpoint: "/v1/responses", Model: "gpt-5.4-mini"}

	recordSamples(t, recorder,
		OpenAIStreamRectifierStatsSample{At: now, Scope: scopeResponses, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeSuccess, ObservedLatency: 100 * time.Millisecond},
		OpenAIStreamRectifierStatsSample{At: now, Scope: scopeChat, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeTimeout},
		OpenAIStreamRectifierStatsSample{At: now, Scope: scopeMini, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeFailure},
	)

	snapshot, err := recorder.SnapshotOpenAIStreamRectifierStats(context.Background(), OpenAIStreamRectifierStatsScope{Platform: "openai", Model: "gpt-5.5"})
	require.NoError(t, err)
	require.Equal(t, int64(2), snapshot.FirstToken.SampleCount)
	require.Equal(t, int64(1), snapshot.FirstToken.SuccessCount)
	require.Equal(t, int64(1), snapshot.FirstToken.TimeoutCount)
	require.Zero(t, snapshot.FirstToken.FailureCount)

	miniSnapshot, err := recorder.SnapshotOpenAIStreamRectifierStats(context.Background(), OpenAIStreamRectifierStatsScope{Platform: "openai", Model: "gpt-5.4-mini"})
	require.NoError(t, err)
	require.Equal(t, int64(1), miniSnapshot.FirstToken.SampleCount)
	require.Equal(t, int64(1), miniSnapshot.FirstToken.FailureCount)
}

func TestOpenAIStreamRectifierStatsListModels(t *testing.T) {
	now := time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC)
	recorder := NewMemoryOpenAIStreamRectifierStatsRecorder(OpenAIStreamRectifierStatsMemoryOptions{WindowDuration: time.Minute, WindowMaxSamples: 10, Now: func() time.Time { return now }})

	recordSamples(t, recorder,
		OpenAIStreamRectifierStatsSample{At: now.Add(-2 * time.Second), Scope: OpenAIStreamRectifierStatsScope{Platform: "openai", Endpoint: "/v1/responses", Model: "gpt-5.4-mini"}, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeSuccess, ObservedLatency: 100 * time.Millisecond},
		OpenAIStreamRectifierStatsSample{At: now.Add(-1 * time.Second), Scope: OpenAIStreamRectifierStatsScope{Platform: "openai", Endpoint: "/v1/chat/completions", Model: "gpt-5.5"}, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeSuccess, ObservedLatency: 200 * time.Millisecond},
		OpenAIStreamRectifierStatsSample{At: now, Scope: OpenAIStreamRectifierStatsScope{Platform: "openai", Endpoint: "/v1/messages", Model: "gpt-5.5"}, Phase: OpenAIStreamRectifierPhaseResponseHeader, Outcome: OpenAIStreamRectifierOutcomeSuccess, ObservedLatency: 50 * time.Millisecond},
	)

	scopes, err := recorder.ListOpenAIStreamRectifierModelStatsScopes(context.Background(), OpenAIStreamRectifierModelStatsFilter{Limit: 10})
	require.NoError(t, err)
	require.Len(t, scopes, 2)
	require.Equal(t, "gpt-5.5", scopes[0].Model)
	require.Equal(t, "gpt-5.4-mini", scopes[1].Model)

	filtered, err := recorder.ListOpenAIStreamRectifierModelStatsScopes(context.Background(), OpenAIStreamRectifierModelStatsFilter{Models: []string{"gpt-5.4-mini"}, Limit: 10})
	require.NoError(t, err)
	require.Len(t, filtered, 1)
	require.Equal(t, "gpt-5.4-mini", filtered[0].Model)
}

func TestOpenAIStreamRectifierStatsConcurrentRecord(t *testing.T) {
	now := time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC)
	recorder := NewMemoryOpenAIStreamRectifierStatsRecorder(OpenAIStreamRectifierStatsMemoryOptions{WindowDuration: time.Minute, WindowMaxSamples: 1000, Now: func() time.Time { return now }})
	scope := OpenAIStreamRectifierStatsScope{Platform: "openai", Endpoint: "/v1/responses", Model: "gpt-4.1"}

	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sample := OpenAIStreamRectifierStatsSample{At: now, Scope: scope, Phase: OpenAIStreamRectifierPhaseFirstToken, Outcome: OpenAIStreamRectifierOutcomeSuccess, ObservedLatency: time.Duration(i+1) * time.Millisecond}
			require.NoError(t, recorder.RecordOpenAIStreamRectifierSample(context.Background(), sample))
		}(i)
	}
	wg.Wait()

	snapshot, err := recorder.SnapshotOpenAIStreamRectifierStats(context.Background(), scope)
	require.NoError(t, err)
	require.Equal(t, int64(100), snapshot.FirstToken.SampleCount)
	require.Equal(t, int64(100), snapshot.FirstToken.SuccessCount)
}

func recordSamples(t *testing.T, recorder OpenAIStreamRectifierStatsRecorder, samples ...OpenAIStreamRectifierStatsSample) {
	t.Helper()
	for _, sample := range samples {
		require.NoError(t, recorder.RecordOpenAIStreamRectifierSample(context.Background(), sample))
	}
}
