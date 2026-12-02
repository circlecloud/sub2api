//go:build unit

package service

import (
	"bytes"
	"context"

	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/lmdetector"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func lmTestFixture(t *testing.T) (*OpenAIIntelligenceService, *queuedHTTPUpstream, IntelligenceAccountTarget) {
	t.Helper()
	svc, upstream, old := intelligenceManualFixture(t)
	svc.store.initLMDetector(t.TempDir())
	archive := lmTestZIP(t, "2026-11-17T19:37:59Z", true)
	_, err := svc.settings.UpdateLMDetectorBank(context.Background(), bytes.NewReader(archive), int64(len(archive)))
	require.NoError(t, err)
	cfg := DefaultOpenAIIntelligenceDetectionConfig()
	cfg.Engine = IntelligenceEngineLMDetector
	cfg.Enabled = true
	cfg.GlobalDefaultEnabled = true
	cfg.Revision = "lm-test"
	cfg.DegradedModelRules = []OpenAIIntelligenceDegradedModelRule{{RequestModels: []string{old.Rule.Model}, TargetModels: []string{}}}
	cfg.Rules = []OpenAIIntelligenceDetectionRule{{Model: old.Rule.Model, Mode: IntelligenceModeEnable}}
	cfg.ModelMappings = []OpenAIIntelligenceModelMapping{{Model: old.Rule.Model, ExpectedModelID: "synthetic-b"}}
	base := cfg.Clone()
	intelligenceSaveTestConfig(t, svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, base)
	account, err := svc.accounts.GetByID(context.Background(), old.Target.AccountID)
	require.NoError(t, err)
	targets, err := resolveLMIntelligenceTargets(context.Background(), svc.settings, account, cfg, true, false)
	require.NoError(t, err)
	for _, target := range targets {
		if !target.RequireCompact {
			return svc, upstream, target
		}
	}
	t.Fatal("no LM target")
	return nil, nil, IntelligenceAccountTarget{}
}
func lmTestText() string { return strings.Repeat("47, 203, 12, 289, 156, 84, 231, 19, 312, 105, ", 34) }

func lmTestProbabilityBank(t *testing.T, svc *OpenAIIntelligenceService, tau float64, variable bool) *lmdetector.Snapshot {
	t.Helper()
	archive := lmTestZIPWithProbability(t, "2026-11-17T19:37:59Z", true, variable, tau)
	_, err := svc.settings.UpdateLMDetectorBank(context.Background(), bytes.NewReader(archive), int64(len(archive)))
	require.NoError(t, err)
	snapshot, err := svc.store.lmSnapshot(context.Background())
	require.NoError(t, err)
	return snapshot
}

func TestLMDetectorSamplingSnapshotAndDigest(t *testing.T) {
	defaults := DefaultOpenAIIntelligenceDetectionConfig()
	defaults.Revision = "stable-revision"
	rule := OpenAIIntelligenceDetectionRule{Model: "request", ExpectedModelID: "bank-model"}
	legacyRaw, err := json.Marshal([]any{IntelligenceEngineLMDetector, lmdetector.EngineCommit, defaults.configRevision(), defaults.ParallelRequests, defaults.LooseMode, defaults.Clone().DegradedModelRules, rule.Model, rule.ExpectedModelID})
	require.NoError(t, err)
	legacyDigest := intelligenceHash(legacyRaw)
	require.Equal(t, legacyDigest, (lmDetector{}).RuleDigest(defaults, rule))
	for _, tc := range []struct {
		name   string
		mutate func(*OpenAIIntelligenceDetectionConfig)
	}{
		{"match", func(c *OpenAIIntelligenceDetectionConfig) { c.MatchPassRate = 72.5 }},
		{"mismatch", func(c *OpenAIIntelligenceDetectionConfig) { c.MismatchPassRate = 98 }},
		{"retry", func(c *OpenAIIntelligenceDetectionConfig) { c.RequestErrorRetryCount = 2 }},
		{"zero_match", func(c *OpenAIIntelligenceDetectionConfig) { c.MatchPassRate = 0 }},
		{"zero_mismatch", func(c *OpenAIIntelligenceDetectionConfig) { c.MismatchPassRate = 0 }},
		{"zero_retry", func(c *OpenAIIntelligenceDetectionConfig) { c.RequestErrorRetryCount = 0 }},
		{"api_key_linked", func(c *OpenAIIntelligenceDetectionConfig) { c.LinkedModelRulesOAuthOnly = false }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := defaults.Clone()
			tc.mutate(&cfg)
			resolved := (&SettingService{}).lmResolvedRule(rule, cfg, nil)
			require.True(t, resolved.samplingConfigResolved)
			require.Equal(t, cfg.MatchPassRate, resolved.matchPassRate)
			require.Equal(t, cfg.MismatchPassRate, resolved.mismatchPassRate)
			require.Equal(t, cfg.RequestErrorRetryCount, resolved.requestErrorRetryCount)
			require.NotEqual(t, legacyDigest, (lmDetector{}).RuleDigest(cfg, rule))
			round := (lmDetector{}).NewRound(IntelligenceAccountTarget{Rule: resolved}, time.Now(), "snapshot").(*lmDetectorRound)
			require.Equal(t, cfg.MatchPassRate, round.matchPassRate)
			require.Equal(t, cfg.MismatchPassRate, round.mismatchPassRate)
		})
	}
	legacy := OpenAIIntelligenceDetectionConfig{Revision: defaults.Revision}
	require.Equal(t, legacyDigest, (lmDetector{}).RuleDigest(legacy, rule))
	resolved := (&SettingService{}).lmResolvedRule(rule, legacy, nil)
	require.EqualValues(t, intelligenceDefaultMatchPassRate, resolved.matchPassRate)
	require.EqualValues(t, intelligenceDefaultMismatchPassRate, resolved.mismatchPassRate)
	require.Equal(t, intelligenceDefaultRequestErrorRetryCount, resolved.requestErrorRetryCount)
	round := (lmDetector{}).NewRound(IntelligenceAccountTarget{Rule: rule}, time.Now(), "literal").(*lmDetectorRound)
	require.EqualValues(t, intelligenceDefaultMatchPassRate, round.matchPassRate)
	require.EqualValues(t, intelligenceDefaultMismatchPassRate, round.mismatchPassRate)
}

func TestLMDetectorConditionAndParallelUseEarlyStop(t *testing.T) {
	svc, _, target := lmTestFixture(t)
	t.Cleanup(svc.Stop)
	target.LMBank = lmTestProbabilityBank(t, svc, 10, false)
	for _, expected := range []string{"synthetic-a", "synthetic-b"} {
		for _, parallel := range []bool{false, true} {
			for _, full := range []bool{false, true} {
				target.Rule.ExpectedModelID = expected
				target.Rule.parallelRequests, target.Rule.requireFullSamples = parallel, full
				round := (lmDetector{}).NewRound(target, time.Now(), "early-stop").(*lmDetectorRound)
				round.Accept(intelligenceAcceptedSample{Sample: &IntelligenceSample{Valid: true, Answer: lmTestText()}, Challenge: IntelligenceChallenge{ExpectedCount: 300}})
				require.False(t, round.Continue(1, 0), "expected=%s parallel=%v requireFull=%v", expected, parallel, full)
			}
		}
	}
}

func TestLMResolvedRuleChannelPrefixFallback(t *testing.T) {
	for _, tt := range []struct {
		name, model, expected string
		bank                  []string
		mappings              []OpenAIIntelligenceModelMapping
	}{
		{name: "kiro prefix", model: "kiro/claude-opus-5.5", bank: []string{"claude-opus-5.5", "other"}, expected: "claude-opus-5.5"},
		{name: "dms prefix", model: "dms/claude-opus-5.5", bank: []string{"claude-opus-5.5", "other"}, expected: "claude-opus-5.5"},
		{name: "nested prefix", model: "custom/channel/claude-opus-5.5", bank: []string{"claude-opus-5.5", "other"}, expected: "claude-opus-5.5"},
		{name: "reasoning suffix", model: "kiro/gpt-6.1-sol-high", bank: []string{"gpt-6.1-sol", "other"}, expected: "gpt-6.1-sol"},
		{name: "thinking suffix", model: "dms/gemini-4-hydrogen-high", bank: []string{"gemini-4-hydrogen", "other"}, expected: "gemini-4-hydrogen"},
		{name: "explicit mapping", model: "kiro/claude-opus-5.5", bank: []string{"kiro/claude-opus-5.5", "other"}, mappings: []OpenAIIntelligenceModelMapping{{Model: "kiro/claude-opus-5.5", ExpectedModelID: "other"}}, expected: "other"},
		{name: "invalid mapping falls back", model: "kiro/claude-opus-5.5", bank: []string{"claude-opus-5.5", "other"}, mappings: []OpenAIIntelligenceModelMapping{{Model: "kiro/claude-opus-5.5", ExpectedModelID: "gone"}}, expected: "claude-opus-5.5"},
		{name: "complete bank ID", model: "kiro/claude-opus-5.5", bank: []string{"claude-opus-5.5", "kiro/claude-opus-5.5"}, expected: "kiro/claude-opus-5.5"},
		{name: "complete normalized name", model: "kiro/gpt-6.1-sol-high", bank: []string{"gpt-6.1-sol", "kiro/gpt-6.1-sol"}, expected: "kiro/gpt-6.1-sol"},
		{name: "bare exact ID", model: "kiro/gpt-6.1-sol", bank: []string{"gpt-6.1-sol-high", "gpt-6.1-sol"}, expected: "gpt-6.1-sol"},
		{name: "normalized bank ID retained", model: "kiro/gpt-6.1-sol-high", bank: []string{"gpt-6.1-sol-low", "other"}, expected: "gpt-6.1-sol-low"},
		{name: "ambiguous normalized IDs", model: "kiro/gpt-6.1-sol-high", bank: []string{"gpt-6.1-sol-low", "gpt-6.1-sol-medium"}},
		{name: "ambiguous reversed IDs", model: "kiro/gpt-6.1-sol-high", bank: []string{"gpt-6.1-sol-medium", "gpt-6.1-sol-low"}},
		{name: "missing fingerprint", model: "dms/claude-opus-5.5", bank: []string{"claude-opus-4.6", "other"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			manager, err := lmdetector.NewManager(t.TempDir())
			require.NoError(t, err)
			archive := lmTestZIP(t, "2026-11-17T19:37:59Z", true, tt.bank...)
			snapshot, err := manager.ImportZIP(context.Background(), bytes.NewReader(archive), int64(len(archive)))
			require.NoError(t, err)
			rule := OpenAIIntelligenceDetectionRule{Model: tt.model}
			resolved := (&SettingService{}).lmResolvedRule(rule, OpenAIIntelligenceDetectionConfig{ModelMappings: tt.mappings}, snapshot)
			require.Equal(t, tt.expected, resolved.ExpectedModelID)
			require.Equal(t, tt.model, resolved.Model)
			require.Empty(t, rule.ExpectedModelID)
		})
	}

	const supported = "kiro/claude-opus-5.5"
	const unrelated = "dms/claude-opus-5.5"
	require.True(t, intelligenceSupportsModel([]string{supported}, supported))
	require.False(t, intelligenceSupportsModel([]string{supported}, unrelated))
	cfg := OpenAIIntelligenceDetectionConfig{LinkedModelRules: []OpenAIIntelligenceLinkedModelRule{{ID: "channel", RequestModels: []string{supported, unrelated}, BlockedRequestModels: []string{supported, unrelated}}}}
	groups := intelligenceLinkedGroups(cfg, []string{supported})
	require.Len(t, groups, 1)
	require.Equal(t, []string{supported}, groups[0].Members)
}

