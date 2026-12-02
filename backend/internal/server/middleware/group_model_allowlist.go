package middleware

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/requestmodel"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// GroupModelAllowlist checks group and API key model permissions at ingress.
//
// 挂载位置：每条网关链的 apiKeyAuth 之后、compositeTarget 之前——
// 保证校验发生在合成路由改写与调度之前，且只看客户端书写的公开模型名。
//
// 行为：
//   - 快速路径：分组和 Key 均无需模型检查时直接放行，不读请求体。
//   - Responses WebSocket 入口跳过（首帧与后续 turn 由 ResponsesWebSocket 逐帧
//     校验）；Grok Realtime 的升级请求模型固定在查询参数里，仍走中间件校验，
//     其他路由伪造 Upgrade 头不得绕过校验。
//   - GET/DELETE：从路由参数（model / modelAction）或查询参数（/realtime 的
//     model）提取模型；提取不到放行，由 handler 决定是否报「model is required」。
//   - 带请求体的方法：读体（PrereadBody 回填，下游零拷贝）、提取 JSON
//     `model`/`session.model` 或 multipart `model`/`session` 后回填请求体。
//   - 拒绝：按入口协议格式返回 404，并标记运维业务限流原因
//     local_model_configuration 与 ingress 拒绝原因 model_not_allowed。
func GroupModelAllowlist() gin.HandlerFunc {
	return func(c *gin.Context) {
		apiKey, ok := GetAPIKeyFromContext(c)
		state, multiGroup := GetBillingGroupRouteStateFromContext(c)
		multiGroup = multiGroup && state != nil && len(state.Statuses) > 1
		keyRestricted := ok && apiKey != nil && apiKey.ModelAllowlist != nil && apiKey.ModelAllowlist.Enabled && apiKeyRequestChecksModels(c)
		if !ok || apiKey == nil || (!keyRestricted && (apiKey.Group == nil || (!multiGroup && !apiKey.Group.ModelAllowlistEnabled()))) {
			c.Next()
			return
		}
		if c.Request == nil {
			c.Next()
			return
		}

		if isResponsesWebSocketRoute(c) {
			// Responses WS 长连接由 ResponsesWebSocket 校验首帧与每个 response.create。
			c.Next()
			return
		}
		// Cache every original candidate before composite routing can rewrite it.
		models, done := CaptureBillingGroupRequestModels(c)
		if !done {
			return
		}
		if keyRestricted && apiKeyRequestChecksModels(c) {
			if apiKeyUnknownModelEndpoint(c) && !EnforceAPIKeyModelAllowlist(c) {
				return
			}
			keyModels := append([]string(nil), models...)
			geminiResource := apiKeyNativeGeminiProtocol(c)
			if geminiResource && groupModelAllowlistModelFromParams(c) == "" {
				// Body model fields use resource names; URL parameters have
				// already had the static /models/ resource segment removed.
				for i, model := range keyModels {
					keyModels[i] = strings.TrimPrefix(strings.TrimSpace(model), "models/")
				}
			}
			// URL, body and repeated query values may be consumed by different
			// protocol handlers. Check all of them before any group rewrites.
			if c.Request.Method == http.MethodPost || c.Request.Method == http.MethodPut || c.Request.Method == http.MethodPatch {
				publicModel, captured := GetBillingGroupRequestModel(c)
				_, done := groupModelAllowlistModelsFromBody(c)
				if !done {
					return
				}
				if captured {
					c.Set(billingGroupRequestModelKey, publicModel)
				}
				body, readErr := httputil.ReadRequestBodyWithPrealloc(c.Request)
				if readErr != nil {
					if !RejectRequestBodyReadError(c, "middleware.group_model_allowlist", readErr) {
						AbortWithRequestBodyReadFailure(c, "middleware.group_model_allowlist", readErr)
					}
					return
				}
				requestmodel.ResetRequestBody(c.Request, body)
				path := strings.TrimSuffix(c.FullPath(), "/async")
				if (strings.HasSuffix(path, "/images/generations") || strings.HasSuffix(path, "/images/edits")) && (apiKey.Group == nil || apiKey.Group.Platform != service.PlatformGrok) {
					// Resolve the same effective image default on the original body;
					// unrelated session/query models cannot authorize that default.
					if model, err := service.ExtractOpenAIImagesRequestModel(c.GetHeader("Content-Type"), body); err == nil {
						keyModels = append(keyModels, model)
					}
				}
				bodyModels := requestmodel.FromBodyCandidates("", c.GetHeader("Content-Type"), body)
				bodyModels = append(bodyModels, requestmodel.FromBodyCandidates("/v1/live", c.GetHeader("Content-Type"), body)...)
				if geminiResource {
					for i, model := range bodyModels {
						bodyModels[i] = strings.TrimPrefix(strings.TrimSpace(model), "models/")
					}
				}
				keyModels = append(keyModels, bodyModels...)
			}
			for _, model := range c.Request.URL.Query()["model"] {
				if model = strings.TrimSpace(model); model != "" {
					keyModels = append(keyModels, model)
				}
			}
			if len(keyModels) > 0 {
				if !EnforceAPIKeyModelAllowlist(c, keyModels...) {
					return
				}
			} else if apiKeyRequestNeedsModel(c) && !apiKeyModelCheckedByHandler(c) {
				if !EnforceAPIKeyModelAllowlist(c) {
					return
				}
			}
		}
		blocked := blockedBillingGroupModel(apiKey.Group, models)
		if blocked != "" && multiGroup && CanAdvanceBillingGroupModelAllowlist(c) {
			selection, _ := GetBillingGroupSelectionFromContext(c)
			state.RecordSelectionFailureFromError(selection, service.GroupFailurePhaseHandler, service.ErrGroupModelNotSupported)
			candidates, _ := GetBillingGroupCandidatesFromContext(c)
			for _, candidate := range candidates {
				if candidate == nil || candidate.Group == nil || (selection != nil && candidate.SortOrder <= selection.SortOrder) {
					continue
				}
				if err := ValidateBillingGroupEndpoint(c, candidate.Group); err != nil {
					state.RecordSelectionFailureFromError(candidate, service.GroupFailurePhaseHandler, err)
					continue
				}
				if nextBlocked := blockedBillingGroupModel(candidate.Group, models); nextBlocked != "" {
					state.RecordSelectionFailureFromError(candidate, service.GroupFailurePhaseHandler, service.ErrGroupModelNotSupported)
					continue
				}
				ApplyAPIKeyBillingGroupSelection(c, apiKey, candidate)
				c.Request = c.Request.WithContext(service.ClearCompositeRouteContext(c.Request.Context()))
				blocked = ""
				break
			}
			if blocked != "" && abortWithMultiGroupRouteState(c, state) {
				return
			}
		}
		if blocked == "" {
			c.Next()
			return
		}

		service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
		MarkIngressRejected(c, IngressRejectModelNotAllowed)
		groupModelAllowlistErrorWriter(c)(c, http.StatusNotFound, fmt.Sprintf("Model %q is not available for this group", blocked))
		c.Abort()
	}
}

