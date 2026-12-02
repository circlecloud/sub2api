package service

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/tidwall/gjson"
)

// AccountExtraOpenAIImageSizeTiers 是账号允许承接的生图尺寸档位列表，档位口径与
// ClassifyImageBillingTier 一致（1K/2K/4K）。缺省、空列表或三档齐全表示不限。
const AccountExtraOpenAIImageSizeTiers = "openai_image_size_tiers"

const openAIImageSizeTierUnsupportedReason = "image_size_tier_unsupported"
const openAIImageSizeInvalidDiagnostic = "invalid_size"

var ErrOpenAIImageAdmissionProfitVeto = errors.New("image admission profit veto")

var openAIImageSizeTierOrder = []string{ImageBillingSize1K, ImageBillingSize2K, ImageBillingSize4K}

// openAIImageSizeTestSizes 是测试连接按账号最低允许档位发送的尺寸，各档取该档内的常用尺寸。
var openAIImageSizeTestSizes = map[string]string{
	ImageBillingSize1K: "1024x1024",
	ImageBillingSize2K: "1536x1024",
	ImageBillingSize4K: "3840x2160",
}

// OpenAIImageSizeTiers 按 1K、2K、4K 顺序返回账号限定的尺寸档位；不限时返回 nil。
func (a *Account) OpenAIImageSizeTiers() []string {
	if a == nil || a.Extra == nil {
		return nil
	}
	var values []string
	switch raw := a.Extra[AccountExtraOpenAIImageSizeTiers].(type) {
	case []any:
		for _, item := range raw {
			if value, ok := item.(string); ok {
				values = append(values, value)
			}
		}
	case []string:
		values = raw
	}
	tiers := make([]string, 0, len(openAIImageSizeTierOrder))
	for _, tier := range openAIImageSizeTierOrder {
		for _, value := range values {
			if strings.EqualFold(strings.TrimSpace(value), tier) {
				tiers = append(tiers, tier)
				break
			}
		}
	}
	if len(tiers) == 0 || len(tiers) == len(openAIImageSizeTierOrder) {
		return nil
	}
	return tiers
}

// SupportsOpenAIImageSizeTier 报告账号是否允许承接该尺寸档位。
func (a *Account) SupportsOpenAIImageSizeTier(tier string) bool {
	tiers := a.OpenAIImageSizeTiers()
	return tiers == nil || slices.Contains(tiers, tier)
}

// OpenAIImageTestSize 返回测试连接应发送的尺寸：不限档位时为空（沿用上游默认），
// 否则取账号最低允许档位的代表尺寸。
func (a *Account) OpenAIImageTestSize() string {
	tiers := a.OpenAIImageSizeTiers()
	if len(tiers) == 0 {
		return ""
	}
	return openAIImageSizeTestSizes[tiers[0]]
}

type openAIImageSizeRoutingCtxKey struct{}
type openAIImageSizeTaskCtxKey struct{}
type openAIImageHTTPSizeAdmissionCtxKey struct{}
type openAIImageSizePolicyProbeCtxKey struct{}

type openAIImageSizePassCtxKey struct{}
type openAIImageSizeProbeBudgetCtxKey struct{}
type openAIImageSizeNonMovableResponseCtxKey struct{}

// PrepareOpenAIImageSizeRouting preserves the original generation request, not
// its transport adaptation or independent upscale target.
func PrepareOpenAIImageSizeRouting(ctx context.Context, task *OpenAIImageTask) context.Context {
	if task == nil {
		return WithOpenAIImageSizeRoutingNone(ctx)
	}
	ctx = WithOpenAIImageSizeRouting(ctx, task.imageInputSize())
	return context.WithValue(ctx, openAIImageSizeTaskCtxKey{}, task)
}

// WithOpenAIImageSizeRoutingNone explicitly shadows stale image state while
// retaining cancellation, pricing and request-scoped retry bookkeeping.
func WithOpenAIImageSizeRoutingNone(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx = context.WithValue(ctx, openAIImageSizeRoutingCtxKey{}, false)
	ctx = context.WithValue(ctx, openAIImageSizeTaskCtxKey{}, (*OpenAIImageTask)(nil))
	ctx = context.WithValue(ctx, openAIImageSizePassCtxKey{}, (*openAIImageSizePass)(nil))
	ctx = context.WithValue(ctx, openAIImageSchedulingContextKey{}, (*OpenAIImageSchedulingRequirements)(nil))
	return context.WithValue(ctx, openAIImageHTTPSizeAdmissionCtxKey{}, false)
}

// WithOpenAIImageHTTPSizeAdmission is installed only by HTTP callers that run
// RecheckOpenAIImageAdmission before binding or uploading. Shared transports do
// not opt in merely by declaring image intent.
func WithOpenAIImageHTTPSizeAdmission(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, openAIImageHTTPSizeAdmissionCtxKey{}, true)
}

func openAIImageHTTPSizeAdmission(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	enabled, _ := ctx.Value(openAIImageHTTPSizeAdmissionCtxKey{}).(bool)
	return enabled
}

// WithOpenAIImageSizePolicyProbe is an internal administrator diagnostic mode.
// It bypasses only the configured allowed set, never route interpretation.
func WithOpenAIImageSizePolicyProbe(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, openAIImageSizePolicyProbeCtxKey{}, true)
}

func openAIImageSizePolicyProbe(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	probe, _ := ctx.Value(openAIImageSizePolicyProbeCtxKey{}).(bool)
	return probe
}

func openAIImageSizeIsExplicit(size string) bool {
	return strings.TrimSpace(size) != "" && !strings.EqualFold(strings.TrimSpace(size), "auto")
}

// Routing classification deliberately does not change historical billing.
func classifyOpenAIImageRoutingTier(size string) (string, bool) {
	return ClassifyImageBillingTier(size)
}

func openAIImageHighestAllowedRank(account *Account) int {
	tiers := account.OpenAIImageSizeTiers()
	if tiers == nil {
		return 2
	}
	for rank := len(openAIImageSizeTierOrder) - 1; rank >= 0; rank-- {
		if slices.Contains(tiers, openAIImageSizeTierOrder[rank]) {
			return rank
		}
	}
	return 2
}

