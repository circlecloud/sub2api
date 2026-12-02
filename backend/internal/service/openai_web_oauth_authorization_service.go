package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const openAIWebOAuthAuthorizationUpdatedAtExtraKey = "openai_web_oauth_authorized_at"

type openAIWebOAuthCodeExchanger interface {
	ExchangeCode(ctx context.Context, input *OpenAIExchangeCodeInput) (*OpenAITokenInfo, error)
}

// OpenAIWebOAuthAuthorizationService applies an OAuth authorization-code exchange
// to an existing OpenAI Web account without converting it to a normal OAuth account.
type OpenAIWebOAuthAuthorizationService struct {
	accountRepo AccountRepository
	oauth       openAIWebOAuthCodeExchanger
	tokenCache  OpenAITokenCache
	now         func() time.Time
}

func NewOpenAIWebOAuthAuthorizationService(accountRepo AccountRepository, oauth openAIWebOAuthCodeExchanger, tokenCache OpenAITokenCache) *OpenAIWebOAuthAuthorizationService {
	return &OpenAIWebOAuthAuthorizationService{
		accountRepo: accountRepo,
		oauth:       oauth,
		tokenCache:  tokenCache,
		now:         time.Now,
	}
}

type OpenAIWebOAuthExchangeCodeInput struct {
	SessionID   string
	Code        string
	State       string
	RedirectURI string
	ProxyID     *int64
	ClientID    string
}

func (s *OpenAIWebOAuthAuthorizationService) ExchangeCode(ctx context.Context, accountID int64, input OpenAIWebOAuthExchangeCodeInput) (*Account, error) {
	if s == nil || s.accountRepo == nil || s.oauth == nil {
		return nil, infraerrors.New(http.StatusInternalServerError, "OPENAI_WEB_OAUTH_SERVICE_NOT_CONFIGURED", "openai web oauth authorization service is not configured")
	}
	if accountID <= 0 {
		return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_WEB_OAUTH_INVALID_ACCOUNT", "account is not an OpenAI Web account")
	}
	account, err := s.accountRepo.GetByID(ctx, accountID)
	if err != nil {
		return nil, infraerrors.New(http.StatusBadGateway, "OPENAI_WEB_OAUTH_LOAD_ACCOUNT_FAILED", "failed to load openai web account").WithCause(err)
	}
	if account == nil || !IsOpenAIWebAccount(account) {
		return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_WEB_OAUTH_INVALID_ACCOUNT", "account is not an OpenAI Web account")
	}

	tokenInfo, err := s.oauth.ExchangeCode(ctx, &OpenAIExchangeCodeInput{
		SessionID:   input.SessionID,
		Code:        input.Code,
		State:       input.State,
		RedirectURI: input.RedirectURI,
		ProxyID:     input.ProxyID,
		ClientID:    input.ClientID,
	})
	if err != nil {
		return nil, err
	}
	return s.applyTokenInfo(ctx, account, tokenInfo)
}

func (s *OpenAIWebOAuthAuthorizationService) applyTokenInfo(ctx context.Context, account *Account, tokenInfo *OpenAITokenInfo) (*Account, error) {
	if s == nil || s.accountRepo == nil {
		return nil, infraerrors.New(http.StatusInternalServerError, "OPENAI_WEB_OAUTH_SERVICE_NOT_CONFIGURED", "openai web oauth authorization service is not configured")
	}
	if account == nil || !IsOpenAIWebAccount(account) {
		return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_WEB_OAUTH_INVALID_ACCOUNT", "account is not an OpenAI Web account")
	}

	if tokenInfo == nil || strings.TrimSpace(tokenInfo.AccessToken) == "" {
		return nil, infraerrors.New(http.StatusBadGateway, OpenAILoginToOAuthTokenExchangeFailedReason, "openai oauth exchange returned no access token")
	}

	updated := cloneOpenAIWebOAuthAuthorizationAccount(account)
	updated.Credentials = MergeOpenAIWebOAuthTokenCredentials(updated, tokenInfo)
	recordOpenAIAuthorizedIdentity(updated.Credentials, tokenInfo.verifiedEmail, tokenInfo.RefreshToken)
	return s.persistAccount(ctx, account, updated, buildOpenAIWebOAuthAuthorizationExtra(s.currentTime()))
}

