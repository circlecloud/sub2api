package service

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/iotest"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
)

func diagnosticTestContext(limit int64) (*gin.Context, *accountTestDiagnostics) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	d := &accountTestDiagnostics{limit: limit}
	c.Request = httptest.NewRequest(http.MethodPost, "https://upstream.invalid/test", nil).WithContext(context.WithValue(context.Background(), accountTestDiagnosticsKey{}, d))
	return c, d
}

func TestAccountTestDiagnosticsHTTP(t *testing.T) {
	for _, status := range []int{400, 401, 429, 500, 599} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			runAccountTestDiagnosticsHTTP(t, status, 123)
		})
	}
}

func runAccountTestDiagnosticsHTTP(t *testing.T, status, vendorBytes int) {
	t.Helper()
	c, _ := diagnosticTestContext(4 << 20)
	c.Request.Header.Set("Authorization", "Bearer exact-request-secret")
	body := " \n{\"error\":{\"message\":\"denied exact-request-secret\"},\"vendor\":\"" + strings.Repeat("x", vendorBytes) + "\",\"tail\":true}\n"
	response, err := observeAccountTestExchange(c.Request, func() (*http.Response, error) {
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	require.NoError(t, err)
	replay, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	require.Equal(t, body, string(replay))
	event := withAccountTestDiagnostics(c, TestEvent{Type: "error", Error: "API error exact-request-secret"})
	require.Equal(t, status, event.UpstreamStatusCode)
	require.NotNil(t, event.UpstreamResponseReceived)
	require.True(t, *event.UpstreamResponseReceived)
	require.Equal(t, strings.ReplaceAll(body, "exact-request-secret", "[REDACTED]"), *event.ErrorResponseBody)
	require.False(t, event.ErrorResponseBodyTruncated)
	require.NotContains(t, event.Error, "exact-request-secret")
}

func TestAccountTestDiagnosticsBoundsAndReplay(t *testing.T) {
	c, _ := diagnosticTestContext(64)
	raw := strings.Repeat("界", 100)
	response, err := observeAccountTestExchange(c.Request, func() (*http.Response, error) {
		return &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader(raw))}, nil
	})
	require.NoError(t, err)
	got, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	require.Equal(t, raw, string(got))
	event := withAccountTestDiagnostics(c, TestEvent{Type: "error"})
	require.True(t, event.ErrorResponseBodyTruncated)
	require.EqualValues(t, 64, event.ErrorResponseBodyLimit)
	require.Equal(t, raw[:64], *event.ErrorResponseBody)
}

func TestAccountTestDiagnosticsStream(t *testing.T) {
	for _, contentType := range []string{"text/event-stream", ""} {
		t.Run(contentType, func(t *testing.T) {
			c, d := diagnosticTestContext(4096)
			image := "data: {\"type\":\"response.image_generation_call.partial_image\",\"partial_image_b64\":\"" + strings.Repeat("a", 8192) + "\"}\n\n"
			failure := "event: response.failed\r\ndata: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"message\":\"bad\",\"extra\":true}}}\r\n\r\n"
			raw := image + failure
			response, err := observeAccountTestExchange(c.Request, func() (*http.Response, error) {
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {contentType}}, Body: io.NopCloser(iotest.OneByteReader(strings.NewReader(raw)))}, nil
			})
			require.NoError(t, err)
			got, err := io.ReadAll(response.Body)
			require.NoError(t, err)
			require.Equal(t, raw, string(got))
			event := withAccountTestDiagnostics(c, TestEvent{Type: "error"})
			require.Equal(t, 200, event.UpstreamStatusCode)
			require.Equal(t, failure, *event.ErrorResponseBody)
			require.False(t, event.ErrorResponseBodyTruncated)
			require.Empty(t, d.current.frame)
			require.Nil(t, withAccountTestDiagnostics(c, TestEvent{Type: "test_complete", Success: true}).ErrorResponseBody)
		})
	}
}

func TestAccountTestDiagnosticsLongErrorBeforeScannerLimit(t *testing.T) {
	c, _ := diagnosticTestContext(4 << 20)
	raw := "event: error\ndata: {\"type\":\"error\",\"custom\":\"" + strings.Repeat("x", (2<<20)+123) + "\",\"tail\":true}\n\n"
	response, err := observeAccountTestExchange(c.Request, func() (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(raw))}, nil
	})
	require.NoError(t, err)
	scanner := bufio.NewScanner(response.Body)
	for scanner.Scan() {
	}
	require.Error(t, scanner.Err())
	event := withAccountTestDiagnostics(c, TestEvent{Type: "error"})
	require.Equal(t, 200, event.UpstreamStatusCode)
	require.Equal(t, raw, *event.ErrorResponseBody)
	require.False(t, event.ErrorResponseBodyTruncated)
}

func TestAccountTestDiagnosticsNoResponseAndRetry(t *testing.T) {
	c, _ := diagnosticTestContext(4096)
	for _, status := range []int{429, 401} {
		_, err := observeAccountTestExchange(c.Request, func() (*http.Response, error) {
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("last attempt"))}, nil
		})
		require.NoError(t, err)
	}
	event := withAccountTestDiagnostics(c, TestEvent{Type: "error"})
	require.Equal(t, 401, event.UpstreamStatusCode)
	_, err := observeAccountTestExchange(c.Request, func() (*http.Response, error) { return nil, context.Canceled })
	require.ErrorIs(t, err, context.Canceled)
	event = withAccountTestDiagnostics(c, TestEvent{Type: "error"})
	require.False(t, *event.UpstreamResponseReceived)
	require.Zero(t, event.UpstreamStatusCode)
	require.Nil(t, event.ErrorResponseBody)
}

func TestAccountTestDiagnosticsPollFailure(t *testing.T) {
	c, _ := diagnosticTestContext(4096)
	first, err := observeAccountTestExchange(c.Request, func() (*http.Response, error) {
		return &http.Response{StatusCode: 202, Body: io.NopCloser(strings.NewReader(`{"id":"job"}`))}, nil
	})
	require.NoError(t, err)
	_, err = io.ReadAll(first.Body)
	require.NoError(t, err)
	request := c.Request.Clone(c.Request.Context())
	request.Method = http.MethodGet
	failed := `{"status":"failed","custom":{"diagnostic":"poll failure"}}`
	response, err := observeAccountTestExchange(request, func() (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(failed))}, nil
	})
	require.NoError(t, err)
	_, err = io.ReadAll(response.Body)
	require.NoError(t, err)
	// A later successful media fetch must not replace the failed generation poll.
	success, err := observeAccountTestExchange(request, func() (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"image/png"}}, Body: io.NopCloser(strings.NewReader("image bytes"))}, nil
	})
	require.NoError(t, err)
	_, err = io.ReadAll(success.Body)
	require.NoError(t, err)
	event := withAccountTestDiagnostics(c, TestEvent{Type: "error"})
	require.Equal(t, 200, event.UpstreamStatusCode)
	require.Equal(t, failed, *event.ErrorResponseBody)
}

