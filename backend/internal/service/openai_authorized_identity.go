package service

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"maps"
	"net/mail"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
)

const OpenAIAuthorizedIdentityCredentialKey = "openai_authorized_identity"

const openAIAuthorizedEmailCredentialKey = "authorized_email"
const openAIAuthorizedIdentityGrantTTL = 10 * time.Minute

type openAIOAuthIdentityVerifier interface {
	VerifyOAuthIDToken(ctx context.Context, raw, clientID, proxyURL string) (*openai.SIWCIdentity, error)
}

// RecordOpenAIAuthorizedIdentity records an identity obtained by a server-controlled
// OpenAI authorization. Generic account requests must never use their own email here.
func RecordOpenAIAuthorizedIdentity(credentials map[string]any, email string) {
	recordOpenAIAuthorizedIdentity(credentials, email, "")
}

func recordOpenAIAuthorizedIdentity(credentials map[string]any, email, refreshToken string) {
	if credentials == nil {
		return
	}
	delete(credentials, OpenAIAuthorizedIdentityCredentialKey)
	email = normalizeOpenAILoginEmail(email)
	address, err := mail.ParseAddress(email)
	if err != nil || address.Address != email {
		return
	}
	if !openAIAuthorizedEmailClaimsMatch(credentials, email) {
		return
	}
	if digest := openAIIdentityCredentialDigest(credentials, email); digest != "" {
		session, _ := credentials["session"].(map[string]any)
		storedRefresh := firstNonEmpty(stringCredential(credentials, "refresh_token"), stringCredential(session, "refresh_token"))
		if refreshToken != "" && refreshToken == storedRefresh {
			digest += ":" + openAIRefreshTokenDigest(refreshToken)
		}
		credentials[openAIAuthorizedEmailCredentialKey] = email
		credentials[OpenAIAuthorizedIdentityCredentialKey] = digest
	}
}

func openAIRefreshTokenDigest(refreshToken string) string {
	sum := sha256.Sum256([]byte(refreshToken))
	return hex.EncodeToString(sum[:])
}

func recordedOpenAIRefreshToken(account *Account, refreshToken string) string {
	_, digest, _ := strings.Cut(account.GetCredential(OpenAIAuthorizedIdentityCredentialKey), ":")
	if refreshToken != "" && digest == openAIRefreshTokenDigest(refreshToken) {
		return refreshToken
	}
	return ""
}

func openAITrustedAuthorizedEmail(account *Account) string {
	if account == nil {
		return ""
	}
	email := normalizeOpenAILoginEmail(account.GetCredential(openAIAuthorizedEmailCredentialKey))
	if email == "" {
		return ""
	}
	digest := openAIIdentityCredentialDigest(account.Credentials, email)
	recorded, _, _ := strings.Cut(account.GetCredential(OpenAIAuthorizedIdentityCredentialKey), ":")
	if digest == "" || digest != recorded {
		return ""
	}
	return email
}

// Cover all token and Web session credentials that can change the effective upstream identity.
var openAIIdentityCredentialKeys = [...]string{
	"access_token", "refresh_token", "id_token", "client_id", "chatgpt_account_id", "chatgpt_user_id", "organization_id",
	"session_token", "cookie_header", "cookies",
}

