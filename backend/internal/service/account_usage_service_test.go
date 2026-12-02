package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	httppool "github.com/Wei-Shaw/sub2api/internal/pkg/httpclient"
	"github.com/Wei-Shaw/sub2api/internal/pkg/kiro"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
)

type usagePredictionLogRepoStub struct {
	usageBatchLogRepoStub
	mu           sync.Mutex
	history      *usagestats.AccountStats
	historyErr   error
	historyCalls int
	accountID    int64
	start        time.Time
	end          time.Time
	windowStarts []time.Time
}

func (r *usagePredictionLogRepoStub) GetAccountUsagePredictionInterval(_ context.Context, accountID int64, start, end time.Time) (*usagestats.AccountStats, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.historyCalls++
	r.accountID, r.start, r.end = accountID, start, end
	return r.history, r.historyErr
}

func (r *usagePredictionLogRepoStub) GetAccountWindowStats(_ context.Context, _ int64, start time.Time) (*usagestats.AccountStats, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.windowStarts = append(r.windowStarts, start)
	return &usagestats.AccountStats{Requests: 408, Tokens: 38800000, Cost: 55.03, StandardCost: 50, UserCost: 5.35}, nil
}

func usagePredictionTestAccount(now time.Time) Account {
	return Account{
		ID: 8701, Platform: PlatformOpenAI, Type: AccountTypeOAuth,
		Status: StatusActive, Schedulable: true, CreatedAt: now.Add(-30 * 24 * time.Hour),
		Extra: map[string]any{
			"codex_5h_used_percent":   10.0,
			"codex_5h_reset_at":       now.Add(time.Hour).Format(time.RFC3339),
			"codex_7d_used_percent":   3.0,
			"codex_7d_window_minutes": 10080,
			"codex_7d_reset_at":       now.Add(24 * time.Hour).Format(time.RFC3339),
			"codex_usage_updated_at":  now.Format(time.RFC3339),
		},
	}
}

func usablePredictionTestHistory() *usagestats.AccountStats {
	return &usagestats.AccountStats{Requests: 70, Tokens: 7000, Cost: 70, StandardCost: 35, UserCost: 7}
}

// observeStableAccountUsage supplies real sample timestamps while keeping the reset fixed.
func observeStableAccountUsage(svc *AccountUsageService, account *Account, usage *UsageInfo, now time.Time) {
	offsets := []time.Duration{0}
	if minutes := codexWindowMinutes(account.Extra, "7d"); minutes != nil && *minutes == 10080 {
		offsets = []time.Duration{-20 * time.Minute, -10 * time.Minute, 0}
	}
	for _, offset := range offsets {
		at := now.Add(offset)
		account.Extra["codex_usage_updated_at"] = at.Format(time.RFC3339)
		markOpenAIQuotaPredictionSample(account.Extra)
		svc.addOpenAIUsagePrediction(context.Background(), account, usage, at)
	}
}

func TestAccountUsageService_PredictionActualWindow(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	for _, minutes := range []int{10080, 43200, 1500, 1} {
		t.Run(fmt.Sprint(minutes), func(t *testing.T) {
			duration := time.Duration(minutes) * time.Minute
			account := usagePredictionTestAccount(now)
			account.CreatedAt = now.Add(-2 * duration)
			account.Extra["codex_7d_window_minutes"] = minutes
			account.Extra["codex_5h_window_minutes"] = 120
			account.Extra["codex_7d_reset_at"] = now.Add(duration / 2).Format(time.RFC3339)
			markOpenAIQuotaPredictionSample(account.Extra)
			repo := &usagePredictionLogRepoStub{history: usablePredictionTestHistory()}
			usage := &UsageInfo{SevenDay: buildCodexUsageProgressFromExtra(account.Extra, "7d", now)}
			svc := &AccountUsageService{usageLogRepo: repo, quotaPredictionService: NewQuotaPredictionService(&predictionMemoryCache{}, repo)}
			observeStableAccountUsage(svc, &account, usage, now)
			require.Equal(t, minutes, *usage.SevenDay.WindowMinutes)
			require.Equal(t, "estimate", usage.SevenDay.Prediction.Current.Kind)
			require.True(t, repo.start.Equal(now.Add(-duration/2)))
			require.True(t, repo.end.Equal(now))
			require.True(t, codexWindowStatsStart(usage.SevenDay, usagePredictionWindow, now).Equal(now.Add(-duration/2)))
			short := buildCodexUsageProgressFromExtra(account.Extra, "5h", now)
			require.True(t, codexWindowStatsStart(short, 5*time.Hour, now).Equal(short.ResetsAt.Add(-2*time.Hour)))
			for _, requests := range []int64{0, 1} {
				t.Run(fmt.Sprint("history_requests=", requests), func(t *testing.T) {
					history := usablePredictionTestHistory()
					history.Requests = requests
					reader := &usagePredictionLogRepoStub{history: history}
					collector := &AccountUsageService{usageLogRepo: reader, quotaPredictionService: NewQuotaPredictionService(&predictionMemoryCache{}, reader)}
					observeStableAccountUsage(collector, &account, usage, now)
					if requests == 0 {
						require.Nil(t, usage.SevenDay.Prediction)
					} else {
						require.NotNil(t, usage.SevenDay.Prediction.Current)
					}
				})
			}
			// Relative reset trust uses the same actual duration and exact end boundary.
			delete(account.Extra, "codex_7d_reset_at")
			account.Extra["codex_7d_reset_after_seconds"] = int64(duration / time.Second)
			progress := buildCodexUsageProgressFromExtra(account.Extra, "7d", now)
			_, valid := trustedOpenAIUsagePredictionEnd(account.Extra, progress, now)
			require.True(t, valid)
			_, valid = trustedOpenAIUsagePredictionEnd(account.Extra, progress, *progress.ResetsAt)
			require.False(t, valid)
			account.Extra["codex_7d_reset_after_seconds"] = int64(duration/time.Second) + 1
			progress = buildCodexUsageProgressFromExtra(account.Extra, "7d", now)
			_, valid = trustedOpenAIUsagePredictionEnd(account.Extra, progress, now)
			require.False(t, valid)
		})
	}
}

func TestAccountUsageService_PredictionWithoutCache(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	t.Run("immediate estimate", func(t *testing.T) {
		account := usagePredictionTestAccount(now)
		markOpenAIQuotaPredictionSample(account.Extra)
		repo := &usagePredictionLogRepoStub{history: usablePredictionTestHistory()}
		usage := &UsageInfo{SevenDay: buildCodexUsageProgressFromExtra(account.Extra, "7d", now)}
		svc := &AccountUsageService{usageLogRepo: repo}
		svc.addOpenAIUsagePrediction(context.Background(), &account, usage, now)
		require.NotNil(t, usage.SevenDay.Prediction)
		require.NotNil(t, usage.SevenDay.Prediction.Current)
		require.Equal(t, "estimate", usage.SevenDay.Prediction.Current.Kind)
		require.Equal(t, 3.0, usage.SevenDay.Prediction.Current.UsedPercent)
		require.Equal(t, 10080, usage.SevenDay.Prediction.Current.WindowMinutes)
		require.Equal(t, int64(2333), usage.SevenDay.Prediction.Current.Requests)
		require.True(t, usage.SevenDay.Prediction.CurrentStart.Equal(now.Add(-6*24*time.Hour)))
		require.True(t, usage.SevenDay.Prediction.CurrentEnd.Equal(now.Add(24*time.Hour)))
		require.True(t, usage.SevenDay.Prediction.Current.SampleStart.Equal(now.Add(-6*24*time.Hour)))
		require.True(t, usage.SevenDay.Prediction.Current.SampleEnd.Equal(now))
		require.Equal(t, 1, repo.historyCalls)
	})
	t.Run("low usage needs cached samples", func(t *testing.T) {
		account := usagePredictionTestAccount(now)
		account.Extra["codex_7d_used_percent"] = 0.5
		repo := &usagePredictionLogRepoStub{history: usablePredictionTestHistory()}
		usage := &UsageInfo{SevenDay: buildCodexUsageProgressFromExtra(account.Extra, "7d", now)}
		svc := &AccountUsageService{usageLogRepo: repo}
		observeStableAccountUsage(svc, &account, usage, now)
		require.Nil(t, usage.SevenDay.Prediction)
		require.Zero(t, repo.historyCalls)
		// An advisory cache lets subsequent real observations establish the window.
		svc.quotaPredictionService = NewQuotaPredictionService(&predictionMemoryCache{}, repo)
		for i := 1; i <= 3; i++ {
			at := now.Add(time.Duration(i) * 10 * time.Minute)
			account.Extra["codex_usage_updated_at"] = at.Format(time.RFC3339)
			markOpenAIQuotaPredictionSample(account.Extra)
			svc.addOpenAIUsagePrediction(context.Background(), &account, usage, at)
			if i < 3 {
				require.Nil(t, usage.SevenDay.Prediction)
				require.Zero(t, repo.historyCalls)
			}
		}
		require.NotNil(t, usage.SevenDay.Prediction)
		require.NotNil(t, usage.SevenDay.Prediction.Current)
		require.Equal(t, "estimate", usage.SevenDay.Prediction.Current.Kind)
		require.Equal(t, 0.5, usage.SevenDay.Prediction.Current.UsedPercent)
		require.Equal(t, 10080, usage.SevenDay.Prediction.Current.WindowMinutes)
		require.Equal(t, int64(14000), usage.SevenDay.Prediction.Current.Requests)
		require.True(t, usage.SevenDay.Prediction.CurrentStart.Equal(now.Add(-6*24*time.Hour)))
		require.True(t, usage.SevenDay.Prediction.CurrentEnd.Equal(now.Add(24*time.Hour)))
		require.True(t, usage.SevenDay.Prediction.Current.SampleStart.Equal(now.Add(-6*24*time.Hour)))
		require.True(t, usage.SevenDay.Prediction.Current.SampleEnd.Equal(now.Add(30*time.Minute)))
		require.Equal(t, 1, repo.historyCalls)
	})
}

func TestAccountUsageService_PredictionAbnormalAccountKeepsCachedWindow(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	account := usagePredictionTestAccount(now)
	account.Status = StatusError
	account.ErrorMessage = "token refresh failed"
	account.Extra["codex_7d_window_minutes"] = 43200
	repo := &usagePredictionLogRepoStub{history: usablePredictionTestHistory()}
	svc := &AccountUsageService{usageLogRepo: repo, cache: NewUsageCache()}
	usage, err := svc.GetUsageForAccount(context.Background(), &account, true)
	require.NoError(t, err)
	require.Equal(t, 43200, *usage.SevenDay.WindowMinutes)
	require.Nil(t, usage.SevenDay.Prediction)
	require.NotNil(t, usage.SevenDay.WindowStats)
	require.Zero(t, repo.historyCalls)
	require.Len(t, repo.windowStarts, 2)
	require.Equal(t, StatusError, account.Status)
	require.Equal(t, "token refresh failed", account.ErrorMessage)
}

func TestAccountUsageService_CodexWindowMinutesContract(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	for _, raw := range []any{nil, 0, -1, 0.5, "bad", "", true, math.NaN(), math.Inf(1), int64(math.MaxInt64), uint64(math.MaxUint64), int64(math.MaxInt64/time.Minute) + 1} {
		t.Run(fmt.Sprint(raw), func(t *testing.T) {
			account := usagePredictionTestAccount(now)
			account.Extra["codex_7d_window_minutes"] = raw
			repo := &usagePredictionLogRepoStub{history: usablePredictionTestHistory()}
			usage, err := (&AccountUsageService{usageLogRepo: repo}).getOpenAIUsage(context.Background(), &account, false)
			require.NoError(t, err)
			require.NotNil(t, usage.SevenDay.WindowMinutes)
			require.Zero(t, *usage.SevenDay.WindowMinutes)
			require.Nil(t, usage.SevenDay.Prediction)
			require.Nil(t, usage.SevenDay.WindowStats)
			require.Zero(t, repo.historyCalls)
			require.Len(t, repo.windowStarts, 1)
			data, err := json.Marshal(usage.SevenDay)
			require.NoError(t, err)
			require.Contains(t, string(data), `"window_minutes":0`)
		})
	}
	for _, raw := range []any{43200, float64(43200), json.Number("43200"), "43200", int64(math.MaxInt64 / time.Minute)} {
		minutes := codexWindowMinutes(map[string]any{"codex_7d_window_minutes": raw}, "7d")
		require.NotNil(t, minutes)
		duration, valid := codexWindowDuration(&UsageProgress{WindowMinutes: minutes}, usagePredictionWindow)
		require.True(t, valid)
		require.Positive(t, duration)
	}
	account := usagePredictionTestAccount(now)
	delete(account.Extra, "codex_7d_window_minutes")
	for window, fallback := range map[string]time.Duration{"5h": 5 * time.Hour, "7d": usagePredictionWindow} {
		progress := buildCodexUsageProgressFromExtra(account.Extra, window, now)
		require.Nil(t, progress.WindowMinutes)
		duration, valid := codexWindowDuration(progress, fallback)
		require.True(t, valid)
		require.Equal(t, fallback, duration)
		data, err := json.Marshal(progress)
		require.NoError(t, err)
		require.NotContains(t, string(data), "window_minutes")
	}
	delete(account.Extra, "codex_7d_reset_at")
	account.Extra["codex_7d_reset_after_seconds"] = int64(math.MaxInt64)
	require.Nil(t, buildCodexUsageProgressFromExtra(account.Extra, "7d", now).ResetsAt)
}

