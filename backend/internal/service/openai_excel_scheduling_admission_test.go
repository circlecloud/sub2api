package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

// Keep repository persistence separate from selected/cached route snapshots.
type excelAdmissionRepo struct {
	schedulerTestOpenAIAccountRepo
	overloaded []int64
	readErrID  int64
}

func (r *excelAdmissionRepo) GetByID(ctx context.Context, id int64) (*Account, error) {
	if id == r.readErrID {
		return nil, errors.New("repository unavailable")
	}
	return r.schedulerTestOpenAIAccountRepo.GetByID(ctx, id)
}

func (r *excelAdmissionRepo) SetOverloaded(ctx context.Context, id int64, until time.Time) error {
	r.overloaded = append(r.overloaded, id)
	account, err := r.GetByID(ctx, id)
	if err != nil {
		return err
	}
	account.OverloadUntil = &until
	return nil
}

func (r *excelAdmissionRepo) SetRateLimited(ctx context.Context, id int64, until time.Time) error {
	account, err := r.GetByID(ctx, id)
	if err != nil {
		return err
	}
	now := time.Now()
	account.RateLimitedAt, account.RateLimitResetAt = &now, &until
	return nil
}
func (r *excelAdmissionRepo) ClearRateLimit(ctx context.Context, id int64) error {
	account, err := r.GetByID(ctx, id)
	if err != nil {
		return err
	}
	account.RateLimitedAt, account.RateLimitResetAt, account.OverloadUntil = nil, nil, nil
	return nil
}

func newExcelAdmissionRepo() *excelAdmissionRepo {
	parent, excel, spark := excelResourceAccounts()
	for _, a := range []*Account{parent, excel, spark} {
		a.GroupIDs = []int64{91900}
	}
	parent.Credentials["model_mapping"] = map[string]any{"gpt-5.4": "gpt-5.4"}
	spark.Credentials = map[string]any{"model_mapping": defaultSparkShadowModelMapping()}
	return &excelAdmissionRepo{schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{*parent, *excel, *spark}}}
}

