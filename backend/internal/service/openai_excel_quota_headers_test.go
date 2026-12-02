package service

import (
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestExcelGatewayCanonicalQuotaHeaders(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, globalHeaders := range []bool{false, true} {
			name := ingress + "/local-tokens-only"
			if globalHeaders {
				name = ingress + "/global-headers"
			}
			t.Run(name, func(t *testing.T) {
				child, parent := excelTestAccount(), excelTestParent()
				child.Status = StatusActive
				repo := &canonicalHeaderRepo{stubQuotaAccountRepo: &stubQuotaAccountRepo{accounts: map[int64]*Account{child.ID: child, parent.ID: parent}}, writes: make(chan canonicalHeaderWrite, 1)}
				transport := &excelTestHTTP{do: func(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					resp := excelTestSSE(t)
					if globalHeaders {
						resp.Header.Set("x-codex-primary-used-percent", "25")
						resp.Header.Set("x-codex-primary-window-minutes", "43200")
					}
					return resp, nil
				}}
				svc := &OpenAIGatewayService{cfg: &config.Config{Excel: config.DefaultExcelConfig()}, accountRepo: repo, rateLimitService: newExcelTestRateLimiter(t, repo), httpUpstream: transport, codexSnapshotThrottle: newAccountWriteThrottle(time.Hour), billingService: &BillingService{fallbackPrices: map[string]*ModelPricing{"gpt-5.6-sol": {}}}}
				payload := map[string]any{"model": "gpt-5.6-sol", "stream": true}
				if ingress == "responses" {
					payload["input"] = "hello"
				} else {
					payload["messages"] = []any{map[string]any{"role": "user", "content": "hello"}}
					payload["max_tokens"] = 100
				}
				body := excelJSON(t, payload)
				c, _ := excelTestContext(string(body))
				result, err := excelPublicForward(svc, c, child, body, ingress)
				require.NoError(t, err)
				require.NotNil(t, result)
				require.Positive(t, result.Usage.InputTokens)
				if globalHeaders {
					select {
					case write := <-repo.writes:
						require.Equal(t, parent.ID, write.id)
						require.Equal(t, 25.0, write.updates["codex_7d_used_percent"])
						require.NotContains(t, write.updates, "codex_5h_used_percent")
						require.NotContains(t, write.updates, "codex_usage_complete_at")
					case <-time.After(2 * time.Second):
						t.Fatal("Excel response headers did not update parent")
					}
				} else {
					require.Empty(t, repo.writes, "text token counts must not synthesize quota percentages")
				}
			})
		}
	}
}
