package service

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func intelligencePolicyTestExtra(mode, revision string) map[string]any {
	return map[string]any{IntelligenceDetectionConfigExtraKey: map[string]any{"mode": mode, "activation_revision": revision}}
}

func TestIntelligenceAccountRulesPatchLifecycle(t *testing.T) {
	account := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	apply := func(patch map[string]any) {
		t.Helper()
		extra, err := normalizeIntelligenceAccountPolicyExtra(account, patch, patch)
		require.NoError(t, err)
		account.Extra = extra
	}
	wrap := func(config any) map[string]any { return map[string]any{IntelligenceDetectionConfigExtraKey: config} }
	rules := []any{map[string]any{"model": " private-model ", "mode": "disabled"}}
	apply(wrap(map[string]any{"mode": "enabled", "rules": rules}))
	first := IntelligenceAccountActivationRevision(account)
	resolved, override, err := intelligenceAccountRules(account)
	require.NoError(t, err)
	require.True(t, override)
	require.Equal(t, "private-model", resolved[0].Model)
	apply(wrap(map[string]any{"mode": "enabled"}))
	require.Equal(t, first, IntelligenceAccountActivationRevision(account))
	apply(wrap(map[string]any{"rules": rules}))
	require.Equal(t, first, IntelligenceAccountActivationRevision(account))
	apply(map[string]any{"other": true})
	require.Equal(t, first, IntelligenceAccountActivationRevision(account))
	apply(wrap(map[string]any{"rules": nil}))
	require.NotEqual(t, first, IntelligenceAccountActivationRevision(account))
	mode, _ := IntelligenceAccountMode(account)
	require.Equal(t, "enabled", mode)
	_, override, err = intelligenceAccountRules(account)
	require.NoError(t, err)
	require.False(t, override)
	apply(wrap(map[string]any{"rules": rules}))
	apply(wrap(nil))
	mode, _ = IntelligenceAccountMode(account)
	require.Equal(t, "inherit", mode)
	_, override, err = intelligenceAccountRules(account)
	require.NoError(t, err)
	require.False(t, override)
	for _, rules := range []any{[]any{}, []any{map[string]any{"model": "x"}, map[string]any{"model": " x "}}, []any{map[string]any{"model": "x", "mode": "enabled"}}, []any{map[string]any{"model": "x", "question": "legacy"}}, true} {
		patch := wrap(map[string]any{"rules": rules})
		_, err := normalizeIntelligenceAccountPolicyExtra(account, patch, patch)
		require.Error(t, err)
	}
}

func TestIntelligenceOverridePolicyIdentityAndDisabledResolution(t *testing.T) {
	ctx := context.Background()
	account := &Account{ID: 4, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: map[string]any{IntelligenceDetectionConfigExtraKey: map[string]any{"mode": "enabled", "rules": []any{map[string]any{"model": "private-model", "mode": "disabled"}}}}}
	cfg := OpenAIIntelligenceDetectionConfig{Enabled: true, Revision: "legacy", Rules: []OpenAIIntelligenceDetectionRule{{Model: "global-model"}}}
	// Policy/epoch resolution is independent of loading a runtime bank. Use
	// the pure policy layer here, retaining the disabled/identity assertions.
	resolvePolicy := func(includeDisabled bool) []IntelligenceAccountTarget {
		targets, err := resolveIntelligenceRoutes(ctx, nil, account, cfg, includeDisabled, false, intelligenceTargetReference{resolve: func(rule OpenAIIntelligenceDetectionRule, _ OpenAIIntelligenceDetectionConfig) OpenAIIntelligenceDetectionRule {
			return rule
		}})
		require.NoError(t, err)
		return targets
	}
	require.Empty(t, resolvePolicy(false))
	all := resolvePolicy(true)
	require.NotEmpty(t, all)
	require.Equal(t, "private-model", all[0].Rule.Model)
	require.False(t, all[0].Enforce)
	initial := all[0].Target
	cfg.PolicyActivationRevision = cfg.Revision
	cfg.Revision = "different-global-models"
	require.Equal(t, initial, resolvePolicy(true)[0].Target)
	cfg.PolicyActivationRevision = "reactivated"
	require.NotEqual(t, initial, resolvePolicy(true)[0].Target)
	// Execution/cooldown resolution must explicitly fail without a verified
	// snapshot, rather than fabricating a target with an empty bank identity.
	targets, err := resolveIntelligenceAccountTargetsWithError(ctx, nil, account, cfg, true, false)
	require.ErrorIs(t, err, ErrLMDetectorBankUnavailable)
	require.Empty(t, targets)
	cfg.Enabled = false
	require.Empty(t, resolvePolicy(true))
}

