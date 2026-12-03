package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestOpenAIQuotaSnapshotResourceOwnership(t *testing.T) {
	for _, kind := range []string{"excel", "spark", "ordinary"} {
		for _, cache := range []string{"reset credits", "points", "post reset", "post reset without windows"} {
			t.Run(kind+"/"+cache, func(t *testing.T) {
				parentID := int64(100)
				parent := &Account{ID: parentID, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Credentials: map[string]any{"access_token": "snapshot-access", "refresh_token": "snapshot-refresh"}, Extra: map[string]any{"parent_only": true}}
				account := &Account{ID: 200, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Extra: map[string]any{"route_only": true}}
				wantID := account.ID
				switch kind {
				case "excel":
					account.ParentAccountID = &parentID
					account.UpstreamProtocol = UpstreamProtocolExcel
					account.QuotaDimension = QuotaDimensionGlobal
					wantID = parentID
				case "spark":
					account.ParentAccountID = &parentID
					account.QuotaDimension = QuotaDimensionSpark
				}
				repo := &stubQuotaAccountRepo{accounts: map[int64]*Account{parentID: parent, account.ID: account}}
				svc := &OpenAIQuotaService{accountRepo: repo}
				balance := "42.75"
				usage := &OpenAIQuotaUsage{
					FetchedAt:             time.Now().Unix(),
					Credits:               &OpenAICredits{HasCredits: true, Balance: &balance},
					RateLimitResetCredits: &OpenAIRateLimitResetCredits{AvailableCount: 1, Credits: []OpenAIRateLimitResetCreditDetail{{ExpiresAt: "2099-01-01T00:00:00Z"}}},
					RateLimit:             &OpenAIRateLimit{PrimaryWindow: &OpenAIRateLimitWindow{UsedPercent: 25, LimitWindowSeconds: 18000, ResetAfterSeconds: 9000}},
				}
				if kind == "excel" {
					usage.creditsScope = openAICodexCreditsScope(parent)
				}
				var err error
				switch cache {
				case "reset credits":
					err = svc.CacheResetCreditsSnapshot(context.Background(), account.ID, usage.RateLimitResetCredits)
				case "points":
					err = svc.CacheCreditsSnapshot(context.Background(), account.ID, usage)
				case "post reset":
					err = svc.CachePostResetSnapshot(context.Background(), account.ID, usage)
				case "post reset without windows":
					usage.RateLimit = nil
					err = svc.CachePostResetSnapshot(context.Background(), account.ID, usage)
				}
				require.NoError(t, err)
				require.Equal(t, 1, repo.extraUpdateCalls)
				require.Len(t, repo.extraUpdates, 1)
				require.Contains(t, repo.extraUpdates, wantID)
				updates := repo.extraUpdates[wantID]
				if cache != "points" {
					require.Equal(t, usage.RateLimitResetCredits, updates[openaiQuotaResetCreditsKey])
				}
				if cache != "reset credits" {
					require.Equal(t, openAICreditsSnapshot{Credits: usage.Credits, FetchedAt: usage.FetchedAt}, updates[openaiQuotaCreditsKey])
					if kind == "excel" {
						require.Equal(t, openAICodexCreditsScope(parent), updates[openAICodexCreditsScopeKey])
					}
				}
				if (cache == "post reset" || cache == "points") && kind != "spark" {
					require.Equal(t, 25.0, updates["codex_5h_used_percent"])
				} else {
					require.NotContains(t, updates, "codex_5h_used_percent")
				}
				require.NotContains(t, updates, "codex_spark_5h_used_percent")
				require.Equal(t, map[string]any{"parent_only": true}, parent.Extra)
				require.Equal(t, map[string]any{"route_only": true}, account.Extra)
			})
		}
	}
}

