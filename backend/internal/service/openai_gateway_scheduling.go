package service

// 本文件由 openai_gateway_service.go 纯移动拆分而来：粘性会话哈希、账号选择与
// 负载感知调度、配额自动暂停判定、并发槽位获取。仅做代码搬迁，无任何行为变更。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/xai"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const (
	openCodeSessionAffinityHeader = "X-Session-Affinity"
	openCodeSessionIDHeader       = "X-Session-Id"
	openCodeNativeSessionHeader   = "X-OpenCode-Session"
	codeBuddyConversationHeader   = "X-Conversation-ID"
)

var explicitOpenAIHeaderSessionNames = []string{
	"session-id",
	"session_id",
	"conversation_id",
	openCodeSessionAffinityHeader,
	openCodeSessionIDHeader,
	openCodeNativeSessionHeader,
	codeBuddyConversationHeader,
}

// explicitOpenAIHeaderSessionID resolves stable conversation identifiers sent
// by OpenAI-compatible clients. Keep this list limited to session-scoped
// fields: request/message IDs rotate every turn and would defeat sticky routing
// and upstream prompt caching.
func explicitOpenAIHeaderSessionID(c *gin.Context) string {
	if c == nil {
		return ""
	}

	for _, header := range explicitOpenAIHeaderSessionNames {
		if sessionID := strings.TrimSpace(c.GetHeader(header)); sessionID != "" {
			return sessionID
		}
	}
	return ""
}

// ExtractSessionID extracts the raw session ID from headers or body without hashing.
// Used by ForwardAsAnthropic to pass as prompt_cache_key for upstream cache.
func (s *OpenAIGatewayService) ExtractSessionID(c *gin.Context, body []byte) string {
	return explicitOpenAIRequestSessionID(c, body)
}

func explicitOpenAISessionID(c *gin.Context, body []byte) string {
	if c == nil {
		return ""
	}

	sessionID := explicitOpenAIHeaderSessionID(c)
	if sessionID == "" && len(body) > 0 {
		sessionID = strings.TrimSpace(openAIRequestPayloadView(body).Get("prompt_cache_key").String())
	}
	return sessionID
}

// openAIRequestPayloadView unwraps Responses WebSocket event envelopes while
// leaving ordinary HTTP objects untouched even when they contain a response
// field for another purpose.
func openAIRequestPayloadView(body []byte) gjson.Result {
	root := parseRawJSONView(body)
	eventType := strings.ToLower(strings.TrimSpace(root.Get("type").String()))
	if strings.HasPrefix(eventType, "response.") {
		if response := root.Get("response"); response.Exists() && response.IsObject() {
			return response
		}
	}
	return root
}

// explicitOpenAIRequestSessionID extends the common OpenAI session signals
// with Grok's native conversation header only for requests authenticated to a
// Grok group. This keeps an unrelated x-grok-conv-id header from changing
// scheduling or upstream session behavior for non-Grok groups.
//
// For Grok groups only, previous_response_id is a last-resort sticky seed so
// multi-turn Responses chains stay on the same OAuth account when no explicit
// session/conversation/prompt_cache_key is present. Non-Grok groups omit this
// so HTTP OpenAI paths that delete previous_response_id before upstream are
// unchanged.
func explicitOpenAIRequestSessionID(c *gin.Context, body []byte) string {
	if c == nil {
		return ""
	}

	sessionID := explicitOpenAIHeaderSessionID(c)
	if sessionID == "" && isGrokRequestContext(c) {
		sessionID = strings.TrimSpace(c.GetHeader(grokConversationIDHeader))
	}
	if sessionID == "" && len(body) > 0 {
		sessionID = strings.TrimSpace(openAIRequestPayloadView(body).Get("prompt_cache_key").String())
	}
	if sessionID == "" && isGrokRequestContext(c) && len(body) > 0 {
		sessionID = grokPreviousResponseSessionSeed(body)
	}
	return sessionID
}

// grokPreviousResponseSessionSeed returns a stable sticky seed from a Responses
// previous_response_id. Only resp_* response ids are accepted; message ids and
// unknown shapes must not pin sticky routing or prompt-cache identity.
func grokPreviousResponseSessionSeed(body []byte) string {
	id := strings.TrimSpace(gjson.GetBytes(body, "previous_response_id").String())
	if id == "" {
		return ""
	}
	if ClassifyOpenAIPreviousResponseIDKind(id) != OpenAIPreviousResponseIDKindResponseID {
		return ""
	}
	// Namespace so content-derived seeds never collide with response ids.
	return "grok-prev-resp:" + id
}

// GenerateExplicitSessionHash generates a sticky-session hash only from explicit
// client session signals. It intentionally skips content-derived fallback and is
// used by stateless endpoints such as /v1/images.
func (s *OpenAIGatewayService) GenerateExplicitSessionHash(c *gin.Context, body []byte) string {
	sessionID := explicitOpenAIRequestSessionID(c, body)
	if sessionID == "" {
		return ""
	}

	currentHash, legacyHash := deriveOpenAISessionHashes(sessionID)
	attachOpenAILegacySessionHashToGin(c, legacyHash)
	return currentHash
}

// GenerateSessionHash generates a sticky-session hash for OpenAI requests.
//
// Priority:
//  1. Header: session-id / session_id
//  2. Header: conversation_id
//  3. Header: x-session-affinity / x-session-id / x-opencode-session (OpenCode)
//  4. Header: x-conversation-id (CodeBuddy)
//  5. Header: x-grok-conv-id (Grok groups only)
//  6. Body:   prompt_cache_key
//  7. Body:   content-based fallback (model + system + tools + first user message)
//
// Grok sticky affinity is intentionally separate from the upstream
// prompt_cache_key identity (resolveGrokCacheIdentity): sticky pins an OAuth
// account for multi-turn routing, while the cache identity is tenant+model
// isolated for xAI server-side prompt cache. For Grok groups we scope the
// sticky seed with the client-requested model so switching models does not
// inherit a stale account binding (grok2api affinityKey pattern).
func (s *OpenAIGatewayService) GenerateSessionHash(c *gin.Context, body []byte) string {
	if c == nil {
		return ""
	}

	sessionID := explicitOpenAIRequestSessionID(c, body)
	if sessionID == "" && len(body) > 0 {
		sessionID = deriveOpenAIContentSessionSeed(body)
	}
	if sessionID == "" {
		return ""
	}

	if isGrokRequestContext(c) {
		sessionID = grokStickyAffinitySeed(sessionID, body)
	}

	currentHash, legacyHash := deriveOpenAISessionHashes(sessionID)
	attachOpenAILegacySessionHashToGin(c, legacyHash)
	return currentHash
}

// grokStickyAffinitySeed scopes sticky routing by model without changing the
// upstream prompt_cache_key written by applyGrokResponsesCacheIdentity.
func grokStickyAffinitySeed(sessionID string, body []byte) string {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return ""
	}
	model := ""
	if len(body) > 0 {
		model = strings.ToLower(strings.TrimSpace(gjson.GetBytes(body, "model").String()))
	}
	if model == "" {
		return "grok-affinity:v1:" + sessionID
	}
	return "grok-affinity:v1:" + model + ":" + sessionID
}

// GenerateSessionHashWithFallback 先按常规信号生成会话哈希；
// 当未携带 session_id/conversation_id/prompt_cache_key 时，使用 fallbackSeed 生成稳定哈希。
// 该方法用于 WS ingress，避免会话信号缺失时发生跨账号漂移。
func (s *OpenAIGatewayService) GenerateSessionHashWithFallback(c *gin.Context, body []byte, fallbackSeed string) string {
	sessionHash := s.GenerateSessionHash(c, body)
	if sessionHash != "" {
		return sessionHash
	}

	seed := strings.TrimSpace(fallbackSeed)
	if seed == "" {
		return ""
	}

	currentHash, legacyHash := deriveOpenAISessionHashes(seed)
	attachOpenAILegacySessionHashToGin(c, legacyHash)
	return currentHash
}

func resolveOpenAIUpstreamOriginator(c *gin.Context, isOfficialClient bool) string {
	if c != nil {
		if originator := strings.TrimSpace(c.GetHeader("originator")); originator != "" {
			return originator
		}
	}
	if isOfficialClient {
		return openai.CodexDefaultOriginator
	}
	return "opencode"
}

// BindStickySession sets session -> account binding with standard TTL.
func (s *OpenAIGatewayService) BindStickySession(ctx context.Context, groupID *int64, sessionHash string, accountID int64) error {
	if sessionHash == "" || accountID <= 0 {
		return nil
	}
	settings := s.settingService.GetOpenAISessionSchedulingSettings(ctx)
	if settings.Mode != OpenAISchedulingDefault {
		if err := s.admitOpenAIStickySession(ctx, groupID, sessionHash, accountID, settings); err != nil {
			return fmt.Errorf("%w: %v", ErrOpenAISessionAdmission, err)
		}
		return nil
	}
	ttl := openaiStickySessionTTL
	if s != nil && s.cfg != nil && s.cfg.Gateway.OpenAIWS.StickySessionTTLSeconds > 0 {
		ttl = time.Duration(s.cfg.Gateway.OpenAIWS.StickySessionTTLSeconds) * time.Second
	}
	return s.setStickySessionAccountID(ctx, groupID, sessionHash, accountID, ttl)
}

// SelectAccount selects an OpenAI account with sticky session support
func (s *OpenAIGatewayService) SelectAccount(ctx context.Context, groupID *int64, sessionHash string) (*Account, error) {
	return s.SelectAccountForModel(ctx, groupID, sessionHash, "")
}

// SelectAccountForModel selects an account supporting the requested model
func (s *OpenAIGatewayService) SelectAccountForModel(ctx context.Context, groupID *int64, sessionHash string, requestedModel string) (*Account, error) {
	return s.SelectAccountForModelWithExclusions(ctx, groupID, sessionHash, requestedModel, nil)
}

// SelectAccountForModelWithExclusions selects an account supporting the requested model while excluding specified accounts.
// SelectAccountForModelWithExclusions 选择支持指定模型的账号，同时排除指定的账号。
func (s *OpenAIGatewayService) SelectAccountForModelWithExclusions(ctx context.Context, groupID *int64, sessionHash string, requestedModel string, excludedIDs map[int64]struct{}) (*Account, error) {
	return s.selectAccountForModelWithExclusions(s.withOpenAIQuotaAutoPauseContext(ctx), groupID, PlatformOpenAI, sessionHash, requestedModel, excludedIDs, false, 0, "", false)
}

// SelectAccountForTokenCount selects an account for a non-billable token-count
// request. It applies the normal platform, model, capability, and runtime
// eligibility checks without acquiring or waiting for a generation slot.
func (s *OpenAIGatewayService) SelectAccountForTokenCount(
	ctx context.Context,
	groupID *int64,
	sessionHash string,
	requestedModel string,
	requiredCapability OpenAIEndpointCapability,
	platform string,
) (*Account, error) {
	ctx = WithOpenAIProfitControlSuppressed(ctx)
	ctx = s.withOpenAIQuotaAutoPauseContext(ctx)
	return s.selectAccountForModelWithExclusions(
		ctx,
		groupID,
		platform,
		sessionHash,
		requestedModel,
		nil,
		false,
		0,
		requiredCapability,
		false,
	)
}

// NormalizeOpenAICompatiblePlatform 保留走 OpenAI 网关的平台及显式 Kiro 目标，
// 其他值归一为 openai。调度器据此对账号与请求做精确平台匹配。
func NormalizeOpenAICompatiblePlatform(platform string) string {
	if platform == PlatformKiro || domain.UsesOpenAIGateway(platform) {
		return platform
	}
	return PlatformOpenAI
}

var errOpenAISelectedAccountInvalidAfterHydration = errors.New("selected openai account invalid after hydration")

type openAISelectedAccountInvalidAfterHydrationError struct {
	accountID      int64
	requestedModel string
}

func (e *openAISelectedAccountInvalidAfterHydrationError) Error() string {
	if e == nil {
		return errOpenAISelectedAccountInvalidAfterHydration.Error()
	}
	if e.requestedModel != "" {
		return fmt.Sprintf("selected openai account %d failed post-hydration validation for model %s: %s", e.accountID, e.requestedModel, ErrNoAvailableAccounts.Error())
	}
	return fmt.Sprintf("selected openai account %d failed post-hydration validation: %s", e.accountID, ErrNoAvailableAccounts.Error())
}

func (e *openAISelectedAccountInvalidAfterHydrationError) Is(target error) bool {
	return target == errOpenAISelectedAccountInvalidAfterHydration || target == ErrNoAvailableAccounts
}

func isOpenAISelectedAccountInvalidAfterHydration(err error) bool {
	return errors.Is(err, errOpenAISelectedAccountInvalidAfterHydration)
}

// OpenAIAccountSelectionError carries the scheduler's final machine-readable
// failure classification while preserving the original error chain.
type OpenAIAccountSelectionError struct {
	Reason string
	Detail string
	Cause  error
}

func (e *OpenAIAccountSelectionError) Error() string {
	if e == nil {
		return ""
	}
	if e.Cause != nil {
		return e.Cause.Error()
	}
	return strings.TrimSpace(e.Detail)
}

