package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/stretchr/testify/require"
)

type antigravityLedgerEntry struct {
	at                          time.Time
	upstream, requested, billed string
	stats                       usagestats.AccountStats
}

type antigravityLedgerCall struct {
	id               int64
	start, end       time.Time
	family           AntigravityUsageFamily
	independentArgon bool
}

type antigravityLedgerStub struct {
	UsageLogRepository
	entries      []antigravityLedgerEntry
	calls        []antigravityLedgerCall
	accountCalls int
	err          error
}

func (r *antigravityLedgerStub) GetAccountUsagePredictionInterval(context.Context, int64, time.Time, time.Time) (*usagestats.AccountStats, error) {
	r.accountCalls++
	return &usagestats.AccountStats{Requests: 999999}, nil
}

func (r *antigravityLedgerStub) GetAntigravityUsagePredictionInterval(_ context.Context, id int64, start, end time.Time, family AntigravityUsageFamily, argon bool) (*usagestats.AccountStats, error) {
	r.calls = append(r.calls, antigravityLedgerCall{id, start, end, family, argon})
	if r.err != nil {
		return nil, r.err
	}
	out := &usagestats.AccountStats{}
	for _, entry := range r.entries {
		if entry.at.Before(start) || !entry.at.Before(end) {
			continue
		}
		var found AntigravityUsageFamily
		model := strings.ToLower(strings.TrimSpace(entry.upstream))
		switch {
		case strings.HasPrefix(model, "gemini-4-argon"):
			found = AntigravityUsageArgon
		case strings.HasPrefix(model, "gemini-"):
			found = AntigravityUsageGemini
		case strings.HasPrefix(model, "claude-"), strings.HasPrefix(model, "gpt-"):
			found = AntigravityUsageThirdParty
		default:
			return nil, nil
		}
		if found == AntigravityUsageArgon && family == AntigravityUsageGemini && !argon {
			return nil, nil
		}
		if found != family {
			continue
		}
		out.Requests += entry.stats.Requests
		out.Tokens += entry.stats.Tokens
		out.Cost += entry.stats.Cost
		out.StandardCost += entry.stats.StandardCost
		out.UserCost += entry.stats.UserCost
	}
	return out, nil
}

func antigravityTestUsage(at, reset time.Time, percent float64, ids ...string) *UsageInfo {
	usage := &UsageInfo{}
	for _, id := range ids {
		period, minutes := "weekly", antigravityWeeklyMinutes
		if strings.HasSuffix(id, "-5h") {
			period, minutes = "5h", antigravityFiveHourMinutes
		}
		window := &AntigravityQuotaWindow{BucketID: id, Window: period, WindowMinutes: &minutes, Utilization: percent, ResetsAt: &reset, UtilizationSampledAt: &at}
		usage.AntigravityQuotaGroups = append(usage.AntigravityQuotaGroups, &AntigravityQuotaGroup{Key: strings.TrimSuffix(id, "-"+period), Windows: []*AntigravityQuotaWindow{window}})
	}
	return usage
}

func antigravityTestFixture() (*AccountUsageService, *predictionMemoryCache, *antigravityLedgerStub, *Account, time.Time) {
	at := time.Date(2026, 11, 10, 12, 0, 0, 123, time.UTC)
	cache := &predictionMemoryCache{}
	ledger := &antigravityLedgerStub{}
	account := &Account{ID: 71, Platform: PlatformAntigravity, Type: AccountTypeOAuth, CreatedAt: at.Add(-90 * 24 * time.Hour), Credentials: map[string]any{"access_token": "test-token"}}
	svc := &AccountUsageService{cache: NewUsageCache(), usageLogRepo: ledger, quotaPredictionService: NewQuotaPredictionService(cache, ledger), antigravityQuotaFetcher: NewAntigravityQuotaFetcher(nil, nil)}
	return svc, cache, ledger, account, at
}

func antigravityWindow(usage *UsageInfo, index int) *AntigravityQuotaWindow {
	return usage.AntigravityQuotaGroups[index].Windows[0]
}

func TestAntigravityPredictionBucketIsolationAndSampleEnd(t *testing.T) {
	svc, _, ledger, account, at := antigravityTestFixture()
	reset := at.Add(24 * time.Hour)
	usage := antigravityTestUsage(at, reset, 100, "gemini-weekly", "gemini-argon-weekly", "3p-weekly")
	for i, model := range []string{"gemini-3-pro", " Gemini-4-Argon-high ", "claude-sonnet", "gpt-5"} {
		n := int64(i + 1)
		ledger.entries = append(ledger.entries, antigravityLedgerEntry{at: at.Add(-time.Second), upstream: model, requested: "gemini-request", billed: "claude-billing", stats: usagestats.AccountStats{Requests: n, Tokens: n * 10, Cost: float64(n) * 2, StandardCost: float64(n), UserCost: float64(n) / 2}})
	}
	// The right endpoint and requests after sampling are never part of the sample.
	ledger.entries = append(ledger.entries, antigravityLedgerEntry{at: at, upstream: "unknown", stats: usagestats.AccountStats{Requests: 999}})
	out := svc.antigravityUsageWithPrediction(context.Background(), account, usage, at.Add(10*time.Second), true)
	for i, requests := range []int64{1, 2, 7} {
		window := antigravityWindow(out, i)
		require.NotNil(t, window.WindowStats)
		require.Equal(t, requests, window.WindowStats.Requests)
		require.Equal(t, requests*10, window.WindowStats.Tokens)
		require.Equal(t, float64(requests)*2, window.WindowStats.Cost)
		require.Equal(t, float64(requests), window.WindowStats.StandardCost)
		require.Equal(t, float64(requests)/2, window.WindowStats.UserCost)
		require.Equal(t, "actual", window.Prediction.Current.Kind)
		require.Equal(t, requests, window.Prediction.Current.Requests)
		require.True(t, window.Prediction.Current.SampleEnd.Equal(at))
	}
	require.Zero(t, ledger.accountCalls)
	for _, call := range ledger.calls {
		require.Equal(t, at, call.end)
		require.Equal(t, account.ID, call.id)
		require.True(t, call.independentArgon)
	}
	for _, group := range usage.AntigravityQuotaGroups {
		require.Nil(t, group.Windows[0].Prediction)
		require.Nil(t, group.Windows[0].WindowStats)
	}
}

