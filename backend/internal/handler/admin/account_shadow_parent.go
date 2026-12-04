package admin

import (
	"context"
	"log/slog"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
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
