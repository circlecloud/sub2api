package admin

import (
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"

	"github.com/gin-gonic/gin"
)

type bulkUpdateTargetRequest struct {
	AccountIDs []int64                   `json:"account_ids"`
	Filters    *BulkUpdateAccountFilters `json:"filters"`

	ShadowType accountShadowTypeFilter `json:"shadow_type"`

	Platform          string `json:"platform"`
	Type              string `json:"type"`
	Status            string `json:"status"`
	OpenAIPlanType    string `json:"openai_plan_type"`
	Group             string `json:"group"`
	GroupExclude      string `json:"group_exclude"`
	GroupMatch        string `json:"group_match"`
	GroupExact        bool   `json:"group_exact"`
	Exact             bool   `json:"exact"`
	Search            string `json:"search"`
	PrivacyMode       string `json:"privacy_mode"`
	HasRefreshToken   string `json:"has_refresh_token"`
	LastUsedFilter    string `json:"last_used_filter"`
	LastUsedStartDate string `json:"last_used_start_date"`
	LastUsedEndDate   string `json:"last_used_end_date"`
	Timezone          string `json:"timezone"`
}

func (r bulkUpdateTargetRequest) filter() *BulkUpdateAccountFilters {
	if r.Filters != nil {
		return r.Filters
	}
	return &BulkUpdateAccountFilters{
		ShadowType:        r.ShadowType,
		Platform:          r.Platform,
		Type:              r.Type,
		Status:            r.Status,
		OpenAIPlanType:    r.OpenAIPlanType,
		Group:             r.Group,
		GroupExclude:      r.GroupExclude,
		GroupMatch:        r.GroupMatch,
		GroupExact:        r.GroupExact,
		Exact:             r.Exact,
		Search:            r.Search,
		PrivacyMode:       r.PrivacyMode,
		HasRefreshToken:   r.HasRefreshToken,
		LastUsedFilter:    r.LastUsedFilter,
		LastUsedStartDate: r.LastUsedStartDate,
		LastUsedEndDate:   r.LastUsedEndDate,
		Timezone:          r.Timezone,
	}
}

func (h *AccountHandler) PreviewBulkUpdateTargets(c *gin.Context) {
	var req bulkUpdateTargetRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	if req.AccountIDs != nil {
		response.BadRequest(c, "account_ids is supported only by bulk-update/resolve")
		return
	}
	filter, err := toServiceBulkUpdateAccountFilters(req.filter())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if filter == nil {
		response.BadRequest(c, "filters is required")
		return
	}

	preview, err := h.adminService.PreviewBulkUpdateTargets(c.Request.Context(), *filter)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	c.JSON(http.StatusOK, preview)
}

func (h *AccountHandler) ResolveBulkUpdateTargets(c *gin.Context) {
	var req bulkUpdateTargetRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	if req.AccountIDs != nil {
		if len(req.AccountIDs) == 0 || req.Filters != nil || *req.filter() != (BulkUpdateAccountFilters{}) {
			response.BadRequest(c, "provide non-empty account_ids or filters, not both")
			return
		}
		accounts, err := h.adminService.GetAccountsByIDs(c.Request.Context(), req.AccountIDs)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		byID := make(map[int64]*service.Account, len(accounts))
		for _, account := range accounts {
			if account != nil {
				byID[account.ID] = account
			}
		}
		items := make([]service.BulkAccountTargetRef, 0, len(req.AccountIDs))
		for _, id := range req.AccountIDs {
			account := byID[id]
			if id <= 0 || account == nil {
				response.ErrorFrom(c, service.ErrAccountNotFound)
				return
			}
			items = append(items, service.BulkAccountTargetRef{ID: account.ID, Platform: account.Platform, Type: account.Type,
				ParentAccountID: account.ParentAccountID, QuotaDimension: account.QuotaDimensionOrDefault(), UpstreamProtocol: account.UpstreamProtocolOrDefault()})
		}
		c.JSON(http.StatusOK, gin.H{"items": items, "total": len(items)})
		return
	}
	filter, err := toServiceBulkUpdateAccountFilters(req.filter())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if filter == nil {
		response.BadRequest(c, "filters is required")
		return
	}

	items, err := h.adminService.ResolveBulkUpdateTargets(c.Request.Context(), *filter)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "total": len(items)})
}
