//go:build unit

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func intelligenceCostBilling() *BillingService {
	return &BillingService{fallbackPrices: map[string]*ModelPricing{
		"gpt-5.4":      {InputPricePerToken: 0.000002, OutputPricePerToken: 0.000008, CacheReadPricePerToken: 0.0000002, CacheCreationPricePerToken: 0.000003},
		"gpt-5.6":      {InputPricePerToken: 0.000003, OutputPricePerToken: 0.000009},
		"gpt-5.4-nano": {},
	}}
}

func TestIntelligenceRawCostUsageAndMissing(t *testing.T) {
	svc := &AccountTestService{openaiGatewayService: &OpenAIGatewayService{billingService: intelligenceCostBilling()}}
	account := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	for _, tc := range []struct {
		name, event, model string
		want               *float64
	}{
		{"cached input", `{"type":"response.completed","response":{"usage":{"input_tokens":100,"output_tokens":10,"input_tokens_details":{"cached_tokens":40},"cache_creation_input_tokens":20}}}`, "gpt-5.4", float64Ptr(40*0.000002 + 10*0.000008 + 40*0.0000002 + 20*0.000003)},
		{"reasoning included in output", `{"type":"response.completed","response":{"usage":{"input_tokens":2,"output_tokens":3,"output_tokens_details":{"reasoning_tokens":2}}}}`, "gpt-5.4", float64Ptr(0.000028)},
		{"failed with usage", `{"type":"response.failed","response":{"usage":{"input_tokens":2,"output_tokens":3}}}`, "gpt-5.4", float64Ptr(0.000028)},
		{"zero usage", `{"type":"response.completed","response":{"usage":{"input_tokens":0,"output_tokens":0}}}`, "gpt-5.4", float64Ptr(0)},
		{"free price", `{"type":"response.completed","response":{"usage":{"input_tokens":2,"output_tokens":3}}}`, "gpt-5.4-nano", float64Ptr(0)},
		{"missing price", `{"type":"response.completed","response":{"usage":{"input_tokens":2,"output_tokens":3}}}`, "missing-model", nil},
		{"missing usage", `{"type":"response.completed","response":{}}`, "gpt-5.4", nil},
		{"incomplete usage", `{"type":"response.completed","response":{"usage":{"input_tokens":2}}}`, "gpt-5.4", nil},
		{"interim usage", `{"type":"response.in_progress","response":{"usage":{"input_tokens":2,"output_tokens":3}}}`, "gpt-5.4", nil},
		{"object cache counter", `{"type":"response.completed","response":{"usage":{"input_tokens":2,"output_tokens":3,"cache_write_tokens":{}}}}`, "gpt-5.4", nil},
		{"fractional cache counter", `{"type":"response.completed","response":{"usage":{"input_tokens":2,"output_tokens":3,"cache_write_tokens":0.5}}}`, "gpt-5.4", nil},
		{"null cache counter", `{"type":"response.completed","response":{"usage":{"input_tokens":2,"output_tokens":3,"cache_write_tokens":null}}}`, "gpt-5.4", nil},
		{"invalid cache", `{"type":"response.completed","response":{"usage":{"input_tokens":2,"output_tokens":3,"input_tokens_details":{"cached_tokens":4}}}}`, "gpt-5.4", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			observed := &intelligenceResponse{}
			observed.consume([]byte(tc.event))
			raw := []byte(`{"model":"` + tc.model + `"}`)
			cost := svc.intelligenceSampleCost(context.Background(), account, account, raw, observed)
			if tc.want == nil {
				require.Nil(t, cost)
				return
			}
			require.NotNil(t, cost)
			require.InDelta(t, *tc.want, *cost, 1e-12)
			account.RateMultiplier = float64Ptr(37)
			require.Equal(t, cost, svc.intelligenceSampleCost(context.Background(), account, account, raw, observed))
		})
	}
}