func (e *OpenAIAccountSelectionError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// OpenAIAccountSelectionFailure returns the final scheduler failure reason and
// detail carried by err.
func OpenAIAccountSelectionFailure(err error) (reason string, detail string, ok bool) {
	var selectionErr *OpenAIAccountSelectionError
	if !errors.As(err, &selectionErr) || selectionErr == nil {
		return "", "", false
	}
	return strings.TrimSpace(selectionErr.Reason), strings.TrimSpace(selectionErr.Detail), true
}

// IsOpenAIAccountSelectionFailureReason reports whether err carries reason as
// its final scheduler failure classification.
func IsOpenAIAccountSelectionFailureReason(err error, reason string) bool {
	actual, _, ok := OpenAIAccountSelectionFailure(err)
	return ok && actual == strings.TrimSpace(reason)
}

func withOpenAIAccountSelectionFailure(err error, reason string, detail string) error {
	if err == nil {
		return nil
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return err
	}
	detail = strings.TrimSpace(detail)
	var current *OpenAIAccountSelectionError
	if errors.As(err, &current) && current != nil && strings.TrimSpace(current.Reason) == reason && strings.TrimSpace(current.Detail) == detail {
		return err
	}
	return &OpenAIAccountSelectionError{Reason: reason, Detail: detail, Cause: err}
}

func withOpenAIAccountSelectionDecision(err error, decision OpenAIAccountScheduleDecision) error {
	return withOpenAIAccountSelectionFailure(err, decision.FailureReason, decision.FailureDetail)
}

// WithOpenAIAccountSelectionDecision pairs err with decision's final typed
// scheduler classification without discarding the existing error chain.
func WithOpenAIAccountSelectionDecision(err error, decision OpenAIAccountScheduleDecision) error {
	return withOpenAIAccountSelectionDecision(err, decision)
}

type openAINoAvailableSelectionError struct {
	message string
	cause   error
}

func (e *openAINoAvailableSelectionError) Error() string {
	if e == nil {
		return ""
	}
	return e.message
}

func (e *openAINoAvailableSelectionError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

// noAvailableOpenAISelectionError builds the standard typed "no account available"
// error. details is optional and carries a stable, machine-parseable exclusion
// summary for server-side diagnostics.
func normalizeOpenAIFallbackNoAvailableError(err error) error {
	return err
}

func noAvailableOpenAISelectionError(requestedModel string, compactBlocked bool, details ...string) error {
	cause := ErrNoAvailableAccounts
	message := "no available OpenAI accounts"
	if compactBlocked {
		cause = ErrNoAvailableCompactAccounts
		message = cause.Error()
	} else if requestedModel = strings.TrimSpace(requestedModel); requestedModel != "" {
		message = fmt.Sprintf("no available OpenAI accounts supporting model: %s", requestedModel)
	}

	detail := ""
	if len(details) > 0 {
		detail = strings.TrimSpace(details[0])
	}
	if detail != "" {
		message += " (" + detail + ")"
	}
	return &openAINoAvailableSelectionError{
		message: message,
		cause:   cause,
	}
}

// openAICompactSupportTier classifies an OpenAI-compatible account by compact capability.
// 0 = explicitly unsupported, 1 = unknown / not yet probed, 2 = explicitly supported.
func openAICompactSupportTier(account *Account) int {
	if account != nil && account.IsBasispointsExcelShadow() {
		return 0
	}
	if account == nil {
		return 0
	}
	if account.IsGrok() {
		return 2
	}
	if !account.IsOpenAI() {
		return 0
	}
	supported, known := account.OpenAICompactSupportKnown()
	if !known {
		return 1
	}
	if supported {
		return 2
	}
	return 0
}

// isOpenAIAccountRequestedModelCompatible validates the persistent model and optional endpoint contract.
// It intentionally ignores transient scheduling state so model-availability diagnosis can distinguish
// "configured but cooling down" from a genuinely unsupported model.
func isOpenAIAccountRequestedModelCompatible(ctx context.Context, account *Account, requestedModel string, settingService *SettingService, requiredCapabilities ...OpenAIEndpointCapability) bool {
	return isOpenAIAccountRequestedModelCompatibleForRequest(ctx, account, requestedModel, false, settingService, requiredCapabilities...)
}

// isOpenAIAccountRequestedModelCompatibleForRequest preserves compact mapping context
// when checking retirement alongside persistent account-specific model constraints.
func isOpenAIAccountRequestedModelCompatibleForRequest(ctx context.Context, account *Account, requestedModel string, requireCompact bool, settingService *SettingService, requiredCapabilities ...OpenAIEndpointCapability) bool {
	// Unified image scheduling records parameter incompatibility separately from
	// model availability, using the same evaluator before acquiring a slot.
	if imageSchedulingRequirements(ctx) == nil && !excelImageAdmissionCompatible(ctx, account) {
		return false
	}
	return isOpenAIAccountPersistentModelCompatible(ctx, account, requestedModel, requireCompact, settingService, requiredCapabilities...)
}

// isOpenAIAccountPersistentModelCompatible checks only persistent model and
// endpoint configuration. Request-scoped image admission is excluded so model
// availability diagnosis does not report an image-only exclusion as a missing model.
func isOpenAIAccountPersistentModelCompatible(ctx context.Context, account *Account, requestedModel string, requireCompact bool, settingService *SettingService, requiredCapabilities ...OpenAIEndpointCapability) bool {
	if account == nil {
		return false
	}
	requestedModel = strings.TrimSpace(openAIForcedImageToolSchedulingModel(ctx, account, requestedModel))
	if requestedModel != "" {
		if settingService.openAIModelListSupportForRequest(ctx, account, requestedModel, requireCompact) == openAIModelListUnsupported {
			return false
		}
		if account.IsBasispointsExcelShadow() {
			if !supportsOpenAIRequestModel(account, requestedModel, requireCompact) {
				return false
			}
		} else if account.IsOpenAIFireFly() {
			modelSupported := false
			for _, modelID := range AccountAvailableModelIDs(ctx, settingService, account) {
				if strings.TrimSpace(modelID) == requestedModel {
					modelSupported = true
					break
				}
			}
			if !modelSupported {
				return false
			}
		} else if account.Platform == PlatformKiro {
			if !isKiroAccountModelCompatible(ctx, account, requestedModel, settingService) {
				return false
			}
		} else if !isOpenAIRequestedModelCompatibleWithAccount(account, requestedModel) || !supportsOpenAIRequestModel(account, requestedModel, requireCompact) {
			return false
		}
	}
	if len(requiredCapabilities) == 0 {
		return true
	}
	requiredCapability := requiredCapabilities[0]
	platform := NormalizeOpenAICompatiblePlatform(account.Platform)
	capability := accountInterfaceCapabilityFromOpenAIEndpoint(requiredCapability, requireCompact)
	return openAICompatibleAccountCanServeEndpoint(account, platform, capability) &&
		accountSupportsOpenAICompatibleEndpointCapability(account, requiredCapability)
}

// isOpenAICompatibleAccountEligibleForRequest 判断 OpenAI 兼容账号是否满足本次请求的调度条件。
// 检查内容包括：平台匹配、账号可用性、quota 自动暂停、spark 路由限制、模型支持及端点能力。
//
// 注意：对 spark 影子账号，调用方还须额外调用 parentHealthyForShadow(account, lookup)
// 检查母账号凭据可用性；该检查未内置于本函数，以避免注入 DB 依赖。
func isOpenAICompatibleAccountEligibleForRequest(ctx context.Context, account *Account, platform string, requestedModel string, requireCompact bool, requiredCapability OpenAIEndpointCapability) bool {
	return openAICompatibleAccountEligibilityFailureReason(ctx, account, platform, requestedModel, requireCompact, requiredCapability) == ""
}

// openAICompatibleAccountEligibilityFailureReason mirrors the legacy boolean
// eligibility check while naming its first veto point. Load-batch selection uses
// the reason only for server-side no-account diagnostics; the admission behavior
// remains unchanged.
func openAICompatibleAccountEligibilityFailureReason(ctx context.Context, account *Account, platform string, requestedModel string, requireCompact bool, requiredCapability OpenAIEndpointCapability, settings ...*SettingService) string {
	if reason := openAICompatibleAccountEligibilityFailureReasonBeforeProfit(ctx, account, platform, requestedModel, requireCompact, requiredCapability, settings...); reason != "" {
		return reason
	}
	// 分组利润控制：legacy 引擎的粘性/候选循环与 DB recheck 共用
	// 本判定，任何 fallback 都不能把利润不合格账号重新放回候选。
	if vetoed, reason := openAIProfitControlVetoReason(ctx, account); vetoed {
		return reason
	}
	return ""
}

// isOpenAICompatibleAccountEligibleForRequestBeforeProfit applies every
// ordinary scheduling gate. Legacy selection uses it before classifying the
// profit veto so earlier failures retain their actual reason.
func isOpenAICompatibleAccountEligibleForRequestBeforeProfit(ctx context.Context, account *Account, platform string, requestedModel string, requireCompact bool, requiredCapability OpenAIEndpointCapability) bool {
	return openAICompatibleAccountEligibilityFailureReasonBeforeProfit(ctx, account, platform, requestedModel, requireCompact, requiredCapability) == ""
}

func openAICompatibleAccountEligibilityFailureReasonBeforeProfit(ctx context.Context, account *Account, platform string, requestedModel string, requireCompact bool, requiredCapability OpenAIEndpointCapability, settings ...*SettingService) string {
	platform = NormalizeOpenAICompatiblePlatform(platform)
	if account == nil {
		return "account_nil"
	}
	// account_model composite routes publish an alias that only accounts with an
	// explicit model mapping own. Both scheduler modes (advanced and legacy) must
	// enforce ownership before any priority/sticky/transport consideration; a
	// non-owner would forward the raw public alias and get model_not_found or
	// hit an unrelated same-name upstream model.
	if source, ok := CompositeRouteSourceFromContext(ctx); ok && source == CompositeRouteSourceAccount {
		if publicModel, modelOK := RequestedPublicModelFromContext(ctx); modelOK && !explicitModelMappingClaims(*account, publicModel) {
			return "account_model_not_owned"
		}
	}
	platformMatches := account.Platform == platform
	if !platformMatches || (platform != PlatformKiro && !account.IsOpenAICompatible()) {
		return "platform_mismatch"
	}
	if !account.IsSchedulableForModelWithContext(ctx, requestedModel) {
		if account.IsSchedulable() {
			return "model_rate_limited"
		}
		return "not_schedulable"
	}
	if account.IsOpenAI() {
		if paused, decision := shouldAutoPauseOpenAIAccountByQuota(ctx, account); paused {
			slog.Debug("account_auto_paused_by_quota",
				"account_id", account.ID,
				"window", decision.window,
				"threshold", decision.threshold,
				"utilization", decision.utilization,
			)
			if decision.reason != "" {
				return decision.reason
			}
			if decision.window != "" {
				return "quota_auto_pause_" + decision.window
			}
			return "quota_auto_pause"
		}
	}
	if account.IsGrok() {
		if paused, decision := shouldAutoPauseGrokAccountByQuota(account); paused {
			slog.Debug("grok_account_auto_paused_by_quota",
				"account_id", account.ID,
				"window", decision.window,
				"threshold", decision.threshold,
				"utilization", decision.utilization,
			)
			if decision.window != "" {
				return "quota_auto_pause_" + decision.window
			}
			return "quota_auto_pause"
		}
	}
	requestedModel = strings.TrimSpace(openAIForcedImageToolSchedulingModel(ctx, account, requestedModel))
	var settingService *SettingService
	if len(settings) > 0 {
		settingService = settings[0]
	}
	if settingService.openAIModelListSupportForRequest(ctx, account, requestedModel, requireCompact) == openAIModelListUnsupported {
		return "model_not_supported"
	}
	if account.Platform == PlatformKiro {
		if !isKiroAccountModelCompatible(ctx, account, requestedModel, settingService) {
			return "model_not_supported"
		}
	} else if requestedModel != "" && !supportsOpenAIRequestModel(account, requestedModel, requireCompact) {
		return "model_not_supported"
	}
	interfaceCapability := accountInterfaceCapabilityFromOpenAIEndpoint(requiredCapability, false)
	if !openAICompatibleAccountCanServeEndpoint(account, platform, interfaceCapability) ||
		!accountSupportsOpenAICompatibleEndpointCapability(account, requiredCapability) {
		if account.IsGrok() && requiredCapability == OpenAIEndpointCapabilityGrokMediaGeneration {
			_, reason := account.GrokMediaGenerationEligibility()
			slog.Debug("grok_media_account_ineligible", "account_id", account.ID, "reason", reason)
		}
		return "capability_mismatch"
	}
	if requireCompact && openAICompactSupportTier(account) == 0 {
		return "compact_unsupported"
	}
	if vetoed, reason := openAIImageSizeVetoReason(ctx, account); vetoed {
		return reason
	}
	return ""
}

// isOpenAICompatibleAccountEligibleForRequestWithSettings keeps the newer
// settings-aware call shape while sharing the authoritative eligibility gates.
func isOpenAICompatibleAccountEligibleForRequestWithSettings(ctx context.Context, account *Account, platform string, requestedModel string, requireCompact bool, requiredCapability OpenAIEndpointCapability, settingService *SettingService) bool {
	if settingService != nil && !isOpenAIAccountRequestedModelCompatibleForRequest(ctx, account, requestedModel, requireCompact, settingService) {
		return false
	}
	return openAICompatibleAccountEligibilityFailureReasonBeforeProfit(ctx, account, platform, requestedModel, requireCompact, requiredCapability, settingService) == ""
}

type openAIQuotaAutoPauseDecision struct {
	window      string
	threshold   float64
	utilization float64
	reason      string
}

func shouldAutoPauseGrokAccountByQuota(account *Account) (bool, openAIQuotaAutoPauseDecision) {
	if account == nil || !account.IsGrok() || account.Type != AccountTypeOAuth {
		return false, openAIQuotaAutoPauseDecision{}
	}
	snapshot, err := grokQuotaSnapshotFromExtra(account.Extra)
	if err != nil || snapshot == nil {
		return false, openAIQuotaAutoPauseDecision{}
	}
	now := time.Now()
	if grokQuotaSnapshotStaleForPause(snapshot, now) {
		return false, openAIQuotaAutoPauseDecision{}
	}
	if grokQuotaRetryAfterActive(snapshot, now) {
		return true, openAIQuotaAutoPauseDecision{window: "retry_after", threshold: 1, utilization: 1}
	}
	if paused, decision := shouldAutoPauseGrokQuotaWindow("requests", snapshot.Requests, now); paused {
		return true, decision
	}
	if paused, decision := shouldAutoPauseGrokQuotaWindow("tokens", snapshot.Tokens, now); paused {
		return true, decision
	}
	return false, openAIQuotaAutoPauseDecision{}
}

func grokQuotaRetryAfterActive(snapshot *xai.QuotaSnapshot, now time.Time) bool {
	if snapshot == nil || snapshot.RetryAfterSeconds == nil || *snapshot.RetryAfterSeconds <= 0 {
		return false
	}
	if strings.TrimSpace(snapshot.UpdatedAt) == "" {
		return true
	}
	updatedAt, err := parseTime(snapshot.UpdatedAt)
	if err != nil {
		return true
	}
	retryAfterUntil := updatedAt.Add(time.Duration(*snapshot.RetryAfterSeconds) * time.Second)
	return now.Before(retryAfterUntil)
}

func shouldAutoPauseGrokQuotaWindow(name string, window *xai.QuotaWindow, now time.Time) (bool, openAIQuotaAutoPauseDecision) {
	if window == nil || window.Limit == nil || window.Remaining == nil || *window.Limit <= 0 {
		return false, openAIQuotaAutoPauseDecision{}
	}
	if window.ResetUnix != nil && *window.ResetUnix > 0 && !now.Before(time.Unix(*window.ResetUnix, 0)) {
		return false, openAIQuotaAutoPauseDecision{}
	}
	utilization := float64(*window.Limit-*window.Remaining) / float64(*window.Limit)
	if *window.Remaining <= 0 || utilization >= 1 {
		return true, openAIQuotaAutoPauseDecision{window: name, threshold: 1, utilization: utilization}
	}
	return false, openAIQuotaAutoPauseDecision{}
}

func grokQuotaSnapshotStaleForPause(snapshot *xai.QuotaSnapshot, now time.Time) bool {
	if snapshot == nil || strings.TrimSpace(snapshot.UpdatedAt) == "" {
		return false
	}
	updatedAt, err := parseTime(snapshot.UpdatedAt)
	if err != nil {
		return false
	}
	return now.Sub(updatedAt) >= openAICodexAutoPauseStaleAfter
}

func shouldAutoPauseOpenAIAccountByQuota(ctx context.Context, account *Account) (bool, openAIQuotaAutoPauseDecision) {
	if account == nil || !account.IsOpenAI() || isOpenAIBackendOnlyWebAccount(account) || account.IsBasispointsExcelShadow() {
		// WHAM text windows only govern accounts using that product quota.
		return false, openAIQuotaAutoPauseDecision{}
	}
	// 自动用卡有独立阈值：达到消费阈值时必须先退出调度；仅达到普通暂停阈值时，
	// 只有新鲜状态明确存在可用卡才继续放行到消费阈值。
	if config := ResolveOpenAIAutoResetCreditConfig(account); config.Enabled {
		now := time.Now()
		utilization5h, has5h := resolveOpenAIQuotaUtilization(account.Extra, "5h", now)
		utilization7d, has7d := resolveOpenAIQuotaUtilization(account.Extra, "7d", now)
		if has5h && utilization5h >= config.Threshold5h {
			notifyOpenAIAutoResetFromScheduler(account.ID)
			return true, openAIQuotaAutoPauseDecision{window: "5h", threshold: config.Threshold5h, utilization: utilization5h, reason: "quota_auto_reset_pending_5h"}
		}
		if has7d && utilization7d >= config.Threshold7d {
			notifyOpenAIAutoResetFromScheduler(account.ID)
			return true, openAIQuotaAutoPauseDecision{window: "7d", threshold: config.Threshold7d, utilization: utilization7d, reason: "quota_auto_reset_pending_7d"}
		}

		disabled5h := resolveAccountExtraBool(account.Extra, "auto_pause_5h_disabled")
		disabled7d := resolveAccountExtraBool(account.Extra, "auto_pause_7d_disabled")
		pause5h, pause7d := resolveOpenAIQuotaAutoPauseThresholds(ctx, account)
		pauseReached5h := !disabled5h && pause5h > 0 && has5h && utilization5h >= pause5h
		pauseReached7d := !disabled7d && pause7d > 0 && has7d && utilization7d >= pause7d
		if pauseReached5h || pauseReached7d {
			state := openAIAutoResetStateFromExtra(account.Extra)
			if state != nil && state.Status == OpenAIAutoResetStatusAvailable && state.AvailableCount > 0 && !openAIAutoResetStateStale(state, now) {
				return false, openAIQuotaAutoPauseDecision{}
			}
			notifyOpenAIAutoResetFromScheduler(account.ID)
			if pauseReached5h {
				return true, openAIQuotaAutoPauseDecision{window: "5h", threshold: pause5h, utilization: utilization5h, reason: "quota_auto_reset_credit_check_5h"}
			}
			return true, openAIQuotaAutoPauseDecision{window: "7d", threshold: pause7d, utilization: utilization7d, reason: "quota_auto_reset_credit_check_7d"}
		}
	}
	// Per-account explicit-disable flags must take precedence over the global default.
	// Without these, leaving the account threshold blank means "use global default",
	// so an admin has no way to exempt a single account from auto-pause once a global
	// default exists. The disable flag is per-window so an account can opt out of
	// only 5h or only 7d auto-pause.
	disabled5h := resolveAccountExtraBool(account.Extra, "auto_pause_5h_disabled")
	disabled7d := resolveAccountExtraBool(account.Extra, "auto_pause_7d_disabled")
	threshold5h, threshold7d := resolveOpenAIQuotaAutoPauseThresholds(ctx, account)
	now := time.Now()
	if !disabled5h && threshold5h > 0 {
		if utilization, ok := resolveOpenAIQuotaUtilization(account.Extra, "5h", now); ok && utilization >= threshold5h {
			return true, openAIQuotaAutoPauseDecision{window: "5h", threshold: threshold5h, utilization: utilization}
		}
	}
	if !disabled7d && threshold7d > 0 {
		if utilization, ok := resolveOpenAIQuotaUtilization(account.Extra, "7d", now); ok && utilization >= threshold7d {
			return true, openAIQuotaAutoPauseDecision{window: "7d", threshold: threshold7d, utilization: utilization}
		}
	}
	return false, openAIQuotaAutoPauseDecision{}
}

// resolveAccountExtraBool reads a bool-like value from account extra, tolerating
// the few shapes JSON unmarshalling may produce (real bool, "true"/"false"
// strings, 0/1 numbers).
func resolveAccountExtraBool(extra map[string]any, key string) bool {
	if len(extra) == 0 {
		return false
	}
	value, ok := extra[key]
	if !ok || value == nil {
		return false
	}
	switch v := value.(type) {
	case bool:
		return v
	case string:
		parsed, err := strconv.ParseBool(strings.TrimSpace(v))
		return err == nil && parsed
	case float64:
		return v != 0
	case float32:
		return v != 0
	case int:
		return v != 0
	case int64:
		return v != 0
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return i != 0
		}
	}
	return false
}

func resolveOpenAIQuotaAutoPauseThresholds(ctx context.Context, account *Account) (float64, float64) {
	threshold5h, _ := resolveAccountExtraNumber(account.Extra, "auto_pause_5h_threshold")
	threshold7d, _ := resolveAccountExtraNumber(account.Extra, "auto_pause_7d_threshold")
	threshold5h = clamp01(threshold5h)
	threshold7d = clamp01(threshold7d)
	if threshold5h > 0 && threshold7d > 0 {
		return threshold5h, threshold7d
	}
	settings := openAIQuotaAutoPauseSettingsFromContext(ctx)
	if threshold5h <= 0 {
		threshold5h = clamp01(settings.DefaultThreshold5h)
	}
	if threshold7d <= 0 {
		threshold7d = clamp01(settings.DefaultThreshold7d)
	}
	return threshold5h, threshold7d
}

func resolveAccountExtraNumber(extra map[string]any, keys ...string) (float64, bool) {
	if len(extra) == 0 {
		return 0, false
	}
	for _, key := range keys {
		value, ok := extra[key]
		if !ok || value == nil {
			continue
		}
		switch v := value.(type) {
		case float64:
			return v, true
		case float32:
			return float64(v), true
		case int:
			return float64(v), true
		case int64:
			return float64(v), true
		case json.Number:
			parsed, err := v.Float64()
			if err == nil {
				return parsed, true
			}
		case string:
			parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			if err == nil {
				return parsed, true
			}
		}
	}
	return 0, false
}

// resolveOpenAIQuotaUtilization returns the current utilization ratio (0..1) for the
// given Codex usage window. ok=false means there is no usable signal to pause on:
// either no snapshot exists, the window has rolled over, or an old snapshot has
// no known future reset. The stale guard matters because a paused account stops
// receiving requests, so its snapshot is never refreshed from upstream headers —
// without this check an old used_percent would keep the account paused forever even
// after the real window reset.
func resolveOpenAIQuotaUtilization(extra map[string]any, window string, now time.Time) (float64, bool) {
	usedPercent := readOpenAIQuotaUsedPercent(extra, window)
	if usedPercent <= 0 {
		return 0, false
	}
	if openAIQuotaWindowReset(extra, window, now) {
		return 0, false
	}
	// 快照过于陈旧且没有明确的未来重置时间时，不再据此暂停。放行后下一次响应头
	// 会刷新快照实现自愈，避免账号在错误/过期的 used% 上被永久跳过（issue #2994）。
	if openAICodexSnapshotStaleForPause(extra, now) && !openAIQuotaWindowResetPending(extra, window, now) {
		return 0, false
	}
	return usedPercent / 100, true
}

func openAIQuotaWindowResetPending(extra map[string]any, window string, now time.Time) bool {
	resetAt, ok := openAICodexWindowResetAt(extra, window)
	return ok && now.Before(resetAt)
}

// openAICodexSnapshotStaleForPause reports whether the Codex usage snapshot is stale
// enough that it should no longer keep an account auto-paused. It anchors on
// codex_usage_updated_at (always written by buildCodexUsageExtraUpdates). A missing or
// unparseable timestamp returns false (treated as fresh, so the account stays paused) —
// this is deliberate: it prevents any snapshot without a write time from silently escaping
// auto-pause, and a genuinely-exhausted account that is actively served refreshes the
// timestamp on every response so it never crosses the staleness bound.
func openAICodexSnapshotStaleForPause(extra map[string]any, now time.Time) bool {
	if len(extra) == 0 {
		return false
	}
	updatedRaw, ok := extra["codex_usage_updated_at"]
	if !ok {
		return false
	}
	updatedAt, err := parseTime(fmt.Sprint(updatedRaw))
	if err != nil {
		return false
	}
	return now.Sub(updatedAt) >= openAICodexAutoPauseStaleAfter
}

// openAIQuotaWindowReset reports whether the Codex usage window's reset time has
// already passed relative to now. It prefers the absolute codex_<window>_reset_at
// timestamp and falls back to codex_<window>_reset_after_seconds anchored at
// codex_usage_updated_at, mirroring AccountUsageService's window-progress logic.
func openAIQuotaWindowReset(extra map[string]any, window string, now time.Time) bool {
	resetAt, ok := openAICodexWindowResetAt(extra, window)
	return ok && !now.Before(resetAt)
}

// 绝对时间优先；相对倒计时必须锚定快照采样时间，不能随每次评分向后滑动。
func openAICodexWindowResetAt(extra map[string]any, window string) (time.Time, bool) {
	if len(extra) == 0 {
		return time.Time{}, false
	}
	if resetAtRaw, ok := extra["codex_"+window+"_reset_at"]; ok {
		if resetAt, err := parseTime(fmt.Sprint(resetAtRaw)); err == nil {
			return resetAt, true
		}
	}
	resetAfter := parseExtraInt(extra["codex_"+window+"_reset_after_seconds"])
	if resetAfter <= 0 {
		return time.Time{}, false
	}
	updatedAt, err := parseTime(fmt.Sprint(extra["codex_usage_updated_at"]))
	if err != nil {
		return time.Time{}, false
	}
	return updatedAt.Add(time.Duration(resetAfter) * time.Second), true
}

func readOpenAIQuotaUsedPercent(extra map[string]any, window string) float64 {
	if len(extra) == 0 {
		return 0
	}
	if value, ok := resolveAccountExtraNumber(extra, "codex_"+window+"_used_percent"); ok {
		return value
	}
	return 0
}

type openAIQuotaAutoPauseCtxKey struct{}

func withOpenAIQuotaAutoPauseSettings(ctx context.Context, settings OpsOpenAIAccountQuotaAutoPauseSettings) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, openAIQuotaAutoPauseCtxKey{}, settings)
}

