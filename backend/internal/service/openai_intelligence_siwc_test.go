//go:build unit

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/lmdetector"
	"github.com/Wei-Shaw/sub2api/internal/pkg/proberequest"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func siwcProbeTestRound(bank *lmdetector.Snapshot, rule OpenAIIntelligenceDetectionRule, stopAfter int) *intelligenceSamplingRound {
	rule.ExpectedModelID, rule.expectedResolved = bank.Metadata().Models[0].ID, true
	target := IntelligenceAccountTarget{Target: IntelligenceTarget{Engine: IntelligenceEngineLMDetector, Model: "siwc-text"}, Rule: rule, LMBank: bank}
	return &intelligenceSamplingRound{IntelligenceRound: lmDetector{}.NewRound(target, time.Now(), ""), stopAfter: stopAfter}
}
func siwcProbeTestRule(parallel bool) OpenAIIntelligenceDetectionRule {
	return OpenAIIntelligenceDetectionRule{Model: "siwc-text", parallelRequests: parallel, samplingConfigResolved: true, matchPassRate: 100, mismatchPassRate: 100, requestErrorRetryCount: 1}
}
func siwcProbeTestSample(text string) string {
	return "data: " + intelligenceTestSample("siwc-text", text) + "\n\n"
}
func executeSIWCProbeTest(t *testing.T, service *AccountTestService, account *Account, rule OpenAIIntelligenceDetectionRule, round IntelligenceRound) *LMDetectorResult {
	t.Helper()
	result := service.executeIntelligenceProbe(t.Context(), account, "siwc-text", rule, nil, nil, intelligenceSampleBudget{initial: time.Second, extended: time.Second}, round)
	require.NotNil(t, result.LMDetector)
	return result.LMDetector
}

type siwcProbeNormalizeRound struct {
	IntelligenceRound
	mutate func(map[string]any)
}

func (r siwcProbeNormalizeRound) NormalizeRequest(raw []byte) ([]byte, error) {
	raw, err := r.IntelligenceRound.NormalizeRequest(raw)
	if err != nil {
		return nil, err
	}
	var payload map[string]any
	if err = json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	r.mutate(payload)
	return json.Marshal(payload)
}

func TestSIWCIntelligenceFinalWireParametersAndBudgets(t *testing.T) {
	bank, outputs := intelligenceLMFixture(t)
	for _, parallel := range []bool{false, true} {
		t.Run(fmt.Sprint(parallel), func(t *testing.T) {
			account := siwcProbeTestAccount(601)
			repo := newSIWCProbeTestRepo(account)
			var sends atomic.Int32
			service, upstream := newSIWCProbeTestService(t, repo, func(w http.ResponseWriter, r *http.Request) {
				sends.Add(1)
				require.Equal(t, "/v1/responses", r.URL.Path)
				require.Equal(t, "api.openai.com", r.Host)
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, siwcProbeTestSample(outputs[0].Text))
			})
			rule := siwcProbeTestRule(parallel)
			round := siwcProbeNormalizeRound{IntelligenceRound: siwcProbeTestRound(bank, rule, 0), mutate: func(payload map[string]any) {
				payload["temperature"] = 0.2
				payload["seed"] = 123
				payload["max_output_tokens"] = 8192
				payload["max_tokens"] = 8192
				payload["max_completion_tokens"] = 8192
				payload["top_p"] = 0.9
				payload["stream"] = false
				payload["store"] = true
			}}
			result := executeSIWCProbeTest(t, service, account, rule, round)
			require.Equal(t, "completed", result.Execution.Status)
			require.Equal(t, 3, result.Analysis.ValidSamples)
			require.Equal(t, 3, result.Execution.Requests)
			require.EqualValues(t, 3, sends.Load())
			requests := upstream.inferenceRequests()
			require.Len(t, requests, 3)
			budgets := map[*proberequest.Budget]bool{}
			for _, request := range requests {
				assertSIWCProbeWire(t, request, account.GetCredential("access_token"), "siwc-text")
				require.NotNil(t, request.budget)
				require.Equal(t, 2, request.budget.Limit())
				require.Equal(t, 1, request.budget.Used())
				budgets[request.budget] = true
			}
			require.Len(t, budgets, 3)
			for _, key := range []string{"temperature", "seed", "max_output_tokens", "max_tokens", "max_completion_tokens", "top_p", "reasoning_effort"} {
				require.NotContains(t, result.RequestParameters, key)
			}
			require.Equal(t, "siwc-text", result.RequestParameters["model"])
			require.Equal(t, true, result.RequestParameters["stream"])
			require.Equal(t, false, result.RequestParameters["store"])
			require.Zero(t, repo.healthWrites.Load())
		})
	}
}

