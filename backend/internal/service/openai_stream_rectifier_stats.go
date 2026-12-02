package service

import (
	"context"
	"strings"
	"time"
)

const (
	OpenAIStreamRectifierPhaseResponseHeader = "response_header"
	OpenAIStreamRectifierPhaseFirstToken     = "first_token"
)

const (
	OpenAIStreamRectifierOutcomeSuccess        = "success"
	OpenAIStreamRectifierOutcomeTimeout        = "timeout"
	OpenAIStreamRectifierOutcomeFailure        = "failure"
	OpenAIStreamRectifierOutcomeRetrySucceeded = "retry_succeeded"
	OpenAIStreamRectifierOutcomeExhausted      = "exhausted"
)

type OpenAIStreamRectifierStatsScope struct {
	Platform  string
	Endpoint  string
	Model     string
	GroupID   string
	AccountID string
}

func NormalizeOpenAIStreamRectifierModel(model string) string {
	model = strings.TrimSpace(model)
	if model == "" {
		return "unknown"
	}
	return model
}

func OpenAIStreamRectifierGlobalStatsScope() OpenAIStreamRectifierStatsScope {
	return OpenAIStreamRectifierStatsScope{Platform: PlatformOpenAI, Endpoint: "all", Model: "all"}
}

func IsOpenAIStreamRectifierGlobalStatsScope(scope OpenAIStreamRectifierStatsScope) bool {
	global := OpenAIStreamRectifierGlobalStatsScope()
	return strings.TrimSpace(scope.Platform) == global.Platform && NormalizeOpenAIStreamRectifierModel(scope.Model) == global.Model && scope.GroupID == "" && scope.AccountID == ""
}

type OpenAIStreamRectifierStatsSample struct {
	At                time.Time
	Scope             OpenAIStreamRectifierStatsScope
	RequestID         string
	Phase             string
	Outcome           string
	Attempt           int
	HeaderAttempt     int
	FirstTokenAttempt int
	// Timeout is stored as a duration; API/DTO layers should convert it to milliseconds when needed.
	Timeout time.Duration
	// ObservedLatency is stored as a duration; API/DTO layers should convert it to milliseconds when needed.
	ObservedLatency    time.Duration
	RetryCount         int
	Exhausted          bool
	UpstreamStatusCode int
}

type OpenAIStreamRectifierPhaseMetrics struct {
	SampleCount         int64           `json:"sample_count"`
	SuccessCount        int64           `json:"success_count"`
	TimeoutCount        int64           `json:"timeout_count"`
	FailureCount        int64           `json:"failure_count"`
	RetrySucceededCount int64           `json:"retry_succeeded_count"`
	ExhaustedCount      int64           `json:"exhausted_count"`
	P50                 time.Duration   `json:"p50"`
	P90                 time.Duration   `json:"p90"`
	P95                 time.Duration   `json:"p95"`
	Avg                 time.Duration   `json:"avg"`
	TimeoutRate         float64         `json:"timeout_rate"`
	RetryRate           float64         `json:"retry_rate"`
	RetrySuccessRate    float64         `json:"retry_success_rate"`
	SuccessLatencies    []time.Duration `json:"-"`
}

// OpenAIStreamRectifierRequestMetrics is request-scoped when samples provide RequestID.
// Samples without RequestID are counted as distinct phase events for backward compatibility.
type OpenAIStreamRectifierRequestMetrics struct {
	RequestCount      int64   `json:"request_count"`
	RetryCount        int64   `json:"retry_count"`
	RetryRate         float64 `json:"retry_rate"`
	RetrySuccessRate  float64 `json:"retry_success_rate"`
	ExhaustedRate     float64 `json:"exhausted_rate"`
	UpstreamErrorRate float64 `json:"upstream_error_rate"`
}

type OpenAIStreamRectifierStatsSnapshot struct {
	Scope          OpenAIStreamRectifierStatsScope     `json:"scope"`
	ResponseHeader OpenAIStreamRectifierPhaseMetrics   `json:"response_header"`
	FirstToken     OpenAIStreamRectifierPhaseMetrics   `json:"first_token"`
	Request        OpenAIStreamRectifierRequestMetrics `json:"request"`
}

type OpenAIStreamRectifierStatsRecorder interface {
	RecordOpenAIStreamRectifierSample(ctx context.Context, sample OpenAIStreamRectifierStatsSample) error
}

type OpenAIStreamRectifierStatsReader interface {
	SnapshotOpenAIStreamRectifierStats(ctx context.Context, scope OpenAIStreamRectifierStatsScope) (OpenAIStreamRectifierStatsSnapshot, error)
}

type OpenAIStreamRectifierModelStatsFilter struct {
	Models []string
	Limit  int
}

type OpenAIStreamRectifierModelStatsLister interface {
	ListOpenAIStreamRectifierModelStatsScopes(ctx context.Context, filter OpenAIStreamRectifierModelStatsFilter) ([]OpenAIStreamRectifierStatsScope, error)
}

type OpenAIStreamRectifierStatsStore interface {
	OpenAIStreamRectifierStatsRecorder
	OpenAIStreamRectifierStatsReader
}
