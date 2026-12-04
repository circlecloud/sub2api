package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
)

const OpenAISiwcEligibilityCredentialKey = "_siwc_eligibility"
const openAISiwcEligibilityVersion = 1

// OpenAISiwcEligibilityProjection contains no tokens, registration or identity.
// It is only an admission hint; authentication always rereads the full account.
type OpenAISiwcEligibilityProjection struct {
	Version         int    `json:"version"`
	Eligible        bool   `json:"eligible"`
	Reason          string `json:"reason,omitempty"`
	CredentialEpoch string `json:"credential_epoch"`
}

// ValidateOpenAISiwcInferenceAccount validates authorization independently of
// the administrator's scheduling switch and transient account health.
func ValidateOpenAISiwcInferenceAccount(account *Account) error {
	if !account.IsSIWCShadow() {
		return siwcBadRequest("ACCOUNT_MISMATCH", "a SIWC shadow account is required")
	}
	switch account.GetCredential("siwc_authorization_status") {
	case "authorized":
	case "scope_insufficient":
		return siwcBadRequest("SCOPE_INSUFFICIENT", "SIWC authorization does not include the required scopes")
	case "revoked":
		return siwcBadRequest("REVOKED", "SIWC authorization has been revoked")
	case "reauthorization_required":
		return siwcBadRequest("REAUTHORIZATION_REQUIRED", "complete SIWC authorization again")
	case "", "pending":
		return siwcBadRequest("AUTHORIZATION_REQUIRED", "complete SIWC authorization before using this account")
	default:
		return siwcBadRequest("AUTHORIZATION_UNKNOWN", "SIWC authorization status is unknown")
	}
	if !openai.ValidSIWCIssuedClientID(account.GetCredential("client_id")) || strings.TrimSpace(account.GetCredential("ext_agent_host_id")) == "" {
		return siwcBadRequest("REGISTRATION_INVALID", "a valid issued SIWC registration is required")
	}
	if account.GetCredential("verified_issuer") != openai.SIWCIssuer || strings.TrimSpace(account.GetCredential("verified_subject")) == "" {
		return siwcBadRequest("IDENTITY_UNVERIFIED", "a verified SIWC identity is required")
	}
	// scope is the actual token response scope, not requested scopes or a UI flag.
	if !openai.SIWCHasRequiredScopes(openai.SIWCGrantedScopes(account.GetCredential("scope"))) {
		return siwcBadRequest("SCOPE_INSUFFICIENT", "SIWC authorization does not include the required scopes")
	}
	if strings.TrimSpace(account.GetCredential("refresh_token")) == "" {
		return siwcBadRequest("REFRESH_TOKEN_REQUIRED", "a refreshable SIWC credential is required")
	}
	if tokenType := account.GetCredential("token_type"); tokenType != "" && !strings.EqualFold(tokenType, "Bearer") {
		return siwcBadRequest("TOKEN_TYPE_INVALID", "SIWC requires a Bearer credential")
	}
	if strings.TrimSpace(account.GetCredential(SIWCShadowParentIdentityCredentialKey)) == "" {
		return siwcBadRequest("PARENT_IDENTITY_MISMATCH", "SIWC parent account identity must be authorized")
	}
	return nil
}

// OpenAISiwcCredentialEpoch is an opaque fingerprint of authentication state.
// Configuration and scheduling edits do not rotate it. It must never be used as
// proof of authorization without checking the authoritative account.
func OpenAISiwcCredentialEpoch(account *Account) string {
	if !account.IsSIWCShadow() {
		return ""
	}
	if projection, ok := openAISiwcEligibilityProjection(account); ok {
		return projection.CredentialEpoch
	}
	credentials := make(map[string]any)
	for key, value := range account.Credentials {
		if key != OpenAISiwcEligibilityCredentialKey && !IsOpenAISiwcConfigurationCredential(key) {
			credentials[key] = value
		}
	}
	body, err := json.Marshal(struct {
		ID          int64
		ParentID    int64
		Credentials map[string]any
		ProxyID     *int64
	}{account.ID, *account.ParentAccountID, credentials, account.ProxyID})
	if err != nil {
		return ""
	}
	digest := sha256.Sum256(body)
	return hex.EncodeToString(digest[:])
}