func openAIIdentityCredentialDigest(credentials map[string]any, email string) string {
	session, _ := credentials["session"].(map[string]any)
	if stringCredential(credentials, "access_token") == "" && stringCredential(session, "access_token") == "" {
		return ""
	}
	values := make([]any, 1, 1+2*len(openAIIdentityCredentialKeys))
	values[0] = email
	for _, key := range openAIIdentityCredentialKeys {
		values = append(values, credentials[key], session[key])
	}
	encoded, err := json.Marshal(values)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

// PortableOpenAICredentials removes local authorization state from imports and exports.
func PortableOpenAICredentials(platform string, credentials map[string]any) map[string]any {
	if platform != PlatformOpenAI {
		return credentials
	}
	portable := maps.Clone(credentials)
	delete(portable, openAIAuthorizedEmailCredentialKey)
	delete(portable, OpenAIAuthorizedIdentityCredentialKey)
	return portable
}

func validateOpenAIAuthorizedIdentityEdit(current *Account, incoming map[string]any) error {
	for _, key := range [...]string{openAIAuthorizedEmailCredentialKey, OpenAIAuthorizedIdentityCredentialKey} {
		if proposed, supplied := incoming[key]; supplied {
			emailOrDigest, ok := proposed.(string)
			if current == nil || !ok || emailOrDigest == "" || emailOrDigest != current.GetCredential(key) {
				return infraerrors.BadRequest("OPENAI_ACCOUNT_IDENTITY_MANAGED", "OpenAI authorization manages the authorized account identity")
			}
		}
	}
	return nil
}

// Ordinary OAuth forms can omit backend-managed identity fields while making a
// metadata edit. A different credential snapshot requires fresh authorization.
func preserveOpenAIAuthorizedIdentity(previous, next, submitted map[string]any) {
	if next == nil {
		return
	}
	for _, key := range [...]string{openAIAuthorizedEmailCredentialKey, OpenAIAuthorizedIdentityCredentialKey} {
		if value, exists := previous[key]; exists {
			next[key] = value
		}
	}
	email := openAITrustedAuthorizedEmail(&Account{Credentials: previous})
	if email == "" {
		return
	}
	for _, key := range [...]string{"client_id", "chatgpt_account_id", "chatgpt_user_id", "organization_id"} {
		if value := previous[key]; value != nil {
			if _, supplied := submitted[key]; !supplied {
				next[key] = value
			}
		}
	}
	if openAITrustedAuthorizedEmail(&Account{Credentials: next}) == "" {
		delete(next, OpenAIAuthorizedIdentityCredentialKey)
	}
}

type openAIEmailClaims struct {
	Issuer        string `json:"iss"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Profile       struct {
		Email string `json:"email"`
	} `json:"https://api.openai.com/profile"`
}

func readOpenAIEmailClaims(token string) (openAIEmailClaims, bool) {
	var claims openAIEmailClaims
	if token == "" || len(token) > 32768 {
		return claims, false
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return claims, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return claims, false
	}
	err = json.Unmarshal(payload, &claims)
	return claims, err == nil
}

// JWT claims can reject an inconsistent identity. Only the separate verified
// authorization record can establish one.
func openAIAuthorizedEmailClaimsMatch(credentials map[string]any, email string) bool {
	session, _ := credentials["session"].(map[string]any)
	for _, token := range [...]string{stringCredential(credentials, "id_token"), stringCredential(credentials, "access_token"), stringCredential(session, "id_token"), stringCredential(session, "access_token")} {
		claims, ok := readOpenAIEmailClaims(token)
		if !ok {
			continue
		}
		for _, claim := range [...]string{claims.Email, claims.Profile.Email} {
			value := normalizeOpenAILoginEmail(claim)
			if value == "" {
				continue
			}
			if email != "" && email != value {
				return false
			}
			email = value
		}
	}
	return true
}

func (s *OpenAIOAuthService) verifyAuthorizedEmail(ctx context.Context, tokenInfo *OpenAITokenInfo, clientID, proxyURL string) {
	// The ID token is the one returned by the OpenAI token endpoint. Check the
	// email claim before looking up a signing key. The verifier checks audience.
	claims, ok := readOpenAIEmailClaims(tokenInfo.IDToken)
	if !ok || claims.Issuer != openai.SIWCIssuer || !claims.EmailVerified || s.identityVerifier == nil {
		return
	}
	verifyCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	identity, err := s.identityVerifier.VerifyOAuthIDToken(verifyCtx, tokenInfo.IDToken, clientID, proxyURL)
	if err == nil && identity != nil && identity.EmailVerified {
		tokenInfo.verifiedEmail = normalizeOpenAILoginEmail(identity.Email)
	}
}

type openAIAuthorizedIdentityGrant struct{ digest, email, refreshToken string }
type openAIAuthorizedIdentityContextKey struct{}

// WithOpenAIOAuthAuthorizedIdentity carries a verified upstream grant directly to
// the account writer. The expected credentials are checked again at persistence.
func WithOpenAIOAuthAuthorizedIdentity(ctx context.Context, tokenInfo *OpenAITokenInfo, credentials map[string]any) context.Context {
	if tokenInfo == nil || tokenInfo.verifiedEmail == "" {
		return ctx
	}
	return withOpenAIAuthorizedIdentityGrant(ctx, credentials, tokenInfo.verifiedEmail, tokenInfo.authorizedRefreshToken())
}

func withOpenAIAuthorizedIdentityGrant(ctx context.Context, credentials map[string]any, email, refreshToken string) context.Context {
	if digest := openAIIdentityCredentialDigest(credentials, ""); digest != "" && email != "" {
		return context.WithValue(ctx, openAIAuthorizedIdentityContextKey{}, openAIAuthorizedIdentityGrant{digest: digest, email: email, refreshToken: refreshToken})
	}
	return ctx
}

func openAIAuthorizedIdentityGrantKey(credentials map[string]any) string {
	if digest := openAIIdentityCredentialDigest(credentials, ""); digest != "" {
		return "openai:authorized-identity:" + digest
	}
	return ""
}

// RememberAuthorizedIdentity bridges exchange/refresh and the generic create or
// update endpoint across server instances, without an identity field in the JSON.
func (s *OpenAIOAuthService) RememberAuthorizedIdentity(ctx context.Context, tokenInfo *OpenAITokenInfo) {
	if s == nil || s.identityGrantCache == nil || tokenInfo == nil || tokenInfo.verifiedEmail == "" {
		return
	}
	key := openAIAuthorizedIdentityGrantKey(s.BuildAccountCredentials(tokenInfo))
	if key != "" {
		if err := s.identityGrantCache.SetAccessToken(ctx, key, tokenInfo.verifiedEmail, openAIAuthorizedIdentityGrantTTL); err != nil {
			slog.Warn("openai_authorized_identity_grant_write_failed")
		}
	}
}

// WithRememberedAuthorizedIdentity looks up only the exact credentials returned
// by a successful authorization; supplied email and identity fields are ignored.
func (s *OpenAIOAuthService) WithRememberedAuthorizedIdentity(ctx context.Context, credentials map[string]any) context.Context {
	if s == nil || s.identityGrantCache == nil {
		return ctx
	}
	if key := openAIAuthorizedIdentityGrantKey(credentials); key != "" {
		if email, err := s.identityGrantCache.GetAccessToken(ctx, key); err == nil && email != "" {
			return withOpenAIAuthorizedIdentityGrant(ctx, credentials, email, stringCredential(credentials, "refresh_token"))
		}
	}
	return ctx
}

func applyOpenAIAuthorizedIdentityGrant(ctx context.Context, account *Account, submitted map[string]any) {
	if account == nil || account.IsShadow() || account.IsOpenAISiwc() || !account.IsOpenAIOAuth() ||
		account.IsOpenAIPersonalAccessToken() || account.IsOpenAIAgentIdentity() {
		return
	}
	grant, matched := ctx.Value(openAIAuthorizedIdentityContextKey{}).(openAIAuthorizedIdentityGrant)
	if matched && grant.digest == openAIIdentityCredentialDigest(submitted, "") && grant.digest == openAIIdentityCredentialDigest(account.Credentials, "") {
		account.Credentials = maps.Clone(account.Credentials)
		recordOpenAIAuthorizedIdentity(account.Credentials, grant.email, grant.refreshToken)
	}
}

func openAICompletedBrowserLoginEmail(credential *OpenAILoginSessionCredential, requestedEmail string) string {
	upstreamEmail := normalizeOpenAILoginEmail(credential.AuthorizedEmail)
	if upstreamEmail != normalizeOpenAILoginEmail(requestedEmail) {
		return ""
	}
	return upstreamEmail
}

// A refresh response may omit its ID token. Only a refresh token whose origin
// was recorded alongside the currently verified identity can carry that identity
// forward. An ID token that was returned but failed verification cannot do so.
func bindOpenAIRefreshedIdentity(account *Account, tokenInfo *OpenAITokenInfo, usedRefreshToken string) {
	oldEmail := openAITrustedAuthorizedEmail(account)
	if oldEmail != "" && tokenInfo.IDToken == "" && recordedOpenAIRefreshToken(account, usedRefreshToken) != "" {
		tokenInfo.verifiedEmail = oldEmail
	}
	if oldEmail != "" && tokenInfo.verifiedEmail != oldEmail {
		tokenInfo.verifiedEmail = ""
	}
	if tokenInfo.verifiedEmail != "" {
		tokenInfo.verifiedRefreshToken = usedRefreshToken
	}
}

func (tokenInfo *OpenAITokenInfo) authorizedRefreshToken() string {
	return firstNonEmpty(tokenInfo.RefreshToken, tokenInfo.verifiedRefreshToken)
}

func renewOpenAIAuthorizedIdentity(tokenInfo *OpenAITokenInfo, credentials map[string]any) {
	if tokenInfo.verifiedEmail == "" || tokenInfo.AccessToken == "" {
		return
	}
	// Scheduled refresh preserves the legacy login marker. An explicit account
	// authorization can replace an old unverified identity.
	if identity := normalizeOpenAILoginEmail(stringCredential(credentials, openAIAuthorizedEmailCredentialKey)); identity != "" && identity != tokenInfo.verifiedEmail {
		return
	}
	recordOpenAIAuthorizedIdentity(credentials, tokenInfo.verifiedEmail, tokenInfo.authorizedRefreshToken())
}
