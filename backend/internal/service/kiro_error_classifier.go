package service

import (
	"encoding/json"
	"net/http"
	"strings"
)

type kiroErrorClassification struct {
	Failover               bool
	ErrType                string
	RetryableOnSameAccount bool
	QuotaExceeded          bool
}

func classifyKiroUpstreamStatus(statusCode int, body ...[]byte) kiroErrorClassification {
	if statusCode == http.StatusPaymentRequired && isKiroMonthlyRequestLimitBody(firstKiroStatusBody(body)) {
		return kiroErrorClassification{
			Failover:               true,
			ErrType:                "upstream_error",
			RetryableOnSameAccount: false,
			QuotaExceeded:          true,
		}
	}
	if shouldKiroFailoverStatus(statusCode) {
		return kiroErrorClassification{
			Failover:               true,
			ErrType:                "upstream_error",
			RetryableOnSameAccount: shouldKiroRetrySameAccountStatus(statusCode),
		}
	}
	return kiroErrorClassification{Failover: false, ErrType: "invalid_request_error"}
}

func shouldKiroFailoverStatus(statusCode int) bool {
	switch statusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests:
		return true
	}
	return statusCode >= http.StatusInternalServerError && statusCode <= 599
}

func shouldKiroRetrySameAccountStatus(statusCode int) bool {
	return statusCode >= http.StatusInternalServerError && statusCode <= 599
}

func firstKiroStatusBody(bodies [][]byte) []byte {
	if len(bodies) == 0 {
		return nil
	}
	return bodies[0]
}

func isKiroMonthlyRequestLimitBody(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	bodyText := string(body)
	if strings.Contains(bodyText, "MONTHLY_REQUEST_COUNT") || strings.Contains(bodyText, "OVERAGE_REQUEST_LIMIT_EXCEEDED") {
		return true
	}
	var payload struct {
		Reason string `json:"reason"`
		Type   string `json:"__type"`
		Error  struct {
			Reason string `json:"reason"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return false
	}
	reason := payload.Reason
	if reason == "" {
		reason = payload.Error.Reason
	}
	quotaReason := reason == "MONTHLY_REQUEST_COUNT" || reason == "OVERAGE_REQUEST_LIMIT_EXCEEDED"
	return quotaReason || (strings.Contains(payload.Type, "ServiceQuotaExceededException") && quotaReason)
}
