package service

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/Wei-Shaw/sub2api/internal/pkg/geminicli"
	"github.com/Wei-Shaw/sub2api/internal/pkg/kiro"
	openaipkg "github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/xai"
)

// AvailableModelDescriptor is the shared account-level model catalog shape used by
// admin test-model selectors and gateway model-list aggregation.
type AvailableModelDescriptor struct {
	ID          string
	Type        string
	DisplayName string
	CreatedAt   string
}

// AccountAvailableModelDescriptors returns the account-level model catalog derived from
// defaults, explicit model_mapping and platform free/paid settings.
func AccountAvailableModelDescriptors(ctx context.Context, settingService *SettingService, account *Account) []AvailableModelDescriptor {
	if account == nil {
		return []AvailableModelDescriptor{}
	}

	if account.IsBasispointsExcelShadow() {
		return excelShadowAvailableModelDescriptors(hydrateExcelModelDefaults(ctx, settingService, account))
	}
	if account.IsOpenAI() {
		if account.IsOpenAIFireFly() {
			return fireFlyModelDescriptorsForModelsList(ctx, settingService)
		}
		mapping := account.GetModelMapping()
		if isOpenAIBackendOnlyWebAccount(account) {
			defaults := openAIImageBackendModelDescriptorsForModelsList(ctx, settingService)
			if len(mapping) > 0 {
				return availableModelDescriptorsFromMapping(mapping, defaults)
			}
			return defaults
		}
		if IsOpenAIModelListAccount(account) {
			defaults := availableModelDescriptorsFromOpenAIModelIDs(settingService.OpenAIModelIDsForAccount(ctx, account))
			if len(mapping) > 0 {
				return availableModelDescriptorsFromMapping(mapping, defaults)
			}
			return defaults
		}
		defaults := availableModelDescriptorsFromOpenAI(openaipkg.DefaultModels)
		if account.IsOAuth() {
			defaults = availableModelDescriptorsFromOpenAIModelIDs(settingService.OpenAIModelIDsForAccount(ctx, account))
		}
		if len(mapping) > 0 {
			return availableModelDescriptorsFromMapping(mapping, defaults)
		}
		return defaults
	}

	if account.IsGemini() {
		defaults := availableModelDescriptorsFromGemini(geminicli.DefaultModels)
		if account.IsGeminiGoogleOne() {
			defaults = availableModelDescriptorsFromGemini(geminicli.GoogleOneModels)
		}
		mapping := account.GetModelMapping()
		if account.IsOAuth() || len(mapping) == 0 {
			return defaults
		}
		return availableModelDescriptorsFromMapping(mapping, defaults)
	}

	if account.Platform == PlatformAntigravity {
	}

	if account.Platform == PlatformKiro {
		if explicitMapping := accountExplicitModelMapping(account); len(explicitMapping) > 0 {
			items := availableModelDescriptorsFromMapping(explicitMapping, availableModelDescriptorsFromKiro(kiro.DefaultModels()))
			return filterKiroAvailableModelDescriptors(ctx, settingService, account, items)
		}
		return availableModelDescriptorsFromKiroModelIDs(kiroModelIDsForAccount(ctx, settingService, account))
	}

	if account.Platform == PlatformGrok {
		defaults := availableModelDescriptorsFromXAI(xai.DefaultModels())
		if mapping := accountExplicitModelMapping(account); len(mapping) > 0 {
			return availableModelDescriptorsFromMapping(mapping, defaults)
		}
		return defaults
	}

	defaults := availableModelDescriptorsFromClaude(claude.DefaultModels)
	mapping := account.GetModelMapping()
	if account.IsOAuth() || len(mapping) == 0 {
		return defaults
	}
	return availableModelDescriptorsFromMapping(mapping, defaults)
}

