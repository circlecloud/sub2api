// Adapted from narrafork-unified-gateway internal/antigravity/agcore/upstream_error.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.
// Only the independent IDE protocol dependency closure is retained.

package antigravityide

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

var (
	ErrInvalidUpstreamResponse = errors.New("invalid antigravity upstream response")
	ErrMissingTerminal         = errors.New("antigravity response ended without a terminal signal")
	ErrEmptyUpstreamResponse   = errors.New("antigravity response contains no content or completion")
	ErrUnsupportedResponsePart = errors.New("unsupported antigravity response content")
	ErrMissingGeneratedImage   = errors.New("antigravity image generation completed without an image")
)

// UpstreamError preserves Google RPC error classification without retaining the
// response body, prompt, or free-form message. Error deliberately prints ONLY
// the numeric HTTP code: even an ErrorInfo.reason is untrusted upstream text.
// RetryDelay comes from google.rpc.RetryInfo; quota fields come from ErrorInfo.
type UpstreamError struct {
	StatusCode      int
	Status          string
	Reason          string
	Domain          string
	RetryDelay      time.Duration
	QuotaResetDelay time.Duration
	QuotaResetTime  time.Time
	RetryAfterTime  time.Time // optional HTTP Retry-After, independent of RPC hints
	// RegionRestricted is derived before discarding the free-form message. It
	// retains only a classification, never the response body or user content.
	RegionRestricted bool

	// Validation carries the account-verification affordance from a 403
	// ErrorInfo.metadata. It is the one exception to "keep no free-form upstream
	// text", and a deliberately narrow one: an unverified Google account is only
	// recoverable by a human opening a specific one-time URL that exists nowhere
	// but in this response. Dropping it — which is what happened before — leaves
	// the operator with HTTP 403 and no way to act.
	//
	// It stays nil for every other failure, so the no-body invariant is unchanged
	// for quota, region and malformed-request errors. Error() never prints it.
	Validation *ValidationRequirement

	// Appeal carries the ban-appeal affordance of a TOS_VIOLATION refusal. It is
	// deliberately separate from Validation: an appeal form (forms.gle) is not a
	// verification link and is checked against its own allowlist.
	Appeal *AppealRequirement
}

// ValidationRequirement holds only the bounded, allow-listed fields needed to
// render a "verify your account" prompt. The URL is validated against a Google
// host allowlist by ParseUpstreamError before it is ever stored, because it is
// upstream-controlled text that the admin UI turns into a clickable link.
type ValidationRequirement struct {
	// URL is empty when the upstream sent no link, or sent one that failed the
	// allowlist. Callers must treat empty as "no link to offer", never as a
	// reason to fall back to scraping text.
	URL string
	// LinkText / Message / LearnMoreURL are optional presentation strings that
	// accompany the URL upstream. Each is bounded and sanitized; they are hints
	// for the UI, never inputs to classification.
	LinkText     string
	Message      string
	LearnMoreURL string
}

// ObserveRetryAfter records only a bounded reset instant, never response headers.
// Both delta-seconds and HTTP dates are accepted; malformed hints are ignored.
func (e *UpstreamError) ObserveRetryAfter(value string, now time.Time) {
	value = strings.TrimSpace(value)
	if e == nil || len(value) == 0 || len(value) > 128 {
		return
	}
	const maximum = 24 * time.Hour
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		if seconds <= 0 {
			return
		}
		if seconds > int64(maximum/time.Second) {
			seconds = int64(maximum / time.Second)
		}
		e.RetryAfterTime = now.Add(time.Duration(seconds) * time.Second)
		return
	}
	if at, err := http.ParseTime(value); err == nil && at.After(now) {
		if at.After(now.Add(maximum)) {
			at = now.Add(maximum)
		}
		e.RetryAfterTime = at
	}
}

func (e *UpstreamError) Error() string {
	return fmt.Sprintf("antigravity upstream error (HTTP %d)", e.StatusCode)
}

