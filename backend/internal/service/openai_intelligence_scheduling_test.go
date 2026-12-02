package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

func intelligenceSchedulingAccount(id int64) *Account {
	return &Account{ID: id, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Credentials: map[string]any{"access_token": "token", "model_mapping": map[string]any{"*": "gpt-5.5", "gpt-5.4": "gpt-5.5", "gpt-5.6-sol": "gpt-5.5"}, "compact_model_mapping": map[string]any{"gpt-5.4": "gpt-5.4", "gpt-5.6-sol": "gpt-5.4"}}}
}

type intelligenceMemoryAccounts struct {
	AccountRepository
	mu    sync.Mutex
	rows  map[int64]*Account
	lists int
}

func (r *intelligenceMemoryAccounts) GetByID(_ context.Context, id int64) (*Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a := r.rows[id]
	if a == nil {
		return nil, fmt.Errorf("missing account")
	}
	copy := *a
	return &copy, nil
}
func (r *intelligenceMemoryAccounts) GetByIDs(ctx context.Context, ids []int64) ([]*Account, error) {
	out := make([]*Account, 0, len(ids))
	for _, id := range ids {
		a, err := r.GetByID(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}
func (r *intelligenceMemoryAccounts) ListActive(_ context.Context) ([]Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lists++
	out := make([]Account, 0, len(r.rows))
	for _, a := range r.rows {
		out = append(out, *a)
	}
	return out, nil
}
func (r *intelligenceMemoryAccounts) set(a *Account) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rows[a.ID] = a
}

type intelligenceSettingsRepository struct{ *modelRouterBlockRepo }

func (r *intelligenceSettingsRepository) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	values := make(map[string]string)
	for _, key := range keys {
		if value, ok := r.values[key]; ok {
			values[key] = value
		}
	}
	return values, nil
}
func intelligenceTestSettings(t *testing.T, store *IntelligenceStore, cfg OpenAIIntelligenceDetectionConfig) (*SettingService, *modelRouterBlockRepo) {
	t.Helper()
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	repo := &modelRouterBlockRepo{values: map[string]string{SettingKeyOpenAIIntelligenceDetection: string(raw), intelligenceEngineSettingsKey(cfg.engine()): string(raw)}}
	settings := NewSettingService(&intelligenceSettingsRepository{repo}, nil)
	settings.SetIntelligenceStore(store)
	return settings, repo
}
func intelligenceSaveTestConfig(t *testing.T, repo *modelRouterBlockRepo, cfg OpenAIIntelligenceDetectionConfig) {
	t.Helper()
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	repo.values[SettingKeyOpenAIIntelligenceDetection] = string(raw)
	repo.values[intelligenceEngineSettingsKey(cfg.engine())] = string(raw)
}
func intelligenceConfiguredStore(t *testing.T) *IntelligenceStore {
	t.Helper()
	store, _ := intelligenceTestStore(t)
	store.initLMDetector(t.TempDir())
	settings := &SettingService{intelligenceStore: store}
	archive := lmTestZIP(t, "2026-11-17T19:37:59Z", true)
	_, err := settings.UpdateLMDetectorBank(context.Background(), bytes.NewReader(archive), int64(len(archive)))
	require.NoError(t, err)
	return store
}
func intelligenceAliasConfig(t *testing.T, store *IntelligenceStore) OpenAIIntelligenceDetectionConfig {
	t.Helper()
	return OpenAIIntelligenceDetectionConfig{Engine: IntelligenceEngineLMDetector, Enabled: true, GlobalDefaultEnabled: true, Revision: "epoch", IntervalMinutes: 20, HistoryCount: 5, DegradedModelRules: []OpenAIIntelligenceDegradedModelRule{{RequestModels: []string{"gpt-5.4"}, TargetModels: []string{}}}, Rules: []OpenAIIntelligenceDetectionRule{{Model: "gpt-5.4", Mode: IntelligenceModeEnable}}, ModelMappings: []OpenAIIntelligenceModelMapping{{Model: "gpt-5.4", ExpectedModelID: "synthetic-b"}}}
}
func intelligenceSupportedTarget(t *testing.T, settings *SettingService, a *Account, cfg OpenAIIntelligenceDetectionConfig) IntelligenceAccountTarget {
	t.Helper()
	ctx := context.WithValue(context.Background(), intelligenceSourceKey{}, "background")
	for _, target := range ResolveIntelligenceAccountTargets(ctx, settings, a, cfg) {
		if !target.RequireCompact && target.UnsupportedReason == "" {
			return target
		}
	}
	t.Fatal("no supported target")
	return IntelligenceAccountTarget{}
}