func TestIntelligencePolicyEpochNormalizesLegacyVersion(t *testing.T) {
	ctx := context.Background()
	cfg := DefaultOpenAIIntelligenceDetectionConfig()
	cfg.Revision = "legacy-stable"
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	repo := &modelRouterBlockRepo{values: map[string]string{SettingKeyOpenAIIntelligenceDetection: string(raw)}}
	svc := NewSettingService(repo, nil)
	for i := 0; i < 2; i++ {
		read, err := svc.GetOpenAIIntelligenceDetectionConfig(ctx)
		require.NoError(t, err)
		require.Equal(t, "legacy-stable", read.effectivePolicyRevision())
	}
	cfg.Rules = []OpenAIIntelligenceDetectionRule{{Model: "new-global-model"}}
	saved, err := svc.prepareIntelligenceConfig(ctx, cfg)
	require.NoError(t, err)
	require.Equal(t, "legacy-stable", saved.PolicyActivationRevision)
	require.NotEqual(t, cfg.Revision, saved.Revision)
	raw, err = json.Marshal(saved)
	require.NoError(t, err)
	repo.values[SettingKeyOpenAIIntelligenceDetection] = string(raw)
	saved.GlobalDefaultEnabled = true
	next, err := svc.prepareIntelligenceConfig(ctx, saved)
	require.NoError(t, err)
	require.NotEqual(t, saved.PolicyActivationRevision, next.PolicyActivationRevision)
}

func TestIntelligencePortableExtraPreservesRules(t *testing.T) {
	extra := intelligencePolicyTestExtra("enabled", "source")
	extra[IntelligenceDetectionConfigExtraKey].(map[string]any)["rules"] = []any{map[string]any{"model": "private-model", "mode": "enable"}}
	portable := PortableIntelligenceAccountExtra(extra)
	require.NotContains(t, portable[IntelligenceDetectionConfigExtraKey], "activation_revision")
	require.Contains(t, extra[IntelligenceDetectionConfigExtraKey], "activation_revision")
	first, err := normalizeIntelligenceAccountPolicyExtra(nil, portable, portable)
	require.NoError(t, err)
	second, err := normalizeIntelligenceAccountPolicyExtra(nil, portable, portable)
	require.NoError(t, err)
	require.NotEqual(t, IntelligenceAccountActivationRevision(&Account{Extra: first}), IntelligenceAccountActivationRevision(&Account{Extra: second}))
	rules, override, err := intelligenceAccountRules(&Account{Extra: second})
	require.NoError(t, err)
	require.True(t, override)
	require.Equal(t, "private-model", rules[0].Model)
}

func TestIntelligenceAccountPolicyEffectiveMatrix(t *testing.T) {
	parentID := int64(1)
	accounts := []struct {
		name     string
		account  *Account
		eligible bool
	}{
		{"oauth", &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth}, true},
		{"web", &Account{Platform: PlatformOpenAI, Type: AccountTypeWeb}, true},
		{"excel", &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, ParentAccountID: &parentID, UpstreamProtocol: UpstreamProtocolExcel}, true},
		{"spark", &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, ParentAccountID: &parentID, QuotaDimension: QuotaDimensionSpark}, true},
		{"apikey", &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}, true},
		{"other-platform-apikey", &Account{Platform: PlatformAnthropic, Type: AccountTypeAPIKey}, true},
		{"apikey-shadow", &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, ParentAccountID: &parentID, QuotaDimension: QuotaDimensionSpark}, true},
		{"other-platform", &Account{Platform: PlatformAnthropic, Type: AccountTypeOAuth}, true},
		{"nil", nil, false},
	}
	policies := []struct {
		name    string
		raw     any
		present bool
		mode    string
		valid   bool
	}{
		{"absent", nil, false, "inherit", true},
		{"null", nil, true, "inherit", true},
		{"inherit", map[string]any{"mode": "inherit"}, true, "inherit", true},
		{"enabled", map[string]any{"mode": "enabled"}, true, "enabled", true},
		{"disabled", map[string]any{"mode": "disabled"}, true, "disabled", true},
		{"unknown", map[string]any{"mode": "enable"}, true, "disabled", false},
		{"empty", map[string]any{}, true, "disabled", false},
		{"wrong-type", true, true, "disabled", false},
		{"wrong-mode-type", map[string]any{"mode": true}, true, "disabled", false},
		{"wrong-revision-type", map[string]any{"mode": "enabled", "activation_revision": true}, true, "disabled", false},
	}
	for _, item := range accounts {
		for _, policy := range policies {
			for _, master := range []bool{false, true} {
				for _, defaultEnabled := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s/%s/%t/%t", item.name, policy.name, master, defaultEnabled), func(t *testing.T) {
						var account *Account
						if item.account != nil {
							copy := *item.account
							account = &copy
							account.Extra = map[string]any{}
							if policy.present {
								account.Extra[IntelligenceDetectionConfigExtraKey] = policy.raw
							}
							mode, valid := IntelligenceAccountMode(account)
							require.Equal(t, policy.mode, mode)
							require.Equal(t, policy.valid, valid)
						}
						want := item.eligible && master && policy.valid && (policy.mode == "enabled" || policy.mode == "inherit" && defaultEnabled)
						require.Equal(t, want, EffectiveIntelligenceAccountEnabled(account, master, defaultEnabled))
					})
				}
			}
		}
	}
}

