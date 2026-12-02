package service

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestComposeExcelShadowRuntimeAccountIsolation(t *testing.T) {
	parent, shadow, spark := excelResourceAccounts()
	for _, ordinary := range []*Account{nil, parent, spark} {
		got, err := ComposeExcelShadowRuntimeAccount(ordinary, nil)
		require.NoError(t, err)
		require.Same(t, ordinary, got)
	}
	parent.Concurrency, parent.Priority = 7, 11
	parent.RateMultiplier, parent.LoadFactor = floatPtr(0.25), intPtr(9)
	parent.ProxyID = &parent.ID
	parent.Proxy = &Proxy{ID: parent.ID, PoolSwitchStatusCodes: []int{429}}
	parent.Status, parent.Schedulable = StatusDisabled, false
	parent.Extra = map[string]any{"openai_long_context_billing_enabled": true, "proxy_pool": map[string]any{"ids": []any{int64(3)}}, "codex_5h_used_percent": 20.0}
	parent.Credentials["user_agent"] = "parent-ua"
	parent.Credentials["header_override_enabled"] = true
	parent.Credentials["header_overrides"] = map[string]any{"x-parent": "forbidden"}
	parent.Credentials["compact_model_mapping"] = map[string]any{"parent": "parent"}
	parent.Credentials["custom_error_codes"] = []any{401}
	parent.Credentials["chatgpt_account_id"] = "secret-id"
	shadow.Concurrency, shadow.Priority = 3, 4
	shadow.RateMultiplier, shadow.LoadFactor = floatPtr(0.8), intPtr(5)
	shadow.Name = "route"
	shadow.GroupIDs = []int64{12}
	group := &Group{ID: 12}
	shadow.AccountGroups = []AccountGroup{{AccountID: shadow.ID, GroupID: group.ID, Account: shadow, Group: group}}
	group.AccountGroups = shadow.AccountGroups
	shadow.Groups = []*Group{group}
	shadow.Extra = map[string]any{"stale": true}
	shadow.Credentials["header_override_enabled"] = true
	shadow.Credentials["header_overrides"] = map[string]any{"x-local": "route"}
	shadow.Credentials["compact_model_mapping"] = map[string]any{"local": "local"}
	shadow.GetModelMapping()
	shadow.GetHeaderOverrides()
	got, err := ComposeExcelShadowRuntimeAccount(shadow, parent)
	require.NoError(t, err)
	require.Equal(t, shadow.Name, got.Name)
	require.Equal(t, shadow.Status, got.Status)
	require.True(t, got.Schedulable)
	require.Equal(t, shadow.GroupIDs, got.GroupIDs)
	require.Equal(t, shadow.Concurrency, got.Concurrency)
	require.Equal(t, shadow.Priority, got.Priority)
	require.Equal(t, shadow.LoadFactor, got.LoadFactor)
	require.Equal(t, shadow.RateMultiplier, got.RateMultiplier)
	require.Equal(t, parent.RateMultiplier, got.effectiveLedgerRateMultiplier())
	require.Equal(t, parent.Extra, got.Extra)
	require.Equal(t, "parent-ua", got.GetCredential("user_agent"))
	for _, key := range []string{"access_token", "refresh_token", "cookie", "chatgpt_account_id"} {
		require.NotContains(t, got.Credentials, key)
	}
	require.Equal(t, shadow.GetHeaderOverrides(), got.GetHeaderOverrides())
	require.Equal(t, shadow.GetCompactModelMapping(), got.GetCompactModelMapping())
	got.Extra["runtime"] = true
	got.Credentials["runtime"] = true
	got.GetHeaderOverrides()["x-local"] = "changed"
	got.GetModelMapping()["gpt-5.6-sol"] = "new-model"
	require.NotContains(t, parent.Extra, "runtime")
	require.NotContains(t, shadow.Credentials, "runtime")
	require.NotContains(t, got.Credentials, "custom_error_codes")
	require.Equal(t, "route", shadow.GetHeaderOverrides()["x-local"])
	require.Equal(t, "gpt-5.6-sol", shadow.GetModelMapping()["gpt-5.6-sol"])
}