func TestExcelAdmissionRechecksRouteAndSharedResources(t *testing.T) {
	future, past := time.Now().Add(time.Hour), time.Now().Add(-time.Hour)
	tests := []struct {
		name   string
		change func(*excelAdmissionRepo)
		allow  bool
	}{
		{"unchanged", func(*excelAdmissionRepo) {}, true},
		{"child disabled", func(r *excelAdmissionRepo) { r.accounts[1].Status = StatusDisabled }, false},
		{"child scheduling off", func(r *excelAdmissionRepo) { r.accounts[1].Schedulable = false }, false},
		{"child deleted", func(r *excelAdmissionRepo) { r.accounts = append(r.accounts[:1], r.accounts[2:]...) }, false},
		{"child read failed", func(r *excelAdmissionRepo) { r.readErrID = r.accounts[1].ID }, false},
		{"child groups moved", func(r *excelAdmissionRepo) { r.accounts[1].GroupIDs = []int64{91901} }, false},
		{"child groups removed", func(r *excelAdmissionRepo) { r.accounts[1].GroupIDs = nil }, false},
		{"child group representation refreshed", func(r *excelAdmissionRepo) {
			r.accounts[1].GroupIDs = nil
			r.accounts[1].Groups = []*Group{{ID: 91900}}
		}, true},
		{"child parent moved", func(r *excelAdmissionRepo) {
			other := r.accounts[0]
			other.ID = 91004
			r.accounts = append(r.accounts, other)
			r.accounts[1].ParentAccountID = &other.ID
		}, false},
		{"child detached", func(r *excelAdmissionRepo) { r.accounts[1].ParentAccountID = nil }, false},
		{"child becomes spark", func(r *excelAdmissionRepo) {
			r.accounts[1].QuotaDimension = QuotaDimensionSpark
			r.accounts[1].UpstreamProtocol = UpstreamProtocolDefault
		}, false},
		{"child platform changed", func(r *excelAdmissionRepo) { r.accounts[1].Platform = PlatformKiro }, false},
		{"child type changed", func(r *excelAdmissionRepo) { r.accounts[1].Type = AccountTypeAPIKey }, false},
		{"child expired", func(r *excelAdmissionRepo) { r.accounts[1].AutoPauseOnExpired = true; r.accounts[1].ExpiresAt = &past }, false},
		{"parent operationally closed", func(r *excelAdmissionRepo) { r.accounts[0].Status = StatusDisabled; r.accounts[0].Schedulable = false }, true},
		{"parent inactive", func(r *excelAdmissionRepo) { r.accounts[0].Status = "inactive" }, true},
		{"child capacity reduced", func(r *excelAdmissionRepo) { r.accounts[1].Concurrency = 1 }, false},
		{"child capacity increased", func(r *excelAdmissionRepo) { r.accounts[1].Concurrency = 4 }, true},
		{"parent capacity reduced", func(r *excelAdmissionRepo) { r.accounts[0].Concurrency = 1 }, true},
		{"parent capacity increased", func(r *excelAdmissionRepo) { r.accounts[0].Concurrency = 4 }, true},
		{"parent type changed", func(r *excelAdmissionRepo) { r.accounts[0].Type = AccountTypeAPIKey }, false},
		{"parent becomes shadow", func(r *excelAdmissionRepo) { r.accounts[0].ParentAccountID = &r.accounts[2].ID }, false},
		{"parent deleted", func(r *excelAdmissionRepo) { r.accounts = r.accounts[1:] }, false},
		{"parent read failed", func(r *excelAdmissionRepo) { r.readErrID = r.accounts[0].ID }, false},
		{"parent operational expiry", func(r *excelAdmissionRepo) { r.accounts[0].AutoPauseOnExpired = true; r.accounts[0].ExpiresAt = &past }, true},
		{"parent temporary pause", func(r *excelAdmissionRepo) { r.accounts[0].TempUnschedulableUntil = &future }, true},
		{"parent Web 429", func(r *excelAdmissionRepo) { r.accounts[0].RateLimitResetAt = &future }, true},
		{"obsolete parent Excel text scope", func(r *excelAdmissionRepo) {
			setAccountModelRateLimitSnapshot(&r.accounts[0], OpenAIExcelTextRateLimitKey, future, "excel_text_rate_limit", time.Now())
		}, true},
		{"parent business overload", func(r *excelAdmissionRepo) { r.accounts[0].OverloadUntil = &future }, true},
		{"parent Web quota exhausted", func(r *excelAdmissionRepo) {
			r.accounts[0].Extra = map[string]any{"auto_pause_5h_threshold": 0.9, "codex_usage_updated_at": time.Now().Format(time.RFC3339), "codex_5h_used_percent": 95.0, "codex_5h_reset_at": future.Format(time.RFC3339)}
		}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newExcelAdmissionRepo()
			svc := &OpenAIGatewayService{rateLimitService: newExcelTestRateLimiter(t, repo), cfg: &config.Config{}, accountRepo: repo}
			ctx := context.Background()
			selected, err := svc.resolveOpenAIExcelSchedulingAccount(ctx, &repo.accounts[1])
			require.NoError(t, err)
			priorCalls := 0
			selection, err := svc.newSelectionResult(ctx, selected, false, nil, &AccountWaitPlan{
				AccountID: selected.ID, MaxConcurrency: selected.Concurrency, Timeout: time.Second,
				ValidateAccountForWait: func(context.Context) error { priorCalls++; return nil },
			})
			require.NoError(t, err)
			require.NoError(t, selection.WaitPlan.Validate(ctx))
			require.Equal(t, 1, priorCalls)
			_, veto, _ := svc.ProfitControlVetoLatest(ctx, selected)
			require.False(t, veto)
			tt.change(repo)
			err = selection.WaitPlan.Validate(ctx)
			latest, veto, _ := svc.ProfitControlVetoLatest(ctx, selected)
			require.Equal(t, !tt.allow, veto)
			if tt.allow {
				require.NoError(t, err)
				require.Equal(t, 2, priorCalls)
				require.Equal(t, selected.ID, latest.ID)
				require.Equal(t, repo.accounts[1].Concurrency, latest.Concurrency)
			} else {
				require.Error(t, err)
				require.Equal(t, 1, priorCalls, "ordinary route guards run before previous callbacks")
			}
			require.Equal(t, 2, selection.WaitPlan.MaxConcurrency, "captured slot capacity remains immutable")
		})
	}
}

type excelAdmissionReadTrackingRepo struct {
	*excelAdmissionRepo
	events        []string
	waitPlanReads int
}

func (r *excelAdmissionReadTrackingRepo) GetByID(ctx context.Context, id int64) (*Account, error) {
	r.events = append(r.events, fmt.Sprintf("read:%d", id))
	return r.excelAdmissionRepo.GetByID(ctx, id)
}

func (r *excelAdmissionReadTrackingRepo) GetWaitPlanAccount(context.Context, int64) (*Account, error) {
	r.waitPlanReads++
	return nil, errors.New("Excel admission requires its route and resource recheck")
}

