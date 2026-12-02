package service

import (
	"context"
	"fmt"
	"strings"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/subscriptionplan"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// normalizePlanCurrency validates and normalizes the display-only currency label.
// Empty means "no label" and is kept as-is so existing plans stay unchanged.
func normalizePlanCurrency(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	currency, err := payment.NormalizePaymentCurrency(raw)
	if err != nil {
		return "", infraerrors.BadRequest("PLAN_CURRENCY_INVALID", "currency must be a 3-letter ISO currency code")
	}
	return currency, nil
}

// validatePlanRequired checks that all required fields for a plan are provided.
func validatePlanRequired(name string, groupID int64, price float64, validityDays int, validityUnit string, originalPrice *float64) error {
	if strings.TrimSpace(name) == "" {
		return infraerrors.BadRequest("PLAN_NAME_REQUIRED", "plan name is required")
	}
	if groupID <= 0 {
		return infraerrors.BadRequest("PLAN_GROUP_REQUIRED", "group is required")
	}
	if price <= 0 {
		return infraerrors.BadRequest("PLAN_PRICE_INVALID", "price must be > 0")
	}
	if validityDays <= 0 {
		return infraerrors.BadRequest("PLAN_VALIDITY_REQUIRED", "validity days must be > 0")
	}
	if strings.TrimSpace(validityUnit) == "" {
		return infraerrors.BadRequest("PLAN_VALIDITY_UNIT_REQUIRED", "validity unit is required")
	}
	if originalPrice != nil && *originalPrice < 0 {
		return infraerrors.BadRequest("PLAN_ORIGINAL_PRICE_INVALID", "original price must be >= 0")
	}
	return nil
}

// validatePlanPatch validates only the non-nil fields in a patch update.
func validatePlanPatch(req UpdatePlanRequest) error {
	if req.Name != nil && strings.TrimSpace(*req.Name) == "" {
		return infraerrors.BadRequest("PLAN_NAME_REQUIRED", "plan name is required")
	}
	if req.GroupID != nil && *req.GroupID <= 0 {
		return infraerrors.BadRequest("PLAN_GROUP_REQUIRED", "group is required")
	}
	if req.Price != nil && *req.Price <= 0 {
		return infraerrors.BadRequest("PLAN_PRICE_INVALID", "price must be > 0")
	}
	if req.ValidityDays != nil && *req.ValidityDays <= 0 {
		return infraerrors.BadRequest("PLAN_VALIDITY_REQUIRED", "validity days must be > 0")
	}
	if req.ValidityUnit != nil && strings.TrimSpace(*req.ValidityUnit) == "" {
		return infraerrors.BadRequest("PLAN_VALIDITY_UNIT_REQUIRED", "validity unit is required")
	}
	if req.OriginalPrice != nil && *req.OriginalPrice < 0 {
		return infraerrors.BadRequest("PLAN_ORIGINAL_PRICE_INVALID", "original price must be >= 0")
	}
	return nil
}

func normalizePlanValidityUnit(unit string) string {
	normalized := strings.TrimSpace(strings.ToLower(unit))
	switch normalized {
	case "days":
		return "day"
	case "weeks":
		return "week"
	case "months":
		return "month"
	default:
		return normalized
	}
}

// --- Plan CRUD ---

type subscriptionGroupInvalidator interface {
	InvalidateGroupSubscriptions(context.Context, int64)
}

type subscriptionGroupRepository interface {
	GetByIDs(context.Context, []int64) ([]*Group, error)
	MergeSubscriptionUsableGroups(context.Context, int64, []int64) error
}

func subscriptionUsableGroupIDs(g *Group) []int64 {
	if g == nil || g.Extra.Subscription == nil {
		return []int64{}
	}
	return append([]int64{}, g.Extra.Subscription.UsableGroupIDs...)
}

func loadSubscriptionGroups(ctx context.Context, repo GroupRepository, ids []int64) ([]*Group, error) {
	if len(ids) == 0 {
		return []*Group{}, nil
	}
	reader, ok := repo.(interface {
		GetByIDs(context.Context, []int64) ([]*Group, error)
	})
	if !ok {
		return nil, fmt.Errorf("group repository does not support batch configuration reads")
	}
	return reader.GetByIDs(ctx, ids)
}

func validateSubscriptionUsableGroups(ctx context.Context, repo GroupRepository, source *Group, ids []int64) ([]int64, error) {
	if source == nil || !source.IsSubscriptionType() {
		return nil, infraerrors.BadRequest("INVALID_USABLE_GROUP_SOURCE", "usable groups can only be configured for subscription groups")
	}
	normalized, err := domain.NormalizeUsableGroupIDs(ids)
	if err != nil {
		return nil, infraerrors.BadRequest("INVALID_USABLE_GROUP_IDS", err.Error())
	}
	if len(normalized) == 0 {
		return normalized, nil
	}
	groups, err := loadSubscriptionGroups(ctx, repo, normalized)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]*Group, len(groups))
	for _, g := range groups {
		if g != nil {
			byID[g.ID] = g
		}
	}
	for _, id := range normalized {
		if source.ID > 0 && id == source.ID {
			continue
		}
		g := byID[id]
		if g == nil || g.SubscriptionType != SubscriptionTypeStandard {
			return nil, infraerrors.BadRequest("INVALID_USABLE_GROUP", fmt.Sprintf("usable group %d must be an existing standard group", id))
		}
		if source.Platform != PlatformComposite && g.Platform != source.Platform {
			return nil, infraerrors.BadRequest("INVALID_USABLE_GROUP_PLATFORM", fmt.Sprintf("usable group %d must use the source group platform %s", id, source.Platform))
		}
	}
	return normalized, nil
}

