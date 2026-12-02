//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/stretchr/testify/require"
)

func TestIntelligenceManualRateLimitAdmissionAndTerminalEnvelope(t *testing.T) {
	for _, gate := range []string{"account_rate_limit", "model_rate_limit", "inactive", "overload", "temporary", "credentials"} {
		t.Run(gate, func(t *testing.T) {
			svc, upstream, target := lmTestFixture(t)
			defer svc.Stop()
			ctx := context.Background()
			account, err := svc.accounts.GetByID(ctx, target.Account.ID)
			require.NoError(t, err)
			until := time.Now().Add(time.Hour)
			account.RateLimitResetAt = &until
			wantReason, discarded := "account_rate_limited", true
			switch gate {
			case "model_rate_limit":
				account.RateLimitResetAt = nil
				setAccountModelRateLimitSnapshot(account, account.GetMappedModel(target.Rule.Model), until, "http_429", time.Now())
			case "inactive":
				account.Status = "disabled"
				wantReason, discarded = "account_unavailable", false
			case "overload":
				account.OverloadUntil = &until
				wantReason, discarded = "account_unavailable", false
			case "temporary":
				account.TempUnschedulableUntil = &until
				wantReason, discarded = "account_unavailable", false
			case "credentials":
				account.Credentials = cloneMap(account.Credentials)
				delete(account.Credentials, "access_token")
				wantReason, discarded = "credentials_unavailable", false
			}
			svc.accounts.(*intelligenceMemoryAccounts).set(account)
			events := 0
			require.NoError(t, svc.ManualTest(ctx, account.ID, target.Rule.Model, func(event string, data any) error {
				if event != "result" && event != "done" {
					return nil
				}
				events++
				raw, err := json.Marshal(data)
				require.NoError(t, err)
				var envelope map[string]any
				require.NoError(t, json.Unmarshal(raw, &envelope))
				require.Equal(t, wantReason, envelope["reason"])
				require.Equal(t, false, envelope["saved"])
				if discarded {
					require.Equal(t, true, envelope["discarded"])
					require.NotContains(t, envelope, "result")
				} else {
					require.NotContains(t, envelope, "discarded")
				}
				return nil
			}))
			require.Equal(t, 2, events)
			require.Empty(t, upstream.requests)
			require.Zero(t, svc.store.client.Exists(ctx, lmResultKey(target.Target), lmPolicyResultKey(target.Target), lmHistoryKey(account.ID), lmCooldownKey(target.Target)).Val())
		})
	}
}

func TestIntelligenceManualTaskRateLimitedAdmissionReturnsDiscardReceipt(t *testing.T) {
	svc, upstream, target := lmTestFixture(t)
	defer svc.Stop()
	ctx := context.Background()
	account, err := svc.accounts.GetByID(ctx, target.Account.ID)
	require.NoError(t, err)
	until := time.Now().Add(time.Hour)
	account.RateLimitResetAt = &until
	svc.accounts.(*intelligenceMemoryAccounts).set(account)
	snapshot, reason := svc.StartManualTask(ctx, account.ID, target.Rule.Model)
	require.Empty(t, reason)
	require.NotNil(t, snapshot)
	svc.taskWG.Wait()
	require.Equal(t, "completed", snapshot.Status)
	require.True(t, snapshot.Discarded)
	require.Nil(t, snapshot.Result)
	require.Empty(t, snapshot.Samples)
	require.False(t, snapshot.Saved)
	terminal, err := svc.IntelligenceTask(ctx, account.ID, snapshot.TaskID)
	require.NoError(t, err)
	require.True(t, terminal.Discarded)
	require.Equal(t, "completed", terminal.Status)
	require.Zero(t, svc.store.client.Exists(ctx, intelligenceTaskKeyName(snapshot.TaskID)).Val())
	require.Empty(t, upstream.requests)
}