func TestComposeExcelShadowRuntimeAccountImageSizePolicy(t *testing.T) {
	for _, tc := range []struct {
		name        string
		parentTiers []string
		shadowExtra map[string]any
		wantTiers   []string
	}{
		{"parent 1K shadow 4K", []string{ImageBillingSize1K}, map[string]any{AccountExtraOpenAIImageSizeTiers: []string{ImageBillingSize4K}}, []string{ImageBillingSize4K}},
		{"parent 4K shadow 1K", []string{ImageBillingSize4K}, map[string]any{AccountExtraOpenAIImageSizeTiers: []any{ImageBillingSize1K}}, []string{ImageBillingSize1K}},
		{"missing extra", []string{ImageBillingSize1K}, nil, nil},
		{"missing key", []string{ImageBillingSize1K}, map[string]any{}, nil},
		{"empty", []string{ImageBillingSize1K}, map[string]any{AccountExtraOpenAIImageSizeTiers: []any{}}, nil},
		{"all tiers", []string{ImageBillingSize1K}, map[string]any{AccountExtraOpenAIImageSizeTiers: []any{ImageBillingSize1K, ImageBillingSize2K, ImageBillingSize4K}}, nil},
		{"legacy invalid tiers", []string{ImageBillingSize1K}, map[string]any{AccountExtraOpenAIImageSizeTiers: []any{"invalid"}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent, shadow, _ := excelResourceAccounts()
			parent.Extra = map[string]any{AccountExtraOpenAIImageSizeTiers: tc.parentTiers, "shared": "parent"}
			shadow.Extra = tc.shadowExtra
			before, err := json.Marshal([]*Account{parent, shadow})
			require.NoError(t, err)
			runtime, err := ComposeExcelShadowRuntimeAccount(shadow, parent)
			require.NoError(t, err)
			require.Equal(t, tc.wantTiers, runtime.OpenAIImageSizeTiers())
			require.Equal(t, "parent", runtime.Extra["shared"])
			raw, present := shadow.Extra[AccountExtraOpenAIImageSizeTiers]
			if present {
				require.Contains(t, runtime.Extra, AccountExtraOpenAIImageSizeTiers)
				require.Equal(t, raw, runtime.Extra[AccountExtraOpenAIImageSizeTiers])
			} else {
				require.NotContains(t, runtime.Extra, AccountExtraOpenAIImageSizeTiers)
			}
			for _, tier := range []string{ImageBillingSize1K, ImageBillingSize2K, ImageBillingSize4K} {
				require.Equal(t, shadow.SupportsOpenAIImageSizeTier(tier), runtime.SupportsOpenAIImageSizeTier(tier))
			}
			runtime.Extra[AccountExtraOpenAIImageSizeTiers] = []string{ImageBillingSize2K}
			runtime.Extra["shared"] = "runtime"
			after, err := json.Marshal([]*Account{parent, shadow})
			require.NoError(t, err)
			require.JSONEq(t, string(before), string(after))
		})
	}
}

