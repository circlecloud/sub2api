package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/geminicli"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/typesafe"
	"github.com/Wei-Shaw/sub2api/internal/pkg/xai"
)

// Group management implementations
func (s *adminServiceImpl) ValidateSimpleModeGroupOperation(operation AdminGroupOperation) error {
	return ValidateSimpleModeGroupOperation(s.cfg, operation)
}

func (s *adminServiceImpl) ListGroups(ctx context.Context, page, pageSize int, platform, status, search string, isExclusive *bool, sortBy, sortOrder string) ([]Group, int64, error) {
	params := pagination.PaginationParams{Page: page, PageSize: pageSize, SortBy: sortBy, SortOrder: sortOrder}
	var groups []Group
	var result *pagination.PaginationResult
	var err error
	if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple {
		repo, ok := s.groupRepo.(interface {
			ListBindableWithFilters(context.Context, pagination.PaginationParams, string, string, string, *bool) ([]Group, *pagination.PaginationResult, error)
		})
		if !ok {
			return nil, 0, errors.New("group repository does not support simple-mode filtering")
		}
		groups, result, err = repo.ListBindableWithFilters(ctx, params, platform, status, search, isExclusive)
	} else {
		groups, result, err = s.groupRepo.ListWithFilters(ctx, params, platform, status, search, isExclusive)
	}
	if err != nil {
		return nil, 0, err
	}
	return groups, result.Total, nil
}

func (s *adminServiceImpl) GetAllGroups(ctx context.Context) ([]Group, error) {
	return s.groupRepo.ListActive(ctx)
}

func (s *adminServiceImpl) GetAllGroupsByPlatform(ctx context.Context, platform string) ([]Group, error) {
	return s.groupRepo.ListActiveByPlatform(ctx, platform)
}

func (s *adminServiceImpl) GetAllGroupsIncludingInactive(ctx context.Context) ([]Group, error) {
	// ListWithFilters with empty status = no status filter, so active + disabled groups are returned.
	// PageSize 10000 is intentionally large; group count is O(dozens) in practice.
	groups, _, err := s.groupRepo.ListWithFilters(ctx, pagination.PaginationParams{Page: 1, PageSize: 10000}, "", "", "", nil)
	return groups, err
}

func (s *adminServiceImpl) GetGroup(ctx context.Context, id int64) (*Group, error) {
	group, err := s.groupRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.validateSimpleModeGroupAccess(group); err != nil {
		return nil, err
	}
	return group, nil
}

func (s *adminServiceImpl) validateSimpleModeGroupAccess(group *Group) error {
	if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple && !IsGroupBindableInSimpleMode(group) {
		return infraerrors.BadRequest("SIMPLE_MODE_GROUP_NOT_BINDABLE", "composite groups are not supported in simple mode")
	}
	return nil
}

func (s *adminServiceImpl) GetGroupModelsListCandidates(ctx context.Context, id int64, platform string) ([]string, error) {
	ctx = WithAntigravityModelRequestSnapshot(ctx)
	platform = strings.TrimSpace(platform)
	if id > 0 {
		group, err := s.groupRepo.GetByIDLite(ctx, id)
		if err != nil {
			return nil, err
		}
		if platform == "" {
			platform = group.Platform
		}
	}
	if platform == "" {
		platform = PlatformAnthropic
	}

	candidates := defaultModelsListCandidateIDs(platform)
	var err error
	if id <= 0 || s.accountRepo == nil || (platform != PlatformAntigravity && platform != PlatformComposite) {
		candidates, err = discoveryModelsListCandidateIDs(ctx, s.settingService, platform)
		if err != nil {
			return nil, err
		}
	}
	if platform == PlatformKiro {
		candidates = s.settingService.KiroModelIDsForAccount(ctx, nil)
	}
	if id <= 0 || s.accountRepo == nil {
		return candidates, nil
	}

	var accounts []Account
	if reader, ok := s.accountRepo.(accountModelsListProjectionRepository); ok {
		accounts, err = reader.ListSchedulableModelProjectionByGroupID(ctx, id, nil)
	} else {
		accounts, err = s.accountRepo.ListSchedulableByGroupID(ctx, id)
	}
	if err != nil {
		return nil, err
	}

	pointers := make([]*Account, len(accounts))
	for i := range accounts {
		pointers[i] = &accounts[i]
	}
	projected := ProjectAccountsForModelInventory(ctx, s.settingService, pointers, s.accountRepo.GetByID)
	for i := range projected {
		accounts[i] = *projected[i]
	}

	if platform == PlatformAntigravity || platform == PlatformComposite {
		hasAntigravity := false
		for i := range accounts {
			hasAntigravity = hasAntigravity || accounts[i].Platform == PlatformAntigravity
		}
		if !hasAntigravity {
			candidates, err = discoveryModelsListCandidateIDs(ctx, s.settingService, platform)
			if err != nil {
				return nil, err
			}
		}
	}

	// An existing Antigravity source replaces its static contribution, including
	// authoritative empty projections. Other provider defaults remain independent.
	if platform == PlatformAntigravity || platform == PlatformComposite {
		for i := range accounts {
			if accounts[i].Platform != PlatformAntigravity {
				continue
			}
			candidates = make([]string, 0)
			if platform == PlatformComposite {
				seenDefaults := make(map[string]bool)
				for _, provider := range domain.CompositePrecedencePlatformIDs() {
					if provider == PlatformAntigravity || provider == PlatformTypeSafe {
						continue
					}
					for _, model := range defaultModelsListCandidateIDs(provider) {
						if !seenDefaults[model] {
							seenDefaults[model] = true
							candidates = append(candidates, model)
						}
					}
				}
			}
			break
		}
	}

	seen := make(map[string]struct{}, len(candidates))
	for _, model := range candidates {
		seen[model] = struct{}{}
	}
	independentSources := 0
	var directoryErr error
	for _, acc := range accounts {
		if platform == PlatformComposite {
			if !isConcreteRequestPlatform(acc.Platform) {
				continue
			}
		} else if platform == PlatformOpenAI {
			if !AccountCanServeInterface(&acc, PlatformOpenAI, AccountInterfaceCapabilityText, false) {
				continue
			}
		} else if platform == PlatformAnthropic || platform == PlatformGemini {
			if !accountCanContributeModelInventory(&acc, platform, AccountInterfaceCapabilityText, true) {
				continue
			}
		} else if acc.Platform != platform {
			continue
		}

		if acc.Platform == PlatformAntigravity || acc.IsBasispointsExcelShadow() || acc.Platform == PlatformKiro {
			var ids []string
			if acc.Platform == PlatformAntigravity {
				ids, err = AntigravityDiscoveryModelIDs(ctx, s.settingService, &acc, platform)
				if err != nil {
					if directoryErr == nil {
						directoryErr = err
					}
					continue
				}
			} else {
				ids = AccountAvailableModelIDs(ctx, s.settingService, &acc)
			}
			independentSources++
			for _, model := range ids {
				model = strings.TrimSpace(model)
				if model == "" {
					continue
				}
				if _, ok := seen[model]; ok {
					continue
				}
				seen[model] = struct{}{}
				candidates = append(candidates, model)
			}
			continue
		}

		independentSources++
		for model := range acc.GetModelMapping() {
			model = strings.TrimSpace(model)
			if model == "" {
				continue
			}
			if _, ok := seen[model]; ok {
				continue
			}
			seen[model] = struct{}{}
			candidates = append(candidates, model)
		}
	}
	if independentSources == 0 && directoryErr != nil {
		return nil, directoryErr
	}
	return candidates, nil
}

func (s *adminServiceImpl) ListCompositeRoutes(ctx context.Context, groupID int64) ([]CompositeModelRoute, error) {
	if err := s.ValidateSimpleModeGroupOperation(AdminGroupOperationCompositeRoute); err != nil {
		return nil, err
	}
	if err := s.requireCompositeGroup(ctx, groupID); err != nil {
		return nil, err
	}
	if s.compositeRouteRepo == nil {
		return nil, fmt.Errorf("composite route repository is not configured")
	}
	return s.compositeRouteRepo.ListByGroup(ctx, groupID, true)
}

func (s *adminServiceImpl) CreateCompositeRoute(ctx context.Context, groupID int64, input CompositeRouteInput) (*CompositeModelRoute, error) {
	if err := s.ValidateSimpleModeGroupOperation(AdminGroupOperationCompositeRoute); err != nil {
		return nil, err
	}
	if err := s.requireCompositeGroup(ctx, groupID); err != nil {
		return nil, err
	}
	if s.compositeRouteRepo == nil {
		return nil, fmt.Errorf("composite route repository is not configured")
	}
	route, err := compositeRouteFromInput(groupID, input)
	if err != nil {
		return nil, err
	}
	if err := s.compositeRouteRepo.Create(ctx, route); err != nil {
		return nil, err
	}
	return route, nil
}

func (s *adminServiceImpl) UpdateCompositeRoute(ctx context.Context, groupID, routeID int64, input CompositeRouteInput) (*CompositeModelRoute, error) {
	if err := s.ValidateSimpleModeGroupOperation(AdminGroupOperationCompositeRoute); err != nil {
		return nil, err
	}
	if err := s.requireCompositeGroup(ctx, groupID); err != nil {
		return nil, err
	}
	if s.compositeRouteRepo == nil {
		return nil, fmt.Errorf("composite route repository is not configured")
	}
	if ok, err := s.compositeRouteBelongsToGroup(ctx, groupID, routeID); err != nil {
		return nil, err
	} else if !ok {
		return nil, ErrCompositeRouteNotFound
	}
	route, err := compositeRouteFromInput(groupID, input)
	if err != nil {
		return nil, err
	}
	route.ID = routeID
	if err := s.compositeRouteRepo.Update(ctx, route); err != nil {
		return nil, err
	}
	return route, nil
}

func (s *adminServiceImpl) DeleteCompositeRoute(ctx context.Context, groupID, routeID int64) error {
	if err := s.ValidateSimpleModeGroupOperation(AdminGroupOperationCompositeRoute); err != nil {
		return err
	}
	if err := s.requireCompositeGroup(ctx, groupID); err != nil {
		return err
	}
	if s.compositeRouteRepo == nil {
		return fmt.Errorf("composite route repository is not configured")
	}
	if ok, err := s.compositeRouteBelongsToGroup(ctx, groupID, routeID); err != nil {
		return err
	} else if !ok {
		return ErrCompositeRouteNotFound
	}
	return s.compositeRouteRepo.Delete(ctx, routeID)
}

func (s *adminServiceImpl) PreviewCompositeRoute(ctx context.Context, groupID int64, input CompositeRoutePreviewRequest) (*CompositeRouteDecision, error) {
	if err := s.ValidateSimpleModeGroupOperation(AdminGroupOperationCompositeRoute); err != nil {
		return nil, err
	}
	if err := s.requireCompositeGroup(ctx, groupID); err != nil {
		return nil, err
	}
	resolver := s.compositeResolver
	if resolver == nil {
		resolver = NewCompositeRouteResolver(s.compositeRouteRepo)
	}
	decision, err := resolver.Resolve(ctx, groupID, input.Model, input.Endpoint)
	if err != nil {
		return nil, err
	}
	return &decision, nil
}

func (s *adminServiceImpl) requireCompositeGroup(ctx context.Context, groupID int64) error {
	group, err := s.groupRepo.GetByIDLite(ctx, groupID)
	if err != nil {
		return err
	}
	if group.Platform != PlatformComposite {
		return fmt.Errorf("group %d is not a composite group", groupID)
	}
	return nil
}

func (s *adminServiceImpl) compositeRouteBelongsToGroup(ctx context.Context, groupID, routeID int64) (bool, error) {
	routes, err := s.compositeRouteRepo.ListByGroup(ctx, groupID, true)
	if err != nil {
		return false, err
	}
	for i := range routes {
		if routes[i].ID == routeID {
			return true, nil
		}
	}
	return false, nil
}

func compositeRouteFromInput(groupID int64, input CompositeRouteInput) (*CompositeModelRoute, error) {
	input = normalizeCompositeRouteInput(input)
	if input.PublicModel == "" {
		return nil, fmt.Errorf("public_model is required")
	}
	if !isConcreteRequestPlatform(input.TargetPlatform) {
		return nil, fmt.Errorf("target_platform must be a concrete provider")
	}
	if input.Priority == 0 {
		input.Priority = 100
	}
	return &CompositeModelRoute{
		GroupID:        groupID,
		PublicModel:    input.PublicModel,
		MatchType:      input.MatchType,
		TargetPlatform: input.TargetPlatform,
		UpstreamModel:  input.UpstreamModel,
		Endpoint:       input.Endpoint,
		Priority:       input.Priority,
		Enabled:        input.Enabled,
		Notes:          input.Notes,
	}, nil
}