type openAIWebAuthorizationRepository interface {
	FinalizeOpenAIWebAuthorization(ctx context.Context, previous, authorized *Account, extra map[string]any) error
}

// persistAccount shares cache invalidation ordering with email OTP reauthorization.
func (s *OpenAIWebOAuthAuthorizationService) persistAccount(ctx context.Context, account, updated *Account, extra map[string]any) (*Account, error) {
	DiscardInvalidOpenAIWebRefreshToken(account, updated)
	updated.Credentials["_token_version"] = nextManualTokenVersion(account.Credentials)
	if s.tokenCache != nil {
		if err := s.tokenCache.DeleteAccessToken(ctx, OpenAITokenCacheKey(account)); err != nil {
			return nil, fmt.Errorf("delete stale openai web token cache before update: %w", err)
		}
	}
	var err error
	if writer, ok := s.accountRepo.(openAIWebAuthorizationRepository); ok {
		err = writer.FinalizeOpenAIWebAuthorization(ctx, account, updated, extra)
	} else {
		ApplyOpenAIOAuthAuthorizationRecovery(account, updated)
		mergeAccountExtra(updated, extra)
		err = finalizeOpenAILoginAccount(ctx, s.accountRepo, updated, account.GetCredential("email"))
	}
	if err != nil {
		return nil, fmt.Errorf("update openai web oauth authorization account: %w", err)
	}
	if s.tokenCache != nil {
		if err := s.tokenCache.DeleteAccessToken(ctx, OpenAITokenCacheKey(updated)); err != nil {
			slog.Warn("openai_web_oauth_token_cache_delete_after_update_failed", "account_id", updated.ID, "error", err)
		}
	}
	return updated, nil
}

// DiscardInvalidOpenAIWebRefreshToken removes a retained copy of a credential
// that was already known to be unusable when the new authorization completed.
func DiscardInvalidOpenAIWebRefreshToken(previous, authorized *Account) {
	if !IsOpenAIWebAccount(previous) || !IsOpenAIWebAccount(authorized) {
		return
	}
	oldRefresh := OpenAIWebRefreshTokenFromAccount(previous)
	if oldRefresh != "" && oldRefresh == OpenAIWebRefreshTokenFromAccount(authorized) &&
		OpenAIWebRefreshTokenKnownInvalid(previous) {
		verifiedEmail := openAITrustedAuthorizedEmail(authorized)
		clearOpenAIWebRefreshCredentials(authorized.Credentials)
		recordOpenAIAuthorizedIdentity(authorized.Credentials, verifiedEmail, "")
	}
}

func OpenAIWebRefreshTokenKnownInvalid(account *Account) bool {
	if !IsOpenAIWebAccount(account) {
		return false
	}
	return ((account.Status == StatusError || account.Status == StatusDisabled) && isOpenAIWebRefreshTokenInvalidation(account.ErrorMessage)) ||
		(account.TempUnschedulableUntil != nil && isOpenAIWebRefreshTokenInvalidation(account.TempUnschedulableReason))
}

func isOpenAIWebRefreshTokenInvalidation(message string) bool {
	message = strings.ToLower(strings.TrimSpace(message))
	if strings.HasPrefix(message, "token revoked (401):") || strings.Contains(message, "openai refresh token is no longer usable") {
		return true
	}
	for _, code := range []string{"refresh_token_reused", "refresh_token_invalidated", "refresh_token_revoked", "invalid_refresh_token"} {
		if strings.Contains(message, code) {
			return true
		}
	}
	if strings.HasPrefix(message, "token refresh failed (non-retryable):") {
		return strings.Contains(message, "invalid_grant") || strings.Contains(message, "token_expired") || strings.Contains(message, "app_session_terminated")
	}
	return false
}