func openAIQuotaAutoPauseSettingsFromContext(ctx context.Context) OpsOpenAIAccountQuotaAutoPauseSettings {
	if ctx == nil {
		return OpsOpenAIAccountQuotaAutoPauseSettings{}
	}
	settings, _ := ctx.Value(openAIQuotaAutoPauseCtxKey{}).(OpsOpenAIAccountQuotaAutoPauseSettings)
	return settings
}

func (s *OpenAIGatewayService) withOpenAIQuotaAutoPauseContext(ctx context.Context) context.Context {
	if s == nil || s.settingService == nil {
		return ctx
	}
	return withOpenAIQuotaAutoPauseSettings(ctx, s.settingService.GetOpenAIQuotaAutoPauseSettings(ctx))
}

// prioritizeOpenAICompactAccounts re-orders a slice so that accounts with known
// compact support are tried first, followed by unknown, then explicitly unsupported.
// The relative order within each tier is preserved.
func prioritizeOpenAICompactAccounts(accounts []*Account) []*Account {
	if len(accounts) == 0 {
		return nil
	}
	supported := make([]*Account, 0, len(accounts))
	unknown := make([]*Account, 0, len(accounts))
	unsupported := make([]*Account, 0, len(accounts))
	for _, account := range accounts {
		switch openAICompactSupportTier(account) {
		case 2:
			supported = append(supported, account)
		case 1:
			unknown = append(unknown, account)
		default:
			unsupported = append(unsupported, account)
		}
	}
	out := make([]*Account, 0, len(accounts))
	out = append(out, supported...)
	out = append(out, unknown...)
	out = append(out, unsupported...)
	return out
}

// resolveOpenAIAccountUpstreamModelForRequest resolves the upstream model that
// would be sent for a given request, honoring the legacy compact-only mapping
// when the caller is on the /responses/compact path.
func resolveOpenAIAccountUpstreamModelForRequest(account *Account, requestedModel string, requireCompact bool) string {
	if account.IsOpenAISiwc() {
		if requireCompact {
			return ""
		}
		model, matched := account.ResolveMappedModel(strings.TrimSpace(requestedModel))
		if len(account.GetModelMapping()) > 0 && !matched {
			return ""
		}
		return model
	}
	if account != nil && account.Platform == PlatformKiro {
		return resolveKiroMappedModel(account, requestedModel)
	}
	if account != nil && account.IsBasispointsExcelShadow() {
		if requireCompact {
			return ""
		}
		model, err := resolveExcelUpstreamModel(account, requestedModel)
		if err != nil {
			return ""
		}
		return model
	}
	// Forward checks the raw Chat Completions fallback before passthrough.
	// These API-key accounts therefore apply normal account model_mapping and
	// upstream normalization, but never compact_model_mapping.
	if shouldForwardOpenAIResponsesViaRawChatCompletions(account) {
		upstreamModel := resolveOpenAIForwardModel(account, requestedModel, "")
		return normalizeOpenAIModelForUpstream(account, upstreamModel)
	}

	// Passthrough accounts only replace authentication. Their Forward path
	// keeps the channel-mapped model in the request body and does not apply the
	// account's normal model_mapping. Legacy /responses/compact is the one
	// exception: forwardOpenAIPassthrough applies compact_model_mapping
	// directly to that channel-mapped model.
	if account != nil && account.IsOpenAIPassthroughEnabled() {
		upstreamModel := strings.TrimSpace(requestedModel)
		if upstreamModel == "" {
			return ""
		}
		if requireCompact {
			return resolveOpenAICompactForwardModel(account, upstreamModel)
		}
		return upstreamModel
	}

	// Compact mappings are keyed by the client-visible model. Prefer an exact
	// compact rule before ordinary account mapping; otherwise a normal alias can
	// hide the compact-specific rule and make scheduling disagree with Forward.
	if requireCompact && account != nil {
		if compactModel, matched := account.ResolveCompactMappedModel(strings.TrimSpace(requestedModel)); matched {
			if compactModel = strings.TrimSpace(compactModel); compactModel != "" {
				return compactModel
			}
		}
	}

	upstreamModel := resolveOpenAIForwardModel(account, requestedModel, "")
	if upstreamModel == "" {
		return ""
	}
	if requireCompact {
		compactModel := resolveOpenAICompactForwardModel(account, upstreamModel)
		if compactModel != upstreamModel {
			return compactModel
		}
	}
	return normalizeOpenAIModelForUpstream(account, upstreamModel)
}

// ResolveOpenAIAccountUpstreamModelForRequest exposes the scheduler's exact
// account mapping chain to handler-side outcome reporting.
func ResolveOpenAIAccountUpstreamModelForRequest(account *Account, requestedModel string, requireCompact bool) string {
	return resolveOpenAIAccountUpstreamModelForRequest(account, requestedModel, requireCompact)
}

// resolveOpenAIForwardMappedModels is the shared account mapping chain for
// Forward callers. billingModel retains the ordinary mapping used for usage
// accounting, while upstreamModel is the model the scheduler has admitted.
func resolveOpenAIForwardMappedModels(account *Account, requestedModel string, requireCompact bool) (billingModel, upstreamModel string) {
	if account.IsOpenAISiwc() {
		upstreamModel = resolveOpenAIAccountUpstreamModelForRequest(account, requestedModel, requireCompact)
		return upstreamModel, upstreamModel
	}
	if account != nil && account.IsBasispointsExcelShadow() {
		upstreamModel = resolveOpenAIAccountUpstreamModelForRequest(account, requestedModel, requireCompact)
		billingModel, _ = resolveExcelBillingModel(upstreamModel)
		return billingModel, upstreamModel
	}
	requestedModel = strings.TrimSpace(requestedModel)
	if account != nil && account.IsOpenAIPassthroughEnabled() {
		billingModel = requestedModel
	} else if account != nil {
		billingModel = strings.TrimSpace(account.GetMappedModel(requestedModel))
	}
	if billingModel == "" {
		billingModel = requestedModel
	}
	upstreamModel = resolveOpenAIAccountUpstreamModelForRequest(account, requestedModel, requireCompact)
	if strings.TrimSpace(upstreamModel) == "" {
		upstreamModel = billingModel
	}
	return billingModel, upstreamModel
}

func resolveOpenAIErrorSchedulingModel(billingModel, upstreamModel string) string {
	if upstreamModel = strings.TrimSpace(upstreamModel); upstreamModel != "" {
		return upstreamModel
	}
	return strings.TrimSpace(billingModel)
}

func isOpenAICompatibleAccountPlatformEligible(account *Account, platform string) bool {
	return account != nil && account.Platform == NormalizeOpenAICompatiblePlatform(platform)
}

func openAICompatibleAccountCanServeEndpoint(account *Account, platform string, capability AccountInterfaceCapability) bool {
	if account != nil && account.IsBasispointsExcelShadow() && capability == AccountInterfaceCapabilityOpenAICompact {
		return false
	}
	if account == nil {
		return false
	}
	platform = NormalizeOpenAICompatiblePlatform(platform)
	if platform == PlatformGrok && account.Platform == PlatformGrok {
		return true
	}
	return AccountCanServeInterface(account, platform, capability, false)
}

func accountSupportsOpenAICompatibleEndpointCapability(account *Account, requiredCapability OpenAIEndpointCapability) bool {
	if account != nil && account.IsBasispointsExcelShadow() {
		switch normalizeOpenAIEndpointCapability(requiredCapability) {
		case OpenAIEndpointCapabilityAny, OpenAIEndpointCapabilityResponses, OpenAIEndpointCapabilityChatCompletions, OpenAIEndpointCapabilityMessages:
			return true
		// 原生 Responses 语义请求降级进入 Excel 适配链，而不是被判 endpoint_incompatible。
		// Excel 真实承载 function/custom 工具链；include、reasoning.summary、store 等
		// 无法承载的字段在 forward 时被丢弃并记录，不会被静默当作已支持。
		// 此放行仅对 Excel 影子生效：非 Excel 账号的 ResponsesNative 判定不变。
		// /responses/compact 与 Responses WebSocket 仍然明确不支持。
		case OpenAIEndpointCapabilityResponsesNative:
			return true
		case OpenAIEndpointCapabilityImagesGenerations, OpenAIEndpointCapabilityImagesEdits:
			return account.SupportsOpenAIEndpointCapability(requiredCapability)
		default:
			return false
		}
	}
	if account == nil {
		return false
	}
	if account.Platform == PlatformKiro {
		switch normalizeOpenAIEndpointCapability(requiredCapability) {
		case OpenAIEndpointCapabilityAny, OpenAIEndpointCapabilityChatCompletions, OpenAIEndpointCapabilityResponses:
			return true
		default:
			return false
		}
	}
	return account.SupportsOpenAIEndpointCapability(requiredCapability)
}

func newOpenAINoAvailableAccountsError(requestedModel string, detail string) error {
	prefix := "no available OpenAI accounts"
	if requestedModel = strings.TrimSpace(requestedModel); requestedModel != "" {
		prefix = fmt.Sprintf("%s supporting model: %s", prefix, requestedModel)
	}
	detail = strings.TrimSpace(detail)
	if detail != "" {
		return fmt.Errorf("%s (%s): %w", prefix, detail, ErrNoAvailableAccounts)
	}
	return fmt.Errorf("%s: %w", prefix, ErrNoAvailableAccounts)
}

