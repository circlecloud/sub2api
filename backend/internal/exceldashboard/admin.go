package exceldashboard

import (
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/gin-gonic/gin"
)

// RegisterAdminRoutes mounts read-only endpoints on an existing authenticated administrator group.
func (s *Store) RegisterAdminRoutes(group gin.IRouter) {
	if s == nil {
		return
	}
	dashboard := group.Group("/excel-dashboard", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Next()
	})
	dashboard.GET("", s.listHTTP)
	dashboard.GET("/:id", s.detailHTTP)
	dashboard.GET("/:id/body/:kind", s.bodyHTTP)
	dashboard.GET("/:id/body/:kind/display", s.requestDisplayHTTP)
	dashboard.GET("/:id/body/:kind/attachments/:attachment", s.requestDisplayHTTP)
	s.registerLiveRoutes(dashboard)
}

func (s *Store) listHTTP(c *gin.Context) {
	view := c.DefaultQuery("view", "all")
	if view != "all" && view != "errors" {
		response.BadRequest(c, "invalid Excel dashboard view")
		return
	}
	page, _ := strconv.Atoi(c.Query("page"))
	pageSize, _ := strconv.Atoi(c.Query("page_size"))
	result, err := s.List(c.Request.Context(), view == "errors", c.Query("request_id"), page, pageSize)
	if err != nil {
		response.Error(c, http.StatusInternalServerError, "could not list Excel requests")
		return
	}
	response.Success(c, result)
}

func (s *Store) detailHTTP(c *gin.Context) {
	detail, err := s.Detail(c.Request.Context(), c.Param("id"))
	if errors.Is(err, ErrNotFound) {
		response.NotFound(c, "Excel request not found")
		return
	}
	if err != nil {
		response.Error(c, http.StatusInternalServerError, "could not read Excel request")
		return
	}
	response.Success(c, detail)
}

func (s *Store) bodyHTTP(c *gin.Context) {
	attempt, err := strconv.Atoi(c.DefaultQuery("attempt", "0"))
	if err != nil || attempt < 0 {
		response.BadRequest(c, "invalid Excel request attempt")
		return
	}
	kind := c.Param("kind")
	body, stream, err := s.OpenBody(c.Request.Context(), c.Param("id"), kind, attempt)
	if errors.Is(err, ErrNotFound) {
		response.NotFound(c, "Excel request body not found")
		return
	}
	if err != nil {
		response.Error(c, http.StatusInternalServerError, "could not open Excel request body")
		return
	}
	defer stream.Close()
	c.Header("Content-Type", "application/octet-stream")
	c.Header("Content-Disposition", `attachment; filename="`+bodyName(kind, attempt)+`"`)
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Length", strconv.FormatInt(body.StoredSize, 10))
	c.Status(http.StatusOK)
	_, _ = io.Copy(c.Writer, stream)
}
