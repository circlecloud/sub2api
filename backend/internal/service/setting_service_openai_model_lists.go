package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	openaipkg "github.com/Wei-Shaw/sub2api/internal/pkg/openai"
)

// OpenAIModelListSettings holds the ordered catalogs for free and paid accounts.
type OpenAIModelListSettings struct {
	FreeModelIDs []string
	PaidModelIDs []string
}

// GetOpenAIModelListSettings 读取 OpenAI OAuth/Web 模型列表设置。缺失、空值或解析失败时回退代码默认 OAuth 模型列表。
func (s *SettingService) GetOpenAIModelListSettings(ctx context.Context) (*OpenAIModelListSettings, error) {
	out := defaultOpenAIModelListSettings()
	if s == nil || s.settingRepo == nil {
		return out, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	values, err := s.settingRepo.GetMultiple(ctx, []string{
		SettingKeyOpenAIFreeModelIDs,
		SettingKeyOpenAIPaidModelIDs,
	})
	if err != nil {
		return nil, fmt.Errorf("get openai model list settings: %w", err)
	}
	applyOpenAIModelListSettingsFromMap(out, values)
	return out, nil
}

// UpdateOpenAIModelListSettings 写入 OpenAI OAuth/Web 模型列表设置。列表会 trim、去空、按首次出现顺序去重。
func (s *SettingService) UpdateOpenAIModelListSettings(ctx context.Context, in *OpenAIModelListSettings) error {
	if s == nil || s.settingRepo == nil {
		return errors.New("setting service is not configured")
	}
	updates, _, err := PrepareOpenAIModelListSettingsUpdates(in)
	if err != nil {
		return err
	}
	if err := s.settingRepo.SetMultiple(ctx, updates); err != nil {
		return fmt.Errorf("persist openai model list settings: %w", err)
	}
	s.triggerOnUpdate()
	return nil
}

// PrepareOpenAIModelListSettingsUpdates normalizes, validates, and serializes OpenAI OAuth/Web model list settings.
func PrepareOpenAIModelListSettingsUpdates(in *OpenAIModelListSettings) (map[string]string, *OpenAIModelListSettings, error) {
	if in == nil {
		return nil, nil, errors.New("openai model list settings payload is nil")
	}
	freeIDs := normalizeOpenAIModelIDs(in.FreeModelIDs)
	if len(freeIDs) == 0 {
		return nil, nil, errors.New("openai free_model_ids cannot be empty")
	}
	paidIDs := normalizeOpenAIModelIDs(in.PaidModelIDs)
	if len(paidIDs) == 0 {
		return nil, nil, errors.New("openai paid_model_ids cannot be empty")
	}
	freeJSON, err := json.Marshal(freeIDs)
	if err != nil {
		return nil, nil, fmt.Errorf("serialize openai free_model_ids: %w", err)
	}
	paidJSON, err := json.Marshal(paidIDs)
	if err != nil {
		return nil, nil, fmt.Errorf("serialize openai paid_model_ids: %w", err)
	}
	normalized := &OpenAIModelListSettings{
		FreeModelIDs: freeIDs,
		PaidModelIDs: paidIDs,
	}
	return map[string]string{
		SettingKeyOpenAIFreeModelIDs: string(freeJSON),
		SettingKeyOpenAIPaidModelIDs: string(paidJSON),
	}, normalized, nil
}

// DefaultOpenAISIWCModelListSettings returns the ordered SIWC model catalogs.
func DefaultOpenAISIWCModelListSettings() OpenAIModelListSettings {
	return OpenAIModelListSettings{
		FreeModelIDs: []string{"gpt-5.6-luna", "gpt-5.6-terra", "gpt-6-luna"},
		PaidModelIDs: []string{
			"gpt-5.6-luna", "gpt-5.6-sol", "gpt-5.6-terra", "gpt-6-astra", "gpt-6-luna",
			"gpt-6-sol", "gpt-6.1-sol", "gpt-6.1-terra", "gpt-6.2-astra", "gpt-6.2-sol",
		},
	}
}

func openAISIWCModelListSettingsFromMap(values map[string]string) OpenAIModelListSettings {
	settings := DefaultOpenAISIWCModelListSettings()
	if raw, configured := values[SettingKeyOpenAISIWCFreeModelIDs]; configured {
		settings.FreeModelIDs = parseOpenAISIWCModelIDs(raw)
	}
	if raw, configured := values[SettingKeyOpenAISIWCPaidModelIDs]; configured {
		settings.PaidModelIDs = parseOpenAISIWCModelIDs(raw)
	}
	return settings
}

func parseOpenAISIWCModelIDs(raw string) []string {
	ids := parseOpenAIModelIDs(raw)
	if err := validateOpenAISIWCModelIDs(ids); err != nil {
		return nil
	}
	return ids
}

func validateOpenAISIWCModelIDs(ids []string) error {
	if len(ids) == 0 {
		return errors.New("cannot be empty")
	}
	for _, id := range ids {
		if !validOpenAISiwcModelSlug(id) {
			return fmt.Errorf("contains invalid SIWC model ID %q", id)
		}
	}
	return nil
}

// SetOpenAISIWCModelListPatch records only the explicitly supplied list updates.
func (settings *SystemSettings) SetOpenAISIWCModelListPatch(free, paid *[]string) error {
	var freeIDs, paidIDs []string
	if free != nil {
		freeIDs = normalizeOpenAIModelIDs(*free)
		if err := validateOpenAISIWCModelIDs(freeIDs); err != nil {
			return fmt.Errorf("%s %w", SettingKeyOpenAISIWCFreeModelIDs, err)
		}
	}
	if paid != nil {
		paidIDs = normalizeOpenAIModelIDs(*paid)
		if err := validateOpenAISIWCModelIDs(paidIDs); err != nil {
			return fmt.Errorf("%s %w", SettingKeyOpenAISIWCPaidModelIDs, err)
		}
	}
	settings.openAISIWCFreeModelIDsSet = free != nil
	settings.openAISIWCPaidModelIDsSet = paid != nil
	if free != nil {
		settings.OpenAISIWCFreeModelIDs = freeIDs
	}
	if paid != nil {
		settings.OpenAISIWCPaidModelIDs = paidIDs
	}
	return nil
}

func (settings *SystemSettings) appendOpenAISIWCModelListUpdates(updates map[string]string) {
	if settings.openAISIWCFreeModelIDsSet {
		encoded, _ := json.Marshal(settings.OpenAISIWCFreeModelIDs)
		updates[SettingKeyOpenAISIWCFreeModelIDs] = string(encoded)
	}
	if settings.openAISIWCPaidModelIDsSet {
		encoded, _ := json.Marshal(settings.OpenAISIWCPaidModelIDs)
		updates[SettingKeyOpenAISIWCPaidModelIDs] = string(encoded)
	}
}

// UpdateOpenAISIWCModelList writes one tier and returns the stored ordered model IDs.
func (s *SettingService) UpdateOpenAISIWCModelList(ctx context.Context, tier string, models []string) ([]string, error) {
	var key string
	switch tier {
	case "free":
		key = SettingKeyOpenAISIWCFreeModelIDs
	case "paid":
		key = SettingKeyOpenAISIWCPaidModelIDs
	default:
		return nil, infraerrors.BadRequest("SIWC_MODEL_TIER", "tier must be free or paid")
	}
	if s == nil || s.settingRepo == nil {
		return nil, errSIWCModelListConfig
	}
	ids := normalizeOpenAIModelIDs(models)
	if len(ids) == 0 {
		return nil, infraerrors.BadRequest("SIWC_MODEL_EMPTY", "SIWC model catalog is empty")
	}
	if err := validateOpenAISIWCModelIDs(ids); err != nil {
		return nil, infraerrors.New(http.StatusBadGateway, "SIWC_MODEL_INVALID", "SIWC model catalog contains an invalid model ID")
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	if err := s.settingRepo.SetMultiple(ctx, map[string]string{key: string(encoded)}); err != nil {
		return nil, fmt.Errorf("persist SIWC model list: %w", err)
	}
	s.triggerOnUpdate()
	return ids, nil
}

// GetOpenAISIWCModelListSettings uses defaults for absent keys and empty catalogs for invalid stored lists.
func (s *SettingService) GetOpenAISIWCModelListSettings(ctx context.Context) (OpenAIModelListSettings, error) {
	if s == nil || s.settingRepo == nil {
		return DefaultOpenAISIWCModelListSettings(), nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	values, err := s.settingRepo.GetMultiple(ctx, []string{
		SettingKeyOpenAISIWCFreeModelIDs,
		SettingKeyOpenAISIWCPaidModelIDs,
	})
	if err != nil {
		return OpenAIModelListSettings{}, fmt.Errorf("get openai siwc model list settings: %w", err)
	}
	return openAISIWCModelListSettingsFromMap(values), nil
}

// WithSIWCModelListSnapshot shares one lazy SIWC catalog read within a request.
func (s *SettingService) WithSIWCModelListSnapshot(ctx context.Context) context.Context {
	return withOpenAIModelListRequestSnapshot(ctx)
}

// SIWCModelIDsForPlan returns a copy of the catalog for the plan's tier.
func (s *SettingService) SIWCModelIDsForPlan(ctx context.Context, plan string) []string {
	settings := s.openAISIWCModelListSettingsForRequest(ctx)
	if siwcModelListTierForPlan(plan) == "free" {
		return append([]string(nil), settings.FreeModelIDs...)
	}
	return append([]string(nil), settings.PaidModelIDs...)
}

func siwcModelListTierForPlan(plan string) string {
	switch normalizeOpenAIPlanType(plan) {
	case "free", "basic":
		return "free"
	default:
		// Preserve the paid catalog fallback for unknown or missing plans.
		return "paid"
	}
}

func (s *SettingService) openAISIWCModelListSettingsForRequest(ctx context.Context) OpenAIModelListSettings {
	if ctx != nil {
		if snapshot, ok := ctx.Value(openAIModelListSnapshotContextKey{}).(*openAIModelListRequestSnapshot); ok {
			snapshot.siwcOnce.Do(func() {
				// A failed read leaves an empty catalog for both tiers for this request.
				snapshot.siwcSettings, _ = s.GetOpenAISIWCModelListSettings(ctx)
			})
			return snapshot.siwcSettings
		}
	}
	settings, _ := s.GetOpenAISIWCModelListSettings(ctx)
	return settings
}

// OpenAIModelIDsForAccount 返回账号目录副本：普通 Web 使用图片目录，OAuth/Agent Identity 按 plan 分层。
// Free plan 使用 free list；其它/未知 plan 使用 paid list。其它 OpenAI 账号保持既有默认模型语义。
func (s *SettingService) OpenAIModelIDsForAccount(ctx context.Context, account *Account) []string {
	return s.openAIModelIDsForAccount(ctx, account, func() *OpenAIModelListSettings {
		return s.openAIModelListSettingsOrDefault(ctx)
	})
}

// openAIModelListSupport records catalog evidence, not a complete admission decision.
// Unknown models retain each caller's existing compatibility policy.
type openAIModelListSupport uint8

const (
	openAIModelListUnknown openAIModelListSupport = iota
	openAIModelListSupported
	openAIModelListUnsupported
)

type openAIModelListSnapshotContextKey struct{}

type openAIModelListRequestSnapshot struct {
	once     sync.Once
	settings *OpenAIModelListSettings
	err      error

	siwcOnce     sync.Once
	siwcSettings OpenAIModelListSettings
}

func withOpenAIModelListRequestSnapshot(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Value(openAIModelListSnapshotContextKey{}).(*openAIModelListRequestSnapshot); ok {
		return ctx
	}
	return context.WithValue(ctx, openAIModelListSnapshotContextKey{}, &openAIModelListRequestSnapshot{})
}

func (s *SettingService) openAIModelListSettingsForRequest(ctx context.Context) (*OpenAIModelListSettings, error) {
	if ctx != nil {
		if snapshot, ok := ctx.Value(openAIModelListSnapshotContextKey{}).(*openAIModelListRequestSnapshot); ok {
			snapshot.once.Do(func() {
				snapshot.settings, snapshot.err = s.GetOpenAIModelListSettings(ctx)
			})
			return snapshot.settings, snapshot.err
		}
	}
	return s.GetOpenAIModelListSettings(ctx)
}

// openAIModelListSupportForAccount only rejects a model when the other tier
// explicitly owns it. A failed settings read is never negative evidence.
func (s *SettingService) openAIModelListSupportForAccount(ctx context.Context, account *Account, model string) openAIModelListSupport {
	model = strings.TrimSpace(model)
	if model == "" || !IsOpenAIModelListAccount(account) || isOpenAIBackendOnlyWebAccount(account) {
		return openAIModelListUnknown
	}
	settings, err := s.openAIModelListSettingsForRequest(ctx)
	if err != nil || settings == nil {
		return openAIModelListUnknown
	}
	current, other := settings.PaidModelIDs, settings.FreeModelIDs
	if IsOpenAIModelListFreeTierAccount(account) {
		current, other = other, current
	}
	for _, id := range current {
		if id == model {
			return openAIModelListSupported
		}
	}
	for _, id := range other {
		if id == model {
			return openAIModelListUnsupported
		}
	}
	return openAIModelListUnknown
}

// Explicit mappings and specialized accounts retain their own model contracts.
// Use the channel-mapped forward input, not a public/billing alias, for evidence.
func (s *SettingService) openAIModelListSupportForRequest(ctx context.Context, account *Account, requestedModel string, requireCompact bool) openAIModelListSupport {
	if !IsOpenAIModelListAccount(account) || isOpenAIBackendOnlyWebAccount(account) ||
		account.IsOpenAIPassthroughEnabled() || account.IsBasispointsExcelShadow() || account.IsOpenAIFireFly() || len(account.GetModelMapping()) > 0 {
		return openAIModelListUnknown
	}
	if forward, ok := openAIForwardModelFromContext(ctx); ok {
		requestedModel = forward.model
		requireCompact = forward.useCompactModelMapping
	}
	requestedModel = strings.TrimSpace(requestedModel)
	if requestedModel == "" {
		return openAIModelListUnknown
	}
	if requireCompact {
		if _, matched := account.ResolveCompactMappedModel(requestedModel); matched {
			return openAIModelListUnknown
		}
	}
	ctx = withOpenAIModelListRequestSnapshot(ctx)
	if support := s.openAIModelListSupportForAccount(ctx, account, requestedModel); support != openAIModelListUnknown {
		return support
	}
	// Exact configured IDs win; only uncovered spellings use the existing
	// upstream alias normalization, without adding version or suffix rules.
	normalized := normalizeOpenAIModelForUpstream(account, requestedModel)
	if normalized == requestedModel {
		return openAIModelListUnknown
	}
	return s.openAIModelListSupportForAccount(ctx, account, normalized)
}

func (s *SettingService) openAIModelIDsForAccountRequestSnapshot(ctx context.Context) func(*Account) []string {
	ctx = withOpenAIModelListRequestSnapshot(ctx)
	return func(account *Account) []string {
		return s.openAIModelIDsForAccount(ctx, account, func() *OpenAIModelListSettings {
			return s.openAIModelListSettingsOrDefault(ctx)
		})
	}
}

func (s *SettingService) openAIModelIDsForAccount(ctx context.Context, account *Account, settingsProvider func() *OpenAIModelListSettings) []string {
	if account == nil || !account.IsOpenAI() {
		return nil
	}
	if account.IsOpenAISiwc() {
		return siwcConfiguredModelIDs(account)
	}
	if isOpenAIBackendOnlyWebAccount(account) {
		return OpenAIImageBackendModelIDsForModelsList(ctx, s)
	}
	if !IsOpenAIModelListAccount(account) {
		if account.IsOAuth() {
			// Setup-token accounts retain the unconfigured OAuth catalog semantics.
			return defaultOpenAIModelListSettings().PaidModelIDs
		}
		return append([]string(nil), openaipkg.DefaultModelIDs()...)
	}
	settings := defaultOpenAIModelListSettings()
	if settingsProvider != nil {
		if configured := settingsProvider(); configured != nil {
			settings = configured
		}
	}
	if IsOpenAIModelListFreeTierAccount(account) {
		return append([]string(nil), settings.FreeModelIDs...)
	}
	return append([]string(nil), settings.PaidModelIDs...)
}

func (s *SettingService) openAIModelListSettingsOrDefault(ctx context.Context) *OpenAIModelListSettings {
	settings, err := s.openAIModelListSettingsForRequest(ctx)
	if err != nil || settings == nil {
		return defaultOpenAIModelListSettings()
	}
	return settings
}

// IsOpenAIModelListFreeTierAccount 报告账号是否应使用 OpenAI OAuth/Web free 模型列表。
func IsOpenAIModelListFreeTierAccount(account *Account) bool {
	return IsOpenAIModelListAccount(account) && account.GetOpenAIPlanType() == "free"
}

// IsOpenAIModelListPaidTierAccount 报告账号是否应使用 OpenAI OAuth/Web paid 模型列表。
// 除 free 以外的其它/未知 plan 均按 paid 处理。
func IsOpenAIModelListPaidTierAccount(account *Account) bool {
	return IsOpenAIModelListAccount(account) && account.GetOpenAIPlanType() != "free"
}

// IsOpenAIModelListAccount reports whether an account uses the configured Free/Paid catalog.
func IsOpenAIModelListAccount(account *Account) bool {
	return account != nil && !account.IsOpenAISiwc() && account.Platform == PlatformOpenAI &&
		(account.Type == AccountTypeOAuth || account.Type == AccountTypeWeb)
}

func defaultOpenAIModelListSettings() *OpenAIModelListSettings {
	return &OpenAIModelListSettings{
		FreeModelIDs: []string{
			"codex-auto-review",
			"gpt-5.6-luna",
			"gpt-5.6-terra",
			"gpt-6-luna",
			"gpt-image-2",
			"gpt-image-2.5",
			"gpt-reserve",
		},
		PaidModelIDs: []string{
			"codex-auto-review",
			"gpt-5.6-luna",
			"gpt-5.6-terra",
			"gpt-5.6-sol",
			"gpt-6-luna",
			"gpt-6-sol",
			"gpt-6-astra",
			"gpt-6.1-sol",
			"gpt-image-2",
			"gpt-image-2.5",
			"gpt-reserve",
		},
	}
}

func applyOpenAIModelListSettingsFromMap(target *OpenAIModelListSettings, settings map[string]string) {
	if target == nil {
		return
	}
	if ids := parseOpenAIModelIDs(settings[SettingKeyOpenAIFreeModelIDs]); len(ids) > 0 {
		target.FreeModelIDs = ids
	}
	if ids := parseOpenAIModelIDs(settings[SettingKeyOpenAIPaidModelIDs]); len(ids) > 0 {
		target.PaidModelIDs = ids
	}
}

func normalizeOpenAIModelIDs(ids []string) []string {
	out := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func parseOpenAIModelIDs(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var ids []string
	if err := json.Unmarshal([]byte(raw), &ids); err != nil {
		return nil
	}
	return normalizeOpenAIModelIDs(ids)
}