// AccountModelCandidateDescriptors returns the configured OAuth/Web catalog for model
// selection without applying an existing account whitelist. Other account kinds
// retain their available-model behavior.
func AccountModelCandidateDescriptors(ctx context.Context, settingService *SettingService, account *Account) []AvailableModelDescriptor {
	if account != nil && account.IsBasispointsExcelShadow() {
		return excelShadowAvailableModelDescriptors(hydrateExcelModelDefaults(ctx, settingService, account))
	}
	if isOpenAIBackendOnlyWebAccount(account) {
		return openAIImageBackendModelDescriptorsForModelsList(ctx, settingService)
	}
	if IsOpenAIModelListAccount(account) && !account.IsOpenAIFireFly() {
		return availableModelDescriptorsFromOpenAIModelIDs(settingService.OpenAIModelIDsForAccount(ctx, account))
	}
	return AccountAvailableModelDescriptors(ctx, settingService, account)
}

// excelShadowAvailableModelDescriptors presents exactly the request-side IDs
// admitted by the account override or its inherited settings snapshot.
func excelShadowAvailableModelDescriptors(account *Account) []AvailableModelDescriptor {
	mapping := make(map[string]string)
	for requested := range excelEffectiveModelMapping(account) {
		if model, err := resolveExcelUpstreamModel(account, requested); err == nil {
			mapping[requested] = model
		}
	}
	if len(mapping) == 0 {
		return []AvailableModelDescriptor{}
	}
	return availableModelDescriptorsFromMapping(mapping, availableModelDescriptorsFromOpenAIModelIDs(excelShadowModelIDs()))
}

// AccountAvailableModelIDs returns only model IDs from AccountAvailableModelDescriptors.
func AccountAvailableModelIDs(ctx context.Context, settingService *SettingService, account *Account) []string {
	items := AccountAvailableModelDescriptors(ctx, settingService, account)
	ids := make([]string, 0, len(items))
	for _, item := range items {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			continue
		}
		ids = append(ids, id)
	}
	return ids
}

// AccountAvailableModelsSignature returns a stable signature for grouping accounts that share
// the same account-level model catalog behavior.
func AccountAvailableModelsSignature(account *Account) string {
	if account == nil {
		return ""
	}
	if account.IsBasispointsExcelShadow() {
		return "excel|plan=" + account.excelParentPlanType + "|mapping=" + stableAccountModelMappingSignature(excelEffectiveModelMapping(account))
	}
	if account.Platform == PlatformAntigravity {
	}
	if account.Platform == PlatformKiro {
		return PlatformKiro + "|subscription=" + stableKiroSubscriptionSignature(account) + "|mapping=" + stableAccountModelMappingSignature(account.GetModelMapping())
	}
	if account.IsOpenAIFireFly() {
		return PlatformOpenAI + "|firefly"
	}

	parts := []string{"platform=" + account.Platform, "upstream_protocol=" + account.UpstreamProtocolOrDefault()}
	if account.IsOAuth() {
		parts = append(parts, "oauth_family=true")
	} else {
		parts = append(parts, "oauth_family=false")
	}
	if account.IsOpenAI() {
		backendOnlyWeb := isOpenAIBackendOnlyWebAccount(account)
		parts = append(parts, "openai_backend_only_web="+strconv.FormatBool(backendOnlyWeb))
		parts = append(parts, "openai_passthrough="+strconv.FormatBool(account.IsOpenAIPassthroughEnabled()))
		if !backendOnlyWeb && IsOpenAIModelListAccount(account) {
			parts = append(parts, "openai_model_list_tier="+openAIModelListTierSignature(account))
		}
	}

	mapping := account.GetModelMapping()
	switch {
	case account.IsOpenAI():
		if len(mapping) > 0 || !account.IsOpenAIPassthroughEnabled() {
			parts = append(parts, "mapping="+stableAccountModelMappingSignature(mapping))
		}
	case account.IsGemini():
		if !account.IsOAuth() {
			parts = append(parts, "mapping="+stableAccountModelMappingSignature(mapping))
		}
	case account.Platform == PlatformGrok:
		parts = append(parts, "mapping="+stableAccountModelMappingSignature(accountExplicitModelMapping(account)))
	default:
		if !account.IsOAuth() {
			parts = append(parts, "mapping="+stableAccountModelMappingSignature(mapping))
		}
	}
	return strings.Join(parts, "|")
}

