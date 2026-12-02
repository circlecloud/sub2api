package admin

import (
	"context"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type virtualGroupAdminService interface {
	List(ctx context.Context) ([]service.VirtualGroup, error)
	Create(ctx context.Context, input service.VirtualGroupInput) (*service.VirtualGroup, error)
	Update(ctx context.Context, id string, input service.VirtualGroupInput) (*service.VirtualGroup, error)
	Delete(ctx context.Context, id string) error
}

type VirtualGroupHandler struct {
	virtualGroupService virtualGroupAdminService
}

func NewVirtualGroupHandler(virtualGroupService *service.VirtualGroupService) *VirtualGroupHandler {
	return &VirtualGroupHandler{virtualGroupService: virtualGroupService}
}

type VirtualGroupRequest struct {
	Name        string  `json:"name"`
	Description string  `json:"description"`
	GroupIDs    []int64 `json:"group_ids"`
	SortOrder   int     `json:"sort_order"`
}

func (r VirtualGroupRequest) toServiceInput() service.VirtualGroupInput {
	return service.VirtualGroupInput{
		Name:        r.Name,
		Description: r.Description,
		GroupIDs:    r.GroupIDs,
		SortOrder:   r.SortOrder,
	}
}

func (h *VirtualGroupHandler) List(c *gin.Context) {
	groups, err := h.virtualGroupService.List(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, groups)
}

func (h *VirtualGroupHandler) Create(c *gin.Context) {
	var req VirtualGroupRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request body")
		return
	}

	group, err := h.virtualGroupService.Create(c.Request.Context(), req.toServiceInput())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Created(c, group)
}

func (h *VirtualGroupHandler) Update(c *gin.Context) {
	id := strings.TrimSpace(c.Param("id"))
	if id == "" {
		response.BadRequest(c, "Invalid virtual group ID")
		return
	}

	var req VirtualGroupRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request body")
		return
	}

	group, err := h.virtualGroupService.Update(c.Request.Context(), id, req.toServiceInput())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, group)
}

func (h *VirtualGroupHandler) Delete(c *gin.Context) {
	id := strings.TrimSpace(c.Param("id"))
	if id == "" {
		response.BadRequest(c, "Invalid virtual group ID")
		return
	}

	if err := h.virtualGroupService.Delete(c.Request.Context(), id); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, nil)
}
