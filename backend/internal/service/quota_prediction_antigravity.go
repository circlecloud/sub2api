package service

import (
	"context"
	"math"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
)

const (
	antigravityFiveHourMinutes = 5 * 60
	antigravityWeeklyMinutes   = 7 * 24 * 60
)

// AntigravityUsageFamily is determined from the actual upstream model, not the
// requested or billing model. Argon must be classified before ordinary Gemini.
type AntigravityUsageFamily string

const (
	AntigravityUsageGemini     AntigravityUsageFamily = "gemini"
	AntigravityUsageArgon      AntigravityUsageFamily = "argon"
	AntigravityUsageThirdParty AntigravityUsageFamily = "3p"
)

type antigravityUsageIntervalReader interface {
	GetAntigravityUsagePredictionInterval(context.Context, int64, time.Time, time.Time, AntigravityUsageFamily, bool) (*usagestats.AccountStats, error)
}

type antigravityAttributionConfig map[string]antigravityWindowAttributionConfig

type antigravityWindowAttributionConfig struct {
	familyCounts    map[AntigravityUsageFamily]int
	unknownIdentity bool
}

// Only recognized, complete bucket identities establish model membership.
func antigravityBucketFamily(bucketID string) AntigravityUsageFamily {
	var prefix string
	switch {
	case strings.HasSuffix(bucketID, "-weekly"):
		prefix = strings.TrimSuffix(bucketID, "-weekly")
	case strings.HasSuffix(bucketID, "-5h"):
		prefix = strings.TrimSuffix(bucketID, "-5h")
	default:
		return ""
	}
	switch {
	case prefix == "gemini-argon" || strings.HasPrefix(prefix, "gemini-argon-") || prefix == "gemini-4-argon" || strings.HasPrefix(prefix, "gemini-4-argon-"):
		return AntigravityUsageArgon
	case prefix == "gemini":
		return AntigravityUsageGemini
	case prefix == "3p":
		return AntigravityUsageThirdParty
	default:
		return ""
	}
}

func antigravityAttributionConfiguration(usage *UsageInfo) antigravityAttributionConfig {
	if usage.antigravityAttributionConfig != nil {
		return *usage.antigravityAttributionConfig
	}
	config := make(antigravityAttributionConfig)
	for _, group := range usage.AntigravityQuotaGroups {
		if group == nil {
			continue
		}
		for _, window := range group.Windows {
			if window != nil {
				config.addIdentity(window.Window, window.BucketID)
			}
		}
	}
	return config
}

func antigravityAttributionConfigurationFromSummary(summary *antigravity.QuotaSummaryResponse) antigravityAttributionConfig {
	config := make(antigravityAttributionConfig)
	if summary != nil {
		for _, group := range summary.Groups {
			for _, bucket := range group.Buckets {
				config.addIdentity(bucket.Window, bucket.BucketID)
			}
		}
	}
	return config
}

func (config antigravityAttributionConfig) addIdentity(window, bucketID string) {
	if window != "weekly" && window != "5h" {
		return
	}
	period := config[window]
	if period.familyCounts == nil {
		period.familyCounts = make(map[AntigravityUsageFamily]int)
	}
	family := antigravityBucketFamily(bucketID)
	if !strings.HasSuffix(bucketID, "-"+window) {
		family = ""
	}
	period.familyCounts[family]++
	if family == "" {
		period.unknownIdentity = true
	}
	config[window] = period
}

func antigravityQuotaSample(window *AntigravityQuotaWindow) *QuotaPredictionSample {
	if window == nil || window.sampleInvalid || !validQuotaPercent(window.Utilization) || window.Utilization > 100 || window.BucketID == "" || window.WindowMinutes == nil || window.ResetsAt == nil || window.UtilizationSampledAt == nil {
		return nil
	}
	var minutes int
	switch window.Window {
	case "weekly":
		minutes = antigravityWeeklyMinutes
	case "5h":
		minutes = antigravityFiveHourMinutes
	default:
		return nil
	}
	if *window.WindowMinutes != minutes {
		return nil
	}
	return &QuotaPredictionSample{WindowMinutes: minutes, Percent: window.Utilization, ResetAt: *window.ResetsAt, SampledAt: *window.UtilizationSampledAt, TrustedStart: true}
}