func TestAccountUsageService_PredictionTrustedCycle(t *testing.T) {
	now := time.Date(2026, 8, 12, 13, 17, 0, 0, time.FixedZone("UTC+0530", 19800))
	for _, tc := range []struct {
		name   string
		change func(map[string]any)
		valid  bool
	}{
		{"absolute", func(map[string]any) {}, true},
		{"absolute without sample", func(e map[string]any) { delete(e, "codex_usage_updated_at") }, true},
		{"anchored relative", func(e map[string]any) { delete(e, "codex_7d_reset_at"); e["codex_7d_reset_after_seconds"] = 86400 }, true},
		{"unanchored relative", func(e map[string]any) {
			delete(e, "codex_7d_reset_at")
			delete(e, "codex_usage_updated_at")
			e["codex_7d_reset_after_seconds"] = 86400
		}, false},
		{"invalid relative sample", func(e map[string]any) {
			delete(e, "codex_7d_reset_at")
			e["codex_usage_updated_at"] = "invalid"
			e["codex_7d_reset_after_seconds"] = 86400
		}, false},
		{"missing reset", func(e map[string]any) { delete(e, "codex_7d_reset_at") }, false},
		{"missing utilization", func(e map[string]any) { delete(e, "codex_7d_used_percent") }, false},
		{"expired", func(e map[string]any) { e["codex_7d_reset_at"] = now.Add(-time.Second).Format(time.RFC3339) }, false},
		{"at end", func(e map[string]any) { e["codex_7d_reset_at"] = now.Format(time.RFC3339) }, false},
		{"at start", func(e map[string]any) { e["codex_7d_reset_at"] = now.Add(usagePredictionWindow).Format(time.RFC3339) }, true},
		{"before start", func(e map[string]any) {
			e["codex_7d_reset_at"] = now.Add(usagePredictionWindow + time.Second).Format(time.RFC3339)
		}, false},
		{"old cycle sample", func(e map[string]any) {
			e["codex_usage_updated_at"] = now.Add(-usagePredictionWindow).Format(time.RFC3339)
		}, false},
		{"future sample", func(e map[string]any) { e["codex_usage_updated_at"] = now.Add(time.Second).Format(time.RFC3339) }, false},
		{"invalid absolute sample", func(e map[string]any) { e["codex_usage_updated_at"] = "invalid" }, false},
		{"invalid reset", func(e map[string]any) { e["codex_7d_reset_at"] = "invalid" }, false},
		{"overlong relative", func(e map[string]any) { delete(e, "codex_7d_reset_at"); e["codex_7d_reset_after_seconds"] = 604801 }, false},
		{"zero utilization", func(e map[string]any) { e["codex_7d_used_percent"] = 0.0 }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := usagePredictionTestAccount(now)
			tc.change(account.Extra)
			progress := buildCodexUsageProgressFromExtra(account.Extra, "7d", now)
			end, valid := trustedOpenAIUsagePredictionEnd(account.Extra, progress, now)
			require.Equal(t, tc.valid, valid)
			if valid {
				require.True(t, end.Equal(*progress.ResetsAt))
			}
			repo := &usagePredictionLogRepoStub{history: usablePredictionTestHistory()}
			usage := &UsageInfo{SevenDay: progress}
			markOpenAIQuotaPredictionSample(account.Extra)
			svc := &AccountUsageService{usageLogRepo: repo, quotaPredictionService: NewQuotaPredictionService(&predictionMemoryCache{}, repo)}
			svc.addOpenAIUsagePrediction(context.Background(), &account, usage, now)
			if !tc.valid || tc.name == "absolute without sample" || tc.name == "zero utilization" {
				if progress == nil {
					require.Nil(t, usage.SevenDay)
				} else {
					require.Nil(t, usage.SevenDay.Prediction)
				}
				require.Zero(t, repo.historyCalls)
				return
			}
			at := now
			if tc.name == "at start" {
				require.Nil(t, usage.SevenDay.Prediction)
				require.Zero(t, repo.historyCalls)
				at = now.Add(10 * time.Minute)
				account.Extra["codex_usage_updated_at"] = at.Format(time.RFC3339)
				markOpenAIQuotaPredictionSample(account.Extra)
				svc.addOpenAIUsagePrediction(context.Background(), &account, usage, at)
			}
			prediction := usage.SevenDay.Prediction
			require.NotNil(t, prediction)
			require.NotNil(t, prediction.Current)
			require.Equal(t, "estimate", prediction.Current.Kind)
			require.Equal(t, 10080, prediction.Current.WindowMinutes)
			require.Equal(t, 3.0, prediction.Current.UsedPercent)
			require.Equal(t, int64(2333), prediction.Current.Requests)
			require.True(t, prediction.CurrentStart.Equal(end.Add(-usagePredictionWindow)))
			require.True(t, prediction.CurrentEnd.Equal(end))
			require.True(t, prediction.Current.SampleStart.Equal(end.Add(-usagePredictionWindow)))
			require.True(t, prediction.Current.SampleEnd.Equal(at))
			require.True(t, repo.start.Equal(prediction.Current.SampleStart))
			require.True(t, repo.end.Equal(prediction.Current.SampleEnd))
			require.Equal(t, 1, repo.historyCalls)
		})
	}
}

func TestAccountUsageService_PredictionRelativeBoundaryDoesNotDrift(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	account := usagePredictionTestAccount(now)
	delete(account.Extra, "codex_7d_reset_at")
	account.Extra["codex_7d_reset_after_seconds"] = 86400
	first := buildCodexUsageProgressFromExtra(account.Extra, "7d", now)
	later := buildCodexUsageProgressFromExtra(account.Extra, "7d", now.Add(time.Hour))
	require.True(t, first.ResetsAt.Equal(*later.ResetsAt))
	_, valid := trustedOpenAIUsagePredictionEnd(account.Extra, later, now.Add(time.Hour))
	require.True(t, valid)
	mismatchedEnd := later.ResetsAt.Add(time.Hour)
	later.ResetsAt = &mismatchedEnd
	_, valid = trustedOpenAIUsagePredictionEnd(account.Extra, later, now.Add(time.Hour))
	require.False(t, valid)
	account.Extra["codex_7d_reset_at"] = first.ResetsAt.Format(time.RFC3339)
	_, valid = trustedOpenAIUsagePredictionEnd(account.Extra, later, now.Add(time.Hour))
	require.False(t, valid)
}

func TestAccountUsageService_PredictionHistoryAvailability(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	for _, tc := range []struct {
		name    string
		change  func(*Account, *usagePredictionLogRepoStub)
		status  string
		queries int
	}{
		{"covered", func(*Account, *usagePredictionLogRepoStub) {}, "usable", 1},
		{"new account", func(a *Account, _ *usagePredictionLogRepoStub) { a.CreatedAt = now }, "insufficient", 0},
		{"unknown creation", func(a *Account, _ *usagePredictionLogRepoStub) { a.CreatedAt = time.Time{} }, "insufficient", 0},
		{"created at history start", func(a *Account, _ *usagePredictionLogRepoStub) {
			a.CreatedAt = now.Add(24*time.Hour - 2*usagePredictionWindow)
		}, "usable", 1},
		{"empty history", func(_ *Account, r *usagePredictionLogRepoStub) { r.history = &usagestats.AccountStats{} }, "insufficient", 1},
		{"nil history", func(_ *Account, r *usagePredictionLogRepoStub) { r.history = nil }, "insufficient", 1},
		{"negative requests", func(_ *Account, r *usagePredictionLogRepoStub) { r.history.Requests = -1 }, "insufficient", 1},
		{"negative tokens", func(_ *Account, r *usagePredictionLogRepoStub) { r.history.Tokens = -1 }, "insufficient", 1},
		{"negative cost", func(_ *Account, r *usagePredictionLogRepoStub) { r.history.Cost = -1 }, "insufficient", 1},
		{"nan cost", func(_ *Account, r *usagePredictionLogRepoStub) { r.history.Cost = math.NaN() }, "insufficient", 1},
		{"infinite standard cost", func(_ *Account, r *usagePredictionLogRepoStub) { r.history.StandardCost = math.Inf(1) }, "insufficient", 1},
		{"infinite user cost", func(_ *Account, r *usagePredictionLogRepoStub) { r.history.UserCost = math.Inf(-1) }, "insufficient", 1},
		{"query error", func(_ *Account, r *usagePredictionLogRepoStub) { r.historyErr = errors.New("history unavailable") }, "unavailable", 1},
		{"other platform", func(a *Account, _ *usagePredictionLogRepoStub) { a.Platform = PlatformAnthropic }, "", 0},
		{"api key", func(a *Account, _ *usagePredictionLogRepoStub) { a.Type = AccountTypeAPIKey }, "", 0},
		{"openai login", func(a *Account, _ *usagePredictionLogRepoStub) { a.Type = openAILoginAccountType }, "usable", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := usagePredictionTestAccount(now)
			repo := &usagePredictionLogRepoStub{history: usablePredictionTestHistory()}
			tc.change(&account, repo)
			markOpenAIQuotaPredictionSample(account.Extra)
			usage := &UsageInfo{SevenDay: buildCodexUsageProgressFromExtra(account.Extra, "7d", now)}
			// A pre-existing result must not survive a boundary or eligibility change.
			usage.SevenDay.Prediction = &UsagePrediction{}
			svc := &AccountUsageService{usageLogRepo: repo, quotaPredictionService: NewQuotaPredictionService(&predictionMemoryCache{}, repo)}
			svc.addOpenAIUsagePrediction(context.Background(), &account, usage, now)
			require.Equal(t, tc.queries, repo.historyCalls)
			data, err := json.Marshal(usage)
			require.NoError(t, err)
			if tc.status == "" {
				require.Nil(t, usage.SevenDay.Prediction)
				require.NotContains(t, string(data), `"prediction"`)
				return
			}
			prediction := usage.SevenDay.Prediction
			if tc.status == "usable" {
				require.NotNil(t, prediction)
				require.NotNil(t, prediction.Current)
				require.True(t, prediction.CurrentEnd.Equal(*usage.SevenDay.ResetsAt))
				require.True(t, prediction.CurrentStart.Equal(usage.SevenDay.ResetsAt.Add(-usagePredictionWindow)))
				require.Equal(t, "estimate", prediction.Current.Kind)
				require.Equal(t, int64(math.Round(float64(repo.history.Requests)/0.03)), prediction.Current.Requests)
				require.Empty(t, prediction.RecentResets)
			} else {
				require.Nil(t, prediction)
			}
		})
	}
}

func TestAccountUsageService_PredictionUnsupportedHistoryAndQueryFailure(t *testing.T) {
	for _, repo := range []UsageLogRepository{
		nil, &usageBatchLogRepoStub{},
		&usagePredictionLogRepoStub{historyErr: errors.New("database unavailable")},
	} {
		now := time.Now().UTC().Truncate(time.Second)
		account := usagePredictionTestAccount(now)
		accounts := &accountUsageCodexProbeRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{account}}}
		svc := &AccountUsageService{accountRepo: accounts, usageLogRepo: repo, cache: NewUsageCache()}
		usage, err := svc.GetUsage(context.Background(), account.ID)
		require.NoError(t, err)
		require.Empty(t, usage.Error)
		require.Nil(t, usage.SevenDay.Prediction)
		if repo != nil {
			require.NotNil(t, usage.SevenDay.WindowStats)
		}
	}
}

func TestAccountUsageService_PredictionInvalidCyclePreservesRollingStats(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	account := usagePredictionTestAccount(now)
	account.Extra["codex_7d_reset_at"] = now.Add(-time.Hour).Format(time.RFC3339)
	repo := &usagePredictionLogRepoStub{history: usablePredictionTestHistory()}
	svc := &AccountUsageService{usageLogRepo: repo}
	before := time.Now().Add(-usagePredictionWindow)
	usage, err := svc.getOpenAIUsage(context.Background(), &account, false)
	require.NoError(t, err)
	require.Nil(t, usage.SevenDay.Prediction)
	require.Zero(t, repo.historyCalls)
	require.Equal(t, int64(408), usage.SevenDay.WindowStats.Requests)
	require.Len(t, repo.windowStarts, 2)
	require.False(t, repo.windowStarts[1].Before(before))
	require.False(t, repo.windowStarts[1].After(time.Now().Add(-usagePredictionWindow)))
}

type accountUsageCodexProbeRepo struct {
	stubOpenAIAccountRepo
	updateExtraCh         chan map[string]any
	updateExtraErr        error
	updateExtraCalls      int
	rateLimitCh           chan time.Time
	sessionWindowEndCh    chan time.Time
	sessionWindowEndID    int64
	sessionWindowEndCalls int
	clearRateLimitID      int64
	clearRateLimitCalls   int
	bulkUpdatedIDs        []int64
	bulkUpdatedPayload    AccountBulkUpdate
	errorID               int64
	errorMessage          string
	clearErrorID          int64
	clearErrorCalls       int
}

type openAIUsageProbeMethodReaderStub struct {
	method string
}

type kiroUsageFetcherStub struct {
	token  string
	opts   kiro.RequestOptions
	limits *kiro.UsageLimitsResponse
	err    error
}

func (s *kiroUsageFetcherStub) FetchUsageLimits(_ context.Context, token string, opts kiro.RequestOptions) (*kiro.UsageLimitsResponse, error) {
	s.token = token
	s.opts = opts
	return s.limits, s.err
}

func (s openAIUsageProbeMethodReaderStub) GetOpenAIUsageProbeMethod(_ context.Context) string {
	return s.method
}

func (r *accountUsageCodexProbeRepo) UpdateExtra(_ context.Context, id int64, updates map[string]any) error {
	r.updateExtraCalls++
	if r.updateExtraErr != nil {
		return r.updateExtraErr
	}
	for i := range r.accounts {
		if r.accounts[i].ID != id {
			continue
		}
		mergeAccountExtra(&r.accounts[i], updates)
		break
	}
	if r.updateExtraCh != nil {
		copied := make(map[string]any, len(updates))
		for k, v := range updates {
			copied[k] = v
		}
		r.updateExtraCh <- copied
	}
	return nil
}

func (r *accountUsageCodexProbeRepo) SetRateLimited(_ context.Context, id int64, resetAt time.Time) error {
	if r.rateLimitCh != nil {
		r.rateLimitCh <- resetAt
	}
	for i := range r.accounts {
		if r.accounts[i].ID == id {
			r.accounts[i].RateLimitResetAt = &resetAt
			break
		}
	}
	return nil
}

