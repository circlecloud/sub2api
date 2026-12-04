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
	for i := range projected {
		accounts[i] = *projected[i]
	}
	accounts, err = projectSIWCModels(ctx, s.accountRepo, s.settingService, accounts)
	if err != nil {
		return ModelAvailabilityDiagnosis{HasAccountsInPool: true, HasModelSupport: true}
	}
	accounts, err = hydrateAntigravityModelAccounts(WithAntigravityModelRequestSnapshot(ctx), s.settingService, accounts)
	if err != nil {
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
		if s.modelInventoryAccountSupports(ctx, &accounts[i], requestedModel) {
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

func (s *GatewayService) modelInventoryAccountSupports(ctx context.Context, account *Account, model string) bool {
	if account != nil && account.IsBasispointsExcelShadow() {
		_, err := resolveExcelUpstreamModel(account, model)
		return err == nil
	}
	return s.isModelSupportedByAccountWithContext(ctx, account, model)
}

func (s *GatewayService) filterAvailableModelsByChannelRestriction(ctx context.Context, groupID *int64, platform string, models []string, accounts []Account) []string {
	if s == nil || s.channelService == nil || groupID == nil || len(models) == 0 {
		return models
	}
	ch, err := s.channelService.GetChannelForGroup(ctx, *groupID)
	if err != nil || ch == nil || !ch.RestrictModels {
		return models
	}

	allowed := make([]string, 0, len(models))
	for _, model := range models {
		model = strings.TrimSpace(model)
		if model == "" {
			continue
		}
		source := ch.BillingModelSource
		if source == "" {
			source = BillingModelSourceChannelMapped
		}
		switch source {
		case BillingModelSourceRequested:
			if !s.channelService.IsModelRestricted(ctx, *groupID, model) {
				allowed = append(allowed, model)
			}
		case BillingModelSourceUpstream:
			if s.availableModelAllowedByUpstreamChannel(ctx, *groupID, model, accounts) {
				allowed = append(allowed, model)
			}
		default:
			mapping := s.channelService.ResolveChannelMapping(ctx, *groupID, model)
			billingModel := strings.TrimSpace(mapping.MappedModel)
			if billingModel == "" {
				billingModel = model
			}
			if !s.channelService.IsModelRestricted(ctx, *groupID, billingModel) {
				allowed = append(allowed, model)
			}
		}
	}
	return allowed
}

func (s *GatewayService) availableModelAllowedByUpstreamChannel(ctx context.Context, groupID int64, requestedModel string, accounts []Account) bool {
	for i := range accounts {
		account := &accounts[i]
		if account.IsOpenAISiwc() && (account.siwcModelProjection == nil || !account.siwcModelProjection.schedulable) {
			continue
		}
		if !s.modelInventoryAccountSupports(ctx, account, requestedModel) {
			continue
		}
		upstreamModel := strings.TrimSpace(resolveAccountUpstreamModel(account, requestedModel))
		if upstreamModel == "" {
			continue
		}
		if !s.channelService.IsModelRestricted(ctx, groupID, upstreamModel) {
			return true
		}
	}
	return false
}

func (s *GatewayService) restrictedChannelModelIDsForModelsList(ctx context.Context, groupID *int64, platform string) ([]string, bool) {
	if s == nil || s.channelService == nil || groupID == nil {
		return nil, false
	}
	ch, err := s.channelService.GetChannelForGroup(ctx, *groupID)
	if err != nil || ch == nil || !ch.RestrictModels {
		return nil, false
	}
	effectivePlatform := strings.TrimSpace(platform)
	if effectivePlatform == "" {
		effectivePlatform = strings.TrimSpace(s.channelService.GetGroupPlatform(ctx, *groupID))
	}
	ids := make([]string, 0)
	seen := make(map[string]struct{})
	for _, model := range ch.SupportedModels() {
		if effectivePlatform != "" && model.Platform != effectivePlatform {
			continue
		}
		id := strings.TrimSpace(model.Name)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids, true
}

// HasRestrictedChannelModelInventory reports whether /models must avoid an
// unrestricted platform fallback for the group.
func (s *GatewayService) HasRestrictedChannelModelInventory(ctx context.Context, groupID *int64, platform string) bool {
	_, restricted := s.restrictedChannelModelIDsForModelsList(ctx, groupID, platform)
	return restricted
}

func (s *GatewayService) kiroAvailableModelsForAccounts(ctx context.Context, accounts []Account) []string {
	if len(accounts) == 0 {
		return nil
	}
	ids := make([]string, 0)
	seen := make(map[string]struct{})
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	for i := range accounts {
		account := &accounts[i]
		if account.Platform != PlatformKiro {
			continue
		}
		for _, id := range AccountAvailableModelIDs(ctx, s.settingService, account) {
			add(id)
		}
	}
	return ids
}

// ProjectAccountsForModelInventory resolves Excel parent tiers without applying
// transient scheduler health. Results are request-local and must never be persisted.
func ProjectAccountsForModelInventory(ctx context.Context, settings *SettingService, accounts []*Account, loadParent func(context.Context, int64) (*Account, error)) []*Account {
	out := make([]*Account, 0, len(accounts))
	parents := make(map[int64]*Account)
	for _, account := range accounts {
		if account == nil || !account.IsBasispointsExcelShadow() {
			out = append(out, account)
			continue
		}
		id := *account.ParentAccountID
		parent, found := parents[id]
		if !found {
			if loadParent != nil {
				var err error
				parent, err = loadParent(ctx, id)
				if err != nil {
					parent = nil
				}
			}
			parents[id] = parent
		}
		projected, err := ComposeExcelShadowRuntimeAccount(account, parent)
		if err != nil {
			closed := *account
			closed.Credentials = nil
			closed.modelMappingCache = nil
			closed.modelMappingCacheReady = false
			closed.excelParentResolved = false
			projected = &closed
		}
		out = append(out, hydrateExcelModelDefaults(ctx, settings, projected))
	}
	return out
}

func (s *GatewayService) projectModelInventoryAccounts(ctx context.Context, accounts []Account) []Account {
	pointers := make([]*Account, len(accounts))
	for i := range accounts {
		pointers[i] = &accounts[i]
	}
	projected := ProjectAccountsForModelInventory(ctx, s.settingService, pointers, s.accountRepo.GetByID)
	out := make([]Account, 0, len(projected))
	for _, account := range projected {
		if account != nil {
			out = append(out, *account)
		}
	}
	return out
}

type accountModelsListProjectionRepository interface {
	ListSchedulableModelProjection(ctx context.Context, platforms []string) ([]Account, error)
	ListSchedulableModelProjectionByGroupID(ctx context.Context, groupID int64, platforms []string) ([]Account, error)
}

func (s *GatewayService) listAccountsForAvailableModels(ctx context.Context, groupID *int64, platform string) ([]Account, error) {
	if s == nil || s.accountRepo == nil {
		return nil, nil
	}
	platforms := modelListProjectionPlatforms(platform)
	if reader, ok := s.accountRepo.(accountModelsListProjectionRepository); ok {
		if groupID != nil {
			return reader.ListSchedulableModelProjectionByGroupID(ctx, *groupID, platforms)
		}
		return reader.ListSchedulableModelProjection(ctx, platforms)
	}
	if groupID != nil {
		return s.accountRepo.ListSchedulableByGroupID(ctx, *groupID)
	}
	return s.accountRepo.ListSchedulable(ctx)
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

// GetAvailableModelsWithError distinguishes an empty raw capability inventory
// from a failed repository lookup. Discovery uses its separate projection.
func (s *GatewayService) GetAvailableModelsWithError(ctx context.Context, groupID *int64, platform string) ([]string, error) {
	if s != nil && s.channelService != nil && groupID != nil {
		if _, err := s.channelService.GetChannelForGroup(ctx, *groupID); err != nil {
			return nil, err
		}
	}
	var loadErr error
	models := s.getAvailableModels(ctx, groupID, platform, &loadErr)
	return models, loadErr
}

// GetDiscoveryModelsWithError reads an uncached listing projection. Routing callers
// continue using GetAvailableModels and its independent raw inventory cache.
// A non-nil empty result is authoritative and must not trigger static defaults.
func (s *GatewayService) GetDiscoveryModelsWithError(ctx context.Context, groupID *int64, platform string) ([]string, error) {
	if s != nil && s.channelService != nil && groupID != nil {
		if _, err := s.channelService.GetChannelForGroup(ctx, *groupID); err != nil {
			return nil, err
		}
	}
	var loadErr error
	models := s.getModelsInventory(ctx, groupID, platform, &loadErr, true, nil)
	return models, loadErr
}

// GetNonAntigravityDiscoveryModelsWithError identifies the independent sources
// that retain legacy allowlist expansion. It never reads the raw inventory cache.
func (s *GatewayService) GetNonAntigravityDiscoveryModelsWithError(ctx context.Context, groupID *int64, platform string) ([]string, bool, error) {
	if s != nil && s.channelService != nil && groupID != nil {
		if _, err := s.channelService.GetChannelForGroup(ctx, *groupID); err != nil {
			return nil, false, err
		}
	}
	var loadErr error
	projection := &discoveryAccountProjection{nativeOnly: true}
	models := s.getModelsInventory(ctx, groupID, platform, &loadErr, true, projection)
	return models, projection.hasSources, loadErr
}

// GetAntigravityDiscoveryModelsWithError retains the exact AG contribution for
// permission projection without changing native sources or runtime inventories.
func (s *GatewayService) GetAntigravityDiscoveryModelsWithError(ctx context.Context, groupID *int64, platform string) ([]string, bool, error) {
	if s != nil && s.channelService != nil && groupID != nil {
		if _, err := s.channelService.GetChannelForGroup(ctx, *groupID); err != nil {
			return nil, false, err
		}
	}
	var loadErr error
	projection := &discoveryAccountProjection{antigravityOnly: true}
	models := s.getModelsInventory(ctx, groupID, platform, &loadErr, true, projection)
	return models, projection.hasSources, loadErr
}

type discoveryAccountProjection struct {
	nativeOnly      bool
	antigravityOnly bool
	hasSources      bool
}

// FilterDiscoveryGroupModelIDs permits legacy alias materialization only from
// independent native/fixed-route sources. Antigravity contributions remain exact
// concrete directory IDs even when group permissions normalize case or thinking.
func FilterDiscoveryGroupModelIDs(allowlist GroupModelAllowlist, source, legacySources, antigravitySources []string) []string {
	if !allowlist.Enabled {
		return source
	}
	available := make(map[string]bool, len(source))
	for _, id := range source {
		available[id] = true
	}
	seen := make(map[string]bool)
	out := make([]string, 0, len(source))
	add := func(id string) {
		key := strings.ToLower(id)
		if !seen[key] {
			seen[key] = true
			out = append(out, id)
		}
	}
	for _, entry := range allowlist.Models {
		permission := GroupModelAllowlist{Enabled: true, Models: []string{entry}}
		legacyAllowed := make(map[string]bool)
		for _, id := range permission.FilterForListing(legacySources) {
			legacyAllowed[id] = true
		}
		for _, id := range permission.FilterForListing(source) {
			if legacyAllowed[id] {
				add(id)
			}
		}
		for _, id := range antigravitySources {
			if available[id] && permission.Allows(id) {
				add(id)
			}
		}
	}
	return out
}

// DiscoveryFallbackModels preserves native fallback contracts without adding a
// native static catalogue on behalf of an Antigravity-only mixed source.
func (s *GatewayService) DiscoveryFallbackModels(ctx context.Context, groupID *int64, platform string, fallback []string) ([]string, error) {
	if platform != PlatformAnthropic {
		return fallback, nil
	}
	accounts, err := s.listAccountsForAvailableModels(ctx, groupID, platform)
	if err != nil {
		return nil, err
	}
	hasAntigravity := false
	for i := range accounts {
		if !accountCanContributeModelInventory(&accounts[i], platform, AccountInterfaceCapabilityText, true) {
			continue
		}
		if accounts[i].Platform != PlatformAntigravity {
			return fallback, nil
		}
		hasAntigravity = true
	}
	if hasAntigravity {
		return nil, nil
	}
	return fallback, nil
}

func (s *GatewayService) getAvailableModels(ctx context.Context, groupID *int64, platform string, loadErr *error) []string {
	return s.getModelsInventory(ctx, groupID, platform, loadErr, false, nil)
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
	// Tier settings and parent plans are authoritative on every request.
	accounts = s.projectModelInventoryAccounts(ctx, accounts)
	accounts, _ = projectSIWCModels(ctx, s.accountRepo, s.settingService, accounts)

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
			for _, model := range siwcInventoryModelIDs(&accounts[i]) {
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
			} else if accounts[i].IsOpenAISiwc() {
				modelIDs = siwcInventoryModelIDs(&accounts[i])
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
			for _, model := range siwcInventoryModelIDs(&acc) {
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

type accountModelInventoryDecision struct {
	skipMapping bool
}

// accountModelCanContributeInventory checks the effective upstream model, not
// the public alias: Gemini endpoints must not advertise Antigravity Claude models.
// Other platforms retain their existing inventory contracts.
func accountModelCanContributeInventory(account *Account, interfacePlatform, model string) bool {
	if account == nil {
		return false
	}
	if account.IsOpenAISiwc() {
		return openAISiwcConfiguredModelSupported(account, model)
	}
	if interfacePlatform == PlatformGemini && account.UsesAntigravityIDE() {
		return antigravityIDECanContributeGeminiModel(account, model)
	}
	if interfacePlatform == PlatformGemini && account.Platform == PlatformAntigravity {
		return isAntigravityGeminiModel(mapAntigravityModel(account, model))
	}
	return true
}

func accountCanContributeModelInventory(account *Account, interfacePlatform string, capability AccountInterfaceCapability, useMixed bool) bool {
	if account == nil || !modelInventoryAccountMatchesScheduler(account, interfacePlatform) {
		return false
	}
	if strings.TrimSpace(interfacePlatform) == PlatformOpenAI &&
		(account.IsOpenAIFireFly() || IsOpenAIWebAccount(account)) {
		// Web/image-backend accounts do not serve the generic text capability used by
		// /models aggregation, but still contribute their configured model inventory.
		return true
	}
	return AccountCanServeInterface(account, interfacePlatform, capability, useMixed)
}

func modelInventoryAccountMatchesScheduler(account *Account, interfacePlatform string) bool {
	if account == nil {
		return false
	}
	interfacePlatform = strings.TrimSpace(interfacePlatform)
	switch interfacePlatform {
	case PlatformAnthropic:
		return account.Platform == PlatformAnthropic ||
			(account.Platform == PlatformAntigravity && account.IsMixedSchedulingEnabled())
	case PlatformGemini:
		return account.Platform == PlatformGemini ||
			(account.Platform == PlatformAntigravity && account.IsMixedSchedulingEnabled())
	default:
		return account.Platform == interfacePlatform
	}
}

func (s *GatewayService) appendDefaultModelInventoryForAccount(ctx context.Context, interfacePlatform string, acc Account, add func([]string), openAIModelIDsForAccount func(*Account) []string) accountModelInventoryDecision {
	decision := accountModelInventoryDecision{}
	if acc.IsOpenAISiwc() {
		add(siwcInventoryModelIDs(&acc))
		decision.skipMapping = true
		return decision
	}
	if acc.IsBasispointsExcelShadow() {
		add(AccountAvailableModelIDs(ctx, s.settingService, &acc))
		decision.skipMapping = true
		return decision
	}
	if interfacePlatform != PlatformOpenAI || acc.Platform != PlatformOpenAI {
		return decision
	}
	mapping := acc.GetModelMapping()
	if acc.IsOpenAIFireFly() {
		add(AccountAvailableModelIDs(ctx, s.settingService, &acc))
		decision.skipMapping = true
		return decision
	}
	if isOpenAIBackendOnlyWebAccount(&acc) {
		add(AccountAvailableModelIDs(ctx, s.settingService, &acc))
		decision.skipMapping = true
		return decision
	}
	// Passthrough accounts contribute defaults independently of stale mappings;
	// ordinary account mappings and specialized inventories remain unchanged.
	if acc.IsOpenAIPassthroughEnabled() && !acc.IsOpenAIPassthroughModelFilterEnabled() {
		s.appendOpenAIDefaultModelInventory(ctx, acc, add, openAIModelIDsForAccount)
		decision.skipMapping = true
		return decision
	}
	if len(mapping) == 0 {
		s.appendOpenAIDefaultModelInventory(ctx, acc, add, openAIModelIDsForAccount)
		decision.skipMapping = true
	}
	return decision
}

func (s *GatewayService) appendOpenAIDefaultModelInventory(ctx context.Context, acc Account, add func([]string), openAIModelIDsForAccount func(*Account) []string) {
	if add == nil {
		return
	}
	if acc.IsOpenAISiwc() {
		add(siwcInventoryModelIDs(&acc))
		return
	}
	if IsOpenAIModelListAccount(&acc) {
		if openAIModelIDsForAccount == nil {
			var settingService *SettingService
			if s != nil {
				settingService = s.settingService
			}
			openAIModelIDsForAccount = func(account *Account) []string {
				return settingService.OpenAIModelIDsForAccount(ctx, account)
			}
		}
		add(openAIModelIDsForAccount(&acc))
		return
	}
	add(openaipkg.DefaultModelIDs())
}

func (s *GatewayService) openAIModelIDsForAvailableModelsRequest(ctx context.Context) func(*Account) []string {
	var settingService *SettingService
	if s != nil {
		settingService = s.settingService
	}
	return settingService.openAIModelIDsForAccountRequestSnapshot(ctx)
}

func (s *GatewayService) IsModelAvailableInGroup(ctx context.Context, group *Group, requestedModel string) bool {
	ctx = WithAntigravityModelRequestSnapshot(ctx)
	requestedModel = strings.TrimSpace(requestedModel)
	if s == nil || group == nil || group.ID <= 0 || requestedModel == "" {
		return false
	}
	groupID := group.ID
	cacheKey := modelsAvailabilitySetCacheKey(&groupID, group.Platform)
	useModelsListCache := group.Platform != PlatformKiro && group.Platform != PlatformOpenAI && group.Platform != "" &&
		!s.HasRestrictedChannelModelInventory(ctx, &groupID, group.Platform)
	if useModelsListCache && s.modelsListCache != nil {
		if cached, found := s.modelsListCache.Get(cacheKey); found {
			if modelSet, ok := cached.(map[string]struct{}); ok {
				_, exists := modelSet[requestedModel]
				return exists
			}
		}
	}
	modelSet := make(map[string]struct{})
	for _, model := range s.GetAvailableModels(ctx, &groupID, group.Platform) {
		model = strings.TrimSpace(model)
		if model == "" {
			continue
		}
		modelSet[model] = struct{}{}
	}
	if useModelsListCache && s.modelsListCache != nil {
		// Only cache the membership set when the source inventory was cacheable.
		// Antigravity-backed inventories deliberately leave no shared list entry.
		if _, cacheable := s.modelsListCache.Get(modelsListCacheKey(&groupID, group.Platform)); cacheable {
			s.modelsListCache.Set(cacheKey, modelSet, s.modelsListCacheTTL)
		}
	}
	_, exists := modelSet[requestedModel]
	return exists
}

func (s *GatewayService) SelectFirstRouteGroupSupportingModel(ctx context.Context, groups []*Group, requestedModel string) *Group {
	ctx = WithAntigravityModelRequestSnapshot(ctx)
	requestedModel = strings.TrimSpace(requestedModel)
	if requestedModel == "" || len(groups) == 0 {
		return nil
	}
	for _, group := range groups {
		if s.IsModelAvailableInGroup(ctx, group, requestedModel) {
			return group
		}
	}
	return nil
}

func (s *GatewayService) GetAvailableModelsForRouteGroups(ctx context.Context, groups []*Group) []string {
	ctx = WithAntigravityModelRequestSnapshot(ctx)
	if len(groups) == 0 {
		return nil
	}
	seen := make(map[string]struct{})
	var models []string
	for _, group := range groups {
		if group == nil || group.ID <= 0 {
			continue
		}
		groupID := group.ID
		groupModels := s.GetAvailableModels(ctx, &groupID, group.Platform)
		if groupModels != nil && models == nil {
			models = make([]string, 0)
		}
		for _, model := range groupModels {
			if _, ok := seen[model]; ok {
				continue
			}
			seen[model] = struct{}{}
			models = append(models, model)
		}
	}
	return models
}