func TestIntelligenceAPIKeyEligibilityAndTargets(t *testing.T) {
	ctx := context.Background()
	store := intelligenceConfiguredStore(t)
	cfg := intelligenceAliasConfig(t, store)
	settings, repo := intelligenceTestSettings(t, store, cfg)
	account := &Account{ID: 42, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "test-key", "base_url": "https://example.invalid"}}
	for _, platform := range []string{PlatformOpenAI, PlatformAnthropic} {
		account.Platform = platform
		applicable := true
		account.Credentials["model_mapping"] = map[string]any{cfg.Rules[0].Model: cfg.Rules[0].Model}
		status := BuildIntelligenceStatuses(ctx, settings, store, []*Account{account})[account.ID]
		require.Equal(t, applicable, status.Applicable)
		require.Equal(t, applicable, status.Enabled)
		automatic := ResolveIntelligenceAccountTargets(ctx, settings, account, cfg)
		manual := resolveIntelligenceAccountTargets(ctx, settings, account, cfg, true)
		if applicable {
			expectedTargets := 1
			if platform == PlatformOpenAI {
				expectedTargets = 2
			}
			require.Len(t, automatic, expectedTargets)
			require.Len(t, manual, len(automatic))
			for i := range automatic {
				require.Equal(t, automatic[i].Target, manual[i].Target)
				require.Equal(t, automatic[i].Rule, manual[i].Rule)
			}
			require.Empty(t, automatic[0].UnsupportedReason)
		} else {
			require.Empty(t, automatic)
			require.Empty(t, manual)
			require.Empty(t, status.Models)
		}
	}
	account.Platform = PlatformOpenAI
	cfg.Rules[0].Mode = IntelligenceModeDisabled
	require.Empty(t, ResolveIntelligenceAccountTargets(ctx, settings, account, cfg))
	require.NotEmpty(t, resolveIntelligenceAccountTargets(ctx, settings, account, cfg, true))
	cfg.Enabled = false
	intelligenceSaveTestConfig(t, repo, cfg)
	require.Empty(t, resolveIntelligenceAccountTargets(ctx, settings, account, cfg, true))
	status := BuildIntelligenceStatuses(ctx, settings, store, []*Account{account})[account.ID]
	require.True(t, status.Applicable)
	require.False(t, status.Enabled)
}

func TestIntelligenceOAuthIdentityPreservesNamespace(t *testing.T) {
	account := intelligenceSchedulingAccount(1)
	raw, err := json.Marshal(struct {
		Platform, Type, Protocol string
		Credentials              map[string]any
		ParentID, ProxyID        *int64
		Proxy                    *Proxy
		Pool                     any
	}{account.Platform, account.Type, account.UpstreamProtocol, account.Credentials, account.ParentAccountID, account.ProxyID, account.Proxy, account.Extra[AccountProxyPoolConfigExtraKey]})
	require.NoError(t, err)
	require.Equal(t, intelligenceHash(raw), intelligenceAccountIdentity(account))
}