func freshAntigravityQuotaSample(sample *QuotaPredictionSample, now time.Time) bool {
	if sample == nil || !validQuotaPercent(sample.Percent) || sample.SampledAt.IsZero() || sample.SampledAt.After(now) || !sample.SampledAt.Before(sample.ResetAt) {
		return false
	}
	if !now.Before(sample.ResetAt) {
		return false
	}
	return !sample.ResetAt.Add(-time.Duration(sample.WindowMinutes) * time.Minute).After(sample.SampledAt)
}

// Cached capacities must agree with the complete statistics returned alongside
// the observation, including logs that arrived after the capacity was cached.
func antigravityPredictionMatchesSample(current *QuotaPredictionSnapshot, sample *QuotaPredictionSample, stats *WindowStats) bool {
	if current == nil || sample == nil || stats == nil || current.WindowMinutes != sample.WindowMinutes || !current.SampleEnd.Equal(sample.SampledAt) || current.UsedPercent != sample.Percent {
		return false
	}
	// A partial-baseline estimate cannot verify this full-window observation.
	if !current.SampleStart.Equal(sample.ResetAt.Add(-time.Duration(sample.WindowMinutes) * time.Minute)) {
		return false
	}
	expected := *stats
	switch current.Kind {
	case "actual":
		if sample.Percent != 100 {
			return false
		}
	case "estimate":
		if sample.Percent <= 0 || sample.Percent >= 100 {
			return false
		}
		factor := 100 / sample.Percent
		requests, tokens := float64(stats.Requests)*factor, float64(stats.Tokens)*factor
		if requests >= float64(math.MaxInt64) || tokens >= float64(math.MaxInt64) {
			return false
		}
		expected.Requests, expected.Tokens = int64(math.Round(requests)), int64(math.Round(tokens))
		expected.Cost *= factor
		expected.StandardCost *= factor
		expected.UserCost *= factor
	default:
		return false
	}
	return current.WindowStats == expected
}

func antigravityQuotaPredictionTarget(account *Account, bucketID string, config antigravityWindowAttributionConfig, reader antigravityUsageIntervalReader) QuotaPredictionTarget {
	if account == nil {
		return QuotaPredictionTarget{}
	}
	family := antigravityBucketFamily(bucketID)
	return QuotaPredictionTarget{
		Key:             QuotaPredictionKey{AccountID: account.ID, Scope: "antigravity:" + bucketID},
		LedgerAccountID: account.ID, LedgerStartedAt: account.CreatedAt,
		PolicyForWindow: func(int) QuotaPredictionPolicy { return QuotaPredictionPolicy{UnlimitedSampleAge: true} },
		IntervalReader: func(ctx context.Context, id int64, start, end time.Time) (*usagestats.AccountStats, error) {
			if reader == nil || family == "" || config.unknownIdentity || config.familyCounts[family] != 1 || !start.Before(end) {
				return nil, nil
			}
			return reader.GetAntigravityUsagePredictionInterval(ctx, id, start, end, family, config.familyCounts[AntigravityUsageArgon] == 1)
		},
	}
}