func TestExcelAdmissionUsesExclusiveRouteValidatorChain(t *testing.T) {
	repo := &excelAdmissionReadTrackingRepo{excelAdmissionRepo: newExcelAdmissionRepo()}
	svc := &OpenAIGatewayService{rateLimitService: newExcelTestRateLimiter(t, repo), cfg: &config.Config{}, accountRepo: repo}
	ctx := context.Background()
	selected, err := svc.resolveOpenAIExcelSchedulingAccount(ctx, &repo.accounts[1])
	require.NoError(t, err)
	previousErr := errors.New("previous Excel admission rejected")
	var callbackErr error
	previousCalls := 0
	selection, err := svc.newSelectionResult(ctx, selected, false, nil, &AccountWaitPlan{
		AccountID: selected.ID, MaxConcurrency: selected.Concurrency,
		ValidateAccountForWait: func(context.Context) error {
			previousCalls++
			repo.events = append(repo.events, "previous")
			return callbackErr
		},
	})
	require.NoError(t, err)
	require.Equal(t, selected.SchedulingAccountID(), selection.WaitPlan.AccountID)
	// Parent operational switches belong to its own route, not the Excel route.
	repo.accounts[0].Status = StatusDisabled
	repo.accounts[0].Schedulable = false
	wantEvents := []string{
		fmt.Sprintf("read:%d", selected.ID),
		fmt.Sprintf("read:%d", selected.ResourceAccountID()),
		"previous",
	}
	for attempt := 0; attempt < 2; attempt++ {
		repo.events = nil
		for turn := 0; turn < 3; turn++ {
			require.Same(t, selection.WaitPlan, svc.PrepareAccountWaitPlan(selection.WaitPlan))
		}
		err := selection.WaitPlan.Validate(ctx)
		if attempt == 0 {
			require.NoError(t, err)
			callbackErr = previousErr
		} else {
			require.Same(t, previousErr, err)
		}
		require.Equal(t, wantEvents, repo.events, "the Excel route and shared resource checks run once before the previous hook")
		require.Equal(t, attempt+1, previousCalls)
		require.Zero(t, repo.waitPlanReads, "Excel admission must not add the ordinary snapshot validator")
	}

	repo.events = nil
	repo.accounts[1].Schedulable = false
	var invalid *AccountWaitPlanInvalidError
	require.ErrorAs(t, selection.WaitPlan.Validate(ctx), &invalid)
	require.Equal(t, selected.ID, invalid.AccountID)
	require.Equal(t, AccountWaitPlanInvalidUnschedulable, invalid.Reason)
	require.Equal(t, []string{fmt.Sprintf("read:%d", selected.ID)}, repo.events)
	require.Equal(t, 2, previousCalls)
	require.Zero(t, repo.waitPlanReads)
}

// Record the notification's route identity while exercising the real runtime cache.
type excelOverloadBlocker struct {
	*OpenAIGatewayService
	routeID int64
	reason  string
}

func (b *excelOverloadBlocker) BlockAccountScheduling(account *Account, until time.Time, reason string) {
	b.routeID, b.reason = account.ID, reason
	b.OpenAIGatewayService.BlockAccountScheduling(account, until, reason)
}

func TestExcelTextQuotaSchedulerAdmission(t *testing.T) {
	for _, advanced := range []bool{false, true} {
		for _, sticky := range []bool{false, true} {
			t.Run(fmt.Sprintf("advanced=%t/sticky=%t", advanced, sticky), func(t *testing.T) {
				ctx := context.Background()
				repo := newExcelAdmissionRepo()
				parent, route := &repo.accounts[0], &repo.accounts[1]
				limiter := &RateLimitService{accountRepo: repo}
				if advanced {
					limiter.settingService = newOpenAIAdvancedSchedulerRateLimitService("true").settingService
				}
				cache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{}}
				if sticky {
					cache.sessionBindings["openai:excel-quota"] = route.ID
				}
				gateway := &OpenAIGatewayService{cfg: &config.Config{}, accountRepo: repo, cache: cache, rateLimitService: limiter}
				limiter.handleExcelTextQuota(ctx, route, parent, http.Header{"Retry-After": []string{"120"}}, nil)
				groupID := int64(91900)
				selected, _, err := gateway.SelectAccountWithScheduler(ctx, &groupID, "", "excel-quota", "gpt-5.6-sol", nil, OpenAIUpstreamTransportAny, false)
				require.Error(t, err)
				require.Nil(t, selected)
				require.NoError(t, repo.ClearRateLimit(ctx, route.ID))
				selected, _, err = gateway.SelectAccountWithScheduler(ctx, &groupID, "", "excel-quota", "gpt-5.6-sol", nil, OpenAIUpstreamTransportAny, false)
				require.NoError(t, err)
				require.NotNil(t, selected)
				require.Equal(t, route.ID, selected.Account.ID)
				if selected.ReleaseFunc != nil {
					selected.ReleaseFunc()
				}
			})
		}
	}
}

