package middleware

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/i18n"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/googleapi"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

const maxAPIKeyAuthorizationHeaderBytes = service.MaxAPIKeyCredentialBytes + 128

// statusClientClosedRequest 非标准状态码 499：客户端在响应前断开。
const statusClientClosedRequest = 499

// NewAPIKeyAuthMiddleware 创建 API Key 认证中间件
func NewAPIKeyAuthMiddleware(apiKeyService *service.APIKeyService, subscriptionService *service.SubscriptionService, cfg *config.Config) APIKeyAuthMiddleware {
	return APIKeyAuthMiddleware(apiKeyAuthWithSubscription(apiKeyService, subscriptionService, cfg))
}

// apiKeyAuthWithSubscription API Key认证中间件（支持订阅验证）
//
// 中间件职责分为两层：
//   - 鉴权（Authentication）：验证 Key 有效性、用户状态、IP 限制 —— 始终执行
//   - 计费执行（Billing Enforcement）：过期/配额/订阅/余额检查 —— skipBilling 时整块跳过
//
// 用量、模型元数据、/v1/sub2api/billing 与异步生图任务查询只需鉴权，不需要计费执行。
// 这些端点允许过期或配额耗尽的 Key 查询自身数据；billing 只读取当前 Key 的倍率配置。
func apiKeyAuthWithSubscription(apiKeyService *service.APIKeyService, subscriptionService *service.SubscriptionService, cfg *config.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		// ── 1. 提取 API Key ──────────────────────────────────────────
		if rejectInvalidAuthAbuse(c, apiKeyService) {
			AbortWithError(c, http.StatusTooManyRequests, "INVALID_AUTH_RATE_LIMITED", "Too many invalid authentication attempts; retry later")
			return
		}

		if apiKeyHeadersTooLarge(c) {
			recordInvalidAuthFailure(c, apiKeyService)
			MarkIngressRejected(c, IngressRejectInvalidAPIKey)
			AbortWithError(c, http.StatusUnauthorized, "INVALID_API_KEY", "Invalid API key")
			return
		}

		queryKey := strings.TrimSpace(c.Query("key"))
		queryApiKey := strings.TrimSpace(c.Query("api_key"))
		if queryKey != "" || queryApiKey != "" {
			recordInvalidAuthFailure(c, apiKeyService)
			MarkIngressRejected(c, IngressRejectQueryAPIKeyDeprecated)
			AbortWithError(c, 400, "api_key_in_query_deprecated", "API key in query parameter is deprecated. Please use Authorization header instead.")
			return
		}

		// 尝试从Authorization header中提取API key (Bearer scheme)
		authHeader := c.GetHeader("Authorization")
		var apiKeyString string

		if authHeader != "" {
			// 验证Bearer scheme
			parts := strings.SplitN(authHeader, " ", 2)
			if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
				apiKeyString = strings.TrimSpace(parts[1])
			}
		}

		// 如果Authorization header中没有，尝试从x-api-key header中提取
		if apiKeyString == "" {
			apiKeyString = c.GetHeader("x-api-key")
		}
		if len(apiKeyString) > service.MaxAPIKeyCredentialBytes {
			recordInvalidAuthFailure(c, apiKeyService)
			MarkIngressRejected(c, IngressRejectInvalidAPIKey)
			AbortWithError(c, http.StatusUnauthorized, "INVALID_API_KEY", "Invalid API key")
			return
		}

		// 如果x-api-key header中没有，尝试从x-goog-api-key header中提取（Gemini CLI兼容）
		if apiKeyString == "" {
			apiKeyString = c.GetHeader("x-goog-api-key")
		}

		// 如果所有header都没有API key
		if apiKeyString == "" {
			recordInvalidAuthFailure(c, apiKeyService)
			if hasAPIKeyCredentialInput(c) {
				MarkIngressRejected(c, IngressRejectInvalidAPIKey)
			} else {
				MarkIngressRejected(c, IngressRejectAPIKeyRequired)
			}
			AbortWithError(c, 401, "API_KEY_REQUIRED", "API key is required in Authorization header (Bearer scheme), x-api-key header, or x-goog-api-key header")
			return
		}

		// ── 2. 验证 Key 存在 ─────────────────────────────────────────

		apiKey, err := apiKeyService.GetByKey(c.Request.Context(), apiKeyString)
		if err != nil {
			if errors.Is(err, service.ErrAPIKeyNotFound) {
				recordInvalidAuthFailure(c, apiKeyService)
				MarkIngressRejected(c, IngressRejectInvalidAPIKey)
				AbortWithError(c, 401, "INVALID_API_KEY", "Invalid API key")
				return
			}
			if errors.Is(err, service.ErrAPIKeyAuthOverloaded) {
				MarkIngressRejected(c, IngressRejectAPIKeyAuthOverloaded)
				AbortWithError(c, http.StatusServiceUnavailable, "API_KEY_AUTH_OVERLOADED", "API key authentication is temporarily unavailable")
				return
			}
			if abortIfAPIKeyLookupClientGone(c, err) {
				return
			}
			AbortWithError(c, 500, "INTERNAL_ERROR", "Failed to validate API key")
			return
		}

		// apiKey 已加载（含 User/Group）。即便后续因分组停用/Key 停用/用户停用/
		// IP 限制等早退中断，也让 Ops 错误日志能回退取到 user/group/platform。
		SetOpsFallbackAPIKey(c, apiKey)

		// ── 3. 基础鉴权（始终执行） ─────────────────────────────────

		// disabled / 未知状态 → 无条件拦截（expired 和 quota_exhausted 留给计费阶段）
		if !apiKey.IsActive() &&
			apiKey.Status != service.StatusAPIKeyExpired &&
			apiKey.Status != service.StatusAPIKeyQuotaExhausted {
			MarkIngressRejected(c, IngressRejectAPIKeyDisabled)
			AbortWithError(c, 401, "API_KEY_DISABLED", "API key is disabled")
			return
		}

		// 检查 IP 限制（白名单/黑名单）
		// 注意：错误信息故意模糊，避免暴露具体的 IP 限制机制
		if len(apiKey.IPWhitelist) > 0 || len(apiKey.IPBlacklist) > 0 {
			clientIP := ip.GetSecurityClientIP(c, cfg.TrustForwardedIPForAPIKeyACL())
			allowed, _ := ip.CheckIPRestrictionWithCompiledRules(clientIP, apiKey.CompiledIPWhitelist, apiKey.CompiledIPBlacklist)
			if !allowed {
				if clientIP == "" {
					clientIP = "unknown"
				}
				service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonIPRestriction)
				MarkIngressRejected(c, IngressRejectIPRestricted)
				AbortWithError(c, 403, "ACCESS_DENIED", fmt.Sprintf("Access denied. Your IP is %s", clientIP))
				return
			}
		}

		// 检查关联的用户
		if apiKey.User == nil {
			AbortWithError(c, 401, "USER_NOT_FOUND", "User associated with API key not found")
			return
		}

		// 检查用户状态
		if !apiKey.User.IsActive() {
			MarkIngressRejected(c, IngressRejectUserInactive)
			AbortWithError(c, 401, "USER_INACTIVE", "User account is not active")
			return
		}
		hasGroupRoute := apiKeyHasConfiguredGroupRoute(apiKey)
		if !hasGroupRoute {
			if abortIfAPIKeyGroupUnavailable(c, apiKey) {
				return
			}
			if abortIfAPIKeyGroupNotAllowed(c, apiKey) {
				return
			}
		}
		ctx := context.WithValue(c.Request.Context(), ctxkey.UserID, apiKey.User.ID)
		// 请求头覆写变量（{{user_id}} 等）的取值来源：只在此处由已认证的 Key 建立。
		ctx = service.WithHeaderOverrideRequestScope(ctx, apiKey.User.ID, apiKey.ID, apiKey.GroupID)
		c.Request = c.Request.WithContext(ctx)
		billingInfoRequest := c.Request.URL.Path == "/v1/sub2api/billing"
		// Async image task polling only reads data that already belongs to the
		// authenticated key and must remain available after the completed
		// generation consumes the key's remaining balance.
		skipBilling := shouldSkipAPIKeyBilling(c) || billingInfoRequest || isAsyncImageTaskRead(c.Request.Method, c.Request.URL.Path)

		// 先写入基础身份上下文。后续计费分组选择可能覆盖 API key/group，
		// 但选择失败时 ops 错误日志仍需要用户/key/默认分组信息用于排查。
		setAuthenticatedAPIKeyContext(c, apiKey)

		// ── 4. SimpleMode → early return ─────────────────────────────

		if cfg.RunMode == config.RunModeSimple {
			if hasGroupRoute {
				candidates, routeState, selectErr := service.SelectAPIKeyAvailableGroupCandidatesDetailed(c.Request.Context(), apiKey, apiKey.User)
				setBillingGroupRouteState(c, routeState)
				if selectErr != nil {
					if abortWithMultiGroupRouteState(c, routeState) {
						return
					}
					abortWithBillingSelectionError(c, selectErr, apiKey)
					return
				}
				selection := candidates[0]
				c.Set(string(ContextKeyBillingGroupCandidates), candidates)
				apiKey = ApplyAPIKeyBillingGroupSelection(c, apiKey, selection)
			}
			c.Set(string(ContextKeyAPIKey), apiKey)
			c.Set(string(ContextKeyUser), AuthSubject{
				UserID:      apiKey.User.ID,
				Concurrency: apiKey.User.Concurrency,
			})
			c.Set(string(ContextKeyUserRole), apiKey.User.Role)
			setGroupContext(c, apiKey.Group)
			if !billingInfoRequest {
				_ = apiKeyService.TouchLastUsed(c.Request.Context(), apiKey.ID)
			}
			c.Next()
			return
		}

		// ── 5. 计费分组选择 / 订阅加载 ───────────────────────────────

		selectedAPIKey := apiKey
		var subscription *service.UserSubscription

		if !billingInfoRequest && !skipBilling {
			// Key 状态检查
			switch apiKey.Status {
			case service.StatusAPIKeyQuotaExhausted:
				abortWithAPIKeyQuotaError(c)
				return
			case service.StatusAPIKeyExpired:
				abortWithLocalizedBillingError(c, 403, "API_KEY_EXPIRED", "API key 已过期")
				return
			}

			// 运行时过期/配额检查（即使状态是 active，也要检查时间和用量）
			if apiKey.IsExpired() {
				abortWithLocalizedBillingError(c, 403, "API_KEY_EXPIRED", "API key 已过期")
				return
			}
			if apiKey.IsQuotaExhausted() {
				abortWithAPIKeyQuotaError(c)
				return
			}

			candidates, routeState, selectErr := service.SelectAPIKeyGroupCandidatesDetailed(c.Request.Context(), apiKey, apiKey.User, subscriptionService, false)
			setBillingGroupRouteState(c, routeState)
			if selectErr != nil {
				if abortWithMultiGroupRouteState(c, routeState) {
					return
				}
				abortWithBillingSelectionError(c, selectErr, apiKey)
				return
			}
			selection := candidates[0]
			c.Set(string(ContextKeyBillingGroupCandidates), candidates)
			selectedAPIKey = ApplyAPIKeyBillingGroupSelection(c, apiKey, selection)
			subscription = selection.Subscription
		} else if !billingInfoRequest {
			candidates, routeState, selectErr := service.SelectAPIKeyGroupCandidatesDetailed(c.Request.Context(), apiKey, apiKey.User, subscriptionService, true)
			setBillingGroupRouteState(c, routeState)
			if selectErr == nil {
				selection := candidates[0]
				c.Set(string(ContextKeyBillingGroupCandidates), candidates)
				selectedAPIKey = ApplyAPIKeyBillingGroupSelection(c, apiKey, selection)
				subscription = selection.Subscription
			} else {
				c.Set(string(ContextKeyCurrentGroupUnavailableReason), selectErr.Error())
				// 非订阅模式 或 订阅模式但 subscriptionService 未注入：回退到余额检查。
				// 其他分组预览不可用仍放行，handler 会返回不可用原因。
				if errors.Is(selectErr, service.ErrInsufficientBalance) && apiKeyBalanceBelowAuthThreshold(apiKey.User.Balance, cfg) {
					AbortWithError(c, 403, "INSUFFICIENT_BALANCE", "Insufficient account balance")
					return
				}
			}
		}

		// ── 6. 设置上下文 → Next ─────────────────────────────────────

		if subscription != nil {
			c.Set(string(ContextKeySubscription), subscription)
		}
		c.Set(string(ContextKeyAPIKey), selectedAPIKey)
		c.Set(string(ContextKeyUser), AuthSubject{
			UserID:      apiKey.User.ID,
			Concurrency: apiKey.User.Concurrency,
		})
		c.Set(string(ContextKeyUserRole), apiKey.User.Role)
		setGroupContext(c, selectedAPIKey.Group)
		if !billingInfoRequest {
			_ = apiKeyService.TouchLastUsed(c.Request.Context(), selectedAPIKey.ID)
		}

		c.Next()
	}
}

