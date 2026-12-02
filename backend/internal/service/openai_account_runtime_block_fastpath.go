package service

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	openAIAccountStateUpdateTimeout       = 5 * time.Second
	openAIOAuth429FallbackCooldown        = 5 * time.Second
	openAIOAuth429RetryWindow             = 2 * time.Minute
	openAIOAuth429RetryDelay              = 500 * time.Millisecond
	openAIOAuth429MaxRetryDelay           = 8 * time.Second
	openAIOAuth429MaxAccountAttempts      = 3
	openAIStopSchedulingBridgeCooldown    = 2 * time.Minute
	openAIOAuth429StormWindow             = 10 * time.Second
	openAIOAuth429StormMaxAccountSwitches = 1
)

// OpenAIOAuth429FailoverState tracks the request-local follow-up budget after
// the first Grok OAuth 429. Once that 429 occurs, exactly one different account
// may be attempted; any failure from that follow-up account ends failover.
type OpenAIOAuth429FailoverState struct {
	grokOAuth429FollowupPending bool
}

type openAIOAuth429Disposition uint8

const (
	openAIOAuth429Transient openAIOAuth429Disposition = iota
	openAIOAuth429Quota5h
	openAIOAuth429Quota7d
	openAIOAuth429QuotaReset
)

// classifyOpenAIOAuth429 区分账号配额耗尽信号与普通瞬时 429。只有窗口达到
// 100% 或响应体明确给出 reset 时间时，才视为配额限流信号。
func classifyOpenAIOAuth429(headers http.Header, responseBody []byte) (openAIOAuth429Disposition, *time.Time) {
	if snapshot := ParseCodexRateLimitHeaders(headers); snapshot != nil {
		if normalized := snapshot.Normalize(); normalized != nil {
			if normalized.Used7dPercent != nil && *normalized.Used7dPercent >= 100 {
				if normalized.Reset7dSeconds != nil {
					now := time.Now()
					resetAt := now.Add(time.Duration(*normalized.Reset7dSeconds) * time.Second)
					return openAIOAuth429Quota7d, &resetAt
				}
				return openAIOAuth429Quota7d, nil
			}
			if normalized.Used5hPercent != nil && *normalized.Used5hPercent >= 100 {
				if normalized.Reset5hSeconds != nil {
					now := time.Now()
					resetAt := now.Add(time.Duration(*normalized.Reset5hSeconds) * time.Second)
					return openAIOAuth429Quota5h, &resetAt
				}
				return openAIOAuth429Quota5h, nil
			}
		}
	}
	if resetAt := calculateOpenAI429ResetTime(headers); resetAt != nil {
		return openAIOAuth429QuotaReset, resetAt
	}
	if resetUnix := parseOpenAIRateLimitResetTime(responseBody); resetUnix != nil {
		resetAt := time.Unix(*resetUnix, 0)
		return openAIOAuth429QuotaReset, &resetAt
	}
	return openAIOAuth429Transient, nil
}

func openAIAccountStateContext(ctx context.Context) (context.Context, context.CancelFunc) {
	base := context.Background()
	if ctx != nil {
		base = context.WithoutCancel(ctx)
	}
	return context.WithTimeout(withIntelligenceConditionEvent(base), openAIAccountStateUpdateTimeout)
}

func isOpenAIOAuthAccount(account *Account) bool {
	return account != nil && account.IsOpenAIOAuthLike()
}

func isGrokOAuthAccount(account *Account) bool {
	return account != nil && account.Platform == PlatformGrok && account.Type == AccountTypeOAuth
}

func isOpenAIAccount(account *Account) bool {
	return account != nil && (account.Platform == PlatformOpenAI || account.Platform == PlatformGrok)
}

type openAIAccountUpstreamErrorOutcome struct {
	shouldDisable              bool
	pendingOpenAIImageCooldown *pendingOpenAIImageCooldownEffect
}

type openAIImageIntentBoundary struct {
	known bool
	value bool
	// Only image failover constructors attach and consume the OAuth retry window.
	deferOAuth429Cooldown bool
}

func knownOpenAIImageIntent(value bool) openAIImageIntentBoundary {
	return openAIImageIntentBoundary{known: true, value: value}
}

func (intent openAIImageIntentBoundary) allowsImageSpecificClassification() bool {
	// Unknown intent preserves legacy image endpoint/body/model heuristics. An
	// authoritative false intent must suppress all image-specific side effects.
	return !intent.known || intent.value
}

type pendingOpenAIImageCooldownEffect struct {
	once             sync.Once
	resolved         atomic.Bool
	rateLimitService *RateLimitService
	account          *Account
	statusCode       int
	headers          http.Header
	responseBody     []byte
}

func newPendingOpenAIImageCooldownEffect(
	rateLimitService *RateLimitService,
	account *Account,
	statusCode int,
	headers http.Header,
	responseBody []byte,
) *pendingOpenAIImageCooldownEffect {
	if rateLimitService == nil || account == nil || account.Platform != PlatformOpenAI || !account.ShouldHandleErrorCode(statusCode) || !isOpenAIImageRateLimitError(statusCode, responseBody) {
		return nil
	}
	return &pendingOpenAIImageCooldownEffect{
		rateLimitService: rateLimitService,
		account:          account,
		statusCode:       statusCode,
		headers:          headers.Clone(),
		responseBody:     append([]byte(nil), responseBody...),
	}
}

func (p *pendingOpenAIImageCooldownEffect) finalize(ctx context.Context) {
	if p == nil {
		return
	}
	p.once.Do(func() {
		defer p.resolved.Store(true)
		stateCtx, cancel := openAIAccountStateContext(ctx)
		defer cancel()
		_ = p.rateLimitService.HandleOpenAIImageRateLimit(stateCtx, p.account, p.statusCode, p.headers, p.responseBody)
	})
}

