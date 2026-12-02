//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"

	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravityide"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type intelligenceIDEMetadataTokens struct {
	ideGatewayTokens
	descriptor *antigravityide.ModelDescriptor
}

func (p *intelligenceIDEMetadataTokens) GetModelDescriptor(_ context.Context, _ *Account, model string) (*antigravityide.ModelDescriptor, error) {
	if p.descriptor != nil && p.descriptor.PhysicalModel == model {
		return p.descriptor, nil
	}
	return nil, nil
}

func TestIntelligenceAntigravityIDERoutesAndWire(t *testing.T) {
	const engine = IntelligenceEngineLMDetector
	for _, tc := range []struct {
		name, requested, physical, thinking string
		mapping                             any
		dynamic                             bool
	}{
		{name: "inherited-lowest", requested: "gemini-4-hydrogen", physical: "gemini-4-hydrogen-low", thinking: "LOW"},
		{name: "empty-mapping", requested: "gemini-4-hydrogen", mapping: map[string]any{}, physical: "gemini-4-hydrogen-low", thinking: "LOW"},
		{name: "self-mapping-lowest", requested: "gemini-4-hydrogen", mapping: map[string]any{"gemini-4-hydrogen": "gemini-4-hydrogen", "gemini-4-hydrogen-high": "gemini-4-hydrogen-high", "gemini-4-hydrogen-low": "gemini-4-hydrogen-low"}, physical: "gemini-4-hydrogen-low", thinking: "LOW"},
		{name: "explicit-suffix", requested: "gemini-4-hydrogen-high", physical: "gemini-4-hydrogen-high", thinking: "HIGH"},
		{name: "alias-once", requested: "public", mapping: map[string]any{"public": "gemini-4-hydrogen-high", "gemini-4-hydrogen-high": "gemini-4-neon-low"}, physical: "gemini-4-hydrogen-high", thinking: "HIGH"},
		{name: "bare-alias", requested: "gemini-4-hydrogen", mapping: map[string]any{"gemini-4-hydrogen": "gemini-4-hydrogen-high", "gemini-4-hydrogen-low": "gemini-4-hydrogen-low"}, physical: "gemini-4-hydrogen-high", thinking: "HIGH"},
		{name: "physical-normalization", requested: "public", mapping: map[string]any{"public": "gemini-3.8-flash", "gemini-3.8-flash": "gemini-4-hydrogen-low"}, physical: "gemini-3.8-flash-high", thinking: "HIGH"},
		{name: "wildcard-once", requested: "gemini-4-hydrogen", mapping: map[string]any{"gemini-4-*": "gemini-4-hydrogen-medium", "gemini-4-hydrogen-medium": "gemini-4-hydrogen-high"}, physical: "gemini-4-hydrogen-medium", thinking: "MEDIUM"},
		{name: "neon-physical-route", requested: "gemini-4-neon", physical: "gemini-4-neon-low"},
		{name: "neon-dynamic-thinking", requested: "gemini-4-neon", physical: "gemini-4-neon-low", thinking: "LOW", dynamic: true},
	} {
		t.Run(engine+"/"+tc.name, func(t *testing.T) {
			svc, _, old := lmTestFixture(t)
			ctx := context.Background()
			archive := lmTestZIP(t, "2026-11-17T19:37:59Z", true, tc.requested, "synthetic-b")
			_, err := svc.settings.UpdateLMDetectorBank(ctx, bytes.NewReader(archive), int64(len(archive)))
			require.NoError(t, err)
			cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
			require.NoError(t, err)
			cfg.Rules = []OpenAIIntelligenceDetectionRule{{Model: tc.requested, Mode: IntelligenceModeObserve}}
			cfg.ModelMappings = nil
			repo := svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo
			repo.values[SettingKeyAntigravityModelIDs] = `["gemini-4-hydrogen-low","gemini-4-hydrogen-high","gemini-4-neon-low","gemini-4-neon-high"]`
			intelligenceSaveTestConfig(t, repo, cfg)
			account, err := svc.accounts.GetByID(ctx, old.Account.ID)
			require.NoError(t, err)
			account.Platform, account.Type = PlatformAntigravity, AccountTypeOAuth
			account.Credentials = map[string]any{"access_token": "mock-token", "project_id": "mock-project", "model_mapping": tc.mapping}
			account.Extra = map[string]any{AntigravityRequestModeExtraKey: "ide"}
			before, err := json.Marshal(account)
			require.NoError(t, err)
			svc.accounts.(*intelligenceMemoryAccounts).set(account)
			svc.tests.cfg, svc.tests.settingService, svc.tests.accountRepo = &config.Config{}, svc.settings, svc.accounts
			targets, err := resolveIntelligenceAccountTargetsWithError(ctx, svc.settings, account, cfg, true, false)
			require.NoError(t, err)
			require.Len(t, targets, 1)
			require.Empty(t, targets[0].UnsupportedReason)
			require.Equal(t, tc.physical, targets[0].Target.Model)
			status := BuildIntelligenceStatuses(ctx, svc.settings, svc.store, []*Account{account})[account.ID]
			require.True(t, intelligenceSupportsModel(status.SupportedModels, tc.requested))
			requests := 0
			upstream := &ideGatewayUpstream{do: func(req *http.Request, _ string, id int64, _ int) (*http.Response, error) {
				requests++
				require.Equal(t, account.ID, id)
				wire, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				require.Equal(t, tc.physical, gjson.GetBytes(wire, "model").String())
				require.Equal(t, tc.thinking, gjson.GetBytes(wire, "request.generationConfig.thinkingConfig.thinkingLevel").String())
				require.EqualValues(t, intelligenceTextMaxTokens, gjson.GetBytes(wire, "request.generationConfig.maxOutputTokens").Int())
				audit, ok := req.Context().Value(accountTestModelAuditKey{}).(*accountTestModelAudit)
				require.True(t, ok)
				audit.mu.Lock()
				sent, requested := audit.sent, audit.requested
				audit.mu.Unlock()
				require.Equal(t, tc.physical, sent)
				require.Equal(t, tc.requested, requested)
				chunk, err := json.Marshal(map[string]any{"response": map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"parts": []any{map[string]any{"text": intelligenceRoundText()}}}, "finishReason": "STOP"}}}})
				require.NoError(t, err)
				return newJSONResponse(200, string(chunk)), nil
			}}
			tokens := &intelligenceIDEMetadataTokens{}
			if tc.dynamic {
				tokens.descriptor = &antigravityide.ModelDescriptor{PhysicalModel: tc.physical, Family: "gemini", ThinkingCapable: true, ThinkingLevel: tc.thinking, MaxOutputTokens: 65536}
			}
			svc.tests.antigravityIDEGatewayService = NewAntigravityIDEGatewayService(tokens, upstream, svc.settings)
			var result IntelligenceManualResult
			require.NoError(t, svc.ManualTest(ctx, account.ID, tc.requested, func(event string, data any) error {
				if event == "result" {
					result = data.(IntelligenceManualResult)
				}
				return nil
			}))
			require.True(t, result.Saved, result.Reason)
			require.Equal(t, intelligenceSamples, requests)
			after, err := json.Marshal(account)
			require.NoError(t, err)
			require.JSONEq(t, string(before), string(after))
			require.Nil(t, account.antigravityResolvedModelMapping)
		})
	}
}