func apiKeyHeadersTooLarge(c *gin.Context) bool {
	if c == nil {
		return false
	}
	return len(c.GetHeader("Authorization")) > maxAPIKeyAuthorizationHeaderBytes ||
		len(c.GetHeader("x-api-key")) > service.MaxAPIKeyCredentialBytes ||
		len(c.GetHeader("x-goog-api-key")) > service.MaxAPIKeyCredentialBytes
}

func hasAPIKeyCredentialInput(c *gin.Context) bool {
	if c == nil {
		return false
	}
	return c.GetHeader("Authorization") != "" ||
		c.GetHeader("x-api-key") != "" ||
		c.GetHeader("x-goog-api-key") != ""
}

func abortWithAPIKeyQuotaError(c *gin.Context) {
	const message = "API key 额度已用完"
	if isOpenAICompatibleAPIKeyRequest(c) {
		abortWithOpenAIQuotaError(c, http.StatusTooManyRequests, message)
		return
	}
	AbortWithError(c, http.StatusTooManyRequests, "API_KEY_QUOTA_EXHAUSTED", message)
}

func isOpenAICompatibleAPIKeyRequest(c *gin.Context) bool {
	if c == nil || c.Request == nil || c.Request.URL == nil {
		return false
	}

	path := strings.TrimRight(c.Request.URL.Path, "/")
	for _, root := range []string{
		"/v1/responses",
		"/openai/v1/responses",
		"/responses",
		"/backend-api/codex/responses",
	} {
		if path == root || strings.HasPrefix(path, root+"/") {
			return true
		}
	}
	return false
}

