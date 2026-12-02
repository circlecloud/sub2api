package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"
)

const (
	anthropicQuotaFiveHourScope = "anthropic_5h"
	anthropicQuotaSevenDayScope = "anthropic_7d"
	anthropicResetTolerance     = 5 * time.Second
)

func anthropicQuotaPredictionTarget(account *Account, scope string) QuotaPredictionTarget {
	if account == nil {
		return QuotaPredictionTarget{}
	}
	return QuotaPredictionTarget{
		Key:             QuotaPredictionKey{AccountID: account.ID, Scope: scope},
		LedgerAccountID: account.ID, LedgerStartedAt: account.CreatedAt,
		PolicyForWindow: func(int) QuotaPredictionPolicy {
			return QuotaPredictionPolicy{MaxSampleAge: 5 * time.Minute, ResetTolerance: anthropicResetTolerance, BoundaryTolerance: time.Minute, UseResetCompletionTime: true, ResetDrop: &QuotaPredictionDrop{MinimumDrop: 5, BelowPercent: 5, RequireMatchingReset: true}}
		},
	}
}

// Keep source compatibility for existing fetchers while distinguishing JSON null
// or absent utilization from a genuine zero-percent observation.
func (r *ClaudeUsageResponse) UnmarshalJSON(data []byte) error {
	type plain ClaudeUsageResponse
	var decoded plain
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	var presence struct {
		FiveHour struct {
			Utilization *float64 `json:"utilization"`
		} `json:"five_hour"`
		SevenDay struct {
			Utilization *float64 `json:"utilization"`
		} `json:"seven_day"`
	}
	if err := json.Unmarshal(data, &presence); err != nil {
		return err
	}
	*r = ClaudeUsageResponse(decoded)
	r.fiveHourUtilizationMissing = presence.FiveHour.Utilization == nil
	r.sevenDayUtilizationMissing = presence.SevenDay.Utilization == nil
	return nil
}

func cachedClaudeUsageResponse(entry *apiUsageCache) *ClaudeUsageResponse {
	if entry == nil || entry.response == nil {
		return nil
	}
	response := *entry.response
	if response.sampledAt.IsZero() {
		response.sampledAt = entry.timestamp
	}
	return &response
}

func markAnthropicActiveSample(progress *UsageProgress, minutes int, hasPercent bool, at time.Time) {
	if progress == nil {
		return
	}
	progress.WindowMinutes = &minutes
	progress.resetTrusted = progress.ResetsAt != nil
	if !hasPercent || !validQuotaPercent(progress.Utilization) || at.IsZero() || progress.ResetsAt == nil {
		return
	}
	duration, valid := quotaWindowDuration(minutes)
	if valid && at.Before(*progress.ResetsAt) && !progress.ResetsAt.Add(-duration).After(at) {
		sampledAt := at.UTC()
		progress.UtilizationSampledAt = &sampledAt
	}
}

func (s *ClaudeResetCreditService) prepareQuotaPredictionReset(ctx context.Context, account *Account) map[QuotaPredictionKey]*QuotaPredictionResetPreparation {
	prepared := make(map[QuotaPredictionKey]*QuotaPredictionResetPreparation, 1)
	if s.quotaPredictionService == nil {
		return prepared
	}
	target := anthropicQuotaPredictionTarget(account, anthropicQuotaSevenDayScope)
	prepared[target.Key] = s.quotaPredictionService.PrepareTargetReset(ctx, target, s.now().UTC())
	return prepared
}

func (s *ClaudeResetCreditService) completeQuotaPredictionReset(ctx context.Context, account *Account, prepared map[QuotaPredictionKey]*QuotaPredictionResetPreparation, outcome *ClaudeResetOutcome, at time.Time) {
	if s.quotaPredictionService == nil || outcome == nil || outcome.Replayed || outcome.Outcome != ClaudeResetOutcomeReset {
		return
	}
	for _, window := range outcome.Cleared {
		if window == "seven_day" {
			target := anthropicQuotaPredictionTarget(account, anthropicQuotaSevenDayScope)
			s.quotaPredictionService.CompleteTargetReset(ctx, target, prepared[target.Key], at)
		}
	}
}

