package openai

import (
	"context"
	"crypto/rsa"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/proxyurl"
	"github.com/Wei-Shaw/sub2api/internal/pkg/proxyutil"
	"github.com/golang-jwt/jwt/v5"
)

type SIWCIdentity struct {
	jwt.RegisteredClaims
	Nonce           string `json:"nonce"`
	AuthorizedParty string `json:"azp"`
	Email           string `json:"email"`
	EmailVerified   bool   `json:"email_verified"`
}

// OAuthAccessIdentity contains the identity claims verified on an OpenAI access token.
type OAuthAccessIdentity struct {
	Email            string
	ChatGPTAccountID string
	ChatGPTUserID    string
}

// ErrOAuthAccessTokenKeysUnavailable indicates that the issuer's signing keys could not be loaded.
var ErrOAuthAccessTokenKeysUnavailable = errors.New("OpenAI access token signing keys unavailable")

var (
	errOAuthAccessTokenInvalid = errors.New("OpenAI access token verification failed")
	errSIWCSigningKeyNotFound  = errors.New("SIWC signing key not found")
)

// PublicSIWCOAuthErrorCode returns a standard OAuth error code suitable for diagnostics.
func PublicSIWCOAuthErrorCode(code string) string {
	switch code {
	case "access_denied", "invalid_client", "invalid_grant", "invalid_request", "invalid_scope",
		"server_error", "temporarily_unavailable", "unauthorized_client", "unsupported_grant_type", "unsupported_response_type":
		return code
	default:
		return ""
	}
}

type SIWCOAuthError struct {
	Status int
	Code   string
}

func (e *SIWCOAuthError) Error() string {
	return fmt.Sprintf("SIWC OAuth failed (HTTP %d, %s)", e.Status, e.Code)
}
func (e *SIWCOAuthError) TerminalRefresh() bool {
	switch e.Code {
	case "invalid_grant", "invalid_refresh_token", "token_expired", "refresh_token_expired", "refresh_token_invalidated", "refresh_token_reused":
		return true
	}
	return false
}

type SIWCClient struct {
	httpClient *http.Client
	mu         sync.Mutex
	keys       map[string]*rsa.PublicKey
	keysAt     time.Time
}

func NewSIWCClient() *SIWCClient { return &SIWCClient{} }

func (c *SIWCClient) client(proxyURL string) (*http.Client, error) {
	if c.httpClient != nil {
		return c.httpClient, nil
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	_, parsed, err := proxyurl.Parse(proxyURL)
	if err != nil {
		return nil, errors.New("invalid SIWC proxy")
	}
	if err := proxyutil.ConfigureTransportProxy(transport, parsed); err != nil {
		return nil, errors.New("invalid SIWC proxy transport")
	}
	return &http.Client{Transport: transport, Timeout: 25 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, nil
}

func (c *SIWCClient) request(ctx context.Context, method, endpoint, proxyURL string, form url.Values, result any) error {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return errors.New("cannot construct SIWC request")
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	req.Header.Set("Accept", "application/json")
	client, err := c.client(proxyURL)
	if err != nil {
		return err
	}
	// The transport never logs request URLs or bodies.
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("SIWC upstream request failed")
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1024*1024+1))
	if err != nil || len(data) > 1024*1024 {
		return errors.New("invalid SIWC upstream response")
	}
	if resp.StatusCode != http.StatusOK {
		code := "upstream_error"
		var parsed struct {
			Error json.RawMessage `json:"error"`
		}
		if json.Unmarshal(data, &parsed) == nil {
			var text string
			if json.Unmarshal(parsed.Error, &text) == nil {
				code = text
			} else {
				var detail struct {
					Code string `json:"code"`
				}
				if json.Unmarshal(parsed.Error, &detail) == nil && detail.Code != "" {
					code = detail.Code
				}
			}
		}
		if len(code) > 100 || strings.IndexFunc(code, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-')
		}) >= 0 {
			code = "upstream_error"
		}
		return &SIWCOAuthError{Status: resp.StatusCode, Code: code}
	}
	if result != nil && json.Unmarshal(data, result) != nil {
		return errors.New("invalid SIWC JSON response")
	}
	return nil
}

