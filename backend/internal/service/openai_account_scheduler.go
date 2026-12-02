package service

import (
	"container/heap"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"golang.org/x/sync/singleflight"
)

const (
	openAIAccountScheduleLayerPreviousResponse = "previous_response_id"
	openAIAccountScheduleLayerGuardianParent   = "guardian_parent"
	openAIAccountScheduleLayerSessionSticky    = "session_hash"
	openAIAccountScheduleLayerLoadBalance      = "load_balance"
	openAIAdvancedSchedulerSettingKey          = "openai_advanced_scheduler_enabled"
)

const (
	openAIAdvancedSchedulerSettingCacheTTL  = 5 * time.Second
	openAIAdvancedSchedulerSettingDBTimeout = 2 * time.Second
	// ponytail: cap probes added when cost ordering expands configured Top-K;
	// use bulk acquisition if a measured workload needs a higher ceiling.
	openAIAccountSelectionProbeLimit = 64
)

const (
	openAIQuotaHeadroomNeutralFactor           = 0.5
	openAIQuotaHeadroomSecondaryLowRemain      = 0.10
	openAIQuotaHeadroomSnapshotStaleAfter      = 8 * time.Hour
	openAIUpstreamCostNeutralFactor            = 0.5
	defaultOpenAIOAuthSchedulingRateMultiplier = 1.0
)

type cachedOpenAIAdvancedSchedulerSetting struct {
	lowUpstreamRatePriorityEnabled bool
	oauthSchedulingRateMultiplier  float64
	enabled                        bool
	stickyWeightedEnabled          bool
	subscriptionPriorityEnabled    bool
	lbTopKOverride                 int
	weightOverrides                map[string]float64
	expiresAt                      int64
}

type openAIAdvancedSchedulerRuntimeSettings struct {
	lowUpstreamRatePriorityEnabled bool
	oauthSchedulingRateMultiplier  float64
	enabled                        bool
	stickyWeightedEnabled          bool
	subscriptionPriorityEnabled    bool
	lbTopKOverride                 int
	weightOverrides                map[string]float64
}

var openAIAdvancedSchedulerSettingCache atomic.Value // *cachedOpenAIAdvancedSchedulerSetting
var openAIAdvancedSchedulerSettingSF singleflight.Group

type OpenAIAccountScheduleRequest struct {
	GroupID                 *int64
	Platform                string
	SessionHash             string
	StickyAccountID         int64
	GuardianParentAccountID int64
	StickyPreviousAccountID int64
	StickyWeighted          bool
	SubscriptionPriority    bool
	LegacyLoadAwareness     bool
	// SessionSchedulingMode applies the lightweight session scheduler when no ordinary sticky hit exists.
	subscriptionPriorityNow                time.Time
	subscriptionPrioritySettings           OpenAISessionSchedulingSettings
	SessionSchedulingMode                  string
	imageSessionSchedulingMode             string
	PreserveStickyBinding                  bool
	RequirePrivacySet                      bool
	PreviousResponseID                     string
	PreviousResponseCanMove                bool
	UseUpstreamTokenCost                   bool
	RequestedModel                         string
	RequiredAccountPlatform                string
	RequiredTransport                      OpenAIUpstreamTransport
	RequiredCapability                     OpenAIEndpointCapability
	RequiredImageCapability                OpenAIImagesCapability
	RequiredAPIKeyImagesEndpointCapability OpenAIEndpointCapability
	RequireResponsesImagesFallback         bool
	RequireExcelImages                     bool
	ImageRequirements                      *OpenAIImageSchedulingRequirements
	// DisableStickyEscape keeps task-owner lookups on their account even when
	// generic sticky health or concurrency heuristics would prefer another.
	DisableStickyEscape bool
	// RequireCompact is only for legacy /responses/compact capability filtering
	// and compact_model_mapping; native remote compaction v2 leaves it false.
	RequireCompact                      bool
	RequireOpenAIImagesBackendEnabled   bool // deprecated: use RequireOpenAIWebBackendEnabled.
	RequireOpenAIWebBackendEnabled      bool
	RequireOpenAIWebFileUploadAvailable bool
	IgnoreRateLimitForBackendImages     bool
	SkipGroupMembershipCheck            bool
	ExcludedIDs                         map[int64]struct{}
	// quotaOnly keeps free selection in the ordinary-quota tier for this round.
	quotaOnly bool
}

type openAIQuotaOnlyContextKey struct{}

func withOpenAIQuotaOnly(ctx context.Context, quotaOnly bool) context.Context {
	return context.WithValue(ctx, openAIQuotaOnlyContextKey{}, quotaOnly)
}

// Missing or reset observations retain ordinary admission; only an observed,
// still-exhausted main Codex OAuth window needs the credits fallback.
func openAIAccountNeedsCodexCredits(ctx context.Context, account *Account, now time.Time) bool {
	// Backend requests retain their independent quota and admission rule.
	if isOpenAIBackendImageAdmissionRequest(ctx, account) || AccountInterfaceCapabilityFromContext(ctx, "") == AccountInterfaceCapabilityOpenAIWebBackend {
		return false
	}
	return SupportsOpenAICodexCredits(account) && codexRateLimitResetAtFromExtra(account.Extra, now) != nil
}

func openAICodexCreditsAdmissionAllowed(ctx context.Context, account *Account, quotaOnly bool, now time.Time) bool {
	return !openAIAccountNeedsCodexCredits(ctx, account, now) || (!quotaOnly && hasOpenAICodexCreditsBalance(account))
}

func (s *OpenAIGatewayService) shouldSkipOpenAIScheduleGroupMembershipCheck() bool {
	return s != nil && s.cfg != nil && strings.TrimSpace(s.cfg.RunMode) == config.RunModeSimple
}

func (s *OpenAIGatewayService) openAIStickySessionNoSlotAction(ctx context.Context) string {
	action := ""
	if s != nil && s.settingService != nil {
		action = s.settingService.GetOpenAIStickySessionNoSlotAction(ctx)
	}
	if strings.TrimSpace(action) == "" && s != nil && s.cfg != nil {
		action = s.cfg.Gateway.OpenAIWS.StickySessionNoSlotAction
	}
	return NormalizeOpenAIStickySessionNoSlotAction(action)
}

func (s *OpenAIGatewayService) shouldSkipOpenAIStickyGroupMembershipCheck() bool {
	if s == nil || s.cfg == nil {
		return false
	}
	runMode := strings.TrimSpace(s.cfg.RunMode)
	return runMode == "" || runMode == config.RunModeSimple
}

func shouldBypassOpenAIWarmPoolForRequest(req OpenAIAccountScheduleRequest) bool {
	if isOpenAIFireFlyRequiredAccountPlatform(req.RequiredAccountPlatform) {
		return true
	}
	if req.RequireOpenAIWebBackendEnabled {
		return true
	}
	if req.RequiredImageCapability != "" {
		return true
	}
	if req.RequireOpenAIImagesBackendEnabled {
		return true
	}
	if req.IgnoreRateLimitForBackendImages {
		return true
	}
	return false
}

type openAIImageScheduleRequirementsContextKey struct{}

type openAIImageScheduleRequirements struct {
	apiKeyEndpointCapability OpenAIEndpointCapability
	responsesImagesFallback  bool
	excelImages              bool
}

func withOpenAIImageScheduleRequirements(ctx context.Context, requirements openAIImageScheduleRequirements) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, openAIImageScheduleRequirementsContextKey{}, requirements)
}

func openAIImageScheduleRequirementsFromContext(ctx context.Context) openAIImageScheduleRequirements {
	if ctx == nil {
		return openAIImageScheduleRequirements{}
	}
	requirements, _ := ctx.Value(openAIImageScheduleRequirementsContextKey{}).(openAIImageScheduleRequirements)
	requirements.apiKeyEndpointCapability = normalizeOpenAIEndpointCapability(requirements.apiKeyEndpointCapability)
	return requirements
}

type OpenAIAccountScheduleDecision struct {
	Layer                  string
	StickyPreviousHit      bool
	StickySessionHit       bool
	CandidateCount         int
	TopK                   int
	LatencyMs              int64
	LoadSkew               float64
	SelectedAccountID      int64
	SelectedAccountType    string
	WarmPoolTried          bool
	WarmPoolCandidateCount int
	FailureReason          string
	FailureDetail          string
}

func (d *OpenAIAccountScheduleDecision) setFailure(reason string, detail string) {
	if d == nil {
		return
	}
	if strings.TrimSpace(reason) != "" {
		d.FailureReason = strings.TrimSpace(reason)
	}
	if strings.TrimSpace(detail) != "" {
		d.FailureDetail = strings.TrimSpace(detail)
	}
}

func classifyOpenAIAccountSelectFailure(err error) (reason string, detail string) {
	if err == nil {
		return "", ""
	}
	if reason, detail, ok := OpenAIAccountSelectionFailure(err); ok {
		return reason, detail
	}
	detail = strings.TrimSpace(err.Error())
	switch {
	case errors.Is(err, ErrSchedulerCacheNotReady):
		return "scheduler_cache_not_ready", detail
	case errors.Is(err, ErrSchedulerFallbackLimited):
		return "scheduler_db_fallback_limited", detail
	case errors.Is(err, errOpenAISelectedAccountInvalidAfterHydration):
		return "post_hydration_invalid", detail
	case errors.Is(err, context.Canceled):
		return "request_canceled", detail
	case errors.Is(err, context.DeadlineExceeded):
		return "request_timeout", detail
	case errors.Is(err, ErrNoAvailableCompactAccounts):
		return "no_available_compact_accounts", detail
	case errors.Is(err, ErrKiroAccountQueueTooLong):
		return "kiro_account_queue_full", detail
	case errors.Is(err, ErrKiroAccountQueueTimeout):
		return "kiro_account_queue_timeout", detail
	case errors.Is(err, ErrNoAvailableAccounts):
		return "no_available_accounts", detail
	default:
		return "concurrency_backend_error", detail
	}
}

func openAISelectFailureInfoFromError(err error) openAISelectFailureInfo {
	reason, detail := classifyOpenAIAccountSelectFailure(err)
	return openAISelectFailureInfo{Reason: reason, Detail: detail}
}

func isOpenAISelectionCapacityError(err error) bool {
	return errors.Is(err, ErrNoAvailableAccounts)
}

type openAISelectFailureInfo struct {
	Reason                 string
	Detail                 string
	WarmPoolTried          bool
	WarmPoolCandidateCount int
}

type openAISelectionFilterStats struct {
	pool             int
	reasons          map[string]int
	imageDiagnostics *openAIImageDiagnosticCollector
	imageAccount     *Account
	imageTask        *OpenAIImageTask
}

type OpenAIAccountSchedulerMetricsSnapshot struct {
	SelectTotal              int64
	StickyPreviousHitTotal   int64
	StickySessionHitTotal    int64
	LoadBalanceSelectTotal   int64
	AccountSwitchTotal       int64
	SchedulerLatencyMsTotal  int64
	SchedulerLatencyMsAvg    float64
	StickyHitRatio           float64
	AccountSwitchRate        float64
	LoadSkewAvg              float64
	RuntimeStatsAccountCount int
}

type OpenAIAccountScheduler interface {
	Select(ctx context.Context, req OpenAIAccountScheduleRequest) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error)
	ReportResult(accountID int64, success bool, firstTokenMs *int)
	ReportSwitch()
	SnapshotMetrics() OpenAIAccountSchedulerMetricsSnapshot
}

type openAIAccountSchedulerMetrics struct {
	selectTotal            atomic.Int64
	stickyPreviousHitTotal atomic.Int64
	stickySessionHitTotal  atomic.Int64
	stickyHitTotal         atomic.Int64
	loadBalanceSelectTotal atomic.Int64
	accountSwitchTotal     atomic.Int64
	latencyMsTotal         atomic.Int64
	loadSkewMilliTotal     atomic.Int64
}

type openAIAccountLoadPlan struct {
	allCandidates             []openAIAccountCandidateScore
	candidates                []openAIAccountCandidateScore
	busyWaitCandidates        []openAIAccountCandidateScore
	staleSnapshotCompactRetry []openAIAccountCandidateScore
	selectionOrder            []openAIAccountCandidateScore
	candidateCount            int
	topK                      int
	loadSkew                  float64
	includeOverflowFallback   bool
	legacyUpstreamRateOrder   openAILegacyUpstreamRateOrder
}

type openAIAccountLoadSelectionAttempt struct {
	result              *AccountSelectionResult
	selectionOrder      []openAIAccountCandidateScore
	candidateCount      int
	topK                int
	loadSkew            float64
	compactBlocked      bool
	noCompactCandidates bool
	err                 error
}

func (m *openAIAccountSchedulerMetrics) recordSelect(decision OpenAIAccountScheduleDecision) {
	if m == nil {
		return
	}
	m.selectTotal.Add(1)
	m.latencyMsTotal.Add(decision.LatencyMs)
	m.loadSkewMilliTotal.Add(int64(math.Round(decision.LoadSkew * 1000)))
	if decision.StickyPreviousHit {
		m.stickyPreviousHitTotal.Add(1)
	}
	if decision.StickySessionHit {
		m.stickySessionHitTotal.Add(1)
	}
	if decision.StickyPreviousHit || decision.StickySessionHit {
		m.stickyHitTotal.Add(1)
	}
	if decision.Layer == openAIAccountScheduleLayerLoadBalance {
		m.loadBalanceSelectTotal.Add(1)
	}
}

func (m *openAIAccountSchedulerMetrics) recordSwitch() {
	if m == nil {
		return
	}
	m.accountSwitchTotal.Add(1)
}

type openAIAccountRuntimeStats struct {
	accounts     sync.Map
	accountCount atomic.Int64
}

type openAIAccountRuntimeStat struct {
	errorRateEWMABits atomic.Uint64
	ttftEWMABits      atomic.Uint64
}

func newOpenAIAccountRuntimeStats() *openAIAccountRuntimeStats {
	return &openAIAccountRuntimeStats{}
}

func (s *openAIAccountRuntimeStats) loadOrCreate(accountID int64) *openAIAccountRuntimeStat {
	if value, ok := s.accounts.Load(accountID); ok {
		stat, _ := value.(*openAIAccountRuntimeStat)
		if stat != nil {
			return stat
		}
	}

	stat := &openAIAccountRuntimeStat{}
	stat.ttftEWMABits.Store(math.Float64bits(math.NaN()))
	actual, loaded := s.accounts.LoadOrStore(accountID, stat)
	if !loaded {
		s.accountCount.Add(1)
		return stat
	}
	existing, _ := actual.(*openAIAccountRuntimeStat)
	if existing != nil {
		return existing
	}
	return stat
}

func updateEWMAAtomic(target *atomic.Uint64, sample float64, alpha float64) {
	for {
		oldBits := target.Load()
		oldValue := math.Float64frombits(oldBits)
		newValue := alpha*sample + (1-alpha)*oldValue
		if target.CompareAndSwap(oldBits, math.Float64bits(newValue)) {
			return
		}
	}
}

func (s *openAIAccountRuntimeStats) report(accountID int64, success bool, firstTokenMs *int) {
	if s == nil || accountID <= 0 {
		return
	}
	const alpha = 0.2
	stat := s.loadOrCreate(accountID)

	errorSample := 1.0
	if success {
		errorSample = 0.0
	}
	updateEWMAAtomic(&stat.errorRateEWMABits, errorSample, alpha)

	if firstTokenMs != nil && *firstTokenMs > 0 {
		ttft := float64(*firstTokenMs)
		ttftBits := math.Float64bits(ttft)
		for {
			oldBits := stat.ttftEWMABits.Load()
			oldValue := math.Float64frombits(oldBits)
			if math.IsNaN(oldValue) {
				if stat.ttftEWMABits.CompareAndSwap(oldBits, ttftBits) {
					break
				}
				continue
			}
			newValue := alpha*ttft + (1-alpha)*oldValue
			if stat.ttftEWMABits.CompareAndSwap(oldBits, math.Float64bits(newValue)) {
				break
			}
		}
	}
}

func (s *openAIAccountRuntimeStats) snapshot(accountID int64) (errorRate float64, ttft float64, hasTTFT bool) {
	if s == nil || accountID <= 0 {
		return 0, 0, false
	}
	value, ok := s.accounts.Load(accountID)
	if !ok {
		return 0, 0, false
	}
	stat, _ := value.(*openAIAccountRuntimeStat)
	if stat == nil {
		return 0, 0, false
	}
	errorRate = clamp01(math.Float64frombits(stat.errorRateEWMABits.Load()))
	ttftValue := math.Float64frombits(stat.ttftEWMABits.Load())
	if math.IsNaN(ttftValue) {
		return errorRate, 0, false
	}
	return errorRate, ttftValue, true
}

func (s *openAIAccountRuntimeStats) size() int {
	if s == nil {
		return 0
	}
	return int(s.accountCount.Load())
}

type defaultOpenAIAccountScheduler struct {
	service                *OpenAIGatewayService
	metrics                openAIAccountSchedulerMetrics
	stats                  *openAIAccountRuntimeStats
	grokFreeQuotaGateCache sync.Map // key: int64(accountID), value: grokFreeQuotaGateCacheEntry
}

func (s *defaultOpenAIAccountScheduler) newSelectionResult(ctx context.Context, account *Account, acquired bool, release func(), waitPlan *AccountWaitPlan, allowWait ...bool) (*AccountSelectionResult, error) {
	if s == nil || s.service == nil {
		return attachSelectionProfitGate(ctx, &AccountSelectionResult{Account: account, Acquired: acquired, ReleaseFunc: release, WaitPlan: waitPlan}), nil
	}
	return s.service.newSelectionResult(ctx, account, acquired, release, waitPlan, allowWait...)
}

type openAISelectionProbeBudget struct {
	acquires    int
	rechecks    int
	attempted   map[int64]struct{}
	limited     bool
	deduplicate bool
}

func newOpenAISelectionProbeBudget() *openAISelectionProbeBudget {
	return &openAISelectionProbeBudget{attempted: make(map[int64]struct{})}
}

func (b *openAISelectionProbeBudget) enableLimit() {
	if b != nil {
		b.limited = true
	}
}

func (b *openAISelectionProbeBudget) recordAcquire(accountID int64) bool {
	if b == nil {
		return false
	}
	if !b.limited {
		return true
	}
	if b.acquires >= openAIAccountSelectionProbeLimit {
		return false
	}
	if b.attempted == nil {
		b.attempted = make(map[int64]struct{})
	}
	b.acquires++
	b.attempted[accountID] = struct{}{}
	return true
}

func (b *openAISelectionProbeBudget) recordRecheck() bool {
	if b == nil {
		return false
	}
	if !b.limited {
		return true
	}
	if b.rechecks >= openAIAccountSelectionProbeLimit {
		return false
	}
	b.rechecks++
	return true
}

func (b *openAISelectionProbeBudget) acquireExhausted() bool {
	return b != nil && b.limited && b.acquires >= openAIAccountSelectionProbeLimit
}

func (b *openAISelectionProbeBudget) wasAttempted(accountID int64) bool {
	if b == nil {
		return false
	}
	_, ok := b.attempted[accountID]
	return ok
}

type openAIStickyEscapeConfig struct {
	enabled   bool
	ttftMs    float64
	errorRate float64
}

func newDefaultOpenAIAccountScheduler(service *OpenAIGatewayService, stats *openAIAccountRuntimeStats) OpenAIAccountScheduler {
	if stats == nil {
		stats = newOpenAIAccountRuntimeStats()
	}
	return &defaultOpenAIAccountScheduler{
		service: service,
		stats:   stats,
	}
}

func releaseOpenAIAccountSelection(selection *AccountSelectionResult) {
	if selection == nil || selection.ReleaseFunc == nil {
		return
	}
	release := selection.ReleaseFunc
	selection.ReleaseFunc = nil
	release()
}

func (s *defaultOpenAIAccountScheduler) Select(
	ctx context.Context,
	req OpenAIAccountScheduleRequest,
) (selection *AccountSelectionResult, decision OpenAIAccountScheduleDecision, err error) {
	ctx = withOpenAIModelListRequestSnapshot(ctx)
	if _, ok := openAIForwardModelFromContext(ctx); !ok {
		ctx = WithOpenAIForwardModel(ctx, req.RequestedModel, req.RequireCompact)
	}
	req.ExcludedIDs = openAIImageSizeScanExclusions(ctx, req.ExcludedIDs)
	if _, imageSized := openAIImageSizeRoutingFromContext(ctx); imageSized && req.StickyAccountID > 0 {
		if sticky, lookupErr := s.service.getSchedulableAccount(ctx, req.StickyAccountID); lookupErr == nil && openAIImageSizeTemporarilySkipped(ctx, sticky) {
			req.PreserveStickyBinding = true
		}
	}
	ctx = s.service.withIntelligenceScheduling(ctx, req)
	if !req.RequireOpenAIWebBackendEnabled && (req.RequiredImageCapability != "" || req.RequireOpenAIImagesBackendEnabled || req.ImageRequirements != nil) {
		ctx = WithOpenAIImagesEndpoint(ctx)
	}
	if s != nil && s.service != nil && s.service.openAIGroupRequiresPrivacySet(ctx, req.GroupID) {
		req.RequirePrivacySet = true
	}
	ctx = withOpenAIImageSizeStickyAccount(withOpenAIImageSizeStickyAccount(ctx, req.StickyAccountID), req.StickyPreviousAccountID)
	if s.service != nil && s.service.settingService != nil {
		req.SessionSchedulingMode = s.service.settingService.GetOpenAISessionSchedulingSettings(ctx).Mode
	}
	requestSequence := s.service.openaiAccountRuntimeBlockSequence.Load()
	start := time.Now()
	// 命名返回值保证 defer 写入的耗时同时返回给调用方。
	defer func() {
		decision.LatencyMs = time.Since(start).Milliseconds()
		s.metrics.recordSelect(decision)
	}()

	// FireFly uses its own anonymous upstream-session pool. It must not inherit
	// ordinary response/session stickiness or create sticky bindings.
	if isOpenAIFireFlyRequiredAccountPlatform(req.RequiredAccountPlatform) {
		req.SessionHash = ""
		req.PreviousResponseID = ""
		req.StickyAccountID = 0
		req.StickyPreviousAccountID = 0
		req.StickyWeighted = false
		req.PreserveStickyBinding = true
	}
	if restrictionErr := s.service.channelPricingRestrictionError(ctx, req.GroupID, req.RequestedModel); restrictionErr != nil {
		decision.FailureReason = OpenAISelectionFailureReasonChannelModelRestricted
		decision.FailureDetail = strings.TrimSpace(restrictionErr.Error())
		return nil, decision, withOpenAIAccountSelectionDecision(restrictionErr, decision)
	}

	previousResponseID := strings.TrimSpace(req.PreviousResponseID)
	if previousResponseID != "" && NormalizeOpenAICompatiblePlatform(req.Platform) == PlatformOpenAI &&
		(!req.StickyWeighted || !req.PreviousResponseCanMove) {
		var previousAccountID int64
		if !req.PreviousResponseCanMove {
			if store := s.service.getOpenAIWSStateStore(); store != nil {
				previousAccountID, _ = store.GetResponseAccount(ctx, derefGroupID(req.GroupID), previousResponseID)
			}
			if previousAccountID > 0 {
				previous, lookupErr := s.service.finalRecheckOpenAIAccountWithError(ctx, &Account{ID: previousAccountID})
				now := time.Now()
				if s.service.settingService.openAIModelListSupportForRequest(ctx, previous, req.RequestedModel, req.RequireCompact) == openAIModelListUnsupported {
					decision.Layer = openAIAccountScheduleLayerPreviousResponse
					decision.setFailure(OpenAISelectionFailureReasonModelUnsupported, "previous_response_model_not_supported")
					return nil, decision, withOpenAIAccountSelectionDecision(ErrNoAvailableAccounts, decision)
				}
				// Reject before the resolver can delete the binding for an active
				// quota limit; repeated unrebuildable requests must stay on this chain.
				if lookupErr != nil || (openAIAccountNeedsCodexCredits(ctx, previous, now) &&
					(!openAICodexCreditsAdmissionAllowed(ctx, previous, false, now) || !isOpenAIAccountSchedulableForScheduleRequest(previous, req, now))) {
					decision.Layer = openAIAccountScheduleLayerPreviousResponse
					selectErr := noAvailableOpenAISelectionError(req.RequestedModel, false, "previous_response_account_unavailable")
					reason, detail := classifyOpenAIAccountSelectFailure(selectErr)
					decision.setFailure(reason, detail)
					return nil, decision, withOpenAIAccountSelectionDecision(selectErr, decision)
				}
			}
		}
		previousCtx := ctx
		if openAIImageHTTPSizeAdmission(ctx) && !req.PreviousResponseCanMove {
			previousCtx = withoutOpenAIImageSizePass(ctx)
		}
		selection, err := s.service.selectAccountByPreviousResponseIDForCapability(
			previousCtx,
			req.GroupID,
			previousResponseID,
			req.RequestedModel,
			req.ExcludedIDs,
			req.RequiredCapability,
			req.RequireCompact,
		)
		if err != nil {
			decision.Layer = openAIAccountScheduleLayerPreviousResponse
			reason, detail := classifyOpenAIAccountSelectFailure(err)
			decision.setFailure(reason, detail)
			return nil, decision, withOpenAIAccountSelectionDecision(err, decision)
		}
		if selection != nil && selection.Account != nil {
			if openAIImageHTTPSizeAdmission(ctx) && !req.PreviousResponseCanMove {
				if reason := openAIImageSizeHardVetoReason(previousCtx, selection.Account); reason != "" {
					releaseOpenAIAccountSelection(selection)
					decision.Layer = openAIAccountScheduleLayerPreviousResponse
					decision.setFailure(reason, "previous_response_image_size_incompatible")
					return nil, decision, withOpenAIAccountSelectionDecision(ErrNoAvailableAccounts, decision)
				}
			}
			compatible, _ := s.isAccountRequestCompatibleReason(withOpenAIImageSizeStickyAccount(previousCtx, selection.Account.ID), selection.Account, req)
			hasGroupMetadata := len(selection.Account.GroupIDs) > 0 || len(selection.Account.AccountGroups) > 0
			groupCompatible := req.SkipGroupMembershipCheck || !hasGroupMetadata || openAIStickyAccountMatchesGroup(selection.Account, req.GroupID)
			if !req.SkipGroupMembershipCheck && hasGroupMetadata && s.service != nil {
				groupCompatible = s.service.openAIAccountMatchesSchedulingGroup(selection.Account, req.GroupID)
			}
			if !groupCompatible || !isOpenAIAccountEligibleForScheduleRequest(selection.Account, req, req.RequireCompact) ||
				!openAICodexCreditsAdmissionAllowed(ctx, selection.Account, false, time.Now()) ||
				!isOpenAIAccountModelRateLimitCompatible(ctx, selection.Account, req) ||
				!compatible || !s.isAccountTransportCompatible(selection.Account, req.RequiredTransport) ||
				!s.isAccountEndpointCompatible(selection.Account, req.RequiredCapability) {
				releaseOpenAIAccountSelection(selection)
				selection = nil
			}
		}
		if selection != nil && selection.Account != nil {
			decision.Layer = openAIAccountScheduleLayerPreviousResponse
			decision.StickyPreviousHit = true
			decision.SelectedAccountID = selection.Account.ID
			decision.SelectedAccountType = selection.Account.Type
			if req.SessionHash != "" && !selection.preservesStickyBinding() {
				_ = s.service.bindOpenAIStickySessionDuringSelection(ctx, req.GroupID, req.SessionHash, selection.Account.ID)
			}
			return snapshotOpenAIModelTransientRequestSelection(selection, requestSequence), decision, nil
		}
		if previousAccountID > 0 {
			// The resolver may have discarded an exhausted binding before returning
			// a selection. An unrebuildable chain must not carry its ID to a new account.
			previous, lookupErr := s.service.finalRecheckOpenAIAccountWithError(ctx, &Account{ID: previousAccountID})
			if s.service.settingService.openAIModelListSupportForRequest(ctx, previous, req.RequestedModel, req.RequireCompact) == openAIModelListUnsupported {
				decision.Layer = openAIAccountScheduleLayerPreviousResponse
				decision.setFailure(OpenAISelectionFailureReasonModelUnsupported, "previous_response_model_not_supported")
				return nil, decision, withOpenAIAccountSelectionDecision(ErrNoAvailableAccounts, decision)
			}
			sizeBoundIncompatible := openAIImageHTTPSizeAdmission(ctx) && !req.PreviousResponseCanMove && previous != nil && openAIImageSizeHardVetoReason(previousCtx, previous) != ""
			if lookupErr != nil || sizeBoundIncompatible || openAIAccountNeedsCodexCredits(ctx, previous, time.Now()) {
				decision.Layer = openAIAccountScheduleLayerPreviousResponse
				selectErr := noAvailableOpenAISelectionError(req.RequestedModel, false, "previous_response_account_unavailable")
				reason, detail := classifyOpenAIAccountSelectFailure(selectErr)
				decision.setFailure(reason, detail)
				return nil, decision, withOpenAIAccountSelectionDecision(selectErr, decision)
			}
		}
	}

	if req.GuardianParentAccountID > 0 {
		parentReq := req
		parentReq.StickyAccountID = req.GuardianParentAccountID
		parentReq.PreserveStickyBinding = true
		selection, _, _, err := s.selectBySessionHash(ctx, parentReq)
		if err != nil {
			return nil, decision, err
		}
		if selection != nil && selection.Account != nil {
			decision.Layer = openAIAccountScheduleLayerGuardianParent
			decision.StickySessionHit = true
			decision.SelectedAccountID = selection.Account.ID
			decision.SelectedAccountType = selection.Account.Type
			return selection, decision, nil
		}
	}
	// New ordinary-session modes own affinity and ordering. Keep the previous
	// response protocol path (including movable responses) on its existing rules.
	if previousResponseID == "" && (req.SessionSchedulingMode == OpenAISchedulingLRU || req.SessionSchedulingMode == OpenAISchedulingSingleFirst || req.SessionSchedulingMode == OpenAISchedulingLoadBalance || req.SessionSchedulingMode == OpenAISchedulingSubscriptionPriority) {
		req.StickyWeighted = false
	}
	if req.StickyWeighted {
		s.cleanupInvalidWeightedStickyBinding(ctx, req)
	}

	if !req.StickyWeighted && req.ImageRequirements == nil {
		selection, escapedStickyAccountID, escapedStickyReason, err := s.selectBySessionHash(ctx, req)
		if err != nil {
			decision.Layer = openAIAccountScheduleLayerSessionSticky
			reason, detail := classifyOpenAIAccountSelectFailure(err)
			decision.setFailure(reason, detail)
			return nil, decision, withOpenAIAccountSelectionDecision(err, decision)
		}
		if selection != nil && selection.Account != nil {
			if switched := selection.stickyNoSlotSwitch; switched != nil {
				decision.Layer = openAIAccountScheduleLayerLoadBalance
				decision.CandidateCount = switched.candidateCount
				decision.TopK = switched.topK
				decision.LoadSkew = switched.loadSkew
				decision.WarmPoolTried = switched.warmPoolTried
				decision.WarmPoolCandidateCount = switched.warmCandidateCount
				decision.StickySessionHit = true
			} else {
				decision.Layer = openAIAccountScheduleLayerSessionSticky
				decision.StickySessionHit = true
			}
			decision.SelectedAccountID = selection.Account.ID
			decision.SelectedAccountType = selection.Account.Type
			return snapshotOpenAIModelTransientRequestSelection(selection, requestSequence), decision, nil
		}
		if escapedStickyAccountID > 0 {
			if escapedStickyReason == "concurrency_full" {
				busy, lookupErr := s.service.getSchedulableAccount(ctx, escapedStickyAccountID)
				if lookupErr != nil || busy == nil || !openAIAccountNeedsCodexCredits(ctx, busy, time.Now()) {
					req.quotaOnly = true
				}
			}
			req.ExcludedIDs = addExcludedAccountID(req.ExcludedIDs, escapedStickyAccountID)
			if escapedStickyReason != "concurrency_full" || openAIImageSizeRoutingUsesPreference(ctx) {
				// Size spillover serves this request without moving a live image session.
				req.PreserveStickyBinding = true
			}
		}
	}

	decision.Layer = openAIAccountScheduleLayerLoadBalance
	selection, candidateCount, topK, loadSkew, failureInfo, err := s.selectByLoadBalance(ctx, req)
	decision.CandidateCount = candidateCount
	decision.TopK = topK
	decision.LoadSkew = loadSkew
	decision.WarmPoolTried = failureInfo.WarmPoolTried
	decision.WarmPoolCandidateCount = failureInfo.WarmPoolCandidateCount
	if failureInfo.Reason != "" {
		decision.setFailure(failureInfo.Reason, failureInfo.Detail)
	}
	if err != nil {
		reason, detail := classifyOpenAIAccountSelectFailure(err)
		if decision.FailureReason == "" {
			decision.setFailure(reason, detail)
		} else if reason == "request_canceled" || reason == "request_timeout" {
			decision.setFailure(reason, "")
			if strings.TrimSpace(decision.FailureDetail) == "" {
				decision.setFailure("", detail)
			}
		}
		return nil, decision, withOpenAIAccountSelectionDecision(err, decision)
	}
	if selection != nil && selection.Account != nil {
		_, imageSizeRouted := openAIImageSizeRoutingFromContext(ctx)
		if req.PreserveStickyBinding && req.StickyAccountID > 0 && imageSizeRouted {
			if current, lookupErr := s.service.getStickySessionAccountID(ctx, req.GroupID, req.SessionHash); lookupErr == nil && current == req.StickyAccountID {
				selection.preserveStickyBinding = true
			}
		}
		decision.SelectedAccountID = selection.Account.ID
		decision.SelectedAccountType = selection.Account.Type
		if req.StickyWeighted {
			if req.StickyPreviousAccountID > 0 && selection.Account.ID == req.StickyPreviousAccountID {
				decision.StickyPreviousHit = true
			}
			if req.StickyAccountID > 0 && selection.Account.ID == req.StickyAccountID {
				decision.StickySessionHit = true
			}
		}
	}
	return snapshotOpenAIModelTransientRequestSelection(selection, requestSequence), decision, nil
}