func (p *pendingOpenAIImageCooldownEffect) discard() {
	if p == nil {
		return
	}
	p.once.Do(func() {
		p.resolved.Store(true)
	})
}

func (p *pendingOpenAIImageCooldownEffect) pending() bool {
	return p != nil && !p.resolved.Load()
}

// HasPendingOpenAIImageCooldown reports whether the handler still needs to
// finalize or discard a proxy-member-scoped image cooldown decision.
func (e *UpstreamFailoverError) HasPendingOpenAIImageCooldown() bool {
	return e != nil && e.pendingOpenAIImageCooldown.pending()
}

// FinalizePendingOpenAIImageCooldown persists the delayed image capability
// cooldown once. The update uses a detached bounded context and is best-effort.
func (e *UpstreamFailoverError) FinalizePendingOpenAIImageCooldown(ctx context.Context) {
	if e == nil {
		return
	}
	e.pendingOpenAIImageCooldown.finalize(ctx)
}

// DiscardPendingOpenAIImageCooldown resolves the delayed image cooldown without
// persistence. It races safely with FinalizePendingOpenAIImageCooldown.
func (e *UpstreamFailoverError) DiscardPendingOpenAIImageCooldown() {
	if e == nil {
		return
	}
	e.pendingOpenAIImageCooldown.discard()
}

func (e *UpstreamFailoverError) withOpenAIAccountUpstreamErrorOutcome(outcome openAIAccountUpstreamErrorOutcome) *UpstreamFailoverError {
	if e != nil && e.pendingOpenAIImageCooldown == nil {
		e.pendingOpenAIImageCooldown = outcome.pendingOpenAIImageCooldown
	}
	return e
}

// handleOpenAIAccountUpstreamError expects canonicalModel to be the model used
// for scheduling after applying account mapping exactly once.
func (s *OpenAIGatewayService) handleOpenAIAccountUpstreamError(ctx context.Context, account *Account, statusCode int, headers http.Header, responseBody []byte, canonicalModel ...string) bool {
	if account != nil && account.Platform == PlatformGrok && isGrokContentPolicyRejection(statusCode, responseBody) {
		return false
	}
	return s.handleOpenAIAccountUpstreamErrorOutcome(ctx, account, statusCode, headers, responseBody, false, canonicalModel...).shouldDisable
}

func (s *OpenAIGatewayService) handleOpenAIImageAccountUpstreamError(
	ctx context.Context,
	account *Account,
	statusCode int,
	headers http.Header,
	responseBody []byte,
	canonicalModel ...string,
) openAIAccountUpstreamErrorOutcome {
	return s.handleOpenAIAccountUpstreamErrorOutcomeWithImageIntent(
		ctx,
		account,
		statusCode,
		headers,
		responseBody,
		knownOpenAIImageIntent(true),
		true,
		canonicalModel...,
	)
}

func (s *OpenAIGatewayService) handleOpenAIAccountUpstreamErrorOutcome(
	ctx context.Context,
	account *Account,
	statusCode int,
	headers http.Header,
	responseBody []byte,
	deferProxyPoolImageCooldown bool,
	canonicalModel ...string,
) openAIAccountUpstreamErrorOutcome {
	return s.handleOpenAIAccountUpstreamErrorOutcomeWithImageIntent(
		ctx,
		account,
		statusCode,
		headers,
		responseBody,
		openAIImageIntentBoundary{},
		deferProxyPoolImageCooldown,
		canonicalModel...,
	)
}

