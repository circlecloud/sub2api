package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

const statusClientClosedRequest = 499

const (
	gatewayQueueFullCode        = "gateway_queue_full"
	gatewayConcurrencyLimitCode = "gateway_concurrency_limit"
	keyConcurrencyLimitCode     = "key_concurrency_limit"
	keyRPMLimitCode             = "key_rpm_limit"
	keyAdmissionUnavailableCode = "key_admission_unavailable"
)

// Key errors are terminal request admission decisions, never account failures.
func keyAdmissionErrorCode(err error) string {
	switch {
	case errors.Is(err, service.ErrKeyConcurrencyLimit):
		return keyConcurrencyLimitCode
	case errors.Is(err, service.ErrKeyRPMLimit):
		return keyRPMLimitCode
	case errors.Is(err, service.ErrKeyAdmissionUnavailable):
		return keyAdmissionUnavailableCode
	default:
		return ""
	}
}

// Lease loss and normal cleanup cancel execution, not the live client request.
// Error/panic unwinding must still be able to finish its response after release;
// genuine client cancellation stays silent.
func generationClientCanceled(c *gin.Context) bool {
	if c.Request == nil || c.Request.Context().Err() == nil {
		return false
	}
	if value, ok := c.Get(gatewayGenerationAdmissionKey); ok {
		if state, ok := value.(*gatewayGenerationAdmission); ok && state.parent.Err() == nil && state.execution != nil && state.execution.Err() != nil {
			return false
		}
	}
	return true
}

func keyAdmissionContextError(c *gin.Context, err error) error {
	if c.Request != nil {
		if cause := context.Cause(c.Request.Context()); keyAdmissionErrorCode(cause) != "" {
			return cause
		}
	}
	return err
}

func setKeyAdmissionRetryAfter(c *gin.Context, err error) {
	var admissionErr *service.KeyAdmissionError
	if !c.Writer.Written() && errors.As(err, &admissionErr) && admissionErr.RetryAfter > 0 {
		seconds := int((admissionErr.RetryAfter + time.Second - 1) / time.Second)
		c.Header("Retry-After", strconv.Itoa(seconds))
	}
}

func concurrencyErrorResponse(err error, slotType string) (int, string, string, string) {
	switch code := keyAdmissionErrorCode(err); code {
	case keyConcurrencyLimitCode:
		return http.StatusTooManyRequests, "rate_limit_error", code, "Concurrency limit exceeded for this API key, please retry later"
	case keyRPMLimitCode:
		return http.StatusTooManyRequests, "rate_limit_error", code, "Request rate limit exceeded for this API key, please retry next minute"
	case keyAdmissionUnavailableCode:
		return http.StatusServiceUnavailable, "api_error", code, "API key request admission is temporarily unavailable, please retry later"
	}
	var waitQueueFullErr *WaitQueueFullError
	if errors.As(err, &waitQueueFullErr) {
		return http.StatusTooManyRequests, "rate_limit_error", gatewayQueueFullCode,
			"Too many pending requests, please retry later"
	}

	var concurrencyErr *ConcurrencyError
	if errors.As(err, &concurrencyErr) {
		if concurrencyErr.SlotType != "" {
			slotType = concurrencyErr.SlotType
		}
		return http.StatusTooManyRequests, "rate_limit_error", gatewayConcurrencyLimitCode,
			fmt.Sprintf("Concurrency limit exceeded for %s, please retry later", slotType)
	}

	if errors.Is(err, context.Canceled) {
		return statusClientClosedRequest, "api_error", "", "context canceled"
	}

	return http.StatusServiceUnavailable, "api_error", "", "Service temporarily unavailable, please retry later"
}
