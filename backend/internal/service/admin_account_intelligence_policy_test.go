package service

import (
	"context"
	"fmt"
	"maps"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type intelligencePolicyAdminRepo struct {
	adminAccountProxyPoolRepo
	extraWrites int
}

func (r *intelligencePolicyAdminRepo) UpdateExtra(_ context.Context, id int64, patch map[string]any) error {
	r.extraWrites++
	account := r.accounts[id]
	account.Extra = maps.Clone(account.Extra)
	if account.Extra == nil {
		account.Extra = map[string]any{}
	}
	for key, value := range patch {
		if value == nil {
			delete(account.Extra, key)
		} else {
			account.Extra[key] = value
		}
	}
	return nil
}

func newIntelligencePolicyAdmin(account *Account) (*adminServiceImpl, *intelligencePolicyAdminRepo) {
	repo := &intelligencePolicyAdminRepo{adminAccountProxyPoolRepo: adminAccountProxyPoolRepo{accounts: map[int64]*Account{}}}
	if account != nil {
		repo.accounts[account.ID] = cloneAdminAccountProxyPoolAccount(account)
	}
	return &adminServiceImpl{accountRepo: repo}, repo
}

func TestAdminIntelligencePolicyCreate(t *testing.T) {
	for _, mode := range []string{"missing", "null", "inherit", "enabled", "disabled"} {
		t.Run(mode, func(t *testing.T) {
			svc, repo := newIntelligencePolicyAdmin(nil)
			extra := map[string]any{"custom": true}
			if mode == "null" {
				extra[IntelligenceDetectionConfigExtraKey] = nil
			} else if mode != "missing" {
				extra[IntelligenceDetectionConfigExtraKey] = map[string]any{"mode": mode}
			}
			created, err := svc.CreateAccount(t.Context(), &CreateAccountInput{Name: "account", Platform: PlatformOpenAI, Type: AccountTypeWeb, Extra: extra, SkipDefaultGroupBind: true})
			require.NoError(t, err)
			require.Equal(t, created.Extra, repo.accounts[created.ID].Extra)
			if mode == "missing" {
				require.NotContains(t, created.Extra, IntelligenceDetectionConfigExtraKey)
			} else {
				_, err = uuid.Parse(IntelligenceAccountActivationRevision(created))
				require.NoError(t, err)
			}
		})
	}
	for _, raw := range []any{"enabled", map[string]any{}, map[string]any{"mode": "wrong"}, map[string]any{"mode": "enabled", "activation_revision": "client"}} {
		svc, repo := newIntelligencePolicyAdmin(nil)
		_, err := svc.CreateAccount(t.Context(), &CreateAccountInput{Platform: PlatformOpenAI, Type: AccountTypeWeb, Extra: map[string]any{IntelligenceDetectionConfigExtraKey: raw}, SkipDefaultGroupBind: true})
		require.Error(t, err)
		require.Empty(t, repo.accounts)
	}
}

func TestAdminIntelligencePolicyUpdateLifecycle(t *testing.T) {
	for _, path := range []string{"update", "extra", "bulk"} {
		t.Run(path, func(t *testing.T) {
			account := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: intelligencePolicyTestExtra("enabled", "original")}
			svc, repo := newIntelligencePolicyAdmin(account)
			apply := func(extra map[string]any) error {
				switch path {
				case "update":
					_, err := svc.UpdateAccount(t.Context(), 1, &UpdateAccountInput{Extra: extra})
					return err
				case "extra":
					return svc.UpdateAccountExtra(t.Context(), 1, extra)
				default:
					_, err := svc.BulkUpdateAccounts(t.Context(), &BulkUpdateAccountsInput{AccountIDs: []int64{1}, Extra: extra})
					return err
				}
			}
			for _, patch := range []map[string]any{nil, {}, {"custom": true}, {IntelligenceDetectionConfigExtraKey: map[string]any{"mode": "enabled"}}, intelligencePolicyTestExtra("enabled", "original")} {
				require.NoError(t, apply(patch))
				require.Equal(t, "original", IntelligenceAccountActivationRevision(repo.accounts[1]))
			}
			for _, mode := range []string{"disabled", "inherit", "enabled"} {
				old := IntelligenceAccountActivationRevision(repo.accounts[1])
				require.NoError(t, apply(map[string]any{IntelligenceDetectionConfigExtraKey: map[string]any{"mode": mode}}))
				stored := repo.accounts[1]
				got, valid := IntelligenceAccountMode(stored)
				require.True(t, valid)
				require.Equal(t, mode, got)
				require.NotEqual(t, old, IntelligenceAccountActivationRevision(stored))
				_, err := uuid.Parse(IntelligenceAccountActivationRevision(stored))
				require.NoError(t, err)
			}
			old := IntelligenceAccountActivationRevision(repo.accounts[1])
			require.NoError(t, apply(map[string]any{IntelligenceDetectionConfigExtraKey: nil}))
			require.NotEqual(t, old, IntelligenceAccountActivationRevision(repo.accounts[1]))
			mode, _ := IntelligenceAccountMode(repo.accounts[1])
			require.Equal(t, "inherit", mode)
			old = IntelligenceAccountActivationRevision(repo.accounts[1])
			require.NoError(t, apply(map[string]any{IntelligenceDetectionConfigExtraKey: nil}))
			require.Equal(t, old, IntelligenceAccountActivationRevision(repo.accounts[1]))
			for _, raw := range []any{true, map[string]any{}, map[string]any{"mode": "enable"}, map[string]any{"mode": "enabled", "activation_revision": "forged"}} {
				require.Error(t, apply(map[string]any{IntelligenceDetectionConfigExtraKey: raw}))
				require.Equal(t, old, IntelligenceAccountActivationRevision(repo.accounts[1]))
			}
		})
	}
}