func TestAccountTestDiagnosticsReadErrorAndOptIn(t *testing.T) {
	c, _ := diagnosticTestContext(4096)
	body := io.NopCloser(io.MultiReader(strings.NewReader("partial upstream body"), iotest.ErrReader(io.ErrUnexpectedEOF)))
	response, err := observeAccountTestExchange(c.Request, func() (*http.Response, error) { return &http.Response{StatusCode: 500, Body: body}, nil })
	require.NoError(t, err)
	got, err := io.ReadAll(response.Body)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	require.Equal(t, "partial upstream body", string(got))
	require.True(t, withAccountTestDiagnostics(c, TestEvent{Type: "error"}).ErrorResponseBodyTruncated)
	request := httptest.NewRequest(http.MethodPost, "https://upstream.invalid", nil)
	original := &http.Response{StatusCode: 500, Body: io.NopCloser(strings.NewReader("public body"))}
	response, err = observeAccountTestExchange(request, func() (*http.Response, error) { return original, nil })
	require.NoError(t, err)
	require.Same(t, original, response)
	require.Equal(t, original.Body, response.Body)
}

func TestAccountTestDiagnosticsSharedExcelImage(t *testing.T) {
	for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		for _, status := range []int{400, 401, 429, 500, 599} {
			t.Run(fmt.Sprintf("%s/%d", downstream, status), func(t *testing.T) {
				runAccountTestDiagnosticsSharedExcelImage(t, downstream, status, 123)
			})
		}
	}
}

func runAccountTestDiagnosticsSharedExcelImage(t *testing.T, downstream OpenAIImageProtocol, status, bodyBytes int) {
	t.Helper()
	raw := "<html>\nupstream diagnostic " + strings.Repeat("x", bodyBytes) + "\nTAIL</html>"
	transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
		return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"text/html"}}, Body: io.NopCloser(strings.NewReader(raw))}, nil
	}}
	gateway := excelImageServiceFixture(transport)
	svc := &AccountTestService{openaiGatewayService: gateway}
	c, writer := excelTestContext("{}")
	svc.initAccountTestDiagnostics(c)
	err := svc.testOpenAIImageByDownstream(c, c.Request.Context(), excelImageAccountFixture(), "gpt-image-2", "draw a cat", downstream)
	require.Error(t, err)
	events := accountTestErrorEvents(t, writer.Body.String())
	found := false
	for _, event := range events {
		if event.Type == "error" {
			found = true
			require.Equal(t, status, event.UpstreamStatusCode)
			require.True(t, *event.UpstreamResponseReceived)
			require.Equal(t, raw, *event.ErrorResponseBody)
			require.False(t, event.ErrorResponseBodyTruncated)
		}
	}
	require.True(t, found)
	require.Same(t, transport, gateway.httpUpstream)
}

func TestAccountTestDiagnosticsIsolation(t *testing.T) {
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c, _ := diagnosticTestContext(4096)
			raw := fmt.Sprintf("request-%d", i)
			_, err := observeAccountTestExchange(c.Request, func() (*http.Response, error) {
				return &http.Response{StatusCode: 500 + i, Body: io.NopCloser(strings.NewReader(raw))}, nil
			})
			if err != nil {
				t.Error(err)
				return
			}
			event := withAccountTestDiagnostics(c, TestEvent{Type: "error"})
			if event.UpstreamStatusCode != 500+i || event.ErrorResponseBody == nil || *event.ErrorResponseBody != raw {
				t.Errorf("cross-request diagnostic: %+v", event)
			}
		}(i)
	}
	wg.Wait()
}

func TestAccountTestDiagnosticsIncompleteUnclassifiedStream(t *testing.T) {
	for _, cutoff := range []bool{false, true} {
		t.Run(fmt.Sprint(cutoff), func(t *testing.T) {
			c, _ := diagnosticTestContext(64)
			raw := `data: {"vendor":"` + strings.Repeat("x", 100)
			var body io.Reader = strings.NewReader(raw + `","type":"error"}` + "\n\n")
			if !cutoff {
				raw = `data: {"vendor":"unfinished`
				body = io.MultiReader(strings.NewReader(raw), iotest.ErrReader(io.ErrUnexpectedEOF))
			}
			response, err := observeAccountTestExchange(c.Request, func() (*http.Response, error) {
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(body)}, nil
			})
			require.NoError(t, err)
			_, err = io.ReadAll(response.Body)
			if cutoff {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, io.ErrUnexpectedEOF)
			}
			event := withAccountTestDiagnostics(c, TestEvent{Type: "error"})
			require.Equal(t, 200, event.UpstreamStatusCode)
			require.Nil(t, event.ErrorResponseBody)
			require.True(t, event.ErrorResponseBodyTruncated)
			if cutoff {
				require.EqualValues(t, 64, event.ErrorResponseBodyLimit)
			} else {
				require.Zero(t, event.ErrorResponseBodyLimit)
			}
		})
	}
}

func TestAccountTestDiagnosticsFailedGETRead(t *testing.T) {
	for _, contentType := range []string{"application/json", ""} {
		for _, oversized := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/%t", contentType, oversized), func(t *testing.T) {
				c, _ := diagnosticTestContext(64)
				first, err := observeAccountTestExchange(c.Request, func() (*http.Response, error) {
					return &http.Response{StatusCode: 202, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"id":"old job"}`))}, nil
				})
				require.NoError(t, err)
				_, err = io.ReadAll(first.Body)
				require.NoError(t, err)
				request := c.Request.Clone(c.Request.Context())
				request.Method = http.MethodGet
				raw := `{"vendor":"partial`
				var source io.Reader = io.MultiReader(strings.NewReader(raw), iotest.ErrReader(io.ErrUnexpectedEOF))
				if oversized {
					raw = strings.Repeat("x", 100)
					source = strings.NewReader(raw)
				}
				response, err := observeAccountTestExchange(request, func() (*http.Response, error) {
					return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {contentType}}, Body: io.NopCloser(source)}, nil
				})
				require.NoError(t, err)
				_, err = readAccountTestResponseBody(c, response.Body)
				if oversized {
					require.ErrorIs(t, err, ErrUpstreamResponseBodyTooLarge)
				} else {
					require.ErrorIs(t, err, io.ErrUnexpectedEOF)
				}
				event := withAccountTestDiagnostics(c, TestEvent{Type: "error"})
				require.Equal(t, 200, event.UpstreamStatusCode)
				require.True(t, event.ErrorResponseBodyTruncated)
				require.Equal(t, raw[:min(len(raw), 64)], *event.ErrorResponseBody)
			})
		}
	}
}

func TestAccountTestDiagnosticsCredentialSpellings(t *testing.T) {
	raw := `{"accessToken":"new-secret","refresh-token":"refresh-secret","apiKey":"new-key","api-key":"other-key","turn_state":"new-ticket","session_id":"new-session","state":"failed","custom":"TAIL"}`
	got := redactAccountTestDiagnostic(raw, nil)
	for _, secret := range []string{"new-secret", "refresh-secret", "new-key", "other-key", "new-ticket", "new-session"} {
		require.NotContains(t, got, secret)
	}
	require.Contains(t, got, `"state":"failed"`)
	require.Contains(t, got, `"custom":"TAIL"`)
	secret := "quoted\"credential\\value"
	encoded, err := json.Marshal(map[string]string{"message": "denied " + secret, "custom": "TAIL"})
	require.NoError(t, err)
	got = redactAccountTestDiagnostic(string(encoded), []string{secret})
	require.JSONEq(t, `{"message":"denied [REDACTED]","custom":"TAIL"}`, got)
}

