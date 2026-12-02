package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

func newBackendImageEligibilityTestAccount(id int64, groupID int64, enabled bool) Account {
	account := Account{
		ID:          id,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		Credentials: map[string]any{"plan_type": "free"},
		Extra: map[string]any{
			openAIOAuthWebBackendEnabledExtraKey: enabled,
		},
	}
	if groupID > 0 {
		account.GroupIDs = []int64{groupID}
	}
	return account
}

func newBackendImageLoginEligibilityTestAccount(id int64, groupID int64) Account {
	account := Account{
		ID:          id,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeWeb,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		Credentials: map[string]any{"access_token": "login-token"},
	}
	if groupID > 0 {
		account.GroupIDs = []int64{groupID}
	}
	return account
}

func newBackendImageSchedulerTestService(accounts []Account) *OpenAIGatewayService {
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.LoadBatchEnabled = false
	return &OpenAIGatewayService{
		accountRepo:        stubOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}
}

func TestOpenAIBackendImageEligibilityRequiresWebBackendEnabled(t *testing.T) {
	now := time.Date(2026, 4, 29, 12, 0, 0, 0, time.UTC)

	enabled := newBackendImageEligibilityTestAccount(1, 0, true)
	require.True(t, isOpenAIBackendImageAccountEligible(&enabled, now))

	missingSwitch := newBackendImageEligibilityTestAccount(2, 0, true)
	missingSwitch.Extra = map[string]any{}
	require.False(t, isOpenAIBackendImageAccountEligible(&missingSwitch, now))

	disabledSwitch := newBackendImageEligibilityTestAccount(3, 0, false)
	require.False(t, isOpenAIBackendImageAccountEligible(&disabledSwitch, now))

	legacyOnly := newBackendImageEligibilityTestAccount(6, 0, false)
	legacyOnly.Extra = map[string]any{openAIOAuthImagesBackendEnabledExtraKey: true}
	require.True(t, isOpenAIBackendImageAccountEligible(&legacyOnly, now))

	webDisabledLegacyEnabled := newBackendImageEligibilityTestAccount(7, 0, true)
	webDisabledLegacyEnabled.Extra = map[string]any{
		openAIOAuthWebBackendEnabledExtraKey:    false,
		openAIOAuthImagesBackendEnabledExtraKey: true,
	}
	require.False(t, isOpenAIBackendImageAccountEligible(&webDisabledLegacyEnabled, now))

	paidOAuth := newBackendImageEligibilityTestAccount(4, 0, true)
	paidOAuth.Credentials = map[string]any{"plan_type": "plus"}
	require.Equal(t, OpenAIImagesOAuthRouteResponses, paidOAuth.ResolveOpenAIWebBackendRoute())
	require.False(t, isOpenAIBackendImageAccountEligible(&paidOAuth, now))

	apiKey := newBackendImageEligibilityTestAccount(5, 0, true)
	apiKey.Type = AccountTypeAPIKey
	require.False(t, isOpenAIBackendImageAccountEligible(&apiKey, now))
}

func TestOpenAIWebBackendRouteEligibilityAllowsWebSession(t *testing.T) {
	now := time.Date(2026, 4, 29, 12, 0, 0, 0, time.UTC)
	login := newBackendImageLoginEligibilityTestAccount(6, 0)

	require.True(t, IsOpenAIWebAccount(&login))
	require.True(t, login.IsOpenAIBackendImageLogin())
	require.Equal(t, OpenAIWebBackendRoute, login.ResolveOpenAIWebBackendRoute())
	require.True(t, isOpenAIWebBackendRouteAccount(&login))
	require.True(t, isOpenAIBackendImageRouteAccount(&login))
	require.True(t, isOpenAIBackendImageAccountEligible(&login, now))
}

func TestOpenAIBackendImageEligibilityIgnoresRateLimitAndRejectsUnschedulable(t *testing.T) {
	now := time.Date(2026, 4, 29, 12, 0, 0, 0, time.UTC)
	future := now.Add(time.Hour)
	past := now.Add(-time.Hour)

	rateLimited := newBackendImageEligibilityTestAccount(10, 0, true)
	rateLimited.RateLimitedAt = &future
	rateLimited.RateLimitResetAt = &future
	require.True(t, isOpenAIBackendImageAccountEligible(&rateLimited, now))

	tests := []struct {
		name   string
		mutate func(*Account)
	}{
		{
			name: "status error",
			mutate: func(account *Account) {
				account.Status = StatusError
			},
		},
		{
			name: "schedulable false",
			mutate: func(account *Account) {
				account.Schedulable = false
			},
		},
		{
			name: "expired with auto pause",
			mutate: func(account *Account) {
				account.AutoPauseOnExpired = true
				account.ExpiresAt = &past
			},
		},
		{
			name: "overload active",
			mutate: func(account *Account) {
				account.OverloadUntil = &future
			},
		},
		{
			name: "temp unschedulable active",
			mutate: func(account *Account) {
				account.TempUnschedulableUntil = &future
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			account := newBackendImageEligibilityTestAccount(11, 0, true)
			tc.mutate(&account)
			require.False(t, isOpenAIBackendImageAccountEligible(&account, now))
		})
	}
}

