package admin

import (
	"context"
	"slices"
	"sort"
	"strconv"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

const (
	channelModelMappingImportModeFillMissing = "fill_missing"
	channelModelMappingImportAccountPageSize = 500
)

type channelModelMappingImportRequest struct {
	Platform        string            `json:"platform"`
	GroupIDs        []int64           `json:"group_ids"`
	ExistingMapping map[string]string `json:"existing_mapping"`
	Mode            string            `json:"mode"`
}

type channelModelMappingImportResponse struct {
	Mapping            map[string]string `json:"mapping"`
	ImportedCount      int               `json:"imported_count"`
	SkippedCount       int               `json:"skipped_count"`
	SourceAccountCount int               `json:"source_account_count"`
}

// ImportModelMapping imports available account models from selected groups as identity channel mappings.
// POST /api/v1/admin/channels/model-mapping/import
func (h *ChannelHandler) ImportModelMapping(c *gin.Context) {
	var req channelModelMappingImportRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorFrom(c, infraerrors.BadRequest("VALIDATION_ERROR", err.Error()))
		return
	}

	platform := strings.TrimSpace(req.Platform)
	if platform == "" {
		response.ErrorFrom(c, infraerrors.BadRequest("MISSING_PLATFORM", "platform is required"))
		return
	}
	groupIDs, err := normalizeChannelMappingImportGroupIDs(req.GroupIDs)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	mode := strings.TrimSpace(req.Mode)
	if mode == "" {
		mode = channelModelMappingImportModeFillMissing
	}
	if mode != channelModelMappingImportModeFillMissing {
		response.ErrorFrom(c, infraerrors.BadRequest("UNSUPPORTED_IMPORT_MODE", "only fill_missing mode is supported"))
		return
	}
	if h.adminService == nil {
		response.ErrorFrom(c, infraerrors.InternalServer("ADMIN_SERVICE_NOT_CONFIGURED", "admin service is not configured"))
		return
	}

	accounts, err := h.listChannelModelMappingImportAccounts(c.Request.Context(), groupIDs, platform)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	result := h.buildChannelModelMappingImport(c.Request.Context(), req.ExistingMapping, accounts)
	response.Success(c, result)
}

func normalizeChannelMappingImportGroupIDs(groupIDs []int64) ([]int64, error) {
	if len(groupIDs) == 0 {
		return nil, infraerrors.BadRequest("MISSING_GROUP_IDS", "group_ids must contain at least one group")
	}
	seen := make(map[int64]struct{}, len(groupIDs))
	out := make([]int64, 0, len(groupIDs))
	for _, id := range groupIDs {
		if id <= 0 {
			return nil, infraerrors.BadRequest("INVALID_GROUP_ID", "group_ids must be positive")
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, nil
}

func formatChannelMappingImportGroupIDs(groupIDs []int64) string {
	parts := make([]string, 0, len(groupIDs))
	for _, id := range groupIDs {
		parts = append(parts, strconv.FormatInt(id, 10))
	}
	return strings.Join(parts, ",")
}

func (h *ChannelHandler) listChannelModelMappingImportAccounts(ctx context.Context, groupIDs []int64, platform string) ([]service.Account, error) {
	groupPlatforms := make(map[int64]string, len(groupIDs))
	for _, groupID := range groupIDs {
		group, err := h.adminService.GetGroup(ctx, groupID)
		if err != nil {
			return nil, err
		}
		if group == nil {
			continue
		}
		groupPlatform := service.NormalizeGroupPlatform(group.Platform)
		if groupPlatform == service.PlatformComposite {
			groupPlatform = platform
		}
		groupPlatforms[groupID] = groupPlatform
	}
	filters := service.AccountListFilters{
		GroupIDs: formatChannelMappingImportGroupIDs(groupIDs),
	}
	accounts := make([]service.Account, 0)
	for page := 1; ; page++ {
		batch, total, err := h.adminService.ListAccounts(ctx, page, channelModelMappingImportAccountPageSize, filters, "id", "asc")
		if err != nil {
			return nil, err
		}
		accounts = append(accounts, batch...)
		if len(batch) == 0 || len(accounts) >= int(total) || len(batch) < channelModelMappingImportAccountPageSize {
			break
		}
	}
	filtered := accounts[:0]
	for i := range accounts {
		account := &accounts[i]
		if !channelMappingImportAccountMatchesPlatform(account, platform) {
			continue
		}
		for _, groupID := range account.GroupIDs {
			if groupPlatform, ok := groupPlatforms[groupID]; ok && channelMappingImportAccountMatchesPlatform(account, groupPlatform) {
				filtered = append(filtered, *account)
				break
			}
		}
	}
	return filtered, nil
}

func channelMappingImportAccountMatchesPlatform(account *service.Account, platform string) bool {
	platforms := service.AccountCandidatePlatformsForInterface(platform, service.AccountInterfaceCapabilityText, false)
	if account == nil || !slices.Contains(platforms, account.Platform) {
		return false
	}
	// Native accounts also contribute image and web-backend model inventories.
	return account.Platform == platform || service.AccountCanServeInterface(account, platform, service.AccountInterfaceCapabilityText, true)
}

func (h *AccountHandler) buildImportableModelsForChannelMapping(ctx context.Context, account *service.Account) []availableModelItem {
	if account == nil {
		return []availableModelItem{}
	}
	if account.Platform == service.PlatformKiro {
		items := service.KiroConfiguredModelDescriptorsForAccount(ctx, h.settingService, account)
		return availableModelItemsFromDescriptors(items)
	}
	items := service.AccountAvailableModelDescriptors(ctx, h.settingService, account)
	return availableModelItemsFromDescriptors(items)
}

func (h *ChannelHandler) buildChannelModelMappingImport(ctx context.Context, existing map[string]string, accounts []service.Account) channelModelMappingImportResponse {
	mapping := make(map[string]string, len(existing))
	for key, value := range existing {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		mapping[key] = strings.TrimSpace(value)
	}

	modelSet := make(map[string]struct{})
	accountModelBuilder := &AccountHandler{}
	if h != nil {
		accountModelBuilder.settingService = h.settingService
	}
	for i := range accounts {
		account := accounts[i]
		items := accountModelBuilder.buildImportableModelsForChannelMapping(ctx, &account)
		for _, item := range items {
			id := strings.TrimSpace(item.ID)
			if id == "" {
				continue
			}
			modelSet[id] = struct{}{}
		}
	}
	if len(modelSet) == 0 {
		return channelModelMappingImportResponse{Mapping: mapping, SourceAccountCount: len(accounts)}
	}

	models := make([]string, 0, len(modelSet))
	for model := range modelSet {
		models = append(models, model)
	}
	sort.Strings(models)

	imported := 0
	skipped := 0
	for _, model := range models {
		if _, exists := mapping[model]; exists {
			skipped++
			continue
		}
		mapping[model] = model
		imported++
	}

	return channelModelMappingImportResponse{
		Mapping:            mapping,
		ImportedCount:      imported,
		SkippedCount:       skipped,
		SourceAccountCount: len(accounts),
	}
}
