package routes

import (
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/exceldashboard"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// excelDashboardCandidates runs before body parsing and after gateway authentication.
func excelDashboardCandidates(wrap func(gin.HandlerFunc) gin.HandlerFunc, next gin.HandlerFunc, settings *service.SettingService) gin.HandlerFunc {
	observe := wrap(next)
	return func(c *gin.Context) {
		possible := excelDashboardRouteKinds(c)
		if possible != 0 {
			ctx := c.Request.Context()
			text, image := settings.GetOpenAIExcelCaptureSettings(ctx)
			var enabled exceldashboard.CaptureKind
			if text {
				enabled |= exceldashboard.CaptureText
			}
			if image {
				enabled |= exceldashboard.CaptureImage
			}
			if allowed := possible & enabled; allowed != 0 {
				c.Request = c.Request.WithContext(exceldashboard.WithCaptureKinds(ctx, allowed))
				observe(c)
				return
			}
		}
		next(c)
	}
}

func excelDashboardRouteKinds(c *gin.Context) exceldashboard.CaptureKind {
	if c.Request.Method != http.MethodPost {
		return 0
	}
	switch c.FullPath() {
	case "/images/generations", "/v1/images/generations", "/images/edits", "/v1/images/edits",
		"/images/generations/async", "/v1/images/generations/async", "/images/edits/async", "/v1/images/edits/async":
		return exceldashboard.CaptureImage
	case "/responses", "/v1/responses", "/backend-api/codex/responses", "/chat/completions", "/v1/chat/completions":
		return exceldashboard.CaptureText | exceldashboard.CaptureImage
	case "/messages", "/v1/messages", "/messages/count_tokens", "/v1/messages/count_tokens":
		return exceldashboard.CaptureText
	case "/responses/*subpath", "/v1/responses/*subpath", "/backend-api/codex/responses/*subpath":
		if service.IsForwardableOpenAIResponsesRequestPath(c) {
			if service.IsOpenAIResponsesInputTokensRequestPath(c) || service.IsOpenAIResponsesCompactPath(c) {
				return exceldashboard.CaptureText
			}
			return exceldashboard.CaptureText | exceldashboard.CaptureImage
		}
	}
	return 0
}