func TestExcelHTTP529PersistsShadowSchedulingState(t *testing.T) {
	for _, advanced := range []bool{false, true} {
		for _, sticky := range []bool{false, true} {
			for _, freshInstance := range []bool{false, true} {
				t.Run(fmt.Sprintf("advanced=%t/sticky=%t/fresh=%t", advanced, sticky, freshInstance), func(t *testing.T) {
					repo := newExcelAdmissionRepo()
					ctx, groupID := context.Background(), int64(91900)
					parent, excel, spark := &repo.accounts[0], &repo.accounts[1], &repo.accounts[2]
					newGateway := func() *OpenAIGatewayService {
						svc := &OpenAIGatewayService{rateLimitService: newExcelTestRateLimiter(t, repo), cfg: &config.Config{}, accountRepo: repo, cache: &schedulerTestGatewayCache{sessionBindings: map[string]int64{}}}
						if advanced {
							svc.rateLimitService.settingService = newOpenAIAdvancedSchedulerRateLimitService("true").settingService
						}
						return svc
					}
					svc := newGateway()
					blocker := &excelOverloadBlocker{OpenAIGatewayService: svc}
					rl := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
					rl.SetAccountRuntimeBlocker(blocker)
					rl.HandleUpstreamError(ctx, excel, 529, nil, nil)
					require.Equal(t, []int64{excel.ID}, repo.overloaded)
					require.Nil(t, parent.OverloadUntil)
					require.NotNil(t, excel.OverloadUntil)
					require.Nil(t, spark.OverloadUntil)
					require.Equal(t, excel.ID, blocker.routeID)
					require.Equal(t, "529", blocker.reason)
					require.False(t, svc.isOpenAIAccountRequestRuntimeBlocked(parent, "gpt-5.4"))
					require.True(t, svc.peekOpenAIAccountRuntimeBlock(excel).blocked)
					require.False(t, svc.isOpenAIAccountRequestRuntimeBlocked(spark, "gpt-5.3-codex-spark"))
					if freshInstance {
						svc = newGateway()
					}
					checkSelection := func(account *Account, model string, allowed bool) {
						t.Helper()
						session := fmt.Sprintf("route-%d", account.ID)
						cache := svc.cache.(*schedulerTestGatewayCache)
						delete(cache.sessionBindings, "openai:"+session)
						if sticky {
							cache.sessionBindings["openai:"+session] = account.ID
						}
						selection, _, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", session, model, nil, OpenAIUpstreamTransportAny, false)
						if !allowed {
							require.Error(t, err, "route=%d", account.ID)
							require.Nil(t, selection)
							return
						}
						require.NoError(t, err, "route=%d", account.ID)
						require.NotNil(t, selection)
						require.Equal(t, account.ID, selection.Account.ID)
						require.True(t, selection.Acquired)
						if selection.ReleaseFunc != nil {
							selection.ReleaseFunc()
						}
					}
					checkSelection(parent, "gpt-5.4", true)
					checkSelection(excel, "gpt-5.6-sol", false)
					checkSelection(spark, "gpt-5.3-codex-spark", true)
					// Advance both persisted and local deadlines, without sleeping.
					expired := time.Now().Add(-time.Second)
					excel.OverloadUntil = &expired
					if !freshInstance {
						svc.openaiAccountRuntimeBlockUntil.Store(excel.ID, expired)
					}
					checkSelection(excel, "gpt-5.6-sol", true)
					checkSelection(parent, "gpt-5.4", true)
					checkSelection(spark, "gpt-5.3-codex-spark", true)
				})
			}
		}
	}
}

// This setting stub is available with and without the unit build tag.
type excelOverloadSettingsRepo struct{ SettingRepository }

func (*excelOverloadSettingsRepo) GetValue(_ context.Context, key string) (string, error) {
	if key == SettingKeyOverloadCooldownSettings {
		return `{"enabled":false,"cooldown_minutes":15}`, nil
	}
	return "", ErrSettingNotFound
}

func TestExcelPlain429PersistsShadowWithRuntimeBlocker(t *testing.T) {
	for _, parentRetryStarted := range []bool{false, true} {
		t.Run(fmt.Sprintf("parentRetryStarted=%t", parentRetryStarted), func(t *testing.T) {
			parent, excel, spark := excelResourceAccounts()
			repo := &excelResourceAccountRepo{parent: parent, route: excel}
			rl := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
			svc := &OpenAIGatewayService{accountRepo: repo, rateLimitService: rl}
			rl.SetAccountRuntimeBlocker(svc)
			if parentRetryStarted {
				require.True(t, svc.openAIOAuth429RetryWindowActive(parent))
			}
			require.False(t, svc.openAIOAuth429RetryWindowActive(excel))
			require.False(t, svc.ShouldRetryOpenAIOAuth429(excel, nil, nil))
			_, retryStarted := svc.openaiOAuth429RetryStartedAt.Load(parent.ID)
			require.Equal(t, parentRetryStarted, retryStarted, "Excel must not create a native retry window")
			rl.HandleUpstreamError(context.Background(), excel, 429, nil, []byte(`{"error":{"message":"slow down"}}`))
			require.Equal(t, []int64{excel.ID}, repo.rateLimited)
			require.Empty(t, repo.modelLimited)
			require.Nil(t, parent.RateLimitResetAt)
			require.NotNil(t, excel.RateLimitResetAt)
			require.Nil(t, spark.RateLimitResetAt)
			require.False(t, svc.isOpenAIAccountRequestRuntimeBlocked(parent, "gpt-5.4"))
			require.False(t, svc.peekOpenAIAccountRuntimeBlock(excel).blocked)
			runtime, _, err := svc.resolveOpenAIExcelSchedulingAccountWithReason(context.Background(), excel)
			require.NoError(t, err)
			require.NotNil(t, runtime)
			require.False(t, runtime.IsSchedulable())
			require.False(t, svc.isOpenAIAccountRequestRuntimeBlocked(spark, "gpt-5.3-codex-spark"))
		})
	}

	t.Run("Excel HTTP errors persist shadow cooldown immediately", func(t *testing.T) {
		parent, excel, spark := excelResourceAccounts()
		repo := &excelResourceAccountRepo{parent: parent, route: excel}
		rl := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
		svc := &OpenAIGatewayService{accountRepo: repo, rateLimitService: rl}
		rl.SetAccountRuntimeBlocker(svc)
		rl.handleExcelUpstreamError(context.Background(), excel, parent, 429, nil, nil, "gpt-5.6-sol")
		require.Equal(t, []int64{excel.ID}, repo.rateLimited)
		require.Empty(t, repo.modelLimited)
		_, retryStarted := svc.openaiOAuth429RetryStartedAt.Load(parent.ID)
		require.False(t, retryStarted)
		require.True(t, svc.openAIOAuth429RetryDeadline(excel).IsZero())
		require.NotNil(t, excel.RateLimitResetAt)
		require.False(t, svc.peekOpenAIAccountRuntimeBlock(parent).blocked)
		require.False(t, svc.peekOpenAIAccountRuntimeBlock(excel).blocked)
		require.False(t, svc.peekOpenAIAccountRuntimeBlock(spark).blocked)
		require.False(t, svc.shouldRetryOpenAIOAuth429OnSameAccount(excel, 429, false))
	})

	t.Run("native OAuth keeps real retry window and Spark remains independent", func(t *testing.T) {
		parent, _, spark := excelResourceAccounts()
		repo := &excelResourceAccountRepo{parent: parent}
		rl := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
		svc := &OpenAIGatewayService{accountRepo: repo, rateLimitService: rl}
		rl.SetAccountRuntimeBlocker(svc)
		rl.HandleUpstreamError(context.Background(), parent, 429, nil, nil)
		require.Empty(t, repo.rateLimited)
		require.True(t, svc.ShouldRetryOpenAIOAuth429(parent, nil, nil))
		require.False(t, svc.openAIOAuth429RetryDeadline(parent).IsZero())
		rl.HandleUpstreamError(context.Background(), spark, 429, nil, nil)
		require.Empty(t, repo.rateLimited)
		require.False(t, svc.openAIOAuth429RetryWindowActive(spark))
		require.False(t, svc.peekOpenAIAccountRuntimeBlock(spark).blocked)
	})
}

