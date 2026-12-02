package service

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/config"
)

// DefaultOpenAIResponsesDeveloperPrefixModels applies only when storage has no
// valid list. A stored empty array explicitly keeps top-level instructions.
func DefaultOpenAIResponsesDeveloperPrefixModels() []string {
	return []string{"gpt-6.2-sol", "gpt-6.2-astra"}
}

func NormalizeOpenAIResponsesDeveloperPrefixModels(models []string) []string {
	result := make([]string, 0, len(models))
	seen := make(map[string]struct{}, len(models))
	for _, model := range models {
		model = strings.TrimSpace(model)
		if model == "" {
			continue
		}
		if _, exists := seen[model]; !exists {
			seen[model] = struct{}{}
			result = append(result, model)
		}
	}
	return result
}

func parseOpenAIResponsesDeveloperPrefixModels(raw string) []string {
	var models []string
	if err := json.Unmarshal([]byte(raw), &models); err != nil || models == nil {
		return DefaultOpenAIResponsesDeveloperPrefixModels()
	}
	return NormalizeOpenAIResponsesDeveloperPrefixModels(models)
}

// Platform and protocol boundaries are checked before consulting the cached list.
func (s *SettingService) migrateOpenAIResponsesInstructions(ctx context.Context, account *Account, body []byte, fallbackModel string) ([]byte, error) {
	if account == nil || !account.IsOpenAI() || account.IsBasispointsExcelShadow() {
		return body, nil
	}
	return migrateOpenAIResponsesInstructions(body, fallbackModel, s.GetOpenAIResponsesDeveloperPrefixModels(ctx))
}

func defaultOpenAIStickySessionNoSlotActionFromConfig(cfg *config.Config) string {
	if cfg == nil {
		return OpenAIStickySessionNoSlotActionWait
	}
	return NormalizeOpenAIStickySessionNoSlotAction(cfg.Gateway.OpenAIWS.StickySessionNoSlotAction)
}

func parseOpenAIStickySessionNoSlotActionSettingOrDefault(settings map[string]string, defaultValue string) string {
	if value, ok := settings[SettingKeyOpenAIStickySessionNoSlotAction]; ok {
		return NormalizeOpenAIStickySessionNoSlotAction(value)
	}
	return NormalizeOpenAIStickySessionNoSlotAction(defaultValue)
}

