package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"golang.org/x/sync/singleflight"
)

// Kiro 系统设置：管理 Kiro 平台特有的全局参数（与 SystemSettings 解耦）。
//
// 当前字段：
//   - CreditUSDRate     —— Kiro 上游每 1 credit 折算 USD 价格，默认 0.04，
//     用于 BillingMode=credit 路径（gateway_service.go / openai_gateway_service.go）
//     在写入 UsageLog 之前把 ForwardResult.CreditCost (credits) 换算成 USD。
//   - DefaultRegion     —— 默认 AWS region（仅作为账号级 credentials.region 的兜底，
//     不会覆盖账号显式设置）。
//   - DefaultProfileARN —— 默认 CodeWhisperer profile ARN（同上的兜底语义）。

const (
	// defaultKiroCreditUSDRate 是单条 Kiro credit 折算 USD 的默认比例（产品口径）。
	defaultKiroCreditUSDRate = 0.04
	// defaultKiroDefaultRegion 是 Kiro 上游缺省 region。
	defaultKiroDefaultRegion = "us-east-1"

	// kiroSettingsCacheTTL 控制整份 Kiro 设置的进程内缓存有效期。
	// 调度、转发与计费共用缓存；DB 抖动时 fallback 在 errorTTL 后重试。
	kiroSettingsCacheTTL  = 60 * time.Second
	kiroSettingsErrorTTL  = 5 * time.Second
	kiroSettingsDBTimeout = 5 * time.Second

	// kiroCreditUSDRateMin/Max 是合法配置区间（开区间）。
	// 0.04 USD/credit 是产品口径；放宽上下限以便管理员在异常上游单价下调整。
	kiroCreditUSDRateMax = 100.0

	defaultKiroContextWindow      = 200_000
	defaultKiroLargeContextWindow = 1_000_000
	kiroContextWindowMax          = 10_000_000
	kiroModelContextWindowsMax    = 500
	kiroModelContextKeyMaxBytes   = 256

	defaultKiroAccountRequestIntervalSeconds = 0
	defaultKiroAccountQueueTimeoutSeconds    = 30
	defaultKiroAccountQueueMaxSize           = 100
	kiroAccountRequestIntervalSecondsMax     = 86400
	kiroAccountQueueTimeoutSecondsMax        = 3600
	kiroAccountQueueMaxSizeMax               = 10000
)

// KiroSystemSettings 是 /admin/settings/kiro GET/PUT 的载体。
type KiroSystemSettings struct {
	CreditUSDRate                 float64
	DefaultRegion                 string
	DefaultProfileARN             string
	FreeModelIDs                  []string
	PaidModelIDs                  []string
	DefaultContextWindow          int
	AccountRequestIntervalSeconds int
	AccountQueueTimeoutSeconds    int
	AccountQueueMaxSize           int
	ModelContextWindows           map[string]int
	KeepHistoryImagesEnabled      bool
	ManyImageDownscaleEnabled     bool
}

// cachedKiroSettings 保存热路径共享的只读 Kiro 设置及最近一次查库错误。
type cachedKiroSettings struct {
	settings  *KiroSystemSettings
	err       error
	expiresAt int64 // unix nano
}

// kiroSettingsState 是 SettingService 的 Kiro 子状态（atomic 缓存 + singleflight 去抖）。
type kiroSettingsState struct {
	settingsCache atomic.Value // *cachedKiroSettings
	settingsSF    singleflight.Group
}

func newKiroSettingsState() *kiroSettingsState {
	return &kiroSettingsState{}
}

// kiroState 返回 SettingService 实例自己的 Kiro 设置缓存状态。
func (s *SettingService) kiroState() *kiroSettingsState {
	if s == nil {
		return nil
	}
	if s.kiroSettings == nil {
		s.kiroSettings = newKiroSettingsState()
	}
	return s.kiroSettings
}