func (s *defaultOpenAIAccountScheduler) cleanupInvalidWeightedStickyBinding(ctx context.Context, req OpenAIAccountScheduleRequest) {
	if !req.StickyWeighted || req.StickyAccountID <= 0 || strings.TrimSpace(req.SessionHash) == "" {
		return
	}
	account, err := s.service.getSchedulableAccount(ctx, req.StickyAccountID)
	if err != nil {
		return
	}
	if account == nil || (!req.SkipGroupMembershipCheck && !openAIStickyAccountMatchesGroup(account, req.GroupID)) {
		_ = s.service.deleteStickySessionAccountID(ctx, req.GroupID, req.SessionHash)
		return
	}
	if req.SkipGroupMembershipCheck || s.service.schedulerSnapshot == nil || s.service.accountRepo == nil {
		return
	}
	latest, err := s.service.accountRepo.GetByID(ctx, req.StickyAccountID)
	if err != nil {
		return
	}
	if latest == nil || !openAIStickyAccountMatchesGroup(latest, req.GroupID) {
		_ = s.service.deleteStickySessionAccountID(ctx, req.GroupID, req.SessionHash)
	}
}

func (s *defaultOpenAIAccountScheduler) selectBySessionHash(
	ctx context.Context,
	req OpenAIAccountScheduleRequest,
) (*AccountSelectionResult, int64, string, error) {
	sessionHash := strings.TrimSpace(req.SessionHash)
	if sessionHash == "" || s == nil || s.service == nil || s.service.cache == nil {
		return nil, 0, "", nil
	}

	accountID := req.StickyAccountID
	clearBinding := func() {
		if !req.PreserveStickyBinding {
			_ = s.service.deleteStickySessionAccountID(ctx, req.GroupID, sessionHash)
		}
	}
	if accountID <= 0 {
		var err error
		accountID, err = s.service.getStickySessionAccountID(ctx, req.GroupID, sessionHash)
		if err != nil {
			if errors.Is(err, ErrStickySessionNotFound) {
				return nil, 0, "", nil
			}
			return nil, 0, "", err
		}
		if accountID <= 0 {
			return nil, 0, "", nil
		}
	}
	if accountID <= 0 {
		return nil, 0, "", nil
	}
	if req.ExcludedIDs != nil {
		if _, excluded := req.ExcludedIDs[accountID]; excluded {
			return nil, 0, "", nil
		}
	}
	ctx = withOpenAIImageSizeStickyAccount(ctx, accountID)

	account, err := s.service.getSchedulableAccount(ctx, accountID)
	if err != nil {
		if errors.Is(err, ErrAccountNotFound) {
			clearBinding()
			return nil, 0, "", nil
		}
		return nil, 0, "", err
	}
	if account == nil {
		clearBinding()
		return nil, 0, "", nil
	}
	if openAIImageSizeTemporarilySkipped(ctx, account) {
		return nil, accountID, "image_size_bucket_mismatch", nil
	}
	if shouldClearStickySession(account, req.RequestedModel) ||
		!isOpenAIAccountEligibleForScheduleRequest(account, req, req.RequireCompact) ||
		!isOpenAIAccountModelRateLimitCompatible(ctx, account, req) {
		clearBinding()
		return nil, 0, "", nil
	}
	if !s.isAccountRequestCompatible(ctx, account, req) {
		return nil, 0, "", nil
	}
	if !s.isAccountTransportCompatible(account, req.RequiredTransport) || !s.isAccountEndpointCompatible(account, req.RequiredCapability) {
		clearBinding()
		return nil, 0, "", nil
	}
	account, err = s.service.recheckSelectedOpenAIAccountFromDBForScheduleWithError(ctx, account, req, req.RequireCompact)
	if err != nil {
		if errors.Is(err, ErrAccountNotFound) {
			clearBinding()
			return nil, 0, "", nil
		}
		return nil, 0, "", err
	}
	if openAIImageSizeTemporarilySkipped(ctx, account) {
		return nil, accountID, "image_size_bucket_mismatch", nil
	}
	if account == nil || (!req.SkipGroupMembershipCheck && !openAIStickyAccountMatchesGroup(account, req.GroupID)) ||
		!matchesRequiredOpenAIAccountPlatform(account, req.RequiredAccountPlatform) ||
		!s.isAccountRequestCompatible(ctx, account, req) ||
		!s.isAccountTransportCompatible(account, req.RequiredTransport) ||
		!s.isAccountEndpointCompatible(account, req.RequiredCapability) {
		clearBinding()
		return nil, 0, "", nil
	}
	if len(s.filterGrokFreeQuotaAccounts(ctx, []Account{*account})) == 0 {
		clearBinding()
		return nil, 0, "", nil
	}
	// Team+model cool: sticky must not pin a sibling under the same team 429 window.
	now := time.Now()
	upstreamModel := canonicalOpenAIAccountSchedulingModel(account, req.RequestedModel)
	if isGrokTeamModelRateLimited(account, upstreamModel, now) ||
		isGrokModelQuotaBlocked(account.ID, upstreamModel, now) {
		clearBinding()
		return nil, 0, "", nil
	}
	if account.Platform == PlatformKiro {
		selection, _, flowErr := s.acquireConfirmedKiroOpenAIAccountFlow(
			ctx, req, []*Account{account},
			fmt.Sprintf("layer=%s account_id=%d", openAIAccountScheduleLayerSessionSticky, account.ID),
		)
		if flowErr != nil {
			return nil, 0, "", flowErr
		}
		if selection != nil && selection.Account != nil {
			_ = s.service.refreshStickySessionTTL(ctx, req.GroupID, sessionHash, s.service.openAIWSSessionStickyTTL())
		}
		return selection, 0, "", nil
	}
	action := s.service.openAIStickySessionNoSlotAction(ctx)
	if req.DisableStickyEscape || req.GuardianParentAccountID > 0 || req.StickyWeighted {
		action = OpenAIStickySessionNoSlotActionWait
	}
	if strings.TrimSpace(req.PreviousResponseID) != "" && action == OpenAIStickySessionNoSlotActionSwitchAccount {
		action = OpenAIStickySessionNoSlotActionWait
	}
	escapeCfg := s.service.openAIStickyEscapeConfig()
	if reason, errorRate, ttft, shouldEscape := s.shouldEscapeStickyAccount(accountID, escapeCfg); shouldEscape && !req.DisableStickyEscape {
		slog.Info("sticky_escape_triggered",
			"account_id", accountID,
			"reason", reason,
			"error_rate", errorRate,
			"ttft", ttft,
		)
		return nil, accountID, reason, nil
	}
	result, acquireErr := s.service.tryAcquireOpenAIImageSizeBudgetedSlot(ctx, openAIAccountSchedulingID(account), account.Concurrency)
	if acquireErr != nil {
		return nil, 0, "", acquireErr
	}
	if result == nil {
		return nil, 0, "", errors.New("account slot acquire returned nil result")
	}
	if result.Acquired {
		allowProxyWait := action == OpenAIStickySessionNoSlotActionWait
		selection, selectionErr := s.newSelectionResult(ctx, account, true, result.ReleaseFunc, nil, allowProxyWait)
		if selectionErr != nil {
			if !allowProxyWait && errors.Is(selectionErr, ErrProxyPoolAssignedMembersExhausted) {
				return s.selectStickyAccountAfterNoSlot(ctx, req, account, action)
			}
			return nil, 0, "", selectionErr
		}
		if selection != nil && selection.Acquired {
			if !req.PreserveStickyBinding {
				_ = s.service.refreshStickySessionTTL(ctx, req.GroupID, sessionHash, s.service.openAIWSSessionStickyTTL())
			}
			return selection, 0, "", nil
		}
		if !allowProxyWait {
			return s.selectStickyAccountAfterNoSlot(ctx, req, account, action)
		}
		return selection, 0, "", nil
	}

	if action == OpenAIStickySessionNoSlotActionWait && escapeCfg.enabled && !req.DisableStickyEscape && s.service.concurrencyService != nil {
		cfg := s.service.schedulingConfig()
		waitingCount, waitErr := s.service.concurrencyService.GetAccountWaitingCount(ctx, openAIAccountSchedulingID(account))
		if waitErr == nil && waitingCount >= cfg.StickySessionMaxWaiting {
			errorRate, ttft, _ := s.stats.snapshot(accountID)
			slog.Info("sticky_escape_triggered",
				"account_id", accountID,
				"reason", "concurrency_full",
				"error_rate", errorRate,
				"ttft", ttft,
			)
			return nil, accountID, "concurrency_full", nil
		}
	}
	return s.selectStickyAccountAfterNoSlot(ctx, req, account, action)
}

func (s *defaultOpenAIAccountScheduler) selectStickyAccountAfterNoSlot(
	ctx context.Context,
	req OpenAIAccountScheduleRequest,
	stickyAccount *Account,
	action string,
) (*AccountSelectionResult, int64, string, error) {
	if stickyAccount == nil || s == nil || s.service == nil {
		return nil, 0, "", nil
	}
	switch action {
	case OpenAIStickySessionNoSlotActionExceedConcurrency:
		selection, err := s.newSelectionResult(ctx, stickyAccount, true, nil, nil, false)
		if selection != nil {
			selection.preserveStickyBinding = true
		}
		return selection, 0, "", err
	case OpenAIStickySessionNoSlotActionSwitchAccount:
		req.quotaOnly = req.quotaOnly || !openAIAccountNeedsCodexCredits(ctx, stickyAccount, time.Now())
		selection, err := s.trySelectStickyNoSlotSwitchAccount(ctx, req, stickyAccount.ID)
		if err != nil {
			return nil, 0, "", err
		}
		if selection != nil {
			return selection, 0, "", nil
		}
	}
	cfg := s.service.schedulingConfig()
	// 账号槽位等待使用 Concurrency；代理池会按分配结果调整等待范围与并发上限。
	selection, err := s.newSelectionResult(ctx, stickyAccount, false, nil, &AccountWaitPlan{
		AccountID:      openAIAccountSchedulingID(stickyAccount),
		MaxConcurrency: stickyAccount.Concurrency,
		Timeout:        cfg.StickySessionWaitTimeout,
		MaxWaiting:     cfg.StickySessionMaxWaiting,
	})
	return selection, 0, "", err
}

func (s *defaultOpenAIAccountScheduler) trySelectStickyNoSlotSwitchAccount(
	ctx context.Context,
	req OpenAIAccountScheduleRequest,
	stickyAccountID int64,
) (*AccountSelectionResult, error) {
	if s == nil || s.service == nil || stickyAccountID <= 0 || req.StickyWeighted || req.GuardianParentAccountID > 0 ||
		strings.TrimSpace(req.PreviousResponseID) != "" {
		return nil, nil
	}

	switchReq := req
	// Preserve the binding, but do not let excluded account affinity affect replacement ordering.
	switchReq.StickyAccountID = 0
	switchReq.StickyPreviousAccountID = 0
	switchReq.PreserveStickyBinding = true
	accounts, err := s.service.listOpenAIAccountsForScheduleWithOptions(ctx, switchReq, openAIInterfaceAccountListOptions{
		preserveSchedulerFilterCandidates: true,
	})
	if err != nil {
		return nil, err
	}
	if len(accounts) == 0 {
		return nil, nil
	}
	// A busy sticky account is excluded only for replacement attempts, not for
	// deciding whether this round has ordinary quota.
	accounts = s.preferOpenAIQuotaCandidates(ctx, &switchReq, accounts)
	switchReq.ExcludedIDs = addExcludedAccountID(req.ExcludedIDs, stickyAccountID)

	warmPool := s.service.getOpenAIWarmPool()
	warmPoolEnabled := !openAISubscriptionPriorityMode(switchReq) && !shouldBypassOpenAIWarmPoolForRequest(switchReq) &&
		NormalizeOpenAICompatiblePlatform(switchReq.Platform) == PlatformOpenAI &&
		warmPool != nil && warmPool.config().Enabled
	warmCandidateCount := 0
	attemptedWarmIDs := make(map[int64]struct{})
	if warmPoolEnabled {
		warmCandidates := s.collectOpenAIWarmReadyCandidates(ctx, warmPool, switchReq, accounts, false)
		warmCandidateCount = len(warmCandidates)
		for _, account := range warmCandidates {
			if account != nil {
				attemptedWarmIDs[account.ID] = struct{}{}
			}
		}
		selection, candidateCount, topK, loadSkew, selectErr := s.selectStickyNoSlotCandidates(ctx, switchReq, warmCandidates)
		if selectErr != nil {
			return nil, selectErr
		}
		if selection != nil {
			selection.markStickyNoSlotSwitch(candidateCount, warmCandidateCount, topK, loadSkew, true)
			warmPool.recordTake(req.GroupID, selection.Account.ID)
			return selection, nil
		}
	}

	ordinaryCandidates := make([]*Account, 0, len(accounts))
	for i := range accounts {
		account := &accounts[i]
		if account.ID == stickyAccountID {
			continue
		}
		if _, attemptedWarm := attemptedWarmIDs[account.ID]; attemptedWarm {
			continue
		}
		ordinaryCandidates = append(ordinaryCandidates, account)
	}
	selection, candidateCount, topK, loadSkew, selectErr := s.selectStickyNoSlotCandidates(ctx, switchReq, ordinaryCandidates)
	if selectErr != nil {
		return nil, selectErr
	}
	if selection != nil {
		selection.markStickyNoSlotSwitch(candidateCount, warmCandidateCount, topK, loadSkew, warmPoolEnabled)
	}
	return selection, nil
}

func (s *defaultOpenAIAccountScheduler) selectStickyNoSlotCandidates(
	ctx context.Context,
	req OpenAIAccountScheduleRequest,
	candidates []*Account,
) (*AccountSelectionResult, int, int, float64, error) {
	if len(candidates) == 0 {
		return nil, 0, 0, 0, nil
	}
	selection, candidateCount, topK, loadSkew, _, selectErr := s.selectByLoadBalanceCandidates(ctx, req, candidates, false)
	if selectErr != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, candidateCount, topK, loadSkew, ctxErr
		}
		if isOpenAISelectionCapacityError(selectErr) {
			return nil, candidateCount, topK, loadSkew, nil
		}
		return nil, candidateCount, topK, loadSkew, selectErr
	}
	if selection == nil || selection.Account == nil || !selection.Acquired {
		releaseOpenAIAccountSelection(selection)
		return nil, candidateCount, topK, loadSkew, nil
	}
	return selection, candidateCount, topK, loadSkew, nil
}

func openAIStickyAccountMatchesGroup(account *Account, groupID *int64) bool {
	if account == nil {
		return false
	}
	if groupID == nil {
		return len(account.Groups) == 0 && len(account.AccountGroups) == 0 && len(account.GroupIDs) == 0
	}
	for _, group := range account.Groups {
		if group != nil && group.ID == *groupID {
			return true
		}
	}
	for _, accountGroupID := range account.GroupIDs {
		if accountGroupID == *groupID {
			return true
		}
	}
	for _, accountGroup := range account.AccountGroups {
		if accountGroup.GroupID == *groupID {
			return true
		}
	}
	return false
}

func openAIAccountSchedulingPriority(account *Account) int {
	if account == nil {
		return 0
	}
	return account.Priority
}

func (s *defaultOpenAIAccountScheduler) shouldEscapeStickyAccount(accountID int64, cfg openAIStickyEscapeConfig) (reason string, errorRate float64, ttft float64, shouldEscape bool) {
	if !cfg.enabled || s == nil || s.stats == nil || accountID <= 0 {
		return "", 0, 0, false
	}
	errorRate, ttft, hasTTFT := s.stats.snapshot(accountID)
	if hasTTFT && ttft > cfg.ttftMs {
		return "ttft", errorRate, ttft, true
	}
	if errorRate > cfg.errorRate {
		return "error_rate", errorRate, ttft, true
	}
	return "", errorRate, ttft, false
}

type openAIAccountCandidateScore struct {
	account   *Account
	loadInfo  *AccountLoadInfo
	loadKnown bool
	score     float64
	priority  int
	errorRate float64
	ttft      float64
	hasTTFT   bool
}

const (
	openAIAllBusyWaitPlanCandidateLimit = 32
	openAIWarmPoolFirstTakeFillTarget   = 3
)

type openAIAccountCandidateHeap []openAIAccountCandidateScore

func (h openAIAccountCandidateHeap) Len() int {
	return len(h)
}

func (h openAIAccountCandidateHeap) Less(i, j int) bool {
	// 最小堆根节点保存“最差”候选，便于 O(log k) 维护 topK。
	return isOpenAIAccountCandidateBetter(h[j], h[i])
}

func (h openAIAccountCandidateHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
}

func (h *openAIAccountCandidateHeap) Push(x any) {
	candidate, ok := x.(openAIAccountCandidateScore)
	if !ok {
		panic("openAIAccountCandidateHeap: invalid element type")
	}
	*h = append(*h, candidate)
}

func (h *openAIAccountCandidateHeap) Pop() any {
	old := *h
	n := len(old)
	last := old[n-1]
	*h = old[:n-1]
	return last
}

func isOpenAIAccountCandidateBetter(left openAIAccountCandidateScore, right openAIAccountCandidateScore) bool {
	if left.score != right.score {
		return left.score > right.score
	}
	return isOpenAIAccountPriorityLRUBetter(left.account, right.account)
}

func openAIAccountCandidateLoadInfo(candidate openAIAccountCandidateScore) *AccountLoadInfo {
	if candidate.loadInfo != nil {
		return candidate.loadInfo
	}
	accountID := int64(0)
	if candidate.account != nil {
		accountID = openAIAccountSchedulingID(candidate.account)
	}
	return &AccountLoadInfo{AccountID: accountID}
}

func isOpenAIAccountBusyWaitCandidateBetter(left openAIAccountCandidateScore, right openAIAccountCandidateScore) bool {
	leftLoad, rightLoad := openAIAccountCandidateLoadInfo(left), openAIAccountCandidateLoadInfo(right)
	if leftLoad.WaitingCount != rightLoad.WaitingCount {
		return leftLoad.WaitingCount < rightLoad.WaitingCount
	}
	if leftLoad.LoadRate != rightLoad.LoadRate {
		return leftLoad.LoadRate < rightLoad.LoadRate
	}
	return isOpenAIAccountPriorityLRUBetter(left.account, right.account)
}

func addOpenAIAccountBusyWaitCandidate(best []openAIAccountCandidateScore, candidate openAIAccountCandidateScore, limit int) []openAIAccountCandidateScore {
	if candidate.account == nil || limit <= 0 {
		return best
	}
	insertAt := len(best)
	for i, existing := range best {
		if isOpenAIAccountBusyWaitCandidateBetter(candidate, existing) {
			insertAt = i
			break
		}
	}
	if len(best) < limit {
		best = append(best, candidate)
		if insertAt < len(best)-1 {
			copy(best[insertAt+1:], best[insertAt:len(best)-1])
			best[insertAt] = candidate
		}
		return best
	}
	if insertAt >= limit {
		return best
	}
	copy(best[insertAt+1:], best[insertAt:limit-1])
	best[insertAt] = candidate
	return best
}

func (s *defaultOpenAIAccountScheduler) busyWaitPlanCandidateLimit(allowWaitPlan bool) int {
	if !allowWaitPlan || s == nil || s.service == nil || s.service.concurrencyService == nil {
		return 0
	}
	limit := s.service.openAIWSLBTopK()
	if limit <= 0 {
		limit = 1
	}
	if limit > openAIAllBusyWaitPlanCandidateLimit {
		limit = openAIAllBusyWaitPlanCandidateLimit
	}
	return limit
}

func (s *defaultOpenAIAccountScheduler) syncFillOpenAIWarmPoolFirstTake(
	ctx context.Context,
	warmPool *openAIAccountWarmPoolService,
	groupID int64,
	accounts []Account,
	requestedModel string,
	excludedIDs map[int64]struct{},
) {
	if s == nil || warmPool == nil {
		return
	}
	warmPool.ensureBucketReadyForFirstTake(ctx, groupID, accounts, requestedModel, excludedIDs, openAIWarmPoolFirstTakeFillTarget)
}

func (s *defaultOpenAIAccountScheduler) collectOpenAIWarmReadyCandidates(
	ctx context.Context,
	warmPool *openAIAccountWarmPoolService,
	req OpenAIAccountScheduleRequest,
	accounts []Account,
	allowSyncFirstTake bool,
) []*Account {
	if s == nil || s.service == nil || warmPool == nil {
		return nil
	}
	target := s.service.openAIWSLBTopKForRequest(ctx)
	if target <= 0 {
		target = 1
	}
	normalizedGroupID := warmPool.normalizeGroupID(req.GroupID)
	if bucket := warmPool.bucketState(normalizedGroupID); bucket != nil {
		now := time.Now()
		bucket.lastAccess.Store(now.UnixNano())
		warmPool.touchWarmBucketAccess(normalizedGroupID, now)
	}
	warmCandidates := warmPool.collectBucketWarmCandidatesWithRefresh(
		normalizedGroupID,
		accounts,
		req.RequestedModel,
		req.ExcludedIDs,
		allowSyncFirstTake,
	)
	if len(warmCandidates) < target {
		if promoted := warmPool.promoteBucketReplacementsFromGlobal(
			ctx,
			req.GroupID,
			accounts,
			req.RequestedModel,
			req.ExcludedIDs,
			target,
			allowSyncFirstTake,
		); promoted > 0 {
			warmCandidates = warmPool.collectBucketWarmCandidatesWithRefresh(
				normalizedGroupID,
				accounts,
				req.RequestedModel,
				req.ExcludedIDs,
				allowSyncFirstTake,
			)
		}
	}
	if len(warmCandidates) == 0 && allowSyncFirstTake {
		s.syncFillOpenAIWarmPoolFirstTake(ctx, warmPool, normalizedGroupID, accounts, req.RequestedModel, req.ExcludedIDs)
		warmCandidates = warmPool.collectBucketWarmCandidates(normalizedGroupID, accounts, req.RequestedModel, req.ExcludedIDs)
	}
	return warmCandidates
}

func isOpenAIAccountPriorityLRUBetter(left *Account, right *Account) bool {
	if left == nil {
		return false
	}
	if right == nil {
		return true
	}
	if left.Priority != right.Priority {
		return left.Priority < right.Priority
	}
	switch {
	case left.LastUsedAt == nil && right.LastUsedAt != nil:
		return true
	case left.LastUsedAt != nil && right.LastUsedAt == nil:
		return false
	case left.LastUsedAt == nil && right.LastUsedAt == nil:
		return left.ID < right.ID
	default:
		if !left.LastUsedAt.Equal(*right.LastUsedAt) {
			return left.LastUsedAt.Before(*right.LastUsedAt)
		}
		return left.ID < right.ID
	}
}

func selectTopKOpenAICandidates(candidates []openAIAccountCandidateScore, topK int) []openAIAccountCandidateScore {
	if len(candidates) == 0 {
		return nil
	}
	if topK <= 0 {
		topK = 1
	}
	if topK >= len(candidates) {
		ranked := append([]openAIAccountCandidateScore(nil), candidates...)
		sort.Slice(ranked, func(i, j int) bool {
			return isOpenAIAccountCandidateBetter(ranked[i], ranked[j])
		})
		return ranked
	}

	best := make(openAIAccountCandidateHeap, 0, topK)
	for _, candidate := range candidates {
		if len(best) < topK {
			heap.Push(&best, candidate)
			continue
		}
		if isOpenAIAccountCandidateBetter(candidate, best[0]) {
			best[0] = candidate
			heap.Fix(&best, 0)
		}
	}

	ranked := make([]openAIAccountCandidateScore, len(best))
	copy(ranked, best)
	sort.Slice(ranked, func(i, j int) bool {
		return isOpenAIAccountCandidateBetter(ranked[i], ranked[j])
	})
	return ranked
}

type openAISelectionRNG struct {
	state uint64
}

func newOpenAISelectionRNG(seed uint64) openAISelectionRNG {
	if seed == 0 {
		seed = 0x9e3779b97f4a7c15
	}
	return openAISelectionRNG{state: seed}
}

func (r *openAISelectionRNG) nextUint64() uint64 {
	// xorshift64*
	x := r.state
	x ^= x >> 12
	x ^= x << 25
	x ^= x >> 27
	r.state = x
	return x * 2685821657736338717
}

func (r *openAISelectionRNG) nextFloat64() float64 {
	// [0,1)
	return float64(r.nextUint64()>>11) / (1 << 53)
}

func deriveOpenAISelectionSeed(req OpenAIAccountScheduleRequest) uint64 {
	hasher := fnv.New64a()
	writeValue := func(value string) {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			return
		}
		_, _ = hasher.Write([]byte(trimmed))
		_, _ = hasher.Write([]byte{0})
	}

	writeValue(req.SessionHash)
	writeValue(req.PreviousResponseID)
	writeValue(req.RequestedModel)
	if req.GroupID != nil {
		_, _ = hasher.Write([]byte(strconv.FormatInt(*req.GroupID, 10)))
	}

	seed := hasher.Sum64()
	// 对“无会话锚点”的纯负载均衡请求引入时间熵，避免固定命中同一账号。
	if strings.TrimSpace(req.SessionHash) == "" && strings.TrimSpace(req.PreviousResponseID) == "" {
		seed ^= uint64(time.Now().UnixNano())
	}
	if seed == 0 {
		seed = uint64(time.Now().UnixNano()) ^ 0x9e3779b97f4a7c15
	}
	return seed
}

