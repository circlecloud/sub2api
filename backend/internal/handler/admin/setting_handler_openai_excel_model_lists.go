package admin

import (
	"context"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type openAIExcelModelListService interface {
	SearchCandidates(context.Context, string, string) ([]service.OpenAIModelListAccountCandidate, error)
	Sync(context.Context, string, int64) ([]string, error)
}

func (h *SettingHandler) SetOpenAIExcelModelListService(s openAIExcelModelListService) {
	h.openAIExcelModelListService = s
}

func (h *SettingHandler) SearchOpenAIExcelModelListAccounts(c *gin.Context) {
	tier := service.NormalizeOpenAIModelListTier(c.Query("tier"))
	if tier == "" {
		response.BadRequest(c, "tier must be free or paid")
		return
	}
	if h.openAIExcelModelListService == nil {
		response.InternalError(c, "Excel model discovery is not configured")
		return
	}
	items, err := h.openAIExcelModelListService.SearchCandidates(c.Request.Context(), tier, c.Query("q"))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, openAIModelListAccountCandidatesToDTO(items))
}

func (h *SettingHandler) SyncOpenAIExcelModelList(c *gin.Context) {
	var req SyncOpenAIModelListRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid model sync request")
		return
	}
	tier := service.NormalizeOpenAIModelListTier(req.Tier)
	if tier == "" || req.AccountID <= 0 {
		response.BadRequest(c, "A valid tier and account_id are required")
		return
	}
	if h.openAIExcelModelListService == nil {
		response.InternalError(c, "Excel model discovery is not configured")
		return
	}
	models, err := h.openAIExcelModelListService.Sync(c.Request.Context(), tier, req.AccountID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"tier": tier, "models": models})
}
