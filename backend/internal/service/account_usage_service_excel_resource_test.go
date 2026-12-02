package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
)

type excelWindowStatsRepo struct {
	UsageLogRepository
	mu     sync.Mutex
	ids    []int64
	starts []time.Time
	err    error
}

func (r *excelWindowStatsRepo) GetAccountWindowStats(_ context.Context, id int64, start time.Time) (*usagestats.AccountStats, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ids = append(r.ids, id)
	r.starts = append(r.starts, start)
	if r.err != nil {
		return nil, r.err
	}
	return &usagestats.AccountStats{Requests: 31, Tokens: 700, Cost: 2.5, StandardCost: 3, UserCost: 1.25}, nil
}

func requireUnknownCodexWindowStats(t *testing.T, progress *UsageProgress) {
	t.Helper()
	require.NotNil(t, progress)
	require.True(t, progress.UtilizationUnknown, "local statistics cannot establish upstream quota utilization")
	require.Equal(t, &WindowStats{Requests: 31, Tokens: 700, Cost: 2.5, StandardCost: 3, UserCost: 1.25}, progress.WindowStats)
	require.Nil(t, progress.ResetsAt)
	require.Nil(t, progress.WindowMinutes)
	require.Nil(t, progress.UtilizationSampledAt)
	require.Nil(t, progress.Prediction)
}

func TestOpenAICodexUsageMissingWindowsDoNotUseStatsFallback(t *testing.T) {
	for _, parentType := range []string{AccountTypeOAuth, AccountTypeWeb} {
		t.Run(parentType, func(t *testing.T) {
			account := &Account{ID: 901, Platform: PlatformOpenAI, Type: parentType, Status: StatusActive}
			stats := &excelWindowStatsRepo{}
			svc := &AccountUsageService{cache: NewUsageCache(), usageLogRepo: stats}
			for _, force := range []bool{false, true} {
				// Missing credentials fail locally, without contacting an upstream.
				usage, err := svc.getOpenAIUsage(context.Background(), account, force)
				require.NoError(t, err)
				// Parent account views retain local statistics with unknown quota;
				// resource-only cached views below still require real WHAM windows.
				requireUnknownCodexWindowStats(t, usage.FiveHour)
				requireUnknownCodexWindowStats(t, usage.SevenDay)
				require.Nil(t, usage.UpdatedAt)
				require.Equal(t, "passive", usage.Source)
				require.Equal(t, errorCodeQuotaRefreshFailed, usage.ErrorCode)
			}
			cached, err := svc.getCachedUsageForAccount(context.Background(), account)
			require.NoError(t, err)
			require.Nil(t, cached.FiveHour)
			require.Nil(t, cached.SevenDay)
			require.Equal(t, []int64{account.ID, account.ID, account.ID, account.ID}, stats.ids, "only active account views query local statistics")
			require.Empty(t, account.Extra, "local statistics cannot manufacture a quota snapshot")
		})
	}
}

