package repository

import (
	"context"
	"fmt"
	"testing"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestAccountRepositoryPreviewBatchDeleteTargetsRejectsUnavailableRepository(t *testing.T) {
	for _, testCase := range []struct {
		name string
		repo *accountRepository
	}{
		{name: "nil receiver"},
		{name: "nil client", repo: &accountRepository{}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			preview, err := testCase.repo.PreviewBatchDeleteTargets(context.Background(), service.AccountBatchDeleteTarget{})

			require.Nil(t, preview)
			require.EqualError(t, err, "account repository is unavailable")
		})
	}
}

func TestAccountRepositoryPreviewBatchDeleteTargetsUnifiesExplicitAndFilteredScopes(t *testing.T) {
	ctx := context.Background()
	client := newSecuritySecretTestClient(t)
	repo := newAccountRepositoryWithSQL(client, nil, nil)

	parent, err := client.Account.Create().
		SetName("delete-parent").
		SetPlatform(service.PlatformOpenAI).
		SetType(service.AccountTypeOAuth).
		SetStatus(service.StatusActive).
		SetCredentials(map[string]any{}).
		SetExtra(map[string]any{}).
		Save(ctx)
	require.NoError(t, err)
	parentID := parent.ID
	shadow, err := client.Account.Create().
		SetName("delete-shadow").
		SetPlatform(service.PlatformOpenAI).
		SetType(service.AccountTypeOAuth).
		SetStatus(service.StatusActive).
		SetCredentials(map[string]any{}).
		SetExtra(map[string]any{}).
		SetParentAccountID(parentID).
		SetQuotaDimension("spark").
		Save(ctx)
	require.NoError(t, err)

	explicit, err := repo.PreviewBatchDeleteTargets(ctx, service.AccountBatchDeleteTarget{AccountIDs: []int64{parent.ID, parent.ID, 999999}})
	require.NoError(t, err)
	require.Equal(t, int64(2), explicit.Count)
	require.Equal(t, int64(1), explicit.DirectCount)
	require.Equal(t, int64(1), explicit.ShadowCount)
	require.Equal(t, int64(1), explicit.MissingCount)
	require.Equal(t, []int64{parent.ID, shadow.ID}, explicit.TargetIDs)
	require.Equal(t, []int64{parent.ID}, explicit.DirectIDs)
	require.Equal(t, []int64{999999}, explicit.MissingIDs)
	require.Equal(t, service.AccountBatchDeleteTargetHash([]int64{parent.ID, shadow.ID}), explicit.TargetHash)

	filtered, err := repo.PreviewBatchDeleteTargets(ctx, service.AccountBatchDeleteTarget{Filters: &service.AccountBulkFilter{Search: "delete-parent"}})
	require.NoError(t, err)
	require.Equal(t, explicit.TargetIDs, filtered.TargetIDs)
	require.Equal(t, explicit.TargetHash, filtered.TargetHash)
	require.Zero(t, filtered.MissingCount)
}

