package handler

import (

	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)


func shouldReplayOpenAIAccountSlotWaitError(decision service.OpenAIAccountScheduleDecision, err error) bool {
	if !errors.Is(err, service.ErrNoAvailableAccounts) {
		return false
	}
	failureReason := strings.TrimSpace(decision.FailureReason)
	if typedReason, _, ok := service.OpenAIAccountSelectionFailure(err); ok {
		failureReason = typedReason
	}
	switch failureReason {
	case "", errorReasonNoAvailableAccounts, "all_excluded":
		return true
	default:
		return false
	}
}
