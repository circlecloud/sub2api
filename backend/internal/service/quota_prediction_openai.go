package service

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"time"
)

const (
	quotaResetTolerance   = 5 * time.Minute
	quotaResetSampleSpan  = 20 * time.Minute
	quotaResetSampleCount = 3
)

// Excel shares its parent's global ledger; Spark has an independent ledger.
func quotaPredictionAccount(account *Account) *Account {
	if account != nil && account.IsBasispointsExcelShadow() {
		resource := *account
		resource.ID = *account.ParentAccountID
		resource.ParentAccountID = nil
		return &resource
	}
	return account
}

func quotaPredictionScope(account *Account) string {
	if account != nil && account.IsSparkShadow() {
		return "codex_bengalfox"
	}
	return "codex"
}

func openAIQuotaPredictionTarget(account *Account) QuotaPredictionTarget {
	account = quotaPredictionAccount(account)
	if account == nil {
		return QuotaPredictionTarget{}
	}
	return QuotaPredictionTarget{
		Key:             QuotaPredictionKey{AccountID: account.ID, Scope: quotaPredictionScope(account)},
		LedgerAccountID: account.ID, LedgerStartedAt: account.CreatedAt,
		PolicyForWindow: func(minutes int) QuotaPredictionPolicy {
			p := QuotaPredictionPolicy{MaxSampleAge: 5 * time.Minute, BoundaryTolerance: quotaResetTolerance}
			if account.Platform == PlatformOpenAI && minutes == 7*24*60 {
				p.ResetTolerance = quotaResetTolerance
				p.Confirmation = &QuotaPredictionConfirmation{ImmediatePercentAbove: 1, MinimumSamples: quotaResetSampleCount, MinimumSpan: quotaResetSampleSpan, RequireCountdown: true}
				p.ResetDrop = &QuotaPredictionDrop{MinimumDrop: 5, BelowPercent: 5}
			}
			if account.Platform == PlatformOpenAI && minutes == 30*24*60 {
				p.EstablishedResetTolerance = quotaResetTolerance
			}
			return p
		},
	}
}

func quotaPredictionResetMatches(previous, next time.Time, tolerant bool) bool {
	tolerance := time.Duration(0)
	if tolerant {
		tolerance = quotaResetTolerance
	}
	return quotaResetMatches(previous, next, tolerance)
}

func sampleQuotaReset(doc *QuotaPredictionDocument, resetAt, sampledAt time.Time, percent float64) bool {
	policy := openAIQuotaPredictionTarget(&Account{Platform: PlatformOpenAI}).policy(7 * 24 * 60)
	return sampleQuotaCandidate(doc, resetAt, sampledAt, percent, policy.ResetTolerance, policy.Confirmation)
}

// Read and Observe preserve the management callers' existing contracts.
func (s *QuotaPredictionService) Read(ctx context.Context, account *Account, now time.Time, force bool) *UsagePrediction {
	return s.ReadTarget(ctx, openAIQuotaPredictionTarget(account), now, force)
}

func (s *QuotaPredictionService) Observe(ctx context.Context, account *Account, progress *UsageProgress, sampledAt, now time.Time, trustedStart bool, forceRefresh ...bool) *UsagePrediction {
	var sample *QuotaPredictionSample
	if progress != nil && progress.WindowMinutes != nil && progress.ResetsAt != nil {
		sample = &QuotaPredictionSample{WindowMinutes: *progress.WindowMinutes, Percent: progress.Utilization, ResetAt: *progress.ResetsAt, SampledAt: sampledAt, TrustedStart: trustedStart}
		if progress.resetAtRelative {
			sample.ResetTolerance = quotaResetTolerance
		}
	}
	return s.ObserveTarget(ctx, openAIQuotaPredictionTarget(account), sample, now, forceRefresh...)
}

func (s *QuotaPredictionService) PrepareResetCycle(ctx context.Context, accountID int64, now time.Time, fallback ...*QuotaPredictionCycle) *QuotaPredictionResetPreparation {
	return s.PrepareTargetReset(ctx, openAIQuotaPredictionTarget(&Account{ID: accountID, Platform: PlatformOpenAI}), now, fallback...)
}