func isAsyncImageTaskRead(method, path string) bool {
	if method != http.MethodGet {
		return false
	}
	return strings.HasPrefix(path, "/v1/images/tasks/") || strings.HasPrefix(path, "/images/tasks/")
}

// GetAPIKeyFromContext 从上下文中获取API key
func GetAPIKeyFromContext(c *gin.Context) (*service.APIKey, bool) {
	value, exists := c.Get(string(ContextKeyAPIKey))
	if !exists {
		return nil, false
	}
	apiKey, ok := value.(*service.APIKey)
	return apiKey, ok
}

// SetOpsFallbackAPIKey 记录已加载的 API Key，供 Ops 错误日志在鉴权早退时回退使用。
// 与 ContextKeyAPIKey 区分：写入它不代表请求已通过鉴权，因此不影响 handler、
// 审计日志等对“已鉴权”的判断。
func SetOpsFallbackAPIKey(c *gin.Context, apiKey *service.APIKey) {
	if c == nil || apiKey == nil {
		return
	}
	c.Set(string(ContextKeyOpsFallbackAPIKey), apiKey)
}

// GetOpsFallbackAPIKey 读取 Ops 错误日志专用的回退 API Key。
func GetOpsFallbackAPIKey(c *gin.Context) (*service.APIKey, bool) {
	value, exists := c.Get(string(ContextKeyOpsFallbackAPIKey))
	if !exists {
		return nil, false
	}
	apiKey, ok := value.(*service.APIKey)
	return apiKey, ok
}