func TestSIWCIntelligenceRejectsEngineModelOrContinuationChange(t *testing.T) {
	bank, _ := intelligenceLMFixture(t)
	for _, field := range []string{"model", "previous_response_id"} {
		t.Run(field, func(t *testing.T) {
			account := siwcProbeTestAccount(611)
			service, upstream := newSIWCProbeTestService(t, newSIWCProbeTestRepo(account), func(w http.ResponseWriter, r *http.Request) {
				t.Error("invalid engine request reached inference")
				w.WriteHeader(500)
			})
			rule := siwcProbeTestRule(false)
			round := siwcProbeNormalizeRound{IntelligenceRound: siwcProbeTestRound(bank, rule, 0), mutate: func(payload map[string]any) { payload[field] = "other-session-or-model" }}
			result := executeSIWCProbeTest(t, service, account, rule, round)
			require.Equal(t, "failed", result.Execution.Status)
			require.Equal(t, "request_invalid", result.Execution.Reason)
			require.Zero(t, result.Execution.Requests)
			require.Empty(t, upstream.inferenceRequests())
		})
	}
}

func TestSIWCIntelligenceStrictTextTerminal(t *testing.T) {
	bank, outputs := intelligenceLMFixture(t)
	for _, tc := range []struct {
		name, body, contentType string
		valid                   bool
	}{
		{"completed", siwcProbeTestSample(outputs[0].Text), "text/event-stream", true},
		{"missing content type", siwcProbeTestSample(outputs[0].Text), "", true},
		{"done", strings.ReplaceAll(siwcProbeTestSample(outputs[0].Text), "response.completed", "response.done"), "text/event-stream", false},
		{"missing status", strings.ReplaceAll(siwcProbeTestSample(outputs[0].Text), `"status":"completed"`, `"status":""`), "text/event-stream", false},
		{"DONE", "data: [DONE]\n\n", "text/event-stream", false},
		{"EOF", "data: {\"type\":\"response.created\",\"response\":{\"id\":\"partial\"}}\n\n", "text/event-stream", false},
		{"empty", siwcProbeTestSample(" "), "text/event-stream", false},
		{"terminal snapshot only", siwcProbeTestCompleted(outputs[0].Text), "text/event-stream", false},
		{"response error before completed", "data: {\"type\":\"response.error\",\"error\":{\"message\":\"failed\"}}\n\n" + siwcProbeTestSample(outputs[0].Text), "text/event-stream", false},
		{"response cancelled before completed", "data: {\"type\":\"response.cancelled\",\"response\":{\"status\":\"cancelled\"}}\n\n" + siwcProbeTestSample(outputs[0].Text), "text/event-stream", false},
		{"response cancelled EOF", "data: {\"type\":\"response.cancelled\",\"response\":{\"status\":\"cancelled\"}}\n\n", "text/event-stream", false},
		{"json response", siwcProbeTestSample(outputs[0].Text), "application/json", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := siwcProbeTestAccount(621)
			repo := newSIWCProbeTestRepo(account)
			service, _ := newSIWCProbeTestService(t, repo, func(w http.ResponseWriter, r *http.Request) {
				if tc.contentType != "" {
					w.Header().Set("Content-Type", tc.contentType)
				} else {
					w.Header()["Content-Type"] = nil
				}
				_, _ = io.WriteString(w, tc.body)
			})
			rule := siwcProbeTestRule(false)
			result := executeSIWCProbeTest(t, service, account, rule, siwcProbeTestRound(bank, rule, 0))
			if tc.valid {
				require.Equal(t, "completed", result.Execution.Status)
				require.Equal(t, 3, result.Analysis.ValidSamples)
			} else {
				require.Equal(t, "failed", result.Execution.Status)
				require.Zero(t, result.Analysis.ValidSamples)
			}
			require.Zero(t, repo.healthWrites.Load())
		})
	}
}

