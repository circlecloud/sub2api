package service

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
)

// OpenAILoginIdentityRepository finds a single ordinary Web/OAuth account of the
// requested type using both upstream IDs. Multiple matches are an identity conflict.
type OpenAILoginIdentityRepository interface {
	FindOpenAILoginIdentity(ctx context.Context, accountType, chatGPTAccountID, chatGPTUserID string) (*Account, error)
}

const OpenAILoginIdentityConflictReason = "OPENAI_LOGIN_IDENTITY_CONFLICT"

func findOpenAILoginIdentity(ctx context.Context, repo AccountRepository, account *Account) (*Account, error) {
	accountID := strings.TrimSpace(account.GetCredential("chatgpt_account_id"))
	userID := strings.TrimSpace(account.GetCredential("chatgpt_user_id"))
	if accountID == "" || userID == "" {
		return nil, nil
	}
	finder, ok := repo.(OpenAILoginIdentityRepository)
	if !ok {
		return nil, fmt.Errorf("account repository does not support openai login identity lookup")
	}
	return finder.FindOpenAILoginIdentity(ctx, account.Type, accountID, userID)
}

// Keep the reauthorization cache ordering: invalidate before persistence and
// again after a successful write, without compensating by deleting the account.
func persistOpenAILoginRetryAccount(ctx context.Context, repo AccountRepository, tokenCache OpenAITokenCache, account *Account) (*Account, error) {
	if account.Status == StatusError {
		account.Status = StatusActive
		account.Schedulable = true
	}
	account.ErrorMessage = ""
	account.RateLimitedAt = nil
	account.RateLimitResetAt = nil
	account.OverloadUntil = nil
	// Update preserves persisted temporary scheduling blocks.
	if tokenCache != nil {
		emitOpenAICodexOAuthPhase(ctx, "delete_cache", "Clearing stale token cache")
		if err := tokenCache.DeleteAccessToken(ctx, OpenAITokenCacheKey(account)); err != nil {
			return nil, fmt.Errorf("delete stale openai token cache before login update: %w", err)
		}
	}
	emitOpenAICodexOAuthPhase(ctx, "persist_account", "Saving account")
	if err := repo.Update(ctx, account); err != nil {
		return nil, fmt.Errorf("update openai login account: %w", err)
	}
	if tokenCache != nil {
		emitOpenAICodexOAuthPhase(ctx, "sync_cache", "Synchronizing token cache")
		if err := tokenCache.DeleteAccessToken(ctx, OpenAITokenCacheKey(account)); err != nil {
			slog.Warn("openai_login_token_cache_delete_after_update_failed", "account_id", account.ID, "error", err)
		}
	}
	return account, nil
}

// Only an explicitly supplied tier setting replaces an existing account's limit.
func applyOpenAILoginImageSizeTiers(account *Account, extra map[string]any) {
	if tiers, ok := extra[AccountExtraOpenAIImageSizeTiers]; ok {
		mergeAccountExtra(account, map[string]any{AccountExtraOpenAIImageSizeTiers: tiers})
	}
}