func TestIntelligenceManualAccountOverridePrediction(t *testing.T) {
	svc, upstream, target := intelligenceManualFixture(t)
	ctx := context.Background()
	account, err := svc.accounts.GetByID(ctx, target.Target.AccountID)
	require.NoError(t, err)
	account.Credentials["model_mapping"] = map[string]any{"new-model": "wire-model"}
	account.Extra = map[string]any{IntelligenceDetectionConfigExtraKey: map[string]any{"mode": "enabled", "rules": []any{map[string]any{"model": "new-model", "mode": "enable"}}}}
	svc.accounts.(*intelligenceMemoryAccounts).set(account)
	var final IntelligenceManualResult
	require.NoError(t, svc.ManualTest(ctx, account.ID, "new-model", func(event string, data any) error {
		if event == "result" {
			final = data.(IntelligenceManualResult)
		}
		return nil
	}))
	require.True(t, final.Saved)
	require.Equal(t, "prediction_only", observeLMProbe(final.Result).Category)
	require.NotEmpty(t, observeLMProbe(final.Result).Prediction)
	require.Empty(t, observeLMProbe(final.Result).ExpectedModelID)
	require.False(t, observeLMProbe(final.Result).AffectsBlocking)
	require.Len(t, upstream.requests, 3)
	cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
	require.NoError(t, err)
	resolved := intelligenceSupportedTarget(t, svc.settings, account, cfg)
	record, err := svc.store.testLMRecord(ctx, resolved.Target)
	require.NoError(t, err)
	require.NotNil(t, record)
	require.Equal(t, "prediction_only", record.History[0].Verdict)
	status := BuildIntelligenceStatuses(ctx, svc.settings, svc.store, []*Account{account})[account.ID]
	require.NotNil(t, status)
	for _, model := range status.Models {
		if model.RequestModel == "new-model" && !model.RequireCompact {
			require.False(t, model.Blocked)
			require.Len(t, model.LMHistory, 1)
			require.Equal(t, "prediction_only", model.LMHistory[0].Comparison.Status)
		}
	}
}

func TestIntelligenceRemovedCatalogModelRejectsNewExecution(t *testing.T) {
	for _, passthrough := range []bool{false, true} {
		t.Run(fmt.Sprintf("passthrough_%t", passthrough), func(t *testing.T) {
			svc, upstream, original := intelligenceManualFixture(t)
			ctx := context.Background()
			account, err := svc.accounts.GetByID(ctx, original.Account.ID)
			require.NoError(t, err)
			account.Credentials = map[string]any{"access_token": "token", "plan_type": "free", "openai_passthrough": passthrough}
			svc.accounts.(*intelligenceMemoryAccounts).set(account)
			cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
			require.NoError(t, err)
			cfg.Rules[0].Model = "astra"
			repo := svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo
			intelligenceSaveTestConfig(t, repo, cfg)
			repo.values[SettingKeyOpenAIFreeModelIDs] = `["astra"]`
			repo.values[SettingKeyOpenAIFreeModelIDs] = `["gpt-5.4"]`
			svc.runRound(ctx)
			var result IntelligenceManualResult
			require.NoError(t, svc.ManualTest(ctx, account.ID, "astra", func(event string, data any) error {
				if event == "result" {
					result = data.(IntelligenceManualResult)
				}
				return nil
			}))
			require.Equal(t, "unsupported_model", result.Reason)
			require.False(t, result.Saved)
			require.Empty(t, upstream.requests, "neither automatic nor manual detection may sample the removed model")
		})
	}
}

func TestIntelligenceManualAccountOverrideRejectsUnsupportedRoute(t *testing.T) {
	svc, upstream, target := intelligenceManualFixture(t)
	account, err := svc.accounts.GetByID(context.Background(), target.Target.AccountID)
	require.NoError(t, err)
	account.Credentials["model_mapping"] = map[string]any{"gpt-5.4": "gpt-5.4"}
	account.Extra = map[string]any{IntelligenceDetectionConfigExtraKey: map[string]any{
		"mode": "enabled", "activation_revision": "override",
		"rules": []any{map[string]any{"model": "gpt-5.6-sol", "mode": "observe"}},
	}}
	svc.accounts.(*intelligenceMemoryAccounts).set(account)
	var result IntelligenceManualResult
	require.NoError(t, svc.ManualTest(context.Background(), account.ID, "gpt-5.6-sol", func(event string, data any) error {
		if event == "result" {
			result = data.(IntelligenceManualResult)
		}
		return nil
	}))
	require.Equal(t, "unsupported_model", result.Reason)
	require.False(t, result.Saved)
	require.Empty(t, upstream.requests)
}

