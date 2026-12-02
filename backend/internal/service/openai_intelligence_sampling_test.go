//go:build unit

package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/lmdetector"
	"github.com/Wei-Shaw/sub2api/internal/pkg/proberequest"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Control the stopping decision while exercising the production executor and SDK
// final analysis. Threshold and model-identity boundaries are covered by the round tests.
type intelligenceSamplingRound struct {
	IntelligenceRound
	stopAfter int
	accepted  []int
	checks    []int
	valid     int
}

func (*intelligenceSamplingRound) Challenges() ([]IntelligenceChallenge, error) {
	challenges := make([]IntelligenceChallenge, intelligenceSamples)
	for index := range challenges {
		challenges[index] = IntelligenceChallenge{ID: fmt.Sprint(index), Prompt: fmt.Sprintf("slot-%d", index), ExpectedCount: 310}
	}
	return challenges, nil
}

func (r *intelligenceSamplingRound) Accept(sample intelligenceAcceptedSample) {
	r.accepted = append(r.accepted, sample.Index)
	if sample.Sample.Valid {
		r.valid++
	}
	r.IntelligenceRound.Accept(sample)
}

func (r *intelligenceSamplingRound) Continue(index, _ int) bool {
	r.checks = append(r.checks, index)
	return index < intelligenceSamples && (r.stopAfter == 0 || r.valid < r.stopAfter)
}

func intelligenceSamplingTestRound(bank *lmdetector.Snapshot, stopAfter int) *intelligenceSamplingRound {
	rule := OpenAIIntelligenceDetectionRule{Model: bank.Metadata().Models[0].ID, ExpectedModelID: bank.Metadata().Models[0].ID, expectedResolved: true}
	target := IntelligenceAccountTarget{Target: IntelligenceTarget{Engine: IntelligenceEngineLMDetector, Model: "actual"}, Rule: rule, LMBank: bank}
	return &intelligenceSamplingRound{IntelligenceRound: lmDetector{}.NewRound(target, time.Now(), ""), stopAfter: stopAfter}
}

func intelligenceSamplingTestAccount(protocol string) *Account {
	account := &Account{ID: 93, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "token", "base_url": "https://probe.example"}, Extra: map[string]any{"openai_responses_mode": "force_responses"}}
	if protocol == "chat" {
		account.Extra["openai_responses_mode"] = "force_chat_completions"
	} else if protocol == "anthropic" {
		account.Platform = PlatformAnthropic
	}
	return account
}

func intelligenceSamplingPrompt(body []byte, protocol string) string {
	switch protocol {
	case "chat":
		return gjson.GetBytes(body, "messages.0.content").String()
	case "anthropic":
		return gjson.GetBytes(body, "messages.0.content.0.text").String()
	default:
		return gjson.GetBytes(body, "input.0.content.0.text").String()
	}
}

func TestIntelligenceSamplingRetryCountAcrossTriggersAndProtocols(t *testing.T) {
	bank, _ := intelligenceLMFixture(t)
	for _, trigger := range []string{"manual", "scheduled", "condition"} {
		for _, protocol := range []string{"responses", "chat", "anthropic"} {
			for _, configuredRetries := range []int{-1, 0, 1, 2} {
				t.Run(fmt.Sprintf("%s/%s/retries_%d", trigger, protocol, configuredRetries), func(t *testing.T) {
					retries := configuredRetries
					if retries < 0 {
						retries = intelligenceDefaultRequestErrorRetryCount
					}
					var prompts []string
					budgets := map[*proberequest.Budget]int{}
					upstream := &intelligenceConcurrentHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
						body, err := io.ReadAll(req.Body)
						require.NoError(t, err)
						prompts = append(prompts, intelligenceSamplingPrompt(body, protocol))
						budget := proberequest.FromContext(req.Context())
						require.NotNil(t, budget)
						require.Equal(t, 1+retries, budget.Limit())
						budgets[budget]++
						response := newJSONResponse(529, `{"error":{"message":"busy"}}`)
						response.Header.Set("Retry-After", "0")
						return response, nil
					}}
					rule := OpenAIIntelligenceDetectionRule{Model: "configured-model"}
					if configuredRetries >= 0 {
						rule.samplingConfigResolved = true
						rule.matchPassRate, rule.mismatchPassRate = 100, 100
						rule.requestErrorRetryCount = configuredRetries
					}
					svc := &AccountTestService{cfg: &config.Config{}, httpUpstream: upstream}
					result := svc.probeLMEventsForTest(context.WithValue(context.Background(), intelligenceSourceKey{}, trigger), intelligenceSamplingTestAccount(protocol), "actual", rule, nil, bank)
					require.Len(t, prompts, intelligenceSamples*(1+retries))
					require.Equal(t, len(prompts), result.Execution.Requests)
					require.Equal(t, intelligenceSamples, result.Samples)
					require.Zero(t, result.UsedOutputs)
					require.Equal(t, "failed", result.Execution.Status)
					require.Contains(t, result.Execution.Reason, "_retry_exhausted")
					require.Len(t, budgets, intelligenceSamples)
					for budget, calls := range budgets {
						require.Equal(t, 1+retries, calls)
						require.Equal(t, calls, budget.Used())
					}
					for slot := 0; slot < intelligenceSamples; slot++ {
						first := slot * (1 + retries)
						require.NotEmpty(t, prompts[first])
						for retry := 1; retry <= retries; retry++ {
							require.Equal(t, prompts[first], prompts[first+retry])
						}
						if slot > 0 {
							require.NotEqual(t, prompts[first-1], prompts[first])
						}
					}
				})
			}
		}
	}
}