// WithOpenAIImageSizeRouting 记录生图请求的尺寸参数，OpenAI 选号据此按账号尺寸档位分流。
func WithOpenAIImageSizeRouting(ctx context.Context, size string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx = context.WithValue(ctx, openAIImageSizeTaskCtxKey{}, (*OpenAIImageTask)(nil))
	return context.WithValue(ctx, openAIImageSizeRoutingCtxKey{}, strings.TrimSpace(size))
}

func openAIImageSizeRoutingFromContext(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}
	size, ok := ctx.Value(openAIImageSizeRoutingCtxKey{}).(string)
	return size, ok
}

type openAIImageSizeStickyAccountsCtxKey struct{}

// withOpenAIImageSizeStickyAccount 在未指定尺寸的选号轮次中标记请求已粘在 accountID 上
// （会话粘性、previous_response_id），档位偏好不约束这些账号；其他请求原样返回 ctx。
func withOpenAIImageSizeStickyAccount(ctx context.Context, accountID int64) context.Context {
	if ctx == nil || accountID <= 0 {
		return ctx
	}
	if pass, _ := ctx.Value(openAIImageSizePassCtxKey{}).(*openAIImageSizePass); pass == nil || pass.explicit || pass.tier != "" {
		return ctx
	}
	prev, _ := ctx.Value(openAIImageSizeStickyAccountsCtxKey{}).([]int64)
	if slices.Contains(prev, accountID) {
		return ctx
	}
	ids := make([]int64, len(prev), len(prev)+1)
	copy(ids, prev)
	return context.WithValue(ctx, openAIImageSizeStickyAccountsCtxKey{}, append(ids, accountID))
}

func isOpenAIImageSizeStickyAccount(ctx context.Context, account *Account) bool {
	if ctx == nil || account == nil {
		return false
	}
	ids, _ := ctx.Value(openAIImageSizeStickyAccountsCtxKey{}).([]int64)
	return slices.Contains(ids, account.ID)
}

// openAIImageSizePass 是一轮选号的尺寸档位约束。
type openAIImageSizePass struct {
	// tier marks explicit requests; rank is then the highest allowed 1K/2K/4K bucket.
	// An unclassified non-empty request is still explicit and resolved per route.
	tier     string
	explicit bool
	// rank is the explicit maximum-allowed bucket or the existing auto preference.
	// Only auto requests can preserve ordinary sticky preference across ranks.
	rank int
	// queuedIDs are already checked wait candidates in this request-local scan.
	queuedIDs map[int64]struct{}
	// nextRank 是本轮排除过的后续层级中最小的一级；为 openAIImageSizePreferenceRanks 时后续各轮没有候选。
	nextRank atomic.Int32
	// Recover repository errors hidden by legacy pointer-only recheck helpers.
	scanErr atomic.Pointer[error]
}

func (p *openAIImageSizePass) noteLaterRank(rank int) {
	for {
		current := p.nextRank.Load()
		if int32(rank) >= current || p.nextRank.CompareAndSwap(current, int32(rank)) {
			return
		}
	}
}

// openAIImageSizePreferenceRanks 是未指定尺寸请求的选号层级数，见 openAIImageSizePreferenceRank。
const openAIImageSizePreferenceRanks = 4

// openAIImageSizePreferenceRank 返回账号在未指定尺寸请求中的偏好层级：
// 不限档位为 0，允许 4K 为 1，允许 2K（不含 4K）为 2，仅 1K 为 3。
func openAIImageSizePreferenceRank(tiers []string) int {
	switch {
	case tiers == nil:
		return 0
	case slices.Contains(tiers, ImageBillingSize4K):
		return 1
	case slices.Contains(tiers, ImageBillingSize2K):
		return 2
	default:
		return 3
	}
}

// openAIImageSizeVetoReason 判定账号是否被当前选号轮次的尺寸档位约束排除。
func openAIImageSizeVetoReason(ctx context.Context, account *Account) (bool, string) {
	if ctx == nil || account == nil || !account.IsOpenAI() {
		return false, ""
	}
	pass, _ := ctx.Value(openAIImageSizePassCtxKey{}).(*openAIImageSizePass)
	if pass == nil {
		reason := openAIImageSizeHardVetoReason(ctx, account)
		return reason != "", reason
	}
	if reason := openAIImageSizeHardVetoReason(ctx, account); reason != "" {
		return true, reason
	}
	tiers := account.OpenAIImageSizeTiers()
	if _, queued := pass.queuedIDs[account.ID]; queued {
		return true, "image_size_scan_excluded"
	}
	if pass.explicit {
		if openAIImageHighestAllowedRank(account) != pass.rank {
			return true, "image_size_bucket_mismatch"
		}
		return false, ""
	}
	if pass.tier != "" {
		if account.SupportsOpenAIImageSizeTier(pass.tier) {
			return false, ""
		}
		return true, openAIImageSizeTierUnsupportedReason
	}
	if isOpenAIImageSizeStickyAccount(ctx, account) {
		return false, ""
	}
	rank := openAIImageSizePreferenceRank(tiers)
	if rank == pass.rank {
		return false, ""
	}
	if rank > pass.rank {
		pass.noteLaterRank(rank)
	}
	return true, "image_size_preference_mismatch"
}

// openAIImageSizeRoutingUsesPreference reports only omitted or genuine auto requests.
func openAIImageSizeRoutingUsesPreference(ctx context.Context) bool {
	size, ok := openAIImageSizeRoutingFromContext(ctx)
	if !ok {
		return false
	}
	return !openAIImageSizeIsExplicit(size)
}

// openAIImageSizeSpilloverPass 报告本轮是否在较早轮次只拿到排队结果之后进行。这些轮次选号时不写会话粘性绑定，
// 抢到槽位后由 bindOpenAIImageSizeSpilloverAccount 处理绑定。
func openAIImageSizeSpilloverPass(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	pass, _ := ctx.Value(openAIImageSizePassCtxKey{}).(*openAIImageSizePass)
	return pass != nil && len(pass.queuedIDs) > 0
}

