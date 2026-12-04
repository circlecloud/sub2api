package repository

import (
	"context"
	"testing"
	"time"

	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestSIWCInventorySourceReaderHonorsGroupMembershipAndDeletion(t *testing.T) {
	ctx := context.Background()
	client := newSIWCSQLiteTestClient(t)
	repo := newAccountRepositoryWithSQL(client, nil, nil)
	groupA, err := client.Group.Create().SetName("SIWC group").Save(ctx)
	require.NoError(t, err)
	groupB, err := client.Group.Create().SetName("ordinary group").Save(ctx)
	require.NoError(t, err)
	parent, err := client.Account.Create().SetName("OAuth parent").SetPlatform(service.PlatformOpenAI).SetType(service.AccountTypeOAuth).Save(ctx)
	require.NoError(t, err)
	account, err := client.Account.Create().SetName("paused SIWC source").SetPlatform(service.PlatformOpenAI).SetType(service.AccountTypeOAuth).
		SetStatus(service.StatusDisabled).SetSchedulable(false).SetParentAccountID(parent.ID).SetUpstreamProtocol(dbaccount.UpstreamProtocolSiwc).
		SetCredentials(map[string]any{"oauth_flow": " \u2002SiWC\t"}).SetExtra(map[string]any{}).Save(ctx)
	require.NoError(t, err)
	_, err = client.AccountGroup.Create().SetAccountID(account.ID).SetGroupID(groupA.ID).Save(ctx)
	require.NoError(t, err)
	for _, tc := range []struct {
		groupID *int64
		want    bool
	}{{nil, true}, {&groupA.ID, true}, {&groupB.ID, false}} {
		found, err := repo.HasOpenAISiwcModelInventorySource(ctx, tc.groupID)
		require.NoError(t, err)
		require.Equal(t, tc.want, found)
	}
	shadows, err := repo.ListSIWCShadowsByParents(ctx, []int64{parent.ID, parent.ID, 0})
	require.NoError(t, err)
	require.Len(t, shadows, 1)
	require.Equal(t, account.ID, shadows[0].ID)
	require.True(t, shadows[0].IsSIWCShadow())

	require.NoError(t, client.Account.UpdateOneID(account.ID).SetDeletedAt(time.Now()).Exec(ctx))
	shadows, err = repo.ListSIWCShadowsByParents(ctx, []int64{parent.ID})
	require.NoError(t, err)
	require.Empty(t, shadows)
	found, err := repo.HasOpenAISiwcModelInventorySource(ctx, &groupA.ID)
	require.NoError(t, err)
	require.False(t, found)
}

func TestSIWCModelsListProjectionRetainsProxyBoundCredentialEpoch(t *testing.T) {
	ctx := context.Background()
	client := newSIWCSQLiteTestClient(t)
	repo := newAccountRepositoryWithSQL(client, nil, nil)
	proxy, err := client.Proxy.Create().SetName("synthetic proxy").SetProtocol("http").SetHost("synthetic.invalid").SetPort(8080).Save(ctx)
	require.NoError(t, err)
	credentials := map[string]any{"oauth_flow": "siwc", "client_id": "synthetic-issued", "ext_agent_host_id": "synthetic-host", "verified_issuer": openai.SIWCIssuer, "verified_subject": "synthetic-subject", "siwc_authorization_status": "authorized", "scope": openai.SIWCScopes, "refresh_token": "synthetic-refresh"}
	account, err := client.Account.Create().SetName("proxy SIWC").SetPlatform(service.PlatformOpenAI).SetType(service.AccountTypeOAuth).SetStatus(service.StatusActive).SetSchedulable(true).SetProxyID(proxy.ID).SetCredentials(credentials).SetExtra(map[string]any{}).Save(ctx)
	require.NoError(t, err)
	original := accountEntityToService(account)
	projected, err := repo.GetModelProjectionByIDs(ctx, []int64{account.ID})
	require.NoError(t, err)
	require.Len(t, projected, 1)
	require.Equal(t, &proxy.ID, projected[0].ProxyID)
	require.Equal(t, service.OpenAISiwcCredentialEpoch(original), service.OpenAISiwcCredentialEpoch(projected[0]))
}

func TestSIWCSettingsModelListSearchMatchesManualSyncWithAccountRepository(t *testing.T) {
	ctx := t.Context()
	client := newSIWCSQLiteTestClient(t)
	repo := newAccountRepositoryWithSQL(client, nil, nil)
	admin := service.NewAdminService(
		nil, nil, nil, repo, nil,
		nil, nil, nil, nil, nil,
		nil, nil, nil, nil, nil,
		client, nil, nil, nil, nil,
		nil, nil, nil, nil, nil, nil, nil,
	)
	settingsRepo := NewSettingRepository(client)
	settings := service.NewSettingService(settingsRepo, nil)
	var fetched []int64
	models := []string{"synthetic-model"}
	fetcher := siwcSettingsModelFetcherFunc(func(_ context.Context, account *service.Account) ([]string, error) {
		fetched = append(fetched, account.ID)
		return models, nil
	})
	modelLists := service.NewOpenAISIWCModelListService(admin, settings, fetcher)
	cases := []struct {
		name, plan, status, authorization, syncError string
		schedulable, coolingDown                     bool
		accountID                                    int64
	}{
		{name: "scheduling enabled", plan: "free", status: service.StatusActive, authorization: "authorized", schedulable: true},
		{name: "scheduling disabled", plan: "free", status: service.StatusActive, authorization: "authorized"},
		{name: "temporary cooldown", plan: "free", status: service.StatusActive, authorization: "authorized", schedulable: true, coolingDown: true},
		{name: "inactive", plan: "free", status: service.StatusDisabled, authorization: "authorized", schedulable: true, syncError: "SIWC_MODEL_ACCOUNT_NOT_FOUND"},
		{name: "revoked", plan: "free", status: service.StatusActive, authorization: "revoked", schedulable: true, syncError: "OPENAI_SIWC_REVOKED"},
		{name: "different parent plan", plan: "plus", status: service.StatusActive, authorization: "authorized", schedulable: true, syncError: "SIWC_MODEL_ACCOUNT_TIER"},
	}
	var eligible []int64
	for i := range cases {
		tc := &cases[i]
		parentCredentials := map[string]any{"plan_type": tc.plan, "access_token": "synthetic-parent-access"}
		service.RecordOpenAIAuthorizedIdentity(parentCredentials, "synthetic@example.invalid")
		parent, err := client.Account.Create().SetName(tc.name + " parent").SetPlatform(service.PlatformOpenAI).
			SetType(service.AccountTypeOAuth).SetCredentials(parentCredentials).Save(ctx)
		require.NoError(t, err)
		binding, err := service.SIWCShadowParentIdentity(accountEntityToService(parent))
		require.NoError(t, err)
		child := client.Account.Create().SetName(tc.name).SetPlatform(service.PlatformOpenAI).SetType(service.AccountTypeOAuth).
			SetParentAccountID(parent.ID).SetUpstreamProtocol(dbaccount.UpstreamProtocolSiwc).
			SetStatus(tc.status).SetSchedulable(tc.schedulable).SetCredentials(map[string]any{
			service.SIWCShadowParentIdentityCredentialKey: binding,
			"oauth_flow": "siwc", "client_id": binding, "ext_agent_host_id": "synthetic-host",
			"verified_issuer": openai.SIWCIssuer, "verified_subject": "synthetic-subject",
			"scope": openai.SIWCScopes, "refresh_token": "synthetic-refresh", "siwc_authorization_status": tc.authorization,
			"plan_type": "free",
		})
		if tc.coolingDown {
			child.SetTempUnschedulableUntil(time.Now().UTC().Add(24 * time.Hour))
		}
		account, err := child.Save(ctx)
		require.NoError(t, err)
		tc.accountID = account.ID
		if tc.syncError == "" {
			eligible = append(eligible, account.ID)
		}
	}

	candidates, err := modelLists.SearchCandidates(ctx, "free", "")
	require.NoError(t, err)
	var listed []int64
	for _, candidate := range candidates {
		listed = append(listed, candidate.ID)
	}
	require.Equal(t, eligible, listed)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ids, err := modelLists.Sync(t.Context(), "free", tc.accountID)
			if tc.syncError != "" {
				require.Error(t, err)
				require.Equal(t, tc.syncError, infraerrors.Reason(err))
				require.Empty(t, ids)
				return
			}
			require.NoError(t, err)
			require.Equal(t, models, ids)
		})
	}
	require.Equal(t, eligible, fetched)

	// A previously listed account can lose authorization before the click.
	selected, err := repo.GetByID(ctx, candidates[1].ID)
	require.NoError(t, err)
	selected.Credentials["siwc_authorization_status"] = "revoked"
	require.NoError(t, client.Account.UpdateOneID(selected.ID).SetCredentials(selected.Credentials).Exec(ctx))
	_, err = modelLists.Sync(ctx, "free", selected.ID)
	require.Equal(t, "OPENAI_SIWC_REVOKED", infraerrors.Reason(err))
	require.Equal(t, eligible, fetched)
	stored, err := settingsRepo.GetValue(ctx, service.SettingKeyOpenAISIWCFreeModelIDs)
	require.NoError(t, err)
	require.JSONEq(t, `["synthetic-model"]`, stored)
}

type siwcSettingsModelFetcherFunc func(context.Context, *service.Account) ([]string, error)

func (f siwcSettingsModelFetcherFunc) FetchSIWCSettingsModelIDs(ctx context.Context, account *service.Account) ([]string, error) {
	return f(ctx, account)
}
