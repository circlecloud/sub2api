package service

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestProxyPoolTelemetryInUseCounters(t *testing.T) {
	t.Parallel()

	telemetry := NewProxyPoolTelemetry(10)
	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)

	telemetry.BeginUse(1, 2, now)
	telemetry.BeginUse(1, 2, now.Add(time.Second))
	if got := telemetry.MemberRuntime(1, 2).InUse; got != 2 {
		t.Fatalf("InUse after BeginUse twice = %d, want 2", got)
	}

	telemetry.EndUse(1, 2)
	telemetry.EndUse(1, 2)
	telemetry.EndUse(1, 2)
	if got := telemetry.MemberRuntime(1, 2).InUse; got != 0 {
		t.Fatalf("InUse after EndUse extra = %d, want 0", got)
	}
}

func TestProxyPoolTelemetryRecordSelection(t *testing.T) {
	t.Parallel()

	telemetry := NewProxyPoolTelemetry(10)
	first := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	second := first.Add(time.Minute)

	telemetry.RecordSelection(1, 2, "https://api.example.com/v1/chat", "api.example.com", first)
	telemetry.RecordSelection(1, 2, "https://user:password@api.example.com/v1/responses?api_key=secret-token#fragment", "api.example.com", second)

	state := telemetry.MemberRuntime(1, 2)
	if state.TotalSelections != 2 {
		t.Fatalf("TotalSelections = %d, want 2", state.TotalSelections)
	}
	if !state.LastSelectedAt.Equal(second) {
		t.Fatalf("LastSelectedAt = %s, want %s", state.LastSelectedAt, second)
	}
	if state.LastTargetURL != "https://api.example.com" || state.LastTargetHost != "api.example.com" {
		t.Fatalf("target fields = %q/%q", state.LastTargetURL, state.LastTargetHost)
	}
}

func TestProxyPoolTelemetryRecordSwitchUpdatesRuntime(t *testing.T) {
	t.Parallel()

	telemetry := NewProxyPoolTelemetry(10)
	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	disabledUntil := now.Add(2 * time.Minute)

	telemetry.RecordSwitch(ProxyPoolSwitchLogEntry{
		CreatedAt:         now,
		PoolID:            1,
		FromMemberID:      2,
		StatusCode:        http.StatusTooManyRequests,
		EventType:         ProxyPoolEventRateLimitSwitch,
		TargetURL:         "https://api.example.com/v1/chat",
		TargetHost:        "api.example.com",
		Error:             "rate limited",
		RetryAfterRaw:     "120",
		RetryAfterSeconds: 120,
		DisabledUntil:     disabledUntil,
		ResponseHeaders:   map[string]string{"Retry-After": "120"},
	})

	state := telemetry.MemberRuntime(1, 2)
	if !state.LastFailureAt.Equal(now) {
		t.Fatalf("LastFailureAt = %s, want %s", state.LastFailureAt, now)
	}
	if state.LastStatusCode != http.StatusTooManyRequests {
		t.Fatalf("LastStatusCode = %d, want %d", state.LastStatusCode, http.StatusTooManyRequests)
	}
	if state.LastTargetURL != "https://api.example.com" {
		t.Fatalf("LastTargetURL = %q", state.LastTargetURL)
	}
	if state.LastTargetHost != "api.example.com" || state.LastEventType != ProxyPoolEventRateLimitSwitch || state.LastError != "rate limited" {
		t.Fatalf("event runtime mismatch: %+v", state)
	}
	if state.LastRetryAfterRaw != "120" || state.LastRetryAfterSeconds != 120 {
		t.Fatalf("retry after mismatch: %+v", state)
	}
	if !state.LastDisabledUntil.Equal(disabledUntil) {
		t.Fatalf("LastDisabledUntil = %s, want %s", state.LastDisabledUntil, disabledUntil)
	}
}

func TestProxyPoolTelemetrySwitchLogCapacityAndSequence(t *testing.T) {
	t.Parallel()

	telemetry := NewProxyPoolTelemetry(2)
	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	telemetry.RecordSwitch(ProxyPoolSwitchLogEntry{CreatedAt: now, PoolID: 1, FromMemberID: 10, Reason: "first"})
	telemetry.RecordSwitch(ProxyPoolSwitchLogEntry{CreatedAt: now.Add(time.Second), PoolID: 1, FromMemberID: 11, Reason: "second"})
	telemetry.RecordSwitch(ProxyPoolSwitchLogEntry{CreatedAt: now.Add(2 * time.Second), PoolID: 1, FromMemberID: 12, Reason: "third"})

	logs := telemetry.Logs(1, 10)
	if len(logs) != 2 {
		t.Fatalf("len(logs) = %d, want 2", len(logs))
	}
	if logs[0].Reason != "third" || logs[1].Reason != "second" {
		t.Fatalf("logs order = [%q, %q], want newest first [third, second]", logs[0].Reason, logs[1].Reason)
	}
	if logs[0].Seq != 3 || logs[1].Seq != 2 {
		t.Fatalf("seqs = [%d, %d], want [3, 2]", logs[0].Seq, logs[1].Seq)
	}
}