func TestIntelligenceManualStoppedAccountRetainsGates(t *testing.T) {
	for _, gate := range []string{"inactive", "expired", "rate-limit", "overload", "temporary", "quota", "global", "account", "unsupported", "credentials", "token-expired", "busy"} {
		t.Run(gate, func(t *testing.T) {
			svc, upstream, target := intelligenceManualFixture(t)
			ctx := context.Background()
			account, err := svc.accounts.GetByID(ctx, target.Target.AccountID)
			require.NoError(t, err)
			account.Schedulable = false
			future, past := time.Now().Add(time.Hour), time.Now().Add(-time.Hour)
			model := target.Rule.Model
			switch gate {
			case "inactive":
				account.Status = "disabled"
			case "expired":
				account.AutoPauseOnExpired, account.ExpiresAt = true, &past
			case "rate-limit":
				account.RateLimitResetAt = &future
			case "overload":
				account.OverloadUntil = &future
			case "temporary":
				account.TempUnschedulableUntil = &future
			case "quota":
				account.Type = AccountTypeAPIKey
				account.Extra = map[string]any{"quota_limit": float64(1), "quota_used": float64(1)}
			case "global":
				cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
				require.NoError(t, err)
				cfg.Enabled = false
				svc.settings, _ = intelligenceTestSettings(t, svc.store, cfg)
			case "account":
				account.Extra = map[string]any{IntelligenceDetectionConfigExtraKey: map[string]any{"mode": "disabled"}}
			case "unsupported":
				model = "unsupported-model"
			case "credentials":
				account.Credentials = map[string]any{}
			case "token-expired":
				account.Credentials = cloneMap(account.Credentials)
				account.Credentials["expires_at"] = past.Format(time.RFC3339)
			case "busy":
				release, ok := svc.acquireTarget(target.Target)
				require.True(t, ok)
				defer release()
			}
			svc.accounts.(*intelligenceMemoryAccounts).set(account)
			terminal := false
			automaticDisabled := gate == "global" || gate == "account"
			require.NoError(t, svc.ManualTest(ctx, account.ID, model, func(event string, data any) error {
				if event == "result" {
					result := data.(IntelligenceManualResult)
					require.Equal(t, automaticDisabled, result.Saved)
					if automaticDisabled {
						require.False(t, result.Result.LMDetector.Policy.Applied)
					}
				}
				terminal = terminal || event == "done"
				return nil
			}))
			require.True(t, terminal)
			if automaticDisabled {
				require.NotEmpty(t, upstream.requests)
			} else {
				require.Empty(t, upstream.requests)
			}
			fresh, err := svc.accounts.GetByID(ctx, account.ID)
			require.NoError(t, err)
			require.False(t, fresh.Schedulable)
		})
	}
}

func intelligenceManualFixture(t *testing.T) (*OpenAIIntelligenceService, *queuedHTTPUpstream, IntelligenceAccountTarget) {
	t.Helper()
	return intelligenceManualFixtureWithConfig(t, nil)
}

// These transport/lifecycle fixtures exercise every slot with one request each.
func intelligenceManualFullSamplingFixture(t *testing.T) (*OpenAIIntelligenceService, *queuedHTTPUpstream, IntelligenceAccountTarget) {
	t.Helper()
	return intelligenceManualFixtureWithConfig(t, func(cfg *OpenAIIntelligenceDetectionConfig) {
		cfg.MatchPassRate, cfg.MismatchPassRate = 100, 100
		cfg.RequestErrorRetryCount = 0
	})
}

func intelligenceManualFixtureWithConfig(t *testing.T, configure func(*OpenAIIntelligenceDetectionConfig)) (*OpenAIIntelligenceService, *queuedHTTPUpstream, IntelligenceAccountTarget) {
	t.Helper()
	store := intelligenceConfiguredStore(t)
	cfg := intelligenceMatchingConfig(t, store).withSamplingDefaults()
	if configure != nil {
		configure(&cfg)
	}
	settings, _ := intelligenceTestSettings(t, store, cfg)
	account := intelligenceSchedulingAccount(91)
	accounts := &intelligenceMemoryAccounts{rows: map[int64]*Account{account.ID: account}}
	upstream := &queuedHTTPUpstream{responses: intelligenceRoundResponses()}
	svc := NewOpenAIIntelligenceService(settings, store, &AccountTestService{httpUpstream: upstream}, accounts)
	return svc, upstream, intelligenceSupportedTarget(t, settings, account, cfg)
}