func TestComposeExcelShadowRuntimeAccountPreservesRouteSchedulingState(t *testing.T) {
	parent, shadow, _ := excelResourceAccounts()
	now, until := time.Now(), time.Now().Add(time.Hour)
	parentUntil := until.Add(time.Hour)
	parent.RateLimitResetAt, parent.TempUnschedulableUntil, parent.OverloadUntil = &parentUntil, &parentUntil, &parentUntil
	parent.LastUsedAt, parent.SessionWindowEnd = &parentUntil, &parentUntil
	shadow.RateLimitedAt, shadow.RateLimitResetAt = &now, &until
	shadow.TempUnschedulableUntil, shadow.TempUnschedulableReason = &until, "route pause"
	shadow.OverloadUntil, shadow.LastUsedAt = &until, &now
	shadow.SessionWindowStart, shadow.SessionWindowEnd, shadow.SessionWindowStatus = &now, &until, "route"
	setAccountModelRateLimitSnapshot(parent, "parent:model", parentUntil, "parent_rule", now)
	setAccountModelRateLimitSnapshot(shadow, "route:model", until, "route_rule", now)
	runtime, err := ComposeExcelShadowRuntimeAccount(shadow, parent)
	require.NoError(t, err)
	require.Equal(t, shadow.RateLimitedAt, runtime.RateLimitedAt)
	require.Equal(t, shadow.RateLimitResetAt, runtime.RateLimitResetAt)
	require.Equal(t, shadow.TempUnschedulableUntil, runtime.TempUnschedulableUntil)
	require.Equal(t, shadow.TempUnschedulableReason, runtime.TempUnschedulableReason)
	require.Equal(t, shadow.OverloadUntil, runtime.OverloadUntil)
	require.Equal(t, shadow.LastUsedAt, runtime.LastUsedAt)
	require.Equal(t, shadow.SessionWindowStart, runtime.SessionWindowStart)
	require.Equal(t, shadow.SessionWindowEnd, runtime.SessionWindowEnd)
	require.Equal(t, shadow.SessionWindowStatus, runtime.SessionWindowStatus)
	limits := runtime.Extra[modelRateLimitsKey].(map[string]any)
	require.NotContains(t, limits, "parent:model")
	require.Contains(t, limits, "route:model")
	delete(limits, "route:model")
	require.True(t, shadow.isRateLimitActiveForKey("route:model"), "runtime maps must not mutate the stored route")
}

func TestExcelRuntimeProfitGateUsesParentLedgerRate(t *testing.T) {
	for _, tt := range []struct {
		name string
		rate *float64
		veto bool
	}{
		{"missing", nil, true},
		{"negative", floatPtr(-1), true},
		{"nan", floatPtr(math.NaN()), true},
		{"infinite", floatPtr(math.Inf(1)), true},
		{"free", floatPtr(0), false},
		{"below threshold", floatPtr(0.25), false},
		{"above threshold", floatPtr(2), true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			parent, excel, spark := excelResourceAccounts()
			parent.RateMultiplier = tt.rate
			excel.RateMultiplier, spark.RateMultiplier = floatPtr(0.1), floatPtr(0.1)
			runtime, err := ComposeExcelShadowRuntimeAccount(excel, parent)
			require.NoError(t, err)
			ctx := context.WithValue(context.Background(), openAIProfitControlGateCtxKey{}, &openAIProfitControlGate{threshold: 1})
			veto, _ := openAIProfitControlVetoReason(ctx, runtime)
			require.Equal(t, tt.veto, veto)
			require.Equal(t, 0.1, *runtime.RateMultiplier)
			veto, _ = openAIProfitControlVetoReason(ctx, spark)
			require.False(t, veto, "Spark bills its own configured rate")
		})
	}
}

func TestComposeExcelShadowRuntimeAccountCredentialConfig(t *testing.T) {
	t.Run("allowlist and isolation", func(t *testing.T) {
		parent, shadow, _ := excelResourceAccounts()
		parent.Credentials[accountSchedulingThresholdCredentialKey] = int64(7)
		parent.Credentials[openAIEndpointCapabilitiesCredentialKey] = map[string]any{"responses": true}
		shadow.Credentials = map[string]any{"temp_unschedulable_enabled": false, "temp_unschedulable_rules": []any{}, "access_token": "forbidden"}
		got, err := ComposeExcelShadowRuntimeAccount(shadow, parent)
		require.NoError(t, err)
		require.Equal(t, map[string]any{accountSchedulingThresholdCredentialKey: int64(7), openAIEndpointCapabilitiesCredentialKey: map[string]any{"responses": true}, "temp_unschedulable_enabled": false, "temp_unschedulable_rules": []any{}}, got.Credentials)
		got.Credentials[accountSchedulingThresholdCredentialKey] = int64(9)
		require.Equal(t, int64(7), parent.Credentials[accountSchedulingThresholdCredentialKey])
	})
	t.Run("nil credentials", func(t *testing.T) {
		parent, shadow, _ := excelResourceAccounts()
		parent.Credentials, shadow.Credentials = nil, nil
		got, err := ComposeExcelShadowRuntimeAccount(shadow, parent)
		require.NoError(t, err)
		require.Equal(t, map[string]any{}, got.Credentials)
		require.Nil(t, parent.Credentials)
		require.Nil(t, shadow.Credentials)
	})
}