func TestIntelligenceRequestModelCapabilities(t *testing.T) {
	ctx := context.Background()
	store := intelligenceConfiguredStore(t)
	for _, tt := range []struct {
		name, plan, free, paid, request, upstream string
		mapping                                   map[string]any
		passthrough, supported                    bool
	}{
		{name: "free excludes astra", plan: "free", free: `["gpt-5.4"]`, request: "astra"},
		{name: "free includes astra", plan: "free", free: `["astra"]`, request: "astra", supported: true},
		{name: "paid catalog", plan: "plus", free: `["gpt-5.4"]`, paid: `["astra"]`, request: "astra", supported: true},
		{name: "unknown plan uses paid", paid: `["astra"]`, request: "astra", supported: true},
		{name: "default catalog", plan: "free", request: "gpt-5.6-luna", supported: true},
		{name: "invalid catalog fallback", plan: "free", free: `invalid`, request: "gpt-5.6-luna", supported: true},
		{name: "default excludes gpt-5.4", plan: "free", request: "gpt-5.4"},
		{name: "invalid catalog fallback excludes gpt-5.4", plan: "free", free: `invalid`, request: "gpt-5.4"},
		{name: "default excludes custom model", plan: "free", request: "custom-unlisted-model"},
		{name: "exact request alias", request: "alias", mapping: map[string]any{"alias": "wire"}, upstream: "wire", supported: true},
		{name: "upstream is not request", request: "wire", mapping: map[string]any{"alias": "wire"}},
		{name: "longest wildcard", request: "alias-special-v1", mapping: map[string]any{"alias-*": "wire", "alias-special-*": "special-wire"}, upstream: "special-wire", supported: true},
		{name: "exact before wildcard", request: "alias-special", mapping: map[string]any{"alias-*": "wire", "alias-special": "exact-wire"}, upstream: "exact-wire", supported: true},
		{name: "nonterminal wildcard", request: "alias-special", mapping: map[string]any{"alias*special": "wire"}},
		{name: "explicit overrides catalog", plan: "free", free: `["astra"]`, request: "astra", mapping: map[string]any{"alias": "astra"}},
		{name: "passthrough respects list", request: "astra", mapping: map[string]any{"alias": "wire"}, passthrough: true},
		{name: "passthrough listed alias", request: "alias", mapping: map[string]any{"alias": "wire"}, passthrough: true, supported: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := intelligenceAliasConfig(t, store)
			cfg.Rules[0].Model = tt.request
			settings, repo := intelligenceTestSettings(t, store, cfg)
			repo.values[SettingKeyOpenAIFreeModelIDs] = tt.free
			repo.values[SettingKeyOpenAIPaidModelIDs] = tt.paid
			if tt.plan == "free" && (tt.free == "" || tt.free == "invalid") {
				catalog, err := settings.GetOpenAIModelListSettings(ctx)
				require.NoError(t, err)
				require.Equal(t, defaultOpenAIModelListSettings(), catalog)
			}
			account := intelligenceSchedulingAccount(91)
			account.Credentials = map[string]any{"access_token": "token", "plan_type": tt.plan, "openai_passthrough": tt.passthrough}
			if tt.mapping != nil {
				account.Credentials["model_mapping"] = tt.mapping
			}
			for _, includeDisabled := range []bool{false, true} {
				targets := resolveIntelligenceAccountTargets(ctx, settings, account, cfg, includeDisabled)
				require.Len(t, targets, 2)
				for _, target := range targets {
					if !tt.supported {
						require.Equal(t, "unsupported_model", target.UnsupportedReason)
					} else if !target.RequireCompact {
						require.Empty(t, target.UnsupportedReason)
						if tt.upstream != "" {
							require.Equal(t, tt.upstream, target.Target.Model)
						}
					}
				}
			}
			status := BuildIntelligenceStatuses(ctx, settings, store, []*Account{account})[account.ID]
			require.Equal(t, tt.supported, intelligenceSupportsModel(status.SupportedModels, tt.request))
		})
	}
}