func (s *OpenAIGatewayService) selectAccountForModelWithExclusions(ctx context.Context, groupID *int64, platform string, sessionHash string, requestedModel string, excludedIDs map[int64]struct{}, requireCompact bool, stickyAccountID int64, requiredCapability OpenAIEndpointCapability, preferLowUpstreamRate bool) (*Account, error) {
	ctx = withOpenAIModelListRequestSnapshot(ctx)
	if _, ok := openAIForwardModelFromContext(ctx); !ok {
		ctx = WithOpenAIForwardModel(ctx, requestedModel, requireCompact)
	}
	ctx = s.withIntelligenceScheduling(ctx, OpenAIAccountScheduleRequest{GroupID: groupID, Platform: platform, SessionHash: sessionHash, RequestedModel: requestedModel, RequireCompact: requireCompact, StickyAccountID: stickyAccountID, RequiredCapability: requiredCapability})
	platform = NormalizeOpenAICompatiblePlatform(platform)
	if restrictionErr := s.channelPricingRestrictionError(ctx, groupID, requestedModel); restrictionErr != nil {
		slog.Warn("channel pricing restriction blocked request",
			"group_id", derefGroupID(groupID),
			"model", requestedModel)
		return nil, restrictionErr
	}

	// 1. 尝试粘性会话命中
	// Try sticky session hit
	if account := s.tryStickySessionHit(ctx, groupID, platform, sessionHash, requestedModel, excludedIDs, requireCompact, stickyAccountID, requiredCapability); account != nil {
		return account, nil
	}

	// 2. 获取可调度的 OpenAI 兼容账号
	// Get schedulable OpenAI-compatible accounts
	accounts, err := s.listSchedulableAccounts(ctx, groupID, platform, accountInterfaceCapabilityFromOpenAIEndpoint(requiredCapability, requireCompact))
	if err != nil {
		return nil, fmt.Errorf("query accounts failed: %w", err)
	}
	if len(accounts) == 0 {
		return nil, noAvailableOpenAISelectionError("", false)
	}
	accounts = prioritizeKiroFreeAccountsWhenAvailable(ctx, s.settingService, accounts, requestedModel)

	// 3. 按优先级 + LRU 选择最佳账号
	// Select by priority + LRU
	selected, compactBlocked, filterStats := s.selectBestAccount(ctx, groupID, platform, accounts, requestedModel, excludedIDs, requireCompact, requiredCapability, preferLowUpstreamRate)

	if selected == nil {
		return nil, noAvailableOpenAISelectionError(requestedModel, compactBlocked, filterStats.summary(""))
	}

	// selectBestAccount 已在最终候选上完成 DB recheck；这里必须继续透传该 fresh 对象，
	// 不能再次从 scheduler snapshot 水合，否则会把凭证、并发和组归属退回旧值。
	// 4. 设置粘性会话绑定（利润门下推迟到 handler 终检通过后再绑定，
	// 终检否决的账号不得成为新的粘性目标；无门保持既有 eager 绑定与 TTL）
	// Set sticky session binding (deferred until terminal admission under a profit gate)
	if sessionHash != "" && !gatewayProfitControlGateActive(ctx) && !openAIImageHTTPSizeAdmission(ctx) {
		_ = s.setStickySessionAccountID(ctx, groupID, sessionHash, selected.ID, openaiStickySessionTTL)
	}

	return selected, nil
}

// tryStickySessionHit 尝试从粘性会话获取账号。
// 如果命中且账号可用则返回账号；如果账号不可用则清理会话并返回 nil。
//
// tryStickySessionHit attempts to get account from sticky session.
// Returns account if hit and usable; clears session and returns nil if account is unavailable.
func (s *OpenAIGatewayService) tryStickySessionHit(ctx context.Context, groupID *int64, platform string, sessionHash, requestedModel string, excludedIDs map[int64]struct{}, requireCompact bool, stickyAccountID int64, requiredCapability OpenAIEndpointCapability) *Account {
	if sessionHash == "" {
		return nil
	}
	platform = NormalizeOpenAICompatiblePlatform(platform)

	accountID := stickyAccountID
	if accountID <= 0 {
		var err error
		accountID, err = s.getStickySessionAccountID(ctx, groupID, sessionHash)
		if err != nil || accountID <= 0 {
			return nil
		}
	}
	if _, excluded := excludedIDs[accountID]; excluded {
		return nil
	}
	ctx = withOpenAIImageSizeStickyAccount(ctx, accountID)

	account, err := s.getSchedulableAccount(ctx, accountID)
	if err != nil {
		return nil
	}

	// 检查账号是否需要清理粘性会话
	// Check if sticky session should be cleared
	if shouldClearStickySession(account, requestedModel) {
		_ = s.deleteStickySessionAccountID(ctx, groupID, sessionHash)
		return nil
	}

	// 验证账号是否可用于当前请求
	// Verify account is usable for current request
	if account.Platform == PlatformKiro && !kiroAccountHasFreeSubscription(account) && strings.TrimSpace(requestedModel) != "" {
		accounts, err := s.listSchedulableAccounts(ctx, groupID, platform, accountInterfaceCapabilityFromOpenAIEndpoint(requiredCapability, requireCompact))
		if err == nil && s.shouldSkipKiroPaidForFreeCandidate(ctx, accounts, account, requestedModel) {
			_ = s.deleteStickySessionAccountID(ctx, groupID, sessionHash)
			return nil
		}
	}

	if !isOpenAICompatibleAccountEligibleForRequestWithSettings(ctx, account, platform, requestedModel, requireCompact, requiredCapability, s.settingService) {
		return nil
	}
	if !parentHealthyForShadow(account, s.parentAccountLookup(ctx)) {
		_ = s.deleteStickySessionAccountID(ctx, groupID, sessionHash)
		return nil
	}
	if s.isOpenAIAccountRequestRuntimeBlockedWithContext(ctx, account, requestedModel, requireCompact) {
		_ = s.deleteStickySessionAccountID(ctx, groupID, sessionHash)
		return nil
	}
	account = s.recheckSelectedOpenAIAccountFromDB(ctx, account, groupID, platform, requestedModel, requireCompact, requiredCapability)
	if account == nil || !s.openAIAccountMatchesSchedulingGroup(account, groupID) {
		_ = s.deleteStickySessionAccountID(ctx, groupID, sessionHash)
		return nil
	}
	if groupID != nil && s.needsUpstreamChannelRestrictionCheck(ctx, groupID) &&
		s.isUpstreamModelRestrictedByChannel(ctx, *groupID, account, requestedModel, requireCompact) {
		_ = s.deleteStickySessionAccountID(ctx, groupID, sessionHash)
		return nil
	}

	// 刷新会话 TTL 并返回账号
	// Refresh session TTL and return account
	_ = s.refreshStickySessionTTL(ctx, groupID, sessionHash, openaiStickySessionTTL)
	return account
}

// selectBestAccount 从候选账号中选择最佳账号（优先级 + LRU）。
// 返回 nil 表示无可用账号。
//
// selectBestAccount selects the best account from candidates (priority + LRU).
// Returns nil if no available account. The second return reports whether at
// least one candidate was filtered out solely because it lacks compact support
// (only meaningful when the legacy /responses/compact requireCompact flag is
// true); the third contains deterministic
// exclusion diagnostics for the evaluated snapshot.
func (s *OpenAIGatewayService) selectBestAccount(ctx context.Context, groupID *int64, platform string, accounts []Account, requestedModel string, excludedIDs map[int64]struct{}, requireCompact bool, requiredCapability OpenAIEndpointCapability, preferLowUpstreamRate bool) (*Account, bool, openAISelectionFilterStats) {
	platform = NormalizeOpenAICompatiblePlatform(platform)
	compactBlocked := false
	filterStats := openAISelectionFilterStats{pool: len(accounts)}
	needsUpstreamCheck := s.needsUpstreamChannelRestrictionCheck(ctx, groupID)
	eligible := make([]*Account, 0, len(accounts))
	compactTiers := make(map[int64]int, len(accounts))

	for i := range accounts {
		acc := &accounts[i]

		// 跳过被排除的账号
		// Skip excluded accounts
		if _, excluded := excludedIDs[acc.ID]; excluded {
			filterStats.exclude("excluded")
			continue
		}

		fresh := s.resolveFreshSchedulableOpenAIAccountBeforeProfit(ctx, acc, platform, requestedModel, false, requiredCapability)
		if fresh == nil {
			filterStats.exclude("ineligible")
			continue
		}
		fresh = s.recheckSelectedOpenAIAccountFromDBBeforeProfit(ctx, fresh, groupID, platform, requestedModel, false, requiredCapability)
		if fresh == nil {
			filterStats.exclude("ineligible")
			continue
		}
		if needsUpstreamCheck && s.isUpstreamModelRestrictedByChannel(ctx, *groupID, fresh, requestedModel, requireCompact) {
			filterStats.exclude("channel_restricted")
			continue
		}
		if vetoed, reason := openAIProfitControlVetoReason(ctx, fresh); vetoed {
			filterStats.exclude(reason)
			continue
		}
		compactTier := 0
		if requireCompact {
			compactTier = openAICompactSupportTier(fresh)
			if compactTier == 0 {
				compactBlocked = true
				filterStats.exclude("compact_unsupported")
				continue
			}
		}

		eligible = append(eligible, fresh)
		compactTiers[fresh.ID] = compactTier
	}

	if len(eligible) == 0 {
		return nil, compactBlocked, filterStats
	}
	rateOrder := openAILegacyUpstreamRateOrder{}
	if preferLowUpstreamRate {
		rateOrder = newOpenAILegacyUpstreamRateOrder(eligible, time.Now(), s.openAIOAuthSchedulingRateMultiplier(ctx))
	}
	sort.SliceStable(eligible, func(i, j int) bool {
		a, b := eligible[i], eligible[j]
		if requireCompact && compactTiers[a.ID] != compactTiers[b.ID] {
			return compactTiers[a.ID] > compactTiers[b.ID]
		}
		if rateCmp := rateOrder.compare(a, b); rateCmp != 0 {
			return rateCmp < 0
		}
		return s.isBetterAccount(a, b)
	})
	return eligible[0], compactBlocked, filterStats
}

func (s *OpenAIGatewayService) isBetterAccount(candidate, current *Account) bool {
	if candidate.Priority < current.Priority {
		return true
	}
	if candidate.Priority > current.Priority {
		return false
	}
	switch {
	case candidate.LastUsedAt == nil && current.LastUsedAt != nil:
		return true
	case candidate.LastUsedAt != nil && current.LastUsedAt == nil:
		return false
	case candidate.LastUsedAt == nil && current.LastUsedAt == nil:
		return false
	default:
		return candidate.LastUsedAt.Before(*current.LastUsedAt)
	}
}

func (s *OpenAIGatewayService) SelectAccountWithLoadAwareness(ctx context.Context, groupID *int64, sessionHash string, requestedModel string, excludedIDs map[int64]struct{}) (*AccountSelectionResult, error) {
	ctx = withOpenAIModelListRequestSnapshot(ctx)
	ctx = s.withOpenAIQuotaAutoPauseContext(ctx)
	ctx = s.withOpenAIGroupPrivacyRequirement(ctx, groupID)
	// 分组利润控制：legacy 公共入口同样装门，保证不经
	// selectAccountWithScheduler 的调用方也无法绕过利润准入。
	ctx = s.withOpenAIProfitControlGate(ctx, groupID)
	selection, _, err := selectOpenAIAccountByImageSizePasses(ctx, func(passCtx context.Context) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
		selected, selectErr := s.selectAccountWithLoadAwareness(passCtx, groupID, PlatformOpenAI, sessionHash, requestedModel, openAIImageSizeScanExclusions(passCtx, excludedIDs), false, "", true)
		return selected, OpenAIAccountScheduleDecision{}, selectErr
	})
	return selection, err
}

