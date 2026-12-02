package service

import (
	"context"
	"strings"
)

func prioritizeKiroFreeAccountsWhenAvailable(ctx context.Context, settingService *SettingService, accounts []Account, requestedModel string) []Account {
	requestedModel = strings.TrimSpace(requestedModel)
	if requestedModel == "" || len(accounts) == 0 || !hasKiroFreeCandidateForModel(ctx, settingService, accounts, requestedModel) {
		return accounts
	}

	freeKiro := make([]Account, 0)
	otherKiro := make([]Account, 0)
	for i := range accounts {
		account := accounts[i]
		if account.Platform != PlatformKiro {
			continue
		}
		if kiroFreeAccountCanServeModel(ctx, settingService, &account, requestedModel) {
			freeKiro = append(freeKiro, account)
			continue
		}
		otherKiro = append(otherKiro, account)
	}

	prioritizedKiro := append(freeKiro, otherKiro...)
	kiroIndex := 0
	prioritized := make([]Account, 0, len(accounts))
	for i := range accounts {
		account := accounts[i]
		if account.Platform != PlatformKiro {
			prioritized = append(prioritized, account)
			continue
		}
		prioritized = append(prioritized, prioritizedKiro[kiroIndex])
		kiroIndex++
	}
	return prioritized
}

func hasKiroFreeCandidateForModel(ctx context.Context, settingService *SettingService, accounts []Account, requestedModel string) bool {
	requestedModel = strings.TrimSpace(requestedModel)
	if requestedModel == "" || len(accounts) == 0 {
		return false
	}
	for i := range accounts {
		if kiroFreeAccountCanServeModel(ctx, settingService, &accounts[i], requestedModel) {
			return true
		}
	}
	return false
}

func kiroFreeAccountCanServeModel(ctx context.Context, settingService *SettingService, account *Account, requestedModel string) bool {
	requestedModel = strings.TrimSpace(requestedModel)
	if requestedModel == "" || account == nil || account.Platform != PlatformKiro || !kiroAccountHasFreeSubscription(account) {
		return false
	}
	if !account.IsSchedulable() {
		return false
	}
	_, supported := settingService.KiroResolveSupportedModel(ctx, account, requestedModel)
	return supported
}

func shouldSkipKiroPaidAccountForFreeCandidate(ctx context.Context, settingService *SettingService, accounts []Account, account *Account, requestedModel string) bool {
	if account == nil || account.Platform != PlatformKiro || kiroAccountHasFreeSubscription(account) || strings.TrimSpace(requestedModel) == "" {
		return false
	}
	return hasKiroFreeCandidateForModel(ctx, settingService, accounts, requestedModel)
}

func (s *GatewayService) shouldSkipStickyKiroPaidForFreeCandidate(ctx context.Context, groupID *int64, platform string, hasForcePlatform bool, account *Account, requestedModel string) bool {
	if s == nil || account == nil || account.Platform != PlatformKiro || kiroAccountHasFreeSubscription(account) || strings.TrimSpace(requestedModel) == "" {
		return false
	}
	accounts, _, err := s.listSchedulableAccounts(ctx, groupID, platform, hasForcePlatform)
	if err != nil {
		return false
	}
	return shouldSkipKiroPaidAccountForFreeCandidate(ctx, s.settingService, accounts, account, requestedModel)
}

func (s *OpenAIGatewayService) shouldSkipKiroPaidForFreeCandidate(ctx context.Context, accounts []Account, account *Account, requestedModel string) bool {
	if s == nil {
		return false
	}
	return shouldSkipKiroPaidAccountForFreeCandidate(ctx, s.settingService, accounts, account, requestedModel)
}