func TestExcelRuntimeSourceDeadlines(t *testing.T) {
	now := time.Now()
	localUntil, sharedUntil := now.Add(30*time.Minute), now.Add(5*time.Minute)
	for _, sharedFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("sharedFirst=%t", sharedFirst), func(t *testing.T) {
			parent, excel, _ := excelResourceAccounts()
			svc := &OpenAIGatewayService{rateLimitService: newExcelTestRateLimiter(t, nil), accountRepo: &excelResourceAccountRepo{parent: parent}}
			if sharedFirst {
				svc.BlockAccountScheduling(parent, sharedUntil, "429")
			}
			svc.BlockAccountScheduling(parent, localUntil, openAIAccountRuntimeBlockLocalRuleReason)
			old := svc.peekOpenAIAccountRuntimeBlock(parent)
			if !sharedFirst {
				require.False(t, old.sharedBlockedAt(now))
				svc.BlockAccountScheduling(parent, sharedUntil, "429")
				svc.clearOpenAIAccountRuntimeBlockIfUnchanged(parent.ID, old)
			}
			snapshot := svc.peekOpenAIAccountRuntimeBlock(parent)
			require.Equal(t, localUntil, snapshot.until)
			require.Equal(t, sharedUntil, snapshot.sharedUntil)
			require.True(t, snapshot.sharedBlockedAt(now))
			require.False(t, snapshot.sharedBlockedAt(sharedUntil), "only the local remainder survives shared expiry")
			require.True(t, svc.isOpenAIAccountRuntimeBlocked(parent))
			runtime, _, err := svc.resolveOpenAIExcelSchedulingAccountWithReason(context.Background(), excel)
			require.NoError(t, err)
			require.NotNil(t, runtime)
			for _, deadline := range []time.Time{sharedUntil.Add(-time.Minute), localUntil} {
				previous := snapshot
				svc.BlockAccountScheduling(parent, deadline, "unknown_shared")
				runtime, _, err := svc.resolveOpenAIExcelSchedulingAccountWithReason(context.Background(), excel)
				require.NoError(t, err)
				require.NotNil(t, runtime)
				require.True(t, runtime.IsSchedulable(), "parent runtime metadata does not schedule the shadow")
				snapshot = svc.peekOpenAIAccountRuntimeBlock(parent)
				require.Greater(t, snapshot.generation, previous.generation)
				require.Equal(t, localUntil, snapshot.until)
				wantShared := previous.sharedUntil
				if deadline.After(wantShared) {
					wantShared = deadline
				}
				require.Equal(t, wantShared, snapshot.sharedUntil)
				svc.clearOpenAIAccountRuntimeBlockIfUnchanged(parent.ID, previous)
				require.Equal(t, snapshot, svc.peekOpenAIAccountRuntimeBlock(parent))
			}
			previous := snapshot
			svc.BlockAccountScheduling(parent, localUntil, openAIAccountRuntimeBlockLocalRuleReason)
			snapshot = svc.peekOpenAIAccountRuntimeBlock(parent)
			require.Greater(t, snapshot.generation, previous.generation)
			require.Equal(t, previous.sharedUntil, snapshot.sharedUntil)
			svc.clearOpenAIAccountRuntimeBlockIfUnchanged(parent.ID, previous)
			require.Equal(t, snapshot, svc.peekOpenAIAccountRuntimeBlock(parent))
		})
	}
	t.Run("concurrent local and shared writers", func(t *testing.T) {
		parent, _, _ := excelResourceAccounts()
		svc := &OpenAIGatewayService{}
		start, done := make(chan struct{}), make(chan struct{}, 2)
		for _, local := range []bool{false, true} {
			go func(local bool) {
				<-start
				deadline, reason := sharedUntil, "429"
				if local {
					deadline, reason = localUntil, openAIAccountRuntimeBlockLocalRuleReason
				}
				svc.BlockAccountScheduling(parent, deadline, reason)
				done <- struct{}{}
			}(local)
		}
		close(start)
		<-done
		<-done
		snapshot := svc.peekOpenAIAccountRuntimeBlock(parent)
		require.Equal(t, localUntil, snapshot.until)
		require.Equal(t, sharedUntil, snapshot.sharedUntil)
	})
}

