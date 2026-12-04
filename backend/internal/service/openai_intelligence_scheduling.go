package service

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/lmdetector"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
)

// IntelligenceAccountTarget is shared by probing, scheduling and admin projection.
// Execution resolution pins Excel runtime and credentials in one preparation step.
type IntelligenceAccountTarget struct {
	Target            IntelligenceTarget
	Rule              OpenAIIntelligenceDetectionRule
	Account           *Account
	RequireCompact    bool
	Conflict          bool
	Enforce           bool
	UnsupportedReason string
	LMBank            *lmdetector.Snapshot
	request           *intelligenceRequestSnapshot
	linked            *intelligenceLinkedGroup
}

func intelligenceAccountIdentity(account *Account) string {
	if account == nil {
		return ""
	}
	var responsesAPI *bool
	if account.Platform == PlatformOpenAI && account.Type == AccountTypeAPIKey {
		useResponses := openai_compat.ShouldUseResponsesAPI(account.Extra)
		responsesAPI = &useResponses
	}
	raw, _ := json.Marshal(struct {
		Platform, Type, Protocol string
		Credentials              map[string]any
		ParentID, ProxyID        *int64
		Proxy                    *Proxy
		Pool                     any
		ResponsesAPI             *bool `json:",omitempty"`
	}{account.Platform, account.Type, account.UpstreamProtocol, account.Credentials, account.ParentAccountID, account.ProxyID, account.Proxy, account.Extra[AccountProxyPoolConfigExtraKey], responsesAPI})
	return intelligenceHash(raw)
}

// intelligenceSupportedModels describes request-side detection capabilities, not
// expected fingerprints or the gateway's permissive forwarding policy.
func intelligenceSupportedModels(ctx context.Context, settings *SettingService, account *Account) []string {
	if account == nil {
		return nil
	}
	if account.IsOpenAISiwc() {
		if account.siwcModelProjection != nil {
			return siwcConfiguredModelIDs(account)
		}
		if settings == nil || settings.intelligenceStore == nil {
			return nil
		}
		models, _ := ResolveSIWCModelIDs(ctx, settings.intelligenceStore.accounts, settings, account)
		return models
	}
	if !account.IsBasispointsExcelShadow() && account.Platform != PlatformAntigravity {
		if mapping := account.GetModelMapping(); len(mapping) > 0 {
			models := make([]string, 0, len(mapping))
			for model := range mapping {
				models = append(models, model)
			}
			sort.Strings(models)
			return models
		}
	}
	return AccountAvailableModelIDs(ctx, settings, account)
}

func intelligenceSupportsModel(models []string, requested string) bool {
	if requested == "" {
		return false
	}
	for _, model := range models {
		if model == requested || matchWildcard(model, requested) || intelligenceModelName(model) == intelligenceModelName(requested) {
			return true
		}
	}
	return false
}

// ResolveIntelligenceAccountTargets is the automatic/scheduling entry point:
// disabled rules are excluded by default.
func ResolveIntelligenceAccountTargets(ctx context.Context, settings *SettingService, account *Account, cfg OpenAIIntelligenceDetectionConfig) []IntelligenceAccountTarget {
	return resolveIntelligenceAccountTargets(ctx, settings, account, cfg, false)
}

// includeDisabled is reserved for projection, explicit manual execution and
// cooldown policy checks; only explicit manual execution bypasses automatic enablement.
func resolveIntelligenceAccountTargets(ctx context.Context, settings *SettingService, account *Account, cfg OpenAIIntelligenceDetectionConfig, includeDisabled bool) []IntelligenceAccountTarget {
	return resolveIntelligenceAccountTargetsForProjection(ctx, settings, account, cfg, includeDisabled, false)
}

func resolveIntelligenceAccountTargetsForProjection(ctx context.Context, settings *SettingService, account *Account, cfg OpenAIIntelligenceDetectionConfig, includeDisabled, projection bool) []IntelligenceAccountTarget {
	targets, _ := resolveIntelligenceAccountTargetsWithError(ctx, settings, account, cfg, includeDisabled, projection)
	return targets
}