func buildOpenAIWeightedSelectionOrder(
	candidates []openAIAccountCandidateScore,
	req OpenAIAccountScheduleRequest,
) []openAIAccountCandidateScore {
	if len(candidates) <= 1 {
		return append([]openAIAccountCandidateScore(nil), candidates...)
	}

	pool := append([]openAIAccountCandidateScore(nil), candidates...)
	weights := make([]float64, len(pool))
	minScore := pool[0].score
	for i := 1; i < len(pool); i++ {
		if pool[i].score < minScore {
			minScore = pool[i].score
		}
	}
	for i := range pool {
		// 将 top-K 分值平移到正区间，避免“单一最高分账号”长期垄断。
		weight := (pool[i].score - minScore) + 1.0
		if math.IsNaN(weight) || math.IsInf(weight, 0) || weight <= 0 {
			weight = 1.0
		}
		weights[i] = weight
	}

	order := make([]openAIAccountCandidateScore, 0, len(pool))
	rng := newOpenAISelectionRNG(deriveOpenAISelectionSeed(req))
	for len(pool) > 0 {
		total := 0.0
		for _, w := range weights {
			total += w
		}

		selectedIdx := 0
		if total > 0 {
			r := rng.nextFloat64() * total
			acc := 0.0
			for i, w := range weights {
				acc += w
				if r <= acc {
					selectedIdx = i
					break
				}
			}
		} else {
			selectedIdx = int(rng.nextUint64() % uint64(len(pool)))
		}

		order = append(order, pool[selectedIdx])
		pool = append(pool[:selectedIdx], pool[selectedIdx+1:]...)
		weights = append(weights[:selectedIdx], weights[selectedIdx+1:]...)
	}
	return order
}

// deduplicateOpenAIExcelResourceCandidates deduplicates repeated Excel routes.
// Parent and shadow routes each retain their independent scheduling capacity.
func deduplicateOpenAIExcelResourceCandidates(accounts []*Account, req OpenAIAccountScheduleRequest) []*Account {
	resources := make(map[int64]bool)
	for _, account := range accounts {
		if account != nil && account.IsBasispointsExcelShadow() {
			resources[account.SchedulingAccountID()] = true
		}
	}
	if len(resources) == 0 {
		return accounts
	}
	result := make([]*Account, 0, len(accounts))
	indices := make(map[int64]int)
	stickyRank := func(account *Account) int {
		if req.StickyPreviousAccountID > 0 && account.ID == req.StickyPreviousAccountID {
			return 2
		}
		if req.StickyAccountID > 0 && account.ID == req.StickyAccountID {
			return 1
		}
		return 0
	}
	for _, account := range accounts {
		if account == nil {
			continue
		}
		resourceID := account.SchedulingAccountID()
		if !resources[resourceID] {
			result = append(result, account)
			continue
		}
		if index, exists := indices[resourceID]; exists {
			if stickyRank(account) > stickyRank(result[index]) {
				result[index] = account
			}
			continue
		}
		indices[resourceID] = len(result)
		result = append(result, account)
	}
	return result
}

func (s *defaultOpenAIAccountScheduler) buildOpenAIAccountLoadPlan(
	ctx context.Context,
	req OpenAIAccountScheduleRequest,
	filtered []*Account,
	loadMap map[int64]*AccountLoadInfo,
	allowWaitPlan ...bool,
) openAIAccountLoadPlan {
	waitPlanAllowed := true
	if len(allowWaitPlan) > 0 {
		waitPlanAllowed = allowWaitPlan[0]
	}
	filtered = deduplicateOpenAIExcelResourceCandidates(filtered, req)
	allCandidates := make([]openAIAccountCandidateScore, 0, len(filtered))
	busyWaitLimit := s.busyWaitPlanCandidateLimit(waitPlanAllowed)
	if openAISubscriptionPriorityMode(req) && waitPlanAllowed {
		busyWaitLimit = len(filtered)
	}
	busyWaitCandidates := make([]openAIAccountCandidateScore, 0, busyWaitLimit)
	for _, account := range filtered {
		loadInfo, loadKnown := loadMap[openAIAccountSchedulingID(account)]
		if !loadKnown || loadInfo == nil {
			loadInfo = &AccountLoadInfo{AccountID: openAIAccountSchedulingID(account)}
			loadKnown = false
		}
		errorRate, ttft, hasTTFT := 0.0, 0.0, false
		if s.stats != nil {
			errorRate, ttft, hasTTFT = s.stats.snapshot(account.ID)
		}
		candidate := openAIAccountCandidateScore{
			account:   account,
			loadInfo:  loadInfo,
			loadKnown: loadKnown,
			errorRate: errorRate,
			ttft:      ttft,
			hasTTFT:   hasTTFT,
		}
		allCandidates = append(allCandidates, candidate)
		if loadInfo.LoadRate >= 100 {
			busyWaitCandidates = addOpenAIAccountBusyWaitCandidate(busyWaitCandidates, candidate, busyWaitLimit)
		}
	}

	candidates := allCandidates
	staleSnapshotCompactRetry := make([]openAIAccountCandidateScore, 0, len(allCandidates))
	if req.RequireCompact {
		candidates = make([]openAIAccountCandidateScore, 0, len(allCandidates))
		compactBusyWaitCandidates := make([]openAIAccountCandidateScore, 0, len(busyWaitCandidates))
		for _, candidate := range allCandidates {
			if openAICompactSupportTier(candidate.account) == 0 {
				staleSnapshotCompactRetry = append(staleSnapshotCompactRetry, candidate)
				continue
			}
			candidates = append(candidates, candidate)
		}
		for _, candidate := range busyWaitCandidates {
			if openAICompactSupportTier(candidate.account) != 0 {
				compactBusyWaitCandidates = append(compactBusyWaitCandidates, candidate)
			}
		}
		busyWaitCandidates = compactBusyWaitCandidates
	}

	if !req.RequireCompact {
		candidates = filterOpenAIAccountLoadCandidatesBelowFullLoad(candidates)
	}

	plan := openAIAccountLoadPlan{
		allCandidates:             allCandidates,
		candidates:                candidates,
		busyWaitCandidates:        busyWaitCandidates,
		staleSnapshotCompactRetry: staleSnapshotCompactRetry,
		candidateCount:            len(candidates),
	}
	if len(candidates) == 0 {
		if len(busyWaitCandidates) > 0 {
			plan.selectionOrder = busyWaitCandidates
		} else {
			plan.selectionOrder = s.buildOpenAISelectionOrder(req, plan)
		}
		return plan
	}

	minPriority, maxPriority := openAIAccountSchedulingPriority(candidates[0].account), openAIAccountSchedulingPriority(candidates[0].account)
	maxWaiting := 1
	loadRateSum := 0.0
	loadRateSumSquares := 0.0
	minTTFT, maxTTFT := 0.0, 0.0
	hasTTFTSample := false
	for i := range candidates {
		candidate := &candidates[i]
		candidate.priority = openAIAccountSchedulingPriority(candidate.account)
		if candidate.priority < minPriority {
			minPriority = candidate.priority
		}
		if candidate.priority > maxPriority {
			maxPriority = candidate.priority
		}
		if candidate.loadInfo.WaitingCount > maxWaiting {
			maxWaiting = candidate.loadInfo.WaitingCount
		}
		if candidate.hasTTFT && candidate.ttft > 0 {
			if !hasTTFTSample {
				minTTFT, maxTTFT = candidate.ttft, candidate.ttft
				hasTTFTSample = true
			} else {
				if candidate.ttft < minTTFT {
					minTTFT = candidate.ttft
				}
				if candidate.ttft > maxTTFT {
					maxTTFT = candidate.ttft
				}
			}
		}
		loadRate := float64(candidate.loadInfo.LoadRate)
		loadRateSum += loadRate
		loadRateSumSquares += loadRate * loadRate
	}
	plan.loadSkew = calcLoadSkewByMoments(loadRateSum, loadRateSumSquares, len(candidates))

	weights := s.service.openAIWSSchedulerWeightsForRequest(ctx)
	now := time.Now()
	upstreamCostFactors := map[int64]float64(nil)
	if req.LegacyLoadAwareness && req.UseUpstreamTokenCost && s.service.isOpenAILowUpstreamRatePriorityEnabled(ctx) {
		accounts := make([]*Account, 0, len(candidates))
		for _, candidate := range candidates {
			accounts = append(accounts, candidate.account)
		}
		plan.legacyUpstreamRateOrder = newOpenAILegacyUpstreamRateOrder(accounts, now, s.service.openAIOAuthSchedulingRateMultiplier(ctx))
	}
	if req.UseUpstreamTokenCost && weights.UpstreamCost > 0 {
		accounts := make([]*Account, 0, len(candidates))
		for _, candidate := range candidates {
			accounts = append(accounts, candidate.account)
		}
		upstreamCostFactors = openAIUpstreamCostFactors(accounts, now, s.service.openAIOAuthSchedulingRateMultiplier(ctx))
		for _, factor := range upstreamCostFactors {
			if factor != openAIUpstreamCostNeutralFactor {
				plan.includeOverflowFallback = true
				break
			}
		}
	}

	// Reset 因子（use-it-or-lose-it）：优先读取 Codex 5h 重置时间，回退到会话窗口。
	// 剩余时间越短 → 因子越接近 1（越早重置越优先用尽）。无活跃窗口的账号因子为 0。
	// 仅在 weights.Reset > 0 时计算，默认关闭不影响原有行为。
	minResetRemaining, maxResetRemaining := 0.0, 0.0
	hasResetSample := false
	if weights.Reset > 0 {
		for _, candidate := range candidates {
			end, ok := openAISchedulingResetWindowEnd(candidate.account, now)
			if !ok {
				continue
			}
			remaining := end.Sub(now).Seconds()
			if !hasResetSample {
				minResetRemaining, maxResetRemaining = remaining, remaining
				hasResetSample = true
				continue
			}
			if remaining < minResetRemaining {
				minResetRemaining = remaining
			}
			if remaining > maxResetRemaining {
				maxResetRemaining = remaining
			}
		}
	}

	for i := range candidates {
		item := &candidates[i]
		priorityFactor := 1.0
		if maxPriority > minPriority {
			priorityFactor = 1 - float64(item.priority-minPriority)/float64(maxPriority-minPriority)
		}
		loadFactor := 1 - clamp01(float64(item.loadInfo.LoadRate)/100.0)
		queueFactor := 1 - clamp01(float64(item.loadInfo.WaitingCount)/float64(maxWaiting))
		errorFactor := 1 - clamp01(item.errorRate)
		ttftFactor := 0.5
		if item.hasTTFT && hasTTFTSample && maxTTFT > minTTFT {
			ttftFactor = 1 - clamp01((item.ttft-minTTFT)/(maxTTFT-minTTFT))
		}
		resetFactor := 0.0
		if weights.Reset > 0 && hasResetSample {
			if end, ok := openAISchedulingResetWindowEnd(item.account, now); ok {
				if maxResetRemaining > minResetRemaining {
					resetFactor = 1 - clamp01((end.Sub(now).Seconds()-minResetRemaining)/(maxResetRemaining-minResetRemaining))
				} else {
					// 所有有窗口的账号剩余时间相同：一律给满分，让其优于无窗口账号。
					resetFactor = 1
				}
			}
		}
		quotaHeadroomFactor := 0.0
		if weights.QuotaHeadroom > 0 {
			quotaHeadroomFactor = openAIQuotaHeadroomFactor(item.account, now)
		}
		upstreamCostFactor := openAIUpstreamCostNeutralFactor
		if factor, ok := upstreamCostFactors[item.account.ID]; ok {
			upstreamCostFactor = factor
		}

		item.score = weights.Priority*priorityFactor +
			weights.Load*loadFactor +
			weights.Queue*queueFactor +
			weights.ErrorRate*errorFactor +
			weights.TTFT*ttftFactor +
			weights.Reset*resetFactor +
			weights.QuotaHeadroom*quotaHeadroomFactor +
			weights.UpstreamCost*(upstreamCostFactor-openAIUpstreamCostNeutralFactor)
		if req.StickyWeighted {
			if req.PreviousResponseCanMove && req.StickyPreviousAccountID > 0 && item.account.ID == req.StickyPreviousAccountID {
				item.score += weights.Previous
			}
			if req.StickyAccountID > 0 && item.account.ID == req.StickyAccountID {
				item.score += weights.SessionSticky
			}
		}
	}
	plan.candidates = candidates

	plan.topK = s.service.openAIWSLBTopKForRequest(ctx)
	if size, active := openAIImageSizeRoutingFromContext(ctx); active && openAIImageSizeIsExplicit(size) {
		// Image buckets must see candidates beyond scoring/warm-pool TopK.
		plan.includeOverflowFallback = true
		plan.topK = len(candidates)
	}
	if plan.legacyUpstreamRateOrder.enabled {
		plan.topK = len(candidates)
	}
	if plan.topK > len(candidates) {
		plan.topK = len(candidates)
	}
	if plan.topK <= 0 {
		plan.topK = 1
	}

	plan.selectionOrder = s.buildOpenAISelectionOrder(req, plan)
	return plan
}

func filterOpenAIAccountLoadCandidatesBelowFullLoad(candidates []openAIAccountCandidateScore) []openAIAccountCandidateScore {
	if len(candidates) == 0 {
		return candidates
	}
	filtered := candidates[:0]
	for _, candidate := range candidates {
		if candidate.loadInfo != nil && candidate.loadInfo.LoadRate >= 100 {
			continue
		}
		filtered = append(filtered, candidate)
	}
	if len(filtered) == 0 {
		return candidates
	}
	return filtered
}

func (s *defaultOpenAIAccountScheduler) buildOpenAISelectionOrder(
	req OpenAIAccountScheduleRequest,
	plan openAIAccountLoadPlan,
) []openAIAccountCandidateScore {
	if openAISubscriptionPriorityMode(req) {
		return s.subscriptionSelectionOrder(req, plan)
	}
	buildSelectionOrder := func(pool []openAIAccountCandidateScore) []openAIAccountCandidateScore {
		if len(pool) == 0 || plan.topK <= 0 {
			return nil
		}
		groupTopK := plan.topK
		if groupTopK > len(pool) {
			groupTopK = len(pool)
		}
		ranked := selectTopKOpenAICandidates(pool, groupTopK)
		if req.ImageRequirements != nil && req.StickyAccountID > 0 {
			for _, candidate := range pool {
				if candidate.account == nil || candidate.account.ID != req.StickyAccountID || candidate.account.IsOpenAIFireFly() {
					continue
				}
				if reason, _, _, _ := s.shouldEscapeStickyAccount(candidate.account.ID, s.service.openAIStickyEscapeConfig()); reason != "" {
					break
				}
				found := false
				for _, selected := range ranked {
					if selected.account.ID == candidate.account.ID {
						found = true
						break
					}
				}
				if !found {
					ranked = append([]openAIAccountCandidateScore{candidate}, ranked...)
				}
				break
			}
		}
		// Session scheduler modes apply only when no ordinary sticky path is active.
		if !req.StickyWeighted && req.StickyAccountID <= 0 && req.StickyPreviousAccountID <= 0 && strings.TrimSpace(req.PreviousResponseID) == "" {
			if mode := strings.TrimSpace(req.SessionSchedulingMode); mode == OpenAISchedulingLRU || mode == OpenAISchedulingSingleFirst {
				ranked = pool
				accounts := make([]*Account, 0, len(ranked))
				for i := range ranked {
					accounts = append(accounts, ranked[i].account)
				}
				sortOpenAISessionCandidates(accounts, mode)
				byID := make(map[int64]openAIAccountCandidateScore, len(ranked))
				for _, c := range ranked {
					byID[c.account.ID] = c
				}
				ordered := make([]openAIAccountCandidateScore, 0, len(ranked))
				for _, a := range accounts {
					ordered = append(ordered, byID[a.ID])
				}
				return ordered
			}
		}
		if req.LegacyLoadAwareness {
			if plan.legacyUpstreamRateOrder.enabled {
				sort.SliceStable(ranked, func(i, j int) bool {
					if rateCmp := plan.legacyUpstreamRateOrder.compare(ranked[i].account, ranked[j].account); rateCmp != 0 {
						return rateCmp < 0
					}
					return isOpenAIAccountCandidateBetter(ranked[i], ranked[j])
				})
			}
			return ranked
		}
		var primary []openAIAccountCandidateScore
		if req.StickyWeighted {
			for _, stickyID := range []int64{req.StickyPreviousAccountID, req.StickyAccountID} {
				if stickyID <= 0 {
					continue
				}
				for i, candidate := range ranked {
					if candidate.account != nil && candidate.account.ID == stickyID {
						primary = append([]openAIAccountCandidateScore{candidate}, ranked[:i]...)
						primary = append(primary, ranked[i+1:]...)
						break
					}
				}
				if len(primary) > 0 {
					break
				}
			}
		}
		if len(primary) == 0 {
			primary = buildOpenAIWeightedSelectionOrder(ranked, req)
		}
		if !plan.includeOverflowFallback || groupTopK >= len(pool) {
			return primary
		}

		selected := make(map[int64]struct{}, len(primary))
		for _, candidate := range primary {
			selected[candidate.account.ID] = struct{}{}
		}
		overflow := make([]openAIAccountCandidateScore, 0, len(pool)-len(primary))
		for _, candidate := range pool {
			if _, ok := selected[candidate.account.ID]; !ok {
				overflow = append(overflow, candidate)
			}
		}
		sort.Slice(overflow, func(i, j int) bool {
			return isOpenAIAccountCandidateBetter(overflow[i], overflow[j])
		})
		return append(primary, overflow...)
	}
	appendBusyWaitCandidates := func(selectionOrder []openAIAccountCandidateScore) []openAIAccountCandidateScore {
		if len(plan.busyWaitCandidates) == 0 {
			return selectionOrder
		}
		selected := make(map[int64]struct{}, len(selectionOrder))
		for _, candidate := range selectionOrder {
			if candidate.account != nil {
				selected[candidate.account.ID] = struct{}{}
			}
		}
		for _, candidate := range plan.busyWaitCandidates {
			if candidate.account == nil {
				continue
			}
			if _, exists := selected[candidate.account.ID]; exists {
				continue
			}
			selectionOrder = append(selectionOrder, candidate)
			selected[candidate.account.ID] = struct{}{}
		}
		return selectionOrder
	}

	if req.RequireCompact {
		supported := make([]openAIAccountCandidateScore, 0, len(plan.candidates))
		unknown := make([]openAIAccountCandidateScore, 0, len(plan.candidates))
		for _, candidate := range plan.candidates {
			switch openAICompactSupportTier(candidate.account) {
			case 2:
				supported = append(supported, candidate)
			case 1:
				unknown = append(unknown, candidate)
			}
		}
		selectionOrder := make([]openAIAccountCandidateScore, 0, len(plan.allCandidates))
		selectionOrder = append(selectionOrder, buildSelectionOrder(supported)...)
		selectionOrder = append(selectionOrder, buildSelectionOrder(unknown)...)
		selectionOrder = appendBusyWaitCandidates(selectionOrder)
		if len(plan.staleSnapshotCompactRetry) > 0 && s.service.schedulerSnapshot != nil {
			selectionOrder = append(selectionOrder, sortOpenAICompactRetryCandidates(plan.staleSnapshotCompactRetry)...)
		}
		return selectionOrder
	}

	selectionOrder := buildSelectionOrder(plan.candidates)
	return appendBusyWaitCandidates(selectionOrder)
}

