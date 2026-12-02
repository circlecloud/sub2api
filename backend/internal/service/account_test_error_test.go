package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/util/logredact"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func accountTestErrorEvents(t *testing.T, wire string) []TestEvent {
	t.Helper()
	var events []TestEvent
	for _, line := range strings.Split(wire, "\n") {
		if strings.HasPrefix(line, "data: ") {
			var event TestEvent
			require.NoError(t, json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event))
			events = append(events, event)
		}
	}
	return events
}

func TestExcelConnectionErrorDetails(t *testing.T) {
	for _, tc := range []struct {
		name, body, code string
		cause            error
		want             []string
	}{
		{"403 JSON", `{"error":{"message":"Excel entitlement missing for parent-token","code":"excel_access_denied","type":"permission_error","access_token":"raw-secret"},"debug":"private-payload"}`, "upstream_http_error", nil, []string{"Excel upstream HTTP 403", "Excel entitlement missing", `"code":"excel_access_denied"`, `"type":"permission_error"`}},
		{"403 JSON header echo", `{"error":{"message":"Excel entitlement missing Authorization: Basic raw-secret","code":"excel_access_denied","type":"permission_error"}}`, "upstream_http_error", nil, []string{"Excel upstream HTTP 403", "Excel entitlement missing", `"code":"excel_access_denied"`, `"type":"permission_error"`}},
		{"403 text", "Excel product disabled; access_token=raw-secret", "upstream_http_error", nil, []string{"Excel upstream HTTP 403", "Excel product disabled"}},
		{"403 empty", "", "upstream_http_error", nil, []string{"Excel upstream HTTP 403"}},
		{"network cause", "", "request_failed", errors.New("Post https://proxy-user:proxy-pass@upstream.test: proxyconnect tcp: connection refused; Bearer raw-secret parent-token"), []string{"Request failed:", "proxyconnect tcp: connection refused"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
				if tc.cause != nil {
					return nil, tc.cause
				}
				return &http.Response{StatusCode: http.StatusForbidden, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			}}
			repo := &excelTestRepo{parent: excelTestParent()}
			svc := &AccountTestService{accountRepo: repo, httpUpstream: transport, rateLimitService: newExcelTestRateLimiter(t, repo)}
			c, w := excelTestContext("{}")
			core, logs := observer.New(zap.WarnLevel)
			c.Request = c.Request.WithContext(logger.IntoContext(c.Request.Context(), zap.New(core)))
			err := svc.testOpenAIAccountConnection(c, excelTestAccount(), "gpt-5.6-sol", "hello", "default")
			require.Error(t, err)
			require.Equal(t, 1, transport.calls)
			events := accountTestErrorEvents(t, w.Body.String())
			require.Len(t, events, 2)
			failure := events[1]
			require.Equal(t, "error", failure.Type)
			require.Equal(t, tc.code, failure.Code)
			require.Equal(t, err.Error(), failure.Error)
			for _, want := range tc.want {
				require.Contains(t, failure.Error, want)
			}
			want := "Excel upstream HTTP 403"
			if tc.body != "" {
				want += ": " + tc.body
			}
			if tc.cause != nil {
				want = "Request failed: " + tc.cause.Error()
			}
			require.Equal(t, redactAccountTestDiagnostic(want, []string{"parent-token"}), failure.Error)
			entries := logs.FilterMessage("account_test.failed").All()
			require.Len(t, entries, 1)
			require.Equal(t, zap.WarnLevel, entries[0].Level)
			logged, ok := entries[0].ContextMap()["error"].(string)
			require.True(t, ok)
			require.Equal(t, logredact.RedactText(sanitizeAccountTestLog(c, want), "api_key", "authorization"), logged)
			// 日志保留状态与安全错误描述；JSON code 等字段遵循统一脱敏规则。
			for _, detail := range tc.want[:min(2, len(tc.want))] {
				require.Contains(t, logged, detail)
			}
			for _, secret := range []string{"parent-token", "raw-secret", "proxy-user", "proxy-pass"} {
				require.NotContains(t, logged, secret)
			}
		})
	}
}