// bindOpenAIImageSizeSpilloverAccount 处理溢出轮次抢到槽位的选号结果的会话粘性绑定：会话仍绑定在首轮选号前的
// 账号 initialAccountID 上时保留该绑定，溢出选中的账号只服务本次请求；首轮选号前没有绑定，或绑定已在选号过程中
// 被清除、改写时，绑定选中的账号。选号结果带利润门时由 handler 在终检通过后绑定，会话保留守护父账号绑定时不改写，
// 这两种情况这里都不绑定。
func (s *OpenAIGatewayService) bindOpenAIImageSizeSpilloverAccount(ctx context.Context, groupID *int64, sessionHash string, initialAccountID int64, selection *AccountSelectionResult) {
	if strings.TrimSpace(sessionHash) == "" || selection == nil || selection.Account == nil || selection.Account.ID <= 0 {
		return
	}
	if selection.ProfitGateActive() || openAIImageHTTPSizeAdmission(ctx) || preserveOpenAIGuardianParentBinding(ctx, sessionHash) {
		return
	}
	if initialAccountID > 0 {
		if current, err := s.getStickySessionAccountID(ctx, groupID, sessionHash); err == nil && current == initialAccountID {
			selection.preserveStickyBinding = true
			return
		}
	}
	selection.preserveStickyBinding = false
	_ = s.bindOpenAIStickySessionDuringSelection(ctx, groupID, sessionHash, selection.Account.ID)
}

type openAIAccountSelectFunc func(ctx context.Context) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error)

// selectOpenAIAccountByImageSizePasses preserves auto preferences and scans
// explicit requests by highest-allowed 1K/2K/4K bucket. An explicit bucket is
// exhausted before promotion; the first compatible wait is retained while
// later candidates are tried for an immediately usable slot.
func selectOpenAIAccountByImageSizePasses(ctx context.Context, selectFn openAIAccountSelectFunc) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	size, ok := openAIImageSizeRoutingFromContext(ctx)
	if !ok {
		return selectFn(ctx)
	}
	// A nested legacy/public selector consumes the outer pass, not a second scan.
	if pass, _ := ctx.Value(openAIImageSizePassCtxKey{}).(*openAIImageSizePass); pass != nil {
		return selectFn(ctx)
	}
	explicit := openAIImageSizeIsExplicit(size)
	tier, _ := classifyOpenAIImageRoutingTier(size)
	ranks := openAIImageSizePreferenceRanks
	var probeBudget *openAISelectionProbeBudget
	if explicit {
		ranks = len(openAIImageSizeTierOrder)
		probeBudget = newOpenAISelectionProbeBudget()
		probeBudget.deduplicate = true
		probeBudget.enableLimit()
		ctx = context.WithValue(ctx, openAIImageSizeProbeBudgetCtxKey{}, probeBudget)
	}
	start := time.Now()
	var (
		waiting         *AccountSelectionResult
		waitingDecision OpenAIAccountScheduleDecision
		lastDecision    OpenAIAccountScheduleDecision
		lastErr         error
	)
	queuedIDs := make(map[int64]struct{})
	finish := func(selection *AccountSelectionResult, decision OpenAIAccountScheduleDecision, err error) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
		decision.LatencyMs = time.Since(start).Milliseconds()
		if selection == nil && err == nil {
			err = ErrNoAvailableAccounts
		}
		return selection, decision, err
	}
	for rank := 0; rank < ranks; {
		if err := ctx.Err(); err != nil {
			return finish(nil, lastDecision, err)
		}
		// Each context owns an immutable exclusion snapshot. Wait callbacks must
		// never observe the scanner's subsequently added accounts or bucket.
		pass := &openAIImageSizePass{tier: tier, explicit: explicit, rank: rank, queuedIDs: cloneExcludedAccountIDs(queuedIDs)}
		pass.nextRank.Store(openAIImageSizePreferenceRanks)
		selection, decision, err := selectFn(context.WithValue(ctx, openAIImageSizePassCtxKey{}, pass))
		if cancelErr := ctx.Err(); cancelErr != nil {
			releaseOpenAIAccountSelection(selection)
			return finish(nil, decision, cancelErr)
		}
		if scanErr := pass.scanErr.Load(); scanErr != nil {
			releaseOpenAIAccountSelection(selection)
			return finish(nil, decision, *scanErr)
		}
		switch {
		case err == nil && selection != nil && selection.Account != nil:
			pinnedResponse, _ := ctx.Value(openAIImageSizeNonMovableResponseCtxKey{}).(bool)
			if selection.Acquired || selection.WaitPlan == nil || (pinnedResponse && decision.StickyPreviousHit) {
				return finish(selection, decision, nil)
			}
			if waiting == nil {
				waiting, waitingDecision = selection, decision
			}
			if _, repeated := queuedIDs[selection.Account.ID]; repeated {
				return finish(waiting, waitingDecision, nil)
			}
			queuedIDs[selection.Account.ID] = struct{}{}
			if explicit {
				if probeBudget.acquireExhausted() || probeBudget.rechecks >= openAIAccountSelectionProbeLimit {
					return finish(waiting, waitingDecision, nil)
				}
				continue
			} // Exhaust this bucket before moving upward.
		case err != nil && !errors.Is(err, ErrNoAvailableAccounts) && !errors.Is(err, ErrNoAvailableCompactAccounts):
			return finish(nil, decision, err)
		default:
			lastDecision, lastErr = decision, err
		}
		if explicit {
			if probeBudget.acquireExhausted() || probeBudget.rechecks >= openAIAccountSelectionProbeLimit {
				if waiting != nil {
					return finish(waiting, waitingDecision, nil)
				}
				return finish(nil, lastDecision, lastErr)
			}
			rank++
		} else {
			rank = int(pass.nextRank.Load())
		}
	}
	if waiting != nil {
		return finish(waiting, waitingDecision, nil)
	}
	return finish(nil, lastDecision, lastErr)
}

