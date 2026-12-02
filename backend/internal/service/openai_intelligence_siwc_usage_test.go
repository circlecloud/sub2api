//go:build unit

package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func siwcProbeFailureUsageFrame(kind string) string {
	if kind == "error" {
		return "event: error\ndata: {\"type\":\"error\",\"error\":{\"code\":\"subscription_sharing_usage_limit_exceeded\",\"message\":\"limited\"},\"usage\":{\"input_tokens\":2,\"output_tokens\":3,\"total_tokens\":5}}\n\n"
	}
	return fmt.Sprintf("data: {\"type\":%q,\"response\":{\"status\":\"failed\",\"error\":{\"message\":\"failed\"},\"usage\":{\"input_tokens\":2,\"output_tokens\":3,\"total_tokens\":5}}}\n\n", kind)
}
func attachSIWCProbeTestPricing(t *testing.T, service *AccountTestService) {
	t.Helper()
	// Arbitrary public slugs use an explicit catalog price. The legacy fallback
	// calculator recognizes its known model families, rather than arbitrary map keys.
	pricing := &PricingService{pricingData: map[string]*LiteLLMModelPricing{
		"siwc-text": {InputCostPerToken: 0.000002, OutputCostPerToken: 0.000008},
	}}
	billing := NewBillingService(service.cfg, pricing)
	service.openaiGatewayService.billingService = billing
	require.True(t, billing.HasIdentifiedTokenPricing("siwc-text"))
	cost, err := billing.CalculateCostUnified(CostInput{Model: "siwc-text", Tokens: UsageTokens{InputTokens: 2, OutputTokens: 3}, RateMultiplier: 1})
	require.NoError(t, err)
	require.NotNil(t, cost)
	require.InDelta(t, 0.000028, cost.TotalCost, 1e-12)
}

func TestSIWCIntelligenceFailureTerminalUsageAndCost(t *testing.T) {
	bank, _ := intelligenceLMFixture(t)
	for _, kind := range []string{"response.failed", "response.incomplete", "response.error", "response.cancelled", "error"} {
		t.Run(kind, func(t *testing.T) {
			account := siwcProbeTestAccount(701)
			service, _ := newSIWCProbeTestService(t, newSIWCProbeTestRepo(account), func(w http.ResponseWriter, r *http.Request) {
				if serveSIWCProbeTestCatalog(w, r, siwcProbeTestCatalog()) {
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, siwcProbeFailureUsageFrame(kind))
			})
			attachSIWCProbeTestPricing(t, service)
			rule := siwcProbeTestRule(false)
			result := executeSIWCProbeTest(t, service, account, rule, siwcProbeTestRound(bank, rule, 0))
			requests := 3
			if kind == "error" {
				requests = 1
				require.Equal(t, "discarded", result.Execution.Status)
				require.Equal(t, "account_rate_limited", result.Execution.Reason)
			} else {
				require.Equal(t, "failed", result.Execution.Status)
			}
			require.Zero(t, result.Analysis.ValidSamples)
			require.Equal(t, requests, result.Execution.Requests)
			require.Equal(t, IntelligenceUsage{InputTokens: int64(2 * requests), OutputTokens: int64(3 * requests), TotalTokens: int64(5 * requests)}, result.Usage)
			require.NotNil(t, result.TotalCost)
			require.InDelta(t, float64(requests)*0.000028, *result.TotalCost, 1e-12)
		})
	}
}

type siwcProbeCoordinatorRound struct {
	IntelligenceRound
	afterSecond func()
}

func (r siwcProbeCoordinatorRound) Continue(index, failures int) bool {
	if index == 2 {
		r.afterSecond()
	}
	return r.IntelligenceRound.Continue(index, failures)
}

