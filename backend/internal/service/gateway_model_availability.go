package service

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	openaipkg "github.com/Wei-Shaw/sub2api/internal/pkg/openai"
)

// ModelAvailabilityDiagnosis describes whether the requested model can be
// served by any persistently eligible account in the group (active with its
// schedulable setting enabled), ignoring transient state such as rate limits,
// overload, temporary unschedulability, and runtime blocks. Handlers use this
// on the "no available accounts" error path to distinguish 404
// model_not_found from 503 service_unavailable.
type ModelAvailabilityDiagnosis struct {
	// HasAccountsInPool is true if the group has at least one persistently
	// eligible account in the scheduler-compatible platform pool (including
	// mixed Antigravity for Anthropic/Gemini and Kiro for OpenAI-compatible text).
	HasAccountsInPool bool
	// HasModelSupport is true if at least one account's configured mapping or
	// dynamic account-level inventory admits the requested model.
	HasModelSupport bool
	// HasRetiredSubscriptionModel records a ChatGPT upstream blocked by model
	// retirement, so an unsupported request can include migration guidance.
	HasRetiredSubscriptionModel bool
	// RetryAfterSeconds is the shortest known cooldown among model-capable
	// accounts, rounded up and capped by gateway.retry_after_max_seconds. Zero
	// means no recovery time could be determined, in which case handlers must
	// omit the Retry-After header rather than guess.
	RetryAfterSeconds int
}

// ModelAvailabilityDiagnoser is implemented by gateway services that can
// report whether the requested model is configured to be served by any
// account. Both *GatewayService and *OpenAIGatewayService implement this so
// handlers in either package can share a single classifier.
type ModelAvailabilityDiagnoser interface {
	DiagnoseModelAvailabilityForPlatform(
		ctx context.Context,
		groupID *int64,
		requestedModel string,
		platform string,
	) ModelAvailabilityDiagnosis
}