func TestIntelligenceAntigravityIDERejectsUnsupportedCatalogModels(t *testing.T) {
	const engine = IntelligenceEngineLMDetector
	for _, tc := range []struct {
		name, requested, catalog string
		mapping                  any
		invalid                  bool
	}{
		{name: "missing", requested: "gemini-4-hydrogen", catalog: `["gemini-4-neon-low"]`},
		{name: "cleared", requested: "gemini-4-hydrogen", catalog: `[]`},
		{name: "media", requested: "gemini-3.1-flash-image", catalog: `["gemini-3.1-flash-image"]`},
		{name: "explicit-denied", requested: "gemini-4-hydrogen", catalog: `["gemini-4-hydrogen-low"]`, mapping: map[string]any{"public": "gemini-4-hydrogen-low"}},
		{name: "invalid-mapping", requested: "public", catalog: `["gemini-4-hydrogen-low"]`, mapping: map[string]any{"public": 2}, invalid: true},
	} {
		t.Run(engine+"/"+tc.name, func(t *testing.T) {
			svc, _, old := lmTestFixture(t)
			cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(t.Context())
			require.NoError(t, err)
			cfg.Rules = []OpenAIIntelligenceDetectionRule{{Model: tc.requested, Mode: IntelligenceModeObserve}}
			cfg.ModelMappings = nil
			repo := svc.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo
			repo.values[SettingKeyAntigravityModelIDs] = tc.catalog
			intelligenceSaveTestConfig(t, repo, cfg)
			account := ideGatewayAccount(old.Account.ID)
			account.Credentials["model_mapping"] = tc.mapping
			targets, err := resolveIntelligenceAccountTargetsWithError(t.Context(), svc.settings, account, cfg, true, false)
			if tc.invalid {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Len(t, targets, 1)
			require.Equal(t, "unsupported_model", targets[0].UnsupportedReason)
		})
	}
}

func TestAntigravityIDEResolvedDetectionRouteBinding(t *testing.T) {
	account := ideGatewayAccount(1)
	account.Credentials["model_mapping"] = map[string]any{"public": "gemini-4-hydrogen-low"}
	route := resolveIntelligenceAntigravityRoute(account, "public")
	model, err := resolveAntigravityIDECallModel(account, "public", &route)
	require.NoError(t, err)
	require.Equal(t, "gemini-4-hydrogen-low", model)
	copy := *account
	for _, tc := range []struct {
		account   *Account
		requested string
	}{{&copy, "public"}, {ideGatewayAccount(2), "public"}, {account, "other"}} {
		_, err := resolveAntigravityIDECallModel(tc.account, tc.requested, &route)
		require.ErrorContains(t, err, "invalid resolved IDE detection route")
	}
	var options AccountTestOptions
	require.NoError(t, json.Unmarshal([]byte(`{"antigravityIDERoute":{"logicalModel":"gemini-4-hydrogen-high"},"resolvedRoute":{}}`), &options))
	require.Nil(t, options.antigravityIDERoute)
	account.Credentials["model_mapping"] = map[string]any{"other": "gemini-4-hydrogen-high"}
	_, err = resolveAntigravityIDECallModel(account, "public", nil)
	require.ErrorContains(t, err, "not enabled")
}

func TestAntigravityIDEImageProtocolBoundary(t *testing.T) {
	const model = "gemini-3.1-flash-image"
	settings, _ := discoverySettingsForTest(t, model)
	account := ideGatewayAccount(1)
	items, err := AccountDiscoveryModelDescriptors(t.Context(), settings, account)
	require.NoError(t, err)
	require.Equal(t, []string{model}, accountAvailableModelDescriptorIDs(items))
	ids, err := AntigravityDiscoveryModelIDs(t.Context(), settings, account, PlatformGemini)
	require.NoError(t, err)
	require.Empty(t, ids)
	requests := 0
	upstream := &ideGatewayUpstream{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
		requests++
		wire, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		require.Equal(t, model, gjson.GetBytes(wire, "model").String())
		return newJSONResponse(200, `{"response":{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":"aGVsbG8="}}]},"finishReason":"STOP"}]}}`), nil
	}}
	gateway := NewAntigravityIDEGatewayService(&ideGatewayTokens{}, upstream, settings)
	w := httptest.NewRecorder()
	_, err = gateway.ForwardGemini(t.Context(), ideGatewayContext(w), account, model, "generateContent", false, []byte(`{"contents":[{"parts":[{"text":"draw"}]}]}`), false)
	require.Error(t, err)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Zero(t, requests)
	w = httptest.NewRecorder()
	result, err := gateway.ForwardAsResponses(t.Context(), ideGatewayContext(w), account, []byte(`{"model":"gemini-3.1-flash-image","input":"draw"}`), nil)
	require.NoError(t, err)
	require.Equal(t, 1, requests)
	require.Equal(t, 1, result.ImageCount)
}