func TestComposeExcelShadowRuntimeAccountHeadersAndParentChanges(t *testing.T) {
	parent, shadow, _ := excelResourceAccounts()
	parent.Credentials[credKeyHeaderOverrideEnabled] = true
	parent.Credentials[credKeyHeaderOverrides] = map[string]any{"x-parent": "secret"}
	shadow.Credentials[credKeyHeaderOverrideEnabled] = true
	shadow.Credentials[credKeyHeaderOverrides] = map[string]any{"x-route-hint" + ":gpt-5.6-sol": "explicit-route"}
	got, err := ComposeExcelShadowRuntimeAccount(shadow, parent)
	require.NoError(t, err)
	value, ok := got.HeaderOverrideValue("x-route-hint", "gpt-5.6-sol")
	require.True(t, ok)
	require.Equal(t, "explicit-route", value)
	shadow.Credentials[credKeyHeaderOverrideEnabled] = false
	got, err = ComposeExcelShadowRuntimeAccount(shadow, parent)
	require.NoError(t, err)
	require.Empty(t, got.GetHeaderOverrides())
	delete(shadow.Credentials, credKeyHeaderOverrideEnabled)
	delete(shadow.Credentials, credKeyHeaderOverrides)
	got, err = ComposeExcelShadowRuntimeAccount(shadow, parent)
	require.NoError(t, err)
	require.Empty(t, got.GetHeaderOverrides())
	require.NotContains(t, got.Credentials, credKeyHeaderOverrides)
}

func TestExcelRuntimeReloadsParentWithoutUpdatingShadow(t *testing.T) {
	parent, shadow, _ := excelResourceAccounts()
	shadow.Extra = map[string]any{AccountExtraOpenAIImageSizeTiers: []string{ImageBillingSize4K}}
	repo := &excelResourceAccountRepo{parent: parent, route: shadow}
	svc := &OpenAIGatewayService{accountRepo: repo, rateLimitService: newExcelTestRateLimiter(t, repo)}
	ctx := context.Background()
	parent.Extra = map[string]any{"openai_long_context_billing_enabled": true, "state_enabled": true, "proxy_pool": map[string]any{"enabled": true}, AccountExtraOpenAIImageSizeTiers: []string{ImageBillingSize1K}}
	parent.ProxyID = &parent.ID
	parent.Proxy = &Proxy{ID: parent.ID}
	parent.Credentials["user_agent"] = "first"
	first, err := svc.resolveOpenAIExcelSchedulingAccount(ctx, shadow)
	require.NoError(t, err)
	parent.Concurrency, parent.Priority = 19, 3
	parent.Extra["openai_long_context_billing_enabled"] = false
	parent.Extra[AccountExtraOpenAIImageSizeTiers] = []string{ImageBillingSize2K}
	delete(parent.Extra, "state_enabled")
	delete(parent.Extra, "proxy_pool")
	parent.Proxy, parent.ProxyID = nil, nil
	delete(parent.Credentials, "user_agent")
	next, err := svc.resolveOpenAIExcelSchedulingAccount(ctx, shadow)
	require.NoError(t, err)
	require.Equal(t, shadow.Concurrency, next.Concurrency)
	require.Equal(t, shadow.Priority, next.Priority)
	require.Equal(t, false, next.Extra["openai_long_context_billing_enabled"])
	require.NotContains(t, next.Extra, "state_enabled")
	require.NotContains(t, next.Extra, "proxy_pool")
	require.Nil(t, next.Proxy)
	require.Nil(t, next.ProxyID)
	require.NotContains(t, next.Credentials, "user_agent")
	require.Equal(t, true, first.Extra["openai_long_context_billing_enabled"])
	require.Equal(t, []string{ImageBillingSize4K}, first.OpenAIImageSizeTiers())
	require.Equal(t, []string{ImageBillingSize4K}, next.OpenAIImageSizeTiers())
	require.Nil(t, first.Proxy, "an unconfigured Excel route stays direct even when its parent has a proxy")
	require.Equal(t, 2, shadow.Concurrency)
	require.Equal(t, map[string]any{AccountExtraOpenAIImageSizeTiers: []string{ImageBillingSize4K}}, shadow.Extra)
	require.Equal(t, []int64{parent.ID, parent.ID}, repo.reads)
	hydrated := svc.finalRecheckOpenAIAccount(ctx, shadow)
	require.Equal(t, shadow.Concurrency, hydrated.Concurrency)
	require.Nil(t, hydrated.Proxy)
	require.Empty(t, repo.extraUpdated)
}