func (s *OpenAIGatewayService) selectAccountWithLoadAwareness(ctx context.Context, groupID *int64, platform string, sessionHash string, requestedModel string, excludedIDs map[int64]struct{}, requireCompact bool, requiredCapability OpenAIEndpointCapability, useUpstreamTokenCost bool) (*AccountSelectionResult, error) {
	ctx = withOpenAIModelListRequestSnapshot(ctx)
	if _, ok := openAIForwardModelFromContext(ctx); !ok {
		ctx = WithOpenAIForwardModel(ctx, requestedModel, requireCompact)
	}
	ctx = s.withIntelligenceScheduling(ctx, OpenAIAccountScheduleRequest{GroupID: groupID, Platform: platform, SessionHash: sessionHash, RequestedModel: requestedModel, RequireCompact: requireCompact, RequiredCapability: requiredCapability})
	if s != nil && s.proxyResolver != nil {
		s.proxyResolver.RegisterAccountProxyPoolSession(ctx, sessionHash)
	}
	platform = NormalizeOpenAICompatiblePlatform(platform)
	if restrictionErr := s.channelPricingRestrictionError(ctx, groupID, requestedModel); restrictionErr != nil {
		slog.Warn("channel pricing restriction blocked request",
			"group_id", derefGroupID(groupID),
			"model", requestedModel)
		return nil, restrictionErr
	}

	cfg := s.schedulingConfig()
	preferLowUpstreamRate := useUpstreamTokenCost && s.isOpenAILowUpstreamRatePriorityEnabled(ctx)
	needsUpstreamCheck := s.needsUpstreamChannelRestrictionCheck(ctx, groupID)
	var stickyAccountID int64
	if sessionHash != "" && s.cache != nil {
		if accountID, err := s.getStickySessionAccountID(ctx, groupID, sessionHash); err == nil {
			stickyAccountID = accountID
		}
	}
	ctx = withOpenAIImageSizeStickyAccount(ctx, stickyAccountID)
	preserveExistingStickyBinding := openAIImageSizeSpilloverPass(ctx)
	if stickyAccountID > 0 {
		stickyScheduler := &defaultOpenAIAccountScheduler{service: s, stats: s.openaiAccountStats}
		stickySelection, escapedStickyAccountID, _, stickyErr := stickyScheduler.selectBySessionHash(ctx, OpenAIAccountScheduleRequest{
			GroupID:                  groupID,
			Platform:                 platform,
			SessionHash:              sessionHash,
			StickyAccountID:          stickyAccountID,
			SubscriptionPriority:     s.isOpenAIAdvancedSchedulerSubscriptionPriorityEnabled(ctx),
			LegacyLoadAwareness:      true,
			UseUpstreamTokenCost:     useUpstreamTokenCost,
			RequestedModel:           requestedModel,
			RequiredTransport:        OpenAIUpstreamTransportAny,
			RequiredCapability:       requiredCapability,
			RequireCompact:           requireCompact,
			SkipGroupMembershipCheck: s.shouldSkipOpenAIScheduleGroupMembershipCheck(),
			ExcludedIDs:              excludedIDs,
		})
		if stickyErr != nil {
			return nil, stickyErr
		}
		if stickySelection != nil && stickySelection.Account != nil {
			return stickySelection, nil
		}
		if escapedStickyAccountID > 0 {
			excludedIDs = addExcludedAccountID(excludedIDs, escapedStickyAccountID)
			preserveExistingStickyBinding = true
		}
		stickyAccountID = 0
	}

	selectionSessionHash := sessionHash
	if preserveExistingStickyBinding {
		selectionSessionHash = ""
		ctx = context.WithValue(ctx, openAIPreserveStickyBindingCtxKey{}, true)
	}
	if s.concurrencyService == nil || !cfg.LoadBatchEnabled {
		account, err := s.selectAccountForModelWithExclusions(ctx, groupID, platform, selectionSessionHash, requestedModel, excludedIDs, requireCompact, stickyAccountID, requiredCapability, preferLowUpstreamRate)
		if err != nil {
			return nil, err
		}
		if account.Platform == PlatformKiro {
			selection, attempted, flowErr := s.acquireKiroOpenAIAccountFlow(ctx, groupID, requestedModel, kiroOpenAIFlowCapabilities(requiredCapability), []*Account{account}, requiredCapability)
			if flowErr != nil {
				return nil, flowErr
			}
			if attempted {
				return selection, nil
			}
		}
		result, err := s.tryAcquireOpenAIImageSizeBudgetedSlot(ctx, openAIAccountSchedulingID(account), account.Concurrency)
		if err != nil {
			return nil, err
		}
		if result != nil && result.Acquired {
			return s.newAcquiredSelectionResultForRequest(ctx, account, result.ReleaseFunc, platform, requestedModel, requireCompact, requiredCapability)
		}
		if stickyAccountID > 0 && stickyAccountID == account.ID && s.concurrencyService != nil {
			waitingCount, _ := s.concurrencyService.GetAccountWaitingCount(ctx, openAIAccountSchedulingID(account))
			if waitingCount < cfg.StickySessionMaxWaiting {
				return s.newSelectionResult(ctx, account, false, nil, &AccountWaitPlan{
					AccountID:      openAIAccountSchedulingID(account),
					MaxConcurrency: account.Concurrency,
					Timeout:        cfg.StickySessionWaitTimeout,
					MaxWaiting:     cfg.StickySessionMaxWaiting,
				})
			}
		}
		return s.newSelectionResult(ctx, account, false, nil, &AccountWaitPlan{
			AccountID:      openAIAccountSchedulingID(account),
			MaxConcurrency: account.Concurrency,
			Timeout:        cfg.FallbackWaitTimeout,
			MaxWaiting:     cfg.FallbackMaxWaiting,
		})
	}

	accounts, err := s.listSchedulableAccounts(ctx, groupID, platform, accountInterfaceCapabilityFromOpenAIEndpoint(requiredCapability, requireCompact))
	if err != nil {
		return nil, err
	}
	accounts = prioritizeKiroFreeAccountsWhenAvailable(ctx, s.settingService, accounts, requestedModel)
	if len(accounts) == 0 {
		return nil, noAvailableOpenAISelectionError(requestedModel, false, openAISelectionFilterStats{}.summary(""))
	}

	isExcluded := func(accountID int64) bool {
		if excludedIDs == nil {
			return false
		}
		_, excluded := excludedIDs[accountID]
		return excluded
	}

	// ============ Layer 2: Load-aware selection ============
	// selectBySessionHash above already handled a valid sticky account according
	// to the configured no-slot action. Reaching Layer 2 means the sticky account
	// was invalid or explicitly escaped, so only the latter preserves its binding.
	preserveStickyBinding := preserveExistingStickyBinding
	// Per-pass parent-health cache avoids repeated DB calls when multiple shadow
	// accounts share the same parent.
	parentCacheL2 := make(map[int64]*Account)
	parentLookupL2 := func(id int64) *Account {
		if account, ok := parentCacheL2[id]; ok {
			return account
		}
		if s.accountRepo == nil {
			return nil
		}
		account, parentErr := s.accountRepo.GetByID(ctx, id)
		recordOpenAIImageSizeScanError(ctx, parentErr)
		parentCacheL2[id] = account
		return account
	}
	baseCandidateCount := 0
	filterStats := openAISelectionFilterStats{pool: len(accounts)}
	candidates := make([]*Account, 0, len(accounts))
	for i := range accounts {
		acc, excelReason, resourceErr := s.resolveOpenAIExcelSchedulingAccountWithReason(ctx, &accounts[i])
		if resourceErr != nil || acc == nil {
			recordOpenAIImageSizeScanError(ctx, resourceErr)
			filterStats.exclude(orExcelResourceReason(excelReason))
			continue
		}
		if isExcluded(acc.ID) {
			filterStats.exclude("excluded")
			continue
		}
		// Scheduler snapshots can be temporarily stale (bucket rebuild is throttled);
		// re-check schedulability here so recently rate-limited/overloaded accounts
		// are not selected again before the bucket is rebuilt.
		if reason := openAICompatibleAccountEligibilityFailureReason(ctx, acc, platform, requestedModel, requireCompact, requiredCapability, s.settingService); reason != "" {
			filterStats.exclude(reason)
			continue
		}
		if !parentHealthyForShadow(acc, parentLookupL2) {
			filterStats.exclude("shadow_parent_unhealthy")
			continue
		}
		if s.isOpenAIAccountRequestRuntimeBlockedWithContext(ctx, acc, requestedModel, requireCompact) {
			filterStats.exclude("runtime_blocked")
			continue
		}
		if needsUpstreamCheck && s.isUpstreamModelRestrictedByChannel(ctx, *groupID, acc, requestedModel, requireCompact) {
			filterStats.exclude("channel_upstream_restricted")
			continue
		}
		baseCandidateCount++
		candidates = append(candidates, acc)
	}
	if len(candidates) == 0 {
		return nil, noAvailableOpenAISelectionError(requestedModel, false, filterStats.summary(""))
	}
	// Sticky routing was handled above; the load-balanced pool gets one entry
	// per shared Excel resource before randomizing equally ranked candidates.
	candidates = deduplicateOpenAIExcelResourceCandidates(candidates, OpenAIAccountScheduleRequest{})
	rateOrder := openAILegacyUpstreamRateOrder{}
	if preferLowUpstreamRate {
		rateOrder = newOpenAILegacyUpstreamRateOrder(candidates, time.Now(), s.openAIOAuthSchedulingRateMultiplier(ctx))
	}

	accountLoads := buildOpenAIAccountLoadRequest(candidates)

	tryAcquireFromLoadMap := func(loadMap map[int64]*AccountLoadInfo) (*AccountSelectionResult, bool, error) {
		available := make([]accountWithLoad, 0, len(candidates))
		for _, acc := range candidates {
			loadInfo := loadMap[openAIAccountSchedulingID(acc)]
			if loadInfo == nil {
				loadInfo = &AccountLoadInfo{AccountID: openAIAccountSchedulingID(acc)}
			}
			if loadInfo.LoadRate < 100 {
				available = append(available, accountWithLoad{account: acc, loadInfo: loadInfo})
			}
		}
		if len(available) == 0 {
			return nil, false, nil
		}
		sort.SliceStable(available, func(i, j int) bool {
			a, b := available[i], available[j]
			if a.account.Priority != b.account.Priority {
				return a.account.Priority < b.account.Priority
			}
			if a.loadInfo.LoadRate != b.loadInfo.LoadRate {
				return a.loadInfo.LoadRate < b.loadInfo.LoadRate
			}
			switch {
			case a.account.LastUsedAt == nil && b.account.LastUsedAt != nil:
				return true
			case a.account.LastUsedAt != nil && b.account.LastUsedAt == nil:
				return false
			case a.account.LastUsedAt == nil && b.account.LastUsedAt == nil:
				return false
			default:
				return a.account.LastUsedAt.Before(*b.account.LastUsedAt)
			}
		})
		shuffleWithinSortGroups(available)
		if rateOrder.enabled {
			sort.SliceStable(available, func(i, j int) bool {
				return rateOrder.compare(available[i].account, available[j].account) < 0
			})
		}

		selectionOrder := make([]accountWithLoad, 0, len(available))
		if requireCompact {
			appendTier := func(out []accountWithLoad, tier int) []accountWithLoad {
				for _, item := range available {
					if openAICompactSupportTier(item.account) == tier {
						out = append(out, item)
					}
				}
				return out
			}
			selectionOrder = appendTier(selectionOrder, 2)
			selectionOrder = appendTier(selectionOrder, 1)
			// tier 0 候选作为兜底追加：DB recheck 时若发现 cache tier 0 实际
			// 已升级为 1/2（探测刚跑完，cache 尚未刷新），仍可正常命中。
			selectionOrder = appendTier(selectionOrder, 0)
		} else {
			selectionOrder = append(selectionOrder, available...)
		}

		kiroFlowCandidates := make([]*Account, 0)
		for _, item := range selectionOrder {
			fresh := s.resolveFreshSchedulableOpenAIAccount(ctx, item.account, platform, requestedModel, false, requiredCapability)
			if fresh == nil {
				continue
			}
			fresh = s.recheckSelectedOpenAIAccountFromDB(ctx, fresh, groupID, platform, requestedModel, requireCompact, requiredCapability)
			if fresh == nil {
				continue
			}
			if needsUpstreamCheck && s.isUpstreamModelRestrictedByChannel(ctx, *groupID, fresh, requestedModel, requireCompact) {
				continue
			}
			if fresh.Platform == PlatformKiro {
				kiroFlowCandidates = append(kiroFlowCandidates, fresh)
				continue
			}
			result, err := s.tryAcquireOpenAIImageSizeBudgetedSlot(ctx, openAIAccountSchedulingID(fresh), fresh.Concurrency)
			if err != nil {
				return nil, true, err
			}
			if result != nil && result.Acquired {
				selection, selectErr := s.newAcquiredSelectionResultForRequest(ctx, fresh, result.ReleaseFunc, platform, requestedModel, requireCompact, requiredCapability)
				if isOpenAISelectedAccountInvalidAfterHydration(selectErr) {
					continue
				}
				if selectErr != nil {
					return nil, true, selectErr
				}
				if sessionHash != "" && !preserveStickyBinding && !gatewayProfitControlGateActive(ctx) && !openAIImageHTTPSizeAdmission(ctx) {
					_ = s.setStickySessionAccountID(ctx, groupID, sessionHash, fresh.ID, openaiStickySessionTTL)
				}
				return selection, true, nil
			}
		}
		kiroSelection, _, kiroErr := s.acquireKiroOpenAIAccountFlow(ctx, groupID, requestedModel, kiroOpenAIFlowCapabilities(requiredCapability), kiroFlowCandidates, requiredCapability)
		if isOpenAISelectedAccountInvalidAfterHydration(kiroErr) {
			kiroErr = nil
		}
		if kiroErr != nil {
			return nil, true, kiroErr
		}
		if kiroSelection != nil {
			if sessionHash != "" && !preserveStickyBinding && !gatewayProfitControlGateActive(ctx) && !openAIImageHTTPSizeAdmission(ctx) {
				_ = s.setStickySessionAccountID(ctx, groupID, sessionHash, kiroSelection.Account.ID, openaiStickySessionTTL)
			}
			return kiroSelection, true, nil
		}
		return nil, true, nil
	}

	loadMap, err := s.concurrencyService.GetAccountsLoadBatch(ctx, accountLoads)
	if err != nil {
		ordered := append([]*Account(nil), candidates...)
		sortAccountsByPriorityAndLastUsed(ordered, false)
		if rateOrder.enabled {
			sort.SliceStable(ordered, func(i, j int) bool {
				return rateOrder.compare(ordered[i], ordered[j]) < 0
			})
		}
		if requireCompact {
			ordered = prioritizeOpenAICompactAccounts(ordered)
		}
		for _, acc := range ordered {
			fresh := s.resolveFreshSchedulableOpenAIAccount(ctx, acc, platform, requestedModel, false, requiredCapability)
			if fresh == nil {
				continue
			}
			fresh = s.recheckSelectedOpenAIAccountFromDB(ctx, fresh, groupID, platform, requestedModel, requireCompact, requiredCapability)
			if fresh == nil {
				continue
			}
			if needsUpstreamCheck && s.isUpstreamModelRestrictedByChannel(ctx, *groupID, fresh, requestedModel, requireCompact) {
				continue
			}
			if fresh.Platform == PlatformKiro {
				selection, attempted, flowErr := s.acquireKiroOpenAIAccountFlow(ctx, groupID, requestedModel, kiroOpenAIFlowCapabilities(requiredCapability), []*Account{fresh}, requiredCapability)
				if flowErr != nil {
					return nil, flowErr
				}
				if attempted {
					if selection != nil && sessionHash != "" && !preserveStickyBinding && !gatewayProfitControlGateActive(ctx) && !openAIImageHTTPSizeAdmission(ctx) {
						_ = s.setStickySessionAccountID(ctx, groupID, sessionHash, selection.Account.ID, openaiStickySessionTTL)
					}
					if selection != nil {
						return selection, nil
					}
					continue
				}
			}
			result, err := s.tryAcquireOpenAIImageSizeBudgetedSlot(ctx, openAIAccountSchedulingID(fresh), fresh.Concurrency)
			if err != nil {
				return nil, err
			}
			if result != nil && result.Acquired {
				selection, selectErr := s.newAcquiredSelectionResult(ctx, fresh, result.ReleaseFunc)
				if selectErr != nil {
					return nil, selectErr
				}
				if sessionHash != "" && !preserveStickyBinding && !gatewayProfitControlGateActive(ctx) && !openAIImageHTTPSizeAdmission(ctx) {
					_ = s.setStickySessionAccountID(ctx, groupID, sessionHash, fresh.ID, openaiStickySessionTTL)
				}
				return selection, nil
			}
		}
	} else {
		if selection, attempted, selectErr := tryAcquireFromLoadMap(loadMap); selectErr != nil {
			return nil, selectErr
		} else if selection != nil {
			return selection, nil
		} else if attempted {
			if freshLoadMap, freshErr := s.concurrencyService.GetAccountsLoadBatchFresh(ctx, accountLoads); freshErr == nil {
				if selection, _, selectErr := tryAcquireFromLoadMap(freshLoadMap); selectErr != nil {
					return nil, selectErr
				} else if selection != nil {
					return selection, nil
				}
			}
		}
	}

	// ============ Layer 3: Fallback wait ============
	sortAccountsByPriorityAndLastUsed(candidates, false)
	if rateOrder.enabled {
		sort.SliceStable(candidates, func(i, j int) bool {
			return rateOrder.compare(candidates[i], candidates[j]) < 0
		})
	}
	if requireCompact {
		candidates = prioritizeOpenAICompactAccounts(candidates)
	}
	for _, acc := range candidates {
		fresh := s.resolveFreshSchedulableOpenAIAccount(ctx, acc, platform, requestedModel, false, requiredCapability)
		if fresh == nil {
			continue
		}
		fresh = s.recheckSelectedOpenAIAccountFromDB(ctx, fresh, groupID, platform, requestedModel, requireCompact, requiredCapability)
		if fresh == nil {
			continue
		}
		if needsUpstreamCheck && s.isUpstreamModelRestrictedByChannel(ctx, *groupID, fresh, requestedModel, requireCompact) {
			continue
		}
		if fresh.Platform == PlatformKiro {
			continue
		}
		return s.newSelectionResult(ctx, fresh, false, nil, &AccountWaitPlan{
			AccountID:      openAIAccountSchedulingID(fresh),
			MaxConcurrency: fresh.Concurrency,
			Timeout:        cfg.FallbackWaitTimeout,
			MaxWaiting:     cfg.FallbackMaxWaiting,
		})
	}

	if requireCompact && baseCandidateCount > 0 {
		return nil, ErrNoAvailableCompactAccounts
	}
	return nil, ErrNoAvailableAccounts
}

func (s *OpenAIGatewayService) listSchedulableAccounts(ctx context.Context, groupID *int64, platform string, capabilities ...AccountInterfaceCapability) ([]Account, error) {
	platform = NormalizeOpenAICompatiblePlatform(platform)
	if platform == PlatformOpenAI {
		capability := AccountInterfaceCapabilityText
		if len(capabilities) > 0 {
			capability = capabilities[0]
		}
		return s.listSchedulableAccountsForOpenAIInterface(ctx, groupID, capability)
	}
	return s.listSchedulableAccountsForPlatform(ctx, groupID, platform)
}

func (s *OpenAIGatewayService) listNativeOpenAISchedulableAccounts(ctx context.Context, groupID *int64) ([]Account, error) {
	return s.listSchedulableAccountsForPlatform(ctx, groupID, PlatformOpenAI)
}

func (s *OpenAIGatewayService) listSchedulableAccountsForPlatform(ctx context.Context, groupID *int64, platform string) ([]Account, error) {
	return s.listSchedulableAccountsForPlatformWithOptions(ctx, groupID, platform, openAIInterfaceAccountListOptions{})
}

func (s *OpenAIGatewayService) listSchedulableAccountsForPlatformWithOptions(ctx context.Context, groupID *int64, platform string, options openAIInterfaceAccountListOptions) ([]Account, error) {
	platform = NormalizeOpenAICompatiblePlatform(platform)
	if s.schedulerSnapshot != nil {
		accounts, _, err := s.schedulerSnapshot.ListSchedulableAccounts(ctx, groupID, platform, false)
		if err != nil {
			return nil, err
		}
		if options.preserveSchedulerFilterCandidates {
			accounts = s.filterOpenAIAccountsForInterfaceWithPlatform(ctx, accounts, platform, AccountInterfaceCapabilityText, false)
		} else {
			accounts = filterOpenAICompatibleAccountsForPlatform(accounts, platform)
			accounts = s.filterOpenAIAccountsBySchedulingThreshold(ctx, accounts)
			if platform == PlatformGrok {
				accounts = s.filterGrokFreeQuotaAccountsForOpenAI(ctx, accounts)
			}
		}
		if len(accounts) > 0 {
			return projectSIWCModels(ctx, s.accountRepo, s.settingService, accounts)
		}
		freshAccounts, freshErr := s.listSchedulableAccountsFromDBForPlatformWithOptions(ctx, groupID, platform, options)
		if freshErr != nil {
			return nil, fmt.Errorf("query accounts from db fallback failed: %w", freshErr)
		}
		return freshAccounts, nil
	}
	return s.listSchedulableAccountsFromDBForPlatformWithOptions(ctx, groupID, platform, options)
}

func (s *OpenAIGatewayService) listSchedulableAccountsFromDBForPlatform(ctx context.Context, groupID *int64, platform string) ([]Account, error) {
	return s.listSchedulableAccountsFromDBForPlatformWithOptions(ctx, groupID, platform, openAIInterfaceAccountListOptions{})
}