func TestAdminIntelligenceRulesBulkPreservesAndReplacesPerAccount(t *testing.T) {
	one := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: intelligencePolicyTestExtra("enabled", "first")}
	two := &Account{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: intelligencePolicyTestExtra("enabled", "second")}
	for i, account := range []*Account{one, two} {
		account.Extra[IntelligenceDetectionConfigExtraKey].(map[string]any)["rules"] = []any{map[string]any{"model": fmt.Sprintf("model-%d", i), "mode": "enable"}}
	}
	svc, repo := newIntelligencePolicyAdmin(one)
	repo.accounts[2] = two
	patch := map[string]any{IntelligenceDetectionConfigExtraKey: map[string]any{"mode": "enabled"}}
	_, err := svc.BulkUpdateAccounts(t.Context(), &BulkUpdateAccountsInput{AccountIDs: []int64{1, 2}, Extra: patch})
	require.NoError(t, err)
	for i, id := range []int64{1, 2} {
		rules, override, err := intelligenceAccountRules(repo.accounts[id])
		require.NoError(t, err)
		require.True(t, override)
		require.Equal(t, fmt.Sprintf("model-%d", i), rules[0].Model)
	}
	patch[IntelligenceDetectionConfigExtraKey] = map[string]any{"rules": []any{map[string]any{"model": "shared-model", "mode": "disabled"}}}
	_, err = svc.BulkUpdateAccounts(t.Context(), &BulkUpdateAccountsInput{AccountIDs: []int64{1, 2}, Extra: patch})
	require.NoError(t, err)
	a, b := IntelligenceAccountActivationRevision(repo.accounts[1]), IntelligenceAccountActivationRevision(repo.accounts[2])
	require.NotEqual(t, a, b)
	_, err = svc.BulkUpdateAccounts(t.Context(), &BulkUpdateAccountsInput{AccountIDs: []int64{1, 2}, Extra: patch})
	require.NoError(t, err)
	require.Equal(t, a, IntelligenceAccountActivationRevision(repo.accounts[1]))
	require.Equal(t, b, IntelligenceAccountActivationRevision(repo.accounts[2]))
	patch[IntelligenceDetectionConfigExtraKey] = map[string]any{"rules": nil}
	_, err = svc.BulkUpdateAccounts(t.Context(), &BulkUpdateAccountsInput{AccountIDs: []int64{1, 2}, Extra: patch})
	require.NoError(t, err)
	for _, id := range []int64{1, 2} {
		_, override, err := intelligenceAccountRules(repo.accounts[id])
		require.NoError(t, err)
		require.False(t, override)
	}
}

