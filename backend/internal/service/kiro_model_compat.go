package service

import (
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/domain"
)

// IsKnownKiroRequestedModel reports whether a requested OpenAI-compatible model
// name is one of the model IDs Kiro can expose through the compatibility routes.
func IsKnownKiroRequestedModel(model string) bool {
	model = strings.ToLower(strings.TrimSpace(model))
	if model == "" {
		return false
	}
	model = strings.ReplaceAll(model, "_", "-")
	if idx := strings.LastIndexAny(model, "/:"); idx >= 0 && idx < len(model)-1 {
		model = model[idx+1:]
	}
	if IsKnownClaudeRequestedModel(model) {
		return true
	}
	for _, candidate := range domain.DefaultKiroFreeModelIDs {
		if model == strings.ToLower(strings.TrimSpace(candidate)) {
			return true
		}
	}
	for _, candidate := range domain.DefaultKiroPaidModelIDs {
		if model == strings.ToLower(strings.TrimSpace(candidate)) {
			return true
		}
	}
	return false
}
