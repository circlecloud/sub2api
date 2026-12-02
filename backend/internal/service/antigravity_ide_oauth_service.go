package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
)

type antigravityIDEOAuthSession struct {
	state, verifier, proxyURL string
	expiresAt                 time.Time
}

// AntigravityIDEOAuthService owns IDE sessions and project discovery. Only the
// identical, standard Google OAuth operations share the configured OAuth client.
type AntigravityIDEOAuthService struct {
	legacy        *AntigravityOAuthService
	management    *AntigravityIDEManagement
	proxyResolver *ProxyResolver
	mu            sync.Mutex
	sessions      map[string]antigravityIDEOAuthSession
	refreshToken  func(context.Context, string, string) (*AntigravityTokenInfo, error)
}

func NewAntigravityIDEOAuthService(legacy *AntigravityOAuthService, management *AntigravityIDEManagement, proxyResolver *ProxyResolver) *AntigravityIDEOAuthService {
	return &AntigravityIDEOAuthService{legacy: legacy, management: management, proxyResolver: proxyResolver, sessions: make(map[string]antigravityIDEOAuthSession), refreshToken: legacy.RefreshToken}
}

func (s *AntigravityIDEOAuthService) GenerateAuthURL(ctx context.Context, proxyID *int64) (*AntigravityAuthURLResult, error) {
	state, err := antigravity.GenerateState()
	if err != nil {
		return nil, err
	}
	verifier, err := antigravity.GenerateCodeVerifier()
	if err != nil {
		return nil, err
	}
	id, err := antigravity.GenerateSessionID()
	if err != nil {
		return nil, err
	}
	proxyURL, err := s.legacy.resolveProxyIDURL(ctx, proxyID)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	s.mu.Lock()
	for key, session := range s.sessions {
		if !session.expiresAt.After(now) {
			delete(s.sessions, key)
		}
	}
	s.sessions[id] = antigravityIDEOAuthSession{state: state, verifier: verifier, proxyURL: proxyURL, expiresAt: now.Add(antigravity.SessionTTL)}
	s.mu.Unlock()
	return &AntigravityAuthURLResult{AuthURL: antigravity.BuildAuthorizationURL(state, antigravity.GenerateCodeChallenge(verifier)), SessionID: id, State: state}, nil
}

func (s *AntigravityIDEOAuthService) ExchangeCode(ctx context.Context, input *AntigravityExchangeCodeInput) (*AntigravityTokenInfo, error) {
	if input == nil {
		return nil, errors.New("OAuth exchange input is required")
	}
	s.mu.Lock()
	session, ok := s.sessions[input.SessionID]
	s.mu.Unlock()
	if !ok || !session.expiresAt.After(time.Now()) {
		return nil, errors.New("IDE session does not exist or has expired")
	}
	if input.State == "" || input.State != session.state {
		return nil, errors.New("invalid IDE OAuth state")
	}
	proxyURL := session.proxyURL
	if input.ProxyID != nil {
		var err error
		proxyURL, err = s.legacy.resolveProxyIDURL(ctx, input.ProxyID)
		if err != nil {
			return nil, err
		}
	}
	client, err := antigravity.NewClient(proxyURL)
	if err != nil {
		return nil, err
	}
	token, err := client.ExchangeCode(ctx, input.Code, session.verifier)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	delete(s.sessions, input.SessionID)
	s.mu.Unlock()
	result := &AntigravityTokenInfo{AccessToken: token.AccessToken, RefreshToken: token.RefreshToken, ExpiresIn: token.ExpiresIn, ExpiresAt: time.Now().Unix() + token.ExpiresIn - 300, TokenType: token.TokenType}
	if user, err := client.GetUserInfo(ctx, result.AccessToken); err == nil {
		result.Email = user.Email
	}
	s.completeTokenInfo(ctx, result, proxyURL, true)
	return result, nil
}

func (s *AntigravityIDEOAuthService) ValidateRefreshToken(ctx context.Context, refreshToken string, proxyID *int64) (*AntigravityTokenInfo, error) {
	proxyURL, err := s.legacy.resolveProxyIDURL(ctx, proxyID)
	if err != nil {
		return nil, err
	}
	result, err := s.refreshToken(ctx, refreshToken, proxyURL)
	if err != nil {
		return nil, err
	}
	if result.RefreshToken == "" {
		result.RefreshToken = refreshToken
	}
	client, err := antigravity.NewClient(proxyURL)
	if err != nil {
		return nil, err
	}
	if user, err := client.GetUserInfo(ctx, result.AccessToken); err == nil {
		result.Email = user.Email
	}
	s.completeTokenInfo(ctx, result, proxyURL, true)
	return result, nil
}

func (s *AntigravityIDEOAuthService) completeTokenInfo(ctx context.Context, result *AntigravityTokenInfo, proxyURL string, privacy bool) {
	project, plan, err := s.management.ResolveProject(ctx, result.AccessToken, proxyURL)
	if project != "" {
		result.ProjectID = project
	}
	if plan != "" {
		result.PlanType = plan
	}
	result.ProjectIDMissing = err != nil && result.ProjectID == ""
	if privacy {
		result.PrivacyMode = s.management.SetPrivacy(ctx, result.AccessToken, result.ProjectID, proxyURL)
	}
}

func (s *AntigravityIDEOAuthService) RefreshAccountToken(ctx context.Context, account *Account) (*AntigravityTokenInfo, error) {
	if !account.UsesAntigravityIDE() {
		return nil, errors.New("account is not an IDE Antigravity OAuth account")
	}
	refresh := strings.TrimSpace(account.GetCredential("refresh_token"))
	if refresh == "" {
		return nil, errors.New("refresh_token is missing")
	}
	proxyURL, err := ResolveAccountProxyURL(ctx, s.proxyResolver, account, "")
	if err != nil {
		return nil, fmt.Errorf("resolve IDE token refresh proxy: %w", err)
	}
	result, err := s.refreshToken(ctx, refresh, proxyURL)
	if err != nil {
		return nil, err
	}
	result.Email = account.GetCredential("email")
	result.ProjectID = strings.TrimSpace(account.GetCredential("project_id"))
	result.PlanType = account.GetCredential("plan_type")
	if result.RefreshToken == "" {
		result.RefreshToken = refresh
	}
	// Configured fallbacks avoid discovery without becoming a higher-priority
	// persisted primary value, so later edits to those fields still take effect.
	if antigravityIDEConfiguredProjectID(account) == "" {
		s.completeTokenInfo(ctx, result, proxyURL, false)
	}
	return result, nil
}

func (s *AntigravityIDEOAuthService) FillProjectID(ctx context.Context, account *Account, token string) (string, error) {
	if project := antigravityIDEConfiguredProjectID(account); project != "" {
		return project, nil
	}
	proxyURL, err := ResolveAccountProxyURL(ctx, s.proxyResolver, account, "")
	if err != nil {
		return "", err
	}
	project, _, err := s.management.ResolveProject(ctx, token, proxyURL)
	return project, err
}

func (s *AntigravityIDEOAuthService) BuildAccountCredentials(info *AntigravityTokenInfo) map[string]any {
	return s.legacy.BuildAccountCredentials(info)
}