// ToolCallGenerationError reports a model-side tool-call generation terminal.
// It is intentionally unrelated to UpstreamError: these finish reasons are not
// evidence of an HTTP or RPC failure. Free-form reasons are never rendered.
type ToolCallGenerationError struct {
	Reason string
}

func (e *ToolCallGenerationError) Error() string {
	if e == nil {
		return "antigravity model tool call generation failed"
	}
	switch e.Reason {
	case "MALFORMED_FUNCTION_CALL":
		return "antigravity model tool call generation failed (MALFORMED_FUNCTION_CALL): the generated function call was malformed"
	case "UNEXPECTED_TOOL_CALL":
		return "antigravity model tool call generation failed (UNEXPECTED_TOOL_CALL): the model generated an unexpected tool call"
	case "TOO_MANY_TOOL_CALLS":
		return "antigravity model tool call generation failed (TOO_MANY_TOOL_CALLS): the model generated too many tool calls"
	default:
		return "antigravity model tool call generation failed"
	}
}

// DiagnosticReason returns a bounded machine-readable classification. Unknown
// input is deliberately collapsed instead of echoing untrusted upstream text.
func (e *ToolCallGenerationError) DiagnosticReason() string {
	if e == nil {
		return "tool_call_generation_failed"
	}
	switch e.Reason {
	case "MALFORMED_FUNCTION_CALL":
		return "malformed_function_call"
	case "UNEXPECTED_TOOL_CALL":
		return "unexpected_tool_call"
	case "TOO_MANY_TOOL_CALLS":
		return "too_many_tool_calls"
	default:
		return "tool_call_generation_failed"
	}
}

// ParseUpstreamError is also usable for non-2xx HTTP bodies. Malformed/non-JSON
// bodies return a generic typed error, never the potentially sensitive body.
func ParseUpstreamError(statusCode int, body []byte) *UpstreamError {
	fallback := &UpstreamError{StatusCode: statusCode}
	if fallback.StatusCode < 400 || fallback.StatusCode > 599 {
		fallback.StatusCode = http.StatusBadGateway
	}
	obj, err := decodeResponseJSONObject(body)
	if err != nil {
		return fallback
	}
	if inner, ok := obj["error"].(map[string]any); ok {
		obj = inner
	}
	parsed, err := parseGoogleRPCError(obj, statusCode)
	if err != nil {
		return fallback
	}
	return parsed
}

func parseGoogleRPCError(obj map[string]any, httpStatus int) (*UpstreamError, error) {
	e := &UpstreamError{StatusCode: httpStatus}
	code, err := responseInt(obj, "code")
	if err != nil {
		return nil, err
	}
	if e.Status, err = responseString(obj, "status"); err != nil {
		return nil, err
	}
	if e.Reason, err = responseString(obj, "reason"); err != nil {
		return nil, err
	}

	if e.StatusCode < 400 || e.StatusCode > 599 {
		e.StatusCode = code
		if code < 400 || code > 599 {
			e.StatusCode = googleRPCStatusCode(e.Status, code)
		}
	}
	details, err := responseArray(obj, "details")
	if err != nil {
		return nil, err
	}
	for _, value := range details {
		detail, ok := value.(map[string]any)
		if !ok {
			return nil, ErrInvalidUpstreamResponse
		}
		typ, err := responseString(detail, "@type")
		if err != nil {
			return nil, err
		}
		switch typ {
		case "type.googleapis.com/google.rpc.RetryInfo":
			if delay, exists := detail["retryDelay"]; exists {
				var ok bool
				e.RetryDelay, ok = googleRPCDuration(delay)
				if !ok {
					return nil, ErrInvalidUpstreamResponse
				}
			}
		case "type.googleapis.com/google.rpc.ErrorInfo":
			if reason, err := responseString(detail, "reason"); err != nil {
				return nil, err
			} else if reason != "" {
				e.Reason = reason
			}
			if e.Domain, err = responseString(detail, "domain"); err != nil {
				return nil, err
			}
			if raw, exists := detail["metadata"]; exists {
				metadata, ok := raw.(map[string]any)
				if !ok {
					return nil, ErrInvalidUpstreamResponse
				}
				if reset, exists := metadata["quotaResetDelay"]; exists {
					e.QuotaResetDelay, ok = googleRPCDuration(reset)
					if !ok {
						return nil, ErrInvalidUpstreamResponse
					}
				}
				if timestamp, exists := metadata["quotaResetTimeStamp"]; exists {
					s, ok := timestamp.(string)
					if !ok {
						return nil, ErrInvalidUpstreamResponse
					}

					e.QuotaResetTime, _ = time.Parse(time.RFC3339Nano, s)
				}

				if requirement := validationRequirementFromMetadata(metadata, IsValidationRequiredReason(e.Reason)); requirement != nil {
					e.Validation = requirement
				}
				e.Appeal = appealRequirementFromMetadata(metadata)
			}
		}
	}
	if e.Reason == "" {
		e.Reason = e.Status
	}
	message, _ := obj["message"].(string)
	e.RegionRestricted = isRegionRestriction(e.StatusCode, e.Reason, message)
	return e, nil
}