func FireFlyModelIDsForModelsList(ctx context.Context, settingService *SettingService) []string {
	settings := defaultFireFlySettings()
	if settingService != nil {
		if configured, err := settingService.GetFireFlySettings(ctx); err == nil && configured != nil {
			settings = configured
		}
	}
	ids := fireFlyModelIDsFromMappings(settings.ModelMappings)
	if len(ids) == 0 {
		ids = fireFlyModelIDsFromMappings(defaultFireFlyModelMappings)
	}
	return ids
}

func fireFlyModelDescriptorsForModelsList(ctx context.Context, settingService *SettingService) []AvailableModelDescriptor {
	defaultsByID := openAIDefaultModelDescriptorsByID()
	ids := FireFlyModelIDsForModelsList(ctx, settingService)
	items := make([]AvailableModelDescriptor, 0, len(ids))
	for _, id := range ids {
		if item, ok := defaultsByID[id]; ok {
			items = append(items, item)
			continue
		}
		items = append(items, genericAvailableModelDescriptor(id))
	}
	return items
}

func OpenAIImageBackendModelIDsForModelsList(ctx context.Context, settingService *SettingService) []string {
	modelSet := make(map[string]struct{})
	models := make([]string, 0)
	addModel := func(model string) {
		model = strings.TrimSpace(model)
		if model == "" || strings.Contains(model, "*") {
			return
		}
		if _, exists := modelSet[model]; exists {
			return
		}
		modelSet[model] = struct{}{}
		models = append(models, model)
	}

	if settingService != nil {
		if cfg, err := settingService.GetOpenAIImageBackendModelMappingConfig(ctx); err == nil {
			for model := range cfg.ModelMapping {
				addModel(model)
			}
		}
	}
	if len(models) == 0 {
		defaults := defaultOpenAIModelListSettings()
		for _, model := range append(defaults.FreeModelIDs, defaults.PaidModelIDs...) {
			if isOpenAIImageGenerationModel(model) {
				addModel(model)
			}
		}
	}
	sort.Strings(models)
	return models
}

func openAIImageBackendModelDescriptorsForModelsList(ctx context.Context, settingService *SettingService) []AvailableModelDescriptor {
	defaultsByID := openAIDefaultModelDescriptorsByID()
	ids := OpenAIImageBackendModelIDsForModelsList(ctx, settingService)
	items := make([]AvailableModelDescriptor, 0, len(ids))
	for _, id := range ids {
		if item, ok := defaultsByID[id]; ok {
			items = append(items, item)
			continue
		}
		items = append(items, genericAvailableModelDescriptor(id))
	}
	return items
}

func availableModelDescriptorsFromOpenAIModelIDs(ids []string) []AvailableModelDescriptor {
	defaultsByID := openAIDefaultModelDescriptorsByID()
	items := make([]AvailableModelDescriptor, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		if item, ok := defaultsByID[id]; ok {
			items = append(items, item)
			continue
		}
		items = append(items, genericAvailableModelDescriptor(id))
	}
	return items
}

func openAIDefaultModelDescriptorsByID() map[string]AvailableModelDescriptor {
	defaults := availableModelDescriptorsFromOpenAI(openaipkg.DefaultModels)
	return availableModelDescriptorsByID(defaults)
}

func availableModelDescriptorsFromOpenAI(models []openaipkg.Model) []AvailableModelDescriptor {
	items := make([]AvailableModelDescriptor, 0, len(models))
	for _, model := range models {
		items = append(items, AvailableModelDescriptor{
			ID:          strings.TrimSpace(model.ID),
			Type:        normalizedAvailableModelType(model.Type),
			DisplayName: preferredAvailableModelLabel(model.DisplayName, model.ID),
		})
	}
	return items
}

