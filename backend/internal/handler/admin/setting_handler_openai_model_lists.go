package admin

import (
	"context"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type openAIModelListService interface {
	SearchCandidates(ctx context.Context, tier, q string) ([]service.OpenAIModelListAccountCandidate, error)
	Sync(ctx context.Context, tier string, accountID int64) (*service.OpenAIModelListSettings, error)
}

type OpenAIModelListAccountCandidateDTO struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Email    string `json:"email"`
	PlanType string `json:"plan_type"`
	Type     string `json:"type"`
	Status   string `json:"status"`
}

type SyncOpenAIModelListRequest struct {
	Tier      string `json:"tier"`
	AccountID int64  `json:"account_id"`
}

func (h *SettingHandler) SetOpenAIModelListService(openAIModelListService openAIModelListService) {
	if h == nil {
		return
	}
	h.openAIModelListService = openAIModelListService
}

func (h *SettingHandler) SearchOpenAIModelListAccounts(c *gin.Context) {
	tier := service.NormalizeOpenAIModelListTier(c.Query("tier"))
	if tier == "" {
		response.BadRequest(c, "tier must be free or paid")
		return
	}
	if h == nil || h.openAIModelListService == nil {
		response.InternalError(c, "OpenAI model list account search dependencies are not configured")
		return
	}

	items, err := h.openAIModelListService.SearchCandidates(c.Request.Context(), tier, strings.TrimSpace(c.Query("q")))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, openAIModelListAccountCandidatesToDTO(items))
}

func (h *SettingHandler) SyncOpenAIModelList(c *gin.Context) {
	var req SyncOpenAIModelListRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	tier := service.NormalizeOpenAIModelListTier(req.Tier)
	if tier == "" {
		response.BadRequest(c, "tier must be free or paid")
		return
	}
	if req.AccountID <= 0 {
		response.BadRequest(c, "account_id is required")
		return
	}
	if h == nil || h.openAIModelListService == nil || h.settingService == nil {
		response.InternalError(c, "OpenAI model list sync dependencies are not configured")
		return
	}

	modelLists, err := h.openAIModelListService.Sync(c.Request.Context(), tier, req.AccountID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	payload, err := h.openAISettingsDTOWithModelLists(c.Request.Context(), modelLists)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, payload)
}

func openAIModelListAccountCandidatesToDTO(items []service.OpenAIModelListAccountCandidate) []OpenAIModelListAccountCandidateDTO {
	out := make([]OpenAIModelListAccountCandidateDTO, 0, len(items))
	for _, item := range items {
		out = append(out, OpenAIModelListAccountCandidateDTO{
			ID:       item.ID,
			Name:     item.Name,
			Email:    item.Email,
			PlanType: item.PlanType,
			Type:     item.Type,
			Status:   item.Status,
		})
	}
	return out
}

func (h *SettingHandler) openAISettingsDTOWithModelLists(ctx context.Context, modelLists *service.OpenAIModelListSettings) (dto.OpenAISettings, error) {
	settings, err := h.settingService.GetAllSettings(ctx)
	if err != nil {
		return dto.OpenAISettings{}, err
	}
	payload := buildOpenAISettingsDTO(settings)
	applyOpenAIModelListSettingsToDTO(&payload, modelLists)
	return payload, nil
}