// GetKiroSettings 直接查库读取当前 Kiro 系统设置，供管理端获取最新值及真实错误。
// 未设置的键回退到默认值；热路径使用 kiroSettingsCached。
func (s *SettingService) GetKiroSettings(ctx context.Context) (*KiroSystemSettings, error) {
	if s == nil || s.settingRepo == nil {
		return defaultKiroSystemSettings(), nil
	}
	values, err := s.settingRepo.GetMultiple(ctx, []string{
		SettingKeyKiroCreditUSDRate,
		SettingKeyKiroDefaultRegion,
		SettingKeyKiroDefaultProfileARN,
		SettingKeyKiroFreeModelIDs,
		SettingKeyKiroPaidModelIDs,
		SettingKeyKiroDefaultContextWindow,
		SettingKeyKiroModelContextWindows,
		SettingKeyKiroAccountRequestIntervalSeconds,
		SettingKeyKiroAccountQueueTimeoutSeconds,
		SettingKeyKiroAccountQueueMaxSize,
		SettingKeyKiroKeepHistoryImagesEnabled,
		SettingKeyKiroManyImageDownscaleEnabled,
	})
	if err != nil {
		return nil, fmt.Errorf("get kiro settings: %w", err)
	}
	out := defaultKiroSystemSettings()
	applyKiroSettingsFromMap(out, values)
	return out, nil
}

// UpdateKiroSettings 写入 Kiro 系统设置。会重置进程内缓存。
func (s *SettingService) UpdateKiroSettings(ctx context.Context, in *KiroSystemSettings) error {
	if s == nil || s.settingRepo == nil {
		return errors.New("setting service is not configured")
	}
	if in == nil {
		return errors.New("kiro settings payload is nil")
	}
	in = normalizeKiroSettingsForUpdate(in)
	if err := validateKiroSettings(in); err != nil {
		return err
	}
	updates := make(map[string]string, 11)
	if err := appendKiroSettingsUpdates(updates, in); err != nil {
		return err
	}
	if err := s.settingRepo.SetMultiple(ctx, updates); err != nil {
		return fmt.Errorf("persist kiro settings: %w", err)
	}
	// 失效进程内缓存，让下一次热路径读取重新加载整份设置。
	if state := s.kiroState(); state != nil {
		state.settingsCache.Store((*cachedKiroSettings)(nil))
	}
	s.triggerOnUpdate()
	return nil
}

// GetKiroCreditUSDRate 从共享设置缓存读取费率，DB 错误时退化到默认 0.04。
func (s *SettingService) GetKiroCreditUSDRate(ctx context.Context) float64 {
	return s.kiroSettingsCached(ctx).CreditUSDRate
}

// kiroSettingsCached 返回热路径共享的只读设置，DB 错误时短暂缓存默认设置。
// 调用方不得修改返回对象及其中的切片、map。
func (s *SettingService) kiroSettingsCached(ctx context.Context) *KiroSystemSettings {
	settings, _ := s.kiroSettingsCachedWithError(ctx)
	return settings
}

// kiroSettingsCachedWithError 同时返回缓存的查库错误，供需要保留失败语义的调用方使用。
func (s *SettingService) kiroSettingsCachedWithError(ctx context.Context) (*KiroSystemSettings, error) {
	if s == nil || s.settingRepo == nil {
		return defaultKiroSystemSettings(), nil
	}
	state := s.kiroState()

	if cached, _ := state.settingsCache.Load().(*cachedKiroSettings); cached != nil {
		if time.Now().UnixNano() < cached.expiresAt {
			return cached.settings, cached.err
		}
	}

	result, err, _ := state.settingsSF.Do("kiro_settings", func() (any, error) {
		if cached, _ := state.settingsCache.Load().(*cachedKiroSettings); cached != nil {
			if time.Now().UnixNano() < cached.expiresAt {
				return cached.settings, cached.err
			}
		}
		if ctx == nil {
			ctx = context.Background()
		}
		dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), kiroSettingsDBTimeout)
		defer cancel()
		settings, err := s.GetKiroSettings(dbCtx)
		ttl := kiroSettingsCacheTTL
		if err != nil {
			settings = defaultKiroSystemSettings()
			ttl = kiroSettingsErrorTTL
		}
		state.settingsCache.Store(&cachedKiroSettings{
			settings:  settings,
			err:       err,
			expiresAt: time.Now().Add(ttl).UnixNano(),
		})
		return settings, err
	})
	if settings, ok := result.(*KiroSystemSettings); ok {
		return settings, err
	}
	return defaultKiroSystemSettings(), err
}

