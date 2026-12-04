package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// CreateShadow creates one shadow per kind for an OpenAI OAuth parent.
// 安全不变量：Credentials 恒不含 auth token（仅 model_mapping，守卫 isAllowedSparkShadowCredentialsUpdate 放行）。
func (s *adminServiceImpl) CreateShadow(ctx context.Context, parentID int64, opts ShadowOptions) (*Account, error) {
	shadowType := strings.TrimSpace(opts.ShadowType)
	if shadowType == "" {
		shadowType = "spark"
	}
	quotaDimension, protocol, label := QuotaDimensionSpark, UpstreamProtocolDefault, "Spark"
	modelMapping := defaultSparkShadowModelMapping()
	switch shadowType {
	case "spark":
	case "excel":
		quotaDimension, protocol, label = QuotaDimensionGlobal, UpstreamProtocolExcel, "Excel"
		modelMapping = map[string]any{}
	default:
		return nil, infraerrors.BadRequest("SHADOW_TYPE_INVALID", "shadow_type must be spark or excel")
	}
	errorPrefix := strings.ToUpper(shadowType) + "_SHADOW_"
	// 1. 加载母账号并校验平台/类型
	parent, err := s.accountRepo.GetByID(ctx, parentID)
	if err != nil {
		return nil, fmt.Errorf("get parent account: %w", err)
	}
	if parent.IsOpenAISiwc() {
		return nil, ErrOpenAISiwcInferenceUnavailable
	}
	if !parent.IsOpenAIOAuth() || (shadowType == "spark" && parent.Type != AccountTypeOAuth) {
		return nil, infraerrors.New(http.StatusBadRequest, errorPrefix+"INVALID_PARENT",
			"shadow requires an OpenAI OAuth parent account")
	}
	// G6:母账号本身不能是影子,否则会建出二级影子——resolveCredentialAccount 只解一层,
	// 会解析到无凭据的一级影子,进入坏调度/上游失败。
	if parent.IsShadow() {
		return nil, infraerrors.New(http.StatusBadRequest, errorPrefix+"PARENT_IS_SHADOW",
			"shadow parent must be a real account, not another shadow")
	}

	// 2. Enforce uniqueness independently for each quota/protocol pair.
	shadows, err := s.listShadowsByParentAndKind(ctx, parentID, quotaDimension, protocol)
	if err != nil {
		return nil, fmt.Errorf("check existing shadows: %w", err)
	}
	if len(shadows) > 0 {
		return nil, infraerrors.New(http.StatusConflict, errorPrefix+"ALREADY_EXISTS",
			"parent account already has a shadow account")
	}

	// 3. 解析分组。未指定 GroupIDs 时:优先**继承母账号当前分组**(影子与母同路由域,母在自定义
	// 组时该组的 spark 请求也能选到影子;G1 决策);母无分组再回落 openai-default(F4)。
	// 显式指定 GroupIDs 时,与 UpdateAccount 对齐先校验存在性(创建前),避免建出影子后再因无效组
	// 失败而留下孤儿影子(一母一影唯一索引会挡住重试)——外审 C/P1。
	groupIDs := opts.GroupIDs
	if len(groupIDs) > 0 {
		if s.groupRepo != nil {
			if err := s.validateGroupIDsExist(ctx, groupIDs); err != nil {
				return nil, err
			}
		}
	} else if len(parent.GroupIDs) > 0 {
		groupIDs = append([]int64(nil), parent.GroupIDs...)
	} else if s.groupRepo != nil {
		defaultGroupName := PlatformOpenAI + "-default"
		if groups, gerr := s.groupRepo.ListActiveByPlatform(ctx, PlatformOpenAI); gerr == nil {
			for _, g := range groups {
				if g.Name == defaultGroupName {
					groupIDs = []int64{g.ID}
					break
				}
			}
		}
	}
	if err := s.ValidateAccountGroupBindings(ctx, groupIDs); err != nil {
		return nil, err
	}

	// 4. 构造影子账号（安全不变量：Credentials 恒不含 auth token，仅含 model_mapping）。
	// name 为空时默认 "<母账号名> (Spark)"——否则空 name 会在 ent(name NotEmpty)处变成裸 500
	// (外审 E/P2);并 rune 安全截断到 ent MaxLen(100)。
	name := strings.TrimSpace(opts.Name)
	if name == "" {
		name = parent.Name + " (" + label + ")"
	}
	if runes := []rune(name); len(runes) > 100 {
		name = string(runes[:100])
	}
	// Each route starts with independent scheduling settings.
	concurrency, priority := opts.Concurrency, opts.Priority
	if concurrency <= 0 {
		concurrency = 1
		if protocol == UpstreamProtocolExcel {
			concurrency = 10
		}
	}
	if priority <= 0 {
		priority = 50
	}
	shadow := &Account{
		Name:             name,
		Platform:         PlatformOpenAI,
		Type:             AccountTypeOAuth,
		Status:           StatusActive,
		Credentials:      map[string]any{"model_mapping": modelMapping},
		ParentAccountID:  &parentID,
		QuotaDimension:   quotaDimension,
		UpstreamProtocol: protocol,
		Priority:         priority,
		Concurrency:      concurrency,
		Schedulable:      true,
	}
	if shadow.IsBasispointsExcelShadow() {
		if opts.ProxyID != nil {
			if *opts.ProxyID < 0 {
				return nil, infraerrors.BadRequest("PROXY_ID_INVALID", "proxy_id must be zero or positive")
			}
			if *opts.ProxyID > 0 {
				if s.proxyRepo == nil {
					return nil, infraerrors.BadRequest("PROXY_NOT_FOUND", "selected proxy is unavailable")
				}
				shadow.Proxy, err = s.proxyRepo.GetByID(ctx, *opts.ProxyID)
				if err != nil {
					return nil, err
				}
				if shadow.Proxy == nil {
					return nil, infraerrors.BadRequest("PROXY_NOT_FOUND", "selected proxy is unavailable")
				}
				shadow.ProxyID = cloneAccountValuePointer(opts.ProxyID)
			}
		}
		shadow.Extra, err = MergeAccountProxyPoolConfig(nil, opts.ProxyPoolConfig)
		if err != nil {
			return nil, err
		}
		if err := ValidateAccountProxyPoolCombination(opts.ProxyPoolConfig, shadow.Proxy); err != nil {
			return nil, err
		}
	}
	if shadow.IsSparkShadow() {
		shadow.ProxyID, shadow.Proxy = parent.ProxyID, parent.Proxy
		shadow.Extra = map[string]any{
			openAILongContextBillingEnabledKey: parent.IsOpenAILongContextBillingEnabled(),
		}
		if cfg, configured := parent.GetProxyPoolConfig(); configured {
			shadow.Extra[AccountProxyPoolConfigExtraKey] = map[string]any{
				"count": cfg.Count, "concurrency": cfg.Concurrency,
			}
		}
	}

	// 5. 优先使用原子影子创建能力：在同一事务里锁定仍未删除的母账号，
	// 创建影子、绑定分组并写 scheduler outbox。它与批量删除采用一致的表锁顺序，
	// 避免删除提交后又插入一个指向软删除母账号的新影子。
	if creator, ok := s.accountRepo.(interface {
		CreateShadowWithAccountGroups(context.Context, int64, *Account, []AccountGroup) error
	}); ok {
		groups := make([]AccountGroup, 0, len(groupIDs))
		for index, groupID := range groupIDs {
			groups = append(groups, AccountGroup{GroupID: groupID, Priority: index + 1})
		}
		if err := creator.CreateShadowWithAccountGroups(ctx, parentID, shadow, groups); err != nil {
			if errors.Is(err, ErrAccountNotFound) {
				return nil, fmt.Errorf("get parent account: %w", err)
			}
			if existing, qerr := s.listShadowsByParentAndKind(ctx, parentID, quotaDimension, protocol); qerr == nil && len(existing) > 0 {
				return nil, infraerrors.New(http.StatusConflict, errorPrefix+"ALREADY_EXISTS",
					"parent account already has a shadow account")
			}
			return nil, fmt.Errorf("create shadow: %w", err)
		}
		shadow.GroupIDs = append([]int64(nil), groupIDs...)
		if shadow.IsBasispointsExcelShadow() {
			s.ensureAccountProxyPoolAssignmentBestEffort(ctx, "create_shadow", shadow)
		}
		return shadow, nil
	}

	// 兼容不具备原子创建能力的测试桩与第三方仓储实现。
	if err := s.accountRepo.Create(ctx, shadow); err != nil {
		if existing, qerr := s.listShadowsByParentAndKind(ctx, parentID, quotaDimension, protocol); qerr == nil && len(existing) > 0 {
			return nil, infraerrors.New(http.StatusConflict, errorPrefix+"ALREADY_EXISTS",
				"parent account already has a shadow account")
		}
		return nil, fmt.Errorf("create shadow: %w", err)
	}
	if len(groupIDs) > 0 {
		if err := s.accountRepo.BindGroups(ctx, shadow.ID, groupIDs); err != nil {
			if delErr := s.accountRepo.Delete(context.WithoutCancel(ctx), shadow.ID); delErr != nil {
				slog.Error("shadow_bind_groups_rollback_failed",
					"shadow_id", shadow.ID, "parent_id", parentID, "delete_err", delErr)
			}
			return nil, fmt.Errorf("bind groups for shadow: %w", err)
		}
		shadow.GroupIDs = groupIDs
	}

	if shadow.IsBasispointsExcelShadow() {
		s.ensureAccountProxyPoolAssignmentBestEffort(ctx, "create_shadow", shadow)
	}
	return shadow, nil
}