func TestOpenAIQuotaExcelSnapshotRejectsInvalidParentObservation(t *testing.T) {
	const parentID, shadowID = int64(100), int64(200)
	now := time.Now()
	for _, tc := range []struct {
		name           string
		scopeAccountID int64
		fetchedAt      int64
	}{
		{"scope mismatch", shadowID, now.Unix()},
		{"expired", parentID, now.Add(-openAIProbeCacheTTL - time.Minute).Unix()},
	} {
		for _, cache := range []string{"points", "post reset"} {
			t.Run(cache+"/"+tc.name, func(t *testing.T) {
				parent := &Account{ID: parentID, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Credentials: map[string]any{"access_token": "snapshot-access"}, Extra: map[string]any{"parent_only": true}}
				account := &Account{ID: shadowID, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, ParentAccountID: &parent.ID, UpstreamProtocol: UpstreamProtocolExcel, QuotaDimension: QuotaDimensionGlobal, Extra: map[string]any{"route_only": true}}
				repo := &stubQuotaAccountRepo{accounts: map[int64]*Account{parentID: parent, shadowID: account}}
				svc := &OpenAIQuotaService{accountRepo: repo}
				usage := &OpenAIQuotaUsage{
					FetchedAt:             tc.fetchedAt,
					creditsScope:          openAICodexCreditsScopeForIdentity(tc.scopeAccountID, parent.GetChatGPTAccountID(), parent.GetOpenAIAccessToken()),
					Credits:               &OpenAICredits{HasCredits: true},
					RateLimitResetCredits: &OpenAIRateLimitResetCredits{AvailableCount: 0},
					RateLimit:             &OpenAIRateLimit{PrimaryWindow: &OpenAIRateLimitWindow{UsedPercent: 25, LimitWindowSeconds: 18000, ResetAfterSeconds: 9000}},
				}
				var err error
				switch cache {
				case "points":
					err = svc.CacheCreditsSnapshot(context.Background(), account.ID, usage)
				case "post reset":
					err = svc.CachePostResetSnapshot(context.Background(), account.ID, usage)
				}
				require.NoError(t, err)
				require.Zero(t, repo.extraUpdateCalls)
				require.Empty(t, repo.extraUpdates)
				require.Equal(t, map[string]any{"parent_only": true}, parent.Extra)
				require.Equal(t, map[string]any{"route_only": true}, account.Extra)
			})
		}
	}
}

func TestWebExcelOAuthSnapshotsShareCanonicalResource(t *testing.T) {
	ctx := context.Background()
	id := int64(100)
	parent := &Account{ID: id, Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{"access_token": "snapshot-access", "refresh_token": "snapshot-refresh"}, Extra: map[string]any{"codex_5h_used_percent": 99.0, "web_value": true}}
	child := &Account{ID: 200, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, ParentAccountID: &id, UpstreamProtocol: UpstreamProtocolExcel}
	repo := &stubQuotaAccountRepo{accounts: map[int64]*Account{100: parent, 200: child}}
	svc := &OpenAIQuotaService{accountRepo: repo}
	usage := &OpenAIQuotaUsage{FetchedAt: time.Now().Unix(), RateLimit: &OpenAIRateLimit{PrimaryWindow: &OpenAIRateLimitWindow{UsedPercent: 25, LimitWindowSeconds: 18000, ResetAfterSeconds: 9000}}, RateLimitResetCredits: &OpenAIRateLimitResetCredits{AvailableCount: 0}}
	require.NoError(t, svc.CachePostResetSnapshot(ctx, child.ID, usage))
	updates := repo.extraUpdates[id]
	require.Equal(t, 25.0, updates["codex_5h_used_percent"])
	require.NotContains(t, updates, webOAuthSnapshotPrefix+"codex_5h_used_percent")
	for key, value := range updates {
		parent.Extra[key] = value
	}
	require.NoError(t, svc.CacheReferralSnapshot(ctx, child.ID, &OpenAIReferralEligibility{ShouldShow: true}))
	require.Contains(t, repo.extraUpdates[id], openAIReferralSnapshotKey)
	require.NotContains(t, repo.extraUpdates, child.ID)
	runtime, err := ComposeExcelShadowRuntimeAccount(child, parent)
	require.NoError(t, err)
	require.Equal(t, 25.0, runtime.Extra["codex_5h_used_percent"])
	require.Equal(t, 25.0, parent.Extra["codex_5h_used_percent"])
	usageService := &AccountUsageService{accountRepo: repo}
	snapshot, err := usageService.getCachedUsageForAccount(ctx, child)
	require.NoError(t, err)
	require.NotNil(t, snapshot.FiveHour)
	require.Equal(t, 25.0, snapshot.FiveHour.Utilization)
	require.Equal(t, AccountTypeWeb, parent.Type)
}

