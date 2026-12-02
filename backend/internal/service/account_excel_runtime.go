package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// ComposeExcelShadowRuntimeAccount builds a request-local projection. Never persist
// this result or insert it into the scheduler's source cache. Authentication is
// deliberately resolved separately through resolveCredentialAccount.
func ComposeExcelShadowRuntimeAccount(shadow, parent *Account) (*Account, error) {
	if shadow == nil || !shadow.IsBasispointsExcelShadow() {
		return shadow, nil
	}
	if parent == nil || parent.ID != *shadow.ParentAccountID || parent.IsShadow() || !parent.IsOpenAIOAuth() {
		return nil, fmt.Errorf("excel shadow %d requires its non-shadow OpenAI OAuth parent", shadow.ID)
	}
	shadow = IntelligenceAccountCanonicalView(shadow)
	parent = IntelligenceAccountCanonicalView(parent)
	// Scheduling state belongs to the route; the parent only supplies credentials
	// and the existing product metadata used below.
	out := *shadow
	out.excelParentPlanType = parent.GetOpenAIPlanType()
	out.excelParentResolved = true
	out.excelDefaultModelMapping = nil
	// Select only non-authentication configuration consumed by Account's scheduling,
	// error-policy and user-agent accessors. Parent tokens, account identity, headers
	// and model maps never enter this runtime-only allowlist. Excel uses its fixed
	// upstream URL, not credentials.base_url. Nested configuration is read-only.
	out.Credentials = make(map[string]any)
	for _, key := range []string{
		"user_agent",
		openAIEndpointCapabilitiesCredentialKey, accountSchedulingThresholdCredentialKey,
	} {
		if value, ok := parent.Credentials[key]; ok {
			out.Credentials[key] = value
		}
	}
	for _, key := range []string{"model_mapping", "compact_model_mapping", credKeyHeaderOverrideEnabled, credKeyHeaderOverrides, "temp_unschedulable_enabled", "temp_unschedulable_rules", excelFastBillingCredentialKey} {
		if value, ok := shadow.Credentials[key]; ok {
			out.Credentials[key] = value
		}
	}
	out.Extra = make(map[string]any, len(parent.Extra))
	for key, value := range parent.Extra {
		if key != AccountProxyPoolConfigExtraKey && key != IntelligenceDetectionLMDetectorConfigExtraKey {
			out.Extra[key] = value
		}
	}
	// Detection and image-size policies belong exclusively to this route.
	// Missing image-size policy means unrestricted, never inherited from the parent.
	for _, key := range []string{IntelligenceDetectionLMDetectorConfigExtraKey, AccountExtraOpenAIImageSizeTiers} {
		delete(out.Extra, key)
		if value, ok := shadow.Extra[key]; ok {
			out.Extra[key] = value
		}
	}
	// Model cooldowns are route-local, including intelligence and user rules.
	delete(out.Extra, modelRateLimitsKey)
	if localLimits, ok := shadow.Extra[modelRateLimitsKey].(map[string]any); ok {
		limits := make(map[string]any, len(localLimits))
		for key, value := range localLimits {
			limits[key] = value
		}
		out.Extra[modelRateLimitsKey] = limits
	}
	// Proxy selection, fallback provenance and pool settings are route-local.
	if cfg, configured := shadow.GetProxyPoolConfig(); configured {
		out.Extra[AccountProxyPoolConfigExtraKey] = map[string]any{
			"count": cfg.Count, "concurrency": cfg.Concurrency,
		}
	}
	// Capacity, priority, load and configured rate belong to the route. Only the
	// effective ledger rate follows the credential account for Excel billing.
	parentRate := parent.RateMultiplier
	out.excelBillingRateMultiplier = &parentRate
	// A copied cache may refer to either input's maps. Rebuild only on this projection.
	out.modelMappingCache, out.headerOverrideCache = nil, nil
	out.modelMappingCacheReady, out.headerOverrideCacheReady = false, false
	return &out, nil
}