type intelligenceBankSnapshotError struct{ cause error }

func (e intelligenceBankSnapshotError) Error() string {
	return "intelligence bank snapshot read failed"
}
func (e intelligenceBankSnapshotError) Unwrap() error { return e.cause }

func resolveIntelligenceAccountTargetsWithError(ctx context.Context, settings *SettingService, account *Account, cfg OpenAIIntelligenceDetectionConfig, includeDisabled, projection bool) ([]IntelligenceAccountTarget, error) {
	detector, err := IntelligenceDetectorByID(cfg.engine())
	if err != nil {
		return nil, err
	}
	return detector.ResolveTargets(ctx, settings, account, cfg, includeDisabled, projection)
}

type intelligenceTargetReference struct {
	hash, activationRevision string
	available                bool
	resolve                  func(OpenAIIntelligenceDetectionRule, OpenAIIntelligenceDetectionConfig) OpenAIIntelligenceDetectionRule
}

func resolveIntelligenceRoutes(ctx context.Context, settings *SettingService, account *Account, cfg OpenAIIntelligenceDetectionConfig, includeDisabled, projection bool, reference intelligenceTargetReference) ([]IntelligenceAccountTarget, error) {
	account = intelligenceAccountForEngine(account, cfg.engine())
	cfg = EffectiveIntelligenceConfig(account, cfg)
	source, _ := ctx.Value(intelligenceSourceKey{}).(string)
	_, modeValid := IntelligenceAccountMode(account)
	if !IntelligenceAccountApplicable(account) || (source == "manual" && !modeValid) || (!projection && source != "manual" && !EffectiveIntelligenceAccountEnabled(account, cfg.Enabled, cfg.GlobalDefaultEnabled)) {
		return nil, nil
	}
	pinRequest := !projection && (source == "manual" || source == "background" || source == "condition")
	var request *intelligenceRequestSnapshot
	if pinRequest {
		account = intelligenceSnapshotAccount(account)
		request = &intelligenceRequestSnapshot{accountID: account.ID, credential: account}
	}
	if account.Platform == PlatformAntigravity {
		var err error
		account, err = hydrateAntigravityCatalogDefaults(ctx, settings, account)
		if err != nil {
			return nil, err
		}
		if request != nil {
			request.credential = account
		}
	}
	identityReady := true
	var parent *Account
	if account.IsBasispointsExcelShadow() {
		identityReady = false
		excelSettings := settings.GetOpenAIExcelSettings(ctx)
		account = withExcelModelDefaults(account, excelSettings)
		if settings != nil && settings.intelligenceStore != nil && settings.intelligenceStore.accounts != nil {
			var err error
			parent, err = settings.intelligenceStore.accounts.GetByID(ctx, *account.ParentAccountID)
			if err != nil {
				return nil, err
			}
			identityReady = parent != nil && parent.IsOpenAIOAuth() && !parent.IsShadow()
			if identityReady && pinRequest {
				parent = intelligenceSnapshotAccount(parent)
				request.credential, request.excelSettings = parent, excelSettings
				runtime, err := ComposeExcelShadowRuntimeAccount(account, parent)
				identityReady = err == nil
				if identityReady {
					account = withExcelModelDefaults(runtime, excelSettings)
				}
			}
		}
	}
	identity := intelligenceAccountIdentity(account)
	var supportedModels []string
	if account.IsBasispointsExcelShadow() {
		if identityReady {
			identity = intelligenceHash([]byte(identity + ":" + intelligenceAccountIdentity(parent)))
		}
	} else {
		supportedModels = intelligenceSupportedModels(ctx, settings, account)
	}
	if len(cfg.LinkedModelRules) > 0 && account.IsBasispointsExcelShadow() {
		supportedModels = intelligenceSupportedModels(ctx, settings, account)
	}
	linkedGroups := intelligenceLinkedGroups(cfg, supportedModels)
	targets := make([]IntelligenceAccountTarget, 0, len(cfg.Rules))
	indices := map[IntelligenceTarget]int{}
	for _, rule := range cfg.Rules {
		if !includeDisabled && rule.EffectiveMode() == IntelligenceModeDisabled {
			continue
		}
		rule = reference.resolve(rule, cfg)
		var linked *intelligenceLinkedGroup
		for i := range linkedGroups {
			if configured := intelligenceLinkedRule(cfg, rule.Model); configured != nil && linkedGroups[i].ID == configured.ID {
				linked = &linkedGroups[i]
				break
			}
		}
		for _, compact := range []bool{false, true} {
			if compact && (account.IsBasispointsExcelShadow() || account.Platform != PlatformOpenAI) {
				continue
			}
			model := intelligenceUpstreamModel(account, rule.Model, compact)
			unsupported := ""
			if account.IsOpenAISiwc() && !ProjectOpenAISiwcEligibility(account).Eligible {
				unsupported = "credentials_unavailable"
			} else if account.IsOpenAISiwc() && !slices.Contains(supportedModels, strings.TrimSpace(rule.Model)) {
				unsupported = "unsupported_model"
			} else if (!account.IsBasispointsExcelShadow() && !intelligenceSupportsModel(supportedModels, rule.Model)) || model == "" {
				unsupported = "unsupported_model"
				model = rule.Model // Preserve configured routes for management projection only.
			}
			if unsupported != "" {
				// All execution paths reject this target using the shared support gate.
			} else if reason := intelligenceTextModelUnsupported(account, rule.Model, model); reason != "" {
				unsupported = reason
			} else if compact {
				unsupported = "compact_unsupported"
			} else if !identityReady {
				unsupported = "credentials_unavailable"
			} else if !reference.available {
				unsupported = "bank_unavailable"
			}
			target := IntelligenceTarget{Engine: cfg.engine(), AccountID: account.ID, Model: model, RequestModel: rule.Model, RuleDigest: cfg.RuleDigest(rule), GlobalVersion: cfg.configRevision(), AccountActivationRevision: IntelligenceAccountActivationRevision(account), BankHash: reference.hash, BankActivationRevision: reference.activationRevision, Identity: identity, Compact: compact}
			if linked != nil {
				target.LinkedGroupID = linked.ID
				if rule.Model == linked.Source && !slices.Contains(linked.Members, linked.Source) {
					unsupported = "unsupported_model"
				}
				if unsupported == "" && rule.Model == linked.Source && rule.ExpectedModelID == "" {
					unsupported = "missing_fingerprint"
				}
			}
			target.PredictionOnly = rule.ExpectedModelID == ""
			if rule.ExpectedModelID != rule.Model {
				target.ExpectedModelID = rule.ExpectedModelID
			}
			if i, ok := indices[target]; ok {
				targets[i].Enforce = targets[i].Enforce || rule.EffectiveMode() == IntelligenceModeEnable
				continue
			}
			indices[target] = len(targets)
			targets = append(targets, IntelligenceAccountTarget{Target: target, Rule: rule, Account: account, RequireCompact: compact, Enforce: rule.EffectiveMode() == IntelligenceModeEnable, UnsupportedReason: unsupported, request: request, linked: linked})
		}
	}
	sort.SliceStable(targets, func(i, j int) bool { return targets[i].Target.Model < targets[j].Target.Model })
	return targets, nil
}