func TestOpenAIBackendImageWaitPlanPreservesAdmission(t *testing.T) {
	for _, route := range []string{"images", "preupload", "bound preupload"} {
		t.Run(route, func(t *testing.T) {
			ctx := context.Background()
			groupID := int64(71014)
			account := newBackendImageEligibilityTestAccount(710141, groupID, true)
			resetAt := time.Now().Add(time.Hour)
			account.RateLimitResetAt = &resetAt
			repo := &stubOpenAIAccountRepo{accounts: []Account{account}}
			svc := newBackendImageSchedulerTestService(repo.accounts)
			svc.accountRepo = repo
			svc.concurrencyService = NewConcurrencyService(schedulerTestConcurrencyCache{acquireResults: map[int64]bool{account.ID: false}})

			var selection *AccountSelectionResult
			var err error
			switch route {
			case "images":
				selection, _, err = svc.SelectAccountWithSchedulerForImages(ctx, &groupID, "", "gpt-image-2", nil, OpenAIImagesCapabilityBasic)
			case "preupload":
				selection, _, err = svc.SelectAccountForOpenAIImagePreupload(ctx, &groupID, "", "gpt-image-2")
			case "bound preupload":
				selection, _, err = svc.SelectForcedOpenAIImageAccount(ctx, &groupID, account.ID)
			}
			require.NoError(t, err)
			require.NotNil(t, selection)
			require.NotNil(t, selection.WaitPlan)
			require.NoError(t, selection.WaitPlan.Validate(ctx), "waiting must retain the selected image route even outside the scheduling context")
			require.NoError(t, svc.ValidateAccountSlotAdmission(WithOpenAIImagesEndpoint(ctx), selection.Account))

			textPlan := attachAccountWaitPlanValidator(repo, &AccountWaitPlan{AccountID: account.ID}, isOpenAIDefaultAccountAdmissionEligible)
			require.True(t, IsAccountWaitPlanInvalid(textPlan.Validate(ctx)), "ordinary text waiting must retain the Codex cooldown")
			require.True(t, IsAccountWaitPlanInvalid(svc.ValidateAccountSlotAdmission(ctx, selection.Account)), "ordinary text admission must retain the Codex cooldown")

			repo.accounts[0].Schedulable = false
			require.True(t, IsAccountWaitPlanInvalid(selection.WaitPlan.Validate(ctx)), "waiting must recheck authoritative account state")
		})
	}
}

func TestOpenAIWaitPlanAdmissionChecksRemainRequestLocal(t *testing.T) {
	for _, imageFirst := range []bool{false, true} {
		t.Run(map[bool]string{false: "default first", true: "image first"}[imageFirst], func(t *testing.T) {
			account := newBackendImageEligibilityTestAccount(710145, 0, true)
			future := time.Now().Add(time.Hour)
			account.RateLimitResetAt = &future
			repo := &stubOpenAIAccountRepo{accounts: []Account{account}}
			svc := newBackendImageSchedulerTestService(repo.accounts)
			svc.accountRepo = repo
			defaultCtx := context.Background()
			imageCtx := WithOpenAIImagesEndpoint(defaultCtx)
			previousCalls := map[bool]int{}
			selections := map[bool]*AccountSelectionResult{}
			slotChecks := map[bool]func(*Account) error{}
			for _, images := range []bool{imageFirst, !imageFirst} {
				ctx := defaultCtx
				if images {
					ctx = imageCtx
				}
				selection, err := svc.newSelectionResult(ctx, &account, false, nil, &AccountWaitPlan{
					AccountID: account.ID, MaxConcurrency: 1,
					ValidateAccountForWait: func(context.Context) error {
						previousCalls[images]++
						return nil
					},
				})
				require.NoError(t, err)
				selections[images] = selection
				slotChecks[images] = svc.AccountSlotAdmissionCheckForModel(ctx, &account, "gpt-5.4")
			}
			require.NoError(t, selections[true].WaitPlan.Validate(defaultCtx), "image admission is captured at selection")
			require.True(t, IsAccountWaitPlanInvalid(selections[false].WaitPlan.Validate(imageCtx)), "wait-time context must not switch the selected policy")
			require.Equal(t, 1, previousCalls[true])
			require.Zero(t, previousCalls[false])
			require.NoError(t, svc.ValidateAccountSlotAdmission(imageCtx, &repo.accounts[0]))
			require.True(t, IsAccountWaitPlanInvalid(svc.ValidateAccountSlotAdmission(defaultCtx, &repo.accounts[0])))
			require.NoError(t, slotChecks[true](&repo.accounts[0]))
			require.True(t, IsAccountWaitPlanInvalid(slotChecks[false](&repo.accounts[0])), "later context must not turn default admission into an image exemption")

			repo.accounts[0].RateLimitResetAt = nil
			repo.accounts[0].Extra["chatgpt_limits_image_gen_remaining"] = 0.0
			repo.accounts[0].Extra["chatgpt_limits_image_gen_reset_at"] = future.Format(time.RFC3339)
			require.NoError(t, selections[false].WaitPlan.Validate(imageCtx), "default admission keeps its own quota domain")
			require.True(t, IsAccountWaitPlanInvalid(selections[true].WaitPlan.Validate(defaultCtx)))
			require.Equal(t, 1, previousCalls[false])
			require.Equal(t, 1, previousCalls[true], "image quota failure must stop the previous callback")
			require.NoError(t, svc.ValidateAccountSlotAdmission(defaultCtx, &repo.accounts[0]))
			require.True(t, IsAccountWaitPlanInvalid(svc.ValidateAccountSlotAdmission(imageCtx, &repo.accounts[0])))
			require.NoError(t, slotChecks[false](&repo.accounts[0]))
			require.True(t, IsAccountWaitPlanInvalid(slotChecks[true](&repo.accounts[0])), "image quota changes apply even when handler context omits Endpoint")
		})
	}
}