func TestIntelligenceConfiguredRequestOrder(t *testing.T) {
	const version = IntelligenceEngineLMDetector
	for _, source := range []string{"manual", "background"} {
		for _, parallel := range []bool{false, true} {
			name := version + "/" + source + "/sequential"
			if parallel {
				name = version + "/" + source + "/parallel"
			}
			t.Run(name, func(t *testing.T) {
				svc, _, target := lmTestFixture(t)
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
				require.NoError(t, err)
				require.False(t, cfg.ParallelRequests)
				require.False(t, cfg.LooseMode)
				cfg.ParallelRequests = parallel
				intelligenceSaveTestConfig(t, svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, cfg)
				var mu sync.Mutex
				active, peak, requests := 0, 0, 0
				ready := make(chan struct{})
				svc.tests.httpUpstream = &intelligenceConcurrentHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					mu.Lock()
					active++
					requests++
					peak = max(peak, active)
					if parallel && requests == intelligenceSamples {
						close(ready)
					}
					mu.Unlock()
					if parallel {
						select {
						case <-ready:
						case <-req.Context().Done():
							return nil, req.Context().Err()
						}
					} else {
						time.Sleep(10 * time.Millisecond)
					}
					mu.Lock()
					active--
					mu.Unlock()
					return newJSONResponse(200, "data: "+intelligenceTestSample("actual", intelligenceRoundText())+"\n\n"), nil
				}}
				if source == "manual" {
					require.NoError(t, svc.ManualTest(ctx, target.Account.ID, target.Rule.Model, nil))
				} else {
					svc.runRound(ctx)
				}
				mu.Lock()
				defer mu.Unlock()
				require.Equal(t, intelligenceSamples, requests)
				if parallel {
					require.Equal(t, intelligenceSamples, peak)
				} else {
					require.Equal(t, 1, peak)
				}
			})
		}
	}
}

// Prefixes may carry a read error; further reads wait for this request's cancellation.
type intelligenceTargetBody struct {
	context   context.Context
	reader    *strings.Reader
	readError error
	closed    bool
}

func (b *intelligenceTargetBody) Read(p []byte) (int, error) {
	if b.reader.Len() > 0 {
		n, err := b.reader.Read(p)
		if b.reader.Len() == 0 && b.readError != nil {
			return n, b.readError
		}
		return n, err
	}
	<-b.context.Done()
	return 0, b.context.Err()
}
func (b *intelligenceTargetBody) Close() error { b.closed = true; return nil }

func TestIntelligenceLooseParallelCountsAndCancellation(t *testing.T) {
	const version = IntelligenceEngineLMDetector
	for _, mode := range []string{"wait", "cancelled", "wrapped_cancelled"} {
		t.Run(version+"/"+mode, func(t *testing.T) {
			svc, _, target := lmTestFixture(t)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
			require.NoError(t, err)
			cfg.ParallelRequests, cfg.LooseMode = true, true
			intelligenceSaveTestConfig(t, svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, cfg)
			targets, err := resolveIntelligenceAccountTargetsWithError(ctx, svc.settings, target.Account, cfg, true, false)
			require.NoError(t, err)
			for _, resolved := range targets {
				if !resolved.RequireCompact {
					target = resolved
					break
				}
			}
			task := newIntelligenceTask(target.Account.ID, target.Rule.Model, "manual")
			task.setTarget(target)
			ctx = context.WithValue(ctx, intelligenceTaskKey{}, task)
			ctx = context.WithValue(ctx, intelligenceSourceKey{}, "manual")
			ctx, release, owned := svc.acquireIntelligenceRoute(ctx, target.Target)
			require.True(t, owned)
			defer release()
			var mu sync.Mutex
			var bodies []*intelligenceTargetBody
			var equalCounts, excessCounts int
			svc.tests.httpUpstream = &intelligenceConcurrentHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				raw, _ := io.ReadAll(req.Body)
				prompt := gjson.GetBytes(raw, "input.0.content.0.text").String()
				snapshot := task.copy()
				expected := 0
				for _, sample := range snapshot.Samples {
					if sample.Prompt == prompt {
						expected = sample.ExpectedCount
					}
				}
				if expected <= 0 {
					return nil, errors.New("missing expected count before dispatch")
				}
				initial, _ := json.Marshal(map[string]any{"type": "response.output_text.delta", "item_id": "msg", "output_index": 0, "delta": strings.Repeat("47, ", expected)})
				extra, _ := json.Marshal(map[string]any{"type": "response.output_text.delta", "item_id": "msg", "output_index": 0, "delta": "203, "})
				prefix := "data: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"id\":\"msg\",\"type\":\"message\",\"role\":\"assistant\"}}\n\ndata: " + string(initial) + "\n\ndata: " + string(extra) + "\n\n"
				body := &intelligenceTargetBody{context: req.Context(), reader: strings.NewReader(prefix)}
				if mode == "cancelled" {
					body.readError = context.Canceled
				} else if mode == "wrapped_cancelled" {
					body.readError = errors.Join(errors.New("fixture stream closed"), context.Canceled)
				}
				mu.Lock()
				bodies = append(bodies, body)
				mu.Unlock()
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: body}, nil
			}}
			result, saved, reason := svc.executeIntelligence(ctx, target, nil, func(event string, data any) error {
				if p, ok := data.(IntelligenceProgress); ok {
					if p.ReceivedCount == p.ExpectedCount && p.ExpectedCount > 0 {
						equalCounts++
					}
					if p.ReceivedCount > p.ExpectedCount {
						excessCounts++
					}
				}
				return task.emit(event, data)
			})
			require.True(t, saved, reason)
			require.NoError(t, ctx.Err(), "a target stop must not cancel the round")
			require.NotNil(t, result.LMDetector)
			require.Equal(t, intelligenceSamples, result.LMDetector.Analysis.ValidSamples)
			require.GreaterOrEqual(t, equalCounts, intelligenceSamples)
			require.GreaterOrEqual(t, excessCounts, intelligenceSamples)
			snapshot := task.copy()
			require.Len(t, snapshot.Samples, intelligenceSamples)
			for index, sample := range snapshot.Samples {
				require.Equal(t, index+1, sample.Index)
				require.Equal(t, sample.ExpectedCount+1, sample.ReceivedCount)
				require.True(t, sample.Valid)
				require.Equal(t, "completed", sample.Status)
				require.Equal(t, "sampled", sample.Reason)
			}
			for _, body := range bodies {
				require.True(t, body.closed)
				require.ErrorIs(t, body.context.Err(), context.Canceled)
			}
			require.Equal(t, "completed", result.LMDetector.Execution.Status)
			require.Empty(t, result.LMDetector.Execution.Reason)
			for _, sample := range result.LMDetector.Samples {
				require.Equal(t, "sampled", sample.Reason)
				require.Equal(t, "target_reached", sample.Completion)
			}
		})
	}
}
func TestIntelligenceAntigravityBaseModelUsesRealDirectory(t *testing.T) {
	const model = "gemini-4-hydrogen"
	const version = IntelligenceEngineLMDetector
	t.Run(version, func(t *testing.T) {
		svc, _, old := lmTestFixture(t)
		ctx := context.Background()
		archive := lmTestZIP(t, "2026-11-17T19:37:59Z", true, model, "synthetic-b")
		_, err := svc.settings.UpdateLMDetectorBank(ctx, bytes.NewReader(archive), int64(len(archive)))
		require.NoError(t, err)
		cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
		require.NoError(t, err)
		cfg.Rules = []OpenAIIntelligenceDetectionRule{{Model: model, Mode: IntelligenceModeObserve}, {Model: "unrelated-gpt", Mode: IntelligenceModeObserve}}
		cfg.ModelMappings = nil
		repo := svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo
		repo.values[SettingKeyAntigravityModelIDs] = `["gemini-4-hydrogen-low","gemini-4-hydrogen-high"]`
		intelligenceSaveTestConfig(t, repo, cfg)
		account, err := svc.accounts.GetByID(ctx, old.Account.ID)
		require.NoError(t, err)
		account.Platform, account.Type = PlatformAntigravity, AccountTypeAPIKey
		account.Credentials = map[string]any{"api_key": "mock-key", "base_url": "https://provider.example"}
		svc.accounts.(*intelligenceMemoryAccounts).set(account)
		svc.tests.cfg, svc.tests.settingService, svc.tests.accountRepo = &config.Config{}, svc.settings, svc.accounts
		targets, err := resolveIntelligenceAccountTargetsWithError(ctx, svc.settings, account, cfg, true, false)
		require.NoError(t, err)
		for _, target := range targets {
			if target.Rule.Model == model {
				require.Empty(t, target.UnsupportedReason)
				require.Equal(t, model, target.Rule.ExpectedModelID)
				require.Equal(t, model+"-low", target.Target.Model)
			} else {
				require.Equal(t, "unsupported_model", target.UnsupportedReason)
			}
		}
		status := BuildIntelligenceStatuses(ctx, svc.settings, svc.store, []*Account{account})[account.ID]
		require.Contains(t, status.SupportedModels, model+"-low")
		require.True(t, intelligenceSupportsModel(status.SupportedModels, model))
		require.False(t, intelligenceSupportsModel(status.SupportedModels, "unrelated-gpt"))
		for _, item := range status.Models {
			if item.RequestModel == model {
				require.NotEqual(t, "unsupported_model", item.PausedReason)
			}
		}
		requests := 0
		svc.tests.httpUpstream = &intelligenceConcurrentHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
			requests++
			require.Contains(t, req.URL.Path, model+"-low")
			chunk, _ := json.Marshal(map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"parts": []any{map[string]any{"text": intelligenceRoundText()}}}, "finishReason": "STOP"}}})
			return newJSONResponse(200, "data: "+string(chunk)+"\n\ndata: [DONE]\n\n"), nil
		}}
		var result IntelligenceManualResult
		require.NoError(t, svc.ManualTest(ctx, account.ID, model, func(event string, data any) error {
			if event == "result" {
				result = data.(IntelligenceManualResult)
			}
			return nil
		}))
		require.True(t, result.Saved, result.Reason)
		require.Equal(t, 1, requests)
		require.NotNil(t, result.Result.LMDetector)
		require.Equal(t, "match", result.Result.LMDetector.Comparison.Status)
		require.Equal(t, model, result.Result.LMDetector.ExpectedModelID)
	})
}