func TestIntelligenceSamplingHTTP429StopsRoundAcrossTriggersAndProtocols(t *testing.T) {
	bank, outputs := intelligenceLMFixture(t)
	for _, trigger := range []string{"manual", "scheduled", "condition"} {
		for _, protocol := range []string{"responses", "chat", "anthropic"} {
			for _, tc := range []struct {
				completed int
				first529  bool
			}{{0, false}, {1, false}, {2, false}, {0, true}} {
				t.Run(fmt.Sprintf("%s/%s/completed_%d/first529_%t", trigger, protocol, tc.completed, tc.first529), func(t *testing.T) {
					calls := 0
					upstream := &intelligenceConcurrentHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
						calls++
						if tc.first529 && calls == 1 {
							response := newJSONResponse(529, `{}`)
							response.Header.Set("Retry-After", "0")
							return response, nil
						}
						if calls > tc.completed {
							response := newJSONResponse(429, `{"error":{"message":"limited"}}`)
							response.Header.Set("Retry-After", "6000")
							return response, nil
						}
						body := "data: " + intelligenceTestSample("actual", outputs[0].Text) + "\n\n"
						if protocol == "chat" {
							body = intelligenceChatTestSample(outputs[0].Text)
						} else if protocol == "anthropic" {
							body = fmt.Sprintf("data: {\"type\":\"content_block_delta\",\"delta\":{\"text\":%q}}\n\ndata: {\"type\":\"message_stop\"}\n\n", outputs[0].Text)
						}
						return newJSONResponse(200, body), nil
					}}
					svc := &AccountTestService{cfg: &config.Config{}, httpUpstream: upstream}
					rule := OpenAIIntelligenceDetectionRule{Model: bank.Metadata().Models[0].ID, samplingConfigResolved: true, matchPassRate: 100, mismatchPassRate: 100, requestErrorRetryCount: 1}
					result := svc.probeLMEventsForTest(context.WithValue(context.Background(), intelligenceSourceKey{}, trigger), intelligenceSamplingTestAccount(protocol), "actual", rule, nil, bank)
					wantRequests := tc.completed + 1
					if tc.first529 {
						wantRequests++
					}
					require.Equal(t, wantRequests, calls)
					require.Equal(t, calls, result.Execution.Requests)
					require.Equal(t, tc.completed, result.UsedOutputs)
					if tc.completed == 0 {
						require.Equal(t, "discarded", result.Execution.Status)
						require.Equal(t, "account_rate_limited", result.Execution.Reason)
					} else {
						require.Equal(t, "completed", result.Execution.Status)
						require.Empty(t, result.Execution.Reason)
						require.Contains(t, []string{"match", "mismatch"}, result.Comparison.Status)
					}
				})
			}
		}
	}
}

func TestIntelligenceSamplingAccountRateLimitGuardStopsDispatch(t *testing.T) {
	bank, outputs := intelligenceLMFixture(t)
	for _, completed := range []int{0, 1, 2} {
		t.Run(fmt.Sprint(completed), func(t *testing.T) {
			calls := 0
			upstream := &intelligenceConcurrentHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
				calls++
				return newJSONResponse(200, "data: "+intelligenceTestSample("actual", outputs[0].Text)+"\n\n"), nil
			}}
			guard := func(context.Context) error {
				if calls >= completed {
					return intelligenceRunError("account_rate_limited")
				}
				return nil
			}
			svc := &AccountTestService{cfg: &config.Config{}, httpUpstream: upstream}
			rule := OpenAIIntelligenceDetectionRule{Model: bank.Metadata().Models[0].ID, samplingConfigResolved: true, matchPassRate: 100, mismatchPassRate: 100, requestErrorRetryCount: 1}
			result := svc.probeLMGuardedForTest(context.Background(), intelligenceSamplingTestAccount("responses"), "actual", rule, nil, guard, bank)
			require.Equal(t, completed, calls)
			require.Equal(t, completed, result.Execution.Requests)
			require.Equal(t, completed, result.UsedOutputs)
			if completed == 0 {
				require.Equal(t, "discarded", result.Execution.Status)
				require.Equal(t, "account_rate_limited", result.Execution.Reason)
			} else {
				require.Equal(t, "completed", result.Execution.Status)
				require.Empty(t, result.Execution.Reason)
				require.Contains(t, []string{"match", "mismatch"}, result.Comparison.Status)
			}
		})
	}
}