func TestAccountSlotAdmissionCheckForModelUsesLatestBackendImageAccount(t *testing.T) {
	future := time.Now().Add(time.Hour)
	for _, imageModel := range []string{"gpt-image-2", "gpt-image-2.5-flare"} {
		for _, tc := range []struct {
			name   string
			mutate func(*Account)
			allow  bool
		}{
			{"healthy", func(*Account) {}, true},
			{"disabled", func(a *Account) { a.Status = StatusDisabled }, false},
			{"unschedulable", func(a *Account) { a.Schedulable = false }, false},
			{"backend disabled", func(a *Account) { a.Extra[openAIOAuthWebBackendEnabledExtraKey] = false }, false},
			{"route changed", func(a *Account) { a.Credentials["plan_type"] = "plus" }, false},
			{"image quota exhausted", func(a *Account) {
				a.Extra["chatgpt_limits_image_gen_remaining"] = 0.0
				a.Extra["chatgpt_limits_image_gen_reset_at"] = future.Format(time.RFC3339)
			}, false},
			{"image rate limited", func(a *Account) {
				a.Extra[modelRateLimitsKey] = map[string]any{openAIImageGenerationRateLimitKey: map[string]any{"rate_limit_reset_at": future.Format(time.RFC3339)}}
			}, false},
		} {
			t.Run(fmt.Sprintf("model=%s/%s", imageModel, tc.name), func(t *testing.T) {
				selected := newBackendImageEligibilityTestAccount(710149, 0, true)
				selected.RateLimitResetAt = &future
				repo := &waitPlanStateReaderTestRepo{
					sequentialOpenAIAccountRepo: &sequentialOpenAIAccountRepo{
						getByIDResults: []sequentialOpenAIAccountRepoGetByIDResult{{account: &selected}},
					},
					readWaitPlanAccount: func(context.Context, int64) (*Account, error) {
						t.Fatal("slot admission must use the caller's latest account")
						return nil, nil
					},
				}
				svc := &OpenAIGatewayService{accountRepo: repo}
				model := imageModel
				var ctx context.Context = context.Background()
				check := svc.AccountSlotAdmissionCheckForModel(ctx, &selected, model)
				require.NotNil(t, check)
				model = "gpt-5.4"
				ctx = WithOpenAIImagesEndpoint(ctx)
				require.True(t, OpenAIImagesEndpointFromContext(ctx))
				require.Equal(t, "gpt-5.4", model)
				selected.Status = StatusDisabled
				selected.Schedulable = false
				latest := newBackendImageEligibilityTestAccount(selected.ID, 0, true)
				latest.RateLimitResetAt = &future
				tc.mutate(&latest)

				err := check(&latest)
				if tc.allow {
					require.NoError(t, err, "image admission must use latest instead of the captured selection snapshot")
				} else {
					var invalid *AccountWaitPlanInvalidError
					require.ErrorAs(t, err, &invalid)
					require.Equal(t, latest.ID, invalid.AccountID)
				}
				require.Zero(t, repo.waitPlanReads)
				require.Zero(t, repo.getByIDCalls)
			})
		}
	}
}