// ApplyOpenAIOAuthAuthorizationRecovery clears credential faults observed before
// authorization that are still present in the locked row for the same credentials.
func ApplyOpenAIOAuthAuthorizationRecovery(previous, current *Account) {
	if current.Status != StatusActive && current.Status != StatusError {
		return
	}
	web := IsOpenAIWebAccount(previous)
	if current.Status == StatusError && previous.Status == StatusError && current.ErrorMessage == previous.ErrorMessage &&
		(isOpenAIOAuthAuthorizationError(current.ErrorMessage) ||
			(web && (isLegacyOpenAIWebAuthorizationError(previous) || isOpenAIWebRefreshTokenInvalidation(current.ErrorMessage))) ||
			(!web && isOpenAIOAuthRecoveryFailure(current.ErrorMessage))) {
		current.Status = StatusActive
		current.ErrorMessage = ""
		if current.Schedulable == previous.Schedulable {
			current.Schedulable = true
		}
	}
	if current.TempUnschedulableUntil != nil && previous.TempUnschedulableUntil != nil &&
		current.TempUnschedulableUntil.Equal(*previous.TempUnschedulableUntil) &&
		current.TempUnschedulableReason == previous.TempUnschedulableReason &&
		(isOpenAIOAuthAuthorizationError(current.TempUnschedulableReason) ||
			(web && isOpenAIWebRefreshTokenInvalidation(current.TempUnschedulableReason)) ||
			(!web && isOpenAIOAuthRecoveryQueueCooldown(current.TempUnschedulableReason))) {
		current.TempUnschedulableUntil = nil
		current.TempUnschedulableReason = ""
	}
}

// Older Web reauthorizations could write fresh tokens and an empty error while
// leaving the row in error. Match the persisted login metadata to that row write.
func isLegacyOpenAIWebAuthorizationError(account *Account) bool {
	if account.ErrorMessage != "" || account.GetCredential("authorized_email") == "" {
		return false
	}
	markedAt, _ := account.Extra["openai_login_updated_at"].(string)
	return markedAt != "" && markedAt == account.GetCredential(openAILoginCredentialUpdatedAtKey) &&
		markedAt == account.UpdatedAt.UTC().Format(time.RFC3339)
}

func isOpenAIOAuthAuthorizationError(message string) bool {
	for _, prefix := range []string{
		"Authentication failed (401):", "Token revoked (401):", "Unauthorized (401):",
		"OAuth 401:", "OAuth 401 (no refresh_token):",
	} {
		if strings.HasPrefix(message, prefix) {
			return true
		}
	}
	if detail, found := strings.CutPrefix(message, "Token refresh failed (non-retryable): "); found {
		return isOpenAIRefreshTokenUnusableForRecovery(errors.New(detail))
	}
	return false
}

func (s *OpenAIWebOAuthAuthorizationService) currentTime() time.Time {
	if s != nil && s.now != nil {
		return s.now()
	}
	return time.Now()
}

func buildOpenAIWebOAuthAuthorizationExtra(now time.Time) map[string]any {
	if now.IsZero() {
		now = time.Now()
	}
	return map[string]any{
		openAIOAuthWebBackendEnabledExtraKey:         true,
		openAILoginExtraBackendEnabledKey:            true,
		"openai_images_oauth_route":                  string(OpenAIImagesOAuthRouteBackend),
		openAIWebOAuthAuthorizationUpdatedAtExtraKey: now.UTC().Format(time.RFC3339),
	}
}

func cloneOpenAIWebOAuthAuthorizationAccount(in *Account) *Account {
	if in == nil {
		return nil
	}
	out := *in
	out.Credentials = cloneOpenAIWebCredentials(in.Credentials)
	if in.Extra != nil {
		out.Extra = make(map[string]any, len(in.Extra))
		for k, v := range in.Extra {
			out.Extra[k] = v
		}
	}
	out.GroupIDs = append([]int64(nil), in.GroupIDs...)
	if in.ProxyID != nil {
		id := *in.ProxyID
		out.ProxyID = &id
	}
	return &out
}