func (r *accountUsageCodexProbeRepo) ClearRateLimit(_ context.Context, id int64) error {
	r.clearRateLimitID = id
	r.clearRateLimitCalls++
	for i := range r.accounts {
		if r.accounts[i].ID == id {
			r.accounts[i].RateLimitedAt = nil
			r.accounts[i].RateLimitResetAt = nil
			r.accounts[i].OverloadUntil = nil
			break
		}
	}
	return nil
}

func (r *accountUsageCodexProbeRepo) UpdateSessionWindowEnd(_ context.Context, id int64, end time.Time) error {
	r.sessionWindowEndID = id
	r.sessionWindowEndCalls++
	if r.sessionWindowEndCh != nil {
		r.sessionWindowEndCh <- end
	}
	for i := range r.accounts {
		if r.accounts[i].ID == id {
			r.accounts[i].SessionWindowEnd = &end
			break
		}
	}
	return nil
}

func (r *accountUsageCodexProbeRepo) BulkUpdate(_ context.Context, ids []int64, updates AccountBulkUpdate) (int64, error) {
	r.bulkUpdatedIDs = append([]int64(nil), ids...)
	r.bulkUpdatedPayload = updates
	return int64(len(ids)), nil
}

func (r *accountUsageCodexProbeRepo) SetError(_ context.Context, id int64, errorMsg string) error {
	r.errorID = id
	r.errorMessage = errorMsg
	return nil
}

func (r *accountUsageCodexProbeRepo) ClearError(_ context.Context, id int64) error {
	r.clearErrorID = id
	r.clearErrorCalls++
	for i := range r.accounts {
		if r.accounts[i].ID == id {
			r.accounts[i].Status = StatusActive
			r.accounts[i].ErrorMessage = ""
			break
		}
	}
	return nil
}

func TestAccountUsageService_GetUsage_KiroAPIKeyReturnsCreditUsage(t *testing.T) {
	reset := float64(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC).Unix())
	fetcher := &kiroUsageFetcherStub{limits: &kiro.UsageLimitsResponse{
		NextDateReset:        &reset,
		SubscriptionInfo:     &kiro.SubscriptionInfo{SubscriptionTitle: "KIRO FREE"},
		OverageConfiguration: &kiro.OverageConfiguration{OverageStatus: "ENABLED"},
		UsageBreakdownList: []kiro.UsageBreakdown{{
			CurrentUsageWithPrecision: 125,
			UsageLimitWithPrecision:   100,
		}},
	}}
	repo := &accountUsageCodexProbeRepo{updateExtraCh: make(chan map[string]any, 1)}
	account := Account{
		ID:       501,
		Platform: PlatformKiro,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":     "ksk_test",
			"api_region":  "eu-west-1",
			"machine_id":  "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			"profile_arn": "arn:aws:codewhisperer:eu-west-1:123456789012:profile/test",
		},
	}
	repo.accounts = []Account{account}
	svc := &AccountUsageService{
		accountRepo:       repo,
		cache:             NewUsageCache(),
		kiroUsageFetcher:  fetcher,
		kiroTokenProvider: nil,
	}

	usage, err := svc.GetUsage(context.Background(), account.ID, true)
	require.NoError(t, err)
	require.NotNil(t, usage)
	require.NotNil(t, usage.KiroCredit)
	require.Equal(t, "ksk_test", fetcher.token)
	require.Equal(t, "eu-west-1", fetcher.opts.APIRegion)
	require.True(t, fetcher.opts.IsAPIKey)
	require.Equal(t, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", fetcher.opts.MachineID)
	require.Equal(t, "arn:aws:codewhisperer:eu-west-1:123456789012:profile/test", fetcher.opts.ProfileARN)
	require.Equal(t, "KIRO FREE", usage.KiroCredit.SubscriptionTitle)
	require.Equal(t, "ENABLED", usage.KiroCredit.OverageStatus)
	select {
	case updates := <-repo.updateExtraCh:
		require.Equal(t, "KIRO FREE", updates["kiro_subscription_title"])
		require.Equal(t, "ENABLED", updates["kiro_overage_status"])
		require.NotContains(t, updates, "kiro_overage_started")
		require.InDelta(t, -25, updates["kiro_credit_remaining"], 1e-9)
		require.InDelta(t, 125, updates["kiro_credit_utilization"], 1e-9)
		require.Equal(t, time.Unix(int64(reset), 0).UTC().Format(time.RFC3339), updates["kiro_credit_resets_at"])
	case <-time.After(time.Second):
		t.Fatal("expected kiro subscription snapshot to be persisted to account extra")
	}
	require.InDelta(t, 125, usage.KiroCredit.Used, 1e-9)
	require.InDelta(t, 100, usage.KiroCredit.Limit, 1e-9)
	require.InDelta(t, -25, usage.KiroCredit.Remaining, 1e-9)
	require.InDelta(t, 125, usage.KiroCredit.Utilization, 1e-9)
	require.Nil(t, usage.FiveHour)
	require.Nil(t, usage.SevenDay)
}

func TestAccountUsageService_CreditsObservationRefresh(t *testing.T) {
	for _, batch := range []bool{false, true} {
		t.Run(fmt.Sprintf("batch=%v", batch), func(t *testing.T) {
			client, err := httppool.GetClient(httppool.Options{Timeout: 15 * time.Second, ResponseHeaderTimeout: 10 * time.Second})
			require.NoError(t, err)
			transport := client.Transport
			t.Cleanup(func() { client.Transport = transport })
			calls := 0
			var receivedAt time.Time
			body := `{"credits":{"has_credits":true,"unlimited":false,"balance":"80"}}`
			client.Transport = usagePredictionRoundTripper(func(req *http.Request) (*http.Response, error) {
				calls++
				receivedAt = time.Now()
				require.Equal(t, chatgptWhamUsageURL, req.URL.String())
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
			})
			repo := &accountUsageCodexProbeRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{{
				ID: 998, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive,
				Credentials: map[string]any{"access_token": "token"},
				Extra:       map[string]any{openaiQuotaCreditsKey: map[string]any{"fetched_at": 1, "credits": map[string]any{"balance": "100"}}},
			}}}}
			svc := &AccountUsageService{accountRepo: repo, cache: NewUsageCache()}
			for _, payload := range []string{body, `{"credits":{"balance":"0"}}`, `{"credits":null}`, `{}`} {
				body = payload
				before := calls
				beforeQuery := time.Now()
				var usage *UsageInfo
				if batch {
					results, failures, err := svc.GetUsageBatch(context.Background(), []int64{998}, true)
					require.NoError(t, err)
					require.Empty(t, failures)
					usage = results[998]
				} else {
					usage, err = svc.GetUsage(context.Background(), 998, true)
					require.NoError(t, err)
				}
				require.Equal(t, before+1, calls)
				require.NotNil(t, usage)
				require.Empty(t, usage.Error)
				require.NotNil(t, usage.OpenAICreditsSnapshot)
				require.Greater(t, usage.OpenAICreditsSnapshot.FetchedAt, int64(1))
				observed, err := strconv.ParseInt(usage.OpenAICreditsSnapshot.ObservedAtUnixNano, 10, 64)
				require.NoError(t, err)
				require.GreaterOrEqual(t, observed, beforeQuery.UnixNano())
				require.LessOrEqual(t, observed, receivedAt.UnixNano())
				var expected struct {
					Credits *OpenAICredits `json:"credits"`
				}
				require.NoError(t, json.Unmarshal([]byte(payload), &expected))
				require.Equal(t, expected.Credits, usage.OpenAICreditsSnapshot.Credits)
			}
		})
	}
}

func TestApplyExtraToUsagePreservesCreditsObservation(t *testing.T) {
	usage := &UsageInfo{}
	extra := map[string]any{openaiQuotaCreditsKey: map[string]any{"fetched_at": 123, "credits": nil}}
	applyExtraToUsage(usage, extra, time.Now())
	require.Equal(t, int64(123), usage.OpenAICreditsSnapshot.FetchedAt)
	require.Nil(t, usage.OpenAICreditsSnapshot.Credits)
	applyExtraToUsage(usage, map[string]any{}, time.Now())
	require.Nil(t, usage.OpenAICreditsSnapshot)
}

// Web product tests keep WHAM offline; shared quota windows have separate coverage.
func stubWebCodexProbe(t *testing.T) {
	t.Helper()
	client, err := httppool.GetClient(httppool.Options{Timeout: 15 * time.Second, ResponseHeaderTimeout: 10 * time.Second})
	require.NoError(t, err)
	transport := client.Transport
	t.Cleanup(func() { client.Transport = transport })
	client.Transport = usagePredictionRoundTripper(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet || req.URL.String() != chatgptWhamUsageURL {
			return nil, fmt.Errorf("unexpected quota request: %s %s", req.Method, req.URL)
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`)), Request: req}, nil
	})
}

func TestOpenAIWebUsageForceRefreshProbeErrorReturnsUsageError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"detail":"rate limited"}`))
	}))
	defer server.Close()
	restoreURL := openAIChatGPTConversationInitURLForTest(server.URL + "/backend-api/conversation/init")
	defer restoreURL()
	withOpenAIWebBackendAPIClientFactory(t, func(string) (*req.Client, error) { return req.C(), nil })

	account := Account{
		ID:       601,
		Platform: PlatformOpenAI,
		Type:     AccountTypeWeb,
		Credentials: map[string]any{
			"access_token": "test-token",
			openAILoginCredentialSessionKey: map[string]any{
				"access_token":  "test-token",
				"cookie_header": "__Secure-next-auth.session-token=test-session",
			},
		},
		Extra: map[string]any{
			"openai_device_id":  "test-device",
			"openai_session_id": "test-session-id",
		},
	}
	repo := &accountUsageCodexProbeRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{account}}}
	stubWebCodexProbe(t)
	svc := &AccountUsageService{accountRepo: repo, cache: NewUsageCache()}

	usage, err := svc.GetUsage(context.Background(), account.ID, true)
	require.NoError(t, err)
	require.NotNil(t, usage)
	require.Equal(t, "OPENAI_WEB_USAGE_REFRESH_FAILED", usage.ErrorCode)
	require.Equal(t, "failed to refresh OpenAI Web usage", usage.Error)
}

func TestOpenAIWebUsageInitialRefreshUpdateExtraErrorReturnsUsageError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(chatgptInitSampleBody))
	}))
	defer server.Close()
	restoreURL := openAIChatGPTConversationInitURLForTest(server.URL + "/backend-api/conversation/init")
	defer restoreURL()
	withOpenAIWebBackendAPIClientFactory(t, func(string) (*req.Client, error) { return req.C(), nil })

	account := Account{
		ID:       602,
		Platform: PlatformOpenAI,
		Type:     AccountTypeWeb,
		Credentials: map[string]any{
			"access_token": "test-token",
			openAILoginCredentialSessionKey: map[string]any{
				"access_token":  "test-token",
				"cookie_header": "__Secure-next-auth.session-token=test-session",
			},
		},
		Extra: map[string]any{
			"openai_device_id":  "test-device",
			"openai_session_id": "test-session-id",
		},
	}
	repo := &accountUsageCodexProbeRepo{
		stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{account}},
		updateExtraErr:        errors.New("persist extra failed"),
	}
	stubWebCodexProbe(t)
	svc := &AccountUsageService{accountRepo: repo, cache: NewUsageCache()}

	usage, err := svc.GetUsage(context.Background(), account.ID, false)
	require.NoError(t, err)
	require.NotNil(t, usage)
	require.Equal(t, "OPENAI_WEB_USAGE_REFRESH_FAILED", usage.ErrorCode)
	require.Equal(t, "failed to refresh OpenAI Web usage", usage.Error)
	require.Nil(t, usage.OpenAIChatGPTInitUpdatedAt)
	require.Nil(t, usage.OpenAIImageGen)
	require.GreaterOrEqual(t, repo.updateExtraCalls, 1)
}

func TestShouldRefreshOpenAICodexSnapshot(t *testing.T) {
	t.Parallel()

	rateLimitedUntil := time.Now().Add(5 * time.Minute)
	now := time.Now()
	usage := &UsageInfo{
		FiveHour: &UsageProgress{Utilization: 0},
		SevenDay: &UsageProgress{Utilization: 0},
	}

	if !shouldRefreshOpenAICodexSnapshot(&Account{RateLimitResetAt: &rateLimitedUntil}, usage, now) {
		t.Fatal("expected rate-limited account to force codex snapshot refresh")
	}

	if shouldRefreshOpenAICodexSnapshot(&Account{}, usage, now) {
		t.Fatal("expected complete non-rate-limited usage to skip codex snapshot refresh")
	}

	if !shouldRefreshOpenAICodexSnapshot(&Account{}, &UsageInfo{FiveHour: nil, SevenDay: &UsageProgress{}}, now) {
		t.Fatal("expected missing 5h snapshot to require refresh")
	}

	staleAt := now.Add(-(openAIProbeCacheTTL + time.Minute)).Format(time.RFC3339)
	if !shouldRefreshOpenAICodexSnapshot(&Account{
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Extra: map[string]any{
			"openai_oauth_responses_websockets_v2_enabled": true,
			"codex_usage_updated_at":                       staleAt,
		},
	}, usage, now) {
		t.Fatal("expected stale ws snapshot to trigger refresh")
	}
}

