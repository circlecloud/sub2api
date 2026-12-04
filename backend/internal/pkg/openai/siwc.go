package openai

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"
)

const (
	SIWCFlow            = "siwc"
	SIWCDynamicClientID = "dynamic_agent_client"
	SIWCAuthorizeURL    = "https://auth.openai.com/api/accounts/authorize"
	SIWCTokenURL        = "https://auth.openai.com/api/accounts/oauth/token"
	SIWCIssuer          = "https://auth.openai.com"
	SIWCJWKSURL         = "https://auth.openai.com/.well-known/jwks.json"
	SIWCDiscoveryURL    = "https://auth.openai.com/.well-known/openid-configuration"
	SIWCResource        = "https://api.openai.com/v1"
	SIWCRedirectURI     = "http://127.0.0.1:1455/auth/callback"
	SIWCScopes          = "openid profile email offline_access resource.invoke chatgpt.tokens.use.direct"
	SIWCAgentName       = "Sub2API"
	SIWCSessionTTL      = 10 * time.Minute
)

func sessionExpired(session *OAuthSession) bool {
	ttl := SessionTTL
	if session.OAuthFlow == SIWCFlow {
		ttl = SIWCSessionTTL
	}
	return session.CreatedAt.IsZero() || time.Since(session.CreatedAt) > ttl
}

func cloneSIWCSession(session *OAuthSession) *OAuthSession {
	copy := *session
	copy.CandidateClientIDs = slices.Clone(session.CandidateClientIDs)
	copy.SIWCCreateShadow = slices.Clone(session.SIWCCreateShadow)
	copy.CredentialsSnapshot = maps.Clone(session.CredentialsSnapshot)
	for key, value := range copy.CredentialsSnapshot {
		copy.CredentialsSnapshot[key] = cloneSIWCSessionValue(value)
	}
	if session.AccountProxyID != nil {
		proxyID := *session.AccountProxyID
		copy.AccountProxyID = &proxyID
	}
	return &copy
}

// SIWC snapshots contain JSON objects/arrays and native string maps/slices.
// Keep scalar types intact, including credential epochs stored as int64.
func cloneSIWCSessionValue(value any) any {
	switch value := value.(type) {
	case map[string]any:
		copy := maps.Clone(value)
		for key, item := range copy {
			copy[key] = cloneSIWCSessionValue(item)
		}
		return copy
	case map[string]string:
		return maps.Clone(value)
	case []any:
		copy := slices.Clone(value)
		for index, item := range copy {
			copy[index] = cloneSIWCSessionValue(item)
		}
		return copy
	case []string:
		return slices.Clone(value)
	default:
		return value
	}
}

// ErrSIWCInvalidSession does not disclose whether an attempt exists or belongs to another owner.
var ErrSIWCInvalidSession = errors.New("authorization session is unavailable")

// ConsumeSIWC validates and consumes a callback under the same lock used to replace attempts.
// Parse failures preserve the original session and TTL; account and upstream I/O happen after return.
func (s *SessionStore) ConsumeSIWC(id string, accountID, adminID int64, raw string, candidates []string) (*OAuthSession, *SIWCCallback, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.sessions[id]
	if !ok || sessionExpired(session) {
		delete(s.sessions, id)
		return nil, nil, ErrSIWCInvalidSession
	}
	creating := len(session.SIWCCreateShadow) > 0
	if session.OAuthFlow != SIWCFlow || accountID < 0 || adminID <= 0 || session.AccountID != accountID || session.AdminID != adminID || (accountID == 0) != creating {
		return nil, nil, ErrSIWCInvalidSession
	}
	callback, err := ParseSIWCCallback(raw, session, candidates)
	if err != nil {
		return nil, nil, err
	}
	delete(s.sessions, id)
	return cloneSIWCSession(session), callback, nil
}