// EnforceAPIKeyModelAllowlist checks effective public models before upstream
// execution or task creation. An enabled key cannot execute an unknown model.
func EnforceAPIKeyModelAllowlist(c *gin.Context, models ...string) bool {
	apiKey, ok := GetAPIKeyFromContext(c)
	if !ok || apiKey == nil || apiKey.ModelAllowlist == nil || !apiKey.ModelAllowlist.Enabled {
		return true
	}
	message := "A public model is required for this API key"
	allowed := len(models) > 0
	for _, model := range models {
		if !apiKey.ModelAllowlist.Allows(model) {
			allowed = false
			message = fmt.Sprintf("Model %q is not available for this API key", model)
			break
		}
	}
	if allowed {
		return true
	}
	service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
	MarkIngressRejected(c, IngressRejectModelNotAllowed)
	groupModelAllowlistErrorWriter(c)(c, http.StatusNotFound, message)
	c.Abort()
	return false
}

// Native Gemini body model fields carry resource names. URL model parameters
// are already IDs, and OpenAI-compatible aliases always retain their exact IDs.
func apiKeyNativeGeminiProtocol(c *gin.Context) bool {
	if c == nil || c.Request == nil {
		return false
	}
	path := c.FullPath()
	if path == "" {
		path = c.Request.URL.Path
	}
	return strings.HasPrefix(path, "/v1beta/") || strings.HasPrefix(path, "/antigravity/v1beta/")
}