func (s *OpenAIGatewayService) listSchedulableAccountsFromDBForPlatformWithOptions(ctx context.Context, groupID *int64, platform string, options openAIInterfaceAccountListOptions) ([]Account, error) {
	platform = NormalizeOpenAICompatiblePlatform(platform)
	var accounts []Account
	var err error
	if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple {
		accounts, err = s.accountRepo.ListSchedulableByPlatform(ctx, platform)
	} else if groupID != nil {
		accounts, err = s.accountRepo.ListSchedulableByGroupIDAndPlatform(ctx, *groupID, platform)
	} else {
		accounts, err = s.accountRepo.ListSchedulableUngroupedByPlatform(ctx, platform)
	}
	if err != nil {
		return nil, fmt.Errorf("query accounts failed: %w", err)
	}
	if options.preserveSchedulerFilterCandidates {
		accounts = s.filterOpenAIAccountsForInterfaceWithPlatform(ctx, accounts, platform, AccountInterfaceCapabilityText, false)
		return projectSIWCModels(ctx, s.accountRepo, s.settingService, accounts)
	}
	accounts = filterOpenAICompatibleAccountsForPlatform(accounts, platform)
	accounts = s.filterOpenAIAccountsBySchedulingThreshold(ctx, accounts)
	if platform == PlatformGrok {
		accounts = s.filterGrokFreeQuotaAccountsForOpenAI(ctx, accounts)
	}
	return projectSIWCModels(ctx, s.accountRepo, s.settingService, accounts)
}

func filterNativeOpenAIAccounts(accounts []Account) []Account {
	return filterOpenAICompatibleAccountsForPlatform(accounts, PlatformOpenAI)
}

func filterOpenAICompatibleAccountsForPlatform(accounts []Account, platform string) []Account {
	if len(accounts) == 0 {
		return accounts
	}
	platform = NormalizeOpenAICompatiblePlatform(platform)
	filtered := make([]Account, 0, len(accounts))
	for i := range accounts {
		if accounts[i].Platform == platform && (platform == PlatformKiro || accounts[i].IsOpenAICompatible()) {
			filtered = append(filtered, accounts[i])
		}
	}
	return filtered
}

func (s *OpenAIGatewayService) filterOpenAIAccountsForInterface(ctx context.Context, accounts []Account, capability AccountInterfaceCapability) []Account {
	return s.filterOpenAIAccountsForInterfaceWithPlatform(ctx, accounts, PlatformOpenAI, capability, true)
}

func (s *OpenAIGatewayService) filterOpenAIAccountsForInterfaceBeforeSchedulerVetoes(ctx context.Context, accounts []Account, capability AccountInterfaceCapability) []Account {
	return s.filterOpenAIAccountsForInterfaceWithPlatform(ctx, accounts, PlatformOpenAI, capability, false)
}

func (s *OpenAIGatewayService) filterOpenAIAccountsForInterfaceWithPlatform(ctx context.Context, accounts []Account, platform string, capability AccountInterfaceCapability, applySchedulerVetoes bool) []Account {
	if len(accounts) == 0 {
		return accounts
	}
	platform = NormalizeOpenAICompatiblePlatform(platform)
	filtered := make([]Account, 0, len(accounts))
	for i := range accounts {
		account := &accounts[i]
		if account.IsBasispointsExcelShadow() && !account.excelParentResolved {
			// Source rows already carry ordinary route health. Model and image
			// admission need the parent tier's defaults, hydrated by the resolver.
			if isOpenAICompatibleAccountPlatformEligible(account, platform) && account.IsSchedulable() {
				filtered = append(filtered, *account)
			}
			continue
		}
		if !isOpenAICompatibleAccountPlatformEligible(account, platform) ||
			account.Platform != PlatformKiro && !account.IsOpenAICompatible() ||
			(!applySchedulerVetoes && !isOpenAIAccountBaseSchedulableForCandidates(account)) ||
			(applySchedulerVetoes && !account.IsSchedulableForModelWithContext(ctx, "")) ||
			!isOpenAIAccountRequestedModelCompatible(ctx, account, "", s.settingService) ||
			!openAICompatibleAccountCanServeEndpoint(account, platform, capability) {
			continue
		}
		if applySchedulerVetoes {
			if account.IsOpenAI() {
				if paused, _ := shouldAutoPauseOpenAIAccountByQuota(ctx, account); paused {
					continue
				}
			}
			if account.IsGrok() {
				if paused, _ := shouldAutoPauseGrokAccountByQuota(account); paused {
					continue
				}
			}
			if vetoed, _ := openAIProfitControlVetoReason(ctx, account); vetoed {
				continue
			}
		}
		filtered = append(filtered, *account)
	}
	if applySchedulerVetoes {
		filtered = s.filterOpenAIAccountsBySchedulingThreshold(ctx, filtered)
		filtered = s.filterGrokFreeQuotaAccountsForOpenAI(ctx, filtered)
	}
	return filtered
}

func isOpenAIAccountBaseSchedulableForCandidates(account *Account) bool {
	if account == nil || !account.IsActive() || !account.Schedulable {
		return false
	}
	now := time.Now()
	if account.AutoPauseOnExpired && account.ExpiresAt != nil && !now.Before(*account.ExpiresAt) {
		return false
	}
	if account.IgnoresOpenAITransientSchedulingState() {
		return true
	}
	return (account.OverloadUntil == nil || !now.Before(*account.OverloadUntil)) &&
		(account.RateLimitResetAt == nil || !now.Before(*account.RateLimitResetAt)) &&
		(account.TempUnschedulableUntil == nil || !now.Before(*account.TempUnschedulableUntil))
}

type openAIInterfaceAccountListOptions struct {
	preserveSchedulerFilterCandidates bool
}

func (s *OpenAIGatewayService) listSchedulableAccountsForOpenAIInterface(ctx context.Context, groupID *int64, capability AccountInterfaceCapability) ([]Account, error) {
	return s.listSchedulableAccountsForOpenAIInterfaceWithOptions(ctx, groupID, capability, openAIInterfaceAccountListOptions{})
}

func (s *OpenAIGatewayService) listSchedulableAccountsForOpenAIInterfaceWithOptions(
	ctx context.Context,
	groupID *int64,
	capability AccountInterfaceCapability,
	options openAIInterfaceAccountListOptions,
) ([]Account, error) {
	if capability == "" {
		capability = AccountInterfaceCapabilityText
	}
	if s.schedulerSnapshot != nil {
		accounts, _, err := s.schedulerSnapshot.ListSchedulableAccountsForCapability(ctx, groupID, PlatformOpenAI, false, capability)
		if err != nil {
			return nil, err
		}
		if options.preserveSchedulerFilterCandidates {
			accounts = s.filterOpenAIAccountsForInterfaceBeforeSchedulerVetoes(ctx, accounts, capability)
		} else {
			accounts = s.filterOpenAIAccountsForInterface(ctx, accounts, capability)
		}
		if len(accounts) > 0 {
			return projectSIWCModels(ctx, s.accountRepo, s.settingService, accounts)
		}
		freshAccounts, freshErr := s.listSchedulableAccountsFromDBForOpenAIInterfaceWithOptions(ctx, groupID, capability, options)
		if freshErr != nil {
			return nil, fmt.Errorf("query accounts from db fallback failed: %w", freshErr)
		}
		return freshAccounts, nil
	}
	return s.listSchedulableAccountsFromDBForOpenAIInterfaceWithOptions(ctx, groupID, capability, options)
}

func (s *OpenAIGatewayService) listSchedulableAccountsFromDB(ctx context.Context, groupID *int64) ([]Account, error) {
	return s.listSchedulableAccountsFromDBForOpenAIInterface(ctx, groupID, AccountInterfaceCapabilityText)
}

func (s *OpenAIGatewayService) listSchedulableAccountsFromDBForOpenAIInterface(ctx context.Context, groupID *int64, capability AccountInterfaceCapability) ([]Account, error) {
	return s.listSchedulableAccountsFromDBForOpenAIInterfaceWithOptions(ctx, groupID, capability, openAIInterfaceAccountListOptions{})
}

func (s *OpenAIGatewayService) listSchedulableAccountsFromDBForOpenAIInterfaceWithOptions(ctx context.Context, groupID *int64, capability AccountInterfaceCapability, options openAIInterfaceAccountListOptions) ([]Account, error) {
	if s == nil || s.accountRepo == nil {
		return nil, ErrNoAvailableAccounts
	}
	platforms := AccountCandidatePlatformsForInterface(PlatformOpenAI, capability, false)
	if len(platforms) == 0 {
		platforms = []string{PlatformOpenAI}
	}
	accounts := make([]Account, 0)
	for _, platform := range platforms {
		var platformAccounts []Account
		var err error
		if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple {
			platformAccounts, err = s.accountRepo.ListSchedulableByPlatform(ctx, platform)
		} else if groupID != nil {
			platformAccounts, err = s.accountRepo.ListSchedulableByGroupIDAndPlatform(ctx, *groupID, platform)
		} else {
			platformAccounts, err = s.accountRepo.ListSchedulableUngroupedByPlatform(ctx, platform)
		}
		if err != nil {
			return nil, wrapAccountQueryError(ctx, "query accounts failed", err)
		}
		accounts = append(accounts, platformAccounts...)
	}
	if options.preserveSchedulerFilterCandidates {
		accounts = s.filterOpenAIAccountsForInterfaceBeforeSchedulerVetoes(ctx, accounts, capability)
	} else {
		accounts = s.filterOpenAIAccountsForInterface(ctx, accounts, capability)
	}
	return projectSIWCModels(ctx, s.accountRepo, s.settingService, accounts)
}

func wrapAccountQueryError(ctx context.Context, message string, err error) error {
	if err == nil {
		return nil
	}
	if ctx != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fmt.Errorf("%s: %w", message, errors.Join(err, ctxErr))
		}
	}
	return fmt.Errorf("%s: %w", message, err)
}

func (s *OpenAIGatewayService) tryAcquireAccountSlot(ctx context.Context, accountID int64, maxConcurrency int) (*AcquireResult, error) {
	if s.concurrencyService == nil {
		return &AcquireResult{Acquired: true, ReleaseFunc: func() {}}, nil
	}
	return s.concurrencyService.AcquireAccountSlot(ctx, accountID, maxConcurrency)
}

func (s *OpenAIGatewayService) resolveFreshSchedulableOpenAIAccount(ctx context.Context, account *Account, platform string, requestedModel string, requireCompact bool, requiredCapability OpenAIEndpointCapability) *Account {
	fresh := s.resolveFreshSchedulableOpenAIAccountBeforeProfit(ctx, account, platform, requestedModel, requireCompact, requiredCapability)
	if fresh == nil {
		return nil
	}
	if vetoed, _ := openAIProfitControlVetoReason(ctx, fresh); vetoed {
		return nil
	}
	return fresh
}

func (s *OpenAIGatewayService) resolveFreshSchedulableOpenAIAccountBeforeProfit(ctx context.Context, account *Account, platform string, requestedModel string, requireCompact bool, requiredCapability OpenAIEndpointCapability) *Account {
	if account == nil {
		return nil
	}
	platform = NormalizeOpenAICompatiblePlatform(platform)

	fresh, resourceErr := s.resolveOpenAIExcelSchedulingAccount(ctx, account)
	if resourceErr != nil || fresh == nil {
		recordOpenAIImageSizeScanError(ctx, resourceErr)
		return nil
	}
	if s != nil && s.schedulerSnapshot != nil {
		current, err := s.getSchedulableAccountWithSIWCProjection(ctx, account.ID, account.siwcModelProjection)
		if err != nil || current == nil {
			recordOpenAIImageSizeScanError(ctx, err)
			return nil
		}
		fresh = current
	}
	if s == nil || !isOpenAICompatibleAccountEligibleForRequestWithSettings(ctx, fresh, platform, requestedModel, requireCompact, requiredCapability, s.settingService) {
		return nil
	}
	if !parentHealthyForShadow(fresh, s.parentAccountLookup(ctx)) {
		return nil
	}
	if s.isOpenAIAccountRequestRuntimeBlockedWithContext(ctx, fresh, requestedModel, requireCompact) ||
		s.isOpenAIAccountBlockedBySchedulingThreshold(ctx, fresh) ||
		s.isOpenAIProxyStreamQuarantined(ctx, fresh) {
		return nil
	}
	return fresh
}

// parentAccountLookup resolves shadow-account parents through the authoritative repository.
func (s *OpenAIGatewayService) parentAccountLookup(ctx context.Context) func(int64) *Account {
	return func(id int64) *Account {
		if s == nil || s.accountRepo == nil {
			return nil
		}
		account, err := s.accountRepo.GetByID(ctx, id)
		recordOpenAIImageSizeScanError(ctx, err)
		return account
	}
}

// recheckSelectedOpenAIAccountFromDBBeforeProfit performs the authoritative final
// repository/group/ordinary-gate checks without profit control.
func (s *OpenAIGatewayService) recheckSelectedOpenAIAccountFromDBBeforeProfit(ctx context.Context, account *Account, groupID *int64, platform string, requestedModel string, requireCompact bool, requiredCapability OpenAIEndpointCapability) *Account {
	latest := s.finalRecheckOpenAIAccount(ctx, account)
	if !s.openAIAccountMatchesSchedulingGroup(latest, groupID) {
		return nil
	}
	if s.openAIGroupRequiresPrivacySet(ctx, groupID) && !latest.IsPrivacySet() {
		return nil
	}
	platform = NormalizeOpenAICompatiblePlatform(platform)
	if !isOpenAICompatibleAccountEligibleForRequestWithSettings(ctx, latest, platform, requestedModel, requireCompact, requiredCapability, s.settingService) {
		return nil
	}
	if !parentHealthyForShadow(latest, s.parentAccountLookup(ctx)) {
		return nil
	}
	ctx = s.withIntelligenceCandidates(ctx, OpenAIAccountScheduleRequest{RequestedModel: requestedModel, RequireCompact: requireCompact}, []*Account{latest}, true)
	if s.isOpenAIAccountRequestRuntimeBlockedWithContext(ctx, latest, requestedModel, requireCompact) ||
		s.isOpenAIAccountBlockedBySchedulingThreshold(ctx, latest) ||
		s.isOpenAIProxyStreamQuarantined(ctx, latest) {
		return nil
	}
	return latest
}

// validateSelectedOpenAIAccountForRequest performs the request final gate,
// including the profit veto after ordinary eligibility checks.
func (s *OpenAIGatewayService) validateSelectedOpenAIAccountForRequest(ctx context.Context, account *Account, platform string, requestedModel string, requireCompact bool, requiredCapability OpenAIEndpointCapability) *Account {
	latest := s.recheckSelectedOpenAIAccountFromDBBeforeProfit(ctx, account, nil, platform, requestedModel, requireCompact, requiredCapability)
	if latest == nil {
		return nil
	}
	if vetoed, _ := openAIProfitControlVetoReason(ctx, latest); vetoed {
		return nil
	}
	return latest
}

// finalRecheckOpenAIAccount refreshes the selected account from the authoritative repository
// when one is available. Snapshot-only/degraded constructions may still hydrate from the
// single-account cache, but a cache miss must not discard the already validated candidate.
func (s *OpenAIGatewayService) finalRecheckOpenAIAccount(ctx context.Context, account *Account) *Account {
	current, _ := s.finalRecheckOpenAIAccountWithError(ctx, account)
	return current
}

func (s *OpenAIGatewayService) finalRecheckOpenAIAccountWithError(ctx context.Context, account *Account) (*Account, error) {
	if account == nil {
		return nil, nil
	}
	resolve := func(current *Account) (*Account, error) {
		if current.IsOpenAISiwc() {
			if s == nil || s.accountRepo == nil {
				return nil, nil
			}
			parent, err := siwcModelParent(ctx, s.accountRepo, current)
			if err != nil {
				return nil, err
			}
			copy := *current
			copy.siwcModelProjection = newSIWCModelProjection(ctx, s.settingService, current, parent)
			return &copy, nil
		}
		latest, err := s.resolveOpenAIExcelSchedulingAccount(ctx, current)
		return latest, recordOpenAIImageSizeScanError(ctx, err)
	}
	if s != nil && s.accountRepo != nil {
		current, err := s.accountRepo.GetByID(ctx, account.ID)
		if err != nil || current == nil {
			return nil, recordOpenAIImageSizeScanError(ctx, err)
		}
		return resolve(current)
	}
	if s == nil || s.schedulerSnapshot == nil {
		return resolve(account)
	}
	current, err := s.schedulerSnapshot.GetAccount(ctx, account.ID)
	if err == nil && current != nil {
		return resolve(current)
	}
	if err != nil || s.schedulerSnapshot.accountRepo != nil {
		return nil, recordOpenAIImageSizeScanError(ctx, err)
	}
	return resolve(account)
}

// recheckSelectedOpenAIAccountFromDB performs final ordinary checks, then the profit veto.
func (s *OpenAIGatewayService) recheckSelectedOpenAIAccountFromDB(ctx context.Context, account *Account, groupID *int64, platform string, requestedModel string, requireCompact bool, requiredCapability OpenAIEndpointCapability) *Account {
	latest := s.recheckSelectedOpenAIAccountFromDBBeforeProfit(ctx, account, groupID, platform, requestedModel, requireCompact, requiredCapability)
	if latest == nil {
		return nil
	}
	if vetoed, _ := openAIProfitControlVetoReason(ctx, latest); vetoed {
		return nil
	}
	return latest
}