func (c *SIWCClient) token(ctx context.Context, form url.Values, proxyURL string) (*TokenResponse, error) {
	var result TokenResponse
	if err := c.request(ctx, http.MethodPost, SIWCTokenURL, proxyURL, form, &result); err != nil {
		return nil, err
	}
	if strings.TrimSpace(result.AccessToken) == "" || result.ExpiresIn <= 0 || !strings.EqualFold(result.TokenType, "Bearer") {
		return nil, errors.New("invalid SIWC token response")
	}
	return &result, nil
}
func (c *SIWCClient) Exchange(ctx context.Context, code, verifier, redirect, clientID, proxyURL string) (*TokenResponse, error) {
	if !ValidSIWCIssuedClientID(clientID) || redirect != SIWCRedirectURI {
		return nil, errors.New("invalid SIWC registration")
	}
	return c.token(ctx, url.Values{"grant_type": {"authorization_code"}, "client_id": {clientID}, "code": {code}, "code_verifier": {verifier}, "redirect_uri": {redirect}, "resource": {SIWCResource}}, proxyURL)
}
func (c *SIWCClient) Refresh(ctx context.Context, refreshToken, clientID, proxyURL string) (*TokenResponse, error) {
	if !ValidSIWCIssuedClientID(clientID) || strings.TrimSpace(refreshToken) == "" {
		return nil, errors.New("SIWC refresh requires the account's issued client_id and refresh token")
	}
	return c.token(ctx, url.Values{"grant_type": {"refresh_token"}, "client_id": {clientID}, "refresh_token": {refreshToken}, "resource": {SIWCResource}}, proxyURL)
}
func (c *SIWCClient) Revoke(ctx context.Context, refreshToken, clientID, proxyURL string) error {
	if !ValidSIWCIssuedClientID(clientID) || strings.TrimSpace(refreshToken) == "" {
		return errors.New("SIWC revocation requires a registered refresh token")
	}
	var discovery struct {
		Issuer             string `json:"issuer"`
		RevocationEndpoint string `json:"revocation_endpoint"`
	}
	if err := c.request(ctx, http.MethodGet, SIWCDiscoveryURL, proxyURL, nil, &discovery); err != nil {
		return err
	}
	endpoint, err := url.Parse(discovery.RevocationEndpoint)
	if err != nil || discovery.Issuer != SIWCIssuer || endpoint.Scheme != "https" || endpoint.Host != "auth.openai.com" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" || endpoint.Path == "" {
		return errors.New("invalid SIWC revocation discovery")
	}
	return c.request(ctx, http.MethodPost, endpoint.String(), proxyURL, url.Values{"token": {refreshToken}, "token_type_hint": {"refresh_token"}, "client_id": {clientID}}, nil)
}