func TestOpenAICodexUsageInitialPersistenceFailureBackoff(t *testing.T) {
	for _, parentType := range []string{AccountTypeOAuth, AccountTypeWeb} {
		t.Run(parentType, func(t *testing.T) {
			var calls atomic.Int32
			body := `{"rate_limit":{"primary_window":{"used_percent":0,"limit_window_seconds":18000}}}`
			svc, repo, parent, child := newExcelInitialUsageFixture(t, excelInitialQuotaHandler(t, &calls, body))
			parent.Type = parentType
			parent.Extra["chatgpt_init_updated_at"] = time.Now().Format(time.RFC3339)
			stats := &excelWindowStatsRepo{}
			svc.usageLogRepo = stats
			repo.writeErr = errors.New("quota snapshot store unavailable")
			svc.cache.openAIProbeCache.Store(parent.ID, time.Now())
			usage, err := svc.GetUsage(context.Background(), parent.ID)
			require.NoError(t, err)
			require.Equal(t, errorCodeNetworkError, usage.ErrorCode)
			require.Contains(t, usage.Error, repo.writeErr.Error())
			require.Nil(t, usage.FiveHour)
			require.Nil(t, usage.SevenDay)
			require.Empty(t, repo.writes)
			require.NotContains(t, parent.Extra, "codex_5h_used_percent")
			result, failures, err := svc.GetUsageBatch(context.Background(), []int64{parent.ID}, false)
			require.NoError(t, err)
			require.Empty(t, failures)
			requireUnknownCodexWindowStats(t, result[parent.ID].FiveHour)
			requireUnknownCodexWindowStats(t, result[parent.ID].SevenDay)
			if parentType == AccountTypeWeb {
				require.NotNil(t, result[parent.ID].UpdatedAt)
				require.Equal(t, parent.Extra["chatgpt_init_updated_at"], result[parent.ID].UpdatedAt.UTC().Format(time.RFC3339), "Web product freshness stays independent of missing WHAM quota")
			} else {
				require.Nil(t, result[parent.ID].UpdatedAt)
			}
			excel, err := svc.GetUsage(context.Background(), child.ID)
			require.NoError(t, err)
			require.Nil(t, excel.FiveHour, "unknown parent statistics are not Excel resource quotas")
			require.Nil(t, excel.SevenDay)
			require.Equal(t, []int64{parent.ID, parent.ID}, stats.ids)
			require.Empty(t, repo.writes)
			require.NotContains(t, parent.Extra, "codex_5h_used_percent")
			require.EqualValues(t, 1, calls.Load())
			cached, ok := svc.cache.openAIProbeCache.Load(parent.ID)
			require.True(t, ok)
			require.IsType(t, openAIProbeFailure{}, cached)
			repo.writeErr = nil
			svc.cache.openAIProbeCache.Store(parent.ID, openAIProbeFailure{at: time.Now().Add(-apiErrorCacheTTL)})
			usage, err = svc.GetUsage(context.Background(), parent.ID)
			require.NoError(t, err)
			require.Empty(t, usage.ErrorCode)
			require.NotNil(t, usage.FiveHour)
			require.Zero(t, usage.FiveHour.Utilization)
			require.Nil(t, usage.FiveHour.ResetsAt)
			require.Nil(t, usage.SevenDay)
			require.EqualValues(t, 2, calls.Load())
			require.Equal(t, []int64{parent.ID}, repo.writes)
			_, err = svc.GetUsage(context.Background(), parent.ID)
			require.NoError(t, err)
			require.EqualValues(t, 2, calls.Load(), "persisted zero window is reusable")
		})
	}
}

func TestOpenAICodexUsageOAuthWebShareWHAM(t *testing.T) {
	for _, parentType := range []string{AccountTypeOAuth, AccountTypeWeb} {
		t.Run(parentType, func(t *testing.T) {
			var calls atomic.Int32
			reset := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
			body := fmt.Sprintf(`{"rate_limit":{"primary_window":{"used_percent":35,"limit_window_seconds":18000,"reset_at":%d}}}`, reset.Unix())
			svc, repo, parent, child := newExcelInitialUsageFixture(t, excelInitialQuotaHandler(t, &calls, body))
			parent.Type = parentType
			delete(parent.Credentials, "chatgpt_account_id")
			svc.openAIProbeMethodReader = openAIUsageProbeMethodReaderStub{method: "responses"}
			svc.usageLogRepo = &excelWindowStatsRepo{}
			resource, err := repo.GetByID(context.Background(), parent.ID)
			require.NoError(t, err)
			usage, err := svc.getOpenAIUsage(context.Background(), resource, true)
			require.NoError(t, err)
			require.Empty(t, usage.Error)
			require.Equal(t, "usage", usage.UpdateMethod)
			require.NotNil(t, usage.FiveHour)
			require.Equal(t, 35.0, usage.FiveHour.Utilization)
			require.Nil(t, usage.SevenDay)
			for _, force := range []bool{false, true} {
				excel, err := svc.GetUsage(context.Background(), child.ID, force)
				require.NoError(t, err)
				require.Empty(t, excel.Error)
				require.Equal(t, usage.FiveHour.WindowStats, excel.FiveHour.WindowStats)
				require.Equal(t, usage.FiveHour.Utilization, excel.FiveHour.Utilization)
				require.Equal(t, usage.FiveHour.ResetsAt, excel.FiveHour.ResetsAt)
				require.Nil(t, excel.SevenDay)
			}
			require.EqualValues(t, 2, calls.Load(), "missing workspace and a legacy responses setting must still use WHAM")
			require.Empty(t, child.Extra)
			require.Equal(t, 42, parent.Extra["web_usage"])
		})
	}
}

