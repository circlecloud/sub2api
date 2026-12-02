package admin

import (
	"context"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type GoogleQuotaBucketFetcher interface {
	Fetch(ctx context.Context, accountID int64) (*service.GoogleQuotaBucketFetchResult, error)
}

func (h *SettingHandler) SetGoogleQuotaBucketService(svc GoogleQuotaBucketFetcher) {
	h.googleQuotaBucketService = svc
}

func (h *SettingHandler) FetchGoogleQuotaBuckets(c *gin.Context) {
	var request struct {
		AccountID int64 `json:"account_id" binding:"required,gt=0"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		response.BadRequest(c, "account_id must be a positive integer")
		return
	}
	if h == nil || h.googleQuotaBucketService == nil {
		response.InternalError(c, "Google quota bucket dependencies are not configured")
		return
	}
	result, err := h.googleQuotaBucketService.Fetch(c.Request.Context(), request.AccountID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, result)
}
