package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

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

func siwcModelsListBody(ids []string) ([]byte, error) {
	models := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		models = append(models, map[string]any{"id": id, "object": "model", "created": 0, "owned_by": "openai"})
	}
	return json.Marshal(struct {
		Object string           `json:"object"`
		Data   []map[string]any `json:"data"`
	}{"list", models})
}

func (s *OpenAIGatewayService) siwcDiscoveryAccount(ctx context.Context, account *Account, group *Group) (*Account, error) {
	fresh, parent, err := resolveSIWCModelAccount(ctx, s.accountRepo, account)
	if err != nil {
		return nil, err
	}
	if !isPinnedCodexModelsAccountUsable(fresh) {
		return nil, infraerrors.New(http.StatusForbidden, "OPENAI_SIWC_SCHEDULING_DISABLED", "SIWC account scheduling is disabled")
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
	copy := *fresh
	copy.siwcModelProjection = newSIWCModelProjection(ctx, s.settingService, fresh, parent)
	return &copy, nil
}

// siwcDiscoveryModelsBody applies account mapping and group/channel policy to a
// local tier directory. The caller supplies a repository-validated projection.
func (s *OpenAIGatewayService) siwcDiscoveryModelsBody(ctx context.Context, account *Account, group *Group) ([]byte, error) {
	if account.siwcModelProjection == nil {
		return siwcModelsListBody(nil)
	}
	ids := siwcConfiguredModelIDs(account)
	if group == nil {
		return siwcModelsListBody(ids)
	}
	// Compile aliases from the upstream IDs so channel-level mappings go through
	// the same membership and target resolution used by inference.
	body, err := siwcModelsListBody(account.siwcModelProjection.upstream)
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
		if err := json.Unmarshal(raw, &entry); err != nil {
			return nil, err
		}
		if group.ModelAllowlist.Allows(entry.ID) {
			filtered = append(filtered, raw)
		}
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
	Slug                              string                          `json:"slug"`
	DisplayName                       string                          `json:"display_name"`
	Description                       *string                         `json:"description"`
	SupportedReasoningLevels          []any                           `json:"supported_reasoning_levels"`
	ShellType                         string                          `json:"shell_type"`
	Visibility                        string                          `json:"visibility"`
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
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &model) != nil || !validOpenAISiwcModelSlug(model.ID) {
			return nil, fmt.Errorf("invalid SIWC discovery model")
		}
		models = append(models, siwcClientModelDescriptor{Slug: model.ID, DisplayName: model.ID, SupportedReasoningLevels: []any{}, ShellType: "disabled", Visibility: "list", SupportedInAPI: true, Priority: len(models), TruncationPolicy: configuredCodexTruncationPolicy{Mode: "bytes", Limit: siwcClientToolResultTruncationBytes}, ExperimentalSupportedTools: []string{}, InputModalities: []string{"text"}, NodeREPLDisabled: true})
	}
	return json.Marshal(struct {
		Models []siwcClientModelDescriptor `json:"models"`
	}{models})
}

// FetchSIWCClientModelsManifest describes the locally configured SIWC tier in
// the existing client manifest shape.
func (s *OpenAIGatewayService) FetchSIWCClientModelsManifest(ctx context.Context, account *Account, group *Group) (*OpenAIModelsResponse, error) {
	fresh, err := s.siwcDiscoveryAccount(ctx, account, group)
	if err != nil {
		return nil, err
	}
	body, err := s.siwcDiscoveryModelsBody(ctx, fresh, group)
	if err != nil {
		return nil, err
	}
	return siwcDiscoveryResponse(body, true)
}

func siwcDiscoveryResponse(body []byte, manifest bool) (*OpenAIModelsResponse, error) {
	if manifest {
		var err error
		body, err = siwcClientModelsManifest(body)
		if err != nil {
			return nil, err
		}
	}
	return &OpenAIModelsResponse{Body: body, ETag: codexModelsManifestBodyETag(body)}, nil
}

// The pinned picker has already resolved group membership and loaded the
// authoritative SIWC projections before it starts fetching the results.
func (s *OpenAIGatewayService) fetchPinnedSIWCModelList(ctx context.Context, account *Account, group *Group, manifest bool) (*OpenAIModelsResponse, error) {
	if account.siwcModelProjection == nil {
		fresh, err := s.siwcDiscoveryAccount(ctx, account, group)
		if err != nil {
			return nil, err
		}
		account = fresh
	}
	projection := account.siwcModelProjection
	if projection.admissionErr != nil {
		return nil, projection.admissionErr
	}
	if !projection.pinnedUsable {
		return nil, infraerrors.New(http.StatusForbidden, "OPENAI_SIWC_SCHEDULING_DISABLED", "SIWC account scheduling is disabled")
	}
	body, err := s.siwcDiscoveryModelsBody(ctx, account, group)
	if err != nil {
		return nil, err
	}
	return siwcDiscoveryResponse(body, manifest)
}

func withoutSIWCDiscoveryModels(models []string, accounts []Account) []string {
	siwcModels := make(map[string]bool)
	for i := range accounts {
		for _, id := range siwcConfiguredModelIDs(&accounts[i]) {
			siwcModels[id] = true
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

// mergeSIWCClientDiscovery puts SIWC entries first so generic model descriptors
// cannot advertise broader tools or context for the same public name.
func (s *OpenAIGatewayService) mergeSIWCClientDiscovery(ctx context.Context, base []byte, accounts []Account, group *Group) ([]byte, bool, error) {
	if group != nil && group.CodexModelsManifestConfig.Enabled {
		return base, false, nil
	}
	accounts, _ = projectSIWCModels(ctx, s.accountRepo, s.settingService, accounts)
	bodies := make([][]byte, 0)
	hasSIWC := false
	for i := range accounts {
		account := &accounts[i]
		if !account.IsOpenAISiwc() {
			continue
		}
		hasSIWC = true
		if account.siwcModelProjection == nil || !account.siwcModelProjection.schedulable {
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
