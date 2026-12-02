package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// GetGroupModels lists public models for a group the user can bind.
// GET /api/v1/groups/:id/models
func (h *GatewayHandler) GetGroupModels(c *gin.Context) {
	ctx := c.Request.Context()
	if ctx.Err() != nil {
		return
	}

	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	groupID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || groupID <= 0 {
		response.BadRequest(c, "Invalid group ID")
		return
	}

	h.respondAvailableGroupModels(c, subject.UserID, groupID)
}

// GetAdminUserAvailableGroups lists groups the target user can currently bind.
// GET /api/v1/admin/users/:id/groups/available
func (h *GatewayHandler) GetAdminUserAvailableGroups(c *gin.Context) {
	ctx := c.Request.Context()
	if ctx.Err() != nil {
		return
	}

	userID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || userID <= 0 {
		response.BadRequest(c, "Invalid user ID")
		return
	}

	groups, err := h.apiKeyService.GetAvailableGroups(ctx, userID)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	out := make([]dto.Group, 0, len(groups))
	for i := range groups {
		out = append(out, *dto.GroupFromService(&groups[i]).Localized(c.GetHeader("Accept-Language")))
	}
	response.Success(c, out)
}

// GetAdminUserGroupModels lists public models using the target user's groups.
// GET /api/v1/admin/users/:id/groups/:group_id/models
func (h *GatewayHandler) GetAdminUserGroupModels(c *gin.Context) {
	if c.Request.Context().Err() != nil {
		return
	}

	userID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || userID <= 0 {
		response.BadRequest(c, "Invalid user ID")
		return
	}
	groupID, err := strconv.ParseInt(c.Param("group_id"), 10, 64)
	if err != nil || groupID <= 0 {
		response.BadRequest(c, "Invalid group ID")
		return
	}

	h.respondAvailableGroupModels(c, userID, groupID)
}

func (h *GatewayHandler) respondAvailableGroupModels(c *gin.Context, userID, groupID int64) {
	ctx := c.Request.Context()
	groups, err := h.apiKeyService.GetAvailableGroups(ctx, userID)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	for i := range groups {
		group := &groups[i]
		if group.ID != groupID {
			continue
		}

		catalog, _, err := h.groupModelsCatalog(ctx, group, group.Platform, groupModelsDiscovery)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		models, err := modelIDsFromGroupCatalog(catalog)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		response.Success(c, gin.H{"group_id": groupID, "models": models})
		return
	}

	response.NotFound(c, "Group not found")
}

func modelIDsFromGroupCatalog(catalog *service.OpenAIModelsResponse) ([]string, error) {
	invalidCatalog := infraerrors.New(http.StatusBadGateway, "", "Invalid model catalogue")
	if catalog == nil {
		return nil, invalidCatalog
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(catalog.Body, &envelope); err != nil {
		return nil, invalidCatalog.WithCause(err)
	}
	data := bytes.TrimSpace(envelope["data"])
	if len(data) == 0 || data[0] != '[' {
		return nil, invalidCatalog
	}
	var entries []map[string]json.RawMessage
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, invalidCatalog.WithCause(err)
	}
	models := make([]string, 0, len(entries))
	for _, entry := range entries {
		var id string
		if err := json.Unmarshal(entry["id"], &id); err != nil || strings.TrimSpace(id) == "" {
			return nil, invalidCatalog
		}
		models = append(models, id)
	}
	return models, nil
}