func TestWebExcelCachedQuotaPredictionWindows(t *testing.T) {
	for _, state := range []string{"referral only", "real monthly window", "history only", "missing snapshot"} {
		t.Run(state, func(t *testing.T) {
			ctx := context.Background()
			now := time.Now().UTC().Truncate(time.Second)
			parentID := int64(15707)
			parent := &Account{ID: parentID, Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{"plan_type": "free"}, Extra: map[string]any{
				openAIReferralSnapshotKey: map[string]any{"should_show": true},
			}}
			child := &Account{ID: 15708, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, ParentAccountID: &parentID, UpstreamProtocol: UpstreamProtocolExcel, QuotaDimension: QuotaDimensionGlobal}
			repo := &stubQuotaAccountRepo{accounts: map[int64]*Account{parent.ID: parent, child.ID: child}}
			cache := &predictionMemoryCache{}
			logs := &predictionIntervalStub{}
			svc := &AccountUsageService{accountRepo: repo, quotaPredictionService: NewQuotaPredictionService(cache, logs)}
			reset := now.Add(24 * time.Hour)
			switch state {
			case "real monthly window":
				parent.Extra["codex_7d_used_percent"] = 35.0
				parent.Extra["codex_7d_window_minutes"] = 43200
				parent.Extra["codex_7d_reset_at"] = reset.Format(time.RFC3339)
			case "history only":
				require.NoError(t, cache.Set(ctx, parent.ID, "codex", &QuotaPredictionDocument{RecentResets: []QuotaPredictionReset{{CycleID: "parent-history", WindowMinutes: 43200, ResetTime: now.Add(-time.Hour)}}}))
			case "missing snapshot":
				delete(parent.Extra, openAIReferralSnapshotKey)
			}
			parentBefore, childBefore := *parent, *child
			parentExtraBefore := make(map[string]any, len(parent.Extra))
			for key, value := range parent.Extra {
				parentExtraBefore[key] = value
			}
			setsBefore := cache.sets
			usage, err := svc.getCachedUsageForAccount(ctx, child)
			require.NoError(t, err)
			require.Nil(t, usage.FiveHour)
			switch state {
			case "real monthly window":
				require.NotNil(t, usage.SevenDay)
				require.NotNil(t, usage.SevenDay.WindowMinutes)
				require.Equal(t, 43200, *usage.SevenDay.WindowMinutes)
				require.Equal(t, 35.0, usage.SevenDay.Utilization)
				require.Equal(t, &reset, usage.SevenDay.ResetsAt)
				require.Nil(t, usage.SevenDay.Prediction)
			case "history only":
				require.NotNil(t, usage.SevenDay)
				require.Nil(t, usage.SevenDay.WindowMinutes)
				require.Nil(t, usage.SevenDay.ResetsAt)
				require.NotNil(t, usage.SevenDay.Prediction)
				require.Nil(t, usage.SevenDay.Prediction.Current)
				require.Len(t, usage.SevenDay.Prediction.RecentResets, 1)
				require.Equal(t, "parent-history", usage.SevenDay.Prediction.RecentResets[0].CycleID)
			default:
				require.Nil(t, usage.SevenDay)
			}
			if state != "real monthly window" {
				require.Equal(t, "snapshot_unavailable", usage.ErrorCode)
			} else {
				require.Empty(t, usage.ErrorCode)
			}
			require.Equal(t, parentBefore, *parent)
			require.Equal(t, parentExtraBefore, parent.Extra)
			require.Equal(t, childBefore, *child)
			require.Zero(t, repo.extraUpdateCalls)
			require.Empty(t, repo.extraUpdates)
			require.Zero(t, logs.calls)
			if state == "history only" {
				// Reading history still normalizes its legacy fields in the parent cache.
				require.Equal(t, setsBefore+1, cache.sets)
			} else {
				require.Equal(t, setsBefore, cache.sets)
			}
			childPrediction, err := cache.Get(ctx, child.ID, "codex")
			require.NoError(t, err)
			require.Nil(t, childPrediction)
			if state != "history only" {
				require.Empty(t, cache.docs)
			}
		})
	}
}

