//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type openAIAllowCreditsRepoStub struct {
	*longContextBillingRepoStub
}

func (r *openAIAllowCreditsRepoStub) UpdateExtra(_ context.Context, _ int64, updates map[string]any) error {
	r.updateExtraCalls++
	if r.account.Extra == nil {
		r.account.Extra = make(map[string]any)
	}
	for key, value := range updates {
		r.account.Extra[key] = value
	}
	return nil
}

func TestOpenAIAllowCreditsValidation(t *testing.T) {
	parent := int64(4)
	for _, account := range []*Account{
		{Platform: PlatformOpenAI, Type: AccountTypeOAuth},
		{Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
		{Platform: PlatformOpenAI, Type: AccountTypeWeb},
		{Platform: PlatformAnthropic, Type: AccountTypeOAuth},
		{Platform: PlatformOpenAI, Type: AccountTypeOAuth, ParentAccountID: &parent},
		{Platform: PlatformOpenAI, Type: AccountTypeOAuth, UpstreamProtocol: UpstreamProtocolExcel},
		{Platform: PlatformOpenAI, Type: AccountTypeOAuth, QuotaDimension: QuotaDimensionSpark},
	} {
		require.NoError(t, ValidateOpenAIAllowCreditsExtra(account, nil))
		for _, value := range []any{true, false, nil, "true", 1, map[string]any{}} {
			_, valid := value.(bool)
			err := ValidateOpenAIAllowCreditsExtra(account, map[string]any{OpenAIAllowCreditsExtraKey: value})
			require.Equal(t, valid && SupportsOpenAICodexCredits(account), err == nil)
		}
	}
}

func TestOpenAIAllowCreditsUnsupportedWrites(t *testing.T) {
	ctx := context.Background()
	extra := map[string]any{OpenAIAllowCreditsExtraKey: true}
	repo := &longContextBillingRepoStub{account: &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}}
	svc := &adminServiceImpl{accountRepo: repo}
	_, err := buildAccountForCreate(&CreateAccountInput{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}, extra)
	require.Error(t, err)
	require.Error(t, svc.UpdateAccountExtra(ctx, 1, extra))
	_, err = svc.UpdateAccount(ctx, 1, &UpdateAccountInput{Extra: extra})
	require.Error(t, err)
	_, err = svc.BulkUpdateAccounts(ctx, &BulkUpdateAccountsInput{AccountIDs: []int64{1}, Extra: extra})
	require.Error(t, err)
	require.Zero(t, repo.updateExtraCalls)
	require.Zero(t, repo.bulkUpdateCalls)
}

func TestOpenAIAllowCreditsWritePaths(t *testing.T) {
	ctx := context.Background()
	for _, value := range []any{true, false, nil, "true", 1} {
		extra := map[string]any{OpenAIAllowCreditsExtraKey: value}
		_, valid := value.(bool)
		_, err := buildAccountForCreate(&CreateAccountInput{Platform: PlatformOpenAI, Type: AccountTypeOAuth}, extra)
		require.Equal(t, valid, err == nil)
		account := codexCreditsTestAccount(time.Now())
		until := time.Now().Add(time.Hour)
		account.RateLimitResetAt = &until
		account.Extra["unrelated"] = "preserved"
		proof := account.Extra[openaiQuotaCreditsKey]
		repo := &openAIAllowCreditsRepoStub{longContextBillingRepoStub: &longContextBillingRepoStub{account: account}}
		svc := &adminServiceImpl{accountRepo: repo}
		err = svc.UpdateAccountExtra(ctx, account.ID, extra)
		require.Equal(t, valid, err == nil)
		if valid {
			require.Equal(t, value, repo.account.Extra[OpenAIAllowCreditsExtraKey])
			require.Equal(t, "preserved", repo.account.Extra["unrelated"])
			require.Equal(t, proof, repo.account.Extra[openaiQuotaCreditsKey])
			require.Equal(t, &until, repo.account.RateLimitResetAt)
		}
		_, err = svc.UpdateAccount(ctx, account.ID, &UpdateAccountInput{Extra: extra})
		require.Equal(t, valid, err == nil)
	}
}