func TestAdminIntelligencePolicyBulkAccountSpecificRevisions(t *testing.T) {
	svc, repo := newIntelligencePolicyAdmin(&Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: intelligencePolicyTestExtra("enabled", "first")})
	repo.accounts[2] = &Account{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeWeb, Extra: intelligencePolicyTestExtra("disabled", "second")}
	repo.accounts[3] = &Account{ID: 3, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	patch := map[string]any{IntelligenceDetectionConfigExtraKey: map[string]any{"mode": "enabled"}}
	_, err := svc.BulkUpdateAccounts(t.Context(), &BulkUpdateAccountsInput{AccountIDs: []int64{1, 2, 3}, Extra: patch})
	require.NoError(t, err)
	require.Equal(t, "first", IntelligenceAccountActivationRevision(repo.accounts[1]))
	second := IntelligenceAccountActivationRevision(repo.accounts[2])
	third := IntelligenceAccountActivationRevision(repo.accounts[3])
	require.NotEmpty(t, second)
	require.NotEmpty(t, third)
	require.NotEqual(t, "second", second)
	require.NotEqual(t, second, third)
	require.NotContains(t, patch[IntelligenceDetectionConfigExtraKey], "activation_revision")
	_, err = svc.BulkUpdateAccounts(t.Context(), &BulkUpdateAccountsInput{AccountIDs: []int64{1, 2, 3}, Extra: patch})
	require.NoError(t, err)
	require.Equal(t, second, IntelligenceAccountActivationRevision(repo.accounts[2]))
	require.Equal(t, third, IntelligenceAccountActivationRevision(repo.accounts[3]))
}

func TestAdminIntelligencePolicyShadowExtraBoundary(t *testing.T) {
	for _, route := range []string{"excel", "spark", "unknown"} {
		for _, path := range []string{"update", "extra", "bulk"} {
			t.Run(route+"/"+path, func(t *testing.T) {
				parent := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: intelligencePolicyTestExtra("enabled", "parent")}
				child := &Account{ID: 2, ParentAccountID: &parent.ID, Platform: PlatformOpenAI, Type: AccountTypeOAuth, QuotaDimension: QuotaDimensionSpark, Extra: map[string]any{"local": "kept"}}
				if route == "excel" {
					child.UpstreamProtocol = UpstreamProtocolExcel
					child.QuotaDimension = QuotaDimensionGlobal
				} else if route == "unknown" {
					child.UpstreamProtocol = "unknown"
					child.QuotaDimension = QuotaDimensionGlobal
				}
				svc, repo := newIntelligencePolicyAdmin(child)
				repo.accounts[parent.ID] = parent
				apply := func(extra map[string]any) error {
					switch path {
					case "update":
						_, err := svc.UpdateAccount(t.Context(), 2, &UpdateAccountInput{Extra: extra})
						return err
					case "extra":
						return svc.UpdateAccountExtra(t.Context(), 2, extra)
					default:
						_, err := svc.BulkUpdateAccounts(t.Context(), &BulkUpdateAccountsInput{AccountIDs: []int64{2}, Extra: extra})
						return err
					}
				}
				err := apply(map[string]any{IntelligenceDetectionConfigExtraKey: map[string]any{"mode": "disabled"}})
				if route == "excel" {
					require.NoError(t, err)
					mode, _ := IntelligenceAccountMode(repo.accounts[2])
					require.Equal(t, "disabled", mode)
					require.NotEmpty(t, IntelligenceAccountActivationRevision(repo.accounts[2]))
					require.Equal(t, "kept", repo.accounts[2].Extra["local"])
				} else {
					require.Error(t, err)
				}
				require.Equal(t, "parent", IntelligenceAccountActivationRevision(repo.accounts[1]))
				err = apply(map[string]any{AccountExtraOpenAIImageSizeTiers: []any{ImageBillingSize4K}})
				if route == "excel" {
					require.NoError(t, err)
					require.Equal(t, []string{ImageBillingSize4K}, repo.accounts[2].OpenAIImageSizeTiers())
				} else {
					require.Error(t, err)
					require.NotContains(t, repo.accounts[2].Extra, AccountExtraOpenAIImageSizeTiers)
				}
				for _, inheritedKey := range []string{"shared-parent-field", openAILongContextBillingEnabledKey, OpenAIAllowCreditsExtraKey, AccountProxyPoolConfigExtraKey} {
					before, existed := repo.accounts[2].Extra[inheritedKey]
					err = apply(map[string]any{AccountExtraOpenAIImageSizeTiers: []any{ImageBillingSize1K}, IntelligenceDetectionConfigExtraKey: map[string]any{"mode": "enabled"}, inheritedKey: true})
					require.Error(t, err)
					after, exists := repo.accounts[2].Extra[inheritedKey]
					require.Equal(t, existed, exists)
					require.Equal(t, before, after)
				}
				require.Equal(t, "parent", IntelligenceAccountActivationRevision(repo.accounts[1]))
			})
		}
	}
}