// TestShouldRefreshOpenAICodexSnapshot_SparkShadowIgnoresWSv2 外审第9轮 P1:spark 影子用量走
// QueryUsage(/wham/usage,与 WSv2 无关),staleness 不得被 WSv2 门控,否则首刷后窗口永久冻结。
func TestShouldRefreshOpenAICodexSnapshot_SparkShadowIgnoresWSv2(t *testing.T) {
	t.Parallel()

	now := time.Now()
	usage := &UsageInfo{
		FiveHour: &UsageProgress{Utilization: 0},
		SevenDay: &UsageProgress{Utilization: 0},
	}
	staleAt := now.Add(-(openAIProbeCacheTTL + time.Minute)).Format(time.RFC3339)
	freshAt := now.Add(-time.Minute).Format(time.RFC3339)
	parentID := int64(7001)

	// 影子无 WSv2,但首刷后窗口已存在;过期 codex_usage_updated_at 必须触发再刷新。
	shadowStale := &Account{
		Platform:        PlatformOpenAI,
		Type:            AccountTypeOAuth,
		ParentAccountID: &parentID,
		QuotaDimension:  QuotaDimensionSpark,
		Extra:           map[string]any{"codex_usage_updated_at": staleAt},
	}
	if !shouldRefreshOpenAICodexSnapshot(shadowStale, usage, now) {
		t.Fatal("expected stale spark shadow (no WSv2) to trigger refresh")
	}

	// 影子时间戳仍新鲜→不刷(TTL 生效)。
	shadowFresh := &Account{
		Platform:        PlatformOpenAI,
		Type:            AccountTypeOAuth,
		ParentAccountID: &parentID,
		QuotaDimension:  QuotaDimensionSpark,
		Extra:           map[string]any{"codex_usage_updated_at": freshAt},
	}
	if shouldRefreshOpenAICodexSnapshot(shadowFresh, usage, now) {
		t.Fatal("expected fresh spark shadow to skip refresh (TTL not elapsed)")
	}

	// Global WHAM discovery is independent of the inference transport.
	normalNoWS := &Account{
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Extra:    map[string]any{"codex_usage_updated_at": staleAt},
	}
	if !shouldRefreshOpenAICodexSnapshot(normalNoWS, usage, now) {
		t.Fatal("expected stale global quota to refresh without WSv2")
	}
}

func TestExtractOpenAICodexProbeUpdatesAccepts429WithCodexHeaders(t *testing.T) {
	t.Parallel()

	headers := make(http.Header)
	headers.Set("x-codex-primary-used-percent", "100")
	headers.Set("x-codex-primary-reset-after-seconds", "604800")
	headers.Set("x-codex-primary-window-minutes", "10080")
	headers.Set("x-codex-secondary-used-percent", "100")
	headers.Set("x-codex-secondary-reset-after-seconds", "18000")
	headers.Set("x-codex-secondary-window-minutes", "300")

	updates, err := extractOpenAICodexProbeUpdates(&http.Response{StatusCode: http.StatusTooManyRequests, Header: headers})
	if err != nil {
		t.Fatalf("extractOpenAICodexProbeUpdates() error = %v", err)
	}
	if len(updates) == 0 {
		t.Fatal("expected codex probe updates from 429 headers")
	}
	if got := updates["codex_5h_used_percent"]; got != 100.0 {
		t.Fatalf("codex_5h_used_percent = %v, want 100", got)
	}
	if got := updates["codex_7d_used_percent"]; got != 100.0 {
		t.Fatalf("codex_7d_used_percent = %v, want 100", got)
	}
}

func TestExtractOpenAICodexProbeSnapshotAccepts429WithResetAt(t *testing.T) {
	t.Parallel()

	headers := make(http.Header)
	headers.Set("x-codex-primary-used-percent", "100")
	headers.Set("x-codex-primary-reset-after-seconds", "604800")
	headers.Set("x-codex-primary-window-minutes", "10080")
	headers.Set("x-codex-secondary-used-percent", "100")
	headers.Set("x-codex-secondary-reset-after-seconds", "18000")
	headers.Set("x-codex-secondary-window-minutes", "300")

	updates, resetAt, err := extractOpenAICodexProbeSnapshot(&http.Response{StatusCode: http.StatusTooManyRequests, Header: headers})
	if err != nil {
		t.Fatalf("extractOpenAICodexProbeSnapshot() error = %v", err)
	}
	if len(updates) == 0 {
		t.Fatal("expected codex probe updates from 429 headers")
	}
	if resetAt == nil {
		t.Fatal("expected resetAt from exhausted codex headers")
	}
}