// HydrateSubscriptionUsableGroups batches all target reads for one response.
// Configured IDs are retained even when the target was removed or disabled.
func HydrateSubscriptionUsableGroups(ctx context.Context, repo GroupRepository, groups ...*Group) error {
	ids := []int64{}
	for _, g := range groups {
		ids = append(ids, subscriptionUsableGroupIDs(g)...)
	}
	targets, err := loadSubscriptionGroups(ctx, repo, dedupeInt64PreserveOrder(ids))
	byID := make(map[int64]*Group, len(targets))
	for _, g := range targets {
		if g != nil {
			byID[g.ID] = g
		}
	}
	for _, g := range groups {
		if g == nil {
			continue
		}
		g.UsableGroups = []SubscriptionUsableGroup{}
		scope := subscriptionUsableGroupIDs(g)
		if len(scope) == 0 {
			rate := g.RateMultiplier
			g.UsableGroups = append(g.UsableGroups, SubscriptionUsableGroup{ID: g.ID, Name: g.Name, Platform: g.Platform, Status: g.Status, RateMultiplier: &rate})
			continue
		}
		for _, id := range scope {
			entry := SubscriptionUsableGroup{ID: id, Status: "unavailable"}
			target := byID[id]
			self := g.ID > 0 && id == g.ID
			if self {
				target = g
			}
			if target != nil {
				entry.Name, entry.Platform = target.Name, target.Platform
				if self || target.SubscriptionType == SubscriptionTypeStandard {
					entry.Status = target.Status
					if target.Status == StatusActive {
						rate := target.RateMultiplier
						entry.RateMultiplier = &rate
					}
				}
			}
			g.UsableGroups = append(g.UsableGroups, entry)
		}
	}
	return err
}

// PlanGroupInfo holds the group details needed for subscription plan display.
type PlanGroupInfo struct {
	UsableGroupIDs     []int64                   `json:"usable_group_ids"`
	UsableGroups       []SubscriptionUsableGroup `json:"usable_groups"`
	Platform           string                    `json:"platform"`
	Name               string                    `json:"name"`
	RateMultiplier     float64                   `json:"rate_multiplier"`
	PeakRateEnabled    bool                      `json:"peak_rate_enabled"`
	PeakStart          string                    `json:"peak_start"`
	PeakEnd            string                    `json:"peak_end"`
	PeakRateMultiplier float64                   `json:"peak_rate_multiplier"`
	DailyLimitUSD      *float64                  `json:"daily_limit_usd"`
	WeeklyLimitUSD     *float64                  `json:"weekly_limit_usd"`
	MonthlyLimitUSD    *float64                  `json:"monthly_limit_usd"`
	ModelScopes        []string                  `json:"supported_model_scopes"`

	// 不对外输出；handler 按请求语言用它换出 Name 的译文。
	I18n GroupI18n `json:"-"`
}