func TestAntigravityPredictionWindowStatsAndCachedSamples(t *testing.T) {
	svc, cache, ledger, account, at := antigravityTestFixture()
	ids := []string{"gemini-weekly", "gemini-argon-weekly", "3p-weekly"}
	reset := at.Add(24 * time.Hour)
	for i, model := range []string{"gemini-pro", "gemini-4-argon-medium", "gpt-5"} {
		ledger.entries = append(ledger.entries, antigravityLedgerEntry{at: at.Add(-time.Second), upstream: model, requested: "other-family", stats: usagestats.AccountStats{Requests: int64(i + 1), Tokens: int64((i + 1) * 10)}})
	}
	first := antigravityTestUsage(at, reset, 20, ids...)
	out := svc.antigravityUsageWithPrediction(context.Background(), account, first, at, true)
	for i := range ids {
		window := antigravityWindow(out, i)
		require.NotNil(t, window.WindowStats)
		require.EqualValues(t, i+1, window.WindowStats.Requests)
		require.EqualValues(t, (i+1)*5, window.Prediction.Current.Requests)
	}
	secondAt := at.Add(time.Minute)
	second := antigravityTestUsage(secondAt, reset, 40, ids...)
	out = svc.antigravityUsageWithPrediction(context.Background(), account, second, secondAt, true)
	for i := range ids {
		window := antigravityWindow(out, i)
		require.EqualValues(t, i+1, window.WindowStats.Requests)
		require.Equal(t, "estimate", window.Prediction.Current.Kind)
		require.Equal(t, reset.Add(-7*24*time.Hour), window.Prediction.Current.SampleStart)
		require.Equal(t, secondAt, window.Prediction.Current.SampleEnd)
	}
	sets := cache.sets
	for i := 0; i < 3; i++ {
		out = svc.antigravityUsageWithPrediction(context.Background(), account, second, secondAt.Add(time.Second), false)
		require.NotNil(t, antigravityWindow(out, 0).Prediction.Current)
	}
	require.Equal(t, sets, cache.sets, "cache reads do not sample again")
	out = svc.antigravityUsageWithPrediction(context.Background(), account, second, secondAt.Add(5*time.Minute+time.Nanosecond), false)
	require.NotNil(t, antigravityWindow(out, 0).Prediction.Current)
	require.EqualValues(t, 1, antigravityWindow(out, 0).WindowStats.Requests)
	require.Equal(t, secondAt, *antigravityWindow(out, 0).UtilizationSampledAt)
	out = svc.antigravityUsageWithPrediction(context.Background(), account, first, secondAt, true)
	require.Nil(t, antigravityWindow(out, 0).Prediction.Current, "old ratios cannot be paired with newer estimates")
}

func TestAntigravityPredictionSamplesRemainValidWithinWindow(t *testing.T) {
	for _, period := range []struct {
		bucket  string
		minutes int
	}{
		{"gemini-weekly", antigravityWeeklyMinutes},
		{"gemini-5h", antigravityFiveHourMinutes},
	} {
		duration := time.Duration(period.minutes) * time.Minute
		for _, age := range []time.Duration{5*time.Minute + time.Nanosecond, duration - 2*time.Hour, duration - time.Hour - time.Nanosecond} {
			for _, observe := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/age=%s/observe=%t", period.bucket, age, observe), func(t *testing.T) {
					svc, cache, ledger, account, at := antigravityTestFixture()
					reset := at.Add(duration - time.Hour)
					usage := antigravityTestUsage(at, reset, 20, period.bucket)
					ledger.entries = []antigravityLedgerEntry{
						{at: at.Add(-time.Second), upstream: "gemini-pro", stats: usagestats.AccountStats{Requests: 2, Tokens: 20, Cost: 4, StandardCost: 2, UserCost: 1}},
						{at: at, upstream: "unknown", stats: usagestats.AccountStats{Requests: 999}},
					}
					if !observe {
						svc.antigravityUsageWithPrediction(context.Background(), account, usage, at, true)
						ledger.calls = nil
					}
					sets := cache.sets
					out := svc.antigravityUsageWithPrediction(context.Background(), account, usage, at.Add(age), observe)
					window := antigravityWindow(out, 0)
					require.Equal(t, &WindowStats{Requests: 2, Tokens: 20, Cost: 4, StandardCost: 2, UserCost: 1}, window.WindowStats)
					require.Equal(t, at, *window.UtilizationSampledAt)
					if period.minutes == antigravityWeeklyMinutes {
						require.NotNil(t, window.Prediction.Current)
						require.EqualValues(t, 10, window.Prediction.Current.Requests)
						require.EqualValues(t, 100, window.Prediction.Current.Tokens)
						require.Equal(t, 20.0, window.Prediction.Current.Cost)
						require.Equal(t, 20.0, window.Prediction.Current.UsedPercent)
						require.Equal(t, at, window.Prediction.Current.SampleEnd)
						require.Empty(t, window.Prediction.RecentResets)
					} else {
						require.Nil(t, window.Prediction)
						require.Empty(t, cache.docs)
					}
					if !observe {
						require.Equal(t, sets, cache.sets, "reading an older sample does not observe it again")
					}
					require.NotEmpty(t, ledger.calls)
					for _, call := range ledger.calls {
						require.Equal(t, account.ID, call.id)
						require.Equal(t, reset.Add(-duration), call.start)
						require.Equal(t, at, call.end, "elapsed wall time never extends the sampled interval")
					}
					require.Nil(t, antigravityWindow(usage, 0).WindowStats)
					require.Nil(t, antigravityWindow(usage, 0).Prediction)
				})
			}
		}
	}
}

func TestAntigravityPredictionRetainedSampleResetBoundary(t *testing.T) {
	for _, bucket := range []string{"gemini-weekly", "gemini-5h"} {
		for _, observe := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/observe=%t", bucket, observe), func(t *testing.T) {
				svc, cache, ledger, account, at := antigravityTestFixture()
				reset := at.Add(2 * time.Hour)
				usage := antigravityTestUsage(at, reset, 20, bucket)
				ledger.entries = []antigravityLedgerEntry{
					{at: at.Add(-time.Second), upstream: "gemini-pro", stats: usagestats.AccountStats{Requests: 2}},
					{at: at.Add(time.Hour), upstream: "gemini-pro", stats: usagestats.AccountStats{Requests: 3}},
				}
				svc.antigravityUsageWithPrediction(context.Background(), account, usage, at, true)
				ledger.calls = nil
				out := svc.antigravityUsageWithPrediction(context.Background(), account, usage, reset, observe)
				window := antigravityWindow(out, 0)
				require.Nil(t, window.WindowStats, "current statistics end at the real reset")
				after := svc.antigravityUsageWithPrediction(context.Background(), account, usage, reset.Add(time.Nanosecond), observe)
				require.Nil(t, antigravityWindow(after, 0).WindowStats)
				if bucket == "gemini-5h" {
					require.Nil(t, window.WindowStats)
					require.Nil(t, window.Prediction)
					require.Empty(t, ledger.calls)
					require.Empty(t, cache.docs)
					return
				}
				require.Nil(t, window.Prediction.Current)
				require.Len(t, window.Prediction.RecentResets, 1)
				history := window.Prediction.RecentResets[0]
				require.Equal(t, "natural", history.EndReason)
				require.Equal(t, reset, history.ResetTime)
				require.Equal(t, reset, history.Snapshot.SampleEnd)
				require.EqualValues(t, 5, history.Snapshot.Requests)
				require.Nil(t, antigravityWindow(after, 0).Prediction.Current)
				require.Equal(t, window.Prediction.RecentResets, antigravityWindow(after, 0).Prediction.RecentResets)
				for _, call := range ledger.calls {
					require.Equal(t, reset, call.end, "history aggregates through the actual reset")
				}
				doc, err := cache.Get(context.Background(), account.ID, "antigravity:"+bucket)
				require.NoError(t, err)
				require.Nil(t, doc.Current)
			})
		}
	}
}

