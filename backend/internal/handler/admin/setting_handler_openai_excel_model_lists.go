package admin

import (
	"context"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type openAISettingsModelListService interface {
	SearchCandidates(context.Context, string, string) ([]service.OpenAIModelListAccountCandidate, error)
	Sync(context.Context, string, int64) ([]string, error)
}

func (h *SettingHandler) SetOpenAIExcelModelListService(s openAISettingsModelListService) {
	h.openAIExcelModelListService = s
}

func (h *SettingHandler) SetOpenAISIWCModelListService(s openAISettingsModelListService) {
	h.openAISIWCModelListService = s
}

func (h *SettingHandler) SearchOpenAIExcelModelListAccounts(c *gin.Context) {
	searchOpenAISettingsModelListAccounts(c, h.openAIExcelModelListService, "Excel")
}

func (h *SettingHandler) SyncOpenAIExcelModelList(c *gin.Context) {
	syncOpenAISettingsModelList(c, h.openAIExcelModelListService, "Excel")
}

func (h *SettingHandler) SearchOpenAISIWCModelListAccounts(c *gin.Context) {
	searchOpenAISettingsModelListAccounts(c, h.openAISIWCModelListService, "SIWC")
}

func (h *SettingHandler) SyncOpenAISIWCModelList(c *gin.Context) {
	syncOpenAISettingsModelList(c, h.openAISIWCModelListService, "SIWC")
}

func searchOpenAISettingsModelListAccounts(c *gin.Context, svc openAISettingsModelListService, source string) {
	tier := service.NormalizeOpenAIModelListTier(c.Query("tier"))
	if tier == "" {
		response.BadRequest(c, "tier must be free or paid")
		return
	}
	if svc == nil {
		response.InternalError(c, source+" model discovery is not configured")
		return
	}
	items, err := svc.SearchCandidates(c.Request.Context(), tier, c.Query("q"))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, openAIModelListAccountCandidatesToDTO(items))
}

func syncOpenAISettingsModelList(c *gin.Context, svc openAISettingsModelListService, source string) {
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
	if svc == nil {
		response.InternalError(c, source+" model discovery is not configured")
		return
	}
	models, err := svc.Sync(c.Request.Context(), tier, req.AccountID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"tier": tier, "models": models})
}