func (s *OpenAIGatewayService) openAIAccountMatchesSchedulingGroup(account *Account, groupID *int64) bool {
	if s != nil && s.cfg != nil && s.cfg.RunMode == config.RunModeSimple {
		return account != nil
	}
	return openAIStickyAccountMatchesGroup(account, groupID)
}

func (s *OpenAIGatewayService) resolveFreshSchedulableOpenAIAccountForSchedule(ctx context.Context, account *Account, req OpenAIAccountScheduleRequest, requireCompact bool) *Account {
	fresh, err := s.resolveFreshSchedulableOpenAIAccountForScheduleWithError(ctx, account, req, requireCompact)
	if err == nil {
		return fresh
	}
	// Excel shared configuration must never fall back to a stale route row.
	if account != nil && account.IsBasispointsExcelShadow() {
		return nil
	}
	// Preserve the legacy degraded snapshot behavior for callers that do not
	// consume errors; error-aware scheduling paths use the variant below.
	if !isOpenAIAccountEligibleForScheduleRequest(account, req, requireCompact) ||
		s.settingService.openAIModelListSupportForRequest(ctx, account, req.RequestedModel, req.RequireCompact) == openAIModelListUnsupported ||
		!isOpenAIAccountModelRateLimitCompatible(ctx, account, req) {
		return nil
	}
	return account
}

func (s *OpenAIGatewayService) resolveFreshSchedulableOpenAIAccountForScheduleWithError(ctx context.Context, account *Account, req OpenAIAccountScheduleRequest, requireCompact bool) (*Account, error) {
	if account == nil {
		return nil, nil
	}

	fresh, resourceErr := s.resolveOpenAIExcelSchedulingAccount(ctx, account)
	if resourceErr != nil || fresh == nil {
		return nil, resourceErr
	}
	if s.schedulerSnapshot != nil {
		current, err := s.getSchedulableAccountWithSIWCProjection(ctx, account.ID, account.siwcModelProjection)
		if err != nil {
			return nil, err
		}
		if current != nil {
			fresh = current
		}
	}

	if !isOpenAIAccountEligibleForScheduleRequest(fresh, req, requireCompact) ||
		s.settingService.openAIModelListSupportForRequest(ctx, fresh, req.RequestedModel, req.RequireCompact) == openAIModelListUnsupported ||
		!isOpenAIAccountModelRateLimitCompatible(ctx, fresh, req) {
		return nil, nil
	}
	return fresh, nil
}

func (s *OpenAIGatewayService) validateSelectedOpenAIAccountForSchedule(account *Account, req OpenAIAccountScheduleRequest, requireCompact bool) *Account {
	if account == nil {
		return nil
	}
	if !isOpenAIAccountEligibleForScheduleRequest(account, req, requireCompact) {
		return nil
	}
	return account
}

// recheckSelectedOpenAIAccountFromDBForSchedule is the final fail-closed DB check before
// returning an acquired account or WaitPlan; snapshot hydration remains a candidate prefilter.
func (s *OpenAIGatewayService) recheckSelectedOpenAIAccountFromDBForSchedule(ctx context.Context, account *Account, req OpenAIAccountScheduleRequest, requireCompact bool) *Account {
	latest, _ := s.recheckSelectedOpenAIAccountFromDBForScheduleWithError(ctx, account, req, requireCompact)
	return latest
}

func (s *OpenAIGatewayService) recheckSelectedOpenAIAccountFromDBForScheduleWithError(ctx context.Context, account *Account, req OpenAIAccountScheduleRequest, requireCompact bool) (*Account, error) {
	latest, err := s.finalRecheckOpenAIAccountWithError(ctx, account)
	if err != nil {
		return nil, err
	}
	ctx = s.withIntelligenceCandidates(ctx, req, []*Account{latest}, true)
	if s.validateSelectedOpenAIAccountForSchedule(latest, req, requireCompact) == nil ||
		s.settingService.openAIModelListSupportForRequest(ctx, latest, req.RequestedModel, req.RequireCompact) == openAIModelListUnsupported ||
		!openAICodexCreditsAdmissionAllowed(ctx, latest, req.quotaOnly, time.Now()) ||
		s.intelligenceBlocked(ctx, latest, req.RequestedModel, requireCompact) ||
		!isOpenAIAccountModelRateLimitCompatible(ctx, latest, req) {
		return nil, nil
	}
	return latest, nil
}

func (s *OpenAIGatewayService) getSchedulableAccount(ctx context.Context, accountID int64) (*Account, error) {
	return s.getSchedulableAccountWithSIWCProjection(ctx, accountID, nil)
}

func (s *OpenAIGatewayService) getSchedulableAccountWithSIWCProjection(ctx context.Context, accountID int64, siwc *siwcModelProjection) (*Account, error) {
	var (
		account *Account
		err     error
	)
	if s.schedulerSnapshot != nil {
		account, err = s.schedulerSnapshot.GetAccount(ctx, accountID)
	} else {
		account, err = s.accountRepo.GetByID(ctx, accountID)
	}
	if err != nil || account == nil {
		return account, err
	}
	account, err = s.resolveOpenAIExcelSchedulingAccount(ctx, account)
	if err != nil || account == nil {
		return account, err
	}
	if account.IsOpenAISiwc() {
		if siwc == nil {
			fresh, parent, err := resolveSIWCModelAccount(ctx, s.accountRepo, account)
			if err != nil {
				return nil, err
			}
			siwc = newSIWCModelProjection(ctx, s.settingService, fresh, parent)
		}
		copy := *account
		copy.siwcModelProjection = siwc
		account = &copy
	}
	if s.isOpenAIAccountBlockedBySchedulingThreshold(ctx, account) {
		return nil, nil
	}
	// Legacy sticky (advanced scheduler off) must still free-gate Grok OAuth.
	if account.IsGrok() {
		if gated := s.filterGrokFreeQuotaAccountsForOpenAI(ctx, []Account{*account}); len(gated) == 0 {
			return nil, nil
		}
	}
	return account, nil
}

// filterGrokFreeQuotaAccountsForOpenAI applies the same local free soft-gate as
// GatewayService / advanced scheduler, for OpenAI-compatible legacy selection.
func (s *OpenAIGatewayService) filterGrokFreeQuotaAccountsForOpenAI(ctx context.Context, accounts []Account) []Account {
	if s == nil {
		return accounts
	}
	return filterGrokFreeQuotaAccountsCore(ctx, s.cfg, s.usageLogRepo, &openaiGrokFreeQuotaGateCache, accounts)
}

func (s *OpenAIGatewayService) filterOpenAIAccountsBySchedulingThreshold(ctx context.Context, accounts []Account) []Account {
	if len(accounts) == 0 {
		return accounts
	}

	filtered := make([]Account, 0, len(accounts))
	for i := range accounts {
		if s.isOpenAIAccountBlockedBySchedulingThreshold(ctx, &accounts[i]) {
			continue
		}
		filtered = append(filtered, accounts[i])
	}
	return filtered
}

func (s *OpenAIGatewayService) isOpenAIAccountBlockedBySchedulingThreshold(ctx context.Context, account *Account) bool {
	if s == nil || s.rateLimitService == nil || account == nil {
		return false
	}
	return s.rateLimitService.ApplyAccountSchedulingThreshold(ctx, account)
}

// recheckExcelSelectionForAdmission revalidates the route separately from its
// shared resources. Parent operational switches do not disable an Excel route,
// but changes to the selected route or resource identity require reselection.
func (s *OpenAIGatewayService) recheckExcelSelectionForAdmission(ctx context.Context, selected *Account, maxConcurrency int) (*Account, error) {
	invalid := func(id int64, err error) (*Account, error) {
		return nil, &AccountWaitPlanInvalidError{AccountID: id, Reason: AccountWaitPlanInvalidUnschedulable, Err: err}
	}
	if s == nil || s.accountRepo == nil || selected == nil {
		return invalid(0, ErrAccountNotFound)
	}
	current, err := s.accountRepo.GetByID(ctx, selected.ID)
	if err := validateAccountWaitPlanSnapshot(selected.ID, current, err, isOpenAIDefaultAccountAdmissionEligible); err != nil {
		if IsAccountWaitPlanInvalid(err) {
			return nil, err
		}
		return invalid(selected.ID, err)
	}
	if current.ID != selected.ID || !current.IsBasispointsExcelShadow() ||
		current.Platform != selected.Platform || current.Type != selected.Type ||
		current.ResourceAccountID() != selected.ResourceAccountID() {
		return invalid(selected.ID, nil)
	}
	// Selection does not carry a request group here. Preserve the admitted group
	// set (all repository representations), requiring reselection if it changes.
	groups := func(a *Account) map[int64]struct{} {
		ids := make(map[int64]struct{}, len(a.GroupIDs))
		for _, id := range a.GroupIDs {
			ids[id] = struct{}{}
		}
		for _, group := range a.Groups {
			if group != nil {
				ids[group.ID] = struct{}{}
			}
		}
		for _, group := range a.AccountGroups {
			ids[group.GroupID] = struct{}{}
		}
		return ids
	}
	oldGroups, newGroups := groups(selected), groups(current)
	if len(oldGroups) != len(newGroups) {
		return invalid(selected.ID, nil)
	}
	for id := range oldGroups {
		if !openAIStickyAccountMatchesGroup(current, &id) {
			return invalid(selected.ID, nil)
		}
	}
	latest, err := s.resolveOpenAIExcelSchedulingAccount(ctx, current)
	if err != nil || latest == nil {
		return invalid(selected.SchedulingAccountID(), err)
	}
	latest.excelSettings = selected.excelSettings
	// Retry a changed selection because the slot acquirer captured the old pool.
	oldCfg, oldPool := selected.EffectiveProxyPoolConfig()
	newCfg, newPool := latest.EffectiveProxyPoolConfig()
	if !sameFireFlyProxy(selected.ProxyID, latest.ProxyID) || oldPool != newPool || oldCfg != newCfg ||
		!sameExcelAdmissionProxy(selected.Proxy, latest.Proxy) {
		return invalid(selected.ID, nil)
	}
	// The slot acquirer has already captured this capacity. Do not mutate it.
	if latest.Concurrency > 0 && (maxConcurrency <= 0 || maxConcurrency > latest.Concurrency) {
		return invalid(selected.SchedulingAccountID(), nil)
	}
	return latest, nil
}

// Compare routing-affecting fields, not changing health telemetry or display names.
func sameExcelAdmissionProxy(a, b *Proxy) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.ID == b.ID && a.Protocol == b.Protocol && a.Host == b.Host && a.Port == b.Port &&
		a.Username == b.Username && a.Password == b.Password && a.Status == b.Status &&
		!b.IsExpired(time.Now()) &&
		a.PoolAllowsSharedAccounts() == b.PoolAllowsSharedAccounts() &&
		a.FallbackMode == b.FallbackMode && sameFireFlyProxy(a.BackupProxyID, b.BackupProxyID)
}

func (s *OpenAIGatewayService) newSelectionResult(ctx context.Context, account *Account, acquired bool, release func(), waitPlan *AccountWaitPlan, allowWait ...bool) (*AccountSelectionResult, error) {
	// 调用点传入的账号已经完成最终 DB recheck。候选枚举可以来自 snapshot，
	// 但构造最终结果时不得再次水合，否则会丢弃 fresh DB account。
	if account != nil && account.IsBasispointsExcelShadow() && account.excelSettings == nil {
		account = freezeExcelRequestSettings(account, s.settingService.GetOpenAIExcelSettings(ctx))
	}
	preferredProxyURLs := s.fireFlyReadyProxyURLs(ctx, account)
	ctx = withProxyPoolPreferredURLs(ctx, preferredProxyURLs)
	cfg := s.schedulingConfig()
	acquired, release, waitPlan, err := prepareAccountSelectionProxyPool(
		ctx,
		s.proxyResolver,
		account,
		acquired,
		release,
		waitPlan,
		cfg.FallbackWaitTimeout,
		cfg.FallbackMaxWaiting,
		allowWait...,
	)
	if err != nil {
		return nil, err
	}
	admissionCtx := openAIImageSizeAdmissionContext(ctx)
	if waitPlan != nil && account != nil && account.IsBasispointsExcelShadow() {
		waitPlan.AccountID = account.SchedulingAccountID()
		previousValidator := waitPlan.ValidateAccountForWait
		waitPlan.ValidateAccountForWait = func(waitCtx context.Context) error {
			latest, err := s.recheckExcelSelectionForAdmission(waitCtx, account, waitPlan.MaxConcurrency)
			if err != nil {
				return err
			}
			if reason := openAIImageSizeHardVetoReason(admissionCtx, latest); reason != "" {
				return &AccountWaitPlanInvalidError{AccountID: account.ID, Reason: AccountWaitPlanInvalidUnschedulable, Err: fmt.Errorf("%s", reason)}
			}
			if previousValidator != nil {
				return previousValidator(waitCtx)
			}
			return nil
		}
	} else {
		check := resolveOpenAIAccountAdmissionCheck(ctx, account)
		if !isOpenAIBackendImageAdmissionRequest(ctx, account) {
			ordinaryCheck := check
			quotaOnly, _ := ctx.Value(openAIQuotaOnlyContextKey{}).(bool)
			check = func(latest *Account, now time.Time) bool {
				return ordinaryCheck(latest, now) && openAICodexCreditsAdmissionAllowed(ctx, latest, quotaOnly, now)
			}
		}
		if _, imageSized := openAIImageSizeRoutingFromContext(admissionCtx); imageSized {
			ordinaryCheck := check
			check = func(latest *Account, now time.Time) bool {
				vetoed, _ := openAIProfitControlVetoReason(admissionCtx, latest)
				return ordinaryCheck(latest, now) && !vetoed && openAIImageSizeHardVetoReason(admissionCtx, latest) == ""
			}
		}
		waitPlan = attachAccountWaitPlanValidator(s.accountRepo, waitPlan, check)
	}
	selection := &AccountSelectionResult{
		Account:          account,
		Acquired:         acquired,
		ReleaseFunc:      release,
		WaitPlan:         waitPlan,
		AcquireProxySlot: accountProxyPoolAcquireFunc(s.proxyResolver, account, preferredProxyURLs),
	}
	return attachSelectionProfitGate(ctx, selection), nil
}

func (s *OpenAIGatewayService) fireFlyReadyProxyURLs(ctx context.Context, account *Account) []string {
	if s == nil || account == nil || !account.IsOpenAIFireFly() || s.settingService == nil || s.fireFlyAnonymousPool == nil {
		return nil
	}
	cfg, handled := account.EffectiveProxyPoolConfig()
	if !handled || cfg.Count <= 1 {
		return nil
	}
	settings, err := s.settingService.GetFireFlySettings(ctx)
	if err != nil || settings == nil || normalizeFireFlySessionPoolMode(settings.SessionPoolMode) != FireFlySessionPoolModeGlobalProxy {
		return nil
	}
	stats := s.fireFlyAnonymousPool.Stats(time.Now())
	proxyURLs := make([]string, 0, len(stats.ReadySessionsByProxyURL))
	for proxyURL, ready := range stats.ReadySessionsByProxyURL {
		if ready > 0 && strings.TrimSpace(proxyURL) != "" {
			proxyURLs = append(proxyURLs, proxyURL)
		}
	}
	return proxyURLs
}

func (s *OpenAIGatewayService) newAcquiredSelectionResult(ctx context.Context, account *Account, release func()) (*AccountSelectionResult, error) {
	return s.newSelectionResult(ctx, account, true, release, nil)
}

// NewDetachedAccountRetrySelection 为整流器等同账号内部重试构造统一的选号结果。
// 重试会脱离已取消的首轮请求上下文重新获取账号槽位，同时仍经过代理池准入，
// 因而配置多 IP 的账号会重新获取代理 IP 槽位并受每 IP 并发限制。
func (s *OpenAIGatewayService) NewDetachedAccountRetrySelection(ctx context.Context, account *Account, timeout time.Duration) (*AccountSelectionResult, error) {
	if s == nil || account == nil {
		return nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	} else {
		ctx = context.WithoutCancel(ctx)
	}
	selection, err := s.newSelectionResult(ctx, account, false, nil, &AccountWaitPlan{
		AccountID:                openAIAccountSchedulingID(account),
		MaxConcurrency:           account.Concurrency,
		Timeout:                  timeout,
		MaxWaiting:               CalculateMaxWait(account.Concurrency),
		DetachFromRequestContext: true,
	})
	if err != nil {
		return nil, err
	}
	return selection, nil
}