func TestExcelRuntimeSourceUnknownAndCleanup(t *testing.T) {
	for _, damage := range []string{"missing", "type", "generation", "deadline", "unknown write"} {
		t.Run(damage, func(t *testing.T) {
			parent, excel, _ := excelResourceAccounts()
			svc := &OpenAIGatewayService{rateLimitService: newExcelTestRateLimiter(t, nil), accountRepo: &excelResourceAccountRepo{parent: parent}}
			until := time.Now().Add(30 * time.Minute)
			svc.BlockAccountScheduling(parent, until, openAIAccountRuntimeBlockLocalRuleReason)
			value, _ := svc.openaiAccountRuntimeBlockSource.Load(parent.ID)
			source := value.(openAIAccountRuntimeBlockSource)
			switch damage {
			case "missing":
				svc.openaiAccountRuntimeBlockSource.Delete(parent.ID)
			case "type":
				svc.openaiAccountRuntimeBlockSource.Store(parent.ID, "unknown")
			case "generation":
				source.generation++
				svc.openaiAccountRuntimeBlockSource.Store(parent.ID, source)
			case "deadline":
				source.until = source.until.Add(time.Nanosecond)
				svc.openaiAccountRuntimeBlockSource.Store(parent.ID, source)
			case "unknown write":
				svc.BlockAccountScheduling(parent, until, "upstream_disable")
			}
			snapshot := svc.peekOpenAIAccountRuntimeBlock(parent)
			require.Equal(t, until, snapshot.sharedUntil)
			runtime, _, err := svc.resolveOpenAIExcelSchedulingAccountWithReason(context.Background(), excel)
			require.NoError(t, err)
			require.NotNil(t, runtime)
			require.True(t, runtime.IsSchedulable(), "unproven parent memory does not affect the shadow")
			svc.BlockAccountScheduling(parent, until.Add(time.Minute), openAIAccountRuntimeBlockLocalRuleReason)
			require.Equal(t, until, svc.peekOpenAIAccountRuntimeBlock(parent).sharedUntil, "a local renewal cannot erase unproven history")
			svc.clearOpenAIAccountRuntimeBlockIfUnchanged(parent.ID, svc.peekOpenAIAccountRuntimeBlock(parent))
			_, exists := svc.openaiAccountRuntimeBlockSource.Load(parent.ID)
			require.False(t, exists)
		})
	}
	for _, peek := range []bool{false, true} {
		t.Run(fmt.Sprintf("expiry/peek=%t", peek), func(t *testing.T) {
			parent, _, _ := excelResourceAccounts()
			svc := &OpenAIGatewayService{}
			svc.BlockAccountScheduling(parent, time.Now().Add(time.Minute), openAIAccountRuntimeBlockLocalRuleReason)
			svc.openaiAccountRuntimeBlockUntil.Store(parent.ID, time.Now().Add(-time.Second))
			if peek {
				require.False(t, svc.peekOpenAIAccountRuntimeBlock(parent).blocked)
			} else {
				require.False(t, svc.isOpenAIAccountRuntimeBlocked(parent))
			}
			_, exists := svc.openaiAccountRuntimeBlockSource.Load(parent.ID)
			require.False(t, exists)
			svc.BlockAccountScheduling(parent, time.Now().Add(time.Minute), "401")
			require.True(t, svc.peekOpenAIAccountRuntimeBlock(parent).sharedBlockedAt(time.Now()))
			svc.ClearAccountSchedulingBlock(parent.ID)
			svc.BlockAccountScheduling(parent, time.Now().Add(time.Minute), openAIAccountRuntimeBlockLocalRuleReason)
			require.False(t, svc.peekOpenAIAccountRuntimeBlock(parent).sharedBlockedAt(time.Now()))
		})
	}
}

type excelRuntimeSourceRepo struct {
	excelResourceAccountRepo
	persistErr   error
	tempAttempts []time.Time
}

func (r *excelRuntimeSourceRepo) SetTempUnschedulable(_ context.Context, id int64, until time.Time, reason string) error {
	r.tempAttempts = append(r.tempAttempts, until)
	if r.persistErr != nil {
		return r.persistErr
	}
	if id != r.parent.ID {
		return errors.New("unexpected local-rule owner")
	}
	r.parent.TempUnschedulableUntil, r.parent.TempUnschedulableReason = &until, reason
	return nil
}

func (r *excelRuntimeSourceRepo) SetRateLimited(ctx context.Context, id int64, until time.Time) error {
	if r.persistErr != nil {
		r.rateLimited = append(r.rateLimited, id)
		return r.persistErr
	}
	return r.excelResourceAccountRepo.SetRateLimited(ctx, id, until)
}