func discoveryModelsListCandidateIDs(ctx context.Context, settings *SettingService, platform string) ([]string, error) {
	if platform == PlatformAntigravity {
		return AntigravityDiscoveryModelIDs(ctx, settings, &Account{Platform: PlatformAntigravity}, platform)
	}
	if platform != PlatformComposite {
		return defaultModelsListCandidateIDs(platform), nil
	}
	ids := make([]string, 0)
	seen := make(map[string]bool)
	for _, provider := range domain.CompositePrecedencePlatformIDs() {
		if provider == PlatformTypeSafe {
			continue
		}
		models, err := discoveryModelsListCandidateIDs(ctx, settings, provider)
		if err != nil {
			return nil, err
		}
		for _, id := range models {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	return ids, nil
}

func defaultModelsListCandidateIDs(platform string) []string {
	switch platform {
	case PlatformOpenAI:
		return openai.DefaultModelIDs()
	case PlatformGemini:
		ids := make([]string, 0, len(geminicli.DefaultModels))
		for _, model := range geminicli.DefaultModels {
			ids = append(ids, model.ID)
		}
		return ids
	case PlatformAntigravity:
		models := antigravity.DefaultModels()
		ids := make([]string, 0, len(models))
		for _, model := range models {
			ids = append(ids, model.ID)
		}
		return ids
	case PlatformGrok:
		return xai.DefaultModelIDs()
	case PlatformOpenCodeGo:
		return DefaultOpenCodeGoModelIDs()
	case PlatformTypeSafe:
		return []string{typesafe.JevLatestModel}
	case PlatformKiro:
		return DefaultKiroRouteModelIDs()
	case PlatformComposite:
		return compositeDefaultModelsListCandidateIDs()
	default:
		ids := make([]string, 0, len(claude.DefaultModels))
		for _, model := range claude.DefaultModels {
			ids = append(ids, model.ID)
		}
		return ids
	}
}

// DefaultAllowImageGenerationForPlatform reports whether new groups on the platform allow
// image generation. CreateGroup ORs the requested value with it, so a false in the create
// request does not turn it off. Composite defaults disabled because the same switch also
// gates OpenAI image generation there.
func DefaultAllowImageGenerationForPlatform(platform string) bool {
	switch platform {
	case PlatformGrok, PlatformGemini, PlatformAntigravity:
		return true
	default:
		return false
	}
}

func compositeDefaultModelsListCandidateIDs() []string {
	seen := make(map[string]struct{})
	ids := make([]string, 0)
	for _, platform := range domain.CompositePrecedencePlatformIDs() {
		// TypeSafe stays out of the static composite candidates (jev-latest only works
		// through /v1/systemone); groups with TypeSafe accounts still get it from the
		// account model mappings collected by GetGroupModelsListCandidates.
		if platform == PlatformTypeSafe {
			continue
		}
		for _, id := range defaultModelsListCandidateIDs(platform) {
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			ids = append(ids, id)
		}
	}
	return ids
}

func canCopyAccountsFromGroupPlatform(targetPlatform, sourcePlatform string) bool {
	if targetPlatform == PlatformComposite {
		return sourcePlatform == PlatformComposite || isConcreteRequestPlatform(sourcePlatform)
	}
	return sourcePlatform == targetPlatform
}

func groupSupportsOAuthOnlyFilter(platform string) bool {
	return platform == PlatformOpenAI ||
		platform == PlatformAntigravity ||
		platform == PlatformAnthropic ||
		platform == PlatformGemini ||
		platform == PlatformGrok ||
		platform == PlatformKiro ||
		platform == PlatformComposite
}

func groupSupportsOpenAIFast(platform string) bool {
	return platform == PlatformOpenAI || platform == PlatformComposite
}

func sanitizeGroupOpenAIFast(group *Group) {
	if group == nil || !groupSupportsOpenAIFast(group.Platform) {
		if group != nil {
			group.ForceOpenAIFast = false
			group.ForceOpenAIUltrafast = false
			group.FreeOpenAIFast = false
		}
	}
}

func normalizeCreateGroupInputForSimpleMode(input *CreateGroupInput) {
	if input == nil {
		return
	}
	*input = CreateGroupInput{
		Name: input.Name, Description: input.Description, I18n: input.I18n, Platform: input.Platform,
		RateMultiplier: 1, SubscriptionType: SubscriptionTypeStandard,
	}
}

func normalizeUpdateGroupInputForSimpleMode(input *UpdateGroupInput) {
	if input == nil {
		return
	}
	*input = UpdateGroupInput{Name: input.Name, Description: input.Description, I18n: input.I18n}
}

func (s *adminServiceImpl) CreateGroup(ctx context.Context, input *CreateGroupInput) (*Group, error) {
	if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple && NormalizeGroupPlatform(input.Platform) == PlatformComposite {
		return nil, infraerrors.BadRequest("SIMPLE_MODE_GROUP_NOT_BINDABLE", "composite groups are not supported in simple mode")
	}
	if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple {
		normalizeCreateGroupInputForSimpleMode(input)
	}
	if input.RateMultiplier <= 0 {
		return nil, errors.New("rate_multiplier must be > 0")
	}
	i18n, err := normalizeGroupI18n(input.I18n)
	if err != nil {
		return nil, err
	}

	platform := NormalizeGroupPlatform(input.Platform)
	// 固定账号 manifest 配置只能在创建后配置，创建时拒绝启用。
	if normalizeCodexModelsManifestConfig(platform, input.CodexModelsManifestConfig).Enabled {
		return nil, infraerrors.New(http.StatusBadRequest, "INVALID_CODEX_MODELS_MANIFEST_CONFIG", "codex models manifest config cannot be enabled at group creation; configure it after creation in the group editor")
	}
	modelPricing, err := normalizeGroupModelPricing(platform, input.ModelPricing)
	if err != nil {
		return nil, err
	}
	maxReasoningEffort, err := normalizeMaxReasoningEffortForPlatform(platform, input.MaxReasoningEffort)
	if err != nil {
		return nil, infraerrors.Newf(http.StatusBadRequest, "INVALID_MAX_REASONING_EFFORT", "%v", err)
	}
	maxReasoningEffortOverLimit, err := normalizeMaxReasoningEffortOverLimitForPlatform(platform, input.MaxReasoningEffortOverLimit)
	if err != nil {
		return nil, infraerrors.Newf(http.StatusBadRequest, "INVALID_MAX_REASONING_EFFORT_OVER_LIMIT", "%v", err)
	}
	reasoningEffortMappings, err := NormalizeReasoningEffortMappings(platform, input.ReasoningEffortMappings)
	if err != nil {
		return nil, infraerrors.Newf(http.StatusBadRequest, "INVALID_REASONING_EFFORT_MAPPING", "%v", err)
	}

	subscriptionType := input.SubscriptionType
	if subscriptionType == "" {
		subscriptionType = SubscriptionTypeStandard
	}

	// 限额字段：nil/负数 表示"无限制"，0 表示"不允许用量"，正数表示具体限额
	dailyLimit := normalizeLimit(input.DailyLimitUSD)
	weeklyLimit := normalizeLimit(input.WeeklyLimitUSD)
	monthlyLimit := normalizeLimit(input.MonthlyLimitUSD)

	// 图片价格：负数表示清除（使用默认价格），0 保留（表示免费）
	imagePrice1K := normalizePrice(input.ImagePrice1K)
	imagePrice2K := normalizePrice(input.ImagePrice2K)
	imagePrice4K := normalizePrice(input.ImagePrice4K)
	videoPrice480P := normalizePrice(input.VideoPrice480P)
	videoPrice720P := normalizePrice(input.VideoPrice720P)
	videoPrice1080P := normalizePrice(input.VideoPrice1080P)
	webSearchPricePerCall := normalizePrice(input.WebSearchPricePerCall)
	searchPricePer1k := normalizePrice(input.SearchPricePer1k)
	audioRealtimePricePerMin := normalizePrice(input.AudioRealtimePricePerMin)
	audioTTSPricePerMillionChars := normalizePrice(input.AudioTTSPricePerMillionChars)
	audioSTTPricePerHour := normalizePrice(input.AudioSTTPricePerHour)
	imageRateMultiplier := 1.0
	if input.ImageRateMultiplier != nil {
		if *input.ImageRateMultiplier < 0 {
			return nil, errors.New("image_rate_multiplier must be >= 0")
		}
		imageRateMultiplier = *input.ImageRateMultiplier
	}
	batchImageDiscountMultiplier := defaultBatchImageDiscountMultiplier
	if input.BatchImageDiscountMultiplier != nil {
		if *input.BatchImageDiscountMultiplier < 0 {
			return nil, errors.New("batch_image_discount_multiplier must be >= 0")
		}
		batchImageDiscountMultiplier = *input.BatchImageDiscountMultiplier
	}
	batchImageHoldMultiplier := defaultBatchImageHoldMultiplier
	if input.BatchImageHoldMultiplier != nil {
		if *input.BatchImageHoldMultiplier < 0 {
			return nil, errors.New("batch_image_hold_multiplier must be >= 0")
		}
		batchImageHoldMultiplier = *input.BatchImageHoldMultiplier
	}
	// 不变式：hold 比例 >= discount 比例。否则批量任务成功率足够高时
	// 实际成本会超过冻结额，结算永远失败、用户冻结余额无法解冻。
	if batchImageHoldMultiplier < batchImageDiscountMultiplier {
		return nil, errors.New("batch_image_hold_multiplier must be >= batch_image_discount_multiplier")
	}
	extra := domain.GroupExtra{}
	if input.Extra != nil {
		if err := input.Extra.ValidateManagedPatch(); err != nil {
			return nil, err
		}
		// A newly created group has no concurrent database value to protect, so
		// preserve the complete forward-compatible document supplied by clients.
		extra = input.Extra.Clone()
		if extra.Subscription != nil && extra.Subscription.UsableGroupIDs != nil {
			ids, err := validateSubscriptionUsableGroups(ctx, s.groupRepo, &Group{Platform: platform, SubscriptionType: subscriptionType}, extra.Subscription.UsableGroupIDs)
			if err != nil {
				return nil, err
			}
			extra.Subscription.UsableGroupIDs = ids
		}
	}
	if extra.Subscription == nil || extra.Subscription.Concurrency == nil {
		if input.SubscriptionConcurrency < 0 {
			return nil, errors.New("subscription_concurrency must be >= 0")
		}
		if extra.Subscription == nil {
			extra.Subscription = &domain.GroupSubscriptionExtra{}
		}
		value := input.SubscriptionConcurrency
		extra.Subscription.Concurrency = &value
	}
	extra = extra.Normalized(input.SubscriptionConcurrency)
	if err := extra.Validate(); err != nil {
		return nil, err
	}
	subscriptionConcurrency := *extra.Subscription.Concurrency

	videoRateMultiplier := 1.0
	if input.VideoRateMultiplier != nil {
		if *input.VideoRateMultiplier < 0 {
			return nil, errors.New("video_rate_multiplier must be >= 0")
		}
		videoRateMultiplier = *input.VideoRateMultiplier
	}

	peakRateMultiplier := 1.0
	if input.PeakRateMultiplier != nil {
		peakRateMultiplier = *input.PeakRateMultiplier
	}
	// 先归一化（非订阅分组清空高峰配置、清洗停用状态下的脏字段）再校验，与 UpdateGroup 同一收口。
	peakRateEnabled, peakStart, peakEnd, peakRateMultiplier := NormalizePeakRateConfig(subscriptionType, input.PeakRateEnabled, input.PeakStart, input.PeakEnd, peakRateMultiplier)
	if err := ValidatePeakRateConfig(subscriptionType, peakRateEnabled, peakStart, peakEnd, peakRateMultiplier); err != nil {
		return nil, infraerrors.BadRequest("INVALID_PEAK_RATE_CONFIG", err.Error())
	}

	profitMinMargin := 0.0
	if input.ProfitMinMargin != nil {
		profitMinMargin = *input.ProfitMinMargin
	}
	profitSafetyBuffer := 0.0
	if input.ProfitSafetyBuffer != nil {
		profitSafetyBuffer = *input.ProfitSafetyBuffer
	}
	// 利润控制与高峰倍率同一收口顺序：先按平台归一化（不支持的平台重置），再校验。
	profitControlEnabled, profitMinMargin, profitSafetyBuffer := NormalizeProfitControlConfig(platform, input.ProfitControlEnabled, profitMinMargin, profitSafetyBuffer)
	if err := ValidateProfitControlConfig(platform, profitControlEnabled, profitMinMargin, profitSafetyBuffer); err != nil {
		return nil, err
	}

	// 校验降级分组
	if input.FallbackGroupID != nil {
		if err := s.validateFallbackGroup(ctx, 0, *input.FallbackGroupID); err != nil {
			return nil, err
		}
	}
	fallbackOnInvalidRequest := input.FallbackGroupIDOnInvalidRequest
	if fallbackOnInvalidRequest != nil && *fallbackOnInvalidRequest <= 0 {
		fallbackOnInvalidRequest = nil
	}
	// 校验无效请求兜底分组
	if fallbackOnInvalidRequest != nil {
		if err := s.validateFallbackGroupOnInvalidRequest(ctx, 0, platform, subscriptionType, *fallbackOnInvalidRequest); err != nil {
			return nil, err
		}
	}

	// MCPXMLInject：默认为 true，仅当显式传入 false 时关闭
	mcpXMLInject := true
	if input.MCPXMLInject != nil {
		mcpXMLInject = *input.MCPXMLInject
	}

	allowImageGeneration := input.AllowImageGeneration || DefaultAllowImageGenerationForPlatform(platform)
	allowBatchImageGeneration := input.AllowBatchImageGeneration && allowImageGeneration && platform == PlatformGemini
	imageCountBilling := input.ImageCountBilling && allowImageGeneration &&
		(platform == PlatformComposite || platform == PlatformOpenAI)

	// 如果指定了复制账号的源分组，先获取账号 ID 列表
	var accountIDsToCopy []int64
	if len(input.CopyAccountsFromGroupIDs) > 0 {
		// 去重源分组 IDs
		seen := make(map[int64]struct{})
		uniqueSourceGroupIDs := make([]int64, 0, len(input.CopyAccountsFromGroupIDs))
		for _, srcGroupID := range input.CopyAccountsFromGroupIDs {
			if _, exists := seen[srcGroupID]; !exists {
				seen[srcGroupID] = struct{}{}
				uniqueSourceGroupIDs = append(uniqueSourceGroupIDs, srcGroupID)
			}
		}

		// 校验源分组的平台是否与新分组一致
		for _, srcGroupID := range uniqueSourceGroupIDs {
			srcGroup, err := s.groupRepo.GetByIDLite(ctx, srcGroupID)
			if err != nil {
				return nil, fmt.Errorf("source group %d not found: %w", srcGroupID, err)
			}
			if !canCopyAccountsFromGroupPlatform(platform, srcGroup.Platform) {
				return nil, fmt.Errorf("source group %d platform mismatch: expected %s, got %s", srcGroupID, platform, srcGroup.Platform)
			}
		}

		// 获取所有源分组的账号（去重）
		var err error
		accountIDsToCopy, err = s.groupRepo.GetAccountIDsByGroupIDs(ctx, uniqueSourceGroupIDs)
		if err != nil {
			return nil, fmt.Errorf("failed to get accounts from source groups: %w", err)
		}
	}

	// 白名单在创建路径同样收口：开启但为空、通配位置非法都会 400。
	modelAllowlist, err := normalizeGroupModelAllowlist(input.ModelAllowlist)
	if err != nil {
		return nil, err
	}

	group := &Group{
		Name:                            input.Name,
		Description:                     input.Description,
		I18n:                            i18n,
		Platform:                        platform,
		RateMultiplier:                  input.RateMultiplier,
		IsExclusive:                     input.IsExclusive,
		Status:                          StatusActive,
		SubscriptionType:                subscriptionType,
		DailyLimitUSD:                   dailyLimit,
		WeeklyLimitUSD:                  weeklyLimit,
		MonthlyLimitUSD:                 monthlyLimit,
		LongContextPricingEnabled:       input.LongContextPricingEnabled,
		ModelPricing:                    modelPricing,
		AllowImageGeneration:            allowImageGeneration,
		AllowBatchImageGeneration:       allowBatchImageGeneration,
		ImageCountBilling:               imageCountBilling,
		ImageRateIndependent:            input.ImageRateIndependent,
		ImageRateMultiplier:             imageRateMultiplier,
		BatchImageDiscountMultiplier:    batchImageDiscountMultiplier,
		BatchImageHoldMultiplier:        batchImageHoldMultiplier,
		VideoRateIndependent:            input.VideoRateIndependent,
		VideoRateMultiplier:             videoRateMultiplier,
		PeakRateEnabled:                 peakRateEnabled,
		PeakStart:                       peakStart,
		PeakEnd:                         peakEnd,
		PeakRateMultiplier:              peakRateMultiplier,
		ProfitControlEnabled:            profitControlEnabled,
		ProfitMinMargin:                 profitMinMargin,
		ProfitSafetyBuffer:              profitSafetyBuffer,
		ImagePrice1K:                    imagePrice1K,
		ImagePrice2K:                    imagePrice2K,
		ImagePrice4K:                    imagePrice4K,
		VideoPrice480P:                  videoPrice480P,
		VideoPrice720P:                  videoPrice720P,
		VideoPrice1080P:                 videoPrice1080P,
		VideoModelPrices:                NormalizeVideoModelPrices(input.VideoModelPrices),
		WebSearchPricePerCall:           webSearchPricePerCall,
		SearchPricePer1k:                searchPricePer1k,
		AudioRealtimePricePerMin:        audioRealtimePricePerMin,
		AudioTTSPricePerMillionChars:    audioTTSPricePerMillionChars,
		AudioSTTPricePerHour:            audioSTTPricePerHour,
		ClaudeCodeOnly:                  input.ClaudeCodeOnly,
		FallbackGroupID:                 input.FallbackGroupID,
		FallbackGroupIDOnInvalidRequest: fallbackOnInvalidRequest,
		ModelRouting:                    input.ModelRouting,
		MCPXMLInject:                    mcpXMLInject,
		SupportedModelScopes:            input.SupportedModelScopes,
		AllowMessagesDispatch:           input.AllowMessagesDispatch,
		AllowLive:                       input.AllowLive,
		ForceOpenAIFast:                 input.ForceOpenAIFast,
		ForceOpenAIUltrafast:            input.ForceOpenAIUltrafast,
		FreeOpenAIFast:                  input.FreeOpenAIFast,
		RequireOAuthOnly:                input.RequireOAuthOnly,
		RequirePrivacySet:               input.RequirePrivacySet,
		DefaultMappedModel:              input.DefaultMappedModel,
		MessagesDispatchModelConfig:     normalizeOpenAIMessagesDispatchModelConfig(input.MessagesDispatchModelConfig),
		ModelAllowlist:                  modelAllowlist,
		// 固定账号 manifest 配置：账号绑定发生在分组创建之后，创建路径禁止开启，
		// 成员关系无从校验（前端创建对话框也不展示）。
		CodexModelsManifestConfig:   normalizeCodexModelsManifestConfig(platform, input.CodexModelsManifestConfig),
		RPMLimit:                    input.RPMLimit,
		MaxReasoningEffort:          maxReasoningEffort,
		MaxReasoningEffortOverLimit: maxReasoningEffortOverLimit,
		ReasoningEffortMappings:     reasoningEffortMappings,
		Extra:                       extra,
		SubscriptionConcurrency:     subscriptionConcurrency,
	}
	sanitizeGroupMessagesDispatchFields(group)
	sanitizeGroupOpenAIFast(group)
	if group.Platform != PlatformOpenAI && group.Platform != PlatformComposite {
		group.AllowLive = false
	}
	sanitizeGroupReasoningEffortPolicy(group)
	if err := s.groupRepo.Create(ctx, group); err != nil {
		return nil, err
	}

	// require_oauth_only: 过滤掉 apikey 类型账号
	accountIDsToCopy, err = s.filterAPIKeyAccountsForOAuthOnly(ctx, group.Platform, group.RequireOAuthOnly, accountIDsToCopy)
	if err != nil {
		return nil, err
	}

	// 如果有需要复制的账号，绑定到新分组
	if len(accountIDsToCopy) > 0 {
		if err := s.groupRepo.BindAccountsToGroup(ctx, group.ID, accountIDsToCopy); err != nil {
			return nil, fmt.Errorf("failed to bind accounts to new group: %w", err)
		}
		group.AccountCount = int64(len(accountIDsToCopy))
	}

	return group, nil
}

// normalizeLimit 将负数转换为 nil（表示无限制），0 保留（表示限额为零）
func normalizeLimit(limit *float64) *float64 {
	if limit == nil || *limit < 0 {
		return nil
	}
	return limit
}

// normalizePrice 将负数转换为 nil（表示使用默认价格），0 保留（表示免费）
func normalizePrice(price *float64) *float64 {
	if price == nil || *price < 0 {
		return nil
	}
	return price
}

// validateFallbackGroup 校验降级分组的有效性
// currentGroupID: 当前分组 ID（新建时为 0）
// fallbackGroupID: 降级分组 ID
func (s *adminServiceImpl) validateFallbackGroup(ctx context.Context, currentGroupID, fallbackGroupID int64) error {
	// 不能将自己设置为降级分组
	if currentGroupID > 0 && currentGroupID == fallbackGroupID {
		return fmt.Errorf("cannot set self as fallback group")
	}

	visited := map[int64]struct{}{}
	nextID := fallbackGroupID
	for {
		if _, seen := visited[nextID]; seen {
			return fmt.Errorf("fallback group cycle detected")
		}
		visited[nextID] = struct{}{}
		if currentGroupID > 0 && nextID == currentGroupID {
			return fmt.Errorf("fallback group cycle detected")
		}

		// 检查降级分组是否存在
		fallbackGroup, err := s.groupRepo.GetByIDLite(ctx, nextID)
		if err != nil {
			return fmt.Errorf("fallback group not found: %w", err)
		}

		// 降级分组不能启用 claude_code_only，否则会造成死循环
		if nextID == fallbackGroupID && fallbackGroup.ClaudeCodeOnly {
			return fmt.Errorf("fallback group cannot have claude_code_only enabled")
		}

		if fallbackGroup.FallbackGroupID == nil {
			return nil
		}
		nextID = *fallbackGroup.FallbackGroupID
	}
}

// validateFallbackGroupOnInvalidRequest 校验无效请求兜底分组的有效性
// currentGroupID: 当前分组 ID（新建时为 0）
// platform/subscriptionType: 当前分组的有效平台/订阅类型
// fallbackGroupID: 兜底分组 ID
func (s *adminServiceImpl) validateFallbackGroupOnInvalidRequest(ctx context.Context, currentGroupID int64, platform, subscriptionType string, fallbackGroupID int64) error {
	if platform != PlatformAnthropic && platform != PlatformAntigravity {
		return fmt.Errorf("invalid request fallback only supported for anthropic or antigravity groups")
	}
	if subscriptionType == SubscriptionTypeSubscription {
		return fmt.Errorf("subscription groups cannot set invalid request fallback")
	}
	if currentGroupID > 0 && currentGroupID == fallbackGroupID {
		return fmt.Errorf("cannot set self as invalid request fallback group")
	}

	fallbackGroup, err := s.groupRepo.GetByIDLite(ctx, fallbackGroupID)
	if err != nil {
		return fmt.Errorf("fallback group not found: %w", err)
	}
	if fallbackGroup.Platform != PlatformAnthropic {
		return fmt.Errorf("fallback group must be anthropic platform")
	}
	if fallbackGroup.SubscriptionType == SubscriptionTypeSubscription {
		return fmt.Errorf("fallback group cannot be subscription type")
	}
	if fallbackGroup.FallbackGroupIDOnInvalidRequest != nil {
		return fmt.Errorf("fallback group cannot have invalid request fallback configured")
	}
	return nil
}

func (s *adminServiceImpl) UpdateGroup(ctx context.Context, id int64, input *UpdateGroupInput) (*Group, error) {
	group, err := s.groupRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.validateSimpleModeGroupAccess(group); err != nil {
		return nil, err
	}
	if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple && input.Platform == PlatformComposite {
		return nil, infraerrors.BadRequest("SIMPLE_MODE_GROUP_NOT_BINDABLE", "composite groups are not supported in simple mode")
	}
	if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple {
		normalizeUpdateGroupInputForSimpleMode(input)
	}
	group.NormalizeExtra()
	oldSubscriptionConcurrency := group.SubscriptionConcurrencyValue()

	// 渠道缓存里存了 groupID → platform 的映射，改了平台要让它失效（见函数末尾）
	previousPlatform := group.Platform

	if input.Name != "" {
		group.Name = input.Name
	}
	if input.Description != nil {
		group.Description = *input.Description
	}
	if input.I18n != nil {
		i18n, err := normalizeGroupI18n(*input.I18n)
		if err != nil {
			return nil, err
		}
		group.I18n = i18n
	}
	if input.Platform != "" {
		group.Platform = input.Platform
	}
	if input.RateMultiplier != nil {
		if *input.RateMultiplier <= 0 {
			return nil, errors.New("rate_multiplier must be > 0")
		}
		group.RateMultiplier = *input.RateMultiplier
	}
	if input.IsExclusive != nil {
		group.IsExclusive = *input.IsExclusive
	}
	if input.Status != "" {
		group.Status = input.Status
	}
	if input.LongContextPricingEnabled != nil {
		group.LongContextPricingEnabled = *input.LongContextPricingEnabled
	}
	if input.ModelPricing != nil {
		modelPricing, normalizeErr := normalizeGroupModelPricing(group.Platform, *input.ModelPricing)
		if normalizeErr != nil {
			return nil, normalizeErr
		}
		group.ModelPricing = modelPricing
	}

	// 订阅相关字段
	if input.SubscriptionType != "" {
		group.SubscriptionType = input.SubscriptionType
	}
	// 限额字段：nil 表示不修改，负数表示"无限制"，0 表示"不允许用量"，正数表示具体限额。
	if input.DailyLimitUSD != nil {
		group.DailyLimitUSD = normalizeLimit(input.DailyLimitUSD)
	}
	if input.WeeklyLimitUSD != nil {
		group.WeeklyLimitUSD = normalizeLimit(input.WeeklyLimitUSD)
	}
	if input.MonthlyLimitUSD != nil {
		group.MonthlyLimitUSD = normalizeLimit(input.MonthlyLimitUSD)
	}
	// 图片生成计费配置：负数表示清除（使用默认价格）
	if input.AllowImageGeneration != nil {
		group.AllowImageGeneration = *input.AllowImageGeneration
	}
	if input.AllowBatchImageGeneration != nil {
		group.AllowBatchImageGeneration = *input.AllowBatchImageGeneration
	}
	if !group.AllowImageGeneration || group.Platform != PlatformGemini {
		group.AllowBatchImageGeneration = false
	}
	if input.ImageCountBilling != nil {
		group.ImageCountBilling = *input.ImageCountBilling
	}
	if !group.AllowImageGeneration || (group.Platform != PlatformComposite && group.Platform != PlatformOpenAI) {
		group.ImageCountBilling = false
	}
	if input.ImageRateIndependent != nil {
		group.ImageRateIndependent = *input.ImageRateIndependent
	}
	if input.ImageRateMultiplier != nil {
		if *input.ImageRateMultiplier < 0 {
			return nil, errors.New("image_rate_multiplier must be >= 0")
		}
		group.ImageRateMultiplier = *input.ImageRateMultiplier
	}
	if input.BatchImageDiscountMultiplier != nil {
		if *input.BatchImageDiscountMultiplier < 0 {
			return nil, errors.New("batch_image_discount_multiplier must be >= 0")
		}
		group.BatchImageDiscountMultiplier = *input.BatchImageDiscountMultiplier
	}
	if input.BatchImageHoldMultiplier != nil {
		if *input.BatchImageHoldMultiplier < 0 {
			return nil, errors.New("batch_image_hold_multiplier must be >= 0")
		}
		group.BatchImageHoldMultiplier = *input.BatchImageHoldMultiplier
	}
	// 仅在本次更新显式触碰任一比例时校验合并后的不变式（hold >= discount），
	// 避免存量脏数据阻塞其他字段的正常更新（提交侧另有钳制兜底）。
	if (input.BatchImageDiscountMultiplier != nil || input.BatchImageHoldMultiplier != nil) &&
		group.BatchImageHoldMultiplier < group.BatchImageDiscountMultiplier {
		return nil, errors.New("batch_image_hold_multiplier must be >= batch_image_discount_multiplier")
	}
	if input.VideoRateIndependent != nil {
		group.VideoRateIndependent = *input.VideoRateIndependent
	}
	if input.VideoRateMultiplier != nil {
		if *input.VideoRateMultiplier < 0 {
			return nil, errors.New("video_rate_multiplier must be >= 0")
		}
		group.VideoRateMultiplier = *input.VideoRateMultiplier
	}
	if input.PeakRateEnabled != nil {
		group.PeakRateEnabled = *input.PeakRateEnabled
	}
	if input.PeakStart != nil {
		group.PeakStart = *input.PeakStart
	}
	if input.PeakEnd != nil {
		group.PeakEnd = *input.PeakEnd
	}
	if input.PeakRateMultiplier != nil {
		group.PeakRateMultiplier = *input.PeakRateMultiplier
	}
	// 先归一化（非订阅分组——含本次更新转为非订阅——静默清空高峰配置，清洗停用状态下的脏字段），
	// 再收敛校验：Update 可能只传部分 peak 字段，需对合并后的最终配置统一校验，
	// 防止单独修改 start/end 导致最终 start>=end 等非法配置入库。与 CreateGroup 同一收口。
	group.PeakRateEnabled, group.PeakStart, group.PeakEnd, group.PeakRateMultiplier = NormalizePeakRateConfig(group.SubscriptionType, group.PeakRateEnabled, group.PeakStart, group.PeakEnd, group.PeakRateMultiplier)
	if err := ValidatePeakRateConfig(group.SubscriptionType, group.PeakRateEnabled, group.PeakStart, group.PeakEnd, group.PeakRateMultiplier); err != nil {
		return nil, infraerrors.BadRequest("INVALID_PEAK_RATE_CONFIG", err.Error())
	}
	if input.ProfitControlEnabled != nil {
		group.ProfitControlEnabled = *input.ProfitControlEnabled
	}
	if input.ProfitMinMargin != nil {
		group.ProfitMinMargin = *input.ProfitMinMargin
	}
	if input.ProfitSafetyBuffer != nil {
		group.ProfitSafetyBuffer = *input.ProfitSafetyBuffer
	}
	// 利润控制与高峰同一收口：按合并后的最终平台归一化（转到不支持平台时静默重置），
	// 再对合并后的最终配置统一校验，防止部分字段更新拼出非法组合入库。
	group.ProfitControlEnabled, group.ProfitMinMargin, group.ProfitSafetyBuffer = NormalizeProfitControlConfig(group.Platform, group.ProfitControlEnabled, group.ProfitMinMargin, group.ProfitSafetyBuffer)
	if err := ValidateProfitControlConfig(group.Platform, group.ProfitControlEnabled, group.ProfitMinMargin, group.ProfitSafetyBuffer); err != nil {
		return nil, err
	}
	if input.ImagePrice1K != nil {
		group.ImagePrice1K = normalizePrice(input.ImagePrice1K)
	}
	if input.ImagePrice2K != nil {
		group.ImagePrice2K = normalizePrice(input.ImagePrice2K)
	}
	if input.ImagePrice4K != nil {
		group.ImagePrice4K = normalizePrice(input.ImagePrice4K)
	}
	if input.VideoPrice480P != nil {
		group.VideoPrice480P = normalizePrice(input.VideoPrice480P)
	}
	if input.VideoPrice720P != nil {
		group.VideoPrice720P = normalizePrice(input.VideoPrice720P)
	}
	if input.VideoPrice1080P != nil {
		group.VideoPrice1080P = normalizePrice(input.VideoPrice1080P)
	}
	// nil = leave unchanged; empty map = clear per-model prices.
	if input.VideoModelPrices != nil {
		group.VideoModelPrices = NormalizeVideoModelPrices(input.VideoModelPrices)
	}
	if input.WebSearchPricePerCall != nil {
		group.WebSearchPricePerCall = normalizePrice(input.WebSearchPricePerCall)
	}
	if input.SearchPricePer1k != nil {
		group.SearchPricePer1k = normalizePrice(input.SearchPricePer1k)
	}
	if input.AudioRealtimePricePerMin != nil {
		group.AudioRealtimePricePerMin = normalizePrice(input.AudioRealtimePricePerMin)
	}
	if input.AudioTTSPricePerMillionChars != nil {
		group.AudioTTSPricePerMillionChars = normalizePrice(input.AudioTTSPricePerMillionChars)
	}
	if input.AudioSTTPricePerHour != nil {
		group.AudioSTTPricePerHour = normalizePrice(input.AudioSTTPricePerHour)
	}

	// Claude Code 客户端限制
	if input.ClaudeCodeOnly != nil {
		group.ClaudeCodeOnly = *input.ClaudeCodeOnly
	}
	if input.FallbackGroupID != nil {
		// 校验降级分组
		if *input.FallbackGroupID > 0 {
			if err := s.validateFallbackGroup(ctx, id, *input.FallbackGroupID); err != nil {
				return nil, err
			}
			group.FallbackGroupID = input.FallbackGroupID
		} else {
			// 传入 0 或负数表示清除降级分组
			group.FallbackGroupID = nil
		}
	}
	fallbackOnInvalidRequest := group.FallbackGroupIDOnInvalidRequest
	if input.FallbackGroupIDOnInvalidRequest != nil {
		if *input.FallbackGroupIDOnInvalidRequest > 0 {
			fallbackOnInvalidRequest = input.FallbackGroupIDOnInvalidRequest
		} else {
			fallbackOnInvalidRequest = nil
		}
	}
	if fallbackOnInvalidRequest != nil {
		if err := s.validateFallbackGroupOnInvalidRequest(ctx, id, group.Platform, group.SubscriptionType, *fallbackOnInvalidRequest); err != nil {
			return nil, err
		}
	}
	group.FallbackGroupIDOnInvalidRequest = fallbackOnInvalidRequest

	// 模型路由配置
	if input.ModelRouting != nil {
		group.ModelRouting = input.ModelRouting
	}
	if input.ModelRoutingEnabled != nil {
		group.ModelRoutingEnabled = *input.ModelRoutingEnabled
	}
	if input.MCPXMLInject != nil {
		group.MCPXMLInject = *input.MCPXMLInject
	}

	// 支持的模型系列（仅 antigravity 平台使用）
	if input.SupportedModelScopes != nil {
		group.SupportedModelScopes = *input.SupportedModelScopes
	}

	// OpenAI Messages 调度配置
	if input.AllowMessagesDispatch != nil {
		group.AllowMessagesDispatch = *input.AllowMessagesDispatch
	}
	if input.AllowLive != nil {
		group.AllowLive = *input.AllowLive
	}
	if input.ForceOpenAIFast != nil {
		group.ForceOpenAIFast = *input.ForceOpenAIFast
	}
	if input.ForceOpenAIUltrafast != nil {
		group.ForceOpenAIUltrafast = *input.ForceOpenAIUltrafast
	}
	if input.FreeOpenAIFast != nil {
		group.FreeOpenAIFast = *input.FreeOpenAIFast
	}
	if input.RequireOAuthOnly != nil {
		group.RequireOAuthOnly = *input.RequireOAuthOnly
	}
	if input.RequirePrivacySet != nil {
		group.RequirePrivacySet = *input.RequirePrivacySet
	}
	if input.DefaultMappedModel != nil {
		group.DefaultMappedModel = *input.DefaultMappedModel
	}
	if input.MessagesDispatchModelConfig != nil {
		group.MessagesDispatchModelConfig = normalizeOpenAIMessagesDispatchModelConfig(*input.MessagesDispatchModelConfig)
	}
	if input.ModelAllowlist != nil {
		modelAllowlist, err := normalizeGroupModelAllowlist(*input.ModelAllowlist)
		if err != nil {
			return nil, err
		}
		group.ModelAllowlist = modelAllowlist
	}
	if input.CodexModelsManifestConfig != nil {
		group.CodexModelsManifestConfig = *input.CodexModelsManifestConfig
	}
	if input.RPMLimit != nil {
		group.RPMLimit = *input.RPMLimit
	}
	if input.MaxReasoningEffort != nil {
		maxReasoningEffort, err := normalizeMaxReasoningEffortForPlatform(group.Platform, *input.MaxReasoningEffort)
		if err != nil {
			return nil, infraerrors.Newf(http.StatusBadRequest, "INVALID_MAX_REASONING_EFFORT", "%v", err)
		}
		group.MaxReasoningEffort = maxReasoningEffort
	}
	if input.MaxReasoningEffortOverLimit != nil {
		maxReasoningEffortOverLimit, err := normalizeMaxReasoningEffortOverLimitForPlatform(group.Platform, *input.MaxReasoningEffortOverLimit)
		if err != nil {
			return nil, infraerrors.Newf(http.StatusBadRequest, "INVALID_MAX_REASONING_EFFORT_OVER_LIMIT", "%v", err)
		}
		group.MaxReasoningEffortOverLimit = maxReasoningEffortOverLimit
	}
	if input.ReasoningEffortMappings != nil {
		reasoningEffortMappings, err := NormalizeReasoningEffortMappings(group.Platform, *input.ReasoningEffortMappings)
		if err != nil {
			return nil, infraerrors.Newf(http.StatusBadRequest, "INVALID_REASONING_EFFORT_MAPPING", "%v", err)
		}
		group.ReasoningEffortMappings = reasoningEffortMappings
	}
	if input.Extra != nil {
		if err := input.Extra.ValidateManagedPatch(); err != nil {
			return nil, err
		}
		patch := input.Extra.Clone()
		if patch.Subscription != nil && patch.Subscription.UsableGroupIDs != nil {
			ids, err := validateSubscriptionUsableGroups(ctx, s.groupRepo, group, patch.Subscription.UsableGroupIDs)
			if err != nil {
				return nil, err
			}
			patch.Subscription.UsableGroupIDs = ids
		}
		group.Extra = group.Extra.MergeManaged(patch)
	}
	// The nested extra value wins when both compatibility forms are supplied.
	extraConcurrencyProvided := input.Extra != nil && input.Extra.Subscription != nil && input.Extra.Subscription.Concurrency != nil
	if input.SubscriptionConcurrency != nil && !extraConcurrencyProvided {
		if *input.SubscriptionConcurrency < 0 {
			return nil, errors.New("subscription_concurrency must be >= 0")
		}
		group.SetSubscriptionConcurrency(*input.SubscriptionConcurrency)
	}
	group.NormalizeExtra()
	scopeProvided := input.Extra != nil && input.Extra.Subscription != nil && input.Extra.Subscription.UsableGroupIDs != nil
	if !scopeProvided && group.IsSubscriptionType() && group.Platform != previousPlatform {
		// A platform change must validate the retained scope even when it is omitted.
		// Other edits keep historical unavailable targets without revalidating them.
		if _, err := validateSubscriptionUsableGroups(ctx, s.groupRepo, group, group.Extra.Subscription.UsableGroupIDs); err != nil {
			return nil, err
		}
	}
	if err := group.Extra.Validate(); err != nil {
		return nil, err
	}
	sanitizeGroupMessagesDispatchFields(group)
	sanitizeGroupOpenAIFast(group)
	if group.Platform != PlatformOpenAI && group.Platform != PlatformComposite {
		group.AllowLive = false
	}
	sanitizeGroupReasoningEffortPolicy(group)
	// 固定账号 manifest 配置：按最终平台归一化（切出 openai 平台时静默归零，
	// 与 ForceOpenAIFast 同一收口）；校验仅在本次显式携带配置时进行，
	// 避免脏 ID 阻塞无关字段更新。
	group.CodexModelsManifestConfig = normalizeCodexModelsManifestConfig(group.Platform, group.CodexModelsManifestConfig)
	if input.CodexModelsManifestConfig != nil {
		if err := s.validateCodexModelsManifestConfig(ctx, id, group.CodexModelsManifestConfig); err != nil {
			return nil, err
		}
	}

	// Only an explicit scope patch may overwrite the shared list. In particular,
	// an unrelated edit must not write a stale list read before a plan save.
	usableIDs := group.Extra.Subscription.UsableGroupIDs
	if !scopeProvided {
		group.Extra.Subscription.UsableGroupIDs = nil
	}
	err = s.groupRepo.Update(ctx, group)
	group.Extra.Subscription.UsableGroupIDs = usableIDs
	if err != nil {
		return nil, err
	}

	if invalidator, ok := s.subscriptionConcurrencyRecalculator.(subscriptionGroupInvalidator); ok {
		invalidator.InvalidateGroupSubscriptions(ctx, id)
	}
	if s.authCacheInvalidator != nil {
		s.authCacheInvalidator.InvalidateAuthCacheByGroupID(ctx, id)
	}
	if (input.SubscriptionConcurrency != nil || extraConcurrencyProvided) && group.SubscriptionConcurrencyValue() != oldSubscriptionConcurrency {
		s.recalculateActiveSubscriptionUsersForGroupBestEffort(ctx, id)
	}

	// 平台变了就失效渠道缓存：该缓存持有 groupID → platform，而渠道定价 / 模型映射 /
	// 模型白名单都按平台严格隔离。不失效的话，缓存最长 10 分钟仍按旧平台匹配，
	// 期间定价查不到会静默回落到 LiteLLM 价格表、映射与白名单也不生效。
	if group.Platform != previousPlatform && s.channelCacheInvalidator != nil {
		s.channelCacheInvalidator.InvalidateCache()
	}

	// 如果指定了复制账号的源分组，同步绑定（替换当前分组的账号）
	if len(input.CopyAccountsFromGroupIDs) > 0 {
		// 去重源分组 IDs
		seen := make(map[int64]struct{})
		uniqueSourceGroupIDs := make([]int64, 0, len(input.CopyAccountsFromGroupIDs))
		for _, srcGroupID := range input.CopyAccountsFromGroupIDs {
			// 校验：源分组不能是自身
			if srcGroupID == id {
				return nil, fmt.Errorf("cannot copy accounts from self")
			}
			// 去重
			if _, exists := seen[srcGroupID]; !exists {
				seen[srcGroupID] = struct{}{}
				uniqueSourceGroupIDs = append(uniqueSourceGroupIDs, srcGroupID)
			}
		}

		// 校验源分组的平台是否与当前分组一致
		for _, srcGroupID := range uniqueSourceGroupIDs {
			srcGroup, err := s.groupRepo.GetByIDLite(ctx, srcGroupID)
			if err != nil {
				return nil, fmt.Errorf("source group %d not found: %w", srcGroupID, err)
			}
			if !canCopyAccountsFromGroupPlatform(group.Platform, srcGroup.Platform) {
				return nil, fmt.Errorf("source group %d platform mismatch: expected %s, got %s", srcGroupID, group.Platform, srcGroup.Platform)
			}
		}

		// 获取所有源分组的账号（去重）
		accountIDsToCopy, err := s.groupRepo.GetAccountIDsByGroupIDs(ctx, uniqueSourceGroupIDs)
		if err != nil {
			return nil, fmt.Errorf("failed to get accounts from source groups: %w", err)
		}

		// 先清空当前分组的所有账号绑定
		if _, err := s.groupRepo.DeleteAccountGroupsByGroupID(ctx, id); err != nil {
			return nil, fmt.Errorf("failed to clear existing account bindings: %w", err)
		}

		// require_oauth_only: 过滤掉 apikey 类型账号
		accountIDsToCopy, err = s.filterAPIKeyAccountsForOAuthOnly(ctx, group.Platform, group.RequireOAuthOnly, accountIDsToCopy)
		if err != nil {
			return nil, err
		}

		// 再绑定源分组的账号
		if len(accountIDsToCopy) > 0 {
			if err := s.groupRepo.BindAccountsToGroup(ctx, id, accountIDsToCopy); err != nil {
				return nil, fmt.Errorf("failed to bind accounts to group: %w", err)
			}
		}
	}

	return group, nil
}

func normalizeGroupModelPricing(platform string, pricing []ChannelModelPricing) ([]ChannelModelPricing, error) {
	out := make([]ChannelModelPricing, len(pricing))
	for i := range pricing {
		out[i] = pricing[i].Clone()
		out[i].ID = 0
		out[i].ChannelID = 0
		if out[i].TimePricing != nil && len(out[i].TimePricing.Periods) > 0 {
			return nil, infraerrors.BadRequest(
				"GROUP_MODEL_TIME_PRICING_UNSUPPORTED",
				"group model pricing does not support time pricing",
			)
		}
		if strings.TrimSpace(out[i].Platform) == "" {
			out[i].Platform = platform
		}
		for j := range out[i].Models {
			out[i].Models[j] = strings.TrimSpace(out[i].Models[j])
		}
		if len(out[i].Models) == 0 {
			return nil, infraerrors.New(http.StatusBadRequest, "GROUP_MODEL_PRICING_MODELS_REQUIRED", "group model pricing entry requires at least one model")
		}
	}
	if err := validatePricingEntries(out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *adminServiceImpl) recalculateActiveSubscriptionUsersForGroup(ctx context.Context, groupID int64) error {
	if s.userSubRepo == nil || s.subscriptionConcurrencyRecalculator == nil {
		return nil
	}
	userIDs, err := s.userSubRepo.ListActiveUserIDsByGroupID(ctx, groupID)
	if err != nil {
		return err
	}
	var errs []error
	for _, userID := range dedupeInt64PreserveOrder(userIDs) {
		if err := s.subscriptionConcurrencyRecalculator.RecalculateUserConcurrency(ctx, userID); err != nil {
			err = fmt.Errorf("user %d: %w", userID, err)
			logger.LegacyPrintf("service.admin", "recalculate subscription concurrency for group failed: group_id=%d %v", groupID, err)
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (s *adminServiceImpl) recalculateActiveSubscriptionUsersForGroupBestEffort(ctx context.Context, groupID int64) {
	if err := s.recalculateActiveSubscriptionUsersForGroup(ctx, groupID); err != nil {
		logger.LegacyPrintf("service.admin", "recalculate subscription concurrency for group best-effort failed: group_id=%d err=%v", groupID, err)
	}
}

func dedupeInt64PreserveOrder(values []int64) []int64 {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[int64]struct{}, len(values))
	out := make([]int64, 0, len(values))
	for _, value := range values {
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

func (s *adminServiceImpl) DeleteGroup(ctx context.Context, id int64) error {
	return s.deleteGroup(ctx, id, false)
}

func (s *adminServiceImpl) DeleteGroupIfEmpty(ctx context.Context, id int64) error {
	return s.deleteGroup(ctx, id, true)
}

func (s *adminServiceImpl) deleteGroup(ctx context.Context, id int64, requireEmpty bool) error {
	if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple {
		group, err := s.groupRepo.GetByIDLite(ctx, id)
		if err != nil {
			return err
		}
		if err := s.validateSimpleModeGroupAccess(group); err != nil {
			return err
		}
	}
	if requireEmpty && s.emptyGroupDeleteRepo == nil {
		return fmt.Errorf("guarded group deletion is unavailable")
	}

	if s.authCacheInvalidator != nil {
		// 必须在级联删除前按分组失效，路由表被删除后将无法发现仅通过路由绑定的 Key。
		s.authCacheInvalidator.InvalidateAuthCacheByGroupID(ctx, id)
	}

	var affectedUserIDs []int64
	var err error
	if requireEmpty {
		affectedUserIDs, err = s.emptyGroupDeleteRepo.DeleteCascadeIfEmpty(ctx, id)
	} else {
		affectedUserIDs, err = s.groupRepo.DeleteCascade(ctx, id)
	}
	if err != nil {
		return err
	}
	// 注意：user_group_rate_multipliers 表通过外键 ON DELETE CASCADE 自动清理
	uniqueAffectedUserIDs := dedupeInt64PreserveOrder(affectedUserIDs)
	if invalidator, ok := s.subscriptionConcurrencyRecalculator.(interface{ invalidateSubscriptionCaches(int64, int64) error }); ok {
		for _, userID := range uniqueAffectedUserIDs {
			if err := invalidator.invalidateSubscriptionCaches(userID, id); err != nil {
				logger.LegacyPrintf("service.admin", "invalidate subscription qualification after group delete failed: group_id=%d user_id=%d err=%v", id, userID, err)
			}
		}
	}
	if s.subscriptionConcurrencyRecalculator != nil {
		for _, userID := range uniqueAffectedUserIDs {
			if err := s.subscriptionConcurrencyRecalculator.RecalculateUserConcurrency(ctx, userID); err != nil {
				logger.LegacyPrintf("service.admin", "recalculate subscription concurrency after group delete failed: group_id=%d user_id=%d err=%v", id, userID, err)
			}
		}
	}

	// 事务成功后，异步失效受影响用户的订阅缓存
	if len(uniqueAffectedUserIDs) > 0 && s.billingCacheService != nil {
		groupID := id
		go func(userIDs []int64) {
			cacheCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			for _, userID := range userIDs {
				if err := s.billingCacheService.InvalidateSubscription(cacheCtx, userID, groupID); err != nil {
					logger.LegacyPrintf("service.admin", "invalidate subscription cache failed: user_id=%d group_id=%d err=%v", userID, groupID, err)
				}
			}
		}(uniqueAffectedUserIDs)
	}

	return nil
}

func (s *adminServiceImpl) GetGroupAPIKeys(ctx context.Context, groupID int64, page, pageSize int) ([]APIKey, int64, error) {
	params := pagination.PaginationParams{Page: page, PageSize: pageSize}
	keys, result, err := s.apiKeyRepo.ListByGroupID(ctx, groupID, params)
	if err != nil {
		return nil, 0, err
	}
	return keys, result.Total, nil
}

func (s *adminServiceImpl) GetGroupRateMultipliers(ctx context.Context, groupID int64) ([]UserGroupRateEntry, error) {
	if err := s.ValidateSimpleModeGroupOperation(AdminGroupOperationMultiplier); err != nil {
		return nil, err
	}
	if s.userGroupRateRepo == nil {
		return nil, nil
	}
	return s.userGroupRateRepo.GetByGroupID(ctx, groupID)
}

func (s *adminServiceImpl) ClearGroupRateMultipliers(ctx context.Context, groupID int64) error {
	if err := s.ValidateSimpleModeGroupOperation(AdminGroupOperationMultiplier); err != nil {
		return err
	}
	if s.userGroupRateRepo == nil {
		return nil
	}
	return s.userGroupRateRepo.DeleteByGroupID(ctx, groupID)
}

func (s *adminServiceImpl) BatchSetGroupRateMultipliers(ctx context.Context, groupID int64, entries []GroupRateMultiplierInput) error {
	if err := s.ValidateSimpleModeGroupOperation(AdminGroupOperationMultiplier); err != nil {
		return err
	}
	if s.userGroupRateRepo == nil {
		return nil
	}
	for _, e := range entries {
		if e.RateMultiplier <= 0 {
			return fmt.Errorf("rate_multiplier must be > 0 (user_id=%d)", e.UserID)
		}
	}
	return s.userGroupRateRepo.SyncGroupRateMultipliers(ctx, groupID, entries)
}

func (s *adminServiceImpl) ClearGroupRPMOverrides(ctx context.Context, groupID int64) error {
	if err := s.ValidateSimpleModeGroupOperation(AdminGroupOperationRPMOverride); err != nil {
		return err
	}
	if s.userGroupRateRepo == nil {
		return nil
	}
	if err := s.userGroupRateRepo.ClearGroupRPMOverrides(ctx, groupID); err != nil {
		return err
	}
	// RPM override 已嵌入 auth cache snapshot (v7)，变更后必须失效相关缓存。
	if s.authCacheInvalidator != nil {
		s.authCacheInvalidator.InvalidateAuthCacheByGroupID(ctx, groupID)
	}
	return nil
}

func (s *adminServiceImpl) BatchSetGroupRPMOverrides(ctx context.Context, groupID int64, entries []GroupRPMOverrideInput) error {
	if err := s.ValidateSimpleModeGroupOperation(AdminGroupOperationRPMOverride); err != nil {
		return err
	}
	if s.userGroupRateRepo == nil {
		return nil
	}
	for _, e := range entries {
		if e.RPMOverride != nil && *e.RPMOverride < 0 {
			return infraerrors.BadRequest("INVALID_RPM_OVERRIDE", fmt.Sprintf("rpm_override must be >= 0 (user_id=%d)", e.UserID))
		}
	}
	if err := s.userGroupRateRepo.SyncGroupRPMOverrides(ctx, groupID, entries); err != nil {
		return err
	}
	// RPM override 已嵌入 auth cache snapshot (v7)，变更后必须失效相关缓存。
	if s.authCacheInvalidator != nil {
		s.authCacheInvalidator.InvalidateAuthCacheByGroupID(ctx, groupID)
	}
	return nil
}

func (s *adminServiceImpl) UpdateGroupSortOrders(ctx context.Context, updates []GroupSortOrderUpdate) error {
	if err := s.ValidateSimpleModeGroupOperation(AdminGroupOperationSort); err != nil {
		return err
	}
	return s.groupRepo.UpdateSortOrders(ctx, updates)
}

type apiKeyGroupRouteRepositoryProvider interface {
	APIKeyGroupRouteRepository() APIKeyGroupRouteRepository
}

func (s *adminServiceImpl) apiKeyGroupRouteRepository() APIKeyGroupRouteRepository {
	if s == nil {
		return nil
	}
	if s.groupRouteRepo != nil {
		return s.groupRouteRepo
	}
	if provider, ok := s.authCacheInvalidator.(apiKeyGroupRouteRepositoryProvider); ok {
		if repo := provider.APIKeyGroupRouteRepository(); repo != nil {
			return repo
		}
	}
	if repo, ok := s.apiKeyRepo.(APIKeyGroupRouteRepository); ok {
		return repo
	}
	return nil
}

func normalizeAdminAPIKeyRouteGroupIDs(groupIDs []int64) ([]int64, error) {
	seen := make(map[int64]struct{}, len(groupIDs))
	out := make([]int64, 0, len(groupIDs))
	for _, id := range groupIDs {
		if id <= 0 {
			return nil, infraerrors.BadRequest("INVALID_GROUP_ID", "billing_group_ids must contain positive group ids")
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	if len(out) == 0 {
		return nil, ErrAPIKeyBillingGroupsRequired
	}
	return out, nil
}

type adminAPIKeyGroupGrant struct {
	GroupID   int64
	GroupName string
}

func (s *adminServiceImpl) loadAndValidateAdminRouteGroups(ctx context.Context, apiKey *APIKey, groupIDs []int64) ([]*Group, []adminAPIKeyGroupGrant, error) {
	groups := make([]*Group, 0, len(groupIDs))
	grants := make([]adminAPIKeyGroupGrant, 0, len(groupIDs))
	for _, id := range groupIDs {
		group, err := s.groupRepo.GetByID(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		if group.Status != StatusActive {
			return nil, nil, infraerrors.BadRequest("GROUP_NOT_ACTIVE", "target group is not active")
		}
		if !isGroupBindableBySubscriptionScope(group) {
			return nil, nil, ErrGroupNotAllowed
		}
		if group.IsSubscriptionType() {
			if s.userSubRepo == nil {
				return nil, nil, infraerrors.InternalServer("SUBSCRIPTION_REPOSITORY_UNAVAILABLE", "subscription repository is not configured")
			}
			if _, err := s.userSubRepo.GetActiveByUserIDAndGroupID(ctx, apiKey.UserID, id); err != nil {
				if errors.Is(err, ErrSubscriptionNotFound) {
					return nil, nil, infraerrors.BadRequest("SUBSCRIPTION_REQUIRED", "user does not have an active subscription for this group")
				}
				return nil, nil, err
			}
		} else if group.IsExclusive && !apiKeyUserAllowsGroup(apiKey, id) {
			if s.userRepo == nil {
				return nil, nil, infraerrors.InternalServer("USER_REPOSITORY_UNAVAILABLE", "user repository is not configured")
			}
			grants = append(grants, adminAPIKeyGroupGrant{GroupID: id, GroupName: group.Name})
		}
		groups = append(groups, group)
	}
	return groups, grants, nil
}

func apiKeyUserAllowsGroup(apiKey *APIKey, groupID int64) bool {
	return apiKey != nil && apiKey.User != nil && containsInt64(apiKey.User.AllowedGroups, groupID)
}

// AdminUpdateAPIKeyGroupID 管理员修改 API Key 分组绑定
// groupID: nil=不修改, 指向0=解绑, 指向正整数=绑定到目标分组
func (s *adminServiceImpl) AdminUpdateAPIKeyGroupID(ctx context.Context, keyID int64, groupID *int64, multiGroupRoutingEnabled *bool, billingGroupIDs *[]int64) (*AdminUpdateAPIKeyGroupIDResult, error) {
	apiKey, err := s.apiKeyRepo.GetByID(ctx, keyID)
	if err != nil {
		return nil, err
	}

	if groupID == nil && multiGroupRoutingEnabled == nil && billingGroupIDs == nil {
		// nil 表示不修改，直接返回
		return &AdminUpdateAPIKeyGroupIDResult{APIKey: apiKey}, nil
	}

	if groupID != nil && *groupID < 0 {
		return nil, infraerrors.BadRequest("INVALID_GROUP_ID", "group_id must be non-negative")
	}

	result := &AdminUpdateAPIKeyGroupIDResult{}
	originalAPIKey := *apiKey
	var routeAfterUpdate *APIKeyGroupRoute
	var currentRoute *APIKeyGroupRoute
	var pendingGrants []adminAPIKeyGroupGrant
	groupRouteRepo := s.apiKeyGroupRouteRepository()
	routeShouldEnable := false
	routeShouldDisable := false
	routeShouldUnbind := false
	routeDisableFallback := int64(0)

	if multiGroupRoutingEnabled != nil || billingGroupIDs != nil {
		if groupRouteRepo == nil {
			return nil, infraerrors.InternalServer("API_KEY_GROUP_ROUTE_REPOSITORY_UNAVAILABLE", "api key group route repository is not configured")
		}
	}
	if groupRouteRepo != nil && (groupID != nil || multiGroupRoutingEnabled != nil || billingGroupIDs != nil) {
		currentRoute, err = groupRouteRepo.GetByAPIKeyID(ctx, apiKey.ID)
		if err != nil && infraerrors.Code(err) != http.StatusNotFound {
			return nil, fmt.Errorf("get api key group route: %w", err)
		}
	}

	if multiGroupRoutingEnabled != nil || billingGroupIDs != nil {
		if s.groupRepo == nil {
			return nil, infraerrors.InternalServer("GROUP_REPOSITORY_UNAVAILABLE", "group repository is not configured")
		}
		if multiGroupRoutingEnabled != nil && *multiGroupRoutingEnabled {
			var routeGroupIDs []int64
			if billingGroupIDs != nil {
				if len(*billingGroupIDs) == 0 {
					return nil, ErrAPIKeyBillingGroupsRequired
				}
				routeGroupIDs = cloneInt64Slice(*billingGroupIDs)
			} else if currentRoute != nil && len(currentRoute.GroupIDs) > 0 {
				routeGroupIDs = cloneInt64Slice(currentRoute.GroupIDs)
			} else if groupID != nil && *groupID > 0 {
				routeGroupIDs = []int64{*groupID}
			} else if apiKey.GroupID != nil {
				routeGroupIDs = []int64{*apiKey.GroupID}
			} else {
				return nil, ErrAPIKeyBillingGroupsRequired
			}
			var err error
			routeGroupIDs, err = normalizeAdminAPIKeyRouteGroupIDs(routeGroupIDs)
			if err != nil {
				return nil, err
			}
			groups, grants, err := s.loadAndValidateAdminRouteGroups(ctx, apiKey, routeGroupIDs)
			if err != nil {
				return nil, err
			}
			pendingGrants = grants
			fallbackGroupID := routeGroupIDs[0]
			apiKey.GroupID = &fallbackGroupID
			apiKey.Group = groups[0]
			routeAfterUpdate = &APIKeyGroupRoute{APIKeyID: apiKey.ID, GroupIDs: cloneInt64Slice(routeGroupIDs)}
			routeShouldEnable = true
		} else if multiGroupRoutingEnabled != nil && !*multiGroupRoutingEnabled {
			fallbackGroupID := int64(0)
			if groupID != nil {
				if *groupID <= 0 {
					return nil, ErrAPIKeyGroupRequired
				}
				fallbackGroupID = *groupID
			} else if currentRoute != nil && len(currentRoute.GroupIDs) > 0 {
				fallbackGroupID = currentRoute.GroupIDs[0]
			} else if apiKey.GroupID != nil {
				fallbackGroupID = *apiKey.GroupID
			} else {
				return nil, ErrAPIKeyGroupRequired
			}
			groups, grants, err := s.loadAndValidateAdminRouteGroups(ctx, apiKey, []int64{fallbackGroupID})
			if err != nil {
				return nil, err
			}
			pendingGrants = grants
			apiKey.GroupID = &fallbackGroupID
			apiKey.Group = groups[0]
			routeAfterUpdate = nil
			routeShouldDisable = true
			routeDisableFallback = fallbackGroupID
		} else if billingGroupIDs != nil {
			if len(*billingGroupIDs) == 0 {
				return nil, ErrAPIKeyBillingGroupsRequired
			}
			routeGroupIDs, err := normalizeAdminAPIKeyRouteGroupIDs(cloneInt64Slice(*billingGroupIDs))
			if err != nil {
				return nil, err
			}
			groups, grants, err := s.loadAndValidateAdminRouteGroups(ctx, apiKey, routeGroupIDs)
			if err != nil {
				return nil, err
			}
			pendingGrants = grants
			fallbackGroupID := routeGroupIDs[0]
			apiKey.GroupID = &fallbackGroupID
			apiKey.Group = groups[0]
			routeAfterUpdate = &APIKeyGroupRoute{APIKeyID: apiKey.ID, GroupIDs: routeGroupIDs}
			routeShouldEnable = true
		}
	}

	if groupID != nil && multiGroupRoutingEnabled == nil && billingGroupIDs == nil && currentRoute != nil {
		if *groupID == 0 {
			apiKey.GroupID = nil
			apiKey.Group = nil
			routeShouldUnbind = true
		} else {
			if s.groupRepo == nil {
				return nil, infraerrors.InternalServer("GROUP_REPOSITORY_UNAVAILABLE", "group repository is not configured")
			}
			routeGroupIDs := make([]int64, 0, len(currentRoute.GroupIDs)+1)
			routeGroupIDs = append(routeGroupIDs, *groupID)
			for _, existingGroupID := range currentRoute.GroupIDs {
				if existingGroupID != *groupID {
					routeGroupIDs = append(routeGroupIDs, existingGroupID)
				}
			}
			var err error
			routeGroupIDs, err = normalizeAdminAPIKeyRouteGroupIDs(routeGroupIDs)
			if err != nil {
				return nil, err
			}
			groups, grants, err := s.loadAndValidateAdminRouteGroups(ctx, apiKey, routeGroupIDs)
			if err != nil {
				return nil, err
			}
			pendingGrants = grants
			primaryGroupID := routeGroupIDs[0]
			apiKey.GroupID = &primaryGroupID
			apiKey.Group = groups[0]
			routeAfterUpdate = &APIKeyGroupRoute{APIKeyID: apiKey.ID, GroupIDs: routeGroupIDs}
			routeShouldEnable = true
		}
	}

	if groupID != nil && !routeShouldEnable && !routeShouldDisable && !routeShouldUnbind {
		if *groupID == 0 {
			// 0 表示解绑分组（不修改 user_allowed_groups，避免影响用户其他 Key）
			apiKey.GroupID = nil
			apiKey.Group = nil
		} else {
			groups, grants, err := s.loadAndValidateAdminRouteGroups(ctx, apiKey, []int64{*groupID})
			if err != nil {
				return nil, err
			}

			gid := *groupID
			apiKey.GroupID = &gid
			apiKey.Group = groups[0]
			pendingGrants = grants
		}
	}

	if routeShouldEnable {
		apiKey.GroupRoute = routeAfterUpdate
	} else if routeShouldDisable || routeShouldUnbind {
		apiKey.GroupRoute = nil
	} else if groupRouteRepo != nil {
		apiKey.GroupRoute = currentRoute
	}

	opCtx := ctx
	transactional := dbent.TxFromContext(ctx) != nil
	var tx *dbent.Tx
	if len(pendingGrants) > 0 && !transactional && s.entClient != nil {
		tx, err = s.entClient.Tx(ctx)
		if err != nil {
			return nil, fmt.Errorf("begin transaction: %w", err)
		}
		defer func() { _ = tx.Rollback() }()
		opCtx = dbent.NewTxContext(ctx, tx)
		transactional = true
	}

	routeMutation := routeShouldEnable || routeShouldDisable || routeShouldUnbind
	if routeShouldEnable {
		if err := groupRouteRepo.EnableByAPIKeyID(opCtx, apiKey.ID, routeAfterUpdate.GroupIDs); err != nil {
			return nil, fmt.Errorf("enable api key group route: %w", err)
		}
	} else if routeShouldDisable {
		if err := groupRouteRepo.DisableByAPIKeyID(opCtx, apiKey.ID, routeDisableFallback); err != nil {
			return nil, fmt.Errorf("disable api key group route: %w", err)
		}
	} else if routeShouldUnbind {
		if err := groupRouteRepo.UnbindByAPIKeyID(opCtx, apiKey.ID); err != nil {
			return nil, fmt.Errorf("unbind api key group route: %w", err)
		}
	} else if err := s.apiKeyRepo.Update(opCtx, apiKey, APIKeyUpdateFields{GroupID: true}); err != nil {
		return nil, fmt.Errorf("update api key: %w", err)
	}

	granted := make([]adminAPIKeyGroupGrant, 0, len(pendingGrants))
	for _, grant := range pendingGrants {
		if err := s.userRepo.AddGroupToAllowedGroups(opCtx, apiKey.UserID, grant.GroupID); err != nil {
			operationErr := fmt.Errorf("add group to user allowed groups: %w", err)
			if !transactional {
				compensationErr := s.compensateAdminAPIKeyGroupMutation(ctx, groupRouteRepo, &originalAPIKey, currentRoute, routeMutation, granted)
				if compensationErr != nil {
					operationErr = errors.Join(operationErr, fmt.Errorf("compensate api key group mutation: %w", compensationErr))
				}
			}
			return nil, operationErr
		}
		granted = append(granted, grant)
	}

	if tx != nil {
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("commit transaction: %w", err)
		}
	}

	if len(pendingGrants) > 0 {
		firstGrant := pendingGrants[0]
		result.AutoGrantedGroupAccess = true
		result.GrantedGroupID = &firstGrant.GroupID
		result.GrantedGroupName = firstGrant.GroupName
	}

	// 只在所有数据库写入提交后失效认证缓存。
	if s.authCacheInvalidator != nil {
		s.authCacheInvalidator.InvalidateAuthCacheByKey(ctx, apiKey.Key)
	}

	result.APIKey = apiKey
	return result, nil
}

func (s *adminServiceImpl) compensateAdminAPIKeyGroupMutation(
	ctx context.Context,
	groupRouteRepo APIKeyGroupRouteRepository,
	originalAPIKey *APIKey,
	currentRoute *APIKeyGroupRoute,
	routeMutation bool,
	granted []adminAPIKeyGroupGrant,
) error {
	var compensationErrs []error
	for i := len(granted) - 1; i >= 0; i-- {
		if err := s.userRepo.RemoveGroupFromUserAllowedGroups(ctx, originalAPIKey.UserID, granted[i].GroupID); err != nil {
			compensationErrs = append(compensationErrs, fmt.Errorf("remove granted group %d: %w", granted[i].GroupID, err))
		}
	}

	if routeMutation {
		var err error
		switch {
		case currentRoute != nil && len(currentRoute.GroupIDs) > 0:
			err = groupRouteRepo.EnableByAPIKeyID(ctx, originalAPIKey.ID, currentRoute.GroupIDs)
		case originalAPIKey.GroupID != nil:
			err = groupRouteRepo.DisableByAPIKeyID(ctx, originalAPIKey.ID, *originalAPIKey.GroupID)
		default:
			err = groupRouteRepo.UnbindByAPIKeyID(ctx, originalAPIKey.ID)
		}
		if err != nil {
			compensationErrs = append(compensationErrs, fmt.Errorf("restore api key route: %w", err))
		}
	} else if err := s.apiKeyRepo.Update(ctx, originalAPIKey, APIKeyUpdateFields{GroupID: true}); err != nil {
		compensationErrs = append(compensationErrs, fmt.Errorf("restore api key: %w", err))
	}
	return errors.Join(compensationErrs...)
}

func validateAdminAPIKeyBindableGroups(ctx context.Context, groupRepo GroupRepository, userSubRepo UserSubscriptionRepository, user *User, groupIDs []int64) ([]*Group, error) {
	groups := make([]*Group, 0, len(groupIDs))
	for _, groupID := range groupIDs {
		group, err := groupRepo.GetByID(ctx, groupID)
		if err != nil {
			return nil, fmt.Errorf("get group: %w", err)
		}
		if group.Status != StatusActive {
			return nil, infraerrors.BadRequest("GROUP_NOT_ACTIVE", "target group is not active")
		}
		if group.IsSubscriptionType() {
			if userSubRepo == nil {
				return nil, infraerrors.InternalServer("SUBSCRIPTION_REPOSITORY_UNAVAILABLE", "subscription repository is not configured")
			}
			if _, err := userSubRepo.GetActiveByUserIDAndGroupID(ctx, user.ID, groupID); err != nil {
				if errors.Is(err, ErrSubscriptionNotFound) {
					return nil, infraerrors.BadRequest("SUBSCRIPTION_REQUIRED", "user does not have an active subscription for this group")
				}
				return nil, err
			}
		} else if group.IsExclusive && !containsInt64(user.AllowedGroups, groupID) {
			return nil, ErrGroupNotAllowed
		}
		groups = append(groups, group)
	}
	return groups, nil
}

// AdminResetAPIKeyRateLimitUsage resets all API key rate-limit usage windows.
func (s *adminServiceImpl) AdminResetAPIKeyRateLimitUsage(ctx context.Context, keyID int64) (*APIKey, error) {
	apiKey, err := s.apiKeyRepo.GetByID(ctx, keyID)
	if err != nil {
		return nil, err
	}
	apiKey.Usage5h = 0
	apiKey.Usage1d = 0
	apiKey.Usage7d = 0
	apiKey.Window5hStart = nil
	apiKey.Window1dStart = nil
	apiKey.Window7dStart = nil
	if err := s.apiKeyRepo.Update(ctx, apiKey, APIKeyUpdateFields{RateLimitUsage: true}); err != nil {
		return nil, fmt.Errorf("reset api key rate limit usage: %w", err)
	}
	if s.authCacheInvalidator != nil {
		s.authCacheInvalidator.InvalidateAuthCacheByKey(ctx, apiKey.Key)
	}
	if s.billingCacheService != nil {
		_ = s.billingCacheService.InvalidateAPIKeyRateLimit(ctx, apiKey.ID)
	}
	return apiKey, nil
}

// ReplaceUserGroup 替换用户的专属分组
func (s *adminServiceImpl) ReplaceUserGroup(ctx context.Context, userID, oldGroupID, newGroupID int64) (*ReplaceUserGroupResult, error) {
	if oldGroupID == newGroupID {
		return nil, infraerrors.BadRequest("SAME_GROUP", "old and new group must be different")
	}

	// 验证新分组存在且为活跃的专属标准分组
	newGroup, err := s.groupRepo.GetByID(ctx, newGroupID)
	if err != nil {
		return nil, err
	}
	if newGroup.Status != StatusActive {
		return nil, infraerrors.BadRequest("GROUP_NOT_ACTIVE", "target group is not active")
	}
	if !newGroup.IsExclusive {
		return nil, infraerrors.BadRequest("GROUP_NOT_EXCLUSIVE", "target group is not exclusive")
	}
	if newGroup.IsSubscriptionType() {
		return nil, infraerrors.BadRequest("GROUP_IS_SUBSCRIPTION", "subscription groups are not supported for replacement")
	}

	// 事务保证原子性
	if s.entClient == nil {
		return nil, fmt.Errorf("entClient is nil, cannot perform group replacement")
	}
	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	opCtx := dbent.NewTxContext(ctx, tx)

	// 1. 授予新分组权限
	if err := s.userRepo.AddGroupToAllowedGroups(opCtx, userID, newGroupID); err != nil {
		return nil, fmt.Errorf("add new group to allowed groups: %w", err)
	}

	// 2. 迁移绑定旧分组的 Key 到新分组
	migrated, err := s.apiKeyRepo.UpdateGroupIDByUserAndGroup(opCtx, userID, oldGroupID, newGroupID)
	if err != nil {
		return nil, fmt.Errorf("migrate api keys: %w", err)
	}

	// 3. 移除旧分组权限
	if err := s.userRepo.RemoveGroupFromUserAllowedGroups(opCtx, userID, oldGroupID); err != nil {
		return nil, fmt.Errorf("remove old group from allowed groups: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit transaction: %w", err)
	}

	// 失效该用户所有 Key 的认证缓存
	if s.authCacheInvalidator != nil {
		keys, keyErr := s.apiKeyRepo.ListKeysByUserID(ctx, userID)
		if keyErr == nil {
			for _, k := range keys {
				s.authCacheInvalidator.InvalidateAuthCacheByKey(ctx, k)
			}
		}
	}

	return &ReplaceUserGroupResult{MigratedKeys: migrated}, nil
}

type groupSubscriptionConcurrencyRecalculator interface {
	RecalculateUserConcurrency(ctx context.Context, userID int64, opts ...SubscriptionConcurrencyAdjustmentOption) error
}

func groupSubscriptionRecalculatorFromAssigner(assigner DefaultSubscriptionAssigner) groupSubscriptionConcurrencyRecalculator {
	if recalculator, ok := assigner.(groupSubscriptionConcurrencyRecalculator); ok {
		return recalculator
	}
	return nil
}

func groupRequireOAuthOnlyApplies(platform string) bool {
	switch platform {
	case PlatformOpenAI, PlatformAntigravity, PlatformAnthropic, PlatformGemini, PlatformGrok, PlatformKiro, PlatformComposite:
		return true
	default:
		return false
	}
}

func (s *adminServiceImpl) filterAPIKeyAccountsForOAuthOnly(ctx context.Context, platform string, requireOAuthOnly bool, accountIDs []int64) ([]int64, error) {
	if !requireOAuthOnly || !groupRequireOAuthOnlyApplies(platform) || len(accountIDs) == 0 {
		return accountIDs, nil
	}
	accounts, err := s.accountRepo.GetByIDs(ctx, accountIDs)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch accounts for oauth filter: %w", err)
	}
	oauthIDs := make(map[int64]struct{}, len(accounts))
	for _, account := range accounts {
		if account != nil && account.Type != AccountTypeAPIKey {
			oauthIDs[account.ID] = struct{}{}
		}
	}
	filtered := make([]int64, 0, len(accountIDs))
	for _, accountID := range accountIDs {
		if _, ok := oauthIDs[accountID]; ok {
			filtered = append(filtered, accountID)
		}
	}
	return filtered, nil
}

var bulkUpdateGroupAllowedFields = map[string]struct{}{
	"rate_multiplier":                      {},
	"is_exclusive":                         {},
	"status":                               {},
	"daily_limit_usd":                      {},
	"weekly_limit_usd":                     {},
	"monthly_limit_usd":                    {},
	"allow_image_generation":               {},
	"image_rate_independent":               {},
	"image_rate_multiplier":                {},
	"image_price_1k":                       {},
	"image_price_2k":                       {},
	"image_price_4k":                       {},
	"claude_code_only":                     {},
	"fallback_group_id":                    {},
	"fallback_group_id_on_invalid_request": {},
	"model_routing":                        {},
	"model_routing_enabled":                {},
	"mcp_xml_inject":                       {},
	"supported_model_scopes":               {},
	"allow_messages_dispatch":              {},
	"default_mapped_model":                 {},
	"require_oauth_only":                   {},
	"require_privacy_set":                  {},
	"messages_dispatch_model_config":       {},
	"rpm_limit":                            {},
	"subscription_concurrency":             {},
	"usable_group_ids":                     {},
	"copy_accounts_from_group_ids":         {},
}

func normalizeBulkUpdateGroupFieldMask(fieldMask []string) ([]string, error) {
	if len(fieldMask) == 0 {
		return nil, infraerrors.BadRequest("BULK_GROUP_FIELD_MASK_REQUIRED", "field_mask is required")
	}
	seen := make(map[string]struct{}, len(fieldMask))
	normalized := make([]string, 0, len(fieldMask))
	for _, field := range fieldMask {
		field = strings.TrimSpace(field)
		if field == "" {
			return nil, infraerrors.BadRequest("BULK_GROUP_FIELD_INVALID", "field_mask contains an empty field")
		}
		if _, ok := bulkUpdateGroupAllowedFields[field]; !ok {
			return nil, infraerrors.BadRequest("BULK_GROUP_FIELD_UNSUPPORTED", fmt.Sprintf("unsupported group bulk update field: %s", field))
		}
		if _, ok := seen[field]; ok {
			continue
		}
		seen[field] = struct{}{}
		normalized = append(normalized, field)
	}
	return normalized, nil
}

func validateBulkUpdateGroupPatch(fieldMask []string, patch BulkUpdateGroupPatch) error {
	for _, field := range fieldMask {
		switch field {
		case "rate_multiplier":
			if patch.RateMultiplier == nil || *patch.RateMultiplier <= 0 {
				return infraerrors.BadRequest("BULK_GROUP_FIELD_INVALID", "rate_multiplier must be > 0")
			}
		case "is_exclusive":
			if patch.IsExclusive == nil {
				return infraerrors.BadRequest("BULK_GROUP_FIELD_VALUE_REQUIRED", "is_exclusive is required")
			}
		case "status":
			if patch.Status != StatusActive && patch.Status != "inactive" && patch.Status != StatusDisabled {
				return infraerrors.BadRequest("BULK_GROUP_FIELD_INVALID", "status must be active or inactive")
			}
		case "allow_image_generation":
			if patch.AllowImageGeneration == nil {
				return infraerrors.BadRequest("BULK_GROUP_FIELD_VALUE_REQUIRED", "allow_image_generation is required")
			}
		case "image_rate_independent":
			if patch.ImageRateIndependent == nil {
				return infraerrors.BadRequest("BULK_GROUP_FIELD_VALUE_REQUIRED", "image_rate_independent is required")
			}
		case "image_rate_multiplier":
			if patch.ImageRateMultiplier == nil || *patch.ImageRateMultiplier < 0 {
				return infraerrors.BadRequest("BULK_GROUP_FIELD_INVALID", "image_rate_multiplier must be >= 0")
			}
		case "claude_code_only":
			if patch.ClaudeCodeOnly == nil {
				return infraerrors.BadRequest("BULK_GROUP_FIELD_VALUE_REQUIRED", "claude_code_only is required")
			}
		case "model_routing_enabled":
			if patch.ModelRoutingEnabled == nil {
				return infraerrors.BadRequest("BULK_GROUP_FIELD_VALUE_REQUIRED", "model_routing_enabled is required")
			}
		case "mcp_xml_inject":
			if patch.MCPXMLInject == nil {
				return infraerrors.BadRequest("BULK_GROUP_FIELD_VALUE_REQUIRED", "mcp_xml_inject is required")
			}
		case "allow_messages_dispatch":
			if patch.AllowMessagesDispatch == nil {
				return infraerrors.BadRequest("BULK_GROUP_FIELD_VALUE_REQUIRED", "allow_messages_dispatch is required")
			}
		case "default_mapped_model":
			if patch.DefaultMappedModel == nil {
				return infraerrors.BadRequest("BULK_GROUP_FIELD_VALUE_REQUIRED", "default_mapped_model is required")
			}
		case "require_oauth_only":
			if patch.RequireOAuthOnly == nil {
				return infraerrors.BadRequest("BULK_GROUP_FIELD_VALUE_REQUIRED", "require_oauth_only is required")
			}
		case "require_privacy_set":
			if patch.RequirePrivacySet == nil {
				return infraerrors.BadRequest("BULK_GROUP_FIELD_VALUE_REQUIRED", "require_privacy_set is required")
			}
		case "rpm_limit":
			if patch.RPMLimit == nil || *patch.RPMLimit < 0 {
				return infraerrors.BadRequest("BULK_GROUP_FIELD_INVALID", "rpm_limit must be >= 0")
			}
		case "subscription_concurrency":
			if patch.SubscriptionConcurrency == nil || *patch.SubscriptionConcurrency < 0 {
				return infraerrors.BadRequest("BULK_GROUP_FIELD_INVALID", "subscription_concurrency must be >= 0")
			}
		case "usable_group_ids":
			if patch.UsableGroupIDs == nil {
				return infraerrors.BadRequest("BULK_GROUP_FIELD_VALUE_REQUIRED", "usable_group_ids must be an array")
			}
			if _, err := domain.NormalizeUsableGroupIDs(patch.UsableGroupIDs); err != nil {
				return infraerrors.BadRequest("INVALID_USABLE_GROUP_IDS", err.Error())
			}
		case "copy_accounts_from_group_ids":
			if len(patch.CopyAccountsFromGroupIDs) == 0 {
				return infraerrors.BadRequest("BULK_GROUP_FIELD_VALUE_REQUIRED", "copy_accounts_from_group_ids is required")
			}
		}
	}
	return nil
}

func (s *adminServiceImpl) applyBulkUpdateGroupPatch(ctx context.Context, group *Group, fieldMask []string, patch BulkUpdateGroupPatch) error {
	for _, field := range fieldMask {
		switch field {
		case "rate_multiplier":
			group.RateMultiplier = *patch.RateMultiplier
		case "is_exclusive":
			group.IsExclusive = *patch.IsExclusive
		case "status":
			group.Status = patch.Status
		case "daily_limit_usd":
			group.DailyLimitUSD = normalizeLimit(patch.DailyLimitUSD)
		case "weekly_limit_usd":
			group.WeeklyLimitUSD = normalizeLimit(patch.WeeklyLimitUSD)
		case "monthly_limit_usd":
			group.MonthlyLimitUSD = normalizeLimit(patch.MonthlyLimitUSD)
		case "allow_image_generation":
			group.AllowImageGeneration = *patch.AllowImageGeneration
		case "image_rate_independent":
			group.ImageRateIndependent = *patch.ImageRateIndependent
		case "image_rate_multiplier":
			group.ImageRateMultiplier = *patch.ImageRateMultiplier
		case "image_price_1k":
			group.ImagePrice1K = normalizePrice(patch.ImagePrice1K)
		case "image_price_2k":
			group.ImagePrice2K = normalizePrice(patch.ImagePrice2K)
		case "image_price_4k":
			group.ImagePrice4K = normalizePrice(patch.ImagePrice4K)
		case "claude_code_only":
			group.ClaudeCodeOnly = *patch.ClaudeCodeOnly
		case "fallback_group_id":
			if patch.FallbackGroupID != nil && *patch.FallbackGroupID > 0 {
				if err := s.validateFallbackGroup(ctx, group.ID, *patch.FallbackGroupID); err != nil {
					return err
				}
				group.FallbackGroupID = patch.FallbackGroupID
			} else {
				group.FallbackGroupID = nil
			}
		case "fallback_group_id_on_invalid_request":
			if patch.FallbackGroupIDOnInvalidRequest != nil && *patch.FallbackGroupIDOnInvalidRequest > 0 {
				if err := s.validateFallbackGroupOnInvalidRequest(ctx, group.ID, group.Platform, group.SubscriptionType, *patch.FallbackGroupIDOnInvalidRequest); err != nil {
					return err
				}
				group.FallbackGroupIDOnInvalidRequest = patch.FallbackGroupIDOnInvalidRequest
			} else {
				group.FallbackGroupIDOnInvalidRequest = nil
			}
		case "model_routing":
			group.ModelRouting = patch.ModelRouting
		case "model_routing_enabled":
			group.ModelRoutingEnabled = *patch.ModelRoutingEnabled
		case "mcp_xml_inject":
			group.MCPXMLInject = *patch.MCPXMLInject
		case "supported_model_scopes":
			if patch.SupportedModelScopes == nil {
				group.SupportedModelScopes = nil
			} else {
				group.SupportedModelScopes = append([]string(nil), (*patch.SupportedModelScopes)...)
			}
		case "allow_messages_dispatch":
			group.AllowMessagesDispatch = *patch.AllowMessagesDispatch
		case "default_mapped_model":
			group.DefaultMappedModel = *patch.DefaultMappedModel
		case "require_oauth_only":
			group.RequireOAuthOnly = *patch.RequireOAuthOnly
		case "require_privacy_set":
			group.RequirePrivacySet = *patch.RequirePrivacySet
		case "messages_dispatch_model_config":
			if patch.MessagesDispatchModelConfig == nil {
				group.MessagesDispatchModelConfig = OpenAIMessagesDispatchModelConfig{}
			} else {
				group.MessagesDispatchModelConfig = normalizeOpenAIMessagesDispatchModelConfig(*patch.MessagesDispatchModelConfig)
			}
		case "rpm_limit":
			group.RPMLimit = *patch.RPMLimit
		case "subscription_concurrency":
			group.SetSubscriptionConcurrency(*patch.SubscriptionConcurrency)
		case "usable_group_ids":
			ids, err := validateSubscriptionUsableGroups(ctx, s.groupRepo, group, patch.UsableGroupIDs)
			if err != nil {
				return err
			}
			group.Extra = group.Extra.MergeManaged(domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{UsableGroupIDs: ids}})
		}
	}
	sanitizeGroupMessagesDispatchFields(group)
	return nil
}

func groupBulkUpdateHasPersistedFields(fieldMask []string) bool {
	for _, field := range fieldMask {
		if field != "copy_accounts_from_group_ids" {
			return true
		}
	}
	return false
}

func groupBulkUpdateShouldCopyAccounts(fieldMask []string) bool {
	for _, field := range fieldMask {
		if field == "copy_accounts_from_group_ids" {
			return true
		}
	}
	return false
}

func (s *adminServiceImpl) copyAccountsFromSourceGroups(ctx context.Context, targetGroup *Group, sourceGroupIDs []int64) error {
	seen := make(map[int64]struct{}, len(sourceGroupIDs))
	uniqueSourceGroupIDs := make([]int64, 0, len(sourceGroupIDs))
	for _, sourceGroupID := range sourceGroupIDs {
		if sourceGroupID == targetGroup.ID {
			return fmt.Errorf("cannot copy accounts from self")
		}
		if _, ok := seen[sourceGroupID]; ok {
			continue
		}
		seen[sourceGroupID] = struct{}{}
		uniqueSourceGroupIDs = append(uniqueSourceGroupIDs, sourceGroupID)
	}
	for _, sourceGroupID := range uniqueSourceGroupIDs {
		sourceGroup, err := s.groupRepo.GetByIDLite(ctx, sourceGroupID)
		if err != nil {
			return fmt.Errorf("source group %d not found: %w", sourceGroupID, err)
		}
		if sourceGroup == nil {
			return fmt.Errorf("source group %d not found", sourceGroupID)
		}
		if !canCopyAccountsFromGroupPlatform(targetGroup.Platform, sourceGroup.Platform) {
			return fmt.Errorf("source group %d platform mismatch: expected %s, got %s", sourceGroupID, targetGroup.Platform, sourceGroup.Platform)
		}
	}
	accountIDs, err := s.groupRepo.GetAccountIDsByGroupIDs(ctx, uniqueSourceGroupIDs)
	if err != nil {
		return fmt.Errorf("failed to get accounts from source groups: %w", err)
	}
	if _, err := s.groupRepo.DeleteAccountGroupsByGroupID(ctx, targetGroup.ID); err != nil {
		return fmt.Errorf("failed to clear existing account bindings: %w", err)
	}
	accountIDs, err = s.filterAPIKeyAccountsForOAuthOnly(ctx, targetGroup.Platform, targetGroup.RequireOAuthOnly, accountIDs)
	if err != nil {
		return err
	}
	if len(accountIDs) > 0 {
		if err := s.groupRepo.BindAccountsToGroup(ctx, targetGroup.ID, accountIDs); err != nil {
			return fmt.Errorf("failed to bind accounts to group: %w", err)
		}
	}
	return nil
}

func (s *adminServiceImpl) BulkUpdateGroups(ctx context.Context, input *BulkUpdateGroupsInput) (*BulkUpdateGroupsResult, error) {
	if input == nil {
		return nil, infraerrors.BadRequest("BULK_GROUP_INPUT_REQUIRED", "bulk update input is required")
	}
	if len(input.GroupIDs) == 0 {
		return nil, infraerrors.BadRequest("BULK_GROUP_IDS_REQUIRED", "group_ids is required")
	}
	fieldMask, err := normalizeBulkUpdateGroupFieldMask(input.FieldMask)
	if err != nil {
		return nil, err
	}
	if err := validateBulkUpdateGroupPatch(fieldMask, input.Patch); err != nil {
		return nil, err
	}
	shouldUpdateGroup := groupBulkUpdateHasPersistedFields(fieldMask)
	shouldCopyAccounts := groupBulkUpdateShouldCopyAccounts(fieldMask)
	scopeProvided := false
	for _, field := range fieldMask {
		if field == "usable_group_ids" {
			scopeProvided = true
			break
		}
	}
	result := &BulkUpdateGroupsResult{
		SuccessIDs: make([]int64, 0, len(input.GroupIDs)),
		FailedIDs:  make([]int64, 0, len(input.GroupIDs)),
		Results:    make([]BulkUpdateGroupResult, 0, len(input.GroupIDs)),
	}
	seen := make(map[int64]struct{}, len(input.GroupIDs))
	for _, groupID := range input.GroupIDs {
		if _, ok := seen[groupID]; ok {
			continue
		}
		seen[groupID] = struct{}{}
		entry := BulkUpdateGroupResult{GroupID: groupID}
		group, getErr := s.groupRepo.GetByID(ctx, groupID)
		if groupID <= 0 || getErr != nil || group == nil {
			if groupID <= 0 {
				entry.Error = "invalid group ID"
			} else if getErr != nil {
				entry.Error = getErr.Error()
			} else {
				entry.Error = ErrGroupNotFound.Error()
			}
			result.Failed++
			result.FailedIDs = append(result.FailedIDs, groupID)
			result.Results = append(result.Results, entry)
			continue
		}

		updatedGroup := *group
		updatedGroup.Extra = group.Extra.Clone()
		opCtx := ctx
		var tx *dbent.Tx
		if shouldCopyAccounts && s.entClient != nil {
			tx, err = s.entClient.Tx(ctx)
			if err != nil {
				entry.Error = fmt.Errorf("begin transaction: %w", err).Error()
				result.Failed++
				result.FailedIDs = append(result.FailedIDs, groupID)
				result.Results = append(result.Results, entry)
				continue
			}
			opCtx = dbent.NewTxContext(ctx, tx)
		}

		var operationErr error
		groupChanged := false
		if shouldUpdateGroup {
			operationErr = s.applyBulkUpdateGroupPatch(opCtx, &updatedGroup, fieldMask, input.Patch)
			if operationErr == nil {
				if !scopeProvided && updatedGroup.Extra.Subscription != nil {
					// Nil is a persistence omission: an unrelated batch edit must not
					// overwrite a scope saved concurrently through a subscription plan.
					updatedGroup.Extra.Subscription.UsableGroupIDs = nil
				}
				operationErr = s.groupRepo.Update(opCtx, &updatedGroup)
			}
			groupChanged = operationErr == nil
		}
		if operationErr == nil && shouldCopyAccounts {
			operationErr = s.copyAccountsFromSourceGroups(opCtx, &updatedGroup, input.Patch.CopyAccountsFromGroupIDs)
			groupChanged = operationErr == nil
		}
		if operationErr == nil && tx != nil {
			operationErr = tx.Commit()
		}
		if operationErr != nil {
			if tx != nil {
				_ = tx.Rollback()
			}
			entry.Error = operationErr.Error()
			result.Failed++
			result.FailedIDs = append(result.FailedIDs, groupID)
			result.Results = append(result.Results, entry)
			continue
		}
		if groupChanged {
			if invalidator, ok := s.subscriptionConcurrencyRecalculator.(subscriptionGroupInvalidator); ok {
				invalidator.InvalidateGroupSubscriptions(ctx, groupID)
			}
			if s.authCacheInvalidator != nil {
				s.authCacheInvalidator.InvalidateAuthCacheByGroupID(ctx, groupID)
			}
		}
		if groupChanged && updatedGroup.SubscriptionConcurrencyValue() != group.SubscriptionConcurrencyValue() {
			s.recalculateActiveSubscriptionUsersForGroupBestEffort(ctx, groupID)
		}
		entry.Success = true
		result.Success++
		result.SuccessIDs = append(result.SuccessIDs, groupID)
		result.Results = append(result.Results, entry)
	}
	return result, nil
}