func TestExcelConnectionStreamErrorDetails(t *testing.T) {
	for _, chunked := range []bool{false, true} {
		for _, payload := range []string{
			`{"type":"error","message":"Excel entitlement missing parent-token Bearer stream-secret","code":"excel_access_denied"}`,
			`{"type":"response.failed","response":{"status":"failed","error":{"message":"Excel entitlement missing parent-token Bearer stream-secret","code":"excel_access_denied"}}}`,
		} {
			t.Run(fmt.Sprintf("chunked=%t/%s", chunked, payload), func(t *testing.T) {
				transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
					var reader io.Reader = strings.NewReader("data: " + payload + "\n\n")
					if chunked {
						reader = iotest.OneByteReader(reader)
					}
					return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(reader)}, nil
				}}
				repo := &excelTestRepo{parent: excelTestParent()}
				svc := &AccountTestService{accountRepo: repo, httpUpstream: transport, rateLimitService: newExcelTestRateLimiter(t, repo)}
				c, w := excelTestContext("{}")
				err := svc.testOpenAIAccountConnection(c, excelTestAccount(), "gpt-5.6-sol", "hello", "default")
				require.ErrorContains(t, err, "Excel entitlement missing")
				require.Equal(t, redactAccountTestDiagnostic("Upstream response failed: "+payload, []string{"parent-token"}), err.Error())
				require.Equal(t, 1, transport.calls)
				events := accountTestErrorEvents(t, w.Body.String())
				require.Len(t, events, 2)
				require.Equal(t, "error", events[1].Type)
				require.Equal(t, "response_error", events[1].Code)
				require.Equal(t, err.Error(), events[1].Error)
				require.NotContains(t, w.Body.String(), `"success":true`)
			})
		}
	}
}

func TestAccountTestErrorBodyPreservesStreamAndFirstTerminal(t *testing.T) {
	for _, tc := range []struct{ name, stream, code, detail string }{
		{"error at EOF", `data: {"type":"error","message":"first failure","code":"first_code"}`, "response_error", "first failure"},
		{"multiline CRLF", "event: error\r\ndata: {\r\ndata: \"message\":\"first failure\",\"code\":\"first_code\"}\r\n\r\n", "response_error", "first failure"},
		{"first terminal wins", "data: {\"type\":\"response.completed\"}\n\ndata: {\"type\":\"error\",\"message\":\"ignored failure\"}\n\n", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := &accountTestErrorBody{ReadCloser: io.NopCloser(iotest.OneByteReader(strings.NewReader(tc.stream)))}
			got, err := io.ReadAll(body)
			require.NoError(t, err)
			require.Equal(t, tc.stream, string(got))
			code, message := body.failure()
			require.Equal(t, tc.code, code)
			if tc.detail != "" {
				require.Contains(t, message, tc.detail)
				require.Contains(t, message, `"code":"first_code"`)
			} else {
				require.Empty(t, message)
			}
		})
	}
}

func TestAccountTestErrorBodyPreservesLargeFrames(t *testing.T) {
	for _, prefix := range []string{"", "data: " + strings.Repeat("x", (1<<20)+1) + "\n\n"} {
		payload := `{"type":"error","custom":{"details":["` + strings.Repeat("x", (1<<20)+1) + `","tail"]}}`
		stream := prefix + "data: " + payload + "\n\n"
		body := &accountTestErrorBody{ReadCloser: io.NopCloser(strings.NewReader(stream))}
		got, err := io.ReadAll(body)
		require.NoError(t, err)
		require.Equal(t, stream, string(got))
		require.True(t, body.stopped)
		require.Empty(t, body.pending)
		code, message := body.failure()
		require.Equal(t, "response_error", code)
		require.Equal(t, "Upstream response failed: "+payload, message)
	}
}

func TestAccountTestErrorBodyPreservesReadFailure(t *testing.T) {
	payload := `{"type":"error","custom":{"message":"original failure"}}`
	stream := "data: " + payload
	source := io.MultiReader(strings.NewReader(stream), iotest.ErrReader(io.ErrUnexpectedEOF))
	body := &accountTestErrorBody{ReadCloser: io.NopCloser(source)}
	got, err := io.ReadAll(body)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	require.Equal(t, stream, string(got))
	code, message := body.failure()
	require.Equal(t, "response_error", code)
	require.Equal(t, "Upstream response failed: "+payload, message)
}

func TestAccountTestBackgroundKeepsSanitizedDiagnostics(t *testing.T) {
	child, parent := excelTestAccount(), excelTestParent()
	repo := &excelRuntimeProbeRepo{parent: parent, child: child}
	body := "denied parent-token access_token=private-token\n<details>" + strings.Repeat("x", 4096)
	transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusForbidden, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	}}
	svc := &AccountTestService{accountRepo: repo, httpUpstream: transport, rateLimitService: newExcelTestRateLimiter(t, repo)}
	result, err := svc.RunTestBackground(context.Background(), child.ID, "gpt-5.6-sol")
	require.NoError(t, err)
	require.Equal(t, 1, transport.calls)
	require.Equal(t, "failed", result.Status)
	require.Contains(t, result.ErrorMessage, "Excel upstream HTTP 403")
	require.NotContains(t, result.ErrorMessage, "parent-token")
	require.NotContains(t, result.ErrorMessage, "private-token")
	require.NotContains(t, result.ErrorMessage, "\n")
	require.NotContains(t, result.ErrorMessage, "<details>")
	require.LessOrEqual(t, len([]rune(result.ErrorMessage)), accountTestLogLimit)
}