func (s *QuotaPredictionService) CompleteReset(ctx context.Context, accountID int64, prepared *QuotaPredictionResetPreparation, at time.Time) {
	target := openAIQuotaPredictionTarget(&Account{ID: accountID, Platform: PlatformOpenAI})
	// Legacy callers may supply their own preparation literal.
	if prepared != nil && prepared.Key == (QuotaPredictionKey{}) {
		copy := *prepared
		copy.Key = target.Key
		prepared = &copy
	}
	s.CompleteTargetReset(ctx, target, prepared, at)
}

func (s *QuotaPredictionService) PrepareReset(ctx context.Context, accountID int64) func(time.Time) {
	prepared := s.PrepareResetCycle(ctx, accountID, time.Now())
	return func(at time.Time) { s.CompleteReset(ctx, accountID, prepared, at) }
}

// The tuple is carried only in the management request's account copy. Gateway
// extras have a shared timestamp and cannot prove when the long ratio was read.
func markOpenAIQuotaPredictionSample(updates map[string]any) {
	if updates == nil {
		return
	}
	if _, ok := updates["codex_7d_used_percent"]; !ok {
		return
	}
	sample := make(map[string]any)
	for _, key := range []string{"codex_7d_used_percent", "codex_7d_reset_at", "codex_7d_reset_at_relative", "codex_7d_reset_after_seconds", "codex_7d_window_minutes", "codex_usage_updated_at"} {
		if v, ok := updates[key]; ok {
			sample[key] = v
		}
	}
	updates["quota_prediction_sample"] = sample
}

func openAIQuotaPredictionSample(extra map[string]any) (*UsageProgress, time.Time) {
	sample, ok := extra["quota_prediction_sample"].(map[string]any)
	if !ok {
		return nil, time.Time{}
	}
	percent, err := strconv.ParseFloat(fmt.Sprint(sample["codex_7d_used_percent"]), 64)
	if err != nil || !validQuotaPercent(percent) {
		return nil, time.Time{}
	}
	at, err := parseTime(fmt.Sprint(sample["codex_usage_updated_at"]))
	if err != nil {
		return nil, time.Time{}
	}
	// Build at sampling time so locally expired ratios never become fake zeros.
	at = at.UTC().Truncate(time.Second)
	return buildCodexUsageProgressFromExtra(sample, "7d", at), at
}

// Only the post-reset fetch retains subsecond observation ordering. Ordinary
// management samples remain second-deduplicated across their different sources.
type quotaResetPostObservationKey struct{}

type quotaResetSampleKey struct{}
type quotaResetSample struct {
	accountID int64
	usage     *OpenAIQuotaUsage
}

func withQuotaResetSample(ctx context.Context, accountID int64, usage *OpenAIQuotaUsage) context.Context {
	return context.WithValue(ctx, quotaResetSampleKey{}, quotaResetSample{accountID, usage})
}

func (s *OpenAIQuotaService) observeQuotaPrediction(ctx context.Context, accountID int64, usage *OpenAIQuotaUsage, observedAt time.Time) {
	if usage == nil {
		return
	}
	if s.quotaPredictionService == nil || s.accountRepo == nil {
		return
	}
	account, err := s.accountRepo.GetByID(ctx, accountID)
	if err != nil || account == nil || !account.IsOpenAIOAuth() {
		return
	}
	if account.IsBasispointsExcelShadow() {
		account, err = resolveCredentialAccount(ctx, s.accountRepo, account)
		if err != nil || account == nil {
			return
		}
	}
	rate := usage.RateLimit
	if account.IsSparkShadow() {
		rate = nil
		for _, additional := range usage.AdditionalRateLimits {
			if additional.MeteredFeature == "codex_bengalfox" {
				rate = additional.RateLimit
				break
			}
		}
	}
	if !usage.predictionSampleAt.IsZero() {
		observedAt = usage.predictionSampleAt
	}
	at := observedAt.UTC().Truncate(time.Second)
	if post, _ := ctx.Value(quotaResetPostObservationKey{}).(bool); post {
		at = observedAt.UTC()
	}
	progress := openAIQuotaLongProgress(rate, at)
	s.quotaPredictionService.Observe(ctx, account, progress, at, time.Now(), true)
}

