package service

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestExcelErrorRedactorPreservesOrdinaryFields(t *testing.T) {
	const credential = "OPAQUE_CREDENTIAL_SENTINEL_7fc9"
	redactor := newExcelErrorRedactor(append([]string{"Bearer " + credential}, excelErrorHeaderCredentials(http.Header{"Cookie": {`session="COOKIE_SENTINEL_7fc9"`}})...)...)
	detail := map[string]any{
		"type": "workbook_error", "code": "workbook_locked", "param": "sheet", "message": "Workbook is temporarily locked. See https://support.example.invalid/help. " + credential,
		"metadata": map[string]any{"safe": "keep", "nested": []any{map[string]any{"Authorization": credential, "aPi_KeY": credential, "refresh-token": credential, "cookie": "COOKIE_SENTINEL_7fc9", "ordinary": credential, "stack": credential}}},
		"rawbody":  credential, "stack": credential, "cause": credential,
	}
	for _, payload := range []map[string]any{detail, {"type": "error", "error": detail}, {"type": "response.failed", "response": map[string]any{"error": detail}}} {
		public := redactor.redact(excelSafeErrorDetail(payload)).(map[string]any)
		wire := string(excelJSON(t, public))
		require.Equal(t, "workbook_error", public["type"])
		require.Equal(t, "workbook_locked", public["code"])
		require.Equal(t, "sheet", public["param"])
		require.Contains(t, wire, "Workbook is temporarily locked.")
		require.Contains(t, wire, "https://support.example.invalid/help")
		require.Contains(t, wire, `"safe":"keep"`)
		for _, secret := range []string{credential, "COOKIE_SENTINEL_7fc9", `"rawbody"`, `"stack"`, `"cause"`} {
			require.NotContains(t, wire, secret)
		}
	}
	escaped := []byte(`{"error":{"message":"\u004fPAQUE_CREDENTIAL_SENTINEL_7fc9","metadata":{"access_token":"OPAQUE_CREDENTIAL_SENTINEL_7fc9"}}}`)
	require.NotContains(t, string(redactor.bytes(escaped)), credential)
	for _, token := range []string{"Bearer SYNTHETIC_BEARER_TOKEN", "Basic ZmljdGlvbjpwYXNz", "AgentAssertion synthetic-assertion", "sk-synthetic-api-key", "eyJhbGciOiJub25lIn0.c3ludGhldGlj.c2ln", "access_token=synthetic-access", "Cookie: session=synthetic-cookie"} {
		clean := (*excelErrorRedactor)(nil).text("Workbook locked. " + token)
		require.Contains(t, clean, "Workbook locked.")
		require.NotContains(t, clean, strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(token, "Bearer "), "Basic "), "AgentAssertion "))
	}
}

func TestExcelErrorRedactorQuotedCookieAndBasicPadding(t *testing.T) {
	const cookie = "OPAQUE_COOKIE_SENTINEL_81ea"
	const basic = "dXNlcjpwYXNzd29yZA=="
	redactor := newExcelErrorRedactor(excelErrorHeaderCredentials(http.Header{"Cookie": {`session="` + cookie + `"`}, "Authorization": {"Basic " + basic}})...)
	require.Equal(t, "Workbook locked: [redacted]", redactor.text("Workbook locked: "+cookie))
	require.Equal(t, "a=b", redactor.text("a=b"))
	require.Equal(t, "[redacted]", redactor.text(basic))
}

func TestExcelPublicQuotedCookieCredentialRedaction(t *testing.T) {
	const cookie = "OPAQUE_QUOTED_COOKIE_SENTINEL_f1a8"
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
				response := excelCompletedResponse([]any{})
				response["status"], response["error"] = "failed", map[string]any{"message": "Workbook locked: " + cookie + " a=b"}
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(excelFrame(t, map[string]any{"type": "response.failed", "response": response})))}, nil
			}}
			account := excelTestAccount()
			raw := excelJSON(t, excelPublicRequest("responses", stream))
			c, w := excelTestContext(string(raw))
			c.Request.Header.Set("Cookie", `session="`+cookie+`"`)
			c.Request.Header.Set("Authorization", "Basic dXNlcjpwYXNzd29yZA==")
			_, err := excelPublicForward(excelPublicTestService(t, transport), c, account, raw, "responses")
			require.Error(t, err)
			require.NotContains(t, w.Body.String(), cookie)
			require.Contains(t, w.Body.String(), "Workbook locked")
			require.Contains(t, w.Body.String(), "a=b")
		})
	}
}