// OpenAIImageSizeTierUnsupported statically checks otherwise compatible routes,
// ignoring load, cooldown, scan exclusions and bucket preferences. It returns a
// tier (or invalid_size) only when every applicable route rejects the size;
// repository failures and an empty compatible pool remain inconclusive.
func (s *OpenAIGatewayService) OpenAIImageSizeTierUnsupported(
	ctx context.Context,
	groupID *int64,
	requestedModel string,
	size string,
	requiredCapability OpenAIEndpointCapability,
	requiredImageCapability OpenAIImagesCapability,
) (string, bool) {
	if original, active := openAIImageSizeRoutingFromContext(ctx); active {
		size = original
	}
	tier, ok := classifyOpenAIImageRoutingTier(size)
	if !ok {
		switch strings.ToUpper(strings.TrimSpace(size)) {
		case "1.5K":
			tier, ok = ImageBillingSize2K, true
		case "3K":
			tier, ok = ImageBillingSize4K, true
		}
	}
	if s == nil || s.accountRepo == nil {
		return "", false
	}
	if requirements := imageSchedulingRequirements(ctx); requirements != nil && strings.TrimSpace(requirements.ChannelMappedModel) != "" {
		requestedModel = requirements.ChannelMappedModel
	}
	requestedModel = strings.TrimSpace(requestedModel)
	queryGroupID := groupID
	includeGrouped := false
	if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple {
		queryGroupID = nil
		includeGrouped = true
	}
	accounts, err := s.accountRepo.ListModelAvailabilityCandidates(ctx, queryGroupID, []string{PlatformOpenAI}, includeGrouped)
	if err != nil {
		return "", false
	}
	hasModelSupport := false
	hasInvalidSize := false
	rejectedTier := ""
	notePolicyRejection := func(err error) {
		var policyErr *openAIImageSizePolicyError
		if rejectedTier == "" && errors.As(err, &policyErr) {
			rejectedTier = policyErr.tier
		}
	}
	requirements := imageSchedulingRequirements(ctx)
	if requirements == nil && ctx != nil {
		if task, _ := ctx.Value(openAIImageSizeTaskCtxKey{}).(*OpenAIImageTask); task != nil {
			requirements = NewOpenAIImageSchedulingRequirements(task, requestedModel, false, nil)
		}
	}
	diagnosticCtx := WithOpenAIImageSizeRouting(withoutOpenAIImageSizePass(ctx), size)
	for i := range accounts {
		account, _, resolveErr := s.resolveOpenAIExcelSchedulingAccountWithReason(diagnosticCtx, &accounts[i])
		if resolveErr != nil || account == nil {
			return "", false
		}
		if requestedModel != "" && !account.IsModelSupported(requestedModel) {
			continue
		}
		if !accountSupportsOpenAICapabilities(account, requiredCapability, requiredImageCapability) {
			continue
		}
		if requirements != nil {
			local := *requirements
			local.ExcludedRoutes = nil
			if local.Task != nil && local.Task.Downstream == OpenAIImageProtocolChatCompletions && account.IsOpenAIApiKey() && account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityChatCompletions) && !account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityResponsesNative) {
				if sizeErr := ValidateOpenAIImageSizeForAccount(diagnosticCtx, account, local.Task, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolChatCompletions}); sizeErr == nil {
					return "", false
				} else if IsOpenAIImageSizePolicyRejection(sizeErr) {
					hasModelSupport = true
					notePolicyRejection(sizeErr)
				} else {
					hasInvalidSize = true
				}
				continue
			}
			_, reason := evaluateOpenAIImageAccount(&local, account, func(route OpenAIImageRouteDiagnostic) {
				if route.Reason == openAIImageSizeTierUnsupportedReason {
					// Keep the route's interpreted request tier separate from its
					// generation tier; a hint-only route can reject the former.
					notePolicyRejection(validateOpenAIImageSizePolicy(account, route.RequestSizeTier, route.GenerationSizeTier))
				}
			})
			if reason == "" {
				return "", false
			}
			if reason == "image_size_invalid" {
				hasInvalidSize = true
				continue
			}
			if reason != openAIImageSizeTierUnsupportedReason {
				continue
			}
			hasModelSupport = true
			continue
		}
		plan := openAIImageSizeNativePlan(diagnosticCtx, account)
		resolved, requestTier, sizeErr := resolveOpenAIImageRouteSize(account, nil, plan, size)
		if sizeErr != nil {
			hasInvalidSize = true
			continue
		}
		hasModelSupport = true
		if err := validateOpenAIImageSizePolicy(account, requestTier, resolved.ImageGenerationSizeTier); err == nil {
			return "", false
		} else {
			notePolicyRejection(err)
		}
	}
	if !hasModelSupport && hasInvalidSize {
		return openAIImageSizeInvalidDiagnostic, true
	}
	if rejectedTier != "" {
		tier = rejectedTier
	}
	return tier, hasModelSupport
}

// OpenAIImageSizeTierUnsupportedMessage 是分组缺少某尺寸档位账号时返回给客户端的错误信息。
func OpenAIImageSizeTierUnsupportedMessage(size string, tier string) string {
	if tier == openAIImageSizeInvalidDiagnostic {
		return fmt.Sprintf("Image size %q cannot be interpreted by any compatible image route", strings.TrimSpace(size))
	}
	return fmt.Sprintf("Image size %q (%s tier) is not supported by any account in this group", strings.TrimSpace(size), tier)
}

// OpenAIResponsesImageRequestSize 返回 Responses 请求生图工具声明的尺寸，工具未声明时取顶层 size。
func OpenAIResponsesImageRequestSize(body []byte) string {
	cfg, _ := resolveOpenAIResponsesImageBillingConfigDetailedFromBody(body, "")
	return cfg.InputSize
}

