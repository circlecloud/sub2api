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


func TestExcelSSELimitExplicitStatusPolicy(t *testing.T) {
	for _, repair := range []bool{false, true} {
		for _, status := range []int{http.StatusTooManyRequests, http.StatusForbidden} {
			t.Run(fmt.Sprintf("repair=%t/status_policy=%d", repair, status), func(t *testing.T) {
				settings := excelRuntimeRetryDefaults()
				settings.ProtocolRepairEnabled = repair
				settings.RetryStatusCodes = []int{status}
				bare := map[string]any{"type": "error", "status_code": http.StatusForbidden, "retryable": true, "error": map[string]any{"code": "rate_limit_exceeded", "message": "status conflict", "headers": map[string]any{"Retry-After-Ms": "17", "Authorization": "secret"}}}
				calls := 0
				runtime := &excelStreamRuntime{settings: settings, retry: func(_ context.Context, headers http.Header) (io.ReadCloser, error) {
					calls++
					require.Equal(t, "17", headers.Get("Retry-After-Ms"))
					return nil, nil
				}}
				body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(excelFrame(t, bare))), nil, t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON, runtime: runtime})
				defer body.Close()
				raw, _ := io.ReadAll(body)
				<-body.done
				want := 0
				if status == http.StatusForbidden {
					want = 1
				}
				require.Equal(t, want, calls, "explicit HTTP policy owns a conflicting SSE code")
				require.NotContains(t, string(raw), "secret")
				require.NotNil(t, body.state.finalHTTPError)
				require.Equal(t, http.StatusForbidden, body.state.finalHTTPError.status)
				require.Equal(t, "17", body.state.finalHTTPError.headers.Get("Retry-After-Ms"))
				require.Contains(t, string(body.state.finalHTTPError.body), `"code":"rate_limit_exceeded"`)
				require.Contains(t, string(body.state.finalHTTPError.body), `"message":"status conflict"`)
			})
		}
	}
}

func TestExcelSSELimitRetryUsesObservedState(t *testing.T) {
	for _, repair := range []bool{false, true} {
		for _, mode := range []string{"disabled", "exhausted", "prior_false", "error_false", "prior_usage", "error_usage", "partial_usage", "prior_quota", "error_quota", "business", "tool", "lifecycle_output"} {
			t.Run(fmt.Sprintf("repair=%t/%s", repair, mode), func(t *testing.T) {
				settings := excelRuntimeRetryDefaults()
				settings.ProtocolRepairEnabled = repair
				if mode == "disabled" {
					settings.RetryIntervals = []int{}
				}
				metadata := map[string]any{"id": "observed", "status": "in_progress", "output": []any{}}
				errorResponse := map[string]any{}
				prefix := ""
				switch mode {
				case "prior_false":
					prefix = excelFrame(t, map[string]any{"type": "error", "code": "other_error", "response": map[string]any{"retryable": false}})
				case "error_false":
					errorResponse["retryable"] = false
				case "prior_usage":
					metadata["usage"] = excelMeasuredUsage()
				case "error_usage":
					errorResponse["usage"] = excelMeasuredUsage()
				case "partial_usage":
					metadata["usage"] = map[string]any{"input_tokens": 7}
				case "prior_quota":
					prefix = excelFrame(t, map[string]any{"type": "error", "error": map[string]any{"code": "insufficient_quota"}})
				case "error_quota":
					errorResponse["error"] = map[string]any{"code": "insufficient_quota"}
				case "business":
					prefix = excelFrame(t, map[string]any{"type": "response.output_text.delta", "output_index": 0, "item_id": "message", "content_index": 0, "delta": "answer"})
				case "tool":
					prefix = excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": map[string]any{"id": "tool", "type": "function_call", "call_id": "observed_tool", "name": "lookup", "arguments": "", "status": "in_progress"}})
				case "lifecycle_output":
					metadata["output"] = []any{map[string]any{"id": "message", "type": "message", "role": "assistant", "content": []any{}}}
				}
				wire := excelFrame(t, map[string]any{"type": "response.created", "response": metadata}) + prefix
				wire += excelFrame(t, map[string]any{"type": "error", "code": "rate_limit_exceeded", "response": errorResponse})
				calls := 0
				runtime := &excelStreamRuntime{settings: settings, retry: func(context.Context, http.Header) (io.ReadCloser, error) {
					calls++
					return nil, nil // The shared request owner has no remaining budget.
				}}
				body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), excelTestCatalog(map[string]string{"lookup": "function"}), t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON, runtime: runtime})
				defer body.Close()
				_, _ = io.ReadAll(body)
				<-body.done
				want := 0
				if mode == "exhausted" {
					want = 1
				}
				require.Equal(t, want, calls)
				terminal, response, _, stateErr := body.state.snapshot()
				require.Equal(t, "response.failed", terminal)
				require.Error(t, stateErr)
				if mode == "exhausted" {
					require.Equal(t, "rate_limit_exceeded", response["error"].(map[string]any)["code"])
				}
			})
		}
	}
}