func (s *OpenAIGatewayService) newAcquiredSelectionResultForRequest(ctx context.Context, account *Account, release func(), platform string, requestedModel string, requireCompact bool, requiredCapability OpenAIEndpointCapability, allowWait ...bool) (*AccountSelectionResult, error) {
	if account == nil || s == nil {
		return &AccountSelectionResult{Account: account, Acquired: true, ReleaseFunc: release}, nil
	}
	if account.Platform != PlatformKiro || platform != PlatformKiro {
		if s.validateSelectedOpenAIAccountForRequest(ctx, account, platform, requestedModel, requireCompact, requiredCapability) != nil {
			if release != nil {
				release()
			}
			return nil, &openAISelectedAccountInvalidAfterHydrationError{
				accountID:      account.ID,
				requestedModel: requestedModel,
			}
		}
	}
	return s.newSelectionResult(ctx, account, true, release, nil, allowWait...)
}

func (s *OpenAIGatewayService) acquireKiroOpenAIAccountFlow(ctx context.Context, groupID *int64, requestedModel string, capabilities []string, candidates []*Account, requiredCapability ...OpenAIEndpointCapability) (*AccountSelectionResult, bool, error) {
	return s.acquireKiroOpenAIAccountFlowWithWaitPolicy(ctx, groupID, requestedModel, capabilities, candidates, true, requiredCapability...)
}

func (s *OpenAIGatewayService) acquireKiroOpenAIAccountFlowWithWaitPolicy(ctx context.Context, groupID *int64, requestedModel string, capabilities []string, candidates []*Account, allowWait bool, requiredCapability ...OpenAIEndpointCapability) (*AccountSelectionResult, bool, error) {
	if s == nil || len(candidates) == 0 {
		return nil, false, nil
	}
	kiroCandidates := make([]*Account, 0, len(candidates))
	ids := make([]int64, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate == nil || candidate.Platform != PlatformKiro {
			continue
		}
		kiroCandidates = append(kiroCandidates, candidate)
		ids = append(ids, candidate.ID)
	}
	if len(kiroCandidates) == 0 {
		return nil, false, nil
	}

	if s.kiroAccountFlowLimiter == nil {
		return nil, true, errors.New("kiro account flow limiter is not configured")
	}
	settings, err := s.settingService.kiroSettingsCachedWithError(ctx)
	if err != nil {
		slog.Warn("kiro account flow settings unavailable", "error", err)
		return nil, true, fmt.Errorf("kiro account flow settings unavailable: %w", err)
	}
	flowOptions := KiroAccountFlowLimiterOptions{
		AccountRequestInterval: time.Duration(settings.AccountRequestIntervalSeconds) * time.Second,
		AccountQueueTimeout:    time.Duration(settings.AccountQueueTimeoutSeconds) * time.Second,
		AccountQueueMaxSize:    settings.AccountQueueMaxSize,
	}
	poolModel := canonicalKiroAccountFlowPoolModel(requestedModel, kiroCandidates)
	poolHash := KiroAccountFlowPoolHash(ids, derefGroupID(groupID), poolModel, capabilities)
	logAccountID := int64(0)
	if len(kiroCandidates) > 0 && kiroCandidates[0] != nil {
		logAccountID = kiroCandidates[0].ID
	}
	slog.Debug("kiro account flow acquire start",
		"kiro_flow_queue_key", poolHash,
		"pool_hash", poolHash,
		"position_ahead", 0,
		"queue_length", -1,
		"queue_max_size", flowOptions.AccountQueueMaxSize,
		"queue_timeout_seconds", flowOptions.AccountQueueTimeout.Seconds(),
		"account_id", logAccountID,
		"cooldown_ms", flowOptions.AccountRequestInterval.Milliseconds(),
		"interval_seconds", flowOptions.AccountRequestInterval.Seconds(),
	)
	result, err := s.kiroAccountFlowLimiter.Acquire(ctx, KiroAccountFlowAcquireRequest{
		PoolHash: poolHash,
		Accounts: kiroCandidates,
		Options:  flowOptions,
		NoWait:   !allowWait,
	})
	if err != nil {
		slog.Warn("kiro account flow acquire failed",
			"kiro_flow_queue_key", poolHash,
			"pool_hash", poolHash,
			"position_ahead", -1,
			"queue_length", -1,
			"queue_max_size", flowOptions.AccountQueueMaxSize,
			"queue_timeout_seconds", flowOptions.AccountQueueTimeout.Seconds(),
			"account_id", logAccountID,
			"cooldown_ms", flowOptions.AccountRequestInterval.Milliseconds(),
			"interval_seconds", flowOptions.AccountRequestInterval.Seconds(),
			"error", err,
		)
		return nil, true, err
	}
	if result == nil || result.Account == nil {
		return nil, true, nil
	}
	capability := OpenAIEndpointCapabilityAny
	if len(requiredCapability) > 0 {
		capability = requiredCapability[0]
	}
	selection, err := s.newAcquiredSelectionResultForRequest(ctx, result.Account, result.Release, PlatformKiro, requestedModel, false, capability, false)
	if err != nil {
		return nil, true, err
	}
	return selection, true, nil
}

func canonicalKiroAccountFlowPoolModel(requestedModel string, candidates []*Account) string {
	fallback := strings.TrimSpace(requestedModel)
	if fallback == "" {
		return fallback
	}
	canonical := ""
	matchedAny := false
	for _, candidate := range candidates {
		if candidate == nil || candidate.Platform != PlatformKiro {
			continue
		}
		mappedModel := resolveKiroMappedModel(candidate, fallback)
		mappedModel = strings.TrimSpace(mappedModel)
		if mappedModel == "" {
			return fallback
		}
		if !matchedAny {
			canonical = mappedModel
			matchedAny = true
			continue
		}
		if canonical != mappedModel {
			return fallback
		}
	}
	if !matchedAny {
		return fallback
	}
	return canonical
}

func kiroOpenAIFlowCapabilities(requiredCapability OpenAIEndpointCapability, extra ...string) []string {
	caps := make([]string, 0, 1+len(extra))
	if capability := strings.TrimSpace(string(normalizeOpenAIEndpointCapability(requiredCapability))); capability != "" {
		caps = append(caps, capability)
	}
	for _, item := range extra {
		item = strings.TrimSpace(item)
		if item == "" || isOpenAIUpstreamTransportFlowDimension(item) {
			continue
		}
		caps = append(caps, item)
	}
	return caps
}

func isOpenAIUpstreamTransportFlowDimension(value string) bool {
	switch OpenAIUpstreamTransport(value) {
	case OpenAIUpstreamTransportHTTPSSE,
		OpenAIUpstreamTransportResponsesWebsocket,
		OpenAIUpstreamTransportResponsesWebsocketV2:
		return true
	default:
		return false
	}
}

func (s *OpenAIGatewayService) schedulingConfig() config.GatewaySchedulingConfig {
	if s.cfg != nil {
		return s.cfg.Gateway.Scheduling
	}
	return config.GatewaySchedulingConfig{
		StickySessionMaxWaiting:  3,
		StickySessionWaitTimeout: 45 * time.Second,
		FallbackWaitTimeout:      30 * time.Second,
		FallbackMaxWaiting:       100,
		LoadBatchEnabled:         true,
		SlotCleanupInterval:      30 * time.Second,
	}
}

// Ordinary interface buckets intentionally omit OpenAI Login/Web accounts.
// Restore them only on an otherwise empty scheduler pool so the unified filter
// can report login_backend_only; request compatibility still prevents selection.
func shouldPreserveOpenAILoginCandidatesForScheduleDiagnostics(req OpenAIAccountScheduleRequest) bool {
	return NormalizeOpenAICompatiblePlatform(req.Platform) == PlatformOpenAI &&
		strings.TrimSpace(req.RequiredAccountPlatform) == "" &&
		!req.RequireCompact &&
		!req.RequireOpenAIWebBackendEnabled &&
		!req.RequireOpenAIImagesBackendEnabled &&
		req.RequiredImageCapability == "" &&
		!req.IgnoreRateLimitForBackendImages
}

func (s *OpenAIGatewayService) listOpenAILoginScheduleDiagnosticCandidatesFromDB(ctx context.Context, req OpenAIAccountScheduleRequest) ([]Account, error) {
	if !shouldPreserveOpenAILoginCandidatesForScheduleDiagnostics(req) {
		return nil, nil
	}
	accounts, err := s.listSchedulableAccountsFromDBForPlatform(ctx, req.GroupID, PlatformOpenAI)
	if err != nil {
		return nil, err
	}
	loginAccounts := make([]Account, 0, len(accounts))
	for i := range accounts {
		if accounts[i].IsOpenAIBackendImageLogin() {
			loginAccounts = append(loginAccounts, accounts[i])
		}
	}
	return loginAccounts, nil
}

func (s *OpenAIGatewayService) listOpenAIAccountsForSchedule(ctx context.Context, req OpenAIAccountScheduleRequest) ([]Account, error) {
	return s.listOpenAIAccountsForScheduleWithOptions(ctx, req, openAIInterfaceAccountListOptions{})
}

func (s *OpenAIGatewayService) listOpenAIAccountsForScheduleWithOptions(
	ctx context.Context,
	req OpenAIAccountScheduleRequest,
	options openAIInterfaceAccountListOptions,
) ([]Account, error) {
	if platform := NormalizeOpenAICompatiblePlatform(req.Platform); platform != PlatformOpenAI {
		return s.listSchedulableAccountsForPlatformWithOptions(ctx, req.GroupID, platform, options)
	}
	if req.RequireOpenAIWebBackendEnabled {
		// Web-backend execution needs the full credential/session and live quota
		// fields, which are intentionally omitted from compact scheduler snapshots.
		return s.listSchedulableAccountsFromDBForOpenAIInterface(ctx, req.GroupID, AccountInterfaceCapabilityOpenAIWebBackend)
	}
	if req.RequireOpenAIImagesBackendEnabled || (req.RequiredImageCapability == OpenAIImagesCapabilityBasic && req.IgnoreRateLimitForBackendImages) {
		return s.listOpenAIImagesBackendPolicyAccountsFromDB(ctx, req.GroupID)
	}
	capability := accountInterfaceCapabilityFromOpenAIRequest(req)
	capability = AccountInterfaceCapabilityFromContext(ctx, capability)
	accounts, err := s.listSchedulableAccountsForOpenAIInterfaceWithOptions(ctx, req.GroupID, capability, options)
	if err != nil || len(accounts) > 0 {
		return accounts, err
	}
	return s.listOpenAILoginScheduleDiagnosticCandidatesFromDB(ctx, req)
}

func (s *OpenAIGatewayService) listAllSchedulableOpenAICompatibleAccounts(ctx context.Context) ([]Account, error) {
	if s.accountRepo == nil {
		if s.schedulerSnapshot != nil {
			accounts, _, err := s.schedulerSnapshot.ListSchedulableAccountsForCapability(ctx, nil, PlatformOpenAI, true, AccountInterfaceCapabilityOpenAIChat)
			if err != nil {
				return nil, err
			}
			return filterSchedulableOpenAICompatibleAccounts(accounts, time.Now()), nil
		}
		return nil, fmt.Errorf("account repository is nil")
	}
	platforms := AccountCandidatePlatformsForInterface(PlatformOpenAI, AccountInterfaceCapabilityOpenAIChat, false)
	accounts, err := s.accountRepo.ListSchedulableByPlatforms(ctx, platforms)
	if err != nil {
		return nil, err
	}
	return filterSchedulableOpenAICompatibleAccounts(accounts, time.Now()), nil
}

func filterSchedulableOpenAICompatibleAccounts(accounts []Account, now time.Time) []Account {
	if len(accounts) == 0 {
		return nil
	}
	filtered := make([]Account, 0, len(accounts))
	for i := range accounts {
		account := &accounts[i]
		if !account.IsSchedulableAt(now) || !AccountCanServeInterface(account, PlatformOpenAI, AccountInterfaceCapabilityOpenAIChat, false) {
			continue
		}
		filtered = append(filtered, *account)
	}
	return filtered
}

func (s *OpenAIGatewayService) shouldRequireOpenAIImagesBackendSelection(ctx context.Context, groupID *int64) (bool, error) {
	if groupID == nil || s.accountRepo == nil {
		return false, nil
	}
	accounts, err := s.listOpenAIImagesBackendPolicyAccounts(ctx, groupID)
	if err != nil {
		return false, err
	}
	return isOpenAIImagesFreeOnlyGroup(accounts), nil
}

func (s *OpenAIGatewayService) listOpenAIImagesBackendPolicyAccounts(ctx context.Context, groupID *int64) ([]Account, error) {
	if groupID == nil {
		return nil, nil
	}
	if s.schedulerSnapshot != nil {
		accounts, _, err := s.schedulerSnapshot.ListSchedulableAccountsForCapability(ctx, groupID, PlatformOpenAI, false, AccountInterfaceCapabilityOpenAIImages)
		if err != nil {
			return nil, err
		}
		if len(accounts) > 0 {
			return accounts, nil
		}
	}
	return s.listOpenAIImagesBackendPolicyAccountsFromDB(ctx, groupID)
}

func (s *OpenAIGatewayService) listOpenAIImagesBackendPolicyAccountsFromDB(ctx context.Context, groupID *int64) ([]Account, error) {
	if groupID == nil {
		return nil, nil
	}
	if s.accountRepo == nil {
		return nil, fmt.Errorf("account repository is nil")
	}
	accounts, listed := listOpenAIAccountsWithFilters(ctx, s.accountRepo, groupID)
	if listed && len(accounts) > 0 {
		return accounts, nil
	}
	schedulable, err := s.accountRepo.ListSchedulableByGroupIDAndPlatform(ctx, *groupID, PlatformOpenAI)
	if (err != nil || len(schedulable) == 0) && listed {
		return accounts, nil
	}
	return schedulable, err
}

func listOpenAIAccountsWithFilters(ctx context.Context, repo AccountRepository, groupID *int64) (accounts []Account, ok bool) {
	if repo == nil {
		return nil, false
	}
	defer func() {
		if recover() != nil {
			accounts = nil
			ok = false
		}
	}()
	filters := AccountListFilters{Platform: PlatformOpenAI}
	if groupID != nil {
		filters.GroupIDs = strconv.FormatInt(*groupID, 10)
	}
	listed, _, err := repo.ListWithFilters(ctx, pagination.PaginationParams{Page: 1, PageSize: 0}, filters)
	if err != nil {
		return nil, false
	}
	return listed, true
}

func (s *OpenAIGatewayService) shouldSkipAccountByUpstreamChannelRestriction(ctx context.Context, req OpenAIAccountScheduleRequest, account *Account) bool {
	if account == nil || req.GroupID == nil || !s.needsUpstreamChannelRestrictionCheck(ctx, req.GroupID) {
		return false
	}
	return s.isUpstreamModelRestrictedByChannel(ctx, *req.GroupID, account, req.RequestedModel, req.RequireCompact)
}

func (s *OpenAIGatewayService) ResolveNoAvailableAccountClientMessage(ctx context.Context, groupID *int64, requestedModel string) string {
	if groupID == nil || s.accountRepo == nil {
		return ""
	}
	accounts, _, err := s.accountRepo.ListWithFilters(ctx, pagination.PaginationParams{Page: 1, PageSize: 0}, AccountListFilters{
		Platform: PlatformOpenAI,
		GroupIDs: strconv.FormatInt(*groupID, 10),
	})
	if err != nil || len(accounts) == 0 {
		return ""
	}
	for i := range accounts {
		if accounts[i].Platform != PlatformOpenAI {
			continue
		}
		if openAIAccountUnavailableDueToAuth(&accounts[i]) {
			return "Upstream authentication failed, please contact administrator"
		}
	}
	return ""
}

func openAIAccountUnavailableDueToAuth(account *Account) bool {
	if account == nil {
		return false
	}
	return isOpenAIAuthUnavailableReason(account.ErrorMessage) ||
		isOpenAIAuthUnavailableReason(account.TempUnschedulableReason)
}

func isOpenAIAuthUnavailableReason(reason string) bool {
	if wasTempUnschedByStatusCode(reason, http.StatusUnauthorized) ||
		wasTempUnschedByStatusCode(reason, http.StatusForbidden) {
		return true
	}
	message := strings.ToLower(strings.TrimSpace(reason))
	if message == "" {
		return false
	}
	return strings.Contains(message, "401") ||
		strings.Contains(message, "403") ||
		strings.Contains(message, "unauthorized") ||
		strings.Contains(message, "authentication") ||
		strings.Contains(message, "auth") ||
		strings.Contains(message, "invalid token") ||
		strings.Contains(message, "invalid api key") ||
		strings.Contains(message, strings.ToLower(http.StatusText(http.StatusUnauthorized))) ||
		strings.Contains(message, strings.ToLower(http.StatusText(http.StatusForbidden)))
}
