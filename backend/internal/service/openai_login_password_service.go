package service

import (
	"context"
	"net/http"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

func (s *OpenAILoginService) CancelSession(ctx context.Context, id string) error {
	if s == nil || s.sessionStore == nil {
		return infraerrors.New(http.StatusConflict, "OPENAI_LOGIN_SESSION_NOT_FOUND", "login session not found or expired")
	}
	session, ok := s.sessionStore.Get(id)
	if !ok {
		return infraerrors.New(http.StatusConflict, "OPENAI_LOGIN_SESSION_NOT_FOUND", "login session not found or expired")
	}
	if session.OwnerID != openAILoginOwnerID(ctx) {
		return infraerrors.New(http.StatusForbidden, "OPENAI_LOGIN_SESSION_FORBIDDEN", "login session belongs to another administrator")
	}
	s.sessionStore.Delete(id)
	return nil
}

func (s *OpenAILoginService) passwordLogin(ctx context.Context, c *openAILoginCredentials, proxyURL string) (*OpenAILoginSessionCredential, error) {
	client, ok := s.loginClient.(OpenAIPasswordLoginClient)
	if !ok {
		return nil, infraerrors.New(http.StatusInternalServerError, "OPENAI_LOGIN_PASSWORD_UNAVAILABLE", "password login is not configured")
	}
	input := OpenAIPasswordLoginInput{Email: c.Email, Password: c.Password, TOTPSecret: c.TOTPSecret, TOTPMode: c.TOTPMode, ProxyURL: proxyURL}
	interaction := s.loginToOAuthService
	if interaction == nil {
		interaction = &OpenAILoginToOAuthService{otpWaitTimeout: s.otpWaitTimeout}
	}
	input.ManualOTPProvider = interaction
	input.TOTPProvider = interaction
	input.WorkspaceSelector = interaction
	return client.LoginWithPassword(ctx, input)
}

func (s *OpenAILoginService) startPasswordLogin(ctx context.Context, input OpenAILoginStartInput, c *openAILoginCredentials) (*OpenAILoginStartResult, error) {
	proxyURL, err := s.resolveOpenAILoginProxyURL(ctx, input.ProxyID)
	if err != nil {
		return nil, err
	}
	credential, err := s.passwordLogin(ctx, c, proxyURL)
	if err != nil {
		return nil, err
	}
	if credential == nil {
		return nil, infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_COMPLETE_FAILED", "login returned no session credential")
	}
	id, err := generateOpenAILoginSessionID()
	if err != nil {
		return nil, err
	}
	expires := s.currentTime().Add(s.loginSessionTTL)
	s.sessionStore.Set(&openAILoginSession{OwnerID: openAILoginOwnerID(ctx), ID: id, Email: c.Email, ProxyID: cloneInt64Ptr(input.ProxyID), ProxyURL: proxyURL, Profile: input.Profile, Password: &OpenAIAccountPasswordInput{Password: c.Password}, Credential: credential, LoginCredentials: c, CreatedAt: s.currentTime(), ExpiresAt: expires})
	return &OpenAILoginStartResult{LoginSessionID: id, Email: c.Email, ExpiresAt: expires, Status: "authenticated"}, nil
}