func (s *OpenAIGatewayService) handleOpenAIAccountUpstreamErrorOutcomeWithImageIntent(
	ctx context.Context,
	account *Account,
	statusCode int,
	headers http.Header,
	responseBody []byte,
	imageIntent openAIImageIntentBoundary,
	deferProxyPoolImageCooldown bool,
	canonicalModel ...string,
) openAIAccountUpstreamErrorOutcome {
	var outcome openAIAccountUpstreamErrorOutcome
	// Any non-2xx upstream HTTP response means the model request was actually sent.
	// Keep this in the shared outcome path so image and proxy-pool callers retain
	// the same Ollama Cloud activity semantics as the legacy wrapper.
	if s != nil {
		scheduleOllamaCloudUsageActivity(s.deferredService, account)
		scheduleOpenCodeGoUsageActivity(s.deferredService, account)
	}
	// Capacity shedding describes this request, not account health. Keep the
	// account schedulable while the request-local retry budget handles recovery.
	if account != nil && account.Platform == PlatformOpenAI && isOpenAIRequestScopedCapacityShed("", responseBody) {
		// An explicit model-scoped rule overrides the default retry policy without
		// turning a request-level overload into an account-wide health failure.
		model := firstRequestedModel(canonicalModel)
		stateCtx, cancel := openAIAccountStateContext(ctx)
		defer cancel()
		ruleBody := openAICapacityShedRuleBody(responseBody)
		if s != nil && s.rateLimitService != nil && !ShouldRetryProxyPoolSwitchFailover(account, statusCode) {
			s.rateLimitService.observeIntelligenceCondition(stateCtx, account, statusCode, ruleBody, model)
		}
		if s != nil && s.rateLimitService != nil && model != "" && account.IsTempUnschedulableEnabled() &&
			(!account.IsPoolMode() || account.IsCustomErrorCodesEnabled()) {
			matches := matchTempUnschedulableRules(account, statusCode, ruleBody)
			if len(matches) > 0 && matches[0].rule.Scope == TempUnschedScopeModel {
				outcome.shouldDisable = s.rateLimitService.HandleTempUnschedulable(stateCtx, account, statusCode, ruleBody, model)
				return outcome
			}
		}
		return outcome
	}
	ctx = withOpenAICodex429BalanceState(ctx, nil)
	stateCtx, cancel := openAIAccountStateContext(ctx)
	defer cancel()
	if account != nil && account.Platform == PlatformOpenAI && isOpenAIHTTPUpstreamAccessStateError(statusCode, "", responseBody) {
		message := "OpenAI upstream account or workspace is unavailable"
		if upstreamMsg := strings.TrimSpace(extractUpstreamErrorMessage(responseBody)); upstreamMsg != "" {
			message = upstreamMsg
		}
		if s != nil && s.rateLimitService != nil {
			s.rateLimitService.handleAuthError(stateCtx, account, message)
		}
		if s != nil {
			s.BlockAccountScheduling(account, time.Time{}, "openai_access_state")
		}
		outcome.shouldDisable = true
		return outcome
	}

	if account != nil && account.Platform == PlatformOpenAI && isOpenAIContextWindowError("", responseBody) {
		return outcome
	}

	// Self-built images requests always carry a matching image_generation tool, so a
	// "tool choice not found in 'tools'" 400 means upstream revoked this account's
	// image capability. Gated on the self-built marker: passthrough clients control
	// their own tools/tool_choice and could otherwise poison a healthy account.
	if isOpenAIImagesSelfBuiltRequest(ctx) && isOpenAIImageCapabilityLossError(statusCode, responseBody) {
		if s != nil && s.rateLimitService != nil {
			_ = s.rateLimitService.HandleOpenAIImageCapabilityLoss(stateCtx, account, statusCode, responseBody)
		}
		return outcome
	}

	if s == nil || account == nil {
		return outcome
	}
	// Team 联动熔断必须先于 model-not-found、账户级临时不可调度与代理池早退。
	if s.rateLimitService != nil {
		s.rateLimitService.maybeHandleOpenAITeamLinkedError(stateCtx, account, statusCode, responseBody)
	}

	if imageIntent.allowsImageSpecificClassification() && isOpenAIImageRateLimitError(statusCode, responseBody) {
		if account.IgnoresOpenAITransientSchedulingState() {
			return outcome
		}
		if account.Platform == PlatformOpenAI {
			if deferProxyPoolImageCooldown && (ShouldRetryProxyPoolSwitchFailover(account, statusCode) ||
				imageIntent.deferOAuth429Cooldown && s.shouldRetryOpenAIOAuth429OnSameAccountWithResponse(account, statusCode, false, headers, responseBody)) {
				outcome.pendingOpenAIImageCooldown = newPendingOpenAIImageCooldownEffect(s.rateLimitService, account, statusCode, headers, responseBody)
				return outcome
			}
			if s.rateLimitService != nil {
				_ = s.rateLimitService.HandleOpenAIImageRateLimit(stateCtx, account, statusCode, headers, responseBody)
			}
		}
		return outcome
	}

	// Other configured proxy-pool switch statuses belong to the selected member,
	// not to the account. Return before generic account/model rate-limit,
	// cooldown, or disable side effects; the failover loop reports the member.
	if ShouldRetryProxyPoolSwitchFailover(account, statusCode) {
		return outcome
	}

	stateCtx = withIntelligenceConditionEvent(stateCtx)
	stateCtx = withTempUnschedulableModel(stateCtx, canonicalModel)
	if s.rateLimitService != nil && len(canonicalModel) > 0 && s.rateLimitService.HandleUpstreamModelNotFound(stateCtx, account, canonicalModel[0], statusCode, responseBody) {
		outcome.shouldDisable = true
		return outcome
	}
	// Isolate a custom temporary-unschedulable match to the known upstream
	// model before entering the generic account error path. This keeps the
	// account available to other models and avoids the account runtime blocker.
	if s.rateLimitService != nil && len(canonicalModel) > 0 && strings.TrimSpace(canonicalModel[0]) != "" &&
		s.rateLimitService.tryTempUnschedulableWhenApplicable(stateCtx, account, statusCode, responseBody, canonicalModel[0]) {
		outcome.shouldDisable = true
		return outcome
	}
	if statusCode == http.StatusTooManyRequests && s.rateLimitService != nil && len(canonicalModel) > 0 &&
		s.rateLimitService.HandleOpenAICodexSparkRateLimit(stateCtx, account, canonicalModel[0], statusCode, headers, responseBody) {
		return outcome
	}
	if statusCode == http.StatusTooManyRequests {
		s.markOpenAIOAuth429RateLimited(stateCtx, account, headers, responseBody)
	}
	if s.rateLimitService == nil {
		return outcome
	}
	// This call-local proof cannot be supplied by another concurrent request.
	var localRule openAILocalTempRuleNotification
	stateCtx = context.WithValue(stateCtx, openAILocalTempRuleNotificationKey{}, &localRule)
	outcome.shouldDisable = s.rateLimitService.HandleUpstreamError(stateCtx, account, statusCode, headers, responseBody)
	tempModel := tempUnschedulableModel(stateCtx, nil)
	modelTempMatched := tempModel != "" && tempUnschedRulesApply(account, statusCode, responseBody, tempModel) &&
		len(matchTempUnschedulableRules(account, statusCode, responseBody)) > 0
	localRuleMatched := localRule.accountID == account.ID && !localRule.until.IsZero()
	if !modelTempMatched && (outcome.shouldDisable || localRuleMatched) {
		until, reason := time.Time{}, "upstream_disable"
		if localRuleMatched {
			// Repeat with the proven source/deadline, also covering an absent
			// notifier or failed persistence without widening the shared block.
			until, reason = localRule.until, openAIAccountRuntimeBlockLocalRuleReason
		}
		s.BlockAccountScheduling(account, until, reason)
	}
	// Default API-key pool mode delegates transient member failures to the
	// request-local same-account retry budget. The gateway cannot identify the
	// failing member, so generic account+model state must not escape the request.
	poolModeRetryable := account.IsPoolMode() && account.IsPoolModeRetryableStatus(statusCode)
	if !outcome.shouldDisable && account.Platform == PlatformOpenAI && account.Type == AccountTypeAPIKey &&
		account.ShouldHandleErrorCode(statusCode) && shouldCooldownOpenAITransientUpstreamError(statusCode, responseBody) &&
		!account.IgnoresOpenAITransientSchedulingState() && !poolModeRetryable {
		model := ""
		if len(canonicalModel) > 0 {
			model = canonicalModel[0]
		}
		decision := s.recordOpenAIAccountModelTransientFailure(account, model, time.Now())
		if decision.FailureStreak > 0 {
			slog.Warn("openai_model_transient_state",
				"account_id", account.ID,
				"model", openAIAccountModelTransientModel(model),
				"failure_streak", decision.FailureStreak,
				"cooldown_ms", decision.Cooldown.Milliseconds(),
				"block_scope", "account_model",
			)
		}
	}
	return outcome
}

