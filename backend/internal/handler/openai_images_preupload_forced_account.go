package handler

import (
	"context"
	"fmt"
	"net/http"

	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func openAIImagePreuploadOwner(subject middleware2.AuthSubject) string {
	return fmt.Sprintf("user:%d", subject.UserID)
}

func (h *OpenAIGatewayHandler) selectForcedOpenAIImageAccount(ctx context.Context, groupID *int64, accountID int64) (*service.AccountSelectionResult, service.OpenAIAccountScheduleDecision, error) {
	if h == nil || h.gatewayService == nil {
		decision := service.OpenAIAccountScheduleDecision{
			Layer:             "openai_image_preupload_binding",
			SelectedAccountID: accountID,
			FailureReason:     "gateway_service_missing",
			FailureDetail:     "OpenAI gateway service is unavailable",
		}
		return nil, decision, service.WithOpenAIAccountSelectionDecision(service.ErrNoAvailableAccounts, decision)
	}
	return h.gatewayService.SelectForcedOpenAIImageAccount(ctx, groupID, accountID)
}

func (h *OpenAIGatewayHandler) handleOpenAIImagePreuploadBindingError(c *gin.Context, err error, streamStarted bool) {
	status, errType := service.OpenAIImagePreuploadErrorStatusAndType(err)
	if status == http.StatusOK {
		status = http.StatusBadGateway
	}
	if errType == "" {
		errType = "api_error"
	}
	h.handleStreamingAwareError(c, status, errType, err.Error(), streamStarted)
}