func TestAntigravityPredictionRetainedSampleLateLedgerEntries(t *testing.T) {
	for _, percent := range []float64{20, 100} {
		for _, delta := range []struct {
			name  string
			stats usagestats.AccountStats
		}{
			{"requests", usagestats.AccountStats{Requests: 1}},
			{"tokens", usagestats.AccountStats{Tokens: 1}},
			{"cost", usagestats.AccountStats{Cost: 1}},
			{"standard cost", usagestats.AccountStats{StandardCost: 1}},
			{"user cost", usagestats.AccountStats{UserCost: 1}},
		} {
			t.Run(fmt.Sprintf("percent=%g/%s", percent, delta.name), func(t *testing.T) {
				svc, _, ledger, account, at := antigravityTestFixture()
				reset := at.Add(24 * time.Hour)
				usage := antigravityTestUsage(at, reset, percent, "gemini-weekly")
				ledger.entries = []antigravityLedgerEntry{{at: at.Add(-time.Second), upstream: "gemini-pro", stats: usagestats.AccountStats{Requests: 10, Tokens: 100, Cost: 20, StandardCost: 10, UserCost: 5}}}
				out := svc.antigravityUsageWithPrediction(context.Background(), account, usage, at, true)
				require.NotNil(t, antigravityWindow(out, 0).Prediction.Current)
				require.EqualValues(t, 1000/percent, antigravityWindow(out, 0).Prediction.Current.Requests)
				ledger.entries = append(ledger.entries, antigravityLedgerEntry{at: at.Add(-time.Nanosecond), upstream: "gemini-pro", stats: delta.stats})
				for _, observe := range []bool{false, true} {
					out = svc.antigravityUsageWithPrediction(context.Background(), account, usage, at.Add(6*time.Hour), observe)
					window := antigravityWindow(out, 0)
					require.EqualValues(t, 10+delta.stats.Requests, window.WindowStats.Requests)
					require.EqualValues(t, 100+delta.stats.Tokens, window.WindowStats.Tokens)
					require.Equal(t, 20+delta.stats.Cost, window.WindowStats.Cost)
					require.Equal(t, 10+delta.stats.StandardCost, window.WindowStats.StandardCost)
					require.Equal(t, 5+delta.stats.UserCost, window.WindowStats.UserCost)
					require.Equal(t, at, *window.UtilizationSampledAt)
					require.Nil(t, window.Prediction.Current, "a retained capacity must match all statistics in its paired observation")
				}
			})
		}
	}
}

func TestAntigravityPredictionRetainedSampleCapacityRounding(t *testing.T) {
	svc, _, ledger, account, at := antigravityTestFixture()
	usage := antigravityTestUsage(at, at.Add(24*time.Hour), 37, "gemini-weekly")
	ledger.entries = []antigravityLedgerEntry{{at: at.Add(-time.Second), upstream: "gemini-pro", stats: usagestats.AccountStats{Requests: 2, Tokens: 3, Cost: 0.1, StandardCost: 0.2, UserCost: 0.3}}}
	for _, observe := range []bool{true, false} {
		out := svc.antigravityUsageWithPrediction(context.Background(), account, usage, at.Add(6*time.Hour), observe)
		window := antigravityWindow(out, 0)
		require.NotNil(t, window.Prediction.Current)
		require.EqualValues(t, 5, window.Prediction.Current.Requests)
		require.EqualValues(t, 8, window.Prediction.Current.Tokens)
		require.InDelta(t, 0.1*100/37, window.Prediction.Current.Cost, 1e-12)
		require.InDelta(t, 0.2*100/37, window.Prediction.Current.StandardCost, 1e-12)
		require.InDelta(t, 0.3*100/37, window.Prediction.Current.UserCost, 1e-12)
	}
}

func TestAntigravityPredictionPartialBaselineKeepsActualStats(t *testing.T) {
	svc, _, ledger, account, at := antigravityTestFixture()
	account.CreatedAt = at.Add(-time.Hour)
	reset := at.Add(24 * time.Hour)
	ledger.entries = []antigravityLedgerEntry{
		{at: at.Add(-time.Second), upstream: "gemini-pro", stats: usagestats.AccountStats{Requests: 10}},
		{at: at.Add(30 * time.Minute), upstream: "gemini-pro", stats: usagestats.AccountStats{Requests: 2}},
	}
	first := antigravityTestUsage(at, reset, 20, "gemini-weekly")
	svc.antigravityUsageWithPrediction(context.Background(), account, first, at, true)
	next := antigravityTestUsage(at.Add(time.Hour), reset, 40, "gemini-weekly")
	out := svc.antigravityUsageWithPrediction(context.Background(), account, next, at.Add(6*time.Hour), true)
	window := antigravityWindow(out, 0)
	require.EqualValues(t, 12, window.WindowStats.Requests)
	require.Nil(t, window.Prediction.Current, "partial-baseline capacities cannot verify the complete window pair")
}

func TestAntigravityPredictionRetainedSamplePairing(t *testing.T) {
	for _, failure := range []string{"older sample", "different percent", "different sample time", "ledger unavailable", "new observation ledger unavailable"} {
		t.Run(failure, func(t *testing.T) {
			svc, cache, ledger, account, at := antigravityTestFixture()
			reset := at.Add(24 * time.Hour)
			ledger.entries = []antigravityLedgerEntry{{at: at.Add(-time.Second), upstream: "gemini-pro", stats: usagestats.AccountStats{Requests: 2}}}
			first := antigravityTestUsage(at, reset, 20, "gemini-weekly")
			svc.antigravityUsageWithPrediction(context.Background(), account, first, at, true)
			nextAt := at.Add(time.Minute)
			next := antigravityTestUsage(nextAt, reset, 40, "gemini-weekly")
			out := svc.antigravityUsageWithPrediction(context.Background(), account, next, nextAt, true)
			require.NotNil(t, antigravityWindow(out, 0).Prediction.Current)
			sets := cache.sets
			observe := false
			switch failure {
			case "older sample":
				next, observe = first, true
			case "different percent":
				antigravityWindow(next, 0).Utilization = 60
			case "different sample time":
				later := nextAt.Add(time.Second)
				antigravityWindow(next, 0).UtilizationSampledAt = &later
			case "ledger unavailable":
				ledger.err = errors.New("ledger unavailable")
			case "new observation ledger unavailable":
				next = antigravityTestUsage(at.Add(time.Hour), reset, 60, "gemini-weekly")
				observe = true
				ledger.err = errors.New("ledger unavailable")
				sets++
			}
			out = svc.antigravityUsageWithPrediction(context.Background(), account, next, at.Add(6*time.Hour), observe)
			require.Nil(t, antigravityWindow(out, 0).Prediction.Current)
			if ledger.err != nil {
				require.Nil(t, antigravityWindow(out, 0).WindowStats)
			} else {
				require.NotNil(t, antigravityWindow(out, 0).WindowStats)
				require.EqualValues(t, 2, antigravityWindow(out, 0).WindowStats.Requests)
			}
			require.Equal(t, sets, cache.sets)
			doc, err := cache.Get(context.Background(), account.ID, "antigravity:gemini-weekly")
			require.NoError(t, err)
			if failure == "new observation ledger unavailable" {
				require.Equal(t, at.Add(time.Hour), doc.Current.Latest.Time)
				require.Equal(t, 60.0, doc.Current.Latest.Percent)
			} else {
				require.Equal(t, nextAt, doc.Current.Latest.Time)
				require.Equal(t, 40.0, doc.Current.Latest.Percent)
			}
			require.Equal(t, nextAt, doc.Current.Snapshot.SampleEnd)
		})
	}
}

