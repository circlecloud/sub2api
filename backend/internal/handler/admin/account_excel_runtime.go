package admin

import (
	"context"
	"fmt"
	"log/slog"
	"sort"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// excelCredentialOwner validates the linked resource before any credential mutation.
func excelCredentialOwner(ctx context.Context, adminService service.AdminService, account *service.Account) (*service.Account, error) {
	if account == nil || !account.IsBasispointsExcelShadow() {
		return account, nil
	}
	if account.Platform != service.PlatformOpenAI || account.Type != service.AccountTypeOAuth || account.QuotaDimensionOrDefault() != service.QuotaDimensionGlobal {
		return nil, fmt.Errorf("invalid Excel shadow identity")
	}
	parent, err := adminService.GetAccount(ctx, *account.ParentAccountID)
	if err != nil {
		return nil, err
	}
	if parent == nil || parent.ID != *account.ParentAccountID || parent.IsShadow() || !parent.IsOpenAIOAuth() {
		return nil, fmt.Errorf("invalid Excel credential parent")
	}
	return parent, nil
}

// loadShadowRuntimeParents resolves parents in one batch, including parents not
// present on the current page. Its result lives only for this response.
func (h *AccountHandler) loadShadowRuntimeParents(ctx context.Context, accounts []*service.Account) map[int64]*service.Account {
	parents := make(map[int64]*service.Account)
	wanted := make(map[int64]struct{})
	for _, account := range accounts {
		if account != nil && account.ParentAccountID != nil {
			wanted[*account.ParentAccountID] = struct{}{}
		}
	}
	if len(wanted) == 0 {
		return parents
	}
	for _, account := range accounts {
		if account != nil {
			if _, ok := wanted[account.ID]; ok {
				parents[account.ID] = account
			}
		}
	}
	ids := make([]int64, 0, len(wanted))
	for id := range wanted {
		if parents[id] == nil {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 || h.adminService == nil {
		return parents
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	rows, err := h.adminService.GetAccountsByIDs(ctx, ids)
	if err != nil {
		slog.Warn("account_shadow_runtime_parents_failed", "error", err)
		return parents
	}
	for _, parent := range rows {
		if parent != nil {
			if _, ok := wanted[parent.ID]; ok {
				parents[parent.ID] = parent
			}
		}
	}
	return parents
}

// excelRuntimeDisplayAccount fails visibly without presenting stale shared
// settings as current. Routing identity and operator-owned fields remain intact.
func excelRuntimeDisplayAccount(account *service.Account, parents map[int64]*service.Account) *service.Account {
	if account == nil || !account.IsBasispointsExcelShadow() {
		return account
	}
	runtime, err := service.ComposeExcelShadowRuntimeAccount(account, parents[*account.ParentAccountID])
	if err == nil {
		return runtime
	}
	degraded := *account
	degraded.Credentials = excelShadowResponseCredentials(account)
	degraded.Extra = make(map[string]any)
	for _, key := range []string{"model_rate_limits", service.AccountProxyPoolConfigExtraKey, service.IntelligenceDetectionConfigExtraKey, service.IntelligenceDetectionLMDetectorConfigExtraKey, service.AccountExtraOpenAIImageSizeTiers} {
		if value, ok := account.Extra[key]; ok {
			degraded.Extra[key] = value
		}
	}
	// Scheduling state belongs to the shadow even when its parent is unavailable.
	if degraded.ErrorMessage == "" {
		degraded.ErrorMessage = "Excel parent runtime configuration unavailable"
	}
	return &degraded
}

// Only locally owned credential fields belong in an editable shadow response.
func excelShadowResponseCredentials(account *service.Account) map[string]any {
	credentials := make(map[string]any)
	for _, key := range []string{"model_mapping", "compact_model_mapping", "header_override_enabled", "header_overrides", "temp_unschedulable_enabled", "temp_unschedulable_rules", "excel_fast_billing"} {
		if value, ok := account.Credentials[key]; ok {
			credentials[key] = value
		}
	}
	return credentials
}

func restoreExcelResponseCredentials(out *dto.Account, source *service.Account) {
	if out == nil || source == nil || !source.IsBasispointsExcelShadow() {
		return
	}
	out.Credentials, out.CredentialsStatus = dto.RedactCredentials(excelShadowResponseCredentials(source))
}

func projectExcelRuntimeAccounts(accounts []service.Account, parents map[int64]*service.Account) []service.Account {
	projected := append([]service.Account(nil), accounts...)
	for i := range projected {
		projected[i] = *excelRuntimeDisplayAccount(&projected[i], parents)
	}
	return projected
}

func (h *AccountHandler) excelCapacityRuntimeAccount(ctx context.Context, account *service.Account) (*service.Account, error) {
	if account == nil || !account.IsBasispointsExcelShadow() {
		return account, nil
	}
	parents := h.loadShadowRuntimeParents(ctx, []*service.Account{account})
	runtime, err := service.ComposeExcelShadowRuntimeAccount(account, parents[*account.ParentAccountID])
	if err != nil {
		return nil, fmt.Errorf("Excel parent runtime configuration unavailable: %w", err)
	}
	return runtime, nil
}

// projectExcelSchedulerPools resolves the union once rather than loading a
// parent for every score candidate or group.
func (h *AccountHandler) projectExcelSchedulerPools(ctx context.Context, filter []service.Account, groups map[int64][]service.Account) ([]service.Account, map[int64][]service.Account) {
	var accounts []*service.Account
	collect := func(pool []service.Account) {
		for i := range pool {
			accounts = append(accounts, &pool[i])
		}
	}
	collect(filter)
	for _, pool := range groups {
		collect(pool)
	}
	parents := h.loadShadowRuntimeParents(ctx, accounts)
	project := func(pool []service.Account) []service.Account {
		out := make([]service.Account, 0, len(pool))
		for i := range pool {
			account := &pool[i]
			if account.IsBasispointsExcelShadow() {
				account = service.IntelligenceAccountCanonicalView(account)
				runtime, err := service.ComposeExcelShadowRuntimeAccount(account, parents[*account.ParentAccountID])
				if err != nil {
					continue // Unresolvable shared capacity must not produce an eligible score.
				}
				account = runtime
			}
			out = append(out, *account)
		}
		return out
	}
	projectedGroups := make(map[int64][]service.Account, len(groups))
	for id, pool := range groups {
		projectedGroups[id] = project(pool)
	}
	return project(filter), projectedGroups
}