func TestIntelligenceGenericAccountManualAndBackground(t *testing.T) {
	const version = IntelligenceEngineLMDetector
	for _, source := range []string{"manual", "background"} {
		t.Run(version+"/"+source, func(t *testing.T) {
			svc, upstream, old := lmTestFixture(t)
			ctx := context.Background()
			account, err := svc.accounts.GetByID(ctx, old.Account.ID)
			require.NoError(t, err)
			account.Platform, account.Type = PlatformAnthropic, AccountTypeAPIKey
			account.Credentials = map[string]any{"api_key": "mock-key", "model_mapping": map[string]any{old.Rule.Model: "claude-sonnet-4-6"}}
			svc.accounts.(*intelligenceMemoryAccounts).set(account)
			svc.tests.cfg, svc.tests.accountRepo = &config.Config{}, svc.accounts
			upstream.responses = nil
			for range 3 {
				delta, _ := json.Marshal(map[string]any{"type": "content_block_delta", "delta": map[string]any{"text": lmTestText()}})
				upstream.responses = append(upstream.responses, newJSONResponse(200, "data: "+string(delta)+"\n\ndata: {\"type\":\"message_stop\"}\n\n"))
			}
			if source == "background" {
				svc.runRound(ctx)
			} else {
				var result IntelligenceManualResult
				require.NoError(t, svc.ManualTest(ctx, account.ID, old.Rule.Model, func(event string, data any) error {
					if event == "result" {
						result = data.(IntelligenceManualResult)
					}
					return nil
				}))
				require.True(t, result.Saved, result.Reason)
			}
			require.Len(t, upstream.requests, 3)
			status := BuildIntelligenceStatuses(ctx, svc.settings, svc.store, []*Account{account})[account.ID]
			require.True(t, status.Applicable)
			require.True(t, status.Enabled)
			require.Len(t, status.Models, 1)
			require.True(t, svc.settings.intelligenceModelBlocked(ctx, account, old.Rule.Model))
			gateway := &GatewayService{settingService: svc.settings}
			require.False(t, gateway.isAccountSchedulableForModelSelection(ctx, account, old.Rule.Model))
		})
	}
}

func TestLMDetectorHistoryRetention(t *testing.T) {
	store, mr := intelligenceTestStore(t)
	ctx := context.Background()
	target := IntelligenceTarget{AccountID: 1, RequestModel: "model", Model: "upstream"}
	now := time.Now().UTC()
	expired := LMDetectorResult{Engine: IntelligenceEngineLMDetector, RoundID: "expired", CheckedAt: now.Add(-15 * 24 * time.Hour)}
	recent := LMDetectorResult{Engine: IntelligenceEngineLMDetector, RoundID: "recent", CheckedAt: now.Add(-8 * 24 * time.Hour)}
	expiredRaw, err := json.Marshal(expired)
	require.NoError(t, err)
	require.NoError(t, store.client.LPush(ctx, lmHistoryKey(target.AccountID), expiredRaw).Err())
	require.NoError(t, store.client.Set(ctx, lmResultKey(target), expiredRaw, IntelligenceResultTTL).Err())
	latest, err := store.lmLatest(ctx, target)
	require.NoError(t, err)
	require.Nil(t, latest, "expired latest results are hidden even while their Redis key exists")

	require.NoError(t, store.saveLM(ctx, target, &recent, store.client.TxPipeline()))
	require.InDelta(t, (6 * 24 * time.Hour).Seconds(), mr.TTL(lmResultKey(target)).Seconds(), 2)
	require.Equal(t, 14*24*time.Hour, mr.TTL(lmHistoryKey(target.AccountID)))
	stored, err := mr.List(lmHistoryKey(target.AccountID))
	require.NoError(t, err)
	require.Len(t, stored, 2, "a new write renews the list TTL while leaving its old member for read cleanup")

	history, err := store.lmHistory(ctx, target.AccountID)
	require.NoError(t, err)
	require.Len(t, history, 1)
	require.Equal(t, "recent", history[0].RoundID)
	stored, err = mr.List(lmHistoryKey(target.AccountID))
	require.NoError(t, err)
	require.Len(t, stored, 1)
	require.NotContains(t, stored, string(expiredRaw))

	pipe := store.client.TxPipeline()
	defer pipe.Discard()
	pipe.Set(ctx, lmCooldownKey(target), "queued-cooldown", time.Hour)
	require.EqualError(t, store.saveLM(ctx, target, &expired, pipe), "lm-detector result expired")
	require.False(t, mr.Exists(lmCooldownKey(target)), "rejecting expired evidence must not execute queued cooldown changes")
	require.EqualValues(t, 1, store.client.LLen(ctx, lmHistoryKey(target.AccountID)).Val())
	latest, err = store.lmLatest(ctx, target)
	require.NoError(t, err)
	require.NotNil(t, latest)
	require.Equal(t, "recent", latest.RoundID)
}

func TestLMDetectorHistoryLimit(t *testing.T) {
	store, mr := intelligenceTestStore(t)
	ctx := context.Background()
	target := IntelligenceTarget{AccountID: 1, RequestModel: "model", Model: "upstream"}
	base := time.Now().UTC().Add(-2 * time.Hour)
	for index := 0; index < 65; index++ {
		result := LMDetectorResult{Engine: IntelligenceEngineLMDetector, RoundID: fmt.Sprintf("round-%d", index), CheckedAt: base.Add(time.Duration(index) * time.Minute)}
		require.NoError(t, store.saveLM(ctx, target, &result, store.client.TxPipeline()))
	}
	stored, err := mr.List(lmHistoryKey(target.AccountID))
	require.NoError(t, err)
	require.Len(t, stored, 64)
	history, err := store.lmHistory(ctx, target.AccountID)
	require.NoError(t, err)
	require.Len(t, history, 64)
	require.Equal(t, "round-64", history[0].RoundID)
	require.Equal(t, "round-1", history[len(history)-1].RoundID)
}

func TestLMDetectorHistoryProjectionPreservesConclusions(t *testing.T) {
	for _, archived := range []bool{false, true} {
		name := "current_target"
		if archived {
			name = "history_only"
		}
		t.Run(name, func(t *testing.T) {
			svc, _, target := lmTestFixture(t)
			ctx := context.Background()
			cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
			require.NoError(t, err)
			cfg.HistoryCount = 5
			storedTarget := target.Target
			if archived {
				storedTarget.Model += "-archived"
			}
			base := time.Now().UTC().Add(-time.Hour)
			save := func(round, execution string, index int) {
				t.Helper()
				result := &LMDetectorResult{Engine: IntelligenceEngineLMDetector, RoundID: round, CheckedAt: base.Add(time.Duration(index) * time.Minute), RequestModel: storedTarget.RequestModel, UpstreamModel: storedTarget.Model, Execution: LMDetectorExecution{Status: execution}, Analysis: LMDetectorAnalysis{Status: "scored", Calibrated: true, ValidSamples: 3}, Comparison: LMDetectorComparison{Status: "match"}}
				if execution != "completed" {
					result.Analysis = LMDetectorAnalysis{Status: "unscorable"}
					result.Comparison.Status = "unknown"
				}
				require.NoError(t, svc.store.saveLM(ctx, storedTarget, result, svc.store.client.TxPipeline()))
			}
			project := func() IntelligenceModel {
				t.Helper()
				status := buildLMIntelligenceStatuses(ctx, svc.settings, svc.store, []*Account{target.Account}, cfg)[target.Account.ID]
				for _, model := range status.Models {
					if model.RequestModel == storedTarget.RequestModel && model.UpstreamModel == storedTarget.Model && !model.RequireCompact {
						return model
					}
				}
				t.Fatal("missing projected model")
				return IntelligenceModel{}
			}
			save("valid", "completed", 0)
			for index, execution := range []string{"failed", "cancelled", "partial", "failed", "failed"} {
				save("failure-"+string(rune('1'+index)), execution, index+1)
			}
			model := project()
			require.Len(t, model.LMHistory, 2, "failures must not consume all five display slots")
			require.Equal(t, "valid", model.LMHistory[0].RoundID)
			require.Equal(t, "failure-5", model.LMHistory[1].RoundID)
			require.Equal(t, "failure-5", model.LatestAttempt.RoundID)
			if archived {
				require.Nil(t, model.Latest)
			} else {
				require.Equal(t, "valid", model.Latest.RoundID)
			}
			raw, err := svc.store.lmHistory(ctx, target.Account.ID)
			require.NoError(t, err)
			require.Len(t, raw, 6, "audit history retains every attempt")
			latest, err := svc.store.lmLatest(ctx, storedTarget)
			require.NoError(t, err)
			require.Equal(t, "failure-5", latest.RoundID)
			save("recovered", "completed", 6)
			model = project()
			require.Len(t, model.LMHistory, 2)
			require.Equal(t, "valid", model.LMHistory[0].RoundID)
			require.Equal(t, "recovered", model.LMHistory[1].RoundID)
			raw, err = svc.store.lmHistory(ctx, target.Account.ID)
			require.NoError(t, err)
			require.Len(t, raw, 7)
			require.NoError(t, svc.store.client.Del(ctx, lmResultKey(storedTarget)).Err())
			if archived {
				require.Nil(t, project().Latest)
				require.Equal(t, "recovered", project().LatestAttempt.RoundID)
			} else {
				require.Equal(t, "recovered", project().Latest.RoundID, "published policy survives deletion of the attempt")
				require.Nil(t, project().LatestAttempt, "history is not promoted to current target evidence")
			}
		})
	}
}

func TestLMDetectorHistoryProjectionRetainsInterruptedComparisons(t *testing.T) {
	base := time.Now().Add(-time.Hour)
	scope := lmHistoryScope{"request", "upstream", false}
	var history []LMDetectorResult
	for index, status := range []string{"cancelled", "failed", "completed"} {
		result := lmPolicyTestResult(IntelligenceTarget{RequestModel: scope.requestModel, Model: scope.upstreamModel}, status, base.Add(time.Duration(index)*time.Minute))
		result.Execution.Status = status
		result.Analysis = LMDetectorAnalysis{Status: "partial", ValidSamples: 1}
		history = append([]LMDetectorResult{*result}, history...)
	}
	projected := projectLMIntelligenceHistory(history, scope, 5)
	require.Len(t, projected, 3)
	require.Equal(t, "cancelled", projected[0].RoundID)
	require.Equal(t, "failed", projected[1].RoundID)
	require.Equal(t, "completed", projected[2].RoundID)
}

func TestLMDetectorHistoryProjectionTimeOrder(t *testing.T) {
	base := time.Date(2026, 11, 19, 1, 0, 0, 0, time.UTC)
	valid := LMDetectorResult{Engine: IntelligenceEngineLMDetector, RoundID: "valid", CheckedAt: base, RequestModel: "request", UpstreamModel: "upstream", Execution: LMDetectorExecution{Status: "completed"}}
	failure := valid
	failure.RoundID, failure.Execution.Status = "failed", "failed"
	scope := lmHistoryScope{"request", "upstream", false}
	// LPUSH is newest first; equal checked_at values must retain attempt order.
	projected := projectLMIntelligenceHistory([]LMDetectorResult{failure, valid}, scope, 5)
	require.Len(t, projected, 2)
	require.Equal(t, "valid", projected[0].RoundID)
	require.Equal(t, "failed", projected[1].RoundID)
	projected = projectLMIntelligenceHistory([]LMDetectorResult{valid, failure}, scope, 5)
	require.Len(t, projected, 1)
	require.Equal(t, "valid", projected[0].RoundID)
	// A later save with a rolled-back clock remains earlier by detection time.
	failure.CheckedAt = base.Add(-time.Minute)
	projected = projectLMIntelligenceHistory([]LMDetectorResult{failure, valid}, scope, 1)
	require.Len(t, projected, 1)
	require.Equal(t, "valid", projected[0].RoundID)
}

