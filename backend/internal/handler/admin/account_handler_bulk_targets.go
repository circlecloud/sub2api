package admin

import (
	"net/http"


	"github.com/Wei-Shaw/sub2api/internal/pkg/response"

	"github.com/gin-gonic/gin"
)

type bulkUpdateTargetRequest struct {
	AccountIDs []int64                   `json:"account_ids"`
	Filters    *BulkUpdateAccountFilters `json:"filters"`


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