func TestAdminExcelImageSizePolicyUpdates(t *testing.T) {
	for _, path := range []string{"update", "extra", "bulk"} {
		t.Run(path, func(t *testing.T) {
			parent := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: map[string]any{AccountExtraOpenAIImageSizeTiers: []string{ImageBillingSize1K}}}
			child := &Account{ID: 2, ParentAccountID: &parent.ID, Platform: PlatformOpenAI, Type: AccountTypeOAuth, UpstreamProtocol: UpstreamProtocolExcel, Extra: intelligencePolicyTestExtra("enabled", "child")}
			child.Extra[AccountExtraOpenAIImageSizeTiers] = []string{ImageBillingSize4K}
			child.Extra["local"] = "kept"
			svc, repo := newIntelligencePolicyAdmin(child)
			repo.accounts[parent.ID] = cloneAdminAccountProxyPoolAccount(parent)
			sibling := cloneAdminAccountProxyPoolAccount(child)
			sibling.ID = 3
			sibling.Extra[AccountExtraOpenAIImageSizeTiers] = []string{ImageBillingSize2K}
			repo.accounts[sibling.ID] = sibling
			apply := func(id int64, extra map[string]any) error {
				switch path {
				case "update":
					_, err := svc.UpdateAccount(t.Context(), id, &UpdateAccountInput{Extra: extra})
					return err
				case "extra":
					return svc.UpdateAccountExtra(t.Context(), id, extra)
				default:
					_, err := svc.BulkUpdateAccounts(t.Context(), &BulkUpdateAccountsInput{AccountIDs: []int64{id}, Extra: extra})
					return err
				}
			}
			patch := map[string]any{AccountExtraOpenAIImageSizeTiers: []any{ImageBillingSize1K}, IntelligenceDetectionConfigExtraKey: map[string]any{"mode": "disabled"}}
			require.NoError(t, apply(child.ID, patch))
			require.Equal(t, []string{ImageBillingSize1K}, repo.accounts[child.ID].OpenAIImageSizeTiers())
			mode, _ := IntelligenceAccountMode(repo.accounts[child.ID])
			require.Equal(t, "disabled", mode)
			require.Equal(t, "kept", repo.accounts[child.ID].Extra["local"])
			require.Equal(t, parent.Extra, repo.accounts[parent.ID].Extra)
			require.Equal(t, []string{ImageBillingSize2K}, repo.accounts[sibling.ID].OpenAIImageSizeTiers())
			for _, omitted := range []map[string]any{nil, {}, {IntelligenceDetectionConfigExtraKey: map[string]any{"mode": "disabled"}}} {
				require.NoError(t, apply(child.ID, omitted))
				require.Equal(t, []string{ImageBillingSize1K}, repo.accounts[child.ID].OpenAIImageSizeTiers())
			}
			require.NoError(t, apply(parent.ID, map[string]any{AccountExtraOpenAIImageSizeTiers: []any{ImageBillingSize2K}}))
			require.Equal(t, []string{ImageBillingSize1K}, repo.accounts[child.ID].OpenAIImageSizeTiers())
			require.NoError(t, apply(child.ID, map[string]any{AccountExtraOpenAIImageSizeTiers: []any{}}))
			require.Contains(t, repo.accounts[child.ID].Extra, AccountExtraOpenAIImageSizeTiers)
			require.Equal(t, []any{}, repo.accounts[child.ID].Extra[AccountExtraOpenAIImageSizeTiers])
			require.Nil(t, repo.accounts[child.ID].OpenAIImageSizeTiers())
			require.Equal(t, []string{ImageBillingSize2K}, repo.accounts[parent.ID].OpenAIImageSizeTiers())
			require.Equal(t, []string{ImageBillingSize2K}, repo.accounts[sibling.ID].OpenAIImageSizeTiers())
			require.Equal(t, "kept", repo.accounts[child.ID].Extra["local"])
		})
	}
}