type excelTemporaryRulesRepo struct {
	modelRouterCooldownRepo
	tempCalls     int
	tempAccountID int64
}

func (r *excelTemporaryRulesRepo) SetTempUnschedulable(_ context.Context, id int64, _ time.Time, _ string) error {
	r.tempCalls++
	r.tempAccountID = id
	return nil
}

func TestExcelTemporaryRulesStayLocal(t *testing.T) {
	parent, shadow, _ := excelResourceAccounts()
	parent.Credentials["temp_unschedulable_enabled"] = true
	parent.Credentials["temp_unschedulable_rules"] = []any{map[string]any{"error_code": 403, "keywords": []any{"product denied"}, "duration_minutes": 5}}
	runtime, err := ComposeExcelShadowRuntimeAccount(shadow, parent)
	require.NoError(t, err)
	require.False(t, runtime.IsTempUnschedulableEnabled())
	shadow.Credentials["temp_unschedulable_enabled"] = true
	shadow.Credentials["temp_unschedulable_rules"] = parent.Credentials["temp_unschedulable_rules"]
	runtime, err = ComposeExcelShadowRuntimeAccount(shadow, parent)
	require.NoError(t, err)
	repo := &excelTemporaryRulesRepo{}
	rl := NewRateLimitService(repo, nil, nil, nil, nil)
	svc := &OpenAIGatewayService{}
	rl.SetAccountRuntimeBlocker(svc)
	body := []byte(`{"error":{"message":"Excel product denied"}}`)
	require.True(t, rl.handleExcelUpstreamError(context.Background(), runtime, parent, 403, nil, body, "gpt-5.6-sol"))
	require.Len(t, repo.writes, 1)
	require.Equal(t, shadow.ID, repo.writes[0].accountID)
	require.True(t, isExcelLocalTempUnschedReason(repo.writes[0].reason))
	parent.TempUnschedulableUntil = &repo.writes[0].resetAt
	parent.TempUnschedulableReason = repo.writes[0].reason
	require.True(t, parent.IsCredentialUsableForExcel())
	parent.TempUnschedulableReason = "OAuth 401: invalid credentials"
	require.False(t, parent.IsCredentialUsableForExcel(), "the credential owner's active authentication recovery window remains authoritative")
	require.False(t, svc.peekOpenAIAccountRuntimeBlock(parent).blocked)
	require.True(t, rl.handleExcelUpstreamError(context.Background(), runtime, parent, 403, nil, body, ""))
	require.Equal(t, 1, repo.tempCalls)
	require.Equal(t, shadow.ID, repo.tempAccountID)
	require.True(t, svc.peekOpenAIAccountRuntimeBlock(runtime).blocked)
	require.False(t, svc.peekOpenAIAccountRuntimeBlock(parent).blocked)
	svc.ClearAccountSchedulingBlock(runtime.ID)
	require.False(t, svc.peekOpenAIAccountRuntimeBlock(runtime).blocked)
}