func TestLMDetectorHistoryProjectionAnalysisStates(t *testing.T) {
	var raw []LMDetectorResult
	for index, state := range []struct{ execution, analysis, comparison string }{
		{"failed", "not_model", "unknown"},
		{"cancelled", "not_model", "unknown"},
		{"completed", "partial", "unknown"},
		{"completed", "unscorable", "unknown"},
		{"completed", "uncalibrated", "unknown"},
		{"completed", "scored", "prediction_only"},
		{"completed", "scored", "match"},
		{"completed", "scored", "mismatch"},
	} {
		raw = append(raw, LMDetectorResult{Engine: IntelligenceEngineLMDetector, RoundID: string(rune('a' + index)), CheckedAt: time.Unix(int64(index), 0), RequestModel: "request", UpstreamModel: "upstream", Execution: LMDetectorExecution{Status: state.execution}, Analysis: LMDetectorAnalysis{Status: state.analysis}, Comparison: LMDetectorComparison{Status: state.comparison}})
	}
	projected := projectLMIntelligenceHistory(raw, lmHistoryScope{"request", "upstream", false}, 10)
	require.Len(t, projected, len(raw), "analysis conclusions remain visible without a probability")
	for index, result := range projected {
		require.Equal(t, raw[index], result)
	}
}

func TestLMDetectorHistoryProjectionScopeIsolation(t *testing.T) {
	svc, _, target := lmTestFixture(t)
	ctx := context.Background()
	cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
	require.NoError(t, err)
	for _, entry := range []struct {
		round, request, upstream, execution string
		compact, foreign                    bool
	}{
		{"normal", target.Rule.Model, target.Target.Model, "completed", false, false},
		{"compact", target.Rule.Model, target.Target.Model, "failed", true, false},
		{"other_request", "another-request", target.Target.Model, "failed", false, false},
		{"old_normal", target.Rule.Model, "archived-upstream", "completed", false, false},
		{"old_compact", target.Rule.Model, "archived-upstream", "failed", true, false},
		{"foreign", target.Rule.Model, target.Target.Model, "failed", false, true},
	} {
		storedTarget := target.Target
		storedTarget.RequestModel, storedTarget.Model, storedTarget.Compact = entry.request, entry.upstream, entry.compact
		if entry.foreign {
			storedTarget.AccountID++
		}
		result := &LMDetectorResult{Engine: IntelligenceEngineLMDetector, RoundID: entry.round, CheckedAt: time.Now(), RequestModel: entry.request, UpstreamModel: entry.upstream, RequireCompact: entry.compact, Execution: LMDetectorExecution{Status: entry.execution}}
		require.NoError(t, svc.store.saveLM(ctx, storedTarget, result, svc.store.client.TxPipeline()))
	}
	status := buildLMIntelligenceStatuses(ctx, svc.settings, svc.store, []*Account{target.Account}, cfg)[target.Account.ID]
	found := map[string]bool{}
	for _, model := range status.Models {
		if len(model.LMHistory) == 0 {
			require.Nil(t, model.Latest)
			continue
		}
		require.Len(t, model.LMHistory, 1)
		result := model.LMHistory[0]
		require.Equal(t, model.RequestModel, result.RequestModel)
		require.Equal(t, model.UpstreamModel, result.UpstreamModel)
		require.Equal(t, model.RequireCompact, result.RequireCompact)
		require.Nil(t, model.Latest, "incomplete history is not a policy result")
		require.Equal(t, result.RoundID, model.LatestAttempt.RoundID)
		found[result.RoundID] = true
	}
	require.Equal(t, map[string]bool{"normal": true, "compact": true, "other_request": true, "old_normal": true, "old_compact": true}, found)
	raw, err := svc.store.lmHistory(ctx, target.Account.ID)
	require.NoError(t, err)
	require.Len(t, raw, 5)
}

func TestLMDetectorAnalysisCanStop(t *testing.T) {
	probability := func(value float64) *float64 { return &value }
	for _, tc := range []struct {
		name        string
		probability float64
		mismatch    bool
		rates       []float64
		mutate      func(*lmdetector.Analysis)
		want        bool
	}{
		{name: "match_equal", probability: .6},
		{name: "match_above", probability: math.Nextafter(.6, 1), want: true},
		{name: "match_below", probability: math.Nextafter(.6, 0)},
		{name: "match_display_rounds_below", probability: .59999},
		{name: "match_display_rounds_above", probability: .60001, want: true},
		{name: "mismatch_equal", probability: .95, mismatch: true},
		{name: "mismatch_above", probability: math.Nextafter(.95, 1), mismatch: true, want: true},
		{name: "mismatch_below", probability: math.Nextafter(.95, 0), mismatch: true},
		{name: "custom_match_equal", probability: .825, rates: []float64{82.5, 97}},
		{name: "custom_match_above", probability: math.Nextafter(.825, 1), rates: []float64{82.5, 97}, want: true},
		{name: "custom_mismatch_equal", probability: .97, mismatch: true, rates: []float64{82.5, 97}},
		{name: "custom_mismatch_above", probability: math.Nextafter(.97, 1), mismatch: true, rates: []float64{82.5, 97}, want: true},
		{name: "zero_equal", probability: 0, rates: []float64{0, 0}},
		{name: "zero_above", probability: math.SmallestNonzeroFloat64, rates: []float64{0, 0}, want: true},
		{name: "one_hundred_equal", probability: 1, rates: []float64{100, 100}},
		{name: "two_samples", probability: .8, mutate: func(a *lmdetector.Analysis) { a.UsedOutputs = 2 }, want: true},
		{name: "full_uncalibrated", probability: .8, mutate: func(a *lmdetector.Analysis) { a.UsedOutputs = 3; a.Decision = "scored" }, want: true},
		{name: "single_candidate", probability: 1, mutate: func(a *lmdetector.Analysis) { a.Results = a.Results[:1] }, want: true},
		{name: "raw_analysis_probability", probability: .8, mutate: func(a *lmdetector.Analysis) { a.Results[0].Probability = probability(.2) }, want: true},
		{name: "candidate_probability_absent", probability: .8, mutate: func(a *lmdetector.Analysis) { a.Results[0].Probability = nil }, want: true},
		{name: "empty_candidates", probability: 1, mutate: func(a *lmdetector.Analysis) { a.Results = nil }},
		{name: "prediction_not_first", probability: 1, mutate: func(a *lmdetector.Analysis) { a.Results[0].Model = "other" }},
		{name: "empty_prediction", probability: 1, mutate: func(a *lmdetector.Analysis) { a.Prediction = "" }},
		{name: "missing_probability", probability: 1, mutate: func(a *lmdetector.Analysis) { a.Probability = nil }},
		{name: "nan", probability: math.NaN()},
		{name: "infinity", probability: math.Inf(1)},
		{name: "over_one", probability: 1.01},
		{name: "negative", probability: -.1},
		{name: "zero_used", probability: 1, mutate: func(a *lmdetector.Analysis) { a.UsedOutputs = 0 }},
		{name: "too_many_used", probability: 1, mutate: func(a *lmdetector.Analysis) { a.UsedOutputs = 4 }},
		{name: "not_model", probability: 1, mutate: func(a *lmdetector.Analysis) { a.Decision = "not_model" }},
		{name: "invalid_threshold", probability: 1, rates: []float64{math.NaN(), 95}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			analyzed := &lmdetector.Analysis{Decision: "partial", UsedOutputs: 1, Prediction: "resolved-bank-id", Probability: probability(tc.probability), Results: []lmdetector.Candidate{{Model: "resolved-bank-id"}, {Model: "other"}}}
			expected := "resolved-bank-id"
			if tc.mismatch {
				expected = "other"
			}
			if tc.mutate != nil {
				tc.mutate(analyzed)
			}
			require.Equal(t, tc.want, lmAnalysisCanStop(analyzed, expected, tc.rates...))
		})
	}
	t.Run("empty_expected", func(t *testing.T) {
		analyzed := &lmdetector.Analysis{Decision: "partial", UsedOutputs: 1, Prediction: "resolved-bank-id", Probability: probability(1), Results: []lmdetector.Candidate{{Model: "resolved-bank-id"}}}
		require.False(t, lmAnalysisCanStop(analyzed, ""))
	})
	require.False(t, lmAnalysisCanStop(nil, "resolved-bank-id"))
}

func TestLMDetectorFiniteProbability(t *testing.T) {
	for _, value := range []float64{0, .5, 1, -.1, 1.1, math.NaN(), math.Inf(1), math.Inf(-1)} {
		p := lmFiniteProbability(&value)
		if value >= 0 && value <= 1 {
			require.NotNil(t, p)
			require.Equal(t, value, *p)
			require.NotSame(t, &value, p)
		} else {
			require.Nil(t, p)
		}
	}
	require.Nil(t, lmFiniteProbability(nil))
}

func TestLMDetectorAnalysisResetsPreviousResult(t *testing.T) {
	svc, _, target := lmTestFixture(t)
	defer svc.Stop()
	output := lmdetector.Output{Text: lmTestText(), ExpectedCount: 300}
	for _, tc := range []struct {
		name     string
		outputs  []lmdetector.Output
		snapshot *lmdetector.Snapshot
		status   string
	}{
		{"input_error", nil, target.LMBank, "unscorable"},
		{"missing_snapshot", []lmdetector.Output{output}, nil, "unscorable"},
		{"unloaded_snapshot", []lmdetector.Output{output}, &lmdetector.Snapshot{}, "unscorable"},
		{"zero_valid", []lmdetector.Output{{ExpectedCount: 300}}, target.LMBank, "unscorable"},
		{"not_model", []lmdetector.Output{{Text: intelligencePatternTextForFixture(), ExpectedCount: 300}}, target.LMBank, "not_model"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := newLMResult(target.LMBank.Metadata(), target.Rule, target.Target.Model, time.Now(), "reset")
			lmAnalyze(target.LMBank, []lmdetector.Output{output, output, output}, result)
			require.True(t, result.Analysis.Calibrated)
			require.NotNil(t, result.Analysis.Probability)
			lmAnalyze(tc.snapshot, tc.outputs, result)
			require.Equal(t, tc.status, result.Analysis.Status)
			require.False(t, result.Analysis.Calibrated)
			require.Nil(t, result.Analysis.Probability)
			require.Empty(t, result.Analysis.Candidates)
			require.Empty(t, result.Prediction)
			require.Equal(t, "unknown", result.Comparison.Status)
			round := &lmDetectorRound{snapshot: tc.snapshot, outputs: tc.outputs, result: result}
			finished := round.Finish("", intelligenceRoundStats{RoundID: "reset", CheckedAt: time.Now()})
			execution := "failed"
			if tc.status == "not_model" {
				execution = "completed"
			}
			require.Equal(t, execution, finished.LMDetector.Execution.Status)
		})
	}
}

func TestLMDetectorFullLowConfidenceUsesSDKPrediction(t *testing.T) {
	svc, _, target := lmTestFixture(t)
	t.Cleanup(svc.Stop)
	snapshot := lmTestProbabilityBank(t, svc, .001, false)
	output := lmdetector.Output{Text: lmTestText(), ExpectedCount: 300}
	outputs := []lmdetector.Output{output, output, output}
	native, err := snapshot.AnalyzeWithProbabilities(outputs)
	require.NoError(t, err)
	require.NotNil(t, native.Probability)
	require.Less(t, *native.Probability, float64(intelligenceDefaultMatchPassRate)/100)
	for _, expected := range []string{"synthetic-a", "synthetic-b"} {
		target.Rule.ExpectedModelID = expected
		result := newLMResult(snapshot.Metadata(), target.Rule, target.Target.Model, time.Now(), "low-confidence")
		round := &lmDetectorRound{snapshot: snapshot, outputs: outputs, result: result}
		finished := round.Finish("", intelligenceRoundStats{CheckedAt: time.Now()}).LMDetector
		require.Equal(t, "completed", finished.Execution.Status)
		require.Equal(t, native.Prediction, finished.Prediction)
		require.Equal(t, native.Probability, finished.Analysis.Probability)
		require.Equal(t, native.Results[0].Model, finished.Analysis.Candidates[0].ModelID)
		comparison := "mismatch"
		if native.Prediction == expected {
			comparison = "match"
		}
		require.Equal(t, comparison, finished.Comparison.Status)
		require.True(t, lmPolicyEligible(finished))
	}
}