func shouldCooldownOpenAITransientUpstreamError(statusCode int, responseBody []byte) bool {
	switch statusCode {
	case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout, 520, 521, 522, 523, 524:
		return true
	case http.StatusBadRequest:
		return isOpenAITransientProcessingError(statusCode, "", responseBody)
	default:
		return false
	}
}

func (s *OpenAIGatewayService) markOpenAIOAuth429RateLimited(ctx context.Context, account *Account, headers http.Header, responseBody []byte) {
	if s == nil || !isOpenAIOAuthAccount(account) {
		return
	}
	// Spark 影子：不按 /responses 429 的 global x-codex-* 信号做内存运行时熔断(同 handle429,外审第8轮 P1)。
	// 同时避免把 spark 的 429 计入全局 429 storm 计数(recordOpenAIOAuth429),否则会误伤母账号 failover 决策。
	if account.IsSparkShadow() {
		return
	}
	s.recordOpenAIOAuth429()
	disposition, resetAt := classifyOpenAIOAuth429(headers, responseBody)
	if allowsOpenAICodexCredits(account) {
		balance := s.rateLimitService.refreshOpenAICodex429Balance(ctx, account)
		if !balance.exhausted() {
			// Plan reset headers do not describe credit exhaustion.
			disposition, resetAt = openAIOAuth429Transient, nil
		} else if disposition == openAIOAuth429Transient {
			disposition = openAIOAuth429QuotaReset
		}
	}
	if disposition == openAIOAuth429Transient && s.openAIOAuth429RetryWindowActive(account) {
		return
	}

	now := time.Now()
	cooldownUntil := now.Add(openAIOAuth429FallbackCooldown)
	if resetAt != nil && resetAt.After(now) {
		cooldownUntil = *resetAt
	} else if s.rateLimitService != nil {
		cooldown, ok := s.rateLimitService.get429FallbackCooldown(ctx, account)
		if !ok || cooldown <= 0 {
			s.openaiOAuth429RetryStartedAt.Delete(account.ID)
			return
		}
		cooldownUntil = now.Add(cooldown)
	}
	s.BlockAccountScheduling(account, cooldownUntil, "429")
	s.openaiOAuth429RetryStartedAt.Delete(account.ID)
}

func (s *OpenAIGatewayService) shouldRetryOpenAIOAuth429OnSameAccount(account *Account, statusCode int, shouldDisable bool) bool {
	return s.shouldRetryOpenAIOAuth429OnSameAccountWithResponse(account, statusCode, shouldDisable, nil, nil)
}

func (s *OpenAIGatewayService) shouldRetryOpenAIOAuth429OnSameAccountWithResponse(account *Account, statusCode int, shouldDisable bool, headers http.Header, responseBody []byte, requestCtx ...context.Context) bool {
	if shouldDisable || statusCode != http.StatusTooManyRequests || !isOpenAIOAuthAccount(account) || account.IsSparkShadow() {
		return false
	}
	disposition, _ := classifyOpenAIOAuth429(headers, responseBody)
	if allowsOpenAICodexCredits(account) {
		if balance := openAICodex429BalanceForRequest(account, requestCtx); balance != nil {
			if balance.exhausted() {
				return false
			}
			disposition = openAIOAuth429Transient
		}
	}
	if disposition != openAIOAuth429Transient {
		return false
	}
	// markOpenAIOAuth429RateLimited parks the account once the window expires.
	// Do not accidentally create a fresh window after that transition.
	if s.isOpenAIAccountRuntimeBlocked(account) {
		return false
	}
	return s.openAIOAuth429RetryWindowActive(account)
}

// ShouldRetryOpenAIOAuth429 lets RateLimitService defer persistent account
// cooldown until the gateway's same-account retry window is exhausted.
func (s *OpenAIGatewayService) ShouldRetryOpenAIOAuth429(account *Account, headers http.Header, responseBody []byte, requestCtx ...context.Context) bool {
	if s == nil {
		return false
	}
	return s.shouldRetryOpenAIOAuth429OnSameAccountWithResponse(account, http.StatusTooManyRequests, false, headers, responseBody, requestCtx...)
}

func (s *OpenAIGatewayService) openAIOAuth429RetryWindowActive(account *Account) bool {
	// Excel returns upstream errors directly rather than consuming the native
	// OAuth same-account retry loop. Its 429 must persist the shared cooldown
	// immediately, including when the parent already has a native retry window.
	if s == nil || !isOpenAIOAuthAccount(account) || account.IsSparkShadow() || account.IsBasispointsExcelShadow() {
		return false
	}
	now := time.Now()
	value, _ := s.openaiOAuth429RetryStartedAt.LoadOrStore(account.ID, now)
	startedAt, ok := value.(time.Time)
	if !ok {
		s.openaiOAuth429RetryStartedAt.Store(account.ID, now)
		startedAt = now
	}
	return now.Before(startedAt.Add(openAIOAuth429RetryWindow))
}