func TestExcelLocalRuleRuntimeProjection(t *testing.T) {
	parent, shadow, _ := excelResourceAccounts()
	sibling := *shadow
	sibling.ID++
	now := time.Now()
	until := now.Add(5 * time.Minute)
	state := TempUnschedState{Source: excelLocalTempRuleSource, StatusCode: 401, RuleIndex: 0, TriggeredAtUnix: now.Unix(), UntilUnix: until.Unix()}
	reasonBytes, err := json.Marshal(state)
	require.NoError(t, err)
	reason := string(reasonBytes)
	parent.TempUnschedulableUntil, parent.TempUnschedulableReason = &until, reason
	parent.Extra = map[string]any{modelRateLimitsKey: map[string]any{"parent-local-model": map[string]any{"reason": reason, "reset_at": until.Format(time.RFC3339)}}}
	shadow.TempUnschedulableUntil, shadow.TempUnschedulableReason = &until, reason
	require.True(t, parent.IsCredentialUsableForExcel())
	projected, err := ComposeExcelShadowRuntimeAccount(shadow, parent)
	require.NoError(t, err)
	require.Equal(t, reason, projected.TempUnschedulableReason)
	require.NotContains(t, projected.Extra, modelRateLimitsKey)
	other, err := ComposeExcelShadowRuntimeAccount(&sibling, parent)
	require.NoError(t, err)
	require.Nil(t, other.TempUnschedulableUntil)
	require.NotContains(t, other.Extra, modelRateLimitsKey)
	state.Source = ""
	legacy, err := json.Marshal(state)
	require.NoError(t, err)
	parent.TempUnschedulableReason = string(legacy)
	require.False(t, parent.IsCredentialUsableForExcel(), "a persisted authentication pause is distinct from an explicit local route rule")
}

func TestExcelForwardRefreshesExpiredParentCredentials(t *testing.T) {
	parent, shadow, _ := excelResourceAccounts()
	past, future := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	parent.AutoPauseOnExpired, parent.ExpiresAt = true, &past
	parent.Credentials["expires_at"] = past.Format(time.RFC3339)
	parent.RateLimitResetAt, parent.TempUnschedulableUntil, parent.OverloadUntil = &future, &future, &future
	parent.SessionWindowEnd = &future
	parent.Extra = map[string]any{"codex_5h_used_percent": 100.0, "codex_7d_used_percent": 100.0,
		"codex_5h_reset_at": future.Format(time.RFC3339), "codex_7d_reset_at": future.Format(time.RFC3339),
		"codex_usage_updated_at": time.Now().Format(time.RFC3339)}
	refreshRepo := &excelDiscoveryRefreshRepo{account: parent}
	repo := &excelResourceAccountRepo{AccountRepository: refreshRepo, parent: parent, route: shadow}
	executor := &excelDiscoveryRefreshExecutor{}
	provider := NewOpenAITokenProvider(repo, nil, nil)
	provider.SetRefreshAPI(NewOAuthRefreshAPI(repo, nil), executor)
	svc := &OpenAIGatewayService{accountRepo: repo, openAITokenProvider: provider}
	credential, runtime, token, err := svc.prepareExcelSession(context.Background(), shadow)
	require.NoError(t, err)
	require.Equal(t, parent.ID, credential.ID)
	require.Equal(t, shadow.ID, runtime.ID)
	require.Nil(t, runtime.RateLimitResetAt)
	require.Nil(t, runtime.TempUnschedulableUntil)
	require.Nil(t, runtime.OverloadUntil)
	require.Nil(t, runtime.SessionWindowEnd)
	require.Equal(t, openAIQuotaHeadroomNeutralFactor, openAIQuotaHeadroomFactor(runtime, time.Now()))
	_, hasResetWindow := openAISchedulingResetWindowEnd(runtime, time.Now())
	require.False(t, hasResetWindow)
	require.Equal(t, "fresh-token", token)
	require.Equal(t, 1, executor.calls)
	require.Equal(t, []int64{parent.ID}, refreshRepo.updateIDs)
}

