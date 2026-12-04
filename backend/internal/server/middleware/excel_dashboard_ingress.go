package middleware

import (
	"context"
	"errors"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/exceldashboard"
	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/jsonvalidation"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

const (
	excelDashboardCandidateCheckKey = "excel_dashboard_candidate_check"
	excelDashboardSyntaxKey         = "excel_dashboard_ingress_syntax"
	excelDashboardIngressKindKey    = "excel_dashboard_ingress_kind"
)

func excelDashboardIngressKind(c *gin.Context, body []byte) exceldashboard.CaptureKind {
	route := strings.TrimPrefix(strings.TrimPrefix(c.FullPath(), "/backend-api/codex"), "/v1")
	switch route {
	case "/images/generations", "/images/edits", "/images/generations/async", "/images/edits/async":
		return exceldashboard.CaptureImage
	case "/responses", "/responses/*subpath", "/chat/completions":
		if service.IsOpenAIResponsesInputTokensRequestPath(c) || service.IsOpenAIResponsesCompactPath(c) {
			break
		}
		if service.IsExcelDashboardImageIngress(body, route != "/chat/completions") {
			return exceldashboard.CaptureImage
		}
	}
	return exceldashboard.CaptureText
}

func excelDashboardSyntaxContext(c *gin.Context) context.Context {
	ctx := c.Request.Context()
	if _, ok := c.Get(excelDashboardCandidateCheckKey); !ok {
		return ctx
	}
	return jsonvalidation.WithSyntaxObserver(ctx, func(err error, offset int64) {
		c.Set(excelDashboardSyntaxKey, exceldashboard.Error{Err: err, Offset: offset})
	})
}

func recordExcelDashboardBodyReadError(c *gin.Context, err error) {
	var readErr *httputil.RequestBodyReadError
	var bytesRead int64
	if errors.As(err, &readErr) {
		bytesRead = readErr.BytesRead
	}
	exceldashboard.SetClientRequestReadFailure(c.Request.Context(), bytesRead)
}

// RecordExcelDashboardIngressError is called only by concrete parser or
// parameter validation failures that occur before account selection.
func RecordExcelDashboardIngressError(c *gin.Context, err error) {
	if err == nil || c.Request == nil {
		return
	}
	v, ok := c.Get(excelDashboardCandidateCheckKey)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	value, _ := c.Get(excelDashboardIngressKindKey)
	kind, _ := value.(exceldashboard.CaptureKind)
	if !exceldashboard.Allows(ctx, kind) {
		return
	}
	check := v.(func(context.Context, int64) bool)
	apiKey, ok := GetAPIKeyFromContext(c)
	if !ok || apiKey == nil {
		return
	}
	if platform, forced := GetForcePlatformFromContext(c); forced && platform != service.PlatformOpenAI {
		return
	}
	hasCandidate := func(group *service.Group) bool {
		return group != nil && (group.Platform == service.PlatformOpenAI || group.Platform == service.PlatformComposite) && check(ctx, group.ID)
	}
	found := hasCandidate(apiKey.Group)
	if !found {
		candidates, _ := GetBillingGroupCandidatesFromContext(c)
		for _, candidate := range candidates {
			if candidate != nil && candidate.Group != nil && (apiKey.Group == nil || candidate.Group.ID != apiKey.Group.ID) && hasCandidate(candidate.Group) {
				found = true
				break
			}
		}
	}
	if found {
		diagnostic := exceldashboard.Error{Err: err}
		if errors.Is(err, jsonvalidation.ErrInvalidJSON) || errors.Is(err, jsonvalidation.ErrDepthExceeded) {
			if syntax, ok := c.Get(excelDashboardSyntaxKey); ok {
				diagnostic = syntax.(exceldashboard.Error)
			}
		}
		var conflict *GatewayRequestFieldConflictError
		if errors.As(err, &conflict) {
			diagnostic.Path = conflict.Field
		}
		diagnostic.Stage = "ingress.parse"
		exceldashboard.StartPreRoutingFailure(ctx, kind)
		exceldashboard.RecordError(ctx, diagnostic)
	}
}

func RecordExcelDashboardIngressMessage(c *gin.Context, message string) {
	if _, ok := c.Get(excelDashboardCandidateCheckKey); ok {
		RecordExcelDashboardIngressError(c, errors.New(message))
	}
}