// BuildIntelligenceStatuses batches current evidence and separately loads bounded
// account-local display history. Neither persistence identities nor archived
// verdicts enter scheduling state.
func BuildIntelligenceStatuses(ctx context.Context, settings *SettingService, store *IntelligenceStore, accounts []*Account) map[int64]*IntelligenceStatus {
	out := make(map[int64]*IntelligenceStatus)
	cfg, err := settings.GetOpenAIIntelligenceDetectionConfig(ctx)
	if err != nil {
		return out
	}
	detector, err := IntelligenceDetectorByID(cfg.engine())
	if err != nil {
		return out
	}
	if store != nil && store.accounts != nil {
		var siwc []Account
		for _, account := range accounts {
			if account.IsOpenAISiwc() {
				siwc = append(siwc, *account)
			}
		}
		if len(siwc) > 0 {
			projected, _ := projectSIWCModels(ctx, store.accounts, settings, siwc)
			accounts = slices.Clone(accounts)
			i := 0
			for j, account := range accounts {
				if account.IsOpenAISiwc() {
					accounts[j] = &projected[i]
					i++
				}
			}
		}
	}
	return detector.Statuses(ctx, settings, store, accounts, cfg)
}

type intelligenceScheduleContextKey struct{}
type intelligenceScheduleSnapshot struct {
	config  OpenAIIntelligenceDetectionConfig
	records map[IntelligenceTarget]*IntelligenceModel
	request *OpenAIAccountScheduleRequest
}