func TestExcelFailureRedactionKeepsSuccessfulToolBytes(t *testing.T) {
	const credential = "BUSINESS_VALUE_SENTINEL"
	schema := map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object", "properties": map[string]any{"access_token": map[string]any{"type": "string", "const": credential}}}}
	output := []any{map[string]any{"type": "function_call", "name": "lookup", "arguments": `{"access_token":"BUSINESS_VALUE_SENTINEL"}`}}
	success := map[string]any{"type": "response.completed", "response": map[string]any{"status": "completed", "output": output, "tools": []any{schema}, "usage": excelMeasuredUsage()}}
	redactor := newExcelErrorRedactor(credential)
	before := excelJSON(t, success)
	require.Equal(t, before, excelJSON(t, redactor.publicEnvelope(success)))
	failed := map[string]any{"type": "response.failed", "response": map[string]any{"status": "failed", "output": []any{}, "tools": []any{schema}, "error": map[string]any{"message": credential}}}
	public := redactor.publicEnvelope(failed)
	tools := gjson.GetBytes(excelJSON(t, public), "response.tools")
	require.True(t, tools.IsArray())
	require.Equal(t, "lookup", tools.Get("0.name").String())
	require.Equal(t, "object", tools.Get("0.parameters.type").String())
	require.Equal(t, "string", tools.Get("0.parameters.properties.access_token.type").String())
	require.Equal(t, "[redacted]", tools.Get("0.parameters.properties.access_token.const").String())
	require.NotContains(t, tools.Raw, credential)
	require.Equal(t, "[redacted]", gjson.GetBytes(excelJSON(t, public), "response.error.message").String())
}

func TestExcelFailedToolSchemaRedactsRequestCredentials(t *testing.T) {
	const credential = "SCHEMA_HEADER_CREDENTIAL_SENTINEL_e48c"
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprint(stream), func(t *testing.T) {
			transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
				response := excelCompletedResponse([]any{})
				response["status"], response["error"], response["tools"] = "failed", map[string]any{"message": "Workbook locked"}, []any{}
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(excelFrame(t, map[string]any{"type": "response.failed", "response": response})))}, nil
			}}
			payload := excelPublicRequest("responses", stream)
			payload["tools"] = []any{map[string]any{"type": "function", "name": "lookup", "description": "credential " + credential, "parameters": map[string]any{"type": "object", "properties": map[string]any{"access_token": map[string]any{"type": "string"}, "password": map[string]any{"type": "string", "default": credential}}}}}
			raw := excelJSON(t, payload)
			c, w := excelTestContext(string(raw))
			c.Request.Header.Set("Authorization", "Bearer "+credential)
			result, err := excelPublicForward(excelPublicTestService(t, transport), c, excelTestAccount(), raw, "responses")
			require.Error(t, err)
			require.NotContains(t, w.Body.String(), credential)
			response := w.Body.Bytes()
			if stream {
				forEachOpenAISSEFrame(w.Body.String(), func(kind string, payload []byte) {
					if kind == "response.failed" {
						response = []byte(gjson.GetBytes(payload, "response").Raw)
					}
				})
			}
			require.Equal(t, "lookup", gjson.GetBytes(response, "tools.0.name").String())
			require.Equal(t, "string", gjson.GetBytes(response, "tools.0.parameters.properties.access_token.type").String())
			require.Equal(t, "string", gjson.GetBytes(response, "tools.0.parameters.properties.password.type").String())
			require.Equal(t, "[redacted]", gjson.GetBytes(response, "tools.0.parameters.properties.password.default").String())
			require.True(t, result.HasExcelBillableUsage(), "failure still retains measured upstream usage")
		})
	}
}