func TestExtractOpenAICodexProbeSnapshotIncludesBadRequestBody(t *testing.T) {
	t.Parallel()

	updates, resetAt, err := extractOpenAICodexProbeSnapshot(&http.Response{
		StatusCode: http.StatusBadRequest,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"probe payload rejected"}}`)),
	})
	require.Error(t, err)
	require.Nil(t, updates)
	require.Nil(t, resetAt)
	require.Contains(t, err.Error(), "status 400")
	require.Contains(t, err.Error(), "probe payload rejected")
}

func TestNormalizeOpenAIUsageProbeMethod(t *testing.T) {
	t.Parallel()

	require.Equal(t, string(OpenAIUsageProbeMethodWham), normalizeOpenAIUsageProbeMethod(""))
	require.Equal(t, string(OpenAIUsageProbeMethodWham), normalizeOpenAIUsageProbeMethod("invalid"))
	require.Equal(t, string(OpenAIUsageProbeMethodWham), normalizeOpenAIUsageProbeMethod("WHAM"))
}

func mockOpenAIWhamUsageProbe(t *testing.T, body string) {
	t.Helper()
	client, err := httppool.GetClient(httppool.Options{Timeout: 15 * time.Second, ResponseHeaderTimeout: 10 * time.Second})
	require.NoError(t, err)
	original := client.Transport
	t.Cleanup(func() { client.Transport = original })
	client.Transport = usagePredictionRoundTripper(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
	})
}

func TestAccountUsageService_ProbeOpenAICodexSnapshotSetsRateLimit(t *testing.T) {
	resetAt := time.Now().Add(2 * time.Hour).UTC().Truncate(time.Second)
	mockOpenAIWhamUsageProbe(t, fmt.Sprintf(`{"rate_limit":{"secondary_window":{"used_percent":100,"limit_window_seconds":604800,"reset_at":%d}}}`, resetAt.Unix()))
	repo := &accountUsageCodexProbeRepo{
		stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{{ID: 321, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"access_token": "token"}}}},
		updateExtraCh:         make(chan map[string]any, 1),
		rateLimitCh:           make(chan time.Time, 1),
		sessionWindowEndCh:    make(chan time.Time, 1),
	}
	svc := &AccountUsageService{accountRepo: repo}
	updates, _, err := svc.probeOpenAICodexSnapshot(context.Background(), &repo.accounts[0])
	require.NoError(t, err)
	svc.persistOpenAICodexProbeSnapshot(321, updates)

	select {
	case updates := <-repo.updateExtraCh:
		if got := updates["codex_7d_used_percent"]; got != 100.0 {
			t.Fatalf("codex_7d_used_percent = %v, want 100", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("等待 codex 探测快照写入 extra 超时")
	}

	select {
	case got := <-repo.rateLimitCh:
		if !got.Equal(resetAt) {
			t.Fatalf("SetRateLimited() = %v, want %v", got, resetAt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("等待 codex 探测快照写入限流状态超时")
	}

	select {
	case got := <-repo.sessionWindowEndCh:
		if !got.Equal(resetAt) {
			t.Fatalf("UpdateSessionWindowEnd() = %v, want %v", got, resetAt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("等待 codex 探测快照写入 session window end 超时")
	}
	require.Equal(t, int64(321), repo.sessionWindowEndID)
	require.Equal(t, 1, repo.sessionWindowEndCalls)
}

func TestAccountUsageService_ProbeOpenAICodexSnapshotBackendOnlyWebPreservesState(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	globalReset, whamReset := now.Add(6*time.Hour), now.Add(time.Hour)
	limitedAt := now.Add(-time.Hour)
	for _, used := range []float64{100, 25} {
		t.Run(fmt.Sprint(used), func(t *testing.T) {
			mockOpenAIWhamUsageProbe(t, fmt.Sprintf(`{"rate_limit":{"primary_window":{"used_percent":%v,"limit_window_seconds":18000,"reset_at":%d},"secondary_window":{"used_percent":%v,"limit_window_seconds":604800,"reset_at":%d}}}`, used, whamReset.Unix(), used, whamReset.Unix()))
			account := Account{
				ID: 324, Platform: PlatformOpenAI, Type: AccountTypeWeb,
				Credentials: map[string]any{"access_token": "token"},
				Status:      StatusError, ErrorMessage: "credential failure",
				RateLimitedAt: &limitedAt, RateLimitResetAt: &globalReset,
				OverloadUntil: &globalReset, TempUnschedulableUntil: &globalReset,
				TempUnschedulableReason: "upstream safety block", SessionWindowEnd: &globalReset,
			}
			setAccountModelRateLimitSnapshot(&account, openAIImageGenerationRateLimitKey, globalReset, openAIImageRateLimitReason, now)
			originalLimits := account.Extra[modelRateLimitsKey]
			repo := &accountUsageCodexProbeRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{account}}, rateLimitCh: make(chan time.Time, 2)}
			svc := &AccountUsageService{accountRepo: repo}
			updates, _, err := svc.probeOpenAICodexSnapshot(context.Background(), &account)
			require.NoError(t, err)
			require.NoError(t, svc.applyOpenAICodexProbeSnapshot(context.Background(), account.ID, updates))
			stored := &repo.accounts[0]
			require.Equal(t, used, stored.Extra["codex_5h_used_percent"])
			require.Equal(t, used, stored.Extra["codex_7d_used_percent"])
			require.Equal(t, 1, repo.updateExtraCalls)
			require.Empty(t, repo.rateLimitCh)
			require.Zero(t, repo.sessionWindowEndCalls)
			require.Zero(t, repo.clearRateLimitCalls)
			require.Equal(t, account.Status, stored.Status)
			require.Equal(t, account.ErrorMessage, stored.ErrorMessage)
			require.Equal(t, &limitedAt, stored.RateLimitedAt)
			require.Equal(t, &globalReset, stored.RateLimitResetAt)
			require.Equal(t, &globalReset, stored.OverloadUntil)
			require.Equal(t, &globalReset, stored.TempUnschedulableUntil)
			require.Equal(t, account.TempUnschedulableReason, stored.TempUnschedulableReason)
			require.Equal(t, &globalReset, stored.SessionWindowEnd)
			require.Equal(t, originalLimits, stored.Extra[modelRateLimitsKey])
		})
	}
}

func TestAccountUsageService_ProbeOpenAICodexSnapshotAgentIdentityKeepsCodexCooldown(t *testing.T) {
	resetAt := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
	mockOpenAIWhamUsageProbe(t, fmt.Sprintf(`{"rate_limit":{"primary_window":{"used_percent":100,"limit_window_seconds":18000,"reset_at":%d}}}`, resetAt.Unix()))
	key, privateKey := newTestAgentIdentityKey(t)
	account := Account{ID: 325, Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{
		openAIAuthModeCredentialKey: OpenAIAuthModeAgentIdentity,
		"agent_private_key":         privateKey, "agent_runtime_id": key.runtimeID, "task_id": key.taskID,
	}}
	repo := &accountUsageCodexProbeRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{account}}, rateLimitCh: make(chan time.Time, 1)}
	svc := &AccountUsageService{accountRepo: repo}
	updates, _, err := svc.probeOpenAICodexSnapshot(context.Background(), &account)
	require.NoError(t, err)
	require.NoError(t, svc.applyOpenAICodexProbeSnapshot(context.Background(), account.ID, updates))
	require.Len(t, repo.rateLimitCh, 1)
	require.Equal(t, &resetAt, repo.accounts[0].RateLimitResetAt)
	require.Equal(t, 1, repo.sessionWindowEndCalls)
}

func TestAccountUsageService_ProbeOpenAICodexSnapshotClearsRateLimitWhenSnapshotHealthy(t *testing.T) {
	mockOpenAIWhamUsageProbe(t, `{"rate_limit":{"primary_window":{"used_percent":10,"limit_window_seconds":18000,"reset_after_seconds":3600},"secondary_window":{"used_percent":20,"limit_window_seconds":604800,"reset_after_seconds":86400}}}`)
	now := time.Now().UTC().Truncate(time.Second)
	oldResetAt := now.Add(6 * time.Hour)
	repo := &accountUsageCodexProbeRepo{
		updateExtraCh: make(chan map[string]any, 1),
		stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{{
			ID:               322,
			Platform:         PlatformOpenAI,
			Type:             AccountTypeOAuth,
			Credentials:      map[string]any{"access_token": "token"},
			RateLimitResetAt: &oldResetAt,
		}}},
	}
	svc := &AccountUsageService{accountRepo: repo}

	updates, _, err := svc.probeOpenAICodexSnapshot(context.Background(), &repo.accounts[0])
	require.NoError(t, err)
	require.NoError(t, svc.applyOpenAICodexProbeSnapshot(context.Background(), 322, updates))
	require.Equal(t, 1, repo.clearRateLimitCalls)
	require.Equal(t, int64(322), repo.clearRateLimitID)
	require.Nil(t, repo.accounts[0].RateLimitResetAt)
	select {
	case updates := <-repo.updateExtraCh:
		require.Equal(t, 10.0, updates["codex_5h_used_percent"])
		require.Equal(t, 20.0, updates["codex_7d_used_percent"])
	case <-time.After(time.Second):
		t.Fatal("expected codex snapshot extra updates")
	}
}

func TestAccountUsageService_ProbeOpenAICodexSnapshotDoesNotClearRateLimitForIncompleteSnapshot(t *testing.T) {
	mockOpenAIWhamUsageProbe(t, `{"rate_limit":{"primary_window":{"used_percent":10,"limit_window_seconds":18000,"reset_after_seconds":3600},"secondary_window":{"limit_window_seconds":604800,"reset_after_seconds":86400}}}`)
	now := time.Now().UTC().Truncate(time.Second)
	oldResetAt := now.Add(6 * time.Hour)
	repo := &accountUsageCodexProbeRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{{
		ID:               323,
		Platform:         PlatformOpenAI,
		Type:             AccountTypeOAuth,
		Credentials:      map[string]any{"access_token": "token"},
		RateLimitResetAt: &oldResetAt,
	}}}}
	svc := &AccountUsageService{accountRepo: repo}

	updates, _, err := svc.probeOpenAICodexSnapshot(context.Background(), &repo.accounts[0])
	require.NoError(t, err)
	require.NotContains(t, updates, "codex_usage_complete_at")
	require.NoError(t, svc.applyOpenAICodexProbeSnapshot(context.Background(), 323, updates))
	require.Zero(t, repo.clearRateLimitCalls)
	require.NotNil(t, repo.accounts[0].RateLimitResetAt)
	require.Equal(t, oldResetAt, *repo.accounts[0].RateLimitResetAt)
}

func TestAccountUsageService_PersistOpenAIUsageProbePlanTypeUpdatesCredentials(t *testing.T) {
	t.Parallel()

	repo := &accountUsageCodexProbeRepo{}
	account := &Account{
		ID:       321,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"plan_type": "free",
		},
	}

	persistOpenAIUsageProbePlanType(context.Background(), repo, account, " PLUS ")

	require.Equal(t, []int64{account.ID}, repo.bulkUpdatedIDs)
	require.Equal(t, "plus", repo.bulkUpdatedPayload.Credentials["plan_type"])
	require.Equal(t, "plus", account.Credentials["plan_type"])
}

func TestAccountUsageService_GetOpenAIUsage_BackendOnlyWebWhamPreservesState(t *testing.T) {
	client, err := httppool.GetClient(httppool.Options{Timeout: 15 * time.Second, ResponseHeaderTimeout: 10 * time.Second})
	require.NoError(t, err)
	transport := client.Transport
	t.Cleanup(func() { client.Transport = transport })
	now := time.Now().UTC().Truncate(time.Second)
	whamReset, globalReset := now.Add(time.Hour), now.Add(6*time.Hour)
	for _, used := range []float64{100, 25} {
		t.Run(fmt.Sprint(used), func(t *testing.T) {
			client.Transport = usagePredictionRoundTripper(func(req *http.Request) (*http.Response, error) {
				require.Equal(t, chatgptWhamUsageURL, req.URL.String())
				body := fmt.Sprintf(`{"rate_limit":{"primary_window":{"used_percent":%g,"limit_window_seconds":18000,"reset_at":%d},"secondary_window":{"used_percent":%g,"limit_window_seconds":604800,"reset_at":%d}}}`, used, whamReset.Unix(), used, whamReset.Unix())
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
			})
			account := Account{ID: 326, Platform: PlatformOpenAI, Type: AccountTypeWeb, Status: StatusActive, Credentials: map[string]any{"access_token": "test-token", "chatgpt_account_id": "workspace"}}
			if used < 100 {
				account.RateLimitedAt, account.RateLimitResetAt, account.OverloadUntil = &now, &globalReset, &globalReset
			}
			repo := &accountUsageCodexProbeRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{account}}, rateLimitCh: make(chan time.Time, 2)}
			svc := &AccountUsageService{accountRepo: repo}
			usage, err := svc.getOpenAIUsage(context.Background(), &account, true)
			require.NoError(t, err)
			require.Empty(t, usage.ErrorCode)
			require.NotNil(t, usage.FiveHour)
			require.Equal(t, used, usage.FiveHour.Utilization)
			require.NotNil(t, usage.SevenDay)
			require.Equal(t, used, usage.SevenDay.Utilization)
			require.Equal(t, used, repo.accounts[0].Extra["codex_5h_used_percent"])
			require.Equal(t, used, repo.accounts[0].Extra["codex_7d_used_percent"])
			require.Empty(t, repo.rateLimitCh, "WHAM reads and deferred Extra synchronization preserve the Web cooldown")
			require.Zero(t, repo.sessionWindowEndCalls)
			require.Zero(t, repo.clearRateLimitCalls)
			if used == 100 {
				require.Nil(t, account.RateLimitResetAt)
				require.Nil(t, repo.accounts[0].RateLimitResetAt)
			} else {
				require.Equal(t, &globalReset, account.RateLimitResetAt)
				require.Equal(t, &globalReset, account.OverloadUntil)
				require.Equal(t, &now, account.RateLimitedAt)
				require.Equal(t, &globalReset, repo.accounts[0].RateLimitResetAt)
				require.Equal(t, &globalReset, repo.accounts[0].OverloadUntil)
			}
		})
	}
}

func TestAccountUsageService_GetOpenAIUsage_CachedCodexExtraPreservesRecovery(t *testing.T) {
	t.Parallel()

	resetAt := time.Now().Add(6 * 24 * time.Hour).UTC().Truncate(time.Second)
	repo := &accountUsageCodexProbeRepo{
		rateLimitCh: make(chan time.Time, 1),
	}
	svc := &AccountUsageService{accountRepo: repo}
	account := &Account{
		ID:       123,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Extra: map[string]any{
			"codex_5h_used_percent": 1.0,
			"codex_5h_reset_at":     time.Now().Add(2 * time.Hour).UTC().Truncate(time.Second).Format(time.RFC3339),
			"codex_7d_used_percent": 100.0,
			"codex_7d_reset_at":     resetAt.Format(time.RFC3339),
		},
	}

	usage, err := svc.getOpenAIUsage(context.Background(), account, false)
	if err != nil {
		t.Fatalf("getOpenAIUsage() error = %v", err)
	}
	if usage.SevenDay == nil || usage.SevenDay.Utilization != 100.0 {
		t.Fatalf("预期 7 天用量仍然可见，实际为 %#v", usage.SevenDay)
	}
	require.Nil(t, account.RateLimitResetAt)
	require.Empty(t, repo.rateLimitCh, "reading cached usage does not recreate a cleared rate limit")
}

func TestAccountUsageService_GetOpenAIUsage_PreservesSnapshotObservationTime(t *testing.T) {
	t.Parallel()
	observedAt := time.Now().Add(-48 * time.Hour).UTC().Truncate(time.Second)
	for _, stamp := range []string{observedAt.Format(time.RFC3339), "", "invalid"} {
		t.Run(stamp, func(t *testing.T) {
			account := &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Extra: map[string]any{
					"codex_5h_used_percent":  10.0,
					"codex_7d_used_percent":  100.0,
					"codex_usage_updated_at": stamp,
				},
			}
			// 被动读取使用缓存入口，不把主动刷新失败混入观测时间断言。
			usage, err := (&AccountUsageService{}).getCachedUsageForAccount(context.Background(), account)
			if err != nil {
				t.Fatal(err)
			}
			if stamp == observedAt.Format(time.RFC3339) {
				if usage.UpdatedAt == nil || !usage.UpdatedAt.Equal(observedAt) {
					t.Fatalf("cached snapshot must keep its observation time %v, got %v", observedAt, usage.UpdatedAt)
				}
			} else if usage.UpdatedAt != nil {
				t.Fatalf("unknown observation time must not become the request time: %v", usage.UpdatedAt)
			}
			if usage.Source != "passive" || usage.Error != "" {
				t.Fatalf("snapshot read should be passive, not a failed refresh: %#v", usage)
			}
		})
	}
}

func TestAccountUsageService_GetOpenAIUsage_RefreshFailureKeepsCachedDataAndReportsError(t *testing.T) {
	t.Parallel()
	observedAt := time.Now().Add(-24 * time.Hour).UTC().Truncate(time.Second)
	for _, shadow := range []bool{false, true} {
		account := &Account{
			Platform: PlatformOpenAI,
			Type:     AccountTypeOAuth,
			Extra: map[string]any{
				"codex_7d_used_percent":  100.0,
				"codex_usage_updated_at": observedAt.Format(time.RFC3339),
			},
		}
		if shadow {
			parentID := int64(10)
			account.ParentAccountID = &parentID
			account.QuotaDimension = QuotaDimensionSpark
		}
		// Ordinary accounts have no token; shadow accounts have no quota service.
		// Neither case may turn a failed query into a fresh, successful snapshot.
		usage, err := (&AccountUsageService{}).getOpenAIUsage(context.Background(), account, true)
		if err != nil {
			t.Fatal(err)
		}
		if usage.ErrorCode != "quota_refresh_failed" || usage.Error == "" {
			t.Fatalf("refresh failure was hidden (shadow=%v): %#v", shadow, usage)
		}
		if usage.SevenDay == nil || usage.SevenDay.Utilization != 100 {
			t.Fatalf("last known quota should remain available: %#v", usage.SevenDay)
		}
		if usage.UpdatedAt == nil || !usage.UpdatedAt.Equal(observedAt) || usage.Source != "passive" {
			t.Fatalf("failed refresh must not advance snapshot freshness: %#v", usage)
		}
		if account.RateLimitResetAt != nil || account.Extra["codex_usage_updated_at"] != observedAt.Format(time.RFC3339) {
			t.Fatal("failed refresh must not mutate the snapshot or scheduler state")
		}
	}
}

func TestAccountUsageService_GetOpenAIUsage_RefreshFailureWithoutSnapshot(t *testing.T) {
	t.Parallel()
	svc := &AccountUsageService{usageLogRepo: &usageBatchLogRepoStub{}}
	usage, err := svc.getOpenAIUsage(context.Background(), &Account{
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if usage.ErrorCode != "quota_refresh_failed" || usage.UpdatedAt != nil {
		t.Fatalf("missing upstream quota must remain unknown after failure: %#v", usage)
	}
	for name, window := range map[string]*UsageProgress{"5h": usage.FiveHour, "7d": usage.SevenDay} {
		if window == nil || window.WindowStats == nil || !window.UtilizationUnknown {
			t.Errorf("%s should keep local stats while marking quota unknown: %#v", name, window)
		}
	}
}

func TestAccountUsageService_GetOpenAIUsage_ReturnsActualUpdateMethod(t *testing.T) {
	t.Parallel()

	baseReset := time.Now().Add(2 * time.Hour).UTC().Truncate(time.Second).Format(time.RFC3339)
	sevenDayReset := time.Now().Add(24 * time.Hour).UTC().Truncate(time.Second).Format(time.RFC3339)

	makeAccount := func(extra map[string]any, credentials map[string]any) *Account {
		return &Account{
			ID:          321,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Credentials: credentials,
			Extra:       extra,
		}
	}

	makeExtra := func() map[string]any {
		return map[string]any{
			"codex_usage_updated_at": time.Now().UTC().Format(time.RFC3339),
			"codex_5h_used_percent":  10.0,
			"codex_5h_reset_at":      baseReset,
			"codex_7d_used_percent":  20.0,
			"codex_7d_reset_at":      sevenDayReset,
		}
	}

	t.Run("wham with chatgpt account id reports usage", func(t *testing.T) {
		svc := &AccountUsageService{
			openAIProbeMethodReader: openAIUsageProbeMethodReaderStub{method: string(OpenAIUsageProbeMethodWham)},
		}
		usage, err := svc.getOpenAIUsage(context.Background(), makeAccount(makeExtra(), map[string]any{
			"access_token":       "token",
			"chatgpt_account_id": "acc_123",
		}), false)
		require.NoError(t, err)
		require.Equal(t, "usage", usage.UpdateMethod)
	})

	t.Run("wham without workspace still reports usage", func(t *testing.T) {
		svc := &AccountUsageService{
			openAIProbeMethodReader: openAIUsageProbeMethodReaderStub{method: string(OpenAIUsageProbeMethodWham)},
		}
		usage, err := svc.getOpenAIUsage(context.Background(), makeAccount(makeExtra(), map[string]any{
			"access_token": "token",
		}), false)
		require.NoError(t, err)
		require.Equal(t, "usage", usage.UpdateMethod)
	})

	t.Run("global quota reads report usage regardless of legacy probe setting", func(t *testing.T) {
		svc := &AccountUsageService{
			openAIProbeMethodReader: openAIUsageProbeMethodReaderStub{method: string(OpenAIUsageProbeMethodResponses)},
		}
		usage, err := svc.getOpenAIUsage(context.Background(), makeAccount(makeExtra(), map[string]any{
			"access_token":       "token",
			"chatgpt_account_id": "acc_123",
		}), false)
		require.NoError(t, err)
		require.Equal(t, "usage", usage.UpdateMethod)
	})
}

func TestAccountUsageService_HandleOpenAIUsageProbeUnauthorizedMarksError(t *testing.T) {
	t.Parallel()

	repo := &accountUsageCodexProbeRepo{}
	svc := &AccountUsageService{accountRepo: repo}
	account := &Account{ID: 901, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive}
	body := []byte(`{"error":{"code":"token_revoked","message":"revoked by upstream"}}`)

	svc.handleOpenAIUsageProbeUnauthorized(context.Background(), account, body, nil)

	require.Equal(t, int64(901), repo.errorID)
	require.Equal(t, StatusError, account.Status)
	require.Contains(t, repo.errorMessage, "revoked by upstream")
	require.Equal(t, repo.errorMessage, account.ErrorMessage)
}

func TestBuildOpenAIUsageProbeUnauthorizedErrorIncludesUpstreamMessage(t *testing.T) {
	t.Parallel()

	err := buildOpenAIUsageProbeUnauthorizedError([]byte(`{"error":{"message":"session expired"}}`))
	require.Error(t, err)
	require.True(t, isOpenAIUsageProbeAuthError(err))
	require.Contains(t, err.Error(), "session expired")
}

func TestBuildOpenAIUsageProbeForbiddenErrorIncludesUpstreamMessage(t *testing.T) {
	t.Parallel()

	err := buildOpenAIUsageProbeForbiddenError([]byte(`{"error":{"message":"workspace forbidden"}}`))
	require.Error(t, err)
	require.True(t, isOpenAIUsageProbeAuthError(err))
	require.Contains(t, err.Error(), "workspace forbidden")
}

func TestBuildOpenAIUsageProbePaymentRequiredErrorIncludesUpstreamCode(t *testing.T) {
	t.Parallel()

	err := buildOpenAIUsageProbePaymentRequiredError([]byte(`{"code":"deactivated_workspace"}`))
	require.Error(t, err)
	require.True(t, errors.Is(err, errOpenAIUsageProbePaymentRequired))
	require.True(t, isOpenAIUsageProbePaymentRequiredError(err))
	require.Contains(t, err.Error(), "deactivated_workspace")
}

func TestAccountUsageService_HandleOpenAIUsageProbePaymentRequiredMarksError(t *testing.T) {
	t.Parallel()

	repo := &accountUsageCodexProbeRepo{}
	svc := &AccountUsageService{accountRepo: repo}
	account := &Account{ID: 903, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive}
	body := []byte(`{"code":"deactivated_workspace"}`)

	svc.handleOpenAIUsageProbePaymentRequired(context.Background(), account, body, nil)

	require.Equal(t, int64(903), repo.errorID)
	require.Equal(t, StatusError, account.Status)
	require.Contains(t, repo.errorMessage, "Workspace deactivated (402)")
	require.Equal(t, repo.errorMessage, account.ErrorMessage)
}

func TestAccountUsageService_HandleOpenAIUsageProbeUnauthorizedFallbackPreservesAuthMarker(t *testing.T) {
	t.Parallel()

	repo := &accountUsageCodexProbeRepo{}
	svc := &AccountUsageService{accountRepo: repo}
	account := &Account{ID: 902, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive}

	svc.handleOpenAIUsageProbeUnauthorized(context.Background(), account, nil, fmt.Errorf("openai codex probe returned status 401"))

	require.Equal(t, int64(902), repo.errorID)
	require.Contains(t, repo.errorMessage, "Unauthorized (401)")
}

func TestAccountUsageService_GetUsage_ErrorAccountWithoutCacheReturnsEmptyUsage(t *testing.T) {
	t.Parallel()

	repo := &accountUsageCodexProbeRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{{
		ID:           902,
		Platform:     PlatformOpenAI,
		Type:         AccountTypeOAuth,
		Status:       StatusError,
		ErrorMessage: "unauthenticated",
	}}}}
	svc := &AccountUsageService{accountRepo: repo}

	usage, err := svc.GetUsage(context.Background(), 902, true)
	require.NoError(t, err)
	require.NotNil(t, usage)
	require.Empty(t, usage.ErrorCode)
	require.Empty(t, usage.Error)
	require.Equal(t, "passive", usage.Source)
	require.Nil(t, usage.UpdatedAt)
	require.Nil(t, usage.FiveHour)
	require.Nil(t, usage.SevenDay)
	require.Zero(t, repo.errorID, "强制刷新异常账号也不应探测上游或写入错误")
	require.Zero(t, repo.clearErrorCalls, "无缓存时返回默认用量，不应清理账号错误状态")
	require.Equal(t, StatusError, repo.accounts[0].Status)
	require.Equal(t, "unauthenticated", repo.accounts[0].ErrorMessage)
}

// 已加载账号入口仍可主动刷新，与账号列表的异常账号只读缓存入口分开覆盖。
func TestAccountUsageService_GetUsage_DoesNotClearRecoverableErrorOnDegradedOpenAIUsage(t *testing.T) {
	t.Parallel()

	repo := &accountUsageCodexProbeRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{{
		ID:           902,
		Platform:     PlatformOpenAI,
		Type:         AccountTypeOAuth,
		Status:       StatusError,
		ErrorMessage: "unauthenticated",
	}}}}
	svc := &AccountUsageService{accountRepo: repo}

	usage, err := svc.GetUsageForAccount(context.Background(), &repo.accounts[0], true)
	require.NoError(t, err)
	require.NotNil(t, usage)
	require.Equal(t, errorCodeQuotaRefreshFailed, usage.ErrorCode)
	require.NotEmpty(t, usage.Error)
	require.Equal(t, "passive", usage.Source)
	require.Nil(t, usage.UpdatedAt)
	require.Zero(t, repo.clearErrorCalls, "降级 usage 返回不应清理账号错误状态")
	require.Equal(t, StatusError, repo.accounts[0].Status)
	require.Equal(t, "unauthenticated", repo.accounts[0].ErrorMessage)
}

func TestAccountUsageService_GetUsage_ErrorAccountReturnsSnapshotWithoutClearingError(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	repo := &accountUsageCodexProbeRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{{
		ID:           903,
		Platform:     PlatformOpenAI,
		Type:         AccountTypeOAuth,
		Status:       StatusError,
		ErrorMessage: "unauthenticated",
		Extra: map[string]any{
			"openai_oauth_responses_websockets_v2_enabled": true,
			"codex_usage_updated_at":                       now.Format(time.RFC3339),
			"codex_5h_used_percent":                        12.0,
			"codex_5h_reset_at":                            now.Add(2 * time.Hour).Format(time.RFC3339),
			"codex_7d_used_percent":                        34.0,
			"codex_7d_reset_at":                            now.Add(24 * time.Hour).Format(time.RFC3339),
		},
	}}}}
	svc := &AccountUsageService{accountRepo: repo}

	usage, err := svc.GetUsage(context.Background(), 903, false)
	require.NoError(t, err)
	require.NotNil(t, usage)
	require.Empty(t, usage.ErrorCode)
	require.Empty(t, usage.Error)
	require.NotNil(t, usage.FiveHour)
	require.NotNil(t, usage.SevenDay)
	require.Equal(t, 12.0, usage.FiveHour.Utilization)
	require.Equal(t, 34.0, usage.SevenDay.Utilization)
	require.Zero(t, repo.clearErrorCalls)
	require.Zero(t, repo.errorID)
	require.Equal(t, StatusError, repo.accounts[0].Status)
	require.Equal(t, "unauthenticated", repo.accounts[0].ErrorMessage)
}

func TestAccountUsageService_GetUsage_OpenAIForbiddenStatusReturnsSnapshot(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	repo := &accountUsageCodexProbeRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{{
		ID:           904,
		Platform:     PlatformOpenAI,
		Type:         AccountTypeOAuth,
		Status:       StatusError,
		ErrorMessage: "Access forbidden (403): workspace forbidden",
		Extra: map[string]any{
			"openai_oauth_responses_websockets_v2_enabled": true,
			"codex_usage_updated_at":                       now.Format(time.RFC3339),
			"codex_5h_used_percent":                        12.0,
			"codex_5h_reset_at":                            now.Add(2 * time.Hour).Format(time.RFC3339),
			"codex_7d_used_percent":                        34.0,
			"codex_7d_reset_at":                            now.Add(24 * time.Hour).Format(time.RFC3339),
		},
	}}}}
	svc := &AccountUsageService{accountRepo: repo}

	usage, err := svc.GetUsage(context.Background(), 904, false)
	require.NoError(t, err)
	require.NotNil(t, usage)
	require.False(t, usage.IsForbidden)
	require.Empty(t, usage.ErrorCode)
	require.Empty(t, usage.Error)
	require.False(t, usage.NeedsReauth)
	require.Empty(t, usage.ForbiddenReason)
	require.NotNil(t, usage.FiveHour)
	require.NotNil(t, usage.SevenDay)
	require.Equal(t, 12.0, usage.FiveHour.Utilization)
	require.Equal(t, 34.0, usage.SevenDay.Utilization)
	require.Zero(t, repo.clearErrorCalls)
	require.Zero(t, repo.errorID)
	require.Equal(t, StatusError, repo.accounts[0].Status)
	require.Equal(t, "Access forbidden (403): workspace forbidden", repo.accounts[0].ErrorMessage)
}

func TestAccountUsageService_GetUsage_OpenAIPaymentRequiredStatusReturnsSnapshot(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	repo := &accountUsageCodexProbeRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{{
		ID:           905,
		Platform:     PlatformOpenAI,
		Type:         AccountTypeOAuth,
		Status:       StatusError,
		ErrorMessage: "Workspace deactivated (402): workspace has been deactivated",
		Extra: map[string]any{
			"openai_oauth_responses_websockets_v2_enabled": true,
			"codex_usage_updated_at":                       now.Format(time.RFC3339),
			"codex_5h_used_percent":                        12.0,
			"codex_5h_reset_at":                            now.Add(2 * time.Hour).Format(time.RFC3339),
			"codex_7d_used_percent":                        34.0,
			"codex_7d_reset_at":                            now.Add(24 * time.Hour).Format(time.RFC3339),
		},
	}}}}
	svc := &AccountUsageService{accountRepo: repo}

	usage, err := svc.GetUsage(context.Background(), 905, false)
	require.NoError(t, err)
	require.NotNil(t, usage)
	require.Empty(t, usage.ErrorCode)
	require.Empty(t, usage.Error)
	require.False(t, usage.NeedsReauth)
	require.False(t, usage.IsForbidden)
	require.NotNil(t, usage.FiveHour)
	require.NotNil(t, usage.SevenDay)
	require.Equal(t, 12.0, usage.FiveHour.Utilization)
	require.Equal(t, 34.0, usage.SevenDay.Utilization)
	require.Zero(t, repo.clearErrorCalls)
	require.Zero(t, repo.errorID)
	require.Equal(t, StatusError, repo.accounts[0].Status)
	require.Equal(t, "Workspace deactivated (402): workspace has been deactivated", repo.accounts[0].ErrorMessage)
}

// 后台已加载账号入口保留探测及错误恢复行为，账号列表入口则只读异常账号缓存。
func TestAccountUsageService_GetUsageForAccount_OpenAIErrorRecovery(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name          string
		message       string
		snapshot      bool
		wantCode      string
		wantClear     bool
		wantForbidden bool
	}{
		{name: "degraded usage preserves recoverable error", message: "unauthenticated", wantCode: errorCodeQuotaRefreshFailed},
		{name: "healthy usage clears recoverable error", message: "unauthenticated", snapshot: true, wantClear: true},
		{name: "forbidden status remains visible", message: "Access forbidden (403): workspace forbidden", snapshot: true, wantCode: errorCodeForbidden, wantForbidden: true},
		{name: "payment required remains permanent", message: "Workspace deactivated (402): workspace has been deactivated", snapshot: true, wantCode: errorCodeForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now().UTC()
			account := Account{ID: 910, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusError, ErrorMessage: tc.message}
			if tc.snapshot {
				account.Extra = map[string]any{
					"openai_oauth_responses_websockets_v2_enabled": true,
					"codex_usage_updated_at":                       now.Format(time.RFC3339),
					"codex_5h_used_percent":                        12.0,
					"codex_5h_reset_at":                            now.Add(2 * time.Hour).Format(time.RFC3339),
					"codex_7d_used_percent":                        34.0,
					"codex_7d_reset_at":                            now.Add(24 * time.Hour).Format(time.RFC3339),
				}
			}
			repo := &accountUsageCodexProbeRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{account}}}
			svc := &AccountUsageService{accountRepo: repo}
			usage, err := svc.GetUsageForAccount(context.Background(), &account, !tc.snapshot)
			require.NoError(t, err)
			require.NotNil(t, usage)
			require.Equal(t, tc.wantCode, usage.ErrorCode)
			require.Equal(t, tc.wantForbidden, usage.IsForbidden)
			require.False(t, usage.NeedsReauth)
			if tc.wantForbidden {
				require.Contains(t, usage.ForbiddenReason, "workspace forbidden")
			}
			if tc.wantClear {
				require.Empty(t, usage.Error)
				require.Equal(t, 1, repo.clearErrorCalls)
				require.Equal(t, account.ID, repo.clearErrorID)
				require.Equal(t, StatusActive, account.Status)
				require.Empty(t, account.ErrorMessage)
			} else {
				require.Zero(t, repo.clearErrorCalls)
				require.Equal(t, StatusError, account.Status)
				require.Equal(t, tc.message, account.ErrorMessage)
			}
		})
	}
}

func TestAccountUsageService_GetUsage_ActiveOpenAIAccountStillReportsDegradedProbe(t *testing.T) {
	t.Parallel()

	repo := &accountUsageCodexProbeRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{{
		ID: 912, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive,
	}}}}
	svc := &AccountUsageService{accountRepo: repo}
	usage, err := svc.GetUsage(context.Background(), 912, true)
	require.NoError(t, err)
	require.NotNil(t, usage)
	require.Equal(t, errorCodeQuotaRefreshFailed, usage.ErrorCode)
	require.NotEmpty(t, usage.Error)
	require.Equal(t, "passive", usage.Source)
	require.Nil(t, usage.UpdatedAt)
	require.Zero(t, repo.clearErrorCalls)
}

// Web refresh records independent product-limit and WHAM observations. Check
// their contents without coupling the fixture to their persistence order.
func requireWebUsageSnapshots(t *testing.T, repo *accountUsageCodexProbeRepo) map[string]any {
	t.Helper()
	var productUpdates map[string]any
	creditObservations := 0
	for i := 0; i < 2; i++ {
		select {
		case updates := <-repo.updateExtraCh:
			if _, exists := updates[openaiQuotaCreditsKey]; exists {
				credits, ok := updates[openaiQuotaCreditsKey].(openAICreditsSnapshot)
				require.True(t, ok, "full WHAM responses persist the canonical credit observation")
				require.Nil(t, credits.Credits, "an absent balance invalidates the previous observation")
				require.Positive(t, credits.FetchedAt)
				require.NotContains(t, updates, "chatgpt_init_updated_at", "product limits and WHAM credits remain separate")
				creditObservations++
			} else {
				require.Nil(t, productUpdates, "product limits are persisted once")
				require.NotEmpty(t, updates["chatgpt_init_updated_at"])
				productUpdates = updates
			}
		case <-time.After(time.Second):
			t.Fatal("expected both product-limit and WHAM observations to be persisted")
		}
	}
	require.Equal(t, 1, creditObservations)
	require.NotNil(t, productUpdates)
	require.Equal(t, 2, repo.updateExtraCalls, "one product-limit write and one WHAM write")
	require.Empty(t, repo.updateExtraCh)
	return productUpdates
}

func TestAccountUsageService_GetUsage_OpenAILoginWithoutInitQueriesAndPersistsUsage(t *testing.T) {
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/backend-api/conversation/init", r.Header.Get("X-Openai-Target-Path"))
		require.Contains(t, r.Header.Get("Authorization"), "Bearer login-access-token")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(chatgptInitSampleBody))
	}))
	defer server.Close()
	restore := openAIChatGPTConversationInitURLForTest(server.URL + "/backend-api/conversation/init")
	defer restore()

	repo := &accountUsageCodexProbeRepo{
		// Web refresh persists ChatGPT product limits and the WHAM credit observation.
		updateExtraCh: make(chan map[string]any, 2),
		stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{{
			ID:       906,
			Platform: PlatformOpenAI,
			Type:     openAILoginAccountType,
			Credentials: map[string]any{
				"access_token": "login-access-token",
				"session": map[string]any{
					"cookie_header": "secret=session",
				},
			},
			Extra: map[string]any{
				"openai_device_id":  "device-1",
				"openai_session_id": "session-1",
			},
		}}},
	}
	stubWebCodexProbe(t)
	svc := &AccountUsageService{accountRepo: repo, cache: NewUsageCache()}

	usage, err := svc.GetUsage(context.Background(), 906, false)
	require.NoError(t, err)
	require.NotNil(t, usage)
	require.Equal(t, 1, requestCount)
	require.Empty(t, usage.ErrorCode)
	require.Empty(t, usage.Error)
	require.NotNil(t, usage.OpenAIChatGPTInitUpdatedAt)
	require.NotNil(t, usage.OpenAICreditsSnapshot)
	require.Nil(t, usage.OpenAICreditsSnapshot.Credits)
	require.Positive(t, usage.OpenAICreditsSnapshot.FetchedAt)
	require.NotNil(t, usage.OpenAIImageGen)
	require.NotNil(t, usage.OpenAIFileUpload)
	require.Equal(t, "usage", usage.UpdateMethod)
	require.Zero(t, repo.errorID, "OpenAI Web usage 不应触发 OpenAI OAuth probe/refresh token 错误写入")

	updates := requireWebUsageSnapshots(t, repo)
	require.Equal(t, 5.0, updates["chatgpt_limits_image_gen_remaining"])
	persisted, err := repo.GetByID(context.Background(), 906)
	require.NoError(t, err)
	require.NotNil(t, persisted.ChatGPTFreeInitUpdatedAt())
	require.Equal(t, 5.0, persisted.Extra["chatgpt_limits_image_gen_remaining"])
}

func TestAccountUsageService_OpenAIWebConcurrentInitialSingleAndBatchQueriesShareProbe(t *testing.T) {
	var requestCount atomic.Int32
	probeStarted := make(chan struct{})
	releaseProbe := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if requestCount.Add(1) == 1 {
			close(probeStarted)
		}
		<-releaseProbe
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(chatgptInitSampleBody))
	}))
	defer server.Close()
	restore := openAIChatGPTConversationInitURLForTest(server.URL + "/backend-api/conversation/init")
	defer restore()

	repo := &snapshotUpdateAccountRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{{
		ID:          911,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeWeb,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{
			"access_token": "login-access-token",
			"session": map[string]any{
				"cookie_header": "secret=session",
			},
		},
		Extra: map[string]any{
			"openai_device_id":  "device-1",
			"openai_session_id": "session-1",
		},
	}}}}
	stubWebCodexProbe(t)
	svc := &AccountUsageService{accountRepo: repo, cache: NewUsageCache()}

	var wg sync.WaitGroup
	wg.Add(2)
	var singleUsage *UsageInfo
	var singleErr error
	var batchUsage map[int64]*UsageInfo
	var batchErrors map[int64]string
	var batchErr error
	go func() {
		defer wg.Done()
		singleUsage, singleErr = svc.GetUsage(context.Background(), 911, false)
	}()
	<-probeStarted
	go func() {
		defer wg.Done()
		batchUsage, batchErrors, batchErr = svc.GetUsageBatch(context.Background(), []int64{911}, false)
	}()
	close(releaseProbe)
	wg.Wait()

	require.NoError(t, singleErr)
	require.NoError(t, batchErr)
	require.Equal(t, int32(1), requestCount.Load())
	require.NotNil(t, singleUsage)
	require.NotNil(t, singleUsage.OpenAIImageGen)
	require.Empty(t, batchErrors[911])
	require.NotNil(t, batchUsage[911])
	require.NotNil(t, batchUsage[911].OpenAIImageGen)
}

func TestAccountUsageService_OpenAIWebConcurrentForceAndNonForceShareInFlightProbe(t *testing.T) {
	t.Run("non-force starts first", func(t *testing.T) {
		testOpenAIWebConcurrentRefreshesShareProbe(t, false, true)
	})
	t.Run("force starts first", func(t *testing.T) {
		testOpenAIWebConcurrentRefreshesShareProbe(t, true, false)
	})
}

func TestAccountUsageService_OpenAIWebConcurrentForceRefreshesShareInFlightProbe(t *testing.T) {
	testOpenAIWebConcurrentRefreshesShareProbe(t, true, true)
}

type webUsageFlightWaitContext struct {
	context.Context
	entered chan struct{}
	once    sync.Once
}

func (c *webUsageFlightWaitContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.entered) })
	return c.Context.Done()
}

func testOpenAIWebConcurrentRefreshesShareProbe(t *testing.T, firstForce, secondForce bool) {
	t.Helper()
	var requestCount atomic.Int32
	probeStarted := make(chan struct{})
	releaseProbe := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if requestCount.Add(1) == 1 {
			close(probeStarted)
		}
		<-releaseProbe
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(chatgptInitSampleBody))
	}))
	defer server.Close()
	restore := openAIChatGPTConversationInitURLForTest(server.URL + "/backend-api/conversation/init")
	defer restore()

	repo := &snapshotUpdateAccountRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{{
		ID:          914,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeWeb,
		Credentials: map[string]any{"access_token": "login-access-token"},
		Extra: map[string]any{
			"openai_device_id":  "device-1",
			"openai_session_id": "session-1",
		},
	}}}}
	stubWebCodexProbe(t)
	svc := &AccountUsageService{accountRepo: repo, cache: NewUsageCache()}

	account, err := repo.GetByID(context.Background(), 914)
	require.NoError(t, err)
	var wg sync.WaitGroup
	wg.Add(2)
	results := make([]map[string]any, 2)
	errs := make([]error, 2)
	go func() {
		defer wg.Done()
		results[0], errs[0] = svc.refreshCoordinatedChatGPTFreeLoginUsage(context.Background(), account, firstForce)
	}()
	<-probeStarted
	waiter := &webUsageFlightWaitContext{Context: context.Background(), entered: make(chan struct{})}
	go func() {
		defer wg.Done()
		results[1], errs[1] = svc.refreshCoordinatedChatGPTFreeLoginUsage(waiter, account, secondForce)
	}()
	select {
	case <-waiter.entered:
	case <-time.After(time.Second):
		close(releaseProbe)
		t.Fatal("second product request did not join the existing flight")
	}
	close(releaseProbe)
	wg.Wait()

	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	require.Equal(t, int32(1), requestCount.Load())
	require.Equal(t, results[0], results[1])
	require.Equal(t, 5.0, results[0]["chatgpt_limits_image_gen_remaining"])
}

func TestAccountUsageService_OpenAIWebForceRefreshBypassesInitialReuse(t *testing.T) {
	var requestCount atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requestCount.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(chatgptInitSampleBody))
	}))
	defer server.Close()
	restore := openAIChatGPTConversationInitURLForTest(server.URL + "/backend-api/conversation/init")
	defer restore()

	repo := &accountUsageCodexProbeRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{{
		ID:          912,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeWeb,
		Credentials: map[string]any{"access_token": "login-access-token"},
		Extra: map[string]any{
			"openai_device_id":  "device-1",
			"openai_session_id": "session-1",
		},
	}}}}
	stubWebCodexProbe(t)
	svc := &AccountUsageService{accountRepo: repo, cache: NewUsageCache()}

	_, err := svc.GetUsage(context.Background(), 912, false)
	require.NoError(t, err)
	_, err = svc.GetUsage(context.Background(), 912, true)
	require.NoError(t, err)
	require.Equal(t, int32(2), requestCount.Load())
}

func TestAccountUsageService_OpenAIWebInitialUsageCacheExpiresActivelyWithoutDeletingReplacement(t *testing.T) {
	cache := NewUsageCache()
	cache.openAIWebInitialUsageTTL = 20 * time.Millisecond
	svc := &AccountUsageService{cache: cache}

	svc.storeOpenAIWebInitialUsage(915, map[string]any{"generation": "old"})
	oldRaw, ok := cache.openAIWebInitialUsageCache.Load(int64(915))
	require.True(t, ok)
	oldEntry := oldRaw.(*openAIWebInitialUsageCache)

	cache.openAIWebInitialUsageTTL = 100 * time.Millisecond
	svc.storeOpenAIWebInitialUsage(915, map[string]any{"generation": "new"})
	time.Sleep(40 * time.Millisecond)

	currentRaw, ok := cache.openAIWebInitialUsageCache.Load(int64(915))
	require.True(t, ok, "old entry cleanup must not delete a replacement")
	require.NotSame(t, oldEntry, currentRaw)
	updates, ok := svc.loadOpenAIWebInitialUsage(915)
	require.True(t, ok)
	require.Equal(t, "new", updates["generation"])

	require.Eventually(t, func() bool {
		_, exists := cache.openAIWebInitialUsageCache.Load(int64(915))
		return !exists
	}, time.Second, 10*time.Millisecond, "replacement entry should be actively removed at expiry")
}

func TestAccountUsageService_OpenAIWebInitialFailureImmediatelyRetriesProbe(t *testing.T) {
	var requestCount atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if requestCount.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"detail":"rate limited"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(chatgptInitSampleBody))
	}))
	defer server.Close()
	restore := openAIChatGPTConversationInitURLForTest(server.URL + "/backend-api/conversation/init")
	defer restore()

	repo := &accountUsageCodexProbeRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{{
		ID:          916,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeWeb,
		Credentials: map[string]any{"access_token": "login-access-token"},
		Extra: map[string]any{
			"openai_device_id":  "device-1",
			"openai_session_id": "session-1",
		},
	}}}}
	stubWebCodexProbe(t)
	svc := &AccountUsageService{accountRepo: repo, cache: NewUsageCache()}

	first, err := svc.GetUsage(context.Background(), 916, false)
	require.NoError(t, err)
	require.Equal(t, "OPENAI_WEB_USAGE_REFRESH_FAILED", first.ErrorCode)
	second, err := svc.GetUsage(context.Background(), 916, false)
	require.NoError(t, err)
	require.Empty(t, second.ErrorCode)
	require.NotNil(t, second.OpenAIImageGen)
	require.Equal(t, int32(2), requestCount.Load())
}

func TestAccountUsageService_GetUsage_ErrorOpenAIWebWithoutSnapshotDoesNotProbe(t *testing.T) {
	var requestCount atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requestCount.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	restore := openAIChatGPTConversationInitURLForTest(server.URL + "/backend-api/conversation/init")
	defer restore()

	repo := &accountUsageCodexProbeRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{{
		ID: 919, Platform: PlatformOpenAI, Type: AccountTypeWeb,
		Status: StatusError, ErrorMessage: "unauthenticated",
		Credentials: map[string]any{"access_token": "login-access-token"},
	}}}}
	stubWebCodexProbe(t)
	svc := &AccountUsageService{accountRepo: repo, cache: NewUsageCache()}

	for _, force := range []bool{false, true} {
		usage, err := svc.GetUsage(context.Background(), 919, force)
		require.NoError(t, err)
		require.NotNil(t, usage)
		require.Nil(t, usage.OpenAIChatGPTInitUpdatedAt)
		require.Nil(t, usage.OpenAIImageGen)
		require.Nil(t, usage.OpenAIFileUpload)
		require.Empty(t, usage.Error)
	}
	require.Zero(t, requestCount.Load())
	require.Zero(t, repo.clearErrorCalls)
	require.Equal(t, StatusError, repo.accounts[0].Status)
}

func TestAccountUsageService_GetUsage_OpenAIWebExistingSnapshotDoesNotProbeWithoutForce(t *testing.T) {
	var requestCount atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requestCount.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	restore := openAIChatGPTConversationInitURLForTest(server.URL + "/backend-api/conversation/init")
	defer restore()

	repo := &accountUsageCodexProbeRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{{
		ID:          913,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeWeb,
		Credentials: map[string]any{"access_token": "login-access-token"},
		Extra: map[string]any{
			"chatgpt_init_updated_at":            time.Now().UTC().Format(time.RFC3339),
			"chatgpt_limits_image_gen_remaining": 4.0,
		},
	}}}}
	stubWebCodexProbe(t)
	svc := &AccountUsageService{accountRepo: repo, cache: NewUsageCache()}

	usage, err := svc.GetUsage(context.Background(), 913, false)
	require.NoError(t, err)
	require.NotNil(t, usage)
	require.Equal(t, int32(0), requestCount.Load())
	require.NotNil(t, usage.OpenAIImageGen)
}

func TestAccountUsageService_GetUsage_OpenAILoginForceRefreshProbesChatGPTInit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/backend-api/conversation/init", r.Header.Get("X-Openai-Target-Path"))
		require.Contains(t, r.Header.Get("Authorization"), "Bearer login-access-token")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(chatgptInitSampleBody))
	}))
	defer server.Close()
	restore := openAIChatGPTConversationInitURLForTest(server.URL + "/backend-api/conversation/init")
	defer restore()

	repo := &accountUsageCodexProbeRepo{
		// Web refresh persists ChatGPT product limits and the WHAM credit observation.
		updateExtraCh: make(chan map[string]any, 2),
		stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{{
			ID:       906,
			Platform: PlatformOpenAI,
			Type:     openAILoginAccountType,
			Credentials: map[string]any{
				"access_token": "login-access-token",
				"session": map[string]any{
					"cookie_header": "secret=session",
				},
			},
			Extra: map[string]any{
				"openai_device_id":  "device-1",
				"openai_session_id": "session-1",
			},
		}}},
	}
	stubWebCodexProbe(t)
	svc := &AccountUsageService{accountRepo: repo, cache: NewUsageCache()}

	usage, err := svc.GetUsage(context.Background(), 906, true)
	require.NoError(t, err)
	require.NotNil(t, usage)
	require.NotNil(t, usage.OpenAIChatGPTInitUpdatedAt)
	require.NotNil(t, usage.OpenAICreditsSnapshot)
	require.Nil(t, usage.OpenAICreditsSnapshot.Credits)
	require.Positive(t, usage.OpenAICreditsSnapshot.FetchedAt)
	require.NotNil(t, usage.OpenAIImageGen)
	require.NotNil(t, usage.OpenAIFileUpload)
	body, err := json.Marshal(usage)
	require.NoError(t, err)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(body, &payload))
	require.Equal(t, float64(5), payload["openai_image_gen"].(map[string]any)["remaining_requests"])
	require.Equal(t, float64(0), payload["openai_file_upload"].(map[string]any)["remaining_requests"])
	require.Empty(t, usage.Error)

	updates := requireWebUsageSnapshots(t, repo)
	require.Equal(t, 5.0, updates["chatgpt_limits_image_gen_remaining"])
}

func TestAccountUsageService_GetUsage_OpenAILoginWithoutHistoryMissingAccessTokenReturnsUsageError(t *testing.T) {
	repo := &accountUsageCodexProbeRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{{
		ID:          910,
		Platform:    PlatformOpenAI,
		Type:        openAILoginAccountType,
		Credentials: map[string]any{},
		Extra: map[string]any{
			"openai_device_id":  "device-1",
			"openai_session_id": "session-1",
		},
	}}}}
	stubWebCodexProbe(t)
	svc := &AccountUsageService{accountRepo: repo, cache: NewUsageCache()}

	usage, err := svc.GetUsage(context.Background(), 910, false)
	require.NoError(t, err)
	require.NotNil(t, usage)
	require.Equal(t, "OPENAI_WEB_USAGE_REFRESH_FAILED", usage.ErrorCode)
	require.Equal(t, "failed to refresh OpenAI Web usage", usage.Error)
	require.Nil(t, usage.OpenAIChatGPTInitUpdatedAt)
	require.Nil(t, usage.OpenAIImageGen)
	require.Nil(t, usage.OpenAIFileUpload)
}

func TestOpenAIUsage_LoginRefreshPreserveBlockedLimitWhenOnlyLimitsProgress(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/backend-api/conversation/init", r.Header.Get("X-Openai-Target-Path"))
		require.Contains(t, r.Header.Get("Authorization"), "Bearer login-access-token")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"type":"conversation_detail_metadata",
			"limits_progress":[
				{"feature_name":"image_gen","remaining":9,"reset_after":"2030-01-01T00:00:00Z"}
			]
		}`))
	}))
	defer server.Close()
	restore := openAIChatGPTConversationInitURLForTest(server.URL + "/backend-api/conversation/init")
	defer restore()

	repo := &accountUsageCodexProbeRepo{
		// Web refresh persists ChatGPT product limits and the WHAM credit observation.
		updateExtraCh: make(chan map[string]any, 2),
		stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{{
			ID:       909,
			Platform: PlatformOpenAI,
			Type:     openAILoginAccountType,
			Credentials: map[string]any{
				"access_token": "login-access-token",
				"session": map[string]any{
					"cookie_header": "secret=session",
				},
			},
			Extra: map[string]any{
				"openai_device_id":                    "device-1",
				"openai_session_id":                   "session-1",
				"chatgpt_init_updated_at":             time.Now().Add(-time.Hour).UTC().Format(time.RFC3339),
				"chatgpt_blocked_image_gen_limit":     10.0,
				"chatgpt_blocked_image_gen_resets_at": "2030-01-01T00:00:00Z",
				"chatgpt_limits_image_gen_remaining":  2.0,
			},
		}}},
	}
	stubWebCodexProbe(t)
	svc := &AccountUsageService{accountRepo: repo, cache: NewUsageCache()}

	usage, err := svc.GetUsage(context.Background(), 909, true)
	require.NoError(t, err)
	require.NotNil(t, usage)
	require.Empty(t, usage.Error)
	require.Empty(t, usage.ErrorCode)
	require.NotNil(t, usage.OpenAIImageGen)
	require.Equal(t, int64(10), usage.OpenAIImageGen.LimitRequests)
	require.Equal(t, int64(1), usage.OpenAIImageGen.UsedRequests)
	require.Equal(t, float64(10), usage.OpenAIImageGen.Utilization)
	refreshedAccount, err := repo.GetByID(context.Background(), 909)
	require.NoError(t, err)
	require.False(t, refreshedAccount.IsChatGPTFreeFeatureExhausted("image_gen", time.Date(2029, 12, 31, 0, 0, 0, 0, time.UTC)))

	updates := requireWebUsageSnapshots(t, repo)
	require.Equal(t, 9.0, updates["chatgpt_limits_image_gen_remaining"])
	require.Equal(t, "2030-01-01T00:00:00Z", updates["chatgpt_limits_image_gen_reset_at"])
	require.NotContains(t, updates, "chatgpt_blocked_image_gen_limit")
	require.NotContains(t, updates, "chatgpt_blocked_image_gen_resets_at")
	require.Nil(t, updates["chatgpt_blocked_image_gen_title"])
	require.Nil(t, updates["chatgpt_blocked_image_gen_description"])
	require.Equal(t, false, updates["chatgpt_blocked_image_gen_active"])
}