// Always copy the nested structures this adapter enriches. The raw quota cache
// remains immutable, including across singleflight consumers and batch requests.
func cloneAntigravityUsage(usage *UsageInfo) *UsageInfo {
	if usage == nil {
		return nil
	}
	out := *usage
	if usage.FiveHour != nil {
		window := *usage.FiveHour
		out.FiveHour = &window
	}
	out.AntigravityQuotaGroups = make([]*AntigravityQuotaGroup, len(usage.AntigravityQuotaGroups))
	for i, group := range usage.AntigravityQuotaGroups {
		if group == nil {
			continue
		}
		copy := *group
		copy.Windows = make([]*AntigravityQuotaWindow, len(group.Windows))
		for j, window := range group.Windows {
			if window == nil {
				continue
			}
			value := *window
			if window.ResetsAt != nil {
				reset := *window.ResetsAt
				value.ResetsAt = &reset
			}
			if window.WindowMinutes != nil {
				minutes := *window.WindowMinutes
				value.WindowMinutes = &minutes
			}
			if window.UtilizationSampledAt != nil {
				at := *window.UtilizationSampledAt
				value.UtilizationSampledAt = &at
			}
			if window.WindowStats != nil {
				stats := *window.WindowStats
				value.WindowStats = &stats
			}
			if window.Prediction != nil {
				prediction := *window.Prediction
				prediction.RecentResets = append([]QuotaPredictionReset{}, window.Prediction.RecentResets...)
				cloneSnapshot := func(snapshot *QuotaPredictionSnapshot) *QuotaPredictionSnapshot {
					if snapshot == nil {
						return nil
					}
					copy := *snapshot
					return &copy
				}
				prediction.Current = cloneSnapshot(prediction.Current)
				for i := range prediction.RecentResets {
					reset := &prediction.RecentResets[i]
					reset.Snapshot = cloneSnapshot(reset.Snapshot)
					reset.ActualStats = cloneSnapshot(reset.ActualStats)
				}
				value.Prediction = &prediction
			}
			copy.Windows[j] = &value
		}
		out.AntigravityQuotaGroups[i] = &copy
	}
	return &out
}

func (s *AccountUsageService) antigravityUsageWithPrediction(ctx context.Context, account *Account, raw *UsageInfo, now time.Time, observe bool) *UsageInfo {
	usage := cloneAntigravityUsage(raw)
	if usage == nil {
		return nil
	}
	recalcAntigravityRemainingSeconds(usage)
	if account == nil || account.ID <= 0 || len(usage.AntigravityQuotaGroups) == 0 {
		return usage
	}
	config := antigravityAttributionConfiguration(usage)
	reader, _ := s.usageLogRepo.(antigravityUsageIntervalReader)
	for _, group := range usage.AntigravityQuotaGroups {
		if group == nil {
			continue
		}
		for _, window := range group.Windows {
			if window == nil || (window.Window != "weekly" && window.Window != "5h") {
				continue
			}
			window.WindowStats, window.Prediction = nil, nil
			if window.BucketID == "" {
				continue
			}
			target := antigravityQuotaPredictionTarget(account, window.BucketID, config[window.Window], reader)
			sample := antigravityQuotaSample(window)
			if window.Window == "weekly" && s.quotaPredictionService != nil {
				// Completed windows must archive rather than replay an accepted sample.
				if observe && (sample == nil || now.Before(sample.ResetAt)) {
					window.Prediction = s.quotaPredictionService.ObserveTarget(ctx, target, sample, now)
				} else {
					window.Prediction = s.quotaPredictionService.ReadTarget(ctx, target, now, false)
				}
			}
			// Never pair a cached percentage with a newer ledger interval or estimate.
			if !freshAntigravityQuotaSample(sample, now) {
				if window.Prediction != nil {
					window.Prediction.Current = nil
				}
				continue
			}
			start := sample.ResetAt.Add(-time.Duration(sample.WindowMinutes) * time.Minute)
			if stats, err := target.IntervalReader(ctx, account.ID, start, sample.SampledAt); err == nil && stats != nil && validQuotaActualStats(*stats) {
				window.WindowStats = windowStatsFromAccountStats(stats)
			}
			if window.Prediction != nil && !antigravityPredictionMatchesSample(window.Prediction.Current, sample, window.WindowStats) {
				window.Prediction.Current = nil
			}
		}
	}
	return usage
}
