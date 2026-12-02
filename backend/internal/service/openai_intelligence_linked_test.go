//go:build unit

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/lmdetector"
	"github.com/stretchr/testify/require"
)

func linkedLimitConfig(t *testing.T, f *intelligenceLimitFixture) OpenAIIntelligenceDetectionConfig {
	t.Helper()
	cfg := f.cfg.Clone()
	cfg.ParallelRequests = true
	cfg.Rules = cfg.Rules[:2]
	cfg.Rules[0].Mode = IntelligenceModeEnable
	cfg.ModelMappings[1].ExpectedModelID = "synthetic-b"
	models := append(slices.Clone(intelligenceLimitModels), "unconfigured-D")
	cfg.LinkedModelRules = []OpenAIIntelligenceLinkedModelRule{{ID: "stable-group", RequestModels: models, BlockedRequestModels: models}}
	f.writeConfig(t, cfg)
	return cfg
}

func expireLinkedPeriod(t *testing.T, svc *OpenAIIntelligenceService, accountID int64, group string) {
	t.Helper()
	key := intelligenceLinkedPeriodKey(accountID, group)
	raw, err := svc.store.client.Get(context.Background(), key).Bytes()
	require.NoError(t, err)
	var record map[string]any
	require.NoError(t, json.Unmarshal(raw, &record))
	past := time.Now().Add(-time.Minute)
	record["next_allowed_at"], record["next_allowed_unix_ms"] = past, past.UnixMilli()
	raw, err = json.Marshal(record)
	require.NoError(t, err)
	require.NoError(t, svc.store.client.Set(context.Background(), key, raw, time.Hour).Err())
}

func TestIntelligenceLinkedOAuthOnlyAccountTargets(t *testing.T) {
	for _, tc := range []struct {
		name, accountType string
		oauthOnly, linked bool
	}{
		{"oauth_default", AccountTypeOAuth, true, true},
		{"setup_token_default", AccountTypeSetupToken, true, true},
		{"api_key_default", AccountTypeAPIKey, true, false},
		{"api_key_enabled", AccountTypeAPIKey, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newIntelligenceLimitFixture(t)
			cfg := linkedLimitConfig(t, f)
			cfg.LinkedModelRulesOAuthOnly = tc.oauthOnly
			f.writeConfig(t, cfg)
			account, err := f.accounts.GetByID(f.ctx, 91)
			require.NoError(t, err)
			account = intelligenceSnapshotAccount(account)
			account.Type = tc.accountType
			account.Credentials["api_key"] = "test-key"
			f.accounts.set(account)
			targets, err := resolveLMIntelligenceTargets(f.ctx, f.svc.settings, account, cfg, true, false)
			require.NoError(t, err)
			require.NotEmpty(t, targets)
			source := intelligenceLinkedSourceTarget(targets, cfg, intelligenceLimitModels[1], "")
			require.NotNil(t, source)
			if tc.linked {
				require.Equal(t, intelligenceLimitModels[0], source.Rule.Model)
				require.NotNil(t, source.linked)
			} else {
				require.Equal(t, intelligenceLimitModels[1], source.Rule.Model)
				require.Nil(t, source.linked)
				for _, target := range targets {
					require.Nil(t, target.linked)
					require.Empty(t, target.Target.LinkedGroupID)
				}
			}
		})
	}
	cfg := OpenAIIntelligenceDetectionConfig{LinkedModelRules: []OpenAIIntelligenceLinkedModelRule{{ID: "legacy"}}}
	require.False(t, intelligenceLinkedAccountAllowed(&Account{Type: AccountTypeAPIKey}, cfg))
	require.True(t, intelligenceLinkedAccountAllowed(&Account{Type: AccountTypeOAuth}, cfg))
}

func TestIntelligenceLinkedOAuthOnlyIgnoresAPIGroupState(t *testing.T) {
	for _, independentBlocked := range []bool{false, true} {
		t.Run(fmt.Sprintf("independent_blocked=%v", independentBlocked), func(t *testing.T) {
			f := newIntelligenceLimitFixture(t)
			cfg := linkedLimitConfig(t, f)
			cfg.Rules[1].Mode = IntelligenceModeEnable
			f.writeConfig(t, cfg)
			account, err := f.accounts.GetByID(f.ctx, 91)
			require.NoError(t, err)
			account = intelligenceSnapshotAccount(account)
			account.Type = AccountTypeAPIKey
			account.Credentials["api_key"] = "test-key"
			f.accounts.set(account)
			independent := f.target(t, 91, intelligenceLimitModels[1], cfg)
			require.Nil(t, independent.linked)
			policy := lmPolicyTestResult(independent.Target, "independent", time.Now())
			if !independentBlocked {
				policy.Comparison.Status = "match"
			}
			ctx, release, owned := f.svc.acquireIntelligenceRoute(f.ctx, independent.Target)
			require.True(t, owned)
			_, saved, _ := f.svc.finishLMResult(ctx, independent, IntelligenceResult{LMDetector: policy})
			require.True(t, saved)
			release()
			independentRaw := f.svc.store.client.Get(f.ctx, lmPolicyResultKey(independent.Target)).Val()
			allAccounts := cfg.Clone()
			allAccounts.LinkedModelRulesOAuthOnly = false
			f.writeConfig(t, allAccounts)
			grouped := f.target(t, 91, intelligenceLimitModels[0], allAccounts)
			require.NotNil(t, grouped.linked)
			groupPolicy := lmPolicyTestResult(grouped.Target, "grouped", time.Now())
			require.NoError(t, f.svc.store.saveLM(f.ctx, grouped.Target, groupPolicy, f.svc.store.client.TxPipeline()))
			cooldown := lmCooldown{Until: time.Now().Add(time.Hour), Evidence: lmResultKey(grouped.Target), RoundID: groupPolicy.RoundID, CheckedAt: groupPolicy.CheckedAt}
			raw, err := json.Marshal(cooldown)
			require.NoError(t, err)
			require.NoError(t, f.svc.store.client.Set(f.ctx, lmCooldownKey(grouped.Target), raw, time.Hour).Err())
			ttl := f.svc.store.client.PTTL(f.ctx, lmCooldownKey(grouped.Target)).Val()
			f.writeConfig(t, cfg)
			reused, err := f.svc.reuseIntelligenceLinkedGroup(f.ctx, 91, grouped.linked.ID, intelligenceLimitModels[1])
			require.NoError(t, err)
			require.False(t, reused)
			status := buildLMIntelligenceStatuses(f.ctx, f.svc.settings, f.svc.store, []*Account{account}, cfg)[91]
			found := false
			for _, model := range status.Models {
				require.Empty(t, model.LinkedSources)
				if model.RequestModel == independent.Rule.Model && !model.RequireCompact {
					found = true
					require.Equal(t, independentBlocked, model.Blocked)
					require.NotNil(t, model.Latest)
					require.Equal(t, "independent", model.Latest.RoundID)
				}
			}
			require.True(t, found)
			require.Equal(t, independentBlocked, f.svc.settings.intelligenceModelBlocked(f.ctx, account, independent.Rule.Model))
			require.Equal(t, independentRaw, f.svc.store.client.Get(f.ctx, lmPolicyResultKey(independent.Target)).Val())
			require.Equal(t, string(raw), f.svc.store.client.Get(f.ctx, lmCooldownKey(grouped.Target)).Val())
			require.Equal(t, ttl, f.svc.store.client.PTTL(f.ctx, lmCooldownKey(grouped.Target)).Val())
		})
	}
}

func TestIntelligenceLinkedConfigOrderAndIdentity(t *testing.T) {
	cfg := DefaultOpenAIIntelligenceDetectionConfig()
	cfg.Rules = []OpenAIIntelligenceDetectionRule{{Model: "A-high"}, {Model: "B"}}
	cfg.LinkedModelRules = []OpenAIIntelligenceLinkedModelRule{{ID: "stable", RequestModels: []string{" A-high ", "B", "A-high"}, BlockedRequestModels: []string{"B", "D", "B"}}}
	normalized, err := NormalizeOpenAIIntelligenceDetectionConfig(cfg)
	require.NoError(t, err)
	require.Equal(t, []string{"A-high", "B"}, normalized.LinkedModelRules[0].RequestModels)
	require.Equal(t, []string{"A-high", "B"}, normalized.LinkedModelRules[0].BlockedRequestModels)
	changed := normalized.Clone()
	changed.LinkedModelRules[0].RequestModels = []string{"B", "A-high"}
	require.Equal(t, "stable", changed.LinkedModelRules[0].ID)
	require.NotEqual(t, intelligenceRulesFingerprint(normalized), intelligenceRulesFingerprint(changed))
	account := &Account{Type: AccountTypeOAuth, Extra: map[string]any{IntelligenceDetectionConfigExtraKey: map[string]any{"mode": "enabled", "rules": []any{map[string]any{"model": "A-high", "mode": "enable"}}}}}
	before, after := EffectiveIntelligenceConfig(account, normalized), EffectiveIntelligenceConfig(account, changed)
	require.NotEqual(t, before.RuleDigest(before.Rules[0]), after.RuleDigest(after.Rules[0]))
	changed.LinkedModelRules = append(changed.LinkedModelRules, OpenAIIntelligenceLinkedModelRule{ID: "other", RequestModels: []string{"B"}, BlockedRequestModels: []string{"A-high"}})
	_, err = NormalizeOpenAIIntelligenceDetectionConfig(changed)
	require.Error(t, err)
}