func mergeOpenAILoginRetryAccount(existing, fresh *Account) *Account {
	updated := cloneOpenAIWebOAuthAuthorizationAccount(existing)
	credential := openAILoginSessionCredentialFromCredentials(fresh.Credentials)
	if credential == nil {
		credential = &OpenAILoginSessionCredential{}
	}
	identityChanged := openAILoginAuthorizedEmail(existing) != normalizeOpenAILoginEmail(stringCredential(fresh.Credentials, "authorized_email")) ||
		openAILoginMetadataIdentityChanged(existing.Credentials, stringCredential(fresh.Credentials, "email"), credential.ChatGPTAccountID, credential.ChatGPTUserID)
	directOAuth := requiresOpenAIWebOAuthGrant(credential.ClientID)
	if identityChanged {
		delete(updated.Credentials, "password")
		delete(updated.Credentials, "totp_secret")
	}
	if !identityChanged {
		preserveOpenAILoginSubscription(credential, existing.Credentials)
		if credential.RefreshToken == "" && strings.TrimSpace(credential.ClientID) == OpenAIWebClientIDFromAccount(existing) {
			credential.RefreshToken = OpenAIWebRefreshTokenFromAccount(existing)
		}
	}
	if identityChanged || directOAuth {
		for _, key := range []string{"refresh_token", "id_token", "expires_at", "chatgpt_account_id", "chatgpt_user_id", "organization_id", "chatgpt_plan_type", "subscription_expires_at", "session", "cookie_header", "cookies", "session_token", "has_refresh_token"} {
			delete(updated.Credentials, key)
		}
	}
	if identityChanged || strings.TrimSpace(credential.ClientID) != OpenAIWebClientIDFromAccount(existing) {
		delete(updated.Credentials, "refresh_token")
		delete(updated.Credentials, "id_token")
	}
	if credential.PlanType != "" && credential.PlanType != stringCredential(updated.Credentials, "chatgpt_plan_type") && credential.SubscriptionExpiresAt == "" {
		delete(updated.Credentials, "subscription_expires_at")
	}
	freshCredentials := cloneOpenAIWebCredentials(fresh.Credentials)
	freshCredentials["session"] = openAILoginSessionCredentialToMap(credential)
	if credential.RefreshToken != "" {
		freshCredentials["refresh_token"] = credential.RefreshToken
	}
	if credential.PlanType != "" {
		freshCredentials["chatgpt_plan_type"] = credential.PlanType
	}
	if credential.SubscriptionExpiresAt != "" {
		freshCredentials["subscription_expires_at"] = credential.SubscriptionExpiresAt
	}
	updated.Credentials = MergeCredentials(updated.Credentials, freshCredentials)
	DiscardInvalidOpenAIWebRefreshToken(existing, updated)
	updated.Credentials["_token_version"] = nextManualTokenVersion(existing.Credentials)
	trustedEmail := openAITrustedAuthorizedEmail(fresh)
	recordOpenAIAuthorizedIdentity(updated.Credentials, trustedEmail, recordedOpenAIRefreshToken(fresh, OpenAIWebRefreshTokenFromAccount(updated)))
	if planType, ok := existing.Credentials["plan_type"]; ok {
		updated.Credentials["plan_type"] = planType
	}
	if updatedAt, ok := fresh.Extra["openai_login_updated_at"]; ok {
		mergeAccountExtra(updated, map[string]any{"openai_login_updated_at": updatedAt})
	}
	applyOpenAILoginImageSizeTiers(updated, fresh.Extra)
	return updated
}

func mergeOpenAIOAuthLoginRetryAccount(existing, fresh *Account) *Account {
	updated := cloneOpenAIWebOAuthAuthorizationAccount(existing)
	if normalizeOpenAILoginEmail(existing.GetCredential("email")) != normalizeOpenAILoginEmail(fresh.GetCredential("email")) {
		delete(updated.Credentials, "password")
		delete(updated.Credentials, "totp_secret")
	}
	updated.Credentials = mergeOpenAIOAuthReauthorizationCredentials(updated.Credentials, fresh.Credentials)
	trustedEmail := openAITrustedAuthorizedEmail(fresh)
	recordOpenAIAuthorizedIdentity(updated.Credentials, trustedEmail, recordedOpenAIRefreshToken(fresh, fresh.GetCredential("refresh_token")))
	if planType, ok := existing.Credentials["plan_type"]; ok {
		updated.Credentials["plan_type"] = planType
	}
	applyOpenAILoginImageSizeTiers(updated, fresh.Extra)
	for _, key := range []string{"openai_oauth_mail_provider_id", "openai_oauth_mailbox_id"} {
		if value, ok := fresh.Extra[key]; ok {
			mergeAccountExtra(updated, map[string]any{key: value})
		}
	}
	return updated
}