func TestAccountTestDiagnosticsUnknownPasswordAndTokenSSE(t *testing.T) {
	const jsonSecret = "unknown-json-credential-sentinel"
	const assignmentSecret = "unknown-assignment-credential-sentinel"
	for _, field := range []string{"password", "passwd", "pwd", "token", "PASSWORD", "Token"} {
		for _, truncated := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/truncated=%t", field, truncated), func(t *testing.T) {
				message := fmt.Sprintf("tokens quota %s=%s; retry-after-ms=2", field, assignmentSecret)
				raw := "event: error\ndata: " + fmt.Sprintf(`{"type":"tokens","code":"rate_limit_exceeded","headers":{"retry-after-ms":"2","x-ratelimit-limit-tokens":"120000"},"tokens":42,"message":%q,%q:%q}`, message, field, jsonSecret) + "\n\n"
				limit := int64(4096)
				if truncated {
					limit = int64(strings.Index(raw, jsonSecret) + len(jsonSecret) - 5)
				}
				c, d := diagnosticTestContext(limit)
				response, err := observeAccountTestExchange(c.Request, func() (*http.Response, error) {
					return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(raw))}, nil
				})
				require.NoError(t, err)
				_, err = io.ReadAll(response.Body)
				require.NoError(t, err)
				require.NoError(t, response.Body.Close())
				require.Empty(t, d.secrets, "these upstream credentials are not registered request secrets")
				captured := raw[:min(int64(len(raw)), limit)]
				title := "Stream read error: generic"
				if truncated {
					title = "Stream read error: rate_limit_exceeded " + message + " " + captured
				}
				event := withAccountTestDiagnostics(c, TestEvent{Type: "error", Error: title, Text: message + " " + captured})
				require.Equal(t, http.StatusOK, event.UpstreamStatusCode)
				require.NotNil(t, event.ErrorResponseBody)
				require.Equal(t, truncated, event.ErrorResponseBodyTruncated)
				for _, output := range []string{event.Error, event.Text, *event.ErrorResponseBody} {
					require.NotContains(t, output, "unknown-json-credential")
					require.NotContains(t, output, "unknown-assignment-credential")
					require.Contains(t, output, "rate_limit_exceeded")
					require.Contains(t, output, "tokens")
					require.Contains(t, output, "[REDACTED]")
				}
				for _, output := range []string{event.Text, *event.ErrorResponseBody} {
					require.Contains(t, output, `"type":"tokens"`)
					require.Contains(t, output, `"tokens":42`)
					require.Contains(t, output, `"retry-after-ms":"2"`)
					require.Contains(t, output, `"x-ratelimit-limit-tokens":"120000"`)
				}
				require.Contains(t, event.Error, "retry-after-ms=2")
			})
		}
	}
}

func TestAccountTestDiagnosticsQuotedAssignmentsSSE(t *testing.T) {
	const secret = "fixture-quoted-secret-sentinel"
	for _, tc := range []struct {
		name, field, open, close, value string
	}{
		{name: "single", field: "password", open: "'", close: "'", value: secret + " with spaces"},
		{name: "double", field: "token", open: `"`, close: `"`, value: secret + " with spaces"},
		{name: "escaped_double", field: "passwd", open: `\"`, close: `\"`, value: secret + " with spaces"},
		{name: "single_escaped_quote", field: "pwd", open: "'", close: "'", value: secret + `\'fixture-quote-tail`},
		{name: "double_escaped_quote", field: "password", open: `"`, close: `"`, value: secret + `\"fixture-quote-tail`},
		{name: "escaped_double_escaped_quote", field: "token", open: `\"`, close: `\"`, value: secret + `\\\"fixture-quote-tail`},
	} {
		for _, mode := range []string{"complete", "unterminated_assignment", "truncated_value", "truncated_quote_escape"} {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				message := "tokens quota retry-after-ms=2 " + tc.field + "=" + tc.open + tc.value
				if mode == "unterminated_assignment" {
					message += "\nafter=keep-diagnostic tokens=42"
				} else {
					message += tc.close + "; after=keep-diagnostic tokens=42"
				}
				encodedMessage, err := json.Marshal(message)
				require.NoError(t, err)
				raw := "event: error\ndata: " + `{"type":"tokens","code":"rate_limit_exceeded","headers":{"retry-after-ms":"2","x-ratelimit-limit-tokens":"120000"},"tokens":42,"message":` + string(encodedMessage) + `,"tail":"keep-diagnostic"}` + "\n\n"
				limit := int64(4096)
				truncated := strings.HasPrefix(mode, "truncated_")
				if mode == "truncated_value" {
					limit = int64(strings.Index(raw, secret) + len(secret) - 3)
				} else if mode == "truncated_quote_escape" {
					encodedValue, err := json.Marshal(tc.value)
					require.NoError(t, err)
					value := string(encodedValue[1 : len(encodedValue)-1])
					limit = int64(strings.Index(raw, value) + len(value) + 1)
				}
				c, d := diagnosticTestContext(limit)
				response, err := observeAccountTestExchange(c.Request, func() (*http.Response, error) {
					return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(raw))}, nil
				})
				require.NoError(t, err)
				_, err = io.ReadAll(response.Body)
				require.NoError(t, err)
				require.NoError(t, response.Body.Close())
				require.Empty(t, d.secrets)
				title := "Stream read error: generic"
				if truncated {
					title = "Stream read error: rate_limit_exceeded retry-after-ms=2 " + raw[:limit]
				}
				event := withAccountTestDiagnostics(c, TestEvent{Type: "error", Code: "request_failed", Error: title, Text: "rate_limit_exceeded " + message})
				require.Equal(t, "request_failed", event.Code)
				require.Equal(t, http.StatusOK, event.UpstreamStatusCode)
				require.NotNil(t, event.ErrorResponseBody)
				require.Equal(t, truncated, event.ErrorResponseBodyTruncated)
				for _, output := range []string{event.Error, event.Text, *event.ErrorResponseBody} {
					require.NotContains(t, output, "fixture-quoted-secret")
					require.NotContains(t, output, "fixture-quote-tail")
					require.Contains(t, output, "[REDACTED]")
					require.Contains(t, output, "rate_limit_exceeded")
					require.Contains(t, output, "tokens")
					require.Contains(t, output, "retry-after-ms")
				}
				require.Contains(t, event.Text, "after=keep-diagnostic")
				if !truncated {
					require.Contains(t, event.Error, "after=keep-diagnostic")
					payload := strings.TrimSuffix(strings.TrimPrefix(*event.ErrorResponseBody, "event: error\ndata: "), "\n\n")
					var decoded map[string]any
					require.NoError(t, json.Unmarshal([]byte(payload), &decoded))
					require.Equal(t, "rate_limit_exceeded", decoded["code"])
					require.Equal(t, "tokens", decoded["type"])
					require.Equal(t, float64(42), decoded["tokens"])
					require.Equal(t, "keep-diagnostic", decoded["tail"])
					require.Equal(t, map[string]any{"retry-after-ms": "2", "x-ratelimit-limit-tokens": "120000"}, decoded["headers"])
					require.Contains(t, decoded["message"], "after=keep-diagnostic")
				}
			})
		}
	}
}

