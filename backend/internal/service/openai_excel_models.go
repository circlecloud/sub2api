package service

import (
	"context"
	"fmt"
	"strings"
)

// hydrateExcelModelDefaults snapshots settings without altering persisted model_mapping.
func hydrateExcelModelDefaults(ctx context.Context, settings *SettingService, account *Account) *Account {
	return withExcelModelDefaults(account, settings.GetOpenAIExcelSettings(ctx))
}

func withExcelModelDefaults(account *Account, settings OpenAIExcelSettings) *Account {
	if account == nil || !account.IsBasispointsExcelShadow() {
		return account
	}
	out := *account
	// A source account has no authoritative parent tier yet; fail closed until composed.
	out.excelDefaultModelMapping = make(map[string]string)
	if !account.excelParentResolved {
		return &out
	}
	models := settings.PaidModels
	if account.excelParentPlanType == "free" {
		models = settings.FreeModels
	}
	out.excelDefaultModelMapping = make(map[string]string, len(models))
	for _, model := range models {
		if model = strings.TrimSpace(model); model != "" {
			out.excelDefaultModelMapping[model] = model
		}
	}
	return &out
}

func excelEffectiveModelMapping(account *Account) map[string]string {
	if account == nil {
		return nil
	}
	switch raw := account.Credentials["model_mapping"].(type) {
	case nil:
		return account.excelDefaultModelMapping
	case map[string]any:
		if len(raw) == 0 {
			return account.excelDefaultModelMapping
		}
	case map[string]string:
		if len(raw) == 0 {
			return account.excelDefaultModelMapping
		}
	default:
		return nil
	}
	return account.GetModelMapping()
}

// resolveExcelUpstreamModel admits exact keys from the account override, or its
// request-local inherited defaults when the account has no configured mapping.
//
// The Codex alias chain is deliberately bypassed. Excel upstream model IDs are
// passed through verbatim, because alias normalization is built for Codex
// routing and would rewrite an operator-configured ID into a different model.
//
// Availability and pricing stay separate checks: this function never invents a
// price, and forwarding must still verify an exact configured billing price.
func resolveExcelUpstreamModel(account *Account, requestedModel string) (string, error) {
	model := strings.TrimSpace(requestedModel)
	if account == nil || !account.IsBasispointsExcelShadow() {
		return "", fmt.Errorf("Excel protocol requires an Excel shadow account")
	}
	mapping := excelEffectiveModelMapping(account)
	if len(mapping) == 0 {
		return "", fmt.Errorf("Excel account has no configured model_mapping")
	}
	// Exact key match only: no substring, prefix or family fallback.
	mapped, ok := mapping[model]
	if !ok {
		return "", fmt.Errorf("Excel model %q is not enabled for this account", model)
	}
	mapped = strings.TrimSpace(mapped)
	if mapped == "" {
		return "", fmt.Errorf("Excel model %q has an empty upstream mapping", model)
	}
	return mapped, nil
}

// resolveExcelBillingModel bills the exact upstream model ID that was forwarded.
// Pricing must be looked up by this exact ID, never a family/substring fallback,
// and callers must still confirm an identified price before spending a request.
func resolveExcelBillingModel(upstreamModel string) (string, error) {
	model := strings.TrimSpace(upstreamModel)
	if model == "" {
		return "", fmt.Errorf("Excel billing model is empty")
	}
	return model, nil
}
