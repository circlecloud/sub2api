package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestExtractOpenAIWhamUsageSnapshotParsesUsageWindowsAndPlanType(t *testing.T) {
	t.Parallel()

	updates, resetAt, planType, err := extractOpenAIWhamUsageSnapshot(&http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body: io.NopCloser(strings.NewReader(`{
			"plan_type": "PLUS",
			"rate_limit": {
				"primary_window": {
					"used_percent": 100,
					"limit_window_seconds": 604800,
					"reset_after_seconds": 86400
				},
				"secondary_window": {
					"used_percent": 25,
					"limit_window_seconds": 18000,
					"reset_after_seconds": 3600
				}
			}
		}`)),
	})
	require.NoError(t, err)
	require.NotNil(t, updates)
	require.Equal(t, 100.0, updates["codex_7d_used_percent"])
	require.Equal(t, 25.0, updates["codex_5h_used_percent"])
	require.Equal(t, 10080, updates["codex_7d_window_minutes"])
	require.Equal(t, 300, updates["codex_5h_window_minutes"])
	require.Equal(t, "plus", planType)
	require.NotNil(t, resetAt)
	base, err := time.Parse(time.RFC3339, updates["codex_usage_updated_at"].(string))
	require.NoError(t, err)
	require.Equal(t, base.Add(24*time.Hour).Format(time.RFC3339), updates["codex_7d_reset_at"])
	require.Equal(t, base.Add(time.Hour).Format(time.RFC3339), updates["codex_5h_reset_at"])
	require.True(t, resetAt.Equal(base.Add(24*time.Hour)))
}

func TestWhamResetAfterSecondsUsesSuppliedNow(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.February, 17, 10, 0, 0, 750_000_000, time.UTC)
	resetAt := now.Truncate(time.Second).Add(time.Minute).Unix()
	got := whamResetAfterSeconds(nil, &resetAt, now)
	require.NotNil(t, got)
	require.Equal(t, 59, *got)
	require.Equal(t, 49, *whamResetAfterSeconds(nil, &resetAt, now.Add(10*time.Second)))
	require.Zero(t, *whamResetAfterSeconds(nil, &resetAt, now.Add(time.Minute)))
	require.Nil(t, whamResetAfterSeconds(nil, nil, now))

	resetAfter := 120
	require.Equal(t, resetAfter, *whamResetAfterSeconds(&resetAfter, &resetAt, now))
}

func TestWhamSnapshotPreservesAbsoluteResetBoundaries(t *testing.T) {
	t.Parallel()

	// Fractional observation times must not shift either persisted cycle boundary.
	now := time.Date(2026, time.February, 17, 10, 0, 0, 750_000_000, time.UTC)
	resetAfter := 120
	for _, tc := range []struct {
		name       string
		offset     time.Duration
		resetAfter *int
	}{
		{name: "future", offset: 24 * time.Hour},
		{name: "less than one second", offset: time.Second},
		{name: "expired", offset: -time.Second},
		{name: "absolute takes precedence", offset: 24 * time.Hour, resetAfter: &resetAfter},
	} {
		for _, primaryIs7d := range []bool{false, true} {
			mapping := "secondary 7d"
			if primaryIs7d {
				mapping = "primary 7d"
			}
			t.Run(tc.name+"/"+mapping, func(t *testing.T) {
				reset7d := now.Truncate(time.Second).Add(tc.offset)
				reset5h := reset7d.Add(time.Hour)
				unix7d, unix5h := reset7d.Unix(), reset5h.Unix()
				window7d, window5h := 604800, 18000
				used := 100.0
				sevenDay := &openAIWhamUsageWindow{UsedPercent: &used, LimitWindowSeconds: &window7d, ResetAt: &unix7d, ResetAfterSeconds: tc.resetAfter}
				fiveHour := &openAIWhamUsageWindow{UsedPercent: &used, LimitWindowSeconds: &window5h, ResetAt: &unix5h, ResetAfterSeconds: tc.resetAfter}
				rateLimit := &openAIWhamRateLimit{PrimaryWindow: fiveHour, SecondaryWindow: sevenDay}
				if primaryIs7d {
					rateLimit.PrimaryWindow, rateLimit.SecondaryWindow = sevenDay, fiveHour
				}

				// Re-observing the same upstream cycle must retain the exact absolute times.
				for _, observedAt := range []time.Time{now, now.Add(10 * time.Second)} {
					snapshot := buildOpenAICodexSnapshotFromWhamUsage(rateLimit, observedAt)
					require.NotNil(t, snapshot)
					updates := buildCodexUsageExtraUpdates(snapshot, observedAt)
					require.Equal(t, reset7d.Format(time.RFC3339), updates["codex_7d_reset_at"])
					require.Equal(t, reset5h.Format(time.RFC3339), updates["codex_5h_reset_at"])
					// Both exhausted windows must reset before the account can resume.
					require.Equal(t, &reset5h, codexRateLimitResetAtFromSnapshot(snapshot, observedAt))

					available := 35.0
					if primaryIs7d {
						snapshot.SecondaryUsedPercent = &available
					} else {
						snapshot.PrimaryUsedPercent = &available
					}
					// A later reset on an available window must not prolong cooldown;
					// an exhausted window whose absolute reset passed must not block.
					if reset7d.After(observedAt) {
						require.Equal(t, &reset7d, codexRateLimitResetAtFromSnapshot(snapshot, observedAt))
					} else {
						require.Nil(t, codexRateLimitResetAtFromSnapshot(snapshot, observedAt))
					}

					if primaryIs7d {
						snapshot.PrimaryUsedPercent = nil
						snapshot.SecondaryUsedPercent = &used
					} else {
						snapshot.SecondaryUsedPercent = nil
						snapshot.PrimaryUsedPercent = &used
					}
					require.Equal(t, &reset5h, codexRateLimitResetAtFromSnapshot(snapshot, observedAt))
				}
			})
		}
	}
}

