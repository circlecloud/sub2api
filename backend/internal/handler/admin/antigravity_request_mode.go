package admin

import (
	"context"
	"errors"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

type antigravityOAuthModeService interface {
	GenerateAuthURL(context.Context, *int64) (*service.AntigravityAuthURLResult, error)
	ExchangeCode(context.Context, *service.AntigravityExchangeCodeInput) (*service.AntigravityTokenInfo, error)
	ValidateRefreshToken(context.Context, string, *int64) (*service.AntigravityTokenInfo, error)
}

func (h *AntigravityOAuthHandler) SetIDEOAuthService(ide *service.AntigravityIDEOAuthService) {
	h.ideOAuthService = ide
}
func (h *AntigravityOAuthHandler) oauthForRequestMode(raw string) (antigravityOAuthModeService, error) {
	mode, err := service.ParseAntigravityRequestMode(raw)
	if err != nil {
		return nil, err
	}
	if mode == service.AntigravityRequestModeIDE {
		if h.ideOAuthService == nil {
			return nil, errors.New("IDE OAuth service is not configured")
		}
		return h.ideOAuthService, nil
	}
	return h.antigravityOAuthService, nil
}
func (h *AccountHandler) SetAntigravityIDETokenProvider(provider *service.AntigravityIDETokenProvider) {
	h.antigravityIDETokenProvider = provider
}

func (h *AccountHandler) refreshAntigravityIDEAccount(ctx context.Context, account *service.Account) (*service.Account, string, error) {
	if h.antigravityIDETokenProvider == nil {
		return nil, "", errors.New("IDE token provider is not configured")
	}
	updated, err := h.antigravityIDETokenProvider.RefreshAccount(ctx, account)
	if err != nil {
		return nil, "", err
	}
	service.AfterAccountCommit(ctx, func(committed context.Context) {
		h.adminService.EnsureAntigravityPrivacy(committed, updated)
	})
	if updated.AntigravityConfiguredProjectID() == "" {
		return updated, "missing_project_id_temporary", nil
	}
	if account.Status == service.StatusError && strings.Contains(account.ErrorMessage, "missing_project_id:") {
		// Project recovery uses the same admin error clear operation as default mode.
		if _, err := h.adminService.ClearAccountError(ctx, account.ID); err != nil {
			return nil, "", err
		}
	}
	return updated, "", nil
}