func TestAntigravityPredictionUnknownAndUnassignedUsage(t *testing.T) {
	for _, model := range []string{"", "unrecognized-v1", "gemini-4-argon-low", "gemini-4-argon", "GEMINI-4-ARGON-future"} {
		t.Run(model, func(t *testing.T) {
			svc, _, ledger, account, at := antigravityTestFixture()
			usage := antigravityTestUsage(at, at.Add(time.Hour), 100, "gemini-weekly", "3p-weekly")
			ledger.entries = []antigravityLedgerEntry{{at: at.Add(-time.Second), upstream: model, requested: "gemini-pro", billed: "gemini-pro", stats: usagestats.AccountStats{Requests: 10}}}
			out := svc.antigravityUsageWithPrediction(context.Background(), account, usage, at, true)
			require.Nil(t, antigravityWindow(out, 0).WindowStats)
			require.Nil(t, antigravityWindow(out, 0).Prediction.Current)
			if strings.HasPrefix(strings.ToLower(model), "gemini-4-argon") {
				require.NotNil(t, antigravityWindow(out, 1).WindowStats, "missing Argon must not contaminate 3p")
				require.Zero(t, antigravityWindow(out, 1).WindowStats.Requests)
			} else {
				require.Nil(t, antigravityWindow(out, 1).WindowStats)
			}
			out = svc.antigravityUsageWithPrediction(context.Background(), account, usage, at.Add(time.Hour+time.Second), false)
			for _, i := range []int{0} {
				require.Len(t, antigravityWindow(out, i).Prediction.RecentResets, 1)
				require.True(t, antigravityWindow(out, i).Prediction.RecentResets[0].StatsUnavailable)
			}
		})
	}
}