func TestLMDetectorRateLimitedFinishKeepsAvailableComparison(t *testing.T) {
	svc, _, target := lmTestFixture(t)
	t.Cleanup(svc.Stop)
	for _, samples := range []int{0, 1, 2} {
		for _, expected := range []string{"synthetic-a", "synthetic-b"} {
			target.Rule.ExpectedModelID = expected
			round := (lmDetector{}).NewRound(target, time.Now(), "limited").(*lmDetectorRound)
			for range samples {
				round.Accept(intelligenceAcceptedSample{Sample: &IntelligenceSample{Valid: true, Answer: lmTestText()}, Challenge: IntelligenceChallenge{ExpectedCount: 300}})
			}
			result := round.Finish("account_rate_limited", intelligenceRoundStats{CheckedAt: time.Now()}).LMDetector
			if samples == 0 {
				require.Equal(t, "discarded", result.Execution.Status)
				require.Equal(t, "account_rate_limited", result.Execution.Reason)
				require.False(t, lmPolicyEligible(result))
				continue
			}
			require.Equal(t, "completed", result.Execution.Status)
			require.Empty(t, result.Execution.Reason)
			require.True(t, lmPolicyEligible(result))
			comparison := "mismatch"
			if expected == result.Prediction {
				comparison = "match"
			}
			require.Equal(t, comparison, result.Comparison.Status)
		}
	}
}

func TestLMDetectorAnalysisProbabilitySources(t *testing.T) {
	svc, _, target := lmTestFixture(t)
	defer svc.Stop()
	output := lmdetector.Output{Text: lmTestText(), ExpectedCount: 300}
	invalid := lmdetector.Output{ExpectedCount: 300}
	for _, tc := range []struct {
		name                          string
		outputs                       []lmdetector.Output
		valid                         int
		calibrated, unavailable, zero bool
	}{
		{name: "one", outputs: []lmdetector.Output{output}, valid: 1},
		{name: "two", outputs: []lmdetector.Output{output, output}, valid: 2},
		{name: "three", outputs: []lmdetector.Output{output, output, output}, valid: 3, calibrated: true},
		{name: "one_of_three", outputs: []lmdetector.Output{invalid, output, invalid}, valid: 1},
		{name: "two_of_three", outputs: []lmdetector.Output{output, invalid, output}, valid: 2},
		{name: "partial_unavailable", outputs: []lmdetector.Output{output}, valid: 1, unavailable: true},
		{name: "full_unavailable", outputs: []lmdetector.Output{output, output, output}, valid: 3, unavailable: true},
		{name: "partial_zero_candidate", outputs: []lmdetector.Output{output}, valid: 1, zero: true},
		{name: "full_zero_candidate", outputs: []lmdetector.Output{output, output, output}, valid: 3, calibrated: true, zero: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot := target.LMBank
			if tc.unavailable || tc.zero {
				tau := 1.0
				if tc.zero {
					tau = 1000
				}
				archive := lmTestZIPWithProbability(t, "2026-11-17T19:37:59Z", !tc.unavailable, false, tau)
				manager, err := lmdetector.NewManager(t.TempDir())
				require.NoError(t, err)
				snapshot, err = manager.ImportZIP(context.Background(), bytes.NewReader(archive), int64(len(archive)))
				require.NoError(t, err)
			}
			result := newLMResult(snapshot.Metadata(), target.Rule, target.Target.Model, time.Now(), "sources")
			round := &lmDetectorRound{snapshot: snapshot, outputs: tc.outputs, result: result}
			finished := round.Finish("", intelligenceRoundStats{RoundID: "sources", CheckedAt: time.Now()})
			require.Equal(t, "completed", finished.LMDetector.Execution.Status, "usable ranking succeeds without requiring a probability")
			require.Equal(t, tc.valid, result.Analysis.ValidSamples)
			require.Equal(t, tc.calibrated, result.Analysis.Calibrated)
			status := "partial"
			if tc.valid == 3 {
				status = "scored"
			}
			require.Equal(t, status, result.Analysis.Status)
			if tc.unavailable {
				require.Nil(t, result.Analysis.Probability)
				require.Equal(t, "unavailable", result.Analysis.ProbabilityStatus)
				for _, candidate := range result.Analysis.Candidates {
					require.Nil(t, candidate.Probability)
				}
				return
			}
			require.NotNil(t, result.Analysis.Probability)
			require.Equal(t, result.Analysis.Probability, result.Analysis.Candidates[0].Probability)
			for _, candidate := range result.Analysis.Candidates {
				require.NotNil(t, candidate.Probability)
			}
			if tc.zero {
				require.Zero(t, *result.Analysis.Candidates[1].Probability)
			}
		})
	}
}

func TestLMDetectorProbabilityPreservesExecutionErrors(t *testing.T) {
	for _, mode := range []string{"cancelled", "lease_lost", "parallel_http_400"} {
		t.Run(mode, func(t *testing.T) {
			svc, _, target := lmTestFixture(t)
			defer svc.Stop()
			target.LMBank = lmTestProbabilityBank(t, svc, 10, false)
			target.Rule.ExpectedModelID = "synthetic-a"
			target.Rule.parallelRequests = mode == "parallel_http_400"
			if mode == "parallel_http_400" {
				target.Rule.matchPassRate = 100
			}
			round := (lmDetector{}).NewRound(target, time.Now(), "execution-error").(*lmDetectorRound)
			var requests atomic.Int32
			svc.tests.httpUpstream = &intelligenceConcurrentHTTP{do: func(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				index := requests.Add(1)
				if mode == "parallel_http_400" && index == 2 {
					return newJSONResponse(http.StatusBadRequest, `{"error":"fixture failure"}`), nil
				}
				return newJSONResponse(http.StatusOK, "data: "+intelligenceTestSample("wire", lmTestText())+"\n\n"), nil
			}}
			guard := func(context.Context) error {
				if requests.Load() == 0 || mode == "parallel_http_400" {
					return nil
				}
				if mode == "cancelled" {
					return errIntelligenceCancelled
				}
				return errIntelligenceRouteLeaseLost
			}
			result := svc.tests.executeIntelligenceProbe(context.Background(), target.Account, target.Target.Model, target.Rule, nil, guard, intelligenceSampleBudget{initial: time.Second, extended: time.Second}, round).LMDetector
			require.NotNil(t, result)
			wantRequests, wantValid, wantReason := 1, 1, mode
			wantStatus := "failed"
			if mode == "cancelled" {
				wantStatus = "cancelled"
			}
			if mode == "parallel_http_400" {
				wantRequests, wantValid, wantReason = 3, 2, "http_400"
			}
			require.EqualValues(t, wantRequests, requests.Load())
			require.Equal(t, wantRequests, result.Execution.Requests)
			require.Equal(t, wantRequests, result.Execution.CompletedSamples)
			require.Equal(t, wantValid, result.Analysis.ValidSamples)
			require.Equal(t, wantStatus, result.Execution.Status)
			require.Equal(t, wantReason, result.Execution.Reason)
			require.NotNil(t, result.Analysis.Probability)
			require.GreaterOrEqual(t, *result.Analysis.Probability, float64(intelligenceDefaultMismatchPassRate)/100)
		})
	}
}

func TestLMDetectorLooseProbabilityStops(t *testing.T) {
	svc, _, target := lmTestFixture(t)
	defer svc.Stop()
	target.LMBank = lmTestProbabilityBank(t, svc, 10, false)
	target.Rule.ExpectedModelID, target.Rule.looseMode = "synthetic-a", true
	round := (lmDetector{}).NewRound(target, time.Now(), "loose-probability").(*lmDetectorRound)
	var body *intelligenceTargetBody
	requests := 0
	svc.tests.httpUpstream = &intelligenceConcurrentHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
		requests++
		payload, err := json.Marshal(map[string]any{"type": "response.output_text.delta", "item_id": "msg", "output_index": 0, "delta": lmTestText()})
		if err != nil {
			return nil, err
		}
		prefix := "data: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"id\":\"msg\",\"type\":\"message\",\"role\":\"assistant\"}}\n\ndata: " + string(payload) + "\n\n"
		body = &intelligenceTargetBody{context: req.Context(), reader: strings.NewReader(prefix)}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: body}, nil
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result := svc.tests.executeIntelligenceProbe(ctx, target.Account, target.Target.Model, target.Rule, nil, nil, intelligenceSampleBudget{initial: time.Second, extended: time.Second}, round).LMDetector
	require.NotNil(t, result)
	require.Equal(t, 1, requests)
	require.Equal(t, 1, result.Execution.Requests)
	require.Equal(t, 1, result.Analysis.ValidSamples)
	require.Equal(t, "completed", result.Execution.Status)
	require.Empty(t, result.Execution.Reason)
	require.Equal(t, "target_reached", result.Samples[0].Completion)
	require.NotNil(t, result.Analysis.Probability)
	require.GreaterOrEqual(t, *result.Analysis.Probability, float64(intelligenceDefaultMismatchPassRate)/100)
	require.True(t, body.closed)
	require.NoError(t, ctx.Err())
}