func TestAccountUsageService_OpenAILoginWHAMRequiresTokenAndResponsesIsBlocked(t *testing.T) {
	t.Parallel()

	svc := &AccountUsageService{}
	account := &Account{
		ID:       908,
		Platform: PlatformOpenAI,
		Type:     openAILoginAccountType,
		Credentials: map[string]any{
			"session": map[string]any{"cookie_header": "secret=session"},
		},
	}

	updates, resetAt, err := svc.probeOpenAICodexSnapshotViaWham(context.Background(), account)
	require.ErrorContains(t, err, "no access token")
	require.Nil(t, updates)
	require.Nil(t, resetAt)

	updates, resetAt, err = svc.probeOpenAICodexSnapshotViaResponses(context.Background(), account)
	require.NoError(t, err)
	require.Nil(t, updates)
	require.Nil(t, resetAt)
}

func TestAccountUsageService_GetPassiveUsage_OpenAILoginWithoutInitShowsPendingUsage(t *testing.T) {
	t.Parallel()

	repo := &accountUsageCodexProbeRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{{
		ID:       907,
		Platform: PlatformOpenAI,
		Type:     openAILoginAccountType,
		Credentials: map[string]any{
			"session": map[string]any{"cookie_header": "secret=session"},
		},
	}}}}
	svc := &AccountUsageService{accountRepo: repo}

	usage, err := svc.GetPassiveUsage(context.Background(), 907)
	require.NoError(t, err)
	require.NotNil(t, usage)
	require.Empty(t, usage.ErrorCode)
	require.Empty(t, usage.Error)
	require.Nil(t, usage.FiveHour)
	require.Nil(t, usage.SevenDay)
	require.Nil(t, usage.OpenAIImageGen)
	require.Nil(t, usage.OpenAIFileUpload)
}