func sortOpenAICompactRetryCandidates(pool []openAIAccountCandidateScore) []openAIAccountCandidateScore {
	if len(pool) == 0 {
		return nil
	}
	ordered := append([]openAIAccountCandidateScore(nil), pool...)
	sort.SliceStable(ordered, func(i, j int) bool {
		a, b := ordered[i], ordered[j]
		if a.account.Priority != b.account.Priority {
			return a.account.Priority < b.account.Priority
		}
		if a.loadInfo.LoadRate != b.loadInfo.LoadRate {
			return a.loadInfo.LoadRate < b.loadInfo.LoadRate
		}
		if a.loadInfo.WaitingCount != b.loadInfo.WaitingCount {
			return a.loadInfo.WaitingCount < b.loadInfo.WaitingCount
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
	return ordered
}

func (s *defaultOpenAIAccountScheduler) tryAcquireOpenAISelectionOrder(
	ctx context.Context,
	req OpenAIAccountScheduleRequest,
	selectionOrder []openAIAccountCandidateScore,
) (*AccountSelectionResult, bool, error) {
	budget := openAIImageSizeSelectionBudget(ctx)
	budget.enableLimit()
	return s.tryAcquireOpenAISelectionOrderWithBudget(ctx, req, selectionOrder, budget)
}

func (s *defaultOpenAIAccountScheduler) tryAcquireOpenAISelectionOrderWithBudget(
	ctx context.Context,
	req OpenAIAccountScheduleRequest,
	selectionOrder []openAIAccountCandidateScore,
	budget *openAISelectionProbeBudget,
	allowWait ...bool,
) (*AccountSelectionResult, bool, error) {
	waitAllowed := true
	if len(allowWait) > 0 {
		waitAllowed = allowWait[0]
	}
	compactBlocked := false
	release := func(result *AcquireResult) {
		if result != nil && result.ReleaseFunc != nil {
			result.ReleaseFunc()
		}
	}
	kiroFlowCandidates := make([]*Account, 0)
	if req.ImageRequirements != nil && req.StickyAccountID != 0 {
		for i, candidate := range selectionOrder {
			if candidate.account != nil && candidate.account.ID == req.StickyAccountID && !candidate.account.IsOpenAIFireFly() {
				if reason, _, _, _ := s.shouldEscapeStickyAccount(candidate.account.ID, s.service.openAIStickyEscapeConfig()); reason != "" {
					break
				}
				copy(selectionOrder[1:i+1], selectionOrder[:i])
				selectionOrder[0] = candidate
				break
			}
		}
	}
	sessionMode := req.SessionSchedulingMode
	if req.imageSessionSchedulingMode != "" {
		sessionMode = req.imageSessionSchedulingMode
	}
	for i := 0; i < len(selectionOrder); i++ {
		candidate := selectionOrder[i]
		if candidate.account == nil {
			continue
		}
		if budget != nil && budget.deduplicate && budget.wasAttempted(openAIAccountSchedulingID(candidate.account)) {
			continue
		}
		RecordOpenAIImageSchedulingAttempt(ctx, candidate.account, OpenAIImageRoutePlan{}, "candidate")
		if req.SessionHash != "" && sessionMode != "" && sessionMode != OpenAISchedulingDefault &&
			(!req.PreserveStickyBinding || (openAIImageSizeSpilloverPass(ctx) && req.StickyAccountID == 0)) {
			cache, ok := s.service.cache.(OpenAISessionCache)
			if !ok {
				return nil, compactBlocked, errors.New("OpenAI session capacity cache unavailable")
			}
			boundID, err := cache.GetOpenAISession(ctx, derefGroupID(req.GroupID), req.SessionHash)
			if err != nil {
				return nil, compactBlocked, err
			}
			if boundID != candidate.account.ID {
				count, err := cache.CountOpenAISessions(ctx, candidate.account.ID)
				if err != nil {
					return nil, compactBlocked, err
				}
				settings := s.service.settingService.GetOpenAISessionSchedulingSettings(ctx)
				if count >= settings.Capacity(candidate.account.Concurrency) {
					continue
				}
			}
		}
		var (
			result     *AcquireResult
			attempted  bool
			acquireErr error
		)
		if candidate.account.Platform != PlatformKiro {
			if candidate.loadKnown && candidate.account.Concurrency > 0 &&
				candidate.loadInfo.CurrentConcurrency >= candidate.account.Concurrency {
				continue
			}
			result, attempted, acquireErr = s.tryAcquireOpenAIAccountSlot(ctx, openAIAccountSchedulingID(candidate.account), candidate.account.Concurrency, budget)
			if !attempted {
				break
			}
			if acquireErr != nil {
				return nil, compactBlocked, acquireErr
			}
			if result == nil || !result.Acquired {
				continue
			}
		}

		var (
			fresh    *Account
			freshErr error
		)
		_, imageSizeRouted := openAIImageSizeRoutingFromContext(ctx)
		if waitAllowed && !imageSizeRouted {
			fresh = s.service.resolveFreshSchedulableOpenAIAccountForSchedule(ctx, candidate.account, req, false)
		} else {
			fresh, freshErr = s.service.resolveFreshSchedulableOpenAIAccountForScheduleWithError(ctx, candidate.account, req, false)
		}
		if freshErr != nil {
			release(result)
			if errors.Is(freshErr, ErrAccountNotFound) {
				continue
			}
			return nil, compactBlocked, freshErr
		}
		if fresh == nil || !s.isAccountTransportCompatible(fresh, req.RequiredTransport) ||
			!s.isAccountRequestCompatible(ctx, fresh, req) ||
			!s.isAccountEndpointCompatible(fresh, req.RequiredCapability) {
			release(result)
			continue
		}
		if !s.consumeOpenAISelectionDBRecheck(budget) {
			release(result)
			break
		}
		fresh, freshErr = s.service.recheckSelectedOpenAIAccountFromDBForScheduleWithError(ctx, fresh, req, false)
		if freshErr != nil {
			release(result)
			if errors.Is(freshErr, ErrAccountNotFound) {
				continue
			}
			return nil, compactBlocked, freshErr
		}
		if fresh == nil || (!req.SkipGroupMembershipCheck && !openAIStickyAccountMatchesGroup(fresh, req.GroupID)) ||
			!matchesRequiredOpenAIAccountPlatform(fresh, req.RequiredAccountPlatform) ||
			!s.isAccountTransportCompatible(fresh, req.RequiredTransport) ||
			!s.isAccountRequestCompatible(ctx, fresh, req) ||
			!s.isAccountEndpointCompatible(fresh, req.RequiredCapability) {
			release(result)
			continue
		}
		if req.RequireCompact && openAICompactSupportTier(fresh) == 0 {
			compactBlocked = true
			release(result)
			continue
		}
		if fresh.Platform == PlatformKiro {
			release(result)
			kiroFlowCandidates = append(kiroFlowCandidates, fresh)
			continue
		}

		if fresh.Concurrency != candidate.account.Concurrency {
			release(result)
			result, attempted, acquireErr = s.tryAcquireOpenAIAccountSlot(ctx, openAIAccountSchedulingID(fresh), fresh.Concurrency, budget)
			if !attempted {
				continue
			}
			if acquireErr != nil {
				return nil, compactBlocked, acquireErr
			}
			if result == nil || !result.Acquired {
				continue
			}
		}
		if req.SessionHash != "" && !req.PreserveStickyBinding && !fresh.IsOpenAIFireFly() {
			_ = s.service.bindOpenAIStickySessionDuringSelection(ctx, req.GroupID, req.SessionHash, fresh.ID)
		}
		selection, selectionErr := s.newSelectionResult(ctx, fresh, true, result.ReleaseFunc, nil, waitAllowed)
		if selectionErr != nil && !waitAllowed && errors.Is(selectionErr, ErrProxyPoolAssignedMembersExhausted) {
			continue
		}
		return selection, compactBlocked, selectionErr
	}
	kiroSelection, _, kiroErr := s.acquireConfirmedKiroOpenAIAccountFlow(
		ctx,
		req,
		kiroFlowCandidates,
		fmt.Sprintf("selection_order=%d kiro_candidates=%d", len(selectionOrder), len(kiroFlowCandidates)),
		waitAllowed,
	)
	if kiroErr != nil && !waitAllowed && errors.Is(kiroErr, ErrProxyPoolAssignedMembersExhausted) {
		kiroErr = nil
		for _, candidate := range kiroFlowCandidates {
			kiroSelection, _, candidateErr := s.acquireConfirmedKiroOpenAIAccountFlow(
				ctx,
				req,
				[]*Account{candidate},
				fmt.Sprintf("selection_order=%d kiro_candidate_id=%d", len(selectionOrder), candidate.ID),
				false,
			)
			if candidateErr != nil {
				if errors.Is(candidateErr, ErrProxyPoolAssignedMembersExhausted) {
					continue
				}
				return nil, compactBlocked, candidateErr
			}
			if kiroSelection != nil {
				break
			}
		}
	}
	if kiroErr != nil {
		return nil, compactBlocked, kiroErr
	}

	if kiroSelection != nil && kiroSelection.Account != nil {
		if req.SessionHash != "" && !req.PreserveStickyBinding {
			_ = s.service.bindOpenAIStickySessionDuringSelection(ctx, req.GroupID, req.SessionHash, kiroSelection.Account.ID)
		}
		return kiroSelection, compactBlocked, nil
	}
	return nil, compactBlocked, nil
}

func (s *defaultOpenAIAccountScheduler) tryAcquireOpenAIAccountSlot(
	ctx context.Context,
	accountID int64,
	maxConcurrency int,
	budget *openAISelectionProbeBudget,
) (*AcquireResult, bool, error) {
	if s.service.concurrencyService != nil && maxConcurrency > 0 && !budget.recordAcquire(accountID) {
		return nil, false, nil
	}
	result, err := s.service.tryAcquireAccountSlot(ctx, accountID, maxConcurrency)
	return result, true, err
}

func (s *defaultOpenAIAccountScheduler) consumeOpenAISelectionDBRecheck(budget *openAISelectionProbeBudget) bool {
	if s.service.schedulerSnapshot == nil || s.service.accountRepo == nil {
		return true
	}
	return budget.recordRecheck()
}

func kiroOpenAIFlowErrorWithDetail(err error, detail string) error {
	if err == nil {
		return nil
	}
	detail = strings.TrimSpace(detail)
	if detail == "" {
		return err
	}
	return fmt.Errorf("%w (%s)", err, detail)
}

func (s *defaultOpenAIAccountScheduler) acquireConfirmedKiroOpenAIAccountFlow(
	ctx context.Context,
	req OpenAIAccountScheduleRequest,
	candidates []*Account,
	filterDetail string,
	allowWait ...bool,
) (*AccountSelectionResult, bool, error) {
	if s == nil || s.service == nil {
		return nil, false, nil
	}
	waitAllowed := true
	if len(allowWait) > 0 {
		waitAllowed = allowWait[0]
	}
	selection, attempted, flowErr := s.service.acquireKiroOpenAIAccountFlowWithWaitPolicy(
		ctx,
		req.GroupID,
		req.RequestedModel,
		kiroOpenAIFlowCapabilities(req.RequiredCapability),
		candidates,
		waitAllowed,
		req.RequiredCapability,
	)
	if flowErr != nil {
		return nil, attempted, kiroOpenAIFlowErrorWithDetail(flowErr, filterDetail)
	}
	if !attempted || selection == nil {
		return selection, attempted, nil
	}

	releaseSelection := func() {
		if selection.ReleaseFunc != nil {
			release := selection.ReleaseFunc
			selection.ReleaseFunc = nil
			release()
		}
	}
	if selection.Account == nil {
		releaseSelection()
		return nil, true, nil
	}
	account := selection.Account
	if req.ExcludedIDs != nil {
		if _, excluded := req.ExcludedIDs[account.ID]; excluded {
			releaseSelection()
			return nil, true, nil
		}
	}
	fresh, freshErr := s.service.recheckSelectedOpenAIAccountFromDBForScheduleWithError(ctx, account, req, req.RequireCompact)
	if freshErr != nil {
		releaseSelection()
		if errors.Is(freshErr, ErrAccountNotFound) {
			return nil, true, nil
		}
		return nil, true, freshErr
	}
	if fresh == nil || !isOpenAIAccountEligibleForScheduleRequest(fresh, req, req.RequireCompact) ||
		!isOpenAIAccountModelRateLimitCompatible(ctx, fresh, req) ||
		(!req.SkipGroupMembershipCheck && !openAIStickyAccountMatchesGroup(fresh, req.GroupID)) {
		releaseSelection()
		return nil, true, nil
	}
	if compatible, _ := s.isAccountRequestCompatibleReason(ctx, fresh, req); !compatible ||
		!s.isAccountTransportCompatible(fresh, req.RequiredTransport) ||
		!s.isAccountEndpointCompatible(fresh, req.RequiredCapability) {
		releaseSelection()
		return nil, true, nil
	}
	selection.Account = fresh
	return attachSelectionProfitGate(ctx, selection), true, nil
}

func (s *defaultOpenAIAccountScheduler) tryFallbackToWeightedSticky(
	ctx context.Context,
	req OpenAIAccountScheduleRequest,
) (*AccountSelectionResult, error) {
	if !req.StickyWeighted {
		return nil, nil
	}
	for _, accountID := range []int64{req.StickyPreviousAccountID, req.StickyAccountID} {
		if accountID <= 0 {
			continue
		}
		if req.ExcludedIDs != nil {
			if _, excluded := req.ExcludedIDs[accountID]; excluded {
				continue
			}
		}
		account, err := s.service.getSchedulableAccount(ctx, accountID)
		if err != nil || account == nil {
			continue
		}
		if !matchesRequiredOpenAIAccountPlatform(account, req.RequiredAccountPlatform) || !s.isAccountRequestCompatible(ctx, account, req) || !s.isAccountTransportCompatible(account, req.RequiredTransport) || !s.isAccountEndpointCompatible(account, req.RequiredCapability) {
			continue
		}
		stickyReq := req
		// Only IDs captured from an existing binding may leave the free-selection
		// tier. Never infer continuation from a binding created by this attempt.
		if accountID == req.StickyAccountID && strings.TrimSpace(req.SessionHash) != "" {
			if boundID, lookupErr := s.service.getStickySessionAccountID(ctx, req.GroupID, req.SessionHash); lookupErr == nil && boundID == accountID {
				stickyReq.quotaOnly = false
			}
		}
		if accountID == req.StickyPreviousAccountID && strings.TrimSpace(req.PreviousResponseID) != "" {
			if store := s.service.getOpenAIWSStateStore(); store != nil {
				if boundID, lookupErr := store.GetResponseAccount(ctx, derefGroupID(req.GroupID), strings.TrimSpace(req.PreviousResponseID)); lookupErr == nil && boundID == accountID {
					stickyReq.quotaOnly = false
				}
			}
		}
		stickyCtx := withOpenAIQuotaOnly(ctx, stickyReq.quotaOnly)
		account = s.service.recheckSelectedOpenAIAccountFromDBForSchedule(stickyCtx, account, stickyReq, req.RequireCompact)
		if account == nil || !isOpenAIAccountModelRateLimitCompatible(ctx, account, req) ||
			!matchesRequiredOpenAIAccountPlatform(account, req.RequiredAccountPlatform) ||
			!s.isAccountRequestCompatible(ctx, account, req) ||
			!s.isAccountTransportCompatible(account, req.RequiredTransport) ||
			!s.isAccountEndpointCompatible(account, req.RequiredCapability) ||
			(!req.SkipGroupMembershipCheck && !openAIStickyAccountMatchesGroup(account, req.GroupID)) {
			if accountID == req.StickyAccountID && strings.TrimSpace(req.SessionHash) != "" {
				_ = s.service.deleteStickySessionAccountID(ctx, req.GroupID, req.SessionHash)
			}
			continue
		}
		if !s.service.openAIAccountMatchesSchedulingGroup(account, req.GroupID) {
			if accountID == req.StickyAccountID && strings.TrimSpace(req.SessionHash) != "" {
				_ = s.service.deleteStickySessionAccountID(ctx, req.GroupID, req.SessionHash)
			}
			continue
		}
		if !s.isAccountRequestCompatible(ctx, account, req) || !s.isAccountTransportCompatible(account, req.RequiredTransport) {
			continue
		}
		if req.RequireCompact && openAICompactSupportTier(account) == 0 {
			continue
		}
		// Keep weighted sticky fallback subject to the same free-tier gate as the
		// normal and sticky selection paths. Otherwise an over-quota free account
		// could be reintroduced after the primary candidate pass.
		if len(s.filterGrokFreeQuotaAccounts(ctx, []Account{*account})) == 0 {
			continue
		}
		upstreamModel := canonicalOpenAIAccountSchedulingModel(account, req.RequestedModel)
		now := time.Now()
		if isGrokTeamModelRateLimited(account, upstreamModel, now) ||
			isGrokModelQuotaBlocked(account.ID, upstreamModel, now) {
			continue
		}
		if account.Platform == PlatformKiro {
			selection, attempted, flowErr := s.acquireConfirmedKiroOpenAIAccountFlow(
				ctx,
				req,
				[]*Account{account},
				fmt.Sprintf("layer=weighted_sticky account_id=%d", account.ID),
			)
			if flowErr != nil {
				return nil, flowErr
			}
			if attempted {
				if selection == nil || selection.Account == nil {
					continue
				}
				if req.SessionHash != "" && !req.PreserveStickyBinding {
					_ = s.service.bindOpenAIStickySessionDuringSelection(ctx, req.GroupID, req.SessionHash, selection.Account.ID)
				}
				return selection, nil
			}
		}
		result, acquireErr := s.service.tryAcquireOpenAIImageSizeBudgetedSlot(ctx, openAIAccountSchedulingID(account), account.Concurrency)
		if acquireErr != nil {
			return nil, acquireErr
		}
		if result != nil && result.Acquired {
			if req.SessionHash != "" && !req.PreserveStickyBinding {
				_ = s.service.bindOpenAIStickySessionDuringSelection(ctx, req.GroupID, req.SessionHash, account.ID)
			}
			return s.newSelectionResult(stickyCtx, account, true, result.ReleaseFunc, nil)
		}
		if s.service.concurrencyService != nil {
			cfg := s.service.schedulingConfig()
			return s.newSelectionResult(stickyCtx, account, false, nil, &AccountWaitPlan{
				AccountID:      openAIAccountSchedulingID(account),
				MaxConcurrency: account.Concurrency,
				Timeout:        cfg.StickySessionWaitTimeout,
				MaxWaiting:     cfg.StickySessionMaxWaiting,
			})
		}
	}
	return nil, nil
}

// openAISelectionFilterStats counts why candidates were dropped by the
// selectByLoadBalance initial filter. The reasons map is lazily allocated so
// successful selections do not pay for diagnostics.
func (s *openAISelectionFilterStats) exclude(reason string) {
	s.imageDiagnostics.account(s.imageAccount, reason, OpenAIImageRoutePlan{}, s.imageTask)
	if s.reasons == nil {
		s.reasons = make(map[string]int, 4)
	}
	s.reasons[reason]++
}

// summary renders deterministic exclusion statistics for scheduling error
// messages, e.g. "pool=3, filtered: model_not_supported=2 quota_auto_pause_7d=1".
// Reasons are sorted lexicographically so the output is stable for tests and
// log aggregation. extra, when non-empty, is appended as a trailing marker.
func (s openAISelectionFilterStats) summary(extra string) string {
	var b strings.Builder
	_, _ = b.WriteString("pool=")
	_, _ = b.WriteString(strconv.Itoa(s.pool))
	if len(s.reasons) > 0 {
		reasons := make([]string, 0, len(s.reasons))
		for reason := range s.reasons {
			reasons = append(reasons, reason)
		}
		sort.Strings(reasons)
		_, _ = b.WriteString(", filtered:")
		for _, reason := range reasons {
			_, _ = b.WriteString(" ")
			_, _ = b.WriteString(reason)
			_, _ = b.WriteString("=")
			_, _ = b.WriteString(strconv.Itoa(s.reasons[reason]))
		}
	}
	if extra != "" {
		_, _ = b.WriteString(", ")
		_, _ = b.WriteString(extra)
	}
	return b.String()
}

func (s openAISelectionFilterStats) failureReason() string {
	if s.pool <= 0 {
		return "warm_pool_empty"
	}
	all := func(reason string) bool {
		return s.reasons[reason] > 0 && s.reasons[reason] == s.pool
	}
	switch {
	case all("transport_incompatible"):
		return "transport_incompatible"
	case all(OpenAISelectionFailureReasonEndpointIncompatible):
		return OpenAISelectionFailureReasonEndpointIncompatible
	case all("channel_upstream_restricted"):
		return "channel_upstream_restricted"
	case all("model_not_supported"):
		return OpenAISelectionFailureReasonModelUnsupported
	case all("model_rate_limited"):
		return "model_rate_limited"
	case all("privacy_not_set"):
		return "privacy_required"
	case all("login_backend_only"):
		return "login_backend_only"
	case all("web_backend_ineligible"):
		return "web_backend_ineligible"
	case all("web_file_upload_exhausted"):
		return "web_file_upload_exhausted"
	case all("backend_image_binding_ineligible"):
		return "backend_image_binding_ineligible"
	case all("backend_image_ineligible"):
		return "backend_image_ineligible"
	case all("image_capability_mismatch"):
		return "image_capability_mismatch"
	case all("required_account_platform_mismatch"):
		return "required_account_platform_mismatch"
	case all("excluded"):
		return "all_excluded"
	case s.reasons["not_schedulable"]+s.reasons["platform_mismatch"] == s.pool:
		return "unschedulable"
	default:
		return "all_candidates_filtered"
	}
}

func (s *defaultOpenAIAccountScheduler) selectByLoadBalance(
	ctx context.Context,
	req OpenAIAccountScheduleRequest,
) (*AccountSelectionResult, int, int, float64, openAISelectFailureInfo, error) {
	warmPool := s.service.getOpenAIWarmPool()
	warmPoolEligibleRequest := !openAISubscriptionPriorityMode(req) && !shouldBypassOpenAIWarmPoolForRequest(req) &&
		NormalizeOpenAICompatiblePlatform(req.Platform) == PlatformOpenAI &&
		warmPool != nil && warmPool.config().Enabled
	listOptions := openAIInterfaceAccountListOptions{
		preserveSchedulerFilterCandidates: true,
	}
	accounts, err := s.service.listOpenAIAccountsForScheduleWithOptions(ctx, req, listOptions)
	if err != nil {
		reason, detail := classifyOpenAIAccountSelectFailure(err)
		return nil, 0, 0, 0, openAISelectFailureInfo{Reason: reason, Detail: detail}, err
	}
	if len(accounts) == 0 {
		detail := openAISelectionFilterStats{}.summary("")
		failure := openAISelectFailureInfo{
			Reason:        "no_available_accounts",
			Detail:        detail,
			WarmPoolTried: warmPoolEligibleRequest,
		}
		selectErr := noAvailableOpenAISelectionError(req.RequestedModel, false, detail)
		if warmPoolEligibleRequest {
			return finishOpenAISelectionWithoutDBFallback(nil, 0, 0, 0, failure, selectErr)
		}
		return s.finishOpenAISelectionWithDBFallback(ctx, req, nil, 0, 0, 0, failure, selectErr)
	}

	accounts = s.preferOpenAIQuotaCandidates(ctx, &req, accounts)
	if warmPoolEligibleRequest {
		warmCandidates := s.collectOpenAIWarmReadyCandidates(ctx, warmPool, req, accounts, true)
		if len(warmCandidates) == 0 {
			failure := openAISelectFailureInfo{Reason: "warm_pool_empty", Detail: "warm_candidates=0", WarmPoolTried: true}
			return s.selectOpenAIWarmPoolFallbackFromCandidates(ctx, req, accounts, failure)
		}

		selection, candidateCount, topK, loadSkew, warmFailure, warmErr := s.selectByLoadBalanceCandidates(ctx, req, warmCandidates, true)
		warmFailure.WarmPoolTried = true
		warmFailure.WarmPoolCandidateCount = len(warmCandidates)
		if warmErr != nil {
			if errors.Is(warmErr, ErrNoAvailableAccounts) {
				return s.selectOpenAIWarmPoolFallbackFromCandidates(ctx, req, accounts, warmFailure)
			}
			if warmFailure.Reason == "" {
				warmFailure = openAISelectFailureInfo{Reason: "concurrency_backend_error", Detail: strings.TrimSpace(warmErr.Error()), WarmPoolTried: true, WarmPoolCandidateCount: len(warmCandidates)}
			}
			return finishOpenAISelectionWithoutDBFallback(nil, candidateCount, topK, loadSkew, warmFailure, warmErr)
		}
		if selection != nil && selection.Account != nil {
			if selection.Acquired {
				warmPool.recordTake(req.GroupID, selection.Account.ID)
			}
			return selection, candidateCount, topK, loadSkew, warmFailure, nil
		}
		warmFailure.Reason = "all_candidates_became_unschedulable"
		warmFailure.Detail = "warm_selection_empty"
		return s.selectOpenAIWarmPoolFallbackFromCandidates(ctx, req, accounts, warmFailure)
	}

	filtered := make([]*Account, 0, len(accounts))
	for i := range accounts {
		filtered = append(filtered, &accounts[i])
	}
	selection, candidateCount, topK, loadSkew, failureInfo, selectErr := s.selectByLoadBalanceCandidates(ctx, req, filtered, true)
	return s.finishOpenAISelectionWithDBFallback(ctx, req, selection, candidateCount, topK, loadSkew, failureInfo, selectErr)
}

func (s *defaultOpenAIAccountScheduler) selectOpenAIWarmPoolFallbackFromCandidates(
	ctx context.Context,
	req OpenAIAccountScheduleRequest,
	accounts []Account,
	warmFailure openAISelectFailureInfo,
) (*AccountSelectionResult, int, int, float64, openAISelectFailureInfo, error) {
	preferredCandidates := openAIWarmPoolNonEligibleFallbackCandidates(accounts)
	if len(preferredCandidates) > 0 {
		selection, candidateCount, topK, loadSkew, failure, selectErr := s.selectByLoadBalanceCandidates(ctx, req, preferredCandidates, true)
		failure = preserveOpenAIWarmPoolFailureInfo(failure, warmFailure)
		if selectErr == nil && selection != nil && selection.Account != nil {
			return selection, candidateCount, topK, loadSkew, failure, nil
		}
		if selectErr != nil && (!errors.Is(selectErr, ErrNoAvailableAccounts) || ctx.Err() != nil) {
			return finishOpenAISelectionWithoutDBFallback(nil, candidateCount, topK, loadSkew, failure, selectErr)
		}
		if len(preferredCandidates) == len(accounts) {
			if selectErr == nil {
				selectErr = ErrNoAvailableAccounts
			}
			return finishOpenAISelectionWithoutDBFallback(nil, candidateCount, topK, loadSkew, failure, selectErr)
		}
	}

	fallbackCandidates := make([]*Account, 0, len(accounts))
	for i := range accounts {
		fallbackCandidates = append(fallbackCandidates, &accounts[i])
	}
	selection, candidateCount, topK, loadSkew, failure, selectErr := s.selectByLoadBalanceCandidates(ctx, req, fallbackCandidates, true)
	failure = preserveOpenAIWarmPoolFailureInfo(failure, warmFailure)
	if selectErr == nil && (selection == nil || selection.Account == nil) {
		selectErr = ErrNoAvailableAccounts
	}
	return finishOpenAISelectionWithoutDBFallback(selection, candidateCount, topK, loadSkew, failure, selectErr)
}

func openAIWarmPoolNonEligibleFallbackCandidates(accounts []Account) []*Account {
	fallback := make([]*Account, 0, len(accounts))
	for i := range accounts {
		account := &accounts[i]
		if isWarmPoolEligibleAccount(account) {
			continue
		}
		fallback = append(fallback, account)
	}
	return fallback
}

func shouldRetryOpenAISelectionWithDBFallback(failureInfo openAISelectFailureInfo, err error) bool {
	if err == nil || !errors.Is(err, ErrNoAvailableAccounts) {
		return false
	}
	switch strings.TrimSpace(failureInfo.Reason) {
	case "", "no_available_accounts", "warm_pool_empty", "all_excluded", "all_candidates_filtered", "unschedulable", OpenAISelectionFailureReasonModelUnsupported, "model_rate_limited", "missing_refresh_token", "transport_incompatible", OpenAISelectionFailureReasonEndpointIncompatible, "all_candidates_became_unschedulable", "required_account_platform_mismatch", "login_backend_only", "web_backend_ineligible", "web_file_upload_exhausted", "backend_image_binding_ineligible", "backend_image_ineligible", "image_capability_mismatch":
		return true
	default:
		return false
	}
}

func preserveOpenAIWarmPoolFailureInfo(current openAISelectFailureInfo, previous openAISelectFailureInfo) openAISelectFailureInfo {
	if previous.WarmPoolTried {
		current.WarmPoolTried = true
		current.WarmPoolCandidateCount = previous.WarmPoolCandidateCount
	}
	return current
}

func finishOpenAISelectionWithoutDBFallback(
	selection *AccountSelectionResult,
	candidateCount int,
	topK int,
	loadSkew float64,
	failureInfo openAISelectFailureInfo,
	selectErr error,
) (*AccountSelectionResult, int, int, float64, openAISelectFailureInfo, error) {
	if selectErr != nil && failureInfo.Reason == "" {
		reason, detail := classifyOpenAIAccountSelectFailure(selectErr)
		failureInfo = openAISelectFailureInfo{
			Reason:                 reason,
			Detail:                 detail,
			WarmPoolTried:          failureInfo.WarmPoolTried,
			WarmPoolCandidateCount: failureInfo.WarmPoolCandidateCount,
		}
	}
	return selection, candidateCount, topK, loadSkew, failureInfo, selectErr
}

func (s *defaultOpenAIAccountScheduler) finishOpenAISelectionWithDBFallback(
	ctx context.Context,
	req OpenAIAccountScheduleRequest,
	selection *AccountSelectionResult,
	candidateCount int,
	topK int,
	loadSkew float64,
	failureInfo openAISelectFailureInfo,
	selectErr error,
) (*AccountSelectionResult, int, int, float64, openAISelectFailureInfo, error) {
	if selectErr != nil && shouldRetryOpenAISelectionWithDBFallback(failureInfo, selectErr) {
		freshSelection, freshCandidateCount, freshTopK, freshLoadSkew, freshFailureInfo, freshErr := s.retrySelectByLoadBalanceWithDBFallback(ctx, req, failureInfo)
		freshFailureInfo = preserveOpenAIWarmPoolFailureInfo(freshFailureInfo, failureInfo)
		if freshErr == nil && freshSelection != nil {
			return freshSelection, freshCandidateCount, freshTopK, freshLoadSkew, freshFailureInfo, nil
		}
		if freshErr != nil {
			selection = nil
			selectErr = freshErr
			candidateCount = freshCandidateCount
			topK = freshTopK
			loadSkew = freshLoadSkew
			failureInfo = freshFailureInfo
		}
	}
	return finishOpenAISelectionWithoutDBFallback(selection, candidateCount, topK, loadSkew, failureInfo, selectErr)
}

func (s *defaultOpenAIAccountScheduler) listOpenAICompatibleDBFallbackCandidates(ctx context.Context, req OpenAIAccountScheduleRequest) ([]Account, error) {
	options := openAIInterfaceAccountListOptions{preserveSchedulerFilterCandidates: true}
	if platform := NormalizeOpenAICompatiblePlatform(req.Platform); platform != PlatformOpenAI {
		return s.service.listSchedulableAccountsFromDBForPlatformWithOptions(ctx, req.GroupID, platform, options)
	}
	capability := accountInterfaceCapabilityFromOpenAIRequest(req)
	capability = AccountInterfaceCapabilityFromContext(ctx, capability)
	accounts, err := s.service.listSchedulableAccountsFromDBForOpenAIInterfaceWithOptions(ctx, req.GroupID, capability, options)
	if err != nil || len(accounts) > 0 {
		return accounts, err
	}
	return s.service.listOpenAILoginScheduleDiagnosticCandidatesFromDB(ctx, req)
}

func (s *defaultOpenAIAccountScheduler) retrySelectByLoadBalanceWithDBFallback(
	ctx context.Context,
	req OpenAIAccountScheduleRequest,
	previousFailure openAISelectFailureInfo,
) (*AccountSelectionResult, int, int, float64, openAISelectFailureInfo, error) {
	freshAccounts, err := s.listOpenAICompatibleDBFallbackCandidates(ctx, req)
	if err != nil {
		wrappedErr := wrapAccountQueryError(ctx, "query accounts from db fallback failed", err)
		wrappedReason, wrappedDetail := classifyOpenAIAccountSelectFailure(wrappedErr)
		failure := openAISelectFailureInfo{
			Reason:                 wrappedReason,
			Detail:                 openAIDBFallbackFailureDetail("db_fallback_query_failed="+wrappedDetail, previousFailure),
			WarmPoolTried:          previousFailure.WarmPoolTried,
			WarmPoolCandidateCount: previousFailure.WarmPoolCandidateCount,
		}
		return nil, 0, 0, 0, failure, wrappedErr
	}
	if len(freshAccounts) == 0 {
		detail := openAISelectionFilterStats{}.summary("")
		finalErr := noAvailableOpenAISelectionError(req.RequestedModel, false, detail)
		finalReason, _ := classifyOpenAIAccountSelectFailure(finalErr)
		failure := openAISelectFailureInfo{
			Reason:                 finalReason,
			Detail:                 openAIDBFallbackFailureDetail(detail, previousFailure),
			WarmPoolTried:          previousFailure.WarmPoolTried,
			WarmPoolCandidateCount: previousFailure.WarmPoolCandidateCount,
		}
		return nil, 0, 0, 0, failure, finalErr
	}
	freshCandidates := make([]*Account, 0, len(freshAccounts))
	for i := range freshAccounts {
		freshCandidates = append(freshCandidates, &freshAccounts[i])
	}
	selection, candidateCount, topK, loadSkew, failureInfo, selectErr := s.selectByLoadBalanceCandidates(ctx, req, freshCandidates, true)
	if selectErr == nil {
		return selection, candidateCount, topK, loadSkew, failureInfo, nil
	}
	if failureInfo.Reason == "" {
		failureInfo.Reason, failureInfo.Detail = classifyOpenAIAccountSelectFailure(selectErr)
	}
	failureInfo.Detail = openAIDBFallbackFailureDetail(failureInfo.Detail, previousFailure)
	return nil, candidateCount, topK, loadSkew, failureInfo, selectErr
}

func openAIDBFallbackFailureDetail(finalDetail string, snapshotFailure openAISelectFailureInfo) string {
	detailParts := make([]string, 0, 4)
	if finalDetail = strings.TrimSpace(finalDetail); finalDetail != "" {
		detailParts = append(detailParts, finalDetail)
	}
	if snapshotFailure.Reason != "" {
		detailParts = append(detailParts, "snapshot_failure_reason="+strings.TrimSpace(snapshotFailure.Reason))
	}
	if snapshotFailure.Detail != "" {
		detailParts = append(detailParts, "snapshot_failure_detail="+strings.TrimSpace(snapshotFailure.Detail))
	}
	detailParts = append(detailParts, "db_fallback_attempted=true")
	return strings.Join(detailParts, " ")
}

// Share the existing candidate gates with the pre-warm quota-tier check. Slot
// availability is deliberately absent: a busy account still has ordinary quota.
func (s *defaultOpenAIAccountScheduler) openAIAccountScheduleCandidateExclusionReason(ctx context.Context, account *Account, req OpenAIAccountScheduleRequest) string {
	if account == nil {
		return "account_nil"
	}
	if _, excluded := req.ExcludedIDs[account.ID]; excluded {
		return "excluded"
	}
	now := time.Now()
	if req.RequireOpenAIWebBackendEnabled || req.RequireOpenAIImagesBackendEnabled ||
		(req.IgnoreRateLimitForBackendImages && isOpenAIBackendImageRouteAccount(account)) ||
		(req.RequiredImageCapability == OpenAIImagesCapabilityBasic && isOpenAIBackendImageRouteAccount(account)) {
		if reason := openAIAccountMediaRouteCompatibilityReason(account, req, now); reason != "" {
			return reason
		}
	}
	if !matchesRequiredOpenAIAccountPlatform(account, req.RequiredAccountPlatform) {
		return "required_account_platform_mismatch"
	}
	if !isOpenAIAccountSchedulableForScheduleRequest(account, req, now) {
		return "not_schedulable"
	}
	if !isOpenAICompatibleAccountPlatformEligible(account, req.Platform) ||
		(account.Platform != PlatformKiro && !account.IsOpenAICompatible()) {
		return "platform_mismatch"
	}
	if !isOpenAIAccountModelRateLimitCompatible(ctx, account, req) {
		return "model_rate_limited"
	}
	if blockReason := s.service.openAIAccountRequestRuntimeBlockReason(account, req.RequestedModel, req.RequireCompact); blockReason != openAIAccountRequestRuntimeBlockNone {
		return string(blockReason)
	}
	// Select resolved the group privacy requirement into req for every candidate pass.
	if req.RequirePrivacySet && !account.IsPrivacySet() {
		return "privacy_not_set"
	}
	if compatible, reason := s.isAccountRequestCompatibleReason(ctx, account, req); !compatible {
		return reason
	}
	if !s.isAccountTransportCompatible(account, req.RequiredTransport) {
		return "transport_incompatible"
	}
	if !s.isAccountEndpointCompatible(account, req.RequiredCapability) {
		return OpenAISelectionFailureReasonEndpointIncompatible
	}
	if s.service.shouldSkipAccountByUpstreamChannelRestriction(ctx, req, account) {
		return "channel_upstream_restricted"
	}
	return ""
}

func (s *defaultOpenAIAccountScheduler) preferOpenAIQuotaCandidates(ctx context.Context, req *OpenAIAccountScheduleRequest, accounts []Account) []Account {
	if NormalizeOpenAICompatiblePlatform(req.Platform) != PlatformOpenAI {
		return accounts
	}
	if !req.quotaOnly {
		pointers := make([]*Account, 0, len(accounts))
		for i := range accounts {
			pointers = append(pointers, &accounts[i])
		}
		ctx = s.service.withIntelligenceCandidates(ctx, *req, pointers, false)
		for _, account := range pointers {
			if openAIAccountNeedsCodexCredits(ctx, account, time.Now()) {
				continue
			}
			if account.IsBasispointsExcelShadow() {
				var err error
				account, err = s.service.resolveOpenAIExcelSchedulingAccount(ctx, account)
				if err != nil || account == nil {
					continue
				}
			}
			if s.openAIAccountScheduleCandidateExclusionReason(ctx, account, *req) == "" &&
				(!req.RequireCompact || openAICompactSupportTier(account) > 0) &&
				(!req.IgnoreRateLimitForBackendImages || req.RequireOpenAIWebBackendEnabled || req.RequiredImageCapability != OpenAIImagesCapabilityBasic || req.RequireOpenAIImagesBackendEnabled || isOpenAIBackendImageAccountEligibleForBinding(account, time.Now())) {
				req.quotaOnly = true
				break
			}
		}
	}
	if !req.quotaOnly {
		return accounts
	}
	filtered := make([]Account, 0, len(accounts))
	for i := range accounts {
		if !openAIAccountNeedsCodexCredits(ctx, &accounts[i], time.Now()) {
			filtered = append(filtered, accounts[i])
		}
	}
	return filtered
}

func (s *defaultOpenAIAccountScheduler) selectByLoadBalanceCandidates(
	ctx context.Context,
	req OpenAIAccountScheduleRequest,
	candidateBase []*Account,
	allowWaitPlan bool,
) (*AccountSelectionResult, int, int, float64, openAISelectFailureInfo, error) {
	ctx = s.service.withIntelligenceCandidates(ctx, req, candidateBase, false)
	budget := openAIImageSizeSelectionBudget(ctx)
	if len(candidateBase) == 0 {
		detail := openAISelectionFilterStats{}.summary("candidate_base=0")
		return nil, 0, 0, 0, openAISelectFailureInfo{Reason: "warm_pool_empty", Detail: detail}, noAvailableOpenAISelectionError(req.RequestedModel, false, detail)
	}
	// Local free-tier soft gate on the Grok scheduling path only (not admin probe).
	quotaFilteredCandidates := make([]*Account, 0, len(candidateBase))
	for _, candidate := range candidateBase {
		if candidate == nil || len(s.filterGrokFreeQuotaAccounts(ctx, []Account{*candidate})) > 0 {
			quotaFilteredCandidates = append(quotaFilteredCandidates, candidate)
		}
	}
	candidateBase = quotaFilteredCandidates
	if len(candidateBase) == 0 {
		return nil, 0, 0, 0, openAISelectFailureInfo{}, noAvailableOpenAISelectionError(req.RequestedModel, false, openAISelectionFilterStats{}.summary("grok_free_quota_soft_gate"))
	}
	// Team+model rate-limit cool: siblings of a 429'd team skip the hot model.
	if req.Platform == PlatformGrok {
		now := time.Now()
		teamFilteredCandidates := make([]*Account, 0, len(candidateBase))
		for _, candidate := range candidateBase {
			if candidate == nil {
				teamFilteredCandidates = append(teamFilteredCandidates, candidate)
				continue
			}
			upstreamModel := canonicalOpenAIAccountSchedulingModel(candidate, req.RequestedModel)
			if !isGrokTeamModelRateLimited(candidate, upstreamModel, now) {
				teamFilteredCandidates = append(teamFilteredCandidates, candidate)
			}
		}
		if len(teamFilteredCandidates) == 0 && len(candidateBase) > 0 {
			return nil, 0, 0, 0, openAISelectFailureInfo{}, noAvailableOpenAISelectionError(req.RequestedModel, false, openAISelectionFilterStats{}.summary("grok_team_model_rate_limit"))
		}
		candidateBase = teamFilteredCandidates

		// Per-account model free-usage soft-block (other models stay eligible).
		modelFilteredCandidates := make([]*Account, 0, len(candidateBase))
		for _, candidate := range candidateBase {
			if candidate == nil {
				modelFilteredCandidates = append(modelFilteredCandidates, candidate)
				continue
			}
			upstreamModel := canonicalOpenAIAccountSchedulingModel(candidate, req.RequestedModel)
			if !isGrokModelQuotaBlocked(candidate.ID, upstreamModel, now) {
				modelFilteredCandidates = append(modelFilteredCandidates, candidate)
			}
		}
		if len(modelFilteredCandidates) == 0 && len(candidateBase) > 0 {
			return nil, 0, 0, 0, openAISelectFailureInfo{}, noAvailableOpenAISelectionError(req.RequestedModel, false, openAISelectionFilterStats{}.summary("grok_model_quota_block"))
		}
		candidateBase = modelFilteredCandidates
	}

	filterStats := openAISelectionFilterStats{pool: len(candidateBase), imageDiagnostics: imageDiagnosticCollector(ctx)}
	if req.ImageRequirements != nil {
		filterStats.imageTask = req.ImageRequirements.Task
	}
	withKiroFlowFilterDetail := func(err error) error {
		if errors.Is(err, ErrKiroAccountQueueTooLong) || errors.Is(err, ErrKiroAccountQueueTimeout) {
			return kiroOpenAIFlowErrorWithDetail(err, filterStats.summary("kiro_flow"))
		}
		return err
	}
	filtered := make([]*Account, 0, len(candidateBase))
	loadReq := make([]AccountWithConcurrency, 0, len(candidateBase))
	for _, account := range candidateBase {
		filterStats.imageAccount = account
		if account != nil && account.IsBasispointsExcelShadow() {
			var excelReason string
			var resourceErr error
			account, excelReason, resourceErr = s.service.resolveOpenAIExcelSchedulingAccountWithReason(ctx, account)
			if resourceErr != nil || account == nil {
				recordOpenAIImageSizeScanError(ctx, resourceErr)
				filterStats.exclude(orExcelResourceReason(excelReason))
				continue
			}
		}
		if reason := s.openAIAccountScheduleCandidateExclusionReason(ctx, account, req); reason != "" {
			filterStats.exclude(reason)
			continue
		}
		filterStats.imageDiagnostics.account(account, "", OpenAIImageRoutePlan{}, filterStats.imageTask)
		filtered = append(filtered, account)
		loadReq = append(loadReq, AccountWithConcurrency{
			ID:             openAIAccountSchedulingID(account),
			MaxConcurrency: account.EffectiveLoadFactor(),
		})
	}
	if len(filtered) > 0 && !req.RequireOpenAIWebBackendEnabled && req.IgnoreRateLimitForBackendImages && req.RequiredImageCapability == OpenAIImagesCapabilityBasic && !req.RequireOpenAIImagesBackendEnabled {
		backendFiltered := make([]*Account, 0, len(filtered))
		backendLoadReq := make([]AccountWithConcurrency, 0, len(filtered))
		now := time.Now()
		for _, account := range filtered {
			if !isOpenAIBackendImageAccountEligibleForBinding(account, now) {
				filterStats.exclude("backend_image_binding_ineligible")
				continue
			}
			backendFiltered = append(backendFiltered, account)
			backendLoadReq = append(backendLoadReq, AccountWithConcurrency{
				ID:             openAIAccountSchedulingID(account),
				MaxConcurrency: account.EffectiveLoadFactor(),
			})
		}
		filtered = backendFiltered
		loadReq = backendLoadReq
	}
	if NormalizeOpenAICompatiblePlatform(req.Platform) == PlatformOpenAI {
		if !req.quotaOnly {
			for _, account := range filtered {
				if !openAIAccountNeedsCodexCredits(ctx, account, time.Now()) && (!req.RequireCompact || openAICompactSupportTier(account) > 0) {
					req.quotaOnly = true
					break
				}
			}
		}
		if req.quotaOnly {
			quotaCandidates := make([]*Account, 0, len(filtered))
			for _, account := range filtered {
				if openAIAccountNeedsCodexCredits(ctx, account, time.Now()) {
					filterStats.exclude("codex_credits_fallback")
					continue
				}
				quotaCandidates = append(quotaCandidates, account)
			}
			filtered = quotaCandidates
		}
	}
	ctx = withOpenAIQuotaOnly(ctx, req.quotaOnly)
	if len(filtered) == 0 {
		detail := filterStats.summary("")
		failureReason := filterStats.failureReason()
		failureInfo := openAISelectFailureInfo{Reason: failureReason, Detail: detail}
		if failureReason == "channel_upstream_restricted" {
			restrictionErr := newChannelModelRestrictionErrorFromContext(ctx, req.GroupID, req.RequestedModel, req.RequestedModel)
			failureInfo.Detail = strings.TrimSpace(restrictionErr.Error() + " (" + detail + ")")
			return nil, 0, 0, 0, failureInfo, restrictionErr
		}
		return nil, 0, 0, 0, failureInfo, noAvailableOpenAISelectionError(req.RequestedModel, false, detail)
	}

	loadReq = buildOpenAIAccountLoadRequest(filtered)
	loadMap := map[int64]*AccountLoadInfo{}
	if s.service.concurrencyService != nil {
		batchLoad, loadErr := s.service.concurrencyService.GetAccountsLoadBatch(ctx, loadReq)
		if loadErr != nil {
			if !allowWaitPlan {
				return nil, 0, 0, 0, openAISelectFailureInfo{}, loadErr
			}
		} else {
			loadMap = batchLoad
		}
	}

	if req.ImageRequirements != nil {
		return s.selectImagePriorityPools(ctx, req, filtered, loadMap, budget, filterStats, allowWaitPlan)
	}
	if openAISubscriptionPriorityMode(req) {
		return s.selectSubscriptionPriorityPools(ctx, req, filtered, loadMap, budget, filterStats, allowWaitPlan)
	}
	if req.SubscriptionPriority {
		subscriptionAccounts, regularAccounts := partitionOpenAIChatGPTSubscriptionAccounts(filtered)
		if len(subscriptionAccounts) > 0 {
			attempt := s.trySelectByLoadBalancePool(ctx, req, subscriptionAccounts, loadMap, budget, allowWaitPlan)
			if attempt.err != nil && (!attempt.noCompactCandidates || len(regularAccounts) <= 0) {
				attemptErr := withKiroFlowFilterDetail(attempt.err)
				return nil, attempt.candidateCount, attempt.topK, attempt.loadSkew, openAISelectFailureInfoFromError(attemptErr), attemptErr
			}
			if attempt.result != nil {
				return attempt.result, attempt.candidateCount, attempt.topK, attempt.loadSkew, openAISelectFailureInfo{}, nil
			}
			if len(regularAccounts) > 0 {
				regularAttempt := s.trySelectByLoadBalancePool(ctx, req, regularAccounts, loadMap, budget, allowWaitPlan)
				if regularAttempt.err != nil && !regularAttempt.noCompactCandidates {
					attemptErr := withKiroFlowFilterDetail(regularAttempt.err)
					return nil, regularAttempt.candidateCount, regularAttempt.topK, regularAttempt.loadSkew, openAISelectFailureInfoFromError(attemptErr), attemptErr
				}
				if regularAttempt.result != nil {
					return regularAttempt.result, regularAttempt.candidateCount, regularAttempt.topK, regularAttempt.loadSkew, openAISelectFailureInfo{}, nil
				}
				var result *AccountSelectionResult
				var failureInfo openAISelectFailureInfo
				candidateCount, topK, loadSkew := regularAttempt.candidateCount, regularAttempt.topK, regularAttempt.loadSkew
				fallbackErr := withKiroFlowFilterDetail(regularAttempt.err)
				if regularAttempt.err == nil {
					result, candidateCount, topK, loadSkew, failureInfo, fallbackErr = s.finishLoadBalanceSelectionFallback(ctx, req, regularAttempt, budget, filterStats, allowWaitPlan)
					if fallbackErr == nil && result != nil {
						return result, candidateCount, topK, loadSkew, openAISelectFailureInfo{}, nil
					}
				} else {
					failureInfo = openAISelectFailureInfoFromError(regularAttempt.err)
				}
				// 常规池既无法获取也无法排队（含仅剩不支持 compact 的候选）时，
				// 回退到订阅池的等待计划：busy-but-waitable 的订阅账号不应因常规池存在
				// 而被丢弃，否则开启订阅优先反而让本可排队成功的请求硬失败。
				subResult, subCandidateCount, subTopK, subLoadSkew, subFailureInfo, subErr := s.finishLoadBalanceSelectionFallback(ctx, req, attempt, budget, filterStats, allowWaitPlan)
				if subErr == nil && subResult != nil {
					return subResult, subCandidateCount, subTopK, subLoadSkew, openAISelectFailureInfo{}, nil
				}
				if fallbackErr == nil && subErr != nil {
					failureInfo = subFailureInfo
					fallbackErr = subErr
				}
				return result, candidateCount, topK, loadSkew, failureInfo, fallbackErr
			}
			result, candidateCount, topK, loadSkew, failureInfo, err := s.finishLoadBalanceSelectionFallback(ctx, req, attempt, budget, filterStats, allowWaitPlan)
			if err != nil {
				return result, candidateCount, topK, loadSkew, failureInfo, err
			}
			return result, candidateCount, topK, loadSkew, openAISelectFailureInfo{}, nil
		}
	}

	attempt := s.trySelectByLoadBalancePool(ctx, req, filtered, loadMap, budget, allowWaitPlan)
	if attempt.err != nil {
		attemptErr := withKiroFlowFilterDetail(attempt.err)
		return nil, attempt.candidateCount, attempt.topK, attempt.loadSkew, openAISelectFailureInfoFromError(attemptErr), attemptErr
	}
	if attempt.result != nil {
		return attempt.result, attempt.candidateCount, attempt.topK, attempt.loadSkew, openAISelectFailureInfo{}, nil
	}
	result, candidateCount, topK, loadSkew, failureInfo, err := s.finishLoadBalanceSelectionFallback(ctx, req, attempt, budget, filterStats, allowWaitPlan)
	if err != nil {
		return result, candidateCount, topK, loadSkew, failureInfo, err
	}
	return result, candidateCount, topK, loadSkew, openAISelectFailureInfo{}, nil
}

func partitionOpenAIChatGPTSubscriptionAccounts(accounts []*Account) ([]*Account, []*Account) {
	subscriptionAccounts := make([]*Account, 0, len(accounts))
	regularAccounts := make([]*Account, 0, len(accounts))
	for _, account := range accounts {
		if account != nil && account.IsOpenAIChatGPTSubscription() {
			subscriptionAccounts = append(subscriptionAccounts, account)
			continue
		}
		regularAccounts = append(regularAccounts, account)
	}
	return subscriptionAccounts, regularAccounts
}

func (s *defaultOpenAIAccountScheduler) trySelectByLoadBalancePool(
	ctx context.Context,
	req OpenAIAccountScheduleRequest,
	filtered []*Account,
	loadMap map[int64]*AccountLoadInfo,
	budget *openAISelectionProbeBudget,
	allowWaitPlan bool,
) openAIAccountLoadSelectionAttempt {
	plan := s.buildOpenAIAccountLoadPlan(ctx, req, filtered, loadMap, allowWaitPlan)
	if !openAISubscriptionPriorityMode(req) && openAICostOverflowExpanded(req, plan) {
		budget.enableLimit()
	}
	attempt := openAIAccountLoadSelectionAttempt{
		selectionOrder: plan.selectionOrder,
		candidateCount: plan.candidateCount,
		topK:           plan.topK,
		loadSkew:       plan.loadSkew,
	}
	if req.RequireCompact && len(plan.candidates) == 0 && len(plan.staleSnapshotCompactRetry) == 0 {
		attempt.noCompactCandidates = true
		attempt.err = ErrNoAvailableCompactAccounts
		return attempt
	}
	if req.RequireCompact && len(attempt.selectionOrder) == 0 && s.service.schedulerSnapshot == nil {
		attempt.noCompactCandidates = true
		attempt.err = ErrNoAvailableCompactAccounts
		return attempt
	}
	if len(attempt.selectionOrder) == 0 {
		attempt.compactBlocked = req.RequireCompact && len(plan.allCandidates) > 0
		return attempt
	}
	if len(plan.candidates) == 0 && len(plan.busyWaitCandidates) > 0 {
		if !openAISubscriptionPriorityMode(req) {
			attempt.selectionOrder = plan.busyWaitCandidates
		}
		attempt.candidateCount = len(plan.busyWaitCandidates)
		return attempt
	}

	result, compactBlocked, acquireErr := s.tryAcquireOpenAISelectionOrderWithBudget(ctx, req, attempt.selectionOrder, budget, allowWaitPlan)
	attempt.compactBlocked = compactBlocked
	if acquireErr != nil {
		attempt.err = acquireErr
		return attempt
	}
	if result != nil {
		attempt.result = result
		return attempt
	}

	if s.service.concurrencyService != nil && !budget.acquireExhausted() {
		loadReq := buildOpenAIAccountLoadRequest(filtered)
		freshLoadMap, loadErr := s.service.concurrencyService.GetAccountsLoadBatchFresh(ctx, loadReq)
		if loadErr != nil {
			if !allowWaitPlan {
				attempt.err = loadErr
				return attempt
			}
		} else {
			freshPlan := s.buildOpenAIAccountLoadPlan(ctx, req, filtered, freshLoadMap, allowWaitPlan)
			if !openAISubscriptionPriorityMode(req) && openAICostOverflowExpanded(req, freshPlan) {
				budget.enableLimit()
			}
			if len(plan.candidates) > 0 && len(freshPlan.candidates) == 0 {
				freshPlan.selectionOrder = nil
			}
			if len(freshPlan.selectionOrder) > 0 {
				freshResult, freshCompactBlocked, freshAcquireErr := s.tryAcquireOpenAISelectionOrderWithBudget(ctx, req, freshPlan.selectionOrder, budget, allowWaitPlan)
				if freshAcquireErr != nil {
					attempt.err = freshAcquireErr
					return attempt
				}
				if freshResult != nil {
					attempt.result = freshResult
					attempt.selectionOrder = freshPlan.selectionOrder
					attempt.candidateCount = freshPlan.candidateCount
					attempt.topK = freshPlan.topK
					attempt.loadSkew = freshPlan.loadSkew
					return attempt
				}
				attempt.compactBlocked = attempt.compactBlocked || freshCompactBlocked
				attempt.selectionOrder = freshPlan.selectionOrder
				attempt.candidateCount = freshPlan.candidateCount
				attempt.topK = freshPlan.topK
				attempt.loadSkew = freshPlan.loadSkew
			}
		}
	}

	return attempt
}

func openAICostOverflowExpanded(req OpenAIAccountScheduleRequest, plan openAIAccountLoadPlan) bool {
	if !plan.includeOverflowFallback || plan.topK <= 0 {
		return false
	}
	if !req.RequireCompact {
		return len(plan.candidates) > plan.topK
	}
	supported, unknown := 0, 0
	for _, candidate := range plan.candidates {
		switch openAICompactSupportTier(candidate.account) {
		case 2:
			supported++
		case 1:
			unknown++
		}
	}
	return supported > plan.topK || unknown > plan.topK
}

// openAIAccountResourceID identifies shared upstream quota and cooldown resources.
func openAIAccountResourceID(account *Account) int64 {
	if account != nil && account.IsBasispointsExcelShadow() {
		return account.ID
	}
	return account.ResourceAccountID()
}

func openAIAccountSchedulingID(account *Account) int64 {
	return account.SchedulingAccountID()
}

func buildOpenAIAccountLoadRequest(accounts []*Account) []AccountWithConcurrency {
	loadReq := make([]AccountWithConcurrency, 0, len(accounts))
	seen := make(map[int64]struct{}, len(accounts))
	for _, account := range accounts {
		if account == nil {
			continue
		}
		resourceID := openAIAccountSchedulingID(account)
		if _, exists := seen[resourceID]; exists {
			continue
		}
		seen[resourceID] = struct{}{}
		loadReq = append(loadReq, AccountWithConcurrency{ID: resourceID, MaxConcurrency: account.EffectiveLoadFactor()})
	}
	return loadReq
}

func (s *defaultOpenAIAccountScheduler) finishLoadBalanceSelectionFallback(
	ctx context.Context,
	req OpenAIAccountScheduleRequest,
	attempt openAIAccountLoadSelectionAttempt,
	budget *openAISelectionProbeBudget,
	filterStats openAISelectionFilterStats,
	allowWaitPlan ...bool,
) (*AccountSelectionResult, int, int, float64, openAISelectFailureInfo, error) {
	waitPlanAllowed := true
	if len(allowWaitPlan) > 0 {
		waitPlanAllowed = allowWaitPlan[0]
	}
	candidateCount := attempt.candidateCount
	topK := attempt.topK
	loadSkew := attempt.loadSkew

	if len(attempt.selectionOrder) == 0 {
		detail := filterStats.summary("selection_order_empty")
		err := noAvailableOpenAISelectionError(req.RequestedModel, attempt.compactBlocked, detail)
		return nil, candidateCount, topK, loadSkew, openAISelectFailureInfo{Reason: filterStats.failureReason(), Detail: detail}, err
	}
	if !waitPlanAllowed {
		detail := filterStats.summary("selection_order_exhausted")
		err := noAvailableOpenAISelectionError(req.RequestedModel, attempt.compactBlocked, detail)
		return nil, candidateCount, topK, loadSkew, openAISelectFailureInfo{Reason: filterStats.failureReason(), Detail: detail}, err
	}

	if waitPlanAllowed {
		if stickyFallback, stickyErr := s.tryFallbackToWeightedSticky(ctx, req); stickyErr != nil {
			return nil, candidateCount, topK, loadSkew, openAISelectFailureInfoFromError(stickyErr), stickyErr
		} else if stickyFallback != nil {
			return stickyFallback, candidateCount, topK, loadSkew, openAISelectFailureInfo{}, nil
		}
	}

	cfg := s.service.schedulingConfig()
	compactBlocked := attempt.compactBlocked
	selectionOrder := append([]openAIAccountCandidateScore(nil), attempt.selectionOrder...)
	if !openAISubscriptionPriorityMode(req) {
		sort.SliceStable(selectionOrder, func(i, j int) bool {
			return isOpenAIAccountBusyWaitCandidateBetter(selectionOrder[i], selectionOrder[j])
		})
	}
	kiroFlowCandidates := make([]*Account, 0)
	var waitSelection *AccountSelectionResult
	newWaitSelection := func(account *Account) (*AccountSelectionResult, error) {
		return s.newSelectionResult(ctx, account, false, nil, &AccountWaitPlan{
			AccountID:      openAIAccountSchedulingID(account),
			MaxConcurrency: account.Concurrency,
			Timeout:        cfg.FallbackWaitTimeout,
			MaxWaiting:     cfg.FallbackMaxWaiting,
		})
	}
	// WaitPlan.MaxConcurrency 使用 Concurrency（非 EffectiveLoadFactor），因为 WaitPlan 控制的是 Redis 实际并发槽位等待。
	passes := 1
	if budget != nil && budget.limited {
		passes = 4
	}
	for pass := 0; pass < passes; pass++ {
		wantAttempted := pass == 1 || pass == 3
		wantKnownFull := pass >= 2
		for _, candidate := range selectionOrder {
			if candidate.account == nil {
				continue
			}
			if budget != nil && budget.limited {
				knownFull := candidate.loadKnown && candidate.account.Concurrency > 0 &&
					candidate.loadInfo.CurrentConcurrency >= candidate.account.Concurrency
				if budget.wasAttempted(openAIAccountSchedulingID(candidate.account)) != wantAttempted || knownFull != wantKnownFull {
					continue
				}
			}
			fresh := s.service.resolveFreshSchedulableOpenAIAccountForSchedule(ctx, candidate.account, req, false)
			if fresh == nil || !matchesRequiredOpenAIAccountPlatform(fresh, req.RequiredAccountPlatform) ||
				!s.isAccountTransportCompatible(fresh, req.RequiredTransport) ||
				!s.isAccountRequestCompatible(ctx, fresh, req) ||
				!s.isAccountEndpointCompatible(fresh, req.RequiredCapability) {
				continue
			}
			if !s.consumeOpenAISelectionDBRecheck(budget) {
				detail := filterStats.summary("selection_order_exhausted")
				err := noAvailableOpenAISelectionError(req.RequestedModel, compactBlocked, detail)
				return nil, candidateCount, topK, loadSkew, openAISelectFailureInfo{Reason: filterStats.failureReason(), Detail: detail}, err
			}
			if _, imageSizeRouted := openAIImageSizeRoutingFromContext(ctx); imageSizeRouted {
				var freshErr error
				fresh, freshErr = s.service.recheckSelectedOpenAIAccountFromDBForScheduleWithError(ctx, fresh, req, false)
				if freshErr != nil && !errors.Is(freshErr, ErrAccountNotFound) {
					return nil, candidateCount, topK, loadSkew, openAISelectFailureInfoFromError(freshErr), freshErr
				}
			} else {
				fresh = s.service.recheckSelectedOpenAIAccountFromDBForSchedule(ctx, fresh, req, false)
			}
			if fresh == nil || (!req.SkipGroupMembershipCheck && !openAIStickyAccountMatchesGroup(fresh, req.GroupID)) ||
				!matchesRequiredOpenAIAccountPlatform(fresh, req.RequiredAccountPlatform) ||
				!s.isAccountTransportCompatible(fresh, req.RequiredTransport) ||
				!s.isAccountRequestCompatible(ctx, fresh, req) ||
				!s.isAccountEndpointCompatible(fresh, req.RequiredCapability) {
				continue
			}
			if req.RequireCompact && openAICompactSupportTier(fresh) == 0 {
				compactBlocked = true
				continue
			}
			if fresh.Platform == PlatformKiro {
				kiroFlowCandidates = append(kiroFlowCandidates, fresh)
				continue
			}
			if openAISubscriptionPriorityMode(req) {
				available, capacityErr := s.subscriptionWaitCapacity(ctx, req, fresh)
				if capacityErr != nil {
					return nil, candidateCount, topK, loadSkew, openAISelectFailureInfo{}, capacityErr
				}
				if !available {
					continue
				}
			}
			if waitPlanAllowed && waitSelection == nil {
				var waitErr error
				waitSelection, waitErr = newWaitSelection(fresh)
				if waitErr != nil {
					return nil, candidateCount, topK, loadSkew, openAISelectFailureInfo{}, waitErr
				}
			}
		}
	}

	if waitSelection != nil {
		return waitSelection, candidateCount, topK, loadSkew, openAISelectFailureInfo{}, nil
	}

	kiroSelection, _, kiroErr := s.acquireConfirmedKiroOpenAIAccountFlow(
		ctx,
		req,
		kiroFlowCandidates,
		filterStats.summary("kiro_flow_fallback"),
	)
	if kiroErr != nil {
		return nil, candidateCount, topK, loadSkew, openAISelectFailureInfoFromError(kiroErr), kiroErr
	}
	if kiroSelection != nil && kiroSelection.Account != nil {
		if req.SessionHash != "" && !req.PreserveStickyBinding {
			_ = s.service.bindOpenAIStickySessionDuringSelection(ctx, req.GroupID, req.SessionHash, kiroSelection.Account.ID)
		}
		return kiroSelection, candidateCount, topK, loadSkew, openAISelectFailureInfo{}, nil
	}
	detail := filterStats.summary("selection_order_exhausted")
	err := noAvailableOpenAISelectionError(req.RequestedModel, compactBlocked, detail)
	failureInfo := openAISelectFailureInfo{Reason: filterStats.failureReason(), Detail: detail}
	if compactBlocked {
		failureInfo = openAISelectFailureInfoFromError(err)
		failureInfo.Detail = detail
	}
	return nil, candidateCount, topK, loadSkew, failureInfo, err
}

func isOpenAIAccountModelRateLimitCompatible(ctx context.Context, account *Account, req OpenAIAccountScheduleRequest) bool {
	if account == nil {
		return false
	}
	for _, key := range account.modelRateLimitKeysForRequest(ctx, req.RequestedModel) {
		if account.isModelRouterBlockCooldown(key) && account.isRateLimitActiveForKey(key) {
			return false
		}
	}
	if req.IgnoreRateLimitForBackendImages && isOpenAIBackendImageRouteAccount(account) {
		// Backend image 路径跳过其他模型级限流检查。
		// 账号级限流（免费生图次数耗尽）通过 UpdateAccountInCache 即时同步到缓存，
		// 由 IsSchedulable() 在 listSchedulableAccounts 阶段过滤。
		return true
	}
	return account.GetRateLimitRemainingTimeWithContext(ctx, req.RequestedModel) <= 0
}

func (s *defaultOpenAIAccountScheduler) isAccountTransportCompatible(account *Account, requiredTransport OpenAIUpstreamTransport) bool {
	if requiredTransport == OpenAIUpstreamTransportAny || requiredTransport == OpenAIUpstreamTransportHTTPSSE {
		return true
	}
	if s == nil || s.service == nil {
		return false
	}
	return s.service.isOpenAIAccountTransportCompatible(account, requiredTransport)
}

func (s *defaultOpenAIAccountScheduler) lookupShadowParentAccount(ctx context.Context, id int64) *Account {
	if s == nil || s.service == nil {
		return nil
	}
	if s.service.schedulerSnapshot != nil {
		if account, err := s.service.schedulerSnapshot.GetAccount(ctx, id); err == nil && account != nil {
			return account
		}
	}
	if s.service.accountRepo == nil {
		return nil
	}
	account, _ := s.service.accountRepo.GetByID(ctx, id)
	return account
}

func isOpenAIAccountSchedulableForScheduleRequest(account *Account, req OpenAIAccountScheduleRequest, now time.Time) bool {
	if account == nil {
		return false
	}
	if req.RequireOpenAIWebBackendEnabled {
		return isOpenAIWebBackendAccountEligible(account, now) &&
			(!req.RequireOpenAIWebFileUploadAvailable || !account.IsChatGPTFreeFeatureExhausted("file_upload", now))
	}
	if req.RequireOpenAIImagesBackendEnabled ||
		(req.IgnoreRateLimitForBackendImages && isOpenAIBackendImageRouteAccount(account)) {
		return isOpenAIBackendImageAccountEligibleForBinding(account, now)
	}
	if req.RequiredImageCapability == OpenAIImagesCapabilityBasic && isOpenAIBackendImageRouteAccount(account) {
		return isOpenAIBackendImageAccountEligible(account, now)
	}
	return account.IsSchedulableAt(now)
}

func isOpenAIFireFlyRequiredAccountPlatform(required string) bool {
	parts := strings.SplitN(strings.TrimSpace(required), ":", 2)
	return len(parts) == 2 && strings.TrimSpace(parts[0]) == PlatformOpenAI && strings.TrimSpace(parts[1]) == AccountTypeFireFly
}

func matchesRequiredOpenAIAccountPlatform(account *Account, required string) bool {
	if account == nil {
		return false
	}
	required = strings.TrimSpace(required)
	if required == "" {
		return true
	}
	parts := strings.SplitN(required, ":", 2)
	if requiredPlatform := strings.TrimSpace(parts[0]); requiredPlatform != "" && account.Platform != requiredPlatform {
		return false
	}
	return len(parts) == 1 || strings.TrimSpace(parts[1]) == "" || account.Type == strings.TrimSpace(parts[1])
}

func isOpenAIAccountEligibleForScheduleRequest(account *Account, req OpenAIAccountScheduleRequest, requireCompact bool) bool {
	if account == nil || !matchesRequiredOpenAIAccountPlatform(account, req.RequiredAccountPlatform) ||
		!isOpenAICompatibleAccountPlatformEligible(account, req.Platform) {
		return false
	}
	capability := accountInterfaceCapabilityFromOpenAIRequest(req)
	if requireCompact {
		capability = AccountInterfaceCapabilityOpenAICompact
	}
	if !openAICompatibleAccountCanServeEndpoint(account, req.Platform, capability) {
		return false
	}
	now := time.Now()
	if !isOpenAIAccountSchedulableForScheduleRequest(account, req, now) {
		return false
	}
	if !isOpenAILoginScheduleCompatible(account, req, now) {
		return false
	}
	if requireCompact && openAICompactSupportTier(account) == 0 {
		return false
	}
	return true
}

func (s *defaultOpenAIAccountScheduler) isAccountRequestCompatible(ctx context.Context, account *Account, req OpenAIAccountScheduleRequest) bool {
	compatible, _ := s.isAccountRequestCompatibleReason(ctx, account, req)
	return compatible
}

func openAIQuotaAutoPauseExclusionReason(decision openAIQuotaAutoPauseDecision) string {
	reason := "quota_auto_pause"
	if window := strings.TrimSpace(decision.window); window != "" {
		reason += "_" + window
	}
	return reason
}

func openAIAccountMediaRouteCompatibilityReason(account *Account, req OpenAIAccountScheduleRequest, now time.Time) string {
	if account == nil {
		return "account_nil"
	}
	if !isOpenAILoginScheduleCompatible(account, req, now) {
		return "login_backend_only"
	}
	if req.RequireOpenAIWebBackendEnabled {
		if !isOpenAIWebBackendAccountEligible(account, now) {
			return "web_backend_ineligible"
		}
		if req.RequireOpenAIWebFileUploadAvailable && account.IsChatGPTFreeFeatureExhausted("file_upload", now) {
			return "web_file_upload_exhausted"
		}
	}
	if !req.RequireOpenAIWebBackendEnabled &&
		(req.RequireOpenAIImagesBackendEnabled || (req.IgnoreRateLimitForBackendImages && isOpenAIBackendImageRouteAccount(account))) &&
		!isOpenAIBackendImageAccountEligibleForBinding(account, now) {
		return "backend_image_binding_ineligible"
	}
	if req.RequiredImageCapability == OpenAIImagesCapabilityBasic && isOpenAIBackendImageRouteAccount(account) &&
		!isOpenAIBackendImageAccountEligible(account, now) {
		return "backend_image_ineligible"
	}
	return ""
}

// isAccountRequestCompatibleReason reports whether the account can serve the
// request, and when it cannot, names the veto point. The reason feeds
// openAISelectionFilterStats so that "no available accounts" errors state why
// each candidate was dropped instead of failing silently (#4599).
func (s *defaultOpenAIAccountScheduler) isAccountRequestCompatibleReason(ctx context.Context, account *Account, req OpenAIAccountScheduleRequest) (bool, string) {
	if account == nil {
		return false, "account_nil"
	}
	if source, ok := CompositeRouteSourceFromContext(ctx); ok && source == CompositeRouteSourceAccount {
		if publicModel, modelOK := RequestedPublicModelFromContext(ctx); modelOK && !explicitModelMappingClaims(*account, publicModel) {
			return false, "account_model_not_owned"
		}
	}
	if req.RequirePrivacySet && !account.IsPrivacySet() {
		return false, "privacy_not_set"
	}
	if !matchesRequiredOpenAIAccountPlatform(account, req.RequiredAccountPlatform) {
		return false, "required_account_platform_mismatch"
	}
	if s != nil && s.service != nil {
		if blockReason := s.service.openAIAccountRequestRuntimeBlockReasonWithContext(ctx, account, req.RequestedModel, req.RequireCompact); blockReason != openAIAccountRequestRuntimeBlockNone {
			return false, string(blockReason)
		}
	}
	if s != nil && s.service != nil && s.service.isOpenAIProxyStreamQuarantined(ctx, account) {
		return false, "proxy_stream_quarantined"
	}
	// Quota auto-pause must be evaluated during the initial filter too. Without it the
	// TopK candidate pool can be filled with paused accounts and the later fresh/DB
	// rechecks won't reach healthy accounts that fell outside TopK — manifesting as
	// "no available accounts" even though healthy ones exist.
	if account.IsOpenAI() {
		if paused, decision := shouldAutoPauseOpenAIAccountByQuota(ctx, account); paused {
			if decision.reason != "" {
				return false, decision.reason
			}
			return false, openAIQuotaAutoPauseExclusionReason(decision)
		}
	}
	if account.IsGrok() {
		if paused, decision := shouldAutoPauseGrokAccountByQuota(account); paused {
			return false, openAIQuotaAutoPauseExclusionReason(decision)
		}
	}
	if !isOpenAILoginScheduleCompatible(account, req, time.Now()) {
		return false, "login_backend_only"
	}
	if !isOpenAIResponsesUpstreamRefreshTokenEligible(account, req) {
		return false, "missing_refresh_token"
	}
	// 母账号健康联动：影子账号的凭据来自母账号，母账号不可调度时影子也不应被选中。
	// Parent-health gate: shadow borrows the parent's credentials; an unschedulable
	// parent must block the shadow across all scheduler paths.
	if !parentHealthyForShadow(account, func(id int64) *Account {
		return s.lookupShadowParentAccount(ctx, id)
	}) {
		return false, "shadow_parent_unhealthy"
	}
	if reason := openAIAccountMediaRouteCompatibilityReason(account, req, time.Now()); reason != "" {
		return false, reason
	}
	var settingService *SettingService
	if s != nil && s.service != nil {
		settingService = s.service.settingService
	}
	backendSVGText := req.ImageRequirements != nil && IsOpenAIWebBackendSVGTask(req.ImageRequirements.Task) &&
		isOpenAIBackendImageRouteAccount(account) && !req.RequireCompact
	if backendSVGText {
		mapping := account.GetModelMapping()
		backendSVGText = len(mapping) == 0 || mappingSupportsRequestedModel(mapping, req.RequestedModel)
	}
	if !backendSVGText && ((account.Platform != PlatformKiro && req.RequestedModel != "" && !supportsOpenAIRequestModel(account, openAIForcedImageToolSchedulingModel(ctx, account, req.RequestedModel), req.RequireCompact)) ||
		!isOpenAIAccountPersistentModelCompatible(ctx, account, req.RequestedModel, req.RequireCompact, settingService)) {
		return false, "model_not_supported"
	}
	if req.GroupID != nil && s != nil && s.service != nil &&
		s.service.needsUpstreamChannelRestrictionCheck(ctx, req.GroupID) &&
		s.service.isUpstreamModelRestrictedByChannel(ctx, *req.GroupID, account, req.RequestedModel, req.RequireCompact) {
		return false, "channel_upstream_restricted"
	}
	if vetoed, reason := openAIImageSizeVetoReason(ctx, account); vetoed {
		return false, reason
	}
	if req.ImageRequirements != nil {
		var routes []OpenAIImageRouteDiagnostic
		plan, reason := evaluateOpenAIImageAccount(req.ImageRequirements, account, func(route OpenAIImageRouteDiagnostic) {
			if len(routes) < 3 {
				routes = append(routes, route)
			}
		})
		imageDiagnosticCollector(ctx).evaluated(account, plan, routes)
		return reason == "", reason
	}
	if req.RequireExcelImages && !account.IsBasispointsExcelShadow() {
		return false, OpenAISelectionFailureReasonEndpointIncompatible
	}
	if req.RequireResponsesImagesFallback && !account.SupportsOpenAIResponsesImagesFallback(req.RequiredAPIKeyImagesEndpointCapability) {
		return false, OpenAISelectionFailureReasonEndpointIncompatible
	}
	if account.IsOpenAIApiKey() && req.RequiredAPIKeyImagesEndpointCapability != OpenAIEndpointCapabilityAny &&
		!account.SupportsOpenAIEndpointCapability(req.RequiredAPIKeyImagesEndpointCapability) {
		return false, OpenAISelectionFailureReasonEndpointIncompatible
	}
	if !accountSupportsOpenAICompatibleEndpointCapability(account, req.RequiredCapability) {
		return false, OpenAISelectionFailureReasonEndpointIncompatible
	}
	if !excelImageAdmissionCompatible(ctx, account) {
		return false, OpenAISelectionFailureReasonImageCapabilityMismatch
	}
	if !account.SupportsOpenAIImageCapability(req.RequiredImageCapability) {
		return false, "image_capability_mismatch"
	}

	// 分组利润控制：不合格账号在候选过滤与抢槽后终检阶段即被排除，
	// 排序/评分/粘性/熔断只在合格账号之间工作；named reason 进入 filter stats。
	if vetoed, reason := openAIProfitControlVetoReason(ctx, account); vetoed {
		return false, reason
	}
	return true, ""
}

func isOpenAIRequestedModelCompatibleWithAccount(account *Account, requestedModel string) bool {
	if account == nil || strings.TrimSpace(requestedModel) == "" {
		return true
	}
	if !IsKnownClaudeRequestedModel(requestedModel) {
		return true
	}
	if account.Platform != PlatformOpenAI {
		return true
	}
	mapping := account.GetModelMapping()
	// This gate checks explicit mapping ownership; callers check retirement
	// against the actual request's ordinary or compact upstream target.
	return len(mapping) > 0 && account.isModelMappingSupported(requestedModel)
}

func isKiroAccountModelCompatible(ctx context.Context, account *Account, requestedModel string, settingService *SettingService) bool {
	if account == nil || account.Platform != PlatformKiro || strings.TrimSpace(requestedModel) == "" {
		return true
	}
	_, supported := settingService.KiroResolveSupportedModel(ctx, account, requestedModel)
	return supported
}

func IsKnownClaudeRequestedModel(model string) bool {
	model = strings.ToLower(strings.TrimSpace(model))
	if model == "" {
		return false
	}
	model = strings.ReplaceAll(model, "_", "-")
	if idx := strings.LastIndexAny(model, "/:"); idx >= 0 && idx < len(model)-1 {
		model = model[idx+1:]
	}
	return strings.HasPrefix(model, "claude-") || strings.Contains(model, ".claude-")
}

func isOpenAIResponsesUpstreamRefreshTokenEligible(account *Account, req OpenAIAccountScheduleRequest) bool {
	if account == nil || !account.IsOpenAIBackendImageLogin() || IsOpenAIChatGPTCodexAccount(account) {
		return true
	}
	return !isOpenAIResponsesUpstreamScheduleForAccount(account, req)
}

func isOpenAIResponsesUpstreamScheduleForAccount(account *Account, req OpenAIAccountScheduleRequest) bool {
	if account == nil || !account.IsOpenAIOAuth() {
		return false
	}
	if req.RequireOpenAIImagesBackendEnabled {
		return false
	}
	if req.RequireOpenAIWebBackendEnabled {
		return false
	}
	if req.IgnoreRateLimitForBackendImages && isOpenAIBackendImageRouteAccount(account) {
		return false
	}
	if normalizeOpenAIEndpointCapability(req.RequiredCapability) != OpenAIEndpointCapabilityAny {
		return true
	}
	if req.RequireCompact {
		return true
	}
	if req.RequiredImageCapability != "" {
		return account.ResolveOpenAIImagesOAuthRoute() == OpenAIImagesOAuthRouteResponses
	}
	return true
}

func (s *defaultOpenAIAccountScheduler) isAccountEndpointCompatible(account *Account, requiredCapability OpenAIEndpointCapability) bool {
	return accountSupportsOpenAICompatibleEndpointCapability(account, requiredCapability)
}

func (s *defaultOpenAIAccountScheduler) ReportResult(accountID int64, success bool, firstTokenMs *int) {
	if s == nil || s.stats == nil {
		return
	}
	s.stats.report(accountID, success, firstTokenMs)
}

func (s *defaultOpenAIAccountScheduler) ReportSwitch() {
	if s == nil {
		return
	}
	s.metrics.recordSwitch()
}

func (s *defaultOpenAIAccountScheduler) SnapshotMetrics() OpenAIAccountSchedulerMetricsSnapshot {
	if s == nil {
		return OpenAIAccountSchedulerMetricsSnapshot{}
	}

	selectTotal := s.metrics.selectTotal.Load()
	prevHit := s.metrics.stickyPreviousHitTotal.Load()
	sessionHit := s.metrics.stickySessionHitTotal.Load()
	stickyHit := s.metrics.stickyHitTotal.Load()
	switchTotal := s.metrics.accountSwitchTotal.Load()
	latencyTotal := s.metrics.latencyMsTotal.Load()
	loadSkewTotal := s.metrics.loadSkewMilliTotal.Load()

	snapshot := OpenAIAccountSchedulerMetricsSnapshot{
		SelectTotal:              selectTotal,
		StickyPreviousHitTotal:   prevHit,
		StickySessionHitTotal:    sessionHit,
		LoadBalanceSelectTotal:   s.metrics.loadBalanceSelectTotal.Load(),
		AccountSwitchTotal:       switchTotal,
		SchedulerLatencyMsTotal:  latencyTotal,
		RuntimeStatsAccountCount: s.stats.size(),
	}
	if selectTotal > 0 {
		snapshot.SchedulerLatencyMsAvg = float64(latencyTotal) / float64(selectTotal)
		snapshot.StickyHitRatio = float64(stickyHit) / float64(selectTotal)
		snapshot.AccountSwitchRate = float64(switchTotal) / float64(selectTotal)
		snapshot.LoadSkewAvg = float64(loadSkewTotal) / 1000 / float64(selectTotal)
	}
	return snapshot
}

func (s *OpenAIGatewayService) openAIAdvancedSchedulerSettingRepo() SettingRepository {
	if s == nil || s.rateLimitService == nil || s.rateLimitService.settingService == nil {
		return nil
	}
	return s.rateLimitService.settingService.settingRepo
}

func (s *OpenAIGatewayService) openAIAdvancedSchedulerRuntimeSettings(ctx context.Context) openAIAdvancedSchedulerRuntimeSettings {
	if cached, ok := openAIAdvancedSchedulerSettingCache.Load().(*cachedOpenAIAdvancedSchedulerSetting); ok && cached != nil {
		if time.Now().UnixNano() < cached.expiresAt {
			return openAIAdvancedSchedulerRuntimeSettings{
				lowUpstreamRatePriorityEnabled: cached.lowUpstreamRatePriorityEnabled,
				oauthSchedulingRateMultiplier:  cached.oauthSchedulingRateMultiplier,
				enabled:                        cached.enabled,
				stickyWeightedEnabled:          cached.stickyWeightedEnabled,
				subscriptionPriorityEnabled:    cached.subscriptionPriorityEnabled,
				lbTopKOverride:                 cached.lbTopKOverride,
				weightOverrides:                cloneOpenAIAdvancedSchedulerWeightOverrides(cached.weightOverrides),
			}
		}
	}

	result, _, _ := openAIAdvancedSchedulerSettingSF.Do(openAIAdvancedSchedulerSettingKey, func() (any, error) {
		if cached, ok := openAIAdvancedSchedulerSettingCache.Load().(*cachedOpenAIAdvancedSchedulerSetting); ok && cached != nil {
			if time.Now().UnixNano() < cached.expiresAt {
				return openAIAdvancedSchedulerRuntimeSettings{
					lowUpstreamRatePriorityEnabled: cached.lowUpstreamRatePriorityEnabled,
					oauthSchedulingRateMultiplier:  cached.oauthSchedulingRateMultiplier,
					enabled:                        cached.enabled,
					stickyWeightedEnabled:          cached.stickyWeightedEnabled,
					subscriptionPriorityEnabled:    cached.subscriptionPriorityEnabled,
					lbTopKOverride:                 cached.lbTopKOverride,
					weightOverrides:                cloneOpenAIAdvancedSchedulerWeightOverrides(cached.weightOverrides),
				}, nil
			}
		}

		lowUpstreamRatePriorityEnabled := false
		oauthSchedulingRateMultiplier := defaultOpenAIOAuthSchedulingRateMultiplier
		enabled := false
		stickyWeightedEnabled := false
		subscriptionPriorityEnabled := false
		lbTopKOverride := 0
		weightOverrides := map[string]float64{}
		if repo := s.openAIAdvancedSchedulerSettingRepo(); repo != nil {
			dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), openAIAdvancedSchedulerSettingDBTimeout)
			defer cancel()

			if values, err := repo.GetMultiple(dbCtx, openAIAdvancedSchedulerRuntimeSettingKeys()); err == nil {
				lowUpstreamRatePriorityEnabled = strings.EqualFold(strings.TrimSpace(values[SettingKeyOpenAILowUpstreamRatePriorityEnabled]), "true")
				if parsedMultiplier := parseOpenAIOAuthSchedulingRateMultiplier(values); parsedMultiplier != nil {
					oauthSchedulingRateMultiplier = *parsedMultiplier
				}
				enabled = strings.EqualFold(strings.TrimSpace(values[openAIAdvancedSchedulerSettingKey]), "true")
				stickyWeightedEnabled = strings.EqualFold(strings.TrimSpace(values[SettingKeyOpenAIAdvancedSchedulerStickyWeightedEnabled]), "true")
				subscriptionPriorityEnabled = strings.EqualFold(strings.TrimSpace(values[SettingKeyOpenAIAdvancedSchedulerSubscriptionPriorityEnabled]), "true")
				lbTopKOverride = parsePositiveIntOverride(values[SettingKeyOpenAIAdvancedSchedulerLBTopK])
				weightOverrides = parseOpenAIAdvancedSchedulerWeightOverrides(values)
			} else {
				// 批量读取失败时逐键降级，覆盖全部键（含 TopK/权重），避免只加载布尔开关
				// 而静默丢弃管理员配置的覆盖值；降级状态会被缓存一个 TTL，必须留痕。
				slog.Warn("openai_advanced_scheduler_settings_batch_load_failed", "error", err)
				fallbackValues := make(map[string]string)
				for _, key := range openAIAdvancedSchedulerRuntimeSettingKeys() {
					if value, valueErr := repo.GetValue(dbCtx, key); valueErr == nil {
						fallbackValues[key] = value
					}
				}
				lowUpstreamRatePriorityEnabled = strings.EqualFold(strings.TrimSpace(fallbackValues[SettingKeyOpenAILowUpstreamRatePriorityEnabled]), "true")
				if parsedMultiplier := parseOpenAIOAuthSchedulingRateMultiplier(fallbackValues); parsedMultiplier != nil {
					oauthSchedulingRateMultiplier = *parsedMultiplier
				}
				enabled = strings.EqualFold(strings.TrimSpace(fallbackValues[openAIAdvancedSchedulerSettingKey]), "true")
				stickyWeightedEnabled = strings.EqualFold(strings.TrimSpace(fallbackValues[SettingKeyOpenAIAdvancedSchedulerStickyWeightedEnabled]), "true")
				subscriptionPriorityEnabled = strings.EqualFold(strings.TrimSpace(fallbackValues[SettingKeyOpenAIAdvancedSchedulerSubscriptionPriorityEnabled]), "true")
				lbTopKOverride = parsePositiveIntOverride(fallbackValues[SettingKeyOpenAIAdvancedSchedulerLBTopK])
				weightOverrides = parseOpenAIAdvancedSchedulerWeightOverrides(fallbackValues)
			}
		}

		openAIAdvancedSchedulerSettingCache.Store(&cachedOpenAIAdvancedSchedulerSetting{
			lowUpstreamRatePriorityEnabled: lowUpstreamRatePriorityEnabled,
			oauthSchedulingRateMultiplier:  oauthSchedulingRateMultiplier,
			enabled:                        enabled,
			stickyWeightedEnabled:          stickyWeightedEnabled,
			subscriptionPriorityEnabled:    subscriptionPriorityEnabled,
			lbTopKOverride:                 lbTopKOverride,
			weightOverrides:                cloneOpenAIAdvancedSchedulerWeightOverrides(weightOverrides),
			expiresAt:                      time.Now().Add(openAIAdvancedSchedulerSettingCacheTTL).UnixNano(),
		})
		return openAIAdvancedSchedulerRuntimeSettings{
			lowUpstreamRatePriorityEnabled: lowUpstreamRatePriorityEnabled,
			oauthSchedulingRateMultiplier:  oauthSchedulingRateMultiplier,
			enabled:                        enabled,
			stickyWeightedEnabled:          stickyWeightedEnabled,
			subscriptionPriorityEnabled:    subscriptionPriorityEnabled,
			lbTopKOverride:                 lbTopKOverride,
			weightOverrides:                weightOverrides,
		}, nil
	})

	settings, _ := result.(openAIAdvancedSchedulerRuntimeSettings)
	return settings
}

func (s *OpenAIGatewayService) isOpenAIAdvancedSchedulerEnabled(ctx context.Context) bool {
	return s.openAIAdvancedSchedulerRuntimeSettings(ctx).enabled
}

func (s *OpenAIGatewayService) isOpenAILowUpstreamRatePriorityEnabled(ctx context.Context) bool {
	settings := s.openAIAdvancedSchedulerRuntimeSettings(ctx)
	return !settings.enabled && settings.lowUpstreamRatePriorityEnabled
}

func (s *OpenAIGatewayService) openAIOAuthSchedulingRateMultiplier(ctx context.Context) float64 {
	return s.openAIAdvancedSchedulerRuntimeSettings(ctx).oauthSchedulingRateMultiplier
}

func (s *OpenAIGatewayService) isOpenAIAdvancedSchedulerStickyWeightedEnabled(ctx context.Context) bool {
	settings := s.openAIAdvancedSchedulerRuntimeSettings(ctx)
	return settings.enabled && settings.stickyWeightedEnabled
}

func (s *OpenAIGatewayService) isOpenAIAdvancedSchedulerSubscriptionPriorityEnabled(ctx context.Context) bool {
	settings := s.openAIAdvancedSchedulerRuntimeSettings(ctx)
	return settings.enabled && settings.subscriptionPriorityEnabled
}

func openAIAdvancedSchedulerRuntimeSettingKeys() []string {
	keys := []string{
		SettingKeyOpenAILowUpstreamRatePriorityEnabled,
		SettingKeyOpenAIOAuthSchedulingRateMultiplier,
		openAIAdvancedSchedulerSettingKey,
		SettingKeyOpenAIAdvancedSchedulerStickyWeightedEnabled,
		SettingKeyOpenAIAdvancedSchedulerSubscriptionPriorityEnabled,
		SettingKeyOpenAIAdvancedSchedulerLBTopK,
	}
	for _, spec := range openAIAdvancedSchedulerWeightOverrideSpecs() {
		keys = append(keys, spec.key)
	}
	return keys
}

type openAIAdvancedSchedulerWeightOverrideSpec struct {
	key  string
	name string
}

func openAIAdvancedSchedulerWeightOverrideSpecs() []openAIAdvancedSchedulerWeightOverrideSpec {
	return []openAIAdvancedSchedulerWeightOverrideSpec{
		{key: SettingKeyOpenAIAdvancedSchedulerWeightPriority, name: "priority"},
		{key: SettingKeyOpenAIAdvancedSchedulerWeightLoad, name: "load"},
		{key: SettingKeyOpenAIAdvancedSchedulerWeightQueue, name: "queue"},
		{key: SettingKeyOpenAIAdvancedSchedulerWeightErrorRate, name: "error_rate"},
		{key: SettingKeyOpenAIAdvancedSchedulerWeightTTFT, name: "ttft"},
		{key: SettingKeyOpenAIAdvancedSchedulerWeightReset, name: "reset"},
		{key: SettingKeyOpenAIAdvancedSchedulerWeightQuotaHeadroom, name: "quota_headroom"},
		{key: SettingKeyOpenAIAdvancedSchedulerWeightUpstreamCost, name: "upstream_cost"},
		{key: SettingKeyOpenAIAdvancedSchedulerWeightPreviousResponse, name: "previous_response"},
		{key: SettingKeyOpenAIAdvancedSchedulerWeightSessionSticky, name: "session_sticky"},
	}
}

func parsePositiveIntOverride(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return 0
	}
	return value
}

