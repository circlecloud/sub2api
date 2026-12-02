package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func excelConfiguredRetries(t *testing.T, intervals, statuses, codes string) *SettingService {
	t.Helper()
	previous, _ := gatewayForwardingCache.Load().(*cachedGatewayForwardingSettings)
	gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
	t.Cleanup(func() { gatewayForwardingCache.Store(previous) })
	return NewSettingService(&gatewayForwardingSettingRepoStub{values: map[string]string{
		SettingKeyOpenAIExcelRetryIntervals:     intervals,
		SettingKeyOpenAIExcelRetryStatusCodes:   statuses,
		SettingKeyOpenAIExcelRetrySSEErrorCodes: codes,
	}}, &config.Config{})
}

func TestExcelRetryExhaustionAccountAttemptReset(t *testing.T) {
	c, _ := excelTestContext(`{}`)
	state := &excelRetryExhaustion{}
	state.exhausted.Store(true)
	c.Set(excelRetryExhaustionKey, state)
	account := excelTestAccount()
	attempt := beginExcelUpstreamAttempt(c, account)
	event := &OpsUpstreamErrorEvent{AccountID: account.ID, Message: "previous Excel failure"}
	c.Set(OpsUpstreamErrorsKey, []*OpsUpstreamErrorEvent{event})
	BindExcelFinalUpstreamDiagnostic(c, account, event)
	require.NotNil(t, ExcelFinalUpstreamDiagnostic(c))
	require.True(t, ExcelRetryExhausted(c))
	ResetExcelRetryExhaustion(c)
	require.False(t, ExcelRetryExhausted(c))
	state.exhausted.Store(true)
	require.False(t, ExcelRetryExhausted(c), "a previous attempt must not republish its hint")
	attempt.final = event
	require.Nil(t, ExcelFinalUpstreamDiagnostic(c), "a retired attempt cannot republish its diagnostic")
	value, _ := c.Get(OpsUpstreamErrorsKey)
	require.Len(t, value.([]*OpsUpstreamErrorEvent), 1, "attempt retirement preserves history")
}

func TestExcelRetryExhaustionPublicAttemptIsolation(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, excel := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/excel=%t", ingress, excel), func(t *testing.T) {
				transport := &excelTestHTTP{do: func(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					t.Fatal("invalid input must fail before an upstream request")
					return nil, nil
				}}
				s := excelPublicTestService(t, transport)
				account := excelTestAccount()
				if !excel {
					account = &Account{ID: 43, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "test"}}
				}
				raw := []byte(`{`)
				c, w := excelTestContext(string(raw))
				previous := &excelRetryExhaustion{}
				previous.exhausted.Store(true)
				c.Set(excelRetryExhaustionKey, previous)
				require.True(t, excelRetryExhausted(c))
				_, err := excelPublicForward(s, c, account, raw, ingress)
				require.Error(t, err)
				require.False(t, excelRetryExhausted(c), "a new public attempt must clear the preceding account hint")
				previous.exhausted.Store(true)
				require.False(t, excelRetryExhausted(c), "the preceding attempt cannot republish its hint")
				require.NotContains(t, w.Body.String(), `"retryable":true`)
			})
		}
	}
}

func TestExcelRetryHTTPConfiguredMatching(t *testing.T) {
	defaults := defaultOpenAIExcelSettings()
	require.Empty(t, defaults.RetryIntervals)
	require.Equal(t, []int{429}, defaults.RetryStatusCodes)
	require.Equal(t, []string{"rate_limit_exceeded"}, defaults.RetrySSEErrorCodes)
	for _, status := range []int{0, 200, 399, 400, 401, 403, 422, 429, 503, 599, 600} {
		require.Equal(t, status >= 400 && status <= 599, excelRetryHTTPStatus(status, []int{status}))
		require.Equal(t, status == 429, excelRetryHTTPStatus(status, defaults.RetryStatusCodes))
		require.False(t, excelRetryHTTPStatus(status, nil))
		require.False(t, excelRetryHTTPStatus(status, []int{}))
	}
}

func TestExcelRetrySSEStructuredExactMatching(t *testing.T) {
	for _, typ := range []string{"error", "response.failed", "response.completed", "response.incomplete", "response.output_text.delta"} {
		for _, code := range []any{"server_busy", "Server_busy", " server_busy", "server_busy ", "rate_limit_exceeded", 429, []any{"server_busy"}, nil} {
			event := map[string]any{"type": typ, "error": map[string]any{"code": code, "message": "server_busy", "headers": map[string]any{"retry-after-ms": "17"}}}
			if typ == "response.failed" {
				event = map[string]any{"type": typ, "response": event}
			}
			headers, matched := excelRetrySSEHeaders(event, []string{"server_busy"})
			text, _ := code.(string)
			want := (typ == "error" || typ == "response.failed") && text == "server_busy"
			require.Equal(t, want, matched, "event=%v", event)
			if matched {
				require.Equal(t, "17", headers.Get("retry-after-ms"))
			}
			_, matched = excelRetrySSEHeaders(event, nil)
			require.False(t, matched)
			_, matched = excelRetrySSEHeaders(event, []string{})
			require.False(t, matched)
		}
	}
}