type intelligenceFailingSummaryClient struct{ redis.UniversalClient }
type intelligenceFailingSummaryPipeline struct{ redis.Pipeliner }

func (p intelligenceFailingSummaryPipeline) Exec(context.Context) ([]redis.Cmder, error) {
	return nil, errors.New("storage failed")
}
func (c intelligenceFailingSummaryClient) TxPipeline() redis.Pipeliner {
	return intelligenceFailingSummaryPipeline{c.UniversalClient.TxPipeline()}
}

func (c intelligenceFailingSummaryClient) Set(ctx context.Context, key string, value any, ttl time.Duration) *redis.StatusCmd {
	if strings.HasPrefix(key, "intelligence:engines:lm-detector:result:") {
		return redis.NewStatusResult("", errors.New("storage failed"))
	}
	return c.UniversalClient.Set(ctx, key, value, ttl)
}

type intelligenceLeaseReadErrorClient struct {
	redis.UniversalClient
	fail atomic.Bool
}

func (c *intelligenceLeaseReadErrorClient) Get(ctx context.Context, key string) *redis.StringCmd {
	if c.fail.Load() && strings.HasPrefix(key, "intelligence:engines:lm-detector:lease:") {
		return redis.NewStringResult("", errors.New("lease lookup unavailable"))
	}
	return c.UniversalClient.Get(ctx, key)
}

func TestIntelligenceManualStreamsProgressBeforeCompletion(t *testing.T) {
	svc, upstream, target := intelligenceManualFixture(t)
	reader, writer := io.Pipe()
	upstream.responses[0].Body = reader
	progress := make(chan IntelligenceProgress, 2)
	finished := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); reader.Close(); writer.Close() })
	go func() {
		finished <- svc.ManualTest(ctx, 91, target.Rule.Model, func(name string, data any) error {
			if name == "progress" {
				value := data.(IntelligenceProgress)
				if value.Delta != "" {
					progress <- value
				}
			}
			return nil
		})
	}()
	_, err := io.WriteString(writer, "data: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"id\":\"msg\",\"type\":\"message\",\"role\":\"assistant\"}}\n\n")
	require.NoError(t, err)
	for _, delta := range []string{"one", "two"} {
		raw, _ := json.Marshal(map[string]any{"type": "response.output_text.delta", "item_id": "msg", "output_index": 0, "delta": delta})
		_, err = io.WriteString(writer, "data: "+string(raw)+"\n\n")
		require.NoError(t, err)
		select {
		case value := <-progress:
			require.Equal(t, delta, value.Delta)
			require.Equal(t, 1, value.Index)
			require.Equal(t, 3, value.Total)
			require.NotEmpty(t, value.Prompt)
		case <-time.After(time.Second):
			t.Fatal("manual progress was buffered")
		}
		select {
		case <-finished:
			t.Fatal("manual request completed before terminal")
		default:
		}
	}
	cancel()
	require.NoError(t, writer.Close())
	select {
	case err := <-finished:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("cancel did not finish")
	}
}

func TestIntelligenceManualStorageFailureIsExplicit(t *testing.T) {
	svc, upstream, target := intelligenceManualFullSamplingFixture(t)
	svc.store.client = intelligenceFailingSummaryClient{svc.store.client}
	var final IntelligenceManualResult
	require.NoError(t, svc.ManualTest(context.Background(), 91, target.Rule.Model, func(name string, data any) error {
		if name == "result" {
			final = data.(IntelligenceManualResult)
		}
		return nil
	}))
	require.Len(t, upstream.requests, 3)
	require.Equal(t, "match", observeLMProbe(final.Result).Category)
	require.False(t, final.Saved)
	require.Equal(t, "storage_error", final.Reason)
	record, err := svc.store.testLMRecord(context.Background(), target.Target)
	require.NoError(t, err)
	require.Nil(t, record)
	require.Empty(t, svc.running)
}