func TestAccountTestDiagnosticsProtocols(t *testing.T) {
	protocols := []struct {
		name string
		call func(*AccountTestService, *gin.Context, *Account) error
	}{
		{"anthropic", func(s *AccountTestService, c *gin.Context, a *Account) error {
			a.Platform = PlatformAnthropic
			return s.testClaudeAccountConnection(c, a, "claude-sonnet-4-5")
		}},
		{"gemini", func(s *AccountTestService, c *gin.Context, a *Account) error {
			a.Platform = PlatformGemini
			return s.testGeminiAccountConnection(c, a, "gemini-2.5-pro", "hi")
		}},
		{"chat-completions", func(s *AccountTestService, c *gin.Context, a *Account) error {
			return s.testOpenAIChatCompletionsConnection(c, a, "gpt-4.1", "hi", "https://api.example.com", "request-secret")
		}},
		{"typesafe", func(s *AccountTestService, c *gin.Context, a *Account) error {
			a.Platform = PlatformTypeSafe
			return s.testTypeSafeAccountConnection(c, a, "hi")
		}},
	}
	for _, protocol := range protocols {
		for _, status := range []int{200, 400, 401, 429, 500, 599} {
			t.Run(fmt.Sprintf("%s/%d", protocol.name, status), func(t *testing.T) {
				body := "<html>\n" + strings.Repeat("x", 3000) + "\nTAIL request-secret</html>"
				if status == 200 {
					body = "event: error\ndata: {\"type\":\"error\",\"error\":{\"message\":\"request-secret failed\",\"custom\":\"TAIL\"}}\n\n"
				}
				transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
					return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
				}}
				svc := &AccountTestService{httpUpstream: transport, cfg: &config.Config{}}
				c, writer := excelTestContext("{}")
				svc.initAccountTestDiagnostics(c)
				account := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "request-secret", "base_url": "https://api.example.com"}}
				require.Error(t, protocol.call(svc, c, account))
				require.Equal(t, 1, transport.calls)
				events := accountTestErrorEvents(t, writer.Body.String())
				failure := events[len(events)-1]
				require.Equal(t, status, failure.UpstreamStatusCode)
				require.True(t, *failure.UpstreamResponseReceived)
				require.Equal(t, strings.ReplaceAll(body, "request-secret", "[REDACTED]"), *failure.ErrorResponseBody)
			})
		}
	}
}

func TestAccountTestDiagnosticsRedaction(t *testing.T) {
	raw := "  {\"error\":{\"message\":\"failed exact-secret\",\"authorization\":\"Bearer hidden\",\"cookie\":\"session=private\"},\"state\":\"failed\",\"code\":\"custom_code\",\"tail\":true}\n"
	want := "  {\"error\":{\"message\":\"failed [REDACTED]\",\"authorization\":\"[REDACTED]\",\"cookie\":\"[REDACTED]\"},\"state\":\"failed\",\"code\":\"custom_code\",\"tail\":true}\n"
	require.Equal(t, want, redactAccountTestDiagnostic(raw, []string{"exact-secret"}))
	c, d := diagnosticTestContext(15)
	d.secrets = []string{"private-secret-value"}
	d.current = &accountTestDiagnosticBody{owner: d, status: 401, body: []byte("denied private-"), truncated: true}
	event := withAccountTestDiagnostics(c, TestEvent{Type: "error", Error: "API returned 401: denied private-", Text: "denied private-"})
	require.Equal(t, "denied [REDACTED]", *event.ErrorResponseBody)
	require.Equal(t, "API returned 401: denied [REDACTED]", event.Error)
	require.Equal(t, "denied [REDACTED]", event.Text)
	require.Equal(t, "API returned 401: denied [REDACTED]", sanitizeAccountTestLog(c, "API returned 401: denied private-"))
}

func TestAccountTestDiagnosticsPartialCredentialLongestMatch(t *testing.T) {
	for _, tc := range []struct {
		raw     string
		secrets []string
	}{
		{"denied private-s", []string{"secret-other", "private-secret-value"}},
		{"denied private-s", []string{"private-secret-value", "secret-other"}},
		{"denied abcabc", []string{"abcabc"}},
		{"denied private-secret-value", []string{"error-other", "private-secret-value"}},
	} {
		require.Equal(t, "denied [REDACTED]", redactAccountTestDiagnosticPartial(tc.raw, tc.secrets))
	}
}

func TestAccountTestDiagnosticsTruncatedCredentialHTTPError(t *testing.T) {
	secret := "private-secret-value"
	raw := "denied " + secret + " upstream detail"
	transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
		return &http.Response{StatusCode: 401, Body: io.NopCloser(strings.NewReader(raw))}, nil
	}}
	cfg := &config.Config{}
	cfg.Gateway.UpstreamResponseReadMaxBytes = 20
	svc := &AccountTestService{httpUpstream: transport, cfg: cfg}
	c, writer := excelTestContext("{}")
	svc.initAccountTestDiagnostics(c)
	err := svc.testOpenAIChatCompletionsConnection(c, &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}, "gpt-4.1", "hi", "https://api.example.com", secret)
	require.EqualError(t, err, "Chat Completions API (/v1/chat/completions) returned 401: denied [REDACTED]")
	events := accountTestErrorEvents(t, writer.Body.String())
	failure := events[len(events)-1]
	require.True(t, failure.ErrorResponseBodyTruncated)
	require.Equal(t, "denied [REDACTED]", *failure.ErrorResponseBody)
	require.Equal(t, err.Error(), failure.Error)
	require.NotContains(t, sanitizeAccountTestLog(c, "API returned 401: "+raw[:20]), "private-")
}