// defaultKiroSystemSettings 返回带默认值的 KiroSystemSettings 副本。
func defaultKiroSystemSettings() *KiroSystemSettings {
	return &KiroSystemSettings{
		CreditUSDRate:                 defaultKiroCreditUSDRate,
		DefaultRegion:                 defaultKiroDefaultRegion,
		DefaultProfileARN:             "",
		FreeModelIDs:                  append([]string(nil), domain.DefaultKiroFreeModelIDs...),
		PaidModelIDs:                  defaultKiroPaidModelIDs(),
		DefaultContextWindow:          defaultKiroContextWindow,
		AccountRequestIntervalSeconds: defaultKiroAccountRequestIntervalSeconds,
		AccountQueueTimeoutSeconds:    defaultKiroAccountQueueTimeoutSeconds,
		AccountQueueMaxSize:           defaultKiroAccountQueueMaxSize,
		ModelContextWindows:           defaultKiroModelContextWindows(),
	}
}

func defaultKiroPaidModelIDs() []string {
	return append([]string(nil), domain.DefaultKiroPaidModelIDs...)
}

func defaultKiroModelContextWindows() map[string]int {
	return map[string]int{
		"auto":              defaultKiroContextWindow,
		"claude-opus-4.7":   defaultKiroLargeContextWindow,
		"claude-opus-4.6":   defaultKiroLargeContextWindow,
		"claude-opus-4.5":   defaultKiroContextWindow,
		"claude-sonnet-4.6": defaultKiroLargeContextWindow,
		"claude-sonnet-4.5": defaultKiroContextWindow,
		"claude-sonnet-4":   defaultKiroContextWindow,
		"claude-haiku-4.5":  defaultKiroContextWindow,
		"deepseek-3.2":      defaultKiroContextWindow,
		"minimax-m2.5":      defaultKiroContextWindow,
		"minimax-m2.1":      defaultKiroContextWindow,
		"glm-5":             defaultKiroContextWindow,
		"qwen3-coder-next":  defaultKiroContextWindow,
	}
}

// validateKiroSettings 校验入参合法性。规则：
//   - CreditUSDRate ∈ (0, kiroCreditUSDRateMax)
//   - DefaultRegion / DefaultProfileARN 长度 <= 256（防止滥用）
func normalizeKiroSettingsForUpdate(in *KiroSystemSettings) *KiroSystemSettings {
	if in == nil {
		return nil
	}
	out := *in
	// Keep older internal callers/tests compatible: before context windows existed,
	// a zero value struct did not need to set them. Explicit admin updates are
	// merged onto current settings first, so an invalid zero still reaches
	// validation with a non-nil ModelContextWindows map and is rejected.
	if out.DefaultContextWindow == 0 && out.ModelContextWindows == nil {
		out.DefaultContextWindow = defaultKiroContextWindow
		out.ModelContextWindows = map[string]int{}
	}
	if out.AccountQueueTimeoutSeconds == 0 && out.AccountRequestIntervalSeconds == 0 && out.AccountQueueMaxSize == 0 {
		out.AccountQueueTimeoutSeconds = defaultKiroAccountQueueTimeoutSeconds
		out.AccountQueueMaxSize = defaultKiroAccountQueueMaxSize
	}
	return &out
}

