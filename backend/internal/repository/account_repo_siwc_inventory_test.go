package repository

import (
	"context"
	"testing"
	"time"

	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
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
