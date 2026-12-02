package service

import (
	"context"
	"time"
)

func isOpenAIDefaultAccountAdmissionEligible(account *Account, now time.Time) bool {
	return account != nil && account.IsSchedulableAt(now)
}

func isOpenAIBackendImageAccountAdmissionEligible(account *Account, now time.Time) bool {
	// Backend images use their own quota, not the account's Codex text reset.
	return isOpenAIBackendImageAccountEligibleForBinding(account, now) &&
		!account.IsChatGPTFreeFeatureExhausted("image_gen", now) &&
		!account.isRateLimitActiveForKey(openAIImageGenerationRateLimitKey)
}

func isOpenAIBackendImageAdmissionRequest(ctx context.Context, account *Account) bool {
	return OpenAIImagesEndpointFromContext(ctx) && isOpenAIBackendImageRouteAccount(account)
}

func resolveOpenAIAccountAdmissionCheck(ctx context.Context, account *Account) accountAdmissionCheck {
	if isOpenAIBackendImageAdmissionRequest(ctx, account) {
		return isOpenAIBackendImageAccountAdmissionEligible
	}
	return isOpenAIDefaultAccountAdmissionEligible
}

// AccountSlotAdmissionCheckForModel resolves the request's admission rule once.
// The returned callback checks the caller's latest account without retaining the
// selection snapshot or relying on a later request context.
func (s *OpenAIGatewayService) AccountSlotAdmissionCheckForModel(ctx context.Context, account *Account, model string) func(*Account) error {
	var accountID int64
	if account != nil {
		accountID = account.ID
	}
	check := accountAdmissionCheck(isOpenAIDefaultAccountAdmissionEligible)
	if isOpenAIBackendImageRouteAccount(account) &&
		(OpenAIImagesEndpointFromContext(ctx) || openAIImageGenerationRateLimitApplies(ctx, model, account.GetMappedModel(model))) {
		check = isOpenAIBackendImageAccountAdmissionEligible
		return func(latest *Account) error {
			return validateAccountWaitPlanSnapshot(accountID, latest, nil, check)
		}
	}
	return func(latest *Account) error {
		if !SupportsOpenAICodexCredits(latest) {
			return nil
		}
		return validateAccountWaitPlanSnapshot(accountID, latest, nil, check)
	}
}

// PrepareAccountWaitPlan attaches authoritative account-state validation to a
// plan assembled outside the scheduler, such as a WebSocket's per-turn plan.
// Existing validators already contain the selection's complete admission chain.
func (s *OpenAIGatewayService) PrepareAccountWaitPlan(plan *AccountWaitPlan) *AccountWaitPlan {
	if s == nil || plan == nil || plan.ValidateAccountForWait != nil {
		return plan
	}
	return attachAccountWaitPlanValidator(s.accountRepo, plan, isOpenAIDefaultAccountAdmissionEligible)
}

// ValidateAccountSlotAdmission rechecks admission after acquiring account and
// proxy slots, before session binding or an upstream request. Backend image
// requests retain their image-specific health and quota checks; ordinary Codex
// requests recheck the supplied account's ordinary scheduling state.
func (s *OpenAIGatewayService) ValidateAccountSlotAdmission(ctx context.Context, selected *Account) error {
	if !isOpenAIBackendImageAdmissionRequest(ctx, selected) && !SupportsOpenAICodexCredits(selected) {
		return nil
	}
	return validateAccountWaitPlanSnapshot(selected.ID, selected, nil, resolveOpenAIAccountAdmissionCheck(ctx, selected))
}