func (r *excelRuntimeSourceRepo) SetModelRateLimit(ctx context.Context, id int64, scope string, until time.Time, reason ...string) error {
	if r.persistErr != nil {
		r.modelLimited = append(r.modelLimited, id)
		return r.persistErr
	}
	return r.excelResourceAccountRepo.SetModelRateLimit(ctx, id, scope, until, reason...)
}

func TestExcelParentLocalRuleRuntimeIsolation(t *testing.T) {
	for _, bound := range []bool{false, true} {
		t.Run(fmt.Sprintf("notifierBound=%t", bound), func(t *testing.T) {
			parent, excel, _ := excelResourceAccounts()
			parent.Credentials["temp_unschedulable_enabled"] = true
			parent.Credentials["temp_unschedulable_rules"] = []any{map[string]any{"error_code": 403, "keywords": []any{"product denied"}, "duration_minutes": 30}}
			repo := &excelRuntimeSourceRepo{excelResourceAccountRepo: excelResourceAccountRepo{parent: parent, route: excel}}
			rl := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
			svc := &OpenAIGatewayService{accountRepo: repo, rateLimitService: rl}
			if bound {
				rl.SetAccountRuntimeBlocker(svc)
			}
			require.True(t, svc.handleOpenAIAccountUpstreamError(context.Background(), parent, 403, nil, []byte(`{"error":{"message":"product denied"}}`)))
			snapshot := svc.peekOpenAIAccountRuntimeBlock(parent)
			require.True(t, snapshot.blocked)
			require.True(t, snapshot.sharedUntil.IsZero(), "the generic disable follow-up retains the rule's proven source")
			require.True(t, svc.isOpenAIAccountRequestRuntimeBlocked(parent, "gpt-5.4"))
			runtime, reason, err := svc.resolveOpenAIExcelSchedulingAccountWithReason(context.Background(), excel)
			require.NoError(t, err)
			require.NotNil(t, runtime)
			require.Empty(t, reason)
			// A real shared write must survive a longer local block and a failed DB write.
			rl.SetAccountRuntimeBlocker(svc)
			repo.persistErr = errors.New("database unavailable")
			sharedUntil := time.Now().Add(5 * time.Minute).Truncate(time.Second)
			body := []byte(fmt.Sprintf(`{"error":{"type":"usage_limit_reached","resets_at":%d}}`, sharedUntil.Unix()))
			rl.handleExcelUpstreamError(context.Background(), excel, parent, http.StatusTooManyRequests, nil, body, "gpt-5.6-sol")
			require.Equal(t, []int64{excel.ID}, repo.rateLimited)
			require.Empty(t, repo.modelLimited)
			require.Nil(t, parent.RateLimitResetAt)
			require.Equal(t, snapshot, svc.peekOpenAIAccountRuntimeBlock(parent))
			require.Nil(t, excel.RateLimitResetAt, "a failed database write does not invent persisted cooldown")
			runtime, reason, err = svc.resolveOpenAIExcelSchedulingAccountWithReason(context.Background(), excel)
			require.NoError(t, err)
			require.NotNil(t, runtime)
			require.Empty(t, reason)
			svc.ClearAccountSchedulingBlock(parent.ID)
			_, exists := svc.openaiAccountRuntimeBlockSource.Load(parent.ID)
			require.False(t, exists)
		})
	}
}

func TestExcelRuntimeRuleSourceUsesCompleteFailure(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   string
	}{
		{401, ""}, {402, ""}, {429, ""}, {529, ""},
		{403, "token_revoked"}, {403, "organization_deactivated"},
	} {
		t.Run(fmt.Sprintf("%d/%s", tc.status, tc.code), func(t *testing.T) {
			parent, _, _ := excelResourceAccounts()
			repo := &excelRuntimeSourceRepo{excelResourceAccountRepo: excelResourceAccountRepo{parent: parent}}
			rl := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
			svc := &OpenAIGatewayService{}
			rl.SetAccountRuntimeBlocker(svc)
			// Place authoritative code beyond the persisted diagnostic truncation.
			body := []byte(fmt.Sprintf(`{"error":{"message":%q,"code":%q}}`, strings.Repeat("denied ", tempUnschedMessageMaxBytes), tc.code))
			require.True(t, rl.triggerTempUnschedulable(context.Background(), parent, TempUnschedulableRule{DurationMinutes: 30}, 0, tc.status, "denied", body))
			require.True(t, svc.peekOpenAIAccountRuntimeBlock(parent).sharedBlockedAt(time.Now()))
		})
	}
}