func TestAccountTestDiagnosticsNestedHTTPRejectionAndReset(t *testing.T) {
	c, d := diagnosticTestContext(4096)
	c.Request.Header.Set("Authorization", "Bearer nested-request-secret")
	for _, status := range []int{422, 401} {
		raw := fmt.Sprintf(`{"error":{"code":"fixture_rejected","message":"nested-request-secret denied"},"status":%d,"vendor":{"retry":"retained"}}`, status)
		var inner *accountTestDiagnosticBody
		resp, err := observeAccountTestExchange(c.Request, func() (*http.Response, error) {
			response, err := observeAccountTestExchange(c.Request.Clone(c.Request.Context()), func() (*http.Response, error) {
				return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(raw))}, nil
			})
			require.NoError(t, err)
			inner = d.current
			body, err := io.ReadAll(response.Body)
			require.NoError(t, err)
			require.Equal(t, raw, string(body))
			require.NoError(t, response.Body.Close())
			return nil, errors.New("safe bridge rejection")
		})
		require.Error(t, err)
		require.Nil(t, resp)
		require.Same(t, inner, d.current, "a consumed inner HTTP response is authoritative for this send")
		event := withAccountTestDiagnostics(c, TestEvent{Type: "error", Error: "safe bridge rejection"})
		require.True(t, *event.UpstreamResponseReceived)
		require.Equal(t, status, event.UpstreamStatusCode)
		require.Equal(t, strings.ReplaceAll(raw, "nested-request-secret", "[REDACTED]"), *event.ErrorResponseBody)
		require.False(t, event.ErrorResponseBodyTruncated)
	}

	_, err := observeAccountTestExchange(c.Request, func() (*http.Response, error) { return nil, errors.New("new transport failure") })
	require.Error(t, err)
	event := withAccountTestDiagnostics(c, TestEvent{Type: "error", Error: "new transport failure"})
	require.False(t, *event.UpstreamResponseReceived)
	require.Zero(t, event.UpstreamStatusCode)
	require.Nil(t, event.ErrorResponseBody)

	response, err := observeAccountTestExchange(c.Request, func() (*http.Response, error) {
		return &http.Response{StatusCode: 503, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"new attempt"}}`))}, nil
	})
	require.NoError(t, err)
	require.NoError(t, response.Body.Close())
	event = withAccountTestDiagnostics(c, TestEvent{Type: "error"})
	require.Equal(t, 503, event.UpstreamStatusCode)
	require.Equal(t, `{"error":{"message":"new attempt"}}`, *event.ErrorResponseBody)
}

func TestAccountTestDiagnosticsTransportError(t *testing.T) {
	c, _ := diagnosticTestContext(4096)
	cause := errors.New("network unavailable")
	_, err := observeAccountTestExchange(c.Request, func() (*http.Response, error) { return nil, cause })
	require.ErrorIs(t, err, cause)
	event := withAccountTestDiagnostics(c, TestEvent{Type: "error"})
	require.False(t, *event.UpstreamResponseReceived)
	require.Zero(t, event.UpstreamStatusCode)
}

func TestAccountTestOpenAIBackendDiagnosticsHTTP(t *testing.T) {
	const credentials = "bearer-private cookie-private header-token-private query-token-private proxy-password-private"
	for _, test := range []struct {
		status      int
		contentType string
		body        string
	}{
		{http.StatusUnauthorized, "application/json", `{"error":{"message":"denied ` + credentials + `"},"vendor":{"retry":"later"}}`},
		{http.StatusTooManyRequests, "text/plain", "denied " + credentials + "\nretry later"},
		{http.StatusServiceUnavailable, "text/event-stream", "event: error\ndata: {\"error\":{\"message\":\"denied " + credentials + "\"}}\n\n"},
	} {
		t.Run(fmt.Sprint(test.status), func(t *testing.T) {
			c, _ := diagnosticTestContext(4096)
			request := httptest.NewRequest(http.MethodPost, openAIChatGPTConversationURL+"?access_token=query-token-private", nil).WithContext(c.Request.Context())
			request.Header.Set("Authorization", "Bearer bearer-private")
			request.Header.Set("Cookie", "session=cookie-private")
			request.Header.Set("Openai-Sentinel-Proof-Token", "header-token-private")
			client := newOpenAIImageTestReqClient(t, func(actual *http.Request) (*http.Response, error) {
				require.Same(t, request, actual)
				return &http.Response{StatusCode: test.status, Header: http.Header{"Content-Type": {test.contentType}}, Body: io.NopCloser(strings.NewReader(test.body))}, nil
			})
			wrapAccountTestOpenAIBackendDiagnostics(c.Request.Context(), client, "http://proxy-user:proxy-password-private@proxy.invalid:8080")
			response, err := client.GetTransport().RoundTrip(request)
			require.NoError(t, err)
			replay, err := io.ReadAll(response.Body)
			require.NoError(t, err)
			require.Equal(t, test.body, string(replay), "the existing backend consumer receives the complete original body")
			require.NoError(t, response.Body.Close())
			event := withAccountTestDiagnostics(c, TestEvent{Type: "error", Error: "backend rejected " + credentials})
			require.NotNil(t, event.UpstreamResponseReceived)
			require.True(t, *event.UpstreamResponseReceived)
			require.Equal(t, test.status, event.UpstreamStatusCode)
			require.NotNil(t, event.ErrorResponseBody)
			want := test.body
			for _, secret := range strings.Fields(credentials) {
				want = strings.ReplaceAll(want, secret, "[REDACTED]")
				require.NotContains(t, event.Error, secret)
			}
			require.Equal(t, want, *event.ErrorResponseBody)
			require.False(t, event.ErrorResponseBodyTruncated)
		})
	}
}

func TestAccountTestOpenAIBackendDiagnosticsSessionHeaders(t *testing.T) {
	const secret = "opaque-backend-identity-6f21842d-private"
	for _, test := range []struct {
		header      string
		contentType string
		prefix      string
		suffix      string
	}{
		{"oai-session-id", "text/plain; charset=utf-8", "backend rejected ", " for this operation"},
		{"oai-device-id", "application/json; charset=utf-8", `{"vendor":{"opaque_echo":"`, `"},"details":"request rejected"}`},
		{"chatgpt-account-id", "text/plain; charset=utf-8", "backend rejected ", " for this operation"},
	} {
		for _, truncated := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/truncated=%v", test.header, truncated), func(t *testing.T) {
				limit := int64(4096)
				if truncated {
					limit = int64(len(test.prefix) + len(secret)/2)
				}
				c, _ := diagnosticTestContext(limit)
				request := httptest.NewRequest(http.MethodPost, openAIChatGPTConversationURL, nil).WithContext(c.Request.Context())
				request.Header.Set(test.header, secret)
				raw := test.prefix + secret + test.suffix
				client := newOpenAIImageTestReqClient(t, func(actual *http.Request) (*http.Response, error) {
					require.Equal(t, secret, actual.Header.Get(test.header))
					return &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{"Content-Type": {test.contentType}}, Body: io.NopCloser(strings.NewReader(raw))}, nil
				})
				wrapAccountTestOpenAIBackendDiagnostics(c.Request.Context(), client, "")
				response, err := client.GetTransport().RoundTrip(request)
				require.NoError(t, err)
				body, err := io.ReadAll(response.Body)
				require.NoError(t, err)
				require.Equal(t, raw, string(body))
				require.NoError(t, response.Body.Close())
				message := "backend rejected " + secret
				want := strings.ReplaceAll(raw, secret, "[REDACTED]")
				if truncated {
					message = "backend rejected " + secret[:len(secret)/2]
					want = test.prefix + "[REDACTED]"
				}
				event := withAccountTestDiagnostics(c, TestEvent{Type: "error", Error: message, Text: message})
				require.Equal(t, "backend rejected [REDACTED]", event.Error)
				require.Equal(t, "backend rejected [REDACTED]", event.Text)
				require.Equal(t, want, *event.ErrorResponseBody)
				require.Equal(t, truncated, event.ErrorResponseBodyTruncated)
				require.Equal(t, http.StatusTooManyRequests, event.UpstreamStatusCode)
				require.True(t, *event.UpstreamResponseReceived)
			})
		}
	}
}

func TestAccountTestOpenAIBackendDiagnosticsStream(t *testing.T) {
	c, d := diagnosticTestContext(1024)
	request := httptest.NewRequest(http.MethodPost, openAIChatGPTConversationURL, nil).WithContext(c.Request.Context())
	request.Header.Set("Authorization", "Bearer stream-private-token")
	image := "data: {\"type\":\"response.image_generation_call.partial_image\",\"partial_image_b64\":\"" + strings.Repeat("a", 4096) + "\"}\n\n"
	failure := "event: error\ndata: {\"error\":{\"code\":\"image_quota\",\"message\":\"denied stream-private-token\"}}\n\n"
	raw := image + failure
	client := newOpenAIImageTestReqClient(t, func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(iotest.OneByteReader(strings.NewReader(raw)))}, nil
	})
	wrapAccountTestOpenAIBackendDiagnostics(c.Request.Context(), client, "")
	response, err := client.GetTransport().RoundTrip(request)
	require.NoError(t, err)
	body, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	require.Equal(t, raw, string(body))
	require.NoError(t, response.Body.Close())
	event := withAccountTestDiagnostics(c, TestEvent{Type: "error", Error: "Stream read error: stopped"})
	require.Equal(t, "image_quota: denied [REDACTED]", event.Error)
	require.Equal(t, http.StatusOK, event.UpstreamStatusCode)
	require.Equal(t, strings.ReplaceAll(failure, "stream-private-token", "[REDACTED]"), *event.ErrorResponseBody)
	require.False(t, event.ErrorResponseBodyTruncated)
	require.Empty(t, d.current.frame)
	require.LessOrEqual(t, len(d.current.body), 1024)
}

func TestAccountTestOpenAIBackendDiagnosticsStreamBoundsAndReadError(t *testing.T) {
	const limit = 128
	cause := errors.New("backend stream read failed")
	for _, tc := range []struct {
		name string
		raw  string
		err  error
	}{
		{"oversized error frame", "event: error\ndata: {\"error\":{\"message\":\"" + strings.Repeat("x", 1024) + "\"}}\n\n", nil},
		{"incomplete error frame", "event: error\ndata: {\"error\":{\"message\":\"incomplete\"}}", cause},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, d := diagnosticTestContext(limit)
			reader := io.Reader(strings.NewReader(tc.raw))
			if tc.err != nil {
				reader = io.MultiReader(reader, iotest.ErrReader(tc.err))
			}
			client := newOpenAIImageTestReqClient(t, func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream; charset=utf-8"}}, Body: io.NopCloser(reader)}, nil
			})
			wrapAccountTestOpenAIBackendDiagnostics(c.Request.Context(), client, "")
			response, err := client.GetTransport().RoundTrip(c.Request)
			require.NoError(t, err)
			body, err := io.ReadAll(response.Body)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.raw, string(body))
			require.NoError(t, response.Body.Close())
			event := withAccountTestDiagnostics(c, TestEvent{Type: "error"})
			require.Equal(t, http.StatusOK, event.UpstreamStatusCode)
			require.True(t, event.ErrorResponseBodyTruncated)
			require.Equal(t, tc.raw[:min(len(tc.raw), limit)], *event.ErrorResponseBody)
			require.LessOrEqual(t, len(d.current.body), limit)
			if tc.err != nil {
				require.Zero(t, event.ErrorResponseBodyLimit)
			} else {
				require.EqualValues(t, limit, event.ErrorResponseBodyLimit)
			}
		})
	}
}

func TestAccountTestOpenAIBackendDiagnosticsBoundsAndReplay(t *testing.T) {
	const limit = 64
	for _, size := range []int{limit, limit + 1, 4096} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			c, d := diagnosticTestContext(limit)
			raw := strings.Repeat("x", size)
			originalBody := newOpenAIImagesTrackingReadCloser(raw)
			client := newOpenAIImageTestReqClient(t, func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusBadGateway, Header: http.Header{"Content-Type": {"text/plain"}}, Body: originalBody}, nil
			})
			wrapAccountTestOpenAIBackendDiagnostics(c.Request.Context(), client, "")
			response, err := client.GetTransport().RoundTrip(c.Request)
			require.NoError(t, err)
			require.Equal(t, min(size, limit+1), originalBody.read, "only the bounded diagnostic prefix is eagerly read")
			require.False(t, originalBody.closed)
			require.Equal(t, min(size, limit), len(d.current.body))
			event := withAccountTestDiagnostics(c, TestEvent{Type: "error"})
			require.Equal(t, raw[:min(size, limit)], *event.ErrorResponseBody)
			require.Equal(t, size > limit, event.ErrorResponseBodyTruncated)
			require.EqualValues(t, limit, event.ErrorResponseBodyLimit)
			body, err := io.ReadAll(response.Body)
			require.NoError(t, err)
			require.Equal(t, raw, string(body))
			require.NoError(t, response.Body.Close())
			require.True(t, originalBody.closed)
		})
	}
}

func TestAccountTestOpenAIBackendDiagnosticsReadError(t *testing.T) {
	c, _ := diagnosticTestContext(128)
	const raw = "incomplete backend rejection"
	cause := errors.New("backend body read failed")
	client := newOpenAIImageTestReqClient(t, func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusInternalServerError, Header: http.Header{"Content-Type": {"text/plain"}}, Body: io.NopCloser(io.MultiReader(strings.NewReader(raw), iotest.ErrReader(cause)))}, nil
	})
	wrapAccountTestOpenAIBackendDiagnostics(c.Request.Context(), client, "")
	response, err := client.GetTransport().RoundTrip(c.Request)
	require.NoError(t, err, "diagnostic pre-reading must not turn a response into a transport error")
	body, err := io.ReadAll(response.Body)
	require.ErrorIs(t, err, cause)
	require.Equal(t, raw, string(body))
	event := withAccountTestDiagnostics(c, TestEvent{Type: "error"})
	require.Equal(t, http.StatusInternalServerError, event.UpstreamStatusCode)
	require.Equal(t, raw, *event.ErrorResponseBody)
	require.True(t, event.ErrorResponseBodyTruncated)
	require.Zero(t, event.ErrorResponseBodyLimit, "an early read failure is not a diagnostic size limit")
}

func TestAccountTestOpenAIBackendDiagnosticsTruncatedCredentials(t *testing.T) {
	for _, secret := range []string{
		"authorization-private-value", "cookie-private-value", "sentinel-private-value", "query-private-value", "proxy-password-private-value", "proxy-user:proxy-password-private-value",
	} {
		t.Run(secret, func(t *testing.T) {
			prefix := "denied "
			limit := int64(len(prefix) + len(secret)/2)
			c, _ := diagnosticTestContext(limit)
			request := httptest.NewRequest(http.MethodPost, openAIChatGPTConversationURL+"?token=query-private-value", nil).WithContext(c.Request.Context())
			request.Header.Set("Authorization", "Bearer authorization-private-value")
			request.Header.Set("Cookie", "session=cookie-private-value")
			request.Header.Set("Openai-Sentinel-Proof-Token", "sentinel-private-value")
			raw := prefix + secret + " upstream rejection details"
			client := newOpenAIImageTestReqClient(t, func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusUnauthorized, Header: http.Header{"Content-Type": {"text/plain"}}, Body: io.NopCloser(strings.NewReader(raw))}, nil
			})
			wrapAccountTestOpenAIBackendDiagnostics(c.Request.Context(), client, "http://proxy-user:proxy-password-private-value@proxy.invalid:8080")
			response, err := client.GetTransport().RoundTrip(request)
			require.NoError(t, err)
			body, err := io.ReadAll(response.Body)
			require.NoError(t, err)
			require.Equal(t, raw, string(body))
			event := withAccountTestDiagnostics(c, TestEvent{Type: "error", Error: raw[:limit], Text: raw[:limit]})
			require.Equal(t, "denied [REDACTED]", *event.ErrorResponseBody)
			require.Equal(t, "denied [REDACTED]", event.Error)
			require.Equal(t, "denied [REDACTED]", event.Text)
			require.True(t, event.ErrorResponseBodyTruncated)
			require.Equal(t, limit, event.ErrorResponseBodyLimit)
		})
	}
}

func TestAccountTestOpenAIBackendDiagnosticsAuxiliaryResponses(t *testing.T) {
	for _, endpoint := range []string{openAIChatGPTStartURL, openAIChatGPTChatRequirementsURL, openAIChatGPTConversationInitURL, openAIChatGPTConversationPrepareURL} {
		for _, test := range []struct {
			status          int
			previousFailure bool
		}{
			{http.StatusOK, false},
			{http.StatusOK, true},
			{http.StatusTooManyRequests, true},
		} {
			t.Run(fmt.Sprintf("%s/%d/previous=%v", endpoint, test.status, test.previousFailure), func(t *testing.T) {
				c, d := diagnosticTestContext(4096)
				if test.previousFailure {
					d.current = &accountTestDiagnosticBody{owner: d, status: http.StatusBadGateway, body: []byte("earlier image rejection"), failure: true}
				}
				previous := d.current
				request := httptest.NewRequest(http.MethodPost, endpoint+"?access_token=setup-query-private", nil).WithContext(c.Request.Context())
				message, wantMessage := "", ""
				if endpoint == openAIChatGPTConversationInitURL && test.status == http.StatusOK && !test.previousFailure {
					request.Header.Set("Oai-Session-Id", "setup-session-private")
					request.Header.Set("Openai-Sentinel-Proof-Token", "setup-sentinel-private")
					message, wantMessage = "setup-session-private setup-sentinel-private setup-query-private setup-proxy-private", "[REDACTED] [REDACTED] [REDACTED] [REDACTED]"
				}
				const raw = `{"setup":"success","token":"setup-token","description":"setup response"}`
				originalBody := newOpenAIImagesTrackingReadCloser(raw)
				client := newOpenAIImageTestReqClient(t, func(actual *http.Request) (*http.Response, error) {
					require.Same(t, request, actual)
					require.Nil(t, actual.Context().Value(accountTestOpenAIBackendAuxiliaryKey{}), "the private observation marker does not change the outbound request")
					return &http.Response{StatusCode: test.status, Header: http.Header{"Content-Type": {"application/json"}}, Body: originalBody}, nil
				})
				wrapAccountTestOpenAIBackendDiagnostics(c.Request.Context(), client, "http://setup-user:setup-proxy-private@proxy.invalid:8080")
				client.GetTransport().WrapRoundTripFunc(func(rt http.RoundTripper) req.HttpRoundTripFunc {
					return func(request *http.Request) (*http.Response, error) {
						response, err := rt.RoundTrip(request)
						if test.status == http.StatusOK {
							require.NoError(t, err)
							// Check diagnostics before req applies its own charset reader.
							require.Same(t, originalBody, response.Body)
						}
						return response, err
					}
				})
				response, err := client.GetTransport().RoundTrip(request)
				require.NoError(t, err)
				if test.status == http.StatusOK {
					require.Zero(t, originalBody.read)
					require.True(t, previous == d.current)
				}
				body, err := io.ReadAll(response.Body)
				require.NoError(t, err)
				require.Equal(t, raw, string(body))
				require.NoError(t, response.Body.Close())
				event := withAccountTestDiagnostics(c, TestEvent{Type: "error", Error: message})
				require.Equal(t, wantMessage, event.Error)
				if test.status == http.StatusOK {
					require.True(t, previous == d.current)
					if test.previousFailure {
						require.Equal(t, http.StatusBadGateway, event.UpstreamStatusCode)
						require.Equal(t, "earlier image rejection", *event.ErrorResponseBody)
					} else {
						require.Nil(t, event.UpstreamResponseReceived)
						require.Nil(t, event.ErrorResponseBody)
					}
				} else {
					require.Equal(t, test.status, event.UpstreamStatusCode)
					require.True(t, *event.UpstreamResponseReceived)
					require.Contains(t, *event.ErrorResponseBody, "setup response")
				}
			})
		}
	}
}

func TestAccountTestOpenAIBackendDiagnosticsAuxiliaryScope(t *testing.T) {
	t.Run("unmarked observer keeps existing response policy", func(t *testing.T) {
		c, d := diagnosticTestContext(4096)
		request := httptest.NewRequest(http.MethodPost, openAIChatGPTConversationPrepareURL, nil).WithContext(c.Request.Context())
		response, err := observeAccountTestDiagnostics(request, func() (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"ready":true}`))}, nil
		})
		require.NoError(t, err)
		require.NotNil(t, d.current)
		_, err = io.ReadAll(response.Body)
		require.NoError(t, err)
		require.Equal(t, `{"ready":true}`, *withAccountTestDiagnostics(c, TestEvent{Type: "error"}).ErrorResponseBody)
	})
	t.Run("explicit urls only", func(t *testing.T) {
		for _, endpoint := range []string{
			"https://upstream.invalid/backend-api/conversation/init",
			openAIChatGPTConversationPrepareURL + "/other",
			openAIChatGPTConversationURL,
			"https://chatgpt.com/backend-api/conversation/job-id",
		} {
			request := httptest.NewRequest(http.MethodPost, endpoint, nil)
			require.False(t, isAccountTestOpenAIBackendAuxiliaryRequest(request), endpoint)
		}
		require.False(t, isAccountTestOpenAIBackendAuxiliaryRequest(nil))
		require.False(t, isAccountTestOpenAIBackendAuxiliaryRequest(&http.Request{}))
	})
	t.Run("init test endpoint", func(t *testing.T) {
		const endpoint = "http://127.0.0.1:12345/backend-api/conversation/init"
		restore := openAIChatGPTConversationInitURLForTest(endpoint)
		t.Cleanup(restore)
		require.True(t, isAccountTestOpenAIBackendAuxiliaryRequest(httptest.NewRequest(http.MethodPost, endpoint+"?probe=1", nil)))
	})
}

