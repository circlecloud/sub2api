package service

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestLMDetectorGatewayCandidateCooldownAdmission(t *testing.T) {
	t.Run("modes aliases and compact routes", func(t *testing.T) {
		ctx := context.Background()
		store := intelligenceConfiguredStore(t)
		cfg := intelligenceAliasConfig(t, store)
		const firstAlias, secondAlias = "gpt-5.4", "gpt-5.6-sol"
		cfg.Rules = append(cfg.Rules, OpenAIIntelligenceDetectionRule{Model: secondAlias, Mode: IntelligenceModeEnable})
		cfg.ModelMappings = append(cfg.ModelMappings, OpenAIIntelligenceModelMapping{Model: secondAlias, ExpectedModelID: "synthetic-b"})
		settings, repo := intelligenceTestSettings(t, store, cfg)
		account := intelligenceSchedulingAccount(71)
		accounts := &intelligenceMemoryAccounts{rows: map[int64]*Account{account.ID: account}}
		gateway := &OpenAIGatewayService{settingService: settings, intelligenceStore: store, accountRepo: accounts}
		targets := map[string]IntelligenceAccountTarget{}
		for _, target := range ResolveIntelligenceAccountTargets(ctx, settings, account, cfg) {
			if !target.RequireCompact {
				require.Empty(t, target.UnsupportedReason)
				targets[target.Rule.Model] = target
			}
		}
		require.Len(t, targets, 2)
		require.Equal(t, targets[firstAlias].Target.Model, targets[secondAlias].Target.Model)
		require.NotEqual(t, lmCooldownKey(targets[firstAlias].Target), lmCooldownKey(targets[secondAlias].Target))
		seedLMTestCooldown(t, store, targets[firstAlias], cfg)
		newAccount := intelligenceSnapshotAccount(account)
		newAccount.ID++
		accounts.set(newAccount)
		batch := gateway.withIntelligenceCandidates(ctx, OpenAIAccountScheduleRequest{RequestedModel: firstAlias}, []*Account{account, newAccount}, false)
		require.True(t, gateway.intelligenceBlocked(batch, account, firstAlias, false))
		require.False(t, gateway.intelligenceBlocked(batch, newAccount, firstAlias, false), "an identical route on a new account cannot inherit another account's cooldown")
		for _, bothSeeded := range []bool{false, true} {
			if bothSeeded {
				seedLMTestCooldown(t, store, targets[secondAlias], cfg)
			}
			for _, firstMode := range []string{IntelligenceModeEnable, IntelligenceModeObserve, IntelligenceModeDisabled} {
				for _, secondMode := range []string{IntelligenceModeEnable, IntelligenceModeObserve, IntelligenceModeDisabled} {
					cfg.Rules[0].Mode, cfg.Rules[1].Mode = firstMode, secondMode
					intelligenceSaveTestConfig(t, repo, cfg)
					for index, alias := range []string{firstAlias, secondAlias} {
						for _, compact := range []bool{false, true} {
							for _, single := range []bool{false, true} {
								req := OpenAIAccountScheduleRequest{RequestedModel: alias, RequireCompact: compact}
								request := gateway.withIntelligenceCandidates(ctx, req, []*Account{account}, single)
								want := !compact && cfg.Rules[index].Mode == IntelligenceModeEnable && (index == 0 || bothSeeded)
								require.Equal(t, want, gateway.intelligenceBlocked(request, account, alias, compact), "both_seeded=%t alias=%s first=%s second=%s compact=%t single=%t", bothSeeded, alias, firstMode, secondMode, compact, single)
								if compact {
									require.False(t, gateway.intelligenceBlocked(request, account, alias, false), "the request snapshot retains compact isolation at final admission")
								}
							}
						}
					}
				}
			}
		}
	})

	t.Run("account enablement matrix", func(t *testing.T) {
		ctx := context.Background()
		store := intelligenceConfiguredStore(t)
		cfg := intelligenceAliasConfig(t, store)
		settings, repo := intelligenceTestSettings(t, store, cfg)
		account := intelligenceSchedulingAccount(74)
		accounts := &intelligenceMemoryAccounts{rows: map[int64]*Account{account.ID: account}}
		gateway := &OpenAIGatewayService{settingService: settings, intelligenceStore: store, accountRepo: accounts}
		for _, enabled := range []bool{false, true} {
			for _, defaultOn := range []bool{false, true} {
				for _, mode := range []string{"inherit", "enabled", "disabled", "unknown"} {
					cfg.Enabled, cfg.GlobalDefaultEnabled = enabled, defaultOn
					account.Extra = map[string]any{IntelligenceDetectionLMDetectorConfigExtraKey: map[string]any{"mode": mode, "activation_revision": "matrix"}}
					intelligenceSaveTestConfig(t, repo, cfg)
					want := enabled && (mode == "enabled" || mode == "inherit" && defaultOn)
					resolved := ResolveIntelligenceAccountTargets(ctx, settings, account, cfg)
					require.Equal(t, want, len(resolved) > 0)
					if want {
						seedLMTestCooldown(t, store, intelligenceSupportedTarget(t, settings, account, cfg), cfg)
					}
					request := gateway.withIntelligenceCandidates(ctx, OpenAIAccountScheduleRequest{RequestedModel: cfg.Rules[0].Model}, []*Account{account}, false)
					require.Equal(t, want, gateway.intelligenceBlocked(request, account, cfg.Rules[0].Model, false), "global=%t default=%t account_mode=%s", enabled, defaultOn, mode)
				}
			}
		}
	})

	for _, mutation := range []string{"account disabled", "account activation", "credentials", "upstream mapping", "global disabled", "configuration revision", "expected model", "request rule"} {
		t.Run("fresh admission/"+mutation, func(t *testing.T) {
			ctx := context.Background()
			store := intelligenceConfiguredStore(t)
			cfg := intelligenceAliasConfig(t, store)
			settings, repo := intelligenceTestSettings(t, store, cfg)
			account := intelligenceSchedulingAccount(72)
			accounts := &intelligenceMemoryAccounts{rows: map[int64]*Account{account.ID: account}}
			gateway := &OpenAIGatewayService{settingService: settings, intelligenceStore: store, accountRepo: accounts}
			target := intelligenceSupportedTarget(t, settings, account, cfg)
			seedLMTestCooldown(t, store, target, cfg)
			request := gateway.withIntelligenceCandidates(ctx, OpenAIAccountScheduleRequest{RequestedModel: target.Rule.Model}, []*Account{account}, false)
			require.True(t, gateway.intelligenceBlocked(request, account, target.Rule.Model, false))
			fresh := intelligenceSnapshotAccount(account)
			switch mutation {
			case "account disabled":
				fresh.Extra = map[string]any{IntelligenceDetectionLMDetectorConfigExtraKey: map[string]any{"mode": "disabled"}}
			case "account activation":
				fresh.Extra = map[string]any{IntelligenceDetectionLMDetectorConfigExtraKey: map[string]any{"mode": "enabled", "activation_revision": "reopened"}}
			case "credentials":
				fresh.Credentials["access_token"] = "rotated-token"
			case "upstream mapping":
				fresh.Credentials["model_mapping"] = map[string]any{target.Rule.Model: "different-wire-model"}
			case "global disabled":
				cfg.Enabled = false
			case "configuration revision":
				cfg.Revision = "fresh-lm-configuration"
			case "expected model":
				cfg.ModelMappings[0].ExpectedModelID = "synthetic-a"
			case "request rule":
				cfg.Rules[0].Model = "gpt-5.6-sol"
			}
			accounts.set(fresh)
			intelligenceSaveTestConfig(t, repo, cfg)
			require.False(t, gateway.intelligenceBlocked(request, account, target.Rule.Model, false), "final admission must reload account and configuration rather than reuse the stale candidate")
			require.NotNil(t, store.lmCooldown(ctx, target.Target), "the old cooldown remains stored but belongs only to its original target")
			current := gateway.withIntelligenceCandidates(ctx, OpenAIAccountScheduleRequest{RequestedModel: target.Rule.Model}, []*Account{fresh}, true)
			require.False(t, gateway.intelligenceBlocked(current, fresh, target.Rule.Model, false))
		})
	}
}