func TestExcelWebParentUsesNestedSessionCredentials(t *testing.T) {
	for _, kind := range []string{"access", "refresh"} {
		t.Run(kind, func(t *testing.T) {
			parent, shadow, _ := excelResourceAccounts()
			parent.Type = AccountTypeWeb
			session := map[string]any{"access_token": "nested-access", "expires_at": time.Now().Add(time.Hour).Format(time.RFC3339)}
			wantToken := "nested-access"
			wantRefreshes := 0
			if kind == "refresh" {
				delete(session, "access_token")
				session["refresh_token"] = "nested-refresh"
				session["expires_at"] = time.Now().Add(-time.Hour).Format(time.RFC3339)
				wantToken, wantRefreshes = "fresh-token", 1
			}
			parent.Credentials = map[string]any{openAILoginCredentialSessionKey: session}
			require.True(t, parent.IsCredentialUsableForExcel())
			refreshRepo := &excelDiscoveryRefreshRepo{account: parent}
			repo := &excelResourceAccountRepo{AccountRepository: refreshRepo, parent: parent, route: shadow}
			executor := &excelDiscoveryRefreshExecutor{}
			provider := NewOpenAITokenProvider(repo, nil, nil)
			provider.SetRefreshAPI(NewOAuthRefreshAPI(repo, nil), executor)
			svc := &OpenAIGatewayService{accountRepo: repo, openAITokenProvider: provider}
			_, runtime, token, err := svc.prepareExcelSession(context.Background(), shadow)
			require.NoError(t, err)
			require.Equal(t, shadow.ID, runtime.ID)
			require.Equal(t, wantToken, token)
			require.Equal(t, wantRefreshes, executor.calls)
			parent.Status = StatusError
			require.False(t, parent.IsCredentialUsableForExcel(), "authentication failures remain authoritative")
		})
	}
}

type excelCredentialRecoveryRepo struct {
	excelResourceAccountRepo
	tempIDs  []int64
	errorIDs []int64
}

func (r *excelCredentialRecoveryRepo) SetTempUnschedulable(ctx context.Context, id int64, until time.Time, reason string) error {
	account, err := r.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if account == nil || account.ID != id {
		return ErrAccountNotFound
	}
	r.tempIDs = append(r.tempIDs, id)
	account.TempUnschedulableUntil, account.TempUnschedulableReason = &until, reason
	return nil
}

func (r *excelCredentialRecoveryRepo) SetError(ctx context.Context, id int64, message string) error {
	account, err := r.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if account == nil || account.ID != id {
		return ErrAccountNotFound
	}
	r.errorIDs = append(r.errorIDs, id)
	account.Status, account.ErrorMessage = StatusError, message
	return nil
}

func TestExcelParentAuthenticationRecoveryWindow(t *testing.T) {
	for _, kind := range []string{AccountTypeOAuth, AccountTypeWeb} {
		t.Run(kind, func(t *testing.T) {
			parent, shadow, _ := excelResourceAccounts()
			parent.Type = kind
			if kind == AccountTypeWeb {
				parent.Credentials = map[string]any{openAILoginCredentialSessionKey: map[string]any{
					"access_token": "nested-access", "refresh_token": "nested-refresh",
				}}
			}
			repo := &excelCredentialRecoveryRepo{excelResourceAccountRepo: excelResourceAccountRepo{parent: parent, route: shadow}}
			gateway := &OpenAIGatewayService{accountRepo: repo}
			spy := &excelTempRuleSafetySpy{}
			limiter := &RateLimitService{accountRepo: repo, cfg: &config.Config{}, tokenCacheInvalidator: spy, openAIOAuthRecovery: spy, runtimeBlocker: gateway}
			ctx := context.Background()
			before, err := gateway.resolveOpenAIExcelSchedulingAccount(ctx, shadow)
			require.NoError(t, err)
			require.NotNil(t, before)
			require.True(t, limiter.handleExcelUpstreamDefaultError(ctx, shadow, parent, http.StatusUnauthorized, nil, []byte(`{"error":{"message":"access token expired"}}`), ""))
			require.Empty(t, repo.errorIDs, "refreshable credentials must retain active status")
			require.Equal(t, StatusActive, parent.Status)
			require.Equal(t, []int64{parent.ID}, repo.tempIDs)
			require.NotNil(t, parent.TempUnschedulableUntil)
			require.True(t, isOpenAIAuthUnavailableReason(parent.TempUnschedulableReason))
			require.Nil(t, shadow.TempUnschedulableUntil)
			require.Equal(t, 1, spy.invalidated)
			wantQueued := 1
			if kind == AccountTypeWeb {
				wantQueued = 0
			}
			require.Equal(t, wantQueued, spy.recovered, "the OAuth recovery queue does not consume Web sessions")
			blocked, reason, err := gateway.resolveOpenAIExcelSchedulingAccountWithReason(ctx, shadow)
			require.NoError(t, err)
			require.Nil(t, blocked)
			require.Equal(t, openAIExcelParentCredentialReason, reason)
			_, _, err = gateway.resolveExcelForwardAccount(ctx, before)
			require.Error(t, err)
			past := time.Now().Add(-time.Second)
			parent.TempUnschedulableUntil = &past
			recovered, err := gateway.resolveOpenAIExcelSchedulingAccount(ctx, shadow)
			require.NoError(t, err)
			require.NotNil(t, recovered)
			require.True(t, gateway.peekOpenAIAccountRuntimeBlock(parent).blocked, "expired DB state is authoritative even while an older parent memory block remains")
		})
	}
}