func TestExcelUsageResourceWindowStats(t *testing.T) {
	for _, minutes := range []int{300, 10080, 43200} {
		for _, mode := range []string{"single", "force", "batch", "batch force", "child readonly", "parent blocked", "stats failure"} {
			t.Run(fmt.Sprintf("%d/%s", minutes, mode), func(t *testing.T) {
				var calls atomic.Int32
				now := time.Now().UTC().Truncate(time.Second)
				reset := now.Add(time.Hour)
				body := fmt.Sprintf(`{"rate_limit":{"primary_window":{"used_percent":35,"limit_window_seconds":%d,"reset_at":%d}}}`, minutes*60, reset.Unix())
				svc, _, parent, child := newExcelInitialUsageFixture(t, excelInitialQuotaHandler(t, &calls, body))
				window := "7d"
				if minutes == 300 {
					window = "5h"
				}
				parent.Extra["codex_"+window+"_used_percent"] = 35.0
				parent.Extra["codex_"+window+"_window_minutes"] = minutes
				parent.Extra["codex_"+window+"_reset_at"] = reset.Format(time.RFC3339)
				parent.Extra["codex_usage_updated_at"] = now.Format(time.RFC3339)
				parent.Extra["codex_usage_complete_at"] = now.Format(time.RFC3339)
				if mode == "child readonly" {
					child.Status = StatusDisabled
				}
				if mode == "parent blocked" {
					parent.Status = StatusError
				}
				logs := &excelWindowStatsRepo{}
				if mode == "stats failure" {
					logs.err = errors.New("stats unavailable")
				}
				svc.usageLogRepo = logs
				var usage *UsageInfo
				force := mode == "force" || mode == "batch force" || mode == "child readonly" || mode == "parent blocked"
				if mode == "batch" || mode == "batch force" {
					result, failures, err := svc.GetUsageBatch(context.Background(), []int64{child.ID}, force)
					require.NoError(t, err)
					require.Empty(t, failures)
					usage = result[child.ID]
				} else {
					var err error
					usage, err = svc.GetUsage(context.Background(), child.ID, force)
					require.NoError(t, err)
				}
				progress := usage.SevenDay
				if window == "5h" {
					progress = usage.FiveHour
					require.Nil(t, usage.SevenDay)
				} else {
					require.Nil(t, usage.FiveHour)
				}
				require.NotNil(t, progress)
				require.Equal(t, 35.0, progress.Utilization)
				require.Equal(t, []int64{parent.ID}, logs.ids)
				require.Equal(t, []time.Time{reset.Add(-time.Duration(minutes) * time.Minute)}, logs.starts)
				if logs.err == nil {
					require.Equal(t, &WindowStats{Requests: 31, Tokens: 700, Cost: 2.5, StandardCost: 3, UserCost: 1.25}, progress.WindowStats)
				} else {
					require.Nil(t, progress.WindowStats)
					require.Empty(t, usage.Error)
				}
				expectedCalls := int32(0)
				if mode == "force" || mode == "batch force" {
					expectedCalls = 1
				}
				require.Equal(t, expectedCalls, calls.Load())
			})
		}
	}
}

