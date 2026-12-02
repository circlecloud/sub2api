package routes

import (
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// excelDashboardCandidates runs before body parsing and after gateway authentication.
func excelDashboardCandidates(wrap func(gin.HandlerFunc) gin.HandlerFunc, next gin.HandlerFunc) gin.HandlerFunc {
	observe := wrap(next)
	return func(c *gin.Context) {
		if c.Request.Method == http.MethodPost && isExcelDashboardRoute(c) {
			observe(c)
			return
		}
		next(c)
	}
}

func isExcelDashboardRoute(c *gin.Context) bool {
	switch c.FullPath() {
	case "/responses", "/v1/responses", "/backend-api/codex/responses",
		"/chat/completions", "/v1/chat/completions",
		"/messages", "/v1/messages", "/messages/count_tokens", "/v1/messages/count_tokens":
		return true
	case "/responses/*subpath", "/v1/responses/*subpath", "/backend-api/codex/responses/*subpath":
		return service.IsForwardableOpenAIResponsesRequestPath(c)
	default:
		return false
	}
}