func TestAccountCanGetUsageExcludesOpenAILogin(t *testing.T) {
	t.Parallel()

	require.True(t, (&Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth}).CanGetUsage())
	require.False(t, (&Account{Platform: PlatformOpenAI, Type: openAILoginAccountType}).CanGetUsage())
}

func TestBuildCodexUsageProgressFromExtra_ZerosExpiredWindow(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 3, 16, 12, 0, 0, 0, time.UTC)

	t.Run("expired 5h window zeroes utilization", func(t *testing.T) {
		extra := map[string]any{
			"codex_5h_used_percent": 42.0,
			"codex_5h_reset_at":     "2026-03-16T10:00:00Z", // 2h ago
		}
		progress := buildCodexUsageProgressFromExtra(extra, "5h", now)
		if progress == nil {
			t.Fatal("expected non-nil progress")
		}
		if progress.Utilization != 0 {
			t.Fatalf("expected Utilization=0 for expired window, got %v", progress.Utilization)
		}
		if progress.RemainingSeconds != 0 {
			t.Fatalf("expected RemainingSeconds=0, got %v", progress.RemainingSeconds)
		}
	})

	t.Run("active 5h window keeps utilization", func(t *testing.T) {
		resetAt := now.Add(2 * time.Hour).Format(time.RFC3339)
		extra := map[string]any{
			"codex_5h_used_percent": 42.0,
			"codex_5h_reset_at":     resetAt,
		}
		progress := buildCodexUsageProgressFromExtra(extra, "5h", now)
		if progress == nil {
			t.Fatal("expected non-nil progress")
		}
		if progress.Utilization != 42.0 {
			t.Fatalf("expected Utilization=42, got %v", progress.Utilization)
		}
	})

	t.Run("expired 7d window zeroes utilization", func(t *testing.T) {
		extra := map[string]any{
			"codex_7d_used_percent": 88.0,
			"codex_7d_reset_at":     "2026-03-15T00:00:00Z", // yesterday
		}
		progress := buildCodexUsageProgressFromExtra(extra, "7d", now)
		if progress == nil {
			t.Fatal("expected non-nil progress")
		}
		if progress.Utilization != 0 {
			t.Fatalf("expected Utilization=0 for expired 7d window, got %v", progress.Utilization)
		}
	})
}