func openAISiwcEligibilityProjection(account *Account) (OpenAISiwcEligibilityProjection, bool) {
	var projection OpenAISiwcEligibilityProjection
	// Authoritative rows are evaluated from their protected credentials, even
	// if an old projection happens to be present in their JSON.
	if !account.IsSIWCShadow() || account.GetCredential("client_id") != "" || account.GetCredential("refresh_token") != "" {
		return projection, false
	}
	raw, ok := account.Credentials[OpenAISiwcEligibilityCredentialKey]
	if !ok {
		return projection, false
	}
	body, err := json.Marshal(raw)
	if err != nil || json.Unmarshal(body, &projection) != nil || projection.Version != openAISiwcEligibilityVersion || projection.CredentialEpoch == "" {
		return OpenAISiwcEligibilityProjection{}, false
	}
	return projection, true
}

// ProjectOpenAISiwcEligibility builds the non-sensitive scheduler projection.
func ProjectOpenAISiwcEligibility(account *Account) OpenAISiwcEligibilityProjection {
	if existing, ok := openAISiwcEligibilityProjection(account); ok {
		return existing
	}
	return ProjectOpenAISiwcAuthoritativeEligibility(account)
}

// ProjectOpenAISiwcAuthoritativeEligibility derives a DTO-safe decision from
// protected source credentials, never from a scheduler eligibility hint.
func ProjectOpenAISiwcAuthoritativeEligibility(account *Account) OpenAISiwcEligibilityProjection {
	projection := OpenAISiwcEligibilityProjection{Version: openAISiwcEligibilityVersion, CredentialEpoch: OpenAISiwcCredentialEpoch(account)}
	err := ValidateOpenAISiwcInferenceAccount(account)
	projection.Eligible = err == nil
	if err != nil {
		projection.Reason = infraerrors.Reason(err)
	}
	return projection
}

func openAISiwcSchedulingEligible(account *Account) bool {
	if projection, ok := openAISiwcEligibilityProjection(account); ok {
		return projection.Eligible
	}
	return ValidateOpenAISiwcInferenceAccount(account) == nil
}

// OpenAISiwcAuthSnapshot is request-local. Never serialize or log its bearer.
type OpenAISiwcAuthSnapshot struct {
	Account         *Account `json:"-"`
	AccessToken     string   `json:"-"`
	CredentialEpoch string   `json:"-"`
}

type siwcExpectedCredentialEpochContextKey struct{}

func validateSIWCExpectedCredentialEpoch(ctx context.Context, account *Account) error {
	if expected, ok := ctx.Value(siwcExpectedCredentialEpochContextKey{}).(string); ok && (expected == "" || OpenAISiwcCredentialEpoch(account) != expected) {
		return infraerrors.New(http.StatusConflict, "OPENAI_SIWC_CREDENTIAL_CHANGED", "SIWC credentials changed before the controlled refresh")
	}
	return nil
}

// GetSIWCAuthSnapshotForExpected permits only this accepted credential epoch to
// undergo a controlled refresh. Another refresh or reauthorization is rejected.
func (p *OpenAITokenProvider) GetSIWCAuthSnapshotForExpected(ctx context.Context, accepted *Account) (*OpenAISiwcAuthSnapshot, error) {
	if !accepted.IsSIWCShadow() {
		return nil, siwcBadRequest("ACCOUNT_MISMATCH", "an accepted SIWC account is required")
	}
	return p.GetSIWCAuthSnapshot(context.WithValue(ctx, siwcExpectedCredentialEpochContextKey{}, OpenAISiwcCredentialEpoch(accepted)), accepted)
}

