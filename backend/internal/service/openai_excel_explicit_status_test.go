package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func excelExplicitFailure(status, code, message string) string {
	return fmt.Sprintf(`data: {"type":"response.failed","diagnostic":"envelope","response":{"id":"failed-explicit","status":"failed","output":[],"error":{"status_code":%s,"code":%q,"message":%q,"headers":{"retry-after":"2"}}}}`+"\n\n", status, code, message)
}

func TestExcelExplicitStatusRetryAndTerminal(t *testing.T) {
	for _, mode := range []string{"success", "exhausted", "reconnect_http", "reconnect_transport", "business", "usage", "http_disabled", "intervals_disabled"} {
		t.Run(mode, func(t *testing.T) {
			settings := excelRuntimeRetryDefaults()
			settings.RetryStatusCodes = []int{403}
			settings.RetrySSEErrorCodes = nil
			if mode == "http_disabled" {
				settings.RetryStatusCodes = nil
			}
			if mode == "intervals_disabled" {
				settings.RetryIntervals = nil
			}
			wire := ""
			if mode == "business" {
				wire += excelFrame(t, map[string]any{"type": "response.output_text.delta", "item_id": "text", "delta": "answer"})
			}
			if mode == "usage" {
				wire += excelFrame(t, map[string]any{"type": "response.created", "response": map[string]any{"usage": excelMeasuredUsage()}})
			}
			wire += excelExplicitFailure("403", "rate_limit_exceeded", "product blocked")
			retries := 0
			runtime := &excelStreamRuntime{settings: settings, headers: func() http.Header { return http.Header{"X-Request-Id": []string{"original"}} }, retry: func(context.Context, http.Header) (io.ReadCloser, error) {
				retries++
				switch mode {
				case "exhausted":
					return nil, nil
				case "reconnect_http":
					return nil, &excelRetryHTTPError{status: 503, body: []byte(`{"error":{"message":"final HTTP"}}`)}
				case "reconnect_transport":
					return nil, fmt.Errorf("transport failed")
				}
				return io.NopCloser(strings.NewReader(excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{})}))), nil
			}}
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), nil, t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON, runtime: runtime})
			defer body.Close()
			raw, err := io.ReadAll(body)
			require.NoError(t, err)
			<-body.done
			if mode == "business" || mode == "usage" || mode == "http_disabled" || mode == "intervals_disabled" {
				require.Zero(t, retries)
			} else {
				require.Equal(t, 1, retries)
			}
			if mode == "success" {
				require.Nil(t, body.state.finalHTTPError)
				require.NotContains(t, string(raw), "response.failed")
				return
			}
			require.Equal(t, 1, strings.Count(string(raw), `"type":"response.failed"`))
			require.NotContains(t, string(raw), `"type":"error"`)
			require.NotNil(t, body.state.finalHTTPError)
			if mode == "reconnect_http" {
				require.Equal(t, 503, body.state.finalHTTPError.status)
				return
			}
			require.Equal(t, 403, body.state.finalHTTPError.status)
			require.Equal(t, "original", body.state.finalHTTPError.headers.Get("x-request-id"))
			require.Equal(t, "2", body.state.finalHTTPError.headers.Get("retry-after"))
			require.Equal(t, "envelope", gjson.GetBytes(body.state.finalHTTPError.body, "diagnostic").String())
			require.Equal(t, "product blocked", gjson.GetBytes(body.state.finalHTTPError.body, "error.message").String())
		})
	}
}

func TestExcelExplicitStatusRetainsPublishedTools(t *testing.T) {
	call := excelTestDirectCall("lookup", "safe_call", `{"q":"safe"}`)
	wire := excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": call}) + excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": call})
	response := excelCompletedResponse([]any{call})
	response["status"] = "failed"
	response["error"] = map[string]any{"status_code": 403, "code": "rate_limit_exceeded", "message": "product blocked"}
	wire += excelFrame(t, map[string]any{"type": "response.failed", "response": response})
	settings := excelRuntimeRetryDefaults()
	settings.RetryStatusCodes = []int{403}
	body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), excelTestCatalog(map[string]string{"lookup": "function"}), t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON, runtime: &excelStreamRuntime{settings: settings, retry: func(context.Context, http.Header) (io.ReadCloser, error) {
		t.Error("published tools must prevent replay")
		return nil, nil
	}}})
	defer body.Close()
	raw, err := io.ReadAll(body)
	require.NoError(t, err)
	<-body.done
	terminal, final, _, err := body.state.snapshot()
	require.Error(t, err)
	require.Equal(t, "response.failed", terminal)
	require.Equal(t, 403, body.state.finalHTTPError.status)
	require.Equal(t, 1, strings.Count(string(raw), `"type":"response.failed"`))
	require.NotContains(t, string(raw), `"type":"error"`)
	output := final["output"].([]any)
	require.Len(t, output, 1)
	published := output[0].(map[string]any)
	require.Equal(t, "lookup", published["name"])
	_, replayed := excelToolReplay.get(t.Name(), published["call_id"].(string))
	require.False(t, replayed)
}

func TestExcelExplicitStatusStrictRawFallback(t *testing.T) {
	for _, status := range []string{`"403"`, `403.0`, `4.03e2`, `200`, `null`} {
		t.Run(status, func(t *testing.T) {
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(excelExplicitFailure(status, "rate_limit_exceeded", "legacy"))), nil, t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON})
			defer body.Close()
			_, err := io.ReadAll(body)
			require.NoError(t, err)
			<-body.done
			require.Nil(t, body.state.finalHTTPError, "diagnostic codes do not establish HTTP status")
		})
	}
}