func TestAntigravityPredictionCompleteSummaryIdentities(t *testing.T) {
	for _, tc := range []struct{ name, extra string }{
		{"unknown", `{"bucketId":"future-weekly","window":"weekly","remainingFraction":0.5}`},
		{"empty identity", `{"bucketId":"","window":"weekly","remainingFraction":0.5}`},
		{"same family null ratio", `{"bucketId":"gemini-argon-v2-weekly","window":"weekly","remainingFraction":null}`},
		{"same family absent ratio", `{"bucketId":"gemini-argon-v2-weekly","window":"weekly"}`},
		{"unknown null ratio", `{"bucketId":"future-weekly","window":"weekly","remainingFraction":null}`},
		{"empty identity absent ratio", `{"window":"weekly"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, _, ledger, account, at := antigravityTestFixture()
			var summary antigravity.QuotaSummaryResponse
			body := fmt.Sprintf(`{"groups":[{"displayName":"Argon","buckets":[{"bucketId":"gemini-argon-weekly","window":"weekly","remainingFraction":0.5,"resetTime":%q},%s]}]}`, at.Add(time.Hour).Format(time.RFC3339Nano), tc.extra)
			require.NoError(t, json.Unmarshal([]byte(body), &summary))
			config := antigravityAttributionConfigurationFromSummary(&summary)
			usage := &UsageInfo{AntigravityQuotaGroups: buildAntigravityQuotaGroups(&summary), antigravityAttributionConfig: &config}
			for _, group := range usage.AntigravityQuotaGroups {
				for _, window := range group.Windows {
					window.UtilizationSampledAt = &at
				}
			}
			ledger.entries = []antigravityLedgerEntry{{at: at.Add(-time.Second), upstream: "gemini-4-argon-high", stats: usagestats.AccountStats{Requests: 2, Tokens: 20}}}
			out := svc.antigravityUsageWithPrediction(context.Background(), account, usage, at, true)
			require.Equal(t, 50.0, antigravityWindow(out, 0).Utilization)
			require.Nil(t, antigravityWindow(out, 0).WindowStats)
			require.Nil(t, antigravityWindow(out, 0).Prediction.Current)
			require.Empty(t, ledger.calls, "ambiguous bucket membership must not produce partial aggregates")
		})
	}
	// An unidentified weekly bucket may share any known family's quota.
	svc, _, ledger, account, at := antigravityTestFixture()
	usage := antigravityTestUsage(at, at.Add(time.Hour), 100, "gemini-weekly", "gemini-argon-weekly", "3p-weekly", "future-weekly")
	out := svc.antigravityUsageWithPrediction(context.Background(), account, usage, at, true)
	for i := 0; i < 4; i++ {
		require.Nil(t, antigravityWindow(out, i).WindowStats)
		require.Nil(t, antigravityWindow(out, i).Prediction.Current)
	}
	require.Empty(t, ledger.calls)
}

func TestAntigravityPredictionScopeUsesAccountAndFullBucket(t *testing.T) {
	_, _, ledger, account, at := antigravityTestFixture()
	usage := antigravityTestUsage(at, at.Add(time.Hour), 20, "gemini-weekly", "gemini-argon-weekly")
	config := antigravityAttributionConfiguration(usage)
	target := antigravityQuotaPredictionTarget(account, "gemini-weekly", config["weekly"], ledger)
	require.Equal(t, "antigravity:gemini-weekly", target.Key.Scope)
	other := antigravityQuotaPredictionTarget(account, "gemini-argon-weekly", config["weekly"], ledger)
	require.NotEqual(t, target.Key, other.Key)
	copy := *account
	copy.ID++
	other = antigravityQuotaPredictionTarget(&copy, "gemini-weekly", config["weekly"], ledger)
	require.NotEqual(t, target.Key, other.Key)
}

func TestAntigravityPredictionRetainedSampleScopeIsolation(t *testing.T) {
	svc, cache, ledger, account, at := antigravityTestFixture()
	ctx := context.Background()
	reset := at.Add(24 * time.Hour)
	ledger.entries = []antigravityLedgerEntry{
		{at: at.Add(-time.Second), upstream: "gemini-pro", stats: usagestats.AccountStats{Requests: 2}},
		{at: at.Add(-time.Second), upstream: "claude-sonnet", stats: usagestats.AccountStats{Requests: 3}},
	}
	first := antigravityTestUsage(at, reset, 20, "gemini-weekly")
	out := svc.antigravityUsageWithPrediction(ctx, account, first, at.Add(6*time.Hour), true)
	require.NotNil(t, antigravityWindow(out, 0).Prediction.Current)
	require.EqualValues(t, 10, antigravityWindow(out, 0).Prediction.Current.Requests)
	for _, bucket := range []string{"gemini-weekly", "3p-weekly"} {
		other := *account
		if bucket == "gemini-weekly" {
			other.ID++
		}
		usage := antigravityTestUsage(at, reset, 40, bucket)
		out = svc.antigravityUsageWithPrediction(ctx, &other, usage, at.Add(7*time.Hour), false)
		require.Nil(t, antigravityWindow(out, 0).Prediction.Current, "another resource cannot reuse an estimate")
		require.Equal(t, other.ID, ledger.calls[len(ledger.calls)-1].id)
		out = svc.antigravityUsageWithPrediction(ctx, &other, usage, at.Add(7*time.Hour), true)
		require.NotNil(t, antigravityWindow(out, 0).Prediction.Current)
	}
	require.Len(t, cache.docs, 3)
	doc, err := cache.Get(ctx, account.ID, "antigravity:gemini-weekly")
	require.NoError(t, err)
	require.Equal(t, 20.0, doc.Current.Latest.Percent)
	require.Equal(t, at, doc.Current.Latest.Time)
	out = svc.antigravityUsageWithPrediction(ctx, account, first, at.Add(8*time.Hour), false)
	require.EqualValues(t, 10, antigravityWindow(out, 0).Prediction.Current.Requests)
}

func TestAntigravityPredictionResetHistoryAndLimit(t *testing.T) {
	svc, _, _, account, at := antigravityTestFixture()
	ctx := context.Background()
	reset := at.Add(time.Hour)
	usage := antigravityTestUsage(at, reset, 80, "gemini-argon-weekly")
	svc.antigravityUsageWithPrediction(ctx, account, usage, at, true)
	dropAt := at.Add(time.Minute)
	drop := antigravityTestUsage(dropAt, reset, 1, "gemini-argon-weekly")
	out := svc.antigravityUsageWithPrediction(ctx, account, drop, dropAt, true)
	require.Empty(t, antigravityWindow(out, 0).Prediction.RecentResets, "a single drop with the same reset is not reset evidence")
	out = svc.antigravityUsageWithPrediction(ctx, account, drop, reset.Add(time.Second), false)
	history := antigravityWindow(out, 0).Prediction.RecentResets
	require.Len(t, history, 1)
	require.Equal(t, "natural", history[0].EndReason)
	require.Equal(t, 80.0, history[0].MaxUsedPercent)
	require.NotNil(t, history[0].Snapshot)
	for i := 1; i <= 12; i++ {
		sampleAt := reset.Add(time.Duration(i-1)*7*24*time.Hour + time.Minute)
		nextReset := reset.Add(time.Duration(i) * 7 * 24 * time.Hour)
		next := antigravityTestUsage(sampleAt, nextReset, 100, "gemini-argon-weekly")
		svc.antigravityUsageWithPrediction(ctx, account, next, sampleAt, true)
		out = svc.antigravityUsageWithPrediction(ctx, account, next, nextReset.Add(time.Second), false)
	}
	require.Len(t, antigravityWindow(out, 0).Prediction.RecentResets, 10)
	for _, r := range antigravityWindow(out, 0).Prediction.RecentResets {
		require.False(t, r.StatsUnavailable)
		require.Equal(t, "actual", r.Snapshot.Kind)
	}
	// A moved absolute boundary archives at the new cycle start, not a guessed drop.
	svc, _, _, account, at = antigravityTestFixture()
	usage = antigravityTestUsage(at, at.Add(time.Hour), 40, "gemini-argon-weekly")
	svc.antigravityUsageWithPrediction(ctx, account, usage, at, true)
	at = at.Add(time.Minute)
	next := antigravityTestUsage(at, at.Add(7*24*time.Hour), 1, "gemini-argon-weekly")
	out = svc.antigravityUsageWithPrediction(ctx, account, next, at, true)
	history = antigravityWindow(out, 0).Prediction.RecentResets
	require.Len(t, history, 1)
	require.Equal(t, "external", history[0].EndReason)
	require.Equal(t, at, history[0].EndedAt)
	require.Equal(t, at, antigravityWindow(out, 0).Prediction.CurrentStart)
}

func TestAntigravityPredictionInvalidSamplesAndAmbiguousBuckets(t *testing.T) {
	mutations := []struct {
		name   string
		mutate func(*AntigravityQuotaWindow)
	}{
		{"reset missing", func(w *AntigravityQuotaWindow) { w.ResetsAt = nil }},
		{"timestamp missing", func(w *AntigravityQuotaWindow) { w.UtilizationSampledAt = nil }},
		{"window missing", func(w *AntigravityQuotaWindow) { w.WindowMinutes = nil }},
		{"bucket missing", func(w *AntigravityQuotaWindow) { w.BucketID = "" }},
		{"wrong window", func(w *AntigravityQuotaWindow) { n := 300; w.WindowMinutes = &n }},
		{"invalid percent", func(w *AntigravityQuotaWindow) { w.Utilization = 101 }},
		{"sample before window", func(w *AntigravityQuotaWindow) {
			at := w.ResetsAt.Add(-7*24*time.Hour - time.Nanosecond)
			w.UtilizationSampledAt = &at
		}},
		{"future", func(w *AntigravityQuotaWindow) {
			at := w.UtilizationSampledAt.Add(time.Second)
			w.UtilizationSampledAt = &at
		}},
	}
	for _, tc := range mutations {
		t.Run(tc.name, func(t *testing.T) {
			svc, cache, _, account, at := antigravityTestFixture()
			usage := antigravityTestUsage(at, at.Add(time.Hour), 50, "gemini-weekly")
			tc.mutate(antigravityWindow(usage, 0))
			out := svc.antigravityUsageWithPrediction(context.Background(), account, usage, at, true)
			if prediction := antigravityWindow(out, 0).Prediction; prediction != nil {
				require.Nil(t, prediction.Current)
			}
			require.Nil(t, antigravityWindow(out, 0).WindowStats)
			require.Empty(t, cache.docs)
		})
	}
	svc, _, ledger, account, at := antigravityTestFixture()
	usage := antigravityTestUsage(at, at.Add(time.Hour), 100, "gemini-argon-weekly", "gemini-argon-v2-weekly")
	out := svc.antigravityUsageWithPrediction(context.Background(), account, usage, at, true)
	for i := 0; i < 2; i++ {
		require.Nil(t, antigravityWindow(out, i).WindowStats)
		require.Nil(t, antigravityWindow(out, i).Prediction.Current)
	}
	require.Empty(t, ledger.calls, "model-only logs cannot be divided between two same-family buckets")
	modelOnly := &UsageInfo{AntigravityQuota: map[string]*AntigravityModelQuota{"gemini-4-argon-high": {Utilization: 40}}}
	out = svc.antigravityUsageWithPrediction(context.Background(), account, modelOnly, at, true)
	require.Nil(t, out.SevenDay)
	require.Empty(t, out.AntigravityQuotaGroups)
}

func TestAntigravityPredictionAdvisoryFailuresAndRecovery(t *testing.T) {
	ctx := context.Background()
	for _, write := range []bool{false, true} {
		t.Run(fmt.Sprint(write), func(t *testing.T) {
			svc, cache, ledger, account, at := antigravityTestFixture()
			ledger.entries = []antigravityLedgerEntry{{at: at.Add(-time.Second), upstream: "gemini-4-argon-high", stats: usagestats.AccountStats{Requests: 2, Tokens: 20}}}
			if write {
				cache.setErr = errors.New("redis unavailable")
			} else {
				cache.getErr = errors.New("redis unavailable")
			}
			usage := antigravityTestUsage(at, at.Add(time.Hour), 37, "gemini-argon-weekly")
			out := svc.antigravityUsageWithPrediction(ctx, account, usage, at, true)
			require.Equal(t, 37.0, antigravityWindow(out, 0).Utilization)
			require.EqualValues(t, 2, antigravityWindow(out, 0).WindowStats.Requests)
			require.Empty(t, out.Error)
			cache.getErr, cache.setErr = nil, nil
			nextAt := at.Add(time.Minute)
			next := antigravityTestUsage(nextAt, at.Add(time.Hour), 60, "gemini-argon-weekly")
			out = svc.antigravityUsageWithPrediction(ctx, account, next, nextAt, true)
			require.EqualValues(t, 2, antigravityWindow(out, 0).WindowStats.Requests)
			require.NotNil(t, antigravityWindow(out, 0).Prediction.Current)
			doc, err := cache.Get(ctx, account.ID, "antigravity:gemini-argon-weekly")
			require.NoError(t, err)
			require.NotNil(t, doc.Current)
			require.Equal(t, nextAt, doc.Current.Latest.Time)
		})
	}
	svc, _, ledger, account, at := antigravityTestFixture()
	usage := antigravityTestUsage(at, at.Add(time.Hour), 100, "gemini-argon-weekly")
	ledger.err = errors.New("database unavailable")
	out := svc.antigravityUsageWithPrediction(ctx, account, usage, at, true)
	require.Equal(t, 100.0, antigravityWindow(out, 0).Utilization)
	require.Nil(t, antigravityWindow(out, 0).WindowStats)
	require.Nil(t, antigravityWindow(out, 0).Prediction.Current)
	out = svc.antigravityUsageWithPrediction(ctx, account, usage, at.Add(time.Hour+time.Second), false)
	require.Len(t, antigravityWindow(out, 0).Prediction.RecentResets, 1)
	require.True(t, antigravityWindow(out, 0).Prediction.RecentResets[0].StatsUnavailable)
	ledger.err = nil
	out = svc.antigravityUsageWithPrediction(ctx, account, usage, at.Add(time.Hour+2*time.Second), false)
	require.False(t, antigravityWindow(out, 0).Prediction.RecentResets[0].StatsUnavailable)
	require.Equal(t, "actual", antigravityWindow(out, 0).Prediction.RecentResets[0].Snapshot.Kind)
}

func TestAntigravityFiveHourWindowStatsAndWeeklyIsolation(t *testing.T) {
	svc, cache, ledger, account, at := antigravityTestFixture()
	reset := at.Add(time.Hour)
	start := reset.Add(-5 * time.Hour)
	weeklyStart := reset.Add(-7 * 24 * time.Hour)
	ids := []string{"gemini-5h", "gemini-argon-5h", "3p-5h"}
	usage := antigravityTestUsage(at, reset, 100, ids...)
	for i, model := range []string{"gemini-pro", " Gemini-4-Argon-high ", "claude-sonnet"} {
		n := int64(i + 1)
		for _, entry := range []struct {
			at       time.Time
			requests int64
		}{{weeklyStart, 10 * n}, {start, n}, {at.Add(-time.Nanosecond), 2 * n}} {
			ledger.entries = append(ledger.entries, antigravityLedgerEntry{at: entry.at, upstream: model, requested: "other-request", billed: "other-billing", stats: usagestats.AccountStats{Requests: entry.requests, Tokens: entry.requests * 10, Cost: float64(entry.requests) * 2, StandardCost: float64(entry.requests), UserCost: float64(entry.requests) / 2}})
		}
	}
	ledger.entries = append(ledger.entries,
		antigravityLedgerEntry{at: weeklyStart.Add(-time.Nanosecond), upstream: "unknown"},
		antigravityLedgerEntry{at: at, upstream: "unknown"},
	)
	for _, observe := range []bool{true, false} {
		ledger.calls = nil
		out := svc.antigravityUsageWithPrediction(context.Background(), account, usage, at.Add(time.Second), observe)
		for i, family := range []AntigravityUsageFamily{AntigravityUsageGemini, AntigravityUsageArgon, AntigravityUsageThirdParty} {
			n := int64(3 * (i + 1))
			window := antigravityWindow(out, i)
			require.Equal(t, &WindowStats{Requests: n, Tokens: n * 10, Cost: float64(n) * 2, StandardCost: float64(n), UserCost: float64(n) / 2}, window.WindowStats)
			require.Nil(t, window.Prediction)
			require.Nil(t, antigravityWindow(usage, i).WindowStats)
			require.Equal(t, antigravityLedgerCall{account.ID, start, at, family, true}, ledger.calls[i])
		}
		require.Len(t, ledger.calls, 3)
		require.Empty(t, cache.docs)
		require.Zero(t, cache.sets, "5h never writes prediction state")
	}
	weekly := antigravityTestUsage(at, reset, 100, "gemini-weekly", "gemini-argon-weekly", "3p-weekly")
	usage.AntigravityQuotaGroups = append(usage.AntigravityQuotaGroups, weekly.AntigravityQuotaGroups...)
	out := svc.antigravityUsageWithPrediction(context.Background(), account, usage, at, true)
	for i := range ids {
		require.EqualValues(t, 3*(i+1), antigravityWindow(out, i).WindowStats.Requests)
		window := antigravityWindow(out, i+3)
		require.EqualValues(t, 13*(i+1), window.WindowStats.Requests)
		require.Equal(t, weeklyStart, window.Prediction.Current.SampleStart)
		require.Equal(t, at, window.Prediction.Current.SampleEnd)
		require.Equal(t, window.WindowStats.Requests, window.Prediction.Current.Requests)
	}
	require.Len(t, cache.docs, 3, "only weekly buckets have prediction documents")
	require.Zero(t, ledger.accountCalls)
	svc.quotaPredictionService = nil
	out = svc.antigravityUsageWithPrediction(context.Background(), account, usage, at, true)
	require.EqualValues(t, 3, antigravityWindow(out, 0).WindowStats.Requests, "5h only requires the usage repository")
}

func TestAntigravityFiveHourZeroAndUnknown(t *testing.T) {
	for _, tc := range []struct {
		name, model             string
		err                     error
		missingReader           bool
		geminiKnown, thirdKnown bool
	}{
		{name: "successful zero", geminiKnown: true, thirdKnown: true},
		{name: "unknown upstream", model: "future-model"},
		{name: "empty upstream", model: " "},
		{name: "unassigned argon", model: "gemini-4-argon-future", thirdKnown: true},
		{name: "repository failure", err: errors.New("database unavailable")},
		{name: "repository missing", missingReader: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, cache, ledger, account, at := antigravityTestFixture()
			usage := antigravityTestUsage(at, at.Add(time.Hour), 0, "gemini-5h", "3p-5h")
			if tc.name != "successful zero" {
				ledger.entries = []antigravityLedgerEntry{{at: at.Add(-time.Second), upstream: tc.model, requested: "gemini-pro", billed: "claude-sonnet", stats: usagestats.AccountStats{Requests: 2}}}
			}
			ledger.err = tc.err
			if tc.missingReader {
				svc.usageLogRepo = nil
			}
			out := svc.antigravityUsageWithPrediction(context.Background(), account, usage, at.Add(6*time.Minute), true)
			for i, known := range []bool{tc.geminiKnown, tc.thirdKnown} {
				window := antigravityWindow(out, i)
				if known {
					require.Equal(t, &WindowStats{}, window.WindowStats)
				} else {
					require.Nil(t, window.WindowStats)
				}
				require.Nil(t, window.Prediction)
			}
			require.Empty(t, cache.docs)
			require.Empty(t, out.Error)
		})
	}
}

func TestAntigravityFiveHourInvalidSamplesAndBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name      string
		mutate    func(*AntigravityQuotaWindow)
		nowOffset time.Duration
		available bool
	}{
		{name: "reset missing", mutate: func(w *AntigravityQuotaWindow) { w.ResetsAt = nil }},
		{name: "reset zero", mutate: func(w *AntigravityQuotaWindow) { w.ResetsAt = &time.Time{} }},
		{name: "sample missing", mutate: func(w *AntigravityQuotaWindow) { w.UtilizationSampledAt = nil }},
		{name: "sample zero", mutate: func(w *AntigravityQuotaWindow) { w.UtilizationSampledAt = &time.Time{} }},
		{name: "minutes missing", mutate: func(w *AntigravityQuotaWindow) { w.WindowMinutes = nil }},
		{name: "weekly minutes", mutate: func(w *AntigravityQuotaWindow) { n := antigravityWeeklyMinutes; w.WindowMinutes = &n }},
		{name: "zero minutes", mutate: func(w *AntigravityQuotaWindow) { n := 0; w.WindowMinutes = &n }},
		{name: "negative minutes", mutate: func(w *AntigravityQuotaWindow) { n := -300; w.WindowMinutes = &n }},
		{name: "missing bucket", mutate: func(w *AntigravityQuotaWindow) { w.BucketID = "" }},
		{name: "invalid provider ratio", mutate: func(w *AntigravityQuotaWindow) { w.sampleInvalid = true }},
		{name: "negative utilization", mutate: func(w *AntigravityQuotaWindow) { w.Utilization = -1 }},
		{name: "excess utilization", mutate: func(w *AntigravityQuotaWindow) { w.Utilization = 100.01 }},
		{name: "nan utilization", mutate: func(w *AntigravityQuotaWindow) { w.Utilization = math.NaN() }},
		{name: "infinite utilization", mutate: func(w *AntigravityQuotaWindow) { w.Utilization = math.Inf(1) }},
		{name: "future sample", nowOffset: -time.Nanosecond},
		{name: "older than five minutes", nowOffset: 5*time.Minute + time.Nanosecond, available: true},
		{name: "five minute sample", nowOffset: 5 * time.Minute, available: true},
		{name: "same window near reset", nowOffset: time.Hour - time.Nanosecond, available: true},
		{name: "sample before start", mutate: func(w *AntigravityQuotaWindow) {
			at := w.UtilizationSampledAt.Add(5*time.Hour + time.Nanosecond)
			w.ResetsAt = &at
		}},
		{name: "empty sampled interval", mutate: func(w *AntigravityQuotaWindow) { at := w.UtilizationSampledAt.Add(5 * time.Hour); w.ResetsAt = &at }},
		{name: "sample at reset", mutate: func(w *AntigravityQuotaWindow) { w.ResetsAt = w.UtilizationSampledAt }},
		{name: "sample after reset", mutate: func(w *AntigravityQuotaWindow) { at := w.UtilizationSampledAt.Add(-time.Nanosecond); w.ResetsAt = &at }},
		{name: "reset reached", mutate: func(w *AntigravityQuotaWindow) { at := w.UtilizationSampledAt.Add(time.Minute); w.ResetsAt = &at }, nowOffset: time.Minute},
		{name: "reset passed", mutate: func(w *AntigravityQuotaWindow) { at := w.UtilizationSampledAt.Add(time.Minute); w.ResetsAt = &at }, nowOffset: time.Minute + time.Nanosecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, cache, ledger, account, at := antigravityTestFixture()
			usage := antigravityTestUsage(at, at.Add(time.Hour), 50, "gemini-5h")
			window := antigravityWindow(usage, 0)
			window.WindowStats = &WindowStats{Requests: 999}
			window.Prediction = &UsagePrediction{Current: &QuotaPredictionSnapshot{Requests: 999}, RecentResets: []QuotaPredictionReset{{}}}
			if tc.mutate != nil {
				tc.mutate(window)
			}
			out := svc.antigravityUsageWithPrediction(context.Background(), account, usage, at.Add(tc.nowOffset), true)
			if tc.available {
				require.Equal(t, &WindowStats{}, antigravityWindow(out, 0).WindowStats)
				require.Len(t, ledger.calls, 1)
			} else {
				require.Nil(t, antigravityWindow(out, 0).WindowStats)
				require.Empty(t, ledger.calls)
			}
			require.Nil(t, antigravityWindow(out, 0).Prediction)
			require.EqualValues(t, 999, window.WindowStats.Requests, "clearing stale enrichment never mutates cached data")
			require.Empty(t, cache.docs)
		})
	}
}

func TestAntigravityFiveHourCompleteSummaryIdentities(t *testing.T) {
	for _, period := range []string{"5h", "weekly"} {
		for _, tc := range []struct{ name, extra string }{
			{"same family", `{"bucketId":"gemini-argon-v2-PERIOD","window":"PERIOD","remainingFraction":0.5}`},
			{"same family null ratio", `{"bucketId":"gemini-argon-v2-PERIOD","window":"PERIOD","remainingFraction":null}`},
			{"same family absent ratio", `{"bucketId":"gemini-argon-v2-PERIOD","window":"PERIOD"}`},
			{"unknown", `{"bucketId":"future-PERIOD","window":"PERIOD","remainingFraction":0.5}`},
			{"unknown null ratio", `{"bucketId":"future-PERIOD","window":"PERIOD","remainingFraction":null}`},
			{"empty identity", `{"bucketId":"","window":"PERIOD","remainingFraction":0.5}`},
			{"empty identity absent ratio", `{"window":"PERIOD"}`},
			{"inexact suffix", `{"bucketId":"gemini-argon-PERIOD-extra","window":"PERIOD","remainingFraction":0.5}`},
			{"mismatched suffix", `{"bucketId":"gemini-argon-other","window":"PERIOD","remainingFraction":0.5}`},
			{"cross-period suffix", `{"bucketId":"gemini-argon-OTHER","window":"PERIOD","remainingFraction":0.5}`},
		} {
			t.Run(period+"/"+tc.name, func(t *testing.T) {
				svc, _, ledger, account, at := antigravityTestFixture()
				var summary antigravity.QuotaSummaryResponse
				other := "5h"
				if period == "5h" {
					other = "weekly"
				}
				extra := strings.NewReplacer("PERIOD", period, "OTHER", other).Replace(tc.extra)
				body := fmt.Sprintf(`{"groups":[{"buckets":[{"bucketId":"gemini-argon-5h","window":"5h","remainingFraction":0.5,"resetTime":%q},{"bucketId":"gemini-argon-weekly","window":"weekly","remainingFraction":0.5,"resetTime":%q},%s]}]}`, at.Add(time.Hour).Format(time.RFC3339Nano), at.Add(time.Hour).Format(time.RFC3339Nano), extra)
				require.NoError(t, json.Unmarshal([]byte(body), &summary))
				config := antigravityAttributionConfigurationFromSummary(&summary)
				usage := &UsageInfo{AntigravityQuotaGroups: buildAntigravityQuotaGroups(&summary), antigravityAttributionConfig: &config}
				for _, window := range usage.AntigravityQuotaGroups[0].Windows {
					window.UtilizationSampledAt = &at
				}
				ledger.entries = []antigravityLedgerEntry{{at: at.Add(-time.Second), upstream: "gemini-4-argon-high", stats: usagestats.AccountStats{Requests: 2}}}
				out := svc.antigravityUsageWithPrediction(context.Background(), account, usage, at, true)
				for _, window := range out.AntigravityQuotaGroups[0].Windows {
					if window.BucketID != "gemini-argon-"+window.Window {
						continue
					}
					if window.Window == period {
						require.Nil(t, window.WindowStats)
						if window.Prediction != nil {
							require.Nil(t, window.Prediction.Current)
						}
					} else {
						require.NotNil(t, window.WindowStats)
						require.EqualValues(t, 2, window.WindowStats.Requests)
					}
				}
				for _, call := range ledger.calls {
					duration := 5 * time.Hour
					if period == "5h" {
						duration = 7 * 24 * time.Hour
					}
					require.Equal(t, at.Add(time.Hour).Add(-duration), call.start, "only the unambiguous period may query")
				}
			})
		}
	}
}

func TestAntigravityFiveHourArgonAttributionIndependent(t *testing.T) {
	for _, fiveHourArgon := range []bool{false, true} {
		for _, weeklyArgon := range []bool{false, true} {
			t.Run(fmt.Sprintf("5h=%v/weekly=%v", fiveHourArgon, weeklyArgon), func(t *testing.T) {
				svc, _, ledger, account, at := antigravityTestFixture()
				ids := []string{"gemini-5h", "3p-5h", "gemini-weekly", "3p-weekly"}
				if fiveHourArgon {
					ids = append(ids, "gemini-argon-5h")
				}
				if weeklyArgon {
					ids = append(ids, "gemini-argon-weekly")
				}
				usage := antigravityTestUsage(at, at.Add(time.Hour), 100, ids...)
				ledger.entries = []antigravityLedgerEntry{{at: at.Add(-time.Second), upstream: "gemini-4-argon-future", stats: usagestats.AccountStats{Requests: 2}}}
				out := svc.antigravityUsageWithPrediction(context.Background(), account, usage, at, true)
				for i, available := range []bool{fiveHourArgon, true, weeklyArgon, true} {
					if available {
						require.Equal(t, &WindowStats{}, antigravityWindow(out, i).WindowStats)
					} else {
						require.Nil(t, antigravityWindow(out, i).WindowStats)
					}
				}
				for _, call := range ledger.calls {
					expected := weeklyArgon
					if call.start.Equal(at.Add(-4 * time.Hour)) {
						expected = fiveHourArgon
					}
					require.Equal(t, expected, call.independentArgon)
				}
			})
		}
	}
}

func TestAntigravityUsageActiveCachedAndBatch(t *testing.T) {
	svc, cache, ledger, account, _ := antigravityTestFixture()
	account.Status = StatusError
	svc.accountRepo = &stubOpenAIAccountRepo{accounts: []Account{*account}}
	now := time.Now().UTC()
	ledger.entries = []antigravityLedgerEntry{{at: now.Add(-time.Minute), upstream: "gemini-4-argon-high", stats: usagestats.AccountStats{Requests: 2}}}
	var summaryCalls int
	reset := now.Add(24 * time.Hour).Format(time.RFC3339)
	fiveHourReset := now.Add(time.Hour).Format(time.RFC3339)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1internal:fetchAvailableModels":
			_, _ = fmt.Fprint(w, `{"models":{}}`)
		case "/v1internal:loadCodeAssist":
			_, _ = fmt.Fprint(w, `{}`)
		case "/v1internal:retrieveUserQuotaSummary":
			summaryCalls++
			extra := ""
			if summaryCalls > 1 {
				extra = `,{"bucketId":"gemini-argon-v2-weekly","window":"weekly","remainingFraction":null},{"bucketId":"gemini-argon-v2-5h","window":"5h"}`
			}
			_, _ = fmt.Fprintf(w, `{"groups":[{"displayName":"Argon","buckets":[{"bucketId":"gemini-argon-weekly","window":"weekly","remainingFraction":0.7,"resetTime":%q},{"bucketId":"gemini-argon-5h","window":"5h","remainingFraction":0.7,"resetTime":%q}%s]}]}`, reset, fiveHourReset, extra)
		default:
			t.Errorf("unexpected URL: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	original := antigravity.BaseURLs
	antigravity.BaseURLs = []string{server.URL}
	t.Cleanup(func() { antigravity.BaseURLs = original })
	usage, err := svc.getAntigravityUsage(context.Background(), account, false)
	require.NoError(t, err)
	require.Equal(t, 1, summaryCalls)
	first := antigravityWindow(usage, 0)
	require.NotNil(t, first.UtilizationSampledAt)
	require.Nil(t, first.Prediction)
	require.NotNil(t, usage.AntigravityQuotaGroups[0].Windows[1].Prediction)
	for _, window := range usage.AntigravityQuotaGroups[0].Windows {
		require.EqualValues(t, 2, window.WindowStats.Requests)
	}
	sets := cache.sets
	cached, err := svc.getAntigravityUsage(context.Background(), account, false)
	require.NoError(t, err)
	require.Equal(t, *first.UtilizationSampledAt, *antigravityWindow(cached, 0).UtilizationSampledAt)
	require.NotSame(t, first, antigravityWindow(cached, 0))
	passive, err := svc.getCachedUsageForAccount(context.Background(), account)
	require.NoError(t, err)
	require.EqualValues(t, 2, antigravityWindow(passive, 0).WindowStats.Requests)
	result, failures, err := svc.GetUsageBatch(context.Background(), []int64{account.ID, account.ID}, false)
	require.NoError(t, err)
	require.Empty(t, failures)
	require.Equal(t, *first.UtilizationSampledAt, *antigravityWindow(result[account.ID], 0).UtilizationSampledAt)
	require.EqualValues(t, 2, antigravityWindow(result[account.ID], 0).WindowStats.Requests)
	require.Nil(t, antigravityWindow(result[account.ID], 0).Prediction)
	require.Equal(t, sets, cache.sets)
	require.Equal(t, 1, summaryCalls)
	cachedValue, _ := svc.cache.antigravityCache.Load(account.ID)
	raw := cachedValue.(*antigravityUsageCache).usageInfo
	for _, window := range raw.AntigravityQuotaGroups[0].Windows {
		require.Nil(t, window.Prediction, "raw shared cache remains immutable")
		require.Nil(t, window.WindowStats)
	}
	antigravityWindow(cached, 0).Utilization = 99
	*antigravityWindow(cached, 0).WindowMinutes = 1
	antigravityWindow(cached, 0).WindowStats.Requests = 999
	require.InDelta(t, 30, antigravityWindow(raw, 0).Utilization, 0.0001)
	require.Equal(t, 300, *antigravityWindow(raw, 0).WindowMinutes)
	require.EqualValues(t, 2, antigravityWindow(passive, 0).WindowStats.Requests)
	older := cloneAntigravityUsage(raw)
	olderAt := now.Add(-5*time.Minute - time.Second)
	for _, window := range older.AntigravityQuotaGroups[0].Windows {
		window.UtilizationSampledAt = &olderAt
	}
	svc.cache.antigravityCache.Store(account.ID, &antigravityUsageCache{usageInfo: older, timestamp: time.Now()})
	passive, err = svc.getCachedUsageForAccount(context.Background(), account)
	require.NoError(t, err)
	for _, window := range passive.AntigravityQuotaGroups[0].Windows {
		require.NotNil(t, window.WindowStats)
		require.Zero(t, window.WindowStats.Requests, "statistics stop at the retained sample time")
		require.Equal(t, olderAt, *window.UtilizationSampledAt)
		if window.Prediction != nil {
			require.Nil(t, window.Prediction.Current, "a newer estimate cannot be paired with an older sample")
		}
	}
	svc.cache.antigravityCache.Store(account.ID, &antigravityUsageCache{usageInfo: raw, timestamp: time.Now().Add(-apiCacheTTL - time.Second)})
	expired, err := svc.getCachedUsageForAccount(context.Background(), account)
	require.NoError(t, err)
	require.Empty(t, expired.AntigravityQuotaGroups, "expired cache-only reads do not manufacture a provider observation")
	require.Equal(t, 1, summaryCalls)
	refreshed, err := svc.getAntigravityUsage(context.Background(), account, false)
	require.NoError(t, err)
	require.Equal(t, 2, summaryCalls)
	require.True(t, antigravityWindow(refreshed, 0).UtilizationSampledAt.After(*first.UtilizationSampledAt))
	require.Len(t, refreshed.AntigravityQuotaGroups[0].Windows, 2, "missing ratios are not displayed")
	for _, period := range []string{"5h", "weekly"} {
		require.Equal(t, 2, antigravityAttributionConfiguration(refreshed)[period].familyCounts[AntigravityUsageArgon], "all raw bucket identities remain available for attribution")
	}
	cached, err = svc.getAntigravityUsage(context.Background(), account, false)
	require.NoError(t, err)
	for _, window := range cached.AntigravityQuotaGroups[0].Windows {
		require.Nil(t, window.WindowStats)
	}
}