func TestIntelligenceLinkedConfigLegacyBlockedModels(t *testing.T) {
	for _, tc := range []struct {
		name, blockedField string
	}{
		{"missing", ""},
		{"null", `,"blocked_request_models":null`},
		{"empty", `,"blocked_request_models":[]`},
		{"reordered", `,"blocked_request_models":["member","source"]`},
		{"legacy_extra", `,"blocked_request_models":["member","outside"]`},
		{"legacy_invalid_names", `,"blocked_request_models":[""," outside "]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			raw := fmt.Sprintf(`{"engine":%q,"enabled":true,"global_default_enabled":true,"revision":"legacy","policy_activation_revision":"legacy-policy","rules":[{"model":"source"},{"model":"second-source"}],"linked_model_rules":[{"id":" second ","request_models":[" source ","member","source"]%s},{"id":"first","request_models":["second-source","other-member"],"blocked_request_models":[]}]}`, IntelligenceEngineLMDetector, tc.blockedField)
			var input OpenAIIntelligenceDetectionConfig
			require.NoError(t, json.Unmarshal([]byte(raw), &input))
			normalized, err := NormalizeOpenAIIntelligenceDetectionConfig(input)
			require.NoError(t, err)
			want := []OpenAIIntelligenceLinkedModelRule{
				{ID: "second", RequestModels: []string{"source", "member"}, BlockedRequestModels: []string{"source", "member"}},
				{ID: "first", RequestModels: []string{"second-source", "other-member"}, BlockedRequestModels: []string{"second-source", "other-member"}},
			}
			require.Equal(t, want, normalized.LinkedModelRules)
			require.Equal(t, normalized, parseIntelligenceConfig(raw))
			repo := &modelRouterBlockRepo{values: map[string]string{SettingKeyOpenAIIntelligenceDetection: raw}}
			settings := NewSettingService(repo, &config.Config{})
			loaded, err := settings.GetOpenAIIntelligenceDetectionConfig(ctx)
			require.NoError(t, err)
			require.Equal(t, normalized, loaded)
			require.True(t, loaded.Enabled)
			require.True(t, loaded.GlobalDefaultEnabled)
			system := &SystemSettings{OpenAIIntelligenceDetection: input}
			require.NoError(t, settings.UpdateOpenAISettings(ctx, system))
			require.Equal(t, want, system.OpenAIIntelligenceDetection.LinkedModelRules)
			require.Equal(t, "legacy", system.OpenAIIntelligenceDetection.Revision)
			require.Equal(t, "legacy-policy", system.OpenAIIntelligenceDetection.PolicyActivationRevision)
			for _, key := range []string{SettingKeyOpenAIIntelligenceDetection, intelligenceEngineSettingsKey(IntelligenceEngineLMDetector)} {
				var stored OpenAIIntelligenceDetectionConfig
				require.NoError(t, json.Unmarshal([]byte(repo.values[key]), &stored))
				require.Equal(t, want, stored.LinkedModelRules)
			}
			fromEngine, err := settings.intelligenceConfigForEngine(ctx, IntelligenceEngineLMDetector, true)
			require.NoError(t, err)
			require.Equal(t, want, fromEngine.LinkedModelRules)
			require.Equal(t, " second ", input.LinkedModelRules[0].ID, "normalization must not modify the caller's group")
			normalized.LinkedModelRules[0].BlockedRequestModels[0] = "changed"
			require.Equal(t, "source", normalized.LinkedModelRules[0].RequestModels[0], "the compatibility field owns a separate slice")
		})
	}
}

func TestIntelligenceLinkedConfigValidation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*OpenAIIntelligenceDetectionConfig)
	}{
		{"empty_members", func(c *OpenAIIntelligenceDetectionConfig) { c.LinkedModelRules[0].RequestModels = nil }},
		{"empty_model", func(c *OpenAIIntelligenceDetectionConfig) {
			c.LinkedModelRules[0].RequestModels = []string{"source", " "}
		}},
		{"too_many_members", func(c *OpenAIIntelligenceDetectionConfig) {
			for i := 0; i < 20; i++ {
				c.LinkedModelRules[0].RequestModels = append(c.LinkedModelRules[0].RequestModels, fmt.Sprintf("member-%d", i))
			}
		}},
		{"empty_id", func(c *OpenAIIntelligenceDetectionConfig) { c.LinkedModelRules[0].ID = " " }},
		{"duplicate_id", func(c *OpenAIIntelligenceDetectionConfig) {
			c.LinkedModelRules = append(c.LinkedModelRules, c.LinkedModelRules[0])
		}},
		{"shared_member", func(c *OpenAIIntelligenceDetectionConfig) {
			c.LinkedModelRules = append(c.LinkedModelRules, OpenAIIntelligenceLinkedModelRule{ID: "other", RequestModels: []string{"other-source", "member"}})
		}},
		{"missing_source_rule", func(c *OpenAIIntelligenceDetectionConfig) {
			c.LinkedModelRules[0].RequestModels = []string{"member", "source"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultOpenAIIntelligenceDetectionConfig()
			cfg.Rules = []OpenAIIntelligenceDetectionRule{{Model: "source"}, {Model: "other-source"}}
			cfg.LinkedModelRules = []OpenAIIntelligenceLinkedModelRule{{ID: "group", RequestModels: []string{"source", "member"}}}
			tc.mutate(&cfg)
			_, err := NormalizeOpenAIIntelligenceDetectionConfig(cfg)
			require.Error(t, err)
		})
	}
}

func TestIntelligenceLinkedManualPeriodAndFirstModel(t *testing.T) {
	f := newIntelligenceLimitFixture(t)
	cfg := linkedLimitConfig(t, f)
	first, reason := f.svc.StartManualTask(f.ctx, 91, intelligenceLimitModels[1])
	require.Empty(t, reason)
	require.Equal(t, intelligenceLimitModels[0], first.RequestModel)
	require.Equal(t, intelligenceLimitModels[1], first.TriggerRequestModel)
	require.Equal(t, intelligenceLimitModels[1], first.LinkedRequestModel)
	require.Equal(t, "synthetic-a", first.ExpectedModelID)
	require.Equal(t, "stable-group", first.LinkedGroupID)
	require.NotNil(t, first.NextAllowedAt)
	f.waitCalls(t, 91, intelligenceLimitModels[0], 3)
	var wg sync.WaitGroup
	for _, model := range intelligenceLimitModels[1:] {
		wg.Add(1)
		go func(model string) {
			defer wg.Done()
			snapshot, reason := f.svc.StartManualTask(f.ctx, 91, model)
			require.Empty(t, reason)
			require.Equal(t, first.TaskID, snapshot.TaskID)
			require.Equal(t, model, snapshot.LinkedRequestModel)
			require.True(t, snapshot.Reused)
		}(model)
	}
	wg.Wait()
	f.finish(91, intelligenceLimitModels[0])
	f.svc.taskWG.Wait()
	terminal, err := f.svc.IntelligenceTask(f.ctx, 91, first.TaskID)
	require.NoError(t, err)
	require.Equal(t, "completed", terminal.Status)
	require.Equal(t, "synthetic-a", terminal.Result.Result.LMDetector.ExpectedModelID)
	require.Equal(t, "match", terminal.Result.Result.LMDetector.Comparison.Status)
	account, _ := f.accounts.GetByID(f.ctx, 91)
	status := buildLMIntelligenceStatuses(f.ctx, f.svc.settings, f.svc.store, []*Account{account}, cfg)[91]
	for _, model := range status.Models {
		if model.RequestModel == intelligenceLimitModels[0] || model.RequireCompact {
			continue
		}
		if model.RequestModel == "unconfigured-D" {
			require.Empty(t, model.LinkedSources)
			continue
		}
		require.Nil(t, model.Latest)
		require.Len(t, model.LinkedSources, 1)
		require.Equal(t, intelligenceLimitModels[0], model.LinkedSources[0].Latest.RequestModel)
	}
	_, reason = f.svc.StartManualTask(f.ctx, 91, "unconfigured-D")
	require.Equal(t, "unsupported_model", reason)
	// A completed native task may expire before the shared period.
	require.NoError(t, f.svc.store.client.Del(f.ctx, intelligenceTaskKeyName(first.TaskID)).Err())
	reused, reason := f.svc.StartManualTask(f.ctx, 91, intelligenceLimitModels[2])
	require.Empty(t, reason)
	require.Equal(t, first.TaskID, reused.TaskID)
	require.True(t, reused.SnapshotExpired)
	require.Equal(t, "completed", reused.Status)
	// Editing the same group invalidates evidence but retains the used period.
	changed := cfg.Clone()
	changed.LinkedModelRules[0].RequestModels[1], changed.LinkedModelRules[0].RequestModels[2] = changed.LinkedModelRules[0].RequestModels[2], changed.LinkedModelRules[0].RequestModels[1]
	changed, err = NormalizeOpenAIIntelligenceDetectionConfig(changed)
	require.NoError(t, err)
	f.writeConfig(t, changed)
	reused, reason = f.svc.StartManualTask(f.ctx, 91, intelligenceLimitModels[2])
	require.Empty(t, reason)
	require.Equal(t, first.TaskID, reused.TaskID)
	status = buildLMIntelligenceStatuses(f.ctx, f.svc.settings, f.svc.store, []*Account{account}, changed)[91]
	for _, model := range status.Models {
		for _, source := range model.LinkedSources {
			require.False(t, source.Period.ConfigValid)
		}
	}
	// Automatic admission shares the same period as manual requests.
	run, admitted := f.launch(t, 91, intelligenceLimitModels[0], changed)
	require.True(t, admitted)
	waitIntelligenceLimitRun(t, run)
	f.mu.Lock()
	require.Equal(t, 3, f.calls[intelligenceLimitRoute{91, intelligenceLimitModels[0]}])
	require.Zero(t, f.calls[intelligenceLimitRoute{91, intelligenceLimitModels[1]}])
	f.mu.Unlock()
	expireLinkedPeriod(t, f.svc, 91, "stable-group")
	next, reason := f.svc.StartManualTask(f.ctx, 91, intelligenceLimitModels[2])
	require.Empty(t, reason)
	require.NotEqual(t, first.TaskID, next.TaskID)
	f.svc.taskWG.Wait()
	nextRound, err := f.svc.IntelligenceTask(f.ctx, 91, next.TaskID)
	require.NoError(t, err)
	require.Equal(t, "completed", nextRound.Status)
	require.NotNil(t, nextRound.Result)
	native := nextRound.Result.Result.LMDetector
	require.NotNil(t, native)
	require.Greater(t, native.Execution.Requests, 0)
	require.LessOrEqual(t, native.Execution.Requests, intelligenceSamples)
	f.mu.Lock()
	requests := f.calls[intelligenceLimitRoute{91, intelligenceLimitModels[0]}]
	f.mu.Unlock()
	require.Equal(t, 3+native.Execution.Requests, requests)
}

func TestIntelligenceLinkedBlockedManualRecheckReplacesTerminalPeriod(t *testing.T) {
	f := newIntelligenceLimitFixture(t)
	cfg := linkedLimitConfig(t, f)
	first, reason := f.svc.StartManualTask(f.ctx, 91, intelligenceLimitModels[1])
	require.Empty(t, reason)
	f.waitCalls(t, 91, intelligenceLimitModels[0], 3)
	f.finish(91, intelligenceLimitModels[0])
	f.svc.taskWG.Wait()
	target := f.target(t, 91, intelligenceLimitModels[0], cfg)
	ctx, release, owned := f.svc.acquireIntelligenceRoute(f.ctx, target.Target)
	require.True(t, owned)
	blocked := lmPolicyTestResult(target.Target, "blocked", time.Now())
	_, saved, reason := f.svc.finishLMResult(ctx, target, IntelligenceResult{LMDetector: blocked})
	require.True(t, saved)
	require.Empty(t, reason)
	release()
	require.NoError(t, f.svc.store.client.Del(f.ctx, intelligenceTaskKeyName(first.TaskID)).Err())
	gateway := &OpenAIGatewayService{settingService: f.svc.settings, intelligenceStore: f.svc.store, accountRepo: f.accounts}
	for _, model := range intelligenceLimitModels {
		scheduleCtx := gateway.withIntelligenceCandidates(f.ctx, OpenAIAccountScheduleRequest{RequestedModel: model}, []*Account{target.Account}, true)
		require.True(t, gateway.intelligenceBlocked(scheduleCtx, target.Account, model, false))
	}
	// Hold the next round so a concurrent manual request must share its lease.
	f.mu.Lock()
	delete(f.gates, intelligenceLimitRoute{91, intelligenceLimitModels[0]})
	f.mu.Unlock()
	next, reason := f.svc.StartManualTask(f.ctx, 91, intelligenceLimitModels[2])
	require.Empty(t, reason)
	require.NotEqual(t, first.TaskID, next.TaskID)
	require.False(t, next.Reused)
	f.waitCalls(t, 91, intelligenceLimitModels[0], 6)
	reused, reason := f.svc.StartManualTask(f.ctx, 91, intelligenceLimitModels[1])
	require.Empty(t, reason)
	require.True(t, reused.Reused)
	require.Equal(t, next.TaskID, reused.TaskID)
	f.finish(91, intelligenceLimitModels[0])
	f.svc.taskWG.Wait()
	terminal, err := f.svc.IntelligenceTask(f.ctx, 91, next.TaskID)
	require.NoError(t, err)
	require.True(t, terminal.Saved)
	require.True(t, terminal.Result.Result.LMDetector.Policy.Applied)
	require.Equal(t, "match", terminal.Result.Result.LMDetector.Comparison.Status)
	require.Nil(t, f.svc.store.lmCooldown(f.ctx, target.Target))
	for _, model := range intelligenceLimitModels {
		scheduleCtx := gateway.withIntelligenceCandidates(f.ctx, OpenAIAccountScheduleRequest{RequestedModel: model}, []*Account{target.Account}, true)
		require.False(t, gateway.intelligenceBlocked(scheduleCtx, target.Account, model, false))
	}
	// A healthy terminal round continues to consume the ordinary linked period.
	reused, reason = f.svc.StartManualTask(f.ctx, 91, intelligenceLimitModels[1])
	require.Empty(t, reason)
	require.True(t, reused.Reused)
	require.Equal(t, next.TaskID, reused.TaskID)
}

func TestIntelligenceLinkedManualRecheckKeepsNewerPeriod(t *testing.T) {
	f := newIntelligenceLimitFixture(t)
	cfg := linkedLimitConfig(t, f)
	first, reason := f.svc.StartManualTask(f.ctx, 91, intelligenceLimitModels[1])
	require.Empty(t, reason)
	f.waitCalls(t, 91, intelligenceLimitModels[0], 3)
	f.finish(91, intelligenceLimitModels[0])
	f.svc.taskWG.Wait()
	target := f.target(t, 91, intelligenceLimitModels[0], cfg)
	ctx, release, owned := f.svc.acquireIntelligenceRoute(f.ctx, target.Target)
	require.True(t, owned)
	defer release()
	blocked := lmPolicyTestResult(target.Target, "blocked", time.Now())
	_, saved, _ := f.svc.finishLMResult(ctx, target, IntelligenceResult{LMDetector: blocked})
	require.True(t, saved)
	recovery, err := f.svc.prepareManualIntelligenceRecovery(ctx, target)
	require.NoError(t, err)
	ctx = context.WithValue(ctx, intelligenceManualRecoveryKey{}, recovery)
	ctx = context.WithValue(ctx, intelligenceTaskKey{}, newIntelligenceTask(91, target.Rule.Model, "manual"))
	reused, err := f.svc.reuseIntelligenceLinkedPeriod(ctx, target, intelligenceLimitModels[1])
	require.NoError(t, err)
	require.False(t, reused)
	require.Equal(t, first.TaskID, recovery.PeriodTaskID)
	key := intelligenceLinkedPeriodKey(91, target.linked.ID)
	raw, err := f.svc.store.client.Get(ctx, key).Bytes()
	require.NoError(t, err)
	var record map[string]any
	require.NoError(t, json.Unmarshal(raw, &record))
	record["task_id"] = "newer-period"
	raw, err = json.Marshal(record)
	require.NoError(t, err)
	require.NoError(t, f.svc.store.client.Set(ctx, key, raw, time.Hour).Err())
	period, admitted, err := f.svc.admitIntelligenceLinkedPeriod(ctx, cfg, target, intelligenceLimitModels[1])
	require.NoError(t, err)
	require.False(t, admitted)
	require.Equal(t, "newer-period", period.TaskID)
}

func TestIntelligenceLinkedManualRecheckRequiresCurrentRestriction(t *testing.T) {
	f := newIntelligenceLimitFixture(t)
	cfg := linkedLimitConfig(t, f)
	first, reason := f.svc.StartManualTask(f.ctx, 91, intelligenceLimitModels[1])
	require.Empty(t, reason)
	f.waitCalls(t, 91, intelligenceLimitModels[0], 3)
	f.finish(91, intelligenceLimitModels[0])
	f.svc.taskWG.Wait()
	target := f.target(t, 91, intelligenceLimitModels[0], cfg)
	ctx, release, owned := f.svc.acquireIntelligenceRoute(f.ctx, target.Target)
	require.True(t, owned)
	defer release()
	_, saved, _ := f.svc.finishLMResult(ctx, target, IntelligenceResult{LMDetector: lmPolicyTestResult(target.Target, "blocked", time.Now())})
	require.True(t, saved)
	recovery, err := f.svc.prepareManualIntelligenceRecovery(ctx, target)
	require.NoError(t, err)
	ctx = context.WithValue(ctx, intelligenceManualRecoveryKey{}, recovery)
	ctx = context.WithValue(ctx, intelligenceTaskKey{}, newIntelligenceTask(91, target.Rule.Model, "manual"))
	reused, err := f.svc.reuseIntelligenceLinkedPeriod(ctx, target, intelligenceLimitModels[1])
	require.NoError(t, err)
	require.False(t, reused)
	require.NoError(t, f.svc.store.client.Del(ctx, lmCooldownKey(target.Target)).Err())
	// Redis itself rechecks the captured cooldown when the period is replaced.
	lease, _ := ctx.Value(intelligenceRouteLeaseContextKey{}).(intelligenceRouteLease)
	key := intelligenceLinkedPeriodKey(91, target.linked.ID)
	admitted, err := f.svc.store.client.Eval(ctx, intelligenceLinkedAdmitScript, []string{key, lease.key, "", lmCooldownKey(target.Target)}, time.Now().UnixMilli(), "new-period", 60000, lease.owner, "", first.TaskID, recovery.Cooldown, "0").Int()
	require.NoError(t, err)
	require.Zero(t, admitted)
	reused, err = f.svc.reuseIntelligenceLinkedPeriod(ctx, target, intelligenceLimitModels[1])
	require.NoError(t, err)
	require.True(t, reused)
	period, admittedRun, err := f.svc.admitIntelligenceLinkedPeriod(ctx, cfg, target, intelligenceLimitModels[1])
	require.NoError(t, err)
	require.False(t, admittedRun)
	require.Equal(t, first.TaskID, period.TaskID)
}

func TestIntelligenceLinkedRecoveryRetryRequiresSavedMatch(t *testing.T) {
	for _, kind := range []string{"unscorable", "mismatch"} {
		t.Run(kind, func(t *testing.T) {
			f := newIntelligenceLimitFixture(t)
			cfg := linkedLimitConfig(t, f)
			first, reason := f.svc.StartManualTask(f.ctx, 91, intelligenceLimitModels[1])
			require.Empty(t, reason)
			f.waitCalls(t, 91, intelligenceLimitModels[0], 3)
			f.finish(91, intelligenceLimitModels[0])
			f.svc.taskWG.Wait()
			target := f.target(t, 91, intelligenceLimitModels[0], cfg)
			result := lmPolicyTestResult(target.Target, "pending-recovery", time.Now())
			result.Policy = LMDetectorPolicy{Reason: "policy_unconfirmed", StorageReason: intelligenceConditionRecoveryUnconfirmed}
			if kind == "unscorable" {
				result.Analysis = LMDetectorAnalysis{Status: "unscorable"}
				result.Comparison.Status = "unknown"
			}
			require.NoError(t, f.svc.store.saveLM(f.ctx, target.Target, result, f.svc.store.client.TxPipeline(), false))
			require.NoError(t, f.svc.store.client.Del(f.ctx, intelligenceTaskKeyName(first.TaskID)).Err())
			before := f.svc.store.client.Get(f.ctx, lmResultKey(target.Target)).Val()
			reused, reason := f.svc.StartManualTask(f.ctx, 91, intelligenceLimitModels[1])
			require.Empty(t, reason)
			require.True(t, reused.Reused)
			require.Equal(t, first.TaskID, reused.TaskID)
			require.Equal(t, before, f.svc.store.client.Get(f.ctx, lmResultKey(target.Target)).Val())
			f.mu.Lock()
			require.Equal(t, 3, f.calls[intelligenceLimitRoute{91, intelligenceLimitModels[0]}])
			f.mu.Unlock()
		})
	}
}

func TestIntelligenceLinkedTerminalAttemptConsumesPeriod(t *testing.T) {
	for _, terminal := range []string{"failed", "cancelled"} {
		t.Run(terminal, func(t *testing.T) {
			f := newIntelligenceLimitFixture(t)
			linkedLimitConfig(t, f)
			first, reason := f.svc.StartManualTask(f.ctx, 91, intelligenceLimitModels[1])
			require.Empty(t, reason)
			f.waitCalls(t, 91, intelligenceLimitModels[0], 3)
			if terminal == "cancelled" {
				require.NoError(t, f.svc.CancelIntelligenceTask(f.ctx, 91, first.TaskID))
			} else {
				f.failure.Store(true)
				f.finish(91, intelligenceLimitModels[0])
			}
			f.svc.taskWG.Wait()
			period, err := f.svc.store.intelligenceLinkedPeriod(f.ctx, 91, "stable-group")
			require.NoError(t, err)
			require.Equal(t, terminal, period.Status)
			reused, reason := f.svc.StartManualTask(f.ctx, 91, intelligenceLimitModels[2])
			require.Empty(t, reason)
			require.Equal(t, first.TaskID, reused.TaskID)
			require.Equal(t, terminal, reused.Status)
		})
	}
}

func TestIntelligenceLinkedAccountTargetsAndRecovery(t *testing.T) {
	for _, tc := range []struct {
		name, accountType string
		oauthOnly, linked bool
	}{
		{"oauth", AccountTypeOAuth, true, true},
		{"setup_token", AccountTypeSetupToken, true, true},
		{"api_key_oauth_only", AccountTypeAPIKey, true, false},
		{"api_key_enabled", AccountTypeAPIKey, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newIntelligenceLimitFixture(t)
			cfg := linkedLimitConfig(t, f)
			cfg.LinkedModelRulesOAuthOnly = tc.oauthOnly
			cfg.LinkedModelRules[0].RequestModels = slices.Clone(intelligenceLimitModels[:2])
			cfg.LinkedModelRules[0].BlockedRequestModels = append(slices.Clone(intelligenceLimitModels[1:]), "unconfigured-D")
			f.writeConfig(t, cfg)
			cfg, err := f.svc.settings.GetOpenAIIntelligenceDetectionConfig(f.ctx)
			require.NoError(t, err)
			account, err := f.accounts.GetByID(f.ctx, 91)
			require.NoError(t, err)
			account = intelligenceSnapshotAccount(account)
			account.Type = tc.accountType
			account.Credentials["api_key"] = "test-key"
			f.accounts.set(account)
			target := f.target(t, 91, intelligenceLimitModels[0], cfg)
			require.Equal(t, tc.linked, target.linked != nil)
			ctx, release, admitted := f.svc.acquireIntelligenceRoute(f.ctx, target.Target)
			require.True(t, admitted)
			defer release()
			for _, degraded := range []bool{true, false} {
				result := lmPolicyTestResult(target.Target, intelligenceNewTestRoundID(), time.Now())
				if !degraded {
					result.Comparison = LMDetectorComparison{Status: "match"}
				}
				_, saved, reason := f.svc.finishLMResult(ctx, target, IntelligenceResult{LMDetector: result})
				require.True(t, saved)
				require.Empty(t, reason)
				for _, model := range append(slices.Clone(intelligenceLimitModels), "unconfigured-D") {
					gateway := &OpenAIGatewayService{settingService: f.svc.settings, intelligenceStore: f.svc.store, accountRepo: f.accounts}
					scheduleCtx := gateway.withIntelligenceCandidates(f.ctx, OpenAIAccountScheduleRequest{RequestedModel: model}, []*Account{target.Account}, true)
					want := degraded && (model == intelligenceLimitModels[0] || tc.linked && model == intelligenceLimitModels[1])
					require.Equal(t, want, gateway.intelligenceBlocked(scheduleCtx, target.Account, model, false), model)
					require.Equal(t, want, f.svc.settings.intelligenceModelBlocked(f.ctx, account, model), model)
				}
				status := buildLMIntelligenceStatuses(f.ctx, f.svc.settings, f.svc.store, []*Account{account}, cfg)[91]
				for _, model := range status.Models {
					if model.RequireCompact {
						continue
					}
					if tc.linked && slices.Contains(intelligenceLimitModels[:2], model.RequestModel) {
						require.Len(t, model.LinkedSources, 1)
						require.Equal(t, degraded, model.LinkedSources[0].Blocked, model.RequestModel)
						require.True(t, model.LinkedSources[0].IsMember)
					} else {
						require.Empty(t, model.LinkedSources, model.RequestModel)
					}
				}
			}
		})
	}
}

func intelligenceNewTestRoundID() string { value, _ := intelligenceNewRevision(); return value }

func TestIntelligenceLinkedSharedVerdictUsesSourcePolicy(t *testing.T) {
	for _, tc := range []struct {
		name, expected, action string
		targets                []string
		noSourceRule           bool
	}{
		{name: "target_hit", expected: "synthetic-b", targets: []string{"synthetic-a"}, action: "block"},
		{name: "target_miss", expected: "synthetic-b", targets: []string{"synthetic-b"}, action: "warn"},
		{name: "empty_targets", expected: "synthetic-b", targets: []string{}, action: "block"},
		{name: "source_unmatched", expected: "synthetic-b", noSourceRule: true, action: "warn"},
		{name: "healthy_source", expected: "synthetic-a", targets: []string{"synthetic-a"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newIntelligenceLimitFixture(t)
			cfg := linkedLimitConfig(t, f)
			cfg.ModelMappings[0].ExpectedModelID = tc.expected
			cfg.DegradedModelRules = []OpenAIIntelligenceDegradedModelRule{{RequestModels: []string{intelligenceLimitModels[1]}, TargetModels: []string{}}}
			if !tc.noSourceRule {
				cfg.DegradedModelRules = append(cfg.DegradedModelRules, OpenAIIntelligenceDegradedModelRule{RequestModels: []string{intelligenceLimitModels[0]}, TargetModels: tc.targets})
			}
			f.writeConfig(t, cfg)
			target := f.target(t, 91, intelligenceLimitModels[0], cfg)
			targets := resolveIntelligenceAccountTargets(f.ctx, f.svc.settings, target.Account, cfg, true)
			source := intelligenceLinkedSourceTarget(targets, cfg, intelligenceLimitModels[1], "")
			require.NotNil(t, source)
			require.Equal(t, target.Target, source.Target)
			require.Equal(t, tc.expected, source.Rule.ExpectedModelID)
			result := newLMResult(source.LMBank.Metadata(), source.Rule, source.Target.Model, time.Now(), intelligenceNewTestRoundID())
			output := lmdetector.Output{Text: lmTestText(), ExpectedCount: 200}
			lmAnalyze(source.LMBank, []lmdetector.Output{output, output, output}, result)
			result.Execution.Status = "completed"
			require.Equal(t, "synthetic-a", result.Prediction)
			require.Equal(t, tc.action, result.Comparison.MismatchAction)
			if tc.expected == "synthetic-a" {
				require.Equal(t, "match", result.Comparison.Status)
			} else {
				require.Equal(t, "mismatch", result.Comparison.Status)
			}
			ctx, release, admitted := f.svc.acquireIntelligenceRoute(f.ctx, source.Target)
			require.True(t, admitted)
			defer release()
			_, saved, reason := f.svc.finishLMResult(ctx, *source, IntelligenceResult{LMDetector: result})
			require.True(t, saved)
			require.Empty(t, reason)
			gateway := &OpenAIGatewayService{settingService: f.svc.settings, intelligenceStore: f.svc.store, accountRepo: f.accounts}
			for _, model := range intelligenceLimitModels {
				scheduleCtx := gateway.withIntelligenceCandidates(f.ctx, OpenAIAccountScheduleRequest{RequestedModel: model}, []*Account{source.Account}, true)
				require.Equal(t, tc.action == "block", gateway.intelligenceBlocked(scheduleCtx, source.Account, model, false), model)
			}
		})
	}
}

func TestIntelligenceLinkedSchedulingProjection(t *testing.T) {
	for _, tc := range []struct {
		name, sourcePolicy, sourceCooldown, failure, want string
		memberCooldown                                    bool
	}{
		{name: "empty", want: "normal"},
		{name: "source_mismatch", sourcePolicy: "mismatch", want: "observation"},
		{name: "source_blocked", sourceCooldown: "hit", want: "blocked"},
		{name: "source_read_failed", failure: "cooldown", want: "unknown"},
		{name: "source_malformed", sourceCooldown: "malformed", want: "unknown"},
		{name: "member_old_cooldown", memberCooldown: true, want: "normal"},
		{name: "blocked_with_member_read_failed", sourceCooldown: "hit", failure: "member_policy", want: "blocked"},
		{name: "blocked_with_source_policy_failed", sourceCooldown: "hit", failure: "source_policy", want: "blocked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newIntelligenceLimitFixture(t)
			cfg := linkedLimitConfig(t, f)
			cfg.Rules[1].Mode = IntelligenceModeEnable
			f.writeConfig(t, cfg)
			account, err := f.accounts.GetByID(f.ctx, 91)
			require.NoError(t, err)
			source := f.target(t, 91, intelligenceLimitModels[0], cfg)
			member := f.target(t, 91, intelligenceLimitModels[1], cfg)
			if tc.sourcePolicy != "" {
				result := lmPolicyTestResult(source.Target, "source-policy", time.Now())
				result.Comparison.Status = tc.sourcePolicy
				require.NoError(t, f.svc.store.saveLM(f.ctx, source.Target, result, f.svc.store.client.TxPipeline()))
			}
			for _, target := range []IntelligenceAccountTarget{source, member} {
				if target.Rule.Model == source.Rule.Model && tc.sourceCooldown == "" || target.Rule.Model == member.Rule.Model && !tc.memberCooldown {
					continue
				}
				raw, err := json.Marshal(lmCooldown{Until: time.Now().Add(time.Hour), Evidence: lmResultKey(target.Target)})
				require.NoError(t, err)
				if target.Rule.Model == source.Rule.Model && tc.sourceCooldown == "malformed" {
					raw = []byte("{")
				}
				require.NoError(t, f.svc.store.client.Set(f.ctx, lmCooldownKey(target.Target), raw, time.Hour).Err())
			}
			reads := map[string]int{}
			client := lmResultReadFailureClient{UniversalClient: f.svc.store.client, reads: reads}
			switch tc.failure {
			case "cooldown":
				client.key = lmCooldownKey(source.Target)
			case "member_policy":
				client.key = lmPolicyResultKey(member.Target)
			case "source_policy":
				client.key = lmPolicyResultKey(source.Target)
			}
			f.svc.store.client = client
			status := buildLMIntelligenceStatuses(f.ctx, f.svc.settings, f.svc.store, []*Account{account}, cfg)[91]
			members := 0
			for _, model := range status.Models {
				if model.RequireCompact {
					continue
				}
				members++
				require.Equal(t, tc.want, model.SchedulingState, model.RequestModel)
				require.Equal(t, tc.want == "blocked", model.Blocked)
				require.Len(t, model.LinkedSources, 1)
				linked := model.LinkedSources[0]
				require.Equal(t, tc.want, linked.SchedulingState)
				require.Equal(t, model.Blocked, linked.Blocked)
				require.True(t, linked.IsMember)
				require.Equal(t, source.Rule.Model, linked.RequestModel)
				if model.Blocked {
					require.Equal(t, linked.CooldownUntil, model.CooldownUntil)
					require.Equal(t, IntelligenceDegradedCooldownReason, model.CooldownReason)
				} else {
					require.Nil(t, model.CooldownUntil)
					require.Empty(t, model.CooldownReason)
				}
			}
			require.Equal(t, len(intelligenceLimitModels), members)
			require.Equal(t, 1, reads[lmCooldownKey(source.Target)])
			require.Zero(t, reads[lmCooldownKey(member.Target)], "a member's old native cooldown does not apply to its linked route")
		})
	}
}

func TestIntelligenceLinkedSchedulingArchiveRouteIsolation(t *testing.T) {
	f := newIntelligenceLimitFixture(t)
	cfg := linkedLimitConfig(t, f)
	member := f.target(t, 91, intelligenceLimitModels[1], cfg)
	archived := member.Target
	archived.Model = "old-upstream"
	result := lmPolicyTestResult(archived, "archived-route", time.Now())
	require.NoError(t, f.svc.store.saveLM(f.ctx, archived, result, f.svc.store.client.TxPipeline()))
	status := buildLMIntelligenceStatuses(f.ctx, f.svc.settings, f.svc.store, []*Account{member.Account}, cfg)[91]
	foundCurrent, foundArchive := false, false
	for _, model := range status.Models {
		if model.RequestModel != member.Rule.Model || model.RequireCompact {
			continue
		}
		if model.UpstreamModel == archived.Model {
			foundArchive = true
			require.Equal(t, "unknown", model.SchedulingState)
			require.Empty(t, model.LinkedSources)
			require.Len(t, model.LMHistory, 1)
		} else {
			foundCurrent = true
			require.Equal(t, "normal", model.SchedulingState)
			require.Len(t, model.LinkedSources, 1)
		}
	}
	require.True(t, foundCurrent)
	require.True(t, foundArchive)
}

func TestIntelligenceLinkedSchedulingMissingSource(t *testing.T) {
	f := newIntelligenceLimitFixture(t)
	cfg := linkedLimitConfig(t, f)
	account, err := f.accounts.GetByID(f.ctx, 91)
	require.NoError(t, err)
	account = intelligenceSnapshotAccount(account)
	if account.Extra == nil {
		account.Extra = map[string]any{}
	}
	account.Extra[IntelligenceDetectionConfigExtraKey] = map[string]any{"mode": "enabled", "rules": []any{
		map[string]any{"model": intelligenceLimitModels[1], "mode": IntelligenceModeEnable},
	}}
	status := buildLMIntelligenceStatuses(f.ctx, f.svc.settings, f.svc.store, []*Account{account}, cfg)[91]
	found := false
	for _, model := range status.Models {
		if model.RequestModel != intelligenceLimitModels[1] || model.RequireCompact {
			continue
		}
		found = true
		require.Equal(t, "unknown", model.SchedulingState)
		require.False(t, model.Blocked)
		require.Len(t, model.LinkedSources, 1)
		require.Equal(t, "unknown", model.LinkedSources[0].SchedulingState)
	}
	require.True(t, found)
}

func TestIntelligenceSchedulingStateMerge(t *testing.T) {
	states := []string{"normal", "observation", "unknown", "blocked"}
	for left, a := range states {
		for right, b := range states {
			t.Run(a+"/"+b, func(t *testing.T) {
				want := a
				if right > left {
					want = b
				}
				require.Equal(t, want, mergeIntelligenceSchedulingState(a, b))
			})
		}
	}
}

func TestIntelligenceLinkedSourceModeGate(t *testing.T) {
	for _, mode := range []string{IntelligenceModeObserve, IntelligenceModeDisabled} {
		t.Run(mode, func(t *testing.T) {
			f := newIntelligenceLimitFixture(t)
			cfg := linkedLimitConfig(t, f)
			cfg.Rules[0].Mode = mode
			f.writeConfig(t, cfg)
			account, err := f.accounts.GetByID(f.ctx, 91)
			require.NoError(t, err)
			targets := resolveIntelligenceAccountTargets(f.ctx, f.svc.settings, account, cfg, true)
			source := intelligenceLinkedSourceTarget(targets, cfg, intelligenceLimitModels[1], "")
			require.NotNil(t, source)
			require.False(t, source.Enforce)
			result := lmPolicyTestResult(source.Target, "previous-degraded", time.Now())
			require.NoError(t, f.svc.store.saveLM(f.ctx, source.Target, result, f.svc.store.client.TxPipeline()))
			raw, err := json.Marshal(lmCooldown{Until: time.Now().Add(time.Hour), Evidence: lmResultKey(source.Target), RoundID: result.RoundID, CheckedAt: result.CheckedAt})
			require.NoError(t, err)
			require.NoError(t, f.svc.store.client.Set(f.ctx, lmCooldownKey(source.Target), raw, time.Hour).Err())
			require.NotNil(t, f.svc.store.lmCooldown(f.ctx, source.Target))
			gateway := &OpenAIGatewayService{settingService: f.svc.settings, intelligenceStore: f.svc.store, accountRepo: f.accounts}
			for _, model := range intelligenceLimitModels {
				scheduleCtx := gateway.withIntelligenceCandidates(f.ctx, OpenAIAccountScheduleRequest{RequestedModel: model}, []*Account{account}, true)
				require.False(t, gateway.intelligenceBlocked(scheduleCtx, account, model, false), model)
				require.False(t, f.svc.settings.intelligenceModelBlocked(f.ctx, account, model), model)
			}
			status := buildLMIntelligenceStatuses(f.ctx, f.svc.settings, f.svc.store, []*Account{account}, cfg)[91]
			want := "normal"
			if mode == IntelligenceModeObserve {
				want = "observation"
			}
			for _, model := range status.Models {
				require.False(t, model.Blocked, model.RequestModel)
				if !model.RequireCompact {
					require.Equal(t, want, model.SchedulingState)
				}
				for _, linked := range model.LinkedSources {
					require.False(t, linked.Blocked, model.RequestModel)
					require.Equal(t, want, linked.SchedulingState)
				}
			}
			require.Equal(t, string(raw), f.svc.store.client.Get(f.ctx, lmCooldownKey(source.Target)).Val())
		})
	}
}

func TestIntelligenceLinkedLegacyEvidenceIdentity(t *testing.T) {
	for _, canonical := range []bool{false, true} {
		t.Run(fmt.Sprintf("canonical=%v", canonical), func(t *testing.T) {
			f := newIntelligenceLimitFixture(t)
			legacy := linkedLimitConfig(t, f)
			independentRule := f.cfg.Rules[2]
			independentRule.Mode = IntelligenceModeEnable
			legacy.Rules = append(legacy.Rules, independentRule)
			legacy.LinkedModelRules[0].RequestModels = slices.Clone(intelligenceLimitModels[:2])
			legacy.LinkedModelRules[0].BlockedRequestModels = slices.Clone(intelligenceLimitModels[1:])
			if canonical {
				legacy.LinkedModelRules[0].BlockedRequestModels = slices.Clone(legacy.LinkedModelRules[0].RequestModels)
			}
			f.writeConfig(t, legacy)
			previous := f.target(t, 91, intelligenceLimitModels[0], legacy)
			result := lmPolicyTestResult(previous.Target, "pre-upgrade", time.Now().Add(-time.Minute))
			require.NoError(t, f.svc.store.saveLM(f.ctx, previous.Target, result, f.svc.store.client.TxPipeline()))
			until := time.Now().Add(time.Hour)
			cooldown, err := json.Marshal(lmCooldown{Until: until, Evidence: lmResultKey(previous.Target), RoundID: result.RoundID, CheckedAt: result.CheckedAt})
			require.NoError(t, err)
			require.NoError(t, f.svc.store.client.Set(f.ctx, lmCooldownKey(previous.Target), cooldown, time.Hour).Err())
			independent := f.target(t, 91, independentRule.Model, legacy)
			require.Nil(t, independent.linked)
			independentResult := lmPolicyTestResult(independent.Target, "pre-upgrade-independent", result.CheckedAt)
			require.NoError(t, f.svc.store.saveLM(f.ctx, independent.Target, independentResult, f.svc.store.client.TxPipeline()))
			independentCooldown, err := json.Marshal(lmCooldown{Until: until, Evidence: lmResultKey(independent.Target), RoundID: independentResult.RoundID, CheckedAt: independentResult.CheckedAt})
			require.NoError(t, err)
			require.NoError(t, f.svc.store.client.Set(f.ctx, lmCooldownKey(independent.Target), independentCooldown, time.Hour).Err())
			period := intelligenceLinkedPeriodRecord{
				IntelligenceLinkedPeriod: IntelligenceLinkedPeriod{GroupID: previous.linked.ID, TaskID: "pre-upgrade", Source: "manual", TriggerRequestModel: intelligenceLimitModels[1], RequestModel: previous.Rule.Model, UpstreamModel: previous.Target.Model, Status: "completed", StartedAt: result.CheckedAt, NextAllowedAt: until},
				Target:                   previous.Target, Mode: previous.Rule.EffectiveMode(),
			}
			raw, err := json.Marshal(struct {
				intelligenceLinkedPeriodRecord
				NextAllowedUnix int64 `json:"next_allowed_unix_ms"`
			}{period, until.UnixMilli()})
			require.NoError(t, err)
			require.NoError(t, f.svc.store.client.Set(f.ctx, intelligenceLinkedPeriodKey(91, previous.linked.ID), raw, time.Hour).Err())
			cfg, err := f.svc.settings.GetOpenAIIntelligenceDetectionConfig(f.ctx)
			require.NoError(t, err)
			current := f.target(t, 91, intelligenceLimitModels[0], cfg)
			require.Equal(t, canonical, previous.Target.RuleDigest == current.Target.RuleDigest)
			latest, err := f.svc.store.lmPolicyLatest(f.ctx, current.Target)
			require.NoError(t, err)
			require.Equal(t, canonical, latest != nil)
			require.Equal(t, canonical, f.svc.store.lmCooldown(f.ctx, current.Target) != nil)
			currentIndependent := f.target(t, 91, independentRule.Model, cfg)
			require.Nil(t, currentIndependent.linked)
			require.Equal(t, canonical, independent.Target.RuleDigest == currentIndependent.Target.RuleDigest)
			independentLatest, err := f.svc.store.lmPolicyLatest(f.ctx, currentIndependent.Target)
			require.NoError(t, err)
			require.Equal(t, canonical, independentLatest != nil)
			require.Equal(t, canonical, f.svc.store.lmCooldown(f.ctx, currentIndependent.Target) != nil)
			gateway := &OpenAIGatewayService{settingService: f.svc.settings, intelligenceStore: f.svc.store, accountRepo: f.accounts}
			for _, model := range intelligenceLimitModels {
				scheduleCtx := gateway.withIntelligenceCandidates(f.ctx, OpenAIAccountScheduleRequest{RequestedModel: model}, []*Account{current.Account}, true)
				require.Equal(t, canonical, gateway.intelligenceBlocked(scheduleCtx, current.Account, model, false), model)
			}
			status := buildLMIntelligenceStatuses(f.ctx, f.svc.settings, f.svc.store, []*Account{current.Account}, cfg)[91]
			for _, model := range status.Models {
				for _, source := range model.LinkedSources {
					require.NotNil(t, source.Period)
					require.Equal(t, canonical, source.Period.ConfigValid)
				}
			}
			reused, reason := f.svc.StartManualTask(f.ctx, 91, intelligenceLimitModels[1])
			require.Empty(t, reason)
			if canonical {
				require.NotEqual(t, "pre-upgrade", reused.TaskID)
				require.False(t, reused.Reused)
				f.finish(91, intelligenceLimitModels[0])
				f.svc.taskWG.Wait()
				terminal, err := f.svc.IntelligenceTask(f.ctx, 91, reused.TaskID)
				require.NoError(t, err)
				require.True(t, terminal.Saved)
				require.Equal(t, "match", terminal.Result.Result.LMDetector.Comparison.Status)
				require.Nil(t, f.svc.store.lmCooldown(f.ctx, current.Target))
				require.Equal(t, string(independentCooldown), f.svc.store.client.Get(f.ctx, lmCooldownKey(independent.Target)).Val())
				return
			}
			require.Equal(t, "pre-upgrade", reused.TaskID)
			require.True(t, reused.Reused)
			require.Empty(t, f.counts(), "changing the evidence identity must preserve the group's used period")
			require.Equal(t, string(cooldown), f.svc.store.client.Get(f.ctx, lmCooldownKey(previous.Target)).Val())
			require.Equal(t, string(independentCooldown), f.svc.store.client.Get(f.ctx, lmCooldownKey(independent.Target)).Val())
			history, err := f.svc.store.lmHistory(f.ctx, 91)
			require.NoError(t, err)
			require.Len(t, history, 2)
			require.Equal(t, "pre-upgrade-independent", history[0].RoundID)
			require.Equal(t, "pre-upgrade", history[1].RoundID)
			expireLinkedPeriod(t, f.svc, 91, previous.linked.ID)
			f.finish(91, intelligenceLimitModels[0])
			next, reason := f.svc.StartManualTask(f.ctx, 91, intelligenceLimitModels[1])
			require.Empty(t, reason)
			require.NotEqual(t, reused.TaskID, next.TaskID)
			require.Equal(t, intelligenceLimitModels[0], next.RequestModel)
			f.svc.taskWG.Wait()
			terminal, err := f.svc.IntelligenceTask(f.ctx, 91, next.TaskID)
			require.NoError(t, err)
			require.Equal(t, "completed", terminal.Status)
			require.NotNil(t, terminal.Result)
			require.Equal(t, "match", terminal.Result.Result.LMDetector.Comparison.Status)
		})
	}
}

func TestIntelligenceLinkedConditionTriggerOwnsPause(t *testing.T) {
	for _, tc := range []struct {
		scope, expected string
		implicitRequest bool
	}{{"model", "synthetic-a", false}, {"model", "synthetic-b", false}, {"account", "synthetic-a", false}, {"model", "synthetic-a", true}} {
		name := tc.scope + "/" + tc.expected
		if tc.implicitRequest {
			name += "/implicit_request"
		}
		t.Run(name, func(t *testing.T) {
			expected := tc.expected
			svc, limiter, repo, _, counter := conditionFixture(t, tc.scope, "pause", expected, 1)
			ctx := context.Background()
			cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
			require.NoError(t, err)
			cfg.LinkedModelRules = []OpenAIIntelligenceLinkedModelRule{{ID: "condition-group", RequestModels: []string{"gpt-5.4", "gpt-5.6-sol", "unconfigured-D"}, BlockedRequestModels: []string{"gpt-5.4", "gpt-5.6-sol", "unconfigured-D"}}}
			cfg.ModelMappings[1].ExpectedModelID = "synthetic-b"
			intelligenceSaveTestConfig(t, svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, cfg)
			entered, proceed := make(chan struct{}, 3), make(chan struct{})
			var once sync.Once
			defer once.Do(func() { close(proceed) })
			svc.tests.httpUpstream = &intelligenceConcurrentHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				counter.Add(1)
				raw, _ := io.ReadAll(req.Body)
				var body struct{ Model string }
				require.NoError(t, json.Unmarshal(raw, &body))
				require.Equal(t, "gpt-5.5", body.Model)
				entered <- struct{}{}
				select {
				case <-proceed:
				case <-req.Context().Done():
					return nil, req.Context().Err()
				}
				return newJSONResponse(200, "data: "+intelligenceTestSample("wire", lmTestText())+"\n\n"), nil
			}}
			account, _ := repo.GetByID(ctx, 91)
			if expected == "synthetic-a" {
				source := intelligenceLinkedSourceTarget(resolveIntelligenceAccountTargets(ctx, svc.settings, account, cfg, true), cfg, "gpt-5.6-sol", "")
				old, err := json.Marshal(lmCooldown{Until: time.Now().Add(time.Hour), Evidence: lmResultKey(source.Target), RoundID: "previous"})
				require.NoError(t, err)
				require.NoError(t, svc.store.client.Set(ctx, lmCooldownKey(source.Target), old, time.Hour).Err())
			}
			triggerCtx := WithIntelligenceConditionRequestModel(ctx, "gpt-5.6-sol")
			if tc.implicitRequest {
				triggerCtx = ctx
			}
			limiter.observeIntelligenceCondition(triggerCtx, account, 429, nil, "gpt-5.6-sol")
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("source sampling did not start")
			}
			fresh, _ := repo.GetByID(ctx, 91)
			pauseReason := fresh.TempUnschedulableReason
			if tc.scope == "model" {
				require.True(t, fresh.isRateLimitActiveForKey("gpt-5.6-sol"))
				require.False(t, fresh.isRateLimitActiveForKey("gpt-5.5"))
				limits := fresh.Extra[modelRateLimitsKey].(map[string]any)
				entry := limits["gpt-5.6-sol"].(map[string]any)
				pauseReason = entry["reason"].(string)
			} else {
				require.NotNil(t, fresh.TempUnschedulableUntil)
			}
			var state TempUnschedState
			require.NoError(t, json.Unmarshal([]byte(pauseReason), &state))
			require.Equal(t, "gpt-5.6-sol", state.Model)
			require.Equal(t, "gpt-5.5", state.SampleModel)
			require.Equal(t, "gpt-5.4", state.RequestModel)
			require.Equal(t, "condition-group", state.LinkedGroupID)
			reused, reason := svc.StartManualTask(ctx, 91, "gpt-5.6-sol")
			require.Empty(t, reason)
			require.Equal(t, state.TaskID, reused.TaskID)
			require.True(t, reused.Reused)
			once.Do(func() { close(proceed) })
			svc.taskWG.Wait()
			require.EqualValues(t, 3, counter.Load())
			fresh, _ = repo.GetByID(ctx, 91)
			if tc.scope == "model" {
				require.Equal(t, expected == "synthetic-b", fresh.isRateLimitActiveForKey("gpt-5.6-sol"))
			} else {
				require.Nil(t, fresh.TempUnschedulableUntil)
			}
			targets := resolveIntelligenceAccountTargets(ctx, svc.settings, fresh, cfg, true)
			target := intelligenceLinkedSourceTarget(targets, cfg, "gpt-5.6-sol", "")
			cooldown := svc.store.lmCooldown(ctx, target.Target)
			if expected == "synthetic-b" {
				require.NotNil(t, cooldown)
				require.WithinDuration(t, time.Now().Add(10*time.Minute), cooldown.Until, 5*time.Second)
				native, err := svc.store.lmLatest(ctx, target.Target)
				require.NoError(t, err)
				require.True(t, cooldown.Until.Equal(*native.Policy.CooldownUntil))
			} else {
				require.Nil(t, cooldown)
				require.Equal(t, 1, repo.clears)
			}
			// The other member's condition cannot create a second pause or run.
			svc.runCondition(ctx, 91, cfg, &intelligenceConditionRun{Rule: cfg.ConditionRules[1], Index: 1, RequestModel: "gpt-5.4", UpstreamModel: "gpt-5.5"})
			require.EqualValues(t, 3, counter.Load())
		})
	}
}

func TestIntelligenceLinkedMissingFirstModel(t *testing.T) {
	for _, shadow := range []bool{false, true} {
		t.Run(map[bool]string{false: "ordinary", true: "excel"}[shadow], func(t *testing.T) {
			f := newIntelligenceLimitFixture(t)
			cfg := linkedLimitConfig(t, f)
			account, _ := f.accounts.GetByID(f.ctx, 91)
			if shadow {
				account = excelTestAccount()
				f.accounts.set(excelTestParent())
			} else {
				account.Credentials["model_mapping"] = map[string]any{intelligenceLimitModels[1]: intelligenceLimitModels[1]}
			}
			f.accounts.set(account)
			targets := resolveIntelligenceAccountTargets(f.ctx, f.svc.settings, account, cfg, true)
			source := intelligenceLinkedSourceTarget(targets, cfg, intelligenceLimitModels[1], "")
			require.NotNil(t, source)
			require.Equal(t, "unsupported_model", source.UnsupportedReason)
			_, reason := f.svc.StartManualTask(f.ctx, account.ID, intelligenceLimitModels[1])
			require.Equal(t, "unsupported_model", reason)
			f.mu.Lock()
			require.Empty(t, f.calls)
			f.mu.Unlock()
		})
	}
}

func TestIntelligenceLinkedSourceFingerprintRequired(t *testing.T) {
	f := newIntelligenceLimitFixture(t)
	cfg := linkedLimitConfig(t, f)
	cfg.ModelMappings = cfg.ModelMappings[1:]
	f.writeConfig(t, cfg)
	account, err := f.accounts.GetByID(f.ctx, 91)
	require.NoError(t, err)
	targets := resolveIntelligenceAccountTargets(f.ctx, f.svc.settings, account, cfg, true)
	source := intelligenceLinkedSourceTarget(targets, cfg, intelligenceLimitModels[1], "")
	require.NotNil(t, source)
	require.Equal(t, intelligenceLimitModels[0], source.Rule.Model)
	require.Equal(t, "missing_fingerprint", source.UnsupportedReason)
	require.Empty(t, source.Rule.ExpectedModelID)
	for _, model := range intelligenceLimitModels {
		require.False(t, intelligenceTargetBlocksRequest(cfg, *source, model, model))
	}
	_, reason := f.svc.StartManualTask(f.ctx, 91, intelligenceLimitModels[1])
	require.Equal(t, "missing_fingerprint", reason)
	require.Empty(t, f.counts())
}

func TestIntelligenceLinkedLeaseLossRetainsPeriod(t *testing.T) {
	f := newIntelligenceLimitFixture(t)
	cfg := linkedLimitConfig(t, f)
	target := f.target(t, 91, intelligenceLimitModels[0], cfg)
	task := newIntelligenceTask(91, target.Rule.Model, "manual")
	task.setTarget(target)
	ctx := context.WithValue(f.ctx, intelligenceTaskKey{}, task)
	ctx, release, admitted := f.svc.acquireIntelligenceRoute(ctx, target.Target)
	require.True(t, admitted)
	defer release()
	initial, admitted, err := f.svc.admitIntelligenceLinkedPeriod(ctx, cfg, target, intelligenceLimitModels[1])
	require.NoError(t, err)
	require.True(t, admitted)
	// Registration precedes snapshot publication; its live lease is sufficient.
	period, err := f.svc.store.intelligenceLinkedPeriod(f.ctx, 91, "stable-group")
	require.NoError(t, err)
	require.Equal(t, "running", period.Status)
	release()
	period, err = f.svc.store.intelligenceLinkedPeriod(f.ctx, 91, "stable-group")
	require.NoError(t, err)
	require.Equal(t, "failed", period.Status)
	require.Equal(t, "execution_unavailable", period.Reason)
	require.True(t, initial.NextAllowedAt.Equal(period.NextAllowedAt))
	reused, reason := f.svc.StartManualTask(f.ctx, 91, intelligenceLimitModels[2])
	require.Empty(t, reason)
	require.Equal(t, initial.TaskID, reused.TaskID)
	require.Equal(t, "failed", reused.Status)
	require.True(t, reused.SnapshotExpired)
	observed, err := f.svc.IntelligenceTask(f.ctx, 91, initial.TaskID)
	require.NoError(t, err)
	require.Equal(t, "failed", observed.Status)
	// A native terminal snapshot remains authoritative if the period's final
	// publication was lost before releasing the route.
	terminal := task.copy()
	terminal.Status, terminal.Reason = "cancelled", "cancelled"
	raw, err := json.Marshal(terminal)
	require.NoError(t, err)
	require.NoError(t, f.svc.store.client.Set(f.ctx, intelligenceTaskKeyName(initial.TaskID), raw, time.Minute).Err())
	require.NoError(t, f.svc.store.client.Eval(f.ctx, `local r=cjson.decode(redis.call('GET',KEYS[1])); r.status='running'; redis.call('SET',KEYS[1],cjson.encode(r),'KEEPTTL'); return 1`, []string{intelligenceLinkedPeriodKey(91, "stable-group")}).Err())
	period, err = f.svc.store.intelligenceLinkedPeriod(f.ctx, 91, "stable-group")
	require.NoError(t, err)
	require.Equal(t, "cancelled", period.Status)
	require.True(t, initial.NextAllowedAt.Equal(period.NextAllowedAt))
	f.mu.Lock()
	require.Empty(t, f.calls)
	f.mu.Unlock()
}

func TestIntelligenceLinkedConditionEarlyExitReleasesOwnedTrigger(t *testing.T) {
	f := newIntelligenceLimitFixture(t)
	cfg := linkedLimitConfig(t, f)
	key := intelligenceLMPrefix + "condition:trigger:missing-account"
	for _, owner := range []string{"owner", "replacement"} {
		require.NoError(t, f.svc.store.client.Set(f.ctx, key, owner, time.Minute).Err())
		f.svc.runCondition(f.ctx, 999, cfg, &intelligenceConditionRun{RequestModel: intelligenceLimitModels[1], TriggerKey: key, TriggerOwner: "owner"})
		exists := f.svc.store.client.Exists(f.ctx, key).Val()
		require.Equal(t, map[string]int64{"owner": 0, "replacement": 1}[owner], exists)
	}
}