func TestAntigravityIDEOrdinaryForwardIndependentOfCatalogSettings(t *testing.T) {
	repo := newKiroTestSettingRepo()
	repo.getMultipleErr = errors.New("catalog unavailable")
	settings := newKiroTestSettingService(repo)
	account := ideGatewayAccount(1)
	requests := 0
	upstream := &ideGatewayUpstream{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
		requests++
		wire, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		require.Equal(t, "unknown-future-model", gjson.GetBytes(wire, "model").String())
		return newJSONResponse(200, `{"response":{"candidates":[{"content":{"parts":[{"text":"OK"}]},"finishReason":"STOP"}]}}`), nil
	}}
	gateway := NewAntigravityIDEGatewayService(&ideGatewayTokens{}, upstream, settings)
	w := httptest.NewRecorder()
	_, err := gateway.Forward(t.Context(), ideGatewayContext(w), account, []byte(`{"model":"unknown-future-model","max_tokens":256,"messages":[{"role":"user","content":"hello"}]}`), false)
	require.NoError(t, err)
	require.Equal(t, 1, requests)
	require.Zero(t, repo.getMultipleCalls.Load())
	_, err = AccountDiscoveryModelDescriptors(t.Context(), settings, account)
	require.ErrorContains(t, err, "catalog unavailable")
	account.Credentials["model_mapping"] = map[string]any{"public": "gemini-4-hydrogen-low"}
	w = httptest.NewRecorder()
	_, err = gateway.Forward(t.Context(), ideGatewayContext(w), account, []byte(`{"model":"unknown-future-model","messages":[{"role":"user","content":"hello"}]}`), false)
	require.Error(t, err)
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Equal(t, 1, requests)
}