func parseOpenAIAdvancedSchedulerWeightOverrides(values map[string]string) map[string]float64 {
	overrides := map[string]float64{}
	for _, spec := range openAIAdvancedSchedulerWeightOverrideSpecs() {
		raw := strings.TrimSpace(values[spec.key])
		if raw == "" {
			continue
		}
		value, err := strconv.ParseFloat(raw, 64)
		if err != nil || value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
			continue
		}
		overrides[spec.name] = value
	}
	return overrides
}

func cloneOpenAIAdvancedSchedulerWeightOverrides(in map[string]float64) map[string]float64 {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]float64, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

func (s *OpenAIGatewayService) getOpenAIAccountScheduler(ctx context.Context) OpenAIAccountScheduler {
	if s == nil {
		return nil
	}
	if !s.isOpenAIAdvancedSchedulerEnabled(ctx) {
		return nil
	}
	s.openaiSchedulerOnce.Do(func() {
		if s.openaiAccountStats == nil {
			s.openaiAccountStats = newOpenAIAccountRuntimeStats()
		}
		if s.openaiScheduler == nil {
			s.openaiScheduler = newDefaultOpenAIAccountScheduler(s, s.openaiAccountStats)
		}
	})
	return s.openaiScheduler
}

func resetOpenAIAdvancedSchedulerSettingCacheForTest() {
	openAIAdvancedSchedulerSettingCache = atomic.Value{}
	openAIAdvancedSchedulerSettingSF = singleflight.Group{}
}