func TestAccountSlotAdmissionCheckForModelResolvesRequestRule(t *testing.T) {
	for _, tc := range []struct {
		name       string
		ctx        context.Context
		model      string
		mapped     string
		paid       bool
		allowImage bool
	}{
		{"image model", context.Background(), "gpt-image-2", "", false, true},
		{"images endpoint", WithOpenAIImagesEndpoint(context.Background()), "gpt-5.4", "", false, true},
		{"image intent", WithOpenAIImageGenerationIntent(context.Background()), "gpt-5.4", "", false, true},
		{"mapped image model", context.Background(), "custom-image", "gpt-image-2", false, true},
		{"ordinary model", context.Background(), "gpt-5.4", "", false, false},
		{"responses route", context.Background(), "gpt-image-2", "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := newBackendImageEligibilityTestAccount(710150, 0, true)
			future := time.Now().Add(time.Hour)
			account.RateLimitResetAt = &future
			if tc.mapped != "" {
				account.Credentials["model_mapping"] = map[string]any{tc.model: tc.mapped}
			}
			if tc.paid {
				account.Credentials["plan_type"] = "plus"
			}
			svc := &OpenAIGatewayService{}
			ctx, model := tc.ctx, tc.model
			check := svc.AccountSlotAdmissionCheckForModel(ctx, &account, model)
			require.NotNil(t, check)
			if tc.paid {
				account.Credentials["plan_type"] = "free"
			}
			ctx = WithOpenAIImagesEndpoint(ctx)
			model = "gpt-image-2"
			require.True(t, OpenAIImagesEndpointFromContext(ctx))
			require.Equal(t, "gpt-image-2", model)
			err := check(&account)
			if tc.allowImage {
				require.NoError(t, err)
			} else {
				var invalid *AccountWaitPlanInvalidError
				require.ErrorAs(t, err, &invalid, "later model/context changes must not grant an image exemption")
				require.Equal(t, AccountWaitPlanInvalidUnschedulable, invalid.Reason)
			}
		})
	}
}

func TestAccountSlotAdmissionCheckForModelNilBoundaries(t *testing.T) {
	var svc *OpenAIGatewayService
	defaultCheck := svc.AccountSlotAdmissionCheckForModel(nil, nil, "gpt-image-2")
	require.NotNil(t, defaultCheck)
	require.NoError(t, defaultCheck(nil))
	require.NoError(t, svc.ValidateAccountSlotAdmission(nil, nil))

	account := newBackendImageEligibilityTestAccount(710152, 0, true)
	future := time.Now().Add(time.Hour)
	account.RateLimitResetAt = &future
	var defaultInvalid *AccountWaitPlanInvalidError
	require.ErrorAs(t, defaultCheck(&account), &defaultInvalid, "default eligibility uses the supplied latest account's Codex scope")
	require.Equal(t, AccountWaitPlanInvalidUnschedulable, defaultInvalid.Reason)
	imageCheck := svc.AccountSlotAdmissionCheckForModel(nil, &account, "gpt-image-2")
	require.NotNil(t, imageCheck)
	var invalid *AccountWaitPlanInvalidError
	require.ErrorAs(t, imageCheck(nil), &invalid)
	require.Equal(t, account.ID, invalid.AccountID)
	require.Equal(t, AccountWaitPlanInvalidNotFound, invalid.Reason)
}

func TestOpenAIAccountSlotAdmissionUsesSuppliedSnapshot(t *testing.T) {
	for _, login := range []bool{false, true} {
		t.Run(map[bool]string{false: "OAuth", true: "web login"}[login], func(t *testing.T) {
			account := newBackendImageEligibilityTestAccount(710146, 0, true)
			if login {
				account = newBackendImageLoginEligibilityTestAccount(account.ID, 0)
			}
			future := time.Now().Add(time.Hour)
			account.RateLimitResetAt = &future
			repo := &waitPlanStateReaderTestRepo{
				sequentialOpenAIAccountRepo: &sequentialOpenAIAccountRepo{},
				readWaitPlanAccount: func(context.Context, int64) (*Account, error) {
					t.Fatal("slot admission must check the supplied snapshot")
					return nil, nil
				},
			}
			svc := &OpenAIGatewayService{accountRepo: repo}
			ctx := WithOpenAIImagesEndpoint(context.Background())
			require.NoError(t, svc.ValidateAccountSlotAdmission(ctx, &account))
			account.Schedulable = false
			require.True(t, IsAccountWaitPlanInvalid(svc.ValidateAccountSlotAdmission(ctx, &account)))
			require.Zero(t, repo.waitPlanReads)
			require.Zero(t, repo.getByIDCalls)
		})
	}
}

func TestOpenAIAccountSlotAdmissionPreservesLegacyEligibilityBoundary(t *testing.T) {
	for _, kind := range []string{"API key", "other platform", "web login", "shadow", "Excel", "Spark"} {
		t.Run(kind, func(t *testing.T) {
			account := newBackendImageEligibilityTestAccount(710147, 0, true)
			account.Status = StatusDisabled
			account.Schedulable = false
			account.Credentials["plan_type"] = "plus"
			switch kind {
			case "API key":
				account.Type = AccountTypeAPIKey
			case "other platform":
				account.Platform = PlatformGrok
			case "web login":
				account.Type = AccountTypeWeb
			case "shadow":
				parentID := int64(710148)
				account.ParentAccountID = &parentID
			case "Excel":
				account.UpstreamProtocol = UpstreamProtocolExcel
			case "Spark":
				account.QuotaDimension = QuotaDimensionSpark
			}
			require.False(t, SupportsOpenAICodexCredits(&account))
			svc := &OpenAIGatewayService{}
			require.NoError(t, svc.ValidateAccountSlotAdmission(context.Background(), &account))
			if !isOpenAIBackendImageRouteAccount(&account) {
				require.NoError(t, svc.ValidateAccountSlotAdmission(WithOpenAIImagesEndpoint(context.Background()), &account))
			}
			selected := newBackendImageEligibilityTestAccount(account.ID, 0, true)
			require.True(t, SupportsOpenAICodexCredits(&selected))
			check := svc.AccountSlotAdmissionCheckForModel(context.Background(), &selected, "gpt-5.4")
			require.NotNil(t, check)
			require.NoError(t, check(&account), "default slot eligibility must preserve the latest account's Codex scope")
		})
	}
}

