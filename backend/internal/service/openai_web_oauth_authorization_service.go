package service

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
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

	updated := cloneOpenAIWebOAuthAuthorizationAccount(account)
	updated.Type = AccountTypeWeb
	updated.Credentials = MergeOpenAIWebOAuthTokenCredentials(updated, tokenInfo)
	mergeAccountExtra(updated, buildOpenAIWebOAuthAuthorizationExtra(s.currentTime()))
	updated.Status = StatusActive
	updated.Schedulable = true
	updated.ErrorMessage = ""
	updated.RateLimitedAt = nil
	updated.RateLimitResetAt = nil
	updated.OverloadUntil = nil
	updated.TempUnschedulableUntil = nil
	updated.TempUnschedulableReason = ""
	return s.persistAccount(ctx, account, updated)
}

// persistAccount shares cache invalidation ordering with email OTP reauthorization.
func (s *OpenAIWebOAuthAuthorizationService) persistAccount(ctx context.Context, account, updated *Account) (*Account, error) {
	if s.tokenCache != nil {
		if err := s.tokenCache.DeleteAccessToken(ctx, OpenAITokenCacheKey(account)); err != nil {
			return nil, fmt.Errorf("delete stale openai web token cache before update: %w", err)
		}
	}
	if err := finalizeOpenAILoginAccount(ctx, s.accountRepo, updated, account.GetCredential("email")); err != nil {
		return nil, fmt.Errorf("update openai web oauth authorization account: %w", err)
	}
	if s.tokenCache != nil {
		if err := s.tokenCache.DeleteAccessToken(ctx, OpenAITokenCacheKey(updated)); err != nil {
			slog.Warn("openai_web_oauth_token_cache_delete_after_update_failed", "account_id", updated.ID, "error", err)
		}
	}
	return updated, nil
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