func (s *OpenAIGatewayService) SelectAccountWithScheduler(
	ctx context.Context,
	groupID *int64,
	previousResponseID string,
	sessionHash string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requiredTransport OpenAIUpstreamTransport,
	requireCompact bool,
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	return s.selectAccountWithScheduler(ctx, groupID, previousResponseID, sessionHash, requestedModel, excludedIDs, requiredTransport, OpenAIEndpointCapabilityAny, "", "", requireCompact, PlatformOpenAI, false, true)
}

// SelectAccountWithSchedulerForCapability 按能力要求调度账号。
// previousResponseCanMove 表示首包 input 可自行重建工具续链，previous_response_id 允许跨账号迁移
// （粘性加权模式下改为加权偏好而非硬粘连）。
func (s *OpenAIGatewayService) SelectAccountWithSchedulerForCapability(
	ctx context.Context,
	groupID *int64,
	previousResponseID string,
	sessionHash string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requiredTransport OpenAIUpstreamTransport,
	requiredCapability OpenAIEndpointCapability,
	requireCompact bool,
	previousResponseCanMove bool,
	useUpstreamTokenCost bool,
	platforms ...string,
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	platform := PlatformOpenAI
	if len(platforms) > 0 && strings.TrimSpace(platforms[0]) != "" {
		platform = platforms[0]
	}
	return s.selectAccountWithScheduler(ctx, groupID, previousResponseID, sessionHash, requestedModel, excludedIDs, requiredTransport, requiredCapability, "", "", requireCompact, platform, previousResponseCanMove, useUpstreamTokenCost)
}

func (s *OpenAIGatewayService) SelectAccountWithSchedulerForEndpoint(
	ctx context.Context,
	groupID *int64,
	previousResponseID string,
	sessionHash string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requiredTransport OpenAIUpstreamTransport,
	requiredCapability OpenAIEndpointCapability,
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	return s.SelectAccountWithSchedulerForEndpointAndImages(ctx, groupID, previousResponseID, sessionHash, requestedModel, excludedIDs, requiredTransport, requiredCapability, "")
}

func (s *OpenAIGatewayService) SelectAccountWithSchedulerForEndpointOnPlatform(
	ctx context.Context,
	groupID *int64,
	previousResponseID string,
	sessionHash string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requiredTransport OpenAIUpstreamTransport,
	requiredCapability OpenAIEndpointCapability,
	requiredAccountPlatform string,
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	requireCompact := normalizeOpenAIEndpointCapability(requiredCapability) == OpenAIEndpointCapabilityResponsesCompact
	platform := NormalizeOpenAICompatiblePlatform(requiredAccountPlatform)
	return s.selectAccountWithScheduler(ctx, groupID, previousResponseID, sessionHash, requestedModel, excludedIDs, requiredTransport, requiredCapability, "", requiredAccountPlatform, requireCompact, platform, false, true)
}

func (s *OpenAIGatewayService) SelectAccountWithSchedulerForEndpointAndImages(
	ctx context.Context,
	groupID *int64,
	previousResponseID string,
	sessionHash string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requiredTransport OpenAIUpstreamTransport,
	requiredCapability OpenAIEndpointCapability,
	requiredImageCapability OpenAIImagesCapability,
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	requireCompact := normalizeOpenAIEndpointCapability(requiredCapability) == OpenAIEndpointCapabilityResponsesCompact
	if requiredImageCapability != "" {
		return s.selectAccountWithSchedulerForImageRoute(ctx, groupID, previousResponseID, sessionHash, requestedModel, excludedIDs, requiredTransport, requiredCapability, requiredImageCapability, "", requireCompact, PlatformOpenAI, false)
	}
	return s.selectAccountWithScheduler(ctx, groupID, previousResponseID, sessionHash, requestedModel, excludedIDs, requiredTransport, requiredCapability, requiredImageCapability, "", requireCompact, PlatformOpenAI, false, false)
}

func (s *OpenAIGatewayService) SelectAccountWithSchedulerForResponsesImagesFallback(
	ctx context.Context,
	groupID *int64,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requiredEndpointCapability OpenAIEndpointCapability,
	requiredImageCapability OpenAIImagesCapability,
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	ctx = withOpenAIImageScheduleRequirements(ctx, openAIImageScheduleRequirements{
		apiKeyEndpointCapability: requiredEndpointCapability,
		responsesImagesFallback:  true,
	})
	return s.SelectAccountWithSchedulerForEndpointAndImages(
		ctx,
		groupID,
		"",
		"",
		requestedModel,
		excludedIDs,
		OpenAIUpstreamTransportHTTPSSE,
		OpenAIEndpointCapabilityAny,
		requiredImageCapability,
	)
}

func (s *OpenAIGatewayService) SelectAccountWithSchedulerForImagesEndpoint(
	ctx context.Context,
	groupID *int64,
	sessionHash string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requiredEndpointCapability OpenAIEndpointCapability,
	requiredImageCapability OpenAIImagesCapability,
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	ctx = withOpenAIImageScheduleRequirements(ctx, openAIImageScheduleRequirements{apiKeyEndpointCapability: requiredEndpointCapability})
	return s.SelectAccountWithSchedulerForImages(ctx, groupID, sessionHash, requestedModel, excludedIDs, requiredImageCapability)
}

func (s *OpenAIGatewayService) SelectAccountWithSchedulerForImages(
	ctx context.Context,
	groupID *int64,
	sessionHash string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requiredCapability OpenAIImagesCapability,
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	selection, decision, err := s.selectAccountWithSchedulerForImageRoute(ctx, groupID, "", sessionHash, requestedModel, excludedIDs, OpenAIUpstreamTransportHTTPSSE, OpenAIEndpointCapabilityAny, requiredCapability, "", false, PlatformOpenAI, false)
	if err == nil && selection != nil && selection.Account != nil {
		return selection, decision, nil
	}
	// 如果要求 native 能力（如指定了模型）但没有可用的 APIKey 账号，回退到 basic（OAuth/Backend 账号）。
	if requiredCapability == OpenAIImagesCapabilityNative {
		return s.selectAccountWithSchedulerForImageRoute(ctx, groupID, "", sessionHash, requestedModel, excludedIDs, OpenAIUpstreamTransportHTTPSSE, OpenAIEndpointCapabilityAny, OpenAIImagesCapabilityBasic, "", false, PlatformOpenAI, false)
	}
	return selection, decision, err
}

func (s *OpenAIGatewayService) SelectAccountWithSchedulerForFireFlyPreferredImagesEndpoint(
	ctx context.Context,
	groupID *int64,
	sessionHash string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requiredEndpointCapability OpenAIEndpointCapability,
	requiredImageCapability OpenAIImagesCapability,
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	ctx = withOpenAIImageScheduleRequirements(ctx, openAIImageScheduleRequirements{apiKeyEndpointCapability: requiredEndpointCapability})
	return s.SelectAccountWithSchedulerForFireFlyPreferredImages(ctx, groupID, sessionHash, requestedModel, excludedIDs, requiredImageCapability)
}