// DiagnoseModelAvailabilityForPlatform inspects accounts enabled for scheduling
// by persistent configuration and returns whether the requested model is
// configured to be served by any of them. The dedicated repository query
// bypasses scheduler snapshots and deliberately ignores transient rate-limit,
// overload, temporary-unschedulable, expiry, quota, and runtime-block state when
// deciding persistent eligibility; those transient cooldowns are instead
// reported as the earliest recovery time callers can turn into Retry-After.
//
// Safe to call on the error path: returns {true,true} on any internal failure
// or when the inputs preclude meaningful diagnosis (empty model, etc.), so
// callers stay on the 503 fallback branch.
func (s *GatewayService) DiagnoseModelAvailabilityForPlatform(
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
		// No model specified — cannot decide model_not_found. Caller falls back to 503.
		return ModelAvailabilityDiagnosis{HasAccountsInPool: true, HasModelSupport: true}
	}
	if strings.TrimSpace(platform) == "" {
		// Without a platform we cannot scope the lookup; bail out to the
		// 503 branch rather than make an unscoped scan.
		return ModelAvailabilityDiagnosis{HasAccountsInPool: true, HasModelSupport: true}
	}

	if s.accountRepo == nil {
		return ModelAvailabilityDiagnosis{HasAccountsInPool: true, HasModelSupport: true}
	}

	// useMixed controls the scheduler's group-scope rules; candidate platforms
	// follow the model list projection.
	useMixed := platform == PlatformAnthropic || platform == PlatformGemini
	platforms := modelListProjectionPlatforms(platform)

	queryGroupID := groupID
	includeGrouped := false
	if useMixed {
		// Preserve the generic scheduler's scope rules: an explicit group wins
		// for mixed scheduling, while group-less simple mode scans all accounts.
		if groupID == nil && s.cfg != nil && s.cfg.RunMode == config.RunModeSimple {
			includeGrouped = true
		}
	} else if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple {
		queryGroupID = nil
		includeGrouped = true
	}

	accounts, err := s.accountRepo.ListModelAvailabilityCandidates(ctx, queryGroupID, platforms, includeGrouped)
	if err != nil {
		// Conservative fallback: pretend everything is fine so the caller
		// returns 503 (we don't want to flip to 404 just because a lookup
		// hiccup'd).
		return ModelAvailabilityDiagnosis{HasAccountsInPool: true, HasModelSupport: true}
	}

	diag := ModelAvailabilityDiagnosis{}
	var earliestRecovery time.Duration
	// A supporting account with no persisted cooldown is waiting on a runtime
	// filter (quota, RPM, window cost, ...) whose recovery time is unknown, so
	// the pool-level hint must be omitted rather than inflated by a cooling peer.
	hasUncooledCandidate := false
	for i := range accounts {
		if !modelInventoryAccountMatchesScheduler(&accounts[i], platform) {
			continue
		}
		diag.HasAccountsInPool = true
		if s.isModelSupportedByAccountWithContext(ctx, &accounts[i], requestedModel) {
			diag.HasModelSupport = true
			if remaining := accountCooldownRemaining(ctx, &accounts[i], requestedModel); remaining > 0 {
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

// accountCooldownRemaining reports how long an account stays unschedulable
// because of persisted cooldown state: account-level rate limit, overload, or
// temporary unschedulability windows plus per-model rate limits. Returns 0 when
// the account is not cooling down. When several windows overlap, the latest
// end wins because the account becomes schedulable only after all of them.
func accountCooldownRemaining(ctx context.Context, account *Account, requestedModel string) time.Duration {
	if account == nil {
		return 0
	}
	remaining := account.GetModelRateLimitRemainingTimeWithContext(ctx, requestedModel)
	now := time.Now()
	for _, until := range []*time.Time{
		account.RateLimitResetAt,
		account.OverloadUntil,
		account.TempUnschedulableUntil,
	} {
		if until == nil {
			continue
		}
		if wait := until.Sub(now); wait > remaining {
			remaining = wait
		}
	}
	return remaining
}









func modelListProjectionPlatforms(platform string) []string {
	platform = strings.TrimSpace(platform)
	switch platform {
	case "":
		return nil
	case PlatformAnthropic:
		// Anthropic messages can be served by native Anthropic and mixed
		// Antigravity accounts.
		return []string{PlatformAnthropic, PlatformAntigravity}
	case PlatformGemini:
		// The generic gateway only mixes Antigravity into Gemini.
		return []string{PlatformGemini, PlatformAntigravity}
	default:
		return []string{platform}
	}
}

// GetAvailableModels returns the list of models available for a group.
// It aggregates model_mapping keys from all schedulable accounts in the group.
func (s *GatewayService) GetAvailableModels(ctx context.Context, groupID *int64, platform string) []string {
	var loadErr error
	return s.getAvailableModels(ctx, groupID, platform, &loadErr)
}

func (s *GatewayService) getModelsInventory(ctx context.Context, groupID *int64, platform string, loadErr *error, discovery bool, projection *discoveryAccountProjection) []string {
	ctx = WithAntigravityModelRequestSnapshot(ctx)
	_, restrictedInventory := s.restrictedChannelModelIDsForModelsList(ctx, groupID, platform)

	var accounts []Account
	var err error
	hasExcel := false
	hasSIWC := false
	if platform == PlatformOpenAI || platform == "" {
		accounts, err = s.listAccountsForAvailableModels(ctx, groupID, platform)
		if err != nil || len(accounts) == 0 {
			*loadErr = err
			if err == nil && platform == PlatformOpenAI {
				hasSource, sourceErr := hasOpenAISiwcInventorySource(ctx, s.accountRepo, groupID)
				*loadErr = sourceErr
				if sourceErr == nil && hasSource {
					return []string{}
				}
			}
			return nil
		}
		for i := range accounts {
			hasExcel = hasExcel || accounts[i].IsBasispointsExcelShadow()
			hasSIWC = hasSIWC || accounts[i].IsOpenAISiwc()
		}
	}
	cacheKey := modelsListCacheKey(groupID, platform)
	useModelsListCache := !discovery && platform != PlatformKiro && !restrictedInventory && !hasExcel && !hasSIWC
	if useModelsListCache && s.modelsListCache != nil {
		if cached, found := s.modelsListCache.Get(cacheKey); found {
			if models, ok := cached.([]string); ok {
				modelsListCacheHitTotal.Add(1)
				return cloneStringSlice(models)
			}
		}
	}
	if !discovery {
		modelsListCacheMissTotal.Add(1)
	}

	if accounts == nil {
		accounts, err = s.listAccountsForAvailableModels(ctx, groupID, platform)
		if err != nil || len(accounts) == 0 {
			*loadErr = err
			return nil
		}
	}
	for i := range accounts {
		if accounts[i].Platform == PlatformAntigravity {
			// Settings-backed catalogs must not outlive the current request.
			useModelsListCache = false
			break
		}
	}
	// Excel settings and parent plans are authoritative on every request.
	accounts = s.projectModelInventoryAccounts(ctx, accounts)

	// Filter by external interface compatibility if specified.
	if platform != "" {
		capability := AccountInterfaceCapabilityText
		useMixed := platform == PlatformAnthropic || platform == PlatformGemini
		filtered := make([]Account, 0, len(accounts))
		for i := range accounts {
			if accountCanContributeModelInventory(&accounts[i], platform, capability, useMixed) {
				filtered = append(filtered, accounts[i])
			}
		}
		accounts = filtered
	}

	if projection != nil {
		projected := make([]Account, 0, len(accounts))
		for i := range accounts {
			isAntigravity := accounts[i].Platform == PlatformAntigravity
			if (projection.nativeOnly && isAntigravity) || (projection.antigravityOnly && !isAntigravity) {
				continue
			}
			projected = append(projected, accounts[i])
		}
		accounts = projected
		projection.hasSources = len(accounts) > 0
		if len(accounts) == 0 {
			return nil
		}
	}

	if onlySIWCDiscoveryAccounts(accounts) {
		models := make([]string, 0)
		seen := make(map[string]bool)
		for i := range accounts {
			for _, model := range OpenAISiwcConfiguredModelIDs(&accounts[i]) {
				if !seen[model] {
					seen[model] = true
					models = append(models, model)
				}
			}
		}
		return s.filterAvailableModelsByChannelRestriction(ctx, groupID, platform, models, accounts)
	}

	// Every Antigravity inventory surface uses the same effective account catalog.
	accounts, err = hydrateAntigravitySchedulingAccounts(ctx, s.settingService, accounts)
	if err != nil {
		*loadErr = err
		return nil
	}
	agModels := make(map[int][]string)
	independentSources := 0
	var directoryErr error
	for i := range accounts {
		if accounts[i].Platform != PlatformAntigravity {
			independentSources++
			continue
		}
		agModels[i], err = AntigravityDiscoveryModelIDs(ctx, s.settingService, &accounts[i], platform)
		if err != nil {
			if directoryErr == nil {
				directoryErr = err
			}
			agModels[i] = []string{}
			continue
		}
		independentSources++
	}
	if independentSources == 0 && directoryErr != nil {
		*loadErr = directoryErr
		return nil
	}

	if restrictedInventory {
		modelSet := make(map[string]struct{})
		for i := range accounts {
			var modelIDs []string
			if projected, ok := agModels[i]; ok {
				modelIDs = projected
			} else if platform == PlatformGemini && accounts[i].Platform == PlatformAntigravity {
				// The shared admin catalog contains defaults only for Antigravity;
				// gateway inventory must include the account's effective aliases.
				for model := range accounts[i].GetModelMapping() {
					modelIDs = append(modelIDs, model)
				}
			} else {
				modelIDs = AccountAvailableModelIDs(ctx, s.settingService, &accounts[i])
			}
			_, catalogProjected := agModels[i]
			for _, model := range modelIDs {
				model = strings.TrimSpace(model)
				// Antigravity IDs already passed protocol filtering on their catalog
				// snapshot. Do not re-resolve them using the transport-only account.
				if model != "" && (catalogProjected || accountModelCanContributeInventory(&accounts[i], platform, model)) {
					modelSet[model] = struct{}{}
				}
			}
		}
		models := make([]string, 0, len(modelSet))
		for model := range modelSet {
			models = append(models, model)
		}
		sort.Strings(models)
		models = s.filterAvailableModelsByChannelRestriction(ctx, groupID, platform, models, accounts)
		if platform == PlatformOpenAI {
			models = filterRetiredOpenAIModelIDs(accounts, models)
			if len(models) == 0 {
				return models
			}
		}
		return cloneStringSlice(models)
	}

	if platform == PlatformKiro {
		models := s.kiroAvailableModelsForAccounts(ctx, accounts)
		if len(models) > 0 {
			models = s.filterAvailableModelsByChannelRestriction(ctx, groupID, platform, models, accounts)
			return cloneStringSlice(models)
		}
	}

	modelSet := make(map[string]struct{})
	hasAnyMapping := hasExcel
	passthroughDefaultSet := make(map[string]struct{})
	passthroughDefaults := make([]string, 0)
	addPassthroughDefaults := func(defaults []string) {
		for _, model := range defaults {
			if _, exists := passthroughDefaultSet[model]; exists {
				continue
			}
			passthroughDefaultSet[model] = struct{}{}
			passthroughDefaults = append(passthroughDefaults, model)
		}
	}

	openAIModelIDsForAccount := s.openAIModelIDsForAvailableModelsRequest(ctx)
	for i, acc := range accounts {
		if acc.IsOpenAISiwc() {
			hasAnyMapping = true
			for _, model := range OpenAISiwcConfiguredModelIDs(&acc) {
				modelSet[model] = struct{}{}
			}
			continue
		}
		if projected, ok := agModels[i]; ok {
			hasAnyMapping = true
			for _, id := range projected {
				modelSet[id] = struct{}{}
			}
			continue
		}
		if discovery && len(agModels) > 0 && len(acc.GetModelMapping()) == 0 && (acc.Platform == PlatformGemini || acc.Platform == PlatformAnthropic) {
			addPassthroughDefaults(AccountAvailableModelIDs(ctx, s.settingService, &acc))
			continue
		}
		decision := s.appendDefaultModelInventoryForAccount(ctx, platform, acc, addPassthroughDefaults, openAIModelIDsForAccount)
		if decision.skipMapping {
			continue
		}

		mapping := acc.GetModelMapping()
		if len(mapping) > 0 {
			hasAnyMapping = true
			for model := range mapping {
				if accountModelCanContributeInventory(&acc, platform, model) {
					modelSet[model] = struct{}{}
				}
			}
		}
	}

	// If no account has model_mapping, OpenAI passthrough/controlled OAuth groups
	// fall back to defaults; other platforms keep the handler-level fallback.
	if !hasAnyMapping {
		if platform == PlatformKiro && len(accounts) > 0 {
			models := s.kiroAvailableModelsForAccounts(ctx, accounts)
			if len(models) > 0 {
				models = s.filterAvailableModelsByChannelRestriction(ctx, groupID, platform, models, accounts)
				return cloneStringSlice(models)
			}
		}
		if len(passthroughDefaults) > 0 {
			models := cloneStringSlice(passthroughDefaults)
			models = s.filterAvailableModelsByChannelRestriction(ctx, groupID, platform, models, accounts)
			if platform == PlatformOpenAI {
				models = filterRetiredOpenAIModelIDs(accounts, models)
				if len(models) == 0 {
					return models
				}
			}
			if useModelsListCache && s.modelsListCache != nil {
				s.modelsListCache.Set(cacheKey, cloneStringSlice(models), s.modelsListCacheTTL)
				modelsListCacheStoreTotal.Add(1)
			}
			return models
		}
		if platform == PlatformOpenAI {
			models := filterRetiredOpenAIModelIDs(accounts, openaipkg.DefaultModelIDs())
			if len(models) != len(openaipkg.DefaultModels) {
				return models
			}
		}
		if useModelsListCache && s.modelsListCache != nil {
			s.modelsListCache.Set(cacheKey, []string(nil), s.modelsListCacheTTL)
			modelsListCacheStoreTotal.Add(1)
		}
		return nil
	}

	for _, model := range passthroughDefaults {
		modelSet[model] = struct{}{}
	}

	models := make([]string, 0, len(modelSet))
	for model := range modelSet {
		models = append(models, model)
	}
	sort.Strings(models)
	models = s.filterAvailableModelsByChannelRestriction(ctx, groupID, platform, models, accounts)
	if platform == PlatformOpenAI {
		models = filterRetiredOpenAIModelIDs(accounts, models)
		// Preserve an authoritative empty catalog instead of caching nil and
		// allowing listing callers to resurrect retired defaults.
		if len(models) == 0 {
			return models
		}
	}

	if useModelsListCache && s.modelsListCache != nil {
		s.modelsListCache.Set(cacheKey, cloneStringSlice(models), s.modelsListCacheTTL)
		modelsListCacheStoreTotal.Add(1)
	}
	return cloneStringSlice(models)
}
