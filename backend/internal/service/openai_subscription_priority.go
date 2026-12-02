package service

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"
)

type openAISubscriptionPriorityKey struct {
	subscription  bool
	reset, expiry time.Time
}

func openAISubscriptionPriorityMode(req OpenAIAccountScheduleRequest) bool {
	return req.SessionSchedulingMode == OpenAISchedulingSubscriptionPriority && NormalizeOpenAICompatiblePlatform(req.Platform) == PlatformOpenAI
}

func openAISubscriptionKey(account *Account, now time.Time) openAISubscriptionPriorityKey {
	var key openAISubscriptionPriorityKey
	if account == nil || !account.IsOpenAIChatGPTSubscription() {
		return key
	}
	// Only the actual subscription timestamp participates, never local/token expiry.
	if raw, ok := account.Credentials["subscription_expires_at"].(string); ok {
		key.expiry, _ = time.Parse(time.RFC3339Nano, raw)
	}
	if !key.expiry.IsZero() && !key.expiry.After(now) {
		return openAISubscriptionPriorityKey{}
	}
	key.subscription = true
	if !openAIQuotaHeadroomSnapshotStale(account.Extra, now) {
		for _, name := range []string{"codex_5h_reset_at", "codex_7d_reset_at"} {
			reset, err := parseTime(fmt.Sprint(account.Extra[name]))
			if err == nil && reset.After(now) && (key.reset.IsZero() || reset.Before(key.reset)) {
				key.reset = reset
			}
		}
	}
	return key
}

func compareOpenAISubscriptionTime(a, b time.Time) int {
	if a.Equal(b) {
		return 0
	}
	if a.IsZero() {
		return 1
	}
	if b.IsZero() || a.Before(b) {
		return -1
	}
	return 1
}

func compareOpenAISubscriptionKeys(a, b openAISubscriptionPriorityKey, settings OpenAISessionSchedulingSettings) int {
	if a.subscription != b.subscription {
		if a.subscription {
			return -1
		}
		return 1
	}
	if !a.subscription {
		return 0
	}
	if settings.SubscriptionPriorityResetEnabled {
		if cmp := compareOpenAISubscriptionTime(a.reset, b.reset); cmp != 0 {
			return cmp
		}
	}
	if settings.SubscriptionPriorityExpiryEnabled {
		return compareOpenAISubscriptionTime(a.expiry, b.expiry)
	}
	return 0
}

// Partition the complete pool before ordinary Top-K. Equal time tiers delegate
// to the existing load-balancing implementation; no new score or ID tie-breaker.
func (s *defaultOpenAIAccountScheduler) subscriptionSelectionOrder(req OpenAIAccountScheduleRequest, plan openAIAccountLoadPlan) []openAIAccountCandidateScore {
	pool := append([]openAIAccountCandidateScore(nil), plan.candidates...)
	pool = append(pool, plan.busyWaitCandidates...)
	pool = append(pool, plan.staleSnapshotCompactRetry...)
	keys := make(map[int64]openAISubscriptionPriorityKey, len(pool))
	unique := pool[:0]
	for _, c := range pool {
		if c.account == nil {
			continue
		}
		if _, exists := keys[c.account.ID]; exists {
			continue
		}
		keys[c.account.ID] = openAISubscriptionKey(c.account, req.subscriptionPriorityNow)
		unique = append(unique, c)
	}
	pool = unique
	compare := func(a, b openAIAccountCandidateScore) int {
		return compareOpenAISubscriptionKeys(keys[a.account.ID], keys[b.account.ID], req.subscriptionPrioritySettings)
	}
	sort.SliceStable(pool, func(i, j int) bool { return compare(pool[i], pool[j]) < 0 })
	var result []openAIAccountCandidateScore
	ordinaryReq := req
	ordinaryReq.SessionSchedulingMode = OpenAISchedulingLoadBalance
	for start := 0; start < len(pool); {
		end := start + 1
		for end < len(pool) && compare(pool[start], pool[end]) == 0 {
			end++
		}
		remaining := append([]openAIAccountCandidateScore(nil), pool[start:end]...)
		for len(remaining) > 0 {
			tier := plan
			tier.candidates = remaining
			tier.busyWaitCandidates = nil
			tier.staleSnapshotCompactRetry = nil
			ordered := s.buildOpenAISelectionOrder(ordinaryReq, tier)
			if len(ordered) == 0 {
				break
			}
			result = append(result, ordered...)
			selected := make(map[int64]bool, len(ordered))
			for _, c := range ordered {
				selected[c.account.ID] = true
			}
			next := remaining[:0]
			for _, c := range remaining {
				if !selected[c.account.ID] {
					next = append(next, c)
				}
			}
			remaining = next
		}
		start = end
	}
	return result
}