func (s *OpenAIGatewayService) openAIOAuth429RetryDeadline(account *Account) time.Time {
	if s == nil || !isOpenAIOAuthAccount(account) || account.IsSparkShadow() {
		return time.Time{}
	}
	value, ok := s.openaiOAuth429RetryStartedAt.Load(account.ID)
	if !ok {
		return time.Time{}
	}
	startedAt, ok := value.(time.Time)
	if !ok {
		return time.Time{}
	}
	return startedAt.Add(openAIOAuth429RetryWindow)
}

func openAIOAuth429SameAccountRetryDelay(headers http.Header, deadline time.Time) time.Duration {
	delay := openAIOAuth429RetryDelay
	now := time.Now()
	if resetAt := parseRetryAfterResetTime(headers, now); resetAt != nil && resetAt.After(now) {
		delay = resetAt.Sub(now)
	}
	if delay > openAIOAuth429MaxRetryDelay {
		delay = openAIOAuth429MaxRetryDelay
	}
	if remaining := time.Until(deadline); !deadline.IsZero() && delay > remaining {
		delay = remaining
	}
	if delay < 0 {
		return 0
	}
	return delay
}

func (s *OpenAIGatewayService) BlockAccountScheduling(account *Account, until time.Time, reason string) {
	if s == nil || !isOpenAIAccount(account) || account.IgnoresOpenAITransientSchedulingState() {
		return
	}
	mu := s.openAIAccountRuntimeBlockLock(account.ID)
	mu.Lock()
	defer mu.Unlock()
	_, _ = s.blockAccountSchedulingLocked(account, until, reason)
}

func (s *OpenAIGatewayService) openAIAccountRuntimeBlockLock(accountID int64) *sync.Mutex {
	actual, _ := s.openaiAccountRuntimeBlockLocks.LoadOrStore(accountID, &sync.Mutex{})
	mu, ok := actual.(*sync.Mutex)
	if !ok {
		mu = &sync.Mutex{}
		s.openaiAccountRuntimeBlockLocks.Store(accountID, mu)
	}
	return mu
}

const openAIAccountRuntimeBlockLocalRuleReason = "openai_local_temp_rule"

type openAILocalTempRuleNotificationKey struct{}

// Written only by the synchronous rule handler in this invocation's context.
type openAILocalTempRuleNotification struct {
	accountID int64
	until     time.Time
}

type openAIAccountRuntimeBlockSource struct {
	generation  uint64
	until       time.Time
	sharedUntil time.Time
	// Keep every non-LM notification's deadline for owner-scoped recovery.
	nonIntelligenceUntil          time.Time
	nonIntelligenceDiscoveryUntil time.Time
	intelligenceClassified        bool
	// Independent safety history for read-only discovery; scheduling still uses sharedUntil.
	discoveryUntil      time.Time
	discoveryClassified bool
}

func (s *OpenAIGatewayService) blockAccountSchedulingLocked(account *Account, until time.Time, reason string) (uint64, bool) {
	now := time.Now()
	blockUntil := until
	if blockUntil.IsZero() || !blockUntil.After(now) {
		blockUntil = now.Add(openAIStopSchedulingBridgeCooldown)
	}
	sharedUntil := time.Time{}
	nonIntelligenceUntil := time.Time{}
	nonIntelligenceDiscoveryUntil := time.Time{}
	discoveryUntil := time.Time{}
	if previous, ok := s.openaiAccountRuntimeBlockUntil.Load(account.ID); ok {
		if previousUntil, valid := previous.(time.Time); valid && previousUntil.After(now) {
			// Unproven active history remains shared, even after a local renewal.
			sharedUntil = previousUntil
			nonIntelligenceUntil = previousUntil
			nonIntelligenceDiscoveryUntil = previousUntil
			discoveryUntil = previousUntil
			previousGeneration, _ := s.openaiAccountRuntimeBlockGeneration.Load(account.ID)
			value, _ := s.openaiAccountRuntimeBlockSource.Load(account.ID)
			if source, valid := value.(openAIAccountRuntimeBlockSource); valid && source.generation != 0 && source.generation == previousGeneration && source.until.Equal(previousUntil) {
				sharedUntil = source.sharedUntil
				if source.intelligenceClassified {
					nonIntelligenceUntil = source.nonIntelligenceUntil
					nonIntelligenceDiscoveryUntil = source.nonIntelligenceDiscoveryUntil
				}
				discoveryUntil = source.sharedUntil
				if source.discoveryClassified {
					discoveryUntil = source.discoveryUntil
				}
			}
		}
	}
	if reason != IntelligenceConditionSource && blockUntil.After(nonIntelligenceUntil) {
		nonIntelligenceUntil = blockUntil
	}
	if reason != openAIAccountRuntimeBlockLocalRuleReason && reason != IntelligenceConditionSource && blockUntil.After(sharedUntil) {
		sharedUntil = blockUntil
	}
	// Only explicitly identified business cooldowns are safe to ignore for discovery.
	// Authentication, transport and unknown events retain their own deadline even
	// when a later, longer quota cooldown is installed.
	switch reason {
	case "429", "429_fallback", "529", AccountSchedulingThresholdReasonSource, openAIAccountRuntimeBlockLocalRuleReason:
	default:
		if blockUntil.After(discoveryUntil) {
			discoveryUntil = blockUntil
		}
		if reason != IntelligenceConditionSource && blockUntil.After(nonIntelligenceDiscoveryUntil) {
			nonIntelligenceDiscoveryUntil = blockUntil
		}
	}
	generation := s.openaiAccountRuntimeBlockSequence.Add(1)
	s.openaiAccountRuntimeBlockGeneration.Store(account.ID, generation)
	// Publish on every return, including equal/shorter writes. The bool return
	// still reports only a changed aggregate deadline for Grok rollback callers.
	if account.Platform == PlatformOpenAI {
		defer func() {
			value, _ := s.openaiAccountRuntimeBlockUntil.Load(account.ID)
			aggregateUntil, _ := value.(time.Time)
			s.openaiAccountRuntimeBlockSource.Store(account.ID, openAIAccountRuntimeBlockSource{generation: generation, until: aggregateUntil, sharedUntil: sharedUntil, nonIntelligenceUntil: nonIntelligenceUntil, nonIntelligenceDiscoveryUntil: nonIntelligenceDiscoveryUntil, intelligenceClassified: true, discoveryUntil: discoveryUntil, discoveryClassified: true})
		}()
	}

	for {
		current, loaded := s.openaiAccountRuntimeBlockUntil.Load(account.ID)
		if !loaded {
			actual, stored := s.openaiAccountRuntimeBlockUntil.LoadOrStore(account.ID, blockUntil)
			if !stored {
				return generation, true
			}
			current = actual
		}

		currentUntil, ok := current.(time.Time)
		if !ok || currentUntil.IsZero() {
			if s.openaiAccountRuntimeBlockUntil.CompareAndSwap(account.ID, current, blockUntil) {
				return generation, true
			}
			continue
		}
		if !blockUntil.After(currentUntil) {
			return generation, false
		}
		if s.openaiAccountRuntimeBlockUntil.CompareAndSwap(account.ID, current, blockUntil) {
			return generation, true
		}
	}
}