func TestOpenAIBackendImageAdmissionRetainsHealthChecks(t *testing.T) {
	future := time.Now().Add(time.Hour)
	past := time.Now().Add(-time.Hour)
	for _, tc := range []struct {
		name   string
		mutate func(*Account)
	}{
		{"disabled", func(a *Account) { a.Status = StatusDisabled }},
		{"manually unschedulable", func(a *Account) { a.Schedulable = false }},
		{"expired", func(a *Account) { a.AutoPauseOnExpired = true; a.ExpiresAt = &past }},
		{"overloaded", func(a *Account) { a.OverloadUntil = &future }},
		{"temporarily unschedulable", func(a *Account) { a.TempUnschedulableUntil = &future }},
		{"backend disabled", func(a *Account) { a.Extra[openAIOAuthWebBackendEnabledExtraKey] = false }},
		{"image quota exhausted", func(a *Account) {
			a.Extra["chatgpt_limits_image_gen_remaining"] = 0.0
			a.Extra["chatgpt_limits_image_gen_reset_at"] = future.Format(time.RFC3339)
		}},
		{"image rate limited", func(a *Account) {
			a.Extra[modelRateLimitsKey] = map[string]any{openAIImageGenerationRateLimitKey: map[string]any{"rate_limit_reset_at": future.Format(time.RFC3339)}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := WithOpenAIImagesEndpoint(context.Background())
			account := newBackendImageEligibilityTestAccount(710151, 0, true)
			account.RateLimitResetAt = &future
			repo := &stubOpenAIAccountRepo{accounts: []Account{account}}
			svc := newBackendImageSchedulerTestService(repo.accounts)
			svc.accountRepo = repo
			selection, err := svc.newSelectionResult(ctx, &account, false, nil, &AccountWaitPlan{AccountID: account.ID, MaxConcurrency: 1})
			require.NoError(t, err)
			require.NoError(t, selection.WaitPlan.Validate(context.Background()))

			check := svc.AccountSlotAdmissionCheckForModel(ctx, &account, "gpt-image-2")
			tc.mutate(&repo.accounts[0])
			for _, err := range []error{
				selection.WaitPlan.Validate(context.Background()),
				svc.ValidateAccountSlotAdmission(ctx, &repo.accounts[0]),
				check(&repo.accounts[0]),
			} {
				var invalid *AccountWaitPlanInvalidError
				require.ErrorAs(t, err, &invalid)
				require.Equal(t, account.ID, invalid.AccountID)
				wantReason := AccountWaitPlanInvalidUnschedulable
				if tc.name == "disabled" {
					wantReason = AccountWaitPlanInvalidInactive
				}
				require.Equal(t, wantReason, invalid.Reason)
			}
		})
	}
}

func TestOpenAIImageWaitPlanKeepsOtherRoutesCooldown(t *testing.T) {
	for _, route := range []string{"responses", "other platform"} {
		t.Run(route, func(t *testing.T) {
			account := newBackendImageEligibilityTestAccount(710161, 0, true)
			if route == "responses" {
				account.Credentials["plan_type"] = "plus"
			} else {
				account.Platform = PlatformGrok
			}
			resetAt := time.Now().Add(time.Hour)
			account.RateLimitResetAt = &resetAt
			svc := newBackendImageSchedulerTestService([]Account{account})
			selection, err := svc.newSelectionResult(WithOpenAIImagesEndpoint(context.Background()), &account, false, nil, &AccountWaitPlan{AccountID: account.ID, MaxConcurrency: 1})
			require.NoError(t, err)
			require.True(t, IsAccountWaitPlanInvalid(selection.WaitPlan.Validate(context.Background())))
		})
	}
}

type openAIImageBackendPolicyEmptyRepo struct {
	stubOpenAIAccountRepo
	listWithFiltersCalls int
}

func (r *openAIImageBackendPolicyEmptyRepo) ListWithFilters(ctx context.Context, params pagination.PaginationParams, filters AccountListFilters) ([]Account, *pagination.PaginationResult, error) {
	r.listWithFiltersCalls++
	return nil, &pagination.PaginationResult{Total: 0, Page: params.Page, PageSize: params.Limit()}, nil
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForImages_BasicPaidOnlyUsesSchedulablePool(t *testing.T) {
	ctx := context.Background()
	groupID := int64(71008)
	paid := newBackendImageEligibilityTestAccount(710081, groupID, true)
	paid.Credentials = map[string]any{"access_token": "paid-token", "plan_type": "plus"}
	paid.Priority = 0
	repo := &openAIImageBackendPolicyEmptyRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{paid}}}
	svc := newBackendImageSchedulerTestService(nil)
	svc.accountRepo = repo

	selection, decision, err := svc.SelectAccountWithSchedulerForImages(
		ctx,
		&groupID,
		"",
		"gpt-image-2",
		nil,
		OpenAIImagesCapabilityBasic,
	)

	require.NoError(t, err, "paid-only basic image selection should not depend on backend-policy account listing: decision=%+v", decision)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, paid.ID, selection.Account.ID)
	require.GreaterOrEqual(t, repo.listWithFiltersCalls, 1)
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForImages_BasicMixedGroupPrefersBackendRoute(t *testing.T) {
	ctx := context.Background()
	groupID := int64(71009)
	backend := newBackendImageEligibilityTestAccount(710091, groupID, true)
	backend.Priority = 0
	paid := newBackendImageEligibilityTestAccount(710092, groupID, true)
	paid.Credentials = map[string]any{"access_token": "paid-token", "plan_type": "plus"}
	paid.Priority = 100

	svc := newBackendImageSchedulerTestService([]Account{backend, paid})
	selection, decision, err := svc.SelectAccountWithSchedulerForImages(
		ctx,
		&groupID,
		"",
		"gpt-image-2",
		nil,
		OpenAIImagesCapabilityBasic,
	)

	require.NoError(t, err, "mixed basic image selection should prefer backend account when backend can satisfy the request: decision=%+v", decision)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, backend.ID, selection.Account.ID)
	require.Equal(t, OpenAIWebBackendRoute, selection.Account.ResolveOpenAIWebBackendRoute())
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForImages_BasicMixedGroupPrefersOpenAILoginBackendRoute(t *testing.T) {
	ctx := context.Background()
	groupID := int64(71011)
	login := newBackendImageLoginEligibilityTestAccount(710111, groupID)
	login.Priority = 0
	paid := newBackendImageEligibilityTestAccount(710112, groupID, true)
	paid.Credentials = map[string]any{"access_token": "paid-token", "plan_type": "plus"}
	paid.Priority = 100

	svc := newBackendImageSchedulerTestService([]Account{login, paid})
	selection, decision, err := svc.SelectAccountWithSchedulerForImages(
		ctx,
		&groupID,
		"",
		"gpt-image-2",
		nil,
		OpenAIImagesCapabilityBasic,
	)

	require.NoError(t, err, "mixed basic image selection should treat OpenAI Login as backend and prefer it before paid native account: decision=%+v", decision)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, login.ID, selection.Account.ID)
	require.True(t, selection.Account.IsOpenAIBackendImageLogin())
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForImages_NativeMixedGroupUsesPaidResponsesRoute(t *testing.T) {
	ctx := context.Background()
	groupID := int64(71010)
	backend := newBackendImageEligibilityTestAccount(710101, groupID, true)
	backend.Priority = 0
	paid := newBackendImageEligibilityTestAccount(710102, groupID, true)
	paid.Credentials = map[string]any{"access_token": "paid-token", "plan_type": "plus"}
	paid.Priority = 100

	svc := newBackendImageSchedulerTestService([]Account{backend, paid})
	selection, decision, err := svc.SelectAccountWithSchedulerForImages(
		ctx,
		&groupID,
		"",
		"gpt-image-2",
		nil,
		OpenAIImagesCapabilityNative,
	)

	require.NoError(t, err, "mixed native image selection should choose paid responses account when backend cannot satisfy native parameters: decision=%+v", decision)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, paid.ID, selection.Account.ID)
	require.Equal(t, OpenAIImagesOAuthRouteResponses, selection.Account.ResolveOpenAIWebBackendRoute())
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForImages_NativeK12OnlyGroupUsesResponsesRoute(t *testing.T) {
	ctx := context.Background()
	groupID := int64(71012)
	k12 := newBackendImageEligibilityTestAccount(710121, groupID, false)
	k12.Credentials = map[string]any{"access_token": "k12-token", "plan_type": "k12"}

	svc := newBackendImageSchedulerTestService([]Account{k12})
	selection, decision, err := svc.SelectAccountWithSchedulerForImages(
		ctx,
		&groupID,
		"",
		"gpt-image-2",
		nil,
		OpenAIImagesCapabilityNative,
	)

	require.NoError(t, err, "K12-only native image selection should choose the schedulable OAuth account: decision=%+v", decision)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, k12.ID, selection.Account.ID)
	require.True(t, selection.Account.SupportsOpenAIImageCapability(OpenAIImagesCapabilityNative))
	require.Equal(t, OpenAIImagesOAuthRouteResponses, selection.Account.ResolveOpenAIWebBackendRoute())
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForImages_BackendDisabledOAuthIsSkipped(t *testing.T) {
	ctx := context.Background()
	groupID := int64(71001)
	disabled := newBackendImageEligibilityTestAccount(710011, groupID, false)

	svc := newBackendImageSchedulerTestService([]Account{disabled})
	selection, decision, err := svc.SelectAccountWithSchedulerForImages(
		ctx,
		&groupID,
		"",
		"gpt-image-2",
		nil,
		OpenAIImagesCapabilityBasic,
	)

	require.Error(t, err)
	require.Nil(t, selection)
	require.NotEmpty(t, decision.FailureReason)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_OpenAILoginOrdinaryRequestIsSkipped(t *testing.T) {
	ctx := context.Background()
	groupID := int64(71006)
	login := newBackendImageLoginEligibilityTestAccount(710061, groupID)

	svc := newBackendImageSchedulerTestService([]Account{login})
	selection, decision, err := svc.SelectAccountWithScheduler(
		ctx,
		&groupID,
		"",
		"",
		"gpt-5.1",
		nil,
		OpenAIUpstreamTransportAny,
		false,
	)

	require.Error(t, err)
	require.Nil(t, selection)
	require.Equal(t, "login_backend_only", decision.FailureReason)
	require.Contains(t, decision.FailureDetail, "login_backend_only=1")
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForImages_OpenAILoginBackendBasicEligible(t *testing.T) {
	ctx := context.Background()
	groupID := int64(71007)
	login := newBackendImageLoginEligibilityTestAccount(710071, groupID)

	svc := newBackendImageSchedulerTestService([]Account{login})
	selection, decision, err := svc.SelectAccountWithSchedulerForImages(
		ctx,
		&groupID,
		"",
		"gpt-image-2",
		nil,
		OpenAIImagesCapabilityBasic,
	)

	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, login.ID, selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForImages_BackendEnabledIgnoresRateLimit(t *testing.T) {
	ctx := context.Background()
	groupID := int64(71002)
	now := time.Now()
	resetAt := now.Add(time.Hour)
	account := newBackendImageEligibilityTestAccount(710021, groupID, true)
	account.RateLimitedAt = &now
	account.RateLimitResetAt = &resetAt

	svc := newBackendImageSchedulerTestService([]Account{account})
	selection, decision, err := svc.SelectAccountWithSchedulerForImages(
		ctx,
		&groupID,
		"",
		"gpt-image-2",
		nil,
		OpenAIImagesCapabilityBasic,
	)

	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, account.ID, selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
}

func TestOpenAIBackendImageRateLimitOrdinarySelectionStillRejects(t *testing.T) {
	ctx := context.Background()
	groupID := int64(71003)
	now := time.Now()
	resetAt := now.Add(time.Hour)
	rateLimited := newBackendImageEligibilityTestAccount(710031, groupID, true)
	rateLimited.RateLimitedAt = &now
	rateLimited.RateLimitResetAt = &resetAt
	rateLimited.Priority = 0
	fallback := Account{
		ID:          710032,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    5,
		GroupIDs:    []int64{groupID},
	}

	svc := newBackendImageSchedulerTestService([]Account{rateLimited, fallback})
	selection, _, err := svc.SelectAccountWithScheduler(
		ctx,
		&groupID,
		"",
		"",
		"gpt-image-2",
		nil,
		OpenAIUpstreamTransportAny,
		false,
	)

	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, fallback.ID, selection.Account.ID)
}

func TestResolveOpenAIImagesGroupRoutingPolicy_IncludesOpenAILoginAsBackendOnly(t *testing.T) {
	ctx := context.Background()
	groupID := int64(71012)
	login := newBackendImageLoginEligibilityTestAccount(710121, groupID)
	svc := &OpenAIGatewayService{accountRepo: stubOpenAIAccountRepo{accounts: []Account{login}}}

	policy, err := svc.ResolveOpenAIImagesGroupRoutingPolicy(ctx, &groupID)
	require.NoError(t, err)
	require.True(t, policy.BackendAvailable)
	require.False(t, policy.NativeAvailable)
	require.True(t, policy.FreeOnly())

	paid := newBackendImageEligibilityTestAccount(710122, groupID, true)
	paid.Credentials = map[string]any{"access_token": "paid-token", "plan_type": "plus"}
	svc = &OpenAIGatewayService{accountRepo: stubOpenAIAccountRepo{accounts: []Account{login, paid}}}

	policy, err = svc.ResolveOpenAIImagesGroupRoutingPolicy(ctx, &groupID)
	require.NoError(t, err)
	require.True(t, policy.BackendAvailable)
	require.True(t, policy.NativeAvailable)
	require.True(t, policy.Mixed())
}

func TestResolveOpenAIImagesGroupRoutingPolicy_RequiresEnabledBackendAndIgnoresRateLimit(t *testing.T) {
	ctx := context.Background()
	groupID := int64(71004)
	now := time.Now()
	resetAt := now.Add(time.Hour)

	enabledRateLimited := newBackendImageEligibilityTestAccount(710041, groupID, true)
	enabledRateLimited.RateLimitedAt = &now
	enabledRateLimited.RateLimitResetAt = &resetAt
	svc := &OpenAIGatewayService{accountRepo: stubOpenAIAccountRepo{accounts: []Account{enabledRateLimited}}}
	policy, err := svc.ResolveOpenAIImagesGroupRoutingPolicy(ctx, &groupID)
	require.NoError(t, err)
	require.True(t, policy.BackendAvailable)
	require.False(t, policy.NativeAvailable)
	require.True(t, policy.FreeOnly())

	disabled := newBackendImageEligibilityTestAccount(710042, groupID, false)
	svc = &OpenAIGatewayService{accountRepo: stubOpenAIAccountRepo{accounts: []Account{disabled}}}
	policy, err = svc.ResolveOpenAIImagesGroupRoutingPolicy(ctx, &groupID)
	require.NoError(t, err)
	require.False(t, policy.BackendAvailable)
	require.False(t, policy.NativeAvailable)
}

func TestApplyOpenAIImagesGroupRoutingPolicy_FreeOnlyBackendEnabledIgnoresRateLimit(t *testing.T) {
	ctx := context.Background()
	groupID := int64(71005)
	now := time.Now()
	resetAt := now.Add(time.Hour)

	parsed := func() *OpenAIImagesRequest {
		return &OpenAIImagesRequest{
			Model:              "gpt-image-2",
			Prompt:             "生成海报文字“你好世界”",
			RequiredCapability: OpenAIImagesCapabilityNative,
			N:                  1,
			ExplicitSize:       true,
			Size:               "1536x1024",
			SizeTier:           "2K",
		}
	}

	enabledRateLimited := newBackendImageEligibilityTestAccount(710051, groupID, true)
	enabledRateLimited.RateLimitedAt = &now
	enabledRateLimited.RateLimitResetAt = &resetAt
	svc := &OpenAIGatewayService{accountRepo: stubOpenAIAccountRepo{accounts: []Account{enabledRateLimited}}}
	downgraded, changed, err := svc.ApplyOpenAIImagesGroupRoutingPolicy(ctx, &groupID, parsed())
	require.NoError(t, err)
	require.True(t, changed)
	require.Equal(t, OpenAIImagesCapabilityBasic, downgraded.RequiredCapability)

	disabled := newBackendImageEligibilityTestAccount(710052, groupID, false)
	svc = &OpenAIGatewayService{accountRepo: stubOpenAIAccountRepo{accounts: []Account{disabled}}}
	_, changed, err = svc.ApplyOpenAIImagesGroupRoutingPolicy(ctx, &groupID, parsed())
	require.NoError(t, err)
	require.False(t, changed)
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForImages_WarmPoolEnabledBypassesForBackendImageLogin(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(71013)
	login := newBackendImageLoginEligibilityTestAccount(710131, groupID)
	login.Priority = 0
	warmOAuth := newBackendImageEligibilityTestAccount(710132, groupID, true)
	warmOAuth.Priority = 100
	warmOAuth.Credentials = map[string]any{
		"access_token":  "warm-access-token",
		"refresh_token": "warm-refresh-token",
		"plan_type":     "plus",
		"model_mapping": map[string]any{"gpt-image-2": "gpt-image-2"},
	}
	accounts := []Account{login, warmOAuth}
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Gateway.OpenAIWS.LBTopK = 1
	cfg.Gateway.OpenAIWS.AccountWarmPool.BucketSyncFillMin = 0
	svc := newOpenAIWarmPoolTestService(cfg, accounts, stubConcurrencyCache{})
	svc.cache = &schedulerTestGatewayCache{}
	svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService("true")
	svc.SetOpenAIWarmPoolUsageReader(&openAIWarmPoolUsageReaderStub{})
	pool := svc.getOpenAIWarmPool()
	defer pool.Stop()
	waitForStartupBootstrapToSettle(t, pool)
	clearWarmPoolReadyStates(pool, accounts)
	now := time.Now()
	pool.accountState(warmOAuth.ID).finishSuccess(now, pool.config().GlobalEntryTTL)
	require.True(t, pool.bucketState(groupID).promote(warmOAuth.ID, now, pool.config().BucketEntryTTL))

	selection, decision, err := svc.SelectAccountWithSchedulerForImages(ctx, &groupID, "", "gpt-image-2", nil, OpenAIImagesCapabilityBasic)

	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, login.ID, selection.Account.ID)
	require.False(t, decision.WarmPoolTried)
	require.Zero(t, decision.WarmPoolCandidateCount)
}