func TestExcelParent429PauseWithOAuthTextStaysRouteLocal(t *testing.T) {
	parent, shadow, _ := excelResourceAccounts()
	parent.Credentials["temp_unschedulable_enabled"] = true
	parent.Credentials["temp_unschedulable_rules"] = []any{map[string]any{
		"error_code": http.StatusTooManyRequests, "keywords": []any{"OAuth rate limit"}, "duration_minutes": 5,
	}}
	repo := &excelCredentialRecoveryRepo{excelResourceAccountRepo: excelResourceAccountRepo{parent: parent, route: shadow}}
	gateway := &OpenAIGatewayService{accountRepo: repo}
	limiter := &RateLimitService{accountRepo: repo, cfg: &config.Config{}, runtimeBlocker: gateway}
	ctx := context.Background()
	require.True(t, limiter.HandleTempUnschedulable(ctx, parent, http.StatusTooManyRequests, []byte("OAuth rate limit")))
	require.Equal(t, []int64{parent.ID}, repo.tempIDs)
	var state TempUnschedState
	require.NoError(t, json.Unmarshal([]byte(parent.TempUnschedulableReason), &state))
	require.Equal(t, http.StatusTooManyRequests, state.StatusCode)
	require.Equal(t, "OAuth rate limit", state.ErrorMessage)
	for _, reason := range []string{parent.TempUnschedulableReason, "OAuth rate limit 401"} {
		parent.TempUnschedulableReason = reason
		require.True(t, parent.IsCredentialUsableForExcel())
		selected, err := gateway.resolveOpenAIExcelSchedulingAccount(ctx, shadow)
		require.NoError(t, err)
		require.NotNil(t, selected, "parent business error text does not govern the shadow")
	}
}

func TestComposeExcelShadowRuntimeAccountInvalidParent(t *testing.T) {
	parent, shadow, _ := excelResourceAccounts()
	for _, mutate := range []func(*Account){
		func(p *Account) { p.ID++ }, func(p *Account) { p.Type = AccountTypeAPIKey },
		func(p *Account) { p.Platform = PlatformAnthropic }, func(p *Account) { p.ParentAccountID = &shadow.ID },
	} {
		invalid := *parent
		mutate(&invalid)
		got, err := ComposeExcelShadowRuntimeAccount(shadow, &invalid)
		require.Error(t, err)
		require.Nil(t, got)
	}
	got, err := ComposeExcelShadowRuntimeAccount(shadow, nil)
	require.Error(t, err)
	require.Nil(t, got)
	now := time.Now()
	parent.SessionWindowStart = &now
	got, err = ComposeExcelShadowRuntimeAccount(shadow, parent)
	require.NoError(t, err)
	require.Nil(t, got.SessionWindowStart)
}