// This fake implements only an owned-lease read. Any attempted history/policy
// transaction is counted and would fail immediately; no Redis server is used.
type siwcProbeNoWriteStore struct {
	redis.UniversalClient
	writes atomic.Int32
}

func (*siwcProbeNoWriteStore) Get(context.Context, string) *redis.StringCmd {
	return redis.NewStringResult("fixture-lease-owner", nil)
}
func (s *siwcProbeNoWriteStore) TxPipeline() redis.Pipeliner { s.writes.Add(1); return nil }

func TestSIWCIntelligence429StopsAndPreservesEvidenceAndHealth(t *testing.T) {
	bank, outputs := intelligenceLMFixture(t)
	for _, encoding := range []string{"http", "sse"} {
		for _, completed := range []int{0, 1, 2} {
			t.Run(fmt.Sprintf("%s/%d", encoding, completed), func(t *testing.T) {
				account := siwcProbeTestAccount(631)
				repo := newSIWCProbeTestRepo(account)
				sends := 0
				realLimit := time.Now().Add(time.Hour)
				service, _ := newSIWCProbeTestService(t, repo, func(w http.ResponseWriter, r *http.Request) {
					sends++
					if sends <= completed {
						w.Header().Set("Content-Type", "text/event-stream")
						_, _ = io.WriteString(w, siwcProbeTestSample(outputs[0].Text))
						return
					}
					repo.mutate(account.ID, func(a *Account) { a.RateLimitResetAt = &realLimit })
					if encoding == "sse" {
						w.Header().Set("Content-Type", "text/event-stream")
						_, _ = io.WriteString(w, "event: error\ndata: {\"type\":\"error\",\"error\":{\"code\":\"subscription_sharing_usage_limit_exceeded\",\"message\":\"limited\"}}\n\n")
						return
					}
					w.Header().Set("Retry-After", "6000")
					w.WriteHeader(429)
					_, _ = io.WriteString(w, `{"error":{"code":"subscription_sharing_usage_limit_exceeded","message":"limited"}}`)
				})
				rule := siwcProbeTestRule(false)
				raw := service.executeIntelligenceProbe(t.Context(), account, "siwc-text", rule, nil, nil, intelligenceSampleBudget{initial: time.Second, extended: time.Second}, siwcProbeTestRound(bank, rule, 0))
				result := raw.LMDetector
				require.NotNil(t, result)
				require.Equal(t, completed+1, sends)
				require.Equal(t, sends, result.Execution.Requests)
				require.Equal(t, completed, result.Analysis.ValidSamples)
				if completed == 0 {
					require.Equal(t, "discarded", result.Execution.Status)
					require.Equal(t, "account_rate_limited", result.Execution.Reason)
					store := &siwcProbeNoWriteStore{}
					owner := &OpenAIIntelligenceService{store: &IntelligenceStore{client: store}, accounts: repo}
					ctx := context.WithValue(t.Context(), intelligenceRouteLeaseContextKey{}, intelligenceRouteLease{key: "fixture-lease", owner: "fixture-lease-owner"})
					_, saved, reason := owner.finishLMResult(ctx, IntelligenceAccountTarget{}, raw)
					require.False(t, saved)
					require.Equal(t, "account_rate_limited", reason)
					require.Zero(t, store.writes.Load())
				} else {
					require.Equal(t, "completed", result.Execution.Status)
					require.Empty(t, result.Execution.Reason)
					require.Contains(t, []string{"match", "mismatch"}, result.Comparison.Status)
				}
				stored, err := repo.GetByID(t.Context(), account.ID)
				require.NoError(t, err)
				require.Equal(t, &realLimit, stored.RateLimitResetAt)
				require.Zero(t, repo.healthWrites.Load())
			})
		}
	}
}