func validateKiroSettings(in *KiroSystemSettings) error {
	if in == nil {
		return errors.New("kiro settings cannot be nil")
	}
	if in.CreditUSDRate <= 0 || in.CreditUSDRate >= kiroCreditUSDRateMax {
		return fmt.Errorf("kiro credit_usd_rate must be in (0, %.0f): got %g", kiroCreditUSDRateMax, in.CreditUSDRate)
	}
	if len(in.DefaultRegion) > 256 {
		return errors.New("kiro default_region too long (max 256)")
	}
	if len(in.DefaultProfileARN) > 256 {
		return errors.New("kiro default_profile_arn too long (max 256)")
	}
	if len(normalizeKiroModelIDs(in.FreeModelIDs)) == 0 {
		return errors.New("kiro free_model_ids cannot be empty")
	}
	if len(normalizeKiroModelIDs(in.PaidModelIDs)) == 0 {
		return errors.New("kiro paid_model_ids cannot be empty")
	}
	if in.DefaultContextWindow < 1 || in.DefaultContextWindow > kiroContextWindowMax {
		return fmt.Errorf("kiro default_context_window must be in [1, %d]: got %d", kiroContextWindowMax, in.DefaultContextWindow)
	}
	if in.AccountRequestIntervalSeconds < 0 || in.AccountRequestIntervalSeconds > kiroAccountRequestIntervalSecondsMax {
		return fmt.Errorf("kiro account_request_interval_seconds must be in [0, %d]: got %d", kiroAccountRequestIntervalSecondsMax, in.AccountRequestIntervalSeconds)
	}
	if in.AccountQueueTimeoutSeconds < 1 || in.AccountQueueTimeoutSeconds > kiroAccountQueueTimeoutSecondsMax {
		return fmt.Errorf("kiro account_queue_timeout_seconds must be in [1, %d]: got %d", kiroAccountQueueTimeoutSecondsMax, in.AccountQueueTimeoutSeconds)
	}
	if in.AccountQueueMaxSize < 0 || in.AccountQueueMaxSize > kiroAccountQueueMaxSizeMax {
		return fmt.Errorf("kiro account_queue_max_size must be in [0, %d]: got %d", kiroAccountQueueMaxSizeMax, in.AccountQueueMaxSize)
	}
	if len(in.ModelContextWindows) > kiroModelContextWindowsMax {
		return fmt.Errorf("kiro model_context_windows cannot contain more than %d entries", kiroModelContextWindowsMax)
	}
	for model, window := range in.ModelContextWindows {
		trimmed := strings.TrimSpace(model)
		if trimmed == "" {
			return errors.New("kiro model_context_windows model key cannot be empty")
		}
		if len(trimmed) > kiroModelContextKeyMaxBytes {
			return fmt.Errorf("kiro model_context_windows model key too long (max %d)", kiroModelContextKeyMaxBytes)
		}
		if window < 1 || window > kiroContextWindowMax {
			return fmt.Errorf("kiro model_context_windows[%s] must be in [1, %d]: got %d", trimmed, kiroContextWindowMax, window)
		}
	}
	return nil
}

// appendKiroSettingsUpdates 把 KiroSystemSettings 序列化进 settings KV updates map。
func appendKiroSettingsUpdates(updates map[string]string, in *KiroSystemSettings) error {
	if updates == nil {
		return errors.New("updates map is nil")
	}
	if in == nil {
		return nil
	}
	freeIDs := normalizeKiroModelIDs(in.FreeModelIDs)
	paidIDs := normalizeKiroModelIDs(in.PaidModelIDs)
	freeJSON, err := json.Marshal(freeIDs)
	if err != nil {
		return fmt.Errorf("serialize kiro free_model_ids: %w", err)
	}
	paidJSON, err := json.Marshal(paidIDs)
	if err != nil {
		return fmt.Errorf("serialize kiro paid_model_ids: %w", err)
	}
	modelContextWindowsJSON, err := json.Marshal(normalizeKiroModelContextWindows(in.ModelContextWindows))
	if err != nil {
		return fmt.Errorf("serialize kiro model_context_windows: %w", err)
	}
	updates[SettingKeyKiroCreditUSDRate] = strconv.FormatFloat(in.CreditUSDRate, 'f', -1, 64)
	updates[SettingKeyKiroDefaultRegion] = strings.TrimSpace(in.DefaultRegion)
	updates[SettingKeyKiroDefaultProfileARN] = strings.TrimSpace(in.DefaultProfileARN)
	updates[SettingKeyKiroFreeModelIDs] = string(freeJSON)
	updates[SettingKeyKiroPaidModelIDs] = string(paidJSON)
	updates[SettingKeyKiroDefaultContextWindow] = strconv.Itoa(in.DefaultContextWindow)
	updates[SettingKeyKiroModelContextWindows] = string(modelContextWindowsJSON)
	updates[SettingKeyKiroAccountRequestIntervalSeconds] = strconv.Itoa(in.AccountRequestIntervalSeconds)
	updates[SettingKeyKiroAccountQueueTimeoutSeconds] = strconv.Itoa(in.AccountQueueTimeoutSeconds)
	updates[SettingKeyKiroAccountQueueMaxSize] = strconv.Itoa(in.AccountQueueMaxSize)
	updates[SettingKeyKiroKeepHistoryImagesEnabled] = strconv.FormatBool(in.KeepHistoryImagesEnabled)
	updates[SettingKeyKiroManyImageDownscaleEnabled] = strconv.FormatBool(in.ManyImageDownscaleEnabled)
	return nil
}