type excelExplicitPolicyRepo struct {
	excelHTTPSharedPolicyRepo
	tempIDs  []int64
	modelIDs []int64
	models   []string
}

func (r *excelExplicitPolicyRepo) SetTempUnschedulable(_ context.Context, id int64, _ time.Time, _ string) error {
	r.tempIDs = append(r.tempIDs, id)
	return nil
}
func (r *excelExplicitPolicyRepo) SetModelRateLimit(_ context.Context, id int64, model string, _ time.Time, _ ...string) error {
	r.modelIDs = append(r.modelIDs, id)
	r.models = append(r.models, model)
	return nil
}

func TestExcelExplicitStatusPublicOwnership(t *testing.T) {
	for _, mode := range []string{"ordinary", "keyword", "model", "authentication"} {
		t.Run(mode, func(t *testing.T) {
			code := "rate_limit_exceeded"
			if mode == "authentication" {
				code = "token_revoked"
			}
			transport := &excelTestHTTP{do: func(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(excelExplicitFailure("403", code, "product blocked")))}, nil
			}}
			s := excelPublicTestService(t, transport)
			s.settingService = excelConfiguredRetries(t, "[]", "[403]", "[]")
			repo := &excelExplicitPolicyRepo{}
			s.rateLimitService = NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
			account := excelTestAccount()
			if mode != "ordinary" {
				scope := "account"
				if mode == "model" {
					scope = "model"
				}
				account.Credentials["temp_unschedulable_enabled"] = true
				account.Credentials["temp_unschedulable_rules"] = []any{map[string]any{"error_code": 403, "keywords": []any{"product blocked"}, "duration_minutes": 1, "scope": scope}}
			}
			request := excelPublicRequest("responses", true)
			if mode == "model" {
				request["model"] = "client-alias"
				account.Credentials["model_mapping"] = map[string]any{"client-alias": "gpt-5.6-sol"}
			}
			s.accountRepo.(*excelTestRepo).route = account
			raw := excelJSON(t, request)
			c, w := excelTestContext(string(raw))
			_, err := excelPublicForward(s, c, account, raw, "responses")
			require.Error(t, err)
			require.Equal(t, 1, strings.Count(w.Body.String(), `"type":"response.failed"`))
			require.Empty(t, repo.rateLimitedIDs)
			// A matched local Excel rule owns the failure, including explicit
			// authentication codes; only misses reach shared account policy.
			require.Empty(t, repo.errorIDs)
			if mode == "keyword" || mode == "authentication" {
				require.Equal(t, []int64{account.ID}, repo.tempIDs)
			} else {
				require.Empty(t, repo.tempIDs)
			}
			if mode == "model" {
				require.Equal(t, []int64{account.ID}, repo.modelIDs)
				require.Equal(t, []string{"gpt-5.6-sol"}, repo.models)
			} else {
				require.Empty(t, repo.modelIDs)
			}
		})
	}
}

func TestExcelExplicitStatusPublicCompatibility(t *testing.T) {
	for _, ingress := range []string{"chat", "messages"} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/%t", ingress, stream), func(t *testing.T) {
				transport := &excelTestHTTP{do: func(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(excelExplicitFailure("403", "token_revoked", "credential revoked")))}, nil
				}}
				s := excelPublicTestService(t, transport)
				s.settingService = excelConfiguredRetries(t, "[]", "[403]", "[]")
				repo := &excelHTTPSharedPolicyRepo{}
				s.rateLimitService = NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
				raw := excelJSON(t, excelPublicRequest(ingress, stream))
				c, w := excelTestContext(string(raw))
				_, err := excelPublicForward(s, c, excelTestAccount(), raw, ingress)
				require.Error(t, err)
				require.NotEmpty(t, w.Body.String())
				require.Equal(t, []int64{excelTestParent().ID}, repo.errorIDs)
				require.Empty(t, repo.rateLimitedIDs)
			})
		}
	}
}

func TestExcelExplicitStatusPublicSharedBudget(t *testing.T) {
	for _, mode := range []string{"http_sse", "sse_http", "success", "sse_only"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				attempts := 0
				transport := &excelTestHTTP{do: func(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					attempts++
					status, wire := 200, excelExplicitFailure("403", "rate_limit_exceeded", "product blocked")
					if mode == "http_sse" && attempts == 1 || mode == "sse_http" && attempts == 2 {
						status, wire = 503, `{"error":{"message":"busy"}}`
					}
					if mode == "success" && attempts == 2 {
						wire = excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{})})
					}
					return &http.Response{StatusCode: status, Header: http.Header{"X-Request-Id": []string{fmt.Sprint(attempts)}}, Body: io.NopCloser(strings.NewReader(wire))}, nil
				}}
				s := excelPublicTestService(t, transport)
				s.settingService = excelConfiguredRetries(t, "[1]", "[403,503]", "[]")
				repo := &excelHTTPSharedPolicyRepo{}
				s.rateLimitService = NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
				raw := excelJSON(t, excelPublicRequest("responses", true))
				c, w := excelTestContext(string(raw))
				result, err := excelPublicForward(s, c, excelTestAccount(), raw, "responses")
				require.Equal(t, 2, attempts)
				require.Empty(t, repo.rateLimitedIDs)
				require.Empty(t, repo.errorIDs)
				if mode == "success" {
					require.NoError(t, err, w.Body.String())
					require.True(t, result.StreamCompleted)
					require.False(t, excelRetryExhausted(c))
				} else {
					require.Error(t, err)
					require.True(t, excelRetryExhausted(c))
					require.Equal(t, 1, strings.Count(w.Body.String(), `"type":"response.failed"`))
					require.NotContains(t, w.Body.String(), `"type":"error"`)
				}
			})
		})
	}
}
