package handler

import (
	"context"
	"errors"

	"github.com/Wei-Shaw/sub2api/internal/exceldashboard"
	"github.com/gin-gonic/gin"
)

// HasExcelDashboardCandidate checks the group inventory for a pre-routing parse failure.
func (h *OpenAIGatewayHandler) HasExcelDashboardCandidate(ctx context.Context, groupID int64) bool {
	return h != nil && h.gatewayService.HasExcelDashboardCandidate(ctx, groupID)
}

func recordExcelDashboardOutputValidation(c *gin.Context, path, message string) {
	if c.Request != nil && exceldashboard.Enabled(c.Request.Context()) {
		exceldashboard.RecordError(c.Request.Context(), exceldashboard.Error{
			Stage: "request.function_call_output", Err: errors.New(message), Path: path,
		})
	}
}