func TestIntelligenceSamplingHTTP429DiscardSurvivesFinalLeaseGuard(t *testing.T) {
	bank, outputs := intelligenceLMFixture(t)
	for _, leaseFailure := range []struct {
		name string
		err  error
	}{{"lease_lost", errIntelligenceRouteLeaseLost}, {"lease_check_failed", errIntelligenceRouteLeaseCheck}} {
		for _, completed := range []int{0, 1} {
			t.Run(fmt.Sprintf("%s/completed_%d", leaseFailure.name, completed), func(t *testing.T) {
				calls := 0
				upstream := &intelligenceConcurrentHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
					calls++
					if calls <= completed {
						return newJSONResponse(200, "data: "+intelligenceTestSample("actual", outputs[0].Text)+"\n\n"), nil
					}
					return newJSONResponse(429, `{}`), nil
				}}
				guardedAfter429 := false
				guard := func(context.Context) error {
					if calls > completed {
						guardedAfter429 = true
						return leaseFailure.err
					}
					return nil
				}
				svc := &AccountTestService{cfg: &config.Config{}, httpUpstream: upstream}
				rule := OpenAIIntelligenceDetectionRule{Model: bank.Metadata().Models[0].ID, samplingConfigResolved: true, matchPassRate: 100, mismatchPassRate: 100, requestErrorRetryCount: 1}
				result := svc.probeLMGuardedForTest(context.Background(), intelligenceSamplingTestAccount("responses"), "actual", rule, nil, guard, bank)
				require.True(t, guardedAfter429, "the final lease check still runs after HTTP 429")
				require.Equal(t, completed+1, calls)
				require.Equal(t, calls, result.Execution.Requests)
				require.Equal(t, completed, result.UsedOutputs)
				if completed == 0 {
					require.Equal(t, "discarded", result.Execution.Status)
					require.Equal(t, "account_rate_limited", result.Execution.Reason)
				} else {
					require.Equal(t, "failed", result.Execution.Status)
					require.Equal(t, leaseFailure.name, result.Execution.Reason)
					require.Contains(t, []string{"match", "mismatch"}, result.Comparison.Status)
				}
			})
		}
		t.Run(leaseFailure.name+"/before_http", func(t *testing.T) {
			upstream := &queuedHTTPUpstream{}
			svc := &AccountTestService{cfg: &config.Config{}, httpUpstream: upstream}
			result := svc.probeLMGuardedForTest(context.Background(), intelligenceSamplingTestAccount("responses"), "actual", OpenAIIntelligenceDetectionRule{Model: "actual"}, nil, func(context.Context) error { return leaseFailure.err }, bank)
			require.Empty(t, upstream.requests)
			require.Zero(t, result.Execution.Requests)
			require.Equal(t, "failed", result.Execution.Status)
			require.Equal(t, leaseFailure.name, result.Execution.Reason)
		})
	}
}

func TestIntelligenceSamplingHTTPFailurePrecedesParentCancellation(t *testing.T) {
	bank, _ := intelligenceLMFixture(t)
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	calls := 0
	upstream := &intelligenceConcurrentHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
		calls++
		cancel(errIntelligenceServiceStopped)
		return newJSONResponse(401, `{}`), nil
	}}
	svc := &AccountTestService{cfg: &config.Config{}, httpUpstream: upstream}
	result := svc.probeLMForTest(ctx, intelligenceSamplingTestAccount("responses"), "actual", OpenAIIntelligenceDetectionRule{Model: "actual"}, bank)
	require.Equal(t, 1, calls)
	require.Equal(t, 1, result.Execution.Requests)
	require.Equal(t, "failed", result.Execution.Status)
	require.Equal(t, "http_401", result.Execution.Reason)
	require.ErrorIs(t, context.Cause(ctx), errIntelligenceServiceStopped)
}

