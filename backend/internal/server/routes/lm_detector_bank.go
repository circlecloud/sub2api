package routes

import (
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/gin-gonic/gin"
)

// The caller supplies the authenticated, audited administrator group.
func registerLMDetectorBankRoutes(admin *gin.RouterGroup, h *handler.Handlers) {
	bank := admin.Group("/openai/intelligence/bank")
	bank.GET("", h.Admin.LMDetectorBank.Status)
	bank.POST("", h.Admin.LMDetectorBank.Update)
	bank.POST("/import", h.Admin.LMDetectorBank.Import)
}