func TestWhamSingleWindowSnapshotCompleteness(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		seconds int
		window  string
	}{
		{"weekly only", 604800, "7d"},
		{"short only", 18000, "5h"},
	} {
		for _, slot := range []string{"primary_window", "secondary_window"} {
			t.Run(tc.name+"/"+slot, func(t *testing.T) {
				body := fmt.Sprintf(`{"rate_limit":{%q:{"used_percent":0,"limit_window_seconds":%d,"reset_after_seconds":3600}}}`, slot, tc.seconds)
				updates, resetAt, _, err := extractOpenAIWhamUsageSnapshot(&http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))})
				require.NoError(t, err)
				require.Nil(t, resetAt)
				require.NotEmpty(t, updates["codex_usage_complete_at"])
				// Exercise JSONB-compatible nulls after persistence, not just pointer values.
				encoded, err := json.Marshal(updates)
				require.NoError(t, err)
				require.NoError(t, json.Unmarshal(encoded, &updates))
				account := &Account{ID: 42, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: updates}
				now := time.Now()
				usage := &UsageInfo{}
				applyExtraToUsage(usage, account.Extra, now)
				if tc.window == "7d" {
					require.Nil(t, usage.FiveHour)
					require.NotNil(t, usage.SevenDay)
					require.Zero(t, usage.SevenDay.Utilization)
				} else {
					require.NotNil(t, usage.FiveHour)
					require.Nil(t, usage.SevenDay)
					require.Zero(t, usage.FiveHour.Utilization)
				}
				for _, ws := range []bool{false, true} {
					account.Extra["openai_oauth_responses_websockets_v2_enabled"] = ws
					require.False(t, shouldRefreshOpenAICodexSnapshot(account, usage, now))
					require.True(t, shouldRefreshOpenAICodexSnapshot(account, usage, now.Add(openAIProbeCacheTTL)))
				}
				// No token keeps this test offline; the probe cache records attempts.
				svc := &AccountUsageService{cache: &UsageCache{}, usageLogRepo: &usagePredictionLogRepoStub{}}
				for i := 0; i < 2; i++ {
					got, err := svc.getOpenAIUsage(context.Background(), account, false)
					require.NoError(t, err)
					require.Empty(t, got.ErrorCode)
					if tc.window == "7d" {
						require.Nil(t, got.FiveHour)
						require.NotNil(t, got.SevenDay)
						require.Zero(t, got.SevenDay.Utilization)
					} else {
						require.NotNil(t, got.FiveHour)
						require.Nil(t, got.SevenDay)
						require.Zero(t, got.FiveHour.Utilization)
					}
				}
				_, attempted := svc.cache.openAIProbeCache.Load(account.ID)
				require.False(t, attempted, "fresh single-window snapshots must not probe")
				svc.cache.openAIProbeCache.Store(account.ID, now)
				got, err := svc.getOpenAIUsage(context.Background(), account, true)
				require.NoError(t, err)
				require.Equal(t, errorCodeQuotaRefreshFailed, got.ErrorCode)
				require.Contains(t, got.Error, "no access token")
				require.Equal(t, "passive", got.Source)
				require.Equal(t, usage.UpdatedAt, got.UpdatedAt, "failed refresh must retain the observation time")
				retained, absent := got.FiveHour, got.SevenDay
				if tc.window == "7d" {
					retained, absent = got.SevenDay, got.FiveHour
				}
				require.Nil(t, absent, "statistics must not manufacture an explicitly absent quota window")
				require.NotNil(t, retained)
				require.Zero(t, retained.Utilization)
				require.False(t, retained.UtilizationUnknown)
				require.Equal(t, &WindowStats{Requests: 408, Tokens: 38800000, Cost: 55.03, StandardCost: 50, UserCost: 5.35}, retained.WindowStats)
				until := now.Add(time.Hour)
				account.RateLimitResetAt = &until
				require.True(t, shouldRefreshOpenAICodexSnapshot(account, usage, now))
			})
		}
	}
}

