package service

import (
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestExcelHTTPErrorDiagnosticContract(t *testing.T) {
	for _, status := range []int{400, 422, 503} {
		for _, value := range []string{"true", "false", "null", `"true"`, "missing"} {
			t.Run(strconv.Itoa(status)+"/"+value, func(t *testing.T) {
				wire := `{"error":{"type":"tool_history_error","code":"invalid_tool_history","reason":"invalid_tool_history_origin","reason_code":"origin","message":"safe diagnostic","param":"input","status_code":422},"credentials":"secret"`
				if value != "missing" {
					wire += `,"response":{"retryable":` + value + `}`
				}
				wire += `}`
				transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
					return &http.Response{StatusCode: status, Header: http.Header{"Retry-After": []string{"2"}, "Authorization": []string{"secret"}}, Body: io.NopCloser(strings.NewReader(wire))}, nil
				}}
				svc := excelPublicTestService(t, transport)
				svc.settingService = excelConfiguredRetries(t, "[]", "[400,422,503]", `["invalid_tool_history"]`)
				raw := excelJSON(t, excelPublicRequest("responses", false))
				c, w := excelTestContext(string(raw))
				_, err := excelPublicForward(svc, c, excelTestAccount(), raw, "responses")
				require.Error(t, err)
				require.Equal(t, 1, transport.calls)
				require.Equal(t, "2", w.Header().Get("Retry-After"))
				require.Empty(t, w.Header().Get("Authorization"))
				require.NotContains(t, w.Body.String(), "secret")
				require.Equal(t, status, w.Code)
				require.Equal(t, "tool_history_error", gjson.Get(w.Body.String(), "error.type").String())
				require.Equal(t, "invalid_tool_history", gjson.Get(w.Body.String(), "error.code").String())
				require.Equal(t, "invalid_tool_history_origin", gjson.Get(w.Body.String(), "error.reason").String())
				require.Equal(t, "origin", gjson.Get(w.Body.String(), "error.reason_code").String())
				require.Equal(t, "input", gjson.Get(w.Body.String(), "error.param").String())
				require.Contains(t, w.Body.String(), "safe diagnostic")
				retry := gjson.Get(w.Body.String(), "response.retryable")
				require.Equal(t, value == "true" || value == "false", retry.Exists())
				if retry.Exists() {
					require.Equal(t, value == "true", retry.Bool())
				}
				require.False(t, gjson.Get(w.Body.String(), "error.retryable").Exists())
			})
		}
	}
}

func TestExcelQuotaSSEPublicScopeSettlement(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		for _, stream := range []bool{false, true} {
			t.Run("explicit="+strconv.FormatBool(explicit)+"/stream="+strconv.FormatBool(stream), func(t *testing.T) {
				reset := time.Now().Add(28 * 24 * time.Hour).Truncate(time.Second)
				detail := map[string]any{"type": "usage_limit_reached", "message": "quota exhausted", "plan_type": "free", "resets_at": reset.Unix()}
				if explicit {
					detail["status_code"] = 429
				}
				wire := excelFrame(t, map[string]any{"type": "response.failed", "response": map[string]any{"status": "failed", "output": []any{}, "error": detail, "retryable": true}})
				transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(wire))}, nil
				}}
				svc := excelPublicTestService(t, transport)
				parent := excelTestParent()
				svc.accountRepo = &excelTestRepo{parent: parent}
				route := excelTestAccount()
				repo := &excelTextScopeRepo{parent: parent, route: route}
				svc.accountRepo, svc.rateLimitService = repo, newExcelTestRateLimiter(t, repo)
				raw := excelJSON(t, excelPublicRequest("responses", stream))
				c, w := excelTestContext(string(raw))
				_, err := excelPublicForward(svc, c, excelTestAccount(), raw, "responses")
				require.Error(t, err)
				require.Equal(t, 1, transport.calls)
				require.Empty(t, repo.scopes)
				require.Equal(t, []int64{route.ID}, repo.ids)
				require.NotNil(t, route.RateLimitResetAt)
				require.True(t, reset.Equal(*route.RateLimitResetAt))
				require.Nil(t, parent.RateLimitResetAt)
				require.Contains(t, w.Body.String(), `"plan_type":"free"`)
				require.Contains(t, w.Body.String(), `"retryable":false`)
				if !explicit {
					require.NotContains(t, w.Body.String(), `"status_code":429`)
				}
			})
		}
	}
}