func TestIntelligenceRawCostCacheWriteTTL(t *testing.T) {
	billing := intelligenceCostBilling()
	billing.fallbackPrices["gpt-5.4"].CacheCreation12hPricePerToken = float64Ptr(0.000006)
	svc := &AccountTestService{openaiGatewayService: &OpenAIGatewayService{billingService: billing}}
	account := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	for _, tc := range []struct {
		name        string
		short, long int
	}{{"30m", 2399, 0}, {"12h", 0, 2399}, {"mixed", 9, 2390}} {
		for _, tier := range []struct {
			name       string
			multiplier float64
		}{{"default", 1}, {"priority", 2}} {
			t.Run(tc.name+"/"+tier.name, func(t *testing.T) {
				observed := &intelligenceResponse{}
				observed.consume([]byte(fmt.Sprintf(`{"type":"response.completed","response":{"usage":{"input_tokens":2402,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":2399,"cache_write_tokens_details":{"ttl_30m_tokens":%d,"ttl_12h_tokens":%d}},"output_tokens":5,"total_tokens":2407}}}`, tc.short, tc.long)))
				require.True(t, observed.usageComplete)
				require.Equal(t, tc.short, observed.costUsage.CacheCreation30mInputTokens)
				require.Equal(t, tc.long, observed.costUsage.CacheCreation12hInputTokens)
				request := []byte(fmt.Sprintf(`{"model":"gpt-5.4","service_tier":%q}`, tier.name))
				cost := svc.intelligenceSampleCost(context.Background(), account, account, request, observed)
				require.NotNil(t, cost)
				cacheCost := float64(tc.short)*0.000003 + float64(tc.long)*0.000006
				want := (3*0.000002 + 5*0.000008 + cacheCost) * tier.multiplier
				require.InDelta(t, want, *cost, 1e-12)
				normal, err := billing.CalculateCostWithServiceTier("gpt-5.4", UsageTokens{
					InputTokens: 3, OutputTokens: 5, CacheCreationTokens: 2399,
					CacheCreation30mTokens: tc.short, CacheCreation12hTokens: tc.long,
				}, 1, tier.name)
				require.NoError(t, err)
				require.InDelta(t, normal.TotalCost, *cost, 1e-12)
			})
		}
	}
}

func TestIntelligenceRawCostExcelMappingAndTier(t *testing.T) {
	account, err := ComposeExcelShadowRuntimeAccount(excelTestAccount(), excelTestParent())
	require.NoError(t, err)
	account.Credentials["model_mapping"] = map[string]any{"gpt-5.4": "gpt-5.6-sol"}
	raw, err := intelligenceExcelPayload(context.Background(), account, "gpt-5.4", OpenAIIntelligenceDetectionRule{Question: "test"}, defaultOpenAIExcelSettings())
	require.NoError(t, err)
	model, err := resolveExcelBillingModel(gjson.GetBytes(raw, "model").String())
	require.NoError(t, err)
	billing := intelligenceCostBilling()
	billing.fallbackPrices[model] = &ModelPricing{InputPricePerToken: 0.000003, OutputPricePerToken: 0.000009}
	svc := &AccountTestService{openaiGatewayService: &OpenAIGatewayService{billingService: billing}}
	observed := &intelligenceResponse{}
	observed.consume([]byte(`{"type":"response.completed","response":{"model":"unrelated","usage":{"input_tokens":2,"output_tokens":3}}}`))
	expected, err := billing.CalculateCostWithServiceTier(model, UsageTokens{InputTokens: 2, OutputTokens: 3}, 1, ResolveOpenAIServiceTierBilling(excelTestParent(), gjson.GetBytes(raw, "service_tier").String(), "").Billing)
	require.NoError(t, err)
	require.InDelta(t, expected.TotalCost, *svc.intelligenceSampleCost(context.Background(), account, excelTestParent(), raw, observed), 1e-12)
	for _, tier := range []string{"priority", "flex"} {
		request := []byte(`{"model":"gpt-5.4","service_tier":"` + tier + `"}`)
		expected, err := billing.CalculateCostWithServiceTier("gpt-5.4", UsageTokens{InputTokens: 2, OutputTokens: 3}, 1, tier)
		require.NoError(t, err)
		require.InDelta(t, expected.TotalCost, *svc.intelligenceSampleCost(context.Background(), &Account{}, &Account{}, request, observed), 1e-12)
	}
}

func TestIntelligenceRawCostSubscriptionLongContext(t *testing.T) {
	svc := &AccountTestService{openaiGatewayService: &OpenAIGatewayService{billingService: NewBillingService(nil, nil)}}
	for _, tc := range []struct {
		name, model, accountType, credentialType string
		want                                     float64
	}{
		{"订阅凭据", "gpt-6.1-sol", AccountTypeAPIKey, AccountTypeOAuth, 1.23},
		{"订阅访问令牌", "gpt-6.1-sol", AccountTypeAPIKey, AccountTypeSetupToken, 1.23},
		{"API凭据", "gpt-6.1-sol", AccountTypeOAuth, AccountTypeAPIKey, 1.23},
		{"其他发送模型", "gpt-6-sol", AccountTypeOAuth, AccountTypeOAuth, 1.23},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := &Account{Platform: PlatformOpenAI, Type: tc.accountType}
			credential := &Account{Platform: PlatformOpenAI, Type: tc.credentialType,
				Extra: map[string]any{openAILongContextBillingEnabledKey: true}}
			observed := &intelligenceResponse{}
			observed.consume([]byte(`{"type":"response.completed","response":{"model":"gpt-6.1-sol","usage":{"input_tokens":300000,"output_tokens":2000}}}`))
			cost := svc.intelligenceSampleCost(context.Background(), account, credential, []byte(`{"model":"`+tc.model+`"}`), observed)
			require.NotNil(t, cost)
			require.InDelta(t, tc.want, *cost, 1e-12)
			credential.Extra[openAILongContextBillingEnabledKey] = false
			cost = svc.intelligenceSampleCost(context.Background(), account, credential, []byte(`{"model":"`+tc.model+`"}`), observed)
			require.NotNil(t, cost)
			require.InDelta(t, 0.62, *cost, 1e-12)
		})
	}
}