func (s *OpenAIGatewayService) ClearAccountSchedulingBlock(accountID int64) {
	if s == nil || accountID <= 0 {
		return
	}
	mu := s.openAIAccountRuntimeBlockLock(accountID)
	mu.Lock()
	defer mu.Unlock()

	// Lock order is always account runtime mutex -> model transient state mutex.
	// Publish the clear sequence while holding the account mutex so a failure from
	// a request selected before this clear cannot write model state after return.
	clearSequence := s.openaiAccountRuntimeBlockSequence.Add(1)
	s.openaiAccountRuntimeBlockUntil.Delete(accountID)
	s.openaiAccountRuntimeBlockSource.Delete(accountID)
	s.openaiOAuth429RetryStartedAt.Delete(accountID)
	if state := s.getOpenAIAccountModelTransientState(); state != nil {
		state.clearAccount(accountID)
	}
	s.openaiAccountSchedulingClearSequence.Store(accountID, clearSequence)
	s.openaiAccountRuntimeBlockGeneration.Store(accountID, clearSequence)
}

func (s *OpenAIGatewayService) isOpenAIAccountRuntimeBlocked(account *Account) bool {
	if s == nil || !isOpenAIAccount(account) || account.IgnoresOpenAITransientSchedulingState() {
		return false
	}
	mu := s.openAIAccountRuntimeBlockLock(account.ID)
	mu.Lock()
	defer mu.Unlock()
	value, ok := s.openaiAccountRuntimeBlockUntil.Load(account.ID)
	if !ok {
		s.openaiAccountRuntimeBlockSource.Delete(account.ID)
		return false
	}
	cooldownUntil, ok := value.(time.Time)
	if !ok || cooldownUntil.IsZero() {
		s.openaiAccountRuntimeBlockUntil.Delete(account.ID)
		s.openaiAccountRuntimeBlockSource.Delete(account.ID)
		s.openaiAccountRuntimeBlockGeneration.Store(account.ID, s.openaiAccountRuntimeBlockSequence.Add(1))
		return false
	}
	if time.Now().Before(cooldownUntil) {
		return true
	}
	s.openaiAccountRuntimeBlockUntil.Delete(account.ID)
	s.openaiAccountRuntimeBlockSource.Delete(account.ID)
	s.openaiAccountRuntimeBlockGeneration.Store(account.ID, s.openaiAccountRuntimeBlockSequence.Add(1))
	return false
}

func (s *OpenAIGatewayService) getOpenAIAccountModelTransientState() *openAIAccountModelTransientState {
	if s == nil {
		return nil
	}
	s.openaiModelTransientOnce.Do(func() {
		if s.openaiModelTransient == nil {
			s.openaiModelTransient = newOpenAIAccountModelTransientState(openAIModelTransientDefaultMax)
		}
	})
	return s.openaiModelTransient
}

func canonicalOpenAIAccountSchedulingModel(account *Account, requestedModel string) string {
	model := strings.TrimSpace(requestedModel)
	if account == nil || model == "" {
		return model
	}
	if account.IsOpenAI() {
		return resolveOpenAIAccountUpstreamModelForRequest(account, model, false)
	}
	if mapped := strings.TrimSpace(account.GetMappedModel(model)); mapped != "" {
		return mapped
	}
	return model
}

func openAIAccountModelTransientModel(canonicalModel string) string {
	return normalizeOpenAIAccountModelTransientModel(canonicalModel)
}

func snapshotOpenAIModelTransientRequestAccount(account *Account, requestSequence uint64) *Account {
	if account == nil {
		return nil
	}
	snapshot := *account
	snapshot.openAIModelTransientRequestSequence = requestSequence
	snapshot.openAIModelTransientRequestSequenceSet = true
	return &snapshot
}

func snapshotOpenAIModelTransientRequestSelection(selection *AccountSelectionResult, requestSequence uint64) *AccountSelectionResult {
	if selection != nil && selection.Account != nil {
		selection.Account = snapshotOpenAIModelTransientRequestAccount(selection.Account, requestSequence)
	}
	return selection
}