func TestExcelHTTPQuotaStopsAutomaticRetry(t *testing.T) {
	for _, field := range []string{"type", "code"} {
		for _, permission := range []string{"true", "false", "missing"} {
			for _, reconnect := range []bool{false, true} {
				t.Run(field+"/"+permission+"/reconnect="+strconv.FormatBool(reconnect), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						calls := 0
						transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
							calls++
							if reconnect && calls == 1 {
								return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(excelExplicitFailure("429", "rate_limit_exceeded", "temporary")))}, nil
							}
							payload := map[string]any{"error": map[string]any{field: "usage_limit_reached", "message": "The usage limit has been reached", "plan_type": "free", "resets_in_seconds": 2456635}}
							if permission != "missing" {
								payload["response"] = map[string]any{"retryable": permission == "true"}
							}
							return &http.Response{StatusCode: 429, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(excelJSON(t, payload))))}, nil
						}}
						svc := excelPublicTestService(t, transport)
						svc.settingService = excelConfiguredRetries(t, "[1,1]", "[429]", `["usage_limit_reached","rate_limit_exceeded"]`)
						raw := excelJSON(t, excelPublicRequest("responses", false))
						c, w := excelTestContext(string(raw))
						_, err := excelPublicForward(svc, c, excelTestAccount(), raw, "responses")
						require.Error(t, err)
						expected := 1
						if reconnect {
							expected++
						}
						require.Equal(t, expected, transport.calls)
						require.Contains(t, w.Body.String(), "usage_limit_reached")
						require.NotContains(t, w.Body.String(), `"retryable":true`)
					})
				})
			}
		}
	}
}

func TestExcelHTTPExplicitFalseStopsAutomaticRetry(t *testing.T) {
	transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
		return &http.Response{StatusCode: 503, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"error":{"type":"server_error","message":"try again"},"response":{"retryable":false}}`))}, nil
	}}
	svc := excelPublicTestService(t, transport)
	svc.settingService = excelConfiguredRetries(t, "[1,1]", "[503]", `[]`)
	raw := excelJSON(t, excelPublicRequest("responses", false))
	c, w := excelTestContext(string(raw))
	_, err := excelPublicForward(svc, c, excelTestAccount(), raw, "responses")
	require.Error(t, err)
	require.Equal(t, 1, transport.calls)
	require.True(t, gjson.Get(w.Body.String(), "response.retryable").Exists())
	require.False(t, gjson.Get(w.Body.String(), "response.retryable").Bool())
}

func TestExcelPublicToolFailureRetainsPublishedOutput(t *testing.T) {
	published := map[string]any{"type": "function_call", "name": "lookup", "id": "fc_published", "call_id": "call_published", "status": "completed", "arguments": "{}"}
	transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
		native := excelFixtureProtocolCall(t, req, earlyParityNative(""), map[string]any{"name": "unknown", "arguments": map[string]any{}})
		wire := excelFrame(t, earlyParityStart(published, 0)) + excelFrame(t, earlyParityDelta(published, 0, published["arguments"].(string)))
		wire += excelFixtureProtocolDoneFrames(t, published, 0)
		wire += excelFrame(t, earlyParityStart(native, 1)) + excelFrame(t, earlyParityDelta(native, 1, native["arguments"].(string)))
		wire += excelFixtureProtocolDoneFrames(t, native, 1) + excelFrame(t, earlyParityCompleted(published, native))
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(wire))}, nil
	}}
	svc := excelPublicTestService(t, transport)
	req := excelPublicRequest("responses", true)
	req["tools"] = []any{map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object"}}}
	req["parallel_tool_calls"] = true
	raw := excelJSON(t, req)
	c, w := excelTestContext(string(raw))
	_, err := excelPublicForward(svc, c, excelTestAccount(), raw, "responses")
	require.Error(t, err)
	require.Equal(t, 1, transport.calls)
	found := false
	for _, line := range strings.Split(w.Body.String(), "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		payload := []byte(strings.TrimPrefix(line, "data: "))
		if gjson.GetBytes(payload, "type").String() != "response.failed" {
			continue
		}
		found = true
		require.Len(t, gjson.GetBytes(payload, "response.output").Array(), 1)
		require.Equal(t, "lookup", gjson.GetBytes(payload, "response.output.0.name").String())
		require.Equal(t, "call_published", gjson.GetBytes(payload, "response.output.0.call_id").String())
		require.Equal(t, "{}", gjson.GetBytes(payload, "response.output.0.arguments").String())
		require.Equal(t, "completed", gjson.GetBytes(payload, "response.output.0.status").String())
		require.False(t, gjson.GetBytes(payload, "response.retryable").Bool())
		require.Equal(t, "invalid_prompt", gjson.GetBytes(payload, "response.error.code").String())
		require.Contains(t, gjson.GetBytes(payload, "response.error.message").String(), "Do not automatically retry")
	}
	require.True(t, found)
}