// Warmth is scoped inside each identity pool. All immediate attempts finish
// before considering any wait target, including when refreshing load snapshots.
func (s *defaultOpenAIAccountScheduler) selectSubscriptionPriorityPools(ctx context.Context, req OpenAIAccountScheduleRequest, accounts []*Account, loads map[int64]*AccountLoadInfo, budget *openAISelectionProbeBudget, stats openAISelectionFilterStats, allowWait bool) (*AccountSelectionResult, int, int, float64, openAISelectFailureInfo, error) {
	req.subscriptionPriorityNow = time.Now()
	req.subscriptionPrioritySettings = s.service.settingService.GetOpenAISessionSchedulingSettings(ctx)
	req.SubscriptionPriority = false
	warm := s.service.getOpenAIWarmPool()
	warmIDs := map[int64]bool{}
	warmEnabled := warm != nil && warm.config().Enabled && !shouldBypassOpenAIWarmPoolForRequest(req)
	if warmEnabled {
		values := make([]Account, 0, len(accounts))
		for _, a := range accounts {
			values = append(values, *a)
		}
		for _, a := range s.collectOpenAIWarmReadyCandidates(ctx, warm, req, values, true) {
			warmIDs[a.ID] = true
		}
	}
	layers := make([][]*Account, 4)
	for _, a := range accounts {
		layer := 2
		if openAISubscriptionKey(a, req.subscriptionPriorityNow).subscription {
			layer = 0
		}
		if !warmIDs[a.ID] {
			layer++
		}
		layers[layer] = append(layers[layer], a)
	}
	attempts := make([]openAIAccountLoadSelectionAttempt, 0, 4)
	for _, layer := range layers {
		if len(layer) == 0 {
			continue
		}
		attempt := s.trySelectByLoadBalancePool(ctx, req, layer, loads, budget, allowWait)
		if attempt.err != nil && !errors.Is(attempt.err, ErrNoAvailableAccounts) && !attempt.noCompactCandidates {
			return nil, attempt.candidateCount, attempt.topK, attempt.loadSkew, openAISelectFailureInfoFromError(attempt.err), attempt.err
		}
		if attempt.result != nil {
			if warmEnabled && warmIDs[attempt.result.Account.ID] {
				warm.recordTake(req.GroupID, attempt.result.Account.ID)
			}
			return attempt.result, attempt.candidateCount, attempt.topK, attempt.loadSkew, openAISelectFailureInfo{WarmPoolTried: warmEnabled, WarmPoolCandidateCount: len(warmIDs)}, nil
		}
		attempts = append(attempts, attempt)
	}
	var result *AccountSelectionResult
	var count, topK int
	var skew float64
	var failure openAISelectFailureInfo
	var err error = ErrNoAvailableAccounts
	for _, attempt := range attempts {
		result, count, topK, skew, failure, err = s.finishLoadBalanceSelectionFallback(ctx, req, attempt, budget, stats, allowWait)
		if result != nil || (err != nil && !errors.Is(err, ErrNoAvailableAccounts) && !errors.Is(err, ErrNoAvailableCompactAccounts)) {
			break
		}
	}
	failure.WarmPoolTried, failure.WarmPoolCandidateCount = warmEnabled, len(warmIDs)
	return result, count, topK, skew, failure, err
}

func (s *defaultOpenAIAccountScheduler) subscriptionWaitCapacity(ctx context.Context, req OpenAIAccountScheduleRequest, account *Account) (bool, error) {
	if req.SessionHash == "" || req.PreserveStickyBinding {
		return true, nil
	}
	cache, ok := s.service.cache.(OpenAISessionCache)
	if !ok {
		return false, errors.New("OpenAI session capacity cache unavailable")
	}
	bound, err := cache.GetOpenAISession(ctx, derefGroupID(req.GroupID), req.SessionHash)
	if err != nil {
		return false, err
	}
	if bound == account.ID {
		return true, nil
	}
	count, err := cache.CountOpenAISessions(ctx, account.ID)
	return count < req.subscriptionPrioritySettings.Capacity(account.Concurrency), err
}