func TestIntelligenceSamplingHTTPFailurePrecedesSampleDeliveryFailure(t *testing.T) {
	bank, outputs := intelligenceLMFixture(t)
	round := intelligenceSamplingTestRound(bank, 0)
	calls := 0
	upstream := &intelligenceConcurrentHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
		calls++
		if calls == 1 {
			return newJSONResponse(200, "data: "+intelligenceTestSample("actual", outputs[0].Text)+"\n\n"), nil
		}
		return newJSONResponse(500, `{}`), nil
	}}
	svc := &AccountTestService{cfg: &config.Config{}, httpUpstream: upstream}
	emit := func(event string, data any) error {
		if sample, ok := data.(*IntelligenceSample); event == "sample" && ok && !sample.Valid {
			return fmt.Errorf("sample observer unavailable")
		}
		return nil
	}
	result := svc.executeIntelligenceProbe(context.Background(), intelligenceSamplingTestAccount("responses"), "actual", OpenAIIntelligenceDetectionRule{Model: "actual"}, emit, nil, intelligenceSampleBudget{time.Minute, time.Minute}, round).LMDetector
	require.Equal(t, 2, calls)
	require.Equal(t, 2, result.Execution.Requests)
	require.Equal(t, 1, result.Analysis.ValidSamples)
	require.Equal(t, "failed", result.Execution.Status)
	require.Equal(t, "http_500", result.Execution.Reason)
	require.Contains(t, []string{"match", "mismatch"}, result.Comparison.Status)
}

func TestIntelligenceSamplingFailuresRetainComparisons(t *testing.T) {
	bank, outputs := intelligenceLMFixture(t)
	for _, failedSlots := range [][]int{{0}, {2}, {0, 2}, {0, 1}} {
		for _, expected := range bank.Metadata().Models {
			t.Run(fmt.Sprintf("failed_%v/expected_%s", failedSlots, expected.ID), func(t *testing.T) {
				var responses []*http.Response
				failed := map[int]bool{}
				for _, slot := range failedSlots {
					failed[slot] = true
				}
				for slot, output := range outputs {
					if failed[slot] {
						responses = append(responses, newJSONResponse(400, `{}`))
					} else {
						responses = append(responses, newJSONResponse(200, "data: "+intelligenceTestSample("actual", output.Text)+"\n\n"))
					}
				}
				upstream := &queuedHTTPUpstream{responses: responses}
				svc := &AccountTestService{cfg: &config.Config{}, httpUpstream: upstream}
				rule := OpenAIIntelligenceDetectionRule{Model: expected.ID, samplingConfigResolved: true, matchPassRate: 100, mismatchPassRate: 100, requestErrorRetryCount: 1}
				result := svc.probeLMForTest(context.Background(), intelligenceSamplingTestAccount("responses"), "actual", rule, bank)
				require.Len(t, upstream.requests, intelligenceSamples)
				require.Equal(t, intelligenceSamples, result.Execution.Requests)
				require.Equal(t, intelligenceSamples-len(failedSlots), result.UsedOutputs)
				require.Equal(t, "failed", result.Execution.Status)
				require.Equal(t, "http_400", result.Execution.Reason)
				comparison := "mismatch"
				if result.Prediction == expected.ID {
					comparison = "match"
				}
				require.Equal(t, comparison, result.Comparison.Status)
				require.Equal(t, "partial", result.Analysis.Status)
			})
		}
	}
}

func TestIntelligenceSamplingPreservesResolvedRuleSnapshot(t *testing.T) {
	bank, outputs := intelligenceLMFixture(t)
	var responses []*http.Response
	for _, output := range outputs {
		responses = append(responses, newJSONResponse(200, "data: "+intelligenceTestSample("actual", output.Text)+"\n\n"))
	}
	upstream := &queuedHTTPUpstream{responses: responses}
	svc := &AccountTestService{cfg: &config.Config{}, httpUpstream: upstream}
	rule := OpenAIIntelligenceDetectionRule{
		Model: "configured-alias", ExpectedModelID: bank.Metadata().Models[0].ID,
		expectedResolved: true, samplingConfigResolved: true,
		matchPassRate: 0, mismatchPassRate: 0, requestErrorRetryCount: 0,
	}
	result := svc.probeLMForTest(context.Background(), intelligenceSamplingTestAccount("responses"), "actual", rule, bank)
	require.Equal(t, rule.ExpectedModelID, result.ExpectedModelID)
	require.Equal(t, "match", result.Comparison.Status)
	require.Equal(t, 1, result.UsedOutputs)
	require.Len(t, upstream.requests, 1)
	require.Empty(t, result.Execution.Reason)
}