// withIntelligenceScheduling snapshots only this selection's actual model keys.
// All affinity, candidate and DB-fallback gates share its immutable MGET result.
func (s *OpenAIGatewayService) withIntelligenceScheduling(ctx context.Context, req OpenAIAccountScheduleRequest) context.Context {
	if _, ok := ctx.Value(intelligenceScheduleContextKey{}).(*intelligenceScheduleSnapshot); ok {
		return ctx
	}
	snapshot := &intelligenceScheduleSnapshot{records: map[IntelligenceTarget]*IntelligenceModel{}, request: &req}
	ctx = context.WithValue(ctx, intelligenceScheduleContextKey{}, snapshot)
	if s == nil || s.intelligenceStore == nil {
		return ctx
	}
	cfg, err := s.settingService.GetOpenAIIntelligenceDetectionConfig(ctx)
	if err != nil || !cfg.Enabled {
		return ctx
	}
	snapshot.config = cfg
	accounts, err := s.listOpenAIAccountsForSchedule(ctx, req)
	if err != nil {
		return ctx
	}
	pointers := make([]*Account, 0, len(accounts)+3)
	seen := map[int64]bool{}
	for i := range accounts {
		pointers = append(pointers, &accounts[i])
		seen[accounts[i].ID] = true
	}
	for _, id := range []int64{req.StickyAccountID, req.StickyPreviousAccountID, req.GuardianParentAccountID} {
		if id > 0 && !seen[id] {
			if account, e := s.getSchedulableAccount(ctx, id); e == nil && account != nil {
				pointers = append(pointers, account)
				seen[id] = true
			}
		}
	}
	return s.withIntelligenceCandidates(ctx, req, pointers, false)
}

