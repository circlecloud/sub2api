package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

type openAISiwcInventorySourceReader interface {
	HasOpenAISiwcModelInventorySource(context.Context, *int64) (bool, error)
}

func hasOpenAISiwcInventorySource(ctx context.Context, repo AccountRepository, groupID *int64) (bool, error) {
	if repo == nil {
		return false, nil
	}
	if reader, ok := repo.(openAISiwcInventorySourceReader); ok {
		return reader.HasOpenAISiwcModelInventorySource(ctx, groupID)
	}
	var accounts []Account
	var err error
	if groupID != nil {
		accounts, err = repo.ListByGroup(ctx, *groupID)
	} else {
		accounts, err = repo.ListByPlatform(ctx, PlatformOpenAI)
	}
	if err != nil {
		return false, err
	}
	for i := range accounts {
		if accounts[i].IsOpenAISiwc() {
			return true, nil
		}
	}
	return false, nil
}

func siwcSnapshotModelsBody(account *Account) ([]byte, error) {
	catalog := openAISiwcModelCatalogSnapshot(account)
	if catalog == nil {
		return nil, siwcBadRequest("MODEL_CATALOG_UNAVAILABLE", "sync this SIWC account's model catalog before discovering models")
	}
	models := make([]map[string]any, 0, len(catalog.Models))
	for _, slug := range catalog.Models {
		if !validOpenAISiwcModelSlug(slug) {
			return nil, siwcBadRequest("MODEL_CATALOG_INVALID", "SIWC model catalog contains an invalid model")
		}
		model := map[string]any{"id": slug, "object": "model", "created": 0, "owned_by": "openai"}
		if metadata, ok := catalog.Metadata[slug]; ok {
			if metadata.DisplayName != "" {
				model["display_name"] = metadata.DisplayName
			}
			if len(metadata.Capabilities) > 0 {
				model["capabilities"] = metadata.Capabilities
			}
		}
		models = append(models, model)
	}
	return json.Marshal(struct {
		Object string           `json:"object"`
		Data   []map[string]any `json:"data"`
	}{"list", models})
}

func siwcModelCatalogResponseFromSnapshot(account *Account) (*OpenAIModelsResponse, error) {
	catalog := openAISiwcModelCatalogSnapshot(account)
	if catalog == nil {
		return nil, siwcBadRequest("MODEL_CATALOG_UNAVAILABLE", "SIWC model catalog is unavailable")
	}
	body, err := siwcSnapshotModelsBody(account)
	if err != nil {
		return nil, err
	}
	models := make([]map[string]any, 0, len(catalog.Models))
	for _, slug := range catalog.Models {
		metadata := catalog.Metadata[slug]
		entry := map[string]any{"slug": slug, "visibility": "list"}
		if metadata.DisplayName != "" {
			entry["display_name"] = metadata.DisplayName
		}
		if len(metadata.Capabilities) > 0 {
			entry["capabilities"] = metadata.Capabilities
		}
		models = append(models, entry)
	}
	source, err := json.Marshal(struct {
		Models []map[string]any `json:"models"`
	}{models})
	if err != nil {
		return nil, err
	}
	return &OpenAIModelsResponse{Body: body, ETag: siwcModelCatalogETag(body, OpenAISiwcCredentialEpoch(account), catalog.RefreshRevision), upstreamSourceBody: source}, nil
}

// siwcDiscoveryModelsBody applies existing account/channel/group restrictions to
// a verified public catalog. Empty directories stay empty and retain source order.
func (s *OpenAIGatewayService) siwcDiscoveryModelsBody(ctx context.Context, account *Account, group *Group) ([]byte, error) {
	if err := ValidateOpenAISiwcInferenceAccount(account); err != nil {
		return nil, err
	}
	body, err := siwcSnapshotModelsBody(account)
	if err != nil {
		return nil, err
	}
	body, err = s.projectAccountModelsForGroup(ctx, body, account, group, false)
	if err != nil {
		return nil, err
	}
	body, err = s.filterAccountModelsByChannelRestriction(ctx, body, account, group, false)
	if err != nil {
		return nil, err
	}
	envelope, entries, err := modelCatalogEntries(body, "data")
	if err != nil {
		return nil, err
	}
	filtered := make([]json.RawMessage, 0, len(entries))
	for _, raw := range entries {
		var entry struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &entry) != nil {
			return nil, siwcBadRequest("MODEL_CATALOG_INVALID", "SIWC model catalog contains an invalid entry")
		}
		if group != nil {
			if !group.ModelAllowlist.Allows(entry.ID) {
				continue
			}
		}
		filtered = append(filtered, raw)
	}
	envelope["data"], err = json.Marshal(filtered)
	if err != nil {
		return nil, err
	}
	return json.Marshal(envelope)
}

