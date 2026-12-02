//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

type crsExcelShadowRepo struct {
	*excelLifecycleRepo
}

func (r *crsExcelShadowRepo) GetByCRSAccountID(ctx context.Context, id string) (*Account, error) {
	for _, account := range r.accounts {
		if account.Extra["crs_account_id"] == id {
			return r.GetByID(ctx, account.ID)
		}
	}
	return nil, nil
}

func TestCRSSyncParentDoesNotPersistExcelConfiguration(t *testing.T) {
	pid, oldProxy := int64(10), int64(7)
	parent := &Account{ID: pid, Name: "parent", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Concurrency: 23, Priority: 37, Extra: map[string]any{"crs_account_id": "crs-openai-1"}}
	excel := &Account{ID: 11, ParentAccountID: &pid, Platform: PlatformOpenAI, Type: AccountTypeOAuth, UpstreamProtocol: UpstreamProtocolExcel, Concurrency: 1, Priority: 50, ProxyID: &oldProxy, Extra: map[string]any{"sentinel": true}}
	spark := &Account{ID: 12, ParentAccountID: &pid, Platform: PlatformOpenAI, Type: AccountTypeOAuth, QuotaDimension: QuotaDimensionSpark, Concurrency: 3, Priority: 15, ProxyID: &oldProxy}
	repo := &crsExcelShadowRepo{&excelLifecycleRepo{accounts: map[int64]*Account{10: parent, 11: excel, 12: spark}}}
	result := runCRSOpenAILongContextSync(t, repo, crsOpenAILongContextSource{collection: "openaiOAuthAccounts", credentials: map[string]any{"access_token": "oauth-token"}, extra: map[string]any{openAILongContextBillingEnabledKey: true}})
	require.Equal(t, 1, result.Updated)
	require.Zero(t, result.Failed)
	require.Contains(t, repo.updatedIDs, pid)
	require.Contains(t, repo.updatedIDs, spark.ID)
	require.NotContains(t, repo.updatedIDs, excel.ID)
	require.Equal(t, excel, repo.accounts[excel.ID])
	require.Equal(t, repo.accounts[pid].ProxyID, repo.accounts[spark.ID].ProxyID)
	require.Equal(t, 3, repo.accounts[spark.ID].Concurrency)
	require.Equal(t, 15, repo.accounts[spark.ID].Priority)
}