// GetGroupInfoMap returns a map of group_id → PlanGroupInfo for the given plans.
func (s *PaymentConfigService) GetGroupInfoMap(ctx context.Context, plans []*dbent.SubscriptionPlan) (map[int64]PlanGroupInfo, error) {
	ids := make([]int64, 0, len(plans))
	seen := make(map[int64]bool)
	for _, p := range plans {
		if !seen[p.GroupID] {
			seen[p.GroupID] = true
			ids = append(ids, p.GroupID)
		}
	}
	if len(ids) == 0 {
		return map[int64]PlanGroupInfo{}, nil
	}
	groups, err := loadSubscriptionGroups(ctx, s.groupRepo, ids)
	if err != nil {
		return nil, err
	}
	if err := HydrateSubscriptionUsableGroups(ctx, s.groupRepo, groups...); err != nil {
		return nil, err
	}
	m := make(map[int64]PlanGroupInfo, len(groups))
	for _, g := range groups {
		m[int64(g.ID)] = PlanGroupInfo{
			UsableGroupIDs:     subscriptionUsableGroupIDs(g),
			UsableGroups:       g.UsableGroups,
			Platform:           g.Platform,
			Name:               g.Name,
			RateMultiplier:     g.RateMultiplier,
			PeakRateEnabled:    g.PeakRateEnabled,
			PeakStart:          g.PeakStart,
			PeakEnd:            g.PeakEnd,
			PeakRateMultiplier: g.PeakRateMultiplier,
			DailyLimitUSD:      g.DailyLimitUSD,
			WeeklyLimitUSD:     g.WeeklyLimitUSD,
			MonthlyLimitUSD:    g.MonthlyLimitUSD,
			ModelScopes:        g.SupportedModelScopes,
			I18n:               g.I18n,
		}
	}
	return m, nil
}

func (s *PaymentConfigService) ListPlans(ctx context.Context) ([]*dbent.SubscriptionPlan, error) {
	return s.entClient.SubscriptionPlan.Query().Order(subscriptionplan.BySortOrder()).All(ctx)
}

func (s *PaymentConfigService) ListPlansForSale(ctx context.Context) ([]*dbent.SubscriptionPlan, error) {
	return s.entClient.SubscriptionPlan.Query().Where(subscriptionplan.ForSaleEQ(true)).Order(subscriptionplan.BySortOrder()).All(ctx)
}

func (s *PaymentConfigService) CreatePlan(ctx context.Context, req CreatePlanRequest) (*dbent.SubscriptionPlan, error) {
	if err := validatePlanRequired(req.Name, req.GroupID, req.Price, req.ValidityDays, req.ValidityUnit, req.OriginalPrice); err != nil {
		return nil, err
	}
	currency, err := normalizePlanCurrency(req.Currency)
	if err != nil {
		return nil, err
	}
	validityUnit := normalizePlanValidityUnit(req.ValidityUnit)
	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	txCtx := dbent.NewTxContext(ctx, tx)
	if err := validatePlanSubscriptionGroup(txCtx, tx.Client(), req.GroupID); err != nil {
		return nil, err
	}
	b := tx.Client().SubscriptionPlan.Create().
		SetGroupID(req.GroupID).SetName(req.Name).SetDescription(req.Description).
		SetPrice(req.Price).SetCurrency(currency).SetValidityDays(req.ValidityDays).SetValidityUnit(validityUnit).
		SetFeatures(req.Features).SetProductName(req.ProductName).
		SetForSale(req.ForSale).SetSortOrder(req.SortOrder)
	if req.ResetEnabled != nil {
		b.SetResetEnabled(*req.ResetEnabled)
	}
	if req.OriginalPrice != nil {
		b.SetOriginalPrice(*req.OriginalPrice)
	}
	plan, err := b.Save(txCtx)
	if err != nil {
		return nil, err
	}
	return s.commitPlanScope(ctx, txCtx, tx, plan, req.UsableGroupIDs)
}