func TestSIWCIntelligence529PhysicalBudgetAcrossTriggers(t *testing.T) {
	bank, _ := intelligenceLMFixture(t)
	for _, trigger := range []string{"manual", "scheduled", "condition"} {
		t.Run(trigger, func(t *testing.T) {
			account := siwcProbeTestAccount(641)
			repo := newSIWCProbeTestRepo(account)
			var sends atomic.Int32
			service, upstream := newSIWCProbeTestService(t, repo, func(w http.ResponseWriter, r *http.Request) {
				sends.Add(1)
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(529)
				_, _ = io.WriteString(w, `{"error":{"message":"overloaded"}}`)
			})
			rule := siwcProbeTestRule(false)
			ctx := context.WithValue(t.Context(), intelligenceSourceKey{}, trigger)
			raw := service.executeIntelligenceProbe(ctx, account, "siwc-text", rule, nil, nil, intelligenceSampleBudget{initial: time.Second, extended: time.Second}, siwcProbeTestRound(bank, rule, 0))
			result := raw.LMDetector
			require.NotNil(t, result)
			require.EqualValues(t, 6, sends.Load())
			require.Equal(t, 6, result.Execution.Requests)
			require.Equal(t, "failed", result.Execution.Status)
			require.Contains(t, result.Execution.Reason, "retry_exhausted")
			budgets := map[*proberequest.Budget]int{}
			for _, request := range upstream.inferenceRequests() {
				budgets[request.budget]++
				require.Equal(t, 2, request.budget.Limit())
			}
			require.Len(t, budgets, 3)
			for budget, count := range budgets {
				require.Equal(t, 2, count)
				require.Equal(t, 2, budget.Used())
			}
			require.Zero(t, repo.healthWrites.Load())
		})
	}
}

func TestSIWCIntelligenceSerialAndParallelEarlyStop(t *testing.T) {
	bank, outputs := intelligenceLMFixture(t)
	for _, parallel := range []bool{false, true} {
		t.Run(fmt.Sprint(parallel), func(t *testing.T) {
			account := siwcProbeTestAccount(651)
			var sends atomic.Int32
			service, _ := newSIWCProbeTestService(t, newSIWCProbeTestRepo(account), func(w http.ResponseWriter, r *http.Request) {
				sends.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, siwcProbeTestSample(outputs[0].Text))
			})
			rule := siwcProbeTestRule(parallel)
			result := executeSIWCProbeTest(t, service, account, rule, siwcProbeTestRound(bank, rule, 1))
			require.Equal(t, "completed", result.Execution.Status)
			require.Equal(t, 1, result.Analysis.ValidSamples)
			require.GreaterOrEqual(t, result.Execution.Requests, 1)
			require.LessOrEqual(t, result.Execution.Requests, 3)
			if !parallel {
				require.EqualValues(t, 1, sends.Load())
				require.Equal(t, 1, result.Execution.Requests)
			}
		})
	}
}