func TestIntelligenceSamplingThreeSlotsFinalizeBelowEarlyStopThreshold(t *testing.T) {
	bank, outputs := intelligenceLMFixture(t)
	for _, expected := range bank.Metadata().Models {
		var responses []*http.Response
		for _, output := range outputs {
			responses = append(responses, newJSONResponse(200, "data: "+intelligenceTestSample("actual", output.Text)+"\n\n"))
		}
		upstream := &queuedHTTPUpstream{responses: responses}
		svc := &AccountTestService{cfg: &config.Config{}, httpUpstream: upstream}
		rule := OpenAIIntelligenceDetectionRule{Model: expected.ID, samplingConfigResolved: true, matchPassRate: 100, mismatchPassRate: 100, requestErrorRetryCount: 1}
		result := svc.probeLMForTest(context.Background(), intelligenceSamplingTestAccount("responses"), "actual", rule, bank)
		require.Equal(t, intelligenceSamples, result.UsedOutputs)
		require.Len(t, upstream.requests, intelligenceSamples)
		require.Equal(t, "completed", result.Execution.Status)
		require.NotNil(t, result.Analysis.Probability)
		require.Less(t, *result.Analysis.Probability, 1.0)
		comparison := "mismatch"
		if result.Prediction == expected.ID {
			comparison = "match"
		}
		require.Equal(t, comparison, result.Comparison.Status)
	}
}

func TestIntelligenceSamplingSerialChecksEveryValidSample(t *testing.T) {
	bank, outputs := intelligenceLMFixture(t)
	for _, stopAfter := range []int{1, 2} {
		t.Run(fmt.Sprint(stopAfter), func(t *testing.T) {
			round := intelligenceSamplingTestRound(bank, stopAfter)
			calls := 0
			upstream := &intelligenceConcurrentHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
				calls++
				return newJSONResponse(200, "data: "+intelligenceTestSample("actual", outputs[0].Text)+"\n\n"), nil
			}}
			svc := &AccountTestService{cfg: &config.Config{}, httpUpstream: upstream}
			result := svc.executeIntelligenceProbe(context.Background(), intelligenceSamplingTestAccount("responses"), "actual", OpenAIIntelligenceDetectionRule{Model: "actual"}, nil, nil, intelligenceSampleBudget{time.Minute, time.Minute}, round).LMDetector
			require.Equal(t, stopAfter, calls)
			require.Equal(t, stopAfter, result.Execution.Requests)
			require.Equal(t, stopAfter, result.Analysis.ValidSamples)
			require.Equal(t, "completed", result.Execution.Status)
			require.Len(t, round.checks, stopAfter)
			for index := range round.checks {
				require.Equal(t, index+1, round.checks[index])
			}
		})
	}
}

func TestIntelligenceSamplingSerialProbabilityStopsAtFirstOrSecondSlot(t *testing.T) {
	manager, err := lmdetector.NewManager(t.TempDir())
	require.NoError(t, err)
	archive := lmTestZIPWithWeights(t, "2026-11-17T19:37:59Z", true, 10, 10, 0)
	bank, err := manager.ImportZIP(context.Background(), bytes.NewReader(archive), int64(len(archive)))
	require.NoError(t, err)
	first := strings.Repeat("47, 203, 12, 289, 156, 84, 231, 19, 312, 105, ", 34)
	second := strings.ReplaceAll(first, "47,", "48,")
	for _, stopAfter := range []int{1, 2} {
		t.Run(fmt.Sprint(stopAfter), func(t *testing.T) {
			upstream := &queuedHTTPUpstream{responses: []*http.Response{
				newJSONResponse(200, "data: "+intelligenceTestSample("actual", first)+"\n\n"),
				newJSONResponse(200, "data: "+intelligenceTestSample("actual", second)+"\n\n"),
				newJSONResponse(200, "data: "+intelligenceTestSample("actual", second)+"\n\n"),
			}}
			threshold := float64(0)
			if stopAfter == 2 {
				threshold = 95
			}
			rule := OpenAIIntelligenceDetectionRule{Model: "synthetic-a", samplingConfigResolved: true, matchPassRate: threshold, mismatchPassRate: threshold, requestErrorRetryCount: 1}
			svc := &AccountTestService{cfg: &config.Config{}, httpUpstream: upstream}
			result := svc.probeLMForTest(context.Background(), intelligenceSamplingTestAccount("responses"), "actual", rule, bank)
			require.Len(t, upstream.requests, stopAfter)
			require.Equal(t, stopAfter, result.UsedOutputs)
			require.Equal(t, "completed", result.Execution.Status)
			require.Contains(t, []string{"match", "mismatch"}, result.Comparison.Status)
			require.NotNil(t, result.Analysis.Probability)
			require.Greater(t, *result.Analysis.Probability, threshold/100)
		})
	}
}