// Regional access is an upstream routing constraint, not invalid client input.
// FAILED_PRECONDITION/INVALID_ARGUMENT alone are deliberately insufficient: they
// also describe permanently malformed requests. Older Google RPC responses only
// carry the fixed location message, so classify it here before it is discarded;
// never infer this from Error(), which intentionally hides all 400 details.
func isRegionRestriction(status int, reason, message string) bool {
	if status != http.StatusBadRequest {
		return false
	}
	switch strings.ToUpper(strings.TrimSpace(reason)) {
	case "USER_LOCATION_NOT_SUPPORTED", "LOCATION_NOT_SUPPORTED", "REGION_NOT_SUPPORTED":
		return true
	}
	message = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(message)), ".")
	return message == "user location is not supported for the api use" ||
		message == "user location is not supported"
}

func googleRPCStatusCode(status string, code int) int {
	switch status {
	case "INVALID_ARGUMENT", "FAILED_PRECONDITION", "OUT_OF_RANGE":
		return http.StatusBadRequest
	case "UNAUTHENTICATED":
		return http.StatusUnauthorized
	case "PERMISSION_DENIED":
		return http.StatusForbidden
	case "NOT_FOUND":
		return http.StatusNotFound
	case "RESOURCE_EXHAUSTED":
		return http.StatusTooManyRequests
	case "DEADLINE_EXCEEDED":
		return http.StatusGatewayTimeout
	case "UNAVAILABLE":
		return http.StatusServiceUnavailable
	}
	switch code {
	case 3, 9, 11:
		return http.StatusBadRequest
	case 16:
		return http.StatusUnauthorized
	case 7:
		return http.StatusForbidden
	case 5:
		return http.StatusNotFound
	case 8:
		return http.StatusTooManyRequests
	case 4:
		return http.StatusGatewayTimeout
	case 14:
		return http.StatusServiceUnavailable
	default:
		return http.StatusBadGateway
	}
}

func googleRPCDuration(value any) (time.Duration, bool) {
	if s, ok := value.(string); ok {
		d, err := time.ParseDuration(s)
		return d, err == nil && d >= 0
	}
	obj, ok := value.(map[string]any)
	if !ok {
		return 0, false
	}
	seconds := "0"
	if v, exists := obj["seconds"]; exists {
		seconds = fmt.Sprint(v)
	}
	secs, err := strconv.ParseInt(seconds, 10, 64)
	if err != nil || secs < 0 || secs > int64((1<<63-1)/time.Second) {
		return 0, false
	}
	nanos, err := responseInt(obj, "nanos")
	if err != nil || nanos < 0 || nanos >= int(time.Second) {
		return 0, false
	}
	d, err := time.ParseDuration(strings.TrimSpace(seconds) + "s")
	if err != nil || d > time.Duration(1<<63-1)-time.Duration(nanos) {
		return 0, false
	}
	return d + time.Duration(nanos), true
}