func TestSIWCIntelligenceFinalAuthorizationAndModelGate(t *testing.T) {
	bank, _ := intelligenceLMFixture(t)
	for _, change := range []string{"revoked", "mapping", "parent plan", "SIWC settings"} {
		t.Run(change, func(t *testing.T) {
			account := siwcProbeTestAccount(661)
			repo := newSIWCProbeTestRepo(account)
			repo.mutate(*account.ParentAccountID, func(parent *Account) { parent.Credentials["plan_type"] = "plus" })
			service, upstream := newSIWCProbeTestService(t, repo, func(w http.ResponseWriter, r *http.Request) {
				t.Error("changed account reached inference")
				w.WriteHeader(http.StatusInternalServerError)
			})
			settings := service.settingService.settingRepo
			require.NoError(t, settings.SetMultiple(t.Context(), map[string]string{SettingKeyOpenAISIWCFreeModelIDs: `["free-only-model"]`}))
			checks := 0
			guard := func(ctx context.Context) error {
				checks++
				if checks != 2 {
					return nil
				}
				switch change {
				case "revoked":
					repo.mutate(account.ID, func(a *Account) { a.Credentials["siwc_authorization_status"] = "revoked" })
				case "mapping":
					repo.mutate(account.ID, func(a *Account) { a.Credentials["model_mapping"] = map[string]any{"siwc-text": "unavailable-target"} })
				case "parent plan":
					repo.mutate(*account.ParentAccountID, func(parent *Account) { parent.Credentials["plan_type"] = "free" })
				case "SIWC settings":
					return settings.SetMultiple(ctx, map[string]string{SettingKeyOpenAISIWCPaidModelIDs: `["different-paid-model"]`})
				}
				return nil
			}
			rule := siwcProbeTestRule(false)
			raw := service.executeIntelligenceProbe(t.Context(), account, "siwc-text", rule, nil, guard, intelligenceSampleBudget{initial: time.Second, extended: time.Second}, siwcProbeTestRound(bank, rule, 0))
			require.GreaterOrEqual(t, checks, 2)
			require.Equal(t, "failed", raw.LMDetector.Execution.Status)
			if change == "revoked" {
				require.Equal(t, "credentials_unavailable", raw.LMDetector.Execution.Reason)
			} else {
				require.Equal(t, "configuration_changed", raw.LMDetector.Execution.Reason)
			}
			require.Zero(t, raw.LMDetector.Execution.Requests)
			require.Empty(t, upstream.inferenceRequests())
		})
	}
}