func TestAccountTestOpenAIBackendDiagnosticsOptIn(t *testing.T) {
	for _, install := range []struct {
		name string
		ctx  context.Context
	}{
		{"nil", nil},
		{"public", context.Background()},
		{"wrong diagnostic value", context.WithValue(context.Background(), accountTestDiagnosticsKey{}, "not diagnostics")},
		{"nil diagnostic value", context.WithValue(context.Background(), accountTestDiagnosticsKey{}, (*accountTestDiagnostics)(nil))},
	} {
		t.Run(install.name, func(t *testing.T) {
			c, d := diagnosticTestContext(4096)
			c.Request.Header.Set("Authorization", "Bearer request-private")
			originalBody := newOpenAIImagesTrackingReadCloser("public body")
			original := &http.Response{StatusCode: http.StatusUnauthorized, Body: originalBody}
			client := newOpenAIImageTestReqClient(t, func(request *http.Request) (*http.Response, error) {
				require.Same(t, c.Request, request)
				return original, nil
			})
			wrapAccountTestOpenAIBackendDiagnostics(install.ctx, client, "http://user:password@proxy.invalid")
			// Even a subsequent test-context request is not observed when the
			// installation context opted out: no middleware was installed.
			response, err := client.GetTransport().RoundTrip(c.Request)
			require.NoError(t, err)
			require.Same(t, original, response)
			require.Same(t, originalBody, response.Body)
			require.Zero(t, originalBody.read)
			require.Nil(t, d.current)
			require.Empty(t, d.secrets)
		})
	}
	wrapAccountTestOpenAIBackendDiagnostics(context.Background(), nil, "")
	c, _ := diagnosticTestContext(4096)
	wrapAccountTestOpenAIBackendDiagnostics(c.Request.Context(), nil, "")
	wrapAccountTestOpenAIBackendDiagnostics(c.Request.Context(), &req.Client{}, "")
}