// resolveOpenAIImageRouteSize is deliberately a small explicit dispatch over
// existing protocols. It performs no I/O and shares provider normalization.
func resolveOpenAIImageRouteSize(account *Account, task *OpenAIImageTask, plan OpenAIImageRoutePlan, requestedSize string) (OpenAIImageRoutePlan, string, error) {
	if account == nil {
		return plan, "", fmt.Errorf("image size route requires an account")
	}
	requestTier, requestKnown := classifyOpenAIImageRoutingTier(requestedSize)
	sentSize := requestedSize
	if task != nil {
		sentSize = task.Size
		plan.ImageRequestModel = resolveOpenAIImageTaskRequestModel(task)
		plan.ImageMappedModel = account.GetMappedModel(plan.ImageRequestModel)
	}
	plan.ImageGenerationSizeTier = ""
	plan.ImageSizeResolved = true
	switch plan.Upstream {
	case OpenAIImageProtocolBackend:
		plan.ImageSizeProfile = string(plan.Upstream)
		// Prompt hints are not evidence of the generation resolution.
	case OpenAIImageProtocolExcel:
		plan.ImageSizeProfile = string(plan.Upstream)
		if !requestKnown && openAIImageSizeIsExplicit(requestedSize) {
			// Excel's prompt-size grammar accepts arbitrary-precision positive
			// dimensions. Preserve that grammar; billing's machine-int parser is
			// not a technical limit on an Excel prompt hint.
			if _, err := normalizeExcelImageSize(requestedSize); err == nil {
				width, height, _ := strings.Cut(requestedSize, "x")
				w, wok := new(big.Int).SetString(width, 10)
				h, hok := new(big.Int).SetString(height, 10)
				if wok && hok && w.Sign() > 0 && h.Sign() > 0 {
					requestTier, requestKnown = ImageBillingSize4K, true
					if w.Cmp(big.NewInt(1024)) <= 0 && h.Cmp(big.NewInt(1024)) <= 0 {
						requestTier = ImageBillingSize1K
					} else if w.Cmp(big.NewInt(2048)) <= 0 && h.Cmp(big.NewInt(2048)) <= 0 {
						requestTier = ImageBillingSize2K
					}
				}
			}
		}
	case OpenAIImageProtocolFireFly:
		plan.ImageSizeProfile = "firefly"
		if openAIImageSizeIsExplicit(sentSize) {
			if _, _, valid := parseImageBillingDimensions(sentSize); !valid {
				if _, alias := classifyOpenAIImageRoutingTier(sentSize); !alias {
					return plan, "", fmt.Errorf("invalid image size for firefly: %q", sentSize)
				}
			}
		}
		parsed := &OpenAIImagesRequest{Size: sentSize}
		size := resolveFireFlyImageSize(parsed)
		plan.ImageGenerationSizeTier, _ = classifyOpenAIImageRoutingTier(fmt.Sprintf("%dx%d", size.Width, size.Height))
	case OpenAIImageProtocolImages:
		plan.ImageSizeProfile = "native_images"
		if account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilitySeedream) {
			plan.ImageSizeProfile = "seedream"
			switch strings.ToUpper(strings.TrimSpace(requestedSize)) {
			case "1.5K":
				requestTier, requestKnown = ImageBillingSize2K, true
			case "3K":
				requestTier, requestKnown = ImageBillingSize4K, true
			}
			fields := map[string]any{}
			if task != nil {
				parsed := task.ToImagesRequest()
				var err error
				fields, err = seedreamRequestFields(parsed)
				if err != nil {
					return plan, "", err
				}
				if _, exists := fields["size"]; !exists && parsed.ExplicitSize {
					fields["size"] = parsed.Size
				}
				// Responses payloads are rebuilt from canonical options.
				if task.Downstream == OpenAIImageProtocolResponses {
					fields = map[string]any{}
					if parsed.ExplicitSize {
						fields["size"] = parsed.Size
					}
				}
			} else if openAIImageSizeIsExplicit(sentSize) {
				fields["size"] = sentSize
			}
			model := ""
			if task != nil {
				model = account.GetMappedModel(resolveOpenAIImageTaskRequestModel(task))
			}
			normalizeSeedreamImageSizeFields(fields, model)
			if normalized, ok := fields["size"].(string); ok {
				switch strings.ToUpper(normalized) {
				case "1.5K":
					plan.ImageGenerationSizeTier = ImageBillingSize2K
				case "3K":
					plan.ImageGenerationSizeTier = ImageBillingSize4K
				default:
					plan.ImageGenerationSizeTier, _ = classifyOpenAIImageRoutingTier(normalized)
				}
			}
		} else {
			plan.ImageGenerationSizeTier, _ = classifyOpenAIImageRoutingTier(sentSize)
		}
	case OpenAIImageProtocolResponses, OpenAIImageProtocolChatCompletions:
		plan.ImageSizeProfile = "native_" + string(plan.Upstream)
		plan.ImageGenerationSizeTier, _ = classifyOpenAIImageRoutingTier(sentSize)
	default:
		return plan, "", fmt.Errorf("internal image route size profile missing: %q", plan.Upstream)
	}
	if openAIImageSizeIsExplicit(requestedSize) && !requestKnown {
		return plan, "", fmt.Errorf("invalid image size for %s: %q", plan.ImageSizeProfile, requestedSize)
	}
	return plan, requestTier, nil
}

// OpenAIImageSizeRequestError is a pool-wide, statically verified request
// rejection. Candidate-local policy failures are not promoted to this type.
type OpenAIImageSizeRequestError struct{ Size, Tier string }

func (e *OpenAIImageSizeRequestError) Error() string {
	return OpenAIImageSizeTierUnsupportedMessage(e.Size, e.Tier)
}
func (e *OpenAIImageSizeRequestError) Unwrap() error { return ErrNoAvailableAccounts }

func OpenAIImageSizeRequestErrorDetail(err error) (string, bool) {
	var requestErr *OpenAIImageSizeRequestError
	if errors.As(err, &requestErr) {
		return requestErr.Error(), true
	}
	return "", false
}

type openAIImageSizePolicyError struct{ stage, tier string }