// GetSIWCAuthSnapshot performs authoritative credential admission and uses the
// same owned-lock/CAS refresh as manual and scheduled refreshes.
func (p *OpenAITokenProvider) GetSIWCAuthSnapshot(ctx context.Context, account *Account) (*OpenAISiwcAuthSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p == nil || p.accountRepo == nil || !account.IsSIWCShadow() {
		return nil, siwcBadRequest("ACCOUNT_MISMATCH", "SIWC token provider requires an account repository and SIWC account")
	}
	fresh, err := p.accountRepo.GetByID(ctx, account.ID)
	if err != nil {
		return nil, err
	}
	if fresh == nil || fresh.ID != account.ID {
		return nil, siwcBadRequest("ACCOUNT_MISMATCH", "SIWC credential owner changed")
	}
	if err := ValidateOpenAISiwcInferenceAccount(fresh); err != nil {
		return nil, err
	}
	if err := validateSIWCExpectedCredentialEpoch(ctx, fresh); err != nil {
		return nil, err
	}
	expiresAt := fresh.GetCredentialAsTime("expires_at")
	if strings.TrimSpace(fresh.GetCredential("access_token")) == "" || expiresAt == nil || !time.Now().Add(openAITokenRefreshSkew).Before(*expiresAt) {
		api, executor := p.refreshAPI, p.executor
		if p.openAIOAuthService != nil {
			if api == nil {
				api = p.openAIOAuthService.siwcRefreshAPI
			}
			if executor == nil {
				executor = NewOpenAITokenRefresher(p.openAIOAuthService, p.accountRepo)
			}
		}
		if api == nil || executor == nil {
			return nil, infraerrors.New(http.StatusServiceUnavailable, "OPENAI_SIWC_REFRESH_NOT_CONFIGURED", "SIWC refresh coordination is unavailable")
		}
		result, refreshErr := api.RefreshIfNeeded(ctx, fresh, executor, openAITokenRefreshSkew)
		if refreshErr != nil {
			return nil, refreshErr
		}
		if result == nil || result.Account == nil || result.LockHeld {
			return nil, infraerrors.New(http.StatusServiceUnavailable, "OPENAI_SIWC_REFRESH_BUSY", "SIWC credential refresh is busy")
		}
		fresh = result.Account
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := ValidateOpenAISiwcInferenceAccount(fresh); err != nil {
		return nil, err
	}
	expiresAt = fresh.GetCredentialAsTime("expires_at")
	token := strings.TrimSpace(fresh.GetCredential("access_token"))
	if token == "" || expiresAt == nil || !time.Now().Before(*expiresAt) {
		return nil, siwcBadRequest("TOKEN_EXPIRED", "SIWC access token is missing or expired")
	}
	snapshot := &OpenAISiwcAuthSnapshot{Account: fresh, AccessToken: token, CredentialEpoch: OpenAISiwcCredentialEpoch(fresh)}
	// A rotation/revocation may have raced the refresh or the authoritative read.
	if _, err := p.RevalidateSIWCAuthSnapshot(ctx, snapshot, false); err != nil {
		return nil, err
	}
	if p.tokenCache != nil {
		cacheKey := OpenAITokenCacheKey(fresh)
		// A cache value is only reusable when it equals the authoritative AT
		// for this registration/credential epoch. Never accept an omitted AT.
		cached, cacheErr := p.tokenCache.GetAccessToken(ctx, cacheKey)
		if cacheErr == nil && strings.TrimSpace(cached) != "" && strings.TrimSpace(cached) != token {
			_ = p.tokenCache.DeleteAccessToken(ctx, cacheKey)
		}
		if ttl := time.Until(*expiresAt) - openAITokenCacheSkew; ttl > 0 {
			_ = p.tokenCache.SetAccessToken(ctx, cacheKey, token, ttl)
		}
	}
	return snapshot, nil
}

// RevalidateSIWCAuthSnapshot must run immediately before outbound I/O and on
// every WS turn. An epoch change requires acquiring a new authentication ticket.
func (p *OpenAITokenProvider) RevalidateSIWCAuthSnapshot(ctx context.Context, snapshot *OpenAISiwcAuthSnapshot, requireSchedulable bool) (*Account, error) {
	fresh, _, err := p.revalidateSIWCAuthSnapshot(ctx, snapshot, requireSchedulable)
	return fresh, err
}

func (p *OpenAITokenProvider) revalidateSIWCAuthSnapshot(ctx context.Context, snapshot *OpenAISiwcAuthSnapshot, requireSchedulable bool) (*Account, *Account, error) {
	fresh, err := p.revalidateSIWCChildAuthSnapshot(ctx, snapshot, requireSchedulable)
	if err != nil {
		return nil, nil, err
	}
	// The parent's identity backs the shared ledger. Its operational state is
	// independent from the child's grant and scheduling switch.
	parent, err := p.accountRepo.GetByID(ctx, *fresh.ParentAccountID)
	if err != nil && !errors.Is(err, ErrAccountNotFound) {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return nil, nil, infraerrors.ServiceUnavailable("OPENAI_SIWC_PARENT_IDENTITY_UNAVAILABLE", "SIWC parent account identity could not be verified").WithCause(err)
	}
	if parent == nil || parent.ID != *fresh.ParentAccountID {
		return nil, nil, siwcBadRequest("PARENT_IDENTITY_MISMATCH", "SIWC parent account identity is unavailable")
	}
	identity, err := SIWCShadowParentIdentity(parent)
	if err != nil || identity != fresh.GetCredential(SIWCShadowParentIdentityCredentialKey) {
		return nil, nil, siwcBadRequest("PARENT_IDENTITY_MISMATCH", "SIWC parent account identity changed; complete SIWC authorization again")
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	return fresh, parent, nil
}

func (p *OpenAITokenProvider) revalidateSIWCChildAuthSnapshot(ctx context.Context, snapshot *OpenAISiwcAuthSnapshot, requireSchedulable bool) (*Account, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p == nil || p.accountRepo == nil || snapshot == nil || snapshot.Account == nil || snapshot.CredentialEpoch == "" {
		return nil, siwcBadRequest("AUTH_SNAPSHOT_INVALID", "SIWC authentication snapshot is required")
	}
	fresh, err := p.accountRepo.GetByID(ctx, snapshot.Account.ID)
	if err != nil {
		return nil, err
	}
	if err := ValidateOpenAISiwcInferenceAccount(fresh); err != nil {
		return nil, err
	}
	if OpenAISiwcCredentialEpoch(fresh) != snapshot.CredentialEpoch || strings.TrimSpace(fresh.GetCredential("access_token")) != snapshot.AccessToken {
		return nil, infraerrors.New(http.StatusConflict, "OPENAI_SIWC_CREDENTIAL_CHANGED", "SIWC credentials changed; acquire a new authentication snapshot")
	}
	expiresAt := fresh.GetCredentialAsTime("expires_at")
	if expiresAt == nil || !time.Now().Before(*expiresAt) {
		return nil, siwcBadRequest("TOKEN_EXPIRED", "SIWC access token has expired")
	}
	if requireSchedulable && !fresh.IsSchedulable() {
		if fresh.IsActive() && fresh.Schedulable {
			if fresh.RateLimitResetAt != nil && time.Now().Before(*fresh.RateLimitResetAt) {
				return nil, infraerrors.New(http.StatusTooManyRequests, "OPENAI_SIWC_ACCOUNT_RATE_LIMITED", "SIWC account is rate limited")
			}
			return nil, infraerrors.New(http.StatusServiceUnavailable, "OPENAI_SIWC_ACCOUNT_COOLDOWN", "SIWC account is temporarily unavailable for scheduling")
		}
		return nil, infraerrors.New(http.StatusForbidden, "OPENAI_SIWC_SCHEDULING_DISABLED", "SIWC account scheduling is disabled")
	}
	return fresh, nil
}