// Proxy editing requires the full supported Excel identity, not just a protocol tag.
func hasRestrictedShadowSettings(account *Account) bool {
	return account.IsShadow() && !account.IsSIWCShadow()
}

func isExcelProxyEditable(account *Account) bool {
	return account != nil && account.ParentAccountID != nil && *account.ParentAccountID > 0 &&
		account.Platform == PlatformOpenAI && account.Type == AccountTypeOAuth &&
		account.IsBasispointsExcelShadow() && account.QuotaDimensionOrDefault() == QuotaDimensionGlobal
}

// Excel adds route-local temporary rules without widening Spark's whitelist.
func isAllowedShadowCredentialsUpdate(account *Account, credentials map[string]any) bool {
	if !account.IsBasispointsExcelShadow() {
		return isAllowedSparkShadowCredentialsUpdate(credentials)
	}
	for key := range credentials {
		if _, ok := sparkShadowAllowedCredentialKeys[key]; !ok && key != "temp_unschedulable_enabled" && key != "temp_unschedulable_rules" && key != excelFastBillingCredentialKey {
			return false
		}
	}
	_, err := parseExcelFastBillingConfig(credentials[excelFastBillingCredentialKey])
	return err == nil
}

func sanitizeShadowCredentials(account *Account, credentials map[string]any) map[string]any {
	out := sanitizeSparkShadowCredentials(credentials)
	if account.IsBasispointsExcelShadow() {
		for _, key := range []string{"temp_unschedulable_enabled", "temp_unschedulable_rules"} {
			if value, ok := credentials[key]; ok && value != nil {
				out[key] = value
			}
		}
		if value, supplied := credentials[excelFastBillingCredentialKey]; supplied {
			if config, err := parseExcelFastBillingConfig(value); err == nil && config != nil {
				out[excelFastBillingCredentialKey] = map[string]any{"enabled": config.Enabled, "models": config.Models}
			}
		} else if value, exists := account.Credentials[excelFastBillingCredentialKey]; exists {
			out[excelFastBillingCredentialKey] = value
		}
		// Compact is hidden for Excel; omission must not delete existing mappings.
		if _, supplied := credentials["compact_model_mapping"]; !supplied {
			if value, ok := account.Credentials["compact_model_mapping"]; ok {
				out["compact_model_mapping"] = value
			}
		}
	}
	return out
}

