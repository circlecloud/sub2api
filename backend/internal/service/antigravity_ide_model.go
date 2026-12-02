package service

import (
	"fmt"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravityide"
)

// antigravityIDEResolvedRoute is created only by internal detection after catalog
// admission, and belongs to exactly one account snapshot and requested model.
// It is never decoded from client input or reused by ordinary forwarding.
type antigravityIDEResolvedRoute struct {
	account        *Account
	accountID      int64
	requestedModel string
	logicalModel   string
	physicalModel  string
}

func resolveAntigravityIDECallModel(account *Account, requested string, route *antigravityIDEResolvedRoute) (string, error) {
	if route == nil {
		return ResolveAntigravityIDEModel(account, requested)
	}
	if account == nil || !account.UsesAntigravityIDE() || route.account != account || route.accountID != account.ID || route.requestedModel != requested || route.logicalModel == "" || route.physicalModel != antigravityide.PhysicalModelID(route.logicalModel) {
		return "", fmt.Errorf("invalid resolved IDE detection route")
	}
	return route.logicalModel, nil
}

// ResolveAntigravityIDEModel reads explicit operator configuration only. An
// unconfigured IDE account passes through model IDs for upstream discovery.
func ResolveAntigravityIDEModel(account *Account, requested string) (string, error) {
	if account == nil {
		return "", fmt.Errorf("IDE account is required")
	}
	model := strings.TrimSpace(requested)
	if model == "" {
		return "", fmt.Errorf("IDE model is required")
	}
	mapping, explicit, err := antigravityExplicitModelMapping(account)
	if err != nil {
		return "", err
	}
	if explicit {
		mapped, found := resolveRequestedModelInMapping(mapping, model)
		if !found || strings.TrimSpace(mapped) == "" {
			return "", fmt.Errorf("model %s is not enabled for this account", requested)
		}
		model = mapped
	}
	return antigravityide.NormalizeModelID(model), nil
}

func antigravityIDEConnectionTestModel(requested string) string {
	if strings.TrimSpace(requested) == "" {
		return "claude-sonnet-5-5-high"
	}
	return requested
}

func resolveAntigravityModelListBaseURL(account *Account) string {
	if account.UsesAntigravityIDE() {
		return antigravityide.BaseURL
	}
	return resolveAntigravityForwardBaseURL(account)
}

func resolveAntigravityIDEUpstreamModel(account *Account, requested string) string {
	model, err := ResolveAntigravityIDEModel(account, requested)
	if err != nil {
		return ""
	}
	return antigravityide.PhysicalModelID(model)
}

func antigravityIDECanContributeGeminiModel(account *Account, requested string) bool {
	model := antigravityide.NormalizeModelID(mapAntigravityModel(account, requested))
	return strings.HasPrefix(model, "gemini-") && !antigravityide.IsImageModel(model)
}
