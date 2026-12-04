package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/requestmodel"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/securityaudit"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

// OpenAIGatewayHandler handles OpenAI API gateway requests
type OpenAIGatewayHandler struct {
	compositeResolver          *service.CompositeRouteResolver
	gatewayService             *service.OpenAIGatewayService
	kiroGatewayService         *service.KiroGatewayService
	billingCacheService        *service.BillingCacheService
	usageService               *service.UsageService
	apiKeyService              *service.APIKeyService
	usageRecordWorkerPool      *service.UsageRecordWorkerPool
	errorPassthroughService    *service.ErrorPassthroughService
	contentModerationService   *service.ContentModerationService
	securityAuditCoordinator   *securityaudit.Coordinator
	grokMediaEligibilityProber grokMediaEligibilityProber
	opsService                 *service.OpsService
	concurrencyHelper          *ConcurrencyHelper
	imageLimiter               *imageConcurrencyLimiter
	maxAccountSwitches         int
	cfg                        *config.Config
	settingService             *service.SettingService
}

type openAIWSTurnChannelMappingSnapshot struct {
	turn    int
	mapping service.ChannelMappingResult
}

func advanceOpenAIWSCyberBlockState(blocked, pending, marked bool, turnErr error) (bool, bool) {
	var failoverErr *service.UpstreamFailoverError
	isFailover := errors.As(turnErr, &failoverErr)
	if marked {
		if isFailover {
			return false, true
		}
		return true, false
	}
	if pending && !isFailover {
		return true, false
	}
	return blocked, pending
}

var errOpenAIWSUnsupportedModelSwitch = errors.New("selected account does not support websocket model switch")

func newOpenAIWSUnsupportedModelSwitchError(model string) error {
	cause := fmt.Errorf("%w: model %q", errOpenAIWSUnsupportedModelSwitch, strings.TrimSpace(model))
	return service.NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, "model switch requires reconnect", cause)
}

func shouldReportOpenAIWSProxyAccountFailure(err error) bool {
	return err != nil && !errors.Is(err, errOpenAIWSUnsupportedModelSwitch) &&
		!errors.Is(err, service.ErrResponsesWSBridgeHistoryLimit) && !service.IsOpenAIWSSessionPreemptedError(err)
}

// openAIWSIngressEndedByClient reports whether a finished ingress WebSocket turn
// ended the way a healthy client ends one, rather than through an upstream or
// account fault.
//
// Three error shapes describe that same benign outcome and only the first was
// recognised:
//
//   - *service.OpenAIWSClientCloseError carrying 1000 — the gateway closing the
//     socket on its own terms, e.g. the inter-turn idle timeout.
//   - a bare coderws.CloseError{Code: 1000} — what coder/websocket returns when
//     the client closes cleanly. ReadOpenAIWSClientMessage hands conn.Read's
//     error back verbatim, so nothing ever wraps it into the type above and an
//     errors.As against that type cannot see it.
//   - context.Canceled — the client went away mid-turn. That path closes with
//     StatusGoingAway (1001) and carries the cancellation as its cause, so a
//     check for 1000 alone never matched it either.
//
// The last two fell through to shouldReportOpenAIWSProxyAccountFailure, which
// filters only model-switch and session-preemption errors. Everything else
// reaches ObserveOpenAIAPIKeyHealthFailure and scheduler.ReportResult(false), so
// a client that merely disconnected counted against the upstream account's
// health and could trip it out of scheduling.
//
// failoverClientGone already states the rule this restores for the HTTP failover
// path — a cancelled client context "被误报成账号耗尽" is a bug, not a signal —
// and summarizeWSCloseErrorForLog already reads the close code the correct way,
// which is why the resulting WARN printed close_status=1000(StatusNormalClosure)
// for an error that was, in the same breath, being charged to the account.
//
// Deliberately narrow. StatusGoingAway is not matched on its own: the gateway
// emits 1001 when it tears a session down for its own reasons too, and the
// client-cancellation case is already covered by context.Canceled.
// context.DeadlineExceeded is left out as well — the idle-timeout path wraps it
// in a 1000 close error and stays benign through the first check, while any
// other deadline is a genuine stall worth reporting.
func openAIWSIngressEndedByClient(err error) bool {
	if err == nil {
		return true
	}
	var closeErr *service.OpenAIWSClientCloseError
	if errors.As(err, &closeErr) && closeErr.StatusCode() == coderws.StatusNormalClosure {
		return true
	}
	if coderws.CloseStatus(err) == coderws.StatusNormalClosure {
		return true
	}
	return errors.Is(err, context.Canceled)
}

// openAIWSRawErrorLogFields marks only the explicitly selected error fields as
// safe for the Ops system-log index to retain verbatim. Client-facing payloads
// and close reasons continue to use their existing sanitized messages.
func openAIWSFullErrorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func openAIWSDeepestError(err error) error {
	if err == nil {
		return nil
	}
	current := err
	for i := 0; i < 32 && current != nil; i++ {
		if joined, ok := current.(interface{ Unwrap() []error }); ok {
			children := joined.Unwrap()
			if len(children) == 0 {
				return current
			}
			// Keep traversal deterministic while selecting the first non-nil
			// branch, which is stable for errors.Join's ordered arguments.
			for _, child := range children {
				if child != nil {
					current = child
					break
				}
			}
			continue
		}
		next := errors.Unwrap(current)
		if next == nil {
			return current
		}
		current = next
	}
	return current
}

func openAIWSRawErrorLogFields(err error) []zap.Field {
	if err == nil {
		return nil
	}
	// Keep the canonical error field as the complete, unredacted error chain.
	// The optional cause and response body fields carry structured diagnostics.
	cause := ""
	responseBody := ""
	causeErr := err
	var failoverErr *service.UpstreamFailoverError
	if errors.As(err, &failoverErr) && failoverErr != nil {
		causeErr = failoverErr.Cause
	}
	if body := service.OpenAIWSResponseBody(err); len(body) > 0 {
		responseBody = string(body)
	}
	if causeErr != nil {
		deepest := openAIWSDeepestError(causeErr)
		if deepest != nil && deepest != err {
			cause = deepest.Error()
		}
	}
	fields := []zap.Field{
		zap.String("error", openAIWSFullErrorString(err)),
		zap.Strings(logger.OpsSystemLogRawFieldsField, []string{"error", "error_cause", "error_response_body"}),
	}
	if cause != "" {
		fields = append(fields, zap.String("error_cause", cause))
	}
	if responseBody != "" {
		fields = append(fields, zap.String("error_response_body", responseBody))
	}
	return fields
}

func openAIWSTurnBillingModel(result *service.OpenAIForwardResult, mapping service.ChannelMappingResult, requestedModel, upstreamModel string) string {
	billingModel := ""
	if result != nil {
		billingModel = strings.TrimSpace(result.BillingModel)
	}
	if billingModel == "" {
		billingModel = strings.TrimSpace(upstreamModel)
	}
	if billingModel == "" {
		billingModel = strings.TrimSpace(requestedModel)
	}

	requestedModel = strings.TrimSpace(requestedModel)
	switch mapping.BillingModelSource {
	case service.BillingModelSourceRequested:
		if requestedModel != "" {
			billingModel = requestedModel
		}
	case service.BillingModelSourceChannelMapped:
		mappedModel := strings.TrimSpace(mapping.MappedModel)
		if mappedModel != "" && mappedModel != requestedModel {
			billingModel = mappedModel
		}
	}
	return billingModel
}

// openAIChannelForwardModel returns the model used for upstream capability
// routing. The client-requested model remains separate for logs, billing, and
// responses.
func openAIChannelForwardModel(mapping service.ChannelMappingResult, requestedModel string) string {
	if mapping.Mapped {
		if mappedModel := strings.TrimSpace(mapping.MappedModel); mappedModel != "" {
			return mappedModel
		}
	}
	return requestedModel
}

type grokMediaEligibilityProber interface {
	ProbeMediaEligibility(ctx context.Context, accountID int64) (bool, string, error)
}

const maxOpenAIFirstOutputTimeoutSwitches = 1

func openAIForwardSucceededForScheduling(result *service.OpenAIForwardResult) bool {
	return result != nil && result.SucceededForScheduling()
}

func openAIAccountScheduleModel(c *gin.Context, account *service.Account, forwardModel string, requireCompact bool, result *service.OpenAIForwardResult) string {
	if result != nil {
		if actual := strings.TrimSpace(result.UpstreamModel); actual != "" {
			return actual
		}
	}
	if c != nil {
		if value, ok := c.Get(service.OpsUpstreamModelKey); ok {
			if actual, ok := value.(string); ok && strings.TrimSpace(actual) != "" {
				return strings.TrimSpace(actual)
			}
		}
	}
	return service.ResolveOpenAIAccountUpstreamModelForRequest(account, forwardModel, requireCompact)
}

func openAIForwardSchedulingModel(account *service.Account, requestedModel string, result *service.OpenAIForwardResult) string {
	if result != nil {
		if upstreamModel := strings.TrimSpace(result.UpstreamModel); upstreamModel != "" {
			return upstreamModel
		}
	}
	if account != nil {
		if mappedModel := strings.TrimSpace(account.GetMappedModel(requestedModel)); mappedModel != "" {
			return mappedModel
		}
	}
	return strings.TrimSpace(requestedModel)
}

func resolveOpenAIForwardDefaultMappedModel(apiKey *service.APIKey, fallbackModel string) string {
	if fallbackModel = strings.TrimSpace(fallbackModel); fallbackModel != "" {
		return fallbackModel
	}
	if apiKey == nil || apiKey.Group == nil {
		return ""
	}
	return strings.TrimSpace(apiKey.Group.DefaultMappedModel)
}

func resolveOpenAIMessagesDispatchMappedModel(c *gin.Context, apiKey *service.APIKey, requestedModel string) string {
	if apiKey == nil || apiKey.Group == nil {
		return ""
	}
	// composite 解析到 grok/CN/OpenCode Go 目标时调度级映射不适用（Group 级映射的
	// gpt-5.x 默认值是 openai 专属,发给这些上游必错）,模型改写交给账号级 model_mapping。
	if apiKey.Group.Platform == service.PlatformComposite && c != nil && c.Request != nil {
		if platform, ok := service.ResolvedTargetPlatformFromContext(c.Request.Context()); ok &&
			(platform == service.PlatformGrok || service.IsMultiProtocolAPIKeyProvider(platform)) {
			return ""
		}
	}
	return strings.TrimSpace(apiKey.Group.ResolveMessagesDispatchModel(requestedModel))
}

type openAIModelBodyReplaceFunc func([]byte, string) []byte

func openAIModelMappedBody(body []byte, mapped bool, mappedModel string, replace openAIModelBodyReplaceFunc) []byte {
	if !mapped || replace == nil {
		return body
	}
	return replace(body, mappedModel)
}

func seedOpenAIForwardImageIntentHint(c *gin.Context, channelMapped bool, imageIntent bool) {
	// Admission reads Request.Context, not Gin's forwarding hint cache.
	if imageIntent && c != nil && c.Request != nil {
		c.Request = c.Request.WithContext(service.WithOpenAIImageGenerationIntent(c.Request.Context()))
	}
	if channelMapped {
		// 渠道映射改变了规范请求，保持 unknown，由 Forward 按映射后的 model/body 初始化。
		return
	}
	service.SetOpenAIImageIntentHintIfUnknown(c, imageIntent)
}

func newOpenAIModelMappedBodyCache(body []byte, replace openAIModelBodyReplaceFunc) func(bool, string) []byte {
	replacedBodies := make(map[string][]byte)
	return func(mapped bool, mappedModel string) []byte {
		if !mapped {
			return body
		}
		if cachedBody, ok := replacedBodies[mappedModel]; ok {
			return cachedBody
		}
		replacedBody := openAIModelMappedBody(body, true, mappedModel, replace)
		replacedBodies[mappedModel] = replacedBody
		return replacedBody
	}
}

func usageRecordContext(parent context.Context, base context.Context) context.Context {
	if base == nil {
		base = context.Background()
	}
	if parent == nil {
		return base
	}
	if clientRequestID, _ := parent.Value(ctxkey.ClientRequestID).(string); strings.TrimSpace(clientRequestID) != "" {
		base = context.WithValue(base, ctxkey.ClientRequestID, strings.TrimSpace(clientRequestID))
	}
	if requestID, _ := parent.Value(ctxkey.RequestID).(string); strings.TrimSpace(requestID) != "" {
		base = context.WithValue(base, ctxkey.RequestID, strings.TrimSpace(requestID))
	}
	return base
}

// wrapUsageRecordTaskContext 包装计费任务：复制请求级 context 值，并接管请求的在途余额预留引用。
// 返回的 abandon 在任务未被执行（被丢弃）时必须调用以归还预留引用；任务执行结束时（含 panic）
// 自动归还，此时余额缓存已在计费路径中同步扣减。
func wrapUsageRecordTaskContext(parent context.Context, task service.UsageRecordTask) (service.UsageRecordTask, func()) {
	if task == nil {
		return nil, func() {}
	}
	done := func() {}
	if parent != nil {
		done = service.InflightReservationFromContext(parent).Acquire()
	}
	requestContext := usageRecordContext(parent, context.Background())
	return func(ctx context.Context) {
		defer done()
		task(usageRecordContext(requestContext, ctx))
	}, done
}

func openAICompatibleRequestPlatform(ctx context.Context, apiKey *service.APIKey) string {
	if platform, ok := service.ResolvedTargetPlatformFromContext(ctx); ok {
		platform = strings.TrimSpace(platform)
		if platform == service.PlatformKiro {
			return service.PlatformKiro
		}
		// 保留 grok 与国产供应商原值，其他归一为 openai（与调度器精确匹配语义一致）。
		return service.NormalizeOpenAICompatiblePlatform(platform)
	}
	if apiKey != nil && apiKey.Group != nil {
		platform := strings.TrimSpace(apiKey.Group.Platform)
		if platform == service.PlatformKiro {
			return service.PlatformKiro
		}
		return service.NormalizeOpenAICompatiblePlatform(platform)
	}
	return service.PlatformOpenAI
}

func openAIResponsesRequiredCapability(imageIntent bool, platform string) service.OpenAIEndpointCapability {
	if imageIntent && platform == service.PlatformOpenAI {
		return service.OpenAIEndpointCapabilityResponses
	}
	return service.OpenAIEndpointCapabilityChatCompletions
}

// openAIResponsesRequiredCapabilityForRequest returns the endpoint capability
// required by an image or Responses request. needsResponses includes both the
// legacy /responses/compact endpoint and native remote compaction v2.
func openAIResponsesRequiredCapabilityForRequest(imageIntent bool, needsResponses bool, platform string) service.OpenAIEndpointCapability {
	if needsResponses && platform == service.PlatformOpenAI {
		return service.OpenAIEndpointCapabilityResponses
	}
	return openAIResponsesRequiredCapability(imageIntent, platform)
}

func allowOpenAICompatibleMessagesDispatch(c *gin.Context, apiKey *service.APIKey) bool {
	if apiKey == nil || apiKey.Group == nil {
		return true
	}
	platform := strings.TrimSpace(apiKey.Group.Platform)
	switch platform {
	case service.PlatformGrok:
		return true
	}
	// 国产供应商分组与 grok 同语义:/v1/messages 就是其主要服务形态(anthropic
	// 协议账号原生直通 Claude Code),无需 allow_messages_dispatch 开关授权——
	// 该开关对非 openai/composite 平台恒被 sanitizeGroupMessagesDispatchFields 置 false,
	// 若不豁免,CN 分组将永远 403。
	if service.IsMultiProtocolAPIKeyProvider(platform) {
		return true
	}
	// composite 分组解析到 grok/CN/OpenCode Go 目标时与对应独立分组同语义豁免；
	// 解析到 openai 目标则受 composite 分组自身的可配置开关控制。
	if apiKey.Group.Platform == service.PlatformComposite && c != nil && c.Request != nil {
		if platform, ok := service.ResolvedTargetPlatformFromContext(c.Request.Context()); ok &&
			(platform == service.PlatformGrok || service.IsMultiProtocolAPIKeyProvider(platform)) {
			return true
		}
	}
	return apiKey.Group.AllowMessagesDispatch
}

func openAICompatibleTextTargetAllowed(c *gin.Context, apiKey *service.APIKey, model string) bool {
	return compositeTargetPlatformAllowed(c, apiKey, model,
		domain.PlatformIDsWhere(func(spec domain.PlatformSpec) bool {
			return spec.Gateway == domain.PlatformGatewayOpenAI || spec.ID == service.PlatformKiro
		})...)
}

// isResponsesWebSocketCompositePlatform 限定 composite 分组在 Responses WebSocket
// 上可服务的目标平台。CN 供应商（kimi/zhipu/deepseek）刻意排除：其账号无法通过
// WSv2 ingress 的 transport 过滤，且 WS HTTP 桥没有面向 CN 的 Responses 转换，
// 放行只会把明确的策略拒绝变成误导性的 "no available account"。
func isResponsesWebSocketCompositePlatform(platform string) bool {
	switch platform {
	case service.PlatformOpenAI, service.PlatformGrok:
		return true
	default:
		return false
	}
}

// NewOpenAIGatewayHandler creates a new OpenAIGatewayHandler.
func NewOpenAIGatewayHandler(
	gatewayService *service.OpenAIGatewayService,
	deps ...any,
) *OpenAIGatewayHandler {
	var settingService *service.SettingService
	var kiroGatewayService *service.KiroGatewayService
	var concurrencyService *service.ConcurrencyService
	var billingCacheService *service.BillingCacheService
	var usageService *service.UsageService
	var apiKeyService *service.APIKeyService
	var usageRecordWorkerPool *service.UsageRecordWorkerPool
	var errorPassthroughService *service.ErrorPassthroughService
	var contentModerationService *service.ContentModerationService
	var securityAuditCoordinator *securityaudit.Coordinator
	var grokEligibilityProber grokMediaEligibilityProber
	var opsService *service.OpsService
	var cfg *config.Config
	for _, dep := range deps {
		switch v := dep.(type) {
		case *service.KiroGatewayService:
			kiroGatewayService = v
		case *service.ConcurrencyService:
			concurrencyService = v
		case *service.BillingCacheService:
			billingCacheService = v
		case *service.UsageService:
			usageService = v
		case *service.APIKeyService:
			apiKeyService = v
		case *service.UsageRecordWorkerPool:
			usageRecordWorkerPool = v
		case *service.ErrorPassthroughService:
			errorPassthroughService = v
		case *service.ContentModerationService:
			contentModerationService = v
		case *securityaudit.Coordinator:
			securityAuditCoordinator = v
		case grokMediaEligibilityProber:
			grokEligibilityProber = v
		case *service.OpsService:
			opsService = v
		case *config.Config:
			cfg = v
		case *service.SettingService:
			settingService = v
		}
	}
	pingInterval := defaultPingInterval
	maxAccountSwitches := 3
	if cfg != nil {
		pingInterval = time.Duration(cfg.Concurrency.PingInterval) * time.Second
		if cfg.Gateway.MaxAccountSwitches > 0 {
			maxAccountSwitches = cfg.Gateway.MaxAccountSwitches
		}
	}
	concurrencyHelper := NewConcurrencyHelper(concurrencyService, SSEPingFormatComment, pingInterval)
	concurrencyHelper.EnableOpenAIQueueEvents()
	return &OpenAIGatewayHandler{
		gatewayService:             gatewayService,
		kiroGatewayService:         kiroGatewayService,
		billingCacheService:        billingCacheService,
		usageService:               usageService,
		apiKeyService:              apiKeyService,
		usageRecordWorkerPool:      usageRecordWorkerPool,
		errorPassthroughService:    errorPassthroughService,
		contentModerationService:   contentModerationService,
		securityAuditCoordinator:   securityAuditCoordinator,
		grokMediaEligibilityProber: grokEligibilityProber,
		opsService:                 opsService,
		concurrencyHelper:          concurrencyHelper,
		imageLimiter:               &imageConcurrencyLimiter{},
		maxAccountSwitches:         maxAccountSwitches,
		cfg:                        cfg,
		settingService:             settingService,
	}
}

// SetKiroGatewayService attaches Kiro native forwarding without changing the
// constructor contract used by existing handlers and tests.
func (h *OpenAIGatewayHandler) SetKiroGatewayService(kiroGatewayService *service.KiroGatewayService) {
	if h == nil {
		return
	}
	h.kiroGatewayService = kiroGatewayService
}

// Responses handles OpenAI Responses API endpoint
// POST /openai/v1/responses
func resolveOpenAIResponsesRequiredCapability(compactPath bool, requestedModel string, body []byte) (service.OpenAIEndpointCapability, string) {
	if compactPath {
		return service.OpenAIEndpointCapabilityResponsesCompact, ""
	}
	nativeReasons := apicompat.ResponsesRequestNativeResponsesReasonsFromBody(body)
	if len(nativeReasons) == 0 || canAttemptOpenAIResponsesChatFallback(requestedModel, nativeReasons, body) {
		return service.OpenAIEndpointCapabilityResponses, ""
	}
	return service.OpenAIEndpointCapabilityResponsesNative, apicompat.ResponsesRequestChatUpstreamUnsupportedMessage(nativeReasons)
}

func canAttemptOpenAIResponsesChatFallback(requestedModel string, nativeReasons []string, body []byte) bool {
	if len(nativeReasons) == 0 || !isOpenAIResponsesChatFallbackModel(requestedModel) {
		return false
	}
	for _, reason := range nativeReasons {
		switch strings.TrimSpace(reason) {
		case "include", "reasoning.summary", "tools":
			continue
		case "input":
			if apicompat.ResponsesRequestInputOnlyChatCompletionsCompatItemsFromBody(body) {
				continue
			}
			return false
		default:
			return false
		}
	}
	return true
}

func isOpenAIResponsesChatFallbackModel(model string) bool {
	normalized := strings.ToLower(strings.TrimSpace(model))
	if normalized == "" || service.IsKnownKiroRequestedModel(normalized) {
		return false
	}
	return strings.HasPrefix(normalized, "gpt-") ||
		strings.HasPrefix(normalized, "o1") ||
		strings.HasPrefix(normalized, "o3") ||
		strings.HasPrefix(normalized, "o4")
}

func openAIChannelRestrictionDecision(err error) service.OpenAIAccountScheduleDecision {
	return service.OpenAIAccountScheduleDecision{
		FailureReason: service.OpenAISelectionFailureReasonChannelModelRestricted,
		FailureDetail: strings.TrimSpace(err.Error()),
	}
}

func openAIResponsesEndpointCapabilityClientMessage(err error, requiredCapability service.OpenAIEndpointCapability) string {
	if !service.IsOpenAIAccountSelectionFailureReason(err, service.OpenAISelectionFailureReasonEndpointIncompatible) {
		return ""
	}
	return service.ResolveOpenAIEndpointCapabilityClientMessage(service.OpenAISelectionFailureReasonEndpointIncompatible, requiredCapability)
}

func openAIEndpointCapabilityCloseReason(err error, requiredCapability service.OpenAIEndpointCapability, requestedModel string) string {
	reason, _, ok := service.OpenAIAccountSelectionFailure(err)
	if !ok {
		return ""
	}
	return service.ResolveOpenAIEndpointCapabilityCloseReasonForModel(reason, requiredCapability, requestedModel)
}

func (h *OpenAIGatewayHandler) Responses(c *gin.Context) {
	// 局部兜底：确保该 handler 内部任何 panic 都不会击穿到进程级。
	streamStarted := false
	defer h.recoverResponsesPanic(c, &streamStarted)
	compactStartedAt := time.Now()
	defer h.logOpenAIRemoteCompactOutcome(c, compactStartedAt)
	setOpenAIClientTransportHTTP(c)
	bindOpenAIIDEExtensionEventAllowance(c, h)

	requestStart := time.Now()

	// Get apiKey and user from context (set by ApiKeyAuth middleware)
	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return
	}

	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusInternalServerError, "api_error", "User context not found")
		return
	}
	reqLog := requestLogger(
		c,
		"handler.openai_gateway.responses",
		zap.Int64("user_id", subject.UserID),
		zap.Int64("api_key_id", apiKey.ID),
		zap.Any("group_id", apiKey.GroupID),
	)
	if !h.ensureResponsesDependencies(c, reqLog) {
		return
	}

	// Read request body
	body, err := readLenientJSONRequestBodyWithPrealloc(c.Request, h.cfg)
	if err != nil {
		if handleRequestBodyReadError(c, reqLog, err) {
			return
		}
		status, message := requestBodyReadFailure(reqLog, c.Request, err)
		h.errorResponse(c, status, "invalid_request_error", message)
		return
	}

	if len(body) == 0 {
		middleware2.RecordExcelDashboardIngressMessage(c, "Request body is empty")
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Request body is empty")
		return
	}

	// Reject invalid UTF-8 before JSON transformation so malformed bytes do not
	// become retryable upstream errors.
	if !utf8.Valid(body) {
		const message = "Request body must be valid UTF-8 JSON. Send UTF-8 encoded bytes."
		middleware2.RecordExcelDashboardIngressMessage(c, message)
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", message)
		return
	}

	setOpsRequestContext(c, "", false)
	sessionHashBody := body
	body, ok = h.normalizeOpenAIResponsesCompactRequest(c, reqLog, body)
	if !ok {
		return
	}
	legacyCompact := service.IsOpenAIResponsesCompactPath(c)
	nativeV2 := isBareOpenAIResponsesPath(c) && isOpenAIRemoteCompactionV2Request(body)
	if nativeV2 {
		// 原生 v2 压缩出站前补注 x-codex-beta-features: remote_compaction_v2，
		// 与真实 Codex 线型一致（网关链剥头后本级负责恢复，#5586）。
		service.MarkOpenAINativeCompactionV2(c)
	}
	// body-signal compact：上游 unary 等待期间向下游发 SSE 注释行心跳，防止
	// 反向代理空闲超时掐断长压缩连接（#3887）。首拍延迟一个心跳间隔，快速
	// 失败仍走 JSON+状态码链路；未标记客户端流式或间隔为 0 时是 no-op。
	stopCompactKeepalive := service.StartOpenAICompactSSEKeepalive(c, h.openAICompactKeepaliveInterval())
	defer stopCompactKeepalive()

	// 校验请求体 JSON 合法性
	if !gjson.ValidBytes(body) {
		logRequestBodyParseFailure(reqLog, body, nil)
		middleware2.RecordExcelDashboardIngressMessage(c, "Failed to parse request body")
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Failed to parse request body")
		return
	}

	// 使用 gjson 只读提取字段做校验，避免完整 Unmarshal
	modelResult := gjson.GetBytes(body, "model")
	if !modelResult.Exists() || modelResult.Type != gjson.String || modelResult.String() == "" {
		middleware2.RecordExcelDashboardIngressMessage(c, "model is required")
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "model is required")
		return
	}
	reqModel := modelResult.String()
	clientRequestModel := clientRequestedModel(c, reqModel)
	ensureCompositeTargetPlatform(c, apiKey, reqModel)
	if !openAICompatibleTextTargetAllowed(c, apiKey, reqModel) {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Model is not supported by this OpenAI-compatible endpoint for composite groups")
		return
	}
	siwcOriginalBody := body
	if normalizedBody, changed := normalizeCodexUntrustedContext(body); changed {
		body = normalizedBody
		reqLog.Info("openai.codex_untrusted_context_normalized",
			zap.String("normalization", "call_output_to_user_message"),
		)
	}
	if normalizedBody, changed := normalizeCodexAutomationBootstrap(body); changed {
		body = normalizedBody
		reqLog.Info("openai.codex_automation_bootstrap_normalized",
			zap.String("normalization", "call_output_to_user_message"),
		)
	}
	if normalizedBody, changed := normalizeCodexDelegationBootstrap(body); changed {
		body = normalizedBody
		reqLog.Info("openai.codex_delegation_bootstrap_normalized",
			zap.String("normalization", "call_output_to_user_message"),
		)
	}

	reqStream, ok := parseOpenAICompatibleStream(body)
	if !ok {
		middleware2.RecordExcelDashboardIngressMessage(c, invalidStreamFieldTypeMessage)
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", invalidStreamFieldTypeMessage)
		return
	}
	if _, err := service.ValidateOpenAIServiceTierField(body); err != nil {
		middleware2.RecordExcelDashboardIngressError(c, err)
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	bodyRef := service.NewRequestBodyRef(body)
	parsedReq, _ := service.ParseGatewayRequest(bodyRef, "responses")
	if parsedReq == nil {
		parsedReq = &service.ParsedRequest{Model: reqModel, Stream: reqStream, Body: bodyRef}
	}
	defer func() {
		if !compositePlatformYieldPending(c) {
			writeOpenAIStreamRectifierQueueFinalClearEvent(c, &streamStarted, reqStream)
		}
	}()
	if reqStream {
		bindOpenAIStreamQueueNotifier(c, &streamStarted)
	}
	reqLog = reqLog.With(zap.String("model", reqModel), zap.Bool("stream", reqStream))
	previousResponseID := strings.TrimSpace(gjson.GetBytes(body, "previous_response_id").String())
	if previousResponseID != "" {
		previousResponseIDKind := service.ClassifyOpenAIPreviousResponseIDKind(previousResponseID)
		reqLog = reqLog.With(
			zap.Bool("has_previous_response_id", true),
			zap.String("previous_response_id_kind", previousResponseIDKind),
			zap.Int("previous_response_id_len", len(previousResponseID)),
		)
		if previousResponseIDKind == service.OpenAIPreviousResponseIDKindMessageID {
			reqLog.Warn("openai.request_validation_failed",
				zap.String("reason", "previous_response_id_looks_like_message_id"),
			)
			h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "previous_response_id must be a response.id (resp_*), not a message id")
			return
		}
		groupID := int64(0)
		if apiKey.GroupID != nil {
			groupID = *apiKey.GroupID
		}
		owned, ownershipErr := h.gatewayService.ValidateOpenAIHTTPResponseOwner(
			c.Request.Context(),
			groupID,
			previousResponseID,
			subject.UserID,
			apiKey.ID,
		)
		if ownershipErr != nil {
			reqLog.Warn("openai.previous_response_owner_lookup_failed", zap.Error(ownershipErr))
		}
		if !owned {
			reqLog.Warn("openai.request_validation_failed", zap.String("reason", "previous_response_owner_mismatch"))
			h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "previous_response_id is not available for this user")
			return
		}
	}
	service.SetOpenAIHTTPResponseOwner(c, subject.UserID, apiKey.ID)

	setOpsRequestContext(c, reqModel, reqStream)
	setOpsEndpointContext(c, "", int16(service.RequestTypeFromLegacy(reqStream, false)))

	if decision := h.checkSecurityAudit(c, reqLog, apiKey, subject, service.ContentModerationProtocolOpenAIResponses, reqModel, body); decision != nil && !decision.AllowNextStage {
		h.openAISecurityAuditError(c, decision)
		return
	}

	requestPlatform := openAICompatibleRequestPlatform(c.Request.Context(), apiKey)

	// capability 意图排除被动 image_gen namespace，避免普通 Codex 请求误占生图并发槽位。
	// 禁用生图时仅按结构化模型/工具信号处理：图片模型硬拒绝，图片工具与 tool_choice
	// 从普通文本请求中剥离或降级，不对 prompt/input 文本做自然语言猜测。
	imageIntent := service.IsExplicitImageGenerationIntent("/v1/responses", reqModel, body)
	if !service.GroupAllowsImageGeneration(apiKey.Group) {
		policyBody := service.CloneRequestMapForImageIntent(body)
		changed, blocked := service.ApplyOpenAIImageGenerationDisabledPolicy("/v1/responses", reqModel, policyBody)
		if blocked {
			h.errorResponse(c, http.StatusForbidden, "permission_error", service.ImageGenerationPermissionMessage())
			return
		}
		if changed {
			updatedBody, marshalErr := json.Marshal(policyBody)
			if marshalErr != nil {
				h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Failed to normalize request body")
				return
			}
			body = updatedBody
			bodyRef = service.NewRequestBodyRef(body)
			if parsedReq != nil {
				parsedReq.ReplaceBody(updatedBody)
			}
		}
		imageIntent = service.IsExplicitImageGenerationIntent("/v1/responses", reqModel, body)
		if imageIntent {
			h.errorResponse(c, http.StatusForbidden, "permission_error", service.ImageGenerationPermissionMessage())
			return
		}
	}
	if imageIntent && requestPlatform == service.PlatformKiro {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Image generation is not supported for Kiro Responses requests")
		return
	}
	var imageReleaseFunc func()
	if imageIntent {
		var imageAcquired bool
		imageReleaseFunc, imageAcquired = h.acquireImageGenerationSlot(c, streamStarted)
		if !imageAcquired {
			return
		}
		if imageReleaseFunc != nil {
			defer imageReleaseFunc()
		}
	}

	// 解析渠道级模型映射
	channelMapping, _ := h.gatewayService.ResolveChannelMappingAndRestrict(c.Request.Context(), apiKey.GroupID, reqModel)
	reasoningPolicyBody := body
	imageTask, err := h.prepareResponsesImageTask(c, apiKey, reasoningPolicyBody, reqModel, channelMapping)
	if err != nil {
		respondOpenAIImageTaskPreparationError(c, err, h.errorResponse)
		return
	}
	if imageTask == nil {
		if cappedBody, changed, err := applyOpenAIReasoningEffortPolicyForRequest(c, apiKey, body); err != nil {
			respondOpenAIReasoningEffortPolicyError(c, err, h.errorResponse)
			return
		} else if changed {
			body = cappedBody
			bodyRef = service.NewRequestBodyRef(body)
			parsedReq.ReplaceBody(body)
		}
	}
	forwardBody := openAIModelMappedBody(body, channelMapping.Mapped, channelMapping.MappedModel, h.gatewayService.ReplaceModelInBody)
	seedOpenAIForwardImageIntentHint(c, channelMapping.Mapped, imageIntent)
	forwardModel := reqModel
	if channelMapping.Mapped {
		forwardModel = channelMapping.MappedModel
	}
	c.Request = c.Request.WithContext(service.WithOpenAIForwardModel(
		c.Request.Context(),
		forwardModel,
		legacyCompact,
	))
	c.Request = c.Request.WithContext(h.withOpenAIImageGenerationToolContext(c, apiKey, service.OpenAIImageProtocolResponses, forwardModel, body, imageTask))
	imageSizeRouted := requestPlatform == service.PlatformOpenAI && (imageTask != nil || imageIntent || service.IsOpenAIImageGenerationModel(forwardModel))
	imageSize := service.OpenAIResponsesImageRequestSize(body)

	// 绑定错误透传服务，允许 service 层在非 failover 错误场景复用规则。
	if h.errorPassthroughService != nil {
		service.BindErrorPassthroughService(c, h.errorPassthroughService)
	}

	// Get subscription info (may be nil)
	subscription, _ := middleware2.GetSubscriptionFromContext(c)

	service.SetOpsLatencyMs(c, service.OpsAuthLatencyMsKey, time.Since(requestStart).Milliseconds())
	routingStart := time.Now()

	userReleaseFunc, acquired := h.acquireGenerationUserSlot(c, subject.UserID, subject.Concurrency, reqStream, &streamStarted, reqLog)
	if !acquired {
		return
	}
	// 确保请求取消时也会释放槽位，避免长连接被动中断造成泄漏
	if userReleaseFunc != nil {
		defer userReleaseFunc()
	}

	// 2. Re-check billing eligibility after wait
	if err := h.billingCacheService.CheckBillingEligibility(c.Request.Context(), apiKey.User, apiKey, apiKey.Group, subscription, service.QuotaPlatform(c.Request.Context(), apiKey)); err != nil {
		reqLog.Info("openai.billing_eligibility_check_failed", zap.Error(err))
		if tryAdvanceAPIKeyToNextBillingGroupAfterValidationFailure(c, &apiKey, &subscription, err, streamStarted, false, func(nextKey *service.APIKey, nextSub *service.UserSubscription) error {
			reqModel, body = rebindBillingGroupRequestModel(c, nextKey, clientRequestModel, body)
			reasoningPolicyBody = service.ReplaceModelInBody(reasoningPolicyBody, reqModel)
			bodyRef = service.NewRequestBodyRef(body)
			parsedReq.Model = reqModel
			parsedReq.ReplaceBody(body)
			if nextKey.Group != nil && nextKey.Group.ClaudeCodeOnly {
				return service.ErrGroupEndpointNotSupported
			}
			if imageIntent && !service.GroupAllowsImageGeneration(nextKey.Group) {
				return service.ErrGroupImageNotSupported
			}
			if err := h.resolveOpenAIImagePolicyCompositeTarget(c, nextKey, clientRequestModel, reqModel, service.CompositeRouteEndpointResponses); err != nil {
				return err
			}
			if imageTask != nil && nextKey.Group != nil && nextKey.Group.Platform == service.PlatformComposite && effectiveAPIKeyPlatform(c, nextKey) != service.PlatformOpenAI {
				return service.ErrGroupEndpointNotSupported
			}
			nextMapping, _ := h.gatewayService.ResolveChannelMappingAndRestrict(c.Request.Context(), nextKey.GroupID, reqModel)
			nextTask, prepareErr := h.prepareResponsesImageTask(c, nextKey, reasoningPolicyBody, reqModel, nextMapping, clientRequestModel)
			if prepareErr != nil {
				return prepareErr
			}
			if nextTask != nil && !service.GroupAllowsImageGeneration(nextKey.Group) {
				return service.ErrGroupImageNotSupported
			}
			nextBody := reasoningPolicyBody
			if nextTask == nil {
				var policyErr error
				nextBody, _, policyErr = applyOpenAIReasoningEffortPolicyForRequest(c, nextKey, reasoningPolicyBody)
				if policyErr != nil {
					return policyErr
				}
			}
			if err := h.billingCacheService.CheckBillingEligibility(c.Request.Context(), nextKey.User, nextKey, nextKey.Group, nextSub, service.QuotaPlatform(c.Request.Context(), nextKey)); err != nil {
				return err
			}
			imageTask, body = nextTask, nextBody
			bodyRef = service.NewRequestBodyRef(body)
			parsedReq.ReplaceBody(body)
			return nil
		}) {
			if compositePlatformYieldPending(c) {
				return
			}
			channelMapping, _ = h.gatewayService.ResolveChannelMappingAndRestrict(c.Request.Context(), apiKey.GroupID, reqModel)
			forwardBody = openAIModelMappedBody(body, channelMapping.Mapped, channelMapping.MappedModel, h.gatewayService.ReplaceModelInBody)
			forwardModel = openAIChannelForwardModel(channelMapping, reqModel)
			c.Request = c.Request.WithContext(service.WithOpenAIForwardModel(c.Request.Context(), forwardModel, legacyCompact))
			requestPlatform = openAICompatibleRequestPlatform(c.Request.Context(), apiKey)
			imageIntent = service.IsExplicitImageGenerationIntent("/v1/responses", reqModel, body)
			c.Request = c.Request.WithContext(h.withOpenAIImageGenerationToolContext(c, apiKey, service.OpenAIImageProtocolResponses, forwardModel, body, imageTask))
			imageSizeRouted = requestPlatform == service.PlatformOpenAI && (imageTask != nil || imageIntent || service.IsOpenAIImageGenerationModel(forwardModel))
			imageSize = service.OpenAIResponsesImageRequestSize(body)
		} else {
			if h.handleOpenAIResponsesMultiGroupRouteUnavailable(c, streamStarted, reqStream) {
				return
			}
			status, code, message, reason, metadata, retryAfter := billingErrorDetailsWithMetadata(c.Request, err)
			if retryAfter > 0 {
				c.Header("Retry-After", strconv.Itoa(retryAfter))
			}
			h.handleStreamingAwareErrorWithMetadata(c, status, code, message, reason, metadata, streamStarted)
			return
		}
	}

	// 余额模式在途预留：防止并发请求在预检时看到同一份余额而集体透支。
	inflightRelease, err := reserveInflightBalance(c, h.billingCacheService, h.gatewayService, apiKey, subscription, tokenInflightEstimate(reqModel, body))
	if err != nil {
		reqLog.Info("openai.inflight_reservation_rejected", zap.Error(err))
		status, code, message, retryAfter := billingErrorDetails(c.Request, err)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.handleStreamingAwareError(c, status, code, message, streamStarted)
		return
	}
	defer inflightRelease()

	// 图像专用路由前保留 Responses 公共会话哈希与 cyber 拦截语义。
	sessionHash := h.gatewayService.GenerateSessionHash(c, sessionHashBody)
	// 重试循环可能为池模式账号改写 sessionHash，Kiro 会话缓存 key 取改写前的原始值。
	kiroCacheKey := sessionHash
	if h.rejectIfCyberSessionBlocked(c, apiKey, sessionHashBody, reqModel, cyberBlockFormatResponses) {
		return
	}
	c.Request = c.Request.WithContext(service.WithOpenAIGuardianParentAffinity(
		c.Request.Context(), c, sessionHashBody, reqModel,
	))
	// 上游已将原生 remote compaction v2 与 legacy /responses/compact 分离：
	// 只有 legacy compact 才启用 compact_model_mapping，native v2 仅要求原生 Responses 能力。
	requireCompact := legacyCompact
	needsResponses := nativeV2 || legacyCompact
	var requireOpenAICompact bool
	var requiredCapability service.OpenAIEndpointCapability
	var nativeResponsesCompatMessage string
	refreshResponsesRequiredCapability := func() {
		requireOpenAICompact = requireCompact && requestPlatform == service.PlatformOpenAI
		requiredCapability = openAIResponsesRequiredCapabilityForRequest(imageIntent, needsResponses, requestPlatform)
		nativeResponsesCompatMessage = ""
		if requestPlatform == service.PlatformGrok {
			requiredCapability = service.OpenAIEndpointCapabilityChatCompletions
		} else if requireOpenAICompact {
			requiredCapability = service.OpenAIEndpointCapabilityResponsesCompact
		} else {
			nativeReasons := apicompat.ResponsesRequestNativeResponsesReasonsFromBody(body)
			requiresNativeResponses := nativeV2 || len(nativeReasons) > 0
			if !nativeV2 && requiresNativeResponses && requestPlatform == service.PlatformKiro {
				requiresNativeResponses = false
				for _, reason := range nativeReasons {
					switch strings.TrimSpace(reason) {
					case "include", "reasoning.summary", "tools":
						// Kiro 兼容层会丢弃 include、reasoning.summary 和非 function tools。
					case "input":
						requiresNativeResponses = !apicompat.ResponsesRequestInputOnlyKiroCompatSoftNativeItemsFromBody(body)
					default:
						requiresNativeResponses = true
					}
					if requiresNativeResponses {
						break
					}
				}
			}
			if requiresNativeResponses {
				requiredCapability = service.OpenAIEndpointCapabilityResponsesNative
				nativeResponsesCompatMessage = "This request requires native /v1/responses semantics and cannot use stateless /v1/responses compatibility; unsupported fields: " + strings.Join(nativeReasons, ", ")
			}
		}
	}
	refreshResponsesRequiredCapability()
	if h.maybeHandleResponsesImageRoute(
		c,
		apiKey,
		subject,
		subscription,
		body,
		reqModel,
		requiredCapability,
		channelMapping,
		routingStart,
		&streamStarted,
		reqLog,
		imageTask,
	) {
		return
	}

	if imageIntent && requestPlatform == service.PlatformOpenAI {
		// 生图不能降级到 Chat Completions 兼容路径，必须使用原生 Responses 上游。
		requiredCapability = service.OpenAIEndpointCapabilityResponsesNative
	}

	maxAccountSwitches := h.maxAccountSwitches
	switchCount := 0
	firstOutputTimeoutSwitchCount := 0
	profitVetoCount := 0
	rectifierScope := openAIStreamRectifierScope(EndpointResponses, reqModel, channelMapping, apiKey.GroupID)
	requestRectifierCtx := service.WithOpenAIStreamRectifierAdaptiveScope(c.Request.Context(), rectifierScope)
	rectifierPolicy := h.gatewayService.ResolveOpenAIStreamRectifierPolicy(requestRectifierCtx)
	requestRectifierCtx = service.WithOpenAIStreamRectifierPolicy(requestRectifierCtx, rectifierPolicy)
	recordRectifierSamples := shouldRecordOpenAIStreamRectifierSamples(reqStream, rectifierPolicy)
	rectifierState := newOpenAIRectifierAttemptState()
	schedulerBucket := h.gatewayService.ResolveOpenAISchedulerBucketString(apiKey.GroupID)
	failedAccountIDs := make(map[int64]struct{})
	sameAccountRetryCount := make(map[int64]int)
	var lastFailoverErr *service.UpstreamFailoverError
	var oauth429FailoverState service.OpenAIOAuth429FailoverState
	var passthroughFailoverState openAIPassthroughFailoverState
	var lastAccountSlotWaitErr error
	var rectifierRetrySelection *service.AccountSelectionResult
	var pendingImageCooldown pendingOpenAIImageCooldownState
	defer pendingImageCooldown.discard()
	resetAccountFailoverAfterBillingGroupAdvance := func() {
		failedAccountIDs = make(map[int64]struct{})
		sameAccountRetryCount = make(map[int64]int)
		lastFailoverErr = nil
		lastAccountSlotWaitErr = nil
		switchCount = 0
		rectifierState.reset()
		rectifierRetrySelection = nil
	}
	refreshResponsesBillingGroupRouteContext := func() {
		resetAccountFailoverAfterBillingGroupAdvance()
		channelMapping, _ = h.gatewayService.ResolveChannelMappingAndRestrict(c.Request.Context(), apiKey.GroupID, reqModel)
		forwardBody = openAIModelMappedBody(body, channelMapping.Mapped, channelMapping.MappedModel, h.gatewayService.ReplaceModelInBody)
		forwardModel = openAIChannelForwardModel(channelMapping, reqModel)
		requestPlatform = openAICompatibleRequestPlatform(c.Request.Context(), apiKey)
		imageIntent = service.IsExplicitImageGenerationIntent("/v1/responses", forwardModel, forwardBody)
		refreshResponsesRequiredCapability()
		if imageIntent && requestPlatform == service.PlatformOpenAI {
			requiredCapability = service.OpenAIEndpointCapabilityResponsesNative
		}
		c.Request = c.Request.WithContext(service.WithOpenAIForwardModel(c.Request.Context(), forwardModel, legacyCompact))
		c.Request = c.Request.WithContext(h.withOpenAIImageGenerationToolContext(c, apiKey, service.OpenAIImageProtocolResponses, forwardModel, body))
		imageSizeRouted = requestPlatform == service.PlatformOpenAI && imageIntent
		imageSize = service.OpenAIResponsesImageRequestSize(body)
		schedulerBucket = h.gatewayService.ResolveOpenAISchedulerBucketString(apiKey.GroupID)
		rectifierScope = openAIStreamRectifierScope(EndpointResponses, reqModel, channelMapping, apiKey.GroupID)
		requestRectifierCtx = service.WithOpenAIStreamRectifierAdaptiveScope(c.Request.Context(), rectifierScope)
		rectifierPolicy = h.gatewayService.ResolveOpenAIStreamRectifierPolicy(requestRectifierCtx)
		requestRectifierCtx = service.WithOpenAIStreamRectifierPolicy(requestRectifierCtx, rectifierPolicy)
		recordRectifierSamples = shouldRecordOpenAIStreamRectifierSamples(reqStream, rectifierPolicy)
	}
	advanceToNextEligibleResponsesBillingGroup := func(failure error) bool {
		return tryAdvanceAPIKeyToNextBillingGroupValidated(c, &apiKey, &subscription, failure, streamStarted, false, func(nextKey *service.APIKey, nextSub *service.UserSubscription) error {
			reqModel, body = rebindBillingGroupRequestModel(c, nextKey, clientRequestModel, body)
			reasoningPolicyBody = service.ReplaceModelInBody(reasoningPolicyBody, reqModel)
			bodyRef = service.NewRequestBodyRef(body)
			parsedReq.Model = reqModel
			parsedReq.ReplaceBody(body)
			if nextKey.Group != nil && nextKey.Group.ClaudeCodeOnly {
				return service.ErrGroupEndpointNotSupported
			}
			if imageIntent && !service.GroupAllowsImageGeneration(nextKey.Group) {
				return service.ErrGroupImageNotSupported
			}
			return h.billingCacheService.CheckBillingEligibility(c.Request.Context(), nextKey.User, nextKey, nextKey.Group, nextSub, service.QuotaPlatform(c.Request.Context(), nextKey))
		})
	}

	// 分组利润控制：请求级装配定价上下文——pricingAt 固定本请求的
	// D 与计费高峰因子，选号、槽位终检与全部 failover 重入共用同一门与阈值。
	// 生图意图只影响能力路由与图片计费，不关门：混合 /v1/responses 请求的
	// token 计费部分仍受利润门保护，独立图片/视频端点才在门外。
	pricingCtx, pricingAt := h.gatewayService.WithOpenAIRequestPricingContext(c.Request.Context(), apiKey.GroupID)
	c.Request = c.Request.WithContext(pricingCtx)

	for {
		// Streaming Forward intentionally detaches the upstream request so usage can
		// be drained after a disconnect. Re-check the client context before every
		// account attempt so a canceled request never starts a failover replay.
		if !openAIRequestAllowsFailoverReplay(c) {
			return
		}
		var (
			selection                *service.AccountSelectionResult
			scheduleDecision         service.OpenAIAccountScheduleDecision
			err                      error
			reusedRectifierSelection bool
		)
		if rectifierRetrySelection != nil {
			reusedRectifierSelection = true
			selection = rectifierRetrySelection
			rectifierRetrySelection = nil
		} else {
			reqLog.Debug("openai.account_selecting", zap.Int("excluded_account_count", len(failedAccountIDs)))
			if restrictionErr := h.gatewayService.OpenAIRequestChannelRestrictionError(c.Request.Context(), apiKey.GroupID, reqModel); restrictionErr != nil {
				err = restrictionErr
				scheduleDecision = openAIChannelRestrictionDecision(restrictionErr)
			} else {
				selection, scheduleDecision, err = h.gatewayService.SelectAccountWithSchedulerForCapability(
					c.Request.Context(),
					apiKey.GroupID,
					previousResponseID,
					sessionHash,
					reqModel,
					failedAccountIDs,
					service.OpenAIUpstreamTransportAny,
					requiredCapability,
					requireOpenAICompact,
					false,
					!imageIntent,
					requestPlatform,
				)
			}
		}
		if err != nil {
			pendingImageCooldown.finalizeBeforeUpstreamAttempt(c.Request.Context())
			if h.handleOpenAIAccountSelectFailureAbort(c, reqLog, "openai.account_select_failed", apiKey.GroupID, apiKey.Group, reqModel, scheduleDecision, openAICompatibleSelectionErrorForLog(err, requestPlatform), len(failedAccountIDs), streamStarted) {
				return
			}
			markOpsRoutingCapacityLimitedIfNoAvailable(c, err)
			if tryYieldCompositePlatform(c, billingGroupSelectionFailoverCause(err, lastFailoverErr), streamStarted, previousResponseID != "" || imageIntent, false) {
				return
			}
			recordCurrentBillingGroupAccountFailure(c, err, streamStarted, false)
			if advanceToNextEligibleResponsesBillingGroup(billingGroupSelectionFailoverCause(err, lastFailoverErr)) {
				if compositePlatformYieldPending(c) {
					return
				}
				refreshResponsesBillingGroupRouteContext()
				continue
			}
			if h.handleOpenAIResponsesMultiGroupRouteUnavailable(c, streamStarted, reqStream) {
				return
			}
			if len(failedAccountIDs) == 0 || !isBillingGroupAccountExhaustion(err) {
				if legacyCompact && errors.Is(err, service.ErrNoAvailableCompactAccounts) {
					markOpsRoutingCapacityLimitedIfNoAvailable(c, err)
					clientMessage := openAIResponsesEndpointCapabilityClientMessage(err, requiredCapability)
					if clientMessage == "" {
						clientMessage = "No available OpenAI accounts support /responses/compact"
					}
					h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "compact_not_supported", clientMessage, streamStarted)
					return
				}
				if message := h.openAIForcedImageToolNoAccountMessage(c, apiKey, scheduleDecision, err); message != "" {
					markOpsRoutingCapacityLimitedIfNoAvailable(c, err)
					h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "api_error", message, streamStarted)
					return
				}
				if nativeResponsesCompatMessage != "" && service.IsOpenAIAccountSelectionFailureReason(err, service.OpenAISelectionFailureReasonEndpointIncompatible) {
					h.handleStreamingAwareError(c, http.StatusBadRequest, "invalid_request_error", nativeResponsesCompatMessage, streamStarted)
					return
				}
				if h.handleOpenAIImageLocalError(c, err, streamStarted) {
					return
				}
				if imageSizeRouted {
					if tier, unsupported := h.gatewayService.OpenAIImageSizeTierUnsupported(c.Request.Context(), apiKey.GroupID, forwardModel, imageSize, requiredCapability, ""); unsupported {
						service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
						h.handleStreamingAwareError(c, http.StatusBadRequest, "invalid_request_error", service.OpenAIImageSizeTierUnsupportedMessage(imageSize, tier), streamStarted)
						return
					}
				}
				cls := classifyNoAccountErrorFromGin(c, h.gatewayService, apiKey, reqModel, reqModel, requestPlatform)
				cls = classifySelectionFailureError(err, cls)
				clientMessage := openAIResponsesEndpointCapabilityClientMessage(err, requiredCapability)
				if clientMessage == "" {
					clientMessage = service.ResolveOpenAIEndpointCapabilityClientMessage(scheduleDecision.FailureReason, requiredCapability)
				}
				if clientMessage != "" {
					markOpsRoutingCapacityLimitedIfNoAvailable(c, err)
					h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "api_error", clientMessage, streamStarted)
					return
				}
				if cls.ModelNotFound {
					h.handleStreamingAwareError(c, cls.Status, cls.ErrType, cls.Message, streamStarted)
					return
				}
				markOpsRoutingCapacityLimitedIfNoAvailable(c, err)
				h.handleOpenAINoAvailableAccounts(c, http.StatusServiceUnavailable, apiKey.GroupID, apiKey.Group, reqModel, scheduleDecision, err, len(failedAccountIDs), streamStarted)
				return
			}
			streamErrorMode := streamStarted || reqStream
			if lastFailoverErr != nil {
				streamErrorMode = shouldEmitOpenAIResponsesFailoverAsSSE(streamStarted || c.Writer.Written(), reqStream, lastFailoverErr)
				h.handleFailoverExhausted(c, lastFailoverErr, streamErrorMode)
			} else if lastAccountSlotWaitErr != nil {
				h.handleConcurrencyError(c, lastAccountSlotWaitErr, "account", streamErrorMode)
			} else {
				h.handleFailoverExhaustedSimple(c, 502, streamErrorMode)
			}
			return
		}
		if selection == nil || selection.Account == nil {
			pendingImageCooldown.finalizeBeforeUpstreamAttempt(c.Request.Context())
			markOpsRoutingCapacityLimited(c)
			if tryYieldCompositePlatform(c, billingGroupSelectionFailoverCause(service.ErrNoAvailableAccounts, lastFailoverErr), streamStarted, previousResponseID != "" || imageIntent, false) {
				return
			}
			recordCurrentBillingGroupAccountFailure(c, service.ErrNoAvailableAccounts, streamStarted, false)
			if advanceToNextEligibleResponsesBillingGroup(billingGroupSelectionFailoverCause(service.ErrNoAvailableAccounts, lastFailoverErr)) {
				if compositePlatformYieldPending(c) {
					return
				}
				refreshResponsesBillingGroupRouteContext()
				continue
			}
			if h.handleOpenAIResponsesMultiGroupRouteUnavailable(c, streamStarted, reqStream) {
				return
			}
			if message := h.openAIForcedImageToolNoAccountMessage(c, apiKey, scheduleDecision, nil); message != "" {
				markOpsRoutingCapacityLimited(c)
				h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "api_error", message, streamStarted)
				return
			}
			cls := classifyOpenAICompatibleNoAccountErrorFromGin(c, h.gatewayService, apiKey, reqModel, reqModel)
			if cls.ModelNotFound {
				h.handleStreamingAwareError(c, cls.Status, cls.ErrType, cls.Message, streamStarted)
				return
			}
			if len(failedAccountIDs) > 0 && lastFailoverErr == nil && lastAccountSlotWaitErr != nil {
				h.handleConcurrencyError(c, lastAccountSlotWaitErr, "account", streamStarted)
				return
			}
			markOpsRoutingCapacityLimited(c)
			h.handleOpenAINoAvailableAccounts(c, http.StatusServiceUnavailable, apiKey.GroupID, apiKey.Group, reqModel, scheduleDecision, service.ErrNoAvailableAccounts, len(failedAccountIDs), streamStarted)
			return
		}
		if previousResponseID != "" && selection != nil && selection.Account != nil {
			reqLog.Debug("openai.account_selected_with_previous_response_id", zap.Int64("account_id", selection.Account.ID))
		}
		if !reusedRectifierSelection {
			reqLog.Debug("openai.account_schedule_decision",
				zap.String("layer", scheduleDecision.Layer),
				zap.Bool("sticky_previous_hit", scheduleDecision.StickyPreviousHit),
				zap.Bool("sticky_session_hit", scheduleDecision.StickySessionHit),
				zap.Int("candidate_count", scheduleDecision.CandidateCount),
				zap.Int("top_k", scheduleDecision.TopK),
				zap.Int64("latency_ms", scheduleDecision.LatencyMs),
				zap.Float64("load_skew", scheduleDecision.LoadSkew),
			)
		}
		if !admitOpenAISiwcCandidate(c, selection, service.OpenAISiwcResponsesRequest, siwcOriginalBody, failedAccountIDs) {
			continue
		}
		account := selection.Account
		if account.IsOpenAISiwc() {
			body = restoreOpenAISiwcInput(body, siwcOriginalBody)
			forwardBody = restoreOpenAISiwcInput(forwardBody, siwcOriginalBody)
			bodyRef = service.NewRequestBodyRef(body)
			parsedReq.ReplaceBody(body)
		}
		if previousResponseID != "" && requestPlatform == service.PlatformOpenAI && !account.IsOpenAIApiKey() && !account.IsOpenAISiwc() {
			// The public Responses HTTP API supports previous_response_id on API-key
			// accounts. OAuth/SetupToken upstreams do not, so keep searching instead
			// of silently deleting continuation state from a mixed account pool.
			failedAccountIDs[account.ID] = struct{}{}
			if selection.ReleaseFunc != nil {
				selection.ReleaseFunc()
				selection.ReleaseFunc = nil
			}
			lastFailoverErr = &service.UpstreamFailoverError{
				Origin:           service.GatewayFailureOriginLocal,
				StatusCode:       http.StatusBadRequest,
				Stage:            service.GatewayFailureStageInference,
				Scope:            service.GatewayFailureScopeRequest,
				Reason:           service.OpenAIHTTPContinuationUnsupportedReason,
				ClientStatusCode: http.StatusBadRequest,
				ClientMessage:    "previous_response_id requires an OpenAI API-key account for HTTP requests",
			}
			reqLog.Debug("openai.account_skipped_http_continuation_unsupported",
				zap.Int64("account_id", account.ID),
				zap.String("account_type", account.Type),
			)
			continue
		}
		if rejectSelectedAccountIfModerated(c, account.ID, selectionReleaseFunc(selection), h.openAISecurityAuditError) {
			return
		}
		service.StartExcelDashboardToolAccount(c.Request.Context(), account)
		// 选号后再按目标校验，让安全切组仍可进入明确的 Kiro 兼容路径。
		if account.Platform != service.PlatformKiro && !account.IsOpenAISiwc() {
			if !h.validateFunctionCallOutputRequest(c, body, reqLog) {
				pendingImageCooldown.finalizeBeforeUpstreamAttempt(c.Request.Context())
				releaseAcquiredAccountSelection(selection)
				return
			}
		}
		sessionHash = ensureOpenAIPoolModeSessionHash(sessionHash, account)
		reqLog.Debug("openai.account_selected", zap.Int64("account_id", account.ID), zap.String("account_name", account.Name))
		setOpsSelectedAccount(c, account.ID, account.Platform)

		var imageAdmissionPlan *service.OpenAIImageRoutePlan
		if imageSizeRouted {
			toolPlan := h.gatewayService.ResolveOpenAIImageHTTPToolRoutePlan(c.Request.Context(), account, service.OpenAIImageProtocolResponses, forwardBody, "")
			imageAdmissionPlan = &toolPlan
		}
		accountReleaseFunc, acquireStatus, acquireErr := h.acquireResponsesAccountSlotWithDecisionOptions(c, apiKey.GroupID, sessionHash, selection, scheduleDecision, reqStream, &streamStarted, reqLog, openAIAccountSlotAcquireOptions{
			validateAccountAdmission: true,
			imageAdmissionPlan:       imageAdmissionPlan,
			imageAdmissionBound:      previousResponseID != "",
		})
		if acquireStatus != openAIAccountSlotAcquireSucceeded {
			pendingImageCooldown.finalizeBeforeUpstreamAttempt(c.Request.Context())
		}
		switch acquireStatus {
		case openAIAccountSlotAcquireSucceeded:
			if imageAdmissionPlan != nil {
				account = selection.Account
			}
			lastAccountSlotWaitErr = nil
		case openAIAccountSlotAcquireRetrySelection:
			if errors.Is(acquireErr, errOpenAIAccountSlotProfitVetoed) {
				// helper 已释放槽位；利润终检否决只计入独立预算并重新选号。
				if !recordOpenAIProfitVeto(failedAccountIDs, account.ID, &profitVetoCount) {
					if tryYieldCompositePlatform(c, service.ErrNoAvailableAccounts, streamStarted, previousResponseID != "" || imageIntent, false) {
						return
					}
					h.handleOpenAIProfitVetoExhausted(c, streamStarted, reqLog, profitVetoCount)
					return
				}
				continue
			}
			// HTTP continuation cannot rebuild the previous response on another account.
			// Admission already released the slot; do not switch accounts or groups.
			if previousResponseID != "" && errors.Is(acquireErr, service.ErrOpenAISessionAdmission) {
				h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "api_error", "Previous response account session admission failed, please retry later", streamStarted)
				return
			}
			lastAccountSlotWaitErr = acquireErr
			h.gatewayService.RecordOpenAIAccountSwitch()
			failedAccountIDs[account.ID] = struct{}{}
			rectifierState.reset()
			rectifierRetrySelection = nil
			if switchCount >= maxAccountSwitches {
				if tryYieldCompositePlatform(c, openAIAccountSlotExhaustionCause(acquireErr), streamStarted, previousResponseID != "" || imageIntent, false) {
					return
				}
				recordCurrentBillingGroupAccountFailure(c, acquireErr, streamStarted, false)
				if advanceToNextEligibleResponsesBillingGroup(acquireErr) {
					if compositePlatformYieldPending(c) {
						return
					}
					refreshResponsesBillingGroupRouteContext()
					reqLog.Warn("openai.account_capacity_billing_group_switching",
						zap.Int64("account_id", account.ID),
						zap.Int("switch_count", switchCount),
					)
					continue
				}
				if h.handleOpenAIResponsesMultiGroupRouteUnavailable(c, streamStarted, reqStream) {
					return
				}
				h.handleConcurrencyError(c, acquireErr, "account", streamStarted)
				return
			}
			switchCount++
			reqLog.Warn("openai.account_slot_wait_timeout_switching",
				zap.Int64("account_id", account.ID),
				zap.Int("switch_count", switchCount),
				zap.Int("max_switches", maxAccountSwitches),
			)
			continue
		default:
			return
		}

		// Forward request
		service.SetOpsLatencyMs(c, service.OpsRoutingLatencyMsKey, time.Since(routingStart).Milliseconds())
		forwardBodyForAccount := forwardBody
		if account.Platform == service.PlatformKiro {
			forwardBodyForAccount = body
		}
		rectifierUpstreamModel := service.ResolveOpenAIStreamRectifierUpstreamModel(account, strings.TrimSpace(gjson.GetBytes(forwardBodyForAccount, "model").String()), "")
		rectifierScope = openAIStreamRectifierScopeForModel(rectifierUpstreamModel, apiKey.GroupID, EndpointResponses)
		requestRectifierCtx = service.WithOpenAIStreamRectifierAdaptiveScope(c.Request.Context(), rectifierScope)
		rectifierPolicy = h.gatewayService.ResolveOpenAIStreamRectifierPolicy(requestRectifierCtx)
		requestRectifierCtx = service.WithOpenAIStreamRectifierPolicy(requestRectifierCtx, rectifierPolicy)
		recordRectifierSamples = shouldRecordOpenAIStreamRectifierSamples(reqStream, rectifierPolicy)
		forwardStart := time.Now()
		forwardCtx := h.gatewayService.PrepareOpenAIStreamFirstTokenRectifierContext(
			requestRectifierCtx,
			reqStream,
			rectifierState.currentAttempt(service.OpenAIStreamRectifierPhaseResponseHeader),
			rectifierState.currentAttempt(service.OpenAIStreamRectifierPhaseFirstToken),
		)
		if apiKey.GroupID != nil && *apiKey.GroupID > 0 {
			forwardCtx = service.WithHTTPUpstreamPoolGroupID(forwardCtx, *apiKey.GroupID)
		}
		c.Request = c.Request.WithContext(service.WithIntelligenceConditionRequestModel(c.Request.Context(), reqModel))
		forwardCtx = service.WithIntelligenceConditionRequestModel(forwardCtx, reqModel)
		// 扩展余额事件必须先于上游终止事件，但不应阻止后续 failover。
		h.writeOpenAIStreamInitialEvents(c, &streamStarted, reqStream, apiKey, subscription)

		// 快照必须在额度事件之后取得；额度提示是 handler 自身的控制面事件，
		// 不代表本次上游 Forward 已输出业务响应，不能阻止 Kiro/OpenAI failover。
		// 同时扣除 compact 心跳注释字节，避免仅心跳写出被误判为业务输出（#3887）。
		writerSizeBeforeForward := service.OpenAICompactKeepaliveAdjustedWrittenSize(c)
		// 跨 passthrough 边界的 failover：从 Kiro 等透传账号切到 Bedrock 等非透传账号前，
		// 从不可变的 canonical forwardBody 派生本次尝试 body 并整块剔除上游私有的加密
		// reasoning item（含耦合的 id/summary），避免非透传上游 400 拒绝 Kiro reasoning 形态。
		attemptBody := h.deriveOpenAIForwardAttemptBody(reqLog, forwardBody, account, &passthroughFailoverState)
		result, err := func() (*service.OpenAIForwardResult, error) {
			defer func() {
				if accountReleaseFunc != nil {
					accountReleaseFunc()
				}
			}()
			if account.Platform == service.PlatformKiro {
				service.SetActualOpenAIUpstreamEndpoint(c, EndpointKiroGenerate)
				if h.kiroGatewayService == nil {
					return nil, errors.New("kiro gateway service unavailable")
				}
				gatewayResult, forwardErr := h.kiroGatewayService.ForwardAsResponses(service.WithKiroCacheKey(forwardCtx, kiroCacheKey), c, account, forwardBodyForAccount, parsedReq)
				return service.OpenAIForwardResultFromGatewayForwardResult(gatewayResult), forwardErr
			}
			return h.gatewayService.Forward(forwardCtx, c, account, attemptBody)
		}()
		if h.handleForwardRequestBodyMemoryOverload(c, err, streamStarted) {
			return
		}
		var cyberBlockBodyHTTP []byte
		if service.GetOpsCyberPolicy(c) != nil {
			cyberBlockBodyHTTP = sessionHashBody
		}
		if writeModelRouterBlockedError(c, err) {
			return
		}
		h.recordCyberPolicyIfMarked(c, apiKey, account, subscription, reqModel, err != nil, cyberBlockBodyHTTP, clientRequestedUsageFields(c, channelMapping, reqModel, ""), service.HashUsageRequestPayload(body))
		forwardDurationMs := time.Since(forwardStart).Milliseconds()
		upstreamLatencyMs, _ := getContextInt64(c, service.OpsUpstreamLatencyMsKey)
		responseLatencyMs := forwardDurationMs
		if upstreamLatencyMs > 0 && forwardDurationMs > upstreamLatencyMs {
			responseLatencyMs = forwardDurationMs - upstreamLatencyMs
		}
		service.SetOpsLatencyMs(c, service.OpsResponseLatencyMsKey, responseLatencyMs)
		if err == nil && result != nil && result.FirstTokenMs != nil {
			service.SetOpsLatencyMs(c, service.OpsTimeToFirstTokenMsKey, int64(*result.FirstTokenMs))
		}
		// #5148 对齐：错误返回携带的部分 result（流中断前上游已计量的 usage）照常
		// 入账；failover 错误恒定 result=nil，不会重复计费。
		submitResponsesUsage := func(res *service.OpenAIForwardResult) {
			if res == nil || (account.IsBasispointsExcelShadow() && !res.HasExcelBillableUsage()) {
				return
			}
			if account.IsOpenAISiwc() && service.IsOpenAISiwcEligibilityError(res.UpstreamErrorCause) && !res.BillableFailure {
				return
			}
			stampOpenAIRequestedReasoningEffort(res, c)
			userAgent := c.GetHeader("User-Agent")
			clientIP := ip.GetClientIP(c)
			requestPayloadHash := service.HashUsageRequestPayload(body)
			inboundEndpoint := GetInboundEndpoint(c)
			upstreamEndpoint := resolveOpenAIUpstreamEndpoint(c, account, res)
			quotaPlatform := service.QuotaPlatform(c.Request.Context(), apiKey)
			sessionID := service.ExtractClientSessionID(c)
			cyberBlocked := service.GetOpsCyberPolicy(c) != nil
			channelUsageFields := clientRequestedUsageFields(c, channelMapping, reqModel, res.UpstreamModel)
			h.submitOpenAIUsageRecordTask(c.Request.Context(), res, func(ctx context.Context) {
				if err := h.gatewayService.RecordUsage(ctx, &service.OpenAIRecordUsageInput{
					Result:             res,
					APIKey:             apiKey,
					User:               apiKey.User,
					Account:            account,
					Subscription:       subscription,
					InboundEndpoint:    inboundEndpoint,
					UpstreamEndpoint:   upstreamEndpoint,
					UserAgent:          userAgent,
					IPAddress:          clientIP,
					RequestPayloadHash: requestPayloadHash,
					APIKeyService:      h.apiKeyService,
					QuotaPlatform:      quotaPlatform,
					SessionID:          sessionID,
					ChannelUsageFields: channelUsageFields,
					PricingAt:          pricingAt,
					CyberBlocked:       cyberBlocked,
					NativeCompactionV2: nativeV2,
				}); err != nil {
					logger.L().With(
						zap.String("component", "handler.openai_gateway.responses"),
						zap.Int64("user_id", subject.UserID),
						zap.Int64("api_key_id", apiKey.ID),
						zap.Any("group_id", apiKey.GroupID),
						zap.String("model", reqModel),
						zap.Int64("account_id", account.ID),
					).Error("openai.record_usage_failed", zap.Error(err))
				}
			})
		}
		if result != nil && result.FirstByteMs != nil {
			service.SetOpsLatencyMs(c, service.OpsFirstByteLatencyMsKey, int64(*result.FirstByteMs))
		}
		if err != nil && ((result != nil && (result.ClientDisconnect || result.ClientDisconnected)) || failoverClientGone(c)) {
			pendingImageCooldown.discardAttempt(err)
			reqLog.Info("openai.client_disconnected",
				zap.Int64("account_id", account.ID),
				zap.Error(err),
			)
			submitResponsesUsage(result)
			return
		}
		var failoverErr *service.UpstreamFailoverError
		_ = errors.As(err, &failoverErr)
		irreversibleAttempt := err != nil && (result != nil ||
			(failoverErr != nil && !openAIForwardMayFailover(c, writerSizeBeforeForward, failoverErr)) ||
			(failoverErr == nil && openAIForwardErrorAlreadyCommunicated(c, writerSizeBeforeForward, err)))
		if irreversibleAttempt {
			failoverErr = pendingImageCooldown.observeIrreversibleAttempt(c.Request.Context(), account.ID, err)
		} else {
			failoverErr = pendingImageCooldown.observe(c.Request.Context(), account.ID, err)
		}
		if err != nil {
			if result != nil && result.Stream && result.UpstreamError {
				if !result.ClientDisconnected && !result.ClientDisconnect && !service.OpenAIImageStreamErrorCommunicated(c) {
					h.ensureForwardErrorResponse(c, streamStarted)
				}
				if account.IsOpenAISiwc() {
					h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIForwardSchedulingModel(account, reqModel, result), false, result.FirstTokenMs, err)
				}
				submitResponsesUsage(result)
				return
			}
			if result != nil && result.ImageCount > 0 {
				reqLog.Warn("openai.forward_partial_error_with_image_result",
					zap.Int64("account_id", account.ID),
					zap.Int("image_count", result.ImageCount),
					zap.Error(err),
				)
			} else {
				if timeoutErr, ok := service.AsOpenAIRectifierTimeoutError(err); ok && result == nil {
					h.gatewayService.ReportOpenAIAccountScheduleResult(account, account.GetMappedModel(reqModel), false, nil)
					recordOpenAIStreamRectifierSampleIf(recordRectifierSamples, c.Request.Context(), h.gatewayService, buildOpenAIStreamRectifierTimeoutSample(rectifierScope, timeoutErr, account.ID, "", service.GetOpsRectifierRetryCount(c), false))
					maxAttempts := rectifierPolicy.MaxAttemptsForPhase(timeoutErr.Phase)
					retryLimit := openAIRectifierRetryLimit(maxAttempts)
					if rectifierState.currentAttempt(timeoutErr.Phase) < maxAttempts {
						rectifierState.advance(timeoutErr.Phase)
						retryCount := service.IncrementOpsRectifierRetryCount(c)
						writeOpenAIStreamRectifierQueueEvent(c, &streamStarted, retryCount, maxAttempts)
						logOpenAIRectifierTimeoutRetry(reqLog, "openai.rectifier_timeout_retry", account.ID, schedulerBucket, timeoutErr, rectifierState, retryCount, retryLimit)
						rectifierRetrySelection = h.newRectifierRetrySelection(c.Request.Context(), account)
						continue
					}
					recordOpenAIStreamRectifierSampleIf(recordRectifierSamples, c.Request.Context(), h.gatewayService, buildOpenAIStreamRectifierTimeoutSample(rectifierScope, timeoutErr, account.ID, "", service.GetOpsRectifierRetryCount(c), true))
					logOpenAIRectifierTimeoutExhausted(reqLog, "openai.rectifier_timeout_exhausted", account.ID, schedulerBucket, timeoutErr, service.GetOpsRectifierRetryCount(c), retryLimit)
					h.handleRectifierTimeoutExhausted(c, timeoutErr, streamStarted)
					return
				}
				if failoverErr != nil {
					if failoverClientGone(c) {
						reqLog.Info("openai.failover_aborted_client_disconnected",
							zap.Int64("account_id", account.ID),
							zap.Int("upstream_status", failoverErr.StatusCode),
						)
						return
					}
					if result != nil || !openAIForwardMayFailover(c, writerSizeBeforeForward, failoverErr) {
						h.gatewayService.ObserveOpenAIAccountHealthFailure(c.Request.Context(), account, err)
						h.handleFailoverExhausted(c, failoverErr, streamStarted || service.OpenAICompactKeepaliveAdjustedWrittenSize(c) != writerSizeBeforeForward)
						submitResponsesUsage(result)
						return
					}
					// openAIForwardMayFailover 已确认写出的字节不含语义输出，
					// 但重试耗尽时仍须按已提交的 SSE 响应返回流内错误。
					if c.Writer.Written() {
						streamStarted = true
					}
					proxyPoolRetry := service.ShouldRetryProxyPoolSwitchFailover(account, failoverErr.StatusCode)
					if proxyPoolRetry {
						h.gatewayService.ReportProxyPoolUpstreamStatus(c.Request.Context(), account, failoverErr.StatusCode)
					}
					if failoverErr.ShouldReportAccountScheduleFailure() {
						h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIForwardSchedulingModel(account, reqModel, nil), false, nil, err)
					}
					if !failoverErr.ShouldRetryNextAccount() {
						pendingImageCooldown.finalize(c.Request.Context())
						h.handleFailoverExhausted(c, failoverErr, streamStarted)
						return
					}
					if openAIFirstOutputFailoverExhausted(failoverErr, &firstOutputTimeoutSwitchCount) {
						pendingImageCooldown.finalize(c.Request.Context())
						if tryYieldCompositePlatform(c, failoverErr, streamStarted, previousResponseID != "" || imageIntent, result != nil) {
							return
						}
						h.handleFailoverExhausted(c, failoverErr, streamStarted)
						return
					}
					// 同账号重试只由 failover 分类与账号预算控制；代理池状态仅隔离失败成员。
					if failoverErr.RetryableOnSameAccount {
						retryLimit := effectiveSameAccountRetryLimit(failoverErr, account)
						if sameAccountRetryAllowed(failoverErr, sameAccountRetryCount[account.ID], retryLimit) {
							sameAccountRetryCount[account.ID]++
							retryDelay := sameAccountRetryDelayFor(failoverErr, sameAccountRetryCount[account.ID])
							reqLog.Warn("openai.same_account_retry",
								zap.Int64("account_id", account.ID),
								zap.Int("upstream_status", failoverErr.StatusCode),
								zap.String("failover_phase", failoverErr.Phase),
								zap.Int("retry_limit", retryLimit),
								zap.Int("retry_count", sameAccountRetryCount[account.ID]),
								zap.Duration("retry_delay", retryDelay),
							)
							select {
							case <-c.Request.Context().Done():
								pendingImageCooldown.discard()
								return
							case <-time.After(retryDelay):
							}
							continue
						}
					}
					pendingImageCooldown.finalize(c.Request.Context())
					h.gatewayService.RecordOpenAIAccountSwitch()
					failedAccountIDs[account.ID] = struct{}{}
					lastFailoverErr = failoverErr
					rectifierState.reset()
					rectifierRetrySelection = nil
					if switchCount >= maxAccountSwitches {
						if tryYieldCompositePlatform(c, failoverErr, streamStarted, previousResponseID != "" || imageIntent, result != nil) {
							return
						}
						if advanceToNextEligibleResponsesBillingGroup(billingGroupSelectionFailoverCause(err, lastFailoverErr)) {
							if compositePlatformYieldPending(c) {
								return
							}
							refreshResponsesBillingGroupRouteContext()
							reqLog.Warn("openai.upstream_failover_billing_group_switching",
								zap.Int64("account_id", account.ID),
								zap.Int("upstream_status", failoverErr.StatusCode),
								zap.String("failover_phase", failoverErr.Phase),
							)
							continue
						}
						h.handleFailoverExhausted(c, failoverErr, shouldEmitOpenAIResponsesFailoverAsSSE(streamStarted, reqStream, failoverErr))
						return
					}
					switchCount++
					if h.gatewayService.ShouldStopOpenAIOAuth429Failover(account, failoverErr.StatusCode, switchCount, &oauth429FailoverState) {
						if tryYieldCompositePlatform(c, failoverErr, streamStarted, previousResponseID != "" || imageIntent, result != nil) {
							return
						}
						if advanceToNextEligibleResponsesBillingGroup(billingGroupSelectionFailoverCause(err, lastFailoverErr)) {
							if compositePlatformYieldPending(c) {
								return
							}
							refreshResponsesBillingGroupRouteContext()
							reqLog.Warn("openai.rate_limit_billing_group_switching",
								zap.Int64("account_id", account.ID),
								zap.Int("upstream_status", failoverErr.StatusCode),
							)
							continue
						}
						h.handleFailoverExhausted(c, failoverErr, shouldEmitOpenAIResponsesFailoverAsSSE(streamStarted, reqStream, failoverErr))
						return
					}
					failoverSwitchFields := []zap.Field{
						zap.Int64("account_id", account.ID),
						zap.Int("upstream_status", failoverErr.StatusCode),
						zap.String("failover_phase", failoverErr.Phase),
						zap.Int("switch_count", switchCount),
						zap.Int("max_switches", maxAccountSwitches),
					}
					if account.Proxy != nil {
						failoverSwitchFields = append(failoverSwitchFields,
							zap.Int64("proxy_id", account.Proxy.ID),
							zap.String("proxy_name", account.Proxy.Name),
							zap.String("proxy_host", account.Proxy.Host),
							zap.Int("proxy_port", account.Proxy.Port),
						)
					} else if account.ProxyID != nil {
						failoverSwitchFields = append(failoverSwitchFields, zap.Int64p("proxy_id", account.ProxyID))
					}
					reqLog.Warn("openai.upstream_failover_switching", failoverSwitchFields...)
					continue
				}
				h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIAccountScheduleModel(c, account, forwardModel, requireCompact, result), false, nil, err)
				upstreamErrorAlreadyCommunicated := openAIForwardErrorAlreadyCommunicated(c, writerSizeBeforeForward, err)
				recordOpenAIStreamRectifierSampleIf(recordRectifierSamples, c.Request.Context(), h.gatewayService, buildOpenAIStreamRectifierFailureSample(rectifierScope, account.ID, "", service.GetOpsRectifierRetryCount(c), rectifierState, openAIForwardFailureStatusCode(err)))
				wroteFallback := false
				if !upstreamErrorAlreadyCommunicated {
					wroteFallback = h.ensureForwardErrorResponse(c, streamStarted || reqStream)
				}
				fields := []zap.Field{
					zap.Int64("account_id", account.ID),
					zap.Bool("fallback_error_response_written", wroteFallback),
					zap.Bool("upstream_error_response_already_written", upstreamErrorAlreadyCommunicated),
					zap.Error(err),
				}
				submitResponsesUsage(result)
				if shouldLogOpenAIForwardFailureAsWarn(c, wroteFallback) {
					reqLog.Warn("openai.forward_failed", fields...)
					return
				}
				reqLog.Error("openai.forward_failed", fields...)
				return
			}
		}
		if result != nil {
			attachOpenAITimingBreakdownFromContext(c, result)
			recordOpenAIStreamRectifierSuccessSamples(recordRectifierSamples, c, h.gatewayService, rectifierScope, result, account.ID, service.GetOpsRectifierRetryCount(c), rectifierState)
			h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIForwardSchedulingModel(account, forwardModel, result), openAIForwardSucceededForScheduling(result), result.FirstTokenMs, result.UpstreamErrorCause)
		} else {
			h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIForwardSchedulingModel(account, forwardModel, nil), false, nil)
		}
		if !openAIForwardSucceededForScheduling(result) && (result == nil || result.ImageCount <= 0) {
			if result != nil && (account.IsBasispointsExcelShadow() && result.ResponsesFinalUsageCaptured || account.IsOpenAISiwc() && result.BillableFailure) {
				submitResponsesUsage(result)
			}
			return
		}
		if failoverClientGone(c) {
			return
		}

		// 使用量记录通过有界 worker 池提交，避免请求热路径创建无界 goroutine。
		submitResponsesUsage(result)
		writeOpenAIStreamCompletionEvents(c, &streamStarted, reqStream, apiKey, subscription)
		reqLog.Debug("openai.request_completed",
			zap.Int64("account_id", account.ID),
			zap.Int("switch_count", switchCount),
		)
		return
	}
}

func isOpenAILegacyCompactPath(c *gin.Context) bool {
	return service.IsOpenAIResponsesCompactPath(c)
}

// isBareOpenAIResponsesPath 仅匹配裸 /responses 端点（无 /compact 等子路径），
// body-signal 提升只允许发生在这里，避免误伤 /responses/{id}/... 形态的请求。
func isBareOpenAIResponsesPath(c *gin.Context) bool {
	if c == nil || c.Request == nil || c.Request.URL == nil {
		return false
	}
	normalizedPath := strings.TrimRight(strings.TrimSpace(c.Request.URL.Path), "/")
	switch normalizedPath {
	case EndpointResponses, "/openai/v1/responses", "/responses", "/backend-api/codex/responses":
		return true
	default:
		return false
	}
}

func isOpenAIRemoteCompactionV2Request(body []byte) bool {
	stream, valid := parseOpenAICompatibleStream(body)
	return valid && stream && service.HasCompactionTriggerInInput(body)
}

// normalizeOpenAIResponsesCompactRequest keeps Codex remote compaction v2 on
// its native streaming /responses wire and preserves the legacy body-signal
// promotion for non-streaming requests.
// 返回归一化后的 body；ok=false 表示错误响应已写出，调用方应直接 return。
func (h *OpenAIGatewayHandler) normalizeOpenAIResponsesCompactRequest(c *gin.Context, reqLog *zap.Logger, body []byte) ([]byte, bool) {
	isCompactRequest := isOpenAILegacyCompactPath(c)
	if !isCompactRequest && isBareOpenAIResponsesPath(c) && service.HasCompactionTriggerInInput(body) {
		if normalized, changed, err := service.NormalizeCompactionTriggerInputOrder(body); err != nil {
			reqLog.Warn("codex.remote_compact.trigger_order_normalization_failed", zap.Error(err))
		} else if changed {
			body = normalized
		}
		if isOpenAIRemoteCompactionV2Request(body) {
			return body, true
		}
		c.Request.URL.Path = strings.TrimRight(c.Request.URL.Path, "/") + "/compact"
		isCompactRequest = true
		clientStream := gjson.GetBytes(body, "stream").Bool()
		if clientStream {
			service.MarkOpenAICompactClientStream(c)
		}
		reqLog.Info("codex.remote_compact.detected_body_signal", zap.Bool("client_stream", clientStream))
	}
	if !isCompactRequest {
		return body, true
	}
	if compactSeed := strings.TrimSpace(gjson.GetBytes(body, "prompt_cache_key").String()); compactSeed != "" {
		c.Set(service.OpenAICompactSessionSeedKeyForTest(), compactSeed)
	}
	normalizedCompactBody, normalizedCompact, compactErr := service.NormalizeOpenAICompactRequestBodyForTest(body)
	if compactErr != nil {
		middleware2.RecordExcelDashboardIngressError(c, compactErr)
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Failed to normalize compact request body")
		return nil, false
	}
	if normalizedCompact {
		body = normalizedCompactBody
	}
	return body, true
}

func (h *OpenAIGatewayHandler) logOpenAIRemoteCompactOutcome(c *gin.Context, startedAt time.Time) {
	if !isOpenAILegacyCompactPath(c) {
		return
	}

	var (
		ctx    = context.Background()
		path   string
		status int
	)
	if c != nil {
		if c.Request != nil {
			ctx = c.Request.Context()
			if c.Request.URL != nil {
				path = strings.TrimSpace(c.Request.URL.Path)
			}
		}
		if c.Writer != nil {
			status = c.Writer.Status()
		}
	}

	outcome := "failed"
	if status >= 200 && status < 300 {
		outcome = "succeeded"
	}
	// compact 心跳提交后失败的 wire 状态码固化为 200，真实结局以流内错误
	// 标记为准（response.failed 降级路径会 MarkOpsStreamError）。
	if outcome == "succeeded" && c != nil {
		if _, hasStreamErr := service.GetOpsStreamError(c); hasStreamErr {
			outcome = "failed"
		}
	}
	latencyMs := time.Since(startedAt).Milliseconds()
	if latencyMs < 0 {
		latencyMs = 0
	}

	fields := []zap.Field{
		zap.String("component", "handler.openai_gateway.responses"),
		zap.Bool("remote_compact", true),
		zap.String("compact_outcome", outcome),
		zap.Int("status_code", status),
		zap.Int64("latency_ms", latencyMs),
		zap.String("path", path),
		zap.Bool("force_codex_cli", h != nil && h.cfg != nil && h.cfg.Gateway.ForceCodexCLI),
	}

	if c != nil {
		if userAgent := strings.TrimSpace(c.GetHeader("User-Agent")); userAgent != "" {
			fields = append(fields, zap.String("request_user_agent", userAgent))
		}
		if v, ok := c.Get(opsModelKey); ok {
			if model, ok := v.(string); ok && strings.TrimSpace(model) != "" {
				fields = append(fields, zap.String("request_model", strings.TrimSpace(model)))
			}
		}
		if v, ok := c.Get(opsAccountIDKey); ok {
			if accountID, ok := v.(int64); ok && accountID > 0 {
				fields = append(fields, zap.Int64("account_id", accountID))
			}
		}
		if c.Writer != nil {
			if upstreamRequestID := strings.TrimSpace(c.Writer.Header().Get("x-request-id")); upstreamRequestID != "" {
				fields = append(fields, zap.String("upstream_request_id", upstreamRequestID))
			} else if upstreamRequestID := strings.TrimSpace(c.Writer.Header().Get("X-Request-Id")); upstreamRequestID != "" {
				fields = append(fields, zap.String("upstream_request_id", upstreamRequestID))
			}
		}
	}

	log := logger.FromContext(ctx).With(fields...)
	if outcome == "succeeded" {
		log.Info("codex.remote_compact.succeeded")
		return
	}
	log.Warn("codex.remote_compact.failed")
}

// openAIMessagesResultBlocksReplay preserves measured/provider-specific results.
// Only an empty snapshot from the native Messages-to-Responses stream converter
// may continue through the existing pre-content write boundary.
func openAIMessagesResultBlocksReplay(account *service.Account, result *service.OpenAIForwardResult) bool {
	if result == nil {
		return false
	}
	if account == nil || account.Platform != service.PlatformOpenAI || account.IsBasispointsExcelShadow() ||
		!result.Stream || result.OpenAIWSMode || result.UpstreamEndpoint != "/v1/responses" {
		return true
	}
	return result.Usage != (service.OpenAIUsage{}) || result.ImageCount != 0 || result.ImageInputCount != 0 ||
		result.FileInputCount != 0 || result.SearchCount != 0 || result.WebSearchCalls != 0 || result.VideoCount != 0 ||
		result.VideoDurationSeconds != 0 || result.AudioUsage != nil || result.CreditCost != nil || result.UpstreamUsage != nil ||
		result.BillableFailure || result.ResponsesFinalUsageCaptured || result.ExcelLocalUsageCaptured || result.StreamCompleted || result.StreamIncomplete ||
		result.ClientDisconnect || result.ClientDisconnected || result.ImageEndpoint || result.ImageOutputSize != "" ||
		len(result.ImageOutputSizes) > 0 || len(result.ImageSizeBreakdown) > 0 || len(result.ImageTokenOutputSizes) > 0 ||
		result.StreamEndReason != "" || service.HasOpenAIWebBackendMeasuredUsage(result)
}

// Messages handles Anthropic Messages API requests routed to OpenAI platform.
// POST /v1/messages (when group platform is OpenAI)
func (h *OpenAIGatewayHandler) Messages(c *gin.Context) {
	streamStarted := false
	defer h.recoverAnthropicMessagesPanic(c, &streamStarted)
	bindOpenAIIDEExtensionEventAllowance(c, h)

	requestStart := time.Now()

	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok {
		h.anthropicErrorResponse(c, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return
	}

	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		h.anthropicErrorResponse(c, http.StatusInternalServerError, "api_error", "User context not found")
		return
	}
	reqLog := requestLogger(
		c,
		"handler.openai_gateway.messages",
		zap.Int64("user_id", subject.UserID),
		zap.Int64("api_key_id", apiKey.ID),
		zap.Any("group_id", apiKey.GroupID),
	)

	// 检查分组是否允许 /v1/messages 调度
	if !allowOpenAICompatibleMessagesDispatch(c, apiKey) {
		h.anthropicErrorResponse(c, http.StatusForbidden, "permission_error",
			"This group does not allow /v1/messages dispatch")
		return
	}

	if !h.ensureResponsesDependencies(c, reqLog) {
		return
	}

	body, err := readLenientJSONRequestBodyWithPrealloc(c.Request, h.cfg)
	if err != nil {
		if handleRequestBodyReadError(c, reqLog, err) {
			return
		}
		status, message := requestBodyReadFailure(reqLog, c.Request, err)
		h.anthropicErrorResponse(c, status, "invalid_request_error", message)
		return
	}
	if len(body) == 0 {
		middleware2.RecordExcelDashboardIngressMessage(c, "Request body is empty")
		h.anthropicErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "Request body is empty")
		return
	}

	if !gjson.ValidBytes(body) {
		logRequestBodyParseFailure(reqLog, body, nil)
		middleware2.RecordExcelDashboardIngressMessage(c, "Failed to parse request body")
		h.anthropicErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "Failed to parse request body")
		return
	}

	modelResult := gjson.GetBytes(body, "model")
	if !modelResult.Exists() || modelResult.Type != gjson.String || modelResult.String() == "" {
		middleware2.RecordExcelDashboardIngressMessage(c, "model is required")
		h.anthropicErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "model is required")
		return
	}
	reqModel := modelResult.String()
	ensureCompositeTargetPlatform(c, apiKey, reqModel)
	if !openAICompatibleTextTargetAllowed(c, apiKey, reqModel) {
		h.anthropicErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "Model is not supported by this OpenAI-compatible endpoint for composite groups")
		return
	}
	bindOpenAIReasoningEffortPolicyForMessagesRequest(c, apiKey, body)
	preferredMappedModel := resolveOpenAIMessagesDispatchMappedModel(c, apiKey, reqModel)
	reqStream := gjson.GetBytes(body, "stream").Bool()
	defer func() {
		if !compositePlatformYieldPending(c) {
			writeOpenAIStreamRectifierQueueFinalClearEvent(c, &streamStarted, reqStream)
		}
	}()
	if reqStream {
		bindOpenAIStreamQueueNotifier(c, &streamStarted)
	}

	reqLog = reqLog.With(zap.String("model", reqModel), zap.Bool("stream", reqStream))

	setOpsRequestContext(c, reqModel, reqStream)
	setOpsEndpointContext(c, "", int16(service.RequestTypeFromLegacy(reqStream, false)))

	if decision := h.checkSecurityAudit(c, reqLog, apiKey, subject, service.ContentModerationProtocolAnthropicMessages, reqModel, body); decision != nil && !decision.AllowNextStage {
		h.anthropicSecurityAuditError(c, decision)
		return
	}

	// 解析渠道级模型映射
	channelMappingMsg, _ := h.gatewayService.ResolveChannelMappingAndRestrict(c.Request.Context(), apiKey.GroupID, reqModel)
	mappedBodyForMessages := newOpenAIModelMappedBodyCache(body, h.gatewayService.ReplaceModelInBody)
	// Schedule by the channel-mapped model, as the Responses and Chat Completions
	// paths do: the forwarded body carries that model, so account model filters
	// must judge it rather than the client's alias.
	routingModel := service.NormalizeOpenAICompatRequestedModel(openAIChannelForwardModel(channelMappingMsg, reqModel))

	// 绑定错误透传服务，允许 service 层在非 failover 错误场景复用规则。
	if h.errorPassthroughService != nil {
		service.BindErrorPassthroughService(c, h.errorPassthroughService)
	}

	subscription, _ := middleware2.GetSubscriptionFromContext(c)
	requestPlatform := openAICompatibleRequestPlatform(c.Request.Context(), apiKey)

	service.SetOpsLatencyMs(c, service.OpsAuthLatencyMsKey, time.Since(requestStart).Milliseconds())
	routingStart := time.Now()

	userReleaseFunc, acquired := h.acquireGenerationUserSlot(c, subject.UserID, subject.Concurrency, reqStream, &streamStarted, reqLog)
	if !acquired {
		return
	}
	if userReleaseFunc != nil {
		defer userReleaseFunc()
	}

	if err := h.billingCacheService.CheckBillingEligibility(c.Request.Context(), apiKey.User, apiKey, apiKey.Group, subscription, service.QuotaPlatform(c.Request.Context(), apiKey)); err != nil {
		reqLog.Info("openai_messages.billing_eligibility_check_failed", zap.Error(err))
		if tryAdvanceAPIKeyToNextBillingGroupAfterValidationFailure(c, &apiKey, &subscription, err, streamStarted, false, func(nextKey *service.APIKey, nextSub *service.UserSubscription) error {
			if !compositePlatformYieldPending(c) && !allowOpenAICompatibleMessagesDispatch(c, nextKey) {
				return service.ErrGroupEndpointNotSupported
			}
			return h.billingCacheService.CheckBillingEligibility(c.Request.Context(), nextKey.User, nextKey, nextKey.Group, nextSub, service.QuotaPlatform(c.Request.Context(), nextKey))
		}) {
			if compositePlatformYieldPending(c) {
				return
			}
			channelMappingMsg, _ = h.gatewayService.ResolveChannelMappingAndRestrict(c.Request.Context(), apiKey.GroupID, reqModel)
			preferredMappedModel = resolveOpenAIMessagesDispatchMappedModel(c, apiKey, reqModel)
			requestPlatform = openAICompatibleRequestPlatform(c.Request.Context(), apiKey)
		} else {
			if h.handleAnthropicMultiGroupRouteUnavailable(c, streamStarted) {
				return
			}
			status, code, message, reason, metadata, retryAfter := billingErrorDetailsWithMetadata(c.Request, err)
			if retryAfter > 0 {
				c.Header("Retry-After", strconv.Itoa(retryAfter))
			}
			h.anthropicStreamingAwareErrorWithMetadata(c, status, code, message, reason, metadata, streamStarted)
			return
		}
	}

	// 余额模式在途预留（与计费同口径估算；计费任务扣减余额缓存后才释放）。
	inflightDone, inflightErr := reserveInflightBalance(c, h.billingCacheService, h.gatewayService, apiKey, subscription, tokenInflightEstimate(reqModel, body))
	if inflightErr != nil {
		status, code, message, retryAfter := billingErrorDetails(c.Request, inflightErr)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.anthropicStreamingAwareError(c, status, code, message, streamStarted)
		return
	}
	defer inflightDone()

	sessionHash := h.gatewayService.GenerateSessionHash(c, body)
	promptCacheKey := h.gatewayService.ExtractSessionID(c, body)
	requiredCapability := service.OpenAIEndpointCapabilityMessages
	if requestPlatform != service.PlatformOpenAI {
		requiredCapability = service.OpenAIEndpointCapabilityChatCompletions
	}
	sessionHash, promptCacheKey = resolveOpenAIMessagesMetadataSession(c, sessionHash, promptCacheKey, reqModel, body)
	if h.rejectIfCyberSessionBlocked(c, apiKey, body, reqModel, cyberBlockFormatAnthropic) {
		return
	}

	maxAccountSwitches := h.maxAccountSwitches
	switchCount := 0
	profitVetoCount := 0
	messageRectifierMapping := channelMappingMsg
	if strings.TrimSpace(preferredMappedModel) != "" {
		messageRectifierMapping = service.ChannelMappingResult{Mapped: true, MappedModel: preferredMappedModel}
	}
	rectifierScope := openAIStreamRectifierScope(EndpointMessages, reqModel, messageRectifierMapping, apiKey.GroupID)
	requestRectifierCtx := service.WithOpenAIStreamRectifierAdaptiveScope(c.Request.Context(), rectifierScope)
	rectifierPolicy := h.gatewayService.ResolveOpenAIStreamRectifierPolicy(requestRectifierCtx)
	requestRectifierCtx = service.WithOpenAIStreamRectifierPolicy(requestRectifierCtx, rectifierPolicy)
	recordRectifierSamples := shouldRecordOpenAIStreamRectifierSamples(reqStream, rectifierPolicy)
	rectifierState := newOpenAIRectifierAttemptState()
	schedulerBucket := h.gatewayService.ResolveOpenAISchedulerBucketString(apiKey.GroupID)
	failedAccountIDs := make(map[int64]struct{})
	sameAccountRetryCount := make(map[int64]int)
	var lastFailoverErr *service.UpstreamFailoverError
	var oauth429FailoverState service.OpenAIOAuth429FailoverState
	var lastAccountSlotWaitErr error
	var rectifierRetrySelection *service.AccountSelectionResult
	var pendingImageCooldown pendingOpenAIImageCooldownState
	defer pendingImageCooldown.discard()
	effectiveMappedModel := preferredMappedModel
	refreshMessagesRectifierContext := func() {
		schedulerBucket = h.gatewayService.ResolveOpenAISchedulerBucketString(apiKey.GroupID)
		messageRectifierMapping = channelMappingMsg
		if strings.TrimSpace(preferredMappedModel) != "" {
			messageRectifierMapping = service.ChannelMappingResult{Mapped: true, MappedModel: preferredMappedModel}
		}
		rectifierScope = openAIStreamRectifierScope(EndpointMessages, reqModel, messageRectifierMapping, apiKey.GroupID)
		requestRectifierCtx = service.WithOpenAIStreamRectifierAdaptiveScope(c.Request.Context(), rectifierScope)
		rectifierPolicy = h.gatewayService.ResolveOpenAIStreamRectifierPolicy(requestRectifierCtx)
		requestRectifierCtx = service.WithOpenAIStreamRectifierPolicy(requestRectifierCtx, rectifierPolicy)
		recordRectifierSamples = shouldRecordOpenAIStreamRectifierSamples(reqStream, rectifierPolicy)
	}
	resetMessageAccountFailoverAfterBillingGroupAdvance := func() {
		failedAccountIDs = make(map[int64]struct{})
		sameAccountRetryCount = make(map[int64]int)
		lastFailoverErr = nil
		lastAccountSlotWaitErr = nil
		switchCount = 0
		rectifierState.reset()
		rectifierRetrySelection = nil
	}
	refreshMessagesBillingGroupRouteContext := func() {
		resetMessageAccountFailoverAfterBillingGroupAdvance()
		preferredMappedModel = resolveOpenAIMessagesDispatchMappedModel(c, apiKey, reqModel)
		effectiveMappedModel = preferredMappedModel
		channelMappingMsg, _ = h.gatewayService.ResolveChannelMappingAndRestrict(c.Request.Context(), apiKey.GroupID, reqModel)
		requestPlatform = openAICompatibleRequestPlatform(c.Request.Context(), apiKey)
		requiredCapability = service.OpenAIEndpointCapabilityMessages
		if requestPlatform != service.PlatformOpenAI {
			requiredCapability = service.OpenAIEndpointCapabilityChatCompletions
		}
		refreshMessagesRectifierContext()
		if c.Keys != nil {
			delete(c.Keys, openAIQuotaBalanceEventWrittenKey)
		}
	}
	advanceToNextEligibleMessagesBillingGroup := func(failure error) bool {
		return tryAdvanceAPIKeyToNextBillingGroupValidated(c, &apiKey, &subscription, failure, streamStarted, false, func(nextKey *service.APIKey, nextSub *service.UserSubscription) error {
			if !compositePlatformYieldPending(c) && !allowOpenAICompatibleMessagesDispatch(c, nextKey) {
				return service.ErrGroupEndpointNotSupported
			}
			return h.billingCacheService.CheckBillingEligibility(c.Request.Context(), nextKey.User, nextKey, nextKey.Group, nextSub, service.QuotaPlatform(c.Request.Context(), nextKey))
		})
	}

	// 分组利润控制：Messages 文本入口同样请求级装门并固定 pricingAt。
	msgPricingCtx, pricingAt := h.gatewayService.WithOpenAIRequestPricingContext(c.Request.Context(), apiKey.GroupID)
	c.Request = c.Request.WithContext(msgPricingCtx)

	for {
		if failoverClientGone(c) {
			return
		}
		var (
			selection        *service.AccountSelectionResult
			scheduleDecision service.OpenAIAccountScheduleDecision
			err              error
		)
		// 清除上一次迭代的降级模型标记，避免残留影响本次迭代
		c.Set("openai_messages_fallback_model", "")
		currentRoutingModel := routingModel
		if effectiveMappedModel != "" {
			currentRoutingModel = effectiveMappedModel
		}
		if rectifierRetrySelection != nil {
			selection = rectifierRetrySelection
			rectifierRetrySelection = nil
		} else {
			reqLog.Debug("openai_messages.account_selecting", zap.Int("excluded_account_count", len(failedAccountIDs)))
			selection, scheduleDecision, err = h.gatewayService.SelectAccountWithSchedulerForCapability(
				c.Request.Context(),
				apiKey.GroupID,
				"", // no previous_response_id
				sessionHash,
				currentRoutingModel,
				failedAccountIDs,
				service.OpenAIUpstreamTransportAny,
				requiredCapability,
				false,
				false,
				true,
				requestPlatform,
			)
		}
		if err != nil {
			pendingImageCooldown.finalizeBeforeUpstreamAttempt(c.Request.Context())
			if h.handleAnthropicAccountSelectFailureAbort(c, reqLog, "openai_messages.account_select_failed", apiKey.GroupID, apiKey.Group, currentRoutingModel, scheduleDecision, openAICompatibleSelectionErrorForLog(err, requestPlatform), len(failedAccountIDs), streamStarted) {
				return
			}
			markOpsRoutingCapacityLimitedIfNoAvailable(c, err)
			if tryYieldCompositePlatform(c, billingGroupSelectionFailoverCause(err, lastFailoverErr), streamStarted, false, false) {
				return
			}
			recordCurrentBillingGroupAccountFailure(c, err, streamStarted, false)
			if advanceToNextEligibleMessagesBillingGroup(billingGroupSelectionFailoverCause(err, lastFailoverErr)) {
				if compositePlatformYieldPending(c) {
					return
				}
				refreshMessagesBillingGroupRouteContext()
				continue
			}
			if h.handleAnthropicMultiGroupRouteUnavailable(c, streamStarted) {
				return
			}
			if len(failedAccountIDs) == 0 || !isBillingGroupAccountExhaustion(err) {
				cls := classifyOpenAICompatibleNoAccountErrorFromGin(c, h.gatewayService, apiKey, currentRoutingModel, reqModel)
				clientMessage := openAIResponsesEndpointCapabilityClientMessage(err, requiredCapability)
				if clientMessage != "" {
					h.anthropicStreamingAwareError(c, http.StatusServiceUnavailable, "api_error", clientMessage, streamStarted)
					return
				}
				h.anthropicStreamingAwareError(c, cls.Status, cls.ErrType, cls.Message, streamStarted)
				return
			}
			if lastFailoverErr != nil {
				h.handleAnthropicFailoverExhausted(c, lastFailoverErr, streamStarted)
			} else if lastAccountSlotWaitErr != nil {
				h.handleConcurrencyError(c, lastAccountSlotWaitErr, "account", streamStarted)
			} else {
				h.anthropicStreamingAwareError(c, http.StatusBadGateway, "api_error", "Upstream request failed", streamStarted)
			}
			return
		}
		if selection == nil || selection.Account == nil {
			pendingImageCooldown.finalizeBeforeUpstreamAttempt(c.Request.Context())
			markOpsRoutingCapacityLimited(c)
			logOpenAIAccountSelectFailure(c, reqLog, "openai_messages.account_select_failed", scheduleDecision, service.ErrNoAvailableAccounts, len(failedAccountIDs))
			if tryYieldCompositePlatform(c, billingGroupSelectionFailoverCause(service.ErrNoAvailableAccounts, lastFailoverErr), streamStarted, false, false) {
				return
			}
			recordCurrentBillingGroupAccountFailure(c, service.ErrNoAvailableAccounts, streamStarted, false)
			if advanceToNextEligibleMessagesBillingGroup(billingGroupSelectionFailoverCause(service.ErrNoAvailableAccounts, lastFailoverErr)) {
				if compositePlatformYieldPending(c) {
					return
				}
				refreshMessagesBillingGroupRouteContext()
				continue
			}
			if h.handleAnthropicMultiGroupRouteUnavailable(c, streamStarted) {
				return
			}
			cls := classifyOpenAICompatibleNoAccountErrorFromGin(c, h.gatewayService, apiKey, currentRoutingModel, reqModel)
			if len(failedAccountIDs) > 0 && lastFailoverErr == nil && lastAccountSlotWaitErr != nil {
				h.handleConcurrencyError(c, lastAccountSlotWaitErr, "account", streamStarted)
				return
			}
			if !cls.ModelNotFound {
				markOpsRoutingCapacityLimited(c)
			}
			h.anthropicStreamingAwareError(c, cls.Status, cls.ErrType, cls.Message, streamStarted)
			return
		}
		if !admitOpenAISiwcCandidate(c, selection, service.OpenAISiwcMessagesRequest, body, failedAccountIDs) {
			continue
		}
		account := selection.Account
		if rejectSelectedAccountIfModerated(c, account.ID, selectionReleaseFunc(selection), h.anthropicSecurityAuditError) {
			return
		}
		sessionHash = ensureOpenAIPoolModeSessionHash(sessionHash, account)
		reqLog.Debug("openai_messages.account_selected", zap.Int64("account_id", account.ID), zap.String("account_name", account.Name))
		setOpsSelectedAccount(c, account.ID, account.Platform)
		service.StartExcelDashboardAccount(c.Request.Context(), account)

		accountReleaseFunc, acquireStatus, acquireErr := h.acquireResponsesAccountSlotWithDecision(c, apiKey.GroupID, sessionHash, selection, scheduleDecision, reqStream, &streamStarted, reqLog)
		if acquireStatus != openAIAccountSlotAcquireSucceeded {
			pendingImageCooldown.finalizeBeforeUpstreamAttempt(c.Request.Context())
		}
		switch acquireStatus {
		case openAIAccountSlotAcquireSucceeded:
			lastAccountSlotWaitErr = nil
		case openAIAccountSlotAcquireRetrySelection:
			if errors.Is(acquireErr, errOpenAIAccountSlotProfitVetoed) {
				// helper 已释放槽位；利润终检否决只计入独立预算并重新选号。
				if !recordOpenAIProfitVeto(failedAccountIDs, account.ID, &profitVetoCount) {
					if tryYieldCompositePlatform(c, service.ErrNoAvailableAccounts, streamStarted, false, false) {
						return
					}
					h.handleOpenAIProfitVetoExhausted(c, streamStarted, reqLog, profitVetoCount)
					return
				}
				continue
			}
			lastAccountSlotWaitErr = acquireErr
			h.gatewayService.RecordOpenAIAccountSwitch()
			failedAccountIDs[account.ID] = struct{}{}
			rectifierState.reset()
			rectifierRetrySelection = nil
			if switchCount >= maxAccountSwitches {
				if tryYieldCompositePlatform(c, openAIAccountSlotExhaustionCause(acquireErr), streamStarted, false, false) {
					return
				}
				recordCurrentBillingGroupAccountFailure(c, acquireErr, streamStarted, false)
				if advanceToNextEligibleMessagesBillingGroup(acquireErr) {
					if compositePlatformYieldPending(c) {
						return
					}
					refreshMessagesBillingGroupRouteContext()
					reqLog.Warn("openai_messages.account_capacity_billing_group_switching",
						zap.Int64("account_id", account.ID),
						zap.Int("switch_count", switchCount),
					)
					continue
				}
				if h.handleAnthropicMultiGroupRouteUnavailable(c, streamStarted) {
					return
				}
				h.handleConcurrencyError(c, acquireErr, "account", streamStarted)
				return
			}
			switchCount++
			reqLog.Warn("openai_messages.account_slot_wait_timeout_switching",
				zap.Int64("account_id", account.ID),
				zap.Int("switch_count", switchCount),
				zap.Int("max_switches", maxAccountSwitches),
			)
			continue
		default:
			return
		}

		setContextLatencyMsIfAbsent(c, service.OpsRoutingLatencyMsKey, time.Since(routingStart).Milliseconds())

		defaultMappedModel := strings.TrimSpace(effectiveMappedModel)
		forwardBody := mappedBodyForMessages(channelMappingMsg.Mapped, channelMappingMsg.MappedModel)
		rectifierUpstreamModel := service.ResolveOpenAIStreamRectifierUpstreamModel(account, strings.TrimSpace(gjson.GetBytes(forwardBody, "model").String()), defaultMappedModel)
		rectifierScope = openAIStreamRectifierScopeForModel(rectifierUpstreamModel, apiKey.GroupID, EndpointMessages)
		requestRectifierCtx = service.WithOpenAIStreamRectifierAdaptiveScope(c.Request.Context(), rectifierScope)
		rectifierPolicy = h.gatewayService.ResolveOpenAIStreamRectifierPolicy(requestRectifierCtx)
		requestRectifierCtx = service.WithOpenAIStreamRectifierPolicy(requestRectifierCtx, rectifierPolicy)
		recordRectifierSamples = shouldRecordOpenAIStreamRectifierSamples(reqStream, rectifierPolicy)
		forwardStart := time.Now()
		forwardCtx := h.gatewayService.PrepareOpenAIStreamFirstTokenRectifierContext(
			requestRectifierCtx,
			reqStream,
			rectifierState.currentAttempt(service.OpenAIStreamRectifierPhaseResponseHeader),
			rectifierState.currentAttempt(service.OpenAIStreamRectifierPhaseFirstToken),
		)
		if apiKey.GroupID != nil && *apiKey.GroupID > 0 {
			forwardCtx = service.WithHTTPUpstreamPoolGroupID(forwardCtx, *apiKey.GroupID)
		}
		c.Request = c.Request.WithContext(service.WithIntelligenceConditionRequestModel(c.Request.Context(), currentRoutingModel))
		forwardCtx = service.WithIntelligenceConditionRequestModel(forwardCtx, currentRoutingModel)
		h.writeOpenAIStreamInitialEvents(c, &streamStarted, reqStream, apiKey, subscription)
		writerSizeBeforeForward := service.OpenAICompactKeepaliveAdjustedWrittenSize(c)
		result, err := func() (*service.OpenAIForwardResult, error) {
			defer func() {
				if accountReleaseFunc != nil {
					accountReleaseFunc()
				}
			}()
			return h.gatewayService.ForwardAsAnthropic(forwardCtx, c, account, forwardBody, promptCacheKey, defaultMappedModel)
		}()
		var cyberBlockBodyMsg []byte
		if service.GetOpsCyberPolicy(c) != nil {
			cyberBlockBodyMsg = body
		}
		if writeModelRouterBlockedError(c, err) {
			return
		}
		h.recordCyberPolicyIfMarked(c, apiKey, account, subscription, reqModel, err != nil, cyberBlockBodyMsg, clientRequestedUsageFields(c, channelMappingMsg, reqModel, ""), service.HashUsageRequestPayload(body))
		forwardDurationMs := time.Since(forwardStart).Milliseconds()
		upstreamLatencyMs, _ := getContextInt64(c, service.OpsUpstreamLatencyMsKey)
		responseLatencyMs := forwardDurationMs
		if upstreamLatencyMs > 0 && forwardDurationMs > upstreamLatencyMs {
			responseLatencyMs = forwardDurationMs - upstreamLatencyMs
		}
		service.SetOpsLatencyMs(c, service.OpsResponseLatencyMsKey, responseLatencyMs)
		if err == nil && result != nil && result.FirstTokenMs != nil {
			service.SetOpsLatencyMs(c, service.OpsTimeToFirstTokenMsKey, int64(*result.FirstTokenMs))
		}
		// Forward 与错误一起返回的部分结果：流中断/客户端断开排水前上游已计量的
		// usage 照常入账，避免上游已产生消耗的请求完全漏记（#5148，对齐 anthropic
		// 网关同名修复）。首内容前的空 failover 快照仍可沿既有写出边界切换。
		submitMessagesUsage := func(res *service.OpenAIForwardResult) {
			if res == nil || (account.IsBasispointsExcelShadow() && !res.HasExcelBillableUsage()) {
				return
			}
			if account.IsOpenAISiwc() && service.IsOpenAISiwcEligibilityError(res.UpstreamErrorCause) && !res.BillableFailure {
				return
			}
			attachOpenAITimingBreakdownFromContext(c, res)
			stampOpenAIRequestedReasoningEffort(res, c)
			channelUsageFields := clientRequestedUsageFields(c, channelMappingMsg, reqModel, res.UpstreamModel)
			userAgent := c.GetHeader("User-Agent")
			clientIP := ip.GetClientIP(c)
			requestPayloadHash := service.HashUsageRequestPayload(body)
			inboundEndpoint := GetInboundEndpoint(c)
			upstreamEndpoint := resolveOpenAIUpstreamEndpoint(c, account, res)
			quotaPlatform := service.QuotaPlatform(c.Request.Context(), apiKey)
			sessionID := service.ExtractClientSessionID(c)
			cyberBlocked := service.GetOpsCyberPolicy(c) != nil
			h.submitOpenAIUsageRecordTask(c.Request.Context(), res, func(ctx context.Context) {
				if err := h.gatewayService.RecordUsage(ctx, &service.OpenAIRecordUsageInput{
					Result:             res,
					APIKey:             apiKey,
					User:               apiKey.User,
					Account:            account,
					Subscription:       subscription,
					InboundEndpoint:    inboundEndpoint,
					UpstreamEndpoint:   upstreamEndpoint,
					UserAgent:          userAgent,
					IPAddress:          clientIP,
					RequestPayloadHash: requestPayloadHash,
					APIKeyService:      h.apiKeyService,
					QuotaPlatform:      quotaPlatform,
					SessionID:          sessionID,
					ChannelUsageFields: channelUsageFields,
					PricingAt:          pricingAt,
					CyberBlocked:       cyberBlocked,
				}); err != nil {
					logger.L().With(
						zap.String("component", "handler.openai_gateway.messages"),
						zap.Int64("user_id", subject.UserID),
						zap.Int64("api_key_id", apiKey.ID),
						zap.Any("group_id", apiKey.GroupID),
						zap.String("model", reqModel),
						zap.Int64("account_id", account.ID),
					).Error("openai_messages.record_usage_failed", zap.Error(err))
				}
			})
		}
		if result != nil && result.FirstByteMs != nil {
			service.SetOpsLatencyMs(c, service.OpsFirstByteLatencyMsKey, int64(*result.FirstByteMs))
		}
		if err != nil && ((result != nil && (result.ClientDisconnect || result.ClientDisconnected)) || failoverClientGone(c)) {
			pendingImageCooldown.discardAttempt(err)
			// Preserve observed usage without charging an empty partial result by request.
			// Excel keeps its measured/estimated usage policy in submitMessagesUsage.
			if result != nil && (account.IsBasispointsExcelShadow() ||
				result.Usage != (service.OpenAIUsage{}) || result.ImageCount > 0 || result.SearchCount > 0 ||
				(result.CreditCost != nil && *result.CreditCost > 0)) {
				submitMessagesUsage(result)
			}
			return
		}
		var failoverErr *service.UpstreamFailoverError
		_ = errors.As(err, &failoverErr)
		resultBlocksReplay := result != nil
		if failoverErr != nil {
			resultBlocksReplay = openAIMessagesResultBlocksReplay(account, result)
		}
		irreversibleAttempt := err != nil && (resultBlocksReplay ||
			service.OpenAICompactKeepaliveAdjustedWrittenSize(c) != writerSizeBeforeForward || openAIForwardErrorAlreadyCommunicated(c, writerSizeBeforeForward, err))
		if irreversibleAttempt {
			failoverErr = pendingImageCooldown.observeIrreversibleAttempt(c.Request.Context(), account.ID, err)
		} else {
			failoverErr = pendingImageCooldown.observe(c.Request.Context(), account.ID, err)
		}
		if err != nil {
			if result != nil && result.ImageCount > 0 {
				reqLog.Warn("openai_messages.forward_partial_error_with_image_result",
					zap.Int64("account_id", account.ID),
					zap.Int("image_count", result.ImageCount),
					zap.Error(err),
				)
			} else {
				if timeoutErr, ok := service.AsOpenAIRectifierTimeoutError(err); ok && result == nil {
					h.gatewayService.ReportOpenAIAccountScheduleResult(account, account.GetMappedModel(reqModel), false, nil)
					recordOpenAIStreamRectifierSampleIf(recordRectifierSamples, c.Request.Context(), h.gatewayService, buildOpenAIStreamRectifierTimeoutSample(rectifierScope, timeoutErr, account.ID, "", service.GetOpsRectifierRetryCount(c), false))
					maxAttempts := rectifierPolicy.MaxAttemptsForPhase(timeoutErr.Phase)
					retryLimit := openAIRectifierRetryLimit(maxAttempts)
					if rectifierState.currentAttempt(timeoutErr.Phase) < maxAttempts {
						rectifierState.advance(timeoutErr.Phase)
						retryCount := service.IncrementOpsRectifierRetryCount(c)
						writeOpenAIStreamRectifierQueueEvent(c, &streamStarted, retryCount, maxAttempts)
						logOpenAIRectifierTimeoutRetry(reqLog, "openai_messages.rectifier_timeout_retry", account.ID, schedulerBucket, timeoutErr, rectifierState, retryCount, retryLimit)
						rectifierRetrySelection = h.newRectifierRetrySelection(c.Request.Context(), account)
						continue
					}
					recordOpenAIStreamRectifierSampleIf(recordRectifierSamples, c.Request.Context(), h.gatewayService, buildOpenAIStreamRectifierTimeoutSample(rectifierScope, timeoutErr, account.ID, "", service.GetOpsRectifierRetryCount(c), true))
					logOpenAIRectifierTimeoutExhausted(reqLog, "openai_messages.rectifier_timeout_exhausted", account.ID, schedulerBucket, timeoutErr, service.GetOpsRectifierRetryCount(c), retryLimit)
					h.handleAnthropicRectifierTimeoutExhausted(c, timeoutErr, streamStarted)
					return
				}
				if errors.As(err, &failoverErr) {
					if failoverClientGone(c) {
						reqLog.Info("openai_messages.failover_aborted_client_disconnected",
							zap.Int64("account_id", account.ID),
							zap.Int("upstream_status", failoverErr.StatusCode),
						)
						return
					}
					if resultBlocksReplay || !openAIForwardMayFailover(c, writerSizeBeforeForward, failoverErr) {
						h.gatewayService.ObserveOpenAIAccountHealthFailure(c.Request.Context(), account, err)
						h.handleAnthropicFailoverExhausted(c, failoverErr, streamStarted || c.Writer.Size() != writerSizeBeforeForward)
						submitMessagesUsage(result)
						return
					}
					// Only keepalive bytes were written, so failover may continue, but
					// every later error must be written as an SSE event.
					if c.Writer.Written() {
						streamStarted = true
					}
					proxyPoolRetry := service.ShouldRetryProxyPoolSwitchFailover(account, failoverErr.StatusCode)
					if proxyPoolRetry {
						h.gatewayService.ReportProxyPoolUpstreamStatus(c.Request.Context(), account, failoverErr.StatusCode)
					}
					if failoverErr.ShouldReportAccountScheduleFailure() {
						h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIForwardSchedulingModel(account, currentRoutingModel, nil), false, nil, err)
					}
					if !failoverErr.ShouldRetryNextAccount() {
						h.handleAnthropicFailoverExhausted(c, failoverErr, streamStarted)
						return
					}
					// 同账号重试只由 failover 分类与账号预算控制；代理池状态仅隔离失败成员。
					if failoverErr.RetryableOnSameAccount {
						retryLimit := effectiveSameAccountRetryLimit(failoverErr, account)
						if sameAccountRetryAllowed(failoverErr, sameAccountRetryCount[account.ID], retryLimit) {
							sameAccountRetryCount[account.ID]++
							retryDelay := sameAccountRetryDelayFor(failoverErr, sameAccountRetryCount[account.ID])
							reqLog.Warn("openai_messages.same_account_retry",
								zap.Int64("account_id", account.ID),
								zap.Int("upstream_status", failoverErr.StatusCode),
								zap.String("failover_phase", failoverErr.Phase),
								zap.Int("retry_limit", retryLimit),
								zap.Int("retry_count", sameAccountRetryCount[account.ID]),
								zap.Duration("retry_delay", retryDelay),
							)
							select {
							case <-c.Request.Context().Done():
								return
							case <-time.After(retryDelay):
							}
							continue
						}
					}
					h.gatewayService.RecordOpenAIAccountSwitch()
					failedAccountIDs[account.ID] = struct{}{}
					lastFailoverErr = failoverErr
					rectifierState.reset()
					rectifierRetrySelection = nil
					if switchCount >= maxAccountSwitches {
						if tryYieldCompositePlatform(c, failoverErr, streamStarted, false, resultBlocksReplay) {
							return
						}
						if advanceToNextEligibleMessagesBillingGroup(billingGroupSelectionFailoverCause(err, lastFailoverErr)) {
							if compositePlatformYieldPending(c) {
								return
							}
							refreshMessagesBillingGroupRouteContext()
							reqLog.Warn("openai_messages.upstream_failover_billing_group_switching",
								zap.Int64("account_id", account.ID),
								zap.Int("upstream_status", failoverErr.StatusCode),
								zap.String("failover_phase", failoverErr.Phase),
							)
							continue
						}
						h.handleAnthropicFailoverExhausted(c, failoverErr, streamStarted)
						return
					}
					switchCount++
					if h.gatewayService.ShouldStopOpenAIOAuth429Failover(account, failoverErr.StatusCode, switchCount, &oauth429FailoverState) {
						if tryYieldCompositePlatform(c, failoverErr, streamStarted, false, resultBlocksReplay) {
							return
						}
						if advanceToNextEligibleMessagesBillingGroup(billingGroupSelectionFailoverCause(err, lastFailoverErr)) {
							if compositePlatformYieldPending(c) {
								return
							}
							refreshMessagesBillingGroupRouteContext()
							reqLog.Warn("openai_messages.rate_limit_billing_group_switching",
								zap.Int64("account_id", account.ID),
								zap.Int("upstream_status", failoverErr.StatusCode),
							)
							continue
						}
						h.handleAnthropicFailoverExhausted(c, failoverErr, streamStarted)
						return
					}
					reqLog.Warn("openai_messages.upstream_failover_switching",
						zap.Int64("account_id", account.ID),
						zap.Int("upstream_status", failoverErr.StatusCode),
						zap.String("failover_phase", failoverErr.Phase),
						zap.Int("switch_count", switchCount),
						zap.Int("max_switches", maxAccountSwitches),
					)
					continue
				}
				if result != nil && result.ClientDisconnect {
					reqLog.Info("openai_messages.client_disconnected",
						zap.Int64("account_id", account.ID),
						zap.Error(err),
					)
					// 断开排水期间上游已计量的 usage 必须入账（此前直接 return 丢弃，
					// payg 上游照常计费而平台漏记）。
					submitMessagesUsage(result)
					return
				}
				h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIAccountScheduleModel(c, account, currentRoutingModel, false, result), false, nil, err)
				recordOpenAIStreamRectifierSampleIf(recordRectifierSamples, c.Request.Context(), h.gatewayService, buildOpenAIStreamRectifierFailureSample(rectifierScope, account.ID, "", service.GetOpsRectifierRetryCount(c), rectifierState, openAIForwardFailureStatusCode(err)))
				wroteFallback := h.ensureAnthropicErrorResponse(c, streamStarted)
				reqLog.Warn("openai_messages.forward_failed",
					zap.Int64("account_id", account.ID),
					zap.Bool("fallback_error_response_written", wroteFallback),
					zap.Error(err),
				)
				submitMessagesUsage(result)
				return
			}
		}
		if result != nil {
			attachOpenAITimingBreakdownFromContext(c, result)
			recordOpenAIStreamRectifierSuccessSamples(recordRectifierSamples, c, h.gatewayService, rectifierScope, result, account.ID, service.GetOpsRectifierRetryCount(c), rectifierState)
			h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIForwardSchedulingModel(account, currentRoutingModel, result), openAIForwardSucceededForScheduling(result), result.FirstTokenMs, result.UpstreamErrorCause)
		} else {
			h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIForwardSchedulingModel(account, currentRoutingModel, nil), false, nil)
		}
		if !openAIForwardSucceededForScheduling(result) && (result == nil || result.ImageCount <= 0) {
			if result != nil && (account.IsBasispointsExcelShadow() && result.ResponsesFinalUsageCaptured || account.IsOpenAISiwc() && result.BillableFailure) {
				submitMessagesUsage(result)
			}
			return
		}

		submitMessagesUsage(result)
		writeOpenAIStreamCompletionEvents(c, &streamStarted, reqStream, apiKey, subscription)
		reqLog.Debug("openai_messages.request_completed",
			zap.Int64("account_id", account.ID),
			zap.Int("switch_count", switchCount),
		)
		return
	}
}

func resolveOpenAIMessagesMetadataSession(c *gin.Context, sessionHash, promptCacheKey, reqModel string, body []byte) (string, string) {
	// Anthropic metadata.user_id 只作为账号粘性信号。上游 GPT/Codex 缓存键
	// 交给 ForwardAsAnthropic 从 cache_control 或完整消息 digest 派生，避免
	// 固定 metadata key 压住后续 turn 的缓存滚动。
	//
	// Claude Code 的 X-Claude-Code-Session-Id 是比 body content fallback 更稳定的
	// 会话边界，但它只用于本地账号粘性；不要把它提升为 prompt_cache_key 或上游
	// session_id，否则会改变现有 Messages→Codex 缓存滚动语义。
	if promptCacheKey == "" {
		if claudeSessionID := service.ClaudeCodeSessionIDFromHeader(c); claudeSessionID != "" {
			return service.DeriveSessionHashFromSeed(claudeSessionID), promptCacheKey
		}
	}
	if sessionHash != "" {
		return sessionHash, promptCacheKey
	}
	if userID := strings.TrimSpace(gjson.GetBytes(body, "metadata.user_id").String()); userID != "" {
		seed := reqModel + "-" + userID
		sessionHash = service.DeriveSessionHashFromSeed(seed)
	}
	return sessionHash, promptCacheKey
}

// anthropicErrorResponse writes an error in Anthropic Messages API format.
func (h *OpenAIGatewayHandler) anthropicErrorResponse(c *gin.Context, status int, errType, message string) {
	c.JSON(status, gin.H{
		"type": "error",
		"error": gin.H{
			"type":    errType,
			"message": message,
		},
	})
}

// anthropicStreamingAwareError handles errors that may occur during streaming,
// using Anthropic SSE error format.
func (h *OpenAIGatewayHandler) anthropicStreamingAwareError(c *gin.Context, status int, errType, message string, streamStarted bool) {
	if streamStarted {
		flusher, ok := c.Writer.(http.Flusher)
		if ok {
			errPayload, _ := json.Marshal(gin.H{
				"type": "error",
				"error": gin.H{
					"type":    errType,
					"message": message,
				},
			})
			fmt.Fprintf(c.Writer, "event: error\ndata: %s\n\n", errPayload) //nolint:errcheck
			flusher.Flush()
		}
		return
	}
	h.anthropicErrorResponse(c, status, errType, message)
}

// handleAnthropicFailoverExhausted maps upstream failover errors to Anthropic format.
func (h *OpenAIGatewayHandler) handleAnthropicFailoverExhausted(c *gin.Context, failoverErr *service.UpstreamFailoverError, streamStarted bool) {
	if h.handleOpenAISiwcFailoverExhausted(c, failoverErr, true) {
		return
	}
	if billingGroupValidationFailure(c) != nil {
		h.handleAnthropicMultiGroupRouteUnavailable(c, streamStarted)
		return
	}
	if failoverErr != nil {
		applyRateLimitRetryAfter(c, failoverErr, h.cfg)
		copyFailoverRequestIDs(c, failoverErr.ResponseHeaders)
	}
	if failoverErr != nil && failoverErr.IsCredentialFailure() {
		status, message := credentialFailoverClientResponse(failoverErr)
		h.anthropicStreamingAwareError(c, status, "api_error", message, streamStarted)
		return
	}
	if failoverErr != nil && failoverErr.IsOpenAICapacityShed() && strings.TrimSpace(failoverErr.ClientMessage) != "" {
		status := failoverErr.ClientStatusCode
		if status <= 0 {
			status = http.StatusServiceUnavailable
		}
		h.anthropicStreamingAwareError(c, status, "api_error", failoverErr.ClientMessage, streamStarted)
		return
	}
	// A failed or error frame that triggered the failover no longer reaches the
	// client in-band, so its error passthrough rule is applied here instead.
	if status, errType, msg, ok := service.ApplyOpenAIStreamFailedFrameRule(c, failoverErr); ok {
		h.anthropicStreamingAwareError(c, status, errType, msg, streamStarted)
		return
	}
	status, errType, errMsg := h.mapUpstreamError(failoverErr.StatusCode)
	h.anthropicStreamingAwareErrorWithMetadata(c, status, errType, errMsg, errorReasonFailoverExhausted, buildFailoverExhaustedMetadata(failoverErr), streamStarted)
}

func openAIStreamRectifierQueueMessage(retryCount, maxAttempts int) string {
	if retryCount <= 0 {
		retryCount = 1
	}
	if maxAttempts < retryCount {
		maxAttempts = retryCount
	}
	if maxAttempts <= 0 {
		maxAttempts = 1
	}
	return fmt.Sprintf("当前模型响应较慢，正在为您自动重试（%d/%d）...", retryCount, maxAttempts)
}

func writeOpenAIStreamRectifierQueueEvent(c *gin.Context, streamStarted *bool, retryCount, maxAttempts int) bool {
	return writeOpenAIStreamQueueMessageEvent(c, streamStarted, openAIStreamRectifierQueueMessage(retryCount, maxAttempts))
}

const openAIQuotaBalanceEventWrittenKey = "openai_quota_balance_event_written"

const openAIWSFullBillingEligibilityInterval = time.Minute

func (h *OpenAIGatewayHandler) openAIQuotaBalanceUsageStatsProvider() openAIQuotaBalanceUsageStatsProvider {
	if h == nil || h.usageService == nil {
		return nil
	}
	return h.usageService
}

func writeOpenAIStreamInitialEvents(c *gin.Context, streamStarted *bool, reqStream bool, apiKey *service.APIKey, subscription *service.UserSubscription) {
	writeOpenAIStreamInitialEventsWithUsageStatsProvider(c, streamStarted, reqStream, apiKey, subscription, nil)
}

func (h *OpenAIGatewayHandler) writeOpenAIStreamInitialEvents(c *gin.Context, streamStarted *bool, reqStream bool, apiKey *service.APIKey, subscription *service.UserSubscription) {
	writeOpenAIStreamInitialEventsWithUsageStatsProvider(c, streamStarted, reqStream, apiKey, subscription, h.openAIQuotaBalanceUsageStatsProvider())
}

func writeOpenAIStreamInitialEventsWithUsageStatsProvider(c *gin.Context, streamStarted *bool, reqStream bool, apiKey *service.APIKey, subscription *service.UserSubscription, usageStatsProvider openAIQuotaBalanceUsageStatsProvider) {
	if !reqStream || c == nil {
		return
	}
	if written, _ := c.Get(openAIQuotaBalanceEventWrittenKey); written == true {
		return
	}
	if writeOpenAIQuotaBalanceEvent(c, streamStarted, apiKey, subscription, usageStatsProvider) {
		c.Set(openAIQuotaBalanceEventWrittenKey, true)
	}
}

func writeOpenAIStreamCompletionEvents(c *gin.Context, streamStarted *bool, reqStream bool, apiKey *service.APIKey, subscription *service.UserSubscription) {
	if !reqStream && (streamStarted == nil || !*streamStarted) {
		return
	}
	writeOpenAIStreamRectifierRetrySucceededEvent(c, streamStarted)
}

func writeOpenAIStreamRectifierRetrySucceededEvent(c *gin.Context, streamStarted *bool) bool {
	if service.GetOpsRectifierRetryCount(c) <= 0 {
		return false
	}
	return writeOpenAIStreamQueueMessageEvent(c, streamStarted, "自动重试成功，正在继续响应...")
}

func writeOpenAIStreamRectifierQueueClearEvent(c *gin.Context, streamStarted *bool) bool {
	if service.GetOpsRectifierRetryCount(c) <= 0 {
		return false
	}
	return writeOpenAIStreamQueueMessageEvent(c, streamStarted, "")
}

func writeOpenAIStreamRectifierQueueFinalClearEvent(c *gin.Context, streamStarted *bool, reqStream bool) bool {
	if !reqStream && (streamStarted == nil || !*streamStarted) {
		return false
	}
	return writeOpenAIStreamRectifierQueueClearEvent(c, streamStarted)
}

func writeOpenAIStreamQueueMessageEvent(c *gin.Context, streamStarted *bool, message string) bool {
	if !openAIIDEExtensionEventsAllowedForGin(c) {
		return false
	}
	payload, err := json.Marshal(gin.H{"queueMessage": message})
	if err != nil {
		return false
	}
	return writeOpenAIStreamEvent(c, streamStarted, "queueEvent", payload)
}

type openAIQuotaBalancePayload struct {
	QuotaBalance         string  `json:"quotaBalance"`
	DetailedQuotaBalance *string `json:"detailedQuotaBalance,omitempty"`
}

type openAIQuotaBalanceUsageStatsProvider interface {
	GetUserActualCostSummary(ctx context.Context, userID int64, dayStart, weekStart, monthStart, endTime time.Time) (*service.UserActualCostSummary, error)
}

func writeOpenAIQuotaBalanceEvent(c *gin.Context, streamStarted *bool, apiKey *service.APIKey, subscription *service.UserSubscription, usageStatsProvider ...openAIQuotaBalanceUsageStatsProvider) bool {
	if !openAIIDEExtensionEventsAllowedForGin(c) {
		return false
	}
	payloadData, ok := buildOpenAIQuotaBalancePayload(apiKey, subscription, firstOpenAIQuotaBalanceUsageStatsProvider(usageStatsProvider))
	if !ok {
		return false
	}
	payload, err := json.Marshal(payloadData)
	if err != nil {
		return false
	}
	return writeOpenAIStreamEvent(c, streamStarted, "quotaBalanceEvent", payload)
}

func buildOpenAIQuotaBalancePayload(apiKey *service.APIKey, subscription *service.UserSubscription, usageStatsProvider ...openAIQuotaBalanceUsageStatsProvider) (openAIQuotaBalancePayload, bool) {
	return buildOpenAIQuotaBalancePayloadAt(apiKey, subscription, time.Now(), firstOpenAIQuotaBalanceUsageStatsProvider(usageStatsProvider))
}

func buildOpenAIQuotaBalancePayloadAt(apiKey *service.APIKey, subscription *service.UserSubscription, now time.Time, usageStatsProvider ...openAIQuotaBalanceUsageStatsProvider) (openAIQuotaBalancePayload, bool) {
	if apiKey == nil {
		return openAIQuotaBalancePayload{}, false
	}
	if subscription != nil && subscription.Group != nil {
		return buildOpenAISubscriptionQuotaBalancePayloadAt(subscription.Group, subscription, now)
	}
	if apiKey.BillingSubscriptionCandidates == nil && apiKey.Group != nil && apiKey.Group.IsSubscriptionType() {
		return buildOpenAISubscriptionQuotaBalancePayloadAt(apiKey.Group, subscription, now)
	}
	if apiKey.User == nil || apiKey.User.Balance <= 0 {
		return openAIQuotaBalancePayload{}, false
	}
	payload := openAIQuotaBalancePayload{QuotaBalance: formatOpenAIQuotaBalance(apiKey.User.Balance)}
	if detail, ok := buildOpenAIBalanceDetailedQuotaBalance(context.Background(), apiKey.User.ID, now, firstOpenAIQuotaBalanceUsageStatsProvider(usageStatsProvider)); ok {
		payload.DetailedQuotaBalance = &detail
	}
	return payload, true
}

func firstOpenAIQuotaBalanceUsageStatsProvider(providers []openAIQuotaBalanceUsageStatsProvider) openAIQuotaBalanceUsageStatsProvider {
	if len(providers) == 0 || providers[0] == nil {
		return nil
	}
	if usageService, ok := providers[0].(*service.UsageService); ok && usageService == nil {
		return nil
	}
	return providers[0]
}

func buildOpenAIBalanceDetailedQuotaBalance(ctx context.Context, userID int64, now time.Time, usageStatsProvider openAIQuotaBalanceUsageStatsProvider) (string, bool) {
	if usageStatsProvider == nil || userID <= 0 {
		return "", false
	}
	stats, err := usageStatsProvider.GetUserActualCostSummary(ctx, userID, timezone.StartOfDay(now), timezone.StartOfWeek(now), timezone.StartOfMonth(now), now)
	if err != nil {
		return "", false
	}
	return strings.Join([]string{
		"今日消费 " + formatOpenAIQuotaAmount(openAIUserActualCostSummaryToday(stats)),
		"本周消费 " + formatOpenAIQuotaAmount(openAIUserActualCostSummaryWeekly(stats)),
		"本月消费 " + formatOpenAIQuotaAmount(openAIUserActualCostSummaryMonthly(stats)),
	}, "\n"), true
}

func openAIUserActualCostSummaryToday(stats *service.UserActualCostSummary) float64 {
	if stats == nil {
		return 0
	}
	return stats.TodayActualCost
}

func openAIUserActualCostSummaryWeekly(stats *service.UserActualCostSummary) float64 {
	if stats == nil {
		return 0
	}
	return stats.WeeklyActualCost
}

func openAIUserActualCostSummaryMonthly(stats *service.UserActualCostSummary) float64 {
	if stats == nil {
		return 0
	}
	return stats.MonthlyActualCost
}

func buildOpenAISubscriptionQuotaBalancePayloadAt(group *service.Group, subscription *service.UserSubscription, now time.Time) (openAIQuotaBalancePayload, bool) {
	if group == nil || subscription == nil {
		return openAIQuotaBalancePayload{}, false
	}
	detail := buildOpenAISubscriptionDetailedQuotaBalanceAt(group, subscription, now)
	payload := openAIQuotaBalancePayload{DetailedQuotaBalance: &detail}
	if remaining, ok := resolveOpenAISubscriptionRemaining(group, subscription); ok {
		payload.QuotaBalance = formatOpenAIQuotaBalance(remaining)
		return payload, true
	}
	payload.QuotaBalance = "剩余 " + formatOpenAIQuotaBalanceRemainingDays(subscription.ExpiresAt, now) + " 天"
	return payload, true
}

func buildOpenAISubscriptionDetailedQuotaBalanceAt(group *service.Group, subscription *service.UserSubscription, now time.Time) string {
	planName := strings.TrimSpace(group.Name)
	if planName == "" {
		planName = "未命名套餐"
	}
	lines := []string{"套餐名称 " + planName}
	appendOpenAIQuotaWindowDetailLine(&lines, "日限额度", "日使用额", subscription.EffectiveDailyUsageUSD(), group.DailyLimitUSD, subscription.DailyResetTime(), now)
	appendOpenAIQuotaWindowDetailLine(&lines, "周限额度", "周使用额", subscription.EffectiveWeeklyUsageUSD(), group.WeeklyLimitUSD, subscription.WeeklyResetTime(), now)
	appendOpenAIQuotaWindowDetailLine(&lines, "月限额度", "月使用额", subscription.EffectiveMonthlyUsageUSD(), group.MonthlyLimitUSD, subscription.MonthlyResetTime(), now)
	lines = append(lines, "剩余时间 "+formatOpenAIQuotaRemainingDuration(subscription.ExpiresAt, now))
	return strings.Join(lines, "\n")
}

func appendOpenAIQuotaWindowDetailLine(lines *[]string, limitLabel string, usageLabel string, used float64, limit *float64, resetAt *time.Time, now time.Time) {
	*lines = append(*lines, formatOpenAIQuotaWindowLine(limitLabel, usageLabel, used, limit))
	if isOpenAIQuotaLimitUnlimited(limit) || resetAt == nil || !resetAt.After(now) {
		return
	}
	*lines = append(*lines, "下次重置 "+formatOpenAIQuotaResetDuration(*resetAt, now))
}

func formatOpenAIQuotaResetDuration(resetAt time.Time, now time.Time) string {
	remaining := resetAt.Sub(now)
	if remaining <= 0 {
		return "0 秒"
	}
	days := int(remaining / (24 * time.Hour))
	if days >= 1 {
		hours := int((remaining - time.Duration(days)*24*time.Hour) / time.Hour)
		return strconv.Itoa(days) + " 天 " + strconv.Itoa(hours) + " 小时"
	}
	return formatOpenAIQuotaRemainingDuration(resetAt, now)
}

func formatOpenAIQuotaWindowLine(limitLabel string, usageLabel string, used float64, limit *float64) string {
	if isOpenAIQuotaLimitUnlimited(limit) {
		return usageLabel + " " + formatOpenAIQuotaAmount(used)
	}
	return formatOpenAIQuotaLimitLine(limitLabel, used, limit)
}

func formatOpenAIQuotaLimitLine(label string, used float64, limit *float64) string {
	limitValue := "$∞"
	if !isOpenAIQuotaLimitUnlimited(limit) {
		limitValue = formatOpenAIQuotaAmount(*limit)
	}
	return fmt.Sprintf("%s %s %s/%s", label, formatOpenAIQuotaProgressBar(used, limit), formatOpenAIQuotaAmount(used), limitValue)
}

func formatOpenAIQuotaProgressBar(used float64, limit *float64) string {
	const width = 10
	var glyphs = []rune("⠀⡀⣀⣄⣤⣦⣶⣷⣿")
	const unusedStep = 1
	if isOpenAIQuotaLimitUnlimited(limit) {
		return "[" + strings.Repeat(string(glyphs[unusedStep]), width) + "]"
	}
	progressUsed := used
	if progressUsed < 0 {
		progressUsed = 0
	}
	progress := progressUsed / *limit
	if progress < 0 {
		progress = 0
	}
	if progress > 1 {
		progress = 1
	}
	filledSteps := int(progress*float64(width*8) + 0.5)
	if filledSteps < 0 {
		filledSteps = 0
	}
	if filledSteps > width*8 {
		filledSteps = width * 8
	}
	var builder strings.Builder
	builder.Grow(width*3 + 2)
	builder.WriteString("[")
	for i := 0; i < width; i++ {
		cellSteps := filledSteps - i*8
		if cellSteps < unusedStep {
			cellSteps = unusedStep
		}
		if cellSteps > 8 {
			cellSteps = 8
		}
		builder.WriteRune(glyphs[cellSteps])
	}
	builder.WriteString("]")
	return builder.String()
}

func formatOpenAIQuotaAmount(v float64) string {
	return "$" + strconv.FormatFloat(clampOpenAIQuotaBalance(v), 'f', 2, 64)
}

func resolveOpenAIQuotaBalanceRemaining(apiKey *service.APIKey, subscription *service.UserSubscription) (float64, bool) {
	if apiKey == nil {
		return 0, false
	}
	if subscription != nil && subscription.Group != nil {
		return resolveOpenAISubscriptionRemaining(subscription.Group, subscription)
	}
	if apiKey.BillingSubscriptionCandidates == nil && apiKey.Group != nil && apiKey.Group.IsSubscriptionType() {
		return resolveOpenAISubscriptionRemaining(apiKey.Group, subscription)
	}
	if apiKey.User == nil {
		return 0, false
	}
	return clampOpenAIQuotaBalance(apiKey.User.Balance), true
}

func resolveOpenAISubscriptionRemaining(group *service.Group, subscription *service.UserSubscription) (float64, bool) {
	if group == nil || subscription == nil {
		return 0, false
	}
	var remainingValues []float64
	if !isOpenAIQuotaLimitUnlimited(group.DailyLimitUSD) {
		remaining := *group.DailyLimitUSD - subscription.EffectiveDailyUsageUSD()
		if remaining <= 0 {
			return 0, true
		}
		remainingValues = append(remainingValues, remaining)
	}
	if !isOpenAIQuotaLimitUnlimited(group.WeeklyLimitUSD) {
		remaining := *group.WeeklyLimitUSD - subscription.EffectiveWeeklyUsageUSD()
		if remaining <= 0 {
			return 0, true
		}
		remainingValues = append(remainingValues, remaining)
	}
	if !isOpenAIQuotaLimitUnlimited(group.MonthlyLimitUSD) {
		remaining := *group.MonthlyLimitUSD - subscription.EffectiveMonthlyUsageUSD()
		if remaining <= 0 {
			return 0, true
		}
		remainingValues = append(remainingValues, remaining)
	}
	if len(remainingValues) == 0 {
		return 0, false
	}
	remaining := remainingValues[0]
	for _, v := range remainingValues[1:] {
		if v < remaining {
			remaining = v
		}
	}
	return clampOpenAIQuotaBalance(remaining), true
}

func isOpenAIQuotaLimitUnlimited(limit *float64) bool {
	return limit == nil || *limit <= 0
}

func clampOpenAIQuotaBalance(v float64) float64 {
	if v <= 0 {
		return 0
	}
	return v
}

func formatOpenAIQuotaBalance(v float64) string {
	return formatOpenAIQuotaAmount(v)
}

func formatOpenAIQuotaBalanceRemainingDays(expiresAt time.Time, now time.Time) string {
	remaining := expiresAt.Sub(now)
	if remaining <= 0 {
		return "0"
	}
	days := int(remaining / (24 * time.Hour))
	if days > 365 {
		return "∞"
	}
	return strconv.Itoa(days)
}

func formatOpenAIQuotaRemainingDuration(expiresAt time.Time, now time.Time) string {
	remaining := expiresAt.Sub(now)
	if remaining <= 0 {
		return "0 秒"
	}
	days := int(remaining / (24 * time.Hour))
	if days >= 365 {
		return strconv.Itoa(days/365) + " 年"
	}
	if days > 7 {
		return strconv.Itoa(days) + " 天"
	}
	if days >= 1 {
		hours := int((remaining - time.Duration(days)*24*time.Hour) / time.Hour)
		return strconv.Itoa(days) + " 天 " + strconv.Itoa(hours) + " 小时"
	}
	hours := int(remaining / time.Hour)
	if hours >= 1 {
		minutes := int((remaining - time.Duration(hours)*time.Hour) / time.Minute)
		return strconv.Itoa(hours) + " 小时 " + strconv.Itoa(minutes) + " 分钟"
	}
	minutes := int(remaining / time.Minute)
	if minutes >= 1 {
		seconds := int((remaining - time.Duration(minutes)*time.Minute) / time.Second)
		return strconv.Itoa(minutes) + " 分钟 " + strconv.Itoa(seconds) + " 秒"
	}
	seconds := int(remaining / time.Second)
	if seconds <= 0 {
		seconds = 1
	}
	return strconv.Itoa(seconds) + " 秒"
}

func writeOpenAIStreamEvent(c *gin.Context, streamStarted *bool, eventName string, payload []byte) bool {
	if c == nil || c.Writer == nil || eventName == "" {
		return false
	}
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
	written, err := fmt.Fprintf(c.Writer, "event: %s\ndata: %s\n\n", eventName, payload)
	if err != nil {
		_ = c.Error(err)
		return false
	}
	if eventName == "quotaBalanceEvent" || eventName == "queueEvent" {
		service.RecordOpenAIIDEStreamEventBytes(c, written)
	}
	if streamStarted != nil {
		*streamStarted = true
	}
	c.Writer.Flush()
	return true
}

func writeOpenAIWSQuotaBalanceEvent(ctx context.Context, conn *coderws.Conn, apiKey *service.APIKey, subscription *service.UserSubscription, usageStatsProvider ...openAIQuotaBalanceUsageStatsProvider) (bool, error) {
	if !openAIIDEExtensionEventsAllowed(ctx) {
		return false, nil
	}
	payload, ok := buildOpenAIQuotaBalancePayloadAt(apiKey, subscription, time.Now(), firstOpenAIQuotaBalanceUsageStatsProvider(usageStatsProvider))
	if !ok {
		return false, nil
	}
	return true, writeOpenAIWSQuotaBalancePayloadEvent(ctx, conn, payload)
}

func writeOpenAIWSQuotaBalancePayloadEvent(ctx context.Context, conn *coderws.Conn, payload openAIQuotaBalancePayload) error {
	event := gin.H{
		"type":         "quotaBalanceEvent",
		"quotaBalance": payload.QuotaBalance,
	}
	if payload.DetailedQuotaBalance != nil {
		event["detailedQuotaBalance"] = *payload.DetailedQuotaBalance
	}
	return writeOpenAIWSJSONEvent(ctx, conn, event)
}

func subscriptionWithAdditionalOpenAIUsage(subscription *service.UserSubscription, usageResult *service.OpenAIRecordUsageResult) *service.UserSubscription {
	if subscription == nil || usageResult == nil || usageResult.UsageLog == nil || usageResult.UsageLog.ActualCost <= 0 {
		return subscription
	}
	updated := *subscription
	updated.DailyUsageUSD += usageResult.UsageLog.ActualCost
	updated.WeeklyUsageUSD += usageResult.UsageLog.ActualCost
	updated.MonthlyUsageUSD += usageResult.UsageLog.ActualCost
	return &updated
}

func applyOpenAIWSUsageBillingState(c *gin.Context, apiKey *service.APIKey, subscription **service.UserSubscription, usageResult *service.OpenAIRecordUsageResult) bool {
	if apiKey == nil || usageResult == nil {
		return false
	}
	billingResult := usageResult.Billing
	if billingResult != nil && !billingResult.Applied {
		return false
	}
	if apiKey.BillingSubscriptionCandidates != nil && billingResult != nil {
		if billingResult.SubscriptionID != nil && billingResult.SubscriptionUsage != nil {
			candidates := append([]*service.UserSubscription(nil), apiKey.BillingSubscriptionCandidates...)
			for i, candidate := range candidates {
				if candidate == nil || candidate.ID != *billingResult.SubscriptionID {
					continue
				}
				updated := *candidate
				updated.DailyUsageUSD = billingResult.SubscriptionUsage.DailyUsage
				updated.WeeklyUsageUSD = billingResult.SubscriptionUsage.WeeklyUsage
				updated.MonthlyUsageUSD = billingResult.SubscriptionUsage.MonthlyUsage
				candidates[i] = &updated
			}
			apiKey.BillingSubscriptionCandidates = candidates
		}
		if apiKey.User != nil && billingResult.NewBalance != nil && *billingResult.NewBalance < apiKey.User.Balance {
			apiKey.User.Balance = *billingResult.NewBalance
		}
		var selected *service.UserSubscription
		for _, candidate := range apiKey.BillingSubscriptionCandidates {
			if candidate == nil || candidate.Group == nil {
				continue
			}
			d, w, m := candidate.CheckAllLimits(candidate.Group, 0)
			if d && w && m {
				selected = candidate
				break
			}
		}
		if subscription != nil {
			*subscription = selected
		}
		if c != nil {
			if selected != nil {
				c.Set(string(middleware2.ContextKeySubscription), selected)
			} else {
				delete(c.Keys, string(middleware2.ContextKeySubscription))
			}
		}
		return true
	}
	if apiKey.Group != nil && apiKey.Group.IsSubscriptionType() {
		if subscription == nil {
			return false
		}
		current := *subscription
		var updated *service.UserSubscription
		if billingResult != nil && billingResult.SubscriptionUsage != nil {
			if current != nil && (billingResult.SubscriptionUsage.DailyUsage < current.DailyUsageUSD ||
				billingResult.SubscriptionUsage.WeeklyUsage < current.WeeklyUsageUSD ||
				billingResult.SubscriptionUsage.MonthlyUsage < current.MonthlyUsageUSD) {
				return false
			}
			base := current
			if base == nil {
				base = &service.UserSubscription{}
			}
			if billingResult.SubscriptionUsage.DailyUsage == base.DailyUsageUSD &&
				billingResult.SubscriptionUsage.WeeklyUsage == base.WeeklyUsageUSD &&
				billingResult.SubscriptionUsage.MonthlyUsage == base.MonthlyUsageUSD {
				return false
			}
			cloned := *base
			cloned.DailyUsageUSD = billingResult.SubscriptionUsage.DailyUsage
			cloned.WeeklyUsageUSD = billingResult.SubscriptionUsage.WeeklyUsage
			cloned.MonthlyUsageUSD = billingResult.SubscriptionUsage.MonthlyUsage
			updated = &cloned
		} else {
			updated = subscriptionWithAdditionalOpenAIUsage(current, usageResult)
		}
		if updated == nil || updated == current {
			return false
		}
		*subscription = updated
		if c != nil {
			c.Set(string(middleware2.ContextKeySubscription), updated)
			if selection, ok := middleware2.GetBillingGroupSelectionFromContext(c); ok && selection != nil &&
				selection.Group != nil && selection.Group.ID == apiKey.Group.ID {
				selection.Subscription = updated
				c.Set(string(middleware2.ContextKeyBillingGroupSelection), selection)
			}
		}
		return true
	}
	if apiKey.User == nil || billingResult == nil || billingResult.NewBalance == nil {
		return false
	}
	newBalance := *billingResult.NewBalance
	if newBalance >= apiKey.User.Balance {
		return false
	}
	apiKey.User.Balance = newBalance
	return true
}

func openAIWSBillingQuotaExhausted(apiKey *service.APIKey, subscription *service.UserSubscription) bool {
	if apiKey == nil {
		return false
	}
	if apiKey.BillingSubscriptionCandidates != nil {
		now := time.Now()
		for _, candidate := range apiKey.BillingSubscriptionCandidates {
			if candidate == nil || candidate.Group == nil || candidate.Status != service.SubscriptionStatusActive || !now.Before(candidate.ExpiresAt) {
				continue
			}
			current := *candidate
			current.PrepareBillingWindows(now)
			d, w, m := current.CheckAllLimits(current.Group, 0)
			if d && w && m {
				return false
			}
		}
		return apiKey.User != nil && apiKey.User.Balance <= 0
	}
	if apiKey.Group != nil && apiKey.Group.IsSubscriptionType() {
		remaining, ok := resolveOpenAIQuotaBalanceRemaining(apiKey, subscription)
		return ok && remaining <= 0
	}
	return apiKey.User != nil && apiKey.User.Balance <= 0
}

func openAIQueueMessage(subject string, position int, queueLength int) string {
	if strings.TrimSpace(subject) == "" {
		subject = "请求"
	}
	if position < 0 {
		position = 0
	}
	if queueLength < 0 {
		queueLength = 0
	}
	if strings.TrimSpace(subject) == "代理 IP" {
		subject = "代理 IP "
	}
	return fmt.Sprintf("%s排队中 当前 %d 队列 %d 请稍候...", subject, position, queueLength)
}

func tryAdvanceOpenAIWSBillingGroup(c *gin.Context, apiKey **service.APIKey, subscription **service.UserSubscription, failure error, generation *atomic.Int64) bool {
	previousGroupID, previousGroupOK := openAIWSBillingGroupID(openAIWSAPIKeyValue(apiKey))
	if !tryAdvanceAPIKeyToNextBillingGroup(c, apiKey, subscription, failure, false, false) {
		return false
	}
	nextGroupID, nextGroupOK := openAIWSBillingGroupID(openAIWSAPIKeyValue(apiKey))
	if generation != nil && (previousGroupOK != nextGroupOK || previousGroupID != nextGroupID) {
		generation.Add(1)
	}
	return true
}

func openAIWSAPIKeyValue(apiKey **service.APIKey) *service.APIKey {
	if apiKey == nil {
		return nil
	}
	return *apiKey
}

func openAIWSBillingGroupID(apiKey *service.APIKey) (int64, bool) {
	if apiKey == nil {
		return 0, false
	}
	if apiKey.GroupID != nil {
		return *apiKey.GroupID, true
	}
	if apiKey.Group != nil {
		return apiKey.Group.ID, true
	}
	return 0, false
}

func writeOpenAIWSQuotaBalanceUpdate(ctx context.Context, conn *coderws.Conn, apiKey *service.APIKey, subscription *service.UserSubscription, usageStatsProvider ...openAIQuotaBalanceUsageStatsProvider) error {
	_, err := writeOpenAIWSQuotaBalanceEvent(ctx, conn, apiKey, subscription, usageStatsProvider...)
	return err
}

func writeOpenAIWSQueueMessageEvent(ctx context.Context, conn *coderws.Conn, message string) error {
	if !openAIIDEExtensionEventsAllowed(ctx) {
		return nil
	}
	return writeOpenAIWSJSONEvent(ctx, conn, gin.H{
		"type":         "queueEvent",
		"queueMessage": message,
	})
}

func writeOpenAIWSJSONEvent(ctx context.Context, conn *coderws.Conn, payload gin.H) error {
	if conn == nil {
		return nil
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	writeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return conn.Write(writeCtx, coderws.MessageText, raw)
}

func writeOpenAIWSResponsesCompletedError(ctx context.Context, conn *coderws.Conn, c *gin.Context, model, code, message string) {
	message = strings.TrimSpace(message)
	if message == "" {
		message = "WebSocket request failed"
	}
	code = strings.TrimSpace(code)
	if code == "" {
		code = "websocket_error"
	}
	model = strings.TrimSpace(model)
	if model == "" {
		model = requestModel(c)
	}
	errorPayload := gin.H{"code": code, "message": message}
	_ = writeOpenAIWSJSONEvent(ctx, conn, gin.H{
		"type": "response.completed",
		"response": gin.H{
			"id":     synthesizeResponseID(c),
			"object": "response",
			"model":  model,
			"status": "failed",
			"output": []any{},
			"error":  errorPayload,
		},
	})
}

func closeOpenAIClientWSForError(conn *coderws.Conn, err error, fallbackStatus coderws.StatusCode, fallbackReason string) {
	var closeErr *service.OpenAIWSClientCloseError
	if errors.As(err, &closeErr) && closeErr != nil {
		closeOpenAIClientWS(conn, closeErr.StatusCode(), closeErr.Reason())
		return
	}
	closeOpenAIClientWS(conn, fallbackStatus, fallbackReason)
}

func openAIWSQueueWriteError(err error) error {
	if err == nil {
		return nil
	}
	return service.NewOpenAIWSClientCloseError(coderws.StatusInternalError, "failed to send queue event", err)
}

func openAIWSClientCanceledRequest(ctx context.Context, err error) bool {
	if ctx != nil && ctx.Err() != nil {
		return true
	}
	if errors.Is(err, context.Canceled) {
		return true
	}
	switch coderws.CloseStatus(err) {
	case coderws.StatusNormalClosure, coderws.StatusGoingAway, coderws.StatusNoStatusRcvd, coderws.StatusAbnormalClosure:
		return true
	default:
		return false
	}
}

func openAIWSWaitTimeoutError(scope string, err error) error {
	reason := "concurrency wait timeout"
	if strings.TrimSpace(scope) == "account" {
		reason = "account concurrency wait timeout"
	} else if strings.TrimSpace(scope) == "user" {
		reason = "user concurrency wait timeout"
	}
	return service.NewOpenAIWSClientCloseError(coderws.StatusTryAgainLater, reason, err)
}

func (h *OpenAIGatewayHandler) acquireOpenAIWSUserSlotWithQueue(ctx context.Context, conn *coderws.Conn, userID int64, maxConcurrency int, apiKeyID int64) (func(), error) {
	releaseFunc, acquired, err := h.concurrencyHelper.TryAcquireUserSlotForAPIKey(ctx, userID, maxConcurrency, apiKeyID)
	if err != nil {
		return nil, service.NewOpenAIWSClientCloseError(coderws.StatusInternalError, "failed to acquire user concurrency slot", err)
	}
	if acquired {
		return releaseFunc, nil
	}

	maxWait := service.CalculateMaxWait(maxConcurrency)
	canWait, err := h.concurrencyHelper.IncrementWaitCount(ctx, userID, maxWait)
	if err != nil {
		return nil, service.NewOpenAIWSClientCloseError(coderws.StatusInternalError, "failed to enter user wait queue", err)
	}
	if !canWait {
		return nil, service.NewOpenAIWSClientCloseError(coderws.StatusTryAgainLater, "too many pending requests, please retry later", nil)
	}

	waitCounted := true
	releaseWait := func() {
		if waitCounted {
			h.concurrencyHelper.DecrementWaitCount(ctx, userID)
			waitCounted = false
		}
	}
	defer releaseWait()

	releaseFunc, err = h.waitOpenAIWSUserSlotQueued(ctx, conn, userID, maxConcurrency, apiKeyID)
	if err != nil {
		return nil, err
	}
	releaseWait()
	if err := writeOpenAIWSQueueMessageEvent(ctx, conn, ""); err != nil {
		if releaseFunc != nil {
			releaseFunc()
		}
		return nil, openAIWSQueueWriteError(err)
	}
	return releaseFunc, nil
}

func (h *OpenAIGatewayHandler) waitOpenAIWSUserSlotQueued(ctx context.Context, conn *coderws.Conn, userID int64, maxConcurrency int, apiKeyID int64) (func(), error) {
	waitCtx, cancel := context.WithTimeout(ctx, maxConcurrencyWait)
	defer cancel()
	queueState := &queueEventState{}
	if err := h.writeOpenAIWSUserQueueEvent(waitCtx, conn, userID, queueState); err != nil {
		return nil, openAIWSQueueWriteError(err)
	}

	backoff := initialBackoff
	timer := time.NewTimer(backoff)
	defer timer.Stop()
	for {
		select {
		case <-waitCtx.Done():
			return nil, openAIWSWaitTimeoutError("user", waitCtx.Err())
		case <-timer.C:
			if err := h.writeOpenAIWSUserQueueEvent(waitCtx, conn, userID, queueState); err != nil {
				return nil, openAIWSQueueWriteError(err)
			}
			releaseFunc, acquired, err := h.concurrencyHelper.TryAcquireUserSlotForAPIKey(waitCtx, userID, maxConcurrency, apiKeyID)
			if err != nil {
				return nil, service.NewOpenAIWSClientCloseError(coderws.StatusInternalError, "failed to acquire user concurrency slot", err)
			}
			if acquired {
				return releaseFunc, nil
			}
			backoff = nextBackoff(backoff)
			timer.Reset(backoff)
		}
	}
}

func (h *OpenAIGatewayHandler) writeOpenAIWSUserQueueEvent(ctx context.Context, conn *coderws.Conn, userID int64, state *queueEventState) error {
	if !openAIIDEExtensionEventsAllowed(ctx) {
		return nil
	}
	queueLength := 0
	if h != nil && h.concurrencyHelper != nil && h.concurrencyHelper.concurrencyService != nil {
		count, err := h.concurrencyHelper.concurrencyService.GetUserWaitingCount(ctx, userID)
		if err == nil {
			queueLength = count
		}
	}
	message, changed := nextQueueMessage(state, "请求", queueLength)
	if !changed {
		return nil
	}
	if err := writeOpenAIWSQueueMessageEvent(ctx, conn, message); err != nil {
		return err
	}
	if state != nil {
		state.lastMessage = message
	}
	return nil
}

func (h *OpenAIGatewayHandler) acquireOpenAIWSAccountSlotWithQueue(ctx context.Context, conn *coderws.Conn, plan *service.AccountWaitPlan, alreadyContended ...bool) (func(), error) {
	if plan == nil {
		return nil, service.NewOpenAIWSClientCloseError(coderws.StatusInternalError, "account wait plan is required", nil)
	}
	scope := accountWaitPlanSlotType(plan)
	accountID := plan.AccountID
	maxWait := plan.EffectiveMaxWaiting()
	subject := "账号"
	if scope == "proxy_ip" {
		subject = "代理 IP"
	}
	releaseFunc, acquired, err := h.concurrencyHelper.TryAcquireAccountSelectionPlan(ctx, plan)
	if err != nil {
		if service.IsAccountWaitPlanInvalid(err) {
			if len(alreadyContended) > 0 && alreadyContended[0] {
				_ = writeOpenAIWSQueueMessageEvent(ctx, conn, "")
			}
			return nil, err
		}
		return nil, service.NewOpenAIWSClientCloseError(coderws.StatusInternalError, "failed to acquire account concurrency slot", err)
	}
	if acquired {
		if len(alreadyContended) > 0 && alreadyContended[0] {
			if err := writeOpenAIWSQueueMessageEvent(ctx, conn, openAIQueueMessage(subject, 1, 1)); err != nil {
				if releaseFunc != nil {
					releaseFunc()
				}
				return nil, openAIWSQueueWriteError(err)
			}
			if err := writeOpenAIWSQueueMessageEvent(ctx, conn, ""); err != nil {
				if releaseFunc != nil {
					releaseFunc()
				}
				return nil, openAIWSQueueWriteError(err)
			}
		}
		return releaseFunc, nil
	}
	canWait, releaseWait := h.concurrencyHelper.acquireAccountWaitQueueSlot(ctx, accountID, maxWait)
	if !canWait {
		return nil, service.NewOpenAIWSClientCloseError(coderws.StatusTryAgainLater, "too many pending requests, please retry later", nil)
	}
	defer releaseWait()

	releaseFunc, err = h.waitOpenAIWSAccountSlotQueued(ctx, conn, plan)
	if err != nil {
		if service.IsAccountWaitPlanInvalid(err) {
			_ = writeOpenAIWSQueueMessageEvent(ctx, conn, "")
		}
		return nil, err
	}
	releaseWait()
	if err := writeOpenAIWSQueueMessageEvent(ctx, conn, ""); err != nil {
		if releaseFunc != nil {
			releaseFunc()
		}
		return nil, openAIWSQueueWriteError(err)
	}
	return releaseFunc, nil
}

func (h *OpenAIGatewayHandler) waitOpenAIWSAccountSlotQueued(ctx context.Context, conn *coderws.Conn, plan *service.AccountWaitPlan) (func(), error) {
	scope := accountWaitPlanSlotType(plan)
	accountID := plan.AccountID
	waitCtx, cancel := context.WithTimeout(ctx, plan.EffectiveTimeout(maxConcurrencyWait))
	defer cancel()
	queueState := &queueEventState{}
	if err := h.writeOpenAIWSAccountQueueEvent(ctx, conn, scope, accountID, queueState); err != nil {
		return nil, openAIWSQueueWriteError(err)
	}

	backoff := initialBackoff
	timer := time.NewTimer(backoff)
	defer timer.Stop()
	for {
		select {
		case <-waitCtx.Done():
			return nil, openAIWSWaitTimeoutError(scope, waitCtx.Err())
		case <-timer.C:
			if err := h.writeOpenAIWSAccountQueueEvent(ctx, conn, scope, accountID, queueState); err != nil {
				return nil, openAIWSQueueWriteError(err)
			}
			releaseFunc, acquired, err := h.concurrencyHelper.TryAcquireAccountSelectionPlan(waitCtx, plan)
			if err != nil {
				if service.IsAccountWaitPlanInvalid(err) {
					return nil, err
				}
				return nil, service.NewOpenAIWSClientCloseError(coderws.StatusInternalError, "failed to acquire account concurrency slot", err)
			}
			if acquired {
				return releaseFunc, nil
			}
			backoff = nextBackoff(backoff)
			timer.Reset(backoff)
		}
	}
}

func (h *OpenAIGatewayHandler) writeOpenAIWSAccountQueueEvent(ctx context.Context, conn *coderws.Conn, scope string, accountID int64, state *queueEventState) error {
	if !openAIIDEExtensionEventsAllowed(ctx) {
		return nil
	}
	queueLength := 0
	if h != nil && h.concurrencyHelper != nil && h.concurrencyHelper.concurrencyService != nil {
		count, err := h.concurrencyHelper.concurrencyService.GetAccountWaitingCount(ctx, accountID)
		if err == nil {
			queueLength = count
		}
	}
	subject := "账号"
	if scope == "proxy_ip" {
		subject = "代理 IP"
	}
	message, changed := nextQueueMessage(state, subject, queueLength)
	if !changed {
		return nil
	}
	if err := writeOpenAIWSQueueMessageEvent(ctx, conn, message); err != nil {
		return err
	}
	if state != nil {
		state.lastMessage = message
	}
	return nil
}

func openAIWSAccountQueueLikelyWaited(ctx context.Context, h *OpenAIGatewayHandler, accountID int64) bool {
	if h == nil || h.concurrencyHelper == nil || h.concurrencyHelper.concurrencyService == nil || accountID <= 0 {
		return false
	}
	count, err := h.concurrencyHelper.concurrencyService.GetAccountWaitingCount(ctx, accountID)
	return err == nil && count > 0
}

func openAIStreamRectifierScope(endpoint string, reqModel string, channelMapping service.ChannelMappingResult, groupID *int64) service.OpenAIStreamRectifierStatsScope {
	model := strings.TrimSpace(reqModel)
	if channelMapping.Mapped && strings.TrimSpace(channelMapping.MappedModel) != "" {
		model = strings.TrimSpace(channelMapping.MappedModel)
	}
	scope := service.OpenAIStreamRectifierStatsScope{
		Platform: service.PlatformOpenAI,
		Endpoint: strings.TrimSpace(endpoint),
		Model:    model,
	}
	if groupID != nil {
		scope.GroupID = strconv.FormatInt(*groupID, 10)
	}
	return scope
}

func openAIStreamRectifierScopeForModel(model string, groupID *int64, endpoint string) service.OpenAIStreamRectifierStatsScope {
	scope := service.OpenAIStreamRectifierStatsScope{
		Platform: service.PlatformOpenAI,
		Model:    strings.TrimSpace(model),
		Endpoint: strings.TrimSpace(endpoint),
	}

	if groupID != nil {
		scope.GroupID = strconv.FormatInt(*groupID, 10)
	}
	return scope
}

func openAIStreamRectifierScopeWithAccount(scope service.OpenAIStreamRectifierStatsScope, accountID int64) service.OpenAIStreamRectifierStatsScope {
	if accountID > 0 {
		scope.AccountID = strconv.FormatInt(accountID, 10)
	}
	return scope
}

func shouldRecordOpenAIStreamRectifierSamples(stream bool, policy service.OpenAIStreamRectifierPolicy) bool {
	return stream && policy.Enabled
}

func openAIStreamRectifierScopeWithResultModel(scope service.OpenAIStreamRectifierStatsScope, result *service.OpenAIForwardResult) service.OpenAIStreamRectifierStatsScope {
	if result != nil && strings.TrimSpace(result.UpstreamModel) != "" {
		scope.Model = service.NormalizeOpenAIStreamRectifierModel(result.UpstreamModel)
	}
	return scope
}

func recordOpenAIStreamRectifierSampleIf(enabled bool, ctx context.Context, gatewayService *service.OpenAIGatewayService, sample service.OpenAIStreamRectifierStatsSample) {
	if !enabled {
		return
	}
	recordOpenAIStreamRectifierSample(ctx, gatewayService, sample)
}

func recordOpenAIStreamRectifierSample(ctx context.Context, gatewayService *service.OpenAIGatewayService, sample service.OpenAIStreamRectifierStatsSample) {
	if gatewayService == nil {
		return
	}
	if sample.At.IsZero() {
		sample.At = time.Now()
	}
	if err := gatewayService.RecordOpenAIStreamRectifierSample(ctx, sample); err != nil {
		logger.FromContext(ctx).Debug("openai.stream_rectifier_sample_record_failed", zap.Error(err))
	}
}

func buildOpenAIStreamRectifierTimeoutSample(scope service.OpenAIStreamRectifierStatsScope, timeoutErr *service.OpenAIRectifierTimeoutError, accountID int64, requestID string, retryCount int, exhausted bool) service.OpenAIStreamRectifierStatsSample {
	outcome := service.OpenAIStreamRectifierOutcomeTimeout
	if exhausted {
		outcome = service.OpenAIStreamRectifierOutcomeExhausted
	}
	phase := service.OpenAIStreamRectifierPhaseFirstToken
	attempt := 1
	var timeout time.Duration
	statusCode := 0
	if timeoutErr != nil {
		if strings.TrimSpace(timeoutErr.Phase) != "" {
			phase = timeoutErr.Phase
		}
		attempt = timeoutErr.Attempt
		timeout = timeoutErr.Timeout
		statusCode = timeoutErr.StatusCode
	}
	return service.OpenAIStreamRectifierStatsSample{
		Scope:              openAIStreamRectifierScopeWithAccount(scope, accountID),
		RequestID:          requestID,
		Phase:              phase,
		Outcome:            outcome,
		Attempt:            attempt,
		HeaderAttempt:      timeoutErrHeaderAttempt(timeoutErr),
		FirstTokenAttempt:  timeoutErrFirstTokenAttempt(timeoutErr),
		Timeout:            timeout,
		RetryCount:         retryCount,
		Exhausted:          exhausted,
		UpstreamStatusCode: statusCode,
	}
}

func timeoutErrHeaderAttempt(timeoutErr *service.OpenAIRectifierTimeoutError) int {
	if timeoutErr == nil || timeoutErr.HeaderAttempt <= 0 {
		return 1
	}
	return timeoutErr.HeaderAttempt
}

func timeoutErrFirstTokenAttempt(timeoutErr *service.OpenAIRectifierTimeoutError) int {
	if timeoutErr == nil || timeoutErr.FirstTokenAttempt <= 0 {
		return 1
	}
	return timeoutErr.FirstTokenAttempt
}

func recordOpenAIStreamRectifierSuccessSamples(enabled bool, c *gin.Context, gatewayService *service.OpenAIGatewayService, scope service.OpenAIStreamRectifierStatsScope, result *service.OpenAIForwardResult, accountID int64, retryCount int, rectifierState openAIRectifierAttemptState) {
	if !enabled || c == nil {
		return
	}
	scope = openAIStreamRectifierScopeWithResultModel(scope, result)
	if sample, ok := buildOpenAIStreamRectifierResponseHeaderSuccessSample(scope, result, accountID, retryCount, rectifierState, openAIStreamRectifierResponseHeaderLatencyMs(c)); ok {
		recordOpenAIStreamRectifierSample(c.Request.Context(), gatewayService, sample)
	}
	if sample, ok := buildOpenAIStreamRectifierFirstTokenSuccessSample(scope, result, accountID, retryCount, rectifierState, openAIStreamRectifierResponseHeaderLatencyMs(c)); ok {
		recordOpenAIStreamRectifierSample(c.Request.Context(), gatewayService, sample)
	}
}

func openAIStreamRectifierResponseHeaderLatencyMs(c *gin.Context) int64 {
	if c == nil {
		return 0
	}
	if value := service.GetOpsLatencyMs(c, service.OpsOpenAIResponseHeaderLatencyMsKey); value > 0 {
		return value
	}
	return service.GetOpsLatencyMs(c, service.OpsUpstreamLatencyMsKey)
}

func openAIStreamRectifierSuccessOutcome(retryCount int) string {
	if retryCount > 0 {
		return service.OpenAIStreamRectifierOutcomeRetrySucceeded
	}
	return service.OpenAIStreamRectifierOutcomeSuccess
}

func buildOpenAIStreamRectifierResponseHeaderSuccessSample(scope service.OpenAIStreamRectifierStatsScope, result *service.OpenAIForwardResult, accountID int64, retryCount int, rectifierState openAIRectifierAttemptState, latencyMs int64) (service.OpenAIStreamRectifierStatsSample, bool) {
	if latencyMs <= 0 {
		return service.OpenAIStreamRectifierStatsSample{}, false
	}
	requestID := ""
	if result != nil {
		requestID = result.RequestID
	}
	return service.OpenAIStreamRectifierStatsSample{
		Scope:              openAIStreamRectifierScopeWithAccount(scope, accountID),
		RequestID:          requestID,
		Phase:              service.OpenAIStreamRectifierPhaseResponseHeader,
		Outcome:            openAIStreamRectifierSuccessOutcome(retryCount),
		Attempt:            rectifierState.currentAttempt(service.OpenAIStreamRectifierPhaseResponseHeader),
		HeaderAttempt:      rectifierState.currentAttempt(service.OpenAIStreamRectifierPhaseResponseHeader),
		FirstTokenAttempt:  rectifierState.currentAttempt(service.OpenAIStreamRectifierPhaseFirstToken),
		ObservedLatency:    time.Duration(latencyMs) * time.Millisecond,
		RetryCount:         retryCount,
		UpstreamStatusCode: http.StatusOK,
	}, true
}

func buildOpenAIStreamRectifierFirstTokenSuccessSample(scope service.OpenAIStreamRectifierStatsScope, result *service.OpenAIForwardResult, accountID int64, retryCount int, rectifierState openAIRectifierAttemptState, responseHeaderLatencyMs int64) (service.OpenAIStreamRectifierStatsSample, bool) {
	if result == nil {
		return service.OpenAIStreamRectifierStatsSample{}, false
	}
	// This timer starts after headers and stops on the first body read. None of
	// the public latency fields measures that interval: B-R, T-R and T-B have
	// different origins. Independently rounded header latency cannot reconstruct
	// it either. Until the actual timer interval is observed, omit the sample.
	return service.OpenAIStreamRectifierStatsSample{}, false
}

func buildOpenAIStreamRectifierFailureSample(scope service.OpenAIStreamRectifierStatsScope, accountID int64, requestID string, retryCount int, rectifierState openAIRectifierAttemptState, upstreamStatusCode int) service.OpenAIStreamRectifierStatsSample {
	return service.OpenAIStreamRectifierStatsSample{
		Scope:              openAIStreamRectifierScopeWithAccount(scope, accountID),
		RequestID:          requestID,
		Phase:              service.OpenAIStreamRectifierPhaseFirstToken,
		Outcome:            service.OpenAIStreamRectifierOutcomeFailure,
		Attempt:            rectifierState.currentAttempt(service.OpenAIStreamRectifierPhaseFirstToken),
		HeaderAttempt:      rectifierState.currentAttempt(service.OpenAIStreamRectifierPhaseResponseHeader),
		FirstTokenAttempt:  rectifierState.currentAttempt(service.OpenAIStreamRectifierPhaseFirstToken),
		RetryCount:         retryCount,
		UpstreamStatusCode: upstreamStatusCode,
	}
}

func openAIForwardFailureStatusCode(err error) int {
	var failoverErr *service.UpstreamFailoverError
	if errors.As(err, &failoverErr) && failoverErr != nil {
		return failoverErr.StatusCode
	}
	return 0
}

func openAIRectifierTimeoutFields(accountID int64, schedulerBucket string, timeoutErr *service.OpenAIRectifierTimeoutError) []zap.Field {
	fields := []zap.Field{zap.Int64("account_id", accountID)}
	if bucket := strings.TrimSpace(schedulerBucket); bucket != "" {
		fields = append(fields, zap.String("scheduler_bucket", bucket))
	}
	if timeoutErr == nil {
		return fields
	}
	fields = append(fields,
		zap.String("phase", timeoutErr.Phase),
		zap.Duration("timeout", timeoutErr.Timeout),
		zap.Int64("timeout_ms", timeoutErr.Timeout.Milliseconds()),
		zap.Int("timeout_seconds", int(timeoutErr.Timeout/time.Second)),
	)
	return fields
}

func openAIRectifierRetryLimit(maxAttempts int) int {
	if maxAttempts <= 1 {
		return 0
	}
	return maxAttempts - 1
}

func logOpenAIRectifierTimeoutRetry(reqLog *zap.Logger, eventName string, accountID int64, schedulerBucket string, timeoutErr *service.OpenAIRectifierTimeoutError, retryState openAIRectifierAttemptState, retryCount int, retryLimit int) {
	if reqLog == nil || timeoutErr == nil {
		return
	}
	retryAttempt := retryState.currentAttempt(timeoutErr.Phase)
	fields := append(openAIRectifierTimeoutFields(accountID, schedulerBucket, timeoutErr),
		zap.Int("attempt", retryAttempt),
		zap.Int("retry_attempt", retryAttempt),
		zap.Int("timed_out_attempt", timeoutErr.Attempt),
		zap.Int("retry_count", retryCount),
		zap.Int("retry_limit", retryLimit),
		zap.Int("max_attempts", retryLimit+1),
		zap.Int("header_attempt", retryState.currentAttempt(service.OpenAIStreamRectifierPhaseResponseHeader)),
		zap.Int("first_token_attempt", retryState.currentAttempt(service.OpenAIStreamRectifierPhaseFirstToken)),
	)
	reqLog.Warn(eventName, fields...)
}

func logOpenAIRectifierTimeoutExhausted(reqLog *zap.Logger, eventName string, accountID int64, schedulerBucket string, timeoutErr *service.OpenAIRectifierTimeoutError, retryCount int, retryLimit int) {
	if reqLog == nil || timeoutErr == nil {
		return
	}
	fields := append(openAIRectifierTimeoutFields(accountID, schedulerBucket, timeoutErr),
		zap.Int("attempt", timeoutErr.Attempt),
		zap.Int("retry_count", retryCount),
		zap.Int("retry_limit", retryLimit),
		zap.Int("max_attempts", retryLimit+1),
		zap.Int("header_attempt", timeoutErr.HeaderAttempt),
		zap.Int("first_token_attempt", timeoutErr.FirstTokenAttempt),
	)
	reqLog.Warn(eventName, fields...)
}

type openAIRectifierAttemptState struct {
	header     int
	firstToken int
}

func newOpenAIRectifierAttemptState() openAIRectifierAttemptState {
	return openAIRectifierAttemptState{header: 1, firstToken: 1}
}

func (s openAIRectifierAttemptState) currentAttempt(phase string) int {
	switch phase {
	case service.OpenAIStreamRectifierPhaseResponseHeader:
		if s.header <= 0 {
			return 1
		}
		return s.header
	default:
		if s.firstToken <= 0 {
			return 1
		}
		return s.firstToken
	}
}

func (s *openAIRectifierAttemptState) advance(phase string) {
	if s == nil {
		return
	}
	switch phase {
	case service.OpenAIStreamRectifierPhaseResponseHeader:
		s.header++
	default:
		s.firstToken++
	}
}

func (s *openAIRectifierAttemptState) reset() {
	if s == nil {
		return
	}
	s.header = 1
	s.firstToken = 1
}

func (h *OpenAIGatewayHandler) newRectifierRetrySelection(ctx context.Context, account *service.Account) *service.AccountSelectionResult {
	if h == nil || h.gatewayService == nil || account == nil || account.Platform == service.PlatformKiro {
		return nil
	}
	selection, err := h.gatewayService.NewDetachedAccountRetrySelection(ctx, account, time.Second)
	if err != nil {
		return nil
	}
	return selection
}

func openAIRectifierTimeoutClientMessage(timeoutErr *service.OpenAIRectifierTimeoutError) string {
	if timeoutErr == nil {
		return "Gateway timeout while waiting for upstream response"
	}
	switch timeoutErr.Phase {
	case "response_header":
		return "Gateway timeout while waiting for upstream response headers"
	case "first_token":
		return "Gateway timeout while waiting for upstream first byte"
	default:
		return "Gateway timeout while waiting for upstream response"
	}
}

func (h *OpenAIGatewayHandler) handleRectifierTimeoutExhausted(c *gin.Context, timeoutErr *service.OpenAIRectifierTimeoutError, streamStarted bool) {
	message := openAIRectifierTimeoutClientMessage(timeoutErr)
	statusCode := http.StatusGatewayTimeout
	if timeoutErr != nil && timeoutErr.StatusCode > 0 {
		statusCode = timeoutErr.StatusCode
	}
	service.MarkOpsRectifierTimeoutExhausted(c)
	h.handleStreamingAwareError(c, statusCode, "upstream_error", message, streamStarted)
}

func (h *OpenAIGatewayHandler) handleAnthropicRectifierTimeoutExhausted(c *gin.Context, timeoutErr *service.OpenAIRectifierTimeoutError, streamStarted bool) {
	message := openAIRectifierTimeoutClientMessage(timeoutErr)
	statusCode := http.StatusGatewayTimeout
	if timeoutErr != nil && timeoutErr.StatusCode > 0 {
		statusCode = timeoutErr.StatusCode
	}
	service.MarkOpsRectifierTimeoutExhausted(c)
	h.anthropicStreamingAwareError(c, statusCode, "upstream_error", message, streamStarted)
}

// ensureAnthropicErrorResponse writes a fallback Anthropic error if no response was written.
func (h *OpenAIGatewayHandler) ensureAnthropicErrorResponse(c *gin.Context, streamStarted bool) bool {
	// Keepalive pings alone do not count as a written response, but they do
	// commit the response as SSE, so the fallback must then be an SSE event.
	if c == nil || c.Writer == nil || service.OpenAICompactKeepaliveAdjustedWrittenSize(c) >= 0 {
		return false
	}
	h.anthropicStreamingAwareError(c, http.StatusBadGateway, "api_error", "Upstream request failed", streamStarted || c.Writer.Written())
	return true
}

func (h *OpenAIGatewayHandler) validateFunctionCallOutputRequest(c *gin.Context, body []byte, reqLog *zap.Logger) bool {
	if !gjson.GetBytes(body, `input.#(type=="function_call_output")`).Exists() {
		return true
	}

	validation := service.ValidateFunctionCallOutputContextBytes(body)
	if !validation.HasFunctionCallOutput {
		return true
	}

	previousResponseID := gjson.GetBytes(body, "previous_response_id").String()
	if strings.TrimSpace(previousResponseID) != "" || validation.HasToolCallContext {
		return true
	}

	if validation.HasFunctionCallOutputMissingCallID {
		reqLog.Warn("openai.request_validation_failed",
			zap.String("reason", "function_call_output_missing_call_id"),
		)
		const message = "function_call_output requires call_id on HTTP requests; continuation via previous_response_id is only supported on Responses WebSocket v2"
		recordExcelDashboardOutputValidation(c, "input[].call_id", message)
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", message)
		return false
	}
	if validation.HasItemReferenceForAllCallIDs {
		return true
	}

	reqLog.Warn("openai.request_validation_failed",
		zap.String("reason", "function_call_output_missing_item_reference"),
	)
	const message = "function_call_output requires item_reference ids matching each call_id on HTTP requests; continuation via previous_response_id is only supported on Responses WebSocket v2"
	recordExcelDashboardOutputValidation(c, "input[].id", message)
	h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", message)
	return false
}

func normalizeCodexDelegationBootstrap(body []byte) ([]byte, bool) {
	if !mayContainCodexCallOutputCandidate(body, "create_thread", "send_message_to_thread") {
		return body, false
	}
	// 已有任务通过 send_message_to_thread 唤醒时会携带 previous_response_id；
	// 完整历史回放还会带有已配对的调用项。delegation 仍是客户端注入的用户输入，
	// 不属于这些历史调用的结果，因此允许它与可明确配对的历史上下文共存。
	return normalizeCodexCallOutputBootstrap(body, isCodexDelegationCandidate, true)
}

func normalizeCodexAutomationBootstrap(body []byte) ([]byte, bool) {
	if !mayContainCodexCallOutputCandidate(body, "automation_update") {
		return body, false
	}
	return normalizeCodexCallOutputBootstrap(body, isCodexAutomationCandidate, false)
}

// mayContainCodexCallOutputCandidate is a necessary condition for a bootstrap
// candidate, checked before the full uniqueness scan and decode. Its type and
// tool name are JSON strings, which appear literally unless a \u escape spells
// their letters; without either, normalization cannot change the body. Escapes
// that real clients emit (control characters, HTML-safe and non-ASCII runes)
// cannot spell those letters and must not force the full decode.
//
// Tool declarations carry the same names, so a literal hit is confirmed by a
// zero-copy scan for an input item of type function_call_output whose name
// starts with one of toolNames. The full path rejects bodies with duplicate
// members, and without duplicates the scan reads the same values as the
// decoder.
func mayContainCodexCallOutputCandidate(body []byte, toolNames ...string) bool {
	if !service.JSONMayEscapePlainASCII(body) && !containsCodexCallOutputLiterals(body, toolNames) {
		return false
	}
	return service.ResponsesInputHasFunctionCallOutputNamed(body, toolNames...)
}

func containsCodexCallOutputLiterals(body []byte, toolNames []string) bool {
	if !bytes.Contains(body, []byte("function_call_output")) {
		return false
	}
	for _, name := range toolNames {
		if bytes.Contains(body, []byte(name)) {
			return true
		}
	}
	return false
}

func normalizeCodexCallOutputBootstrap(body []byte, isCandidate func(map[string]any) bool, allowHistoricalContext bool) ([]byte, bool) {
	if !hasUniqueJSONMembers(body) {
		return body, false
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var request map[string]any
	if err := decoder.Decode(&request); err != nil {
		return body, false
	}
	if previousResponseID, exists := request["previous_response_id"]; exists {
		value, ok := previousResponseID.(string)
		if !ok || (!allowHistoricalContext && strings.TrimSpace(value) != "") {
			return body, false
		}
	}
	input, ok := request["input"].([]any)
	if !ok {
		return body, false
	}

	// Responses built-ins follow the *_call / *_call_output naming convention,
	// so classify by the wire type shape instead of maintaining an incomplete
	// allowlist. Delegation may coexist with historical anchors only when their
	// IDs make them unambiguous; automation retains the bootstrap-only boundary.
	for _, raw := range input {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		typ := stringField(item, "type")
		if isCandidate(item) {
			callIDValue, exists := item["call_id"]
			callID, isString := callIDValue.(string)
			if exists && (!isString || strings.TrimSpace(callID) != "") {
				return body, false
			}
			continue
		}
		if typ == "item_reference" {
			if allowHistoricalContext && strings.TrimSpace(stringField(item, "id")) != "" {
				continue
			}
			return body, false
		}
		if strings.HasSuffix(typ, "_call") || isResponsesCallOutputType(typ) {
			if allowHistoricalContext && strings.TrimSpace(stringField(item, "call_id")) != "" {
				continue
			}
			return body, false
		}
	}

	changed := false
	for i, raw := range input {
		item, ok := raw.(map[string]any)
		if !ok || !isCandidate(item) {
			continue
		}
		output, ok := item["output"].(string)
		if !ok {
			continue
		}
		input[i] = map[string]any{
			"type": "message",
			"role": "user",
			"content": []any{map[string]any{
				"type": "input_text",
				"text": output,
			}},
		}
		changed = true
	}
	if !changed {
		return body, false
	}
	normalized, err := json.Marshal(request)
	if err != nil {
		return body, false
	}
	return normalized, true
}

func hasUniqueJSONMembers(body []byte) bool {
	decoder := json.NewDecoder(bytes.NewReader(body))
	if !consumeUniqueJSONValue(decoder) {
		return false
	}
	_, err := decoder.Token()
	return err == io.EOF
}

func consumeUniqueJSONValue(decoder *json.Decoder) bool {
	token, err := decoder.Token()
	if err != nil {
		return false
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return true
	}

	switch delim {
	case '{':
		members := make(map[string]struct{})
		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				return false
			}
			key, ok := keyToken.(string)
			if !ok {
				return false
			}
			if _, duplicate := members[key]; duplicate {
				return false
			}
			members[key] = struct{}{}
			if !consumeUniqueJSONValue(decoder) {
				return false
			}
		}
		end, err := decoder.Token()
		return err == nil && end == json.Delim('}')
	case '[':
		for decoder.More() {
			if !consumeUniqueJSONValue(decoder) {
				return false
			}
		}
		end, err := decoder.Token()
		return err == nil && end == json.Delim(']')
	default:
		return false
	}
}

func isResponsesCallOutputType(typ string) bool {
	return strings.HasSuffix(typ, "_call_output") || typ == "tool_search_output"
}

func isCodexDelegationCandidate(item map[string]any) bool {
	if stringField(item, "type") != "function_call_output" ||
		!isCodexDelegationTool(stringField(item, "namespace"), stringField(item, "name")) {
		return false
	}
	output, ok := item["output"].(string)
	return ok && validCodexDelegationEnvelope(output)
}

func isCodexAutomationCandidate(item map[string]any) bool {
	if stringField(item, "type") != "function_call_output" ||
		stringField(item, "namespace") != "codex_app" ||
		stringField(item, "name") != "automation_update" {
		return false
	}
	output, ok := item["output"].(string)
	return ok && (validCodexAutomationBootstrap(output) || validCodexAutomationHeartbeat(output))
}

func stringField(item map[string]any, key string) string {
	value, _ := item[key].(string)
	return value
}

func isCodexDelegationTool(namespace, name string) bool {
	return (namespace == "codex_app" || namespace == "codex_tui") &&
		(name == "create_thread" || name == "send_message_to_thread")
}

func validCodexAutomationBootstrap(value string) bool {
	normalized := strings.ReplaceAll(value, "\r\n", "\n")
	if strings.ContainsRune(normalized, '\r') {
		return false
	}
	lines := strings.Split(normalized, "\n")
	if len(lines) < 6 {
		return false
	}
	if _, ok := codexAutomationHeaderValue(lines[0], "Automation: "); !ok {
		return false
	}
	automationID, ok := codexAutomationHeaderValue(lines[1], "Automation ID: ")
	if !ok || !validCodexAutomationID(automationID) {
		return false
	}
	expectedMemory := "Automation memory: $CODEX_HOME/automations/" + automationID + "/memory.md"
	if lines[2] != expectedMemory {
		return false
	}
	lastRun, ok := codexAutomationHeaderValue(lines[3], "Last run: ")
	if !ok || !validCodexAutomationLastRun(lastRun) || lines[4] != "" {
		return false
	}
	return strings.TrimSpace(strings.Join(lines[5:], "\n")) != ""
}

func codexAutomationHeaderValue(line, prefix string) (string, bool) {
	if !strings.HasPrefix(line, prefix) {
		return "", false
	}
	value := strings.TrimPrefix(line, prefix)
	return value, value != "" && strings.TrimSpace(value) == value
}

func validCodexAutomationID(value string) bool {
	if len(value) == 0 || len(value) > 128 || value == "." || value == ".." {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' {
			continue
		}
		return false
	}
	return true
}

func validCodexAutomationLastRun(value string) bool {
	if value == "never" {
		return true
	}
	separator := strings.LastIndex(value, " (")
	if separator <= 0 || !strings.HasSuffix(value, ")") {
		return false
	}
	runAt, err := time.Parse(time.RFC3339Nano, value[:separator])
	if err != nil {
		return false
	}
	epochMillis, err := strconv.ParseInt(value[separator+2:len(value)-1], 10, 64)
	return err == nil && runAt.UnixMilli() == epochMillis
}

func validCodexAutomationHeartbeat(value string) bool {
	decoder := xml.NewDecoder(strings.NewReader(value))
	var rootSeen, automationIDSeen bool
	var childName string
	var childText bytes.Buffer
	fields := make(map[string]string)
	depth := 0
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			id := fields["automation_id"]
			timestamp, hasTime := fields["current_time_iso"]
			instructions, hasInstructions := fields["instructions"]
			if hasTime != hasInstructions {
				return false
			}
			if hasTime {
				if _, err := time.Parse(time.RFC3339Nano, timestamp); err != nil || strings.TrimSpace(instructions) == "" {
					return false
				}
			}
			return rootSeen && automationIDSeen && depth == 0 &&
				strings.TrimSpace(id) == id && validCodexAutomationID(id)
		}
		if err != nil {
			return false
		}
		switch current := token.(type) {
		case xml.StartElement:
			depth++
			if current.Name.Space != "" || len(current.Attr) != 0 || depth > 2 {
				return false
			}
			if depth == 1 {
				if rootSeen || current.Name.Local != "heartbeat" {
					return false
				}
				rootSeen = true
			} else {
				childName = current.Name.Local
				switch childName {
				case "automation_id", "current_time_iso", "instructions":
				default:
					return false
				}
				if _, duplicate := fields[childName]; duplicate {
					return false
				}
				childText.Reset()
			}
		case xml.EndElement:
			if current.Name.Space != "" {
				return false
			}
			if depth == 2 {
				fields[childName] = childText.String()
				automationIDSeen = automationIDSeen || childName == "automation_id"
			}
			depth--
			if depth < 0 {
				return false
			}
		case xml.CharData:
			if depth == 2 {
				_, _ = childText.Write(current)
			} else if len(bytes.TrimSpace(current)) != 0 {
				return false
			}
		case xml.Comment, xml.ProcInst, xml.Directive:
			return false
		}
	}
}

func validCodexDelegationEnvelope(value string) bool {
	decoder := xml.NewDecoder(strings.NewReader(value))
	var rootSeen, sourceSeen, inputSeen bool
	var childName string
	var childText bytes.Buffer
	depth := 0
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			return rootSeen && depth == 0 && sourceSeen && inputSeen
		}
		if err != nil {
			return false
		}
		switch current := token.(type) {
		case xml.StartElement:
			depth++
			if current.Name.Space != "" || len(current.Attr) != 0 || (depth == 1 && current.Name.Local != "codex_delegation") || depth > 2 {
				return false
			}
			if depth == 1 {
				if rootSeen {
					return false
				}
				rootSeen = true
				continue
			}
			if current.Name.Local != "source_thread_id" && current.Name.Local != "input" {
				return false
			}
			childName = current.Name.Local
			childText.Reset()
		case xml.EndElement:
			if current.Name.Space != "" {
				return false
			}
			if depth == 2 {
				if current.Name.Local != childName || strings.TrimSpace(childText.String()) == "" {
					return false
				}
				if childName == "source_thread_id" {
					if sourceSeen {
						return false
					}
					sourceSeen = true
				} else {
					if inputSeen {
						return false
					}
					inputSeen = true
				}
				childName = ""
			}
			depth--
			if depth < 0 {
				return false
			}
		case xml.CharData:
			if depth == 2 {
				_, _ = childText.Write(current)
			} else if len(bytes.TrimSpace(current)) != 0 {
				return false
			}
		case xml.Comment:
			return false
		case xml.ProcInst, xml.Directive:
			return false
		}
	}
}

func (h *OpenAIGatewayHandler) acquireGenerationUserSlot(
	c *gin.Context,
	userID int64,
	userConcurrency int,
	reqStream bool,
	streamStarted *bool,
	reqLog *zap.Logger,
) (func(), bool) {
	release, err := h.concurrencyHelper.AcquireGenerationUserSlotWithQueue(c, userID, userConcurrency, reqStream, streamStarted)
	if err != nil {
		reqLog.Warn("openai.generation_slot_acquire_failed", zap.Error(err))
		if strings.HasSuffix(strings.TrimRight(c.Request.URL.Path, "/"), "/messages") {
			(&GatewayHandler{}).handleConcurrencyError(c, err, "user", *streamStarted)
		} else {
			h.handleConcurrencyError(c, err, "user", *streamStarted)
		}
		return nil, false
	}
	return release, true
}

func (h *OpenAIGatewayHandler) acquireResponsesUserSlot(
	c *gin.Context,
	userID int64,
	userConcurrency int,
	reqStream bool,
	streamStarted *bool,
	reqLog *zap.Logger,
) (func(), bool) {
	ctx := c.Request.Context()
	userReleaseFunc, err := h.concurrencyHelper.AcquireUserSlotWithQueue(c, userID, userConcurrency, reqStream, streamStarted)
	if err != nil {
		reqLog.Warn("openai.user_slot_acquire_failed", zap.Error(err))
		h.handleConcurrencyError(c, err, "user", *streamStarted)
		return nil, false
	}
	return wrapReleaseOnDone(ctx, userReleaseFunc), true
}

// openAISlotAcquireResult 是旧文本/通用入口的账号槽位结果。
type openAISlotAcquireResult int

const (
	openAISlotAcquireOK openAISlotAcquireResult = iota
	// openAISlotAcquireFailed：错误响应已写出，调用方直接 return。
	openAISlotAcquireFailed
	// openAISlotAcquireProfitVetoed：槽位获取成功后利润终检否决。槽位已释放、
	// 未写任何响应；调用方应经 recordOpenAIProfitVeto 把该账号加入本请求排除集
	// 后重新选号，全池耗尽由下一轮选号返回标准 no available accounts。
	openAISlotAcquireProfitVetoed
)

// openAIAccountSlotAcquireStatus 是媒体路由使用的详细账号槽位结果；容量不足时
// 可以要求调用方排除当前账号并重新选号，而不立即向客户端写错误。
type openAIAccountSlotAcquireStatus int

const (
	openAIAccountSlotAcquireFailed openAIAccountSlotAcquireStatus = iota
	openAIAccountSlotAcquireSucceeded
	openAIAccountSlotAcquireRetrySelection
)

var errOpenAIAccountSlotProfitVetoed = errors.New("openai account rejected by profit control after slot acquisition")

type openAIWSTurnSlotReleases struct {
	user    func()
	account func()
}

func (r openAIWSTurnSlotReleases) release() {
	if r.account != nil {
		r.account()
	}
	if r.user != nil {
		r.user()
	}
}

// openAIWSTurnSlots owns only this connection's release callbacks. Admission
// and completion use independent sequences because ingress turn numbers can
// repeat while the preceding completion is still being delivered.
type openAIWSTurnSlots struct {
	mu        sync.Mutex
	epoch     uint64
	admitted  uint64
	completed uint64
	releases  openAIWSTurnSlotReleases
}

func (s *openAIWSTurnSlots) takeLocked() openAIWSTurnSlotReleases {
	releases := s.releases
	s.releases = openAIWSTurnSlotReleases{}
	return releases
}

func (s *openAIWSTurnSlots) hasUser() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.releases.user != nil
}

func (s *openAIWSTurnSlots) hasAccount() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.releases.account != nil
}

func (s *openAIWSTurnSlots) setUser(release func()) {
	s.mu.Lock()
	previous := s.releases.user
	s.releases.user = release
	s.mu.Unlock()
	if previous != nil {
		previous()
	}
}

func (s *openAIWSTurnSlots) setAccount(release func()) {
	s.mu.Lock()
	previous := s.releases.account
	s.releases.account = release
	s.mu.Unlock()
	if previous != nil {
		previous()
	}
}

func (s *openAIWSTurnSlots) releaseAccount() {
	s.mu.Lock()
	release := s.releases.account
	s.releases.account = nil
	s.mu.Unlock()
	if release != nil {
		release()
	}
}

func (s *openAIWSTurnSlots) release() {
	s.mu.Lock()
	s.epoch++
	releases := s.takeLocked()
	s.mu.Unlock()
	releases.release()
}

func (s *openAIWSTurnSlots) beginAttempt() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.epoch++
	s.admitted, s.completed = 1, 0
	return s.epoch
}

// acceptClientGeneration fences logical identity publication against a reader
// from an ended attempt without holding the slot lock during authentication I/O.
func (s *openAIWSTurnSlots) acceptClientGeneration(epoch uint64, publish func()) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.epoch != epoch {
		return false
	}
	publish()
	return true
}

func (s *openAIWSTurnSlots) beginTurn(epoch uint64) (uint64, bool) {
	s.mu.Lock()
	if s.epoch != epoch {
		s.mu.Unlock()
		return 0, false
	}
	s.admitted++
	turn := s.admitted
	releases := s.takeLocked()
	s.mu.Unlock()
	releases.release()
	return turn, true
}

func (s *openAIWSTurnSlots) publish(epoch, turn uint64, releases openAIWSTurnSlotReleases) bool {
	s.mu.Lock()
	accepted := s.epoch == epoch && s.admitted == turn && s.completed < turn && s.releases.user == nil && s.releases.account == nil
	if accepted {
		s.releases = releases
	}
	s.mu.Unlock()
	if !accepted {
		releases.release()
	}
	return accepted
}

func (s *openAIWSTurnSlots) completeTurn(epoch uint64) {
	s.mu.Lock()
	var releases openAIWSTurnSlotReleases
	if s.epoch == epoch {
		s.completed++
		if s.completed == s.admitted {
			releases = s.takeLocked()
		}
	}
	s.mu.Unlock()
	releases.release()
}

func (s *openAIWSTurnSlots) endAttempt(epoch uint64) {
	s.mu.Lock()
	var releases openAIWSTurnSlotReleases
	if s.epoch == epoch {
		s.epoch++
		releases = s.takeLocked()
	}
	s.mu.Unlock()
	releases.release()
}

// openAIWSTurnPricing 持有 WebSocket 连接内「当前 turn」的计费定价时刻。
// 由 BeforeTurn 在每个 turn 开始时冻结，AfterTurn 的用量提交读取它；turn 在
// 连接内串行推进，互斥锁只为跨用量提交 goroutine 的读取安全。
//
// 零值语义（重要）：首轮准入由握手路径完成，不调用 BeforeTurn，因此首轮保持
// 零值并回退到 TurnStarted 记录的首轮开始时刻。后续 turn 在 response.create
// 写入上游前调用 BeforeTurn，按当时的利润门复核并冻结定价。绝不能用建连时刻
// 初始化，否则会把长连接的所有 turn 钉死在建连时的峰谷因子。
type openAIWSTurnPricing struct {
	mu sync.Mutex
	at time.Time
}

func (p *openAIWSTurnPricing) freeze(at time.Time) {
	p.mu.Lock()
	p.at = at
	p.mu.Unlock()
}

func (p *openAIWSTurnPricing) currentOr(fallback time.Time) time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.at.IsZero() {
		return p.at
	}
	return fallback
}

// openAIWSTurnAPIKeyLookup 是后续 turn 重取 API Key 认证快照的入口
// （APIKeyService.GetByKey：经 L1/L2 认证缓存，未命中才回源）。
type openAIWSTurnAPIKeyLookup interface {
	GetByKey(ctx context.Context, key string) (*service.APIKey, error)
}

// openAIWSTurnBillingAPIKeys 按 turn 号保存每个 turn 计费用的 API Key 快照。
//
// API Key 认证快照只在建连时取一次。若连接内所有 turn 共用它，分组定价（倍率、
// 高峰、图片定价、利润门参数）会停留在建连时刻：管理员调价后，已打开的长连接
// 在客户端重连前一直按旧价计费、按旧售价过利润门，而 HTTP 请求每次都经认证缓存
// 取快照，缓存失效后即生效。
//
// 因此后续 turn 在 BeforeTurn（与 HTTP 请求进入认证中间件同位）经同一认证缓存
// 重取快照，只采用其中的分组，作为该 turn 利润门准入与用量计费共同的分组；用户、
// Key 限额、订阅仍沿用建连快照。只在同一把 Key、同一分组且平台与订阅类型未变时
// 采用：Key 换组或分组改平台/订阅类型不是调价，该连接按建连分组调度，继续按建连
// 快照计费；重取失败同样保留建连快照，不断连。
//
// 首轮沿用刚经认证中间件取得的建连快照；没有经过 BeforeTurn 的 turn 回退建连
// 快照。只保留当前与上一个 turn：下一 turn 的 BeforeTurn 先于上一 turn 的
// AfterTurn 执行时，上一 turn 仍取到自己的快照。
type openAIWSTurnBillingAPIKeys struct {
	mu   sync.Mutex
	keys map[int]*service.APIKey
}

// begin 在 BeforeTurn 重装利润门前调用：后续 turn 重取计费分组并按 turn 记下，
// 返回换入该分组的上下文供本 turn 的利润门使用。
func (k *openAIWSTurnBillingAPIKeys) begin(ctx context.Context, apiKeyService *service.APIKeyService, turn int, conn *service.APIKey) context.Context {
	turnKey := conn
	if turn > 1 && apiKeyService != nil {
		turnKey = refreshOpenAIWSTurnBillingAPIKey(ctx, apiKeyService, conn)
	}
	k.set(turn, turnKey)
	return withOpenAIWSTurnBillingGroup(ctx, turnKey)
}

func (k *openAIWSTurnBillingAPIKeys) set(turn int, key *service.APIKey) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.keys == nil {
		k.keys = make(map[int]*service.APIKey, 2)
	}
	for t := range k.keys {
		if t < turn-1 {
			delete(k.keys, t)
		}
	}
	k.keys[turn] = key
}

func (k *openAIWSTurnBillingAPIKeys) forTurn(turn int, conn *service.APIKey) *service.APIKey {
	k.mu.Lock()
	defer k.mu.Unlock()
	if key := k.keys[turn]; key != nil {
		return key
	}
	return conn
}

// refreshOpenAIWSTurnBillingAPIKey 返回本 turn 计费用的 API Key：分组取当前认证
// 快照，其余字段与建连快照共享。不满足采用条件时原样返回建连快照。
func refreshOpenAIWSTurnBillingAPIKey(ctx context.Context, lookup openAIWSTurnAPIKeyLookup, conn *service.APIKey) *service.APIKey {
	if lookup == nil || conn == nil || conn.Key == "" || conn.GroupID == nil || conn.Group == nil {
		return conn
	}
	latest, err := lookup.GetByKey(ctx, conn.Key)
	if err != nil || latest == nil || latest.ID != conn.ID || latest.GroupID == nil || *latest.GroupID != *conn.GroupID {
		return conn
	}
	group := latest.Group
	if group == nil || group.ID != conn.Group.ID ||
		group.Platform != conn.Group.Platform ||
		group.SubscriptionType != conn.Group.SubscriptionType {
		return conn
	}
	turnKey := *conn
	turnKey.Group = group
	return &turnKey
}

// withOpenAIWSTurnBillingGroup 把本 turn 的计费分组换进认证分组上下文，使利润门
// 的售价与本 turn 计费同源。上下文里没有同 ID 的认证分组时不改动。
func withOpenAIWSTurnBillingGroup(ctx context.Context, turnKey *service.APIKey) context.Context {
	if turnKey == nil || turnKey.Group == nil {
		return ctx
	}
	current, ok := ctx.Value(ctxkey.Group).(*service.Group)
	if !ok || current == nil || current == turnKey.Group || current.ID != turnKey.Group.ID {
		return ctx
	}
	return context.WithValue(ctx, ctxkey.Group, turnKey.Group)
}

// recordOpenAIProfitVeto 记录 OpenAI 侧选号循环的一次利润门终检否决：把账号
// 加入本请求排除集并递增否决计数。返回 false 表示否决次数已达
// maxProfitVetoAttempts，调用方必须停止重选并按「无可用账号」终止。
//
// OpenAI 路径用的是各自的 failedAccountIDs map + for 循环（不是 FailoverState），
// 这里用一个独立计数器复用同一上限语义。上限是必需的：WaitPlan 分支先阻塞
// 排队（sticky 45s / fallback 30s）拿到槽位才终检，无上限重选会把单次请求的
// 延迟放大到 N × WaitPlan.Timeout。
func recordOpenAIProfitVeto(failedAccountIDs map[int64]struct{}, accountID int64, vetoCount *int) bool {
	failedAccountIDs[accountID] = struct{}{}
	*vetoCount++
	return *vetoCount < maxProfitVetoAttempts
}

// handleOpenAIProfitVetoExhausted 在利润否决预算耗尽时写出错误响应。
// 与 acquireResponsesAccountSlot 内部的 no-available-accounts 失败分支同形，
// 保证同一调用方在两条路径上拿到一致的响应格式。
func (h *OpenAIGatewayHandler) handleOpenAIProfitVetoExhausted(
	c *gin.Context,
	streamStarted bool,
	reqLog *zap.Logger,
	vetoCount int,
) {
	reqLog.Warn("openai.profit_veto_attempts_exhausted", zap.Int("profit_veto_count", vetoCount))
	markOpsRoutingCapacityLimited(c)
	h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "api_error", profitVetoExhaustedMessage, streamStarted)
}

// openAIAccountSlotExhaustionCause classifies a terminal slot-acquisition
// failure. Infrastructure and session-admission errors retain their identity;
// only an explicit account-capacity miss authorizes another platform.
func openAIAccountSlotExhaustionCause(err error) error {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if errors.Is(err, service.ErrNoAvailableAccounts) || service.IsAccountWaitPlanInvalid(err) {
		return service.ErrNoAvailableAccounts
	}
	var concurrencyErr *ConcurrencyError
	var queueErr *WaitQueueFullError
	if (errors.As(err, &concurrencyErr) && concurrencyErr.SlotType == "account") ||
		(errors.As(err, &queueErr) && queueErr.Scope == "account") {
		return service.ErrNoAvailableAccounts
	}
	return err
}

func shouldRetryOpenAIAccountSlotAfterCapacityMiss(decision service.OpenAIAccountScheduleDecision, err error) bool {
	if service.IsAccountWaitPlanInvalid(err) {
		return true
	}
	var concurrencyErr *ConcurrencyError
	var queueErr *WaitQueueFullError
	isAccountTimeout := errors.As(err, &concurrencyErr) && concurrencyErr.IsTimeout && concurrencyErr.SlotType == "account"
	isAccountQueueFull := errors.As(err, &queueErr) && queueErr.Scope == "account"
	if !isAccountTimeout && !isAccountQueueFull {
		return false
	}
	switch strings.TrimSpace(decision.Layer) {
	case "session_hash", "load_balance":
		return true
	default:
		return false
	}
}

func (h *OpenAIGatewayHandler) acquireResponsesAccountSlot(
	c *gin.Context,
	groupID *int64,
	sessionHash string,
	selection *service.AccountSelectionResult,
	reqStream bool,
	streamStarted *bool,
	reqLog *zap.Logger,
) (func(), openAISlotAcquireResult) {
	// 旧文本/媒体入口尚未统一实现 WaitPlan 失效后的 typed reselection。
	// 对这些入口保留原有等待语义，避免出现“已释放但未写响应”的半成品扩展；
	// Responses/Chat/Messages 等主路径走下方 detailed status，继续启用权威校验。
	legacySelection := selection
	if selection != nil && selection.WaitPlan != nil {
		selectionCopy := *selection
		waitPlanCopy := *selection.WaitPlan
		waitPlanCopy.ValidateAccountForWait = nil
		selectionCopy.WaitPlan = &waitPlanCopy
		legacySelection = &selectionCopy
	}
	release, status, err := h.acquireResponsesAccountSlotWithDecisionOptions(
		c,
		groupID,
		sessionHash,
		legacySelection,
		service.OpenAIAccountScheduleDecision{},
		reqStream,
		streamStarted,
		reqLog,
		openAIAccountSlotAcquireOptions{tryFastAcquireBeforeWait: true},
	)
	if status == openAIAccountSlotAcquireSucceeded {
		if selection != nil && legacySelection != nil {
			selection.Account = legacySelection.Account
		}
		return release, openAISlotAcquireOK
	}
	if errors.Is(err, errOpenAIAccountSlotProfitVetoed) {
		return nil, openAISlotAcquireProfitVetoed
	}
	if status == openAIAccountSlotAcquireRetrySelection && errors.Is(err, service.ErrNoAvailableAccounts) {
		// Legacy callers cannot reselect; preserve their terminal response contract.
		h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "api_error", "No available accounts", *streamStarted || c.Writer.Written())
	}
	return nil, openAISlotAcquireFailed
}

func (h *OpenAIGatewayHandler) acquireResponsesAccountSlotWithDecision(
	c *gin.Context,
	groupID *int64,
	sessionHash string,
	selection *service.AccountSelectionResult,
	scheduleDecision service.OpenAIAccountScheduleDecision,
	reqStream bool,
	streamStarted *bool,
	reqLog *zap.Logger,
) (func(), openAIAccountSlotAcquireStatus, error) {
	return h.acquireResponsesAccountSlotWithDecisionOptions(c, groupID, sessionHash, selection, scheduleDecision, reqStream, streamStarted, reqLog, openAIAccountSlotAcquireOptions{validateAccountAdmission: true})
}

type openAIAccountSlotAcquireOptions struct {
	tryFastAcquireBeforeWait bool
	validateAccountAdmission bool
	accountAdmissionCheck    func(*service.Account) error
	imageAdmissionTask       *service.OpenAIImageTask
	imageAdmissionPlan       *service.OpenAIImageRoutePlan
	imageAdmissionBound      bool
}

func (h *OpenAIGatewayHandler) acquireResponsesAccountSlotWithDecisionOptions(
	c *gin.Context,
	groupID *int64,
	sessionHash string,
	selection *service.AccountSelectionResult,
	scheduleDecision service.OpenAIAccountScheduleDecision,
	reqStream bool,
	streamStarted *bool,
	reqLog *zap.Logger,
	options openAIAccountSlotAcquireOptions,
) (func(), openAIAccountSlotAcquireStatus, error) {
	if selection == nil || selection.Account == nil {
		markOpsRoutingCapacityLimited(c)
		if options.validateAccountAdmission && tryYieldCompositePlatform(c, service.ErrNoAvailableAccounts, *streamStarted, false, false) {
			releaseAcquiredAccountSelection(selection)
			return nil, openAIAccountSlotAcquireFailed, service.ErrNoAvailableAccounts
		}
		h.handleOpenAINoAvailableAccounts(c, http.StatusServiceUnavailable, groupID, nil, "", service.OpenAIAccountScheduleDecision{}, service.ErrNoAvailableAccounts, 0, *streamStarted)
		return nil, openAIAccountSlotAcquireFailed, service.ErrNoAvailableAccounts
	}

	// 终检与准入后绑定使用选号结果携带的门：composite 等跨分组调度解析出的
	// 门只存在于调度栈的局部 ctx，必须经选号结果重放到本函数的 ctx 上。
	ctx := service.ContextWithSelectionProfitGate(c.Request.Context(), selection)
	account := selection.Account
	admitAcquiredSlot := func(releaseFunc func()) (func(), openAIAccountSlotAcquireStatus, error) {
		var latest *service.Account
		var vetoed bool
		var reason string
		if options.imageAdmissionPlan != nil {
			var admissionErr error
			latest, admissionErr = h.gatewayService.RecheckOpenAIImageAdmission(ctx, account, options.imageAdmissionTask, *options.imageAdmissionPlan)
			if admissionErr != nil {
				if releaseFunc != nil {
					releaseFunc()
				}
				reqLog.Debug("openai.image_slot_admission_invalidated", zap.Int64("account_id", account.ID), zap.Error(admissionErr))
				if errors.Is(admissionErr, context.Canceled) {
					return nil, openAIAccountSlotAcquireFailed, admissionErr
				}
				if options.imageAdmissionBound || (options.imageAdmissionTask != nil && options.imageAdmissionTask.OpenAIImagePreuploadBinding() != nil) {
					if service.IsOpenAIImageSizePolicyRejection(admissionErr) {
						service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
						h.handleStreamingAwareError(c, http.StatusBadRequest, "invalid_request_error", admissionErr.Error(), *streamStarted)
					} else {
						h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "api_error", "Bound image account admission failed, please retry later", *streamStarted)
					}
					return nil, openAIAccountSlotAcquireFailed, admissionErr
				}
				if errors.Is(admissionErr, service.ErrOpenAIImageAdmissionProfitVeto) {
					return nil, openAIAccountSlotAcquireRetrySelection, errOpenAIAccountSlotProfitVetoed
				}
				return nil, openAIAccountSlotAcquireRetrySelection, admissionErr
			}
		} else {
			latest, vetoed, reason = h.gatewayService.ProfitControlVetoLatest(ctx, account)
			if options.validateAccountAdmission {
				var admissionErr error
				if options.accountAdmissionCheck != nil {
					admissionErr = options.accountAdmissionCheck(latest)
				} else {
					admissionErr = h.gatewayService.ValidateAccountSlotAdmission(ctx, latest)
				}
				if admissionErr != nil {
					if releaseFunc != nil {
						releaseFunc()
					}
					reqLog.Debug("openai.account_slot_admission_invalidated", zap.Int64("account_id", account.ID), zap.Error(admissionErr))
					return nil, openAIAccountSlotAcquireRetrySelection, admissionErr
				}
			}
		}
		if vetoed {
			if releaseFunc != nil {
				releaseFunc()
			}
			reqLog.Debug("openai.account_slot_profit_vetoed", zap.Int64("account_id", account.ID), zap.String("reason", reason))
			return nil, openAIAccountSlotAcquireRetrySelection, errOpenAIAccountSlotProfitVetoed
		}
		account = latest
		selection.Account = latest
		if err := h.gatewayService.BindStickySessionAfterProfitAdmission(ctx, groupID, sessionHash, account.ID); err != nil {
			reqLog.Warn("openai.bind_sticky_session_after_profit_admission_failed", zap.Int64("account_id", account.ID), zap.Error(err))
			if errors.Is(err, service.ErrOpenAISessionAdmission) {
				if releaseFunc != nil {
					releaseFunc()
				}
				return nil, openAIAccountSlotAcquireRetrySelection, err
			}
		}
		return wrapReleaseOnDone(ctx, releaseFunc), openAIAccountSlotAcquireSucceeded, nil
	}

	if selection.Acquired {
		return admitAcquiredSlot(selection.ReleaseFunc)
	}
	if selection.WaitPlan == nil {
		markOpsRoutingCapacityLimited(c)
		return nil, openAIAccountSlotAcquireRetrySelection, service.ErrNoAvailableAccounts
	}

	waitScope := accountWaitPlanSlotType(selection.WaitPlan)
	if selection.WaitPlan.DetachFromRequestContext {
		originalReq := c.Request
		ctx = context.WithoutCancel(ctx)
		c.Request = c.Request.WithContext(ctx)
		defer func() {
			c.Request = originalReq
		}()
	}

	accountReleaseFunc, err := h.concurrencyHelper.AcquireAccountSelectionPlanWithQueue(
		c,
		selection.WaitPlan,
		reqStream,
		streamStarted,
		options.tryFastAcquireBeforeWait,
	)
	if err != nil {
		reqLog.Warn("openai.account_slot_acquire_failed", zap.Int64("account_id", account.ID), zap.Error(err))
		if shouldRetryOpenAIAccountSlotAfterCapacityMiss(scheduleDecision, err) {
			reqLog.Info("openai.account_slot_retry_select",
				zap.Int64("account_id", account.ID),
				zap.String("schedule_layer", scheduleDecision.Layer),
			)
			return nil, openAIAccountSlotAcquireRetrySelection, err
		}
		if options.validateAccountAdmission && tryYieldCompositePlatform(c, openAIAccountSlotExhaustionCause(err), *streamStarted, false, false) {
			return nil, openAIAccountSlotAcquireFailed, err
		}
		h.handleConcurrencyError(c, err, waitScope, *streamStarted)
		return nil, openAIAccountSlotAcquireFailed, err
	}

	return admitAcquiredSlot(accountReleaseFunc)
}

// ResponsesWebSocket handles OpenAI Responses API WebSocket ingress endpoint
// GET /openai/v1/responses (Upgrade: websocket)
func (h *OpenAIGatewayHandler) ResponsesWebSocket(c *gin.Context) {
	bindOpenAIIDEExtensionEventAllowance(c, h)
	if !isOpenAIWSUpgradeRequest(c.Request) {
		h.errorResponse(c, http.StatusUpgradeRequired, "invalid_request_error", "WebSocket upgrade required (Upgrade: websocket)")
		return
	}
	setOpenAIClientTransportWS(c)

	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return
	}
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusInternalServerError, "api_error", "User context not found")
		return
	}

	reqLog := requestLogger(
		c,
		"handler.openai_gateway.responses_ws",
		zap.Int64("user_id", subject.UserID),
		zap.Int64("api_key_id", apiKey.ID),
		zap.Any("group_id", apiKey.GroupID),
		zap.Bool("openai_ws_mode", true),
	)
	if !h.ensureResponsesDependencies(c, reqLog) {
		return
	}
	reqLog.Info("openai.websocket_ingress_started")
	clientIP := ip.GetClientIP(c)
	userAgent := strings.TrimSpace(c.GetHeader("User-Agent"))
	clientLifecycleCtx := c.Request.Context()
	ctx := clientLifecycleCtx
	maxIngressConnections := 0
	if h.cfg != nil {
		maxIngressConnections = h.cfg.Gateway.OpenAIWS.MaxIngressConnectionsPerAPIKey
	}
	ingressLease, ingressLeaseAcquired, ingressLeaseErr := h.concurrencyHelper.AcquireOpenAIWSIngressLease(ctx, apiKey.ID, maxIngressConnections)
	if ingressLeaseErr != nil {
		reqLog.Error("openai.websocket_ingress_lease_acquire_failed", zap.Error(ingressLeaseErr))
		h.errorResponse(c, http.StatusServiceUnavailable, "service_unavailable", "WebSocket ingress capacity is temporarily unavailable")
		return
	}
	if !ingressLeaseAcquired {
		reqLog.Info("openai.websocket_ingress_capacity_rejected", zap.Int("max_ingress_connections_per_api_key", maxIngressConnections))
		c.Header("Retry-After", "5")
		h.errorResponse(c, http.StatusTooManyRequests, "rate_limit_error", "Too many open WebSocket connections, please retry later")
		return
	}
	if ingressLease != nil {
		defer ingressLease.Release()
		ctx = ingressLease.Context()
		c.Request = c.Request.WithContext(ctx)
	}

	wsConn, err := coderws.Accept(c.Writer, c.Request, &coderws.AcceptOptions{
		CompressionMode: coderws.CompressionContextTakeover,
	})
	if err != nil {
		reqLog.Warn("openai.websocket_accept_failed",
			zap.Error(err),
			zap.String("client_ip", clientIP),
			zap.String("request_user_agent", userAgent),
			zap.String("upgrade_header", strings.TrimSpace(c.GetHeader("Upgrade"))),
			zap.String("connection_header", strings.TrimSpace(c.GetHeader("Connection"))),
			zap.String("sec_websocket_version", strings.TrimSpace(c.GetHeader("Sec-WebSocket-Version"))),
			zap.Bool("has_sec_websocket_key", strings.TrimSpace(c.GetHeader("Sec-WebSocket-Key")) != ""),
		)
		return
	}
	defer func() {
		_ = wsConn.CloseNow()
	}()
	wsConn.SetReadLimit(service.ResolveOpenAIWSClientReadLimitBytes(h.cfg))

	ctx = bindOpenAIWSQueueNotifier(ctx, wsConn)
	c.Request = c.Request.WithContext(ctx)
	firstMessageTimeout := service.ResolveOpenAIWSClientFirstMessageTimeout(h.cfg)
	msgType, firstMessage, err := service.ReadOpenAIWSClientMessage(
		ctx,
		wsConn,
		firstMessageTimeout,
		coderws.StatusPolicyViolation,
		"missing first response.create message",
	)
	if err != nil {
		if errors.Is(context.Cause(ctx), service.ErrOpenAIWSIngressLeaseLost) {
			reqLog.Warn("openai.websocket_ingress_lease_lost_before_first_message", zap.Error(err))
			closeOpenAIClientWS(wsConn, coderws.StatusTryAgainLater, "websocket ingress capacity lease lost; please reconnect")
			return
		}
		closeStatus, closeReason := summarizeWSCloseErrorForLog(err)
		reqLog.Warn("openai.websocket_read_first_message_failed",
			zap.Error(err),
			zap.String("client_ip", clientIP),
			zap.String("close_status", closeStatus),
			zap.String("close_reason", closeReason),
			zap.Duration("read_timeout", firstMessageTimeout),
		)
		closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, "missing first response.create message")
		return
	}
	firstTurnStartedAt := time.Now()
	if msgType != coderws.MessageText && msgType != coderws.MessageBinary {
		closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, "unsupported websocket message type")
		return
	}
	if err := service.ValidateOpenAIWSClientJSONPayload(ctx, firstMessage); err != nil {
		closeOpenAIClientWSForError(wsConn, err, coderws.StatusPolicyViolation, "invalid JSON payload")
		return
	}
	reqModel := strings.TrimSpace(gjson.GetBytes(firstMessage, "model").String())
	if reqModel == "" {
		closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, "model is required in first response.create payload")
		return
	}
	if blocked := blockedAPIKeyModelCandidate(apiKey, apiKeyWSModelCandidates(reqModel, firstMessage)); blocked != "" {
		service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
		middleware2.MarkIngressRejected(c, middleware2.IngressRejectModelNotAllowed)
		closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, fmt.Sprintf("Model %q is not available for this API key", blocked))
		return
	}
	// 分组级模型白名单：首帧校验客户端模型，不通过则关闭连接并标记运维原因。
	// 必须在合成路由解析和上游模型映射之前执行。
	// 与 HTTP 准入一致：大小写变体和嵌套模型同样参与候选检查，
	// 全部候选值逐一校验，任一未命中即拒绝。
	firstModelCandidates := requestmodel.FromBodyCandidates("", "application/json", firstMessage)
	if blocked := blockedModelAllowlistCandidate(apiKey.Group, firstModelCandidates); blocked != "" {
		service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
		middleware2.MarkIngressRejected(c, middleware2.IngressRejectModelNotAllowed)
		closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, fmt.Sprintf("Model %q is not available for this group", blocked))
		return
	}
	// 帧内重复字段（model、service_tier、reasoning.effort 等，含大小写变体与
	// 嵌套对象）会让计费/策略读到的首个值与上游实际绑定的值分叉；取值相同也不
	// 放行，因为网关的 sjson 改写只动首个（GHSA-p3r4-jcm3-2hph）。与 HTTP 入口
	// （RejectConflictingRequestFields）同一规则，对所有分组生效。放在白名单
	// 之后，白名单的拒绝原因保持不变。
	if field, conflict := requestmodel.ConflictingField("application/json", firstMessage); conflict {
		middleware2.MarkIngressRejected(c, middleware2.IngressRejectConflictingRequestFields)
		closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, fmt.Sprintf("response.create payload declares field %.64q more than once", field))
		return
	}
	// Keep the client model in the frame for admission, response identity and usage.
	// Apply the resolved upstream model through MapRequestModel on every turn.
	wsRouteModel := reqModel
	if apiKey.Group != nil && apiKey.Group.Platform == service.PlatformComposite {
		decision, resolveErr := h.compositeResolver.Resolve(c.Request.Context(), apiKey.Group.ID, reqModel, service.CompositeRouteEndpointResponses)
		if resolveErr != nil {
			reqLog.Error("openai.websocket_composite_route_failed", zap.Error(resolveErr))
			closeOpenAIClientWS(wsConn, coderws.StatusInternalError, "Failed to resolve composite model route")
			return
		}
		if decision.OAuthAmbiguous() {
			service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
			closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, decision.AmbiguousMessage())
			return
		}
		if decision.Matched {
			c.Request = c.Request.WithContext(service.WithCompositeRouteDecision(c.Request.Context(), decision))
			wsRouteModel = decision.UpstreamModel
		}
	}
	ctx = c.Request.Context()
	if apiKey.Group != nil && apiKey.Group.Platform == service.PlatformComposite {
		platform, ok := service.ResolvedTargetPlatformFromContext(ctx)
		if !ok || !isResponsesWebSocketCompositePlatform(platform) {
			closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, "Responses WebSocket API only supports OpenAI-compatible models for composite groups")
			return
		}
	}
	previousResponseID := strings.TrimSpace(gjson.GetBytes(firstMessage, "previous_response_id").String())
	previousResponseIDKind := service.ClassifyOpenAIPreviousResponseIDKind(previousResponseID)
	if previousResponseID != "" && previousResponseIDKind == service.OpenAIPreviousResponseIDKindMessageID {
		closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, "previous_response_id must be a response.id (resp_*), not a message id")
		return
	}
	firstMessageToolCoverage := service.AnalyzeToolCallOutputContextCoverageBytes(firstMessage)
	previousResponseCanMove := !firstMessageToolCoverage.HasFunctionCallOutput || firstMessageToolCoverage.ContextCoversAllCallIDs
	reqLog = reqLog.With(
		zap.Bool("ws_ingress", true),
		zap.String("session_initial_model", reqModel),
		zap.Bool("has_previous_response_id", previousResponseID != ""),
		zap.String("previous_response_id_kind", previousResponseIDKind),
	)
	setOpsRequestContext(c, reqModel, true)
	setOpsEndpointContext(c, "", int16(service.RequestTypeWSV2))

	if decision := h.checkSecurityAuditStage(c, reqLog, apiKey, subject, service.ContentModerationProtocolOpenAIResponses, reqModel, firstMessage, "first_turn"); decision != nil && !decision.AllowNextStage {
		writeSecurityAuditWSError(ctx, wsConn, decision)
		closeOpenAIClientWS(wsConn, securityAuditWSCloseStatus(decision), securityAuditWSCloseReason(decision))
		return
	}

	firstMessage, imageBlocked, policyErr := service.ApplyOpenAIImageGenerationPolicyToBody("/v1/responses", reqModel, firstMessage, apiKey.Group)
	if policyErr != nil {
		closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, "invalid websocket request payload")
		return
	}
	if imageBlocked {
		closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, service.ImageGenerationPermissionMessage())
		return
	}
	imageIntent := service.IsExplicitImageGenerationIntent("/v1/responses", reqModel, firstMessage)

	// The first response.create frame is available here, so explicit IDs are
	// checked directly and body-derived sessions use the coarse scope gate.
	if cyberBlockKey := h.findBlockedCyberSessionForAPIKey(c, apiKey, firstMessage); cyberBlockKey != "" {
		writeCyberSessionBlockedWSError(c.Request.Context(), wsConn)
		closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, "session blocked by cyber-security policy")
		h.enqueueCyberSessionBlockedOpsEntry(c, apiKey, reqModel, cyberBlockKey)
		return
	}
	var cyberBlockedThisConn atomic.Bool
	cyberBlockPendingAfterFailover := false
	var cyberTurnBodiesMu sync.Mutex
	cyberTurnBodies := map[int][]byte{1: append([]byte(nil), firstMessage...)}
	setCyberTurnBody := func(turn int, payload []byte) {
		cyberTurnBodiesMu.Lock()
		cyberTurnBodies[turn] = append([]byte(nil), payload...)
		cyberTurnBodiesMu.Unlock()
	}
	takeCyberTurnBody := func(turn int) []byte {
		cyberTurnBodiesMu.Lock()
		body := cyberTurnBodies[turn]
		delete(cyberTurnBodies, turn)
		cyberTurnBodiesMu.Unlock()
		return body
	}

	// 解析渠道级模型映射
	channelMappingWS, _ := h.gatewayService.ResolveChannelMappingAndRestrict(ctx, apiKey.GroupID, wsRouteModel)
	wsForwardModel := openAIChannelForwardModel(channelMappingWS, wsRouteModel)

	var pendingImageCooldown pendingOpenAIImageCooldownState
	defer pendingImageCooldown.discard()
	resolvePendingBeforeUpstreamAttempt := func(err error) {
		if openAIWSClientCanceledRequest(ctx, err) {
			pendingImageCooldown.discardAttempt(err)
			return
		}
		pendingImageCooldown.finalizeBeforeUpstreamAttempt(ctx)
	}
	// One stable execution parent spans replay attempts; individual Key leases
	// cancel it only on loss, never when a completed turn releases normally.
	generationExecutionCtx, cancelGenerationExecution := context.WithCancelCause(ctx)
	defer cancelGenerationExecution(nil)
	ctx = generationExecutionCtx
	ctx, releaseSIWCProxyLifecycle := service.WithSIWCWebSocketProxyLifecycle(ctx)
	defer releaseSIWCProxyLifecycle()
	c.Request = c.Request.WithContext(ctx)
	generationAdmission := newOpenAIWSGenerationAdmission(apiKey)
	generationLookupKey := &service.APIKey{ID: apiKey.ID, Key: apiKey.Key}
	var generationKeyLookup openAIWSTurnAPIKeyLookup
	if h.apiKeyService != nil {
		generationKeyLookup = h.apiKeyService
	}
	var turnSlots openAIWSTurnSlots
	releaseAccountSlot := turnSlots.releaseAccount
	releaseTurnSlots := turnSlots.release
	// 必须尽早注册，确保任何 early return 都能释放已获取的并发槽位。
	defer releaseTurnSlots()
	ensureUserSlotHeld := func() bool {
		if turnSlots.hasUser() {
			return true
		}
		_, userReleaseFunc, err := h.acquireOpenAIWSGenerationSlot(ctx, wsConn, subject.UserID, subject.Concurrency, generationAdmission.current(), cancelGenerationExecution)
		if err != nil {
			resolvePendingBeforeUpstreamAttempt(err)
			reqLog.Warn("openai.websocket_user_slot_acquire_failed", zap.Error(err))
			if code := keyAdmissionErrorCode(err); code != "" {
				_, _, _, message := concurrencyErrorResponse(err, "key")
				writeOpenAIWSResponsesCompletedError(ctx, wsConn, c, reqModel, code, message)
			}
			closeOpenAIClientWSForError(wsConn, openAIWSKeyAdmissionCloseError(err), coderws.StatusInternalError, "failed to acquire user concurrency slot")
			return false
		}
		turnSlots.setUser(wrapReleaseOnDone(ctx, userReleaseFunc))
		return true
	}
	if !ensureUserSlotHeld() {
		return
	}
	subscription, _ := middleware2.GetSubscriptionFromContext(c)
	requestPlatform := openAICompatibleRequestPlatform(ctx, apiKey)
	requiredTransport := service.OpenAIUpstreamTransportResponsesWebsocketV2Ingress
	if requestPlatform == service.PlatformGrok {
		requiredTransport = service.OpenAIUpstreamTransportHTTPSSE
	}
	if err := h.billingCacheService.CheckBillingEligibility(ctx, apiKey.User, apiKey, apiKey.Group, subscription, service.QuotaPlatform(c.Request.Context(), apiKey)); err != nil {
		reqLog.Info("openai.websocket_billing_eligibility_check_failed", zap.Error(err))
		if !tryAdvanceAPIKeyToNextBillingGroupAfterValidationFailure(c, &apiKey, &subscription, err, false, false, func(nextKey *service.APIKey, nextSub *service.UserSubscription) error {
			if imageIntent && !service.GroupAllowsImageGeneration(nextKey.Group) {
				return service.ErrGroupImageNotSupported
			}
			if blockedModelAllowlistCandidate(nextKey.Group, requestmodel.FromBodyCandidates("", "application/json", firstMessage)) != "" {
				return service.ErrGroupModelNotSupported
			}
			validationCtx := c.Request.Context()
			if nextKey.Group != nil && nextKey.Group.Platform == service.PlatformComposite {
				decision, resolveErr := h.compositeResolver.Resolve(validationCtx, nextKey.Group.ID, reqModel, service.CompositeRouteEndpointResponses)
				if resolveErr != nil {
					return resolveErr
				}
				if decision.Matched {
					validationCtx = service.WithCompositeRouteDecision(validationCtx, decision)
				}
			}
			return h.billingCacheService.CheckBillingEligibility(validationCtx, nextKey.User, nextKey, nextKey.Group, nextSub, service.QuotaPlatform(validationCtx, nextKey))
		}) {
			if _, message, _, ok := multiGroupRouteUnavailableDetails(c); ok {
				writeOpenAIWSResponsesCompletedError(ctx, wsConn, c, reqModel, "multi_group_route_unavailable", message)
				closeOpenAIClientWS(wsConn, coderws.StatusTryAgainLater, message)
				return
			}
			closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, "billing check failed")
			return
		}
		wsRouteModel = reqModel
		if apiKey.Group != nil && apiKey.Group.Platform == service.PlatformComposite {
			decision, resolveErr := h.compositeResolver.Resolve(c.Request.Context(), apiKey.Group.ID, reqModel, service.CompositeRouteEndpointResponses)
			if resolveErr != nil {
				closeOpenAIClientWS(wsConn, coderws.StatusInternalError, "Failed to resolve composite model route")
				return
			}
			if decision.Matched {
				c.Request = c.Request.WithContext(service.WithCompositeRouteDecision(c.Request.Context(), decision))
				wsRouteModel = decision.UpstreamModel
			}
		}
		ctx = c.Request.Context()
		channelMappingWS, _ = h.gatewayService.ResolveChannelMappingAndRestrict(ctx, apiKey.GroupID, wsRouteModel)
		wsForwardModel = openAIChannelForwardModel(channelMappingWS, wsRouteModel)
		requestPlatform = openAICompatibleRequestPlatform(ctx, apiKey)
		requiredTransport = service.OpenAIUpstreamTransportResponsesWebsocketV2Ingress
		if requestPlatform == service.PlatformGrok {
			requiredTransport = service.OpenAIUpstreamTransportHTTPSSE
		}
	}
	lastFullBillingEligibilityCheck := time.Now()

	// 余额模式在途预留（会话级）：按首帧估算一次，会话期间续期；每轮计费任务接管引用，
	// 会话结束且所有轮次扣减落地后释放。
	inflightCtx, inflightDone, inflightErr := reserveInflightBalanceCtx(ctx, h.billingCacheService, h.gatewayService, apiKey, subscription, tokenInflightEstimate(reqModel, firstMessage))
	if inflightErr != nil {
		reqLog.Info("openai.websocket_inflight_reservation_rejected", zap.Error(inflightErr))
		closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, "billing check failed")
		return
	}
	defer inflightDone()
	ctx = inflightCtx
	c.Request = c.Request.WithContext(ctx)

	// A WebSocket may outlive a key's remaining spending window. Recheck
	// after acquiring turn slots, including the first account-selection wait.
	// Restrict this extra check to the opt-in mode so standard-mode RPM checks
	// are not charged a second time for the same request.
	checkSimpleModeTurnBilling := func() error {
		if h.cfg == nil || h.cfg.RunMode != config.RunModeSimple || !h.cfg.SimpleModeKeyRateLimitEnabled {
			return nil
		}
		if err := h.billingCacheService.CheckBillingEligibility(ctx, apiKey.User, apiKey, apiKey.Group, subscription, service.QuotaPlatform(ctx, apiKey)); err != nil {
			return service.NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, "billing check failed", err)
		}
		return nil
	}

	sessionHash := h.gatewayService.GenerateSessionHashWithFallback(
		c,
		firstMessage,
		openAIWSIngressFallbackSessionSeed(subject.UserID, apiKey.ID, apiKey.GroupID),
	)
	ctx = service.WithOpenAIGuardianParentAffinity(ctx, c, firstMessage, reqModel)
	requiredCapability := service.OpenAIEndpointCapabilityResponsesWebSocket
	if requestPlatform == service.PlatformGrok {
		requiredCapability = service.OpenAIEndpointCapabilityChatCompletions
	}
	maxAccountSwitches := h.maxAccountSwitches
	if maxAccountSwitches <= 0 {
		maxAccountSwitches = 10
	}
	failedAccountIDs := make(map[int64]struct{})
	sameAccountRetryCount := make(map[int64]int)
	switchCount := 0
	profitVetoCount := 0
	var lastFailoverErr *service.UpstreamFailoverError
	var oauth429FailoverState service.OpenAIOAuth429FailoverState
	wsQuotaBalanceEventWritten := atomic.Bool{}
	wsBillingGroupGeneration := atomic.Int64{}
	var wsQuotaBalanceMu sync.Mutex
	wsLastQuotaBalancePayload := ""
	writeWSQuotaBalanceEventLocked := func(writeCtx context.Context, eventAPIKey *service.APIKey, eventSubscription *service.UserSubscription) (bool, error) {
		if !openAIIDEExtensionEventsAllowed(writeCtx) {
			return false, nil
		}
		payload, ok := buildOpenAIQuotaBalancePayload(eventAPIKey, eventSubscription, h.openAIQuotaBalanceUsageStatsProvider())
		if !ok {
			return false, nil
		}
		payloadJSON, err := json.Marshal(payload)
		if err != nil {
			return false, err
		}
		payloadKey := string(payloadJSON)
		if payloadKey == wsLastQuotaBalancePayload {
			wsQuotaBalanceEventWritten.Store(true)
			return false, nil
		}
		if err := writeOpenAIWSQuotaBalancePayloadEvent(writeCtx, wsConn, payload); err != nil {
			return false, err
		}
		wsLastQuotaBalancePayload = payloadKey
		wsQuotaBalanceEventWritten.Store(true)
		return true, nil
	}
	// First-turn admission is handled here, not by BeforeRequest (which is
	// called for subsequent turns). Initialize once, outside account retries,
	// so an adapter-owned first-turn failure retains its Ops snapshot.
	service.BeginOpsStreamTurn(c, 1)
	wsTerminalEventWritten := atomic.Bool{}
	writeWSTerminalError := func(code, message string) {
		if !wsTerminalEventWritten.CompareAndSwap(false, true) {
			return
		}
		writeOpenAIWSResponsesCompletedError(ctx, wsConn, c, reqModel, code, message)
	}
	closeWSUpstreamError := func(err error, status coderws.StatusCode, reason string) {
		if service.OpenAIWSTerminationHandled(err) {
			return
		}
		upstreamFailure := service.RecordOpenAIWSFinalUpstreamError(c, err)
		code, message := service.OpenAIWSClientUpstreamError(err)
		if upstreamFailure && code == "" && message == "" {
			code, message = "upstream_websocket_error", "upstream websocket request failed"
		}
		if code != "" || message != "" {
			if code == "" {
				code = "upstream_error"
			}
			if message != "" {
				reason = message
			}
			writeWSTerminalError(code, reason)
		}
		closeOpenAIClientWS(wsConn, status, reason)
	}
	var writeWSFailoverTerminal func(*service.UpstreamFailoverError)
	writeWSMultiGroupTerminal := func() bool {
		if writeBillingGroupValidationFailure(c, func(_ int, code, message, _ string, _ gin.H) {
			writeWSTerminalError(code, message)
			closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, message)
		}) {
			return true
		}
		if failure := billingGroupRetainedUpstreamFailure(c); failure != nil {
			writeWSFailoverTerminal(failure)
			closeOpenAIWSFailoverExhausted(c, wsConn, failure)
			return true
		}
		_, message, _, ok := multiGroupRouteUnavailableDetails(c)
		if !ok {
			return false
		}
		writeWSTerminalError("multi_group_route_unavailable", message)
		closeOpenAIClientWS(wsConn, coderws.StatusTryAgainLater, message)
		return true
	}
	logWSFailoverTerminal := func(failoverErr *service.UpstreamFailoverError) {
		if failoverErr == nil {
			reqLog.Warn("openai.websocket_failover_terminal", openAIWSRawErrorLogFields(errors.New("upstream websocket proxy failed"))...)
			return
		}
		terminalFields := []zap.Field{
			zap.Int("upstream_status", failoverErr.StatusCode),
			zap.String("failover_phase", failoverErr.Phase),
		}
		terminalFields = append(terminalFields, openAIWSRawErrorLogFields(failoverErr)...)
		reqLog.Warn("openai.websocket_failover_terminal", terminalFields...)
	}
	writeWSFailoverTerminal = func(failoverErr *service.UpstreamFailoverError) {
		logWSFailoverTerminal(failoverErr)
		if failoverErr == nil {
			writeWSTerminalError("upstream_error", "Upstream websocket proxy failed")
			return
		}
		if failoverErr.IsCredentialFailure() {
			_, message := credentialFailoverClientResponse(failoverErr)
			writeWSTerminalError("upstream_error", message)
			return
		}
		_, errType, message := h.mapUpstreamError(failoverErr.StatusCode)
		code := mapResponsesErrorCode(errType)
		bodyCode, bodyMessage := service.OpenAIWSClientUpstreamError(failoverErr)
		if bodyCode != "" {
			code = bodyCode
		}
		if bodyMessage != "" {
			message = bodyMessage
		}
		service.RecordOpenAIWSFinalUpstreamError(c, failoverErr)
		writeWSTerminalError(code, message)
	}
	// 保持不可变的客户端 canonical payload；首轮及后续轮次的渠道模型映射统一由 passthrough adapter 的 MapRequestModel 执行。
	wsFirstMessage := firstMessage
	currentWSFirstMessage := wsFirstMessage
	wsAttemptMessage := append([]byte(nil), firstMessage...)
	wsPricingCtx, _ := h.gatewayService.WithOpenAIRequestPricingContext(ctx, apiKey.GroupID)
	ctx = wsPricingCtx
	refreshWSBillingGroupState := func(replayPayload []byte, replayModel string) bool {
		clientPayload := firstMessage
		if len(replayPayload) > 0 {
			clientPayload = replayPayload
		}
		if blockedModelAllowlistCandidate(apiKey.Group, requestmodel.FromBodyCandidates("", "application/json", clientPayload)) != "" {
			return false
		}
		reqModel = replayModel
		wsRouteModel = reqModel
		if apiKey.Group != nil && apiKey.Group.Platform == service.PlatformComposite {
			decision, resolveErr := h.compositeResolver.Resolve(c.Request.Context(), apiKey.Group.ID, reqModel, service.CompositeRouteEndpointResponses)
			if resolveErr != nil {
				return false
			}
			if decision.Matched {
				c.Request = c.Request.WithContext(service.WithCompositeRouteDecision(c.Request.Context(), decision))
				wsRouteModel = decision.UpstreamModel
			}
		}
		ctx = c.Request.Context()
		wsPricingCtx, _ := h.gatewayService.WithOpenAIRequestPricingContext(ctx, apiKey.GroupID)
		ctx = wsPricingCtx
		requestPlatform = openAICompatibleRequestPlatform(ctx, apiKey)
		requiredTransport = service.OpenAIUpstreamTransportResponsesWebsocketV2Ingress
		requiredCapability = service.OpenAIEndpointCapabilityResponsesWebSocket
		if requestPlatform == service.PlatformGrok {
			requiredTransport = service.OpenAIUpstreamTransportHTTPSSE
			requiredCapability = service.OpenAIEndpointCapabilityChatCompletions
		}
		channelMappingWS, _ = h.gatewayService.ResolveChannelMappingAndRestrict(ctx, apiKey.GroupID, wsRouteModel)
		wsForwardModel = openAIChannelForwardModel(channelMappingWS, wsRouteModel)
		wsFirstMessage = firstMessage
		if len(replayPayload) > 0 {
			currentWSFirstMessage = replayPayload
		} else {
			currentWSFirstMessage = wsFirstMessage
		}
		reqLog = requestLogger(c, "handler.openai_gateway.responses_ws", zap.Int64("user_id", subject.UserID), zap.Int64("api_key_id", apiKey.ID), zap.Any("group_id", apiKey.GroupID), zap.Bool("openai_ws_mode", true), zap.Bool("ws_ingress", true), zap.String("model", reqModel), zap.Bool("has_previous_response_id", previousResponseID != ""), zap.String("previous_response_id_kind", previousResponseIDKind))
		return true
	}
	advanceBillingGroupForWS := func(replayPayload []byte, replayModel string, allowAfterAccountFailures bool, failure error) bool {
		clientPayload := wsAttemptMessage
		if len(replayPayload) > 0 {
			clientPayload = replayPayload
		}
		requestModel := strings.TrimSpace(replayModel)
		if requestModel == "" {
			requestModel = strings.TrimSpace(gjson.GetBytes(clientPayload, "model").String())
		}
		if requestModel == "" {
			requestModel = reqModel
		}
		if strings.TrimSpace(gjson.GetBytes(clientPayload, "model").String()) == "" {
			clientPayload = service.ReplaceModelInBody(clientPayload, requestModel)
		}
		toolCoverage := service.AnalyzeToolCallOutputContextCoverageBytes(clientPayload)
		if strings.TrimSpace(gjson.GetBytes(clientPayload, "previous_response_id").String()) != "" &&
			toolCoverage.HasFunctionCallOutput && !toolCoverage.ContextCoversAllCallIDs {
			return false
		}
		if blockedAPIKeyModelCandidate(apiKey, apiKeyWSModelCandidates(requestModel, clientPayload)) != "" {
			return false
		}
		wsQuotaBalanceMu.Lock()
		defer wsQuotaBalanceMu.Unlock()
		if len(failedAccountIDs) != 0 && !allowAfterAccountFailures {
			return false
		}
		previousGroupID, previousGroupOK := openAIWSBillingGroupID(apiKey)
		if !tryAdvanceAPIKeyToNextBillingGroupValidated(c, &apiKey, &subscription, failure, false, false, func(nextKey *service.APIKey, nextSub *service.UserSubscription) error {
			if imageIntent && !service.GroupAllowsImageGeneration(nextKey.Group) {
				return service.ErrGroupImageNotSupported
			}
			if h.cfg == nil || h.cfg.RunMode != config.RunModeSimple {
				if nextKey.Group != nil && nextKey.Group.IsSubscriptionType() && openAIWSBillingQuotaExhausted(nextKey, nextSub) {
					return service.ErrDailyLimitExceeded
				}
				if nextKey.Group != nil && !nextKey.Group.IsSubscriptionType() && openAIWSBillingQuotaExhausted(nextKey, nextSub) {
					return service.ErrInsufficientBalance
				}
			}
			if blockedModelAllowlistCandidate(nextKey.Group, requestmodel.FromBodyCandidates("", "application/json", clientPayload)) != "" {
				return service.ErrGroupModelNotSupported
			}
			validationCtx := c.Request.Context()
			if nextKey.Group != nil && nextKey.Group.Platform == service.PlatformComposite {
				decision, resolveErr := h.compositeResolver.Resolve(validationCtx, nextKey.Group.ID, requestModel, service.CompositeRouteEndpointResponses)
				if resolveErr != nil {
					return resolveErr
				}
				if decision.Matched {
					validationCtx = service.WithCompositeRouteDecision(validationCtx, decision)
				}
			}
			return h.billingCacheService.CheckBillingEligibility(validationCtx, nextKey.User, nextKey, nextKey.Group, nextSub, service.QuotaPlatform(validationCtx, nextKey))
		}) {
			return false
		}
		nextGroupID, nextGroupOK := openAIWSBillingGroupID(apiKey)
		if previousGroupOK != nextGroupOK || previousGroupID != nextGroupID {
			wsBillingGroupGeneration.Add(1)
			wsQuotaBalanceEventWritten.Store(false)
		}
		if !refreshWSBillingGroupState(clientPayload, requestModel) {
			return false
		}
		lastFullBillingEligibilityCheck = time.Now()
		if allowAfterAccountFailures {
			failedAccountIDs = make(map[int64]struct{})
			sameAccountRetryCount = make(map[int64]int)
			lastFailoverErr = nil
			switchCount = 0
			oauth429FailoverState = service.OpenAIOAuth429FailoverState{}
		}
		reqLog.Info("openai.websocket_billing_group_advanced")
		return true
	}
	waitForWSSameAccountRetry := func(account *service.Account, failoverErr *service.UpstreamFailoverError) bool {
		if account == nil || failoverErr == nil {
			return false
		}
		retryLimit := effectiveSameAccountRetryLimit(failoverErr, account)
		if !sameAccountRetryAllowed(failoverErr, sameAccountRetryCount[account.ID], retryLimit) {
			return false
		}
		sameAccountRetryCount[account.ID]++
		retryDelay := sameAccountRetryDelayFor(failoverErr, sameAccountRetryCount[account.ID])
		retryFields := []zap.Field{
			zap.Int64("account_id", account.ID),
			zap.Int("upstream_status", failoverErr.StatusCode),
			zap.String("phase", failoverErr.Phase),
			zap.Int("retry_count", sameAccountRetryCount[account.ID]),
			zap.Int("retry_limit", retryLimit),
			zap.Duration("retry_delay", retryDelay),
			zap.Time("retry_deadline", failoverErr.SameAccountRetryDeadline),
		}
		retryFields = append(retryFields, openAIWSRawErrorLogFields(failoverErr)...)
		reqLog.Warn("openai.websocket_same_account_retry", retryFields...)
		select {
		case <-ctx.Done():
			return false
		case <-time.After(retryDelay):
			return true
		}
	}
	handleWSFailover := func(account *service.Account, failoverErr *service.UpstreamFailoverError) bool {
		if account == nil || failoverErr == nil {
			return false
		}
		if ctx.Err() != nil {
			pendingImageCooldown.discard()
			failoverErr.DiscardPendingOpenAIImageCooldown()
			return false
		}
		pendingImageCooldown.observe(ctx, account.ID, failoverErr)
		if failoverErr.ShouldReportAccountScheduleFailure() {
			h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIForwardSchedulingModel(account, wsForwardModel, nil), false, nil, failoverErr)
		}
		releaseTurnSlots()
		if !failoverErr.ShouldRetryNextAccount() {
			pendingImageCooldown.finalize(ctx)
			writeWSFailoverTerminal(failoverErr)
			closeOpenAIWSFailoverExhausted(c, wsConn, failoverErr)
			return false
		}
		pendingImageCooldown.finalize(ctx)
		h.gatewayService.RecordOpenAIAccountSwitch()
		failedAccountIDs[account.ID] = struct{}{}
		lastFailoverErr = failoverErr
		if switchCount >= maxAccountSwitches {
			recordCurrentBillingGroupAccountFailure(c, failoverErr, false, false)
			if advanceBillingGroupForWS(nil, "", true, failoverErr) {
				return ensureUserSlotHeld()
			}
			if writeWSMultiGroupTerminal() {
				return false
			}
			writeWSFailoverTerminal(failoverErr)
			closeOpenAIWSFailoverExhausted(c, wsConn, failoverErr)
			return false
		}
		switchCount++
		if h.gatewayService.ShouldStopOpenAIOAuth429Failover(account, failoverErr.StatusCode, switchCount, &oauth429FailoverState) {
			recordCurrentBillingGroupAccountFailure(c, failoverErr, false, false)
			if advanceBillingGroupForWS(nil, "", true, failoverErr) {
				return ensureUserSlotHeld()
			}
			if writeWSMultiGroupTerminal() {
				return false
			}
			writeWSFailoverTerminal(failoverErr)
			closeOpenAIWSFailoverExhausted(c, wsConn, failoverErr)
			return false
		}
		switchFields := []zap.Field{
			zap.Int64("account_id", account.ID),
			zap.Int("upstream_status", failoverErr.StatusCode),
			zap.String("phase", failoverErr.Phase),
			zap.Int("switch_count", switchCount),
			zap.Int("max_switches", maxAccountSwitches),
		}
		switchFields = append(switchFields, openAIWSRawErrorLogFields(failoverErr)...)
		reqLog.Warn("openai.websocket_upstream_failover_switching", switchFields...)
		return ensureUserSlotHeld()
	}

accountSelectionLoop:
	for {
		if ctx.Err() != nil {
			return
		}
		reqLog.Debug("openai.websocket_account_selecting", zap.Int("excluded_account_count", len(failedAccountIDs)))
		selection, scheduleDecision, err := h.gatewayService.SelectAccountWithSchedulerForCapability(
			ctx,
			apiKey.GroupID,
			previousResponseID,
			sessionHash,
			wsForwardModel,
			failedAccountIDs,
			requiredTransport,
			requiredCapability,
			false,
			previousResponseCanMove,
			!imageIntent,
			requestPlatform,
		)
		if err != nil {
			resolvePendingBeforeUpstreamAttempt(err)
			logOpenAIAccountSelectFailure(c, reqLog, "openai.websocket_account_select_failed", scheduleDecision, openAICompatibleSelectionErrorForLog(err, requestPlatform), len(failedAccountIDs))
			if service.IsKiroAccountQueueLimitError(err) {
				writeWSTerminalError("rate_limit_error", service.KiroAccountQueueTooLongClientMessage)
				closeOpenAIClientWS(wsConn, coderws.StatusTryAgainLater, service.KiroAccountQueueTooLongClientMessage)
				return
			}
			recordCurrentBillingGroupAccountFailure(c, err, false, false)
			if advanceBillingGroupForWS(nil, "", len(failedAccountIDs) > 0, billingGroupSelectionFailoverCause(err, lastFailoverErr)) {
				continue
			}
			if writeWSMultiGroupTerminal() {
				return
			}
			if closeReason := openAIEndpointCapabilityCloseReason(err, requiredCapability, reqModel); closeReason != "" {
				writeWSTerminalError("unsupported_model", closeReason)
				closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, closeReason)
				return
			}
			if len(failedAccountIDs) > 0 && lastFailoverErr != nil && isBillingGroupAccountExhaustion(err) {
				writeWSFailoverTerminal(lastFailoverErr)
				closeOpenAIWSFailoverExhausted(c, wsConn, lastFailoverErr)
				return
			}
			writeWSTerminalError("no_available_account", "no available account")
			closeOpenAIClientWS(wsConn, coderws.StatusTryAgainLater, "no available account")
			return
		}
		if selection == nil || selection.Account == nil {
			resolvePendingBeforeUpstreamAttempt(nil)
			logOpenAIAccountSelectFailure(c, reqLog, "openai.websocket_account_select_failed", scheduleDecision, service.ErrNoAvailableAccounts, len(failedAccountIDs))
			recordCurrentBillingGroupAccountFailure(c, service.ErrNoAvailableAccounts, false, false)
			if advanceBillingGroupForWS(nil, "", len(failedAccountIDs) > 0, billingGroupSelectionFailoverCause(service.ErrNoAvailableAccounts, lastFailoverErr)) {
				continue
			}
			if writeWSMultiGroupTerminal() {
				return
			}
			if len(failedAccountIDs) > 0 && lastFailoverErr != nil {
				writeWSFailoverTerminal(lastFailoverErr)
				closeOpenAIWSFailoverExhausted(c, wsConn, lastFailoverErr)
				return
			}
			writeWSTerminalError("no_available_account", "no available account")
			closeOpenAIClientWS(wsConn, coderws.StatusTryAgainLater, "no available account")
			return
		}

		if !admitOpenAISiwcCandidate(c, selection, service.OpenAISiwcWebSocketRequest, firstMessage, failedAccountIDs) {
			continue
		}
		account := selection.Account
		accountMaxConcurrency := account.Concurrency
		if selection.WaitPlan != nil && selection.WaitPlan.MaxConcurrency > 0 {
			accountMaxConcurrency = selection.WaitPlan.MaxConcurrency
		}
		accountMaxWaiting := service.CalculateMaxWait(accountMaxConcurrency)
		accountWaitTimeout := maxConcurrencyWait
		if selection.WaitPlan != nil {
			if selection.WaitPlan.MaxWaiting > 0 {
				accountMaxWaiting = selection.WaitPlan.MaxWaiting
			}
			if selection.WaitPlan.Timeout > 0 {
				accountWaitTimeout = selection.WaitPlan.Timeout
			}
		}
		waitScope := accountWaitPlanSlotType(selection.WaitPlan)
		turnWaitPlan := &service.AccountWaitPlan{
			AccountID:        account.ID,
			MaxConcurrency:   accountMaxConcurrency,
			MaxWaiting:       accountMaxWaiting,
			Timeout:          accountWaitTimeout,
			Scope:            waitScope,
			AcquireProxySlot: selection.AcquireProxySlot,
		}
		if selection.WaitPlan != nil {
			*turnWaitPlan = *selection.WaitPlan
			if turnWaitPlan.AcquireProxySlot == nil {
				turnWaitPlan.AcquireProxySlot = selection.AcquireProxySlot
			}
		}
		turnWaitPlan = h.gatewayService.PrepareAccountWaitPlan(turnWaitPlan)
		if turnWaitPlan.AcquireProxySlot != nil {
			turnWaitPlan.Scope = "proxy_ip"
			waitScope = "proxy_ip"
		}
		waitSubject := "账号"
		if waitScope == "proxy_ip" {
			waitSubject = "代理 IP"
		}
		// 终检、准入后绑定与后续 turn 级复核都使用选号结果携带的门（composite
		// 等跨分组调度的门只存在于调度栈局部 ctx）；准入成功后并入连接 ctx。
		admissionCtx := service.ContextWithSelectionProfitGate(ctx, selection)
		accountReleaseFunc := selection.ReleaseFunc
		if !selection.Acquired {
			if selection.WaitPlan == nil {
				resolvePendingBeforeUpstreamAttempt(nil)
				recordCurrentBillingGroupAccountFailure(c, service.ErrNoAvailableAccounts, false, false)
				if advanceBillingGroupForWS(nil, "", false, errors.New("account concurrency slot unavailable")) {
					continue
				}
				if writeWSMultiGroupTerminal() {
					return
				}
				writeWSTerminalError("no_available_account", "account is busy, please retry later")
				closeOpenAIClientWS(wsConn, coderws.StatusTryAgainLater, "account is busy, please retry later")
				return
			}
			accountReleaseFunc, err = h.acquireOpenAIWSAccountSlotWithQueue(ctx, wsConn, turnWaitPlan, true)
			if err != nil {
				resolvePendingBeforeUpstreamAttempt(err)
				reqLog.Warn("openai.websocket_account_slot_acquire_failed", zap.Int64("account_id", account.ID), zap.Error(err))
				if retryAccountSelectionAfterWaitPlanInvalid(failedAccountIDs, account.ID, err) {
					continue accountSelectionLoop
				}
				closeOpenAIClientWSForError(wsConn, err, coderws.StatusInternalError, "failed to acquire account concurrency slot")
				return
			}
		} else if openAIWSAccountQueueLikelyWaited(c.Request.Context(), h, account.ID) {
			if err := writeOpenAIWSQueueMessageEvent(ctx, wsConn, openAIQueueMessage(waitSubject, 1, 1)); err != nil {
				resolvePendingBeforeUpstreamAttempt(err)
				if accountReleaseFunc != nil {
					accountReleaseFunc()
				}
				closeOpenAIClientWSForError(wsConn, openAIWSQueueWriteError(err), coderws.StatusInternalError, "failed to write account queue event")
				return
			}
			if err := writeOpenAIWSQueueMessageEvent(ctx, wsConn, ""); err != nil {
				resolvePendingBeforeUpstreamAttempt(err)
				if accountReleaseFunc != nil {
					accountReleaseFunc()
				}
				closeOpenAIClientWSForError(wsConn, openAIWSQueueWriteError(err), coderws.StatusInternalError, "failed to clear account queue event")
				return
			}
		}
		// 已抢槽与排队抢槽路径统一执行 fresh account 利润终检；越线时只释放
		// accountReleaseFunc，不绑定 sticky，并在独立预算内重新选号。
		latest, vetoed, reason := h.gatewayService.ProfitControlVetoLatest(admissionCtx, account)
		if vetoed {
			if accountReleaseFunc != nil {
				accountReleaseFunc()
			}
			reqLog.Debug("openai.websocket_account_slot_profit_vetoed", zap.Int64("account_id", account.ID), zap.String("reason", reason))
			if !recordOpenAIProfitVeto(failedAccountIDs, account.ID, &profitVetoCount) {
				resolvePendingBeforeUpstreamAttempt(nil)
				reqLog.Warn("openai.websocket_profit_veto_attempts_exhausted", zap.Int("profit_veto_count", profitVetoCount))
				closeOpenAIClientWS(wsConn, coderws.StatusTryAgainLater, "no available account")
				return
			}
			continue
		}
		account = latest
		selection.Account = latest
		if wsDecision := checkSelectedAccountModeration(c, account.ID); wsDecision != nil && !wsDecision.AllowNextStage {
			if accountReleaseFunc != nil {
				accountReleaseFunc()
			}
			writeSecurityAuditWSError(admissionCtx, wsConn, wsDecision)
			closeOpenAIClientWS(wsConn, securityAuditWSCloseStatus(wsDecision), securityAuditWSCloseReason(wsDecision))
			return
		}
		// 当前选号的 preserve sticky 标记只用于本次绑定；连接级 ctx 仅保留利润门，
		// 避免标记污染后续 turn 与 failover 重选。
		connectionCtx := service.ContextWithSelectionProfitGateOnly(ctx, selection)
		// Account selection starts a fresh upstream attempt. Clear any model
		// captured by the previous failover account before credential lookup.
		setOpsSelectedAccount(c, account.ID, account.Platform)
		turnSlots.setAccount(wrapReleaseOnDone(connectionCtx, accountReleaseFunc))
		if closeErr := openAIResponsesWebSocketKiroUnsupportedCloseError(account); closeErr != nil {
			resolvePendingBeforeUpstreamAttempt(closeErr)
			reqLog.Warn("openai.websocket_kiro_unsupported",
				zap.Int64("account_id", account.ID),
				zap.String("account_name", account.Name),
				zap.String("close_reason", closeErr.Reason()),
			)
			writeWSTerminalError("unsupported_model", closeErr.Reason())
			closeOpenAIClientWS(wsConn, closeErr.StatusCode(), closeErr.Reason())
			return
		}
		if err := h.gatewayService.BindStickySessionAfterProfitAdmission(admissionCtx, apiKey.GroupID, sessionHash, account.ID); err != nil {
			reqLog.Warn("openai.websocket_bind_sticky_session_after_profit_admission_failed", zap.Int64("account_id", account.ID), zap.Error(err))
			if errors.Is(err, service.ErrOpenAISessionAdmission) {
				if retryOpenAIWSSessionAdmission(releaseAccountSlot, previousResponseID, previousResponseCanMove, failedAccountIDs, account.ID, &switchCount, maxAccountSwitches) {
					resolvePendingBeforeUpstreamAttempt(err)
					continue accountSelectionLoop
				}
				resolvePendingBeforeUpstreamAttempt(err)
				closeOpenAIClientWS(wsConn, coderws.StatusTryAgainLater, "session capacity unavailable")
				return
			}
		}
		ctx = connectionCtx
		if !wsQuotaBalanceEventWritten.Load() {
			wsQuotaBalanceMu.Lock()
			_, writeErr := writeWSQuotaBalanceEventLocked(ctx, apiKey, subscription)
			wsQuotaBalanceMu.Unlock()
			if writeErr != nil {
				resolvePendingBeforeUpstreamAttempt(writeErr)
				reqLog.Warn("openai.websocket_quota_balance_event_failed", zap.Int64("account_id", account.ID), zap.Error(writeErr))
				closeOpenAIClientWS(wsConn, coderws.StatusInternalError, "failed to send quota balance event")
				return
			}
		}

		token := ""
		err = nil
		if !account.IsOpenAISiwc() {
			token, _, err = h.gatewayService.GetRequestCredential(ctx, c, account)
		}
		if err != nil {
			resolvePendingBeforeUpstreamAttempt(err)
			reqLog.Warn("openai.websocket_get_access_token_failed", zap.Int64("account_id", account.ID), zap.Error(err))
			if ctx.Err() != nil {
				return
			}
			var failoverErr *service.UpstreamFailoverError
			_ = errors.As(err, &failoverErr)
			if failoverErr != nil {
				if handleWSFailover(account, failoverErr) {
					continue
				}
				return
			}
			closeOpenAIClientWS(wsConn, coderws.StatusInternalError, "failed to get access token")
			return
		}

		reqLog.Debug("openai.websocket_account_selected",
			zap.Int64("account_id", account.ID),
			zap.String("account_name", account.Name),
			zap.String("schedule_layer", scheduleDecision.Layer),
			zap.Int("candidate_count", scheduleDecision.CandidateCount),
			zap.Int("excluded_account_count", len(failedAccountIDs)),
		)

		maxReasoningEffort, reasoningEffortMappings, maxReasoningEffortOverLimit, _ := openAIReasoningEffortPolicyForRequest(c, apiKey)
		var turnStartsMu sync.Mutex
		turnStarts := make(map[int]time.Time, 4)
		recordTurnStart := func(turn int, startedAt time.Time) {
			if turn <= 0 || startedAt.IsZero() {
				return
			}
			turnStartsMu.Lock()
			turnStarts[turn] = startedAt
			turnStartsMu.Unlock()
		}
		getTurnStart := func(turn int) time.Time {
			turnStartsMu.Lock()
			startedAt := turnStarts[turn]
			delete(turnStarts, turn)
			turnStartsMu.Unlock()
			return startedAt
		}
		wsTurnRequestPayloadHashes := make(map[int]string)
		// Passthrough rejects overlapping response.create frames, so one immutable
		// turn-tagged slot preserves the exact mapping used for the in-flight request.
		var turnChannelMapping atomic.Pointer[openAIWSTurnChannelMappingSnapshot]
		turnChannelMapping.Store(&openAIWSTurnChannelMappingSnapshot{turn: 1, mapping: channelMappingWS})
		// turn 级定价：首轮回退到 TurnStarted 的所属 turn 时刻；后续 turn 由
		// BeforeTurn 重新冻结 pricingAt 并按最新门复核当前账号。
		var turnPricing openAIWSTurnPricing
		// 后续 turn 的计费分组同样在 BeforeTurn 经认证缓存重取，使分组调价对
		// 已打开的连接生效。
		var turnBillingAPIKeys openAIWSTurnBillingAPIKeys
		// Passthrough ingress does not invoke BeforeTurn for the first frame.
		if err := checkSimpleModeTurnBilling(); err != nil {
			resolvePendingBeforeUpstreamAttempt(err)
			closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, "billing check failed")
			return
		}
		// failover 状态按连接尝试维护：区分上游前失败、已产生不可逆输出和
		// 客户端断开，确保 WebSocket 仅在安全阶段重放。
		wsPreUpstreamFailure := atomic.Bool{}
		wsIrreversibleOutput := atomic.Bool{}
		wsClientDisconnected := atomic.Bool{}
		hooks := &service.OpenAIWSIngressHooks{
			ClientLifecycleContext:      clientLifecycleCtx,
			InitialRequestModel:         reqModel,
			InitialTurnStartedAt:        firstTurnStartedAt,
			MaxReasoningEffort:          maxReasoningEffort,
			MaxReasoningEffortOverLimit: maxReasoningEffortOverLimit,
			ReasoningEffortMappings:     reasoningEffortMappings,
			TurnStarted:                 recordTurnStart,
			SIWCAccountSnapshot: func(latest *service.Account) {
				turnWaitPlan.MaxConcurrency = latest.Concurrency
				turnWaitPlan.MaxWaiting = service.CalculateMaxWait(latest.Concurrency)
			},
			BeforeRequest: func(turn int, payload []byte, originalModel string) (hookErr error) {
				defer func() {
					if hookErr != nil {
						wsPreUpstreamFailure.Store(true)
					}
				}()
				if account.IsOpenAISiwc() {
					latestKey, admissionErr := revalidateOpenAISiwcWSKey(ctx, generationKeyLookup, apiKey)
					if admissionErr != nil {
						return admissionErr
					}
					wsQuotaBalanceMu.Lock()
					apiKey = latestKey
					wsQuotaBalanceMu.Unlock()
					c.Set(string(middleware2.ContextKeyAPIKey), latestKey)
					if len(latestKey.IPWhitelist) > 0 || len(latestKey.IPBlacklist) > 0 {
						securityIP := ip.GetSecurityClientIP(c, h.cfg != nil && h.cfg.TrustForwardedIPForAPIKeyACL())
						if allowed, _ := ip.CheckIPRestrictionWithCompiledRules(securityIP, latestKey.CompiledIPWhitelist, latestKey.CompiledIPBlacklist); !allowed {
							return &service.OpenAISiwcProtocolError{StatusCode: http.StatusForbidden, Type: "authentication_error", Code: "access_denied", Message: "API key IP access denied"}
						}
					}
				}
				c.Set(securityAuditWSTurnContextKey, turn)
				if turn > 1 {
					wsPreUpstreamFailure.Store(false)
					wsIrreversibleOutput.Store(false)
				}
				service.BeginOpsStreamTurn(c, turn)
				setCyberTurnBody(turn, payload)
				model := strings.TrimSpace(originalModel)
				if model == "" {
					model = strings.TrimSpace(gjson.GetBytes(payload, "model").String())
				}
				if model == "" {
					model = reqModel
				}
				// Use this turn's effective model, not a connection-scoped public alias.
				setBillingGroupDisplayModel(c, model)
				// 连接级 cyber session gate 也在 BeforeRequest 先执行，使 native 与
				// passthrough ingress 都能在 BeforeTurn 及上游写入前无副作用地拒绝。
				// BeforeTurn 中保留同一检查作为防御式兜底。
				if cyberBlockedThisConn.Load() && !h.cyberPolicyLogOnly(c, apiKey) {
					return service.NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, cyberSessionBlockedClientMsg, nil)
				}
				if blocked := blockedAPIKeyModelCandidate(apiKey, apiKeyWSModelCandidates(model, payload)); blocked != "" {
					service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
					middleware2.MarkIngressRejected(c, middleware2.IngressRejectModelNotAllowed)
					return service.NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, fmt.Sprintf("Model %q is not available for this API key", blocked), nil)
				}
				if turn == 1 {
					if account.IsOpenAISiwc() {
						return h.billingCacheService.CheckBillingEligibility(ctx, apiKey.User, apiKey, apiKey.Group, subscription, service.QuotaPlatform(ctx, apiKey))
					}
					return nil
				}
				if !gjson.ValidBytes(payload) {
					return service.NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, "invalid websocket request payload", errors.New("invalid json"))
				}
				// 分组级模型白名单：后续 turn 同样校验客户端模型（省略 model 时
				// 沿用会话实际生效模型，含 session.update 轮换后的模型），不通过
				// 则关闭整条连接，与推理强度 deny 一致。实际生效模型始终参与校验；
				// 帧内重复 model 键/大小写变体/嵌套 session.model 额外逐一校验，
				// 防止候选集非空时掩盖被轮换掉的禁用模型。
				frameModelCandidates := requestmodel.FromBodyCandidates("", "application/json", payload)
				candidates := append([]string{model}, frameModelCandidates...)
				if blocked := blockedModelAllowlistCandidate(apiKey.Group, candidates); blocked != "" {
					service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
					middleware2.MarkIngressRejected(c, middleware2.IngressRejectModelNotAllowed)
					return service.NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, fmt.Sprintf("Model %q is not available for this group", blocked), nil)
				}
				// 后续 turn 同首帧：帧内有重复字段即关闭连接，避免计费/策略读到的
				// 值与上游实际绑定的值分叉。
				if field, conflict := requestmodel.ConflictingField("application/json", payload); conflict {
					middleware2.MarkIngressRejected(c, middleware2.IngressRejectConflictingRequestFields)
					return service.NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, fmt.Sprintf("websocket request payload declares field %.64q more than once", field), nil)
				}
				if decision := h.checkSecurityAuditStage(c, reqLog, apiKey, subject, service.ContentModerationProtocolOpenAIResponses, model, payload, "subsequent_turn"); decision != nil && !decision.AllowNextStage {
					wsIrreversibleOutput.Store(true)
					writeSecurityAuditWSError(ctx, wsConn, decision)
					return service.NewOpenAIWSClientCloseError(securityAuditWSCloseStatus(decision), securityAuditWSCloseReason(decision), nil)
				}
				turnRequestPayloadHash := service.HashUsageRequestPayload(payload)
				var billingErr error
				wsQuotaBalanceMu.Lock()
				wsTurnRequestPayloadHashes[turn] = turnRequestPayloadHash
				if (h.cfg == nil || h.cfg.RunMode != config.RunModeSimple) && openAIWSBillingQuotaExhausted(apiKey, subscription) {
					if apiKey.Group != nil && apiKey.Group.IsSubscriptionType() {
						billingErr = service.ErrDailyLimitExceeded
					} else {
						billingErr = service.ErrInsufficientBalance
					}
				} else if account.IsOpenAISiwc() || time.Since(lastFullBillingEligibilityCheck) >= openAIWSFullBillingEligibilityInterval {
					if err := h.billingCacheService.CheckBillingEligibility(ctx, apiKey.User, apiKey, apiKey.Group, subscription, service.QuotaPlatform(ctx, apiKey)); err != nil {
						billingErr = err
					} else {
						lastFullBillingEligibilityCheck = time.Now()
					}
				}
				wsQuotaBalanceMu.Unlock()
				if billingErr == nil {
					return nil
				}
				recordCurrentBillingGroupValidationFailure(c, billingErr)
				if advanceBillingGroupForWS(payload, model, true, billingErr) {
					writeCtx, cancelWrite := context.WithTimeout(detachedOpenAIIDEExtensionEventsContext(ctx), 3*time.Second)
					defer cancelWrite()
					wsQuotaBalanceMu.Lock()
					_, writeErr := writeWSQuotaBalanceEventLocked(writeCtx, apiKey, subscription)
					wsQuotaBalanceMu.Unlock()
					if writeErr != nil {
						return writeErr
					}
					return &service.UpstreamFailoverError{Origin: service.GatewayFailureOriginLocal, StatusCode: http.StatusTooManyRequests, Phase: "billing_group_advanced"}
				}
				if _, message, _, ok := multiGroupRouteUnavailableDetails(c); ok {
					writeWSTerminalError("multi_group_route_unavailable", message)
					closeOpenAIClientWS(wsConn, coderws.StatusTryAgainLater, message)
					return service.NewOpenAIWSClientCloseError(coderws.StatusTryAgainLater, message, billingErr)
				}
				return service.NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, "billing check failed", billingErr)
			},
			MapRequestModel: func(turn int, originalModel string) (string, error) {
				model := strings.TrimSpace(originalModel)
				if model == "" {
					model = reqModel
				}
				setBillingGroupDisplayModel(c, model)
				setOpsRequestMetadata(c, model, true)
				routeModel := model
				if apiKey.Group != nil && apiKey.Group.Platform == service.PlatformComposite {
					// The account, target platform and route context are connection-scoped.
					// A different public model needs a new connection and fresh resolution.
					if model != reqModel {
						return "", newOpenAIWSUnsupportedModelSwitchError(model)
					}
					routeModel = wsRouteModel
				}
				mapping, _ := h.gatewayService.ResolveChannelMappingAndRestrict(ctx, apiKey.GroupID, routeModel)
				mappedModelUnchanged := false
				if previous := turnChannelMapping.Load(); previous != nil && previous.turn < turn {
					mappedModelUnchanged = strings.TrimSpace(previous.mapping.MappedModel) == strings.TrimSpace(mapping.MappedModel)
				}
				if turn > 1 && !account.IsOpenAISiwc() && !mappedModelUnchanged && !account.IsModelSupported(model) && !account.IsModelSupported(mapping.MappedModel) {
					return "", newOpenAIWSUnsupportedModelSwitchError(mapping.MappedModel)
				}
				turnChannelMapping.Store(&openAIWSTurnChannelMappingSnapshot{turn: turn, mapping: mapping})
				return mapping.MappedModel, nil
			},
			BeforeTurn: func(turn int) (hookErr error) {
				defer func() {
					if hookErr != nil {
						wsPreUpstreamFailure.Store(true)
					}
				}()
				// turn==1 的会话屏蔽已由握手层检查覆盖；连接内 flag 只拦截后续 turn。
				if cyberBlockedThisConn.Load() && !h.cyberPolicyLogOnly(c, apiKey) {
					return service.NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, cyberSessionBlockedClientMsg, nil)
				}
				// 长连接跨峰谷/倍率刷新防护：每个 turn 按当前时刻重装门并复核
				// 当前账号，越线即要求客户端重连重选（连接绑定单一上游账号，
				// 无法中途换号）。本 turn 的准入与计费共用同一 pricingAt。
				turnBillingCtx := turnBillingAPIKeys.begin(ctx, h.apiKeyService, turn, apiKey)
				turnCtx, turnAt := h.gatewayService.WithOpenAITurnPricingContext(turnBillingCtx, apiKey.GroupID)
				if _, vetoed, reason := h.gatewayService.ProfitControlVetoLatest(turnCtx, account); vetoed {
					reqLog.Info("openai.websocket_turn_profit_vetoed",
						zap.Int("turn", turn),
						zap.Int64("account_id", account.ID),
						zap.String("reason", reason))
					return service.NewOpenAIWSClientCloseError(coderws.StatusTryAgainLater, "account is no longer eligible for this connection, please reconnect", nil)
				}
				turnPricing.freeze(turnAt)
				return nil
			},
			AfterTurn: func(turn int, result *service.OpenAIForwardResult, turnErr error) {
				turnStart := getTurnStart(turn)
				cyberBlockBody := takeCyberTurnBody(turn)
				if result != nil && (result.ClientDisconnect || result.ClientDisconnected) {
					wsClientDisconnected.Store(true)
				}
				if result != nil || service.OpenAIWSIngressTurnWroteDownstream(turnErr) {
					wsIrreversibleOutput.Store(true)
				}
				// 每次 attempt 都清 cyber mark；failover 链结束前保留 recorded guard，
				// 避免同一逻辑 turn 换号后重复落风控。CyberBlocked 必须在 submit 前
				// 同步预捕获（task 闭包由 worker 池异步执行，届时 mark 已清除）。
				defer func() {
					clearCyberPolicyAttemptState(c, !cyberBlockPendingAfterFailover)
				}()
				wsQuotaBalanceMu.Lock()
				usageAPIKey := apiKey
				usageSubscription := subscription
				usageBillingGroupGeneration := wsBillingGroupGeneration.Load()
				usageEventContext := ctx
				usageRequestPayloadHash := wsTurnRequestPayloadHashes[turn]
				delete(wsTurnRequestPayloadHashes, turn)
				usageReqLog := reqLog
				wsQuotaBalanceMu.Unlock()
				if service.IsModelRouterBlocked(turnErr) {
					return
				}

				turnRequestedModel := reqModel
				turnUpstreamModel := ""
				if result != nil && turn > 1 {
					if model := strings.TrimSpace(result.Model); model != "" {
						turnRequestedModel = model
					}
				}
				if result != nil {
					turnUpstreamModel = strings.TrimSpace(result.UpstreamModel)
				}
				var turnMapping service.ChannelMappingResult
				if snapshot := turnChannelMapping.Load(); snapshot != nil && snapshot.turn == turn {
					turnMapping = snapshot.mapping
				} else {
					turnMapping, _ = h.gatewayService.ResolveChannelMappingAndRestrict(usageEventContext, usageAPIKey.GroupID, turnRequestedModel)
				}
				if turnUpstreamModel == "" {
					turnUpstreamModel = turnRequestedModel
				}
				turnUsageFields := turnMapping.ToUsageFields(turnRequestedModel, turnUpstreamModel)
				cyberBlocked := service.GetOpsCyberPolicy(c) != nil
				h.recordCyberPolicyIfMarked(c, usageAPIKey, account, usageSubscription, turnRequestedModel, turnErr != nil, cyberBlockBody, turnUsageFields, usageRequestPayloadHash)
				nextCyberBlocked, nextCyberPending := advanceOpenAIWSCyberBlockState(
					cyberBlockedThisConn.Load(),
					cyberBlockPendingAfterFailover,
					cyberBlocked && !h.cyberPolicyLogOnly(c, usageAPIKey),
					turnErr,
				)
				cyberBlockedThisConn.Store(nextCyberBlocked)
				cyberBlockPendingAfterFailover = nextCyberPending
				siwcBillableFailure := account.IsOpenAISiwc() && result != nil && result.BillableFailure
				if turnErr != nil {
					if result == nil || result.ImageCount <= 0 && !siwcBillableFailure {
						if account.IsOpenAISiwc() && service.OpenAISiwcWSAccountFailure(c) {
							h.gatewayService.ReportOpenAIAccountScheduleResult(account, turnUpstreamModel, false, nil, turnErr)
						}
						return
					}
					// cyber 命中时该 turn 的用量已由 recordCyberPolicyIfMarked(forwardErrored=true)
					// 按真实 token 记录，这里不再走下方 RecordUsage，避免对同一 turn 双写/双扣费。
					if cyberBlocked {
						return
					}
					if result.ImageCount > 0 {
						reqLog.Warn("openai.websocket_partial_error_with_image_result",
							zap.Int64("account_id", account.ID),
							zap.Int("image_count", result.ImageCount),
							zap.Error(turnErr),
						)
					}
				}
				if result == nil {
					return
				}
				result.BillingModel = openAIWSTurnBillingModel(result, turnMapping, turnRequestedModel, turnUpstreamModel)
				reqLog.Debug("openai.websocket_turn_billing",
					zap.Int("turn", turn),
					zap.String("turn_requested_model", turnRequestedModel),
					zap.String("turn_upstream_model", turnUpstreamModel),
					zap.String("billing_model", result.BillingModel),
				)
				attachOpenAITimingBreakdownFromContext(c, result)
				if result.FirstByteMs != nil {
					service.SetOpsLatencyMs(c, service.OpsFirstByteLatencyMsKey, int64(*result.FirstByteMs))
				}
				scheduleModel := turnUpstreamModel
				if scheduleModel == "" {
					scheduleModel = turnRequestedModel
				}
				schedulingSucceeded := openAIForwardSucceededForScheduling(result)
				if !account.IsOpenAISiwc() || turnErr == nil || service.OpenAISiwcWSAccountFailure(c) {
					h.gatewayService.ReportOpenAIAccountScheduleResult(account, scheduleModel, schedulingSucceeded, result.FirstTokenMs, turnErr)
				}
				if (!schedulingSucceeded && result.ImageCount <= 0 && !siwcBillableFailure) || result.ClientDisconnect {
					return
				}
				inboundEndpoint := GetInboundEndpoint(c)
				upstreamEndpoint := resolveOpenAIUpstreamEndpoint(c, account, result)
				quotaPlatform := service.QuotaPlatform(usageEventContext, usageAPIKey)
				sessionID := service.ExtractClientSessionID(c)
				turnRecordPricingAt := turnPricing.currentOr(turnStart)
				turnBillingAPIKey := turnBillingAPIKeys.forTurn(turn, usageAPIKey)
				h.submitOpenAIUsageRecordTask(usageEventContext, result, func(taskCtx context.Context) {
					defer func() {
						if recovered := recover(); recovered != nil {
							usageReqLog.Error("openai.websocket_record_usage_panic_recovered",
								zap.Int64("account_id", account.ID),
								zap.String("request_id", result.RequestID),
								zap.Any("panic", recovered),
							)
						}
					}()
					recordCtx, cancelRecord := context.WithTimeout(taskCtx, 10*time.Second)
					defer cancelRecord()
					usageResult, err := h.gatewayService.RecordUsageWithResult(recordCtx, &service.OpenAIRecordUsageInput{
						Result:             result,
						APIKey:             turnBillingAPIKey,
						User:               usageAPIKey.User,
						Account:            account,
						Subscription:       usageSubscription,
						InboundEndpoint:    inboundEndpoint,
						UpstreamEndpoint:   upstreamEndpoint,
						UserAgent:          userAgent,
						IPAddress:          clientIP,
						RequestPayloadHash: usageRequestPayloadHash,
						APIKeyService:      h.apiKeyService,
						QuotaPlatform:      quotaPlatform,
						SessionID:          sessionID,
						ChannelUsageFields: turnUsageFields,
						PricingAt:          turnRecordPricingAt,
						CyberBlocked:       cyberBlocked,
					})
					if err != nil {
						usageReqLog.Error("openai.websocket_record_usage_failed",
							zap.Int64("account_id", account.ID),
							zap.String("request_id", result.RequestID),
							zap.Error(err),
						)
						return
					}
					wsQuotaBalanceMu.Lock()
					defer wsQuotaBalanceMu.Unlock()
					if wsBillingGroupGeneration.Load() != usageBillingGroupGeneration || apiKey != usageAPIKey {
						return
					}
					updatedSubscription := subscription
					// Workers update mutex-protected connection billing state, not Gin request metadata.
					if !applyOpenAIWSUsageBillingState(nil, usageAPIKey, &updatedSubscription, usageResult) {
						return
					}
					subscription = updatedSubscription
					writeCtx, cancelWrite := context.WithTimeout(detachedOpenAIIDEExtensionEventsContext(usageEventContext), 3*time.Second)
					defer cancelWrite()
					if _, err := writeWSQuotaBalanceEventLocked(writeCtx, usageAPIKey, updatedSubscription); err != nil {
						usageReqLog.Warn("openai.websocket_quota_balance_update_failed", zap.Int64("account_id", account.ID), zap.Error(err))
						return
					}
				})
			},
		}

		wsFirstMessage := wsAttemptMessage
		currentWSFirstMessage = wsFirstMessage
		// 切组/会话失配防护：previous_response_id 未在当前分组命中粘连账号（StickyPreviousHit=false），
		// 说明该会话链不属于本次调度到的账号，原样转发会触发上游会话链鉴权失败（“鉴权失败，请检查 API Key”）。
		// 故剥离首包里的 previous_response_id，改用首包内 input 重建上下文；带 function_call_output 的
		// 工具续链无法重建，保持原样。仅作用于首轮首包，后续 turn 的续链由 WS 转发层既有逻辑处理。
		if !account.IsOpenAISiwc() && previousResponseID != "" && !scheduleDecision.StickyPreviousHit && previousResponseCanMove {
			currentWSFirstMessage = service.RemovePreviousResponseIDFromBody(currentWSFirstMessage)
			reqLog.Debug("openai.websocket_previous_response_id_stripped_cross_group",
				zap.Int64("account_id", account.ID),
				zap.String("schedule_layer", scheduleDecision.Layer),
			)
		}

		wsFirstMessage = currentWSFirstMessage
		// WebSocket 首包可能很大，hash 必须在 hooks 外算成字符串，避免 AfterTurn 闭包保活请求体。
		accountAttemptMessage := currentWSFirstMessage
	accountAttemptLoop:
		for {
			wsPreUpstreamFailure.Store(false)
			wsIrreversibleOutput.Store(false)
			wsTurnRequestPayloadHashes[1] = service.HashUsageRequestPayload(accountAttemptMessage)
			if preemptCtx, cleanupPreempt, armed := h.gatewayService.BeginOpenAIWSIngressSessionPreemptionWithClient(ctx, c, account, accountAttemptMessage, wsConn); armed {
				ctx = preemptCtx
				defer cleanupPreempt()
			}
			// Each proxy invocation owns an immutable slot epoch. A reader from an
			// ended attempt cannot publish slots or complete the replacement turn.
			attemptCtx := ctx
			slotEpoch := turnSlots.beginAttempt()
			attemptHooks := *hooks
			attemptHooks.ClientGenerationReceived = func() error {
				return openAIWSKeyAdmissionCloseError(generationAdmission.clientGenerationReceived(attemptCtx, generationKeyLookup, generationLookupKey, func(publish func()) bool {
					return turnSlots.acceptClientGeneration(slotEpoch, publish)
				}))
			}
			attemptHooks.BeforeTurn = func(turn int) (hookErr error) {
				defer func() {
					if hookErr != nil {
						wsPreUpstreamFailure.Store(true)
					}
				}()
				if err := hooks.BeforeTurn(turn); err != nil {
					return err
				}
				if turn == 1 {
					return nil
				}
				sequence, active := turnSlots.beginTurn(slotEpoch)
				if !active {
					return context.Canceled
				}
				// Slot acquisition and release callbacks run outside the holder lock.
				turnUserConcurrency := subject.Concurrency
				if account.IsOpenAISiwc() && apiKey.User != nil {
					turnUserConcurrency = apiKey.User.Concurrency
				}
				turnAdmissionCtx, userRelease, err := h.acquireOpenAIWSGenerationSlot(attemptCtx, wsConn, subject.UserID, turnUserConcurrency, generationAdmission.current(), cancelGenerationExecution)
				if err != nil {
					return openAIWSKeyAdmissionCloseError(err)
				}
				accountRelease, err := h.acquireOpenAIWSAccountSlotWithQueue(turnAdmissionCtx, wsConn, turnWaitPlan)
				if err != nil {
					if userRelease != nil {
						userRelease()
					}
					return err
				}
				if !turnSlots.publish(slotEpoch, sequence, openAIWSTurnSlotReleases{
					user:    wrapReleaseOnDone(attemptCtx, userRelease),
					account: wrapReleaseOnDone(attemptCtx, accountRelease),
				}) {
					return context.Canceled
				}
				return checkSimpleModeTurnBilling()
			}
			attemptHooks.AfterTurn = func(turn int, result *service.OpenAIForwardResult, turnErr error) {
				turnSlots.completeTurn(slotEpoch)
				hooks.AfterTurn(turn, result, turnErr)
			}
			// Keep the attempt error for the terminal path after breaking this loop.
			err = h.gatewayService.ProxyResponsesWebSocketFromClient(attemptCtx, c, wsConn, account, token, accountAttemptMessage, &attemptHooks)
			turnSlots.endAttempt(slotEpoch)
			if account.IsOpenAISiwc() {
				// The dedicated relay owns terminal errors and per-turn health/usage.
				// Downstream transport errors must not replay or report a second failure.
				if !service.OpenAIWSTerminationHandled(err) {
					terminateOpenAISiwcWSLeaseLoss(clientLifecycleCtx, c, wsConn, context.Cause(attemptCtx))
				}
				if err == nil {
					closeOpenAIClientWS(wsConn, coderws.StatusNormalClosure, "")
				}
				return
			}
			keyErr := err
			if cause := context.Cause(attemptCtx); errors.Is(cause, service.ErrKeyAdmissionUnavailable) {
				keyErr = cause
			}
			if code := keyAdmissionErrorCode(keyErr); code != "" {
				if service.OpenAIWSTerminationHandled(err) {
					return
				}
				_, _, _, message := concurrencyErrorResponse(keyErr, "key")
				writeOpenAIWSResponsesCompletedError(clientLifecycleCtx, wsConn, c, reqModel, code, message)
				closeOpenAIClientWSForError(wsConn, openAIWSKeyAdmissionCloseError(keyErr), coderws.StatusTryAgainLater, message)
				return
			}
			if service.IsModelRouterBlocked(err) {
				releaseTurnSlots()
				return
			}
			if err == nil {
				pendingImageCooldown.observe(ctx, account.ID, nil)
				reqLog.Info("openai.websocket_ingress_closed", zap.Int64("account_id", account.ID))
				return
			}
			if service.IsAccountWaitPlanInvalid(err) {
				pendingImageCooldown.discardAttempt(err)
				retryPayload, retryCurrentTurn := service.OpenAIWSCurrentTurnRetryPayload(err)
				// Proxy 层的 typed invalidation 只可能发生在后续 turn。只有已构造出
				// 当前 turn 的完整重放载荷时才能跨账号续跑；原生 WS 模式尚无该能力，
				// 必须 fail-close，避免错误重放建连时的首轮消息。
				if !retryCurrentTurn {
					closeOpenAIClientWS(wsConn, coderws.StatusTryAgainLater, "account is no longer available; please retry")
					return
				}
				nextAttemptMessage, retrySafe := openAIWSNextAttemptMessage(wsAttemptMessage, retryPayload, true)
				if !retrySafe {
					closeOpenAIClientWS(wsConn, coderws.StatusTryAgainLater, "account is no longer available; please retry")
					return
				}
				wsAttemptMessage = nextAttemptMessage
				previousResponseID = ""
				releaseTurnSlots()
				if !retryAccountSelectionAfterWaitPlanInvalid(failedAccountIDs, account.ID, err) {
					closeOpenAIClientWS(wsConn, coderws.StatusInternalError, "failed to reselect account")
					return
				}
				if !ensureUserSlotHeld() {
					return
				}
				reqLog.Info("openai.websocket_wait_plan_invalid_reselect",
					zap.Int64("account_id", account.ID),
					zap.Int("retry_payload_bytes", len(retryPayload)),
				)
				continue accountSelectionLoop
			}
			var clientCloseErr openAIWSClientCloseError
			if errors.As(err, &clientCloseErr) && clientCloseErr != nil {
				pendingImageCooldown.discardAttempt(err)
				// Handshake failures can arrive here wrapped in a client-close error,
				// bypassing both failover and the generic proxy-failure branch.
				// Preserve close status and expose only structured upstream details.
				if service.IsOpenAIWSTransportFailure(err) || len(service.OpenAIWSResponseBody(err)) > 0 {
					closeFields := []zap.Field{
						zap.Int64("account_id", account.ID),
					}
					closeFields = append(closeFields, openAIWSRawErrorLogFields(err)...)
					reqLog.Warn("openai.websocket_proxy_failed", closeFields...)
				}
				closeWSUpstreamError(err, clientCloseErr.StatusCode(), clientCloseErr.Reason())
				return
			}
			if openAIWSClientCanceledRequest(ctx, err) || wsClientDisconnected.Load() {
				pendingImageCooldown.discardAttempt(err)
				return
			}
			if service.IsOpenAIWSSessionPreemptedError(err) {
				// 关闭帧已由抢占登记在取消前发给本连接，这里只记录并释放。
				reqLog.Info("openai.websocket_ingress_preempted", zap.Int64("account_id", account.ID))
				return
			}
			var failoverErr *service.UpstreamFailoverError
			switch {
			case wsPreUpstreamFailure.Load():
				resolvePendingBeforeUpstreamAttempt(err)
				_ = errors.As(err, &failoverErr)
			case wsIrreversibleOutput.Load():
				failoverErr = pendingImageCooldown.observeIrreversibleAttempt(ctx, account.ID, err)
			default:
				failoverErr = pendingImageCooldown.observe(ctx, account.ID, err)
			}
			if failoverErr == nil {
				break accountAttemptLoop
			}
			if wsIrreversibleOutput.Load() {
				if service.ShouldRetryProxyPoolSwitchFailover(account, failoverErr.StatusCode) {
					h.gatewayService.ReportProxyPoolUpstreamStatus(ctx, account, failoverErr.StatusCode)
				}
				if failoverErr.ShouldReportAccountScheduleFailure() {
					h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIForwardSchedulingModel(account, wsForwardModel, nil), false, nil, err)
				}
				releaseTurnSlots()
				writeWSFailoverTerminal(failoverErr)
				closeOpenAIWSFailoverExhausted(c, wsConn, failoverErr)
				return
			}
			if failoverErr.Origin == service.GatewayFailureOriginLocal && strings.EqualFold(strings.TrimSpace(failoverErr.Phase), "billing_group_advanced") {
				// BeforeRequest 已校验当前帧的工具上下文并切换计费分组；
				// 先处理本地恢复，再检查原生 WS 上游失败的缺失重放载荷。
				wsAttemptMessage = append([]byte(nil), currentWSFirstMessage...)
				previousResponseID = strings.TrimSpace(gjson.GetBytes(wsAttemptMessage, "previous_response_id").String())
				toolCoverage := service.AnalyzeToolCallOutputContextCoverageBytes(wsAttemptMessage)
				previousResponseCanMove = !toolCoverage.HasFunctionCallOutput || toolCoverage.ContextCoversAllCallIDs
				releaseTurnSlots()
				if !ensureUserSlotHeld() {
					return
				}
				continue accountSelectionLoop
			}
			retryPayload, retryCurrentTurn := service.OpenAIWSCurrentTurnRetryPayload(err)
			nextAttemptMessage, retrySafe := openAIWSNextAttemptMessage(wsAttemptMessage, retryPayload, retryCurrentTurn)
			if !retrySafe {
				if failoverErr.StatusCode == http.StatusTooManyRequests && failoverErr.Origin != service.GatewayFailureOriginLocal {
					// 后续轮次没有完整历史时直接请求重连，不先发送合成完成事件。
					logWSFailoverTerminal(failoverErr)
					service.RecordOpenAIWSFinalUpstreamError(c, err)
				} else {
					writeWSFailoverTerminal(failoverErr)
				}
				closeOpenAIWSFailoverExhausted(c, wsConn, failoverErr)
				return
			}
			wsAttemptMessage = nextAttemptMessage
			if retryCurrentTurn {
				previousResponseID = ""
				retryModModel := strings.TrimSpace(gjson.GetBytes(wsAttemptMessage, "model").String())
				if retryModModel == "" {
					retryModModel = reqModel
				}
				if retryDecision := resetWSRetryAccountModeration(
					c,
					reqLog,
					h.contentModerationService,
					apiKey,
					subject,
					service.ContentModerationProtocolOpenAIResponses,
					retryModModel,
					wsAttemptMessage,
				); retryDecision != nil && !retryDecision.AllowNextStage {
					writeSecurityAuditWSError(ctx, wsConn, retryDecision)
					closeOpenAIClientWS(wsConn, securityAuditWSCloseStatus(retryDecision), securityAuditWSCloseReason(retryDecision))
					return
				}
				reqLog.Warn("openai.websocket_current_turn_failover_retry",
					zap.Int64("account_id", account.ID),
					zap.Int("upstream_status", failoverErr.StatusCode),
					zap.Int("retry_payload_bytes", len(retryPayload)),
				)
			}
			if service.ShouldRetryProxyPoolSwitchFailover(account, failoverErr.StatusCode) {
				h.gatewayService.ReportProxyPoolUpstreamStatus(ctx, account, failoverErr.StatusCode)
			}
			retrySameAccount := waitForWSSameAccountRetry(account, failoverErr)
			if !retrySameAccount && failoverErr.SameAccountRetryDeadline.IsZero() && failoverErr.RetryableOnSameAccount && failoverErr.ShouldRetryNextAccount() {
				retryLimit := effectiveSameAccountRetryLimit(failoverErr, account)
				if sameAccountRetryAllowed(failoverErr, sameAccountRetryCount[account.ID], retryLimit) {
					sameAccountRetryCount[account.ID]++
					retrySameAccount = true
				}
			}
			if retrySameAccount {
				if failoverErr.ShouldReportAccountScheduleFailure() {
					h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIForwardSchedulingModel(account, wsForwardModel, nil), false, nil, err)
				}
				releaseTurnSlots()
				if !ensureUserSlotHeld() {
					return
				}
				if !turnSlots.hasAccount() {
					accountRelease, acquired, acquireErr := h.concurrencyHelper.TryAcquireAccountSelectionPlan(ctx, turnWaitPlan)
					if acquireErr != nil || !acquired {
						reqLog.Warn("openai.websocket_same_account_retry_slot_unavailable",
							zap.Int64("account_id", account.ID),
							zap.Error(acquireErr),
						)
						closeOpenAIClientWS(wsConn, coderws.StatusTryAgainLater, "account is busy, please retry later")
						return
					}
					turnSlots.setAccount(wrapReleaseOnDone(ctx, accountRelease))
				}
				if sameAccDecision := checkSelectedAccountModeration(c, account.ID); sameAccDecision != nil && !sameAccDecision.AllowNextStage {
					writeSecurityAuditWSError(ctx, wsConn, sameAccDecision)
					closeOpenAIClientWS(wsConn, securityAuditWSCloseStatus(sameAccDecision), securityAuditWSCloseReason(sameAccDecision))
					return
				}
				setOpsSelectedAccount(c, account.ID, account.Platform)
				accountAttemptMessage = wsAttemptMessage
				continue accountAttemptLoop
			}
			if handleWSFailover(account, failoverErr) {
				continue accountSelectionLoop
			}
			return
		}

		if errors.Is(context.Cause(ctx), service.ErrOpenAIWSIngressLeaseLost) {
			reqLog.Warn("openai.websocket_ingress_lease_lost",
				zap.Int64("account_id", account.ID),
				zap.Error(err),
			)
			closeOpenAIClientWS(wsConn, coderws.StatusTryAgainLater, "websocket ingress capacity lease lost; please reconnect")
			return
		}

		if openAIWSIngressEndedByClient(err) {
			reqLog.Info("openai.websocket_ingress_closed_normally",
				zap.Int64("account_id", account.ID),
				zap.Error(err),
			)
			closeOpenAIClientWS(wsConn, coderws.StatusNormalClosure, "")
			return
		}

		if shouldReportOpenAIWSProxyAccountFailure(err) {
			h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIForwardSchedulingModel(account, wsForwardModel, nil), false, nil, err)
		}
		closeStatus, closeReason := summarizeWSCloseErrorForLog(err)
		proxyFailedFields := []zap.Field{
			zap.Int64("account_id", account.ID),
			zap.String("close_status", closeStatus),
			zap.String("close_reason", closeReason),
		}
		proxyFailedFields = append(proxyFailedFields, openAIWSRawErrorLogFields(err)...)
		if account.Proxy != nil {
			proxyFailedFields = append(proxyFailedFields,
				zap.Int64("proxy_id", account.Proxy.ID),
				zap.String("proxy_name", account.Proxy.Name),
				zap.String("proxy_host", account.Proxy.Host),
				zap.Int("proxy_port", account.Proxy.Port),
			)
		} else if account.ProxyID != nil {
			proxyFailedFields = append(proxyFailedFields, zap.Int64p("proxy_id", account.ProxyID))
		}
		reqLog.Warn("openai.websocket_proxy_failed", proxyFailedFields...)
		closeWSUpstreamError(err, coderws.StatusInternalError, "upstream websocket proxy failed")
		return
	}
}

const openAIResponsesWebSocketKiroUnsupportedReason = "Kiro upstream does not support OpenAI Responses WebSocket"

type openAIWSClientCloseError interface {
	error
	StatusCode() coderws.StatusCode
	Reason() string
}

// retryOpenAIWSSessionAdmission consumes the wrapped slot release before either
// reselecting or exiting, so context cancellation cannot release the slot twice.
func retryOpenAIWSSessionAdmission(releaseAccountSlot func(), previousResponseID string, previousResponseCanMove bool, failedAccountIDs map[int64]struct{}, accountID int64, switchCount *int, maxAccountSwitches int) bool {
	releaseAccountSlot()
	// previous_response_id 绑定不可移动；仅无该约束时将账号排除后有界重选。
	if previousResponseID == "" || previousResponseCanMove {
		failedAccountIDs[accountID] = struct{}{}
		if *switchCount < maxAccountSwitches {
			*switchCount++
			return true
		}
	}
	return false
}

func openAIResponsesWebSocketKiroUnsupportedCloseError(account *service.Account) openAIWSClientCloseError {
	if account == nil || account.Platform != service.PlatformKiro {
		return nil
	}
	err := service.NewOpenAIWSClientCloseError(coderws.StatusUnsupportedData, openAIResponsesWebSocketKiroUnsupportedReason, nil)
	var closeErr *service.OpenAIWSClientCloseError
	if errors.As(err, &closeErr) {
		return closeErr
	}
	return nil
}

func (h *OpenAIGatewayHandler) recoverResponsesPanic(c *gin.Context, streamStarted *bool) {
	recovered := recover()
	if recovered == nil {
		return
	}

	started := false
	if streamStarted != nil {
		started = *streamStarted
	}
	wroteFallback := h.ensureForwardErrorResponse(c, started)
	requestLogger(c, "handler.openai_gateway.responses").Error(
		"openai.responses_panic_recovered",
		zap.Bool("fallback_error_response_written", wroteFallback),
		zap.Any("panic", recovered),
		zap.ByteString("stack", debug.Stack()),
	)
}

// recoverAnthropicMessagesPanic recovers from panics in the Anthropic Messages
// handler and returns an Anthropic-formatted error response.
func (h *OpenAIGatewayHandler) recoverAnthropicMessagesPanic(c *gin.Context, streamStarted *bool) {
	recovered := recover()
	if recovered == nil {
		return
	}

	started := streamStarted != nil && *streamStarted
	requestLogger(c, "handler.openai_gateway.messages").Error(
		"openai.messages_panic_recovered",
		zap.Bool("stream_started", started),
		zap.Any("panic", recovered),
		zap.ByteString("stack", debug.Stack()),
	)
	if !started {
		h.anthropicErrorResponse(c, http.StatusInternalServerError, "api_error", "Internal server error")
	}
}

func (h *OpenAIGatewayHandler) ensureResponsesDependencies(c *gin.Context, reqLog *zap.Logger) bool {
	missing := h.missingResponsesDependencies()
	if len(missing) == 0 {
		return true
	}

	if reqLog == nil {
		reqLog = requestLogger(c, "handler.openai_gateway.responses")
	}
	reqLog.Error("openai.handler_dependencies_missing", zap.Strings("missing_dependencies", missing))

	if c != nil && c.Writer != nil && !c.Writer.Written() {
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"error": gin.H{
				"type":    "api_error",
				"message": "Service temporarily unavailable",
			},
		})
	}
	return false
}

func (h *OpenAIGatewayHandler) missingResponsesDependencies() []string {
	missing := make([]string, 0, 5)
	if h == nil {
		return append(missing, "handler")
	}
	if h.gatewayService == nil {
		missing = append(missing, "gatewayService")
	}
	if h.billingCacheService == nil {
		missing = append(missing, "billingCacheService")
	}
	if h.apiKeyService == nil {
		missing = append(missing, "apiKeyService")
	}
	if h.concurrencyHelper == nil || h.concurrencyHelper.concurrencyService == nil {
		missing = append(missing, "concurrencyHelper")
	}
	return missing
}

func attachOpenAITimingBreakdownFromContext(c *gin.Context, result *service.OpenAIForwardResult) {
	if c == nil || result == nil {
		return
	}
	if ms, ok := getContextInt64(c, service.OpsAuthLatencyMsKey); ok {
		value := int(ms)
		result.AuthLatencyMs = &value
	}
	if ms, ok := getContextInt64(c, service.OpsRoutingLatencyMsKey); ok {
		value := int(ms)
		result.RoutingLatencyMs = &value
	}
	if ms, ok := getContextInt64(c, service.OpsGatewayPrepareLatencyMsKey); ok {
		value := int(ms)
		result.GatewayPrepareMs = &value
	}
	if ms, ok := getContextInt64(c, service.OpsUpstreamLatencyMsKey); ok {
		value := int(ms)
		result.UpstreamLatencyMs = &value
	}
	if result.FirstByteMs == nil && !result.OpenAIWSMode {
		if ms, ok := getContextInt64(c, service.OpsFirstByteLatencyMsKey); ok {
			value := int(ms)
			result.FirstByteMs = &value
		}
	}
	if result.FirstTokenMs == nil && !result.OpenAIWSMode {
		if ms, ok := getContextInt64(c, service.OpsTimeToFirstTokenMsKey); ok {
			value := int(ms)
			result.FirstTokenMs = &value
		}
	}
	if result.StreamFirstEventMs == nil && !result.OpenAIWSMode {
		if ms, ok := getContextInt64(c, service.OpsStreamFirstEventLatencyMsKey); ok {
			value := int(ms)
			result.StreamFirstEventMs = &value
		}
	}
}

func getContextInt64(c *gin.Context, key string) (int64, bool) {
	if c == nil || key == "" {
		return 0, false
	}
	v, ok := c.Get(key)
	if !ok {
		return 0, false
	}
	switch t := v.(type) {
	case int64:
		return t, true
	case int:
		return int64(t), true
	case int32:
		return int64(t), true
	case float64:
		return int64(t), true
	default:
		return 0, false
	}
}

func setContextLatencyMsIfAbsent(c *gin.Context, key string, value int64) {
	if c == nil || value < 0 {
		return
	}
	if _, ok := getContextInt64(c, key); ok {
		return
	}
	service.SetOpsLatencyMs(c, key, value)
}

func attachOpenAIImageRouteTimingBreakdownFromContext(c *gin.Context, result *service.OpenAIForwardResult) {
	attachOpenAITimingBreakdownFromContext(c, result)
	if c == nil || result == nil {
		return
	}
	if result.FirstByteMs != nil {
		service.SetOpsLatencyMs(c, service.OpsFirstByteLatencyMsKey, int64(*result.FirstByteMs))
	}
	if result.FirstTokenMs != nil {
		service.SetOpsLatencyMs(c, service.OpsTimeToFirstTokenMsKey, int64(*result.FirstTokenMs))
	}
}

func (h *OpenAIGatewayHandler) submitUsageRecordTask(parentOrTask any, maybeTask ...service.UsageRecordTask) {
	var parent context.Context
	var task service.UsageRecordTask
	if ctx, ok := parentOrTask.(context.Context); ok {
		parent = ctx
		if len(maybeTask) > 0 {
			task = maybeTask[0]
		}
	} else if t, ok := parentOrTask.(service.UsageRecordTask); ok {
		task = t
	} else if t, ok := parentOrTask.(func(context.Context)); ok {
		task = service.UsageRecordTask(t)
	}
	if task == nil {
		return
	}
	task, abandon := wrapUsageRecordTaskContext(parent, task)
	if h.usageRecordWorkerPool != nil {
		if mode := h.usageRecordWorkerPool.Submit(task); mode != service.UsageRecordSubmitModeDroppedStopped {
			if mode.Dropped() {
				abandon()
			}
			return
		}
		// 池已停止（进程关停窗口）：计费任务不能静默丢失，降级为内联同步执行。
		// 显式配置的 drop/sample 溢出丢弃仍按配置语义保留。
		logger.L().With(
			zap.String("component", "handler.openai_gateway.responses"),
		).Warn("openai.usage_record_task_stopped_sync_fallback")
	}
	// 回退路径：worker 池未注入或已停止时同步执行，避免退回到无界 goroutine 模式。
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	defer func() {
		if recovered := recover(); recovered != nil {
			logger.L().With(
				zap.String("component", "handler.openai_gateway.responses"),
				zap.Any("panic", recovered),
			).Error("openai.usage_record_task_panic_recovered")
		}
	}()
	task(ctx)
}

func (h *OpenAIGatewayHandler) submitOpenAIUsageRecordTask(parent context.Context, result *service.OpenAIForwardResult, task service.UsageRecordTask) {
	// Money-critical bills never drop on pool overflow: media, search surcharge, voice.
	if result != nil && (result.ImageCount > 0 || result.VideoCount > 0 ||
		result.SearchCount > 0 || result.WebSearchCalls > 0 || result.AudioUsage != nil) {
		h.submitMandatoryUsageRecordTask(parent, task)
		return
	}
	h.submitUsageRecordTask(parent, task)
}

func (h *OpenAIGatewayHandler) submitMandatoryUsageRecordTask(parent context.Context, task service.UsageRecordTask) {
	if task == nil {
		return
	}
	task, _ = wrapUsageRecordTaskContext(parent, task)
	if h.usageRecordWorkerPool != nil {
		if mode := h.usageRecordWorkerPool.Submit(task); !mode.Dropped() {
			return
		}
		logger.L().With(
			zap.String("component", "handler.openai_gateway.usage"),
		).Warn("openai.usage_record_task_mandatory_sync_fallback")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	defer func() {
		if recovered := recover(); recovered != nil {
			logger.L().With(
				zap.String("component", "handler.openai_gateway.usage"),
				zap.Any("panic", recovered),
			).Error("openai.usage_record_task_panic_recovered")
		}
	}()
	task(ctx)
}

func (h *OpenAIGatewayHandler) acquireImageGenerationSlot(c *gin.Context, streamStarted bool) (func(), bool) {
	if h == nil || h.cfg == nil || h.imageLimiter == nil {
		return nil, true
	}
	imageConcurrency := h.cfg.Gateway.ImageConcurrency
	wait := strings.TrimSpace(imageConcurrency.OverflowMode) == config.ImageConcurrencyOverflowModeWait
	release, acquired := h.imageLimiter.Acquire(
		c.Request.Context(),
		imageConcurrency.Enabled,
		imageConcurrency.MaxConcurrentRequests,
		wait,
		time.Duration(imageConcurrency.WaitTimeoutSeconds)*time.Second,
		imageConcurrency.MaxWaitingRequests,
	)
	if acquired {
		return release, true
	}
	h.handleStreamingAwareErrorWithCode(c, http.StatusTooManyRequests, "rate_limit_error", gatewayConcurrencyLimitCode, "Image generation concurrency limit exceeded, please retry later", streamStarted, false)
	return nil, false
}

// handleConcurrencyError handles concurrency-related acquire errors.
func (h *OpenAIGatewayHandler) handleConcurrencyError(c *gin.Context, err error, slotType string, streamStarted bool) {
	err = keyAdmissionContextError(c, err)
	setKeyAdmissionRetryAfter(c, err)
	streamStarted = streamStarted || c.Writer.Written()
	var queueErr *WaitQueueFullError
	if errors.As(err, &queueErr) {
		h.handleStreamingAwareErrorDetails(c, http.StatusTooManyRequests, "rate_limit_error", gatewayQueueFullCode,
			"Too many pending requests, please retry later", waitQueueFullReason(queueErr.Scope), nil, streamStarted, false)
		return
	}
	status, errType, code, message := concurrencyErrorResponse(err, slotType)
	reason := concurrencyFailureReason(err, slotType)
	h.handleStreamingAwareErrorDetails(c, status, errType, code, message, reason, nil, streamStarted, false)
}

// shouldEmitOpenAIResponsesFailoverAsSSE keeps requested-stream errors on the
// Responses SSE contract. Before output is committed, local Sol tool capability
// mismatches retain HTTP 400, and semantic 429 retains its retry status and headers.
func shouldEmitOpenAIResponsesFailoverAsSSE(streamStarted, reqStream bool, failoverErr *service.UpstreamFailoverError) bool {
	if streamStarted {
		return true
	}
	if failoverErr != nil && failoverErr.Reason == service.OpenAIResponsesToolsUnsupportedReason {
		return false
	}
	return reqStream && (failoverErr == nil || failoverErr.StatusCode != http.StatusTooManyRequests)
}

func (h *OpenAIGatewayHandler) handleFailoverExhausted(c *gin.Context, failoverErr *service.UpstreamFailoverError, streamStarted bool) {
	if h.handleOpenAISiwcFailoverExhausted(c, failoverErr, false) {
		return
	}
	if billingGroupValidationFailure(c) != nil {
		h.handleOpenAIMultiGroupRouteUnavailable(c, streamStarted)
		return
	}
	if failoverErr == nil {
		h.handleFailoverExhaustedSimple(c, http.StatusBadGateway, streamStarted)
		return
	}
	if failoverErr.Reason == service.OpenAIAlphaSearchRejectedReason && !streamStarted {
		h.gatewayService.WriteAlphaSearchResponse(c, failoverErr.StatusCode, failoverErr.ResponseHeaders, failoverErr.ResponseBody)
		return
	}
	if failoverErr.Reason == service.OpenAIResponsesToolsUnsupportedReason {
		// No upstream request was sent for this local capability mismatch. Keep
		// the original client error without attributing it to upstream health.
		h.handleStreamingAwareError(c, failoverErr.ClientStatusCode, "invalid_request_error", failoverErr.ClientMessage, streamStarted)
		return
	}
	applyRateLimitRetryAfter(c, failoverErr, h.cfg)
	defer bindExcelImageSafetyViolation(c, failoverErr)()
	if failoverErr.IsOpenAIRequestBodyTooLarge() {
		// An operator-configured passthrough rule wins over the built-in body
		// limit mapping below. Failover on 413 exists because different
		// accounts can front proxies with different body limits, so the
		// switching itself is left intact; what the rule controls is the
		// client-facing response once failover is exhausted. Without this
		// check a 413 rule can never match on the native /responses path,
		// because the body-limit branch returns before the generic rule
		// lookup further down.
		if h.applyOpenAIFailoverPassthroughRule(c, failoverErr, streamStarted) {
			return
		}
		service.SetOpsUpstreamError(c, http.StatusRequestEntityTooLarge, service.OpenAIRequestBodyTooLargeClientMessage, "")
		h.handleStreamingAwareError(
			c,
			http.StatusRequestEntityTooLarge,
			"invalid_request_error",
			service.OpenAIRequestBodyTooLargeClientMessage,
			streamStarted,
		)
		return
	}
	if failoverErr.Reason == service.OpenAIHTTPContinuationUnsupportedReason {
		message := strings.TrimSpace(failoverErr.ClientMessage)
		if message == "" {
			message = "previous_response_id requires an OpenAI API-key account for HTTP requests"
		}
		h.handleStreamingAwareError(c, http.StatusBadRequest, "invalid_request_error", message, streamStarted)
		return
	}
	copyFailoverRequestIDs(c, failoverErr.ResponseHeaders)
	if failoverErr.Reason == service.OpenAIImagesInsufficientBalanceReason {
		message := strings.TrimSpace(failoverErr.ClientMessage)
		if message == "" {
			message = service.OpenAIImagesInsufficientBalanceMessage
		}
		service.SetOpsUpstreamError(c, failoverErr.StatusCode, message, "")
		h.handleStreamingAwareErrorDetails(c, http.StatusPaymentRequired, "upstream_error", service.OpenAIImagesInsufficientBalanceCode, message, errorReasonFailoverExhausted, buildFailoverExhaustedMetadata(failoverErr), streamStarted, false)
		return
	}
	if failoverErr.IsCredentialFailure() {
		status, message := credentialFailoverClientResponse(failoverErr)
		h.handleStreamingAwareError(c, status, "upstream_error", message, streamStarted)
		return
	}
	if message := strings.TrimSpace(failoverErr.ClientMessage); message != "" && (failoverErr.IsOpenAICapacityShed() || failoverErr.ClientStatusCode > 0) {
		status := failoverClientStatusCode(failoverErr)
		errType := "upstream_error"
		if status == http.StatusTooManyRequests {
			errType = "rate_limit_error"
		}
		service.SetOpsUpstreamError(c, failoverErr.StatusCode, message, "")
		h.handleStreamingAwareErrorWithMetadata(c, status, errType, message, errorReasonFailoverExhausted, buildFailoverExhaustedMetadata(failoverErr), streamStarted)
		return
	}
	statusCode := failoverErr.StatusCode
	clientStatusCode := failoverClientStatusCode(failoverErr)
	responseBody := failoverErr.ResponseBody
	if statusCode == http.StatusBadRequest && service.IsOpenAICompatibleModelNotFound400(responseBody) && !streamStarted {
		upstreamMsg := service.SanitizeUpstreamErrorMessage(service.ExtractUpstreamErrorMessage(responseBody))
		service.SetOpsUpstreamError(c, statusCode, upstreamMsg, "")
		service.WriteOpenAIUpstreamClientError(c, statusCode, responseBody, upstreamMsg)
		return
	}
	if service.IsOpenAISilentRefusalErrorBody(responseBody) {
		service.SetOpsUpstreamError(c, statusCode, service.OpenAISilentRefusalClientMessage(), "")
		h.handleStreamingAwareError(c, http.StatusBadGateway, "upstream_error", service.OpenAISilentRefusalClientMessage(), streamStarted)
		return
	}

	// 先检查透传规则
	if h.applyOpenAIFailoverPassthroughRule(c, failoverErr, streamStarted) {
		return
	}

	// 记录原始上游状态码，以便 ops 错误日志捕获真实的上游错误
	upstreamMsg := service.ExtractUpstreamErrorMessage(responseBody)
	service.SetOpsUpstreamError(c, statusCode, upstreamMsg, "")

	// 使用客户端可用状态进行默认映射，内部伪状态 0 统一兜底为 502。
	status, errType, errMsg := h.mapUpstreamError(clientStatusCode)
	h.handleStreamingAwareErrorWithMetadata(c, status, errType, errMsg, errorReasonFailoverExhausted, buildFailoverExhaustedMetadata(failoverErr), streamStarted)
}

// applyOpenAIFailoverPassthroughRule applies a configured error passthrough
// rule to an exhausted OpenAI failover. It reports whether a rule matched and
// the client response has been written; callers must return when it does.
//
// Rules are operator opt-in overrides, so they take precedence over the
// gateway's built-in mapping for the same upstream status, including the
// body-too-large branch that otherwise returns a fixed 413.
func (h *OpenAIGatewayHandler) applyOpenAIFailoverPassthroughRule(
	c *gin.Context,
	failoverErr *service.UpstreamFailoverError,
	streamStarted bool,
) bool {
	if h.errorPassthroughService == nil || failoverErr == nil || len(failoverErr.ResponseBody) == 0 {
		return false
	}
	rule := h.errorPassthroughService.MatchRule("openai", failoverErr.StatusCode, failoverErr.ResponseBody)
	if rule == nil {
		return false
	}

	// 内部状态 0 仍可参与规则匹配，但不能作为客户端 HTTP 状态。
	respCode := failoverClientStatusCode(failoverErr)
	if !rule.PassthroughCode && rule.ResponseCode != nil {
		respCode = *rule.ResponseCode
	}

	msg := service.ExtractUpstreamErrorMessage(failoverErr.ResponseBody)
	if !rule.PassthroughBody && rule.CustomMessage != nil {
		msg = *rule.CustomMessage
	}

	if rule.SkipMonitoring {
		c.Set(service.OpsSkipPassthroughKey, true)
	}

	h.handleStreamingAwareErrorWithMetadata(c, respCode, "upstream_error", msg, errorReasonFailoverExhausted, buildFailoverExhaustedMetadata(failoverErr), streamStarted)
	return true
}

func credentialFailoverClientResponse(failoverErr *service.UpstreamFailoverError) (int, string) {
	if failoverErr != nil && failoverErr.Reason == service.OpenAIUpstreamAccessStateReason && strings.TrimSpace(failoverErr.ClientMessage) != "" {
		status := failoverErr.ClientStatusCode
		if status <= 0 {
			status = http.StatusServiceUnavailable
		}
		return status, failoverErr.ClientMessage
	}
	if failoverErr != nil && failoverErr.Reason == service.AntigravityCredentialRejectedReason {
		return http.StatusBadGateway, service.AntigravityCredentialRejectedClientMessage
	}
	return http.StatusServiceUnavailable, service.GrokCredentialUnavailableClientMessage
}

// applyRateLimitRetryAfter forwards an upstream rate-limit cooldown hint to the
// downstream error response. Only explicit upstream 429s qualify: capacity-shed
// and generic 5xx responses advertise long windows that clients would honor by
// sleeping through a transient blip (#8560, #8938).
func applyRateLimitRetryAfter(c *gin.Context, failoverErr *service.UpstreamFailoverError, cfg *config.Config) {
	if c == nil || failoverErr == nil || failoverErr.IsOpenAICapacityShed() {
		return
	}
	service.SetUpstreamRateLimitRetryAfter(c, failoverErr.StatusCode, failoverErr.ResponseHeaders, failoverErr.ResponseBody, cfg)
}

func copyFailoverRequestIDs(c *gin.Context, headers http.Header) {
	if c == nil || headers == nil {
		return
	}
	for _, name := range []string{"X-Request-Id", "Request-Id"} {
		value := strings.TrimSpace(headers.Get(name))
		if value == "" || len(value) > 256 || strings.ContainsAny(value, "\r\n") {
			continue
		}
		c.Header(name, value)
	}
}

// handleFailoverExhaustedSimple 简化版本，用于没有响应体的情况
func (h *OpenAIGatewayHandler) handleFailoverExhaustedSimple(c *gin.Context, statusCode int, streamStarted bool) {
	status, errType, errMsg := h.mapUpstreamError(statusCode)
	service.SetOpsUpstreamError(c, statusCode, errMsg, "")
	h.handleStreamingAwareError(c, status, errType, errMsg, streamStarted)
}

func (h *OpenAIGatewayHandler) mapUpstreamError(statusCode int) (int, string, string) {
	switch statusCode {
	case 401:
		return http.StatusBadGateway, "upstream_error", "Upstream authentication failed, please contact administrator"
	case 403:
		return http.StatusBadGateway, "upstream_error", "Upstream access forbidden, please contact administrator"
	case 429:
		return http.StatusTooManyRequests, "rate_limit_error", "Upstream rate limit exceeded, please retry later"
	case 529:
		return http.StatusServiceUnavailable, "upstream_error", "Upstream service overloaded, please retry later"
	case 500, 502, 503, 504:
		return http.StatusBadGateway, "upstream_error", "Upstream service temporarily unavailable"
	default:
		return http.StatusBadGateway, "upstream_error", "Upstream request failed"
	}
}

// handleForwardRequestBodyMemoryOverload ends a request when rewriting exhausts
// local buffering capacity, without retrying or penalizing the upstream account.
func (h *OpenAIGatewayHandler) handleForwardRequestBodyMemoryOverload(c *gin.Context, err error, streamStarted bool) bool {
	if !errors.Is(err, pkghttputil.ErrRequestBodyMemoryBudget) {
		return false
	}
	// Stop compact heartbeats before inspecting or writing the response headers.
	if service.StopOpenAICompactSSEKeepaliveCommitted(c) {
		streamStarted = true
	}
	streamStarted = streamStarted || c.Writer.Written()
	if !c.Writer.Written() {
		c.Header("Retry-After", "1")
	}
	h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "service_unavailable",
		"Request body buffering capacity is exhausted; retry later", streamStarted)
	c.Abort()
	return true
}

// handleStreamingAwareError handles errors that may occur after streaming has started
func (h *OpenAIGatewayHandler) handleStreamingAwareError(c *gin.Context, status int, errType, message string, streamStarted bool) {
	h.handleStreamingAwareErrorDetails(c, status, errType, "", message, "", nil, streamStarted, false)
}

func (h *OpenAIGatewayHandler) handleStreamingAwareErrorWithCode(
	c *gin.Context,
	status int,
	errType string,
	code string,
	message string,
	streamStarted bool,
	countTowardsSLA bool,
) {
	h.handleStreamingAwareErrorDetails(c, status, errType, code, message, "", nil, streamStarted, countTowardsSLA)
}

func (h *OpenAIGatewayHandler) handleStreamingAwareErrorWithReason(c *gin.Context, status int, errType, message, reason string, streamStarted bool) {
	h.handleStreamingAwareErrorDetails(c, status, errType, "", message, reason, nil, streamStarted, false)
}

func (h *OpenAIGatewayHandler) handleStreamingAwareErrorWithMetadata(c *gin.Context, status int, errType, message, reason string, metadata gin.H, streamStarted bool) {
	h.handleStreamingAwareErrorDetails(c, status, errType, "", message, reason, metadata, streamStarted, false)
}

func (h *OpenAIGatewayHandler) handleStreamingAwareErrorDetails(
	c *gin.Context,
	status int,
	errType string,
	code string,
	message string,
	reason string,
	metadata gin.H,
	streamStarted bool,
	countTowardsSLA bool,
) {
	if service.OpenAIImageStreamErrorCommunicated(c) || generationClientCanceled(c) {
		return
	}
	// body-signal compact 心跳可能已把响应头提交为 200：先停心跳（建立
	// happens-before，接管 ResponseWriter），并升级为流内错误处理。
	if service.StopOpenAICompactSSEKeepaliveCommitted(c) {
		streamStarted = true
	}
	if streamStarted {
		if countTowardsSLA {
			service.MarkOpsStreamFailure(c, errType, code, message, status)
		} else {
			service.MarkOpsStreamError(c, errType, message, status)
		}
		// /v1/responses 的严格 SDK（Codex CLI）要求终止事件必须属于
		// response.completed/failed/incomplete/cancelled 集合。
		// 通用 `event: error` 帧不被识别为终止事件，会导致
		// "stream closed before response.completed"。
		if inboundIsResponses(c) {
			if writeResponsesFailedSSEWithDetails(c, errType, code, message, reason, metadata) {
				return
			}
		}
		// Stream already started, send error as SSE event then close.
		flusher, ok := c.Writer.(http.Flusher)
		if ok {
			errorObject := structuredErrorPayload(errType, message, reason, metadata)
			if code != "" {
				errorObject["code"] = code
			}
			applyExcelImageSafetyErrorFields(c, errorObject)
			errorEvent := "event: error\ndata: " + marshalStructuredSSEPayload(withFailoverRetryableHint(gin.H{
				"error": errorObject,
			}, metadata)) + "\n\n"
			n, err := io.WriteString(c.Writer, errorEvent)
			if err == nil && n != len(errorEvent) {
				err = io.ErrShortWrite
			}
			if err != nil {
				_ = c.Error(err)
				return
			}
			service.MarkOpenAIImageStreamErrorCommunicated(c)
			flusher.Flush()
		}
		return
	}

	// Normal case: return JSON response with proper status code.
	errorObject := structuredErrorPayload(errType, message, reason, metadata)
	if code != "" {
		errorObject["code"] = code
	}
	applyExcelImageSafetyErrorFields(c, errorObject)
	// A prepared SSE header does not commit the response; JSON errors must
	// replace it when no stream output has started.
	c.Header("Content-Type", "application/json; charset=utf-8")
	c.JSON(status, withFailoverRetryableHint(gin.H{"error": errorObject}, metadata))
}

func (h *OpenAIGatewayHandler) ensureOpenAIStreamReadErrorResponse(c *gin.Context, err error, streamStarted bool) bool {
	code, message, ok := service.OpenAIUpstreamStreamReadErrorDetails(err)
	if !ok || c == nil || c.Writer == nil || service.IsResponseCommitted(c) {
		return false
	}
	if c.Writer.Written() {
		streamStarted = true
	}
	h.handleStreamingAwareErrorWithCode(
		c, http.StatusBadGateway, "upstream_error", code, message, streamStarted, true,
	)
	return true
}

// ensureForwardErrorResponse 在 Forward 返回错误但尚未写响应时补写统一错误响应。
func (h *OpenAIGatewayHandler) ensureForwardErrorResponse(c *gin.Context, streamStarted bool) bool {
	if c == nil || c.Writer == nil {
		return false
	}
	if service.OpenAIImageStreamErrorCommunicated(c) {
		return false
	}
	if c.Request != nil && errors.Is(c.Request.Context().Err(), context.Canceled) && generationClientCanceled(c) {
		failoverClientGone(c)
		return false
	}
	// 先停 compact 心跳再读 Writer 状态，避免与心跳 goroutine 竞争。
	compactKeepaliveCommitted := service.StopOpenAICompactSSEKeepaliveCommitted(c)
	if compactKeepaliveCommitted {
		streamStarted = true
	}
	imageKeepalivePresent := service.OpenAIImagesJSONKeepalivePresent(c)
	imageKeepaliveAdjustedSize := service.OpenAIImagesJSONKeepaliveAdjustedWrittenSize(c)
	service.StopOpenAIImagesJSONKeepaliveCommitted(c)
	imageKeepalivePaddingOnly := false
	imageKeepaliveResponseWritten := false
	if imageKeepalivePresent {
		imageKeepalivePaddingOnly = imageKeepaliveAdjustedSize < 0
		imageKeepaliveResponseWritten = imageKeepaliveAdjustedSize >= 0
	}
	compactKeepaliveHasMeaningfulOutput := compactKeepaliveCommitted && service.OpenAICompactKeepaliveAdjustedWrittenSize(c) > 0
	// Compact keepalive may have committed 200 headers without writing a
	// semantic SSE event. In that case the Responses stream still needs its
	// protocol-correct terminal response.failed event.
	if (service.IsResponseCommitted(c) && (!compactKeepaliveCommitted || compactKeepaliveHasMeaningfulOutput)) || (!compactKeepaliveCommitted && imageKeepaliveResponseWritten) {
		return false
	}
	if c.Writer.Written() && !imageKeepalivePaddingOnly {
		streamStarted = true
	}
	if cause := keyAdmissionContextError(c, nil); keyAdmissionErrorCode(cause) != "" {
		h.handleConcurrencyError(c, cause, "key", streamStarted)
		return true
	}
	h.handleStreamingAwareError(c, http.StatusBadGateway, "upstream_error", "Upstream request failed", streamStarted)
	return true
}

func shouldLogOpenAIForwardFailureAsWarn(c *gin.Context, wroteFallback bool) bool {
	if wroteFallback {
		return false
	}
	if c == nil || c.Writer == nil {
		return false
	}
	return c.Writer.Written()
}

// openAIForwardErrorAlreadyCommunicated reports whether Forward returned an
// error after it had already written the upstream terminal error response to
// the client.
//
// This matters for Responses streams: upstream may return HTTP 200 with a
// non-retryable `response.failed` event (for example a policy/safety rejection).
// The service layer forwards that terminal event verbatim, then returns an
// error so the caller can log/account for the failed upstream response. The
// handler must not append its generic fallback `response.failed`, otherwise
// strict clients may see the useful upstream message replaced by "Upstream
// request failed" or receive duplicate terminal events.
func openAIForwardErrorAlreadyCommunicated(c *gin.Context, writerSizeBeforeForward int, err error) bool {
	if err == nil || c == nil || c.Writer == nil {
		return false
	}
	// 与快照同口径：排除 compact 心跳字节，避免"仅心跳写出"被误判为
	// 响应已写出（#3887）。
	if service.OpenAICompactKeepaliveAdjustedWrittenSize(c) == writerSizeBeforeForward ||
		service.OpenAIImagesJSONKeepaliveAdjustedWrittenSize(c) == writerSizeBeforeForward {
		return false
	}

	// Typed errors classify failures; only the marker proves terminal delivery.
	if service.OpenAIImageStreamErrorCommunicated(c) {
		return true
	}

	// Service-level helpers mark JSON/Data terminal error responses explicitly.
	// Once that marker is present, appending a fallback response.failed would corrupt
	// the already completed response body.
	if service.IsResponseCommitted(c) {
		return true
	}

	// If Forward wrote a non-SSE response body, treat it as the client-visible
	// terminal response regardless of the returned error string. There is no safe
	// way to append an SSE frame after an application/json body.
	contentType := strings.ToLower(strings.TrimSpace(c.Writer.Header().Get("Content-Type")))
	if !service.OpenAIImagesJSONKeepalivePresent(c) && contentType != "" && !strings.Contains(contentType, "text/event-stream") {
		return true
	}

	// cyber_policy 命中时上游原始错误体已透传给客户端（非流式 c.Data 写出 400 body，
	// 流式写出 response.failed 事件），不能再让 ensureForwardErrorResponse 追加
	// fallback —— 否则在已写出的完整响应尾部追加 SSE（responses 端点尾随
	// response.failed、chat 端点尾随 event:error），污染响应体。Size 已变化证明响应确已写出。
	if service.GetOpsCyberPolicy(c) != nil {
		return true
	}

	msg := strings.TrimSpace(err.Error())
	for _, prefix := range []string{
		"upstream response failed:",
		"non-streaming openai protocol error:",
	} {
		if strings.HasPrefix(msg, prefix) {
			return true
		}
	}
	return false
}

func openAIForwardMayFailover(c *gin.Context, writerSizeBeforeForward int, failoverErr *service.UpstreamFailoverError) bool {
	if c == nil || c.Writer == nil || !openAISiwcFailureMayRetry(c, failoverErr) {
		return false
	}
	if service.OpenAICompactKeepaliveAdjustedWrittenSize(c) == writerSizeBeforeForward {
		return true
	}
	return failoverErr != nil && failoverErr.SafeToFailoverAfterWrite
}

func openAIRequestAllowsFailoverReplay(c *gin.Context) bool {
	if c == nil || c.Request == nil {
		return false
	}
	return !failoverClientGone(c)
}

func openAIFirstOutputFailoverExhausted(failoverErr *service.UpstreamFailoverError, switchCount *int) bool {
	if failoverErr == nil || !failoverErr.SafeToFailoverAfterWrite || switchCount == nil {
		return false
	}
	if *switchCount >= maxOpenAIFirstOutputTimeoutSwitches {
		return true
	}
	*switchCount = *switchCount + 1
	return false
}

func logOpenAIAccountSelectFailure(c *gin.Context, reqLog *zap.Logger, message string, decision service.OpenAIAccountScheduleDecision, err error, excludedAccountCount int) {
	service.SetOpsOpenAIAccountSelectFailure(c, decision, err, excludedAccountCount)
	if reqLog == nil {
		return
	}
	fields := []zap.Field{
		zap.Int("excluded_account_count", excludedAccountCount),
		zap.String("layer", decision.Layer),
		zap.Int("candidate_count", decision.CandidateCount),
		zap.Int("top_k", decision.TopK),
		zap.Float64("load_skew", decision.LoadSkew),
		zap.Bool("warm_pool_tried", decision.WarmPoolTried),
		zap.Int("warm_pool_candidate_count", decision.WarmPoolCandidateCount),
	}
	if err != nil {
		fields = append(fields, zap.Error(err))
	}
	if decision.FailureReason != "" {
		fields = append(fields, zap.String("failure_reason", decision.FailureReason))
	} else if err != nil && errors.Is(err, service.ErrNoAvailableAccounts) {
		fields = append(fields, zap.String("failure_reason", "no_available_accounts"))
	}
	if decision.FailureDetail != "" {
		fields = append(fields, zap.String("failure_detail", decision.FailureDetail))
	} else if err != nil && errors.Is(err, service.ErrNoAvailableAccounts) {
		fields = append(fields, zap.String("failure_detail", strings.TrimSpace(err.Error())))
	}
	reqLog.Warn(message, fields...)
}

func (h *OpenAIGatewayHandler) resolveOpenAINoAvailableAccountMessage(
	ctx context.Context,
	groupID *int64,
	requestedModel string,
	decision service.OpenAIAccountScheduleDecision,
	err error,
	exposeScheduling bool,
) string {
	if h.gatewayService.HideGroupNameInErrors(ctx) || h.settingService.OpenAIHideGroupNameInErrors(ctx) {
		if service.ChannelModelRestrictionClientMessage(err) != "" || decision.FailureReason == "channel_model_restricted" || decision.FailureReason == "model_unsupported" {
			return fmt.Sprintf("当前分组不支持 %s 模型", strings.TrimSpace(requestedModel))
		}
		return "当前分组无可用账号"
	}
	if msg := service.ChannelModelRestrictionClientMessage(err); strings.TrimSpace(msg) != "" {
		return msg
	}
	if h != nil && h.gatewayService != nil {
		if msg := h.gatewayService.ResolveNoAvailableAccountClientMessage(ctx, groupID, requestedModel); strings.TrimSpace(msg) != "" {
			return msg
		}
	}
	message := buildOpenAIAccountSelectClientMessage(decision, err)
	if strings.TrimSpace(message) != "" {
		return message
	}
	if exposeScheduling {
		return message
	}
	return "Service temporarily unavailable"
}

func buildOpenAIAccountSelectClientMessage(decision service.OpenAIAccountScheduleDecision, err error) string {
	detail := strings.TrimSpace(decision.FailureDetail)
	if detail != "" {
		return detail
	}
	reason := strings.TrimSpace(decision.FailureReason)
	if reason != "" {
		return reason
	}
	if err != nil {
		if detail = strings.TrimSpace(err.Error()); detail != "" {
			return detail
		}
	}
	return "Service temporarily unavailable"
}

// errorResponse returns OpenAI API format error response
func (h *OpenAIGatewayHandler) errorResponse(c *gin.Context, status int, errType, message string) {
	h.errorResponseWithReason(c, status, errType, message, "")
}

func (h *OpenAIGatewayHandler) errorResponseWithReason(c *gin.Context, status int, errType, message, reason string) {
	h.errorResponseWithMetadata(c, status, errType, message, reason, nil)
}

func (h *OpenAIGatewayHandler) errorResponseWithMetadata(c *gin.Context, status int, errType, message, reason string, metadata gin.H) {
	// body-signal compact 心跳可能已把响应头提交为 200：JSON 错误体会与已
	// 提交的 SSE 流交错，必须降级为 response.failed 终止事件（#3887）。
	if service.StopOpenAICompactSSEKeepaliveCommitted(c) {
		service.MarkOpsStreamError(c, errType, message, status)
		if writeResponsesFailedSSE(c, errType, message) {
			return
		}
	}
	if !c.Writer.Written() {
		c.Header("Content-Type", "application/json; charset=utf-8")
	}
	c.JSON(status, gin.H{
		"error": structuredErrorPayload(errType, message, reason, metadata),
	})
}

// openAICompactKeepaliveInterval 复用流式 keepalive 配置作为 compact 下游
// 心跳间隔；0 表示禁用（与流式路径语义一致）。
func (h *OpenAIGatewayHandler) openAICompactKeepaliveInterval() time.Duration {
	if h.cfg == nil || h.cfg.Gateway.StreamKeepaliveInterval <= 0 {
		return 0
	}
	return time.Duration(h.cfg.Gateway.StreamKeepaliveInterval) * time.Second
}

func setOpenAIClientTransportHTTP(c *gin.Context) {
	service.SetOpenAIClientTransport(c, service.OpenAIClientTransportHTTP)
}

func setOpenAIClientTransportWS(c *gin.Context) {
	service.SetOpenAIClientTransport(c, service.OpenAIClientTransportWS)
}

func ensureOpenAIPoolModeSessionHash(sessionHash string, account *service.Account) string {
	if sessionHash != "" || account == nil || !account.IsPoolMode() {
		return sessionHash
	}
	// 为当前请求生成一次性粘性会话键，确保同账号重试不会重新负载均衡到其他账号。
	return "openai-pool-retry-" + uuid.NewString()
}

func openAIWSIngressFallbackSessionSeed(userID, apiKeyID int64, groupID *int64) string {
	gid := int64(0)
	if groupID != nil {
		gid = *groupID
	}
	return fmt.Sprintf("openai_ws_ingress:%d:%d:%d", gid, userID, apiKeyID)
}

func isOpenAIWSUpgradeRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket") {
		return false
	}
	return strings.Contains(strings.ToLower(strings.TrimSpace(r.Header.Get("Connection"))), "upgrade")
}

// blockedModelAllowlistCandidate 对全部候选模型逐一校验分组白名单，返回第一个
// 未命中的值（全部命中或白名单未开启返回空串）。WS 帧与 HTTP 请求体共用该
// 规则：重复 model 键/大小写变体可能被上游按末值绑定，任一未命中即拒绝。
func blockedModelAllowlistCandidate(group *service.Group, candidates []string) string {
	if group == nil || !group.ModelAllowlistEnabled() {
		return ""
	}
	for _, candidate := range candidates {
		if !group.ModelAllowlist.Allows(candidate) {
			return candidate
		}
	}
	return ""
}

func closeOpenAIClientWS(conn *coderws.Conn, status coderws.StatusCode, reason string) {
	if conn == nil {
		return
	}
	reason = strings.TrimSpace(reason)
	if len(reason) > 120 {
		reason = reason[:120]
		for !utf8.ValidString(reason) {
			reason = reason[:len(reason)-1]
		}
	}
	_ = conn.Close(status, reason)
	_ = conn.CloseNow()
}

func openAIWSNextAttemptMessage(current, retryPayload []byte, retryCurrentTurn bool) ([]byte, bool) {
	if !retryCurrentTurn {
		return append([]byte(nil), current...), true
	}
	if len(retryPayload) == 0 {
		return nil, false
	}
	return append([]byte(nil), retryPayload...), true
}

func closeOpenAIWSFailoverExhausted(c *gin.Context, conn *coderws.Conn, failoverErr *service.UpstreamFailoverError) {
	intendedStatus := http.StatusBadGateway
	errorType := "upstream_error"
	errorCode := "upstream_ws_failover_exhausted"
	message := "upstream websocket proxy failed"
	closeStatus := coderws.StatusInternalError

	if failoverErr != nil {
		if reason := strings.TrimSpace(string(failoverErr.Reason)); reason != "" {
			errorCode = reason
		}
		if failoverErr.Stage == service.GatewayFailureStageAccountAuth {
			intendedStatus = http.StatusServiceUnavailable
			errorType = "api_error"
			message = service.GrokCredentialUnavailableClientMessage
			closeStatus = coderws.StatusTryAgainLater
		} else {
			switch failoverErr.StatusCode {
			case http.StatusTooManyRequests:
				intendedStatus = http.StatusTooManyRequests
				errorType = "rate_limit_error"
				message = "upstream rate limit exceeded, please retry later"
				closeStatus = coderws.StatusTryAgainLater
			case 529, http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
				intendedStatus = failoverErr.StatusCode
				message = "upstream service temporarily unavailable"
				closeStatus = coderws.StatusTryAgainLater
			case http.StatusUnauthorized, http.StatusForbidden:
				intendedStatus = failoverErr.StatusCode
				errorType = "authentication_error"
				message = "upstream websocket authentication failed"
				closeStatus = coderws.StatusPolicyViolation
			}
		}
	}

	if _, upstreamMessage := service.OpenAIWSClientUpstreamError(failoverErr); upstreamMessage != "" {
		message = upstreamMessage
	}
	service.MarkOpsStreamFailure(c, errorType, errorCode, message, intendedStatus)
	closeOpenAIClientWS(conn, closeStatus, message)
}

func writeContentModerationWSError(ctx context.Context, conn *coderws.Conn, decision *service.ContentModerationDecision) {
	if conn == nil || decision == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	message := strings.TrimSpace(decision.Message)
	if message == "" {
		message = "content moderation blocked this request"
	}
	payload, err := json.Marshal(gin.H{
		"event_id": "evt_content_moderation_blocked",
		"type":     "error",
		"error": gin.H{
			"type":    "invalid_request_error",
			"code":    contentModerationErrorCode(decision),
			"message": message,
		},
	})
	if err != nil {
		payload = []byte(`{"event_id":"evt_content_moderation_blocked","type":"error","error":{"type":"invalid_request_error","code":"content_policy_violation","message":"content moderation blocked this request"}}`)
	}
	writeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_ = conn.Write(writeCtx, coderws.MessageText, payload)
}

// writeCyberSessionBlockedWSError sends an error frame telling the client this
// session is blocked by the cyber session block (F5a) before closing.
func writeCyberSessionBlockedWSError(ctx context.Context, conn *coderws.Conn) {
	if conn == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	payload, err := json.Marshal(gin.H{
		"event_id": "evt_cyber_session_blocked",
		"type":     "error",
		"error": gin.H{
			"type":    "permission_error",
			"code":    "session_blocked_by_cyber_policy",
			"message": cyberSessionBlockedClientMsg,
		},
	})
	if err != nil {
		payload = []byte(`{"event_id":"evt_cyber_session_blocked","type":"error","error":{"type":"permission_error","code":"session_blocked_by_cyber_policy","message":"This session is blocked by cyber-security policy, please start a new session"}}`)
	}
	writeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_ = conn.Write(writeCtx, coderws.MessageText, payload)
}

// cyberPolicyRecordedKey guards against double-firing recordCyberPolicyIfMarked
// within one request (e.g. in a retry/failover loop).
const cyberPolicyRecordedKey = "ops_cyber_recorded"

// cyberPolicyOpsErrorMeta carries request-scoped fields captured outside the
// async goroutine for building the cyber ops_error_logs entry.
type cyberPolicyOpsErrorMeta struct {
	RequestID       string
	ClientRequestID string
	Platform        string
	Model           string
	RequestPath     string
	Stream          bool
	InboundEndpoint string
	UserAgent       string
	APIKeyPrefix    string
	UserID          int64
	APIKeyID        int64
	AccountID       int64
	GroupID         *int64
	ClientIP        string
	CreatedAt       time.Time
	SessionBlockKey string
}

// buildCyberPolicyOpsErrorEntry builds the ops_error_logs entry for an upstream
// cyber_policy hit. StatusCode mirrors what the codex client actually received
// (400 non-stream / 200 stream), per F6.
func buildCyberPolicyOpsErrorEntry(meta cyberPolicyOpsErrorMeta, mark *service.CyberPolicyMark) *service.OpsInsertErrorLogInput {
	rt := int16(service.RequestTypeCyberBlocked)
	entry := &service.OpsInsertErrorLogInput{
		RequestID:         meta.RequestID,
		ClientRequestID:   meta.ClientRequestID,
		Platform:          meta.Platform,
		Model:             meta.Model,
		RequestPath:       meta.RequestPath,
		Stream:            meta.Stream,
		InboundEndpoint:   meta.InboundEndpoint,
		RequestType:       &rt,
		UserAgent:         meta.UserAgent,
		APIKeyPrefix:      meta.APIKeyPrefix,
		ErrorPhase:        "request",
		ErrorType:         "cyber_policy",
		Severity:          "P3",
		StatusCode:        mark.UpstreamStatus,
		IsBusinessLimited: true,
		ErrorMessage:      "cyber_policy: " + mark.Message,
		// 原始 body 直接入队；ops service 落库前统一走 sanitizeErrorBodyForStorage 脱敏与截断。
		ErrorBody:   mark.Body,
		ErrorSource: "upstream_http",
		ErrorOwner:  "provider",
		CreatedAt:   meta.CreatedAt,
	}
	if meta.UserID > 0 {
		entry.UserID = &meta.UserID
	}
	if meta.APIKeyID > 0 {
		entry.APIKeyID = &meta.APIKeyID
	}
	if meta.AccountID > 0 {
		entry.AccountID = &meta.AccountID
	}
	entry.GroupID = meta.GroupID
	if meta.ClientIP != "" {
		entry.ClientIP = &meta.ClientIP
	}
	return entry
}

// 双语单串：网关客户端面向中英用户，且本错误无 i18n 协商通道。
const cyberSessionBlockedClientMsg = "该会话已被网络安全策略屏蔽，请开启新会话 / This session is blocked by cyber-security policy, please start a new session"

// buildCyberSessionBlockedOpsEntry builds the ops_error_logs entry for a request
// rejected locally by the cyber session block (F5a). Distinct error_type from
// upstream `cyber_policy`; never feeds moderation logs / violation counting
// (the request never reached upstream — see spec).
func buildCyberSessionBlockedOpsEntry(meta cyberPolicyOpsErrorMeta) *service.OpsInsertErrorLogInput {
	rt := int16(service.RequestTypeCyberBlocked)
	entry := &service.OpsInsertErrorLogInput{
		RequestID:         meta.RequestID,
		ClientRequestID:   meta.ClientRequestID,
		Platform:          meta.Platform,
		Model:             meta.Model,
		RequestPath:       meta.RequestPath,
		Stream:            meta.Stream,
		InboundEndpoint:   meta.InboundEndpoint,
		RequestType:       &rt,
		UserAgent:         meta.UserAgent,
		APIKeyPrefix:      meta.APIKeyPrefix,
		ErrorPhase:        "request",
		ErrorType:         "cyber_policy_session_blocked",
		Severity:          "P3",
		StatusCode:        http.StatusForbidden,
		IsBusinessLimited: true,
		ErrorMessage:      "cyber_policy_session_blocked: request rejected locally by session block",
		ErrorSource:       "gateway_local",
		ErrorOwner:        "platform",
		CreatedAt:         meta.CreatedAt,
		// AccountID 有意不设：请求在账号选择前即被拒绝。
	}
	if meta.SessionBlockKey != "" {
		entry.ErrorBody = "session_block_key=" + meta.SessionBlockKey
	}
	if meta.UserID > 0 {
		entry.UserID = &meta.UserID
	}
	if meta.APIKeyID > 0 {
		entry.APIKeyID = &meta.APIKeyID
	}
	entry.GroupID = meta.GroupID
	if meta.ClientIP != "" {
		entry.ClientIP = &meta.ClientIP
	}
	return entry
}

// cyberSessionBlockFormat selects the per-endpoint error envelope for a locally
// blocked session (用户决策：兼容路径各自格式).
type cyberSessionBlockFormat int

const (
	cyberBlockFormatResponses cyberSessionBlockFormat = iota
	cyberBlockFormatChat
	cyberBlockFormatAnthropic
)

// rejectIfCyberSessionBlocked checks the session-block table BEFORE account
// selection. Returns true when the request was rejected (response already
// written + ops entry enqueued). Fail-open: disabled switch / empty key /
// store error → false.
func (h *OpenAIGatewayHandler) rejectIfCyberSessionBlocked(c *gin.Context, apiKey *service.APIKey, body []byte, model string, format cyberSessionBlockFormat) bool {
	if h == nil || h.gatewayService == nil || apiKey == nil {
		return false
	}
	// 开关默认关：先走 ~ns 级缓存开关检查，再付出 key 派生(gjson+sha256)成本。
	if enabled, _ := h.gatewayService.CyberSessionBlockRuntime(c.Request.Context()); !enabled {
		return false
	}
	key := h.findBlockedCyberSessionForAPIKey(c, apiKey, body)
	if key == "" {
		return false
	}
	// body-signal compact 心跳可能已把响应头提交为 200（cyber 检查在用户槽位
	// 长等待之后执行）：以 response.failed 终止事件回传；未提交时停拍后照常
	// 写 JSON（#3887）。
	if service.StopOpenAICompactSSEKeepaliveCommitted(c) {
		service.MarkOpsStreamError(c, "permission_error", cyberSessionBlockedClientMsg, http.StatusForbidden)
		if writeResponsesFailedSSE(c, "permission_error", cyberSessionBlockedClientMsg) {
			h.enqueueCyberSessionBlockedOpsEntry(c, apiKey, model, key)
			return true
		}
	}
	switch format {
	case cyberBlockFormatAnthropic:
		c.JSON(http.StatusForbidden, gin.H{"type": "error", "error": gin.H{
			"type":    "permission_error",
			"message": cyberSessionBlockedClientMsg,
		}})
	default: // cyberBlockFormatResponses 与 cyberBlockFormatChat：同构的 OpenAI error envelope
		c.JSON(http.StatusForbidden, gin.H{"error": gin.H{
			"type":    "permission_error",
			"code":    "session_blocked_by_cyber_policy",
			"message": cyberSessionBlockedClientMsg,
		}})
	}
	h.enqueueCyberSessionBlockedOpsEntry(c, apiKey, model, key)
	return true
}

func buildCyberSessionBlock(apiKeyID int64, c *gin.Context, body []byte) service.CyberSessionBlock {
	block := service.CyberSessionBlock{APIKeyID: apiKeyID}
	if key := service.CyberSessionExplicitBlockKey(apiKeyID, c, body); key != "" {
		block.Keys = append(block.Keys, key)
	}
	transcriptBlocks := service.CyberSessionTranscriptBlocks(apiKeyID, body)
	for _, transcript := range transcriptBlocks {
		block.Keys = append(block.Keys, transcript.Key)
		block.TranscriptLengths = append(block.TranscriptLengths, transcript.Length)
	}
	if len(transcriptBlocks) > 0 {
		block.ScopeKey = cyberSessionScopeKey(apiKeyID, c)
	}
	return block
}

func findBlockedCyberSessionKey(ctx context.Context, gatewayService *service.OpenAIGatewayService, apiKeyID int64, c *gin.Context, body []byte) string {
	if gatewayService == nil {
		return ""
	}
	clientIP, userAgent := "", ""
	if c != nil {
		clientIP = strings.TrimSpace(ip.GetClientIP(c))
		userAgent = c.GetHeader("User-Agent")
	}
	return gatewayService.FindCyberSessionBlockedForRequest(ctx, apiKeyID, c, body, clientIP, userAgent)
}

func cyberSessionScopeKey(apiKeyID int64, c *gin.Context) string {
	if c == nil {
		return ""
	}
	return service.CyberSessionScopeKey(apiKeyID, strings.TrimSpace(ip.GetClientIP(c)), c.GetHeader("User-Agent"))
}

// enqueueCyberSessionBlockedOpsEntry captures request meta and enqueues the
// ops_error_logs entry for a locally blocked request.
func (h *OpenAIGatewayHandler) enqueueCyberSessionBlockedOpsEntry(c *gin.Context, apiKey *service.APIKey, model string, sessionBlockKey string) {
	if h.opsService == nil {
		return
	}
	// The dedicated cyber_session_blocked entry owns Ops semantics for this
	// request; suppress the generic middleware record of the same 403 response.
	c.Set(opsDedicatedErrorRecordedKey, true)
	meta := cyberPolicyOpsErrorMeta{Model: model, InboundEndpoint: GetInboundEndpoint(c), CreatedAt: time.Now(), SessionBlockKey: sessionBlockKey}
	meta.RequestID = c.Writer.Header().Get("X-Request-Id")
	if c.Request != nil && c.Request.URL != nil {
		meta.RequestPath = c.Request.URL.Path
	}
	if v, ok := c.Get(opsStreamKey); ok {
		if b, ok := v.(bool); ok {
			meta.Stream = b
		}
	}
	requestCtx := context.Background()
	if c.Request != nil {
		requestCtx = c.Request.Context()
	}
	meta.Platform = resolveOpsPlatform(requestCtx, apiKey, guessPlatformFromPath(meta.RequestPath))
	if c.Request != nil {
		meta.ClientRequestID, _ = c.Request.Context().Value(ctxkey.ClientRequestID).(string)
		meta.UserAgent = c.GetHeader("User-Agent")
		meta.ClientIP = strings.TrimSpace(ip.GetClientIP(c))
	}
	meta.APIKeyID = apiKey.ID
	meta.GroupID = apiKey.GroupID
	meta.APIKeyPrefix = keyPrefix(apiKey.Key, 8)
	if apiKey.User != nil {
		meta.UserID = apiKey.User.ID
	}
	enqueueOpsErrorLog(h.opsService, buildCyberSessionBlockedOpsEntry(meta))
}

// recordCyberPolicyIfMarked 在 gateway forward 返回后检查 cyber 标记，异步写风控日志/邮件，
// 并在 forward 返回错误时写一条 tokens=0 用量行。标记由 gateway 服务层在透传 cyber 后设置；
// 当前请求已发给用户，本方法只做事后记录，不影响响应。forwardErrored 为 true 时才写用量行，
// 避免与正常 RecordUsage(forward 成功路径)重复。每请求至多记录一次。
func (h *OpenAIGatewayHandler) recordCyberPolicyIfMarked(c *gin.Context, apiKey *service.APIKey, account *service.Account, subscription *service.UserSubscription, model string, forwardErrored bool, cyberBlockBody []byte, channelFields service.ChannelUsageFields, requestPayloadHash string) {
	mark := service.GetOpsCyberPolicy(c)
	if mark == nil {
		return
	}
	if c.GetBool(cyberPolicyRecordedKey) {
		return
	}
	c.Set(cyberPolicyRecordedKey, true)
	model = clientRequestedModel(c, model)

	requestID := c.Writer.Header().Get("X-Request-Id")
	var userID, apiKeyID int64
	var userEmail, apiKeyName, groupName string
	var groupID *int64
	if apiKey != nil {
		apiKeyID = apiKey.ID
		apiKeyName = apiKey.Name
		groupID = apiKey.GroupID
		if apiKey.User != nil {
			userID = apiKey.User.ID
			userEmail = apiKey.User.Email
		}
		if apiKey.Group != nil {
			groupName = apiKey.Group.Name
		}
	}
	inboundEndpoint := GetInboundEndpoint(c)
	upstreamEndpoint := ""
	var accountID int64
	if account != nil {
		accountID = account.ID
		upstreamEndpoint = resolveOpenAIUpstreamEndpoint(c, account, nil)
	}
	stream := false
	if v, ok := c.Get(opsStreamKey); ok {
		if b, ok := v.(bool); ok {
			stream = b
		}
	}
	cmSvc := h.contentModerationService
	gwSvc := h.gatewayService
	opsSvc := h.opsService
	apiKeySvc := h.apiKeyService
	requestPath := ""
	if c.Request != nil && c.Request.URL != nil {
		requestPath = c.Request.URL.Path
	}
	requestCtx := context.Background()
	if c.Request != nil {
		requestCtx = c.Request.Context()
	}
	platform := resolveOpsPlatform(requestCtx, apiKey, guessPlatformFromPath(requestPath))
	var clientRequestID, userAgent, clientIPStr string
	if c.Request != nil {
		clientRequestID, _ = c.Request.Context().Value(ctxkey.ClientRequestID).(string)
		userAgent = c.GetHeader("User-Agent")
		clientIPStr = strings.TrimSpace(ip.GetClientIP(c))
	}
	// 提前拍成标量，避免在下方 goroutine 内访问 gin.Context。
	sessionID := service.ExtractClientSessionID(c)
	nativeCompactionV2 := service.IsOpenAINativeCompactionV2(c)
	apiKeyPrefix := ""
	if apiKey != nil {
		apiKeyPrefix = keyPrefix(apiKey.Key, 8)
	}
	opsMeta := cyberPolicyOpsErrorMeta{
		RequestID:       requestID,
		ClientRequestID: clientRequestID,
		Platform:        platform,
		Model:           model,
		RequestPath:     requestPath,
		Stream:          stream,
		InboundEndpoint: inboundEndpoint,
		UserAgent:       userAgent,
		APIKeyPrefix:    apiKeyPrefix,
		UserID:          userID,
		APIKeyID:        apiKeyID,
		AccountID:       accountID,
		GroupID:         groupID,
		ClientIP:        clientIPStr,
		CreatedAt:       time.Now(),
	}
	cyberLogOnly := h.cyberPolicyLogOnly(c, apiKey)
	if gwSvc != nil && apiKey != nil && !cyberLogOnly {
		block := buildCyberSessionBlock(apiKey.ID, c, cyberBlockBody)
		if len(block.Keys) > 0 {
			blockCtx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			gwSvc.MarkCyberSessionBlocked(blockCtx, block)
			cancel()
		}
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if cmSvc != nil {
			cmSvc.RecordCyberPolicyEvent(ctx, service.CyberPolicyRecordInput{
				LogOnly:         cyberLogOnly,
				RequestID:       requestID,
				UserID:          userID,
				UserEmail:       userEmail,
				APIKeyID:        apiKeyID,
				APIKeyName:      apiKeyName,
				GroupID:         groupID,
				GroupName:       groupName,
				Endpoint:        inboundEndpoint,
				Model:           model,
				UpstreamMessage: mark.Message,
				UpstreamBody:    mark.Body,
				UpstreamStatus:  mark.UpstreamStatus,
				UpstreamInTok:   mark.UpstreamInTok,
				UpstreamOutTok:  mark.UpstreamOutTok,
			})
		}
		if forwardErrored && gwSvc != nil {
			gwSvc.RecordCyberPolicyUsageLog(ctx, service.CyberPolicyUsageInput{
				APIKey:             apiKey,
				Account:            account,
				Subscription:       subscription,
				RequestID:          requestID,
				Model:              model,
				Stream:             stream,
				InputTokens:        mark.UpstreamInTok,
				OutputTokens:       mark.UpstreamOutTok,
				InboundEndpoint:    inboundEndpoint,
				UpstreamEndpoint:   upstreamEndpoint,
				UserAgent:          userAgent,
				IPAddress:          clientIPStr,
				SessionID:          sessionID,
				RequestPayloadHash: requestPayloadHash,
				APIKeyService:      apiKeySvc,
				NativeCompactionV2: nativeCompactionV2,
				ChannelUsageFields: channelFields,
			})
		}
		if opsSvc != nil {
			enqueueOpsErrorLog(opsSvc, buildCyberPolicyOpsErrorEntry(opsMeta, mark))
		}
	}()
}

// clearCyberPolicyTurnState resets the cyber mark and recorded guard after a
// logical WS turn has finished.
func clearCyberPolicyTurnState(c *gin.Context) {
	clearCyberPolicyAttemptState(c, true)
}

func clearCyberPolicyAttemptState(c *gin.Context, resetRecorded bool) {
	if c == nil {
		return
	}
	service.ClearOpsCyberPolicy(c)
	if resetRecorded {
		c.Set(cyberPolicyRecordedKey, false)
	}
}

func summarizeWSCloseErrorForLog(err error) (string, string) {
	if err == nil {
		return "-", "-"
	}
	statusCode := coderws.CloseStatus(err)
	if statusCode == -1 {
		return "-", "-"
	}
	closeStatus := fmt.Sprintf("%d(%s)", int(statusCode), statusCode.String())
	closeReason := "-"
	var closeErr coderws.CloseError
	if errors.As(err, &closeErr) {
		reason := strings.TrimSpace(closeErr.Reason)
		if reason != "" {
			closeReason = reason
		}
	}
	return closeStatus, closeReason
}