func TestAccountTestOpenAIBackendDiagnosticsRequestContext(t *testing.T) {
	installer, installed := diagnosticTestContext(4096)
	consumer, current := diagnosticTestContext(4096)
	public := httptest.NewRequest(http.MethodPost, openAIChatGPTConversationURL, nil)
	var originalBody *openAIImagesTrackingReadCloser
	client := newOpenAIImageTestReqClient(t, func(*http.Request) (*http.Response, error) {
		originalBody = newOpenAIImagesTrackingReadCloser("backend rejection")
		return &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{"Content-Type": {"application/json"}}, Body: originalBody}, nil
	})
	wrapAccountTestOpenAIBackendDiagnostics(installer.Request.Context(), client, "http://proxy-user:proxy-secret@proxy.invalid")
	client.GetTransport().WrapRoundTripFunc(func(rt http.RoundTripper) req.HttpRoundTripFunc {
		return func(request *http.Request) (*http.Response, error) {
			response, err := rt.RoundTrip(request)
			if request == public {
				require.NoError(t, err)
				// Only diagnostics, not req's later charset conversion, must preserve identity.
				require.Same(t, originalBody, response.Body)
			}
			return response, err
		}
	})
	response, err := client.GetTransport().RoundTrip(public)
	require.NoError(t, err)
	require.NotNil(t, response)
	require.Zero(t, originalBody.read)
	require.Nil(t, installed.current)
	require.Empty(t, installed.secrets)
	response, err = client.GetTransport().RoundTrip(consumer.Request)
	require.NoError(t, err)
	body, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	require.Equal(t, "backend rejection", string(body))
	require.Nil(t, installed.current)
	require.Empty(t, installed.secrets)
	require.NotNil(t, current.current)
	require.Contains(t, current.secrets, "proxy-secret")
	require.Equal(t, http.StatusTooManyRequests, withAccountTestDiagnostics(consumer, TestEvent{Type: "error"}).UpstreamStatusCode)
}