func availableModelDescriptorsFromGemini(models []geminicli.Model) []AvailableModelDescriptor {
	items := make([]AvailableModelDescriptor, 0, len(models))
	for _, model := range models {
		items = append(items, AvailableModelDescriptor{
			ID:          strings.TrimSpace(model.ID),
			Type:        normalizedAvailableModelType(model.Type),
			DisplayName: preferredAvailableModelLabel(model.DisplayName, model.ID),
			CreatedAt:   strings.TrimSpace(model.CreatedAt),
		})
	}
	return items
}

func availableModelDescriptorsFromClaude(models []claude.Model) []AvailableModelDescriptor {
	items := make([]AvailableModelDescriptor, 0, len(models))
	for _, model := range models {
		items = append(items, AvailableModelDescriptor{
			ID:          strings.TrimSpace(model.ID),
			Type:        normalizedAvailableModelType(model.Type),
			DisplayName: preferredAvailableModelLabel(model.DisplayName, model.ID),
			CreatedAt:   strings.TrimSpace(model.CreatedAt),
		})
	}
	return items
}

func availableModelDescriptorsFromAntigravity(models []antigravity.ClaudeModel) []AvailableModelDescriptor {
	items := make([]AvailableModelDescriptor, 0, len(models))
	for _, model := range models {
		items = append(items, AvailableModelDescriptor{
			ID:          strings.TrimSpace(model.ID),
			Type:        normalizedAvailableModelType(model.Type),
			DisplayName: preferredAvailableModelLabel(model.DisplayName, model.ID),
			CreatedAt:   strings.TrimSpace(model.CreatedAt),
		})
	}
	return items
}

func KiroAvailableModelDescriptorsFromModels(ctx context.Context, settingService *SettingService, account *Account, models []kiro.Model) []AvailableModelDescriptor {
	items := availableModelDescriptorsFromKiro(models)
	return filterKiroAvailableModelDescriptors(ctx, settingService, account, items)
}

func KiroConfiguredModelDescriptorsForAccount(ctx context.Context, settingService *SettingService, account *Account) []AvailableModelDescriptor {
	return availableModelDescriptorsFromKiroModelIDs(kiroModelIDsForAccount(ctx, settingService, account))
}

func availableModelDescriptorsFromKiro(models []kiro.Model) []AvailableModelDescriptor {
	items := make([]AvailableModelDescriptor, 0, len(models))
	for _, model := range models {
		items = append(items, AvailableModelDescriptor{
			ID:          strings.TrimSpace(model.ID),
			Type:        normalizedAvailableModelType(model.Object),
			DisplayName: strings.TrimSpace(model.ID),
		})
	}
	return items
}

func availableModelDescriptorsFromXAI(models []xai.Model) []AvailableModelDescriptor {
	items := make([]AvailableModelDescriptor, 0, len(models))
	for _, model := range models {
		items = append(items, AvailableModelDescriptor{
			ID:          strings.TrimSpace(model.ID),
			Type:        normalizedAvailableModelType(model.Object),
			DisplayName: preferredAvailableModelLabel(model.DisplayName, model.ID),
		})
	}
	return items
}

func availableModelDescriptorsFromKiroModelIDs(ids []string) []AvailableModelDescriptor {
	models := make([]kiro.Model, 0, len(ids))
	for _, id := range ids {
		models = append(models, kiro.Model{ID: id, Object: "model", OwnedBy: "kiro"})
	}
	return availableModelDescriptorsFromKiro(models)
}