func (e *openAIImageSizePolicyError) Error() string {
	return fmt.Sprintf("%s: %s image size tier %s is not allowed", openAIImageSizeTierUnsupportedReason, e.stage, e.tier)
}

func IsOpenAIImageSizePolicyRejection(err error) bool {
	var policyErr *openAIImageSizePolicyError
	return errors.As(err, &policyErr)
}

// OpenAIImageSizeProbeCandidates supplies route samples, not new defaults.
// Every sample still needs the ordinary planner and dual policy validation.
func OpenAIImageSizeProbeCandidates(account *Account, plan OpenAIImageRoutePlan) []string {
	if account == nil || account.OpenAIImageSizeTiers() == nil {
		return nil
	}
	return []string{"1024x1024", "1536x1024", "3840x2160"}
}

func validateOpenAIImageSizePolicy(account *Account, requestTier, generatedTier string) error {
	if requestTier != "" && !account.SupportsOpenAIImageSizeTier(requestTier) {
		return &openAIImageSizePolicyError{stage: "requested", tier: requestTier}
	}
	if generatedTier != "" && !account.SupportsOpenAIImageSizeTier(generatedTier) {
		return &openAIImageSizePolicyError{stage: "generated", tier: generatedTier}
	}
	return nil
}

// ResolveOpenAIImageHTTPToolRoutePlan follows the existing native forwarding
// protocol decision without manufacturing a dedicated image task.
func (s *OpenAIGatewayService) ResolveOpenAIImageHTTPToolRoutePlan(ctx context.Context, account *Account, downstream OpenAIImageProtocol, body []byte, defaultMappedModel string) OpenAIImageRoutePlan {
	plan := OpenAIImageRoutePlan{Downstream: downstream, Upstream: downstream, ImageRequestModel: gjson.GetBytes(body, "model").String(), ImageDefaultMappedModel: defaultMappedModel}
	if account == nil {
		return plan
	}
	plan.ImageMappedModel = resolveOpenAIForwardModel(account, plan.ImageRequestModel, defaultMappedModel)
	switch {
	case account.IsBasispointsExcelShadow():
		plan.Upstream = OpenAIImageProtocolExcel
		if forced := openAIForcedImageToolTaskFromContext(ctx); forced != nil {
			plan.ImageRequestModel = resolveOpenAIImageTaskRequestModel(forced)
			plan.ImageMappedModel = account.GetMappedModel(plan.ImageRequestModel)
			plan.ImageDefaultMappedModel = ""
		}
		if openAIImageGenerationToolModeFromContext(ctx) == OpenAIImageGenerationToolOptional {
			plan.ImageSizeProfile = "text_without_image"
		}
	case account.IsOpenAIFireFly():
		plan.Upstream = OpenAIImageProtocolFireFly
	case account.IsOpenAIOAuth():
		plan.Upstream = OpenAIImageProtocolResponses
	case account.IsOpenAIApiKey():
		inbound := APIProtocolResponses
		if downstream == OpenAIImageProtocolChatCompletions {
			inbound = APIProtocolChatCompletions
		}
		protocol := s.resolveUpstreamProtocolFor(ctx, account, inbound, upstreamRoutingModel(account, body, defaultMappedModel))
		switch protocol {
		case APIProtocolChatCompletions:
			plan.Upstream = OpenAIImageProtocolChatCompletions
		case APIProtocolResponses:
			plan.Upstream = OpenAIImageProtocolResponses
		default:
			plan.Upstream = OpenAIImageProtocol(protocol)
		}
	}
	return plan
}

// ValidateOpenAIImageSizeForAccount checks only immutable request facts and the
// supplied account snapshot. Preference buckets never become admission rules.
func ValidateOpenAIImageSizeForAccount(ctx context.Context, account *Account, task *OpenAIImageTask, plan OpenAIImageRoutePlan) error {
	size, active := openAIImageSizeRoutingFromContext(ctx)
	if task != nil {
		size, active = task.imageInputSize(), true
	}
	if !active {
		return nil
	}
	if task == nil && account != nil && account.IsBasispointsExcelShadow() && openAIImageGenerationToolModeFromContext(ctx) == OpenAIImageGenerationToolOptional {
		return nil
	}
	resolved, tier, err := resolveOpenAIImageRouteSize(account, task, plan, size)
	if err != nil {
		return err
	}
	if openAIImageSizePolicyProbe(ctx) {
		return nil
	}
	return validateOpenAIImageSizePolicy(account, tier, resolved.ImageGenerationSizeTier)
}

func openAIImageSizeNativePlan(ctx context.Context, account *Account) OpenAIImageRoutePlan {
	protocol := OpenAIImageProtocolResponses
	switch {
	case account.IsBasispointsExcelShadow():
		protocol = OpenAIImageProtocolExcel
	case account.IsOpenAIFireFly():
		protocol = OpenAIImageProtocolFireFly
	case isOpenAIBackendImageAdmissionRequest(ctx, account):
		protocol = OpenAIImageProtocolBackend
	case OpenAIImagesEndpointFromContext(ctx):
		protocol = OpenAIImageProtocolImages
	}
	return OpenAIImageRoutePlan{Upstream: protocol}
}

func openAIImageSizeHardVetoReason(ctx context.Context, account *Account) string {
	if _, active := openAIImageSizeRoutingFromContext(ctx); !active {
		return ""
	}
	if requirements := imageSchedulingRequirements(ctx); requirements != nil {
		_, reason := evaluateOpenAIImageAccount(requirements, account, nil)
		return reason
	}
	if err := ValidateOpenAIImageSizeForAccount(ctx, account, nil, openAIImageSizeNativePlan(ctx, account)); err != nil {
		if strings.Contains(err.Error(), openAIImageSizeTierUnsupportedReason) {
			return openAIImageSizeTierUnsupportedReason
		}
		return "image_size_invalid"
	}
	return ""
}

func withoutOpenAIImageSizePass(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, openAIImageSizePassCtxKey{}, (*openAIImageSizePass)(nil))
}

