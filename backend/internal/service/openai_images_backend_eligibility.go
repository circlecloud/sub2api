package service

import "time"

func isOpenAIBackendImageAccountEligible(account *Account, now time.Time) bool {
	return isOpenAIBackendImageAccountEligibleWithRateLimit(account, now, false)
}

func isOpenAIBackendImageAccountEligibleForBinding(account *Account, now time.Time) bool {
	return isOpenAIBackendImageAccountEligibleWithRateLimit(account, now, true)
}

func isOpenAIBackendImageAccountEligibleWithRateLimit(account *Account, now time.Time, ignoreRateLimit bool) bool {
	if !isOpenAIWebBackendRouteAccount(account) {
		return false
	}
	if !account.IsOpenAIWebBackendEnabled() {
		return false
	}
	if !account.IsActive() || !account.Schedulable {
		return false
	}
	if now.IsZero() {
		now = time.Now()
	}
	if account.AutoPauseOnExpired && account.ExpiresAt != nil && !now.Before(*account.ExpiresAt) {
		return false
	}
	if account.OverloadUntil != nil && now.Before(*account.OverloadUntil) {
		return false
	}
	if account.TempUnschedulableUntil != nil && now.Before(*account.TempUnschedulableUntil) {
		return false
	}
	_ = ignoreRateLimit
	return true
}

func isOpenAIWebBackendRouteAccount(account *Account) bool {
	return account != nil && !account.IsBasispointsExcelShadow() && account.IsOpenAIOAuth() && account.ResolveOpenAIWebBackendRoute() == OpenAIWebBackendRoute
}

func isOpenAIBackendImageRouteAccount(account *Account) bool {
	return isOpenAIWebBackendRouteAccount(account)
}

func isOpenAIBackendImageScheduleRequest(req OpenAIAccountScheduleRequest) bool {
	if req.RequireOpenAIWebBackendEnabled {
		return false
	}
	if req.RequireOpenAIImagesBackendEnabled {
		return true
	}
	return req.RequiredImageCapability == OpenAIImagesCapabilityBasic && req.IgnoreRateLimitForBackendImages
}

func isOpenAILoginScheduleCompatible(account *Account, req OpenAIAccountScheduleRequest, now time.Time) bool {
	if account == nil || !account.IsOpenAIBackendImageLogin() {
		return true
	}
	if req.ImageRequirements != nil {
		plan, reason := EvaluateOpenAIImageAccount(req.ImageRequirements, account)
		return reason == "" && plan.Upstream == OpenAIImageProtocolBackend && isOpenAIBackendImageAccountEligibleForBinding(account, now)
	}
	if IsOpenAIChatGPTCodexAccount(account) && !req.RequireOpenAIWebBackendEnabled && !isOpenAIBackendImageScheduleRequest(req) {
		return true
	}
	if req.RequireOpenAIWebBackendEnabled {
		return isOpenAIWebBackendAccountEligible(account, now)
	}
	if !isOpenAIBackendImageScheduleRequest(req) {
		return false
	}
	if req.RequiredImageCapability == OpenAIImagesCapabilityNative {
		return false
	}
	return isOpenAIBackendImageAccountEligibleForBinding(account, now)
}
