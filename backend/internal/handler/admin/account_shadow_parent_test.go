package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAccountDetailSIWCParentLoginHints(t *testing.T) {
	const email = "parent@example.invalid"
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name        string
		loginEmail  string
		verified    bool
		wantSecrets bool
		prepare     bool
	}{
		{"verified", email, true, true, false},
		{"prepare verified using stored proof", email, true, true, true},
		{"different login", "other@example.invalid", true, false, false},
		{"unverified email", email, false, false, false},
		{"prepare requires an available verifier", email, false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent := service.Account{ID: 12, Platform: service.PlatformOpenAI, Type: service.AccountTypeWeb, Credentials: map[string]any{
				"email": tc.loginEmail, "authorized_email": email, "access_token": "synthetic-access", "password": "synthetic-password", "totp_secret": "synthetic-seed",
			}}
			if tc.verified {
				service.RecordOpenAIAuthorizedIdentity(parent.Credentials, email)
			}
			svc := newStubAdminService()
			svc.accounts = []service.Account{parent}
			h := &AccountHandler{adminService: svc}
			r := gin.New()
			r.GET("/accounts/:id", h.GetByID)
			w := httptest.NewRecorder()
			path := "/accounts/12"
			if tc.prepare {
				path += "?prepare_siwc_parent=1"
			}
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
			for _, secret := range []string{"synthetic-access", "synthetic-password", "synthetic-seed"} {
				require.NotContains(t, w.Body.String(), secret)
			}
			if tc.prepare {
				require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
				if !tc.verified {
					require.Equal(t, http.StatusServiceUnavailable, w.Code)
					require.Contains(t, w.Body.String(), "OPENAI_SIWC_PARENT_VERIFICATION_UNAVAILABLE")
					return
				}
			}
			require.Equal(t, http.StatusOK, w.Code)
			var result struct {
				Data struct {
					Login *siwcParentLoginHint `json:"siwc_parent_login"`
				} `json:"data"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
			if !tc.verified {
				require.Nil(t, result.Data.Login)
				return
			}
			require.Equal(t, &siwcParentLoginHint{Email: email, HasPassword: tc.wantSecrets, HasTOTPSecret: tc.wantSecrets}, result.Data.Login)
		})
	}
}

func TestScopedSIWCParentPreparationForbidden(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &AccountHandler{}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		ctx := adminaccess.WithPrincipal(c.Request.Context(), &adminaccess.Principal{})
		c.Request = c.Request.WithContext(ctx)
	})
	r.GET("/api/v1/admin/accounts/:id", h.ScopedAdminKeyAccounts, h.GetByID)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/12?prepare_siwc_parent=1", nil))
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), "OPENAI_SIWC_ADMIN_REQUIRED")
}

func TestOpenAIShadowParentCompactProjection(t *testing.T) {
	parentID := int64(100)
	compactSupported, compactUnsupported := true, false
	for _, tc := range []struct {
		name     string
		extra    map[string]any
		expected *bool
	}{
		{name: "observed", extra: map[string]any{"openai_compact_supported": true}, expected: &compactSupported},
		{name: "unknown", extra: map[string]any{"openai_compact_supported": "unknown"}},
		{name: "missing"},
		{name: "force on", extra: map[string]any{"openai_compact_mode": service.OpenAICompactModeForceOn, "openai_compact_supported": false}, expected: &compactSupported},
		{name: "force off", extra: map[string]any{"openai_compact_mode": service.OpenAICompactModeForceOff, "openai_compact_supported": true}, expected: &compactUnsupported},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent := &service.Account{ID: parentID, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, GroupIDs: []int64{10}, Extra: tc.extra}
			if parent.Extra != nil {
				parent.Extra["openai_compact_checked_at"] = "2026-11-29T12:00:00Z"
			}
			for _, protocol := range []string{service.UpstreamProtocolExcel, service.UpstreamProtocolSIWC} {
				child := &service.Account{ID: 200, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, GroupIDs: []int64{20}, UpstreamProtocol: protocol, ParentAccountID: &parentID, QuotaDimension: service.QuotaDimensionGlobal}
				if protocol == service.UpstreamProtocolSIWC {
					child.Credentials = map[string]any{"oauth_flow": "siwc"}
				}
				parents := map[int64]*service.Account{parentID: parent}
				out := dto.AccountFromServiceShallow(child)
				enrichShadowParentInfo([]AccountWithConcurrency{{Account: out}}, parents)
				require.Equal(t, tc.expected, out.ParentOpenAICompactSupported)
				require.Equal(t, parent.GetExtraString("openai_compact_checked_at"), out.ParentOpenAICompactCheckedAt)
				require.Equal(t, tc.expected, dto.AccountListItemFromAccount(out).ParentOpenAICompactSupported)
				for _, groups := range [][]int64{{20}, {10, 20}} {
					policy := adminaccess.Policy{Rules: []adminaccess.Rule{{Permissions: []string{"accounts.read", "accounts.identity.read"}, GroupIDs: groups, AccountTypes: []string{service.AccountTypeOAuth}}}}
					ctx := adminaccess.WithPrincipal(context.Background(), &adminaccess.Principal{Policy: policy})
					scoped := scopedAdminAccountDTO(child, policy)
					projectScopedOpenAIShadow(ctx, scoped, child, nil, parents)
					if len(groups) == 1 {
						require.NotContains(t, scoped, "parent_account_id")
						require.NotContains(t, scoped, "parent_openai_compact_checked_at")
					} else {
						require.Equal(t, parent.ID, scoped["parent_account_id"])
						require.Equal(t, parent.GetExtraString("openai_compact_checked_at"), scoped["parent_openai_compact_checked_at"])
					}
					if len(groups) == 1 || tc.expected == nil {
						require.NotContains(t, scoped, "parent_openai_compact_supported")
					} else {
						require.Equal(t, *tc.expected, scoped["parent_openai_compact_supported"])
					}
				}
			}
		})
	}
}

type siwcShadowProjectionAdmin struct {
	service.AdminService
	child   *service.Account
	parent  *service.Account
	queried []int64
	loaded  []int64
}

func (s *siwcShadowProjectionAdmin) ListSIWCShadowsByParents(_ context.Context, ids []int64) ([]*service.Account, error) {
	s.queried = ids
	light := *s.child
	light.GroupIDs = nil
	return []*service.Account{&light}, nil
}

func (s *siwcShadowProjectionAdmin) GetAccountsByIDs(_ context.Context, ids []int64) ([]*service.Account, error) {
	s.loaded = ids
	var rows []*service.Account
	for _, id := range ids {
		for _, row := range []*service.Account{s.parent, s.child} {
			if row != nil && row.ID == id {
				rows = append(rows, row)
			}
		}
	}
	return rows, nil
}

func TestSIWCScopedListProjectsBoundAuthorization(t *testing.T) {
	parent := &service.Account{ID: 10, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, GroupIDs: []int64{1}, Credentials: map[string]any{"plan_type": "pro", "access_token": "parent-test-token"}}
	service.RecordOpenAIAuthorizedIdentity(parent.Credentials, "parent@example.com")
	identity, err := service.SIWCShadowParentIdentity(parent)
	require.NoError(t, err)
	slim := &service.Account{ID: 20, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, GroupIDs: []int64{2}, UpstreamProtocol: service.UpstreamProtocolSIWC, QuotaDimension: service.QuotaDimensionGlobal, ParentAccountID: &parent.ID}
	child := *slim
	child.Credentials = map[string]any{"oauth_flow": "siwc", "siwc_authorization_status": "authorized", "email": "parent@example.com", service.SIWCShadowParentIdentityCredentialKey: identity}
	stub := &siwcShadowProjectionAdmin{child: &child, parent: parent}
	h := &AccountHandler{adminService: stub}
	for _, groups := range [][]int64{{2}, {1, 2}} {
		policy := adminaccess.Policy{Rules: []adminaccess.Rule{{Permissions: []string{"accounts.read", "accounts.identity.read"}, GroupIDs: groups, AccountTypes: []string{service.AccountTypeOAuth}}}}
		ctx := adminaccess.WithPrincipal(context.Background(), &adminaccess.Principal{Policy: policy})
		sources := h.loadScopedOpenAIShadowSources(ctx, []*service.Account{slim}, true)
		require.ElementsMatch(t, []int64{parent.ID, child.ID}, stub.loaded)
		out := scopedAdminAccountDTO(slim, policy)
		projectScopedOpenAIShadow(ctx, out, slim, nil, sources)
		credentials := out["credentials"].(gin.H)
		require.NotContains(t, credentials, service.SIWCShadowParentIdentityCredentialKey)
		require.NotContains(t, credentials, "email")
		require.Equal(t, false, out["siwc_usage_readable"])
		if len(groups) == 1 {
			require.NotContains(t, out, "parent_account_id")
			require.NotContains(t, out, "openai_siwc_eligibility")
			require.NotContains(t, credentials, "siwc_authorization_status")
		} else {
			require.Equal(t, parent.ID, out["parent_account_id"])
			require.Equal(t, "pro", out["parent_plan_type"])
			require.Equal(t, "authorized", credentials["siwc_authorization_status"])
			require.NotNil(t, out["openai_siwc_eligibility"])
		}
	}
}

func TestSIWCUsageProjectionAndParentOperationScope(t *testing.T) {
	parent := &service.Account{ID: 111, Name: "Synthetic Web parent", Platform: service.PlatformOpenAI, Type: service.AccountTypeWeb,
		Status: service.StatusActive, GroupIDs: []int64{11}, Credentials: map[string]any{"access_token": "parent-secret"},
		Extra: map[string]any{
			"codex_credits_snapshot":      map[string]any{"credits": map[string]any{"has_credits": true, "balance": "39", "private": "hidden-credit-data"}, "fetched_at": 1800000000},
			"codex_reset_credit_snapshot": map[string]any{"available_count": 1, "credits": []map[string]any{{"expires_at": "2099-01-01", "id": "private-credit-id"}}},
			"codex_referral_snapshot":     map[string]any{"program_id": "codex_referral_consumer", "available_invites": 2, "grants": []map[string]any{{"recipient": "private@example.invalid"}}},
			"private_parent_extra":        "not-for-shadow",
		},
	}
	service.RecordOpenAIAuthorizedIdentity(parent.Credentials, "parent@example.invalid")
	identity, err := service.SIWCShadowParentIdentity(parent)
	require.NoError(t, err)
	child := &service.Account{ID: 222, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
		Status: service.StatusActive, GroupIDs: []int64{22}, UpstreamProtocol: service.UpstreamProtocolSIWC,
		QuotaDimension: service.QuotaDimensionGlobal, ParentAccountID: &parent.ID,
		Credentials: map[string]any{"oauth_flow": "siwc", service.SIWCShadowParentIdentityCredentialKey: identity},
	}
	stub := &siwcShadowProjectionAdmin{parent: parent, child: child}
	h := &AccountHandler{adminService: stub}
	permissions := []string{"accounts.read", "accounts.usage.read", "accounts.stats.read", "openai.quota.read", "openai.referrals.read"}
	for _, tc := range []struct {
		name       string
		groups     []int64
		mismatch   bool
		wantView   bool
		wantWrites bool
	}{
		{name: "administrator", wantView: true, wantWrites: true},
		{name: "both groups read only", groups: []int64{11, 22}, wantView: true},
		{name: "child group only", groups: []int64{22}},
		{name: "identity mismatch", mismatch: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			if len(tc.groups) > 0 {
				// A write grant on the child alone cannot authorize any parent write.
				ctx = adminaccess.WithPrincipal(ctx, &adminaccess.Principal{Policy: adminaccess.Policy{Rules: []adminaccess.Rule{
					{GroupIDs: tc.groups, AccountTypes: []string{service.AccountTypeOAuth, service.AccountTypeWeb}, Permissions: permissions},
					{GroupIDs: []int64{22}, AccountTypes: []string{service.AccountTypeOAuth}, Permissions: []string{"openai.quota.reset", "openai.referrals.invite"}},
				}}})
			}
			if tc.mismatch {
				child.Credentials[service.SIWCShadowParentIdentityCredentialKey] = "former-parent"
				defer func() { child.Credentials[service.SIWCShadowParentIdentityCredentialKey] = identity }()
			}
			sources := h.loadScopedOpenAIShadowSources(ctx, []*service.Account{child}, true)
			require.ElementsMatch(t, []int64{parent.ID, child.ID}, stub.loaded)
			out := dto.Account{ID: child.ID}
			enrichSIWCShadowUsage(ctx, &out, child, sources)
			require.Equal(t, child.ID, out.ID)
			if tc.wantView {
				require.NotNil(t, out.SIWCUsageSource)
				require.Equal(t, parent.ID, out.SIWCUsageSource.ID)
				require.Equal(t, service.AccountTypeWeb, out.SIWCUsageSource.Type)
				require.True(t, out.SIWCUsageSource.CanQueryQuota)
				require.True(t, out.SIWCUsageSource.CanReadReferral)
				require.Equal(t, tc.wantWrites, out.SIWCUsageSource.CanResetQuota)
				require.Equal(t, tc.wantWrites, out.SIWCUsageSource.CanSendReferral)
				encoded, err := json.Marshal(out.SIWCUsageSource)
				require.NoError(t, err)
				for _, hidden := range []string{"credentials", "parent-secret", "hidden-credit-data", "private-credit-id", "private@example.invalid", "not-for-shadow"} {
					require.NotContains(t, string(encoded), hidden)
				}
			} else {
				require.Nil(t, out.SIWCUsageSource)
			}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/111/reset-quota?siwc_shadow_id=222", nil).WithContext(ctx)
			require.Equal(t, tc.wantWrites, bindSIWCUsageSource(c, stub, parent.ID, func(view *dto.OpenAIUsageSource) bool { return view.CanResetQuota }))
		})
	}
}

func TestSIWCChildIDProjectionRespectsChildScope(t *testing.T) {
	parent := &service.Account{ID: 10, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, GroupIDs: []int64{1}}
	child := &service.Account{ID: 20, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, GroupIDs: []int64{2}, UpstreamProtocol: service.UpstreamProtocolSIWC, QuotaDimension: service.QuotaDimensionGlobal, ParentAccountID: &parent.ID, Credentials: map[string]any{"oauth_flow": "siwc"}}
	stub := &siwcShadowProjectionAdmin{child: child}
	h := &AccountHandler{adminService: stub}
	for _, groups := range [][]int64{{1}, {1, 2}} {
		ctx := adminaccess.WithPrincipal(context.Background(), &adminaccess.Principal{Policy: adminaccess.Policy{Rules: []adminaccess.Rule{{Permissions: []string{"accounts.read"}, GroupIDs: groups, AccountTypes: []string{service.AccountTypeOAuth}}}}})
		ids := h.loadSIWCShadowIDs(ctx, []*service.Account{parent})
		out := gin.H{}
		projectScopedOpenAIShadow(ctx, out, parent, ids, nil)
		require.Equal(t, []int64{parent.ID}, stub.queried)
		require.Equal(t, []int64{child.ID}, stub.loaded)
		if len(groups) == 1 {
			require.NotContains(t, out, "siwc_shadow_id")
		} else {
			require.Equal(t, child.ID, out["siwc_shadow_id"])
		}
		require.Equal(t, false, out["siwc_authorization_manageable"])
	}
}

func TestEnrichShadowParentInfo(t *testing.T) {
	detectedPlanParentID := int64(100)
	manualOverrideParentID := int64(101)
	dirtyPlanParentID := int64(102)
	parents := map[int64]*service.Account{
		detectedPlanParentID: {
			ID:       detectedPlanParentID,
			Platform: service.PlatformOpenAI,
			Type:     service.AccountTypeOAuth,
			Credentials: map[string]any{
				"email":                   "owner@example.com",
				"chatgpt_plan_type":       " K12 ",
				"subscription_expires_at": "2026-12-31T00:00:00Z",
				"chatgpt_account_id":      "acct_123",
			},
			Extra: map[string]any{"privacy_mode": "training_off"},
		},
		manualOverrideParentID: {
			ID:       manualOverrideParentID,
			Platform: service.PlatformOpenAI,
			Type:     service.AccountTypeOAuth,
			Credentials: map[string]any{
				"plan_type":         " FREE ",
				"chatgpt_plan_type": "plus",
			},
		},
		dirtyPlanParentID: {
			ID:       dirtyPlanParentID,
			Platform: service.PlatformOpenAI,
			Type:     service.AccountTypeOAuth,
			Credentials: map[string]any{
				"plan_type":         map[string]any{"name": "free"},
				"chatgpt_plan_type": " ChatGPTPro ",
			},
		},
	}

	items := []AccountWithConcurrency{
		{Account: &dto.Account{ID: 200, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, ParentAccountID: &detectedPlanParentID}},
		{Account: &dto.Account{ID: 201, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, ParentAccountID: &manualOverrideParentID}},
		{Account: &dto.Account{ID: 202, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, ParentAccountID: &dirtyPlanParentID}},
		{Account: &dto.Account{ID: 1}},
		{Account: &dto.Account{ID: 203, ParentAccountID: ptrInt64(999)}},
	}

	enrichShadowParentInfo(items, parents)

	require.Equal(t, "owner@example.com", items[0].ParentEmail, "影子回填母账号邮箱")
	require.Equal(t, "k12", items[0].ParentPlanType)
	require.Equal(t, "training_off", items[0].ParentPrivacyMode)
	require.Equal(t, "2026-12-31T00:00:00Z", items[0].ParentSubscriptionExpiresAt)
	require.Equal(t, "acct_123", items[0].ParentChatGPTAccountID)
	require.Equal(t, "free", items[1].ParentPlanType, "手动 plan_type 覆盖自动识别值")
	require.Equal(t, "chatgptpro", items[2].ParentPlanType, "脏 plan_type 回退到自动识别别名")

	require.Empty(t, items[3].ParentEmail, "非影子不回填")
	require.Empty(t, items[4].ParentEmail, "母账号缺失时优雅留空")
}

func TestEnrichShadowParentInfoPreservesSparkAndOrdinary(t *testing.T) {
	parentID := int64(100)
	parent := &service.Account{ID: parentID, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Extra: map[string]any{"codex_reset_credit_snapshot": map[string]any{"available_count": 0}}}
	extra := map[string]any{"codex_reset_credit_snapshot": map[string]any{"available_count": 7}, "codex_spark_5h_used_percent": 42.0}
	spark := &dto.Account{ID: 200, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, ParentAccountID: &parentID, QuotaDimension: service.QuotaDimensionSpark, Extra: extra}
	ordinary := &dto.Account{ID: 300, Extra: extra}
	protocolOnly := &dto.Account{ID: 400, UpstreamProtocol: service.UpstreamProtocolExcel, Extra: extra}
	items := []AccountWithConcurrency{{Account: spark}, {Account: ordinary}, {Account: protocolOnly}, {}}
	enrichShadowParentInfo(items, map[int64]*service.Account{parentID: parent})
	require.Same(t, spark, items[0].Account)
	require.Same(t, ordinary, items[1].Account)
	require.Same(t, protocolOnly, items[2].Account)
	for _, item := range items[:3] {
		require.Equal(t, extra, item.Extra)
	}
}

func TestShadowParentCredentialProjection(t *testing.T) {
	for _, protocol := range []string{service.UpstreamProtocolDefault, service.UpstreamProtocolExcel} {
		for _, residual := range []bool{false, true} {
			t.Run(protocol+"/"+map[bool]string{false: "empty", true: "residual"}[residual], func(t *testing.T) {
				parentID := int64(100)
				expiry := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
				operationalExpiry := time.Now().Add(24 * time.Hour).UTC().Truncate(time.Second)
				parent := &service.Account{ID: parentID, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusError, ErrorMessage: "HTTP 401 sensitive-upstream-text", ExpiresAt: &operationalExpiry, Credentials: map[string]any{"access_token": "parent-secret", "refresh_token": "refresh-secret", "cookie": "cookie-secret", "expires_at": expiry.Format(time.RFC3339)}}
				child := &service.Account{ID: 200, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, ParentAccountID: &parentID, UpstreamProtocol: protocol, Status: service.StatusActive, Schedulable: true, ExpiresAt: &operationalExpiry, Credentials: map[string]any{"model_mapping": map[string]any{"a": "b"}}}
				if residual {
					child.Credentials["access_token"] = "child-secret"
				}
				h := &AccountHandler{}
				items := []AccountWithConcurrency{{Account: h.accountResponseFromService(child)}}
				enrichShadowParentInfo(items, map[int64]*service.Account{parentID: parent})
				out := items[0].Account
				require.True(t, out.CredentialsStatus["has_access_token"])
				require.True(t, out.CredentialsStatus["has_refresh_token"])
				require.True(t, out.ParentCredentialStatus.Resolved)
				require.True(t, out.ParentCredentialStatus.NeedsReauth)
				if protocol == service.UpstreamProtocolExcel {
					require.NotNil(t, out.ParentCredentialStatus.Usable)
					require.False(t, *out.ParentCredentialStatus.Usable)
				} else {
					require.Nil(t, out.ParentCredentialStatus.Usable)
				}
				require.Equal(t, expiry, *out.ParentCredentialStatus.ExpiresAt)
				require.Equal(t, child.Status, out.Status)
				require.Equal(t, child.ErrorMessage, out.ErrorMessage)
				require.False(t, out.ErrorFromParent)
				require.True(t, out.Schedulable)
				require.Equal(t, operationalExpiry.Unix(), *out.ExpiresAt)
				for _, response := range []any{out, dto.AccountListItemFromAccount(out)} {
					encoded, err := json.Marshal(response)
					require.NoError(t, err)
					for _, secret := range []string{"parent-secret", "refresh-secret", "cookie-secret", "child-secret"} {
						require.NotContains(t, string(encoded), secret)
					}
					require.Contains(t, string(encoded), "parent_credential_status")
				}
				parent.Credentials = map[string]any{"access_token": "refreshed-secret", "expires_at": operationalExpiry.Unix()}
				parent.Status = service.StatusDisabled
				parent.ErrorMessage = ""
				enrichShadowParentInfo(items, map[int64]*service.Account{parentID: parent})
				require.True(t, operationalExpiry.Equal(*out.ParentCredentialStatus.ExpiresAt))
				require.False(t, out.ParentCredentialStatus.NeedsReauth)
				require.False(t, out.CredentialsStatus["has_refresh_token"])
				parent.RateLimitResetAt, parent.OverloadUntil, parent.TempUnschedulableUntil = &operationalExpiry, &operationalExpiry, &operationalExpiry
				parent.TempUnschedulableReason = service.BuildAccountSchedulingThresholdReason("quota window")
				enrichShadowParentInfo(items, map[int64]*service.Account{parentID: parent})
				if protocol == service.UpstreamProtocolExcel {
					require.NotNil(t, out.ParentCredentialStatus.Usable)
					require.True(t, *out.ParentCredentialStatus.Usable, "disabled and business cooldowns do not disable parent credentials")
				}
				require.False(t, out.ParentCredentialStatus.NeedsReauth)
				parent.Status = service.StatusError
				parent.ErrorMessage = "HTTP 429 rate limited"
				enrichShadowParentInfo(items, map[int64]*service.Account{parentID: parent})
				require.False(t, out.ParentCredentialStatus.NeedsReauth)
				enrichShadowParentInfo(items, nil)
				require.False(t, out.ParentCredentialStatus.Resolved)
				require.Empty(t, out.CredentialsStatus)
			})
		}
	}
}

func TestShadowParentCredentialIdentity(t *testing.T) {
	parentID := int64(100)
	for _, tc := range []struct {
		name     string
		parent   *service.Account
		protocol string
		valid    bool
	}{
		{"missing", nil, service.UpstreamProtocolExcel, false},
		{"api-key", &service.Account{ID: parentID, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey}, service.UpstreamProtocolExcel, false},
		{"nested", &service.Account{ID: parentID, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, ParentAccountID: ptrInt64(99)}, service.UpstreamProtocolExcel, false},
		{"mismatched", &service.Account{ID: 99, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth}, service.UpstreamProtocolExcel, false},
		{"web-excel", &service.Account{ID: parentID, Platform: service.PlatformOpenAI, Type: service.AccountTypeWeb}, service.UpstreamProtocolExcel, true},
		{"web-spark", &service.Account{ID: parentID, Platform: service.PlatformOpenAI, Type: service.AccountTypeWeb}, service.UpstreamProtocolDefault, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := &dto.Account{ID: 200, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, ParentAccountID: &parentID, UpstreamProtocol: tc.protocol, CredentialsStatus: map[string]bool{"has_access_token": true}}
			enrichShadowParentInfo([]AccountWithConcurrency{{Account: out}}, map[int64]*service.Account{parentID: tc.parent})
			require.Equal(t, tc.valid, out.ParentCredentialStatus.Resolved)
			require.Empty(t, out.CredentialsStatus)
		})
	}
	ordinary := &dto.Account{ID: 1, CredentialsStatus: map[string]bool{"has_access_token": true}}
	enrichShadowParentInfo([]AccountWithConcurrency{{Account: ordinary}}, nil)
	require.Nil(t, ordinary.ParentCredentialStatus)
	require.True(t, ordinary.CredentialsStatus["has_access_token"])
}

func TestParentCredentialAuthenticationClassification(t *testing.T) {
	for _, tc := range []struct {
		message string
		want    bool
	}{
		{"Unauthorized (401): invalid token", true},
		{"Authentication failed (401): refresh_token missing, cannot recover", true},
		{"OAuth 401: session expired", true},
		{"Token refresh failed: invalid_grant", true},
		{"openai_oauth_reauth_required", true},
		{"HTTP 429: quota exceeded", false},
		{"HTTP 500: upstream unavailable", false},
		{"Forbidden (403): insufficient quota", false},
		{"operator disabled", false},
	} {
		t.Run(tc.message, func(t *testing.T) {
			require.Equal(t, tc.want, parentCredentialNeedsReauth(&service.Account{Status: service.StatusError, ErrorMessage: tc.message}))
		})
	}
}

func ptrInt64(v int64) *int64 { return &v }