func TestAccountTestCompleteHTTPErrorBodies(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"nested JSON", " \n{\n  \"error\": {\"message\": \"denied parent-token\", \"details\": [{\"retry\": false, \"values\": [null, 42]}]},\n  \"custom\": {\"html\": \"<script>diagnostic</script>\", \"state\": \"known-state-ticket\"}\n}\n\t"},
		{"custom fields", `{"trace":{"id":"trace-123","attempts":[1,2]},"vendor_data":true}`},
		{"workspace denied", `{"error":{"message":"workspace denied parent-token","code":"workspace_denied"}}`},
	} {
		for _, excel := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/excel=%t", tc.name, excel), func(t *testing.T) {
				runAccountTestCompleteHTTPErrorBody(t, tc.body, excel)
			})
		}
	}
}

func runAccountTestCompleteHTTPErrorBody(t *testing.T, body string, excel bool) {
	t.Helper()
	transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusForbidden, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	}}
	svc := &AccountTestService{httpUpstream: transport}
	account, prefix := excelTestParent(), "API returned 403: "
	if excel {
		svc.accountRepo = &excelTestRepo{parent: excelTestParent()}
		svc.rateLimitService = newExcelTestRateLimiter(t, svc.accountRepo)
		account, prefix = excelTestAccount(), "Excel upstream HTTP 403: "
	}
	c, w := excelTestContext("{}")
	svc.initAccountTestDiagnostics(c)
	err := svc.testOpenAIAccountConnection(c, account, "gpt-5.6-sol", "hello", "default")
	secrets := []string{"parent-token"}
	want := redactAccountTestDiagnostic(prefix+body, secrets)
	require.EqualError(t, err, want)
	events := accountTestErrorEvents(t, w.Body.String())
	failure := events[len(events)-1]
	require.Equal(t, "error", failure.Type)
	require.Equal(t, "upstream_http_error", failure.Code)
	require.Equal(t, want, failure.Error)
	require.Equal(t, http.StatusForbidden, failure.UpstreamStatusCode)
	require.Equal(t, strings.TrimPrefix(want, prefix), *failure.ErrorResponseBody)
	require.NotContains(t, w.Body.String(), "parent-token")
}

func TestAccountTestCompleteStreamErrorBodies(t *testing.T) {
	const payload = "  {\n\t\"response\": {\"error\": {\"message\": \"denied parent-token\\nnext line\", \"details\": [{\"values\": [null, 42]}]}},\n  \"custom\": {\"html\": \"<details>\", \"state\": \"known-state-ticket\"}\n}  "
	for _, tc := range []struct{ name, payload, event string }{
		{"nested JSON", payload, "response.failed"},
		{"terminal JSON", `{"type":"response.failed","response":{"error":{"message":"model unavailable Bearer stream-secret","code":"model_unavailable"}}}`, ""},
	} {
		for _, excel := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/excel=%t", tc.name, excel), func(t *testing.T) {
				runAccountTestCompleteStreamErrorBody(t, tc.payload, tc.event, excel)
			})
		}
	}
}

func runAccountTestCompleteStreamErrorBody(t *testing.T, payload, event string, excel bool) {
	t.Helper()
	stream := "data: " + strings.ReplaceAll(payload, "\n", "\r\ndata: ") + "\r\n\r\n"
	if event != "" {
		stream = "event: " + event + "\r\n" + stream
	}
	c, w := excelTestContext("{}")
	var err error
	if excel {
		transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(stream))}, nil
		}}
		repo := &excelTestRepo{parent: excelTestParent()}
		svc := &AccountTestService{accountRepo: repo, httpUpstream: transport, rateLimitService: newExcelTestRateLimiter(t, repo)}
		err = svc.testOpenAIAccountConnection(c, excelTestAccount(), "gpt-5.6-sol", "hello", "default")
	} else {
		err = (&AccountTestService{}).processOpenAIStream(c, strings.NewReader(stream))
	}
	want := "Upstream response failed: " + payload
	var secrets []string
	if excel {
		secrets = append(secrets, "parent-token")
	}
	want = redactAccountTestDiagnostic(want, secrets)
	require.EqualError(t, err, want)
	events := accountTestErrorEvents(t, w.Body.String())
	if !excel {
		require.Len(t, events, 1)
	}
	failure := events[len(events)-1]
	require.Equal(t, "response_error", failure.Code)
	require.Equal(t, want, failure.Error)
	require.NotContains(t, w.Body.String(), "stream-secret")
	require.NotContains(t, w.Body.String(), `"success":true`)
}