func TestLMDetectorTaskDisconnectResumesAcrossInstancesAndCountsForDue(t *testing.T) {
	ctx := context.Background()
	store := intelligenceConfiguredStore(t)
	cfg := DefaultOpenAIIntelligenceDetectionConfig()
	cfg.Enabled, cfg.GlobalDefaultEnabled = true, true
	cfg.Revision = "epoch"
	cfg.DegradedModelRules = []OpenAIIntelligenceDegradedModelRule{{RequestModels: []string{"gpt-5.4"}, TargetModels: []string{}}}
	cfg.Rules = []OpenAIIntelligenceDetectionRule{{Model: "gpt-5.4", Mode: IntelligenceModeEnable}}
	cfg.ModelMappings = []OpenAIIntelligenceModelMapping{{Model: "gpt-5.4", ExpectedModelID: "synthetic-a"}}
	cfg.MatchPassRate, cfg.MismatchPassRate = 100, 100
	cfg.BankAutoUpdateEnabled = false
	settings, _ := intelligenceTestSettings(t, store, cfg)
	account := intelligenceSchedulingAccount(73)
	accounts := &intelligenceMemoryAccounts{rows: map[int64]*Account{account.ID: account}}
	entered, proceed := make(chan struct{}), make(chan struct{})
	var enteredOnce, proceedOnce sync.Once
	unblock := func() { proceedOnce.Do(func() { close(proceed) }) }
	defer unblock()
	var calls atomic.Int32
	upstream := &intelligenceConcurrentHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
		calls.Add(1)
		enteredOnce.Do(func() { close(entered) })
		select {
		case <-req.Context().Done():
			return nil, req.Context().Err()
		case <-proceed:
		}
		item := map[string]any{"id": "message", "type": "message", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": intelligenceRoundTextForFixture()}}}
		itemDone, err := json.Marshal(map[string]any{"type": "response.output_item.done", "output_index": 0, "item": item})
		if err != nil {
			return nil, err
		}
		payload, err := json.Marshal(map[string]any{
			"type": "response.completed",
			"response": map[string]any{
				"model": "diagnostic-model", "status": "completed",
				"usage":  map[string]int{"input_tokens": 2, "output_tokens": 3, "total_tokens": 5},
				"output": []any{item},
			},
		})
		if err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("data: " + string(itemDone) + "\n\ndata: " + string(payload) + "\n\n"))}, nil
	}}
	owner := NewOpenAIIntelligenceService(settings, store, &AccountTestService{httpUpstream: upstream}, accounts)
	t.Cleanup(owner.Stop)

	// Each instance has its own settings service and reference manager. Redis is
	// their only task, route-lease and summary coordination mechanism.
	otherStore := NewIntelligenceStore(store.client)
	otherStore.initLMDetector(t.TempDir())
	otherSettings, _ := intelligenceTestSettings(t, otherStore, cfg)
	archive := lmTestZIP(t, "2026-11-17T19:37:59Z", true)
	_, err := otherSettings.UpdateLMDetectorBank(ctx, bytes.NewReader(archive), int64(len(archive)))
	require.NoError(t, err)
	other := NewOpenAIIntelligenceService(otherSettings, otherStore, &AccountTestService{httpUpstream: upstream}, accounts)
	t.Cleanup(other.Stop)
	target := intelligenceSupportedTarget(t, settings, account, cfg)

	request, disconnect := context.WithCancel(ctx)
	defer disconnect()
	initial, reason := owner.StartManualTask(request, account.ID, target.Rule.Model)
	require.Empty(t, reason)
	require.NotNil(t, initial)
	require.Equal(t, IntelligenceEngineLMDetector, initial.Engine)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("LM task did not begin sampling")
	}
	releaseOwner, err := owner.ObserveIntelligenceTask(initial.TaskID)
	require.NoError(t, err)
	disconnect()
	releaseOwner()
	require.ErrorIs(t, request.Err(), context.Canceled)

	running, err := other.IntelligenceTask(ctx, account.ID, initial.TaskID)
	require.NoError(t, err)
	require.Equal(t, "running", running.Status)
	require.False(t, running.Saved)
	releaseOther, err := other.ObserveIntelligenceTask(initial.TaskID)
	require.NoError(t, err)
	defer releaseOther()
	reused, reason := other.StartManualTask(ctx, account.ID, target.Rule.Model)
	require.Empty(t, reason)
	require.NotNil(t, reused)
	require.Equal(t, initial.TaskID, reused.TaskID)
	require.Equal(t, "running", reused.Status)
	require.Equal(t, int32(1), calls.Load(), "joining the running route must not start a second paid request")
	unblock()

	var terminal *IntelligenceTaskSnapshot
	require.Eventually(t, func() bool {
		snapshot, err := other.IntelligenceTask(ctx, account.ID, initial.TaskID)
		if err == nil && snapshot.Status == "completed" {
			terminal = snapshot
			return true
		}
		return false
	}, 5*time.Second, 10*time.Millisecond)
	owner.taskWG.Wait()
	other.taskWG.Wait()
	require.True(t, terminal.Saved)
	require.Empty(t, terminal.Reason)
	require.Len(t, terminal.Samples, intelligenceSamples)
	require.NotNil(t, terminal.Result)
	native := terminal.Result.Result.LMDetector
	require.NotNil(t, native)
	require.Equal(t, IntelligenceEngineLMDetector, native.Engine)
	require.Equal(t, "completed", native.Execution.Status)
	require.Equal(t, intelligenceSamples, native.Analysis.ValidSamples)
	require.Equal(t, "match", native.Comparison.Status)
	require.Equal(t, int32(intelligenceSamples), calls.Load())
	latest, err := otherStore.lmLatest(ctx, target.Target)
	require.NoError(t, err)
	require.NotNil(t, latest)
	require.Equal(t, native.RoundID, latest.RoundID)
	history, err := otherStore.lmHistory(ctx, account.ID)
	require.NoError(t, err)
	require.Len(t, history, 1)
	require.Equal(t, native.RoundID, history[0].RoundID)
	previous, err := (lmDetector{}).Previous(ctx, otherStore, target.Target)
	require.NoError(t, err)
	require.NotNil(t, previous)
	require.Equal(t, latest.CheckedAt, previous.LastAttemptAt)
	require.Less(t, time.Since(previous.LastAttemptAt), time.Duration(cfg.IntervalMinutes)*time.Minute)

	owner.runRound(ctx)
	other.runRound(ctx)
	accounts.mu.Lock()
	listed := accounts.lists
	accounts.mu.Unlock()
	require.Equal(t, 2, listed, "both schedulers must reach the active-account scan before enforcing the due interval")
	require.Equal(t, int32(intelligenceSamples), calls.Load(), "both background schedulers must count the completed manual run toward the due interval")
	history, err = otherStore.lmHistory(ctx, account.ID)
	require.NoError(t, err)
	require.Len(t, history, 1)
}