func TestIntelligenceAccountPolicyRevisionLifecycle(t *testing.T) {
	patch := map[string]any{IntelligenceDetectionConfigExtraKey: map[string]any{"mode": "enabled"}}
	extra, err := normalizeIntelligenceAccountPolicyExtra(nil, patch, patch)
	require.NoError(t, err)
	account := &Account{Extra: extra}
	first := IntelligenceAccountActivationRevision(account)
	_, err = uuid.Parse(first)
	require.NoError(t, err)
	require.NotContains(t, patch[IntelligenceDetectionConfigExtraKey], "activation_revision")
	for _, omitted := range []map[string]any{nil, {}, {"unrelated": true}} {
		next, err := normalizeIntelligenceAccountPolicyExtra(account, omitted, omitted)
		require.NoError(t, err)
		require.Equal(t, first, IntelligenceAccountActivationRevision(&Account{Extra: next}))
	}
	for _, mode := range []string{"enabled", "disabled", "inherit", "enabled"} {
		before := IntelligenceAccountActivationRevision(account)
		oldMode, _ := IntelligenceAccountMode(account)
		patch := intelligencePolicyTestExtra(mode, before) // Existing API clients echo the stored revision.
		next, err := normalizeIntelligenceAccountPolicyExtra(account, patch, patch)
		require.NoError(t, err)
		account.Extra = next
		if mode == oldMode {
			require.Equal(t, before, IntelligenceAccountActivationRevision(account))
		} else {
			require.NotEqual(t, before, IntelligenceAccountActivationRevision(account))
		}
	}
	null := map[string]any{IntelligenceDetectionConfigExtraKey: nil}
	next, err := normalizeIntelligenceAccountPolicyExtra(account, null, null)
	require.NoError(t, err)
	reset := &Account{Extra: next}
	mode, valid := IntelligenceAccountMode(reset)
	require.True(t, valid)
	require.Equal(t, "inherit", mode)
	require.NotEmpty(t, IntelligenceAccountActivationRevision(reset))
	require.NotEqual(t, IntelligenceAccountActivationRevision(account), IntelligenceAccountActivationRevision(reset))
	again, err := normalizeIntelligenceAccountPolicyExtra(reset, null, null)
	require.NoError(t, err)
	require.Equal(t, IntelligenceAccountActivationRevision(reset), IntelligenceAccountActivationRevision(&Account{Extra: again}))
}

func TestIntelligenceAccountPolicyRejectsInvalidWrites(t *testing.T) {
	for _, raw := range []any{true, "enabled", 1, []any{"enabled"}, map[string]any{}, map[string]any{"mode": nil}, map[string]any{"mode": "enable"}, map[string]any{"mode": " enabled "}, map[string]any{"mode": true}, map[string]any{"mode": "enabled", "unknown": true}, map[string]any{"mode": "enabled", "activation_revision": "forged"}, map[string]any{"mode": "enabled", "activation_revision": nil}} {
		patch := map[string]any{IntelligenceDetectionConfigExtraKey: raw}
		for _, previous := range []*Account{nil, {Extra: intelligencePolicyTestExtra("enabled", "existing")}} {
			_, err := normalizeIntelligenceAccountPolicyExtra(previous, patch, patch)
			require.Error(t, err, "%#v", raw)
		}
	}
}

func TestIntelligenceAccountPolicyImplicitAndMalformedRevisions(t *testing.T) {
	account := &Account{}
	patch := map[string]any{IntelligenceDetectionConfigExtraKey: map[string]any{"mode": "inherit"}}
	extra, err := normalizeIntelligenceAccountPolicyExtra(account, patch, patch)
	require.NoError(t, err)
	require.Empty(t, IntelligenceAccountActivationRevision(&Account{Extra: extra}), "unchanged implicit inherit does not rotate")
	account.Extra = map[string]any{IntelligenceDetectionConfigExtraKey: "corrupt"}
	omitted, err := normalizeIntelligenceAccountPolicyExtra(account, map[string]any{"other": true}, nil)
	require.NoError(t, err)
	require.Equal(t, "corrupt", omitted[IntelligenceDetectionConfigExtraKey])
	patch[IntelligenceDetectionConfigExtraKey] = map[string]any{"mode": "disabled"}
	extra, err = normalizeIntelligenceAccountPolicyExtra(account, patch, patch)
	require.NoError(t, err)
	require.NotEmpty(t, IntelligenceAccountActivationRevision(&Account{Extra: extra}))
	require.Empty(t, IntelligenceAccountActivationRevision(nil))
}