func TestExcelRetrySSEEligibilityAndAttribution(t *testing.T) {
	for _, typ := range []string{"error", "response.failed"} {
		for _, mode := range []string{"retry", "exhausted", "business", "prior_usage", "failure_usage", "empty_codes", "nil_codes", "empty_intervals", "default_codes"} {
			t.Run(typ+"/"+mode, func(t *testing.T) {
				settings := excelRuntimeRetryDefaults()
				settings.RetrySSEErrorCodes = []string{"server_busy"}
				metadata := map[string]any{"id": "old"}
				if mode == "prior_usage" {
					metadata["usage"] = excelMeasuredUsage()
				}
				wire := excelFrame(t, map[string]any{"type": "response.created", "response": metadata})
				if mode == "business" {
					wire += excelFrame(t, map[string]any{"type": "response.output_text.delta", "item_id": "a", "delta": "answer"})
				}
				failure := map[string]any{"status": "failed", "error": map[string]any{"code": "server_busy", "message": "busy"}}
				if mode == "failure_usage" {
					failure["usage"] = excelMeasuredUsage()
				}
				event := map[string]any{"type": typ, "error": failure["error"], "response": failure}
				wire += excelFrame(t, event)
				switch mode {
				case "empty_codes":
					settings.RetrySSEErrorCodes = []string{}
				case "nil_codes":
					settings.RetrySSEErrorCodes = nil
				case "empty_intervals":
					settings.RetryIntervals = []int{}
				case "default_codes":
					settings.RetrySSEErrorCodes = defaultOpenAIExcelSettings().RetrySSEErrorCodes
				}
				var retries int
				old := &excelReasoningBody{Reader: strings.NewReader(wire)}
				next := &excelReasoningBody{Reader: strings.NewReader(excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{})}))}
				opts := excelToolOptions{Protocol: ExcelToolProtocolJSON, runtime: &excelStreamRuntime{settings: settings, retry: func(context.Context, http.Header) (io.ReadCloser, error) {
					retries++
					if mode == "exhausted" {
						return nil, nil
					}
					return next, nil
				}}}
				body := newExcelStreamBodyWithOptions(context.Background(), old, nil, t.Name(), time.Hour, false, opts)
				defer body.Close()
				raw, err := io.ReadAll(body)
				require.NoError(t, err)
				<-body.done
				if mode == "retry" || mode == "exhausted" {
					require.Equal(t, 1, retries)
				} else {
					require.Zero(t, retries)
				}
				require.Nil(t, body.state.finalHTTPError, "custom SSE failures must not be attributed as HTTP 429")
				require.True(t, old.closed.Load())
				if mode == "retry" {
					require.True(t, next.closed.Load())
					require.NotContains(t, string(raw), "server_busy")
				} else {
					require.Contains(t, string(raw), "server_busy")
					require.Contains(t, string(raw), `"message":"busy"`)
					require.Contains(t, string(body.state.diagnosticBody), "server_busy")
				}
			})
		}
	}
}



func TestExcelRetryCanceledLateResponseClosesBody(t *testing.T) {
	for _, reconnect := range []bool{false, true} {
		t.Run(fmt.Sprint(reconnect), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			first := &excelReasoningBody{Reader: strings.NewReader(excelFrame(t, map[string]any{"type": "error", "error": map[string]any{"code": "server_busy"}}))}
			late := &excelReasoningBody{Reader: strings.NewReader(`{"error":{"code":"server_busy"}}`)}
			returned := make(chan struct{})
			attempts := 0
			transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				attempts++
				if reconnect && attempts == 1 {
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: first}, nil
				}
				defer close(returned)
				cancel()
				return &http.Response{StatusCode: 503, Header: http.Header{}, Body: late}, nil
			}}
			s := excelPublicTestService(t, transport)
			s.settingService = excelConfiguredRetries(t, "[1,1]", "[503]", `["server_busy"]`)
			raw := excelJSON(t, excelPublicRequest("responses", true))
			c, w := excelTestContext(string(raw))
			c.Request = c.Request.WithContext(ctx)
			_, err := excelPublicForward(s, c, excelTestAccount(), raw, "responses")
			require.Error(t, err)
			require.False(t, excelRetryExhausted(c))
			require.NotContains(t, w.Body.String(), `"retryable":true`)
			select {
			case <-returned:
			case <-time.After(time.Second):
				t.Fatal("canceled request did not return")
			}
			require.Eventually(t, late.closed.Load, time.Second, time.Millisecond)
			if reconnect {
				require.Equal(t, 2, attempts)
				require.True(t, first.closed.Load())
			} else {
				require.Equal(t, 1, attempts)
			}
		})
	}
}