// applyKiroSettingsFromMap 把 settings KV map 反序列化进 KiroSystemSettings。
// 缺失或非法的 key 保留 target 中的现有（默认）值。
func applyKiroSettingsFromMap(target *KiroSystemSettings, settings map[string]string) {
	if target == nil {
		return
	}
	if rate := parseKiroCreditUSDRate(settings[SettingKeyKiroCreditUSDRate]); rate > 0 {
		target.CreditUSDRate = rate
	}
	if region := strings.TrimSpace(settings[SettingKeyKiroDefaultRegion]); region != "" {
		target.DefaultRegion = region
	}
	if arn := strings.TrimSpace(settings[SettingKeyKiroDefaultProfileARN]); arn != "" {
		target.DefaultProfileARN = arn
	}
	if ids := parseKiroModelIDs(settings[SettingKeyKiroFreeModelIDs]); len(ids) > 0 {
		target.FreeModelIDs = ids
	}
	if ids := parseKiroModelIDs(settings[SettingKeyKiroPaidModelIDs]); len(ids) > 0 {
		target.PaidModelIDs = ids
	}
	if window, ok := parseKiroDefaultContextWindow(settings[SettingKeyKiroDefaultContextWindow]); ok {
		target.DefaultContextWindow = window
	}
	if windows, ok := parseKiroModelContextWindows(settings[SettingKeyKiroModelContextWindows]); ok {
		target.ModelContextWindows = windows
	}
	if value, ok := parseKiroIntInRange(settings[SettingKeyKiroAccountRequestIntervalSeconds], 0, kiroAccountRequestIntervalSecondsMax); ok {
		target.AccountRequestIntervalSeconds = value
	}
	if value, ok := parseKiroIntInRange(settings[SettingKeyKiroAccountQueueTimeoutSeconds], 1, kiroAccountQueueTimeoutSecondsMax); ok {
		target.AccountQueueTimeoutSeconds = value
	}
	if value, ok := parseKiroIntInRange(settings[SettingKeyKiroAccountQueueMaxSize], 0, kiroAccountQueueMaxSizeMax); ok {
		target.AccountQueueMaxSize = value
	}
	if enabled, err := strconv.ParseBool(strings.TrimSpace(settings[SettingKeyKiroKeepHistoryImagesEnabled])); err == nil {
		target.KeepHistoryImagesEnabled = enabled
	}
	if enabled, err := strconv.ParseBool(strings.TrimSpace(settings[SettingKeyKiroManyImageDownscaleEnabled])); err == nil {
		target.ManyImageDownscaleEnabled = enabled
	}
}

func normalizeKiroModelIDs(ids []string) []string {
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

func parseKiroModelIDs(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var ids []string
	if err := json.Unmarshal([]byte(raw), &ids); err != nil {
		return nil
	}
	return normalizeKiroModelIDs(ids)
}

func parseKiroDefaultContextWindow(raw string) (int, bool) {
	return parseKiroIntInRange(raw, 1, kiroContextWindowMax)
}

func parseKiroIntInRange(raw string, min, max int) (int, bool) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return 0, false
	}
	parsed, err := strconv.Atoi(v)
	if err != nil || parsed < min || parsed > max {
		return 0, false
	}
	return parsed, true
}

