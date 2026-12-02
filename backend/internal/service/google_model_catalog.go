package service

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
)

// GoogleUpstreamModelCatalog contains only model IDs from one upstream observation.
type GoogleUpstreamModelCatalog struct {
	Recommended              []string
	All                      []string
	InvalidRecommendedModels int
}

type GoogleModelCatalogFetcher interface {
	FetchAntigravityModelCatalog(context.Context, *Account) (*GoogleUpstreamModelCatalog, error)
}

// FetchAntigravityModelCatalog reuses the account's authenticated model request,
// leaving generic model discovery and account capability synchronization unchanged.
func (s *AccountTestService) FetchAntigravityModelCatalog(ctx context.Context, account *Account) (*GoogleUpstreamModelCatalog, error) {
	if account == nil || account.Platform != PlatformAntigravity || account.Type != AccountTypeOAuth {
		return nil, newUpstreamModelSyncConfigError("An Antigravity OAuth account is required", nil)
	}
	_, raw, err := s.fetchAntigravityOAuthUpstreamModels(ctx, account)
	if err != nil {
		return nil, err
	}
	var response antigravity.FetchAvailableModelsResponse
	if err := json.Unmarshal(raw, &response); err != nil {
		return nil, newUpstreamModelSyncUpstreamError("Invalid Antigravity model catalog", nil)
	}
	return parseGoogleUpstreamModelCatalog(&response)
}

func parseGoogleUpstreamModelCatalog(response *antigravity.FetchAvailableModelsResponse) (*GoogleUpstreamModelCatalog, error) {
	if response == nil {
		return nil, errors.New("upstream model catalog is empty")
	}
	out := &GoogleUpstreamModelCatalog{All: []string{}}
	available := make(map[string]struct{}, len(response.Models))
	for rawID := range response.Models {
		ids, err := normalizeAntigravityModelIDs([]string{rawID})
		if err != nil {
			continue
		}
		id := ids[0]
		if _, exists := available[id]; !exists {
			out.All = append(out.All, id)
			available[id] = struct{}{}
		}
	}
	if len(out.All) == 0 {
		return nil, errors.New("upstream model catalog has no valid model IDs")
	}
	sort.Strings(out.All)
	if len(response.AgentModelSorts) == 0 || strings.TrimSpace(string(response.AgentModelSorts)) == "null" {
		return out, nil
	}
	var sorts []json.RawMessage
	if err := json.Unmarshal(response.AgentModelSorts, &sorts); err != nil {
		out.InvalidRecommendedModels++
		return out, nil
	}
	seen := make(map[string]struct{})
	for _, rawSort := range sorts {
		var menu struct {
			Groups []json.RawMessage `json:"groups"`
		}
		if err := json.Unmarshal(rawSort, &menu); err != nil {
			out.InvalidRecommendedModels++
			continue
		}
		for _, rawGroup := range menu.Groups {
			var group struct {
				ModelIDs []json.RawMessage `json:"modelIds"`
			}
			if err := json.Unmarshal(rawGroup, &group); err != nil {
				out.InvalidRecommendedModels++
				continue
			}
			for _, rawID := range group.ModelIDs {
				var id string
				if err := json.Unmarshal(rawID, &id); err != nil {
					out.InvalidRecommendedModels++
					continue
				}
				ids, err := normalizeAntigravityModelIDs([]string{id})
				if err != nil {
					out.InvalidRecommendedModels++
					continue
				}
				id = ids[0]
				if _, exists := available[id]; !exists {
					out.InvalidRecommendedModels++
					continue
				}
				if _, exists := seen[id]; !exists {
					out.Recommended = append(out.Recommended, id)
					seen[id] = struct{}{}
				}
			}
		}
	}
	return out, nil
}
