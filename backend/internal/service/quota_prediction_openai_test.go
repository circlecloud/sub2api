package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/stretchr/testify/require"
)

type predictionPostResetQuota struct {
	query func()
	cache func()
}

func (q predictionPostResetQuota) QueryUsage(context.Context, int64) (*OpenAIQuotaUsage, error) {
	q.query()
	return &OpenAIQuotaUsage{}, nil
}
func (q predictionPostResetQuota) CachePostResetSnapshot(context.Context, int64, *OpenAIQuotaUsage) error {
	q.cache()
	return nil
}

func TestQuotaPredictionPostResetQueryRunsAfterRecoveryFailure(t *testing.T) {
	calls := []string{}
	result := RunOpenAIQuotaResetPostProcess(context.Background(), 1, predictionPostResetQuota{
		query: func() { calls = append(calls, "query") }, cache: func() { calls = append(calls, "cache") },
	}, nil, nil)
	require.Equal(t, []string{"query", "cache"}, calls)
	require.True(t, result.CacheRefreshed)
	require.Equal(t, OpenAIQuotaResetWarningAccountRecoveryFailed, result.WarningCode)
}

func TestQuotaPredictionResetPreparationRecoversCacheLoss(t *testing.T) {
	ctx := context.Background()
	s, cache, _, account, now, progress := predictionFixture()
	s.Observe(ctx, account, progress, now, now, true)
	prepared := s.PrepareResetCycle(ctx, account.ID, now.Add(time.Second))
	cache.docs = nil
	s.CompleteReset(ctx, account.ID, prepared, now.Add(2*time.Second))
	doc, err := cache.Get(ctx, account.ID, "codex")
	require.NoError(t, err)
	require.NotNil(t, doc.Current)
	require.False(t, doc.Current.ManualResetAt.IsZero())
	require.Nil(t, s.Read(ctx, account, now.Add(3*time.Second), false).Current)
	s.Observe(ctx, account, progress, now.Add(4*time.Second), now.Add(4*time.Second), true)
	require.Nil(t, s.Read(ctx, account, now.Add(4*time.Second), false).Current)
}

func TestQuotaPredictionResetCompletionPreservesRecoveredNewCycle(t *testing.T) {
	ctx := context.Background()
	s, cache, _, account, now, progress := predictionFixture()
	s.Observe(ctx, account, progress, now, now, true)
	prepared := s.PrepareResetCycle(ctx, account.ID, now.Add(time.Second))
	cache.docs = nil
	nextReset := now.Add(3 * time.Second).Add(7 * 24 * time.Hour)
	next := *progress
	next.ResetsAt = &nextReset
	next.Utilization = 0
	s.Observe(ctx, account, &next, now.Add(4*time.Second), now.Add(4*time.Second), true)
	before, _ := cache.Get(ctx, account.ID, "codex")
	s.CompleteReset(ctx, account.ID, prepared, now.Add(2*time.Second))
	after, err := cache.Get(ctx, account.ID, "codex")
	require.NoError(t, err)
	require.Equal(t, before.Current, after.Current)
	require.Len(t, after.RecentResets, 1)
	require.Equal(t, "manual", after.RecentResets[0].EndReason)
}

func TestQuotaPredictionResetMarkerSurvivesCacheErrors(t *testing.T) {
	ctx := context.Background()
	s, cache, _, account, now, progress := predictionFixture()
	s.Observe(ctx, account, progress, now, now, true)
	cache.setErr = fmt.Errorf("write failed")
	prepared := s.PrepareResetCycle(ctx, account.ID, now.Add(time.Second))
	cache.getErr = fmt.Errorf("read failed")
	s.CompleteReset(ctx, account.ID, prepared, now.Add(2*time.Second))
	cache.getErr, cache.setErr = nil, nil
	nextReset := now.Add(3 * time.Second).Add(7 * 24 * time.Hour)
	next := *progress
	next.ResetsAt = &nextReset
	next.Utilization = 0
	result := s.Observe(ctx, account, &next, now.Add(4*time.Second), now.Add(4*time.Second), true)
	require.Len(t, result.RecentResets, 1)
	require.Equal(t, "manual", result.RecentResets[0].EndReason)
	require.Nil(t, result.Current)
}

func TestQuotaPredictionResetPostSameSecondObservation(t *testing.T) {
	for _, post := range []bool{false, true} {
		t.Run(fmt.Sprint("post=", post), func(t *testing.T) {
			ctx := context.Background()
			s, cache, _, a, _, p := predictionFixture()
			now := time.Now().UTC().Truncate(time.Second).Add(-time.Second)
			reset := now.Add(4 * 24 * time.Hour)
			p.ResetsAt = &reset
			a.CreatedAt = now.Add(-90 * 24 * time.Hour)
			confirmedPrediction(s, a, p, now, true)
			prepared := s.PrepareResetCycle(ctx, a.ID, now.Add(100*time.Millisecond))
			s.CompleteReset(ctx, a.ID, prepared, now.Add(200*time.Millisecond))
			if post {
				ctx = context.WithValue(ctx, quotaResetPostObservationKey{}, true)
			}
			query := &OpenAIQuotaService{quotaPredictionService: s, accountRepo: &stubQuotaAccountRepo{accounts: map[int64]*Account{a.ID: a}}}
			usage := &OpenAIQuotaUsage{RateLimit: &OpenAIRateLimit{SecondaryWindow: &OpenAIRateLimitWindow{UsedPercent: 0, LimitWindowSeconds: 604800, ResetAt: reset.Unix()}}}
			at := now.Add(300 * time.Millisecond)
			query.observeQuotaPrediction(ctx, a.ID, usage, at)
			query.observeQuotaPrediction(ctx, a.ID, usage, at)
			doc, err := cache.Get(ctx, a.ID, "codex")
			require.NoError(t, err)
			if post {
				require.Len(t, doc.RecentResets, 1)
				require.Equal(t, "manual", doc.RecentResets[0].EndReason)
				require.Equal(t, at, doc.LastSampleAt)
			} else {
				require.Empty(t, doc.RecentResets)
				require.Equal(t, now, doc.LastSampleAt)
				require.Equal(t, 60.0, doc.Current.Latest.Percent)
			}
		})
	}
}