func parseKiroModelContextWindows(raw string) (map[string]int, bool) {
	if strings.TrimSpace(raw) == "" {
		return nil, false
	}
	var windows map[string]int
	if err := json.Unmarshal([]byte(raw), &windows); err != nil {
		return nil, false
	}
	return normalizeKiroModelContextWindows(windows), true
}

func normalizeKiroModelContextWindows(windows map[string]int) map[string]int {
	out := make(map[string]int, len(windows))
	for model, window := range windows {
		trimmed := strings.TrimSpace(model)
		if trimmed == "" || window <= 0 || window > kiroContextWindowMax {
			continue
		}
		out[trimmed] = window
	}
	return out
}

func (s *SettingService) kiroSettingsOrDefault(ctx context.Context) *KiroSystemSettings {
	return s.kiroSettingsCached(ctx)
}

func (s *SettingService) KiroModelIDsForAccount(ctx context.Context, account *Account) []string {
	return kiroModelIDsForAccountSettings(s.kiroSettingsOrDefault(ctx), account)
}

func kiroModelIDsForAccountSettings(settings *KiroSystemSettings, account *Account) []string {
	if kiroAccountHasFreeSubscription(account) {
		return append([]string(nil), settings.FreeModelIDs...)
	}
	ids := make([]string, 0, len(settings.PaidModelIDs)+len(settings.FreeModelIDs))
	seen := make(map[string]struct{}, len(settings.PaidModelIDs)+len(settings.FreeModelIDs))
	for _, id := range append(append([]string(nil), settings.PaidModelIDs...), settings.FreeModelIDs...) {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		ids = append(ids, trimmed)
	}
	return ids
}

// KiroResolveSupportedModel resolves account-owned aliases and checks the account's
// subscription catalog. Without an explicit mapping, catalog IDs pass through.
// An empty request is allowed for account selection without a model constraint.
func KiroResolveSupportedModel(settings *KiroSystemSettings, account *Account, requestedModel string) (mappedModel string, supported bool) {
	if account == nil || account.Platform != PlatformKiro {
		return "", false
	}
	if strings.TrimSpace(requestedModel) == "" {
		return "", true
	}
	mappedModel, matched := resolveKiroModelMapping(account, requestedModel)
	if len(accountExplicitModelMapping(account)) > 0 && !matched {
		return mappedModel, false
	}
	if settings == nil {
		settings = defaultKiroSystemSettings()
	}
	for _, id := range kiroModelIDsForAccountSettings(settings, account) {
		if id == mappedModel {
			return mappedModel, true
		}
	}
	return mappedModel, false
}

// resolveKiroModelMapping resolves explicit exact/wildcard rules before trying
// the platform-normalized request. Unmapped IDs pass through unchanged.
func resolveKiroModelMapping(account *Account, requestedModel string) (string, bool) {
	mapping := accountExplicitModelMapping(account)
	if mapped, matched := resolveRequestedModelInMapping(mapping, requestedModel); matched {
		return strings.TrimSpace(mapped), true
	}
	normalized := normalizeRequestedModelForLookup(PlatformKiro, requestedModel)
	if normalized != requestedModel {
		if mapped, matched := resolveRequestedModelInMapping(mapping, normalized); matched {
			return strings.TrimSpace(mapped), true
		}
	}
	return normalized, false
}

func (s *SettingService) KiroResolveSupportedModel(ctx context.Context, account *Account, requestedModel string) (string, bool) {
	return KiroResolveSupportedModel(s.kiroSettingsOrDefault(ctx), account, requestedModel)
}

// KiroAccountSupportsModel retains the compatibility signature; the mapping
// target is derived from the account so callers cannot bypass explicit rules.
func (s *SettingService) KiroAccountSupportsModel(ctx context.Context, account *Account, requestedModel, _ string) bool {
	_, supported := s.KiroResolveSupportedModel(ctx, account, requestedModel)
	return supported
}

func parseKiroCreditUSDRate(raw string) float64 {
	v := strings.TrimSpace(raw)
	if v == "" {
		return defaultKiroCreditUSDRate
	}
	parsed, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return defaultKiroCreditUSDRate
	}
	if parsed <= 0 || parsed >= kiroCreditUSDRateMax {
		return defaultKiroCreditUSDRate
	}
	return parsed
}