func TestLMDetectorFirstRequestTargetMatch(t *testing.T) {
	for _, tc := range []struct {
		name, expected, firstText, reason string
		parallel, variable, unavailable   bool
		firstHTTP                         int
		firstError                        error
		manual, allInvalid                bool
		requests, samples                 int
		tau                               float64
	}{
		{name: "first_match", expected: "synthetic-a", requests: 1, samples: 1},
		{name: "first_ranking_below_threshold", expected: "synthetic-a", tau: .1, requests: 3, samples: 3},
		{name: "high_probability_wrong_target", expected: "synthetic-b", requests: 1, samples: 1},
		{name: "first_mismatch_then_matches", expected: "synthetic-b", firstText: strings.ReplaceAll(lmTestText(), "47,", "48,"), variable: true, requests: 3, samples: 3},
		{name: "parallel_first_match", expected: "synthetic-a", parallel: true, requests: 3, samples: 1},
		{name: "no_target", requests: 3, samples: 3},
		{name: "first_invalid_then_matches", expected: "synthetic-a", firstText: "1,2", reason: "invalid_sample", requests: 2, samples: 2},
		{name: "all_invalid_three_challenge_limit", expected: "synthetic-a", allInvalid: true, reason: "invalid_sample", requests: 3, samples: 3},
		{name: "first_no_prediction_then_matches", expected: "synthetic-a", firstText: intelligencePatternTextForFixture(), requests: 3, samples: 3},
		{name: "analysis_unavailable", expected: "synthetic-a", unavailable: true, reason: "analysis_failed", requests: 3, samples: 3},
		{name: "retryable_first_error_then_matches", expected: "synthetic-a", firstHTTP: http.StatusServiceUnavailable, reason: "http_503", requests: 2, samples: 2},
		{name: "nonretryable_first_error", expected: "synthetic-a", firstHTTP: http.StatusBadRequest, reason: "http_400", requests: 2, samples: 2},
		{name: "request_cancelled", expected: "synthetic-a", firstError: context.Canceled, reason: "request_cancelled", requests: 2, samples: 2},
		{name: "account_rate_limit_stops", expected: "synthetic-a", firstHTTP: http.StatusTooManyRequests, manual: true, reason: "account_rate_limited", requests: 1, samples: 1},
		{name: "first_question_529_retry_then_match", expected: "synthetic-a", firstHTTP: 529, manual: true, requests: 2, samples: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, _, target := lmTestFixture(t)
			defer svc.Stop()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if tc.manual {
				ctx = context.WithValue(ctx, intelligenceSourceKey{}, "manual")
			}
			tau := tc.tau
			if tau == 0 {
				tau = 10
			}
			target.LMBank = lmTestProbabilityBank(t, svc, tau, tc.variable)
			if tc.variable {
				first, err := target.LMBank.Analyze([]lmdetector.Output{{Text: tc.firstText, ExpectedCount: 300}})
				require.NoError(t, err)
				require.Equal(t, "synthetic-a", first.Prediction)
				later, err := target.LMBank.Analyze([]lmdetector.Output{{Text: lmTestText(), ExpectedCount: 300}})
				require.NoError(t, err)
				require.Equal(t, tc.expected, later.Prediction)
				combined, err := target.LMBank.AnalyzeWithProbabilities([]lmdetector.Output{{Text: tc.firstText, ExpectedCount: 300}, {Text: lmTestText(), ExpectedCount: 300}})
				require.NoError(t, err)
				require.NotNil(t, combined.Probability)
				require.Less(t, *combined.Probability, float64(intelligenceDefaultMismatchPassRate)/100)
			}
			target.Rule.ExpectedModelID = tc.expected
			if tc.variable {
				target.Rule.matchPassRate, target.Rule.mismatchPassRate = 95, 100
			}
			target.Rule.parallelRequests = tc.parallel
			round := (lmDetector{}).NewRound(target, time.Now(), "first-request-test").(*lmDetectorRound)
			if tc.unavailable {
				round.snapshot = &lmdetector.Snapshot{}
			}
			var requests atomic.Int32
			ready := make(chan struct{})
			svc.tests.httpUpstream = &intelligenceConcurrentHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				index := int(requests.Add(1))
				if tc.parallel {
					if index == intelligenceSamples {
						close(ready)
					}
					select {
					case <-ready:
					case <-req.Context().Done():
						return nil, req.Context().Err()
					}
				}
				if index == 1 && tc.firstError != nil {
					return nil, tc.firstError
				}
				if index == 1 && tc.firstHTTP != 0 {
					response := newJSONResponse(tc.firstHTTP, `{"error":"fixture failure","usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}`)
					response.Header.Set("Retry-After", "0")
					return response, nil
				}
				text := lmTestText()
				if index == 1 && tc.firstText != "" {
					text = tc.firstText
				}
				if tc.allInvalid {
					text = "1,2"
				}
				return newJSONResponse(http.StatusOK, "data: "+intelligenceTestSample("wire", text)+"\n\n"), nil
			}}
			result := svc.tests.executeIntelligenceProbe(ctx, target.Account, target.Target.Model, target.Rule, nil, nil, intelligenceSampleBudget{initial: time.Second, extended: time.Second}, round).LMDetector
			require.NotNil(t, result)
			require.EqualValues(t, tc.requests, requests.Load())
			require.Equal(t, tc.requests, result.Execution.Requests)
			require.Equal(t, tc.samples, result.Execution.CompletedSamples)
			require.Equal(t, intelligenceSamples, result.Execution.TotalSamples)
			require.Len(t, result.Samples, tc.samples)
			require.Equal(t, tc.reason, result.Execution.Reason)
			if tc.reason == "" {
				require.Equal(t, "completed", result.Execution.Status)
			} else if tc.reason == "account_rate_limited" {
				require.Equal(t, "discarded", result.Execution.Status)
			} else {
				require.Equal(t, "failed", result.Execution.Status)
			}
			if tc.firstError == nil {
				require.Equal(t, IntelligenceUsage{InputTokens: int64(2 * tc.requests), OutputTokens: int64(3 * tc.requests), TotalTokens: int64(5 * tc.requests)}, result.Usage)
			}
			if tc.name == "first_match" {
				require.Equal(t, "partial", result.Analysis.Status)
				require.Equal(t, 1, result.Analysis.ValidSamples)
				require.Equal(t, tc.expected, result.Prediction)
				require.Equal(t, "match", result.Comparison.Status)
				require.False(t, result.Analysis.Calibrated)
				require.NotNil(t, result.Analysis.Probability)
				require.GreaterOrEqual(t, *result.Analysis.Probability, float64(intelligenceDefaultMismatchPassRate)/100)
				require.Equal(t, lmdetector.ProbabilityStatusPartialEstimated, result.Analysis.ProbabilityStatus)
				require.NotEmpty(t, result.Analysis.Candidates)
				require.Equal(t, tc.expected, result.Analysis.Candidates[0].ModelID)
				for _, candidate := range result.Analysis.Candidates {
					require.NotNil(t, candidate.Probability)
				}
			}
			if tc.reason == "" && tc.samples < 3 {
				require.Equal(t, "partial", result.Analysis.Status)
				require.Equal(t, 1, result.Analysis.ValidSamples)
				require.NotNil(t, result.Analysis.Probability)
				require.False(t, result.Analysis.Calibrated)
				require.Equal(t, lmdetector.ProbabilityStatusPartialEstimated, result.Analysis.ProbabilityStatus)
			}
			if result.Analysis.Status == "scored" {
				native, err := target.LMBank.Analyze(round.outputs)
				require.NoError(t, err)
				require.Equal(t, 3, result.Analysis.ValidSamples)
				require.True(t, result.Analysis.Calibrated)
				require.Equal(t, native.Probability, result.Analysis.Probability)
				for index, candidate := range native.Results {
					require.Equal(t, candidate.Probability, result.Analysis.Candidates[index].Probability)
				}
			}
			if tc.tau == 1 {
				require.Less(t, *result.Analysis.Probability, float64(intelligenceDefaultMismatchPassRate)/100)
			}
			if tc.variable {
				require.Equal(t, tc.expected, result.Prediction)
				require.Equal(t, "match", result.Comparison.Status)
			}
			if tc.unavailable {
				require.Equal(t, "unscorable", result.Analysis.Status)
				require.Empty(t, result.Prediction)
			}
		})
	}
}

func TestLMDetectorTwoSampleProbabilityStops(t *testing.T) {
	svc, _, target := lmTestFixture(t)
	defer svc.Stop()
	archive := lmTestZIPWithWeights(t, "2026-11-17T19:37:59Z", true, 10, 10, 0)
	_, err := svc.settings.UpdateLMDetectorBank(context.Background(), bytes.NewReader(archive), int64(len(archive)))
	require.NoError(t, err)
	target.LMBank, err = svc.store.lmSnapshot(context.Background())
	require.NoError(t, err)
	target.Rule.ExpectedModelID = "synthetic-a"
	target.Rule.matchPassRate = 95
	round := (lmDetector{}).NewRound(target, time.Now(), "two-sample-match-test").(*lmDetectorRound)
	for index, text := range []string{lmTestText(), strings.ReplaceAll(lmTestText(), "47,", "48,")} {
		round.Accept(intelligenceAcceptedSample{
			Index: index, Requests: 1,
			Challenge: IntelligenceChallenge{ExpectedCount: 300},
			Sample:    &IntelligenceSample{Index: index + 1, Valid: true, Answer: text},
		})
		analyzed, err := target.LMBank.AnalyzeWithProbabilities(round.outputs)
		require.NoError(t, err)
		require.Equal(t, "partial", analyzed.Decision)
		require.Equal(t, index+1, analyzed.UsedOutputs)
		require.NotNil(t, analyzed.Probability)
		if index == 0 {
			require.Less(t, *analyzed.Probability, float64(intelligenceDefaultMismatchPassRate)/100)
			require.True(t, round.Continue(1, 0))
		} else {
			require.GreaterOrEqual(t, *analyzed.Probability, float64(intelligenceDefaultMismatchPassRate)/100)
			require.False(t, round.Continue(2, 0))
		}
	}
}