func TestIntelligenceSamplingParallelStopsRetryAndAccountsLateUsage(t *testing.T) {
	bank, outputs := intelligenceLMFixture(t)
	synctest.Test(t, func(t *testing.T) {
		started := time.Now()
		var sent atomic.Int32
		allSent := make(chan struct{})
		round := intelligenceSamplingTestRound(bank, 1)
		var finished atomic.Int32
		upstream := &intelligenceConcurrentHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
			defer finished.Add(1)
			body, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			if sent.Add(1) == intelligenceSamples {
				close(allSent)
			}
			<-allSent
			switch intelligenceSamplingPrompt(body, "responses") {
			case "slot-0":
				time.Sleep(time.Second)
				return newJSONResponse(200, "data: "+intelligenceTestSample("accepted-model", outputs[0].Text)+"\n\n"), nil
			case "slot-1":
				response := newJSONResponse(529, `{"type":"error","usage":{"input_tokens":7,"output_tokens":11,"total_tokens":18}}`)
				response.Header.Set("Retry-After", "30")
				return response, nil
			default:
				<-req.Context().Done()
				// This upstream has already obtained a response and delivers it during cancellation.
				return newJSONResponse(200, "data: "+intelligenceTestSample("late-model", outputs[0].Text)+"\n\n"), nil
			}
		}}
		svc := &AccountTestService{cfg: &config.Config{}, httpUpstream: upstream}
		result := svc.executeIntelligenceProbe(context.Background(), intelligenceSamplingTestAccount("responses"), "actual", OpenAIIntelligenceDetectionRule{Model: "actual", parallelRequests: true}, nil, nil, intelligenceSampleBudget{time.Minute, time.Minute}, round).LMDetector
		require.Equal(t, time.Second, time.Since(started))
		require.Equal(t, int32(intelligenceSamples), sent.Load())
		require.Equal(t, int32(intelligenceSamples), finished.Load())
		require.Equal(t, intelligenceSamples, result.Execution.Requests)
		require.Equal(t, []int{0}, round.accepted)
		require.Equal(t, []int{1}, round.checks)
		require.Equal(t, 1, result.Analysis.ValidSamples)
		require.Len(t, result.Samples, 1)
		require.Equal(t, "completed", result.Execution.Status)
		require.Empty(t, result.Execution.Reason)
		require.Equal(t, "accepted-model", result.ResponseModel)
		require.Equal(t, IntelligenceUsage{InputTokens: 11, OutputTokens: 17, TotalTokens: 28}, result.Usage)
	})
}

func TestIntelligenceSamplingParallelPreservesFirstLeaseOrHTTP429Termination(t *testing.T) {
	bank, _ := intelligenceLMFixture(t)
	for _, leaseFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("lease_first_%t", leaseFirst), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				round := intelligenceSamplingTestRound(bank, 0)
				var roleMu sync.Mutex
				roles := map[*proberequest.Budget]int{}
				var sent atomic.Int32
				allSent := make(chan struct{})
				guard := func(ctx context.Context) error {
					budget := proberequest.FromContext(ctx)
					if budget == nil {
						return errIntelligenceRouteLeaseLost
					}
					roleMu.Lock()
					role, found := roles[budget]
					if !found {
						role = len(roles)
						roles[budget] = role
					}
					roleMu.Unlock()
					if role != 0 {
						return nil
					}
					<-allSent
					if !leaseFirst {
						<-ctx.Done()
					}
					return errIntelligenceRouteLeaseLost
				}
				upstream := &intelligenceConcurrentHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					roleMu.Lock()
					role := roles[proberequest.FromContext(req.Context())]
					roleMu.Unlock()
					if sent.Add(1) == 2 {
						close(allSent)
					}
					<-allSent
					if role == 1 {
						if leaseFirst {
							<-req.Context().Done()
						}
						return newJSONResponse(429, `{"type":"error","usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}`), nil
					}
					<-req.Context().Done()
					return nil, req.Context().Err()
				}}
				svc := &AccountTestService{cfg: &config.Config{}, httpUpstream: upstream}
				result := svc.executeIntelligenceProbe(context.Background(), intelligenceSamplingTestAccount("responses"), "actual", OpenAIIntelligenceDetectionRule{Model: "actual", parallelRequests: true}, nil, guard, intelligenceSampleBudget{time.Minute, time.Minute}, round).LMDetector
				require.Equal(t, int32(2), sent.Load())
				require.Equal(t, 2, result.Execution.Requests)
				require.Zero(t, result.Analysis.ValidSamples)
				require.Equal(t, IntelligenceUsage{InputTokens: 2, OutputTokens: 3, TotalTokens: 5}, result.Usage)
				if leaseFirst {
					require.Equal(t, "failed", result.Execution.Status)
					require.Equal(t, "lease_lost", result.Execution.Reason)
				} else {
					require.Equal(t, "discarded", result.Execution.Status)
					require.Equal(t, "account_rate_limited", result.Execution.Reason)
				}
			})
		})
	}
}