// Explicit Excel provenance also covers status-only and authentication rules.
// Historical unmarked reasons retain their original shared/local classification.
func isExcelLocalTempUnschedReason(reason string) bool {
	var state TempUnschedState
	if json.Unmarshal([]byte(reason), &state) != nil || state.RuleIndex < 0 ||
		state.StatusCode < 400 || state.StatusCode >= 600 || state.TriggeredAtUnix <= 0 || state.UntilUnix <= state.TriggeredAtUnix {
		return false
	}
	if state.Source == excelLocalTempRuleSource {
		return true
	}
	return strings.TrimSpace(state.MatchedKeyword) != "" && !excelSharedHTTPFailure(state.StatusCode, []byte(state.ErrorMessage))
}

// Structured business errors never become credential failures because of their
// message text. Plain reasons are limited to markers written by auth/refresh code.
func isExcelCredentialTempUnschedReason(reason string) bool {
	if isExcelLocalTempUnschedReason(reason) {
		return false
	}
	var state TempUnschedState
	if json.Unmarshal([]byte(reason), &state) == nil {
		return state.StatusCode == http.StatusUnauthorized || state.StatusCode == http.StatusForbidden
	}
	reason = strings.TrimSpace(reason)
	for _, prefix := range []string{
		"Authentication failed (401):", "OAuth 401:", "OpenAI 403 temporary cooldown (",
		"openai oauth recovery queued:",
	} {
		if strings.HasPrefix(reason, prefix) {
			return true
		}
	}
	for _, marker := range []string{"token refresh retry exhausted", "openai_oauth_recovery"} {
		if reason == marker || strings.HasPrefix(reason, marker+":") {
			return true
		}
	}
	return false
}

func excelSharedHTTPFailure(status int, body []byte) bool {
	switch status {
	case http.StatusUnauthorized, http.StatusPaymentRequired, http.StatusTooManyRequests, 529:
		return true
	}
	if isOpenAIHTTPUpstreamAccessStateError(status, "", body) {
		return true
	}
	switch extractUpstreamErrorCode(body) {
	case "token_invalidated", "token_revoked", "invalid_api_key", "invalid_token":
		return true
	}
	return false
}

// resolveOpenAIExcelSchedulingAccount hydrates credential metadata without mutating
// the route object or its protocol/model/credential identity.
func (s *OpenAIGatewayService) resolveOpenAIExcelSchedulingAccount(ctx context.Context, account *Account) (*Account, error) {
	snapshot, _, err := s.resolveOpenAIExcelSchedulingAccountWithReason(ctx, account)
	return snapshot, err
}

// resolveOpenAIExcelSchedulingAccountWithReason validates the credential source;
// ordinary account filtering owns the shadow's scheduling state.
func (s *OpenAIGatewayService) resolveOpenAIExcelSchedulingAccountWithReason(ctx context.Context, account *Account) (*Account, string, error) {
	if account == nil || !account.IsBasispointsExcelShadow() {
		return account, "", nil
	}
	if s == nil || s.accountRepo == nil {
		return nil, openAIExcelParentUnresolvableReason, fmt.Errorf("Excel resource account repository is unavailable")
	}
	parent, err := resolveCredentialAccount(ctx, s.accountRepo, account)
	if err != nil {
		return nil, openAIExcelParentUnresolvableReason, err
	}
	if reason := excelShadowParentBlockReason(parent); reason != "" {
		return nil, reason, nil
	}
	snapshot, err := ComposeExcelShadowRuntimeAccount(account, parent)
	if err != nil {
		return nil, openAIExcelParentUnresolvableReason, err
	}
	return hydrateExcelModelDefaults(ctx, s.settingService, snapshot), "", nil
}

// The task marker is installed by both image ingress paths and image forwarding;
// a text request containing an image tool alone must retain shared text quota.
func isExcelImageQuotaRequest(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	task, _ := ctx.Value(excelImageAdmissionTaskKey{}).(*OpenAIImageTask)
	return task != nil
}