func TestSIWCIntelligenceLinkedModelsUseLocalConfigAndCredentialIdentity(t *testing.T) {
	account := siwcProbeTestAccount(671)
	const alias = "gpt-image-personal-alias"
	account.Credentials["model_mapping"] = map[string]any{alias: "siwc-text"}
	repo := newSIWCProbeTestRepo(account)
	settings := siwcTestModelSettings("siwc-text")
	projected, err := projectSIWCModels(t.Context(), repo, settings, []Account{*account})
	require.NoError(t, err)
	fresh := &projected[0]
	cfg := DefaultOpenAIIntelligenceDetectionConfig()
	cfg.Enabled = true
	cfg.GlobalDefaultEnabled = true
	cfg.LinkedModelRulesOAuthOnly = true
	require.True(t, intelligenceLinkedAccountAllowed(fresh, cfg))
	require.Empty(t, intelligenceTextModelUnsupported(fresh, alias, "siwc-text"))
	require.Equal(t, []string{alias}, intelligenceSupportedModels(t.Context(), settings, fresh))
	require.Empty(t, intelligenceCredentialAdmissionReason(IntelligenceAccountTarget{Account: fresh}))
	cfg.Rules = []OpenAIIntelligenceDetectionRule{{Model: alias, Mode: IntelligenceModeEnable}, {Model: "unconfigured-model", Mode: IntelligenceModeEnable}}
	targets, err := resolveIntelligenceRoutes(t.Context(), settings, fresh, cfg, false, false, intelligenceTargetReference{available: true, resolve: func(rule OpenAIIntelligenceDetectionRule, _ OpenAIIntelligenceDetectionConfig) OpenAIIntelligenceDetectionRule {
		return rule
	}})
	require.NoError(t, err)
	require.Len(t, targets, 4)
	for _, target := range targets {
		if target.Rule.Model == "unconfigured-model" {
			require.Equal(t, "unsupported_model", target.UnsupportedReason)
		} else if target.RequireCompact {
			require.Equal(t, "compact_unsupported", target.UnsupportedReason)
		} else {
			require.Equal(t, "siwc-text", target.Target.Model)
			require.Empty(t, target.UnsupportedReason)
		}
	}
	identity := intelligenceAccountIdentity(fresh)
	repo.mutate(account.ID, func(a *Account) { a.Credentials["verified_subject"] = "new-verified-subject" })
	fresh, err = repo.GetByID(t.Context(), account.ID)
	require.NoError(t, err)
	require.NotEqual(t, identity, intelligenceAccountIdentity(fresh))
	projected, err = projectSIWCModels(t.Context(), repo, settings, []Account{*fresh})
	require.NoError(t, err)
	require.Equal(t, []string{alias}, intelligenceSupportedModels(t.Context(), settings, &projected[0]))
	repo.mutate(account.ID, func(a *Account) { a.Credentials["siwc_authorization_status"] = "revoked" })
	projected, err = projectSIWCModels(t.Context(), repo, settings, []Account{*fresh})
	require.NoError(t, err)
	require.Empty(t, intelligenceSupportedModels(t.Context(), settings, &projected[0]))
	fresh, err = repo.GetByID(t.Context(), account.ID)
	require.NoError(t, err)
	require.False(t, intelligenceLinkedAccountAllowed(fresh, cfg))
	require.Equal(t, "credentials_unavailable", intelligenceCredentialAdmissionReason(IntelligenceAccountTarget{Account: fresh}))
}

func TestSIWCIntelligenceMixedPlatformRouting(t *testing.T) {
	bank, outputs := intelligenceLMFixture(t)
	siwc := siwcProbeTestAccount(681)
	api := &Account{ID: 682, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "fixture-api-key", "base_url": "https://api.openai.com"}, Extra: map[string]any{"openai_responses_mode": "force_responses"}}
	anthropic := &Account{ID: 683, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "fixture-anthropic-key"}}
	service, upstream := newSIWCProbeTestService(t, newSIWCProbeTestRepo(siwc, api, anthropic), func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if r.URL.Path == "/v1/messages" {
			require.Equal(t, "fixture-anthropic-key", r.Header.Get("X-Api-Key"))
			_, _ = fmt.Fprintf(w, "data: {\"type\":\"content_block_delta\",\"delta\":{\"text\":%q}}\n\ndata: {\"type\":\"message_stop\"}\n\n", outputs[0].Text)
			return
		}
		_, _ = io.WriteString(w, siwcProbeTestSample(outputs[0].Text))
	})
	for _, account := range []*Account{siwc, api, anthropic} {
		rule := siwcProbeTestRule(false)
		result := executeSIWCProbeTest(t, service, account, rule, siwcProbeTestRound(bank, rule, 0))
		require.Equal(t, "completed", result.Execution.Status, account.Platform)
		require.Equal(t, 3, result.Analysis.ValidSamples)
	}
	requests := upstream.inferenceRequests()
	require.Len(t, requests, 9)
	for _, request := range requests[:3] {
		assertSIWCProbeWire(t, request, siwc.GetCredential("access_token"), "siwc-text")
	}
	for _, request := range requests[3:6] {
		require.Equal(t, "Bearer fixture-api-key", request.header.Get("Authorization"))
		require.Equal(t, OpenAISiwcResponsesURL, request.url)
	}
	for _, request := range requests[6:] {
		require.Equal(t, "https://api.anthropic.com/v1/messages?beta=true", request.url)
		require.Equal(t, "fixture-anthropic-key", request.header.Get("X-Api-Key"))
	}
}
