package admin

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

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