func openAIImageSizeAdmissionContext(ctx context.Context) context.Context {
	ctx = withoutOpenAIImageSizePass(ctx)
	if requirements := imageSchedulingRequirements(ctx); requirements != nil {
		local := *requirements
		local.Task = cloneOpenAIImageTask(requirements.Task)
		local.ExcludedRoutes = make(map[OpenAIImageProtocol]map[int64]struct{}, len(requirements.ExcludedRoutes))
		for protocol, ids := range requirements.ExcludedRoutes {
			local.ExcludedRoutes[protocol] = cloneExcludedAccountIDs(ids)
		}
		ctx = context.WithValue(ctx, openAIImageSchedulingContextKey{}, &local)
	}
	return ctx
}

func recordOpenAIImageSizeScanError(ctx context.Context, err error) error {
	if ctx != nil && err != nil && !errors.Is(err, ErrAccountNotFound) {
		if pass, _ := ctx.Value(openAIImageSizePassCtxKey{}).(*openAIImageSizePass); pass != nil && pass.explicit {
			pass.scanErr.CompareAndSwap(nil, &err)
		}
	}
	return err
}

// Legacy branches and their ordinary sticky path use the same finite request
// budget as the load scheduler. Without an explicit size scan this is the
// existing slot acquisition, unchanged.
func (s *OpenAIGatewayService) tryAcquireOpenAIImageSizeBudgetedSlot(ctx context.Context, accountID int64, maxConcurrency int) (*AcquireResult, error) {
	if budget, _ := ctx.Value(openAIImageSizeProbeBudgetCtxKey{}).(*openAISelectionProbeBudget); budget != nil && s.concurrencyService != nil && maxConcurrency > 0 {
		if (budget.deduplicate && budget.wasAttempted(accountID)) || !budget.recordAcquire(accountID) {
			return &AcquireResult{}, nil
		}
	}
	return s.tryAcquireAccountSlot(ctx, accountID, maxConcurrency)
}

func openAIImageSizeSelectionBudget(ctx context.Context) *openAISelectionProbeBudget {
	if ctx != nil {
		if budget, _ := ctx.Value(openAIImageSizeProbeBudgetCtxKey{}).(*openAISelectionProbeBudget); budget != nil {
			return budget
		}
	}
	return newOpenAISelectionProbeBudget()
}

func openAIImageSizeScanExclusions(ctx context.Context, excluded map[int64]struct{}) map[int64]struct{} {
	if ctx == nil {
		return excluded
	}
	pass, _ := ctx.Value(openAIImageSizePassCtxKey{}).(*openAIImageSizePass)
	if pass == nil || len(pass.queuedIDs) == 0 {
		return excluded
	}
	merged := cloneExcludedAccountIDs(excluded)
	if merged == nil {
		merged = make(map[int64]struct{}, len(pass.queuedIDs))
	}
	for id := range pass.queuedIDs {
		merged[id] = struct{}{}
	}
	return merged
}

func openAIImageSizeTemporarilySkipped(ctx context.Context, account *Account) bool {
	if ctx == nil || account == nil {
		return false
	}
	pass, _ := ctx.Value(openAIImageSizePassCtxKey{}).(*openAIImageSizePass)
	if pass == nil {
		return false
	}
	if _, skipped := pass.queuedIDs[account.ID]; skipped {
		return true
	}
	return pass.explicit && openAIImageHighestAllowedRank(account) != pass.rank
}

func openAIImageAdmissionGroupsUnchanged(selected, latest *Account) bool {
	groups := func(account *Account) map[int64]struct{} {
		ids := make(map[int64]struct{}, len(account.GroupIDs))
		for _, id := range account.GroupIDs {
			ids[id] = struct{}{}
		}
		for _, group := range account.Groups {
			if group != nil {
				ids[group.ID] = struct{}{}
			}
		}
		for _, group := range account.AccountGroups {
			ids[group.GroupID] = struct{}{}
		}
		return ids
	}
	oldGroups := groups(selected)
	if len(oldGroups) == 0 {
		return true
	}
	newGroups := groups(latest)
	if len(oldGroups) != len(newGroups) {
		return false
	}
	for id := range oldGroups {
		if _, present := newGroups[id]; !present {
			return false
		}
	}
	return true
}