func (s *OpenAIGatewayService) SelectAccountWithSchedulerForFireFlyPreferredImages(
	ctx context.Context,
	groupID *int64,
	sessionHash string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requiredCapability OpenAIImagesCapability,
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	ctx = WithAccountInterfaceCapability(ctx, AccountInterfaceCapabilityOpenAIImages)
	selection, decision, shouldFallback, err := s.selectAccountWithSchedulerFireFlyOnly(ctx, groupID, "", "", requestedModel, excludedIDs, requiredCapability)
	if err == nil && selection != nil && selection.Account != nil {
		return selection, decision, nil
	}
	decision = withOpenAIFireFlySelectionDetail(decision)
	if !shouldFallback {
		return selection, decision, withOpenAIAccountSelectionDecision(err, decision)
	}
	fallbackSelection, fallbackDecision, fallbackErr := s.selectAccountWithSchedulerExcludingFireFly(ctx, groupID, "", sessionHash, requestedModel, excludedIDs, OpenAIUpstreamTransportHTTPSSE, OpenAIEndpointCapabilityAny, requiredCapability)
	if fallbackErr != nil || fallbackSelection == nil || fallbackSelection.Account == nil {
		fallbackDecision = WithOpenAIFireFlyFallbackFailureDetail(decision, fallbackDecision, fallbackErr)
		return fallbackSelection, fallbackDecision, withOpenAIAccountSelectionDecision(fallbackErr, fallbackDecision)
	}
	if requiredCapability != OpenAIImagesCapabilityBasic && isFireFlyPreferredFallbackSelectionFailure(fallbackSelection, fallbackDecision) {
		if fallbackSelection.Acquired && fallbackSelection.ReleaseFunc != nil {
			fallbackSelection.ReleaseFunc()
		}
		if strings.TrimSpace(fallbackDecision.FailureReason) == "" {
			fallbackDecision.FailureReason = "login_backend_only"
		}
		if strings.TrimSpace(fallbackDecision.FailureDetail) == "" {
			fallbackDecision.FailureDetail = "fallback selected login-backend-only account incompatible with FireFly preferred images"
		}
		fallbackDecision = WithOpenAIFireFlyFallbackFailureDetail(decision, fallbackDecision, ErrNoAvailableAccounts)
		return nil, fallbackDecision, withOpenAIAccountSelectionDecision(ErrNoAvailableAccounts, fallbackDecision)
	}
	return fallbackSelection, fallbackDecision, fallbackErr
}

func (s *OpenAIGatewayService) SelectAccountWithSchedulerForFireFlyOnlyImages(
	ctx context.Context,
	groupID *int64,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requiredCapability OpenAIImagesCapability,
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	selection, decision, err := s.selectAccountWithSchedulerFireFlyTypedOnly(ctx, groupID, requestedModel, excludedIDs, requiredCapability)
	if err != nil || selection == nil || selection.Account == nil {
		decision = withOpenAIFireFlySelectionDetail(decision)
	}
	if err != nil && errors.Is(err, ErrNoAvailableAccounts) {
		err = withOpenAIAccountSelectionDecision(err, decision)
	}
	return selection, decision, withOpenAIAccountSelectionDecision(err, decision)
}

func withOpenAIFireFlySelectionDetail(decision OpenAIAccountScheduleDecision) OpenAIAccountScheduleDecision {
	detail := strings.TrimSpace(decision.FailureDetail)
	if strings.Contains(detail, "required_platform=openai:firefly") {
		return decision
	}
	if detail == "" {
		detail = "required_platform=openai:firefly"
	} else {
		detail = detail + " required_platform=openai:firefly"
	}
	decision.FailureDetail = detail
	return decision
}

func WithOpenAIFireFlyFallbackFailureDetail(fireFlyDecision OpenAIAccountScheduleDecision, fallbackDecision OpenAIAccountScheduleDecision, fallbackErr error) OpenAIAccountScheduleDecision {
	fireFlyDecision = withOpenAIFireFlySelectionDetail(fireFlyDecision)
	fireFlyReason := strings.TrimSpace(fireFlyDecision.FailureReason)
	fireFlyDetail := strings.TrimSpace(fireFlyDecision.FailureDetail)
	fallbackReason := strings.TrimSpace(fallbackDecision.FailureReason)
	fallbackDetail := strings.TrimSpace(fallbackDecision.FailureDetail)
	if fallbackDetail == "" && fallbackErr != nil {
		fallbackDetail = strings.TrimSpace(fallbackErr.Error())
	}
	parts := make([]string, 0, 2)
	if fireFlyReason != "" || fireFlyDetail != "" {
		parts = append(parts, strings.TrimSpace(fmt.Sprintf("FireFly: %s %s", fireFlyReason, fireFlyDetail)))
	}
	if fallbackReason != "" || fallbackDetail != "" {
		parts = append(parts, strings.TrimSpace(fmt.Sprintf("Fallback: %s %s", fallbackReason, fallbackDetail)))
	}
	if len(parts) > 0 {
		fallbackDecision.FailureDetail = strings.Join(parts, "; ")
	}
	return fallbackDecision
}

func (s *OpenAIGatewayService) SelectAccountWithSchedulerForFireFlyConstrainedImagesEndpoint(
	ctx context.Context,
	groupID *int64,
	sessionHash string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requiredEndpointCapability OpenAIEndpointCapability,
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	ctx = withOpenAIImageScheduleRequirements(ctx, openAIImageScheduleRequirements{apiKeyEndpointCapability: requiredEndpointCapability})
	return s.SelectAccountWithSchedulerForFireFlyConstrainedImages(ctx, groupID, sessionHash, requestedModel, excludedIDs)
}

func (s *OpenAIGatewayService) SelectAccountWithSchedulerForFireFlyConstrainedImages(
	ctx context.Context,
	groupID *int64,
	sessionHash string,
	requestedModel string,
	excludedIDs map[int64]struct{},
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	sessionHash = ""
	selection, decision, err := s.SelectAccountWithSchedulerForWebBackend(ctx, groupID, sessionHash, requestedModel, excludedIDs)
	if err == nil && selection != nil && selection.Account != nil {
		return selection, decision, nil
	}
	webDetail := strings.TrimSpace(decision.FailureDetail)
	if webDetail == "" && err != nil {
		webDetail = err.Error()
	}

	selection, responsesDecision, responsesErr := s.selectAccountWithSchedulerExcludingFireFly(
		ctx,
		groupID,
		"",
		sessionHash,
		requestedModel,
		excludedIDs,
		OpenAIUpstreamTransportHTTPSSE,
		OpenAIEndpointCapabilityResponsesNative,
		OpenAIImagesCapabilityNative,
	)
	if responsesErr == nil && selection != nil && selection.Account != nil {
		return selection, responsesDecision, nil
	}
	responsesDetail := strings.TrimSpace(responsesDecision.FailureDetail)
	if responsesDetail == "" && responsesErr != nil {
		responsesDetail = responsesErr.Error()
	}
	if responsesDecision.FailureReason != "" || responsesDecision.CandidateCount > 0 {
		decision = responsesDecision
	}
	decision.FailureReason = "firefly_constrained_no_compatible_route"
	decision.FailureDetail = strings.TrimSpace(fmt.Sprintf("Web Backend: %s; Responses: %s", webDetail, responsesDetail))
	return nil, decision, withOpenAIAccountSelectionDecision(errors.Join(ErrNoAvailableAccounts, responsesErr, err), decision)
}

func (s *OpenAIGatewayService) selectAccountWithSchedulerFireFlyTypedOnly(
	ctx context.Context,
	groupID *int64,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requiredImageCapability OpenAIImagesCapability,
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	return s.selectAccountWithScheduler(ctx, groupID, "", "", requestedModel, excludedIDs, OpenAIUpstreamTransportHTTPSSE, OpenAIEndpointCapabilityAny, requiredImageCapability, PlatformOpenAI+":"+AccountTypeFireFly, false, PlatformOpenAI, false, false)
}

func (s *OpenAIGatewayService) selectAccountWithSchedulerFireFlyOnly(
	ctx context.Context,
	groupID *int64,
	previousResponseID string,
	sessionHash string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requiredImageCapability OpenAIImagesCapability,
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, bool, error) {
	fireFlySelection, fireFlyDecision, fireFlyErr := s.selectAccountWithSchedulerFireFlyTypedOnly(ctx, groupID, requestedModel, excludedIDs, requiredImageCapability)
	if fireFlyErr == nil && fireFlySelection != nil && fireFlySelection.Account != nil {
		return fireFlySelection, fireFlyDecision, false, nil
	}
	if fireFlyErr != nil && strings.TrimSpace(fireFlyDecision.FailureReason) == "" {
		reason, detail := classifyOpenAIAccountSelectFailure(fireFlyErr)
		fireFlyDecision.setFailure(reason, detail)
	}
	if !isFireFlyPreferredFallbackFailure(fireFlyDecision, fireFlyErr) {
		return fireFlySelection, fireFlyDecision, false, fireFlyErr
	}

	nextExcluded := cloneExcludedAccountIDs(excludedIDs)
	for {
		selection, decision, err := s.selectAccountWithSchedulerForImageRoute(ctx, groupID, previousResponseID, sessionHash, requestedModel, nextExcluded, OpenAIUpstreamTransportHTTPSSE, OpenAIEndpointCapabilityAny, requiredImageCapability, PlatformOpenAI, false, PlatformOpenAI, false)
		if err != nil || selection == nil || selection.Account == nil {
			if err != nil && strings.TrimSpace(decision.FailureReason) == "" {
				reason, detail := classifyOpenAIAccountSelectFailure(err)
				decision.setFailure(reason, detail)
			}
			return selection, decision, isFireFlyPreferredFallbackFailure(decision, err), err
		}
		if selection.Account.IsOpenAIFireFly() {
			return selection, decision, false, nil
		}
		if selection.Acquired && selection.ReleaseFunc != nil {
			selection.ReleaseFunc()
		}
		if nextExcluded == nil {
			nextExcluded = make(map[int64]struct{})
		}
		if _, exists := nextExcluded[selection.Account.ID]; exists {
			decision.FailureReason = "all_candidates_filtered"
			decision.FailureDetail = "firefly preferred selector could not make progress"
			return nil, decision, true, ErrNoAvailableAccounts
		}
		nextExcluded[selection.Account.ID] = struct{}{}
	}
}

func isFireFlyPreferredFallbackSelectionFailure(selection *AccountSelectionResult, decision OpenAIAccountScheduleDecision) bool {
	if selection == nil || selection.Account == nil {
		return false
	}
	if selection.Account.IsOpenAIBackendImageLogin() && isFireFlyPreferredFallbackReason(decision.FailureReason) {
		return true
	}
	return false
}

func isFireFlyPreferredFallbackFailure(decision OpenAIAccountScheduleDecision, err error) bool {
	if err == nil {
		return isFireFlyPreferredFallbackReason(decision.FailureReason)
	}
	if !errors.Is(err, ErrNoAvailableAccounts) && strings.TrimSpace(err.Error()) != "no available OpenAI accounts" {
		return false
	}
	return isFireFlyPreferredFallbackReason(decision.FailureReason)
}

func isFireFlyPreferredFallbackReason(reason string) bool {
	switch strings.TrimSpace(reason) {
	case "", "warm_pool_empty", "all_excluded", "all_candidates_filtered", "unschedulable", "required_account_platform_mismatch", OpenAISelectionFailureReasonModelUnsupported, "model_rate_limited", "missing_refresh_token", "transport_incompatible", OpenAISelectionFailureReasonEndpointIncompatible, "login_backend_only", "all_candidates_became_unschedulable", "all_candidates_busy", "no_available_accounts", "firefly_preferred_non_firefly_exhausted":
		return true
	default:
		return false
	}
}

func (s *OpenAIGatewayService) selectAccountWithSchedulerExcludingFireFly(
	ctx context.Context,
	groupID *int64,
	previousResponseID string,
	sessionHash string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requiredTransport OpenAIUpstreamTransport,
	requiredCapability OpenAIEndpointCapability,
	requiredImageCapability OpenAIImagesCapability,
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	if requiredImageCapability != "" {
		sessionHash = ""
	}
	nextExcluded := cloneExcludedAccountIDs(excludedIDs)
	for {
		selection, decision, err := s.selectAccountWithSchedulerForImageRoute(ctx, groupID, previousResponseID, sessionHash, requestedModel, nextExcluded, requiredTransport, requiredCapability, requiredImageCapability, PlatformOpenAI, false, PlatformOpenAI, false)
		if err != nil || selection == nil || selection.Account == nil || !selection.Account.IsOpenAIFireFly() {
			return selection, decision, err
		}

		rejectedID := selection.Account.ID
		releaseOpenAIAccountSelection(selection)
		if nextExcluded == nil {
			nextExcluded = make(map[int64]struct{})
		}
		if _, exists := nextExcluded[rejectedID]; exists {
			return nil, decision, ErrNoAvailableAccounts
		}
		nextExcluded[rejectedID] = struct{}{}
	}
}

func (s *OpenAIGatewayService) SelectAccountWithSchedulerForWebBackend(
	ctx context.Context,
	groupID *int64,
	sessionHash string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requireFileUploadAvailable ...bool,
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	ctx = s.withOpenAIQuotaAutoPauseContext(ctx)
	requireFileUpload := len(requireFileUploadAvailable) > 0 && requireFileUploadAvailable[0]
	scheduler := s.getOpenAIAccountScheduler(ctx)
	fallbackScheduler := scheduler == nil
	if fallbackScheduler {
		scheduler = newDefaultOpenAIAccountScheduler(s, s.openaiAccountStats)
	}
	if restrictionErr := s.channelPricingRestrictionError(ctx, groupID, requestedModel); restrictionErr != nil {
		slog.Warn("channel pricing restriction blocked web backend request",
			"group_id", derefGroupID(groupID),
			"model", requestedModel)
		decision := OpenAIAccountScheduleDecision{FailureReason: OpenAISelectionFailureReasonChannelModelRestricted, FailureDetail: restrictionErr.Error()}
		return nil, decision, withOpenAIAccountSelectionDecision(restrictionErr, decision)
	}
	var stickyAccountID int64
	if sessionHash != "" && s.cache != nil {
		if accountID, err := s.getStickySessionAccountID(ctx, groupID, sessionHash); err == nil && accountID > 0 {
			stickyAccountID = accountID
		}
	}
	selection, decision, err := scheduler.Select(ctx, OpenAIAccountScheduleRequest{
		GroupID:                             groupID,
		SessionHash:                         sessionHash,
		StickyAccountID:                     stickyAccountID,
		RequestedModel:                      requestedModel,
		RequiredTransport:                   OpenAIUpstreamTransportHTTPSSE,
		RequiredCapability:                  OpenAIEndpointCapabilityAny,
		RequireOpenAIWebBackendEnabled:      true,
		RequireOpenAIWebFileUploadAvailable: requireFileUpload,
		SkipGroupMembershipCheck:            s.shouldSkipOpenAIScheduleGroupMembershipCheck(),
		ExcludedIDs:                         excludedIDs,
	})
	if fallbackScheduler {
		err = normalizeOpenAIFallbackNoAvailableError(err)
	}
	return selection, decision, withOpenAIAccountSelectionDecision(err, decision)
}

// selectAccountWithScheduler preserves request constraints through the shared
// image-size and proxy-quarantine selection pipeline.
func (s *OpenAIGatewayService) selectAccountWithScheduler(
	ctx context.Context,
	groupID *int64,
	previousResponseID string,
	sessionHash string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requiredTransport OpenAIUpstreamTransport,
	requiredCapability OpenAIEndpointCapability,
	requiredImageCapability OpenAIImagesCapability,
	requiredAccountPlatform string,
	requireCompact bool,
	platform string,
	previousResponseCanMove bool,
	useUpstreamTokenCost bool,
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	return s.selectAccountWithSchedulerInternal(ctx, groupID, previousResponseID, sessionHash, requestedModel, excludedIDs, requiredTransport, requiredCapability, requiredImageCapability, requiredAccountPlatform, requireCompact, platform, previousResponseCanMove, useUpstreamTokenCost, false)
}

func (s *OpenAIGatewayService) selectAccountWithSchedulerForImageRoute(
	ctx context.Context,
	groupID *int64,
	previousResponseID string,
	sessionHash string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requiredTransport OpenAIUpstreamTransport,
	requiredCapability OpenAIEndpointCapability,
	requiredImageCapability OpenAIImagesCapability,
	requiredAccountPlatform string,
	requireCompact bool,
	platform string,
	previousResponseCanMove bool,
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	// Ordinary image entry points do not own generic session affinity. Size
	// routing and the canonical task scheduler opt in to their own sticky order.
	_, sizeRouted := openAIImageSizeRoutingFromContext(ctx)
	if !sizeRouted && (ctx == nil || imageSchedulingRequirements(ctx) == nil) {
		sessionHash = ""
	}
	return s.selectAccountWithSchedulerInternal(ctx, groupID, previousResponseID, sessionHash, requestedModel, excludedIDs, requiredTransport, requiredCapability, requiredImageCapability, strings.TrimSpace(requiredAccountPlatform), requireCompact, platform, previousResponseCanMove, false, true)
}

// selectAccountWithSchedulerInternal wraps selectAccountWithSchedulerBySize with
// a fail-open second pass for the proxy stream circuit (#5056): when the only
// reason no account is available is that every candidate sits behind a
// quarantined proxy, the quarantine degrades to a preference instead of
// zeroing out capacity. Image routes keep the same backend fallback policy on
// both passes.
func (s *OpenAIGatewayService) selectAccountWithSchedulerInternal(
	ctx context.Context,
	groupID *int64,
	previousResponseID string,
	sessionHash string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requiredTransport OpenAIUpstreamTransport,
	requiredCapability OpenAIEndpointCapability,
	requiredImageCapability OpenAIImagesCapability,
	requiredAccountPlatform string,
	requireCompact bool,
	platform string,
	previousResponseCanMove bool,
	useUpstreamTokenCost bool,
	allowBackendImageFallback bool,
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	ctx = withOpenAIModelListRequestSnapshot(ctx)
	selection, decision, err := s.selectAccountWithSchedulerBySize(ctx, groupID, previousResponseID, sessionHash, requestedModel, excludedIDs, requiredTransport, requiredCapability, requiredImageCapability, requireCompact, platform, previousResponseCanMove, useUpstreamTokenCost, requiredAccountPlatform, allowBackendImageFallback)
	if _, imageSized := openAIImageSizeRoutingFromContext(ctx); imageSized && NormalizeOpenAICompatiblePlatform(platform) == PlatformOpenAI && errors.Is(err, ErrNoAvailableAccounts) && !(decision.Layer == openAIAccountScheduleLayerPreviousResponse && !previousResponseCanMove) {
		if tier, rejected := s.OpenAIImageSizeTierUnsupported(ctx, groupID, requestedModel, "", requiredCapability, requiredImageCapability); rejected {
			return selection, decision, &OpenAIImageSizeRequestError{Size: openAIImagePreuploadRequestedSize(ctx), Tier: tier}
		}
	}
	if err == nil || openAIProxyStreamQuarantineBypassed(ctx) {
		return selection, decision, err
	}
	if !errors.Is(err, ErrNoAvailableAccounts) && !errors.Is(err, ErrNoAvailableCompactAccounts) {
		return selection, decision, err
	}
	// The circuit only ever quarantines PlatformOpenAI accounts.
	if NormalizeOpenAICompatiblePlatform(platform) != PlatformOpenAI {
		return selection, decision, err
	}
	blocked := s.getOpenAIProxyStreamCircuit().activeBlockCount(time.Now())
	if blocked == 0 {
		return selection, decision, err
	}
	s.logOpenAIProxyStreamQuarantineFailOpen(requestedModel, blocked)
	return s.selectAccountWithSchedulerBySize(withOpenAIProxyStreamQuarantineBypass(ctx), groupID, previousResponseID, sessionHash, requestedModel, excludedIDs, requiredTransport, requiredCapability, requiredImageCapability, requireCompact, platform, previousResponseCanMove, useUpstreamTokenCost, requiredAccountPlatform, allowBackendImageFallback)
}

// selectAccountWithSchedulerBySize runs selectAccountWithSchedulerOnce once per
// image size pass recorded by WithOpenAIImageSizeRouting, or once when the
// request carries no image size. A spillover pass that acquires a slot hands
// the session binding to bindOpenAIImageSizeSpilloverAccount together with the
// binding read before the first pass.
func (s *OpenAIGatewayService) selectAccountWithSchedulerBySize(
	ctx context.Context,
	groupID *int64,
	previousResponseID string,
	sessionHash string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requiredTransport OpenAIUpstreamTransport,
	requiredCapability OpenAIEndpointCapability,
	requiredImageCapability OpenAIImagesCapability,
	requireCompact bool,
	platform string,
	previousResponseCanMove bool,
	useUpstreamTokenCost bool,
	requiredAccountPlatform string,
	allowBackendImageFallback bool,
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	if openAIImageHTTPSizeAdmission(ctx) && strings.TrimSpace(previousResponseID) != "" && !previousResponseCanMove {
		ctx = context.WithValue(ctx, openAIImageSizeNonMovableResponseCtxKey{}, true)
	}
	var initialStickyAccountID int64
	_, imageSizeRouted := openAIImageSizeRoutingFromContext(ctx)
	if strings.TrimSpace(sessionHash) != "" && imageSizeRouted {
		if accountID, err := s.getStickySessionAccountID(ctx, groupID, sessionHash); err == nil {
			initialStickyAccountID = accountID
		}
	}
	_, sizeRouted := openAIImageSizeRoutingFromContext(ctx)
	legacySequential := strings.TrimSpace(sessionHash) != "" && sizeRouted && imageSchedulingRequirements(ctx) == nil &&
		!s.isOpenAIAdvancedSchedulerEnabled(ctx) && !s.schedulingConfig().LoadBatchEnabled &&
		s.settingService.GetOpenAISessionSchedulingSettings(ctx).Mode == OpenAISchedulingDefault
	return selectOpenAIAccountByImageSizePasses(ctx, func(passCtx context.Context) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
		selection, decision, err := s.selectAccountWithSchedulerOnce(passCtx, groupID, previousResponseID, sessionHash, requestedModel, openAIImageSizeScanExclusions(passCtx, excludedIDs), requiredTransport, requiredCapability, requiredImageCapability, requireCompact, platform, previousResponseCanMove, useUpstreamTokenCost, requiredAccountPlatform, allowBackendImageFallback)
		if err == nil && selection != nil {
			spillover := openAIImageSizeSpilloverPass(passCtx)
			// Legacy sequential selection binds its first queued account eagerly;
			// later queued passes must keep that earliest returned binding.
			preservingImageBinding := selection.preservesStickyBinding() && openAIImageSizeRoutingUsesPreference(passCtx)
			if (selection.Acquired && (spillover || preservingImageBinding)) || (legacySequential && !selection.Acquired && selection.WaitPlan != nil && !spillover) {
				s.bindOpenAIImageSizeSpilloverAccount(passCtx, groupID, sessionHash, initialStickyAccountID, selection)
			}
		}
		return selection, decision, err
	})
}

type openAIGroupPrivacyRequirementContextKey struct{}

type openAIGroupPrivacyRequirement struct {
	groupID  int64
	required bool
}

func (s *OpenAIGatewayService) withOpenAIGroupPrivacyRequirement(ctx context.Context, groupID *int64) context.Context {
	return context.WithValue(ctx, openAIGroupPrivacyRequirementContextKey{}, openAIGroupPrivacyRequirement{
		groupID:  derefGroupID(groupID),
		required: s.loadOpenAIGroupRequiresPrivacySet(ctx, groupID),
	})
}

func (s *OpenAIGatewayService) openAIGroupRequiresPrivacySet(ctx context.Context, groupID *int64) bool {
	if cached, ok := ctx.Value(openAIGroupPrivacyRequirementContextKey{}).(openAIGroupPrivacyRequirement); ok && cached.groupID == derefGroupID(groupID) {
		return cached.required
	}
	return s.loadOpenAIGroupRequiresPrivacySet(ctx, groupID)
}

func (s *OpenAIGatewayService) loadOpenAIGroupRequiresPrivacySet(ctx context.Context, groupID *int64) bool {
	if s == nil || groupID == nil {
		return false
	}
	// 直连请求的被调度分组即认证分组，复用 auth 快照；composite 等 ID 不一致时回源。
	if ctxGroup, ok := ctx.Value(ctxkey.Group).(*Group); ok && IsGroupContextValid(ctxGroup) && ctxGroup.ID == *groupID {
		return ctxGroup.RequirePrivacySet
	}
	if s.schedulerSnapshot == nil {
		return false
	}
	// 隐私开关只依赖分组行，避免选号触发账号计数聚合。
	group, err := s.schedulerSnapshot.GetGroupByIDLite(ctx, *groupID)
	if err != nil {
		return true
	}
	return group != nil && group.RequirePrivacySet
}

func (s *OpenAIGatewayService) selectAccountWithSchedulerOnce(
	ctx context.Context,
	groupID *int64,
	previousResponseID string,
	sessionHash string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requiredTransport OpenAIUpstreamTransport,
	requiredCapability OpenAIEndpointCapability,
	requiredImageCapability OpenAIImagesCapability,
	requireCompact bool,
	platform string,
	previousResponseCanMove bool,
	useUpstreamTokenCost bool,
	requiredAccountPlatform string,
	allowBackendImageFallback bool,
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	ctx = s.withOpenAIQuotaAutoPauseContext(ctx)
	ctx = s.withOpenAIGroupPrivacyRequirement(ctx, groupID)
	// 分组利润控制：唯一文本调度入口的防御性装门。handler 文本
	// 入口已在请求开始经 WithOpenAIRequestPricingContext 装门并固定 pricingAt，
	// 此处对同分组门直接复用（failover 重入阈值稳定），仅为不经 handler 装配的
	// 内部调用兜底。图片/视频调度不在利润门范围：requiredImageCapability 非空的
	// Images 调度不装门；其他使用 Responses 能力的文本请求（包括原生远程压缩）
	// 仍须装门。其余媒体路径通过 WithOpenAIProfitControlSuppressed 显式跳过。
	if requiredImageCapability == "" {
		ctx = s.withOpenAIProfitControlGate(ctx, groupID)
	}

	platform = NormalizeOpenAICompatiblePlatform(platform)
	decision := OpenAIAccountScheduleDecision{}
	preserveStickyBinding := preserveOpenAIGuardianParentBinding(ctx, sessionHash) || openAIImageSizeSpilloverPass(ctx)
	guardianParentAccountID := int64(0)
	if strings.TrimSpace(previousResponseID) == "" {
		guardianParentAccountID = s.resolveOpenAIGuardianParentAccountID(ctx, groupID)
	}
	if restrictionErr := s.channelPricingRestrictionError(ctx, groupID, requestedModel); restrictionErr != nil {
		slog.Warn("channel pricing restriction blocked request",
			"group_id", derefGroupID(groupID),
			"model", requestedModel)
		decision := OpenAIAccountScheduleDecision{
			FailureReason: OpenAISelectionFailureReasonChannelModelRestricted,
			FailureDetail: strings.TrimSpace(restrictionErr.Error()),
		}
		return nil, decision, withOpenAIAccountSelectionDecision(restrictionErr, decision)
	}
	requiredPlatform := strings.TrimSpace(requiredAccountPlatform)
	if isOpenAIFireFlyRequiredAccountPlatform(requiredPlatform) {
		previousResponseID = ""
		sessionHash = ""
		previousResponseCanMove = false
	}
	scheduler := s.getOpenAIAccountScheduler(ctx)
	fallbackScheduler := scheduler == nil
	if fallbackScheduler {
		scheduler = newDefaultOpenAIAccountScheduler(s, s.openaiAccountStats)
	}

	var stickyAccountID int64
	if sessionHash != "" && s.cache != nil {
		if accountID, err := s.getStickySessionAccountID(ctx, groupID, sessionHash); err == nil && accountID > 0 {
			stickyAccountID = accountID
		}
	}
	stickyWeighted := s.isOpenAIAdvancedSchedulerStickyWeightedEnabled(ctx)
	subscriptionPriority := s.isOpenAIAdvancedSchedulerSubscriptionPriorityEnabled(ctx)
	schedulerPreviousResponseID := previousResponseID
	stickyPreviousAccountID := int64(0)
	if stickyWeighted && previousResponseCanMove && strings.TrimSpace(schedulerPreviousResponseID) != "" && platform == PlatformOpenAI {
		stickyPreviousAccountID = s.ResolveAccountIDByPreviousResponseIDForScheduler(ctx, groupID, schedulerPreviousResponseID, requestedModel, excludedIDs, requiredCapability, requireCompact)
	}

	requireOpenAIImagesBackendEnabled := false
	ignoreRateLimitForBackendImages := false
	if requiredImageCapability == OpenAIImagesCapabilityBasic && imageSchedulingRequirements(ctx) == nil {
		policyAccounts, policyErr := s.listOpenAIImagesBackendPolicyAccountsFromDB(ctx, groupID)
		if policyErr != nil {
			wrappedErr := wrapAccountQueryError(ctx, "query accounts from db fallback failed", policyErr)
			reason, detail := classifyOpenAIAccountSelectFailure(wrappedErr)
			decision := OpenAIAccountScheduleDecision{Layer: openAIAccountScheduleLayerLoadBalance, FailureReason: reason, FailureDetail: strings.TrimSpace("db_fallback_query_failed=" + detail + " db_fallback_attempted=true")}
			return nil, decision, withOpenAIAccountSelectionDecision(wrappedErr, decision)
		}
		requireOpenAIImagesBackendEnabled = isOpenAIImagesFreeOnlyGroup(policyAccounts)
		if requireOpenAIImagesBackendEnabled || (allowBackendImageFallback && hasOpenAIImagesBackendEligibleAccount(policyAccounts)) {
			ignoreRateLimitForBackendImages = true
		}
	}
	imageRequirements := openAIImageScheduleRequirementsFromContext(ctx)
	ctx = WithAccountInterfaceCapability(ctx, accountInterfaceCapabilityFromOpenAIRequest(OpenAIAccountScheduleRequest{
		RequiredTransport: requiredTransport, RequiredCapability: requiredCapability,
		RequiredImageCapability:                requiredImageCapability,
		RequiredAPIKeyImagesEndpointCapability: imageRequirements.apiKeyEndpointCapability, RequireResponsesImagesFallback: imageRequirements.responsesImagesFallback, RequireExcelImages: imageRequirements.excelImages,
		RequireCompact: requireCompact, RequireOpenAIImagesBackendEnabled: requireOpenAIImagesBackendEnabled,
	}))
	selection, decision, err := scheduler.Select(ctx, OpenAIAccountScheduleRequest{
		ImageRequirements: imageSchedulingRequirements(ctx),
		GroupID:           groupID, Platform: platform, SessionHash: sessionHash, StickyAccountID: stickyAccountID,
		GuardianParentAccountID: guardianParentAccountID, StickyPreviousAccountID: stickyPreviousAccountID,
		StickyWeighted: stickyWeighted, SubscriptionPriority: subscriptionPriority, LegacyLoadAwareness: fallbackScheduler,
		SessionSchedulingMode: s.settingService.GetOpenAISessionSchedulingSettings(ctx).Mode,
		PreserveStickyBinding: preserveStickyBinding, RequirePrivacySet: s.openAIGroupRequiresPrivacySet(ctx, groupID),
		PreviousResponseID: schedulerPreviousResponseID, PreviousResponseCanMove: previousResponseCanMove, UseUpstreamTokenCost: useUpstreamTokenCost,
		RequestedModel: requestedModel, RequiredAccountPlatform: requiredPlatform, RequiredTransport: requiredTransport,
		RequiredCapability:                     requiredCapability,
		RequiredImageCapability:                requiredImageCapability,
		RequiredAPIKeyImagesEndpointCapability: imageRequirements.apiKeyEndpointCapability, RequireResponsesImagesFallback: imageRequirements.responsesImagesFallback, RequireExcelImages: imageRequirements.excelImages,
		RequireCompact: requireCompact, RequireOpenAIImagesBackendEnabled: requireOpenAIImagesBackendEnabled,
		IgnoreRateLimitForBackendImages: ignoreRateLimitForBackendImages, SkipGroupMembershipCheck: s.shouldSkipOpenAIScheduleGroupMembershipCheck(), ExcludedIDs: excludedIDs,
	})
	if fallbackScheduler {
		err = normalizeOpenAIFallbackNoAvailableError(err)
	}
	return selection, decision, withOpenAIAccountSelectionDecision(err, decision)
}