func apiKeyRequestChecksModels(c *gin.Context) bool {
	if c == nil || c.Request == nil {
		return false
	}
	return apiKeyRequestNeedsModel(c) || groupModelAllowlistModelFromParams(c) != "" ||
		(c.Request.Method == http.MethodGet && strings.HasSuffix(c.FullPath(), "/realtime"))
}

func apiKeyRequestNeedsModel(c *gin.Context) bool {
	if c.Request.Method != http.MethodPost && c.Request.Method != http.MethodPut && c.Request.Method != http.MethodPatch {
		return false
	}
	path := c.FullPath()
	// Resource uploads, updates and cancellation do not generate with a model.
	return !strings.HasSuffix(path, "/files") && !strings.HasSuffix(path, "/images/preuploads") &&
		!strings.HasSuffix(path, "/cancel") && !strings.Contains(path, "/cachedContents/:") &&
		!strings.Contains(path, "/custom-voices/:")
}

func apiKeyUnknownModelEndpoint(c *gin.Context) bool {
	if c.Request.Method != http.MethodPost {
		return false
	}
	path := c.FullPath()
	// These generation APIs do not accept an effective public model. A
	// synthetic model field must not turn them into authorized model calls.
	return (strings.HasSuffix(path, "/search") && !strings.HasSuffix(path, "/alpha/search")) ||
		strings.HasSuffix(path, "/ppt/generations") || strings.HasSuffix(path, "/psd/generations") ||
		strings.HasSuffix(path, "/tts") || strings.HasSuffix(path, "/stt") || strings.HasSuffix(path, "/custom-voices")
}

func apiKeyModelCheckedByHandler(c *gin.Context) bool {
	path := strings.TrimSuffix(c.FullPath(), "/async")
	return strings.HasSuffix(path, "/images/generations") || strings.HasSuffix(path, "/images/edits") ||
		strings.HasSuffix(path, "/web_search") || strings.HasSuffix(path, "/x_search")
}

// isResponsesWebSocketRoute 判断当前请求是否命中 OpenAI Responses WebSocket
// 入口。只有这三条路由的模型在升级后的帧里，交给 handler 逐帧校验；其他路由
// 即使携带 WebSocket Upgrade 头也必须经过本中间件校验。
func isResponsesWebSocketRoute(c *gin.Context) bool {
	if c.Request == nil || c.Request.Method != http.MethodGet {
		return false
	}
	switch c.FullPath() {
	case "/v1/responses", "/responses", "/backend-api/codex/responses":
		return true
	}
	return false
}

// Request-local resolver bindings are set before protocol dispatch so later
// group switches resolve against the same configured model ownership rules.
const BillingGroupCompositeResolverKey = "billing_group_composite_resolver"
const BillingGroupCompositeEndpointKey = "billing_group_composite_endpoint"

const billingGroupRequestModelsKey = "billing_group_original_request_models"
const billingGroupRequestModelKey = "billing_group_original_request_model"
const billingGroupBoundRequestKey = "billing_group_bound_request"

// Only replayable generation requests can advance before handler dispatch.
// Resource operations and explicit cache/account bindings retain their local rejection.
func CanAdvanceBillingGroupModelAllowlist(c *gin.Context) bool {
	if c == nil || c.Request == nil || c.Request.Method != http.MethodPost || HasForcePlatform(c) || c.GetBool(billingGroupBoundRequestKey) {
		return false
	}
	path := c.FullPath()
	if path == "" {
		path = c.Request.URL.Path
	}
	return strings.HasSuffix(path, "/messages") || strings.HasSuffix(path, "/chat/completions") ||
		strings.HasSuffix(path, "/responses") || strings.HasSuffix(path, "/embeddings") ||
		strings.HasSuffix(path, "/models/*modelAction")
}