// GetSubscriptionFromContext 从上下文中获取订阅信息
func GetSubscriptionFromContext(c *gin.Context) (*service.UserSubscription, bool) {
	value, exists := c.Get(string(ContextKeySubscription))
	if !exists {
		return nil, false
	}
	subscription, ok := value.(*service.UserSubscription)
	return subscription, ok
}

func GetBillingGroupSelectionFromContext(c *gin.Context) (*service.APIKeyGroupSelection, bool) {
	value, exists := c.Get(string(ContextKeyBillingGroupSelection))
	if !exists {
		return nil, false
	}
	selection, ok := value.(*service.APIKeyGroupSelection)
	return selection, ok
}

func GetBillingGroupCandidatesFromContext(c *gin.Context) ([]*service.APIKeyGroupSelection, bool) {
	value, exists := c.Get(string(ContextKeyBillingGroupCandidates))
	if !exists {
		return nil, false
	}
	candidates, ok := value.([]*service.APIKeyGroupSelection)
	return candidates, ok
}

func GetBillingGroupRouteStateFromContext(c *gin.Context) (*service.APIKeyGroupRouteState, bool) {
	value, exists := c.Get(string(ContextKeyBillingGroupRouteState))
	if !exists {
		return nil, false
	}
	state, ok := value.(*service.APIKeyGroupRouteState)
	return state, ok
}

