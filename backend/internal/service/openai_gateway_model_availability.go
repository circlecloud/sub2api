package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
)

// DiagnoseModelAvailabilityForPlatform reports whether the requested model
// is configured to be served by any persistently eligible OpenAI-compatible
// account in the group for the given platform (e.g. PlatformOpenAI,
// PlatformGrok, PlatformKiro). The platform scopes the candidate pool using
// the same platform eligibility as scheduling, with each concrete target
// using its own account pool.
// The query bypasses scheduler snapshots and ignores transient runtime state.
//
// Safe to call on the error path: returns {true,true} on any internal
// failure or when the inputs preclude meaningful diagnosis (empty model,
// nil service), so callers stay on the 503 fallback branch.
func (s *OpenAIGatewayService) DiagnoseModelAvailabilityForPlatform(
	ctx context.Context,
	groupID *int64,
	requestedModel string,
	platform string,
) ModelAvailabilityDiagnosis {
	if s == nil {
		return ModelAvailabilityDiagnosis{HasAccountsInPool: true, HasModelSupport: true}
	}
	requestedModel = strings.TrimSpace(requestedModel)
	if requestedModel == "" {
		return ModelAvailabilityDiagnosis{HasAccountsInPool: true, HasModelSupport: true}
	}
	if s.accountRepo == nil {
		return ModelAvailabilityDiagnosis{HasAccountsInPool: true, HasModelSupport: true}
	}

	ctx = withOpenAIModelListRequestSnapshot(ctx)
	platform = NormalizeOpenAICompatiblePlatform(platform)
	queryGroupID := groupID
	includeGrouped := false
	if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple {
		queryGroupID = nil
		includeGrouped = true
	}
	accounts, err := s.accountRepo.ListModelAvailabilityCandidates(
		ctx,
		queryGroupID,
		openAIModelAvailabilityCandidatePlatforms(platform),
		includeGrouped,
	)
	if err != nil {
		// Conservative fallback so the caller keeps returning 503; we do not
		// want a transient lookup failure to flip into 404 model_not_found.
		return ModelAvailabilityDiagnosis{HasAccountsInPool: true, HasModelSupport: true}
	}

	accounts, err = projectSIWCModels(ctx, s.accountRepo, s.settingService, accounts)
	if err != nil {
		return ModelAvailabilityDiagnosis{HasAccountsInPool: true, HasModelSupport: true}
	}

	// Excel shadows only expose their inherited model defaults after parent
	// projection; a transient parent read failure stays on the 503 branch.
	pointers := make([]*Account, len(accounts))
	for i := range accounts {
		pointers[i] = &accounts[i]
	}
	parentReadFailed := false
	projected := ProjectAccountsForModelInventory(ctx, s.settingService, pointers, func(ctx context.Context, id int64) (*Account, error) {
		parent, err := s.accountRepo.GetByID(ctx, id)
		if err != nil && !errors.Is(err, ErrAccountNotFound) {
			parentReadFailed = true
		}
		return parent, err
	})
	if parentReadFailed {
		return ModelAvailabilityDiagnosis{HasAccountsInPool: true, HasModelSupport: true}
	}

	diag := ModelAvailabilityDiagnosis{}
	var earliestRecovery time.Duration
	// A supporting account with no persisted cooldown is waiting on a runtime
	// filter (quota, RPM, window cost, ...) whose recovery time is unknown, so
	// the pool-level hint must be omitted rather than inflated by a cooling peer.
	hasUncooledCandidate := false
	for _, account := range projected {
		if account == nil {
			continue
		}
		if !isOpenAICompatibleAccountPlatformEligible(account, platform) {
			continue
		}
		diag.HasAccountsInPool = true
		if isRetiredOpenAISubscriptionModel(account, resolveOpenAIAccountUpstreamModelForRequest(account, requestedModel, false)) {
			diag.HasRetiredSubscriptionModel = true
		}
		// Keep persistent model support and subscription retirement aligned
		// with scheduling. Transient limits, endpoint capability and
		// request-scoped image admission remain outside this 404-vs-503 diagnostic.
		if (account.Platform == PlatformKiro || supportsOpenAIRequestModel(account, requestedModel, false)) &&
			isOpenAIAccountPersistentModelCompatible(ctx, account, requestedModel, false, s.settingService) {
			diag.HasModelSupport = true
			if remaining := accountCooldownRemaining(ctx, account, requestedModel); remaining > 0 {
				if earliestRecovery == 0 || remaining < earliestRecovery {
					earliestRecovery = remaining
				}
			} else {
				hasUncooledCandidate = true
			}
		}
	}
	if hasUncooledCandidate {
		earliestRecovery = 0
	}
	diag.RetryAfterSeconds = ceilRetryAfterSeconds(earliestRecovery, DownstreamRetryAfterMaxSeconds(s.cfg))
	return diag
}

func openAIModelAvailabilityCandidatePlatforms(platform string) []string {
	platform = NormalizeOpenAICompatiblePlatform(platform)
	return []string{platform}
}