func ValidateBillingGroupEndpoint(c *gin.Context, group *service.Group) error {
	if c == nil || c.Request == nil || group == nil || HasForcePlatform(c) {
		return nil
	}
	path := c.FullPath()
	if path == "" {
		path = c.Request.URL.Path
	}
	if strings.Contains(path, "/v1beta/models/") && group.Platform != service.PlatformGemini && group.Platform != service.PlatformComposite {
		return service.ErrGroupEndpointNotSupported
	}
	return nil
}

// CaptureBillingGroupRequestModels retains the original admission candidates
// and an unambiguous public model before any group-specific rewriting.
func CaptureBillingGroupRequestModels(c *gin.Context) ([]string, bool) {
	if c == nil || c.Request == nil {
		return nil, true
	}
	if isResponsesWebSocketRoute(c) {
		// The model belongs to a frame that has not arrived during authentication.
		c.Set(billingGroupRequestModelsKey, []string(nil))
		c.Set(billingGroupRequestModelKey, "")
		return nil, true
	}
	if cached, ok := c.Get(billingGroupRequestModelsKey); ok {
		models, _ := cached.([]string)
		return models, true
	}
	var models []string
	if model := groupModelAllowlistModelFromParams(c); model != "" {
		models = []string{model}
		if state, ok := GetBillingGroupRouteStateFromContext(c); ok && state != nil && len(state.Statuses) > 1 && c.Request.Method == http.MethodPost {
			// Gemini's model is in the URL, but explicit cache bindings live in
			// the body and must be observed before considering a group switch.
			if _, done := groupModelAllowlistModelsFromBody(c); !done {
				return nil, false
			}
			c.Set(billingGroupRequestModelKey, model)
		}
	} else {
		switch c.Request.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch:
			var done bool
			models, done = groupModelAllowlistModelsFromBody(c)
			if !done {
				return nil, false
			}
		}
		if len(models) == 0 {
			if model := strings.TrimSpace(c.Query("model")); model != "" {
				models = []string{model}
			}
		}
	}
	c.Set(billingGroupRequestModelsKey, models)
	if _, exists := c.Get(billingGroupRequestModelKey); !exists {
		c.Set(billingGroupRequestModelKey, unambiguousBillingGroupModel(models))
	}
	return models, true
}

func unambiguousBillingGroupModel(models []string) string {
	model := ""
	for _, candidate := range models {
		if model != "" && model != candidate {
			return ""
		}
		model = candidate
	}
	return model
}

func GetBillingGroupRequestModel(c *gin.Context) (string, bool) {
	if c == nil {
		return "", false
	}
	value, exists := c.Get(billingGroupRequestModelKey)
	model, _ := value.(string)
	return model, exists
}

// EnforceSelectedBillingGroupModelAllowlist validates a final resource-bound
// selection without opening a new group-rotation path.
func EnforceSelectedBillingGroupModelAllowlist(c *gin.Context) bool {
	apiKey, ok := GetAPIKeyFromContext(c)
	keyRestricted := ok && apiKey != nil && apiKey.ModelAllowlist != nil && apiKey.ModelAllowlist.Enabled && apiKeyRequestChecksModels(c)
	if !ok || apiKey == nil || (!keyRestricted && (apiKey.Group == nil || !apiKey.Group.ModelAllowlistEnabled())) {
		return true
	}
	models, done := CaptureBillingGroupRequestModels(c)
	if !done {
		return false
	}
	if len(models) > 0 && apiKeyRequestChecksModels(c) && !EnforceAPIKeyModelAllowlist(c, models...) {
		return false
	}
	if blocked := blockedBillingGroupModel(apiKey.Group, models); blocked != "" {
		service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
		MarkIngressRejected(c, IngressRejectModelNotAllowed)
		groupModelAllowlistErrorWriter(c)(c, http.StatusNotFound, fmt.Sprintf("Model %q is not available for this group", blocked))
		c.Abort()
		return false
	}
	return true
}