// Each newly discovered fallback batch is read before its candidate loop. A
// single-account affinity/final-admission path uses GET instead of per-row MGET.
func (s *OpenAIGatewayService) withIntelligenceCandidates(ctx context.Context, req OpenAIAccountScheduleRequest, pointers []*Account, single bool) context.Context {
	if s == nil || s.intelligenceStore == nil {
		return ctx
	}
	snapshot, ok := ctx.Value(intelligenceScheduleContextKey{}).(*intelligenceScheduleSnapshot)
	if !ok {
		cfg, err := s.settingService.GetOpenAIIntelligenceDetectionConfig(ctx)
		if err != nil {
			cfg = DefaultOpenAIIntelligenceDetectionConfig()
		}
		snapshot = &intelligenceScheduleSnapshot{config: cfg, records: map[IntelligenceTarget]*IntelligenceModel{}, request: &req}
		ctx = context.WithValue(ctx, intelligenceScheduleContextKey{}, snapshot)
	}
	if !snapshot.config.Enabled {
		return ctx
	}
	cfg := snapshot.config
	if snapshot.request != nil {
		req.RequestedModel = snapshot.request.RequestedModel
		req.RequireCompact = snapshot.request.RequireCompact
	}
	if req.RequireCompact {
		return ctx
	}
	var err error
	parents := map[int64]*Account{}
	parentIDs := []int64{}
	for _, account := range pointers {
		if account != nil {
			parents[account.ID] = account
		}
	}
	wanted := map[int64]bool{}
	for _, account := range pointers {
		if account != nil && account.IsBasispointsExcelShadow() && !account.excelParentResolved && account.ParentAccountID != nil && parents[*account.ParentAccountID] == nil && !wanted[*account.ParentAccountID] {
			parentIDs = append(parentIDs, *account.ParentAccountID)
			wanted[*account.ParentAccountID] = true
		}
	}
	if len(parentIDs) > 0 && s.accountRepo != nil {
		if rows, e := s.accountRepo.GetByIDs(ctx, parentIDs); e == nil {
			for _, parent := range rows {
				if parent != nil {
					parents[parent.ID] = parent
				}
			}
		}
	}
	targets := []IntelligenceTarget{}
	seen := map[IntelligenceTarget]bool{}
	for _, account := range pointers {
		if account == nil {
			continue
		}
		if account.IsBasispointsExcelShadow() {
			if !account.excelParentResolved {
				account, err = ComposeExcelShadowRuntimeAccount(account, parents[*account.ParentAccountID])
				if err != nil {
					continue
				}
			}
			account = hydrateExcelModelDefaults(ctx, s.settingService, account)
		}
		actual := intelligenceUpstreamModel(account, req.RequestedModel, req.RequireCompact)
		for _, target := range ResolveIntelligenceAccountTargets(ctx, s.settingService, account, cfg) {
			if _, loaded := snapshot.records[target.Target]; loaded {
				continue
			}
			if target.Enforce && !target.Conflict && target.UnsupportedReason == "" && intelligenceTargetBlocksRequest(cfg, target, req.RequestedModel, actual) && !seen[target.Target] {
				targets = append(targets, target.Target)
				seen[target.Target] = true
			}
		}
	}
	if len(targets) == 0 {
		return ctx
	}
	next := &intelligenceScheduleSnapshot{config: cfg, records: make(map[IntelligenceTarget]*IntelligenceModel, len(snapshot.records)+len(targets)), request: snapshot.request}
	for target, record := range snapshot.records {
		next.records[target] = record
	}
	for _, target := range targets {
		next.records[target] = nil
	}
	if single && len(targets) == 1 {
		record, e := intelligenceDetector(cfg.engine()).Previous(ctx, s.intelligenceStore, targets[0])
		if e == nil {
			next.records[targets[0]] = record
		}
	} else {
		records, e := intelligenceDetector(cfg.engine()).PreviousMany(ctx, s.intelligenceStore, targets)
		if e == nil {
			for i, record := range records {
				next.records[targets[i]] = record
			}
		}
	}
	return context.WithValue(ctx, intelligenceScheduleContextKey{}, next)
}

// Enforcement belongs to the exact configured request model, never an upstream alias.
func intelligenceRequestEnforced(cfg OpenAIIntelligenceDetectionConfig, model string) bool {
	model = strings.TrimSpace(model)
	for _, rule := range cfg.Rules {
		if rule.Model == model {
			return rule.EffectiveMode() == IntelligenceModeEnable
		}
	}
	return false
}

func intelligenceTargetApplies(cfg OpenAIIntelligenceDetectionConfig, target IntelligenceAccountTarget, requested string) bool {
	cfg = EffectiveIntelligenceConfig(target.Account, cfg)
	for _, rule := range cfg.Rules {
		if rule.Model != strings.TrimSpace(requested) {
			continue
		}
		rule = intelligenceDetector(cfg.engine()).ResolveRule(cfg, rule, target)
		return rule.ExpectedModelID != "" && rule.EffectiveMode() == IntelligenceModeEnable && cfg.RuleDigest(rule) == target.Target.RuleDigest
	}
	return false
}

