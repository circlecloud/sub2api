package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCanonicalWhamWritersShareCompleteWindowSemantics(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		complete   bool
	}{
		{"monthly zero", `{"rate_limit":{"primary_window":{"used_percent":0,"limit_window_seconds":2592000,"reset_after_seconds":3600},"secondary_window":null}}`, true},
		{"short only", `{"rate_limit":{"primary_window":{"used_percent":12,"limit_window_seconds":18000,"reset_at":4102444800}}}`, true},
		{"missing percent", `{"rate_limit":{"primary_window":{"limit_window_seconds":18000}}}`, false},
		{"null percent", `{"rate_limit":{"primary_window":{"used_percent":null,"limit_window_seconds":18000}}}`, false},
		{"partial secondary", `{"rate_limit":{"primary_window":{"used_percent":10,"limit_window_seconds":18000},"secondary_window":{}}}`, false},
		{"negative percent", `{"rate_limit":{"primary_window":{"used_percent":-1,"limit_window_seconds":18000}}}`, false},
		{"invalid duration", `{"rate_limit":{"primary_window":{"used_percent":1,"limit_window_seconds":0}}}`, false},
		{"missing envelope", `{}`, false},
		{"null envelope", `{"rate_limit":null}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var usage OpenAIQuotaUsage
			require.NoError(t, json.Unmarshal([]byte(tc.body), &usage))
			passive, _, _, err := extractOpenAIWhamUsageSnapshot(&http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.body))})
			require.NoError(t, err)
			now := time.Now().UTC()
			if stamp, ok := passive["codex_usage_updated_at"].(string); ok {
				now, err = time.Parse(time.RFC3339, stamp)
				require.NoError(t, err)
			}
			manual := buildOpenAIAutoResetUsageUpdates(&usage, now)
			if tc.name == "short only" {
				// The stored timestamp is second precision; elapsed seconds can differ by one.
				for _, key := range []string{"codex_5h_reset_after_seconds", "codex_primary_reset_after_seconds"} {
					require.InDelta(t, passive[key], manual[key], 1)
					delete(passive, key)
					delete(manual, key)
				}
			}
			credits, ok := passive[openaiQuotaCreditsKey].(openAICreditsSnapshot)
			require.True(t, ok, "full WHAM responses include a credit observation independently of window completeness")
			require.Nil(t, credits.Credits, "omitted credits invalidate the prior balance")
			require.Positive(t, credits.FetchedAt)
			require.NotContains(t, manual, openaiQuotaCreditsKey, "the window builder leaves credits to its caller")
			delete(passive, openaiQuotaCreditsKey)
			if len(passive) == 0 {
				require.Empty(t, manual, "a windowless observation cannot manufacture a window patch")
			} else {
				require.Equal(t, passive, manual, "manual/reset and passive WHAM must emit identical window patches")
			}
			_, complete := manual["codex_usage_complete_at"]
			require.Equal(t, tc.complete, complete)
			if tc.name == "monthly zero" {
				require.Equal(t, 0.0, manual["codex_7d_used_percent"])
				require.Equal(t, 43200, manual["codex_7d_window_minutes"])
				for _, key := range []string{"codex_5h_used_percent", "codex_5h_reset_at", "codex_5h_reset_at_relative", "codex_secondary_used_percent", "codex_primary_over_secondary_percent"} {
					require.Contains(t, manual, key)
					require.Nil(t, manual[key])
				}
			}
			if tc.name == "missing percent" || tc.name == "null percent" {
				require.NotContains(t, manual, "codex_5h_used_percent")
				require.NotContains(t, manual, "codex_5h_reset_after_seconds")
				require.NotContains(t, manual, "codex_5h_reset_at")
			}
		})
	}
}

func canonicalSnapshotFixture() (*Account, *Account, *webExcelSnapshotRepo) {
	id := int64(801)
	parent := &Account{ID: id, Platform: PlatformOpenAI, Type: AccountTypeWeb, Status: StatusActive, Credentials: map[string]any{"access_token": "canonical-access", "refresh_token": "canonical-refresh"}, Extra: map[string]any{
		"codex_5h_used_percent": 90.0, "codex_5h_reset_at": "2099-01-01T00:00:00Z",
		"codex_fingerprint": "keep", "chatgpt_image_usage": 42,
		webOAuthSnapshotPrefix + "codex_7d_used_percent": 99.0,
	}}
	child := &Account{ID: 802, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, ParentAccountID: &id, UpstreamProtocol: UpstreamProtocolExcel, QuotaDimension: QuotaDimensionGlobal}
	repo := &webExcelSnapshotRepo{&stubQuotaAccountRepo{accounts: map[int64]*Account{parent.ID: parent, child.ID: child}}}
	return parent, child, repo
}

func TestCanonicalSnapshotCachesAndProjectsResource(t *testing.T) {
	for _, source := range []string{"points", "post reset"} {
		t.Run(source, func(t *testing.T) {
			parent, child, repo := canonicalSnapshotFixture()
			svc := &OpenAIQuotaService{accountRepo: repo}
			usage := &OpenAIQuotaUsage{RateLimit: &OpenAIRateLimit{PrimaryWindow: &OpenAIRateLimitWindow{UsedPercent: 0, LimitWindowSeconds: 2592000, ResetAfterSeconds: 3600}}, RateLimitResetCredits: &OpenAIRateLimitResetCredits{}}
			if source == "points" {
				require.NoError(t, svc.CacheCreditsSnapshot(context.Background(), child.ID, usage))
			} else {
				require.NoError(t, svc.CachePostResetSnapshot(context.Background(), child.ID, usage))
			}
			require.NoError(t, svc.CacheReferralSnapshot(context.Background(), child.ID, &OpenAIReferralEligibility{ShouldShow: true}))
			projected, err := ComposeExcelShadowRuntimeAccount(child, parent)
			require.NoError(t, err)
			require.Nil(t, projected.Extra["codex_5h_used_percent"])
			require.Nil(t, projected.Extra["codex_5h_reset_at"])
			require.Equal(t, 0.0, projected.Extra["codex_7d_used_percent"])
			require.NotEmpty(t, projected.Extra["codex_usage_complete_at"])
			require.Contains(t, parent.Extra, openaiQuotaCreditsKey)
			require.Contains(t, parent.Extra, openAIReferralSnapshotKey)
			require.Equal(t, "keep", projected.Extra["codex_fingerprint"])
			require.Equal(t, 42, parent.Extra["chatgpt_image_usage"])
			require.Equal(t, 99.0, parent.Extra[webOAuthSnapshotPrefix+"codex_7d_used_percent"])
			require.Empty(t, child.Extra)
			require.NotContains(t, repo.extraUpdates, child.ID)
		})
	}
}

func TestCanonicalExcelSnapshotWriteGuards(t *testing.T) {
	for _, state := range []string{"inactive route", "missing status", "parent error", "parent quota", "parent overload", "parent temporary block", "parent business pause", "wrong parent identity", "inactive parent"} {
		t.Run(state, func(t *testing.T) {
			parent, child, repo := canonicalSnapshotFixture()
			future := time.Now().Add(time.Hour)
			switch state {
			case "inactive route":
				child.Status = "inactive"
			case "missing status":
				child.Status = ""
			case "parent error":
				parent.Status = StatusError
			case "parent quota":
				parent.RateLimitResetAt = &future
			case "parent overload":
				parent.OverloadUntil = &future
			case "parent temporary block":
				parent.TempUnschedulableUntil = &future
				parent.TempUnschedulableReason = "Authentication failed (401): invalid or expired credentials"
			case "parent business pause":
				parent.TempUnschedulableUntil = &future
				parent.TempUnschedulableReason = "quota auto pause"
			case "wrong parent identity":
				parent.ID++
			case "inactive parent":
				parent.Status = "inactive"
			}
			svc := &OpenAIQuotaService{accountRepo: repo}
			err := svc.CacheReferralSnapshot(context.Background(), child.ID, &OpenAIReferralEligibility{})
			if state == "inactive parent" || state == "parent quota" || state == "parent business pause" {
				require.NoError(t, err)
				require.Equal(t, 1, repo.extraUpdateCalls)
				require.Contains(t, repo.extraUpdates[parent.ID], openAIReferralSnapshotKey)
				require.NotContains(t, repo.extraUpdates, child.ID)
				if state == "parent quota" {
					require.Equal(t, &future, parent.RateLimitResetAt)
				}
				if state == "parent business pause" {
					require.Equal(t, &future, parent.TempUnschedulableUntil)
					require.Equal(t, "quota auto pause", parent.TempUnschedulableReason)
				}
			} else {
				require.Error(t, err)
				require.Zero(t, repo.extraUpdateCalls)
			}
		})
	}
}

func TestCanonicalPartialHeadersKeepOtherWindows(t *testing.T) {
	parent, child, repo := canonicalSnapshotFixture()
	resetAt := time.Now().Add(time.Hour)
	parent.RateLimitResetAt = &resetAt
	parent.Extra["codex_usage_complete_at"] = "2020-01-01T00:00:00Z"
	headers := http.Header{}
	headers.Set("x-codex-primary-used-percent", "0")
	headers.Set("x-codex-primary-window-minutes", "43200")
	svc := &RateLimitService{accountRepo: repo}
	svc.persistOpenAICodexSnapshot(context.Background(), child, headers)
	require.Equal(t, &resetAt, parent.RateLimitResetAt)
	require.Equal(t, 0.0, parent.Extra["codex_7d_used_percent"])
	require.Equal(t, 90.0, parent.Extra["codex_5h_used_percent"])
	require.Equal(t, "2020-01-01T00:00:00Z", parent.Extra["codex_usage_complete_at"])
	require.Empty(t, child.Extra)
	for _, v := range []string{"NaN", "+Inf", "-1", "bad"} {
		h := http.Header{}
		h.Set("x-codex-primary-used-percent", v)
		require.Nil(t, ParseCodexRateLimitHeaders(h))
	}
	before := repo.extraUpdateCalls
	svc.persistOpenAICodexSnapshot(context.Background(), child, http.Header{"X-Token-Usage": []string{"42"}})
	child.UpstreamProtocol = UpstreamProtocolDefault
	child.QuotaDimension = QuotaDimensionSpark
	svc.persistOpenAICodexSnapshot(context.Background(), child, headers)
	require.Equal(t, before, repo.extraUpdateCalls)
}

type canonicalHeaderWrite struct {
	id      int64
	updates map[string]any
}

type canonicalHeaderRepo struct {
	*stubQuotaAccountRepo
	writes chan canonicalHeaderWrite
}

func (r *canonicalHeaderRepo) UpdateExtra(_ context.Context, id int64, updates map[string]any) error {
	r.writes <- canonicalHeaderWrite{id: id, updates: updates}
	return nil
}

func TestCanonicalGatewayHeadersResolveExcelResource(t *testing.T) {
	for _, state := range []string{"excel", "ordinary web", "spark", "inactive excel", "blocked parent", "missing parent", "no global headers"} {
		t.Run(state, func(t *testing.T) {
			parent, child, base := canonicalSnapshotFixture()
			repo := &canonicalHeaderRepo{stubQuotaAccountRepo: base.stubQuotaAccountRepo, writes: make(chan canonicalHeaderWrite, 1)}
			id := child.ID
			headers := http.Header{}
			headers.Set("x-codex-primary-used-percent", "0")
			headers.Set("x-codex-primary-window-minutes", "43200")
			switch state {
			case "ordinary web":
				id = parent.ID
			case "spark":
				child.UpstreamProtocol = UpstreamProtocolDefault
				child.QuotaDimension = QuotaDimensionSpark
			case "inactive excel":
				child.Status = "inactive"
			case "blocked parent":
				parent.Status = StatusError
			case "missing parent":
				delete(repo.accounts, parent.ID)
			case "no global headers":
				headers = http.Header{"X-Token-Usage": []string{"42"}}
			}
			svc := &OpenAIGatewayService{accountRepo: repo, codexSnapshotThrottle: newAccountWriteThrottle(time.Hour)}
			svc.UpdateCodexUsageSnapshotFromHeaders(context.Background(), id, headers)
			if state == "excel" || state == "ordinary web" {
				select {
				case write := <-repo.writes:
					require.Equal(t, parent.ID, write.id)
					require.Equal(t, 0.0, write.updates["codex_7d_used_percent"])
					require.NotContains(t, write.updates, "codex_usage_complete_at")
					require.NotContains(t, write.updates, "codex_5h_used_percent")
				case <-time.After(2 * time.Second):
					t.Fatal("expected resource snapshot write")
				}
			} else {
				require.Empty(t, repo.writes)
			}
		})
	}
}

func TestCanonicalLegacyFieldsDoNotSupplyUsage(t *testing.T) {
	account := &Account{Platform: PlatformOpenAI, Type: AccountTypeWeb, Extra: map[string]any{webOAuthSnapshotPrefix + "codex_5h_used_percent": 99.0, "chatgpt_image_usage": 42, "codex_fingerprint": "keep"}}
	usage := &UsageInfo{}
	applyExtraToUsage(usage, openAIOAuthSnapshotExtra(account), time.Now())
	require.Nil(t, usage.FiveHour)
	require.Nil(t, usage.SevenDay)
	require.Nil(t, openAIOAuthSnapshotExtra(nil))
}