func TestExcelUsageSnapshotRefreshPolicy(t *testing.T) {
	for _, state := range []string{"fresh single", "stale single", "missing time", "future time", "invalid time", "missing complete", "stale complete", "future complete", "expired window", "no windows"} {
		t.Run(state, func(t *testing.T) {
			var calls atomic.Int32
			now := time.Now().UTC().Truncate(time.Second)
			body := fmt.Sprintf(`{"rate_limit":{"primary_window":{"used_percent":35,"limit_window_seconds":18000,"reset_at":%d}}}`, now.Add(time.Hour).Unix())
			svc, _, parent, child := newExcelInitialUsageFixture(t, excelInitialQuotaHandler(t, &calls, body))
			parent.Extra["codex_5h_used_percent"] = 12.0
			parent.Extra["codex_usage_updated_at"] = now.Format(time.RFC3339)
			parent.Extra["codex_usage_complete_at"] = now.Format(time.RFC3339)
			switch state {
			case "stale single":
				parent.Extra["codex_usage_updated_at"] = now.Add(-openAIProbeCacheTTL - time.Second).Format(time.RFC3339)
			case "missing time":
				delete(parent.Extra, "codex_usage_updated_at")
			case "future time":
				parent.Extra["codex_usage_updated_at"] = now.Add(time.Hour).Format(time.RFC3339)
			case "invalid time":
				parent.Extra["codex_usage_updated_at"] = "invalid"
			case "missing complete":
				delete(parent.Extra, "codex_usage_complete_at")
			case "stale complete":
				parent.Extra["codex_usage_complete_at"] = now.Add(-openAIProbeCacheTTL - time.Second).Format(time.RFC3339)
			case "future complete":
				parent.Extra["codex_usage_complete_at"] = now.Add(time.Hour).Format(time.RFC3339)
			case "expired window":
				parent.Extra["codex_5h_reset_at"] = now.Add(-time.Second).Format(time.RFC3339)
			case "no windows":
				delete(parent.Extra, "codex_5h_used_percent")
			}
			for i := 0; i < 2; i++ {
				usage, err := svc.GetUsage(context.Background(), child.ID)
				require.NoError(t, err)
				require.NotNil(t, usage.FiveHour)
				require.Nil(t, usage.SevenDay)
				if state == "fresh single" {
					require.Equal(t, 12.0, usage.FiveHour.Utilization)
				} else {
					require.Equal(t, 35.0, usage.FiveHour.Utilization)
				}
			}
			expected := int32(1)
			if state == "fresh single" {
				expected = 0
			}
			require.Equal(t, expected, calls.Load())
		})
	}
}

func TestExcelUsageNoFabricatedWindowStats(t *testing.T) {
	for _, raw := range []any{nil, 0, -1, "invalid"} {
		var calls atomic.Int32
		svc, _, parent, child := newExcelInitialUsageFixture(t, excelInitialQuotaHandler(t, &calls, `{}`))
		child.Status = StatusDisabled
		logs := &excelWindowStatsRepo{}
		svc.usageLogRepo = logs
		usage, err := svc.GetUsage(context.Background(), child.ID, true)
		require.NoError(t, err)
		require.Nil(t, usage.FiveHour)
		require.Nil(t, usage.SevenDay)
		require.Empty(t, logs.ids)
		parent.Extra["codex_7d_used_percent"] = 25.0
		parent.Extra["codex_7d_window_minutes"] = raw
		usage, err = svc.GetUsage(context.Background(), child.ID, true)
		require.NoError(t, err)
		require.NotNil(t, usage.SevenDay)
		require.Nil(t, usage.SevenDay.WindowStats)
		require.Empty(t, logs.ids)
		require.Zero(t, calls.Load())
	}
}

func TestExcelUsageResourceSingleAndBatchOrder(t *testing.T) {
	for _, parentType := range []string{AccountTypeOAuth, AccountTypeWeb} {
		for _, force := range []bool{false, true} {
			for _, ids := range [][]int64{{100}, {200}, {100, 200}, {200, 100}} {
				t.Run(fmt.Sprintf("%s/%t/%v", parentType, force, ids), func(t *testing.T) {
					var calls atomic.Int32
					body := fmt.Sprintf(`{"rate_limit":{"primary_window":{"used_percent":35,"limit_window_seconds":18000,"reset_at":%d}}}`, time.Now().Add(time.Hour).Unix())
					svc, repo, parent, child := newExcelInitialUsageFixture(t, excelInitialQuotaHandler(t, &calls, body))
					parent.Type = parentType
					if !force {
						parent.Extra["codex_5h_used_percent"] = 35.0
						parent.Extra["codex_5h_window_minutes"] = 300
						parent.Extra["codex_5h_reset_at"] = time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
						parent.Extra["codex_usage_updated_at"] = time.Now().UTC().Format(time.RFC3339)
						parent.Extra["codex_usage_complete_at"] = time.Now().UTC().Format(time.RFC3339)
					}
					parent.Extra["chatgpt_init_updated_at"] = time.Now().Format(time.RFC3339)
					parent.Extra["chatgpt_limits_image_gen_remaining"] = 5.0
					// Isolate the independent ChatGPT product request from real upstreams.
					web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						w.Header().Set("Content-Type", "application/json")
						_, _ = w.Write([]byte(chatgptInitSampleBody))
					}))
					defer web.Close()
					withOpenAIWebBackendAPIClientFactory(t, func(string) (*req.Client, error) { return req.C(), nil })
					restore := openAIChatGPTConversationInitURLForTest(web.URL + "/backend-api/conversation/init")
					defer restore()
					svc.usageLogRepo = &excelWindowStatsRepo{}
					result := make(map[int64]*UsageInfo)
					if len(ids) == 1 {
						usage, err := svc.GetUsage(context.Background(), ids[0], force)
						require.NoError(t, err)
						result[ids[0]] = usage
					} else {
						var err error
						var failures map[int64]string
						result, failures, err = svc.GetUsageBatch(context.Background(), ids, force)
						require.NoError(t, err)
						require.Empty(t, failures)
						if parentType == AccountTypeOAuth {
							require.Equal(t, result[parent.ID].FiveHour.WindowStats, result[child.ID].FiveHour.WindowStats)
						}
					}
					expectedCalls := 0
					if force {
						for _, id := range ids {
							if id == child.ID || id == parent.ID {
								expectedCalls++
							}
						}
					}
					require.EqualValues(t, expectedCalls, calls.Load())
					persisted, err := repo.GetByID(context.Background(), parent.ID)
					require.NoError(t, err)
					if !force || expectedCalls > 0 {
						require.Equal(t, 35.0, parseExtraFloat64(persisted.Extra["codex_5h_used_percent"]))
					}
					if usage := result[child.ID]; usage != nil {
						require.NotNil(t, usage.FiveHour)
						require.Equal(t, 35.0, usage.FiveHour.Utilization)
						require.Nil(t, usage.SevenDay)
					}
					if parentType == AccountTypeWeb && result[parent.ID] != nil {
						require.NotNil(t, result[parent.ID].FiveHour)
						require.NotNil(t, result[parent.ID].OpenAIImageGen)
					}
				})
			}
		}
	}
}

