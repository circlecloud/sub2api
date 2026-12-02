package admin

import (
	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/gin-gonic/gin"
)

func (h *SettingHandler) GetIDEExtensionSettings(c *gin.Context) {
	keywords := h.settingService.GetIDEExtensionEventUserAgentKeywords(c.Request.Context())
	response.Success(c, dto.IDEExtensionSettings{EventUserAgentKeywords: keywords, BlockUpstreamEvents: h.settingService.IsIDEExtensionUpstreamEventsBlocked(c.Request.Context())})
}

func (h *SettingHandler) UpdateIDEExtensionSettings(c *gin.Context) {
	var req struct {
		EventUserAgentKeywords []string `json:"event_user_agent_keywords"`
		BlockUpstreamEvents    *bool    `json:"block_upstream_events"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	keywords, err := h.settingService.UpdateIDEExtensionEventUserAgentKeywords(c.Request.Context(), req.EventUserAgentKeywords)
	if err == nil && req.BlockUpstreamEvents != nil {
		err = h.settingService.UpdateIDEExtensionUpstreamEventsBlock(c.Request.Context(), *req.BlockUpstreamEvents)
	}
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, dto.IDEExtensionSettings{EventUserAgentKeywords: keywords, BlockUpstreamEvents: h.settingService.IsIDEExtensionUpstreamEventsBlocked(c.Request.Context())})
}