func TestQuotaPredictionResetRejectsInflightOldResponse(t *testing.T) {
	ctx := context.Background()
	s, cache, _, account, _, progress := predictionFixture()
	now := time.Now().UTC().Truncate(time.Second).Add(-time.Second)
	reset := now.Add(4 * 24 * time.Hour)
	progress.ResetsAt = &reset
	account.CreatedAt = now.Add(-90 * 24 * time.Hour)
	account.Credentials = map[string]any{"chatgpt_account_id": "prediction-account"}
	confirmedPrediction(s, account, progress, now, true)
	accounts := &stubQuotaAccountRepo{accounts: map[int64]*Account{account.ID: account}}
	tokens := &stubQuotaTokenCache{tokens: map[string]string{OpenAITokenCacheKey(account): "fake-token"}}
	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		switch r.URL.Path {
		case "/backend-api/wham/usage":
			percent := 0.0
			if calls.Add(1) == 1 {
				percent = 60
				close(entered)
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
			}
			_ = json.NewEncoder(w).Encode(OpenAIQuotaUsage{RateLimit: &OpenAIRateLimit{SecondaryWindow: &OpenAIRateLimitWindow{UsedPercent: percent, LimitWindowSeconds: 604800, ResetAt: reset.Unix()}}})
		case "/backend-api/wham/rate-limit-reset-credits":
			_, _ = w.Write([]byte(`{"credits":[]}`))
		case "/backend-api/wham/rate-limit-reset-credits/consume":
			_, _ = w.Write([]byte(`{"code":"ok","windows_reset":2}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	defer close(release)
	svc := NewOpenAIQuotaService(accounts, nil, NewOpenAITokenProvider(accounts, tokens, nil), newQuotaRedirectingFactory(srv), s)
	done := make(chan error, 1)
	go func() {
		_, err := svc.QueryUsage(ctx, account.ID)
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("old usage request did not reach upstream")
	}
	pre := &OpenAIQuotaUsage{FetchedAt: now.Unix(), RateLimit: &OpenAIRateLimit{SecondaryWindow: &OpenAIRateLimitWindow{UsedPercent: 60, LimitWindowSeconds: 604800, ResetAt: reset.Unix()}}}
	_, err := svc.ResetCredit(withQuotaResetSample(ctx, account.ID, pre), account.ID)
	require.NoError(t, err)
	post := RunOpenAIQuotaResetPostProcess(ctx, account.ID, svc, nil, nil)
	require.True(t, post.CacheRefreshed)
	doc, err := cache.Get(ctx, account.ID, "codex")
	require.NoError(t, err)
	require.Len(t, doc.RecentResets, 1)
	newID := doc.Current.CycleID
	// Cross the ordinary second-resolution watermark before releasing the old
	// HTTP response; completion-time ordering would otherwise mask this race.
	<-time.After(time.Until(doc.Current.Latest.Time.Truncate(time.Second).Add(time.Second)))
	release <- struct{}{}
	require.NoError(t, <-done)
	doc, err = cache.Get(ctx, account.ID, "codex")
	require.NoError(t, err)
	require.Equal(t, newID, doc.Current.CycleID)
	require.Zero(t, doc.Current.Latest.Percent)
	require.Zero(t, doc.Current.MaxUsedPercent)
	post = RunOpenAIQuotaResetPostProcess(ctx, account.ID, svc, nil, nil)
	require.True(t, post.CacheRefreshed)
	view := s.Read(ctx, account, time.Now().UTC(), true)
	require.Len(t, view.RecentResets, 1)
	require.Equal(t, "manual", view.RecentResets[0].EndReason)
}

func TestQuotaPredictionQueryMissingPercent(t *testing.T) {
	var rate OpenAIRateLimit
	require.NoError(t, json.Unmarshal([]byte(`{"secondary_window":{"limit_window_seconds":604800,"reset_after_seconds":345600}}`), &rate))
	require.Nil(t, openAIQuotaLongProgress(&rate, time.Now()))
}

func TestQuotaPredictionQueryAndResetIntegration(t *testing.T) {
	for _, tc := range []struct {
		name     string
		status   int
		code     string
		windows  int
		archived bool
	}{
		{"success", 200, "ok", 2, true}, {"query fallback", 200, "ok", 2, true}, {"refresh failure", 200, "ok", 2, true}, {"business failure", 200, "failed", 2, false}, {"http failure", 500, "failed", 2, false}, {"short window", 200, "ok", 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			now := time.Now().UTC().Truncate(time.Second)
			account := &Account{ID: 203, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, CreatedAt: now.Add(-90 * 24 * time.Hour), Credentials: map[string]any{"chatgpt_account_id": "prediction-account"}}
			accounts := &stubQuotaAccountRepo{accounts: map[int64]*Account{account.ID: account}}
			tokens := &stubQuotaTokenCache{tokens: map[string]string{OpenAITokenCacheKey(account): "fake-token"}}
			cache := &predictionMemoryCache{}
			logs := &predictionIntervalStub{stats: &usagestats.AccountStats{Requests: 600, Tokens: 60000, Cost: 60, UserCost: 6}}
			prediction := NewQuotaPredictionService(cache, logs)
			reset := now.Add(4 * 24 * time.Hour)
			calls := 0
			consumed := false
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("content-type", "application/json")
				switch r.URL.Path {
				case "/backend-api/wham/usage":
					calls++
					if consumed && tc.name == "refresh failure" {
						w.WriteHeader(http.StatusBadGateway)
						return
					}
					percent := 60.0
					if consumed && tc.archived {
						percent = 0
					}
					_ = json.NewEncoder(w).Encode(OpenAIQuotaUsage{RateLimit: &OpenAIRateLimit{PrimaryWindow: &OpenAIRateLimitWindow{UsedPercent: 10, LimitWindowSeconds: 18000, ResetAt: now.Add(time.Hour).Unix()}, SecondaryWindow: &OpenAIRateLimitWindow{UsedPercent: percent, LimitWindowSeconds: 604800, ResetAt: reset.Unix()}}})
				case "/backend-api/wham/rate-limit-reset-credits":
					_, _ = w.Write([]byte(`{"credits":[]}`))
				case "/backend-api/wham/rate-limit-reset-credits/consume":
					// The old actual interval is refreshed before consume.
					require.Equal(t, 2, logs.calls)
					consumed = true
					w.WriteHeader(tc.status)
					_ = json.NewEncoder(w).Encode(OpenAIQuotaResetResult{Code: tc.code, WindowsReset: tc.windows})
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			svc := NewOpenAIQuotaService(accounts, nil, NewOpenAITokenProvider(accounts, tokens, nil), newQuotaRedirectingFactory(srv), prediction)
			for _, ago := range []time.Duration{20 * time.Minute, 10 * time.Minute} {
				at := now.Add(-ago)
				progress := openAIQuotaLongProgress(&OpenAIRateLimit{SecondaryWindow: &OpenAIRateLimitWindow{UsedPercent: 1, LimitWindowSeconds: 604800, ResetAt: reset.Unix()}}, at)
				prediction.Observe(ctx, account, progress, at, at, true)
			}
			require.Zero(t, logs.calls)
			usage, err := svc.QueryUsage(ctx, account.ID)
			require.NoError(t, err)
			require.NotNil(t, usage)
			doc, err := cache.Get(ctx, account.ID, "codex")
			require.NoError(t, err)
			require.Equal(t, int64(1000), doc.Current.Snapshot.Requests)
			resetCtx := withQuotaResetSample(ctx, account.ID, usage)
			if tc.name == "query fallback" {
				resetCtx = ctx
			}
			_, err = svc.ResetCredit(resetCtx, account.ID)
			if tc.status >= 400 {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			expectedCalls := 1
			if tc.name == "query fallback" {
				expectedCalls = 2
			}
			require.Equal(t, expectedCalls, calls)
			require.Equal(t, 2, logs.calls)
			doc, err = cache.Get(ctx, account.ID, "codex")
			require.NoError(t, err)
			require.NotNil(t, doc.Current)
			require.Empty(t, doc.RecentResets)
			require.Equal(t, tc.archived, !doc.Current.ManualResetAt.IsZero())
			require.Equal(t, int64(600), doc.Current.ActualStats.Requests)
			oldID, completedAt := doc.Current.CycleID, doc.Current.ManualResetAt
			post := RunOpenAIQuotaResetPostProcess(ctx, account.ID, svc, nil, nil)
			view := prediction.Read(ctx, account, time.Now().UTC(), false)
			if !tc.archived || tc.name == "refresh failure" {
				require.Empty(t, view.RecentResets)
				if tc.name == "refresh failure" {
					require.False(t, post.CacheRefreshed)
				}
				return
			}
			require.Len(t, view.RecentResets, 1)
			require.Equal(t, "manual", view.RecentResets[0].EndReason)
			require.Equal(t, oldID, view.RecentResets[0].CycleID)
			require.Equal(t, completedAt, view.RecentResets[0].EndedAt)
			require.Equal(t, int64(600), view.RecentResets[0].Snapshot.Requests)
			require.True(t, post.CacheRefreshed)
			require.NotNil(t, post.Quota)
			usageInfo := &UsageInfo{SevenDay: openAIQuotaLongProgress(post.Quota.RateLimit, time.Now().UTC())}
			attachOpenAIQuotaPrediction(usageInfo, view)
			require.Len(t, usageInfo.SevenDay.Prediction.RecentResets, 1)
		})
	}
}

func TestQuotaPredictionAbsoluteResetPrecedence(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	reset := now.Add(time.Hour)
	for _, minutes := range []int{10080, 43200} {
		extra := map[string]any{"codex_7d_used_percent": 34, "codex_7d_reset_at": reset.Format(time.RFC3339), "codex_7d_reset_after_seconds": 3601, "codex_7d_window_minutes": minutes, "codex_usage_updated_at": now.Format(time.RFC3339)}
		markOpenAIQuotaPredictionSample(extra)
		progress, _ := openAIQuotaPredictionSample(extra)
		require.NotNil(t, progress)
		require.False(t, progress.resetAtRelative)
		require.True(t, progress.ResetsAt.Equal(reset))
		query := openAIQuotaLongProgress(&OpenAIRateLimit{SecondaryWindow: &OpenAIRateLimitWindow{UsedPercent: 34, LimitWindowSeconds: int64(minutes) * 60, ResetAt: reset.Unix(), ResetAfterSeconds: 3601}}, now)
		require.NotNil(t, query)
		require.False(t, query.resetAtRelative)
		require.True(t, query.ResetsAt.Equal(reset))
		for _, startShift := range []time.Duration{0, time.Second} {
			for _, shift := range []time.Duration{-301 * time.Second, -5 * time.Minute, -time.Second, 0, time.Second, 5 * time.Minute, 301 * time.Second} {
				t.Run(fmt.Sprintf("minutes=%d/start=%s/reset=%s", minutes, startShift, shift), func(t *testing.T) {
					display := *progress
					end := reset.Add(shift)
					view := &UsagePrediction{CurrentStart: end.Add(-time.Duration(minutes) * time.Minute).Add(startShift), CurrentEnd: end, Current: &QuotaPredictionSnapshot{WindowMinutes: minutes}}
					usage := &UsageInfo{SevenDay: &display}
					attachOpenAIQuotaPrediction(usage, view)
					tolerant := minutes == 10080 || startShift == 0
					if shift == 0 || (tolerant && shift >= -5*time.Minute && shift <= 5*time.Minute) {
						require.NotNil(t, view.Current)
						require.Same(t, view, usage.SevenDay.Prediction)
						require.True(t, usage.SevenDay.ResetsAt.Equal(view.CurrentEnd))
						require.NotSame(t, &display, usage.SevenDay)
					} else {
						require.Nil(t, view.Current)
						require.Nil(t, usage.SevenDay.Prediction)
					}
					require.True(t, display.ResetsAt.Equal(reset), "the absolute upstream timestamp remains unchanged")
					require.Nil(t, display.Prediction)
					require.False(t, display.resetAtRelative)
				})
			}
		}
	}
}

func TestQuotaPredictionResetMatchesDrift(t *testing.T) {
	reset := time.Now().UTC().Truncate(time.Second)
	for _, relative := range []bool{false, true} {
		for _, seconds := range []int{-301, -300, -3, -2, -1, 0, 1, 2, 3, 300, 301} {
			t.Run(fmt.Sprintf("relative=%t/seconds=%d", relative, seconds), func(t *testing.T) {
				want := seconds == 0 || (relative && seconds >= -300 && seconds <= 300)
				require.Equal(t, want, quotaPredictionResetMatches(reset, reset.Add(time.Duration(seconds)*time.Second), relative))
			})
		}
	}
}

func TestQuotaPredictionAttachMissingUsage(t *testing.T) {
	for _, withCurrent := range []bool{false, true} {
		for _, withHistory := range []bool{false, true} {
			t.Run(fmt.Sprintf("current=%t/history=%t", withCurrent, withHistory), func(t *testing.T) {
				usage := &UsageInfo{}
				view := &UsagePrediction{}
				if withCurrent {
					view.Current = &QuotaPredictionSnapshot{WindowMinutes: 43200, Kind: "actual"}
				}
				if withHistory {
					view.RecentResets = []QuotaPredictionReset{{CycleID: "previous", WindowMinutes: 43200}}
				}
				attachOpenAIQuotaPrediction(usage, view)
				require.Nil(t, view.Current, "a cached prediction cannot replace missing live usage")
				if withHistory {
					require.NotNil(t, usage.SevenDay)
					require.Same(t, view, usage.SevenDay.Prediction)
					require.Nil(t, usage.SevenDay.WindowMinutes)
					require.Nil(t, usage.SevenDay.ResetsAt)
					require.Len(t, view.RecentResets, 1)
				} else {
					require.Nil(t, usage.SevenDay)
				}
			})
		}
	}
}

func TestQuotaPredictionAttachPreservesMonthlyUsage(t *testing.T) {
	for _, percent := range []float64{0, 35} {
		for _, withCurrent := range []bool{false, true} {
			t.Run(fmt.Sprintf("percent=%g/current=%t", percent, withCurrent), func(t *testing.T) {
				minutes := 43200
				reset := time.Now().UTC().Truncate(time.Second).Add(24 * time.Hour)
				progress := &UsageProgress{Utilization: percent, WindowMinutes: &minutes, ResetsAt: &reset}
				usage := &UsageInfo{SevenDay: progress}
				view := &UsagePrediction{CurrentEnd: reset}
				if withCurrent {
					view.Current = &QuotaPredictionSnapshot{WindowMinutes: minutes, Kind: "predicted"}
				}
				attachOpenAIQuotaPrediction(usage, view)
				require.NotNil(t, usage.SevenDay)
				require.Equal(t, percent, usage.SevenDay.Utilization)
				require.Equal(t, minutes, *usage.SevenDay.WindowMinutes)
				require.Equal(t, &reset, usage.SevenDay.ResetsAt)
				if withCurrent && percent > 0 {
					require.NotNil(t, view.Current)
					require.Same(t, view, usage.SevenDay.Prediction)
				} else {
					require.Nil(t, view.Current)
					require.Nil(t, usage.SevenDay.Prediction)
					require.Same(t, progress, usage.SevenDay)
				}
			})
		}
	}
}

func TestQuotaPredictionAttachRelativeResetWindowMismatch(t *testing.T) {
	for _, shift := range []time.Duration{-300 * time.Second, 0, 300 * time.Second} {
		t.Run(shift.String(), func(t *testing.T) {
			s, _, _, account, now, progress := predictionFixture()
			view := confirmedPrediction(s, account, progress, now, true)
			require.NotNil(t, view.Current)
			view.RecentResets = []QuotaPredictionReset{{CycleID: "previous"}}
			reset, minutes := progress.ResetsAt.Add(shift), *progress.WindowMinutes-1
			progress.ResetsAt, progress.WindowMinutes, progress.resetAtRelative = &reset, &minutes, true
			usage := &UsageInfo{SevenDay: progress}
			attachOpenAIQuotaPrediction(usage, view)
			require.Nil(t, view.Current)
			require.Same(t, view, usage.SevenDay.Prediction)
			require.Equal(t, []QuotaPredictionReset{{CycleID: "previous"}}, view.RecentResets)
		})
	}
}

func TestQuotaPredictionAttachRelativeResetDrift(t *testing.T) {
	for _, history := range []bool{false, true} {
		for _, shift := range []time.Duration{-301 * time.Second, -300 * time.Second, -3 * time.Second, -2 * time.Second, -time.Second, 0, time.Second, 2 * time.Second, 3 * time.Second, 300 * time.Second, 301 * time.Second} {
			t.Run(fmt.Sprintf("history=%t/shift=%s", history, shift), func(t *testing.T) {
				s, _, _, account, now, progress := predictionFixture()
				view := confirmedPrediction(s, account, progress, now, true)
				require.NotNil(t, view.Current)
				if history {
					view.RecentResets = []QuotaPredictionReset{{CycleID: "previous"}}
				}
				resets := append([]QuotaPredictionReset(nil), view.RecentResets...)
				snapshot := view.Current
				reset := progress.ResetsAt.Add(shift)
				display := *progress
				display.ResetsAt, display.resetAtRelative = &reset, true
				usage := &UsageInfo{SevenDay: &display}
				attachOpenAIQuotaPrediction(usage, view)
				if shift >= -300*time.Second && shift <= 300*time.Second {
					require.NotNil(t, usage.SevenDay.Prediction)
					require.Same(t, snapshot, view.Current)
					require.True(t, usage.SevenDay.ResetsAt.Equal(view.CurrentEnd))
				} else {
					require.Nil(t, view.Current)
					if history {
						require.Same(t, view, usage.SevenDay.Prediction)
					} else {
						require.Nil(t, usage.SevenDay.Prediction)
					}
				}
				require.Equal(t, resets, append([]QuotaPredictionReset(nil), view.RecentResets...))
				require.True(t, display.ResetsAt.Equal(reset), "input boundary remains unchanged")
			})
		}
	}
}

func TestQuotaPredictionSnapshotResetProvenance(t *testing.T) {
	for _, primary := range []bool{false, true} {
		for _, absolute := range []bool{false, true} {
			for _, spark := range []bool{false, true} {
				t.Run(fmt.Sprintf("primary=%t/absolute=%t/spark=%t", primary, absolute, spark), func(t *testing.T) {
					ctx := context.Background()
					s, cache, _, account, now, _ := predictionFixture()
					now = time.Now().UTC().Truncate(time.Second)
					account.CreatedAt = now.Add(-time.Minute)
					scope := "codex"
					if spark {
						parent := int64(1)
						account.ParentAccountID = &parent
						account.QuotaDimension = QuotaDimensionSpark
						scope = "codex_bengalfox"
					}
					end := now.Add(4 * 24 * time.Hour)
					var first *QuotaPredictionCycle
					for i, shift := range []time.Duration{0, time.Second, -time.Second} {
						at := now.Add(time.Duration(i) * 10 * time.Minute)
						reset := end.Add(shift)
						percent, seconds, minutes := float64(34+i), int(reset.Sub(at).Seconds()), 10080
						snapshot := &OpenAICodexUsageSnapshot{UpdatedAt: at.Format(time.RFC3339)}
						if primary {
							snapshot.PrimaryUsedPercent, snapshot.PrimaryResetAfterSeconds, snapshot.PrimaryWindowMinutes = &percent, &seconds, &minutes
							if absolute {
								snapshot.PrimaryResetAt = &reset
							}
						} else {
							snapshot.SecondaryUsedPercent, snapshot.SecondaryResetAfterSeconds, snapshot.SecondaryWindowMinutes = &percent, &seconds, &minutes
							if absolute {
								snapshot.SecondaryResetAt = &reset
							}
						}
						extra := buildCodexUsageExtraUpdates(snapshot, at)
						if spark {
							window := &OpenAIRateLimitWindow{UsedPercent: percent, ResetAfterSeconds: int64(seconds), LimitWindowSeconds: int64(minutes * 60)}
							if absolute {
								window.ResetAt = reset.Unix()
								window.ResetAfterSeconds += 30 // Conflicting countdown must not override the absolute reset.
							}
							rate := &OpenAIRateLimit{SecondaryWindow: window}
							if primary {
								rate.PrimaryWindow, rate.SecondaryWindow = window, nil
							}
							extra = buildCodexSparkWindowExtraUpdates(&OpenAIQuotaUsage{AdditionalRateLimits: []OpenAIAdditionalRateLimit{{MeteredFeature: "codex_bengalfox", RateLimit: rate}}}, at)
						}
						markOpenAIQuotaPredictionSample(extra)
						mergeAccountExtra(account, extra)
						progress, sampledAt := openAIQuotaPredictionSample(account.Extra)
						require.NotNil(t, progress)
						require.True(t, progress.ResetsAt.Equal(reset))
						require.Equal(t, !absolute, extra["codex_7d_reset_at_relative"])
						require.Equal(t, !absolute, progress.resetAtRelative)
						_, trusted := trustedOpenAIUsagePredictionEnd(extra["quota_prediction_sample"].(map[string]any), progress, at)
						require.True(t, trusted)
						view := s.Observe(ctx, account, progress, sampledAt, at, trusted)
						doc, err := cache.Get(ctx, account.ID, scope)
						require.NoError(t, err)
						require.NotNil(t, doc)
						if i == 0 {
							first = doc.Current
							require.Nil(t, view.Current)
							require.Empty(t, doc.RecentResets)
						} else if i == 1 {
							require.Equal(t, first.CycleID, doc.Current.CycleID)
							require.NotNil(t, view.Current)
							require.Empty(t, doc.RecentResets)
						} else {
							require.Equal(t, first.Baseline, doc.Current.Baseline)
							require.Equal(t, first.CycleID, doc.Current.CycleID)
							require.Empty(t, doc.RecentResets)
							require.NotNil(t, view.Current)
							display := buildCodexUsageProgressFromExtra(extra, "7d", at)
							usage := &UsageInfo{SevenDay: display}
							remaining := display.RemainingSeconds
							beforeAttach := time.Now()
							attachOpenAIQuotaPrediction(usage, view)
							afterAttach := time.Now()
							require.True(t, display.ResetsAt.Equal(reset), "attach leaves input progress unchanged")
							require.NotNil(t, usage.SevenDay.Prediction.Current)
							require.True(t, usage.SevenDay.ResetsAt.Equal(view.CurrentEnd))
							require.GreaterOrEqual(t, usage.SevenDay.RemainingSeconds, max(0, int(view.CurrentEnd.Sub(afterAttach).Seconds())))
							require.LessOrEqual(t, usage.SevenDay.RemainingSeconds, max(0, int(view.CurrentEnd.Sub(beforeAttach).Seconds())))
							require.Equal(t, remaining, display.RemainingSeconds, "attach leaves input countdown unchanged")
							require.True(t, progress.ResetsAt.Equal(reset), "sampling reset is immutable")
						}
					}
				})
			}
		}
	}
}

func TestQuotaPredictionRelativeObservations(t *testing.T) {
	for _, source := range []string{"query", "query spark", "query primary", "sample"} {
		t.Run(source, func(t *testing.T) {
			ctx := context.Background()
			s, cache, logs, account, _, _ := predictionFixture()
			now := time.Now().UTC().Truncate(time.Second).Add(-2 * time.Minute)
			account.CreatedAt = now.Add(-90 * 24 * time.Hour)
			query := &OpenAIQuotaService{accountRepo: &stubQuotaAccountRepo{accounts: map[int64]*Account{account.ID: account}}, quotaPredictionService: s}
			observe := func(at time.Time, percent float64, seconds int64) *QuotaPredictionCycle {
				if source != "sample" {
					rate := &OpenAIRateLimit{SecondaryWindow: &OpenAIRateLimitWindow{UsedPercent: percent, LimitWindowSeconds: 604800, ResetAfterSeconds: seconds}}
					usage := &OpenAIQuotaUsage{RateLimit: rate}
					if source == "query primary" {
						rate.PrimaryWindow, rate.SecondaryWindow = rate.SecondaryWindow, nil
					}
					if source == "query spark" {
						parent := int64(1)
						account.ParentAccountID = &parent
						account.QuotaDimension = QuotaDimensionSpark
						usage.RateLimit = nil
						usage.AdditionalRateLimits = []OpenAIAdditionalRateLimit{{MeteredFeature: "codex_bengalfox", RateLimit: rate}}
					}
					query.observeQuotaPrediction(ctx, account.ID, usage, at)
				} else {
					extra := map[string]any{"codex_7d_used_percent": percent, "codex_7d_reset_after_seconds": seconds, "codex_7d_window_minutes": 10080, "codex_usage_updated_at": at.Format(time.RFC3339Nano)}
					markOpenAIQuotaPredictionSample(extra)
					progress, sampledAt := openAIQuotaPredictionSample(extra)
					_, trusted := trustedOpenAIUsagePredictionEnd(extra["quota_prediction_sample"].(map[string]any), progress, at)
					require.True(t, trusted)
					s.Observe(ctx, account, progress, sampledAt, time.Now(), trusted)
					usage := &UsageInfo{SevenDay: progress}
					doc, err := cache.Get(ctx, account.ID, "codex")
					require.NoError(t, err)
					attachOpenAIQuotaPrediction(usage, quotaPredictionView(doc, sampledAt))
					if seconds != 604800 {
						require.NotNil(t, usage.SevenDay.Prediction.Current)
					} else {
						require.Nil(t, usage.SevenDay.Prediction)
					}
				}
				doc, err := cache.Get(ctx, account.ID, quotaPredictionScope(account))
				require.NoError(t, err)
				require.NotNil(t, doc.Current)
				return doc.Current
			}
			if source == "query spark" {
				parent := int64(1)
				account.ParentAccountID = &parent
				account.QuotaDimension = QuotaDimensionSpark
			}
			for _, ago := range []time.Duration{20 * time.Minute, 10 * time.Minute} {
				at := now.Add(-ago)
				p := openAIQuotaLongProgress(&OpenAIRateLimit{SecondaryWindow: &OpenAIRateLimitWindow{UsedPercent: 1, LimitWindowSeconds: 604800, ResetAfterSeconds: int64((ago + time.Minute) / time.Second)}}, at)
				require.Nil(t, s.Observe(ctx, account, p, at, at, true).Current)
			}
			first := observe(now.Add(100*time.Millisecond), 2, 60)
			for i, seconds := range []int64{50, 42, 28, 20} {
				current := observe(now.Add(time.Duration(i+1)*10*time.Second+200*time.Millisecond), 2+float64(i+1)/10, seconds)
				require.Equal(t, first.CycleID, current.CycleID)
				require.Equal(t, first.Baseline, current.Baseline)
				require.Equal(t, first.ResetAt, current.ResetAt)
				require.NotNil(t, current.Snapshot)
				require.Zero(t, current.Latest.Time.Nanosecond())
			}
			require.Equal(t, 5, logs.calls)
			fresh := observe(now.Add(time.Minute+200*time.Millisecond), 1, 604800)
			require.Equal(t, first.CycleID, fresh.CycleID, "one new boundary sample remains provisional")
			for _, elapsed := range []time.Duration{10 * time.Minute, 20 * time.Minute} {
				at := now.Add(time.Minute + elapsed)
				p := openAIQuotaLongProgress(&OpenAIRateLimit{SecondaryWindow: &OpenAIRateLimitWindow{UsedPercent: 1, LimitWindowSeconds: 604800, ResetAfterSeconds: 604800 - int64(elapsed/time.Second)}}, at)
				s.Observe(ctx, account, p, at, at, true)
			}
			doc, err := cache.Get(ctx, account.ID, quotaPredictionScope(account))
			require.NoError(t, err)
			require.Len(t, doc.RecentResets, 1)
			require.Equal(t, first.ResetAt, doc.RecentResets[0].ResetTime)
			require.Equal(t, "natural", doc.RecentResets[0].EndReason)
			require.NotNil(t, doc.RecentResets[0].Snapshot)
		})
	}
}

func TestQuotaPredictionRelativeBoundaryTransitions(t *testing.T) {
	for _, tc := range []struct {
		name     string
		relative bool
		shift    time.Duration
		percent  float64
		minutes  int
		archived bool
	}{
		{"relative ratio drop", true, time.Second, 5, 10080, false},
		{"absolute jitter", false, time.Second, 61, 10080, false},
		{"duration change with earlier start", true, time.Second, 61, 43200, false},
		{"relative positive drift", true, 2 * time.Second, 61, 10080, false},
		{"relative negative drift", true, -2 * time.Second, 61, 10080, false},
		{"relative positive three-second drift", true, 3 * time.Second, 61, 10080, false},
		{"relative negative three-second drift", true, -3 * time.Second, 61, 10080, false},
		{"relative positive tolerance boundary", true, 300 * time.Second, 61, 10080, false},
		{"relative negative tolerance boundary", true, -300 * time.Second, 61, 10080, false},
		{"duration change within tolerance", true, 300 * time.Second, 61, 10079, true},
		{"outside positive tolerance", true, 301 * time.Second, 61, 10080, true},
		{"earlier boundary ignored", true, -301 * time.Second, 61, 10080, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			s, cache, _, account, now, progress := predictionFixture()
			confirmedPrediction(s, account, progress, now, true)
			first, err := cache.Get(ctx, account.ID, "codex")
			require.NoError(t, err)
			reset := progress.ResetsAt.Add(tc.shift)
			progress.ResetsAt, progress.Utilization, progress.WindowMinutes, progress.resetAtRelative = &reset, tc.percent, &tc.minutes, tc.relative
			s.Observe(ctx, account, progress, now.Add(time.Minute), now.Add(time.Minute), true)
			doc, err := cache.Get(ctx, account.ID, "codex")
			require.NoError(t, err)
			if tc.archived {
				require.NotEqual(t, first.Current.CycleID, doc.Current.CycleID)
				require.Len(t, doc.RecentResets, 1)
				require.Equal(t, "external", doc.RecentResets[0].EndReason)
				require.NotNil(t, doc.RecentResets[0].Snapshot)
			} else {
				require.Equal(t, first.Current.CycleID, doc.Current.CycleID)
				require.Equal(t, first.Current.Start, doc.Current.Start)
				require.Equal(t, first.Current.ResetAt, doc.Current.ResetAt)
				require.Empty(t, doc.RecentResets)
			}
			if tc.name == "outside positive tolerance" {
				confirmedPrediction(s, account, progress, now.Add(21*time.Minute), true)
				doc, err = cache.Get(ctx, account.ID, "codex")
				require.NoError(t, err)
				require.Len(t, doc.RecentResets, 1)
				require.NotEqual(t, first.Current.CycleID, doc.Current.CycleID)
			}
		})
	}
}

func TestQuotaPredictionSingleAndBatchHistoryOnly(t *testing.T) {
	ctx := context.Background()
	s, cache, logs, a, now, p := predictionFixture()
	confirmedPrediction(s, a, p, now, true)
	s.PrepareReset(ctx, a.ID)(now.Add(time.Hour))
	account := *a
	account.Status = StatusActive
	account.Extra = map[string]any{"codex_7d_used_percent": 0.0, "codex_7d_reset_at": time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339), "codex_usage_updated_at": time.Now().UTC().Format(time.RFC3339)}
	accounts := &accountUsageCodexProbeRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{account}}}
	usageService := NewAccountUsageService(accounts, logs, nil, nil, nil, nil, NewUsageCache(), s)
	// Keep existing window stats behavior while the prediction reader remains bounded.
	usageService.usageLogRepo = nil
	before := logs.calls
	for _, batch := range []bool{false, true} {
		var usage *UsageInfo
		if batch {
			result, failed, err := usageService.GetUsageBatch(ctx, []int64{account.ID}, false)
			require.NoError(t, err)
			require.Empty(t, failed)
			usage = result[account.ID]
		} else {
			var err error
			usage, err = usageService.GetUsage(ctx, account.ID)
			require.NoError(t, err)
		}
		require.NotNil(t, usage.SevenDay.Prediction)
		require.Nil(t, usage.SevenDay.Prediction.Current)
		require.Len(t, usage.SevenDay.Prediction.RecentResets, 1)
		data, err := json.Marshal(usage)
		require.NoError(t, err)
		require.Contains(t, string(data), `"current":null`)
		require.Contains(t, string(data), `"recent_resets":[`)
	}
	require.Equal(t, 1, logs.calls-before)
	doc, err := cache.Get(ctx, account.ID, "codex")
	require.NoError(t, err)
	require.Nil(t, doc.Current)
}

func TestQuotaPredictionLongWindowSampleIsolation(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	extra := map[string]any{"codex_7d_used_percent": 60.0, "codex_7d_reset_at": now.Add(time.Hour).Format(time.RFC3339), "codex_usage_updated_at": now.Format(time.RFC3339)}
	p, at := openAIQuotaPredictionSample(extra)
	require.Nil(t, p)
	require.True(t, at.IsZero())
	markOpenAIQuotaPredictionSample(extra)
	extra["codex_usage_updated_at"] = now.Add(time.Hour).Format(time.RFC3339)
	extra["codex_5h_used_percent"] = 40.0
	p, at = openAIQuotaPredictionSample(extra)
	require.Equal(t, 60.0, p.Utilization)
	require.Equal(t, now, at)
	require.Equal(t, now.Add(time.Hour), *p.ResetsAt)
	// Building after expiry must preserve the observation, not sample a derived zero.
	extra["codex_usage_updated_at"] = now.Add(2 * time.Hour).Format(time.RFC3339)
	p, at = openAIQuotaPredictionSample(extra)
	require.Equal(t, 60.0, p.Utilization)
	require.Equal(t, now, at)
}

func TestQuotaPredictionQuotaQueryScopeAndWindow(t *testing.T) {
	for _, minutes := range []int{10080, 43200} {
		t.Run(fmt.Sprint(minutes), func(t *testing.T) {
			ctx := context.Background()
			s, cache, logs, a, _, _ := predictionFixture()
			now := time.Now().UTC().Truncate(time.Second)
			parentID := int64(99)
			a.ParentAccountID = &parentID
			a.QuotaDimension = QuotaDimensionSpark
			repo := &stubQuotaAccountRepo{accounts: map[int64]*Account{a.ID: a}}
			query := &OpenAIQuotaService{accountRepo: repo, quotaPredictionService: s}
			if minutes == 10080 {
				reset := now.Add(time.Hour)
				for _, ago := range []time.Duration{20 * time.Minute, 10 * time.Minute} {
					at := now.Add(-ago)
					p := &UsageProgress{Utilization: 1, WindowMinutes: &minutes, ResetsAt: &reset}
					require.Nil(t, s.Observe(ctx, a, p, at, at, true).Current)
				}
			}
			query.observeQuotaPrediction(ctx, a.ID, &OpenAIQuotaUsage{FetchedAt: now.Unix(), RateLimit: &OpenAIRateLimit{SecondaryWindow: &OpenAIRateLimitWindow{UsedPercent: 90, LimitWindowSeconds: 604800, ResetAt: now.Add(24 * time.Hour).Unix()}}, AdditionalRateLimits: []OpenAIAdditionalRateLimit{{MeteredFeature: "codex_bengalfox", RateLimit: &OpenAIRateLimit{SecondaryWindow: &OpenAIRateLimitWindow{UsedPercent: 60, LimitWindowSeconds: int64(minutes) * 60, ResetAt: now.Add(time.Hour).Unix()}}}}}, now)
			doc, err := cache.Get(ctx, a.ID, "codex_bengalfox")
			require.NoError(t, err)
			require.NotNil(t, doc)
			require.Equal(t, minutes, doc.Current.WindowMinutes)
			require.Equal(t, 60.0, doc.Current.Snapshot.UsedPercent)
			require.Equal(t, a.ID, logs.id)
			main, err := cache.Get(ctx, a.ID, "codex")
			require.NoError(t, err)
			require.Nil(t, main)
		})
	}
}