func TestIntelligenceSamplingParallelHTTP429FreezesAcceptedEvidence(t *testing.T) {
	bank, outputs := intelligenceLMFixture(t)
	for _, validBeforeLimit := range []bool{false, true} {
		t.Run(fmt.Sprint(validBeforeLimit), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				round := intelligenceSamplingTestRound(bank, 0)
				var sent atomic.Int32
				allSent := make(chan struct{})
				upstream := &intelligenceConcurrentHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					body, err := io.ReadAll(req.Body)
					require.NoError(t, err)
					if sent.Add(1) == intelligenceSamples {
						close(allSent)
					}
					<-allSent
					switch intelligenceSamplingPrompt(body, "responses") {
					case "slot-0":
						if !validBeforeLimit {
							<-req.Context().Done()
						}
					case "slot-1":
						if validBeforeLimit {
							time.Sleep(time.Second)
						}
						response := newJSONResponse(429, `{"type":"error","usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}`)
						response.Header.Set("Retry-After", "6000")
						return response, nil
					default:
						<-req.Context().Done()
					}
					return newJSONResponse(200, "data: "+intelligenceTestSample("actual", outputs[0].Text)+"\n\n"), nil
				}}
				svc := &AccountTestService{cfg: &config.Config{}, httpUpstream: upstream}
				result := svc.executeIntelligenceProbe(context.Background(), intelligenceSamplingTestAccount("responses"), "actual", OpenAIIntelligenceDetectionRule{Model: "actual", parallelRequests: true}, nil, nil, intelligenceSampleBudget{time.Minute, time.Minute}, round).LMDetector
				require.Equal(t, int32(intelligenceSamples), sent.Load())
				require.Equal(t, intelligenceSamples, result.Execution.Requests)
				require.Equal(t, IntelligenceUsage{InputTokens: 6, OutputTokens: 9, TotalTokens: 15}, result.Usage)
				if validBeforeLimit {
					require.Equal(t, 1, result.Analysis.ValidSamples)
					require.Equal(t, "completed", result.Execution.Status)
					require.Empty(t, result.Execution.Reason)
					require.Contains(t, []string{"match", "mismatch"}, result.Comparison.Status)
				} else {
					require.Zero(t, result.Analysis.ValidSamples)
					require.Equal(t, "discarded", result.Execution.Status)
					require.Equal(t, "account_rate_limited", result.Execution.Reason)
				}
			})
		})
	}
}

func TestIntelligenceSamplingParallelAcceptsCompletionOrder(t *testing.T) {
	bank, outputs := intelligenceLMFixture(t)
	synctest.Test(t, func(t *testing.T) {
		round := intelligenceSamplingTestRound(bank, 2)
		var sent atomic.Int32
		allSent := make(chan struct{})
		upstream := &intelligenceConcurrentHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
			body, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			if sent.Add(1) == intelligenceSamples {
				close(allSent)
			}
			<-allSent
			switch intelligenceSamplingPrompt(body, "responses") {
			case "slot-0":
				time.Sleep(time.Second)
			case "slot-1":
				<-req.Context().Done()
				return nil, req.Context().Err()
			}
			return newJSONResponse(200, "data: "+intelligenceTestSample("actual", outputs[0].Text)+"\n\n"), nil
		}}
		svc := &AccountTestService{cfg: &config.Config{}, httpUpstream: upstream}
		result := svc.executeIntelligenceProbe(context.Background(), intelligenceSamplingTestAccount("responses"), "actual", OpenAIIntelligenceDetectionRule{Model: "actual", parallelRequests: true}, nil, nil, intelligenceSampleBudget{time.Minute, time.Minute}, round).LMDetector
		require.Equal(t, []int{2, 0}, round.accepted)
		require.Equal(t, []int{1, 2}, round.checks)
		require.Equal(t, intelligenceSamples, result.Execution.Requests)
		require.Equal(t, 2, result.Analysis.ValidSamples)
		require.Equal(t, "completed", result.Execution.Status)
		require.Empty(t, result.Execution.Reason)
	})
}

