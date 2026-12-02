//go:build unit

package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestIntelligenceExcelPayloadProductionParity(t *testing.T) {
	parent := excelTestParent()
	account, err := ComposeExcelShadowRuntimeAccount(excelTestAccount(), parent)
	require.NoError(t, err)
	account.Credentials["model_mapping"] = map[string]any{"gpt-5.4": "gpt-5.6-sol"}
	settings := defaultOpenAIExcelSettings()
	settings.ContextCompactThreshold = 12345
	rule := OpenAIIntelligenceDetectionRule{Question: "synthetic prompt"}
	payload, err := intelligencePayload("gpt-5.4", rule)
	require.NoError(t, err)
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	want, err := normalizeExcelResponsesBody(context.Background(), account, raw, nil, true, settings)
	require.NoError(t, err)
	got, err := intelligenceExcelPayload(context.Background(), account, "gpt-5.4", rule, settings)
	require.NoError(t, err)
	require.JSONEq(t, string(want), string(got))
	require.Equal(t, "gpt-5.6-sol", gjson.GetBytes(got, "model").String())
	require.Equal(t, int64(12345), gjson.GetBytes(got, "context_management.0.compact_threshold").Int())
	require.NotEmpty(t, gjson.GetBytes(got, "metadata.task_id").String())
	require.Equal(t, "developer", gjson.GetBytes(got, "input.0.role").String())
	require.Equal(t, "synthetic prompt", gjson.GetBytes(got, "input.1.content.0.text").String())
	_, err = intelligenceExcelPayload(context.Background(), account, "gpt-5.6-sol", rule, settings)
	require.Error(t, err, "an upstream target is not an enabled public mapping key")
}

func TestIntelligenceExcelPayloadInheritedDefaults(t *testing.T) {
	for _, plan := range []string{"free", "plus"} {
		t.Run(plan, func(t *testing.T) {
			parent := excelTestParent()
			parent.Credentials["plan_type"] = plan
			account := excelTestAccount()
			delete(account.Credentials, "model_mapping")
			runtime, err := ComposeExcelShadowRuntimeAccount(account, parent)
			require.NoError(t, err)
			settings := defaultOpenAIExcelSettings()
			settings.FreeModels = []string{"free-synthetic"}
			settings.PaidModels = []string{"paid-synthetic"}
			model := "paid-synthetic"
			if plan == "free" {
				model = "free-synthetic"
			}
			body, err := intelligenceExcelPayload(context.Background(), runtime, model, OpenAIIntelligenceDetectionRule{Question: "synthetic prompt"}, settings)
			require.NoError(t, err)
			require.Equal(t, model, gjson.GetBytes(body, "model").String())
			require.Empty(t, runtime.excelDefaultModelMapping, "conversion must not mutate its input runtime snapshot")
		})
	}
}

func TestIntelligenceExcelProbeWireAndSafeFailure(t *testing.T) {
	bank, outputs := intelligenceLMFixture(t)
	for _, status := range []int{http.StatusOK, http.StatusUnprocessableEntity, http.StatusTooManyRequests} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			parent := excelTestParent()
			parentProxyID := int64(88)
			parent.ProxyID = &parentProxyID
			parent.Proxy = &Proxy{ID: 88, Protocol: "http", Host: "parent-proxy.invalid", Port: 9090}
			account := excelTestAccount()
			account.ProxyID = new(int64)
			*account.ProxyID = 77
			account.Proxy = &Proxy{ID: 77, Protocol: "http", Host: "proxy.invalid", Port: 8080}
			account.Credentials["model_mapping"] = map[string]any{"gpt-5.4": "gpt-5.6-sol"}
			repo := &openAIAccountTestRepo{mockAccountRepoForGemini: mockAccountRepoForGemini{accountsByID: map[int64]*Account{parent.ID: parent, account.ID: account}}}
			calls := 0
			transport := &excelTestHTTP{do: func(req *http.Request, proxy string, id int64, concurrency int) (*http.Response, error) {
				require.Equal(t, parent.ID, id)
				require.Equal(t, parent.Concurrency, concurrency)
				require.Equal(t, "http://proxy.invalid:8080", proxy)
				require.Equal(t, basispointsExcelResponsesURL, req.URL.String())
				require.Equal(t, "Bearer parent-token", req.Header.Get("Authorization"))
				require.Equal(t, "parent-account", req.Header.Get("ChatGPT-Account-ID"))
				require.Equal(t, "parent-account", req.Header.Get("X-OpenAI-Account-ID"))
				require.Equal(t, "application/json", req.Header.Get("Content-Type"))
				require.Equal(t, "text/event-stream", req.Header.Get("Accept"))
				require.Equal(t, "chatgpt", req.Header.Get("X-Basispoints-Auth-Mode"))
				require.Equal(t, "excel", req.Header.Get("X-OpenAI-Internal-Basispoints-Client-Agent-Profile"))
				require.Empty(t, req.Header.Get("OpenAI-Beta"))
				require.Empty(t, req.Header.Get("Cookie"))
				raw, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				prompt := gjson.GetBytes(raw, "input").Array()
				require.GreaterOrEqual(t, len(prompt), 2)
				question := prompt[len(prompt)-1].Get("content.0.text").String()
				runtime, err := ComposeExcelShadowRuntimeAccount(account, parent)
				require.NoError(t, err)
				payload, err := intelligencePayload("gpt-5.4", OpenAIIntelligenceDetectionRule{Question: question})
				require.NoError(t, err)
				want, err := normalizeExcelResponsesBody(context.Background(), runtime, excelJSON(t, payload), nil, true, defaultOpenAIExcelSettings())
				require.NoError(t, err)
				want, err = (&lmDetectorRound{}).NormalizeRequest(want)
				require.NoError(t, err)
				require.JSONEq(t, string(want), string(raw))
				index := calls
				calls++
				if status != http.StatusOK {
					return newJSONResponse(status, `{"error":"private upstream diagnostic"}`), nil
				}
				return newJSONResponse(status, "data: "+intelligenceTestSample("gpt-5.6-sol", outputs[index].Text)+"\n\n"), nil
			}}
			svc := &AccountTestService{accountRepo: repo, httpUpstream: transport, openaiGatewayService: &OpenAIGatewayService{httpUpstream: transport, rateLimitService: &RateLimitService{accountRepo: repo}}}
			result := svc.probeLMForTest(context.Background(), account, "gpt-5.6-sol", OpenAIIntelligenceDetectionRule{Model: "gpt-5.4"}, bank)
			if status == http.StatusOK {
				require.Equal(t, intelligenceSamples, calls)
				require.Equal(t, intelligenceSamples, result.UsedOutputs)
				require.Equal(t, "prediction_only", result.Category)
			} else if status == http.StatusTooManyRequests {
				require.Equal(t, 1, calls)
				require.Equal(t, "discarded", result.Execution.Status)
				require.Equal(t, "account_rate_limited", result.Execution.Reason)
				require.Zero(t, result.UsedOutputs)
			} else {
				require.Equal(t, intelligenceSamples, calls)
				require.Equal(t, "http_422", result.Category)
				require.False(t, result.AffectsBlocking)
				require.Empty(t, result.Verdict)
				require.Empty(t, result.Prediction)
				require.NotContains(t, string(excelJSON(t, result)), "private upstream diagnostic")
			}
			require.Equal(t, calls, result.Execution.Requests)
			require.Zero(t, repo.errorID)
			require.Zero(t, repo.rateLimitedID)
			require.Nil(t, repo.updatedExtra)
		})
	}
}