func TestIntelligenceConfiguredModelsProjectWithoutEvidence(t *testing.T) {
	ctx := context.Background()
	store := intelligenceConfiguredStore(t)
	account := intelligenceSchedulingAccount(15719)
	account.Credentials["model_mapping"] = map[string]any{"gpt-5.4": "gpt-5.4"}
	account.Extra = map[string]any{IntelligenceDetectionConfigExtraKey: map[string]any{
		"mode": "enabled", "activation_revision": "account-1",
		"rules": []any{map[string]any{"model": "gpt-5.4", "mode": "observe"}, map[string]any{"model": "gpt-5.6-sol", "mode": "observe"}},
	}}
	cfg := intelligenceAliasConfig(t, store)
	cfg.Rules = []OpenAIIntelligenceDetectionRule{{Model: "unrelated-global", Mode: IntelligenceModeEnable}}
	settings, _ := intelligenceTestSettings(t, store, cfg)
	status := BuildIntelligenceStatuses(ctx, settings, store, []*Account{account})[account.ID]
	models := make(map[string]IntelligenceModel)
	for _, model := range status.Models {
		if !model.RequireCompact {
			models[model.RequestModel] = model
		}
	}
	require.Len(t, models, 2)
	require.Contains(t, models, "gpt-5.4")
	require.Contains(t, models, "gpt-5.6-sol")
	require.Equal(t, "unsupported_model", models["gpt-5.6-sol"].PausedReason)
	for _, model := range models {
		require.Equal(t, "observe", model.Mode)
		require.Empty(t, model.LMHistory)
		require.False(t, model.Blocked)
		require.False(t, model.Running)
	}
	for _, target := range ResolveIntelligenceAccountTargets(ctx, settings, account, cfg) {
		require.NotEqual(t, "unrelated-global", target.Rule.Model)
		if target.Rule.Model == "gpt-5.6-sol" {
			require.Equal(t, "unsupported_model", target.UnsupportedReason)
		}
	}
	account.Extra[IntelligenceDetectionConfigExtraKey].(map[string]any)["mode"] = "disabled"
	require.Empty(t, ResolveIntelligenceAccountTargets(ctx, settings, account, cfg))
	status = BuildIntelligenceStatuses(ctx, settings, store, []*Account{account})[account.ID]
	require.False(t, status.Enabled)
	require.Len(t, status.Models, 4)
	// Route support takes precedence over the account's automatic detection switch.
	type route struct {
		request string
		compact bool
	}
	reasons := make(map[route]string, len(status.Models))
	for _, model := range status.Models {
		reasons[route{model.RequestModel, model.RequireCompact}] = model.PausedReason
	}
	require.Equal(t, map[route]string{
		{"gpt-5.4", false}:     "account_disabled",
		{"gpt-5.4", true}:      "compact_unsupported",
		{"gpt-5.6-sol", false}: "unsupported_model",
		{"gpt-5.6-sol", true}:  "unsupported_model",
	}, reasons)
}

func TestIntelligenceSchedulingExactExpectedAndCompactNamespace(t *testing.T) {
	store := intelligenceConfiguredStore(t)
	a := intelligenceSchedulingAccount(11)
	cfg := intelligenceAliasConfig(t, store)
	settings, _ := intelligenceTestSettings(t, store, cfg)
	targets := ResolveIntelligenceAccountTargets(context.Background(), settings, a, cfg)
	require.Len(t, targets, 2)
	require.NotEqual(t, IntelligenceResultKey(targets[0].Target), IntelligenceResultKey(targets[1].Target))
	cfg.Rules[0].ExpectedModelID = ""
	target := ResolveIntelligenceAccountTargets(context.Background(), settings, a, cfg)
	for _, v := range target {
		require.Equal(t, v.RequireCompact, v.UnsupportedReason != "")
		require.Equal(t, cfg.ModelMappings[0].ExpectedModelID, v.Rule.ExpectedModelID)
	}
	snapshot, err := store.lmSnapshot(context.Background())
	require.NoError(t, err)
	model := snapshot.Metadata().Models[0].ID
	a.Credentials = map[string]any{"model_mapping": map[string]any{model: "wire-model"}}
	cfg.Rules[0].Model = model
	targets = ResolveIntelligenceAccountTargets(context.Background(), settings, a, cfg)
	require.NotEmpty(t, targets)
	require.Equal(t, model, targets[0].Rule.ExpectedModelID)
}
