package admin

import (
	"context"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type googleModelListService interface {
	SearchCandidates(ctx context.Context, tier, q string) ([]service.GoogleModelListAccountCandidate, error)
	Sync(ctx context.Context, tier string, accountID int64) (*service.GoogleSettings, error)
}

type GoogleModelListAccountCandidateDTO struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Email    string `json:"email"`
	PlanType string `json:"plan_type"`
	Type     string `json:"type"`
	Status   string `json:"status"`
}

type SyncGoogleModelListRequest struct {
	Tier      string `json:"tier"`
	AccountID int64  `json:"account_id"`
}

func (h *SettingHandler) SetGoogleModelListService(svc googleModelListService) {
	if h != nil {
		h.googleModelListService = svc
	}
}

func (h *SettingHandler) SearchGoogleModelListAccounts(c *gin.Context) {
	rawTier := strings.TrimSpace(c.Query("tier"))
	tier := service.NormalizeGoogleModelListTier(rawTier)
	if rawTier != "" && tier == "" {
		response.BadRequest(c, "tier must be free or paid")
		return
	}
	if h == nil || h.googleModelListService == nil {
		response.InternalError(c, "Google model list account search dependencies are not configured")
		return
	}
	items, err := h.googleModelListService.SearchCandidates(c.Request.Context(), tier, strings.TrimSpace(c.Query("q")))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := make([]GoogleModelListAccountCandidateDTO, 0, len(items))
	for _, item := range items {
		out = append(out, GoogleModelListAccountCandidateDTO{
			ID: item.ID, Name: item.Name, Email: item.Email, PlanType: item.PlanType,
			Type: item.Type, Status: item.Status,
		})
	}
	response.Success(c, out)
}

func (h *SettingHandler) SyncGoogleModelList(c *gin.Context) {
	var req SyncGoogleModelListRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	tier := service.NormalizeGoogleModelListTier(req.Tier)
	if tier == "" {
		response.BadRequest(c, "tier must be free or paid")
		return
	}
	if req.AccountID <= 0 {
		response.BadRequest(c, "account_id is required")
		return
	}
	if h == nil || h.googleModelListService == nil {
		response.InternalError(c, "Google model list sync dependencies are not configured")
		return
	}
	settings, err := h.googleModelListService.Sync(c.Request.Context(), tier, req.AccountID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, settings)
}