func (s *OpenAIGatewayService) recordOpenAIAccountModelTransientFailure(account *Account, canonicalModel string, now time.Time) openAIAccountModelTransientDecision {
	if s == nil || account == nil || account.IgnoresOpenAITransientSchedulingState() {
		return openAIAccountModelTransientDecision{}
	}
	mu := s.openAIAccountRuntimeBlockLock(account.ID)
	mu.Lock()
	defer mu.Unlock()

	if account.openAIModelTransientRequestSequenceSet {
		if value, ok := s.openaiAccountSchedulingClearSequence.Load(account.ID); ok {
			if clearSequence, valid := value.(uint64); valid && clearSequence > account.openAIModelTransientRequestSequence {
				return openAIAccountModelTransientDecision{}
			}
		}
	}
	// Keep the shared lock order consistent with ClearAccountSchedulingBlock:
	// account runtime mutex first, then the model transient state mutex.
	state := s.getOpenAIAccountModelTransientState()
	if state == nil {
		return openAIAccountModelTransientDecision{}
	}
	return state.recordFailure(account.ID, openAIAccountModelTransientModel(canonicalModel), now)
}

func (s *OpenAIGatewayService) clearOpenAIAccountModelTransientState(accountID int64, model string) {
	state := s.getOpenAIAccountModelTransientState()
	if state == nil {
		return
	}
	state.recordSuccess(accountID, model)
}

func (s *OpenAIGatewayService) isOpenAIAccountModelRuntimeBlocked(account *Account, requestedModel string) bool {
	if s == nil || account == nil {
		return false
	}
	state := s.getOpenAIAccountModelTransientState()
	if state == nil {
		return false
	}
	canonicalModel := canonicalOpenAIAccountSchedulingModel(account, requestedModel)
	return state.isBlocked(account.ID, openAIAccountModelTransientModel(canonicalModel), time.Now())
}

func accountPersistedSchedulingCooldownActive(account *Account) bool {
	if account == nil {
		return false
	}
	now := time.Now()
	if account.TempUnschedulableUntil != nil && now.Before(*account.TempUnschedulableUntil) {
		return true
	}
	if account.RateLimitResetAt != nil && now.Before(*account.RateLimitResetAt) {
		return true
	}
	if account.OverloadUntil != nil && now.Before(*account.OverloadUntil) {
		return true
	}
	return false
}

type openAIAccountRuntimeBlockSnapshot struct {
	until                time.Time
	sharedUntil          time.Time
	nonIntelligenceUntil time.Time
	discoveryUntil       time.Time
	generation           uint64
	blocked              bool
}

func (snapshot openAIAccountRuntimeBlockSnapshot) discoveryBlockedAt(now time.Time) bool {
	return snapshot.blocked && now.Before(snapshot.discoveryUntil)
}

func (snapshot openAIAccountRuntimeBlockSnapshot) sharedBlockedAt(now time.Time) bool {
	return snapshot.blocked && now.Before(snapshot.sharedUntil)
}

func (s *OpenAIGatewayService) peekOpenAIAccountRuntimeBlock(account *Account) openAIAccountRuntimeBlockSnapshot {
	if s == nil || !isOpenAIAccount(account) || account.IgnoresOpenAITransientSchedulingState() {
		return openAIAccountRuntimeBlockSnapshot{}
	}
	mu := s.openAIAccountRuntimeBlockLock(account.ID)
	mu.Lock()
	defer mu.Unlock()
	value, ok := s.openaiAccountRuntimeBlockUntil.Load(account.ID)
	if !ok {
		s.openaiAccountRuntimeBlockSource.Delete(account.ID)
		return openAIAccountRuntimeBlockSnapshot{}
	}
	until, isTime := value.(time.Time)
	if !isTime || until.IsZero() || !time.Now().Before(until) {
		s.openaiAccountRuntimeBlockUntil.Delete(account.ID)
		s.openaiAccountRuntimeBlockSource.Delete(account.ID)
		s.openaiOAuth429RetryStartedAt.Delete(account.ID)
		s.openaiAccountRuntimeBlockGeneration.Store(account.ID, s.openaiAccountRuntimeBlockSequence.Add(1))
		return openAIAccountRuntimeBlockSnapshot{}
	}
	generation, _ := s.openaiAccountRuntimeBlockGeneration.Load(account.ID)
	gen, _ := generation.(uint64)
	// Missing or mismatched metadata cannot establish a local-only block.
	sharedUntil := until
	nonIntelligenceUntil := until
	discoveryUntil := until
	value, _ = s.openaiAccountRuntimeBlockSource.Load(account.ID)
	if source, valid := value.(openAIAccountRuntimeBlockSource); valid && gen != 0 && source.generation == gen && source.until.Equal(until) {
		sharedUntil = source.sharedUntil
		if source.intelligenceClassified {
			nonIntelligenceUntil = source.nonIntelligenceUntil
		}
		discoveryUntil = source.sharedUntil
		if source.discoveryClassified {
			discoveryUntil = source.discoveryUntil
		}
	}
	return openAIAccountRuntimeBlockSnapshot{until: until, sharedUntil: sharedUntil, nonIntelligenceUntil: nonIntelligenceUntil, discoveryUntil: discoveryUntil, generation: gen, blocked: true}
}

// clearOpenAIAccountRuntimeBlockIfUnchanged deletes the in-process account block
// only when generation and deadline are unchanged. A newer block installed after
// peek must be kept even if its deadline happens to match.
func (s *OpenAIGatewayService) clearOpenAIAccountRuntimeBlockIfUnchanged(accountID int64, snapshot openAIAccountRuntimeBlockSnapshot) {
	if s == nil || accountID <= 0 || !snapshot.blocked {
		return
	}
	mu := s.openAIAccountRuntimeBlockLock(accountID)
	mu.Lock()
	defer mu.Unlock()
	generation, ok := s.openaiAccountRuntimeBlockGeneration.Load(accountID)
	if !ok || generation != snapshot.generation {
		return
	}
	current, ok := s.openaiAccountRuntimeBlockUntil.Load(accountID)
	currentUntil, isTime := current.(time.Time)
	if !ok || !isTime || !currentUntil.Equal(snapshot.until) {
		return
	}
	s.openaiAccountRuntimeBlockUntil.Delete(accountID)
	s.openaiAccountRuntimeBlockSource.Delete(accountID)
	s.openaiOAuth429RetryStartedAt.Delete(accountID)
	s.openaiAccountRuntimeBlockGeneration.Store(accountID, s.openaiAccountRuntimeBlockSequence.Add(1))
}