func TestOpenAIQuotaExcelSnapshotResolutionFailsClosed(t *testing.T) {
	for _, state := range []string{"missing account", "nil account", "missing parent", "nil parent", "shadow parent", "non oauth parent", "non openai parent", "invalid child type"} {
		t.Run(state, func(t *testing.T) {
			parentID := int64(100)
			account := &Account{ID: 200, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, ParentAccountID: &parentID, UpstreamProtocol: UpstreamProtocolExcel}
			parent := &Account{ID: parentID, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
			repo := &stubQuotaAccountRepo{accounts: map[int64]*Account{100: parent, 200: account}}
			switch state {
			case "missing account":
				delete(repo.accounts, 200)
			case "nil account":
				repo.accounts[200] = nil
			case "missing parent":
				delete(repo.accounts, 100)
			case "nil parent":
				repo.accounts[100] = nil
			case "shadow parent":
				parent.ParentAccountID = &parentID
			case "non oauth parent":
				parent.Type = AccountTypeAPIKey
			case "non openai parent":
				parent.Platform = PlatformAnthropic
			case "invalid child type":
				account.Type = AccountTypeAPIKey
			}
			svc := &OpenAIQuotaService{accountRepo: repo}
			usage := &OpenAIQuotaUsage{RateLimitResetCredits: &OpenAIRateLimitResetCredits{AvailableCount: 0}}
			require.Error(t, svc.CacheResetCreditsSnapshot(context.Background(), 200, usage.RateLimitResetCredits))
			require.Error(t, svc.CacheCreditsSnapshot(context.Background(), 200, usage))
			require.Error(t, svc.CachePostResetSnapshot(context.Background(), 200, usage))
			require.Zero(t, repo.extraUpdateCalls)
			require.Empty(t, repo.extraUpdates)
		})
	}
}

func TestOpenAIQuotaExcelRefreshCachesRateLimitedParentOnly(t *testing.T) {
	// Match the local OAuth/global parent and active Excel/global child shape;
	// use an active parent to isolate inference 429 from credential errors.
	parentID := int64(15709)
	limitedAt, resetAt := time.Now().Add(-time.Hour), time.Now().Add(24*time.Hour)
	parent := &Account{ID: parentID, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, UpstreamProtocol: UpstreamProtocolDefault, QuotaDimension: QuotaDimensionGlobal, RateLimitedAt: &limitedAt, RateLimitResetAt: &resetAt, Credentials: map[string]any{"chatgpt_account_id": "parent-workspace", "access_token": "parent-test-token", "expires_at": time.Now().Add(time.Hour).Format(time.RFC3339)}}
	child := &Account{ID: 15710, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, ParentAccountID: &parentID, UpstreamProtocol: UpstreamProtocolExcel, QuotaDimension: QuotaDimensionGlobal}
	repo := &stubQuotaAccountRepo{accounts: map[int64]*Account{parent.ID: parent, child.ID: child}}
	tokens := &stubQuotaTokenCache{tokens: map[string]string{OpenAITokenCacheKey(parent): "parent-test-token"}}
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		require.Equal(t, http.MethodGet, r.Method)
		require.Equal(t, "Bearer parent-test-token", r.Header.Get("Authorization"))
		require.Equal(t, "parent-workspace", r.Header.Get("ChatGPT-Account-ID"))
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/backend-api/wham/usage":
			_, _ = w.Write([]byte(`{"rate_limit_reset_credits":{"available_count":1},"credits":{"has_credits":true,"unlimited":false,"balance":"42.75"}}`))
		case "/backend-api/wham/rate-limit-reset-credits":
			_, _ = w.Write([]byte(`{"available_count":1,"credits":[{"expires_at":"2099-01-01T00:00:00Z"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	svc := NewOpenAIQuotaService(repo, nil, NewOpenAITokenProvider(repo, tokens, nil), newQuotaRedirectingFactory(server), nil)
	usage, err := svc.QueryUsage(context.Background(), child.ID)
	require.NoError(t, err)
	require.Zero(t, repo.extraUpdateCalls, "quota GET must stay read-only")
	require.Equal(t, []string{"/backend-api/wham/usage", "/backend-api/wham/rate-limit-reset-credits"}, paths)
	require.NoError(t, svc.CacheResetCreditsSnapshot(context.Background(), child.ID, usage.RateLimitResetCredits))
	require.Equal(t, usage.RateLimitResetCredits, repo.extraUpdates[parentID][openaiQuotaResetCreditsKey])
	require.NotContains(t, repo.extraUpdates, child.ID)
	require.NoError(t, svc.CacheCreditsSnapshot(context.Background(), child.ID, usage))
	require.Equal(t, openAICreditsSnapshot{Credits: usage.Credits, FetchedAt: usage.FetchedAt, ObservedAtUnixNano: usage.ObservedAtUnixNano}, repo.extraUpdates[parentID][openaiQuotaCreditsKey])
	require.NotContains(t, repo.extraUpdates, child.ID)
	require.Equal(t, &limitedAt, parent.RateLimitedAt)
	require.Equal(t, &resetAt, parent.RateLimitResetAt)
	require.False(t, parent.Schedulable)
	require.True(t, child.Schedulable)

	gateway := &OpenAIGatewayService{accountRepo: repo, rateLimitService: newExcelTestRateLimiter(t, repo)}
	selected, reason, err := gateway.resolveOpenAIExcelSchedulingAccountWithReason(context.Background(), child)
	require.NoError(t, err)
	require.NotNil(t, selected)
	require.Empty(t, reason)
	require.Nil(t, selected.RateLimitResetAt)
	require.Equal(t, &resetAt, parent.RateLimitResetAt)
	owner, err := svc.referralAccount(context.Background(), child.ID, true)
	require.NoError(t, err)
	require.Equal(t, parent.ID, owner.ID)
	owner, err = svc.referralAccount(context.Background(), child.ID, false)
	require.NoError(t, err)
	require.Equal(t, parent.ID, owner.ID)
	count := 2
	referrals := &referralClientStub{eligibility: &OpenAIReferralEligibility{ShouldShow: true, RemainingSendCapacity: &count}}
	svc.referralClient = referrals
	eligibility, err := svc.QueryReferralEligibility(context.Background(), child.ID)
	require.NoError(t, err)
	require.Equal(t, count, *eligibility.AvailableInvites)
	result, err := svc.SendReferralInvite(context.Background(), child.ID, OpenAIReferralSendRequest{Email: "friend@example.com", ProgramID: openAIReferralConsumer, Confirmed: true})
	require.NoError(t, err)
	require.True(t, result.Sent)
	require.Equal(t, []string{"friend@example.com"}, referrals.emails)
	require.Equal(t, &resetAt, parent.RateLimitResetAt)
	selected, reason, err = gateway.resolveOpenAIExcelSchedulingAccountWithReason(context.Background(), child)
	require.NoError(t, err)
	require.NotNil(t, selected)
	require.Empty(t, reason)
	require.Nil(t, selected.RateLimitResetAt)
	require.Equal(t, &resetAt, parent.RateLimitResetAt)
}

func TestOpenAIQuotaExcelRateLimitedParentSafetyChecks(t *testing.T) {
	for _, state := range []string{"status error", "expired", "credential cooldown", "overloaded"} {
		t.Run(state, func(t *testing.T) {
			future, past := time.Now().Add(time.Hour), time.Now().Add(-time.Hour)
			parent := &Account{ID: 15709, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, RateLimitResetAt: &future}
			child := &Account{ID: 15710, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, ParentAccountID: &parent.ID, UpstreamProtocol: UpstreamProtocolExcel, QuotaDimension: QuotaDimensionGlobal}
			wantReason := openAIExcelParentCredentialReason
			switch state {
			case "status error":
				parent.Status = StatusError
				wantReason = openAIExcelParentStatusErrorReason
			case "expired":
				parent.AutoPauseOnExpired, parent.ExpiresAt = true, &past
			case "credential cooldown":
				parent.TempUnschedulableUntil = &future
			case "overloaded":
				parent.OverloadUntil = &future
				wantReason = openAIExcelParentOverloadedReason
			}
			repo := &stubQuotaAccountRepo{accounts: map[int64]*Account{parent.ID: parent, child.ID: child}}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				t.Error("blocked credentials must not reach upstream")
				w.WriteHeader(http.StatusInternalServerError)
			}))
			defer server.Close()
			svc := NewOpenAIQuotaService(repo, nil, nil, newQuotaRedirectingFactory(server))
			_, err := svc.QueryUsage(context.Background(), child.ID)
			require.ErrorContains(t, err, wantReason)
			_, err = svc.QueryReferralEligibility(context.Background(), child.ID)
			require.ErrorContains(t, err, wantReason)
			_, err = svc.SendReferralInvite(context.Background(), child.ID, OpenAIReferralSendRequest{Email: "friend@example.com", ProgramID: openAIReferralConsumer, Confirmed: true})
			require.ErrorContains(t, err, wantReason)
			usage := &OpenAIQuotaUsage{RateLimitResetCredits: &OpenAIRateLimitResetCredits{AvailableCount: 0}}
			require.ErrorContains(t, svc.CacheCreditsSnapshot(context.Background(), child.ID, usage), wantReason)
			require.ErrorContains(t, svc.CacheResetCreditsSnapshot(context.Background(), child.ID, usage.RateLimitResetCredits), wantReason)
			require.ErrorContains(t, svc.CachePostResetSnapshot(context.Background(), child.ID, usage), wantReason)
			require.Zero(t, repo.extraUpdateCalls)
			require.Equal(t, &future, parent.RateLimitResetAt)
		})
	}
}

type webExcelSnapshotRepo struct{ *stubQuotaAccountRepo }

func (r *webExcelSnapshotRepo) UpdateExtra(ctx context.Context, id int64, updates map[string]any) error {
	if err := r.stubQuotaAccountRepo.UpdateExtra(ctx, id, updates); err != nil {
		return err
	}
	if r.accounts[id].Extra == nil {
		r.accounts[id].Extra = make(map[string]any)
	}
	for key, value := range updates {
		r.accounts[id].Extra[key] = value
	}
	return nil
}
func TestWebExcelUsageRefreshQueriesWHAM(t *testing.T) {
	var calls atomic.Int32
	usageService, _, parent, child := newExcelInitialUsageFixture(t, excelInitialQuotaHandler(t, &calls,
		`{"rate_limit":{"primary_window":{"used_percent":35,"limit_window_seconds":18000,"reset_after_seconds":3600}}}`))
	cached, err := usageService.GetUsageForAccount(context.Background(), child, false)
	require.NoError(t, err)
	require.Empty(t, cached.ErrorCode)
	require.NotNil(t, cached.FiveHour)
	require.Equal(t, 35.0, cached.FiveHour.Utilization)
	require.EqualValues(t, 1, calls.Load())
	fresh, err := usageService.GetUsageForAccount(context.Background(), child, true)
	require.NoError(t, err)
	require.EqualValues(t, 2, calls.Load())
	require.NotNil(t, fresh.FiveHour)
	require.Equal(t, 35.0, fresh.FiveHour.Utilization)
	require.Equal(t, 42, parent.Extra["web_usage"])
	require.Equal(t, 35.0, parent.Extra["codex_5h_used_percent"])
	require.Empty(t, child.Extra)
}

func TestWebExcelQuotaSnapshotPreservesAbsoluteResetAt(t *testing.T) {
	id := int64(100)
	parent := &Account{ID: id, Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{"access_token": "snapshot-access", "refresh_token": "snapshot-refresh"}}
	shadow := &Account{ID: 200, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, ParentAccountID: &id, UpstreamProtocol: UpstreamProtocolExcel}
	repo := &stubQuotaAccountRepo{accounts: map[int64]*Account{100: parent, 200: shadow}}
	svc := &OpenAIQuotaService{accountRepo: repo}
	reset := time.Now().UTC().Truncate(time.Second).Add(2 * time.Hour)
	usage := &OpenAIQuotaUsage{RateLimit: &OpenAIRateLimit{PrimaryWindow: &OpenAIRateLimitWindow{UsedPercent: 25, LimitWindowSeconds: 18000, ResetAt: reset.Unix()}, SecondaryWindow: &OpenAIRateLimitWindow{UsedPercent: 50, LimitWindowSeconds: 604800, ResetAt: reset.Add(24 * time.Hour).Unix()}}}
	require.NoError(t, svc.CacheCreditsSnapshot(context.Background(), shadow.ID, usage))
	updates := repo.extraUpdates[id]
	require.Equal(t, reset.Format(time.RFC3339), updates["codex_5h_reset_at"])
	require.Equal(t, reset.Add(24*time.Hour).Format(time.RFC3339), updates["codex_7d_reset_at"])
}

func TestWebExcelQuotaResetUsesRateLimitedParentToken(t *testing.T) {
	cases := []struct {
		name          string
		creditsStatus int
		creditsBody   string
		creditID      string
	}{
		{
			name:          "earliest available credit",
			creditsStatus: http.StatusOK,
			creditsBody: `{"available_count":2,"credits":[
				{"id":"credit-late","expires_at":"2099-02-01T00:00:00Z","status":"available"},
				{"id":"credit-spent","expires_at":"2099-01-01T00:00:00Z","status":"used"},
				{"id":"credit-early","expires_at":"2099-01-02T00:00:00Z","status":"available"}]}`,
			creditID: "credit-early",
		},
		{
			name:          "credit lookup unavailable",
			creditsStatus: http.StatusInternalServerError,
			creditsBody:   `{"error":"credits unavailable"}`,
		},
	}
	const query = http.MethodGet + " " + manualResetCreditsPath
	const consume = http.MethodPost + " " + manualResetConsumePath
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			parentID := int64(100)
			resetAt := time.Now().Add(time.Hour)
			parent := &Account{ID: parentID, Platform: PlatformOpenAI, Type: AccountTypeWeb, RateLimitResetAt: &resetAt, Credentials: map[string]any{"access_token": "parent-test-token", "chatgpt_account_id": "parent-workspace"}}
			child := &Account{ID: 200, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, ParentAccountID: &parentID, UpstreamProtocol: UpstreamProtocolExcel}
			repo := &stubQuotaAccountRepo{accounts: map[int64]*Account{100: parent, 200: child}}
			tokens := &stubQuotaTokenCache{tokens: map[string]string{OpenAITokenCacheKey(parent): "parent-test-token"}}
			type resetRequest struct {
				route, authorization, workspace string
				body                            map[string]string
			}
			var mu sync.Mutex
			var requests []resetRequest
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				request := resetRequest{
					route:         r.Method + " " + r.URL.Path,
					authorization: r.Header.Get("Authorization"),
					workspace:     r.Header.Get("ChatGPT-Account-ID"),
				}
				if request.route == consume {
					if err := json.NewDecoder(r.Body).Decode(&request.body); err != nil {
						http.Error(w, err.Error(), http.StatusBadRequest)
						return
					}
				}
				mu.Lock()
				requests = append(requests, request)
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				switch request.route {
				case query:
					w.WriteHeader(tc.creditsStatus)
					_, _ = w.Write([]byte(tc.creditsBody))
				case consume:
					_, _ = w.Write([]byte(`{"code":"ok","windows_reset":1}`))
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			svc := NewOpenAIQuotaService(repo, nil, NewOpenAITokenProvider(repo, tokens, nil), newQuotaRedirectingFactory(server), nil)
			result, err := svc.ResetCredit(context.Background(), child.ID)
			require.NoError(t, err)
			require.Equal(t, "ok", result.Code)
			require.EqualValues(t, 1, result.WindowsReset)
			require.Empty(t, child.Credentials)
			require.Equal(t, AccountTypeWeb, parent.Type)
			require.Equal(t, &resetAt, parent.RateLimitResetAt)

			mu.Lock()
			defer mu.Unlock()
			require.Len(t, requests, 2)
			require.Equal(t, query, requests[0].route)
			require.Equal(t, consume, requests[1].route)
			for _, request := range requests {
				require.Equal(t, "Bearer parent-test-token", request.authorization, request.route)
				require.Equal(t, "parent-workspace", request.workspace, request.route)
			}
			body := requests[1].body
			require.NotEmpty(t, body["redeem_request_id"])
			if tc.creditID == "" {
				require.NotContains(t, body, "credit_id")
			} else {
				require.Equal(t, tc.creditID, body["credit_id"])
			}
		})
	}
}

func TestOpenAIQuotaExcelResetMissingParentFailsClosed(t *testing.T) {
	parentID := int64(100)
	repo := &stubQuotaAccountRepo{accounts: map[int64]*Account{200: {ID: 200, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, ParentAccountID: &parentID, UpstreamProtocol: UpstreamProtocolExcel}}}
	svc := &OpenAIQuotaService{accountRepo: repo}
	_, err := svc.ResetCredit(context.Background(), 200)
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrSparkShadowResetNotSupported)
	_, err = svc.ResetCreditTargeted(context.Background(), 200, "test-credit", "test-request")
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrSparkShadowResetNotSupported)
	require.Zero(t, repo.extraUpdateCalls)
}