func TestLMDetectorPartialMatchStatsAndCooldown(t *testing.T) {
	for _, tc := range []struct {
		samples  int
		cooldown bool
	}{{1, false}, {1, true}, {2, false}, {2, true}} {
		existingCooldown := tc.cooldown
		name := strings.Repeat("sample/", tc.samples) + "without_cooldown"
		if existingCooldown {
			name = strings.Repeat("sample/", tc.samples) + "with_cooldown"
		}
		t.Run(name, func(t *testing.T) {
			svc, upstream, target := lmTestFixture(t)
			defer svc.Stop()
			ctx := context.Background()
			archive := lmTestZIPWithWeights(t, "2026-11-17T19:37:59Z", true, 10, 0, 0)
			if tc.samples == 2 {
				archive = lmTestZIPWithWeights(t, "2026-11-17T19:37:59Z", true, 10, 10, 0)
			}
			_, err := svc.settings.UpdateLMDetectorBank(ctx, bytes.NewReader(archive), int64(len(archive)))
			require.NoError(t, err)
			cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
			require.NoError(t, err)
			cfg.ModelMappings[0].ExpectedModelID = "synthetic-a"
			cfg.MatchPassRate = 95
			intelligenceSaveTestConfig(t, svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, cfg)
			targets, err := resolveLMIntelligenceTargets(ctx, svc.settings, target.Account, cfg, true, false)
			require.NoError(t, err)
			for _, resolved := range targets {
				if !resolved.RequireCompact {
					target = resolved
					break
				}
			}
			billing := intelligenceCostBilling()
			billing.fallbackPrices[target.Target.Model] = billing.fallbackPrices["gpt-5.4"]
			svc.tests.openaiGatewayService = &OpenAIGatewayService{billingService: billing}
			var storedCooldown string
			if existingCooldown {
				raw, err := json.Marshal(lmCooldown{Until: time.Now().Add(time.Hour), Evidence: lmResultKey(target.Target), RoundID: "existing-evidence"})
				require.NoError(t, err)
				storedCooldown = string(raw)
				require.NoError(t, svc.store.client.Set(ctx, lmCooldownKey(target.Target), storedCooldown, time.Hour).Err())
			}
			upstream.responses = []*http.Response{newJSONResponse(http.StatusOK, "data: "+intelligenceTestSample("wire", lmTestText())+"\n\n")}
			if tc.samples == 2 {
				upstream.responses = append(upstream.responses, newJSONResponse(http.StatusOK, "data: "+intelligenceTestSample("wire", strings.ReplaceAll(lmTestText(), "47,", "48,"))+"\n\n"))
			}
			task := newIntelligenceTask(target.Account.ID, target.Rule.Model, "manual")
			task.setTarget(target)
			var manual IntelligenceManualResult
			require.NoError(t, svc.ManualTest(ctx, target.Account.ID, target.Rule.Model, func(event string, data any) error {
				if event == "result" {
					manual = data.(IntelligenceManualResult)
				}
				return task.emit(event, data)
			}))
			task.complete(nil)
			require.True(t, manual.Saved)
			result := manual.Result.LMDetector
			require.NotNil(t, result)
			require.Len(t, upstream.requests, tc.samples)
			require.Equal(t, LMDetectorExecution{Status: "completed", CompletedSamples: tc.samples, TotalSamples: 3, Requests: tc.samples}, result.Execution)
			require.Equal(t, "partial", result.Analysis.Status)
			require.Equal(t, tc.samples, result.Analysis.ValidSamples)
			require.Equal(t, "synthetic-a", result.Prediction)
			require.Equal(t, "match", result.Comparison.Status)
			require.False(t, result.Analysis.Calibrated)
			require.Equal(t, lmdetector.ProbabilityStatusPartialEstimated, result.Analysis.ProbabilityStatus)
			require.NotNil(t, result.Analysis.Probability)
			require.GreaterOrEqual(t, *result.Analysis.Probability, float64(intelligenceDefaultMismatchPassRate)/100)
			require.Equal(t, IntelligenceUsage{InputTokens: int64(2 * tc.samples), OutputTokens: int64(3 * tc.samples), TotalTokens: int64(5 * tc.samples)}, result.Usage)
			require.Equal(t, "wire", result.ResponseModel)
			require.NotEmpty(t, result.RoundID)
			require.False(t, result.CheckedAt.IsZero())
			require.NotNil(t, result.TotalCost)
			require.InDelta(t, 0.000028*float64(tc.samples), *result.TotalCost, 1e-12)
			require.True(t, result.Policy.Applied)
			require.Equal(t, "applied", result.Policy.Reason)
			require.Nil(t, svc.store.lmCooldown(ctx, target.Target))
			persisted, err := svc.store.lmLatest(ctx, target.Target)
			require.NoError(t, err)
			require.NotNil(t, persisted)
			require.Equal(t, result.Execution, persisted.Execution)
			require.Equal(t, result.Analysis, persisted.Analysis)
			require.Equal(t, result.Usage, persisted.Usage)
			require.Equal(t, result.TotalCost, persisted.TotalCost)
			status := buildLMIntelligenceStatuses(ctx, svc.settings, svc.store, []*Account{target.Account}, cfg)[target.Account.ID]
			require.True(t, status.RuntimeAvailable)
			found := false
			for _, model := range status.Models {
				if model.EvidenceKey != lmResultKey(target.Target) {
					continue
				}
				found = true
				require.True(t, model.LatestAvailable)
				require.True(t, model.LatestAttemptAvailable)
				require.NotNil(t, model.Latest)
				require.Equal(t, result.RoundID, model.Latest.RoundID)
				require.False(t, model.Blocked)
				require.NotNil(t, model.LatestAttempt)
				require.Equal(t, result.RoundID, model.LatestAttempt.RoundID)
				require.Equal(t, result.Analysis, model.LatestAttempt.Analysis)
				require.True(t, result.CheckedAt.Equal(model.LastAttemptAt))
			}
			require.True(t, found)
			history, err := svc.store.lmHistory(ctx, target.Account.ID)
			require.NoError(t, err)
			require.Len(t, history, 1)
			require.Equal(t, result.Analysis, history[0].Analysis)
			payload, err := json.Marshal(task.copy())
			require.NoError(t, err)
			var completed IntelligenceTaskSnapshot
			require.NoError(t, json.Unmarshal(payload, &completed))
			require.Equal(t, "completed", completed.Status)
			require.True(t, completed.Saved)
			require.False(t, completed.Truncated)
			require.NotNil(t, completed.Result)
			require.Equal(t, result.Analysis, completed.Result.Result.LMDetector.Analysis)
		})
	}
}

func TestLMDetectorManualThreeSamplesAndRedisCooldown(t *testing.T) {
	svc, upstream, target := lmTestFixture(t)
	upstream.responses = nil
	for range 3 {
		upstream.responses = append(upstream.responses, newJSONResponse(200, "data: "+intelligenceTestSample("wire-self-report", lmTestText())+"\n\n"))
	}
	var result IntelligenceManualResult
	require.NoError(t, svc.ManualTest(context.Background(), target.Account.ID, target.Rule.Model, func(event string, data any) error {
		if event == "result" {
			result = data.(IntelligenceManualResult)
		}
		return nil
	}))
	require.True(t, result.Saved)
	require.NotNil(t, result.Result.LMDetector)
	r := result.Result.LMDetector
	require.Equal(t, "completed", r.Execution.Status)
	require.Equal(t, 3, r.Execution.Requests)
	require.Equal(t, 3, r.Analysis.ValidSamples)
	require.True(t, r.Analysis.Calibrated)
	require.NotNil(t, r.Analysis.Probability)
	require.Equal(t, "mismatch", r.Comparison.Status)
	require.True(t, r.Policy.Applied)
	require.Len(t, upstream.requests, 3)
	require.NotNil(t, svc.store.lmCooldown(context.Background(), target.Target))
	account, _ := svc.accounts.GetByID(context.Background(), target.Account.ID)
	require.Nil(t, account.Extra[modelRateLimitsKey], "LM Detector cooldowns are stored independently in Redis")
	modelTraceTarget := target.Target
	modelTraceTarget.Engine = "ModelTrace"
	require.Zero(t, svc.store.client.Exists(context.Background(), IntelligenceResultKey(modelTraceTarget)).Val(), "ModelTrace evidence stays isolated")
	status := BuildIntelligenceStatuses(context.Background(), svc.settings, svc.store, []*Account{account})[account.ID]
	require.Equal(t, IntelligenceEngineLMDetector, status.Engine)
	require.NotEmpty(t, status.Models)
	foundCurrent := false
	for _, model := range status.Models {
		if !model.RequireCompact {
			foundCurrent = true
			require.Equal(t, IntelligenceDegradedCooldownReason, model.CooldownReason)
			require.Len(t, model.LMHistory, 1)
		}
	}
	require.True(t, foundCurrent)
	for _, request := range upstream.requests {
		payload, err := io.ReadAll(request.Body)
		require.NoError(t, err)
		require.NotContains(t, string(payload), "temperature")
		require.NotContains(t, string(payload), "reasoning")
	}
}
func TestLMDetectorDegradedMismatchActions(t *testing.T) {
	_, _, target := lmTestFixture(t)
	output := lmdetector.Output{Text: lmTestText(), ExpectedCount: 200}
	for _, tc := range []struct {
		name, request, expected, status, action string
		targets                                 []string
		noRules                                 bool
	}{
		{name: "empty rules", noRules: true, expected: "synthetic-b", status: "mismatch", action: "warn"},
		{name: "unmatched request", request: "unconfigured-request", targets: []string{"synthetic-a"}, expected: "synthetic-b", status: "mismatch", action: "warn"},
		{name: "multiple sources and targets hit", request: "second-request", targets: []string{"custom-model", "synthetic-a"}, expected: "synthetic-b", status: "mismatch", action: "block"},
		{name: "only second candidate targeted", targets: []string{"synthetic-b"}, expected: "synthetic-b", status: "mismatch", action: "warn"},
		{name: "empty target strict", targets: []string{}, expected: "synthetic-b", status: "mismatch", action: "block"},
		{name: "second row strict", request: "strict-request", targets: []string{"unrelated"}, expected: "synthetic-b", status: "mismatch", action: "block"},
		{name: "exact case and suffix", targets: []string{"Synthetic-a", "synthetic-a-high"}, expected: "synthetic-b", status: "mismatch", action: "warn"},
		{name: "same model", targets: []string{"synthetic-a"}, expected: "synthetic-a", status: "match"},
		{name: "same model without rules", noRules: true, expected: "synthetic-a", status: "match"},
		{name: "prediction only", targets: []string{"synthetic-a"}, status: "prediction_only"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultOpenAIIntelligenceDetectionConfig()
			if !tc.noRules {
				cfg.DegradedModelRules = []OpenAIIntelligenceDegradedModelRule{
					{RequestModels: []string{target.Rule.Model, "second-request"}, TargetModels: tc.targets},
					{RequestModels: []string{"strict-request"}, TargetModels: []string{}},
				}
			}
			rule := target.Rule
			if tc.request != "" {
				rule.Model = tc.request
			}
			rule = (&SettingService{}).lmResolvedRule(rule, cfg, target.LMBank)
			rule.ExpectedModelID = tc.expected
			for _, row := range cfg.DegradedModelRules {
				for i := range row.TargetModels {
					row.TargetModels[i] = "changed-before-start"
				}
			}
			result := newLMResult(target.LMBank.Metadata(), rule, target.Target.Model, time.Now(), "action-test")
			// Mutating the caller's list cannot change a round already in progress.
			for i := range rule.degradedTargetModels {
				rule.degradedTargetModels[i] = "changed-after-start"
			}
			lmAnalyze(target.LMBank, []lmdetector.Output{output, output, output}, result)
			require.Equal(t, "synthetic-a", result.Prediction)
			require.Equal(t, tc.status, result.Comparison.Status)
			require.Equal(t, tc.action, result.Comparison.MismatchAction)
			require.Equal(t, tc.action == "block", lmMismatchBlocks(result))
			require.False(t, result.Policy.Applied, "block records eligibility, not an applied restriction")
			raw, err := json.Marshal(result.Comparison)
			require.NoError(t, err)
			if tc.action == "" {
				require.NotContains(t, string(raw), "mismatch_action")
			}
		})
	}
	var legacy LMDetectorResult
	require.NoError(t, json.Unmarshal([]byte(`{"comparison":{"status":"mismatch"}}`), &legacy))
	require.True(t, lmMismatchBlocks(&legacy))
}

func TestLMDetectorWarnClearsOnlyCurrentCooldownAndPersistsAction(t *testing.T) {
	svc, upstream, target := lmTestFixture(t)
	ctx := context.Background()
	cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
	require.NoError(t, err)
	cfg.DegradedModelRules = []OpenAIIntelligenceDegradedModelRule{{RequestModels: []string{cfg.Rules[0].Model}, TargetModels: []string{"gpt-5.6-luna"}}}
	intelligenceSaveTestConfig(t, svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, cfg)
	targets, err := resolveLMIntelligenceTargets(ctx, svc.settings, target.Account, cfg, true, false)
	require.NoError(t, err)
	for _, resolved := range targets {
		if !resolved.RequireCompact {
			target = resolved
			break
		}
	}
	raw, err := json.Marshal(lmCooldown{Until: time.Now().Add(time.Hour), Evidence: lmResultKey(target.Target), RoundID: "previous"})
	require.NoError(t, err)
	other := target.Target
	other.Model = "independent-target"
	require.NoError(t, svc.store.client.Set(ctx, lmCooldownKey(target.Target), raw, time.Hour).Err())
	require.NoError(t, svc.store.client.Set(ctx, lmCooldownKey(other), raw, time.Hour).Err())
	upstream.responses = nil
	for range 3 {
		upstream.responses = append(upstream.responses, newJSONResponse(200, "data: "+intelligenceTestSample("wire", lmTestText())+"\n\n"))
	}
	task := newIntelligenceTask(target.Account.ID, target.Rule.Model, "manual")
	task.setTarget(target)
	var manual IntelligenceManualResult
	require.NoError(t, svc.ManualTest(ctx, target.Account.ID, target.Rule.Model, func(event string, data any) error {
		if event == "result" {
			manual = data.(IntelligenceManualResult)
		}
		return task.emit(event, data)
	}))
	require.True(t, manual.Saved)
	result := manual.Result.LMDetector
	require.Equal(t, LMDetectorComparison{Status: "mismatch", MismatchAction: "warn"}, result.Comparison)
	require.True(t, result.Policy.Applied, "the previous cooldown was cleared")
	require.Nil(t, result.Policy.CooldownUntil)
	require.Nil(t, svc.store.lmCooldown(ctx, target.Target))
	unchanged, err := svc.store.client.Get(ctx, lmCooldownKey(other)).Result()
	require.NoError(t, err)
	require.Equal(t, string(raw), unchanged)
	cfg.DegradedModelRules = []OpenAIIntelligenceDegradedModelRule{{RequestModels: []string{cfg.Rules[0].Model}, TargetModels: []string{"synthetic-a"}}}
	intelligenceSaveTestConfig(t, svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, cfg)
	latest, err := svc.store.lmLatest(ctx, target.Target)
	require.NoError(t, err)
	require.Equal(t, result.Comparison, latest.Comparison)
	history, err := svc.store.lmHistory(ctx, target.Account.ID)
	require.NoError(t, err)
	require.Equal(t, result.Comparison, history[0].Comparison)
	payload, err := json.Marshal(task.copy())
	require.NoError(t, err)
	var persisted IntelligenceTaskSnapshot
	require.NoError(t, json.Unmarshal(payload, &persisted))
	require.Equal(t, result.Comparison, persisted.Result.Result.LMDetector.Comparison)
}

