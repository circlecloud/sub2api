package admin

import (
	"context"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/kiro"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type batchAvailableModelsRequest struct {
	AccountIDs []int64 `json:"account_ids"`
}

type batchAvailableModelsResponse struct {
	Count                  int                                `json:"count"`
	SignatureCount         int                                `json:"signature_count"`
	Models                 []availableModelItem               `json:"models"`
	RepresentativeAccounts []availableModelRepresentativeItem `json:"representative_accounts"`
}

type availableModelItem struct {
	ID          string `json:"id"`
	Type        string `json:"type"`
	DisplayName string `json:"display_name"`
	CreatedAt   string `json:"created_at"`
}

type availableModelRepresentativeItem struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Type     string `json:"type"`
}

type accountModelProjectionReader interface {
	GetAccountsModelProjectionByIDs(ctx context.Context, ids []int64) ([]*service.Account, error)
}

type kiroLiveModelService interface {
	FetchAvailableModelsForAccount(ctx context.Context, account *service.Account) ([]kiro.Model, error)
}

func (h *AccountHandler) SetKiroModelService(kiroModelService kiroLiveModelService) {
	h.kiroModelService = kiroModelService
}

func (h *AccountHandler) SetSettingService(settingService *service.SettingService) {
	if h == nil {
		return
	}
	h.settingService = settingService
}

func (h *AccountHandler) GetBatchAvailableModels(c *gin.Context) {
	var req batchAvailableModelsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	normalizedIDs := normalizePositiveAccountIDs(req.AccountIDs)
	if len(normalizedIDs) == 0 {
		response.BadRequest(c, "account_ids is required")
		return
	}

	accounts, err := h.getAccountsForAvailableModels(c.Request.Context(), normalizedIDs)
	if err != nil {
		response.InternalError(c, "Failed to load accounts: "+err.Error())
		return
	}
	if len(accounts) == 0 {
		response.BadRequest(c, "No valid accounts found")
		return
	}

	ctx := service.WithAdminAccountModelRequestSnapshot(c.Request.Context())
	accounts = service.ProjectAccountsForModelInventory(ctx, h.settingService, accounts, h.adminService.GetAccount)
	siwcPlans := h.projectSIWCAdminModelPlans(ctx, accounts)
	buckets := make([][]availableModelItem, 0)
	representatives := make([]availableModelRepresentativeItem, 0)
	seenSignatures := make(map[string]struct{}, len(accounts))
	for _, account := range accounts {
		if account == nil || account.ID <= 0 {
			continue
		}
		siwc := account.IsOpenAISiwc()
		plan := siwcPlans[account.ID]
		var signature string
		if siwc {
			signature = service.SIWCModelAvailableSignatureForPlan(account, plan)
		} else {
			signature = service.AccountAvailableModelsSignature(account)
		}
		if _, ok := seenSignatures[signature]; ok {
			continue
		}
		seenSignatures[signature] = struct{}{}
		var items []service.AvailableModelDescriptor
		if siwc {
			items = service.SIWCModelAvailableDescriptorsForPlan(ctx, h.settingService, account, plan)
		} else {
			items, err = service.AccountDiscoveryModelDescriptors(ctx, h.settingService, account)
			if err != nil {
				response.InternalError(c, "Failed to load model directory: "+err.Error())
				return
			}
		}
		buckets = append(buckets, availableModelItemsFromDescriptors(items))
		representatives = append(representatives, availableModelRepresentativeItem{
			ID:       account.ID,
			Name:     strings.TrimSpace(account.Name),
			Platform: strings.TrimSpace(account.Platform),
			Type:     strings.TrimSpace(account.Type),
		})
	}

	response.Success(c, batchAvailableModelsResponse{
		Count:                  len(accounts),
		SignatureCount:         len(buckets),
		Models:                 intersectAvailableModels(buckets),
		RepresentativeAccounts: representatives,
	})
}

func (h *AccountHandler) getAccountsForAvailableModels(ctx context.Context, ids []int64) ([]*service.Account, error) {
	if reader, ok := h.adminService.(accountModelProjectionReader); ok {
		return reader.GetAccountsModelProjectionByIDs(ctx, ids)
	}
	return h.adminService.GetAccountsByIDs(ctx, ids)
}

// projectSIWCAdminModelPlans loads the parent plans visible to this admin request.
func (h *AccountHandler) projectSIWCAdminModelPlans(ctx context.Context, accounts []*service.Account) map[int64]string {
	var shadows []*service.Account
	for _, account := range accounts {
		if account.IsSIWCShadow() && canReadShadowAccount(ctx, "accounts.read", account) {
			shadows = append(shadows, account)
		}
	}
	if len(shadows) == 0 {
		return nil
	}
	parents := h.loadShadowRuntimeParents(ctx, shadows)
	plans := make(map[int64]string, len(shadows))
	for _, account := range shadows {
		parent := parents[*account.ParentAccountID]
		if canReadOpenAIShadowParent(ctx, parent) && canReadOpenAIShadowParentIdentity(ctx, account, parent) {
			plans[account.ID] = parent.GetOpenAIPlanType()
		}
	}
	return plans
}

func normalizePositiveAccountIDs(ids []int64) []int64 {
	if len(ids) == 0 {
		return []int64{}
	}
	out := make([]int64, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func (h *AccountHandler) buildAvailableModelsForAccount(account *service.Account) []availableModelItem {
	if account == nil {
		return []availableModelItem{}
	}
	items := service.AccountAvailableModelDescriptors(context.Background(), h.settingService, account)
	return availableModelItemsFromDescriptors(items)
}

func availableModelItemsFromDescriptors(items []service.AvailableModelDescriptor) []availableModelItem {
	out := make([]availableModelItem, 0, len(items))
	for _, item := range items {
		out = append(out, availableModelItem{
			ID:          strings.TrimSpace(item.ID),
			Type:        item.Type,
			DisplayName: item.DisplayName,
			CreatedAt:   item.CreatedAt,
		})
	}
	return out
}

func intersectAvailableModels(groups [][]availableModelItem) []availableModelItem {
	if len(groups) == 0 {
		return []availableModelItem{}
	}
	result := make([]availableModelItem, 0, len(groups[0]))
	for _, item := range groups[0] {
		if strings.TrimSpace(item.ID) == "" {
			continue
		}
		presentInAll := true
		for _, group := range groups[1:] {
			if !containsAvailableModel(group, item.ID) {
				presentInAll = false
				break
			}
		}
		if presentInAll {
			result = append(result, item)
		}
	}
	return result
}

func containsAvailableModel(group []availableModelItem, id string) bool {
	for _, item := range group {
		if item.ID == id {
			return true
		}
	}
	return false
}
