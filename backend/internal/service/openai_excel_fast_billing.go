package service

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

const excelFastBillingCredentialKey = "excel_fast_billing"

// Missing/null inherits the entire global policy; an explicit override owns its
// model list, where an empty list means all resolved Excel upstream models.
type excelFastBillingConfig struct {
	Enabled bool     `json:"enabled"`
	Models  []string `json:"models"`
}

func parseExcelFastBillingConfig(value any) (*excelFastBillingConfig, error) {
	if value == nil {
		return nil, nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var config struct {
		Enabled *bool    `json:"enabled"`
		Models  []string `json:"models"`
	}
	if err := json.Unmarshal(raw, &config); err != nil {
		return nil, err
	}
	if config.Enabled == nil {
		return nil, fmt.Errorf("Excel Fast billing enabled must be a boolean")
	}
	for _, model := range config.Models {
		if strings.TrimSpace(model) == "" {
			return nil, fmt.Errorf("Excel Fast billing model must not be blank")
		}
	}
	return &excelFastBillingConfig{Enabled: *config.Enabled, Models: normalizeOpenAIModelIDs(config.Models)}, nil
}

// Billing-only: Excel controls the actual upstream speed. Never inject a
// service_tier into the Excel request or infer billing from a client tier.
func excelFastBillingTier(account *Account, settings OpenAIExcelSettings, upstreamModel string) *string {
	enabled, models := settings.FastBillingEnabled, settings.FastBillingModels
	if account != nil {
		config, err := parseExcelFastBillingConfig(account.Credentials[excelFastBillingCredentialKey])
		if err != nil {
			return nil
		}
		if config != nil {
			enabled, models = config.Enabled, config.Models
		}
	}
	if enabled && (len(models) == 0 || slices.Contains(models, upstreamModel)) {
		tier := "priority"
		return &tier
	}
	return nil
}