func (c *SIWCClient) signingKey(ctx context.Context, kid, proxyURL string) (*rsa.PublicKey, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if key := c.keys[kid]; key != nil && time.Since(c.keysAt) < time.Hour {
		return key, nil
	}
	var jwks struct {
		Keys []struct {
			Kty string `json:"kty"`
			Kid string `json:"kid"`
			Use string `json:"use"`
			Alg string `json:"alg"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := c.request(ctx, http.MethodGet, SIWCJWKSURL, proxyURL, nil, &jwks); err != nil {
		return nil, err
	}
	keys := map[string]*rsa.PublicKey{}
	for _, jwk := range jwks.Keys {
		if jwk.Kty != "RSA" || jwk.Kid == "" || (jwk.Use != "" && jwk.Use != "sig") || (jwk.Alg != "" && jwk.Alg != "RS256") {
			continue
		}
		n, nErr := base64.RawURLEncoding.DecodeString(jwk.N)
		e, eErr := base64.RawURLEncoding.DecodeString(jwk.E)
		if nErr != nil || eErr != nil || len(n) < 256 || len(n) > 1024 || len(e) == 0 || len(e) > 4 {
			continue
		}
		exponent := new(big.Int).SetBytes(e).Int64()
		if exponent < 3 || exponent%2 == 0 {
			continue
		}
		if _, exists := keys[jwk.Kid]; exists {
			return nil, errors.New("duplicate SIWC signing key")
		}
		keys[jwk.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(exponent)}
	}
	c.keys = keys
	c.keysAt = time.Now()
	key := keys[kid]
	if key == nil {
		return nil, errSIWCSigningKeyNotFound
	}
	return key, nil
}

func (c *SIWCClient) VerifyIDToken(ctx context.Context, raw, clientID, nonce, proxyURL string) (*SIWCIdentity, error) {
	if !ValidSIWCIssuedClientID(clientID) {
		return nil, errors.New("SIWC ID token is required")
	}
	return c.verifyOpenAIIDToken(ctx, raw, clientID, nonce, proxyURL)
}

// VerifyOAuthIDToken verifies an ID token from a standard OpenAI OAuth grant.
func (c *SIWCClient) VerifyOAuthIDToken(ctx context.Context, raw, clientID, proxyURL string) (*SIWCIdentity, error) {
	return c.verifyOpenAIIDToken(ctx, raw, clientID, "", proxyURL)
}

func (c *SIWCClient) verifyOpenAIIDToken(ctx context.Context, raw, clientID, nonce, proxyURL string) (*SIWCIdentity, error) {
	if raw == "" || len(raw) > 32768 || clientID == "" {
		return nil, errors.New("OpenAI ID token is required")
	}
	claims := &SIWCIdentity{}
	token, err := jwt.ParseWithClaims(raw, claims, func(t *jwt.Token) (any, error) {
		kid, ok := t.Header["kid"].(string)
		if !ok || kid == "" || len(kid) > 256 {
			return nil, errors.New("SIWC signing key ID is required")
		}
		return c.signingKey(ctx, kid, proxyURL)
	}, jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer(SIWCIssuer), jwt.WithAudience(clientID), jwt.WithExpirationRequired(), jwt.WithIssuedAt(), jwt.WithLeeway(5*time.Second))
	if err != nil || !token.Valid {
		return nil, errors.New("SIWC ID token verification failed")
	}
	if strings.TrimSpace(claims.Subject) == "" || claims.IssuedAt == nil || claims.ExpiresAt == nil {
		return nil, errors.New("SIWC ID token identity claims are required")
	}
	if (len(claims.Audience) > 1 && claims.AuthorizedParty == "") || (claims.AuthorizedParty != "" && claims.AuthorizedParty != clientID) {
		return nil, errors.New("SIWC ID token authorized party mismatch")
	}
	if nonce != "" && subtle.ConstantTimeCompare([]byte(claims.Nonce), []byte(nonce)) != 1 {
		return nil, errors.New("SIWC ID token nonce mismatch")
	}
	return claims, nil
}

// VerifyOAuthAccessToken verifies an OpenAI access token for the given OAuth client.
func (c *SIWCClient) VerifyOAuthAccessToken(ctx context.Context, raw, clientID, proxyURL string) (*OAuthAccessIdentity, error) {
	if raw == "" || len(raw) > 32768 || strings.TrimSpace(clientID) == "" {
		return nil, errOAuthAccessTokenInvalid
	}
	options := []jwt.ParserOption{
		jwt.WithValidMethods([]string{"RS256"}), jwt.WithStrictDecoding(),
		jwt.WithIssuer(SIWCIssuer), jwt.WithAudience(SIWCResource),
		jwt.WithExpirationRequired(), jwt.WithIssuedAt(),
	}
	validator := jwt.NewValidator(options...)
	claims := jwt.MapClaims{}
	var identity *OAuthAccessIdentity
	token, err := jwt.ParseWithClaims(raw, claims, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		subject, _ := claims.GetSubject()
		issuedAt, _ := claims.GetIssuedAt()
		// Check claims before requesting keys. The parser rechecks validity after verifying the signature.
		if kid == "" || len(kid) > 256 || strings.TrimSpace(subject) == "" || issuedAt == nil || validator.Validate(claims) != nil {
			return nil, errOAuthAccessTokenInvalid
		}
		identity = oauthAccessIdentity(claims, clientID)
		if identity == nil {
			return nil, errOAuthAccessTokenInvalid
		}
		key, err := c.signingKey(ctx, kid, proxyURL)
		if err != nil && !errors.Is(err, errSIWCSigningKeyNotFound) {
			return nil, ErrOAuthAccessTokenKeysUnavailable
		}
		return key, err
	}, options...)
	if errors.Is(err, ErrOAuthAccessTokenKeysUnavailable) {
		return nil, ErrOAuthAccessTokenKeysUnavailable
	}
	if err != nil || !token.Valid {
		return nil, errOAuthAccessTokenInvalid
	}
	return identity, nil
}

func oauthAccessIdentity(claims jwt.MapClaims, clientID string) *OAuthAccessIdentity {
	client, hasClient := claims["client_id"]
	azp, hasAZP := claims["azp"]
	if (!hasClient && !hasAZP) || (hasClient && client != clientID) || (hasAZP && azp != clientID) {
		return nil
	}
	profile, profileOK := optionalOAuthAccessClaim[map[string]any](claims, "https://api.openai.com/profile")
	auth, authOK := optionalOAuthAccessClaim[map[string]any](claims, "https://api.openai.com/auth")
	accountID, accountOK := optionalOAuthAccessClaim[string](auth, "chatgpt_account_id")
	userID, userOK := optionalOAuthAccessClaim[string](auth, "chatgpt_user_id")
	if !profileOK || !authOK || !accountOK || !userOK {
		return nil
	}

	var email string
	var verified, unverified bool
	for _, source := range [...]map[string]any{claims, profile} {
		address, emailOK := optionalOAuthAccessClaim[string](source, "email")
		if !emailOK {
			return nil
		}
		address = strings.ToLower(strings.TrimSpace(address))
		if address == "" {
			continue
		}
		if email != "" && email != address {
			return nil
		}
		email = address
		switch source["email_verified"] {
		case true:
			verified = true
		case false:
			unverified = true
		default:
			if _, present := source["email_verified"]; present {
				return nil
			}
		}
	}
	if !verified || unverified {
		return nil
	}
	return &OAuthAccessIdentity{Email: email, ChatGPTAccountID: accountID, ChatGPTUserID: userID}
}

func optionalOAuthAccessClaim[T any](claims map[string]any, name string) (T, bool) {
	raw, present := claims[name]
	value, typed := raw.(T)
	return value, !present || typed
}
