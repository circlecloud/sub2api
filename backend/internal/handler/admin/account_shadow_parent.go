package admin

import (
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// enrichShadowParentInfo 把母账号的展示信息回填到影子行的 parent_* 字段。
// 仅依赖传入的母账号 map；母账号不可解析时凭证状态保持未知。
func enrichShadowParentInfo(items []AccountWithConcurrency, parents map[int64]*service.Account) {
	for i := range items {
		a := items[i].Account
		if a == nil || a.ParentAccountID == nil {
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
		a.ParentEmail = p.GetCredential("email")
		a.ParentPlanType = p.GetOpenAIPlanType()
		a.ParentSubscriptionExpiresAt = p.GetCredential("subscription_expires_at")
		a.ParentChatGPTAccountID = p.GetCredential("chatgpt_account_id")
		a.ParentPrivacyMode = p.GetExtraString("privacy_mode")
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