func openAIQuotaLongProgress(rate *OpenAIRateLimit, at time.Time) *UsageProgress {
	if rate == nil {
		return nil
	}
	snap := &OpenAICodexUsageSnapshot{}
	set := func(w *OpenAIRateLimitWindow, primary bool) {
		if w == nil || w.usedPercentMissing || w.LimitWindowSeconds <= 0 || w.LimitWindowSeconds > int64(math.MaxInt64/time.Second) || w.LimitWindowSeconds%60 != 0 || !validQuotaPercent(w.UsedPercent) {
			return
		}
		percent, minutes := w.UsedPercent, int(w.LimitWindowSeconds/60)
		reset := time.Unix(w.ResetAt, 0).UTC()
		if w.ResetAt <= 0 {
			if w.ResetAfterSeconds <= 0 || w.ResetAfterSeconds > w.LimitWindowSeconds {
				return
			}
			reset = at.Add(time.Duration(w.ResetAfterSeconds) * time.Second)
			seconds := int(w.ResetAfterSeconds)
			if primary {
				snap.PrimaryResetAfterSeconds = &seconds
			} else {
				snap.SecondaryResetAfterSeconds = &seconds
			}
		}
		if primary {
			snap.PrimaryUsedPercent = &percent
			snap.PrimaryWindowMinutes = &minutes
			snap.PrimaryResetAt = &reset
		} else {
			snap.SecondaryUsedPercent = &percent
			snap.SecondaryWindowMinutes = &minutes
			snap.SecondaryResetAt = &reset
		}
	}
	set(rate.PrimaryWindow, true)
	set(rate.SecondaryWindow, false)
	normalized := snap.Normalize()
	if normalized == nil || normalized.Used7dPercent == nil || normalized.Window7dMinutes == nil {
		return nil
	}
	return &UsageProgress{Utilization: *normalized.Used7dPercent, WindowMinutes: normalized.Window7dMinutes, ResetsAt: normalized.Reset7dAt, resetAtRelative: normalized.Reset7dSeconds != nil}
}

func attachOpenAIQuotaPrediction(usage *UsageInfo, prediction *UsagePrediction) {
	progress := usage.SevenDay
	if progress == nil {
		progress = &UsageProgress{}
	}
	if current := prediction.Current; current != nil {
		tolerantReset := progress.resetAtRelative || current.WindowMinutes == 7*24*60
		if current.WindowMinutes == 30*24*60 && progress.WindowMinutes != nil && *progress.WindowMinutes == current.WindowMinutes &&
			prediction.CurrentStart.Equal(prediction.CurrentEnd.Add(-30*24*time.Hour)) {
			// Full monthly windows share the cycle's fixed anchor; a witnessed
			// manual start must retain its distinct boundary.
			tolerantReset = true
		}
		if progress.Utilization <= 0 || (progress.Utilization >= 100 && current.Kind != "actual") ||
			(progress.ResetsAt != nil && !quotaPredictionResetMatches(prediction.CurrentEnd, *progress.ResetsAt, tolerantReset)) ||
			(progress.WindowMinutes != nil && *progress.WindowMinutes != current.WindowMinutes) {
			prediction.Current = nil
		} else if progress.ResetsAt != nil {
			// The response uses the canonical cycle boundary for strict UI matching.
			// Copy progress so the original observation remains unchanged.
			canonical := *progress
			reset := prediction.CurrentEnd
			canonical.ResetsAt = &reset
			canonical.RemainingSeconds = max(0, int(time.Until(reset).Seconds()))
			progress = &canonical
			usage.SevenDay = progress
		}
	}
	if prediction.Current != nil || len(prediction.RecentResets) > 0 {
		progress.Prediction = prediction
		// Missing live usage only needs a window when prediction history survives.
		usage.SevenDay = progress
	}
}

func quotaPredictionLongWindowReset(result *OpenAIQuotaResetResult) bool {
	// The consume endpoint describes the codex pair. A single reset window is
	// not sufficient evidence that the long window was reset.
	return result != nil && (result.Code == "success" || result.Code == "ok") && result.WindowsReset >= 2 && (result.Credit == nil || result.Credit.ResetType == "" || result.Credit.ResetType == "codex_rate_limits")
}
