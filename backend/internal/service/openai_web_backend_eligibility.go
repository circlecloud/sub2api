package service

import "time"

func isOpenAIWebBackendAccountEligible(account *Account, now time.Time) bool {
	if account == nil || !account.IsOpenAIWebBackendEnabled() {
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
	return true
}