// RecheckOpenAIImageAdmission reads one authoritative operational snapshot (two
// objects for Excel), then shares it across health, credits, profit and size.
// Callers own releasing the selected slots and applying existing retry rules.
func (s *OpenAIGatewayService) RecheckOpenAIImageAdmission(ctx context.Context, selected *Account, task *OpenAIImageTask, plan OpenAIImageRoutePlan) (*Account, error) {
	if selected == nil {
		return nil, fmt.Errorf("image admission account is required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var latest *Account
	var err error
	if selected.IsBasispointsExcelShadow() {
		latest, err = s.recheckExcelSelectionForAdmission(withoutOpenAIImageSizePass(ctx), selected, selected.Concurrency)
	} else {
		latest, err = s.finalRecheckOpenAIAccountWithError(ctx, selected)
	}
	if err != nil {
		return nil, err
	}
	if latest == nil {
		return nil, ErrAccountNotFound
	}
	if latest.ID != selected.ID || latest.Platform != selected.Platform || latest.Type != selected.Type || latest.ResourceAccountID() != selected.ResourceAccountID() {
		return nil, fmt.Errorf("image admission route identity changed")
	}
	if !openAIImageAdmissionGroupsUnchanged(selected, latest) {
		return nil, fmt.Errorf("image admission group membership changed")
	}
	if !selected.IsBasispointsExcelShadow() {
		oldPoolConfig, oldPool := selected.EffectiveProxyPoolConfig()
		newPoolConfig, newPool := latest.EffectiveProxyPoolConfig()
		if !sameFireFlyProxy(selected.ProxyID, latest.ProxyID) || oldPool != newPool || oldPoolConfig != newPoolConfig || !sameExcelAdmissionProxy(selected.Proxy, latest.Proxy) || (latest.Concurrency > 0 && selected.Concurrency > latest.Concurrency) {
			return nil, fmt.Errorf("image admission resource identity changed")
		}
	}
	checkCtx := withoutOpenAIImageSizePass(ctx)
	admissionCheck := resolveOpenAIAccountAdmissionCheck(checkCtx, latest)
	constrainedChat := task != nil && task.Downstream == OpenAIImageProtocolChatCompletions && ComputeFireFlyImageConstraintsForTask(task).Avoid
	backendImage := !constrainedChat && (plan.Upstream == OpenAIImageProtocolBackend || isOpenAIBackendImageAdmissionRequest(checkCtx, latest))
	if backendImage {
		admissionCheck = isOpenAIBackendImageAccountAdmissionEligible
	} else if constrainedChat {
		// Constrained Chat image forwarding retains its existing text-quota
		// admission even when that request ultimately uses the backend route.
		admissionCheck = isOpenAIDefaultAccountAdmissionEligible
	}
	if err := validateAccountWaitPlanSnapshot(latest.ID, latest, nil, admissionCheck); err != nil {
		return nil, err
	}
	if !backendImage && !openAICodexCreditsAdmissionAllowed(checkCtx, latest, false, time.Now()) {
		return nil, fmt.Errorf("image admission credits unavailable")
	}
	if vetoed, reason := openAIProfitControlVetoReason(checkCtx, latest); vetoed {
		return nil, fmt.Errorf("%w: %s", ErrOpenAIImageAdmissionProfitVeto, reason)
	}
	if task != nil {
		local := cloneOpenAIImageTask(task)
		if plan.ImageRequestModel != "" {
			local.RequestModel = plan.ImageRequestModel
		} else if requirements := imageSchedulingRequirements(ctx); requirements != nil && strings.TrimSpace(requirements.ChannelMappedModel) != "" {
			local.RequestModel = requirements.ChannelMappedModel
		}
		model := resolveOpenAIImageTaskRequestModel(local)
		mappedModel := func(account *Account) string {
			if plan.ImageDefaultMappedModel != "" || plan.Upstream == OpenAIImageProtocolChatCompletions {
				return resolveOpenAIForwardModel(account, model, plan.ImageDefaultMappedModel)
			}
			return account.GetMappedModel(model)
		}
		if mappedModel(selected) != mappedModel(latest) || (plan.ImageMappedModel != "" && plan.ImageMappedModel != mappedModel(latest)) {
			return nil, fmt.Errorf("image admission mapped model changed")
		}
		// Dedicated HTTP Chat image forwarding owns a chat-only passthrough
		// branch outside the protocol planner. Recheck that branch in both
		// directions before returning a fresh account to the handler.
		if local.Downstream == OpenAIImageProtocolChatCompletions && latest.IsOpenAIApiKey() &&
			IsOpenAIAPIKeyChatCompletionsOnlyUpstream(latest) != (plan.Upstream == OpenAIImageProtocolChatCompletions) {
			return nil, fmt.Errorf("image admission route changed")
		}
		input := OpenAIImageRoutePlanInput{Task: cloneOpenAIImageTask(local), Account: latest, ForceBackend: plan.Upstream == OpenAIImageProtocolBackend, ResponsesImagesFallback: local.Downstream == OpenAIImageProtocolResponses && plan.Upstream == OpenAIImageProtocolImages}
		currentPlan, planErr := PlanOpenAIImageRoute(input)
		if plan.Upstream == OpenAIImageProtocolChatCompletions && local.Downstream == OpenAIImageProtocolChatCompletions && IsOpenAIAPIKeyChatCompletionsOnlyUpstream(latest) {
			currentPlan, planErr = plan, nil
		}
		if planErr != nil {
			return nil, planErr
		}
		if currentPlan.Upstream != plan.Upstream || currentPlan.EndpointCapability != plan.EndpointCapability || currentPlan.APIKeyImagesEndpointCapability != plan.APIKeyImagesEndpointCapability {
			return nil, fmt.Errorf("image admission route changed")
		}
		if err := ValidateOpenAIImageSizeForAccount(checkCtx, latest, local, plan); err != nil {
			return nil, err
		}
	} else {
		if latest.IsBasispointsExcelShadow() && openAIImageGenerationToolModeFromContext(ctx) == OpenAIImageGenerationToolForced {
			forced := openAIForcedImageToolTaskFromContext(ctx)
			if forced == nil {
				return nil, fmt.Errorf("forced image tool task is required for Excel")
			}
			if _, planErr := planExcelImageRoute(cloneOpenAIImageTask(forced), latest); planErr != nil {
				return nil, planErr
			}
			if err := ValidateOpenAIImageSizeForAccount(checkCtx, latest, forced, plan); err != nil {
				return nil, err
			}
		}
		if plan.ImageRequestModel != "" {
			mapped := resolveOpenAIForwardModel(latest, plan.ImageRequestModel, plan.ImageDefaultMappedModel)
			if mapped != resolveOpenAIForwardModel(selected, plan.ImageRequestModel, plan.ImageDefaultMappedModel) || (plan.ImageMappedModel != "" && mapped != plan.ImageMappedModel) {
				return nil, fmt.Errorf("image admission mapped model changed")
			}
			if latest.IsOpenAIApiKey() && !latest.IsBasispointsExcelShadow() && !latest.IsOpenAIFireFly() {
				inbound := APIProtocolResponses
				if plan.Downstream == OpenAIImageProtocolChatCompletions {
					inbound = APIProtocolChatCompletions
				}
				protocol := s.resolveUpstreamProtocolFor(checkCtx, latest, inbound, mapped)
				if (protocol == APIProtocolResponses && plan.Upstream != OpenAIImageProtocolResponses) || (protocol == APIProtocolChatCompletions && plan.Upstream != OpenAIImageProtocolChatCompletions) {
					return nil, fmt.Errorf("image admission route changed")
				}
			}
		}
		if err := ValidateOpenAIImageSizeForAccount(checkCtx, latest, nil, plan); err != nil {
			return nil, err
		}
	}
	return latest, nil
}