func TestProxyPoolTelemetryLogsFiltersPoolAndClampsLimit(t *testing.T) {
	t.Parallel()

	telemetry := NewProxyPoolTelemetry(600)
	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 550; i++ {
		poolID := int64(1)
		if i%10 == 0 {
			poolID = 2
		}
		telemetry.RecordSwitch(ProxyPoolSwitchLogEntry{CreatedAt: now.Add(time.Duration(i) * time.Second), PoolID: poolID})
	}

	poolTwo := telemetry.Logs(2, 1000)
	if len(poolTwo) != 55 {
		t.Fatalf("len(poolTwo) = %d, want 55", len(poolTwo))
	}
	for _, entry := range poolTwo {
		if entry.PoolID != 2 {
			t.Fatalf("unexpected pool id in filtered logs: %d", entry.PoolID)
		}
	}

	all := telemetry.Logs(0, 1000)
	if len(all) != MaxProxyPoolSwitchLogQueryLimit {
		t.Fatalf("len(all) = %d, want %d", len(all), MaxProxyPoolSwitchLogQueryLimit)
	}
}

func TestProxyPoolTelemetryHeaderFiltering(t *testing.T) {
	t.Parallel()

	header := http.Header{}
	header.Set("Retry-After", strings.Repeat("1", 300))
	header.Set("RateLimit-Reset", "60")
	header.Set("X-RateLimit-Remaining", "9")
	header.Set("Authorization", "Bearer secret")
	header.Set("Cookie", "sid=secret")
	header.Set("Set-Cookie", "sid=secret")
	header.Set("X-Other", "ignored")

	filtered := filterProxyPoolRetryHeaders(header)
	if len(filtered) != 3 {
		t.Fatalf("len(filtered) = %d, want 3: %#v", len(filtered), filtered)
	}
	if len(filtered["Retry-After"]) != 256 {
		t.Fatalf("Retry-After length = %d, want 256", len(filtered["Retry-After"]))
	}
	for _, forbidden := range []string{"Authorization", "Cookie", "Set-Cookie", "X-Other"} {
		if _, ok := filtered[forbidden]; ok {
			t.Fatalf("filtered contains forbidden header %q", forbidden)
		}
	}
}

func TestProxyPoolTelemetryRecordSwitchSanitizesResponseHeaders(t *testing.T) {
	t.Parallel()

	telemetry := NewProxyPoolTelemetry(10)
	entry := telemetry.RecordSwitch(ProxyPoolSwitchLogEntry{
		PoolID:       1,
		FromMemberID: 2,
		ResponseHeaders: map[string]string{
			"Retry-After":           strings.Repeat("1", 300),
			"ratelimit-reset":       "60",
			"X-RateLimit-Remaining": "9",
			"Authorization":         "Bearer secret",
			"Cookie":                "sid=secret",
			"Set-Cookie":            "sid=secret",
			"X-Other":               "ignored",
		},
	})

	if len(entry.ResponseHeaders) != 3 {
		t.Fatalf("len(recorded ResponseHeaders) = %d, want 3: %#v", len(entry.ResponseHeaders), entry.ResponseHeaders)
	}
	if len(entry.ResponseHeaders["Retry-After"]) != 256 {
		t.Fatalf("recorded Retry-After length = %d, want 256", len(entry.ResponseHeaders["Retry-After"]))
	}
	if got := entry.ResponseHeaders["RateLimit-Reset"]; got != "60" {
		t.Fatalf("recorded RateLimit-Reset = %q, want 60", got)
	}
	if got := entry.ResponseHeaders["X-RateLimit-Remaining"]; got != "9" {
		t.Fatalf("recorded X-RateLimit-Remaining = %q, want 9", got)
	}
	for _, forbidden := range []string{"Authorization", "Cookie", "Set-Cookie", "X-Other"} {
		if _, ok := entry.ResponseHeaders[forbidden]; ok {
			t.Fatalf("recorded ResponseHeaders contains forbidden header %q", forbidden)
		}
	}

	logs := telemetry.Logs(1, 1)
	if len(logs) != 1 {
		t.Fatalf("len(logs) = %d, want 1", len(logs))
	}
	if len(logs[0].ResponseHeaders) != 3 {
		t.Fatalf("len(logged ResponseHeaders) = %d, want 3: %#v", len(logs[0].ResponseHeaders), logs[0].ResponseHeaders)
	}
	if len(logs[0].ResponseHeaders["Retry-After"]) != 256 {
		t.Fatalf("logged Retry-After length = %d, want 256", len(logs[0].ResponseHeaders["Retry-After"]))
	}
	for _, forbidden := range []string{"Authorization", "Cookie", "Set-Cookie", "X-Other"} {
		if _, ok := logs[0].ResponseHeaders[forbidden]; ok {
			t.Fatalf("logged ResponseHeaders contains forbidden header %q", forbidden)
		}
	}
}

func TestProxyPoolTelemetryTruncatesLongTargetURL(t *testing.T) {
	t.Parallel()

	telemetry := NewProxyPoolTelemetry(10)
	longURL := "https://" + strings.Repeat("x", 600) + ".example"
	entry := telemetry.RecordSwitch(ProxyPoolSwitchLogEntry{PoolID: 1, FromMemberID: 2, TargetURL: longURL})
	if len(entry.TargetURL) != 512 {
		t.Fatalf("recorded TargetURL length = %d, want 512", len(entry.TargetURL))
	}

	state := telemetry.MemberRuntime(1, 2)
	if len(state.LastTargetURL) != 512 {
		t.Fatalf("runtime LastTargetURL length = %d, want 512", len(state.LastTargetURL))
	}
	logs := telemetry.Logs(1, 1)
	if len(logs) != 1 || len(logs[0].TargetURL) != 512 {
		t.Fatalf("logged TargetURL not truncated: %#v", logs)
	}
}
