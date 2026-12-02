package admin

import (
	"context"
	"encoding/json"
	"log/slog"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func canReadShadowAccount(ctx context.Context, permission string, account *service.Account) bool {
	if account == nil {
		return false
	}
	principal := adminaccess.RestrictedFromContext(ctx)
	return principal == nil || principal.Policy.AllowsAccount(permission, scopedAccountResource(account))
}

func canReadOpenAIShadowParent(ctx context.Context, parent *service.Account) bool {
	return canReadShadowAccount(ctx, "accounts.read", parent) && !parent.IsShadow() && !parent.IsOpenAISiwc() && parent.IsOpenAIOAuth()
}

func canReadOpenAIShadowParentIdentity(ctx context.Context, account, parent *service.Account) bool {
	return canReadShadowAccount(ctx, "accounts.identity.read", account) && canReadShadowAccount(ctx, "accounts.identity.read", parent)
}

func (h *AccountHandler) loadSIWCShadowIDs(ctx context.Context, accounts []*service.Account) map[int64]int64 {
	reader, ok := h.adminService.(interface {
		ListSIWCShadowsByParents(context.Context, []int64) ([]*service.Account, error)
	})
	if !ok {
		return nil
	}
	parentIDs := make([]int64, 0, len(accounts))
	parents := make(map[int64]struct{}, len(accounts))
	for _, account := range accounts {
		if account == nil || account.ID <= 0 || account.IsShadow() || account.IsOpenAISiwc() || !account.IsOpenAIOAuth() || !canReadShadowAccount(ctx, "accounts.read", account) {
			continue
		}
		parentIDs = append(parentIDs, account.ID)
		parents[account.ID] = struct{}{}
	}
	if len(parentIDs) == 0 {
		return nil
	}
	shadows, err := reader.ListSIWCShadowsByParents(ctx, parentIDs)
	if err != nil {
		slog.Warn("account_siwc_shadow_ids_failed", "error", err)
		return nil
	}
	if adminaccess.RestrictedFromContext(ctx) != nil && len(shadows) > 0 {
		childIDs := make([]int64, 0, len(shadows))
		for _, child := range shadows {
			if child != nil && child.ID > 0 {
				childIDs = append(childIDs, child.ID)
			}
		}
		// The relationship query returns lightweight rows. Load group bindings
		// before applying scoped permissions to the children.
		shadows, err = h.adminService.GetAccountsByIDs(ctx, childIDs)
		if err != nil {
			slog.Warn("account_siwc_shadow_scope_failed", "error", err)
			return nil
		}
	}
	ids := make(map[int64]int64, len(shadows))
	for _, child := range shadows {
		if child == nil || child.ID <= 0 || !child.IsSIWCShadow() || !canReadShadowAccount(ctx, "accounts.read", child) {
			continue
		}
		parentID := *child.ParentAccountID
		if _, ok := parents[parentID]; ok && parentID != child.ID && (ids[parentID] == 0 || child.ID < ids[parentID]) {
			ids[parentID] = child.ID
		}
	}
	return ids
}

func (h *AccountHandler) loadScopedOpenAIShadowSources(ctx context.Context, accounts []*service.Account, loadSIWCChildren bool) map[int64]*service.Account {
	ids := make([]int64, 0, len(accounts))
	for _, account := range accounts {
		if account == nil || account.ParentAccountID == nil {
			continue
		}
		if account.UpstreamProtocol == service.UpstreamProtocolSIWC || account.IsBasispointsExcelShadow() {
			ids = append(ids, *account.ParentAccountID)
		}
		if loadSIWCChildren && account.UpstreamProtocol == service.UpstreamProtocolSIWC {
			ids = append(ids, account.ID)
		}
	}
	ids = service.NormalizePositiveInt64IDs(ids)
	if len(ids) == 0 {
		return nil
	}
	rows, err := h.adminService.GetAccountsByIDs(ctx, ids)
	if err != nil {
		slog.Warn("account_scoped_openai_shadow_sources_failed", "error", err)
		return nil
	}
	sources := make(map[int64]*service.Account, len(rows))
	for _, row := range rows {
		if row != nil {
			sources[row.ID] = row
		}
	}
	return sources
}

func projectScopedOpenAIShadow(ctx context.Context, out gin.H, account *service.Account, shadowIDs map[int64]int64, sources map[int64]*service.Account) {
	if !account.IsShadow() && account.IsOpenAIOAuth() {
		out["siwc_authorization_manageable"] = false
	}
	if id, ok := shadowIDs[account.ID]; ok {
		out["siwc_shadow_id"] = id
	}
	siwc := account.UpstreamProtocol == service.UpstreamProtocolSIWC
	if !siwc && !account.IsBasispointsExcelShadow() {
		return
	}
	out["upstream_protocol"] = account.UpstreamProtocol
	out["quota_dimension"] = account.QuotaDimension
	if siwc {
		out["siwc_authorization_manageable"] = false
		out["siwc_usage_readable"] = false
		out["siwc_usage_refreshable"] = false
		out["siwc_usage_stats_readable"] = false
		out["siwc_usage_quota_readable"] = false
		out["siwc_quota_queryable"] = false
	}
	if account.ParentAccountID == nil {
		return
	}
	parent := sources[*account.ParentAccountID]
	if siwc {
		if current := sources[account.ID]; current != nil {
			if !current.IsSIWCShadow() || *current.ParentAccountID != *account.ParentAccountID || !canReadShadowAccount(ctx, "accounts.read", current) {
				return
			}
			account = current
		}
		if !account.IsSIWCShadow() {
			return
		}
		readable, refreshable := siwcUsageCapabilities(ctx, account, parent)
		out["siwc_usage_readable"] = readable
		out["siwc_usage_refreshable"] = refreshable
		out["siwc_usage_stats_readable"] = service.SIWCQuotaParentMatches(account, parent) && canReadShadowAccount(ctx, "accounts.stats.read", account) && canReadShadowAccount(ctx, "accounts.stats.read", parent)
		out["siwc_usage_quota_readable"] = readable && canReadShadowAccount(ctx, "openai.quota.read", account) && canReadShadowAccount(ctx, "openai.quota.read", parent)
		if source := projectSIWCUsageSource(ctx, account, parent, readable, refreshable); source != nil {
			out["siwc_usage_source"] = source
		}
		out["siwc_quota_queryable"] = refreshable && canReadShadowAccount(ctx, "openai.quota.read", account) && canReadShadowAccount(ctx, "openai.quota.read", parent)
	}
	if !canReadOpenAIShadowParent(ctx, parent) {
		return
	}
	out["parent_account_id"] = parent.ID
	if siwc {
		safeAccount := dto.AccountFromServiceShallow(account)
		if status, ok := safeAccount.Credentials["siwc_authorization_status"].(string); ok {
			credentials, ok := out["credentials"].(gin.H)
			if !ok {
				credentials = gin.H{}
				out["credentials"] = credentials
			}
			credentials["siwc_authorization_status"] = status
		}
		out["openai_siwc_eligibility"] = safeAccount.OpenAISiwcEligibility
	}
	if !canReadOpenAIShadowParentIdentity(ctx, account, parent) {
		return
	}
	projection := dto.Account{ID: account.ID, Platform: account.Platform, Type: account.Type, ParentAccountID: account.ParentAccountID, QuotaDimension: account.QuotaDimension, UpstreamProtocol: account.UpstreamProtocol}
	projectOpenAIShadowParentInfo(&projection, parent)
	if !siwc {
		out["parent_credential_status"] = &dto.ParentCredentialStatus{SourceAccountID: parent.ID, Resolved: true}
	}
	out["parent_email"] = projection.ParentEmail
	out["parent_plan_type"] = projection.ParentPlanType
	out["parent_privacy_mode"] = projection.ParentPrivacyMode
	out["parent_subscription_expires_at"] = projection.ParentSubscriptionExpiresAt
	if projection.ParentOpenAICompactSupported != nil {
		out["parent_openai_compact_supported"] = *projection.ParentOpenAICompactSupported
	}
	out["parent_openai_compact_checked_at"] = projection.ParentOpenAICompactCheckedAt
}

func siwcUsageCapabilities(ctx context.Context, account, parent *service.Account) (readable, refreshable bool) {
	readable = canReadShadowAccount(ctx, "accounts.usage.read", account) && canReadShadowAccount(ctx, "accounts.usage.read", parent) && service.SIWCQuotaParentMatches(account, parent)
	refreshable = readable && account.Status == service.StatusActive && service.SIWCQuotaParentUsable(account, parent)
	return readable, refreshable
}

func enrichSIWCShadowUsage(ctx context.Context, out *dto.Account, account *service.Account, parents map[int64]*service.Account) {
	if out == nil || account == nil || !account.IsSIWCShadow() {
		return
	}
	parent := parents[*account.ParentAccountID]
	readable, refreshable := siwcUsageCapabilities(ctx, account, parent)
	out.SIWCUsageReadable = &readable
	out.SIWCUsageRefreshable = &refreshable
	out.SIWCUsageSource = projectSIWCUsageSource(ctx, account, parent, readable, refreshable)
}

func siwcUsageSourceCapabilities(ctx context.Context, child, parent *service.Account, readable, refreshable bool) *dto.OpenAIUsageSource {
	if !readable || !canReadShadowAccount(ctx, "accounts.read", child) || !canReadOpenAIShadowParent(ctx, parent) {
		return nil
	}
	both := func(permission string) bool {
		return canReadShadowAccount(ctx, permission, child) && canReadShadowAccount(ctx, permission, parent)
	}
	quota := both("openai.quota.read")
	referral := both("openai.referrals.read")
	fullAccess := adminaccess.RestrictedFromContext(ctx) == nil
	return &dto.OpenAIUsageSource{
		ID: parent.ID, Name: parent.Name, Type: parent.Type, Status: parent.Status, UpdatedAt: parent.UpdatedAt,
		CanReadStats: both("accounts.stats.read"), CanQueryQuota: refreshable && quota,
		CanResetQuota:   refreshable && quota && canReadShadowAccount(ctx, "openai.quota.reset", parent),
		CanSetCredits:   refreshable && quota && fullAccess && parent.Type == service.AccountTypeOAuth,
		CanReadReferral: referral, CanQueryReferral: refreshable && referral,
		CanSendReferral: refreshable && referral && canReadShadowAccount(ctx, "openai.referrals.invite", parent),
	}
}

func projectSIWCUsageSource(ctx context.Context, child, parent *service.Account, readable, refreshable bool) *dto.OpenAIUsageSource {
	out := siwcUsageSourceCapabilities(ctx, child, parent, readable, refreshable)
	if out == nil {
		return nil
	}
	out.Extra = make(map[string]any)
	if canReadShadowAccount(ctx, "openai.quota.read", child) && canReadShadowAccount(ctx, "openai.quota.read", parent) {
		addOpenAIUsageSnapshot(out.Extra, parent.Extra, "codex_credits_snapshot", new(struct {
			Credits            *service.OpenAICredits `json:"credits"`
			FetchedAt          int64                  `json:"fetched_at"`
			ObservedAtUnixNano string                 `json:"observed_at_unix_nano,omitempty"`
		}))
		addOpenAIUsageSnapshot(out.Extra, parent.Extra, "codex_reset_credit_snapshot", new(service.OpenAIRateLimitResetCredits))
		addOpenAIUsageSnapshot(out.Extra, parent.Extra, "openai_allow_credits", new(bool))
		addOpenAIUsageSnapshot(out.Extra, parent.Extra, service.OpenAIAutoResetCreditEnabledExtraKey, new(bool))
		addOpenAIUsageSnapshot(out.Extra, parent.Extra, service.OpenAIAutoResetCreditStateExtraKey, new(struct {
			Status        string `json:"status"`
			TriggerWindow string `json:"trigger_window,omitempty"`
			CheckedAt     string `json:"checked_at,omitempty"`
			ErrorCode     string `json:"error_code,omitempty"`
		}))
	}
	if out.CanReadReferral {
		const key = "codex_referral_snapshot"
		if raw, err := json.Marshal(parent.Extra[key]); err == nil && string(raw) != "null" {
			var snapshot service.OpenAIReferralEligibility
			if json.Unmarshal(raw, &snapshot) == nil {
				snapshot.Grants = nil
				if adminaccess.RestrictedFromContext(ctx) != nil {
					snapshot.Title, snapshot.Description, snapshot.Rules = "", "", nil
				}
				out.Extra[key] = &snapshot
			}
		}
	}
	return out
}

// bindSIWCUsageSource adds a binding check to an otherwise normal parent operation.
func bindSIWCUsageSource(c *gin.Context, reader interface {
	GetAccountsByIDs(context.Context, []int64) ([]*service.Account, error)
}, parentID int64, allowed func(*dto.OpenAIUsageSource) bool) bool {
	raw, present := c.GetQuery("siwc_shadow_id")
	if !present {
		return true
	}
	childID, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || childID <= 0 || childID == parentID || reader == nil {
		response.NotFound(c, "SIWC usage source is unavailable")
		return false
	}
	ctx := c.Request.Context()
	rows, err := reader.GetAccountsByIDs(ctx, []int64{childID, parentID})
	if err != nil {
		response.NotFound(c, "SIWC usage source is unavailable")
		return false
	}
	var child, parent *service.Account
	for _, a := range rows {
		if a != nil && a.ID == childID {
			child = a
		} else if a != nil && a.ID == parentID {
			parent = a
		}
	}
	readable, refreshable := siwcUsageCapabilities(ctx, child, parent)
	if source := siwcUsageSourceCapabilities(ctx, child, parent, readable, refreshable); source == nil || !allowed(source) {
		response.NotFound(c, "SIWC usage source is unavailable")
		return false
	}
	c.Request = c.Request.WithContext(service.WithSIWCUsageSourceBinding(ctx, child))
	return true
}

func addOpenAIUsageSnapshot(out, extra map[string]any, key string, projection any) {
	if raw, err := json.Marshal(extra[key]); err == nil && string(raw) != "null" && json.Unmarshal(raw, projection) == nil {
		out[key] = projection
	}
}

func setSIWCShadowID(account *dto.Account, shadowIDs map[int64]int64) {
	if account != nil {
		if id, ok := shadowIDs[account.ID]; ok {
			account.SIWCShadowID = &id
		}
	}
}

func projectOpenAIShadowParentInfo(out *dto.Account, parent *service.Account) {
	if out.ParentAccountID == nil || out.Platform != service.PlatformOpenAI || out.Type != service.AccountTypeOAuth ||
		parent == nil || parent.ID <= 0 || parent.ID != *out.ParentAccountID || parent.ID == out.ID || parent.IsShadow() || parent.IsOpenAISiwc() || !parent.IsOpenAIOAuth() {
		return
	}
	out.ParentEmail = parent.GetCredential("email")
	if out.UpstreamProtocol == service.UpstreamProtocolSIWC && out.ParentEmail == "" {
		out.ParentEmail, _ = service.SIWCShadowParentEmail(parent)
	}
	out.ParentPlanType = parent.GetOpenAIPlanType()
	out.ParentSubscriptionExpiresAt = parent.GetCredential("subscription_expires_at")
	out.ParentPrivacyMode = parent.GetExtraString("privacy_mode")
	if out.UpstreamProtocol != service.UpstreamProtocolExcel && out.UpstreamProtocol != service.UpstreamProtocolSIWC {
		return
	}
	out.ParentOpenAICompactCheckedAt = parent.GetExtraString("openai_compact_checked_at")
	switch parent.GetOpenAICompactMode() {
	case service.OpenAICompactModeForceOn:
		supported := true
		out.ParentOpenAICompactSupported = &supported
	case service.OpenAICompactModeForceOff:
		supported := false
		out.ParentOpenAICompactSupported = &supported
	default:
		if supported, ok := parent.Extra["openai_compact_supported"].(bool); ok {
			out.ParentOpenAICompactSupported = &supported
		}
	}
}

// enrichShadowParentInfo 把母账号的展示信息回填到影子行的 parent_* 字段。
// 仅依赖传入的母账号 map；母账号不可解析时凭证状态保持未知。
func enrichShadowParentInfo(items []AccountWithConcurrency, parents map[int64]*service.Account) {
	for i := range items {
		a := items[i].Account
		if a == nil || a.ParentAccountID == nil {
			continue
		}
		if a.UpstreamProtocol == service.UpstreamProtocolSIWC {
			if a.QuotaDimension == service.QuotaDimensionGlobal {
				projectOpenAIShadowParentInfo(a, parents[*a.ParentAccountID])
			}
			continue
		}
		// Run after response credential restoration: never expose stale child tokens
		// as the shared credential state, including when resolution fails.
		a.CredentialsStatus = nil
		a.ParentCredentialStatus = &dto.ParentCredentialStatus{SourceAccountID: *a.ParentAccountID}
		p := parents[*a.ParentAccountID]
		if p == nil || p.ID <= 0 || p.ID != *a.ParentAccountID || p.ID == a.ID || p.IsShadow() || !p.IsOpenAIOAuth() {
			continue
		}
		if a.UpstreamProtocol != service.UpstreamProtocolExcel && p.Type != service.AccountTypeOAuth {
			continue
		}
		if a.Platform != service.PlatformOpenAI || a.Type != service.AccountTypeOAuth ||
			(a.UpstreamProtocol != "" && a.UpstreamProtocol != service.UpstreamProtocolDefault && a.UpstreamProtocol != service.UpstreamProtocolExcel) ||
			(a.UpstreamProtocol == service.UpstreamProtocolExcel && a.QuotaDimension != "" && a.QuotaDimension != service.QuotaDimensionGlobal) ||
			(a.UpstreamProtocol != service.UpstreamProtocolExcel && a.QuotaDimension != "" && a.QuotaDimension != service.QuotaDimensionSpark) {
			continue
		}
		_, a.CredentialsStatus = dto.RedactCredentials(p.Credentials)
		a.ParentCredentialStatus.Resolved = true
		a.ParentCredentialStatus.ExpiresAt = p.GetCredentialAsTime("expires_at")
		a.ParentCredentialStatus.NeedsReauth = parentCredentialNeedsReauth(p)
		if a.UpstreamProtocol == service.UpstreamProtocolExcel {
			usable := p.IsCredentialUsableForExcel()
			a.ParentCredentialStatus.Usable = &usable
		}
		projectOpenAIShadowParentInfo(a, p)
		a.ParentChatGPTAccountID = p.GetCredential("chatgpt_account_id")
	}
}

// Match explicit authentication failures only. Operational errors, rate limits,
// manual disabling and scheduling state do not imply invalid credentials.
func parentCredentialNeedsReauth(parent *service.Account) bool {
	if parent.Status != service.StatusError {
		return false
	}
	message := strings.ToLower(parent.ErrorMessage)
	for _, marker := range []string{"invalid_grant", "refresh_token_reused", "openai_oauth_reauth_required", "no refresh token available", "token_expired", "token_invalidated", "invalid access token", "invalid authentication", "unauthenticated", "unauthorized", "http 401", "status 401", "status=401", "(401)", "oauth 401:"} {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}