// Local client policy uses bytes, independently of model context or upstream
// token limits. It only bounds tool-result text retained by a Codex client.
const siwcClientToolResultTruncationBytes int64 = 10_000

type siwcClientModelDescriptor struct {
	Slug                     string  `json:"slug"`
	DisplayName              string  `json:"display_name"`
	Description              *string `json:"description"`
	SupportedReasoningLevels []any   `json:"supported_reasoning_levels"`
	ShellType                string  `json:"shell_type"`
	Visibility               string  `json:"visibility"`
	// This client compatibility flag means the proxy exposes Responses for the
	// listed model; it does not grant API-key billing or private Codex access.
	SupportedInAPI                    bool                            `json:"supported_in_api"`
	Priority                          int                             `json:"priority"`
	IncludeSkillsUsageInstructions    bool                            `json:"include_skills_usage_instructions"`
	IncludePluginUsageInstructions    bool                            `json:"include_plugin_usage_instructions"`
	IncludeAppsUsageInstructions      bool                            `json:"include_apps_usage_instructions"`
	SupportsReasoningSummaryParameter bool                            `json:"supports_reasoning_summary_parameter"`
	SupportVerbosity                  bool                            `json:"support_verbosity"`
	TruncationPolicy                  configuredCodexTruncationPolicy `json:"truncation_policy"`
	ExperimentalSupportedTools        []string                        `json:"experimental_supported_tools"`
	InputModalities                   []string                        `json:"input_modalities"`
	NodeREPLDisabled                  bool                            `json:"node_repl_disabled"`
}

func siwcClientModelsManifest(body []byte) ([]byte, error) {
	_, entries, err := modelCatalogEntries(body, "data")
	if err != nil {
		return nil, err
	}
	models := make([]siwcClientModelDescriptor, 0, len(entries))
	for _, raw := range entries {
		var model struct {
			ID           string          `json:"id"`
			DisplayName  string          `json:"display_name"`
			Capabilities map[string]bool `json:"capabilities"`
		}
		if json.Unmarshal(raw, &model) != nil || !validOpenAISiwcModelSlug(model.ID) {
			return nil, fmt.Errorf("invalid SIWC discovery model")
		}
		displayName := model.DisplayName
		if displayName == "" {
			displayName = model.ID
		}
		modalities := []string{"text"}
		if model.Capabilities["vision"] || model.Capabilities["image_input"] {
			modalities = append(modalities, "image")
		}
		models = append(models, siwcClientModelDescriptor{Slug: model.ID, DisplayName: displayName, SupportedReasoningLevels: []any{}, ShellType: "disabled", Visibility: "list", SupportedInAPI: true, Priority: len(models), TruncationPolicy: configuredCodexTruncationPolicy{Mode: "bytes", Limit: siwcClientToolResultTruncationBytes}, ExperimentalSupportedTools: []string{}, InputModalities: modalities, NodeREPLDisabled: true})
	}
	return json.Marshal(struct {
		Models []siwcClientModelDescriptor `json:"models"`
	}{models})
}

// FetchSIWCClientModelsManifest adapts public account discovery to the existing
// client manifest shape without calling the private Codex manifest endpoint.
func (s *OpenAIGatewayService) FetchSIWCClientModelsManifest(ctx context.Context, account *Account, group *Group) (*OpenAIModelsResponse, error) {
	if s == nil || s.accountRepo == nil || account == nil {
		return nil, siwcBadRequest("ACCOUNT_REQUIRED", "SIWC model discovery requires an account")
	}
	fresh, err := s.accountRepo.GetByID(ctx, account.ID)
	if err != nil {
		return nil, err
	}
	if err := ValidateOpenAISiwcInferenceAccount(fresh); err != nil {
		return nil, err
	}
	if !isPinnedCodexModelsAccountUsable(fresh) {
		return nil, infraerrors.New(http.StatusForbidden, "OPENAI_SIWC_SCHEDULING_DISABLED", "SIWC account scheduling is disabled")
	}
	if openAISiwcModelCatalogSnapshot(fresh) == nil {
		if _, err := s.FetchSIWCModelCatalog(ctx, fresh, false); err != nil {
			return nil, err
		}
		fresh, err = s.accountRepo.GetByID(ctx, fresh.ID)
		if err != nil {
			return nil, err
		}
	}
	if group != nil {
		members, err := s.accountRepo.ListByGroup(ctx, group.ID)
		if err != nil {
			return nil, err
		}
		bound := false
		for i := range members {
			bound = bound || members[i].ID == fresh.ID
		}
		if !bound {
			return nil, infraerrors.New(http.StatusForbidden, "OPENAI_SIWC_GROUP_MISMATCH", "SIWC account is not accessible to this group")
		}
	}
	body, err := s.siwcDiscoveryModelsBody(ctx, fresh, group)
	if err != nil {
		return nil, err
	}
	manifest, err := siwcClientModelsManifest(body)
	if err != nil {
		return nil, err
	}
	return &OpenAIModelsResponse{Body: manifest, ETag: codexModelsManifestBodyETag(manifest)}, nil
}