func GetCurrentGroupUnavailableReasonFromContext(c *gin.Context) (string, bool) {
	value, exists := c.Get(string(ContextKeyCurrentGroupUnavailableReason))
	if !exists {
		return "", false
	}
	reason, ok := value.(string)
	return reason, ok
}

// ApplyAPIKeyBillingGroupSelection switches the authenticated API key to a
// billing-eligible route candidate and keeps every group-dependent context in
// sync for downstream route and handler decisions.
func ApplyAPIKeyBillingGroupSelection(c *gin.Context, apiKey *service.APIKey, selection *service.APIKeyGroupSelection) *service.APIKey {
	if c == nil || apiKey == nil || selection == nil || selection.Group == nil {
		return apiKey
	}
	selectedCopy := *apiKey
	if apiKey.User != nil {
		selectedUser := *apiKey.User
		selectedCopy.User = &selectedUser
	}
	selectedCopy.Group = selection.Group
	selectedCopy.GroupID = &selection.Group.ID
	selectedCopy.BillingSubscriptionCandidates = selection.SubscriptionCandidates
	service.SetAPIKeyUserGroupRPMOverride(&selectedCopy, selection.Group.ID)
	selectedAPIKey := &selectedCopy

	c.Set(string(ContextKeyAPIKey), selectedAPIKey)
	c.Set(string(ContextKeyBillingGroupSelection), selection)
	if selection.Subscription != nil {
		c.Set(string(ContextKeySubscription), selection.Subscription)
	} else if c.Keys != nil {
		delete(c.Keys, string(ContextKeySubscription))
	}
	setGroupContext(c, selection.Group)
	return selectedAPIKey
}

func shouldSkipAPIKeyBilling(c *gin.Context) bool {
	if c == nil || c.Request == nil || c.Request.URL == nil {
		return false
	}
	path := c.Request.URL.Path
	switch path {
	case "/v1/usage", "/antigravity/v1/usage":
		return true
	}
	if c.Request.Method != http.MethodGet {
		return false
	}
	switch path {
	case "/v1/models", "/antigravity/models", "/antigravity/v1/models", "/v1beta/models", "/antigravity/v1beta/models":
		return true
	}
	return strings.HasPrefix(path, "/v1beta/models/") || strings.HasPrefix(path, "/antigravity/v1beta/models/")
}