func TestGetUsage_ChatGPTFreeLogin_WithInitExtra(t *testing.T) {
	t.Parallel()

	account := &Account{
		ID:       200,
		Platform: PlatformOpenAI,
		Type:     AccountTypeWeb,
		Extra: map[string]any{
			"chatgpt_init_updated_at":               "2026-05-10T04:48:00Z",
			"chatgpt_limits_image_gen_remaining":    5.0,
			"chatgpt_limits_image_gen_reset_at":     "2026-05-11T04:49:45.268314Z",
			"chatgpt_limits_file_upload_remaining":  0.0,
			"chatgpt_limits_file_upload_reset_at":   "2026-05-10T05:46:48.268279Z",
			"chatgpt_blocked_file_upload_resets_at": "2026-05-10T05:46:48.275985Z",
			"chatgpt_blocked_file_upload_limit":     3.0,
			"chatgpt_blocked_file_upload_title":     "你的上传限额已用尽",
		},
	}
	svc := &AccountUsageService{}
	info := svc.buildChatGPTFreeLoginUsage(account)
	require.NotNil(t, info)
	require.Equal(t, "passive", info.Source)
	require.NotNil(t, info.OpenAIChatGPTInitUpdatedAt)

	require.NotNil(t, info.OpenAIFileUpload)
	require.Equal(t, float64(100), info.OpenAIFileUpload.Utilization)
	require.Equal(t, int64(3), info.OpenAIFileUpload.LimitRequests)
	require.Equal(t, int64(3), info.OpenAIFileUpload.UsedRequests)
	require.NotNil(t, info.OpenAIFileUpload.RemainingRequests)
	require.Equal(t, float64(0), *info.OpenAIFileUpload.RemainingRequests)

	require.NotNil(t, info.OpenAIImageGen)
	// image_gen 没有 limit 字段，Utilization 降级为 0，但仍保留上游 remaining 次数。
	require.Equal(t, float64(0), info.OpenAIImageGen.Utilization)
	require.NotNil(t, info.OpenAIImageGen.RemainingRequests)
	require.Equal(t, float64(5), *info.OpenAIImageGen.RemainingRequests)
	require.NotNil(t, info.OpenAIImageGen.ResetsAt)
}

func TestGetUsage_ChatGPTFreeLogin_BlockedWithoutRemainingShowsExhausted(t *testing.T) {
	now := time.Now().UTC()
	resetAt := now.Add(time.Hour)
	account := &Account{
		ID:       202,
		Platform: PlatformOpenAI,
		Type:     AccountTypeWeb,
		Extra: map[string]any{
			"chatgpt_init_updated_at":             now.Add(-time.Minute).Format(time.RFC3339),
			"chatgpt_blocked_image_gen_active":    true,
			"chatgpt_blocked_image_gen_resets_at": resetAt.Format(time.RFC3339),
			"chatgpt_blocked_image_gen_title":     "图片额度已用尽",
		},
	}

	svc := &AccountUsageService{}
	info := svc.buildChatGPTFreeLoginUsage(account)
	require.NotNil(t, info)
	require.NotNil(t, info.OpenAIImageGen)
	require.Equal(t, float64(100), info.OpenAIImageGen.Utilization)
	require.Greater(t, info.OpenAIImageGen.RemainingSeconds, 0)
	require.True(t, account.IsChatGPTFreeFeatureExhausted(chatgptInitFeatureImageGen, now))
}

func TestBuildChatGPTFreeLoginUsage_WithoutInitShowsPending(t *testing.T) {
	t.Parallel()

	account := &Account{
		ID:       201,
		Platform: PlatformOpenAI,
		Type:     AccountTypeWeb,
		Extra:    map[string]any{},
	}
	svc := &AccountUsageService{}
	info := svc.buildChatGPTFreeLoginUsage(account)
	require.NotNil(t, info)
	require.Equal(t, "passive", info.Source)
	require.Empty(t, info.ErrorCode)
	require.Empty(t, info.Error)
	require.Nil(t, info.OpenAIChatGPTInitUpdatedAt)
	require.Nil(t, info.OpenAIImageGen)
	require.Nil(t, info.OpenAIFileUpload)
}