// Recover only the LM contribution, preserving independent deadlines and their
// discovery classification. Newer notifications are protected by the same CAS.
func (s *OpenAIGatewayService) recoverOpenAIIntelligenceRuntimeBlockIfUnchanged(accountID int64, snapshot openAIAccountRuntimeBlockSnapshot) {
	if s == nil || accountID <= 0 || !snapshot.blocked {
		return
	}
	mu := s.openAIAccountRuntimeBlockLock(accountID)
	mu.Lock()
	defer mu.Unlock()
	generation, ok := s.openaiAccountRuntimeBlockGeneration.Load(accountID)
	value, _ := s.openaiAccountRuntimeBlockUntil.Load(accountID)
	until, valid := value.(time.Time)
	metadata, _ := s.openaiAccountRuntimeBlockSource.Load(accountID)
	source, classified := metadata.(openAIAccountRuntimeBlockSource)
	if !ok || generation != snapshot.generation || !valid || !until.Equal(snapshot.until) || !classified || !source.intelligenceClassified || source.generation != snapshot.generation || !source.until.Equal(until) || !source.nonIntelligenceUntil.Before(until) {
		return
	}
	nextGeneration := s.openaiAccountRuntimeBlockSequence.Add(1)
	s.openaiAccountRuntimeBlockGeneration.Store(accountID, nextGeneration)
	if !source.nonIntelligenceUntil.After(time.Now()) {
		s.openaiAccountRuntimeBlockUntil.Delete(accountID)
		s.openaiAccountRuntimeBlockSource.Delete(accountID)
		s.openaiOAuth429RetryStartedAt.Delete(accountID)
		return
	}
	source.generation, source.until = nextGeneration, source.nonIntelligenceUntil
	source.discoveryUntil = source.nonIntelligenceDiscoveryUntil
	s.openaiAccountRuntimeBlockUntil.Store(accountID, source.until)
	s.openaiAccountRuntimeBlockSource.Store(accountID, source)
}

type openAIAccountRequestRuntimeBlockReason string

const (
	openAIAccountRequestRuntimeBlockNone    openAIAccountRequestRuntimeBlockReason = ""
	openAIAccountRequestRuntimeBlockAccount openAIAccountRequestRuntimeBlockReason = "account_runtime_blocked"
	openAIAccountRequestRuntimeBlockModel   openAIAccountRequestRuntimeBlockReason = "model_runtime_blocked"
)

// openAIAccountRequestRuntimeBlockReason treats persisted cooldown fields on the
// scheduling Account as source of truth. Inactive fields drop a stale local
// account block with generation+deadline CAS, even if persistence failed or the
// snapshot has not caught up. Model-scoped transient blocks are left alone.
func (s *OpenAIGatewayService) openAIAccountRequestRuntimeBlockReason(account *Account, requestedModel string, requireCompact ...bool) openAIAccountRequestRuntimeBlockReason {
	if s == nil {
		return openAIAccountRequestRuntimeBlockNone
	}
	snapshot := s.peekOpenAIAccountRuntimeBlock(account)
	if snapshot.blocked {
		if accountPersistedSchedulingCooldownActive(account) {
			return openAIAccountRequestRuntimeBlockAccount
		}
		s.clearOpenAIAccountRuntimeBlockIfUnchanged(account.ID, snapshot)
	}
	if s.isOpenAIAccountModelRuntimeBlocked(account, requestedModel) {
		return openAIAccountRequestRuntimeBlockModel
	}
	return openAIAccountRequestRuntimeBlockNone
}

func (s *OpenAIGatewayService) isOpenAIAccountRequestRuntimeBlocked(account *Account, requestedModel string, requireCompact ...bool) bool {
	return s.openAIAccountRequestRuntimeBlockReason(account, requestedModel, requireCompact...) != openAIAccountRequestRuntimeBlockNone
}

func (s *OpenAIGatewayService) recordOpenAIOAuth429() {
	if s == nil {
		return
	}
	now := time.Now()
	windowStart := s.openaiOAuth429WindowStartUnixNano.Load()
	if windowStart == 0 || now.Sub(time.Unix(0, windowStart)) >= openAIOAuth429StormWindow {
		if s.openaiOAuth429WindowStartUnixNano.CompareAndSwap(windowStart, now.UnixNano()) {
			s.openaiOAuth429WindowCount.Store(1)
			return
		}
	}
	s.openaiOAuth429WindowCount.Add(1)
}

func (s *OpenAIGatewayService) ShouldStopOpenAIOAuth429Failover(account *Account, statusCode int, failedSwitches int, state *OpenAIOAuth429FailoverState) bool {
	if failedSwitches < openAIOAuth429StormMaxAccountSwitches {
		return false
	}
	if state != nil && state.grokOAuth429FollowupPending {
		// The follow-up budget was armed by a Grok OAuth 429. Consume it on
		// any failing follow-up account, even if a mixed pool selected an API-key
		// account next.
		return true
	}
	if isGrokOAuthAccount(account) {
		if state == nil {
			// Preserve the old threshold for callers that have not adopted the
			// request-local state contract yet.
			return statusCode == http.StatusTooManyRequests && failedSwitches >= 2
		}
		if statusCode == http.StatusTooManyRequests {
			state.grokOAuth429FollowupPending = true
		}
		return false
	}
	if statusCode != http.StatusTooManyRequests || !isOpenAIOAuthAccount(account) {
		return false
	}
	// Each OpenAI OAuth candidate has already consumed its full same-account
	// retry window before reaching this switch point. A global storm is useful
	// telemetry, but must not prevent trying the bounded next-account budget.
	return failedSwitches >= openAIOAuth429MaxAccountAttempts
}
