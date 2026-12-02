package handler

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/requestmodel"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func apiKeyModelRestricted(apiKey *service.APIKey) bool {
	return apiKey != nil && apiKey.ModelAllowlist != nil && apiKey.ModelAllowlist.Enabled
}

// apiKeyListingIDs intersects an already group-filtered source with concrete key
// permissions. Source wildcard declarations describe support, not key authority.
func apiKeyListingIDs(apiKey *service.APIKey, source string) []string {
	if !apiKeyModelRestricted(apiKey) {
		return []string{source}
	}
	if !strings.Contains(source, "*") {
		if apiKey.ModelAllowlist.Allows(source) {
			return []string{source}
		}
		return nil
	}
	ids := make([]string, 0)
	prefix, wildcard := strings.CutSuffix(source, "*")
	if !wildcard || strings.Contains(prefix, "*") {
		return ids
	}
	for _, model := range apiKey.ModelAllowlist.Models {
		model = strings.TrimSpace(model)
		if apiKey.ModelAllowlist.Allows(model) && strings.HasPrefix(model, prefix) {
			ids = append(ids, model)
		}
	}
	return ids
}

// filterAPIKeyModelCatalog preserves metadata and envelope fields while applying
// key permissions after the existing group/model-discovery policy.
func filterAPIKeyModelCatalog(body []byte, apiKey *service.APIKey, field, idField string) ([]byte, error) {
	if !apiKeyModelRestricted(apiKey) {
		return body, nil
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, err
	}
	raw, exists := envelope[field]
	if !exists {
		return nil, fmt.Errorf("missing model catalogue field %q", field)
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, err
	}
	kept := make([]json.RawMessage, 0, len(entries))
	seen := make(map[string]bool)
	for _, raw := range entries {
		var entry map[string]json.RawMessage
		if err := json.Unmarshal(raw, &entry); err != nil {
			return nil, err
		}
		var id string
		if err := json.Unmarshal(entry[idField], &id); err != nil {
			return nil, err
		}
		modelID := id
		geminiResource := field == "models" && idField == "name" && strings.HasPrefix(id, "models/")
		if geminiResource {
			modelID = strings.TrimPrefix(id, "models/")
		}
		for _, allowed := range apiKeyListingIDs(apiKey, modelID) {
			if geminiResource {
				allowed = "models/" + allowed
			}
			if seen[allowed] {
				continue
			}
			seen[allowed] = true
			if allowed == id {
				kept = append(kept, raw)
				continue
			}
			entry[idField], _ = json.Marshal(allowed)
			projected, err := json.Marshal(entry)
			if err != nil {
				return nil, err
			}
			kept = append(kept, projected)
		}
	}
	envelope[field], _ = json.Marshal(kept)
	return json.Marshal(envelope)
}

func apiKeyWSModelCandidates(model string, payload []byte) []string {
	candidates := []string{model}
	candidates = append(candidates, requestmodel.FromBodyCandidates("", "application/json", payload)...)
	return append(candidates, requestmodel.FromBodyCandidates("/v1/live", "application/json", payload)...)
}

func blockedAPIKeyModelCandidate(apiKey *service.APIKey, candidates []string) string {
	if !apiKeyModelRestricted(apiKey) {
		return ""
	}
	if len(candidates) == 0 {
		return "unknown model"
	}
	for _, model := range candidates {
		if !apiKey.ModelAllowlist.Allows(model) {
			if strings.TrimSpace(model) == "" {
				return "unknown model"
			}
			return model
		}
	}
	return ""
}