func TestWhamUnknownSnapshotFailureRetainsRetry(t *testing.T) {
	t.Parallel()
	account := &Account{ID: 43, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	svc := &AccountUsageService{cache: &UsageCache{}}
	// Missing credentials fail before any network request.
	usage, err := svc.getOpenAIUsage(context.Background(), account, false)
	require.NoError(t, err)
	require.Nil(t, usage.FiveHour)
	require.Nil(t, usage.SevenDay, "unknown snapshot must not invent a window")
	applyExtraToUsage(usage, account.Extra, time.Now())
	require.Nil(t, usage.SevenDay)
	require.NotContains(t, account.Extra, "codex_usage_complete_at")
	attempted, ok := svc.cache.openAIProbeCache.Load(account.ID)
	require.True(t, ok, "initial unknown snapshots must probe")
	failure, ok := attempted.(openAIProbeFailure)
	require.True(t, ok, "failed discovery must use the failure cooldown")
	at := failure.at
	require.True(t, shouldRefreshOpenAICodexSnapshot(account, usage, at))
	require.False(t, svc.shouldProbeOpenAICodexSnapshot(account.ID, at.Add(apiErrorCacheTTL-time.Nanosecond)))
	require.True(t, svc.shouldProbeOpenAICodexSnapshot(account.ID, at.Add(apiErrorCacheTTL)))
}

func TestWhamSnapshotIncompleteOrFailedDoesNotConfirmAbsence(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		body      string
		status    int
		wantError bool
	}{
		{"empty body object", `{}`, 200, false},
		{"no rate limit", `{"rate_limit":null}`, 200, false},
		{"unknown windows", `{"rate_limit":{}}`, 200, false},
		{"both null", `{"rate_limit":{"primary_window":null,"secondary_window":null}}`, 200, false},
		{"missing percent", `{"rate_limit":{"primary_window":{"limit_window_seconds":604800}}}`, 200, false},
		{"missing duration", `{"rate_limit":{"primary_window":{"used_percent":0}}}`, 200, false},
		{"partial second window", `{"rate_limit":{"primary_window":{"used_percent":0,"limit_window_seconds":604800},"secondary_window":{}}}`, 200, false},
		{"invalid duration", `{"rate_limit":{"primary_window":{"used_percent":0,"limit_window_seconds":0}}}`, 200, false},
		{"truncated JSON", `{"rate_limit":`, 200, true},
		{"rate limited", `{"rate_limit":{"primary_window":{"used_percent":0,"limit_window_seconds":604800}}}`, 429, true},
		{"server error", `{"rate_limit":{"primary_window":{"used_percent":0,"limit_window_seconds":604800}}}`, 500, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			updates, _, _, err := extractOpenAIWhamUsageSnapshot(&http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))})
			if tc.wantError {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			require.NotContains(t, updates, "codex_usage_complete_at")
			account := &Account{Extra: updates}
			usage := &UsageInfo{}
			applyExtraToUsage(usage, updates, time.Now())
			require.True(t, shouldRefreshOpenAICodexSnapshot(account, usage, time.Now()))
		})
	}
}