func abortWithLocalizedBillingError(c *gin.Context, status int, code, fallback string) {
	message := i18n.LocalizeBillingMessage(c.Request, code, "", nil, fallback)
	AbortWithError(c, status, code, message)
}

func setBillingGroupRouteState(c *gin.Context, state *service.APIKeyGroupRouteState) {
	if c != nil && state != nil {
		c.Set(string(ContextKeyBillingGroupRouteState), state)
	}
}

func abortWithMultiGroupRouteState(c *gin.Context, state *service.APIKeyGroupRouteState) bool {
	if c == nil || state == nil || !state.Complete() {
		return false
	}
	if _, done := CaptureBillingGroupRequestModels(c); !done {
		return true
	}
	model, _ := GetBillingGroupRequestModel(c)
	status := state.HTTPStatus()
	message := state.SummaryForModel(model)
	if errorType, code := state.ErrorClassification(); errorType != "api_error" {
		service.SetOpsLocalErrorType(c, errorType, code)
	}
	metadata := gin.H{"group_failures": state.PublicFailures()}
	errorPayload := gin.H{
		"type":     "api_error",
		"message":  message,
		"reason":   "multi_group_route_unavailable",
		"metadata": metadata,
	}

	path := ""
	if c.Request != nil && c.Request.URL != nil {
		path = strings.ToLower(strings.TrimSpace(c.Request.URL.Path))
	}
	switch multiGroupRouteProtocolForPath(path) {
	case "google":
		c.JSON(status, gin.H{"error": gin.H{
			"code":     status,
			"message":  message,
			"status":   googleapi.HTTPStatusToGoogleStatus(status),
			"reason":   "multi_group_route_unavailable",
			"metadata": metadata,
		}})
	case "anthropic":
		c.JSON(status, gin.H{"type": "error", "error": errorPayload})
	case "responses":
		errorPayload["code"] = "api_error"
		c.JSON(status, gin.H{"error": errorPayload})
	case "openai":
		c.JSON(status, gin.H{"error": errorPayload})
	default:
		c.JSON(status, gin.H{
			"code":     "NO_AVAILABLE_BILLING_GROUP",
			"message":  message,
			"reason":   "multi_group_route_unavailable",
			"metadata": metadata,
		})
	}
	c.Abort()
	return true
}

func multiGroupRouteProtocolForPath(path string) string {
	path = "/" + strings.Trim(strings.ToLower(strings.TrimSpace(path)), "/")
	switch {
	case strings.HasPrefix(path, "/v1beta/"), path == "/v1beta", strings.HasPrefix(path, "/antigravity/v1beta/"):
		return "google"
	case strings.HasSuffix(path, "/messages"), strings.Contains(path, "/messages/"):
		return "anthropic"
	case strings.HasSuffix(path, "/responses"), strings.Contains(path, "/responses/"):
		return "responses"
	case strings.HasSuffix(path, "/chat/completions"), strings.Contains(path, "/chat/completions/"):
		return "openai"
	case path == "/v1/embeddings", path == "/embeddings",
		path == "/v1/files",
		isOpenAIImagesProtocolPath(path),
		path == "/v1/alpha/search", path == "/alpha/search", path == "/backend-api/codex/alpha/search":
		return "openai"
	default:
		return ""
	}
}

func isOpenAIImagesProtocolPath(path string) bool {
	switch path {
	case "/v1/images/generations", "/images/generations",
		"/v1/images/edits", "/images/edits",
		"/v1/images/generations/async", "/images/generations/async",
		"/v1/images/edits/async", "/images/edits/async",
		"/v1/images/preuploads", "/images/preuploads":
		return true
	}

	segments := strings.Split(strings.Trim(path, "/"), "/")
	if len(segments) == 4 && segments[0] == "v1" && segments[1] == "images" && segments[2] == "tasks" {
		return segments[3] != ""
	}
	if len(segments) == 3 && segments[0] == "images" && segments[1] == "tasks" {
		return segments[2] != ""
	}
	if len(segments) < 3 || segments[0] != "v1" || segments[1] != "images" || segments[2] != "batches" {
		return false
	}
	switch len(segments) {
	case 3:
		return true
	case 4:
		return segments[3] != ""
	case 5:
		return segments[3] != "" && (segments[4] == "items" || segments[4] == "download" || segments[4] == "cancel" || segments[4] == "outputs")
	case 7:
		return segments[3] != "" && segments[4] == "items" && segments[5] != "" && segments[6] == "content"
	default:
		return false
	}
}