func TestIntelligenceRawCostRoundAndPersistence(t *testing.T) {
	bank, outputs := intelligenceLMFixture(t)
	for _, mode := range []string{"complete", "failed_usage", "http_failed_usage", "missing_usage", "missing_price", "invalid_response"} {
		t.Run(mode, func(t *testing.T) {
			responses := make([]*http.Response, 3)
			for i := range responses {
				text := intelligenceTestSample("response-name", outputs[i].Text)
				// Repeated terminal snapshots must not double charge one request.
				if mode == "complete" {
					text += "\n\ndata: " + strings.Split(text, "\n\ndata: ")[1]
				}
				if mode == "failed_usage" && i == 1 {
					text = strings.ReplaceAll(text, "response.completed", "response.failed")
				}
				if mode == "missing_usage" && i == 1 {
					text = strings.ReplaceAll(text, `"usage":`, `"ignored_usage":`)
				}
				responses[i] = newJSONResponse(http.StatusOK, "data: "+text+"\n\n")
				if mode == "http_failed_usage" && i == 1 {
					responses[i] = newJSONResponse(http.StatusBadRequest, `{"error":"private diagnostic","usage":{"input_tokens":2,"output_tokens":3}}`)
				}
				if mode == "invalid_response" && i == 1 {
					responses[i] = nil
				}
			}
			billing := intelligenceCostBilling()
			billing.fallbackPrices["gpt-5.4"].LongContextInputThreshold = 4
			billing.fallbackPrices["gpt-5.4"].LongContextInputMultiplier = 2
			billing.fallbackPrices["gpt-5.4"].LongContextOutputMultiplier = 2
			if mode == "missing_price" {
				billing.fallbackPrices = nil
			}
			upstream := &queuedHTTPUpstream{responses: responses}
			svc := &AccountTestService{httpUpstream: upstream, openaiGatewayService: &OpenAIGatewayService{billingService: billing}}
			account := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"access_token": "mock"}, Extra: map[string]any{openAILongContextBillingEnabledKey: true}}
			cfg := DefaultOpenAIIntelligenceDetectionConfig()
			cfg.MatchPassRate, cfg.MismatchPassRate = 100, 100
			rule := (&SettingService{}).lmResolvedRule(OpenAIIntelligenceDetectionRule{Model: bank.Metadata().Models[0].ID}, cfg, bank)
			result := svc.probeLMForTest(context.Background(), account, "gpt-5.4", rule, bank)
			require.Len(t, upstream.requests, intelligenceSamples)
			require.Equal(t, intelligenceSamples, result.Execution.Requests)
			raw, err := json.Marshal(result)
			require.NoError(t, err)
			var restored LMDetectorResult
			require.NoError(t, json.Unmarshal(raw, &restored))
			if mode == "missing_usage" || mode == "missing_price" || mode == "invalid_response" {
				require.Nil(t, result.TotalCost)
				require.Contains(t, string(raw), `"total_cost":null`)
				return
			}
			require.NotNil(t, result.TotalCost)
			if mode == "failed_usage" || mode == "http_failed_usage" {
				require.False(t, result.AffectsBlocking)
				require.Equal(t, 2, result.UsedOutputs)
				require.Contains(t, []string{"match", "mismatch"}, result.Verdict)
			}
			require.InDelta(t, float64(intelligenceSamples)*0.000028, *result.TotalCost, 1e-12)
			require.Equal(t, result.TotalCost, restored.TotalCost)
		})
	}
	var legacy LMDetectorResult
	require.NoError(t, json.Unmarshal([]byte(`{"usage":{"input_tokens":1}}`), &legacy))
	require.Nil(t, legacy.TotalCost)
}

func TestIntelligenceRawCostSnapshotsAndInvalidPrice(t *testing.T) {
	observed := &intelligenceResponse{}
	event := []byte(`{"type":"response.completed","response":{"usage":{"input_tokens":2,"output_tokens":3}}}`)
	observed.consume(event)
	observed.consume(event)
	require.Equal(t, int64(2), observed.usage.InputTokens)
	billing := intelligenceCostBilling()
	svc := &AccountTestService{openaiGatewayService: &OpenAIGatewayService{billingService: billing}}
	for _, price := range []float64{math.Inf(1), math.NaN(), -1} {
		billing.fallbackPrices["gpt-5.4"].InputPricePerToken = price
		require.Nil(t, svc.intelligenceSampleCost(context.Background(), &Account{}, &Account{}, []byte(`{"model":"gpt-5.4"}`), observed))
	}
}