func TestExcelUsageResourceWaitsForPersistenceAndForceIntent(t *testing.T) {
	var calls atomic.Int32
	body := fmt.Sprintf(`{"rate_limit":{"primary_window":{"used_percent":35,"limit_window_seconds":18000,"reset_at":%d}}}`, time.Now().Add(time.Hour).Unix())
	svc, repo, parent, child := newExcelInitialUsageFixture(t, excelInitialQuotaHandler(t, &calls, body))
	parent.Type = AccountTypeOAuth
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	repo.beforeWrite = func(id int64, extra map[string]any) { once.Do(func() { close(started); <-release }) }
	done := make(chan *UsageInfo, 1)
	go func() { usage, _ := svc.GetUsage(context.Background(), child.ID); done <- usage }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("persistence did not start")
	}
	waiting := make(chan *UsageInfo, 1)
	go func() { usage, _ := svc.GetUsage(context.Background(), child.ID); waiting <- usage }()
	select {
	case <-waiting:
		t.Fatal("Excel read returned before snapshot persistence")
	case <-time.After(20 * time.Millisecond):
	}
	require.EqualValues(t, 1, calls.Load())
	close(release)
	usage := <-done
	require.NotNil(t, usage.FiveHour)
	require.Equal(t, 35.0, usage.FiveHour.Utilization)
	require.Equal(t, 35.0, (<-waiting).FiveHour.Utilization)
	_, err := svc.GetUsage(context.Background(), child.ID)
	require.NoError(t, err)
	require.EqualValues(t, 1, calls.Load(), "ordinary refresh reuses the persisted snapshot")
	forced, err := svc.GetUsage(context.Background(), child.ID, true)
	require.NoError(t, err)
	require.Empty(t, forced.Error)
	require.EqualValues(t, 2, calls.Load(), "a cached normal request cannot downgrade force")
}

func TestExcelUsageSaturatedSnapshotPreservesResourceIsolation(t *testing.T) {
	for _, parentType := range []string{AccountTypeOAuth, AccountTypeWeb} {
		t.Run(parentType, func(t *testing.T) {
			var calls atomic.Int32
			reset := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
			body := fmt.Sprintf(`{"rate_limit":{"primary_window":{"used_percent":100,"limit_window_seconds":18000,"reset_at":%d}}}`, reset.Unix())
			svc, repo, parent, child := newExcelInitialUsageFixture(t, excelInitialQuotaHandler(t, &calls, body))
			parent.Type = parentType
			usage, err := svc.GetUsage(context.Background(), child.ID, true)
			require.NoError(t, err)
			require.Empty(t, usage.Error)
			require.NotNil(t, usage.FiveHour)
			require.Equal(t, 100.0, usage.FiveHour.Utilization)
			require.Equal(t, &reset, usage.FiveHour.ResetsAt)
			persisted, err := repo.GetByID(context.Background(), parent.ID)
			require.NoError(t, err)
			require.Equal(t, 100.0, persisted.Extra["codex_5h_used_percent"])
			require.Equal(t, reset.Format(time.RFC3339), persisted.Extra["codex_5h_reset_at"])
			if parentType == AccountTypeOAuth {
				require.Equal(t, &reset, persisted.RateLimitResetAt)
			} else {
				// Backend-only Web accounts expose WHAM usage without inheriting
				// the Codex cooldown into their independent product quota.
				require.Nil(t, persisted.RateLimitResetAt)
			}
			require.Nil(t, child.RateLimitResetAt)
			require.Empty(t, child.Extra)
			require.EqualValues(t, 1, calls.Load())
		})
	}
}