func TestIntelligenceRoundLogsCorrelateWithStoredSummary(t *testing.T) {
	for _, trigger := range []string{"manual", "background"} {
		for _, fail := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/failure=%v", trigger, fail), func(t *testing.T) {
				svc, upstream, target := intelligenceManualFullSamplingFixture(t)
				if fail {
					upstream.responses[1] = newJSONResponse(200, "data: {\"type\":\"response.completed\",\"response\":{\"output\":[]}}\n\n")
				}
				var logs bytes.Buffer
				previous := slog.Default()
				slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
				t.Cleanup(func() { slog.SetDefault(previous) })
				if trigger == "manual" {
					require.NoError(t, svc.ManualTest(context.Background(), target.Target.AccountID, target.Rule.Model, nil))
				} else {
					cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(context.Background())
					require.NoError(t, err)
					svc.probe(context.Background(), cfg, target, nil)
				}
				record, err := svc.store.testLMRecord(context.Background(), target.Target)
				require.NoError(t, err)
				require.NotNil(t, record)
				require.Len(t, record.History, 1)
				summary := record.History[0]
				require.NotEmpty(t, summary.RoundID)
				samples, rounds := 0, 0
				for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
					var entry map[string]any
					require.NoError(t, json.Unmarshal([]byte(line), &entry))
					if entry["msg"] != "intelligence probe sample completed" && entry["msg"] != "intelligence probe round completed" {
						continue
					}
					require.Equal(t, summary.RoundID, entry["round_id"])
					require.Equal(t, trigger, entry["trigger"])
					if entry["msg"] == "intelligence probe sample completed" {
						samples++
						require.Equal(t, float64(samples), entry["sample_index"])
						if fail && samples == 2 {
							require.Equal(t, "missing_text", entry["category"])
						}
					} else {
						rounds++
					}
				}
				if fail {
					require.Equal(t, "missing_text", summary.Reason)
					require.Equal(t, "missing_text", summary.Execution.Reason)
					require.Equal(t, "match", summary.Comparison.Status)
					require.Equal(t, 2, summary.UsedOutputs)
				}
				require.Equal(t, intelligenceSamples, samples)
				require.Equal(t, 1, rounds)
				require.NotContains(t, logs.String(), intelligenceRoundText())
				for _, body := range upstream.requestBodies {
					var request struct {
						Input []struct {
							Content []struct {
								Text string `json:"text"`
							} `json:"content"`
						} `json:"input"`
					}
					require.NoError(t, json.Unmarshal(body, &request))
					for _, input := range request.Input {
						for _, part := range input.Content {
							if part.Text != "" {
								require.NotContains(t, logs.String(), part.Text)
							}
						}
					}
				}
			})
		}
	}
}