// listShadowsByParentAndKind scopes creation checks to one parent and quota/protocol pair.
func (s *adminServiceImpl) listShadowsByParentAndKind(ctx context.Context, parentID int64, quotaDimension, upstreamProtocol string) ([]*Account, error) {
	children, err := s.accountRepo.ListShadowsByParent(ctx, parentID)
	if err != nil {
		return nil, err
	}
	var shadows []*Account
	for _, child := range children {
		if child != nil && child.ParentAccountID != nil && *child.ParentAccountID == parentID &&
			child.QuotaDimensionOrDefault() == quotaDimension && child.UpstreamProtocolOrDefault() == upstreamProtocol {
			shadows = append(shadows, child)
		}
	}
	return shadows, nil
}

// propagateProxyToShadows syncs proxyID to Spark shadow accounts of parentID.
// It is called synchronously so that proxy changes are immediately consistent;
// accountRepo.Update triggers the scheduler outbox + cache propagation internally.
// Calling this for a non-parent account is a harmless no-op.
func (s *adminServiceImpl) propagateProxyToShadows(ctx context.Context, parentID int64, proxyID *int64) error {
	return propagateAccountProxyToShadows(ctx, s.accountRepo, parentID, proxyID)
}

func (s *adminServiceImpl) propagateProxyPoolConfigToShadows(ctx context.Context, parentID int64, cfg AccountProxyPoolConfig, configured bool) error {
	shadows, err := s.accountRepo.ListShadowsByParent(ctx, parentID)
	if err != nil {
		return fmt.Errorf("list shadows for proxy pool config propagation: %w", err)
	}
	for _, shadow := range shadows {
		if !shadow.IsSparkShadow() {
			continue
		}
		if shadow.Extra == nil {
			shadow.Extra = make(map[string]any)
		}
		if configured {
			shadow.Extra[AccountProxyPoolConfigExtraKey] = map[string]any{
				"count":       cfg.Count,
				"concurrency": cfg.Concurrency,
			}
		} else {
			delete(shadow.Extra, AccountProxyPoolConfigExtraKey)
		}
		if err := s.accountRepo.Update(ctx, shadow); err != nil {
			return fmt.Errorf("update shadow %d proxy pool config: %w", shadow.ID, err)
		}
	}
	return nil
}

// propagateAccountProxyToShadows preserves Spark proxy synchronization for admin
// and CRS updates. Excel configuration is resolved from the parent at runtime.
func propagateAccountProxyToShadows(ctx context.Context, repo AccountRepository, parentID int64, proxyID *int64) error {
	shadows, err := repo.ListShadowsByParent(ctx, parentID)
	if err != nil {
		return fmt.Errorf("list shadows for proxy propagation: %w", err)
	}
	for _, shadow := range shadows {
		if !shadow.IsSparkShadow() {
			continue
		}
		shadow.ProxyID = proxyID
		if err := repo.Update(ctx, shadow); err != nil {
			return fmt.Errorf("update shadow %d proxy: %w", shadow.ID, err)
		}
	}
	return nil
}
