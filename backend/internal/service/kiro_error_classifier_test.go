package service

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestKiroErrorClassifier_ErrTypes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name                   string
		status                 int
		failover               bool
		errType                string
		retryableOnSameAccount bool
	}{
		{name: "auth failover status", status: http.StatusTooManyRequests, failover: true, errType: "upstream_error", retryableOnSameAccount: false},
		{name: "server failover status", status: http.StatusInternalServerError, failover: true, errType: "upstream_error", retryableOnSameAccount: true},
		{name: "ordinary client error", status: http.StatusBadRequest, failover: false, errType: "invalid_request_error", retryableOnSameAccount: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyKiroUpstreamStatus(tc.status)
			require.Equal(t, tc.failover, got.Failover)
			require.Equal(t, tc.errType, got.ErrType)
			require.Equal(t, tc.retryableOnSameAccount, got.RetryableOnSameAccount)
		})
	}
}

func TestKiroErrorClassifier_QuotaExceeded402FailsOverLikeKiroRs(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		body []byte
	}{
		{
			name: "monthly request count",
			body: []byte(`{"message":"You have reached the limit.","reason":"MONTHLY_REQUEST_COUNT"}`),
		},
		{
			name: "overage request limit exceeded",
			body: []byte(`{"message":"You have reached the overage limit.","error":{"reason":"OVERAGE_REQUEST_LIMIT_EXCEEDED"}}`),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyKiroUpstreamStatus(http.StatusPaymentRequired, tc.body)

			require.True(t, got.Failover)
			require.Equal(t, "upstream_error", got.ErrType)
			require.False(t, got.RetryableOnSameAccount)
			require.True(t, got.QuotaExceeded)
		})
	}
}

func TestKiroErrorClassifier_FailoverStatuses(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		status int
		want   bool
	}{
		{name: "unauthorized", status: http.StatusUnauthorized, want: true},
		{name: "forbidden", status: http.StatusForbidden, want: true},
		{name: "rate limited", status: http.StatusTooManyRequests, want: true},
		{name: "internal error", status: http.StatusInternalServerError, want: true},
		{name: "bad gateway", status: http.StatusBadGateway, want: true},
		{name: "service unavailable", status: http.StatusServiceUnavailable, want: true},
		{name: "gateway timeout", status: http.StatusGatewayTimeout, want: true},
		{name: "ordinary bad request", status: http.StatusBadRequest, want: false},
		{name: "unprocessable entity", status: http.StatusUnprocessableEntity, want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := shouldKiroFailoverStatus(tc.status)
			require.Equal(t, tc.want, got)
		})
	}
}