func TestAccountRepositoryPreviewBatchDeleteTargetsChunksExplicitAndShadowIDs(t *testing.T) {
	ctx := context.Background()
	client := newSecuritySecretTestClient(t)
	repo := newAccountRepositoryWithSQL(client, nil, nil)

	parents := createBatchDeleteTestAccounts(t, client, accountRepoIDBatchChunkSize+1, "chunk-parent")
	firstShadow, err := client.Account.Create().
		SetName("chunk-shadow-first").
		SetPlatform(service.PlatformAnthropic).
		SetType(service.AccountTypeAPIKey).
		SetStatus(service.StatusActive).
		SetCredentials(map[string]any{}).
		SetExtra(map[string]any{}).
		SetParentAccountID(parents[0].ID).
		SetQuotaDimension("spark").
		Save(ctx)
	require.NoError(t, err)
	lastShadow, err := client.Account.Create().
		SetName("chunk-shadow-last").
		SetPlatform(service.PlatformAnthropic).
		SetType(service.AccountTypeAPIKey).
		SetStatus(service.StatusActive).
		SetCredentials(map[string]any{}).
		SetExtra(map[string]any{}).
		SetParentAccountID(parents[len(parents)-1].ID).
		SetQuotaDimension("spark").
		Save(ctx)
	require.NoError(t, err)

	requestedIDs := make([]int64, 0, len(parents)+3)
	for i := len(parents) - 1; i >= 0; i-- {
		requestedIDs = append(requestedIDs, parents[i].ID)
	}
	missingID := lastShadow.ID + 1000
	requestedIDs = append(requestedIDs, firstShadow.ID, firstShadow.ID, missingID)

	preview, err := repo.PreviewBatchDeleteTargets(ctx, service.AccountBatchDeleteTarget{AccountIDs: requestedIDs})
	require.NoError(t, err)

	expectedDirectIDs := make([]int64, 0, len(parents)+1)
	for _, parent := range parents {
		expectedDirectIDs = append(expectedDirectIDs, parent.ID)
	}
	expectedDirectIDs = append(expectedDirectIDs, firstShadow.ID)
	expectedDirectIDs = service.NormalizePositiveInt64IDs(expectedDirectIDs)
	expectedTargetIDs := service.NormalizePositiveInt64IDs(append(append([]int64{}, expectedDirectIDs...), lastShadow.ID))

	require.Equal(t, int64(len(expectedTargetIDs)), preview.Count)
	require.Equal(t, int64(len(expectedDirectIDs)), preview.DirectCount)
	require.Equal(t, int64(1), preview.ShadowCount)
	require.Equal(t, int64(1), preview.MissingCount)
	require.Equal(t, expectedDirectIDs, preview.DirectIDs)
	require.Equal(t, expectedTargetIDs, preview.TargetIDs)
	require.Equal(t, []int64{missingID}, preview.MissingIDs)
	require.Equal(t, service.AccountBatchDeleteTargetHash(expectedTargetIDs), preview.TargetHash)

	repeated, err := repo.PreviewBatchDeleteTargets(ctx, service.AccountBatchDeleteTarget{AccountIDs: append([]int64{missingID}, expectedDirectIDs...)})
	require.NoError(t, err)
	require.Equal(t, preview.TargetIDs, repeated.TargetIDs)
	require.Equal(t, preview.DirectIDs, repeated.DirectIDs)
	require.Equal(t, preview.MissingIDs, repeated.MissingIDs)
	require.Equal(t, preview.TargetHash, repeated.TargetHash)
}

func createBatchDeleteTestAccounts(t *testing.T, client *dbent.Client, count int, prefix string) []*dbent.Account {
	t.Helper()
	ctx := context.Background()
	const createChunkSize = 250
	accounts := make([]*dbent.Account, 0, count)
	for start := 0; start < count; start += createChunkSize {
		end := start + createChunkSize
		if end > count {
			end = count
		}
		builders := make([]*dbent.AccountCreate, 0, end-start)
		for index := start; index < end; index++ {
			builders = append(builders, client.Account.Create().
				SetName(fmt.Sprintf("%s-%06d", prefix, index)).
				SetPlatform(service.PlatformAnthropic).
				SetType(service.AccountTypeAPIKey).
				SetStatus(service.StatusActive).
				SetCredentials(map[string]any{}).
				SetExtra(map[string]any{}))
		}
		created, err := client.Account.CreateBulk(builders...).Save(ctx)
		require.NoError(t, err)
		accounts = append(accounts, created...)
	}
	return accounts
}

func TestAccountBatchDeleteTargetHashIsSortedAndDeduplicated(t *testing.T) {
	first := service.AccountBatchDeleteTargetHash([]int64{9, 3, 9, -1, 7})
	second := service.AccountBatchDeleteTargetHash([]int64{7, 3, 9})
	require.Equal(t, first, second)
	require.Len(t, first, 64)
}
