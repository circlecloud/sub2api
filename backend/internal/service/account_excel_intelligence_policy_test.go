package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestExcelRuntimeIntelligenceRulesDoNotInheritParent(t *testing.T) {
	parent := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: intelligencePolicyTestExtra("enabled", "parent")}
	parent.Extra[IntelligenceDetectionConfigExtraKey].(map[string]any)["rules"] = []any{map[string]any{"model": "parent-model", "mode": "enable"}}
	shadow := &Account{ID: 2, ParentAccountID: &parent.ID, Platform: PlatformOpenAI, Type: AccountTypeOAuth, UpstreamProtocol: UpstreamProtocolExcel}
	cfg := OpenAIIntelligenceDetectionConfig{Rules: []OpenAIIntelligenceDetectionRule{{Model: "global-model"}}}
	runtime, err := ComposeExcelShadowRuntimeAccount(shadow, parent)
	require.NoError(t, err)
	require.Equal(t, "global-model", EffectiveIntelligenceConfig(runtime, cfg).Rules[0].Model)
	shadow.Extra = map[string]any{IntelligenceDetectionConfigExtraKey: map[string]any{"mode": "inherit", "rules": []any{map[string]any{"model": "shadow-model", "mode": "disabled"}}}}
	runtime, err = ComposeExcelShadowRuntimeAccount(shadow, parent)
	require.NoError(t, err)
	require.Equal(t, "shadow-model", EffectiveIntelligenceConfig(runtime, cfg).Rules[0].Model)
	require.Equal(t, "parent-model", EffectiveIntelligenceConfig(parent, cfg).Rules[0].Model)
}

func TestExcelRuntimeIntelligencePolicyRouteLocal(t *testing.T) {
	for _, parentMode := range []string{"enabled", "disabled", "inherit"} {
		for _, childMode := range []string{"missing", "null", "inherit", "enabled", "disabled", "invalid"} {
			t.Run(parentMode+"/"+childMode, func(t *testing.T) {
				parent := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: intelligencePolicyTestExtra(parentMode, "parent-revision")}
				parent.Extra["shared"] = "parent-shared"
				shadow := &Account{ID: 2, ParentAccountID: &parent.ID, Platform: PlatformOpenAI, Type: AccountTypeOAuth, UpstreamProtocol: UpstreamProtocolExcel, Extra: map[string]any{}}
				switch childMode {
				case "missing":
				case "null":
					shadow.Extra[IntelligenceDetectionConfigExtraKey] = nil
				case "invalid":
					shadow.Extra[IntelligenceDetectionConfigExtraKey] = "invalid"
				default:
					shadow.Extra = intelligencePolicyTestExtra(childMode, "child-revision")
				}
				out, err := ComposeExcelShadowRuntimeAccount(shadow, parent)
				require.NoError(t, err)
				require.Equal(t, "parent-shared", out.Extra["shared"])
				require.Equal(t, shadow.Extra[IntelligenceDetectionConfigExtraKey], out.Extra[IntelligenceDetectionConfigExtraKey])
				if childMode == "missing" {
					require.NotContains(t, out.Extra, IntelligenceDetectionConfigExtraKey)
				}
				require.Equal(t, IntelligenceAccountActivationRevision(shadow), IntelligenceAccountActivationRevision(out))
				require.NotEqual(t, "parent-revision", IntelligenceAccountActivationRevision(out))
				for _, defaultEnabled := range []bool{false, true} {
					require.Equal(t, EffectiveIntelligenceAccountEnabled(shadow, true, defaultEnabled), EffectiveIntelligenceAccountEnabled(out, true, defaultEnabled))
				}
				delete(out.Extra, IntelligenceDetectionConfigExtraKey)
				require.Equal(t, "parent-revision", IntelligenceAccountActivationRevision(parent))
				if childMode == "enabled" || childMode == "disabled" || childMode == "inherit" {
					require.Equal(t, "child-revision", IntelligenceAccountActivationRevision(shadow))
				}
			})
		}
	}
}