func TestIntelligenceSamplingExternalCancellationRetainsEvidence(t *testing.T) {
	bank, outputs := intelligenceLMFixture(t)
	for _, parallel := range []bool{false, true} {
		for _, timeout := range []bool{false, true} {
			t.Run(fmt.Sprintf("parallel_%t/timeout_%t", parallel, timeout), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					ctx, cancel := context.WithCancelCause(context.Background())
					defer cancel(nil)
					cause := error(errIntelligenceCancelled)
					want := "cancelled"
					if timeout {
						cause, want = context.DeadlineExceeded, "timeout"
					}
					time.AfterFunc(time.Second, func() { cancel(cause) })
					round := intelligenceSamplingTestRound(bank, 0)
					var calls atomic.Int32
					upstream := &intelligenceConcurrentHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
						calls.Add(1)
						body, err := io.ReadAll(req.Body)
						require.NoError(t, err)
						if intelligenceSamplingPrompt(body, "responses") == "slot-0" {
							return newJSONResponse(200, "data: "+intelligenceTestSample("actual", outputs[0].Text)+"\n\n"), nil
						}
						<-req.Context().Done()
						return nil, req.Context().Err()
					}}
					svc := &AccountTestService{cfg: &config.Config{}, httpUpstream: upstream}
					result := svc.executeIntelligenceProbe(ctx, intelligenceSamplingTestAccount("responses"), "actual", OpenAIIntelligenceDetectionRule{Model: "actual", parallelRequests: parallel}, nil, nil, intelligenceSampleBudget{time.Minute, time.Minute}, round).LMDetector
					require.Equal(t, want, result.Execution.Reason)
					require.Equal(t, 1, result.Analysis.ValidSamples)
					require.Contains(t, []string{"match", "mismatch"}, result.Comparison.Status)
					require.Equal(t, int(calls.Load()), result.Execution.Requests)
					if parallel {
						require.Equal(t, int32(3), calls.Load())
					} else {
						require.Equal(t, int32(2), calls.Load())
					}
				})
			})
		}
	}
}

func TestIntelligenceGenericTextHTTPStatusIgnoresErrorText(t *testing.T) {
	bank, _ := intelligenceLMFixture(t)
	for _, status := range []int{http.StatusOK, http.StatusBadRequest} {
		upstream := &intelligenceConcurrentHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
			// Neither provider error text nor its JSON code is an HTTP status.
			return newJSONResponse(status, "data: {\"type\":\"error\",\"error\":{\"type\":\"rate_limit_error\",\"code\":429,\"message\":\"http_529 429 Too Many Requests\"}}\n\n"), nil
		}}
		svc := &AccountTestService{cfg: &config.Config{}, httpUpstream: upstream}
		result := svc.probeLMForTest(context.Background(), intelligenceSamplingTestAccount("anthropic"), "actual", OpenAIIntelligenceDetectionRule{Model: "actual"}, bank)
		require.Equal(t, intelligenceSamples, result.Execution.Requests)
		require.NotContains(t, result.Execution.Reason, "retry_exhausted")
		if status == http.StatusBadRequest {
			require.Equal(t, "http_400", result.Execution.Reason)
		}
	}
}

func TestIntelligenceGenericTextRetryAfterAndUsage(t *testing.T) {
	bank, outputs := intelligenceLMFixture(t)
	for _, trigger := range []string{"manual", "scheduled", "condition"} {
		t.Run(trigger, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				started := time.Now()
				var mu sync.Mutex
				var prompts []string
				upstream := &intelligenceConcurrentHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					body, err := io.ReadAll(req.Body)
					require.NoError(t, err)
					mu.Lock()
					prompts = append(prompts, intelligenceSamplingPrompt(body, "anthropic"))
					call := len(prompts)
					mu.Unlock()
					if call == 1 {
						response := newJSONResponse(529, `{"error":{"message":"busy"},"usage":{"input_tokens":7,"output_tokens":11}}`)
						response.Header.Set("Retry-After", time.Now().Add(7*time.Second).Format(http.TimeFormat))
						return response, nil
					}
					text := strings.ReplaceAll(outputs[0].Text, "\n", " ")
					bodyText := fmt.Sprintf("data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":2}}}\n\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"text\":%q}}\n\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":3}}\n\ndata: {\"type\":\"message_stop\"}\n\n", text)
					return newJSONResponse(200, bodyText), nil
				}}
				svc := &AccountTestService{cfg: &config.Config{}, httpUpstream: upstream}
				result := svc.probeLMEventsForTest(context.WithValue(context.Background(), intelligenceSourceKey{}, trigger), intelligenceSamplingTestAccount("anthropic"), "actual", OpenAIIntelligenceDetectionRule{Model: "actual"}, nil, bank)
				require.Equal(t, 7*time.Second, time.Since(started))
				require.Equal(t, 4, result.Execution.Requests)
				require.Equal(t, intelligenceSamples, result.UsedOutputs)
				require.Equal(t, IntelligenceUsage{InputTokens: 13, OutputTokens: 20, TotalTokens: 33}, result.Usage)
				require.Equal(t, prompts[0], prompts[1])
				require.NotEqual(t, prompts[1], prompts[2])
				require.NotEqual(t, prompts[2], prompts[3])
			})
		})
	}
}
