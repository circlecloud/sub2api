package service

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Simulate a database created while the remote Excel configuration was supported.
func excelSettingsWithLegacyRows(t *testing.T) *SettingService {
	t.Helper()
	settings := excelRuntimeSettings(t, "[]", "50", "error")
	require.NoError(t, settings.settingRepo.SetMultiple(t.Context(), map[string]string{
		"openai_excel_passthrough_url":           "https://retired-excel-bridge.invalid/base/v1",
		"openai_excel_passthrough_text_enabled":  "true",
		"openai_excel_passthrough_image_enabled": "true",
	}))
	return settings
}

func TestExcelTextUsesNativeProductWithLegacyRows(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		t.Run(ingress, func(t *testing.T) {
			account := excelTestAccount()
			account.Proxy = &Proxy{ID: 7, Protocol: "http", Host: "excel-proxy.invalid", Port: 8080, Status: StatusActive}
			account.ProxyID = &account.Proxy.ID
			transport := &excelTestHTTP{do: func(req *http.Request, proxy string, id int64, concurrency int) (*http.Response, error) {
				require.Equal(t, basispointsExcelResponsesURL, req.URL.String())
				require.Equal(t, account.Proxy.URL(), proxy)
				require.Equal(t, excelTestParent().ID, id)
				require.Equal(t, excelTestParent().Concurrency, concurrency)
				require.Equal(t, "Bearer parent-token", req.Header.Get("Authorization"))
				require.Equal(t, "excel", req.Header.Get("X-OpenAI-Internal-Basispoints-Client-Editor"))
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				require.Contains(t, string(body), `"input"`)
				return excelTestSSE(t), nil
			}}
			svc := excelPublicTestService(t, transport)
			svc.accountRepo.(*excelTestRepo).route = account
			svc.settingService = excelSettingsWithLegacyRows(t)
			body := excelJSON(t, excelPublicRequest(ingress, false))
			c, w := excelTestContext(string(body))
			result, err := excelPublicForward(svc, c, account, body, ingress)
			require.NoError(t, err, w.Body.String())
			require.Equal(t, http.StatusOK, w.Code)
			require.Equal(t, excelResponsesEndpoint, result.UpstreamEndpoint)
			require.True(t, result.ResponsesFinalUsageCaptured)
			require.Equal(t, 1, transport.calls)
		})
	}
}

func TestExcelCountTokensUsesPlatformWithLegacyRows(t *testing.T) {
	for _, ingress := range []string{"responses", "messages"} {
		t.Run(ingress, func(t *testing.T) {
			account := excelTestAccount()
			transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				require.Equal(t, openaiPlatformAPIInputTokensURL, req.URL.String())
				require.Equal(t, "Bearer parent-token", req.Header.Get("Authorization"))
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"object":"response.input_tokens","input_tokens":37}`))}, nil
			}}
			svc := excelPublicTestService(t, transport)
			svc.settingService = excelSettingsWithLegacyRows(t)
			body := excelJSON(t, excelPublicRequest(ingress, false))
			c, w := excelTestContext(string(body))
			if ingress == "responses" {
				c.Request.URL.Path = "/v1/responses/input_tokens"
				require.NoError(t, svc.ForwardResponsesInputTokens(c.Request.Context(), c, account, body))
				require.JSONEq(t, `{"object":"response.input_tokens","input_tokens":37}`, w.Body.String())
			} else {
				c.Request.URL.Path = "/v1/messages/count_tokens"
				require.NoError(t, svc.ForwardCountTokensAsAnthropic(c.Request.Context(), c, account, body, ""))
				require.JSONEq(t, `{"input_tokens":37}`, w.Body.String())
			}
			require.Equal(t, http.StatusOK, w.Code)
			require.Equal(t, 1, transport.calls)
		})
	}
}

func TestExcelForwardingFailsClosedWithoutTrustedSettings(t *testing.T) {
	settings := OpenAIExcelSettings{ConfigUnavailable: true}
	transport := &excelTestHTTP{}
	svc := excelPublicTestService(t, transport)
	for _, ingress := range []string{"responses", "chat", "messages"} {
		t.Run(ingress, func(t *testing.T) {
			body := excelJSON(t, excelPublicRequest(ingress, false))
			c, w := excelTestContext(string(body))
			account := freezeExcelRequestSettings(excelTestAccount(), settings)
			result, err := excelPublicForward(svc, c, account, body, ingress)
			require.ErrorContains(t, err, "Excel configuration unavailable")
			require.Nil(t, result)
			require.Equal(t, http.StatusServiceUnavailable, w.Code)
		})
	}
	account := freezeExcelRequestSettings(excelImageAccountFixture(), settings)
	c, _ := excelTestContext("")
	result, err := svc.forwardExcelImages(c.Request.Context(), c, account, excelImageTaskFixture(), "")
	var upstreamErr *OpenAIImagesUpstreamError
	require.ErrorAs(t, err, &upstreamErr)
	require.Equal(t, http.StatusServiceUnavailable, upstreamErr.StatusCode)
	require.Nil(t, result)

	probe := &AccountTestService{}
	c, w := excelTestContext("")
	require.Error(t, probe.testExcelAccountConnection(c, account, "gpt-image-2", "draw a cat", AccountTestModeImage))
	require.Contains(t, w.Body.String(), "configuration_error")
	require.Zero(t, transport.calls)
}