func TestExcelSSELimitRetryIgnoresLaterTerminal(t *testing.T) {
	for _, repair := range []bool{false, true} {
		t.Run(fmt.Sprintf("repair=%t", repair), func(t *testing.T) {
			settings := excelRuntimeRetryDefaults()
			settings.ProtocolRepairEnabled = repair
			late := map[string]any{"id": "late_failure", "status": "failed", "output": []any{}, "retryable": false, "usage": map[string]any{"input_tokens": 999, "output_tokens": 99}, "error": map[string]any{"code": "insufficient_quota"}}
			wire := excelFrame(t, map[string]any{"type": "error", "code": "rate_limit_exceeded"}) + excelFrame(t, map[string]any{"type": "response.failed", "response": late})
			success := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{})})
			calls := 0
			runtime := &excelStreamRuntime{settings: settings, retry: func(context.Context, http.Header) (io.ReadCloser, error) {
				calls++
				return io.NopCloser(strings.NewReader(success)), nil
			}}
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), nil, t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON, runtime: runtime})
			defer body.Close()
			raw, err := io.ReadAll(body)
			require.NoError(t, err)
			<-body.done
			require.Equal(t, 1, calls)
			require.NotContains(t, string(raw), "late_failure")
			terminal, _, usage, stateErr := body.state.snapshot()
			require.NoError(t, stateErr)
			require.Equal(t, "response.completed", terminal)
			require.Equal(t, 100, excelUsage(usage).InputTokens)
			require.Nil(t, body.state.quotaDetail)
		})
	}
}

func TestExcelSSELimitRetryOpenStreamCancellation(t *testing.T) {
	for _, repair := range []bool{false, true} {
		t.Run(fmt.Sprintf("repair=%t", repair), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			reader, writer := io.Pipe()
			defer writer.Close()
			old := &excelRepairTestBlockingBody{reader: reader}
			defer old.Close()
			wire := excelFrame(t, map[string]any{"type": "error", "code": "rate_limit_exceeded"})
			go func() { _, _ = io.WriteString(writer, wire) }()
			settings := excelRuntimeRetryDefaults()
			settings.ProtocolRepairEnabled = repair
			entered, stopped := make(chan struct{}), make(chan struct{})
			runtime := &excelStreamRuntime{settings: settings, keepalive: time.Millisecond, retry: func(ctx context.Context, _ http.Header) (io.ReadCloser, error) {
				close(entered)
				defer close(stopped)
				return nil, excelWaitRetry(ctx, time.Hour)
			}}
			body := newExcelStreamBodyWithOptions(ctx, old, nil, t.Name(), time.Millisecond, false, excelToolOptions{Protocol: ExcelToolProtocolJSON, runtime: runtime})
			defer body.Close()
			readDone := make(chan error, 1)
			go func() { _, err := io.ReadAll(body); readDone <- err }()
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("open upstream did not enter retry wait")
			}
			require.True(t, old.closed.Load())
			cancel()
			select {
			case err := <-readDone:
				require.Error(t, err)
			case <-time.After(time.Second):
				t.Fatal("cancellation did not stop the stream")
			}
			select {
			case <-stopped:
			case <-time.After(time.Second):
				t.Fatal("cancellation did not stop retry wait")
			}
			select {
			case <-body.done:
			case <-time.After(time.Second):
				t.Fatal("cancellation did not retire the stream")
			}
		})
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



