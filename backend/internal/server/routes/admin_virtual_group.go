package routes

import (
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/gin-gonic/gin"
)

func registerVirtualGroupRoutes(admin *gin.RouterGroup, h *handler.Handlers) {
	virtualGroups := admin.Group("/virtual-groups")
	{
		virtualGroups.GET("", h.Admin.VirtualGroup.List)
		virtualGroups.POST("", h.Admin.VirtualGroup.Create)
		virtualGroups.PUT("/:id", h.Admin.VirtualGroup.Update)
		virtualGroups.DELETE("/:id", h.Admin.VirtualGroup.Delete)
	}
}
