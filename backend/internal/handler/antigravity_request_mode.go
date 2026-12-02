package handler

import (
	"context"
	"errors"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// antigravityForwarder keeps mode selection after admission and before any upstream work.
type antigravityForwarder interface {
	Forward(context.Context, *gin.Context, *service.Account, []byte, bool) (*service.ForwardResult, error)
	ForwardGemini(context.Context, *gin.Context, *service.Account, string, string, bool, []byte, bool, ...service.ForwardGeminiOption) (*service.ForwardResult, error)
	ForwardAsChatCompletions(context.Context, *gin.Context, *service.Account, []byte, *service.ParsedRequest) (*service.ForwardResult, error)
	ForwardAsResponses(context.Context, *gin.Context, *service.Account, []byte, *service.ParsedRequest) (*service.ForwardResult, error)
}

func antigravityForwardContext(ctx context.Context, account *service.Account, groupID *int64) context.Context {
	if account.UsesAntigravityIDE() {
		return service.WithAntigravityIDEGroupID(ctx, groupID)
	}
	return ctx
}

func (h *GatewayHandler) antigravityForwarder(account *service.Account) antigravityForwarder {
	if account.UsesAntigravityIDE() {
		if h.antigravityIDEGatewayService != nil {
			return h.antigravityIDEGatewayService
		}
		return unavailableAntigravityForwarder{}
	}
	if h.antigravityGatewayService != nil {
		return h.antigravityGatewayService
	}
	return unavailableAntigravityForwarder{}
}

func (h *GatewayHandler) hasAntigravityForwarder(account *service.Account) bool {
	if account.UsesAntigravityIDE() {
		return h.antigravityIDEGatewayService != nil
	}
	return h.antigravityGatewayService != nil
}

type unavailableAntigravityForwarder struct{}

var errAntigravityForwarderUnavailable = errors.New("selected Antigravity request mode is not configured")

func (unavailableAntigravityForwarder) Forward(context.Context, *gin.Context, *service.Account, []byte, bool) (*service.ForwardResult, error) {
	return nil, errAntigravityForwarderUnavailable
}
func (unavailableAntigravityForwarder) ForwardGemini(context.Context, *gin.Context, *service.Account, string, string, bool, []byte, bool, ...service.ForwardGeminiOption) (*service.ForwardResult, error) {
	return nil, errAntigravityForwarderUnavailable
}
func (unavailableAntigravityForwarder) ForwardAsChatCompletions(context.Context, *gin.Context, *service.Account, []byte, *service.ParsedRequest) (*service.ForwardResult, error) {
	return nil, errAntigravityForwarderUnavailable
}
func (unavailableAntigravityForwarder) ForwardAsResponses(context.Context, *gin.Context, *service.Account, []byte, *service.ParsedRequest) (*service.ForwardResult, error) {
	return nil, errAntigravityForwarderUnavailable
}