func blockedBillingGroupModel(group *service.Group, models []string) string {
	if group == nil || !group.ModelAllowlistEnabled() {
		return ""
	}
	for _, model := range models {
		if !group.ModelAllowlist.Allows(model) {
			return model
		}
	}
	return ""
}

// ValidateBillingGroupModelAllowlist rechecks all original parser candidates on
// every HTTP group switch. WS turns retain their existing per-frame validation.
func ValidateBillingGroupModelAllowlist(c *gin.Context, group *service.Group) error {
	if c == nil || isResponsesWebSocketRoute(c) {
		return nil
	}
	models, _ := c.Get(billingGroupRequestModelsKey)
	original, _ := models.([]string)
	if blockedBillingGroupModel(group, original) != "" {
		return service.ErrGroupModelNotSupported
	}
	return nil
}

// groupModelAllowlistModelsFromBody 读取请求体并提取客户端模型名，随后把请求体
// 回填（PrereadBody），保证后续 handler 零拷贝重读。读取失败按现有合成中间件
// 的方式返回 400/413（返回 false 表示已写出响应并 Abort）。
//
// 下游同时存在 gjson（首个、大小写敏感）、encoding/json 绑定（末值、大小写
// 不敏感）与 multipart 表单（首/末字段）三类解析器，这里返回「任一解析器可能
// 绑定到的全部模型值」，调用方必须逐一校验，任一未命中即拒绝。
func groupModelAllowlistModelsFromBody(c *gin.Context) ([]string, bool) {
	body, err := httputil.ReadRequestBodyWithPrealloc(c.Request)
	if err != nil {
		if RejectRequestBodyReadError(c, "middleware.group_model_allowlist", err) {
			return nil, false
		}
		AbortWithRequestBodyReadFailure(c, "middleware.group_model_allowlist", err)
		return nil, false
	}
	requestmodel.ResetRequestBody(c.Request, body)
	if ref, bindingErr := service.FindGeminiCachedContentReference(body); ref != nil || bindingErr != nil {
		c.Set(billingGroupBoundRequestKey, true)
	}
	models := requestmodel.FromBodyCandidates(c.FullPath(), c.GetHeader("Content-Type"), body)
	// Invalid/ambiguous input must never advertise a guessed or mapped model.
	if gjson.ValidBytes(body) || requestmodel.ValidMultipartBody(c.GetHeader("Content-Type"), body) {
		c.Set(billingGroupRequestModelKey, unambiguousBillingGroupModel(models))
	} else {
		c.Set(billingGroupRequestModelKey, "")
	}
	return models, true
}

// groupModelAllowlistModelFromParams 从路由参数提取模型名：Gemini 原生 URL 的
// `model` / `modelAction`（去掉 `:action` 后缀）。提取不到返回空串，
// 由调用方决定是否继续读请求体或查询参数。
func groupModelAllowlistModelFromParams(c *gin.Context) string {
	if model := strings.TrimSpace(c.Param("model")); model != "" {
		return model
	}
	if modelAction := strings.TrimSpace(c.Param("modelAction")); modelAction != "" {
		modelAction = strings.TrimPrefix(modelAction, "/")
		if idx := strings.LastIndex(modelAction, ":"); idx >= 0 {
			return strings.TrimSpace(modelAction[:idx])
		}
		return modelAction
	}
	return ""
}

// groupModelAllowlistErrorWriter 按入口协议选择错误格式：
// Gemini 原生（/v1beta、/antigravity/v1beta）用 Google 格式；
// Messages 入口（含根路径别名与 /antigravity/v1）用 Anthropic 格式；
// 其余（OpenAI 兼容入口）用 OpenAI 格式。
func groupModelAllowlistErrorWriter(c *gin.Context) GatewayErrorWriter {
	path := ""
	if c.Request != nil && c.Request.URL != nil {
		path = c.Request.URL.Path
	}
	switch {
	case strings.HasPrefix(path, "/v1beta") || strings.HasPrefix(path, "/antigravity/v1beta"):
		return GoogleErrorWriter
	case strings.Contains(path, "/messages"):
		return AnthropicErrorWriter
	default:
		return OpenAIErrorWriter
	}
}