func (s *OpenAIGatewayService) intelligenceBlocked(ctx context.Context, account *Account, requestedModel string, compact bool) bool {
	if s == nil || s.intelligenceStore == nil || account == nil {
		return false
	}
	snapshot, ok := ctx.Value(intelligenceScheduleContextKey{}).(*intelligenceScheduleSnapshot)
	if !ok || !snapshot.config.Enabled {
		return false
	}
	// Legacy eligibility probes may deliberately pass compact=false while
	// checking ordinary support. Detection always follows the actual request.
	if snapshot.request != nil {
		requestedModel = snapshot.request.RequestedModel
		compact = snapshot.request.RequireCompact
	}
	if compact {
		return false
	}
	latest, err := s.settingService.GetOpenAIIntelligenceDetectionConfig(ctx)
	if err != nil || !latest.Enabled {
		return false
	}
	if s.accountRepo == nil {
		return false
	}
	fresh, err := loadIntelligenceAccount(ctx, s.accountRepo, account.ID)
	if err != nil || !effectiveIntelligenceAccountEnabled(fresh, latest) {
		return false
	}
	if projection := account.siwcModelProjection; projection != nil && fresh.IsSIWCShadow() &&
		OpenAISiwcCredentialEpoch(account) == OpenAISiwcCredentialEpoch(fresh) && maps.Equal(projection.mapping, fresh.GetModelMapping()) {
		copy := *fresh
		copy.siwcModelProjection = projection
		fresh = &copy
	}
	account = fresh
	if account.IsBasispointsExcelShadow() {
		account = hydrateExcelModelDefaults(ctx, s.settingService, account)
	}
	actual := intelligenceUpstreamModel(account, requestedModel, compact)
	for _, target := range ResolveIntelligenceAccountTargets(ctx, s.settingService, account, latest) {
		if target.Enforce && !target.Conflict && target.UnsupportedReason == "" && intelligenceTargetBlocksRequest(latest, target, requestedModel, actual) && intelligenceDetector(latest.engine()).Blocked(ctx, s.intelligenceStore, account, target) {
			return true
		}
	}
	return false
}

func (s *OpenAIGatewayService) openAIAccountRequestRuntimeBlockReasonWithContext(ctx context.Context, account *Account, model string, compact bool) openAIAccountRequestRuntimeBlockReason {
	if reason := s.openAIAccountRequestRuntimeBlockReason(account, model, compact); reason != openAIAccountRequestRuntimeBlockNone {
		return reason
	}
	if s.intelligenceBlocked(ctx, account, model, compact) {
		return openAIAccountRequestRuntimeBlockModel
	}
	return openAIAccountRequestRuntimeBlockNone
}

func (s *OpenAIGatewayService) isOpenAIAccountRequestRuntimeBlockedWithContext(ctx context.Context, account *Account, model string, compact bool) bool {
	return s.openAIAccountRequestRuntimeBlockReasonWithContext(ctx, account, model, compact) != openAIAccountRequestRuntimeBlockNone
}

// Generic gateway selection shares the same current-rule and cooldown checks as
// OpenAI selection, including route-local LM Detector policies.
func (s *SettingService) intelligenceModelBlocked(ctx context.Context, account *Account, model string) bool {
	if s == nil || s.intelligenceStore == nil || account == nil || model == "" {
		return false
	}
	gateway := &OpenAIGatewayService{settingService: s, intelligenceStore: s.intelligenceStore, accountRepo: s.intelligenceStore.accounts}
	ctx = gateway.withIntelligenceCandidates(ctx, OpenAIAccountScheduleRequest{RequestedModel: model}, []*Account{account}, true)
	return gateway.intelligenceBlocked(ctx, account, model, false)
}

// SetIntelligenceStore attaches the Redis reader at startup, without a local cache.
func (s *OpenAIGatewayService) SetIntelligenceStore(store *IntelligenceStore) {
	s.intelligenceStore = store
}