func TestLMDetectorDegradedPolicyVersionIsolation(t *testing.T) {
	svc, _, target := lmTestFixture(t)
	ctx := context.Background()
	account := intelligenceSnapshotAccount(target.Account)
	account.Extra = map[string]any{IntelligenceDetectionLMDetectorConfigExtraKey: map[string]any{
		"mode": "enabled", "rules": []any{map[string]any{"model": target.Rule.Model, "mode": "enable"}},
	}}
	svc.accounts.(*intelligenceMemoryAccounts).set(account)
	cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
	require.NoError(t, err)
	cfg.DegradedModelRules = []OpenAIIntelligenceDegradedModelRule{{RequestModels: []string{cfg.Rules[0].Model}, TargetModels: []string{"synthetic-a"}}}
	intelligenceSaveTestConfig(t, svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, cfg)
	targets, err := resolveLMIntelligenceTargets(ctx, svc.settings, account, cfg, false, false)
	require.NoError(t, err)
	target = targets[0]
	leaseCtx, release, owned := svc.acquireIntelligenceRoute(ctx, target.Target)
	require.True(t, owned)
	defer release()
	result := newLMResult(target.LMBank.Metadata(), target.Rule, target.Target.Model, time.Now(), "old-policy")
	output := lmdetector.Output{Text: lmTestText(), ExpectedCount: 200}
	lmAnalyze(target.LMBank, []lmdetector.Output{output, output, output}, result)
	result.Execution.Status = "completed"
	require.Equal(t, "block", result.Comparison.MismatchAction)
	cfg.DegradedModelRules = []OpenAIIntelligenceDegradedModelRule{{RequestModels: []string{cfg.Rules[0].Model}, TargetModels: []string{"different-model"}}}
	// Keep revision unchanged to exercise the explicit list in account RuleDigest.
	intelligenceSaveTestConfig(t, svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, cfg)
	current, err := resolveLMIntelligenceTargets(ctx, svc.settings, account, cfg, false, false)
	require.NoError(t, err)
	require.NotEqual(t, target.Target.RuleDigest, current[0].Target.RuleDigest)
	pipe := svc.store.client.TxPipeline()
	defer pipe.Discard()
	svc.applyLMCooldown(leaseCtx, target, result, pipe)
	_, err = pipe.Exec(ctx)
	require.NoError(t, err)
	require.False(t, result.Policy.Applied)
	require.Equal(t, "configuration_changed", result.Policy.Reason)
	require.Nil(t, svc.store.lmCooldown(ctx, target.Target))
	require.Nil(t, svc.store.lmCooldown(ctx, current[0].Target))
}

func TestLMDetectorFullCalibratedMatchClearsCooldown(t *testing.T) {
	svc, upstream, target := lmTestFixture(t)
	defer svc.Stop()
	ctx := context.Background()
	cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
	require.NoError(t, err)
	cfg.ModelMappings[0].ExpectedModelID = "synthetic-a"
	cfg.MatchPassRate = 100
	intelligenceSaveTestConfig(t, svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, cfg)
	raw, err := json.Marshal(lmCooldown{Until: time.Now().Add(time.Hour), Evidence: lmResultKey(target.Target)})
	require.NoError(t, err)
	require.NoError(t, svc.store.client.Set(ctx, lmCooldownKey(target.Target), raw, time.Hour).Err())
	upstream.responses = nil
	for range 3 {
		upstream.responses = append(upstream.responses, newJSONResponse(http.StatusOK, "data: "+intelligenceTestSample("wire", lmTestText())+"\n\n"))
	}
	var manual IntelligenceManualResult
	require.NoError(t, svc.ManualTest(ctx, target.Account.ID, target.Rule.Model, func(event string, data any) error {
		if event == "result" {
			manual = data.(IntelligenceManualResult)
		}
		return nil
	}))
	require.True(t, manual.Saved)
	result := manual.Result.LMDetector
	require.NotNil(t, result)
	require.Len(t, upstream.requests, 3)
	require.Equal(t, "completed", result.Execution.Status)
	require.Equal(t, 3, result.Analysis.ValidSamples)
	require.Equal(t, "scored", result.Analysis.Status)
	require.True(t, result.Analysis.Calibrated)
	require.Equal(t, "match", result.Comparison.Status)
	require.True(t, result.Policy.Applied)
	require.Nil(t, svc.store.lmCooldown(ctx, target.Target))
}

func TestLMDetectorNoUsableComparisonPreservesCooldown(t *testing.T) {
	for _, kind := range []string{"not_model", "interrupted", "cancelled"} {
		t.Run(kind, func(t *testing.T) {
			svc, upstream, target := lmTestFixture(t)
			ctx := context.Background()
			cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
			require.NoError(t, err)
			cfg.DegradedModelRules = []OpenAIIntelligenceDegradedModelRule{{RequestModels: []string{cfg.Rules[0].Model}, TargetModels: []string{"gpt-5.6-luna"}}}
			intelligenceSaveTestConfig(t, svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, cfg)
			target = intelligenceSupportedTarget(t, svc.settings, target.Account, cfg)
			until := time.Now().Add(time.Hour)
			cooldown := lmCooldown{Until: until, Evidence: lmResultKey(target.Target)}
			raw, _ := json.Marshal(cooldown)
			require.NoError(t, svc.store.client.Set(ctx, lmCooldownKey(target.Target), raw, time.Hour).Err())
			upstream.responses = nil
			for range 3 {
				text := lmTestText()
				if kind == "not_model" {
					text = strings.Repeat("1,2,3,4,5,6,7,8,9,10,", 34)
				}
				body := "data: " + intelligenceTestSample("wire", text) + "\n\n"
				if kind == "interrupted" {
					body = "data: {\"type\":\"response.output_text.delta\",\"delta\":\"" + text + "\"}\n\n"
				}
				upstream.responses = append(upstream.responses, newJSONResponse(200, body))
			}
			run := ctx
			var cancel context.CancelFunc
			if kind == "cancelled" {
				run, cancel = context.WithCancel(ctx)
				cancel()
			}
			var result IntelligenceManualResult
			runErr := svc.ManualTest(run, target.Account.ID, target.Rule.Model, func(event string, data any) error {
				if event == "result" {
					result = data.(IntelligenceManualResult)
				}
				return nil
			})
			if kind == "cancelled" {
				require.ErrorIs(t, runErr, context.Canceled)
			} else {
				require.NoError(t, runErr)
			}
			stored, err := svc.store.client.Get(ctx, lmCooldownKey(target.Target)).Result()
			require.NoError(t, err)
			require.JSONEq(t, string(raw), stored)
			if kind != "cancelled" {
				require.True(t, result.Saved)
				require.False(t, result.Result.LMDetector.Policy.Applied)
				require.Nil(t, result.Result.LMDetector.Analysis.Probability)
			}
		})
	}
}

func TestIntelligenceLooseTargetUsesCompleteNumbers(t *testing.T) {
	const version = IntelligenceEngineLMDetector
	t.Run(version, func(t *testing.T) {
		response := intelligenceResponse{targetCount: 3, looseMode: true}
		response.parseCount = func(text string) int { return len(lmdetector.ParseNumbers(text)) }
		response.preview.WriteString("47,203,3")
		response.observeNumbers(false)
		require.Equal(t, 2, response.receivedCount)
		require.False(t, response.targetStopped)
		response.preview.WriteString("55,")
		response.observeNumbers(false)
		require.Equal(t, 3, response.receivedCount)
		require.False(t, response.targetStopped, "equal count does not stop")
		response.preview.WriteString("12,")
		response.observeNumbers(false)
		require.True(t, response.targetStopped)
		require.Equal(t, 4, response.receivedCount)
		require.Equal(t, "47,203,355,12,", response.text.String())
		require.Equal(t, "sampled", response.result("").Category)
		strict := intelligenceResponse{targetCount: 3, parseCount: response.parseCount}
		strict.preview.WriteString("47,203,355,12,")
		strict.observeNumbers(false)
		require.False(t, strict.complete)
		require.Equal(t, 4, strict.receivedCount)
		require.Equal(t, "missing_terminal", strict.result("").Category)
		natural := intelligenceResponse{targetCount: 3, parseCount: response.parseCount}
		natural.read(strings.NewReader("data: " + intelligenceTestSample("actual", "47,203,355,12,84,") + "\n\n"))
		require.True(t, natural.complete)
		require.False(t, natural.targetStopped)
		require.Equal(t, 5, natural.receivedCount)
		require.Equal(t, "47,203,355,12,84,", natural.text.String())
	})
}
func TestLMDetectorAccountOverrideIsIndependent(t *testing.T) {
	account := intelligenceSchedulingAccount(10)
	account.Extra = map[string]any{"intelligence_detection_modeltrace_config": map[string]any{"mode": "disabled", "rules": []any{map[string]any{"model": "v1-model", "mode": "enable"}}}}
	cfg := DefaultOpenAIIntelligenceDetectionConfig()
	cfg.Engine = IntelligenceEngineLMDetector
	cfg.Enabled = true
	cfg.GlobalDefaultEnabled = true
	cfg.Rules = []OpenAIIntelligenceDetectionRule{{Model: "lm-global"}}
	view := intelligenceAccountForEngine(account, IntelligenceEngineLMDetector)
	require.True(t, EffectiveIntelligenceAccountEnabled(view, true, true))
	require.Equal(t, "lm-global", EffectiveIntelligenceConfig(view, cfg).Rules[0].Model)
	extra, err := normalizeIntelligenceAccountPolicyExtra(account, account.Extra, map[string]any{IntelligenceDetectionLMDetectorConfigExtraKey: map[string]any{"mode": "enabled", "rules": []any{map[string]any{"model": "lm-override", "mode": "observe"}}}})
	require.NoError(t, err)
	account.Extra = extra
	view = intelligenceAccountForEngine(account, IntelligenceEngineLMDetector)
	require.Equal(t, "lm-override", EffectiveIntelligenceConfig(view, cfg).Rules[0].Model)
	require.Equal(t, "disabled", account.Extra["intelligence_detection_modeltrace_config"].(map[string]any)["mode"])
	portable := PortableIntelligenceAccountExtra(account.Extra)
	require.NotContains(t, portable[IntelligenceDetectionLMDetectorConfigExtraKey], "activation_revision")
}