func anthropicSampleExtraKey(window string) string { return "passive_usage_" + window + "_sample" }

// Store the tuple as one value: independent Extra merges cannot pair an old
// percentage with a new reset, nor extend the lifetime of a partial response.
func writeAnthropicSampleExtra(updates map[string]any, window string, progress *UsageProgress) {
	if progress == nil {
		return
	}
	key := anthropicSampleExtraKey(window)
	updates[key] = nil
	if progress.UtilizationSampledAt == nil || progress.ResetsAt == nil {
		return
	}
	updates[key] = map[string]any{
		"utilization": progress.Utilization,
		"reset_at":    progress.ResetsAt.UTC().Format(time.RFC3339Nano),
		"sampled_at":  progress.UtilizationSampledAt.UTC().Format(time.RFC3339Nano),
	}
}

func anthropicPassiveSample(extra map[string]any, window string, minutes int, now time.Time) *UsageProgress {
	tuple, ok := extra[anthropicSampleExtraKey(window)].(map[string]any)
	if !ok {
		return nil
	}
	percent, err := strconv.ParseFloat(fmt.Sprint(tuple["utilization"]), 64)
	if err != nil || !validQuotaPercent(percent) {
		return nil
	}
	reset, err := parseTime(fmt.Sprint(tuple["reset_at"]))
	if err != nil {
		return nil
	}
	at, err := parseTime(fmt.Sprint(tuple["sampled_at"]))
	if err != nil || at.After(now) {
		return nil
	}
	progress := &UsageProgress{Utilization: percent, ResetsAt: &reset, RemainingSeconds: max(0, int(reset.Sub(now).Seconds()))}
	markAnthropicActiveSample(progress, minutes, true, at)
	if progress.UtilizationSampledAt == nil || !now.Before(reset) {
		return nil
	}
	return progress
}

func applyAnthropicPassiveSamples(info *UsageInfo, extra map[string]any, now time.Time) {
	if info == nil {
		return
	}
	for _, window := range []struct {
		name     string
		minutes  int
		progress **UsageProgress
	}{
		{"5h", 300, &info.FiveHour}, {"7d", 10080, &info.SevenDay},
	} {
		if sample := anthropicPassiveSample(extra, window.name, window.minutes, now); sample != nil {
			*window.progress = sample
		} else if *window.progress != nil {
			minutes := window.minutes
			(*window.progress).WindowMinutes = &minutes
			(*window.progress).UtilizationSampledAt = nil
		}
	}
}

func anthropicQuotaSample(progress *UsageProgress, minutes int) *QuotaPredictionSample {
	if progress == nil || progress.UtilizationSampledAt == nil || progress.ResetsAt == nil {
		return nil
	}
	return &QuotaPredictionSample{WindowMinutes: minutes, Percent: progress.Utilization, ResetAt: *progress.ResetsAt, SampledAt: *progress.UtilizationSampledAt, TrustedStart: true}
}