func TestAdminExcelImageSizePolicyUpdateClearsProxyPoolConfig(t *testing.T) {
	parent := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: map[string]any{AccountExtraOpenAIImageSizeTiers: []string{ImageBillingSize4K}}}
	proxyID := int64(7)
	child := &Account{ID: 2, ParentAccountID: &parent.ID, Platform: PlatformOpenAI, Type: AccountTypeOAuth, UpstreamProtocol: UpstreamProtocolExcel, ProxyID: &proxyID, Proxy: &Proxy{ID: proxyID, Protocol: ProxyProtocolPool}, Extra: intelligencePolicyTestExtra("enabled", "child")}
	child.Extra[AccountExtraOpenAIImageSizeTiers] = []string{ImageBillingSize4K}
	child.Extra[AccountProxyPoolConfigExtraKey] = map[string]any{"count": 3, "concurrency": 2}
	child.Extra["local"] = "kept"
	svc, repo := newIntelligencePolicyAdmin(child)
	repo.accounts[parent.ID] = cloneAdminAccountProxyPoolAccount(parent)
	updated, err := svc.UpdateAccount(t.Context(), child.ID, &UpdateAccountInput{
		Extra:           map[string]any{AccountExtraOpenAIImageSizeTiers: []any{ImageBillingSize1K}},
		ProxyPoolConfig: &AccountProxyPoolConfig{Count: 0},
	})
	require.NoError(t, err)
	for _, account := range []*Account{updated, repo.accounts[child.ID]} {
		require.NotContains(t, account.Extra, AccountProxyPoolConfigExtraKey)
		_, configured := account.GetProxyPoolConfig()
		require.False(t, configured)
		require.Equal(t, []string{ImageBillingSize1K}, account.OpenAIImageSizeTiers())
		require.Equal(t, "child", IntelligenceAccountActivationRevision(account))
		require.Equal(t, "kept", account.Extra["local"])
		require.Equal(t, &proxyID, account.ProxyID)
	}
	require.Equal(t, parent.Extra, repo.accounts[parent.ID].Extra)
	require.Contains(t, child.Extra, AccountProxyPoolConfigExtraKey)
	require.Equal(t, []string{ImageBillingSize4K}, child.OpenAIImageSizeTiers())
}