func accountSupportsOpenAICapabilities(account *Account, requiredCapability OpenAIEndpointCapability, requiredImageCapability OpenAIImagesCapability) bool {
	if account == nil {
		return false
	}
	return account.SupportsOpenAIEndpointCapability(requiredCapability) &&
		account.SupportsOpenAIImageCapability(requiredImageCapability)
}

func addExcludedAccountID(excludedIDs map[int64]struct{}, accountID int64) map[int64]struct{} {
	if accountID <= 0 {
		return excludedIDs
	}
	cloned := cloneExcludedAccountIDs(excludedIDs)
	if cloned == nil {
		cloned = make(map[int64]struct{}, 1)
	}
	cloned[accountID] = struct{}{}
	return cloned
}

func cloneExcludedAccountIDs(excludedIDs map[int64]struct{}) map[int64]struct{} {
	if len(excludedIDs) == 0 {
		return nil
	}
	cloned := make(map[int64]struct{}, len(excludedIDs))
	for id := range excludedIDs {
		cloned[id] = struct{}{}
	}
	return cloned
}

func (s *OpenAIGatewayService) isOpenAIAccountTransportCompatible(account *Account, requiredTransport OpenAIUpstreamTransport) bool {
	if account != nil && account.IsBasispointsExcelShadow() {
		return requiredTransport == OpenAIUpstreamTransportAny || requiredTransport == OpenAIUpstreamTransportHTTPSSE
	}
	if requiredTransport == OpenAIUpstreamTransportAny || requiredTransport == OpenAIUpstreamTransportHTTPSSE {
		return true
	}
	if s == nil || account == nil {
		return false
	}
	if requiredTransport == OpenAIUpstreamTransportResponsesWebsocketV2Ingress {
		if account.IsOpenAISiwc() {
			return s.getOpenAIWSProtocolResolver().Resolve(account).Transport == OpenAIUpstreamTransportResponsesWebsocketV2
		}
		if s.cfg == nil || !s.cfg.Gateway.OpenAIWS.ModeRouterV2Enabled {
			return s.getOpenAIWSProtocolResolver().Resolve(account).Transport == OpenAIUpstreamTransportResponsesWebsocketV2
		}
		mode := account.ResolveOpenAIResponsesWebSocketV2Mode(s.cfg.Gateway.OpenAIWS.IngressModeDefault)
		switch mode {
		case OpenAIWSIngressModeCtxPool, OpenAIWSIngressModePassthrough, OpenAIWSIngressModeHTTPBridge, OpenAIWSIngressModeShared, OpenAIWSIngressModeDedicated:
			return true
		default:
			return false
		}
	}
	return s.getOpenAIWSProtocolResolver().Resolve(account).Transport == requiredTransport
}

func (s *OpenAIGatewayService) ReportOpenAIAccountScheduleResult(account *Account, model string, success bool, firstTokenMs *int, observedErr ...error) bool {
	if account == nil {
		return false
	}
	if account.IsOpenAISiwc() && len(observedErr) > 0 && IsOpenAISiwcEligibilityError(observedErr[0]) {
		return false
	}
	accountID := account.ID
	healthTripped := false
	if s != nil && s.rateLimitService != nil {
		if success {
			s.rateLimitService.ObserveOpenAIAPIKeyHealthSuccess(context.Background(), account)
		} else if len(observedErr) > 0 && observedErr[0] != nil {
			healthTripped = s.rateLimitService.ObserveOpenAIAPIKeyHealthFailure(context.Background(), account, observedErr[0])
		}
	}
	if success {
		s.openaiOAuth429RetryStartedAt.Delete(openAIAccountResourceID(account))
		s.clearOpenAIAccountModelTransientState(openAIAccountResourceID(account), normalizeOpenAIAccountModelTransientModel(model))
		if warmPool := s.getOpenAIWarmPool(); warmPool != nil {
			warmPool.markAccountRecentlyUsed(accountID, time.Now())
		}
		if s != nil && s.proxyResolver != nil {
			s.proxyResolver.ReportAccountSuccess(context.Background(), accountID)
		}
	}
	scheduler := s.getOpenAIAccountScheduler(context.Background())
	if scheduler == nil {
		return healthTripped
	}
	scheduler.ReportResult(accountID, success, firstTokenMs)
	return healthTripped
}

// ObserveOpenAIAccountHealthFailure records failures that cannot reach the
// scheduler-result path, for example after semantic response bytes were sent.
func (s *OpenAIGatewayService) ObserveOpenAIAccountHealthFailure(ctx context.Context, account *Account, observedErr error) bool {
	if s == nil || s.rateLimitService == nil || account == nil || observedErr == nil {
		return false
	}
	return s.rateLimitService.ObserveOpenAIAPIKeyHealthFailure(ctx, account, observedErr)
}

func (s *OpenAIGatewayService) RecordOpenAIAccountSwitch() {
	scheduler := s.getOpenAIAccountScheduler(context.Background())
	if scheduler == nil {
		return
	}
	scheduler.ReportSwitch()
}

func (s *OpenAIGatewayService) SnapshotOpenAIAccountSchedulerMetrics() OpenAIAccountSchedulerMetricsSnapshot {
	scheduler := s.getOpenAIAccountScheduler(context.Background())
	if scheduler == nil {
		return OpenAIAccountSchedulerMetricsSnapshot{}
	}
	return scheduler.SnapshotMetrics()
}

func (s *OpenAIGatewayService) openAIWSSessionStickyTTL() time.Duration {
	if s != nil && s.cfg != nil && s.cfg.Gateway.OpenAIWS.StickySessionTTLSeconds > 0 {
		return time.Duration(s.cfg.Gateway.OpenAIWS.StickySessionTTLSeconds) * time.Second
	}
	return openaiStickySessionTTL
}

func (s *OpenAIGatewayService) openAIWSLBTopK() int {
	if s != nil && s.cfg != nil && s.cfg.Gateway.OpenAIWS.LBTopK > 0 {
		return s.cfg.Gateway.OpenAIWS.LBTopK
	}
	return 7
}

func (s *OpenAIGatewayService) openAIWSLBTopKForRequest(ctx context.Context) int {
	base := s.openAIWSLBTopK()
	settings := s.openAIAdvancedSchedulerRuntimeSettings(ctx)
	// DB 覆盖值与 stickyWeighted/subscriptionPriority 一样受总开关门控：
	// 关闭高级调度器后所有调用方（含管理页分数快照）都应回到配置/默认行为。
	if !settings.enabled {
		return base
	}
	if settings.lbTopKOverride > 0 {
		return settings.lbTopKOverride
	}
	return base
}

func (s *OpenAIGatewayService) openAIStickyEscapeConfig() openAIStickyEscapeConfig {
	if s != nil && s.cfg != nil {
		cfg := s.cfg.Gateway.OpenAIScheduler
		enabled := cfg.StickyEscapeEnabled
		if !enabled && cfg.StickyEscapeTTFTMs == 0 && cfg.StickyEscapeErrorRate == 0 {
			enabled = true
		}
		ttftMs := float64(cfg.StickyEscapeTTFTMs)
		if ttftMs <= 0 {
			ttftMs = 15000
		}
		errorRate := cfg.StickyEscapeErrorRate
		if errorRate < 0 || errorRate > 1 {
			errorRate = 0.5
		}
		if errorRate == 0 && cfg.StickyEscapeTTFTMs == 0 && cfg.StickyEscapeErrorRate == 0 {
			errorRate = 0.5
		}
		return openAIStickyEscapeConfig{
			enabled:   enabled,
			ttftMs:    ttftMs,
			errorRate: errorRate,
		}
	}
	return openAIStickyEscapeConfig{
		enabled:   true,
		ttftMs:    15000,
		errorRate: 0.5,
	}
}

func (s *OpenAIGatewayService) openAIWSSchedulerWeights() GatewayOpenAIWSSchedulerScoreWeightsView {
	if s != nil && s.cfg != nil {
		return GatewayOpenAIWSSchedulerScoreWeightsView{
			Priority:      s.cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Priority,
			Load:          s.cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Load,
			Queue:         s.cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Queue,
			ErrorRate:     s.cfg.Gateway.OpenAIWS.SchedulerScoreWeights.ErrorRate,
			TTFT:          s.cfg.Gateway.OpenAIWS.SchedulerScoreWeights.TTFT,
			Reset:         s.cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Reset,
			QuotaHeadroom: s.cfg.Gateway.OpenAIWS.SchedulerScoreWeights.QuotaHeadroom,
			UpstreamCost:  s.cfg.Gateway.OpenAIWS.SchedulerScoreWeights.UpstreamCost,
			Previous:      s.cfg.Gateway.OpenAIWS.SchedulerScoreWeights.PreviousResponse,
			SessionSticky: s.cfg.Gateway.OpenAIWS.SchedulerScoreWeights.SessionSticky,
		}
	}
	return GatewayOpenAIWSSchedulerScoreWeightsView{
		Priority:      1.0,
		Load:          1.0,
		Queue:         0.7,
		ErrorRate:     0.8,
		TTFT:          0.5,
		Reset:         0.0,
		QuotaHeadroom: 0.0,
		UpstreamCost:  0.0,
		Previous:      5.0,
		SessionSticky: 3.0,
	}
}

func (s *OpenAIGatewayService) openAIWSSchedulerWeightsForRequest(ctx context.Context) GatewayOpenAIWSSchedulerScoreWeightsView {
	weights := s.openAIWSSchedulerWeights()
	settings := s.openAIAdvancedSchedulerRuntimeSettings(ctx)
	// 同 openAIWSLBTopKForRequest：总开关关闭时不应用 DB 覆盖值。
	if !settings.enabled {
		return weights
	}
	overridden := applyOpenAIAdvancedSchedulerWeightOverrides(weights, settings.weightOverrides)
	if !overridden.configWeights().IsValid() {
		return weights
	}
	return overridden
}

func applyOpenAIAdvancedSchedulerWeightOverrides(
	weights GatewayOpenAIWSSchedulerScoreWeightsView,
	overrides map[string]float64,
) GatewayOpenAIWSSchedulerScoreWeightsView {
	for key, value := range overrides {
		switch key {
		case "priority":
			weights.Priority = value
		case "load":
			weights.Load = value
		case "queue":
			weights.Queue = value
		case "error_rate":
			weights.ErrorRate = value
		case "ttft":
			weights.TTFT = value
		case "reset":
			weights.Reset = value
		case "quota_headroom":
			weights.QuotaHeadroom = value
		case "upstream_cost":
			weights.UpstreamCost = value
		case "previous_response":
			weights.Previous = value
		case "session_sticky":
			weights.SessionSticky = value
		}
	}
	return weights
}

type GatewayOpenAIWSSchedulerScoreWeightsView struct {
	Priority  float64
	Load      float64
	Queue     float64
	ErrorRate float64
	TTFT      float64
	// Reset 倾向「会话窗口最早重置」的账号；0 表示关闭（默认）。
	Reset         float64
	QuotaHeadroom float64
	UpstreamCost  float64
	Previous      float64
	SessionSticky float64
}

func (w GatewayOpenAIWSSchedulerScoreWeightsView) configWeights() config.GatewayOpenAIWSSchedulerScoreWeights {
	return config.GatewayOpenAIWSSchedulerScoreWeights{
		Priority:         w.Priority,
		Load:             w.Load,
		Queue:            w.Queue,
		ErrorRate:        w.ErrorRate,
		TTFT:             w.TTFT,
		Reset:            w.Reset,
		QuotaHeadroom:    w.QuotaHeadroom,
		UpstreamCost:     w.UpstreamCost,
		PreviousResponse: w.Previous,
		SessionSticky:    w.SessionSticky,
	}
}

type OpenAIAccountSchedulerScoreSnapshot struct {
	BaseScore             float64
	StickyScore           float64
	StickyScoreInfinity   bool
	StickyWeightedEnabled bool
}

func (s *RateLimitService) BuildOpenAIAccountSchedulerScoreSnapshot(
	ctx context.Context,
	accounts []*Account,
	loadMap map[int64]*AccountLoadInfo,
) map[int64]OpenAIAccountSchedulerScoreSnapshot {
	gateway := &OpenAIGatewayService{cfg: nil, rateLimitService: s}
	if s != nil {
		gateway.cfg = s.cfg
	}
	return buildOpenAIAccountSchedulerScoreSnapshot(
		accounts,
		loadMap,
		gateway.openAIWSSchedulerWeightsForRequest(ctx),
		gateway.isOpenAIAdvancedSchedulerStickyWeightedEnabled(ctx),
		gateway.openAIOAuthSchedulingRateMultiplier(ctx),
	)
}

func BuildOpenAIAccountSchedulerScoreSnapshot(
	accounts []*Account,
	loadMap map[int64]*AccountLoadInfo,
) map[int64]OpenAIAccountSchedulerScoreSnapshot {
	gateway := &OpenAIGatewayService{}
	return buildOpenAIAccountSchedulerScoreSnapshot(accounts, loadMap, gateway.openAIWSSchedulerWeights(), false, defaultOpenAIOAuthSchedulingRateMultiplier)
}

func buildOpenAIAccountSchedulerScoreSnapshot(
	accounts []*Account,
	loadMap map[int64]*AccountLoadInfo,
	weights GatewayOpenAIWSSchedulerScoreWeightsView,
	stickyWeightedEnabled bool,
	oauthSchedulingRateMultiplier float64,
) map[int64]OpenAIAccountSchedulerScoreSnapshot {
	if len(accounts) == 0 {
		return nil
	}
	candidates := make([]openAIAccountCandidateScore, 0, len(accounts))
	for _, account := range accounts {
		if account == nil {
			continue
		}
		loadInfo := loadMap[openAIAccountSchedulingID(account)]
		if loadInfo == nil {
			loadInfo = &AccountLoadInfo{AccountID: openAIAccountSchedulingID(account)}
		}
		candidates = append(candidates, openAIAccountCandidateScore{
			account:   account,
			loadInfo:  loadInfo,
			errorRate: 0,
			ttft:      0,
			hasTTFT:   false,
		})
	}
	if len(candidates) == 0 {
		return nil
	}

	minPriority, maxPriority := openAIAccountSchedulingPriority(candidates[0].account), openAIAccountSchedulingPriority(candidates[0].account)
	maxWaiting := 1
	for i := range candidates {
		candidate := &candidates[i]
		candidate.priority = openAIAccountSchedulingPriority(candidate.account)
		if candidate.priority < minPriority {
			minPriority = candidate.priority
		}
		if candidate.priority > maxPriority {
			maxPriority = candidate.priority
		}
		if candidate.loadInfo.WaitingCount > maxWaiting {
			maxWaiting = candidate.loadInfo.WaitingCount
		}
	}

	minResetRemaining, maxResetRemaining := 0.0, 0.0
	hasResetSample := false
	now := time.Now()
	upstreamCostFactors := map[int64]float64(nil)
	if weights.UpstreamCost > 0 {
		accounts := make([]*Account, 0, len(candidates))
		for _, candidate := range candidates {
			accounts = append(accounts, candidate.account)
		}
		upstreamCostFactors = openAIUpstreamCostFactors(accounts, now, oauthSchedulingRateMultiplier)
	}
	if weights.Reset > 0 {
		for _, candidate := range candidates {
			end, ok := openAISchedulingResetWindowEnd(candidate.account, now)
			if !ok {
				continue
			}
			remaining := end.Sub(now).Seconds()
			if !hasResetSample {
				minResetRemaining, maxResetRemaining = remaining, remaining
				hasResetSample = true
				continue
			}
			if remaining < minResetRemaining {
				minResetRemaining = remaining
			}
			if remaining > maxResetRemaining {
				maxResetRemaining = remaining
			}
		}
	}

	result := make(map[int64]OpenAIAccountSchedulerScoreSnapshot, len(candidates))
	for _, candidate := range candidates {
		priorityFactor := 1.0
		if maxPriority > minPriority {
			priorityFactor = 1 - float64(candidate.priority-minPriority)/float64(maxPriority-minPriority)
		}
		loadFactor := 1 - clamp01(float64(candidate.loadInfo.LoadRate)/100.0)
		queueFactor := 1 - clamp01(float64(candidate.loadInfo.WaitingCount)/float64(maxWaiting))
		errorFactor := 1.0
		ttftFactor := 0.5
		resetFactor := 0.0
		if weights.Reset > 0 && hasResetSample {
			if end, ok := openAISchedulingResetWindowEnd(candidate.account, now); ok {
				if maxResetRemaining > minResetRemaining {
					resetFactor = 1 - clamp01((end.Sub(now).Seconds()-minResetRemaining)/(maxResetRemaining-minResetRemaining))
				} else {
					resetFactor = 1
				}
			}
		}
		quotaHeadroomFactor := 0.0
		if weights.QuotaHeadroom > 0 {
			quotaHeadroomFactor = openAIQuotaHeadroomFactor(candidate.account, now)
		}
		upstreamCostFactor := openAIUpstreamCostNeutralFactor
		if factor, ok := upstreamCostFactors[candidate.account.ID]; ok {
			upstreamCostFactor = factor
		}
		baseScore := weights.Priority*priorityFactor +
			weights.Load*loadFactor +
			weights.Queue*queueFactor +
			weights.ErrorRate*errorFactor +
			weights.TTFT*ttftFactor +
			weights.Reset*resetFactor +
			weights.QuotaHeadroom*quotaHeadroomFactor +
			weights.UpstreamCost*(upstreamCostFactor-openAIUpstreamCostNeutralFactor)
		score := OpenAIAccountSchedulerScoreSnapshot{
			BaseScore:             baseScore,
			StickyWeightedEnabled: stickyWeightedEnabled,
			StickyScoreInfinity:   !stickyWeightedEnabled,
		}
		if stickyWeightedEnabled {
			score.StickyScore = baseScore + weights.Previous + weights.SessionSticky
		}
		result[candidate.account.ID] = score
	}
	return result
}

func openAIUpstreamCostFactors(accounts []*Account, now time.Time, oauthSchedulingRateMultiplier float64) map[int64]float64 {
	type rateSample struct {
		accountID int64
		rate      float64
	}

	factors := make(map[int64]float64, len(accounts))
	samples := make([]rateSample, 0, len(accounts))
	eligibleCount := 0
	for _, account := range accounts {
		if account == nil {
			continue
		}
		factors[account.ID] = openAIUpstreamCostNeutralFactor
		if !account.IsOpenAIApiKey() && !account.IsOpenAIOAuthLike() {
			continue
		}
		eligibleCount++
		if rate, ok := openAISchedulingRate(account, now, oauthSchedulingRateMultiplier); ok {
			samples = append(samples, rateSample{accountID: account.ID, rate: rate})
		}
	}
	if len(samples) < 2 || eligibleCount == 0 {
		return factors
	}

	allEqual := true
	positiveLogs := make([]float64, 0, len(samples))
	for i, sample := range samples {
		if i > 0 && sample.rate != samples[0].rate {
			allEqual = false
		}
		if sample.rate > 0 {
			positiveLogs = append(positiveLogs, math.Log(sample.rate))
		}
	}
	if allEqual || len(positiveLogs) == 0 {
		return factors
	}

	sort.Float64s(positiveLogs)
	middle := len(positiveLogs) / 2
	medianLog := positiveLogs[middle]
	if len(positiveLogs)%2 == 0 {
		medianLog = (positiveLogs[middle-1] + positiveLogs[middle]) / 2
	}
	center := math.Exp(medianLog)
	if center <= 0 || math.IsNaN(center) || math.IsInf(center, 0) {
		return factors
	}

	coverage := float64(len(samples)) / float64(eligibleCount)
	for _, sample := range samples {
		rawFactor := 1.0
		if sample.rate > 0 {
			rawFactor = 1 / (1 + sample.rate/center)
		}
		factors[sample.accountID] = clamp01(openAIUpstreamCostNeutralFactor + coverage*(rawFactor-openAIUpstreamCostNeutralFactor))
	}
	return factors
}

type openAILegacyUpstreamRateOrder struct {
	enabled bool
	rates   map[int64]float64
}

func newOpenAILegacyUpstreamRateOrder(accounts []*Account, now time.Time, oauthSchedulingRateMultiplier float64) openAILegacyUpstreamRateOrder {
	rates := make(map[int64]float64, len(accounts))
	var first float64
	distinct := false
	for _, account := range accounts {
		if account == nil {
			continue
		}
		// 与 openAIUpstreamCostFactors 使用同一道平台门控：只有 OpenAI 平台账号
		// 的倍率参与 legacy 低倍率优先排序。上游自报倍率来自中转方，不能让它对
		// 其他平台的调度产生影响——否则自报低价即可吸走流量，而实际结算走本地倍率。
		if !account.IsOpenAIApiKey() && !account.IsOpenAIOAuthLike() {
			continue
		}
		rate, ok := openAISchedulingRate(account, now, oauthSchedulingRateMultiplier)
		if !ok {
			continue
		}
		if len(rates) == 0 {
			first = rate
		} else if rate != first {
			distinct = true
		}
		rates[account.ID] = rate
	}
	return openAILegacyUpstreamRateOrder{enabled: len(rates) >= 2 && distinct, rates: rates}
}

func openAISchedulingRate(account *Account, now time.Time, oauthSchedulingRateMultiplier float64) (float64, bool) {
	if account != nil && account.IsOpenAIOAuthLike() {
		return oauthSchedulingRateMultiplier, true
	}
	return openAIFreshUpstreamBillingRate(account, now)
}

// compare returns -1 when a should be selected before b, 1 when b should be
// selected first, and 0 when the rate signal does not distinguish them.
func (o openAILegacyUpstreamRateOrder) compare(a, b *Account) int {
	if !o.enabled || a == nil || b == nil {
		return 0
	}
	aRate, aKnown := o.rates[a.ID]
	bRate, bKnown := o.rates[b.ID]
	if aKnown != bKnown {
		if aKnown {
			return -1
		}
		return 1
	}
	if !aKnown || aRate == bRate {
		return 0
	}
	if aRate < bRate {
		return -1
	}
	return 1
}

func openAIFreshUpstreamBillingRate(account *Account, now time.Time) (float64, bool) {
	if !isUpstreamBillingProbeAccount(account) {
		return 0, false
	}
	snapshot := decodeUpstreamBillingProbeSnapshot(account.Extra)
	if snapshot == nil || (snapshot.Status != UpstreamBillingProbeStatusOK && snapshot.Status != UpstreamBillingProbeStatusFailed) ||
		snapshot.ReceivedAt == nil || snapshot.ReceivedAt.IsZero() {
		return 0, false
	}
	receivedAt := *snapshot.ReceivedAt
	freshUntil := snapshot.FreshUntil
	if freshUntil == nil && snapshot.Status == UpstreamBillingProbeStatusOK {
		interval := snapshot.NextProbeAt.Sub(receivedAt)
		if interval > 0 {
			freshUntil = probeTimePtr(receivedAt.Add(2 * interval))
		}
	}
	if freshUntil == nil || !freshUntil.After(receivedAt) || now.Before(receivedAt) || now.After(*freshUntil) {
		return 0, false
	}
	return upstreamBillingRateAt(snapshot.Data, now)
}

func openAIQuotaHeadroomFactor(account *Account, now time.Time) float64 {
	if account == nil || account.IsBasispointsExcelShadow() || len(account.Extra) == 0 || openAIQuotaHeadroomSnapshotStale(account.Extra, now) {
		return openAIQuotaHeadroomNeutralFactor
	}
	window5h, window7d := openAICanonicalQuotaWindows(account.Extra, now)
	if !window7d.hasUsed || window7d.reset {
		return openAIQuotaHeadroomNeutralFactor
	}

	factor := 1 - clamp01(window7d.usedPercent/100)
	if window5h.hasUsed && !window5h.reset {
		remaining := 1 - clamp01(window5h.usedPercent/100)
		if remaining < openAIQuotaHeadroomSecondaryLowRemain {
			factor *= openAIQuotaHeadroomNeutralFactor
		}
	}
	return factor
}

type openAICanonicalQuotaWindow struct {
	usedPercent float64
	hasUsed     bool
	reset       bool
}

// 规范字段优先；历史原始字段复用写入端 Normalize 的窗口分类，不能固定把 primary 当作 7d。
func openAICanonicalQuotaWindows(extra map[string]any, now time.Time) (window5h, window7d openAICanonicalQuotaWindow) {
	if used, ok := resolveAccountExtraNumber(extra, "codex_5h_used_percent"); ok {
		window5h = openAICanonicalQuotaWindow{usedPercent: used, hasUsed: true, reset: openAIQuotaWindowReset(extra, "5h", now)}
	}
	if used, ok := resolveAccountExtraNumber(extra, "codex_7d_used_percent"); ok {
		window7d = openAICanonicalQuotaWindow{usedPercent: used, hasUsed: true, reset: openAIQuotaWindowReset(extra, "7d", now)}
	}
	if window5h.hasUsed && window7d.hasUsed {
		return window5h, window7d
	}

	snapshot := &OpenAICodexUsageSnapshot{}
	if used, ok := resolveAccountExtraNumber(extra, "codex_primary_used_percent"); ok {
		snapshot.PrimaryUsedPercent = &used
	}
	if used, ok := resolveAccountExtraNumber(extra, "codex_secondary_used_percent"); ok {
		snapshot.SecondaryUsedPercent = &used
	}
	if minutes := parseExtraInt(extra["codex_primary_window_minutes"]); minutes > 0 {
		snapshot.PrimaryWindowMinutes = &minutes
	}
	if minutes := parseExtraInt(extra["codex_secondary_window_minutes"]); minutes > 0 {
		snapshot.SecondaryWindowMinutes = &minutes
	}
	normalized := snapshot.Normalize()
	if normalized == nil {
		return window5h, window7d
	}
	fromRaw := func(used *float64) openAICanonicalQuotaWindow {
		if used == nil {
			return openAICanonicalQuotaWindow{}
		}
		// Normalize 保留原始字段指针，据此配对同一个窗口的用量和重置时间。
		window := "secondary"
		if used == snapshot.PrimaryUsedPercent {
			window = "primary"
		}
		return openAICanonicalQuotaWindow{usedPercent: *used, hasUsed: true, reset: openAIQuotaWindowReset(extra, window, now)}
	}
	if !window5h.hasUsed {
		window5h = fromRaw(normalized.Used5hPercent)
	}
	if !window7d.hasUsed {
		window7d = fromRaw(normalized.Used7dPercent)
	}
	return window5h, window7d
}

func openAISchedulingResetWindowEnd(account *Account, now time.Time) (time.Time, bool) {
	if account == nil {
		return time.Time{}, false
	}
	if !account.IsBasispointsExcelShadow() {
		if end, ok := openAICodexWindowResetAt(account.Extra, "5h"); ok && now.Before(end) {
			return end, true
		}
	}
	if end := account.SessionWindowEnd; end != nil && now.Before(*end) {
		return *end, true
	}
	return time.Time{}, false
}

func openAIQuotaHeadroomSnapshotStale(extra map[string]any, now time.Time) bool {
	updatedRaw, ok := extra["codex_usage_updated_at"]
	if !ok {
		return true
	}
	updatedAt, err := parseTime(fmt.Sprint(updatedRaw))
	if err != nil {
		return true
	}
	return now.Sub(updatedAt) >= openAIQuotaHeadroomSnapshotStaleAfter
}

func clamp01(value float64) float64 {
	switch {
	case value < 0:
		return 0
	case value > 1:
		return 1
	default:
		return value
	}
}

func calcLoadSkewByMoments(sum float64, sumSquares float64, count int) float64 {
	if count <= 1 {
		return 0
	}
	mean := sum / float64(count)
	variance := sumSquares/float64(count) - mean*mean
	if variance < 0 {
		variance = 0
	}
	return math.Sqrt(variance)
}