func TestCodexPartialHeadersDoNotRenewWindowCompleteness(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	headers := make(http.Header)
	headers.Set("x-codex-primary-used-percent", "20")
	headers.Set("x-codex-primary-window-minutes", "10080")
	updates, _, err := extractOpenAICodexProbeSnapshot(&http.Response{StatusCode: http.StatusOK, Header: headers})
	require.NoError(t, err)
	require.Equal(t, 20.0, updates["codex_7d_used_percent"])
	require.NotContains(t, updates, "codex_usage_complete_at")
	require.NotContains(t, updates, "codex_5h_used_percent")
	for _, completeAt := range []any{nil, "invalid", now.Add(-openAIProbeCacheTTL - time.Minute).Format(time.RFC3339), now.Add(time.Hour).Format(time.RFC3339)} {
		account := &Account{Extra: map[string]any{"codex_usage_complete_at": completeAt}}
		mergeAccountExtra(account, updates)
		usage := &UsageInfo{}
		applyExtraToUsage(usage, account.Extra, now)
		require.True(t, shouldRefreshOpenAICodexSnapshot(account, usage, now), "completion=%v", completeAt)
	}
	// Timestamp alone is not evidence, and display fallback objects are not involved.
	account := &Account{Extra: map[string]any{"codex_usage_updated_at": now.Format(time.RFC3339), "codex_usage_complete_at": now.Format(time.RFC3339)}}
	require.True(t, shouldRefreshOpenAICodexSnapshot(account, &UsageInfo{}, now))
	// A partial update must retain an independently observed other window.
	account.Extra["codex_5h_used_percent"] = 75.0
	mergeAccountExtra(account, updates)
	require.Equal(t, 75.0, account.Extra["codex_5h_used_percent"])
}

func TestWhamCompleteSnapshotReplacesDisappearingWindows(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	account := &Account{Extra: map[string]any{
		"codex_5h_used_percent": 100.0, "codex_5h_reset_at": now.Add(time.Hour).Format(time.RFC3339),
		"codex_5h_reset_after_seconds": 3600, "codex_5h_window_minutes": 300,
		"codex_7d_used_percent": 90.0, "codex_secondary_used_percent": 100.0,
	}}
	usage := &UsageInfo{}
	applyExtraToUsage(usage, account.Extra, now)
	require.NotNil(t, usage.FiveHour)
	for _, tc := range []struct {
		seconds int
		absent  string
	}{{604800, "5h"}, {18000, "7d"}, {604800, "5h"}} {
		body := fmt.Sprintf(`{"rate_limit":{"primary_window":{"used_percent":25,"limit_window_seconds":%d},"secondary_window":null}}`, tc.seconds)
		updates, _, _, err := extractOpenAIWhamUsageSnapshot(&http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))})
		require.NoError(t, err)
		mergeAccountExtra(account, updates)
		applyExtraToUsage(usage, account.Extra, now)
		require.Nil(t, buildCodexUsageProgressFromExtra(account.Extra, tc.absent, now))
		if tc.absent == "5h" {
			require.Nil(t, usage.FiveHour)
			require.Equal(t, 25.0, usage.SevenDay.Utilization)
		} else {
			require.Nil(t, usage.SevenDay)
			require.Equal(t, 25.0, usage.FiveHour.Utilization)
		}
		require.Nil(t, account.Extra["codex_secondary_used_percent"])
		require.Nil(t, account.Extra["codex_5h_reset_at"])
		require.Nil(t, codexRateLimitResetAtFromExtra(account.Extra, now))
	}
}

func TestExtractOpenAIUsageProbeErrorCodeSupportsTopLevelAndDetailCode(t *testing.T) {
	t.Parallel()

	require.Equal(t, "deactivated_workspace", extractOpenAIUsageProbeErrorCode([]byte(`{"code":"deactivated_workspace"}`)))
	require.Equal(t, "deactivated_workspace", extractOpenAIUsageProbeErrorCode([]byte(`{"detail":{"code":"deactivated_workspace"}}`)))
	for _, tc := range []struct {
		name, body, want string
	}{
		{"nested wins", `{"error":{"code":"nested"},"code":"top"}`, "nested"},
		{"detail wins", `{"detail":{"code":"detail"},"code":"top"}`, "detail"},
		{"embedded wins", `{"error":{"message":"{\"error\":{\"code\":\"embedded\"}}"},"code":"top"}`, "embedded"},
		{"numeric code", `{"code":402}`, "402"},
		{"trimmed code", `{"code":" token_revoked "}`, "token_revoked"},
		{"object omitted", `{"code":{"private":"diagnostic"}}`, ""},
		{"array omitted", `{"code":["private"]}`, ""},
		{"boolean omitted", `{"code":true}`, ""},
		{"null omitted", `{"code":null}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, extractOpenAIUsageProbeErrorCode([]byte(tc.body)))
		})
	}
	require.Empty(t, extractUpstreamErrorCode([]byte(`{"code":"deactivated_workspace"}`)), "flat OpenAI probe codes must not enter shared policy")
}