func TestExcelRuntimeLocalProofIsCallScoped(t *testing.T) {
	for _, minutes := range [][]int{{30, 5}, {5, 30}} {
		t.Run(fmt.Sprintf("failedRules=%d_then_%d", minutes[0], minutes[1]), func(t *testing.T) {
			parent, excel, _ := excelResourceAccounts()
			parent.Credentials["temp_unschedulable_enabled"] = true
			rules := make([]any, 0, len(minutes))
			for _, duration := range minutes {
				rules = append(rules, map[string]any{"error_code": 400, "keywords": []any{"product denied"}, "duration_minutes": duration})
			}
			parent.Credentials["temp_unschedulable_rules"] = rules
			repo := &excelRuntimeSourceRepo{excelResourceAccountRepo: excelResourceAccountRepo{parent: parent, route: excel}, persistErr: errors.New("database unavailable")}
			rl := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
			svc := &OpenAIGatewayService{accountRepo: repo, rateLimitService: rl}
			require.Nil(t, rl.runtimeBlocker)
			started := time.Now()
			svc.handleOpenAIAccountUpstreamError(context.Background(), parent, 400, nil, []byte(`{"error":{"message":"product denied"}}`))
			require.Len(t, repo.tempAttempts, 2, "both matching rules attempt persistence")
			longIndex := 0
			if minutes[1] == 30 {
				longIndex = 1
			}
			snapshot := svc.peekOpenAIAccountRuntimeBlock(parent)
			require.True(t, snapshot.blocked)
			require.Equal(t, repo.tempAttempts[longIndex], snapshot.until, "fallback retains the proven thirty-minute deadline")
			require.False(t, snapshot.until.Before(started.Add(30*time.Minute)))
			require.True(t, snapshot.sharedUntil.IsZero())
			require.Nil(t, parent.TempUnschedulableUntil, "both writes failed")
			runtime, reason, err := svc.resolveOpenAIExcelSchedulingAccountWithReason(context.Background(), excel)
			require.NoError(t, err)
			require.NotNil(t, runtime)
			require.Empty(t, reason)
		})
	}
	parent, _, _ := excelResourceAccounts()
	parent.Credentials["temp_unschedulable_enabled"] = true
	parent.Credentials["temp_unschedulable_rules"] = []any{map[string]any{"error_code": 400, "keywords": []any{"product denied"}, "duration_minutes": 30}}
	other := *parent
	other.ID++
	repo := &excelRuntimeSourceRepo{excelResourceAccountRepo: excelResourceAccountRepo{parent: parent}, persistErr: errors.New("database unavailable")}
	rl := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
	svc := &OpenAIGatewayService{accountRepo: repo, rateLimitService: rl}
	// No notifier is bound. Each call must provide its own proof and fallback.
	inherited := openAILocalTempRuleNotification{accountID: other.ID, until: time.Now().Add(time.Hour)}
	ctx := context.WithValue(context.Background(), openAILocalTempRuleNotificationKey{}, &inherited)
	start, done := make(chan struct{}), make(chan struct{}, 2)
	go func() {
		<-start
		svc.handleOpenAIAccountUpstreamError(ctx, parent, 400, nil, []byte(`{"error":{"message":"product denied"}}`))
		done <- struct{}{}
	}()
	go func() {
		<-start
		svc.handleOpenAIAccountUpstreamError(ctx, &other, 400, nil, []byte(`{"error":{"message":"invalid request"}}`))
		done <- struct{}{}
	}()
	close(start)
	<-done
	<-done
	snapshot := svc.peekOpenAIAccountRuntimeBlock(parent)
	require.True(t, snapshot.blocked, "failed persistence and an absent notifier still retain the local in-memory fallback")
	require.True(t, snapshot.sharedUntil.IsZero())
	require.False(t, svc.peekOpenAIAccountRuntimeBlock(&other).blocked, "an inherited or concurrent local proof cannot leak into this call")
	require.Equal(t, other.ID, inherited.accountID)
	svc.BlockAccountScheduling(parent, time.Now().Add(time.Minute), "upstream_disable")
	require.True(t, svc.peekOpenAIAccountRuntimeBlock(parent).sharedBlockedAt(time.Now()), "a later unrelated unknown event remains shared")
}

func TestExcelHTTP529DisabledAndSparkIsolation(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		for _, routeIndex := range []int{0, 1, 2} {
			t.Run(fmt.Sprintf("disabled=%t/route=%d", disabled, routeIndex), func(t *testing.T) {
				repo := newExcelAdmissionRepo()
				svc := &OpenAIGatewayService{rateLimitService: newExcelTestRateLimiter(t, repo), cfg: &config.Config{}, accountRepo: repo}
				bl := &excelOverloadBlocker{OpenAIGatewayService: svc}
				rl := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
				rl.SetAccountRuntimeBlocker(bl)
				if disabled {
					rl.SetSettingService(&SettingService{settingRepo: &excelOverloadSettingsRepo{}})
				}
				account := &repo.accounts[routeIndex]
				rl.HandleUpstreamError(context.Background(), account, 529, nil, nil)
				if disabled {
					require.Empty(t, repo.overloaded)
					require.Zero(t, bl.routeID)
					for i := range repo.accounts {
						require.Nil(t, repo.accounts[i].OverloadUntil)
						require.False(t, svc.peekOpenAIAccountRuntimeBlock(&repo.accounts[i]).blocked)
					}
					return
				}
				require.Equal(t, []int64{account.ID}, repo.overloaded)
				require.Equal(t, account.ID, bl.routeID)
				for i := range repo.accounts {
					if repo.accounts[i].ID == account.ID {
						require.NotNil(t, repo.accounts[i].OverloadUntil)
						require.True(t, svc.peekOpenAIAccountRuntimeBlock(&repo.accounts[i]).blocked)
					} else {
						require.Nil(t, repo.accounts[i].OverloadUntil)
						require.False(t, svc.peekOpenAIAccountRuntimeBlock(&repo.accounts[i]).blocked)
					}
				}
			})
		}
	}
}