func TestAccountTestSendEventPreservesErrorDetails(t *testing.T) {
	c, w := excelTestContext("{}")
	svc := &AccountTestService{}
	message := "upstream overloaded code=server_overloaded access_token=hidden-access state=known-state-ticket\n\t<details>" + strings.Repeat("界", 4096) + "\r\nlast line  "
	svc.sendEvent(c, TestEvent{Type: "error", Code: "response_error", Error: message, Text: message})
	svc.sendEvent(c, TestEvent{Type: "test_complete", Success: true, Error: "Account test failed", Text: message})
	events := accountTestErrorEvents(t, w.Body.String())
	require.Len(t, events, 2)
	require.Equal(t, "response_error", events[0].Code)
	require.Equal(t, events[0].Error, events[1].Error)
	require.Equal(t, events[0].Code, events[1].Code)
	require.False(t, events[1].Success)
	want := strings.ReplaceAll(message, "hidden-access", "[REDACTED]")
	require.Equal(t, want, events[1].Error)
	require.Equal(t, want, events[0].Text)
	require.Equal(t, want, events[1].Text)
}

func TestAccountTestEmptyErrorPreservesPreviousDetails(t *testing.T) {
	c, w := excelTestContext("{}")
	svc := &AccountTestService{}
	svc.sendEvent(c, TestEvent{Type: "error", Code: "upstream_http_error", Error: "Excel upstream HTTP 403: entitlement missing"})
	svc.sendEvent(c, TestEvent{Type: "error"})
	svc.sendEvent(c, TestEvent{Type: "test_complete", Success: false})
	events := accountTestErrorEvents(t, w.Body.String())
	require.Len(t, events, 3)
	for _, event := range events {
		require.Equal(t, "upstream_http_error", event.Code)
		require.Equal(t, "Excel upstream HTTP 403: entitlement missing", event.Error)
	}
}

func TestAccountTestLogRedactionAndBounds(t *testing.T) {
	for _, raw := range []string{
		"denied Bearer hidden-secret",
		"denied Authorization: Basic hidden-secret",
		"denied Cookie: session=hidden-secret; other=hidden-second",
		"denied Cookie=session=hidden-secret; other=hidden-second",
		"denied Authorization = Basic hidden-secret",
		"denied api_key='hidden-secret hidden-second'",
		"denied state=\"hidden-secret hidden-second\"",
		"denied api_key=hidden-secret access_token=hidden-second",
		"denied refresh_token=hidden-secret authorization_code=hidden-second",
		"denied x-codex-turn-state=hidden-secret ticket=hidden-second",
		"denied https://hidden-secret:hidden-second@proxy.test/path",
		"denied sk-hidden-secret",
		`{"message":"denied","authorization":"Basic hidden-secret","cookie":"session=hidden-second","code":"server_error"}`,
	} {
		t.Run(raw, func(t *testing.T) {
			c, _ := excelTestContext("{}")
			out := sanitizeAccountTestLog(c, raw)
			require.Contains(t, out, "denied")
			require.NotContains(t, out, "hidden-secret")
			require.NotContains(t, out, "hidden-second")
			if strings.Contains(raw, "server_error") {
				require.Contains(t, out, "server_error")
			}
			require.Equal(t, out, sanitizeAccountTestLog(c, out))
		})
	}
	c, _ := excelTestContext("{}")
	state := "private-state-" + strings.Repeat("s", accountTestLogLimit+100)
	c.Set(accountTestSecretsKey, []string{state})
	out := sanitizeAccountTestLog(c, "denied "+state+" after-state <script>alert(1)</script>"+strings.Repeat("界", accountTestLogLimit))
	require.Contains(t, out, "after-state")
	require.NotContains(t, out, "private-state-")
	require.NotContains(t, out, strings.Repeat("s", 20))
	require.NotContains(t, out, "<script>")
	require.LessOrEqual(t, len([]rune(out)), accountTestLogLimit)
	require.Equal(t, out, sanitizeAccountTestLog(c, out))
}