func TestSIWCIntelligenceLateParallelFailureUsageIsAccounted(t *testing.T) {
	bank, outputs := intelligenceLMFixture(t)
	for _, kind := range []string{"response.failed", "response.incomplete", "error"} {
		t.Run(kind, func(t *testing.T) {
			account := siwcProbeTestAccount(711)
			twoSamples := make(chan struct{})
			service, _ := newSIWCProbeTestService(t, newSIWCProbeTestRepo(account), func(w http.ResponseWriter, r *http.Request) {
				if serveSIWCProbeTestCatalog(w, r, siwcProbeTestCatalog()) {
					return
				}
				body, _ := io.ReadAll(r.Body)
				if strings.Contains(string(body), "slot-2") {
					select {
					case <-twoSamples:
					case <-r.Context().Done():
						return
					}
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, siwcProbeFailureUsageFrame(kind))
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, siwcProbeTestSample(outputs[0].Text))
			})
			attachSIWCProbeTestPricing(t, service)
			rule := siwcProbeTestRule(true)
			round := siwcProbeCoordinatorRound{IntelligenceRound: siwcProbeTestRound(bank, rule, 0), afterSecond: func() { close(twoSamples) }}
			raw := service.executeIntelligenceProbe(t.Context(), account, "siwc-text", rule, nil, nil, intelligenceSampleBudget{initial: time.Second, extended: time.Second}, round)
			result := raw.LMDetector
			require.NotNil(t, result)
			require.Equal(t, 3, result.Execution.Requests)
			require.Equal(t, 2, result.Analysis.ValidSamples)
			if kind == "error" {
				require.Equal(t, "completed", result.Execution.Status)
				require.Empty(t, result.Execution.Reason)
			} else {
				require.Equal(t, "failed", result.Execution.Status)
			}
			require.Equal(t, IntelligenceUsage{InputTokens: 6, OutputTokens: 9, TotalTokens: 15}, result.Usage)
			require.NotNil(t, result.TotalCost)
			require.InDelta(t, 3*0.000028, *result.TotalCost, 1e-12)
		})
	}
}

func TestSIWCIntelligenceRateLimitSurvivesMalformedUsage(t *testing.T) {
	response := newJSONResponse(http.StatusOK, "event: error\ndata: {\"type\":\"error\",\"error\":{\"code\":\"subscription_sharing_usage_limit_exceeded\"},\"usage\":{\"input_tokens\":-1,\"output_tokens\":3}}\n\n")
	response.Header.Set("Content-Type", "text/event-stream")
	observed := &intelligenceResponse{strictSIWC: true, httpStatus: http.StatusOK}
	observed.readSIWC(context.Background(), response)
	require.False(t, observed.complete)
	require.Equal(t, http.StatusTooManyRequests, observed.httpStatus)
	require.False(t, observed.usageComplete)
	require.Equal(t, IntelligenceUsage{}, observed.usage)
}

func TestSIWCIntelligenceFrozenConclusionAccountsLateFailureUsage(t *testing.T) {
	bank, outputs := intelligenceLMFixture(t)
	for _, status := range []int{429, 503, 529} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			account := siwcProbeTestAccount(731)
			service, _ := newSIWCProbeTestService(t, newSIWCProbeTestRepo(account), func(w http.ResponseWriter, r *http.Request) {
				t.Error("unexpected network request")
				w.WriteHeader(500)
			})
			var sent atomic.Int32
			allSent := make(chan struct{})
			upstream := &intelligenceConcurrentHTTP{do: func(request *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				if request.Method == http.MethodGet {
					return newJSONResponse(200, siwcProbeTestCatalog()), nil
				}
				require.Equal(t, OpenAISiwcResponsesURL, request.URL.String())
				body, err := io.ReadAll(request.Body)
				require.NoError(t, err)
				if sent.Add(1) == 3 {
					close(allSent)
				}
				<-allSent
				if strings.Contains(string(body), "slot-0") {
					return newJSONResponse(200, siwcProbeTestSample(outputs[0].Text)), nil
				}
				// This is the coordinator's cancellation after accepting slot 0 and
				// deciding Continue=false. Both late transports were already sent.
				<-request.Context().Done()
				return newJSONResponse(status, siwcProbeFailureUsageFrame("response.failed")), nil
			}}
			service.httpUpstream, service.openaiGatewayService.httpUpstream = upstream, upstream
			attachSIWCProbeTestPricing(t, service)
			rule := siwcProbeTestRule(true)
			round := siwcProbeTestRound(bank, rule, 1)
			result := executeSIWCProbeTest(t, service, account, rule, round)
			require.EqualValues(t, 3, sent.Load())
			require.Equal(t, 3, result.Execution.Requests)
			require.Equal(t, []int{0}, round.accepted)
			require.Equal(t, []int{1}, round.checks)
			require.Len(t, result.Samples, 1)
			require.Equal(t, 1, result.Analysis.ValidSamples)
			require.Equal(t, "siwc-text", result.ResponseModel)
			if status == 503 {
				require.Equal(t, "failed", result.Execution.Status)
				require.Equal(t, "http_503", result.Execution.Reason)
			} else {
				require.Equal(t, "completed", result.Execution.Status)
				require.Empty(t, result.Execution.Reason)
			}
			require.Equal(t, IntelligenceUsage{InputTokens: 6, OutputTokens: 9, TotalTokens: 15}, result.Usage)
			require.NotNil(t, result.TotalCost)
			require.InDelta(t, 3*0.000028, *result.TotalCost, 1e-12)
		})
	}
}