func BuildSIWCAuthorizationURL(session *OAuthSession, idTokenHint, loginHint string) (string, error) {
	if session == nil || session.OAuthFlow != SIWCFlow || session.State == "" || session.Nonce == "" || session.HostID == "" || session.RedirectURI != SIWCRedirectURI {
		return "", errors.New("invalid SIWC authorization session")
	}
	clientID := session.ClientID
	if clientID == "" {
		clientID = SIWCDynamicClientID
	}
	q := url.Values{
		"client_id": {clientID}, "response_type": {"code"}, "redirect_uri": {session.RedirectURI},
		"scope": {SIWCScopes}, "resource": {SIWCResource}, "state": {session.State}, "nonce": {session.Nonce},
		"code_challenge_method": {"S256"}, "code_challenge": {GenerateCodeChallenge(session.CodeVerifier)}, "ext_agent_host_id": {session.HostID},
	}
	if clientID == SIWCDynamicClientID {
		q.Set("agent_name_hint", session.AgentName)
	} else {
		if idTokenHint != "" {
			q.Set("id_token_hint", idTokenHint)
		}
		if loginHint != "" {
			q.Set("login_hint", loginHint)
		}
	}
	return SIWCAuthorizeURL + "?" + q.Encode(), nil
}

type SIWCCallback struct{ Code, ClientID string }

// ParseSIWCCallback never follows the loopback URL and never includes its contents in errors.
func ParseSIWCCallback(raw string, session *OAuthSession, candidates []string) (*SIWCCallback, error) {
	if session == nil || len(raw) == 0 || len(raw) > 16384 || strings.TrimSpace(raw) != raw {
		return nil, errors.New("invalid callback URL")
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Fragment != "" || strings.Contains(raw, "#") || u.Opaque != "" {
		return nil, errors.New("invalid callback URI")
	}
	expected, err := url.Parse(session.RedirectURI)
	if err != nil || u.Scheme != expected.Scheme || u.Host != expected.Host || u.Path != expected.Path || u.RawPath != "" {
		return nil, errors.New("callback URI does not match the authorization session")
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return nil, errors.New("invalid callback parameters")
	}
	for _, values := range q {
		if len(values) != 1 {
			return nil, errors.New("duplicate callback parameter")
		}
	}
	state := q.Get("state")
	if state == "" || subtle.ConstantTimeCompare([]byte(state), []byte(session.State)) != 1 {
		return nil, errors.New("invalid callback state")
	}
	if issuer, exists := q["iss"]; exists && issuer[0] != SIWCIssuer {
		return nil, errors.New("invalid callback issuer")
	}
	if code := q.Get("error"); code != "" {
		// OAuth error descriptions can contain upstream secrets; retain only a bounded machine code.
		if len(code) > 100 || strings.IndexFunc(code, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-')
		}) >= 0 {
			code = "authorization_failed"
		}
		return nil, fmt.Errorf("SIWC authorization failed: %s", code)
	}
	if _, exists := q["error"]; exists {
		return nil, errors.New("invalid OAuth error callback")
	}
	if strings.TrimSpace(q.Get("code")) == "" {
		return nil, errors.New("authorization code is required")
	}
	clientID := q.Get("client_id")
	if session.ClientID == "" {
		if !ValidSIWCIssuedClientID(clientID) {
			return nil, errors.New("first registration callback must include the issued client_id")
		}
	} else {
		if clientID == "" {
			clientID = session.ClientID
		}
		if clientID != session.ClientID {
			return nil, errors.New("callback client_id does not match the selected registration")
		}
	}
	for _, candidate := range append(append([]string(nil), session.CandidateClientIDs...), candidates...) {
		if candidate != "" && candidate != clientID {
			return nil, errors.New("callback client_id conflicts with authorization metadata")
		}
	}
	return &SIWCCallback{Code: q.Get("code"), ClientID: clientID}, nil
}

func ValidSIWCIssuedClientID(id string) bool {
	switch id {
	case ClientID, WebOAuthClientID, ChatGPTWebOAuthClientID, ExcelWebOAuthClientID:
		return false
	}
	if id == "" || len(id) > 256 || id == SIWCDynamicClientID || id != strings.TrimSpace(id) {
		return false
	}
	return strings.IndexFunc(id, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-')
	}) < 0
}

func SIWCGrantedScopes(scope string) []string {
	result := []string{}
	seen := map[string]bool{}
	for _, value := range strings.Fields(scope) {
		if !seen[value] {
			result = append(result, value)
			seen[value] = true
		}
	}
	return result
}

func SIWCHasRequiredScopes(scopes []string) bool {
	granted := map[string]bool{}
	for _, scope := range scopes {
		granted[scope] = true
	}
	for _, scope := range strings.Fields(SIWCScopes) {
		if !granted[scope] {
			return false
		}
	}
	return true
}