// UpdatePlan updates a subscription plan by ID (patch semantics).
// NOTE: This function exceeds 30 lines due to per-field nil-check patch update boilerplate
// plus a validation guard for non-nil fields.
func (s *PaymentConfigService) UpdatePlan(ctx context.Context, id int64, req UpdatePlanRequest) (*dbent.SubscriptionPlan, error) {
	if err := validatePlanPatch(req); err != nil {
		return nil, err
	}
	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	txCtx := dbent.NewTxContext(ctx, tx)
	u := tx.Client().SubscriptionPlan.UpdateOneID(id)
	if req.GroupID != nil {
		u.SetGroupID(*req.GroupID)
	}
	if req.Name != nil {
		u.SetName(*req.Name)
	}
	if req.Description != nil {
		u.SetDescription(*req.Description)
	}
	if req.Price != nil {
		u.SetPrice(*req.Price)
	}
	if req.OriginalPrice != nil {
		u.SetOriginalPrice(*req.OriginalPrice)
	}
	if req.Currency != nil {
		currency, err := normalizePlanCurrency(*req.Currency)
		if err != nil {
			return nil, err
		}
		u.SetCurrency(currency)
	}
	if req.ValidityDays != nil {
		u.SetValidityDays(*req.ValidityDays)
	}
	if req.ValidityUnit != nil {
		u.SetValidityUnit(normalizePlanValidityUnit(*req.ValidityUnit))
	}
	if req.Features != nil {
		u.SetFeatures(*req.Features)
	}
	if req.ProductName != nil {
		u.SetProductName(*req.ProductName)
	}
	if req.ForSale != nil {
		u.SetForSale(*req.ForSale)
	}
	if req.ResetEnabled != nil {
		u.SetResetEnabled(*req.ResetEnabled)
	}
	if req.SortOrder != nil {
		u.SetSortOrder(*req.SortOrder)
	}
	plan, err := u.Save(txCtx)
	if err != nil {
		return nil, err
	}
	if req.GroupID != nil || req.UsableGroupIDs != nil {
		if err := validatePlanSubscriptionGroup(txCtx, tx.Client(), plan.GroupID); err != nil {
			return nil, err
		}
	}
	return s.commitPlanScope(ctx, txCtx, tx, plan, req.UsableGroupIDs)
}

func validatePlanSubscriptionGroup(ctx context.Context, client *dbent.Client, groupID int64) error {
	g, err := client.Group.Get(ctx, groupID)
	if dbent.IsNotFound(err) {
		return infraerrors.BadRequest("INVALID_PLAN_GROUP", "plan group must be an existing subscription group")
	}
	if err != nil {
		return err
	}
	if g.SubscriptionType != SubscriptionTypeSubscription {
		return infraerrors.BadRequest("INVALID_PLAN_GROUP", "plan group must be a subscription group")
	}
	return nil
}

func (s *PaymentConfigService) commitPlanScope(ctx, txCtx context.Context, tx *dbent.Tx, plan *dbent.SubscriptionPlan, ids []int64) (*dbent.SubscriptionPlan, error) {
	if ids != nil {
		source, err := tx.Client().Group.Get(txCtx, plan.GroupID)
		if err != nil {
			return nil, err
		}
		normalized, err := validateSubscriptionUsableGroups(txCtx, s.groupRepo, &Group{ID: source.ID, Platform: source.Platform, SubscriptionType: source.SubscriptionType}, ids)
		if err != nil {
			return nil, err
		}
		repo, ok := s.groupRepo.(subscriptionGroupRepository)
		if !ok {
			return nil, fmt.Errorf("group repository does not support transactional scope updates")
		}
		if err := repo.MergeSubscriptionUsableGroups(txCtx, plan.GroupID, normalized); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if ids != nil {
		if s.authCacheInvalidator != nil {
			s.authCacheInvalidator.InvalidateAuthCacheByGroupID(ctx, plan.GroupID)
		}
		if s.subscriptionInvalidator != nil {
			s.subscriptionInvalidator.InvalidateGroupSubscriptions(ctx, plan.GroupID)
		}
	}
	return plan.Unwrap(), nil
}

func (s *PaymentConfigService) DeletePlan(ctx context.Context, id int64) error {
	count, err := s.countPendingOrdersByPlan(ctx, id)
	if err != nil {
		return fmt.Errorf("check pending orders: %w", err)
	}
	if count > 0 {
		return infraerrors.Conflict("PENDING_ORDERS",
			fmt.Sprintf("this plan has %d in-progress orders and cannot be deleted — wait for orders to complete first", count))
	}
	return s.entClient.SubscriptionPlan.DeleteOneID(id).Exec(ctx)
}

// GetPlan returns a subscription plan by ID.
func (s *PaymentConfigService) GetPlan(ctx context.Context, id int64) (*dbent.SubscriptionPlan, error) {
	plan, err := s.entClient.SubscriptionPlan.Get(ctx, id)
	if err != nil {
		return nil, infraerrors.NotFound("PLAN_NOT_FOUND", "subscription plan not found")
	}
	return plan, nil
}