func abortWithBillingSelectionError(c *gin.Context, err error, apiKey *service.APIKey) {
	code := "SUBSCRIPTION_INVALID"
	status := 403
	message := err.Error()
	reason := ""
	metadata := map[string]string(nil)
	var appErr *infraerrors.ApplicationError
	if errors.As(err, &appErr) {
		status = int(appErr.Code)
		message = appErr.Message
		reason = appErr.Reason
		metadata = copyStringMap(appErr.Metadata)
	}
	switch {
	case service.IsSubscriptionLimitError(err):
		code = "USAGE_LIMIT_EXCEEDED"
		status = 429
	case errors.Is(err, service.ErrInsufficientBalance):
		code = "INSUFFICIENT_BALANCE"
		status = 403
	case errors.Is(err, service.ErrSubscriptionExpired):
		code = "SUBSCRIPTION_EXPIRED"
		status = 403
	case errors.Is(err, service.ErrSubscriptionInvalid):
		code = "SUBSCRIPTION_INVALID"
		status = 403
	case errors.Is(err, service.ErrSubscriptionSuspended):
		code = "SUBSCRIPTION_SUSPENDED"
		status = 403
	case errors.Is(err, service.ErrSubscriptionNotFound):
		code = "SUBSCRIPTION_NOT_FOUND"
		status = 403
	case errors.Is(err, service.ErrGroupRequired):
		code = "GROUP_REQUIRED"
	case errors.Is(err, service.ErrNoAvailableBillingGroup):
		code = "NO_AVAILABLE_BILLING_GROUP"
		status = 403
	}
	metadata = withAPIKeyErrorMetadata(metadata, apiKey)
	message = i18n.LocalizeBillingMessage(c.Request, code, reason, metadata, message)
	AbortWithStructuredError(c, status, code, message, reason, metadata)
}

func copyStringMap(input map[string]string) map[string]string {
	if len(input) == 0 {
		return nil
	}
	out := make(map[string]string, len(input))
	for k, v := range input {
		out[k] = v
	}
	return out
}

func withAPIKeyErrorMetadata(metadata map[string]string, apiKey *service.APIKey) map[string]string {
	if apiKey == nil {
		return metadata
	}
	if metadata == nil {
		metadata = make(map[string]string, 6)
	}
	metadata["api_key_id"] = strconv.FormatInt(apiKey.ID, 10)
	if name := strings.TrimSpace(apiKey.Name); name != "" {
		metadata["api_key_name"] = name
	}
	if apiKey.User != nil {
		metadata["user_id"] = strconv.FormatInt(apiKey.User.ID, 10)
	} else if apiKey.UserID > 0 {
		metadata["user_id"] = strconv.FormatInt(apiKey.UserID, 10)
	}
	if apiKey.GroupID != nil {
		metadata["group_id"] = strconv.FormatInt(*apiKey.GroupID, 10)
	} else if apiKey.Group != nil && apiKey.Group.ID > 0 {
		metadata["group_id"] = strconv.FormatInt(apiKey.Group.ID, 10)
	}
	if apiKey.Group != nil {
		if name := strings.TrimSpace(apiKey.Group.Name); name != "" {
			metadata["group_name"] = name
		}
	}
	return metadata
}

func setAuthenticatedAPIKeyContext(c *gin.Context, apiKey *service.APIKey) {
	if c == nil || apiKey == nil || apiKey.User == nil {
		return
	}
	c.Set(string(ContextKeyAPIKey), apiKey)
	c.Set(string(ContextKeyUser), AuthSubject{
		UserID:      apiKey.User.ID,
		Concurrency: apiKey.User.Concurrency,
	})
	c.Set(string(ContextKeyUserRole), apiKey.User.Role)
	setGroupContext(c, apiKey.Group)
}