func TestAccountTestOpenAIBackendDiagnosticsTransportFailure(t *testing.T) {
	c, _ := diagnosticTestContext(4096)
	cause := errors.New("backend transport failed")
	var actual *http.Request
	client := newOpenAIImageTestReqClient(t, func(request *http.Request) (*http.Response, error) {
		actual = request
		return nil, cause
	})
	wrapAccountTestOpenAIBackendDiagnostics(c.Request.Context(), client, "")
	response, err := client.GetTransport().RoundTrip(c.Request)
	require.Nil(t, response)
	require.ErrorIs(t, err, cause)
	require.Same(t, c.Request, actual)
	event := withAccountTestDiagnostics(c, TestEvent{Type: "error"})
	require.NotNil(t, event.UpstreamResponseReceived)
	require.False(t, *event.UpstreamResponseReceived)
	require.Zero(t, event.UpstreamStatusCode)
	require.Nil(t, event.ErrorResponseBody)
	response, err = client.GetTransport().RoundTrip(nil)
	require.Nil(t, response)
	require.ErrorIs(t, err, cause)
	require.Nil(t, actual)
}

func TestAccountTestOpenAIImageErrorMessage(t *testing.T) {
	plain := errors.New("original image failure")
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"nil", nil, ""},
		{"plain", plain, plain.Error()},
		{"wrapped plain", fmt.Errorf("forward: %w", plain), "forward: original image failure"},
		{"client message", &UpstreamFailoverError{StatusCode: 429, ClientMessage: "specific quota reason"}, "specific quota reason"},
		{"wrapped client message", fmt.Errorf("forward: %w", &UpstreamFailoverError{StatusCode: 429, ClientMessage: "specific quota reason"}), "specific quota reason"},
		{"empty client message", &UpstreamFailoverError{StatusCode: 429}, "upstream error: 429 (failover)"},
		{"blank client message", &UpstreamFailoverError{StatusCode: 429, ClientMessage: "  \t"}, "upstream error: 429 (failover)"},
		{"wrapped fallback", fmt.Errorf("forward: %w", &UpstreamFailoverError{StatusCode: 503}), "forward: upstream error: 503 (failover)"},
		{"typed nil failover", (*UpstreamFailoverError)(nil), "upstream error: 0 (failover)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, accountTestOpenAIImageErrorMessage(nil, tc.err))
			require.Equal(t, tc.want, accountTestOpenAIImageErrorMessage(&gin.Context{}, tc.err))
		})
	}
	local := &UpstreamFailoverError{StatusCode: http.StatusTooManyRequests, Origin: GatewayFailureOriginLocal, ClientMessage: "本地配额预检"}
	require.Equal(t, local.ClientMessage, accountTestOpenAIImageErrorMessage(nil, local))
	require.Equal(t, local.ClientMessage, accountTestOpenAIImageErrorMessage(&gin.Context{}, local))
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/test", nil)
	require.Equal(t, local.ClientMessage, accountTestOpenAIImageErrorMessage(c, local))
}

func TestAccountTestOpenAIImageErrorMessageLocalDiagnostics(t *testing.T) {
	for _, hasMessage := range []bool{false, true} {
		t.Run(fmt.Sprintf("client_message=%v", hasMessage), func(t *testing.T) {
			c, d := diagnosticTestContext(16)
			c.Request.Header.Set("Authorization", "Bearer remembered-private")
			c.Request.Header.Set("Oai-Session-Id", "remembered-session-private")
			client := newOpenAIImageTestReqClient(t, func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{"Content-Type": {"text/plain"}}, Body: io.NopCloser(strings.NewReader("earlier upstream rejection longer than diagnostic limit"))}, nil
			})
			wrapAccountTestOpenAIBackendDiagnostics(c.Request.Context(), client, "http://user:remembered-proxy-private@proxy.invalid")
			response, err := client.GetTransport().RoundTrip(c.Request)
			require.NoError(t, err)
			require.NoError(t, response.Body.Close())
			require.NotNil(t, d.current)
			require.True(t, d.current.truncated)
			secrets := append([]string(nil), d.secrets...)
			local := &UpstreamFailoverError{StatusCode: http.StatusTooManyRequests, Origin: GatewayFailureOriginLocal, Phase: "chatgpt_init", Reason: "image_quota_precheck"}
			if hasMessage {
				local.ClientMessage = "本地配额预检 image_gen requested=1 remaining=0 remembered-private remembered-proxy-private remembered-session-private"
			}
			failure := fmt.Errorf("image forward: %w", local)
			message := accountTestOpenAIImageErrorMessage(c, failure)
			if hasMessage {
				require.Equal(t, local.ClientMessage, message)
			} else {
				require.Equal(t, failure.Error(), message)
			}
			require.Nil(t, d.current)
			require.Equal(t, secrets, d.secrets)
			require.Empty(t, local.ResponseBody, "a local 429 does not fabricate an upstream HTTP response")
			event := withAccountTestDiagnostics(c, TestEvent{Type: "error", Error: message})
			require.Nil(t, event.UpstreamResponseReceived)
			require.Zero(t, event.UpstreamStatusCode)
			require.Nil(t, event.ErrorResponseBody)
			require.False(t, event.ErrorResponseBodyTruncated)
			require.Zero(t, event.ErrorResponseBodyLimit)
			require.NotContains(t, event.Error, "remembered-private")
			require.NotContains(t, event.Error, "remembered-proxy-private")
			require.NotContains(t, event.Error, "remembered-session-private")
		})
	}
}

func TestAccountTestOpenAIImageErrorMessagePreservesUpstreamDiagnostics(t *testing.T) {
	c, d := diagnosticTestContext(16)
	d.current = &accountTestDiagnosticBody{owner: d, status: http.StatusServiceUnavailable, body: []byte("backend body par"), truncated: true, failure: true}
	previous := d.current
	upstream := &UpstreamFailoverError{StatusCode: http.StatusServiceUnavailable, Origin: GatewayFailureOriginUpstream, ClientMessage: "specific backend failure"}
	message := accountTestOpenAIImageErrorMessage(c, fmt.Errorf("forward: %w", upstream))
	require.Equal(t, upstream.ClientMessage, message)
	require.Same(t, previous, d.current)
	event := withAccountTestDiagnostics(c, TestEvent{Type: "error", Error: message})
	require.Equal(t, http.StatusServiceUnavailable, event.UpstreamStatusCode)
	require.True(t, *event.UpstreamResponseReceived)
	require.Equal(t, "backend body par", *event.ErrorResponseBody)
	require.True(t, event.ErrorResponseBodyTruncated)
	require.EqualValues(t, 16, event.ErrorResponseBodyLimit)
}