func availableModelDescriptorsFromMapping(mapping map[string]string, defaults []AvailableModelDescriptor) []AvailableModelDescriptor {
	if len(mapping) == 0 {
		return defaults
	}
	defaultsByID := availableModelDescriptorsByID(defaults)
	keys := make([]string, 0, len(mapping))
	for key := range mapping {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	items := make([]AvailableModelDescriptor, 0, len(keys))
	for _, key := range keys {
		id := strings.TrimSpace(key)
		if id == "" {
			continue
		}
		if item, ok := defaultsByID[id]; ok {
			items = append(items, item)
			continue
		}
		items = append(items, genericAvailableModelDescriptor(id))
	}
	return items
}

func availableModelDescriptorsByID(items []AvailableModelDescriptor) map[string]AvailableModelDescriptor {
	out := make(map[string]AvailableModelDescriptor, len(items))
	for _, item := range items {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			continue
		}
		out[id] = item
	}
	return out
}

func genericAvailableModelDescriptor(id string) AvailableModelDescriptor {
	id = strings.TrimSpace(id)
	return AvailableModelDescriptor{ID: id, Type: "model", DisplayName: id}
}

func filterKiroAvailableModelDescriptors(ctx context.Context, settingService *SettingService, account *Account, items []AvailableModelDescriptor) []AvailableModelDescriptor {
	if account == nil || account.Platform != PlatformKiro || len(items) == 0 {
		return items
	}
	if settingService == nil {
		settingService = (*SettingService)(nil)
	}
	filtered := make([]AvailableModelDescriptor, 0, len(items))
	for _, item := range items {
		if _, supported := settingService.KiroResolveSupportedModel(ctx, account, item.ID); supported {
			filtered = append(filtered, item)
		}
	}
	return filtered
}

func kiroModelIDsForAccount(ctx context.Context, settingService *SettingService, account *Account) []string {
	if settingService == nil {
		settingService = (*SettingService)(nil)
	}
	return settingService.KiroModelIDsForAccount(ctx, account)
}

func accountExplicitModelMapping(account *Account) map[string]string {
	if account == nil || account.Credentials == nil {
		return nil
	}
	return stringMappingFromRaw(account.Credentials["model_mapping"])
}

func stableKiroSubscriptionSignature(account *Account) string {
	if account == nil {
		return "unknown"
	}
	title := strings.ToLower(strings.TrimSpace(account.GetExtraString("kiro_subscription_title")))
	if title == "" {
		return "unknown"
	}
	return title
}

func openAIModelListTierSignature(account *Account) string {
	if IsOpenAIModelListFreeTierAccount(account) {
		return "free"
	}
	return "paid"
}

func stableAccountModelMappingSignature(mapping map[string]string) string {
	if len(mapping) == 0 {
		return "empty"
	}
	keys := make([]string, 0, len(mapping))
	for key := range mapping {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, fmt.Sprintf("%s=%s", key, mapping[key]))
	}
	return strings.Join(parts, ",")
}

func normalizedAvailableModelType(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "model"
	}
	return value
}

func preferredAvailableModelLabel(label, fallback string) string {
	label = strings.TrimSpace(label)
	if label != "" {
		return label
	}
	return strings.TrimSpace(fallback)
}

// DefaultKiroRouteModelIDs returns subscription defaults for callers without a
// setting service. Account catalogs use KiroModelIDsForAccount with live settings.
func DefaultKiroRouteModelIDs() []string {
	ids := (*SettingService)(nil).KiroModelIDsForAccount(context.Background(), nil)
	sort.Strings(ids)
	return ids
}

func modelsAvailabilitySetCacheKey(groupID *int64, platform string) string {
	return "set|" + modelsListCacheKey(groupID, platform)
}

func parseModelsCacheKey(key string) (int64, string, bool) {
	key = strings.TrimPrefix(key, "set|")
	parts := strings.SplitN(key, "|", 2)
	if len(parts) != 2 {
		return 0, "", false
	}
	groupPart, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return 0, "", false
	}
	return groupPart, parts[1], true
}