func TestIntelligenceManualEventsAndNativeHistory(t *testing.T) {
	svc, upstream, target := intelligenceManualFullSamplingFixture(t)
	var names, prompts []string
	var final IntelligenceManualResult
	err := svc.ManualTest(context.Background(), target.Target.AccountID, target.Rule.Model, func(name string, data any) error {
		names = append(names, name)
		switch name {
		case "progress":
			p := data.(IntelligenceProgress)
			if p.Status == "pending" || p.ReceivedCount > 0 || p.Delta != "" {
				break
			}
			prompts = append(prompts, p.Prompt)
			require.Equal(t, len(prompts), p.Index)
		case "sample":
			sample := data.(*IntelligenceSample)
			require.True(t, sample.Valid)
			require.Equal(t, "completed", sample.Status)
			require.Equal(t, intelligenceRoundText(), sample.Answer)
		case "result":
			final = data.(IntelligenceManualResult)
		}
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, []string{"start", "progress", "progress", "progress", "progress", "progress", "sample", "progress", "progress", "sample", "progress", "progress", "sample", "result", "done"}, names)
	require.True(t, final.Saved)
	require.Equal(t, "match", observeLMProbe(final.Result).Category)
	require.Len(t, upstream.requests, 3)
	record, err := svc.store.testLMRecord(context.Background(), target.Target)
	require.NoError(t, err)
	require.NotNil(t, record)
	require.Len(t, record.History, 1)
	require.NotEmpty(t, observeLMProbe(final.Result).RoundID)
	require.Equal(t, observeLMProbe(final.Result).RoundID, record.History[0].RoundID)
	raw, err := svc.store.client.Get(context.Background(), IntelligenceResultKey(target.Target)).Result()
	require.NoError(t, err)
	for _, prompt := range prompts {
		require.Contains(t, raw, prompt)
	}
	require.Contains(t, raw, intelligenceRoundText())
	require.Contains(t, raw, "\"prompt\"")
	require.Contains(t, raw, "\"answer\"")
	require.Empty(t, svc.running)
}

func TestIntelligenceManualAndWorkerShareAdmission(t *testing.T) {
	svc, upstream, target := intelligenceManualFixture(t)
	cfg := DefaultOpenAIIntelligenceDetectionConfig()
	release, ok := svc.acquireAutomaticTarget(target.Target, cfg)
	require.True(t, ok)
	var events []string
	require.NoError(t, svc.ManualTest(context.Background(), 91, target.Rule.Model, func(name string, data any) error {
		events = append(events, name)
		raw, err := json.Marshal(data)
		require.NoError(t, err)
		require.JSONEq(t, `{"saved":false,"reason":"busy","status":"busy"}`, string(raw))
		return nil
	}))
	require.Equal(t, []string{"done"}, events)
	require.Empty(t, upstream.requests)
	svc.runRound(context.Background())
	require.Empty(t, upstream.requests)
	for id := int64(92); id <= 94; id++ {
		next := target.Target
		next.AccountID = id
		r, ok := svc.acquireAutomaticTarget(next, cfg)
		require.True(t, ok)
		defer r()
	}
	next := target.Target
	next.AccountID = 95
	_, ok = svc.acquireAutomaticTarget(next, cfg)
	require.False(t, ok)
	release()
	lastRelease, ok := svc.acquireAutomaticTarget(next, cfg)
	require.True(t, ok)
	lastRelease()
}

func TestIntelligenceManualUnconfiguredRuleZeroSampling(t *testing.T) {
	svc, upstream, _ := intelligenceManualFixture(t)
	var final IntelligenceManualResult
	require.NoError(t, svc.ManualTest(context.Background(), 91, "unknown-model", func(name string, data any) error {
		if name == "result" {
			final = data.(IntelligenceManualResult)
		}
		return nil
	}))
	require.False(t, final.Saved)
	require.Equal(t, "unsupported_model", final.Reason)
	require.Empty(t, upstream.requests)
}

type intelligenceManualCancelOnCloseBody struct {
	io.ReadCloser
	cancel func()
}

func (b intelligenceManualCancelOnCloseBody) Close() error {
	b.cancel()
	return b.ReadCloser.Close()
}

type intelligenceManualSummaryContextClient struct {
	redis.UniversalClient
	onSave func(context.Context) error
}

func (c intelligenceManualSummaryContextClient) Set(ctx context.Context, key string, value any, ttl time.Duration) *redis.StatusCmd {
	if strings.HasPrefix(key, "intelligence:engines:lm-detector:result:") {
		if err := c.onSave(ctx); err != nil {
			return redis.NewStatusResult("", err)
		}
	}
	return c.UniversalClient.Set(ctx, key, value, ttl)
}

type intelligenceCancelLookupClient struct {
	redis.UniversalClient
	onLookup func()
}

func (c intelligenceCancelLookupClient) Exists(ctx context.Context, keys ...string) *redis.IntCmd {
	for _, key := range keys {
		if strings.HasPrefix(key, "intelligence:engines:lm-detector:task:") && strings.HasSuffix(key, ":cancel") {
			c.onLookup()
			break
		}
	}
	return c.UniversalClient.Exists(ctx, keys...)
}

func TestIntelligenceFinalizationPreservesFirstCauseBeforeLaterUserCancellation(t *testing.T) {
	for _, source := range []string{"manual", "background"} {
		for _, stop := range []struct {
			reason string
			cause  error
		}{
			{"service_stopped", errIntelligenceServiceStopped}, {"lease_lost", errIntelligenceRouteLeaseLost},
			{"lease_check_failed", errIntelligenceRouteLeaseCheck}, {"timeout", context.DeadlineExceeded},
		} {
			t.Run(source+"/"+stop.reason, func(t *testing.T) {
				svc, upstream, target := intelligenceManualFullSamplingFixture(t)
				task := newIntelligenceTask(target.Target.AccountID, target.Rule.Model, source)
				ctx := context.WithValue(context.Background(), intelligenceSourceKey{}, source)
				ctx = context.WithValue(ctx, intelligenceTaskKey{}, task)
				ctx, cancel := context.WithCancelCause(ctx)
				defer cancel(nil)
				ctx, release, ok := svc.acquireIntelligenceRoute(ctx, target.Target)
				require.True(t, ok)
				defer release()
				completed, lookups := false, 0
				client := svc.store.client
				svc.store.client = intelligenceCancelLookupClient{client, func() {
					if !completed {
						return
					}
					lookups++
					if lookups == 2 {
						// The final probe guard was healthy. Stop first, then deliver a
						// user marker while executeIntelligence is preparing persistence.
						cancel(stop.cause)
						require.NoError(t, client.Set(context.Background(), intelligenceTaskCancelKey(task.snapshot.TaskID), "1", intelligenceTaskRunningTTL).Err())
					}
				}}
				result, saved, reason := svc.executeIntelligence(ctx, target, nil, func(event string, data any) error {
					if sample, ok := data.(*IntelligenceSample); event == "sample" && ok && sample.Valid && sample.Index == intelligenceSamples {
						completed = true
					}
					return nil
				})
				require.GreaterOrEqual(t, lookups, 2)
				require.Len(t, upstream.requests, intelligenceSamples)
				require.ErrorIs(t, context.Cause(ctx), stop.cause)
				require.True(t, saved)
				require.Equal(t, stop.reason, reason)
				require.Equal(t, stop.reason, observeLMProbe(result).Reason)
				require.Equal(t, "match", observeLMProbe(result).Verdict)
				require.Equal(t, intelligenceSamples, observeLMProbe(result).UsedOutputs)
				record, err := svc.store.testLMRecord(context.Background(), target.Target)
				require.NoError(t, err)
				require.NotNil(t, record)
				require.Equal(t, stop.reason, record.History[0].Reason)
			})
		}
	}
}

func TestIntelligenceUpstreamFailureRetainsReasonAfterParentCancellation(t *testing.T) {
	for _, source := range []string{"manual", "background"} {
		t.Run(source, func(t *testing.T) {
			svc, _, target := intelligenceManualFixture(t)
			ctx, cancel := context.WithCancelCause(context.WithValue(context.Background(), intelligenceSourceKey{}, source))
			defer cancel(nil)
			ctx, release, ok := svc.acquireIntelligenceRoute(ctx, target.Target)
			require.True(t, ok)
			defer release()
			svc.tests.httpUpstream = &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
				cancel(errIntelligenceServiceStopped)
				return newJSONResponse(http.StatusUnauthorized, `{}`), nil
			}}
			result, saved, reason := svc.executeIntelligence(ctx, target, nil, nil)
			require.True(t, saved)
			require.Equal(t, "http_401", observeLMProbe(result).Reason)
			require.Equal(t, "http_401", reason)
			require.Empty(t, observeLMProbe(result).Verdict)
		})
	}
}