func setGroupContext(c *gin.Context, group *service.Group) {
	if !service.IsGroupContextValid(group) {
		return
	}
	if existing, ok := c.Request.Context().Value(ctxkey.Group).(*service.Group); ok && existing != nil && existing.ID == group.ID && service.IsGroupContextValid(existing) {
		return
	}
	ctx := context.WithValue(c.Request.Context(), ctxkey.Group, group)
	c.Request = c.Request.WithContext(ctx)
}

// apiKeyBalanceBelowAuthThreshold 保持鉴权层的历史语义：仅在余额耗尽（<=0）时拒绝。
// MinimumBalanceReserve 只作为 billing-cache 预检的保守下限，不得复用为鉴权硬门槛，
// 否则已配置该值的存量部署升级后，0 < balance < reserve 的用户会在所有端点被静默 403。
func apiKeyBalanceBelowAuthThreshold(balance float64, _ *config.Config) bool {
	return balance <= 0
}

func abortIfAPIKeyGroupUnavailable(c *gin.Context, apiKey *service.APIKey) bool {
	code, message, ok := validateAPIKeyGroupAvailable(apiKey)
	if ok {
		return false
	}
	service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonAPIKeyGroupUnavailable)
	if code == "GROUP_DELETED" {
		MarkIngressRejected(c, IngressRejectGroupDeleted)
	} else {
		MarkIngressRejected(c, IngressRejectGroupDisabled)
	}
	AbortWithError(c, 403, code, message)
	return true
}

func abortIfAPIKeyGroupNotAllowed(c *gin.Context, apiKey *service.APIKey) bool {
	if validateAPIKeyGroupAllowed(apiKey) {
		return false
	}
	service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonAPIKeyGroupUnavailable)
	MarkIngressRejected(c, IngressRejectGroupNotAllowed)
	AbortWithError(c, 403, "GROUP_NOT_ALLOWED", "API Key 所属专属分组不再允许当前用户使用")
	return true
}

func apiKeyHasConfiguredGroupRoute(apiKey *service.APIKey) bool {
	return apiKey != nil && apiKey.GroupRoute != nil && len(apiKey.GroupRoute.Groups) > 0
}

func validateAPIKeyGroupAllowed(apiKey *service.APIKey) bool {
	if apiKey == nil || apiKey.GroupID == nil || apiKey.User == nil || apiKey.Group == nil {
		return true
	}
	group := apiKey.Group
	if group.IsSubscriptionType() {
		return true
	}
	return apiKey.User.CanBindGroup(group.ID, group.IsExclusive)
}

func validateAPIKeyGroupAvailable(apiKey *service.APIKey) (string, string, bool) {
	if apiKey == nil || apiKey.GroupID == nil {
		return "", "", true
	}
	group := apiKey.Group
	if group == nil || strings.EqualFold(group.Status, "deleted") {
		return "GROUP_DELETED", "API Key 所属分组已删除", false
	}
	if !group.IsActive() {
		return "GROUP_DISABLED", "API Key 所属分组已停用", false
	}
	return "", "", true
}

// abortIfAPIKeyLookupClientGone 处理 GetByKey 的非业务错误。
// 客户端已断开（连接关闭、HTTP/2 流被取消）时请求 ctx 被取消，查 Key 拿到的只是
// context 错误，不是服务端故障：以 499 结束并返回 true。其余错误记一行日志（不含 key），
// 由调用方按 500 处理。
func abortIfAPIKeyLookupClientGone(c *gin.Context, err error) bool {
	ctx := c.Request.Context()
	if ctx.Err() != nil {
		c.AbortWithStatus(statusClientClosedRequest)
		return true
	}
	logger.FromContext(ctx).Warn("api key lookup failed", zap.Error(err))
	return false
}