func TestAdminExcelImageSizePolicyBulkMixedTargets(t *testing.T) {
	for _, route := range []string{"excel", "spark", "unknown"} {
		t.Run(route, func(t *testing.T) {
			parent := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: map[string]any{AccountExtraOpenAIImageSizeTiers: []string{ImageBillingSize1K}}}
			child := &Account{ID: 2, ParentAccountID: &parent.ID, Platform: PlatformOpenAI, Type: AccountTypeOAuth, UpstreamProtocol: UpstreamProtocolExcel, Extra: map[string]any{AccountExtraOpenAIImageSizeTiers: []string{ImageBillingSize4K}, "local": "kept"}}
			svc, repo := newIntelligencePolicyAdmin(child)
			repo.accounts[parent.ID] = cloneAdminAccountProxyPoolAccount(parent)
			other := cloneAdminAccountProxyPoolAccount(child)
			other.ID = 3
			if route == "spark" {
				other.UpstreamProtocol, other.QuotaDimension = UpstreamProtocolDefault, QuotaDimensionSpark
			} else if route == "unknown" {
				other.UpstreamProtocol = "unknown"
			}
			repo.accounts[other.ID] = other
			for _, tiers := range [][]any{{ImageBillingSize2K}, {}} {
				result, err := svc.BulkUpdateAccounts(t.Context(), &BulkUpdateAccountsInput{AccountIDs: []int64{parent.ID, child.ID, other.ID}, Extra: map[string]any{AccountExtraOpenAIImageSizeTiers: tiers}})
				if route == "excel" {
					require.NoError(t, err)
					require.Equal(t, 3, result.Success)
					for _, id := range []int64{parent.ID, child.ID, other.ID} {
						require.Equal(t, tiers, repo.accounts[id].Extra[AccountExtraOpenAIImageSizeTiers])
					}
					require.Equal(t, "kept", repo.accounts[child.ID].Extra["local"])
				} else {
					require.Error(t, err)
					require.Zero(t, repo.bulkUpdateCall)
					require.Equal(t, parent.Extra, repo.accounts[parent.ID].Extra)
					require.Equal(t, child.Extra, repo.accounts[child.ID].Extra)
				}
			}
		})
	}
}

func TestAdminIntelligencePolicyBulkValidationBeforeWrites(t *testing.T) {
	svc, repo := newIntelligencePolicyAdmin(&Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: intelligencePolicyTestExtra("enabled", "first")})
	repo.accounts[2] = &Account{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: intelligencePolicyTestExtra("disabled", "second")}
	// A revision echoed for the first target is not authority to assign it to another.
	_, err := svc.BulkUpdateAccounts(t.Context(), &BulkUpdateAccountsInput{AccountIDs: []int64{1, 2}, Extra: intelligencePolicyTestExtra("disabled", "first")})
	require.Error(t, err)
	require.Zero(t, repo.bulkUpdateCall)
	require.Equal(t, "first", IntelligenceAccountActivationRevision(repo.accounts[1]))
	require.Equal(t, "second", IntelligenceAccountActivationRevision(repo.accounts[2]))
}

func TestAdminIntelligencePolicySynthesizedExtraPreservesRevision(t *testing.T) {
	svc, repo := newIntelligencePolicyAdmin(&Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: intelligencePolicyTestExtra("enabled", "original")})
	_, err := svc.UpdateAccount(t.Context(), 1, &UpdateAccountInput{ProxyPoolConfig: &AccountProxyPoolConfig{Count: 0}})
	require.NoError(t, err)
	require.Equal(t, "original", IntelligenceAccountActivationRevision(repo.accounts[1]))
}

func TestAdminIntelligencePolicyDuplicateRevision(t *testing.T) {
	source := intelligencePolicyTestExtra("enabled", "source-revision")
	extra, err := duplicateAccountExtra(source)
	require.NoError(t, err)
	duplicate, err := buildAccountForCreate(&CreateAccountInput{Platform: PlatformOpenAI, Type: AccountTypeOAuth}, extra)
	require.NoError(t, err)
	require.NotEqual(t, "source-revision", IntelligenceAccountActivationRevision(duplicate))
	require.NotEmpty(t, IntelligenceAccountActivationRevision(duplicate))
	require.Equal(t, "source-revision", IntelligenceAccountActivationRevision(&Account{Extra: source}))
}