func TestIntelligenceFailedSamplePreservesUpstreamReasonWhenDeliveryFails(t *testing.T) {
	for _, source := range []string{"manual", "background"} {
		t.Run(source, func(t *testing.T) {
			svc, _, target := intelligenceManualFullSamplingFixture(t)
			ctx := context.WithValue(context.Background(), intelligenceSourceKey{}, source)
			ctx, release, ok := svc.acquireIntelligenceRoute(ctx, target.Target)
			require.True(t, ok)
			defer release()
			calls := 0
			svc.tests.httpUpstream = &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
				calls++
				if calls == 1 {
					return newJSONResponse(http.StatusOK, "data: "+intelligenceTestSample("actual", intelligenceRoundText())+"\n\n"), nil
				}
				return newJSONResponse(http.StatusInternalServerError, `{}`), nil
			}}
			result, saved, reason := svc.executeIntelligence(ctx, target, nil, func(event string, data any) error {
				if sample, ok := data.(*IntelligenceSample); event == "sample" && ok && !sample.Valid {
					return errors.New("observer unavailable")
				}
				return nil
			})
			require.Equal(t, 2, calls)
			require.True(t, saved)
			require.Equal(t, "http_500", reason)
			require.Equal(t, "http_500", observeLMProbe(result).Reason)
			require.Equal(t, "match", observeLMProbe(result).Verdict)
			require.Equal(t, 1, observeLMProbe(result).UsedOutputs)
		})
	}
}