// Both windows retain independent bounds under the account-level cache entry.
// This is used only by management usage reads, never by the gateway hot path.
func (s *AccountUsageService) addAnthropicWindowUsage(ctx context.Context, account *Account, usage *UsageInfo, now time.Time) {
	if account == nil || usage == nil {
		return
	}
	windows := make(map[string]quotaWindowStatsCache, 2)
	if s.cache != nil {
		if cached, ok := s.cache.windowStatsCache.Load(account.ID); ok {
			if entry, ok := cached.(*windowStatsCache); ok {
				for scope, value := range entry.windows {
					windows[scope] = value
				}
			}
		}
	}
	for _, window := range []struct {
		scope    string
		minutes  int
		progress **UsageProgress
	}{
		{anthropicQuotaFiveHourScope, 300, &usage.FiveHour},
		{anthropicQuotaSevenDayScope, 10080, &usage.SevenDay},
	} {
		progress := *window.progress
		var prediction *UsagePrediction
		if window.scope == anthropicQuotaSevenDayScope && s.quotaPredictionService != nil {
			sample := anthropicQuotaSample(progress, window.minutes)
			prediction = s.quotaPredictionService.ObserveTarget(ctx, anthropicQuotaPredictionTarget(account, window.scope), sample, now)
			fresh := sample != nil && !sample.SampledAt.IsZero() && !sample.SampledAt.After(now) && now.Sub(sample.SampledAt) <= 5*time.Minute && validQuotaPercent(sample.Percent) && now.Before(sample.ResetAt) && !sample.ResetAt.Add(-time.Duration(window.minutes)*time.Minute).After(sample.SampledAt)
			if fresh && progress.resetTrusted && now.Before(prediction.CurrentEnd) && quotaResetMatches(prediction.CurrentEnd, sample.ResetAt, anthropicResetTolerance) {
				// Use the established boundary for every consumer, including the
				// response, prediction validation and local statistics cache key.
				reset := prediction.CurrentEnd
				progress.ResetsAt = &reset
				progress.RemainingSeconds = max(0, int(reset.Sub(now).Seconds()))
			}
		}
		if progress == nil {
			if prediction == nil || len(prediction.RecentResets) == 0 {
				continue
			}
			progress = &UsageProgress{}
			*window.progress = progress
		}
		minutes := window.minutes
		progress.WindowMinutes = &minutes
		progress.Prediction = nil
		if prediction != nil {
			if current := prediction.Current; current != nil {
				if progress.UtilizationSampledAt == nil || now.Sub(*progress.UtilizationSampledAt) > 5*time.Minute || progress.Utilization <= 0 || progress.ResetsAt == nil || !prediction.CurrentEnd.Equal(*progress.ResetsAt) || (progress.Utilization >= 100 && current.Kind != "actual") {
					prediction.Current = nil
				}
			}
			if prediction.Current != nil || len(prediction.RecentResets) > 0 {
				progress.Prediction = prediction
			}
		}
		duration := time.Duration(minutes) * time.Minute
		start, reset, rolling := now.Add(-duration), time.Time{}, true
		pending := prediction != nil && prediction.currentResetPending
		trustedWindow := !pending && progress.resetTrusted && progress.ResetsAt != nil && now.Before(*progress.ResetsAt) && !progress.ResetsAt.Add(-duration).After(now)
		if supportsAnthropicPassiveUsage(account) {
			// Predictions and history use their own bounded interval reads above.
			// Public costs must belong to a known, current provider quota window.
			progress.WindowStats = nil
			if !trustedWindow {
				continue
			}
		}
		if minutes == 300 && !pending {
			// Preserve the existing session-window/hour-anchor fallback when no
			// absolute provider boundary is available.
			start, rolling = account.GetCurrentWindowStartTime(), false
		}
		if progress.ResetsAt != nil {
			reset = *progress.ResetsAt
		}
		if trustedWindow {
			reset, start, rolling = *progress.ResetsAt, progress.ResetsAt.Add(-duration), false
			if prediction != nil && prediction.CurrentEnd.Equal(reset) && !prediction.CurrentStart.IsZero() && prediction.CurrentStart.After(start) {
				start = prediction.CurrentStart
			}
		}
		if entry, ok := windows[window.scope]; ok && now.Sub(entry.timestamp) < windowStatsCacheTTL && entry.resetAt.Equal(reset) && entry.rolling == rolling && (rolling || entry.start.Equal(start)) {
			progress.WindowStats = entry.stats
			continue
		}
		if s.usageLogRepo == nil {
			continue
		}
		stats, err := s.usageLogRepo.GetAccountWindowStats(ctx, account.ID, start)
		if err != nil || stats == nil {
			continue
		}
		progress.WindowStats = windowStatsFromAccountStats(stats)
		windows[window.scope] = quotaWindowStatsCache{stats: progress.WindowStats, start: start, resetAt: reset, rolling: rolling, timestamp: now}
	}
	if s.cache != nil {
		s.cache.windowStatsCache.Store(account.ID, &windowStatsCache{windows: windows})
	}
}