func TestExcelHTTPErrorSafeDecodeAndHeaders(t *testing.T) {
	const credential = "HTTP_CREDENTIAL_SENTINEL_4ab9"
	for _, kind := range []string{"json", "text", "gzip", "oversize", "invalid_utf8", "bad_json", "unsupported_encoding"} {
		t.Run(kind, func(t *testing.T) {
			body := []byte(`{"error":{"type":"workbook_error","code":"locked","param":null,"message":"Workbook locked. HTTP_CREDENTIAL_SENTINEL_4ab9","metadata":{"safe":"keep","Access_Token":"HTTP_CREDENTIAL_SENTINEL_4ab9"},"stack":"HTTP_CREDENTIAL_SENTINEL_4ab9"}}`)
			header := http.Header{"Content-Type": {"application/json"}, "Retry-After": {"4"}, "X-Request-Id": {"request-public"}, "Set-Cookie": {"session=" + credential}, "Authorization": {"Bearer " + credential}, "Content-Length": {"99"}}
			safe := true
			switch kind {
			case "text":
				body = []byte("Workbook locked. " + credential)
				header.Set("Content-Type", "text/plain; charset=utf-8")
			case "gzip":
				var compressed bytes.Buffer
				writer := gzip.NewWriter(&compressed)
				_, err := writer.Write(body)
				require.NoError(t, err)
				require.NoError(t, writer.Close())
				body = compressed.Bytes()
				header.Set("Content-Encoding", "gzip")
			case "oversize":
				body = bytes.Repeat([]byte("A"), excelPublicHTTPErrorBodyLimit+1)
				safe = false
			case "invalid_utf8":
				body = []byte{0xff, 0xfe}
				header.Set("Content-Type", "text/plain")
				safe = false
			case "bad_json":
				body = []byte(`{"error":`)
				safe = false
			case "unsupported_encoding":
				header.Set("Content-Encoding", "br")
				safe = false
			}
			c, w := newOpenAIUpstreamErrorTestContext(t)
			c.Request.Header.Set("Authorization", "Bearer "+credential)
			resp := &http.Response{StatusCode: 503, Header: header, Body: io.NopCloser(bytes.NewReader(body))}
			_, err := (&OpenAIGatewayService{}).handleExcelHTTPError(context.Background(), resp, c, excelTestAccount(), excelTestParent(), "gpt-5.6-sol", "responses")
			require.Error(t, err)
			require.Equal(t, 503, w.Code)
			require.Equal(t, "4", w.Header().Get("Retry-After"))
			require.Equal(t, "request-public", w.Header().Get("X-Request-Id"))
			for _, name := range []string{"Authorization", "Set-Cookie", "Content-Encoding", "Content-Length", "Connection", "Transfer-Encoding"} {
				require.Empty(t, w.Header().Get(name))
			}
			require.NotContains(t, w.Body.String(), credential)
			require.True(t, gjson.ValidBytes(w.Body.Bytes()))
			if safe {
				require.Contains(t, w.Body.String(), "Workbook locked.")
			} else {
				require.Contains(t, w.Body.String(), excelPublicFailureMessage)
			}
			if kind == "json" || kind == "gzip" {
				require.Equal(t, "workbook_error", gjson.Get(w.Body.String(), "error.type").String())
				require.Equal(t, "locked", gjson.Get(w.Body.String(), "error.code").String())
				require.Equal(t, gjson.Null, gjson.Get(w.Body.String(), "error.param").Type)
				require.Contains(t, w.Body.String(), `"safe":"keep"`)
			}
		})
	}
	headers := excelSafeRetryHeaders(map[string]any{"headers": map[string]any{"Connection": "Retry-After, X-Request-Id", "Retry-After": "4", "X-Request-Id": "hidden", "Retry-After-Ms": "2.5", "Set-Cookie": "hidden", "Authorization": "hidden"}})
	require.Empty(t, headers.Get("Retry-After"))
	require.Empty(t, headers.Get("X-Request-Id"))
	require.Equal(t, "2.5", headers.Get("Retry-After-Ms"))
	require.Len(t, headers, 1)
}

func TestExcelPublicErrorOriginalAndCredentialsAcrossEntrypoints(t *testing.T) {
	const credential = "CLIENT_CREDENTIAL_SENTINEL_d748"
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, stream := range []bool{false, true} {
			for _, failure := range []string{"http", "failed", "incomplete", "error_eof"} {
				t.Run(fmt.Sprintf("%s/stream=%t/%s", ingress, stream, failure), func(t *testing.T) {
					detail := map[string]any{"type": "workbook_error", "code": "locked", "param": "sheet", "message": "Workbook is temporarily locked: " + credential + " parent-token", "metadata": map[string]any{"safe": "keep", "nested": map[string]any{"Authorization": credential, "refresh_token": credential}}, "stack": credential}
					transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
						status := 200
						header := http.Header{"Content-Type": {"text/event-stream"}}
						var wire string
						if failure == "http" {
							status = 400
							header.Set("Content-Type", "application/json")
							wire = string(excelJSON(t, map[string]any{"error": detail}))
						} else if failure == "error_eof" {
							wire = excelFrame(t, map[string]any{"type": "error", "error": detail, "response": map[string]any{"retryable": false}})
						} else {
							response := excelCompletedResponse([]any{})
							response["status"], response["error"], response["retryable"] = failure, detail, false
							if failure == "incomplete" {
								response["incomplete_details"] = map[string]any{"reason": "max_output_tokens"}
							}
							wire = excelFrame(t, map[string]any{"type": "response." + failure, "response": response})
						}
						return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(wire))}, nil
					}}
					svc := excelPublicTestService(t, transport)
					svc.settingService = excelConfiguredRetries(t, "[]", "[]", "[]")
					account := excelTestAccount()
					raw := excelJSON(t, excelPublicRequest(ingress, stream))
					c, w := excelTestContext(string(raw))
					c.Request.Header.Set("Authorization", "Bearer "+credential)
					result, err := excelPublicForward(svc, c, account, raw, ingress)
					if failure != "incomplete" || ingress == "responses" {
						require.Error(t, err)
					}
					require.Equal(t, 1, transport.calls)
					require.NotContains(t, w.Body.String(), credential)
					require.NotContains(t, w.Body.String(), "parent-token")
					require.NotContains(t, w.Body.String(), `"stack"`)
					if failure != "incomplete" || ingress == "responses" {
						require.Contains(t, w.Body.String(), "Workbook is temporarily locked")
					} else {
						// Compatibility protocols represent bounded truncation with
						// their existing length/max_tokens completion status.
						require.NoError(t, err)
					}
					if failure == "http" {
						require.Equal(t, 400, w.Code)
					}
					if result != nil {
						require.False(t, result.StreamCompleted)
					}
				})
			}
		}
	}
}