func withoutSIWCDiscoveryModels(models []string, accounts []Account) []string {
	siwcModels := make(map[string]bool)
	for i := range accounts {
		if accounts[i].IsOpenAISiwc() {
			for _, id := range OpenAISiwcConfiguredModelIDs(&accounts[i]) {
				siwcModels[id] = true
			}
		}
	}
	if len(siwcModels) == 0 {
		return models
	}
	filtered := make([]string, 0, len(models))
	for _, model := range models {
		if !siwcModels[model] {
			filtered = append(filtered, model)
		}
	}
	return filtered
}

func onlySIWCDiscoveryAccounts(accounts []Account) bool {
	if len(accounts) == 0 {
		return false
	}
	for i := range accounts {
		if !accounts[i].IsOpenAISiwc() {
			return false
		}
	}
	return true
}

// mergeSIWCClientDiscovery uses only already published directories. Putting the
// conservative SIWC entry first also prevents a generic descriptor for the same
// public name from advertising broader tools or context metadata.
func (s *OpenAIGatewayService) mergeSIWCClientDiscovery(ctx context.Context, base []byte, accounts []Account, group *Group) ([]byte, bool, error) {
	// Pinned discovery already merged exactly its configured sources. A later
	// group metadata pass must not add an account outside that selection.
	if group != nil && group.CodexModelsManifestConfig.Enabled {
		return base, false, nil
	}
	bodies := make([][]byte, 0)
	hasSIWC := false
	for i := range accounts {
		account := &accounts[i]
		if !account.IsOpenAISiwc() {
			continue
		}
		hasSIWC = true
		if !isPinnedCodexModelsAccountUsable(account) || ValidateOpenAISiwcInferenceAccount(account) != nil || openAISiwcModelCatalogSnapshot(account) == nil {
			continue
		}
		body, err := s.siwcDiscoveryModelsBody(ctx, account, group)
		if err != nil {
			return nil, false, err
		}
		manifest, err := siwcClientModelsManifest(body)
		if err != nil {
			return nil, false, err
		}
		bodies = append(bodies, manifest)
	}
	if !hasSIWC {
		return base, false, nil
	}
	bodies = append(bodies, base)
	merged, err := mergeCodexModelsManifestBodies(bodies)
	return merged, true, err
}

// ApplySIWCModelsListMetadata only annotates already authorized response IDs.
// It cannot add a model removed by key, group, channel or account filtering.
func (s *GatewayService) ApplySIWCModelsListMetadata(ctx context.Context, groupID *int64, body []byte) ([]byte, error) {
	accounts, err := s.listAccountsForAvailableModels(ctx, groupID, PlatformOpenAI)
	if err != nil {
		return nil, err
	}
	metadata := make(map[string]UpstreamModelMetadata)
	for i := range accounts {
		account := &accounts[i]
		catalog := openAISiwcModelCatalogSnapshot(account)
		if catalog == nil {
			continue
		}
		for _, id := range OpenAISiwcConfiguredModelIDs(account) {
			target, _ := account.ResolveMappedModel(id)
			if observed, ok := catalog.Metadata[target]; ok {
				if _, exists := metadata[id]; !exists {
					metadata[id] = observed
				}
			}
		}
	}
	siwcOnly := onlySIWCDiscoveryAccounts(accounts)
	if len(metadata) == 0 && !siwcOnly {
		return body, nil
	}
	envelope, entries, err := modelCatalogEntries(body, "data")
	if err != nil {
		return nil, err
	}
	for i, raw := range entries {
		var entry map[string]json.RawMessage
		if json.Unmarshal(raw, &entry) != nil {
			return nil, fmt.Errorf("invalid model list entry")
		}
		var id string
		_ = json.Unmarshal(entry["id"], &id)
		if observed, ok := metadata[strings.TrimSpace(id)]; ok && observed.DisplayName != "" {
			entry["display_name"], _ = json.Marshal(observed.DisplayName)
			entries[i], err = json.Marshal(entry)
			if err != nil {
				return nil, err
			}
		}
	}
	if siwcOnly {
		byID := make(map[string]json.RawMessage)
		for _, raw := range entries {
			var entry struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(raw, &entry)
			byID[entry.ID] = raw
		}
		ordered := make([]json.RawMessage, 0, len(entries))
		for i := range accounts {
			for _, id := range OpenAISiwcConfiguredModelIDs(&accounts[i]) {
				if raw, ok := byID[id]; ok {
					ordered = append(ordered, raw)
					delete(byID, id)
				}
			}
		}
		entries = ordered
	}
	envelope["data"], err = json.Marshal(entries)
	if err != nil {
		return nil, err
	}
	return json.Marshal(envelope)
}