func TestExcelUsageRefreshPreservesConcurrentSafetyState(t *testing.T) {
	for _, parentType := range []string{AccountTypeOAuth, AccountTypeWeb} {
		for _, percent := range []int{35, 100} {
			t.Run(fmt.Sprintf("%s/%d", parentType, percent), func(t *testing.T) {
				var calls atomic.Int32
				reset := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
				body := fmt.Sprintf(`{"rate_limit":{"primary_window":{"used_percent":%d,"limit_window_seconds":18000,"reset_at":%d}}}`, percent, reset.Unix())
				svc, repo, parent, child := newExcelInitialUsageFixture(t, excelInitialQuotaHandler(t, &calls, body))
				parent.Type = parentType
				// A separate safety action can arrive while the upstream read is in flight.
				repo.beforeWrite = func(_ int64, _ map[string]any) {
					repo.mu.Lock()
					defer repo.mu.Unlock()
					parent.Status = StatusError
					parent.ErrorMessage = "administrative safety hold"
					parent.TempUnschedulableUntil = &reset
					parent.OverloadUntil = &reset
				}
				_, err := svc.GetUsage(context.Background(), child.ID, true)
				require.NoError(t, err)
				persisted, err := repo.GetByID(context.Background(), parent.ID)
				require.NoError(t, err)
				require.Equal(t, StatusError, persisted.Status)
				require.Equal(t, "administrative safety hold", persisted.ErrorMessage)
				require.Equal(t, &reset, persisted.TempUnschedulableUntil)
				require.Equal(t, &reset, persisted.OverloadUntil)
				if percent == 100 && parentType == AccountTypeOAuth {
					require.Equal(t, &reset, persisted.RateLimitResetAt)
				} else {
					require.Nil(t, persisted.RateLimitResetAt)
				}
				require.Nil(t, child.RateLimitResetAt)
				require.EqualValues(t, 1, calls.Load())
			})
		}
	}
}

func TestExcelUsageForceFailurePreservesSnapshotAndCoolsDown(t *testing.T) {
	for _, persistence := range []bool{false, true} {
		var calls atomic.Int32
		handler := excelInitialQuotaHandler(t, &calls, ` {"rate_limit":{"primary_window":{"used_percent":35,"limit_window_seconds":18000}}}`)
		svc, repo, parent, child := newExcelInitialUsageFixture(t, func(w http.ResponseWriter, r *http.Request) {
			if !persistence {
				calls.Add(1)
				http.Error(w, "unavailable", 503)
				return
			}
			handler(w, r)
		})
		parent.Extra["codex_5h_used_percent"] = 23.0
		if persistence {
			repo.writeErr = errors.New("write failed")
		}
		usage, err := svc.GetUsage(context.Background(), child.ID, true)
		require.NoError(t, err)
		require.NotEmpty(t, usage.Error)
		require.Equal(t, 23.0, usage.FiveHour.Utilization)
		for i := 0; i < 3; i++ {
			usage, err = svc.GetUsage(context.Background(), child.ID)
			require.NoError(t, err)
			require.Equal(t, 23.0, usage.FiveHour.Utilization)
		}
		require.EqualValues(t, 1, calls.Load(), "ordinary reads respect failed probe cooldown")
		usage, err = svc.GetUsage(context.Background(), child.ID, true)
		require.NoError(t, err)
		require.NotEmpty(t, usage.Error)
		require.EqualValues(t, 2, calls.Load(), "explicit retry bypasses the ordinary cooldown")
		require.Empty(t, repo.writes)
	}
}
