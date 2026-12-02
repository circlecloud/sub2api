//go:build unit

package service

import (
	"context"
	"maps"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAccountImagesEditsTextAsImage(t *testing.T) {
	require.False(t, (*Account)(nil).IsOpenAIImagesEditsTextAsImageEnabled())
	for _, platform := range []string{PlatformOpenAI, PlatformAnthropic} {
		for _, typ := range []string{AccountTypeAPIKey, AccountTypeOAuth} {
			for _, value := range []any{nil, false, true, "true", 1, map[string]any{}} {
				extra := map[string]any{openAIImagesEditsTextAsImageKey: value}
				account := &Account{Platform: platform, Type: typ, Extra: extra}
				enabled, valid := value.(bool)
				target := platform == PlatformOpenAI && typ == AccountTypeAPIKey
				require.Equal(t, target && valid && enabled, account.IsOpenAIImagesEditsTextAsImageEnabled())
				err := ValidateOpenAIImagesEditsTextAsImageExtra(platform, typ, extra)
				require.Equal(t, !valid || (enabled && !target), err != nil)
			}
		}
	}
	require.NoError(t, ValidateOpenAIImagesEditsTextAsImageExtra(PlatformOpenAI, AccountTypeAPIKey, nil))
}

func TestImagesEditsTextAsImageWritePaths(t *testing.T) {
	ctx := context.Background()
	for _, value := range []any{true, false, "true"} {
		extra := map[string]any{openAIImagesEditsTextAsImageKey: value, "unrelated": "preserved"}
		_, err := buildAccountForCreate(&CreateAccountInput{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}, extra)
		require.Equal(t, value == "true", err != nil)
		repo := &longContextBillingRepoStub{account: &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Extra: map[string]any{"unrelated": "preserved"}}}
		svc := &adminServiceImpl{accountRepo: repo}
		err = svc.UpdateAccountExtra(ctx, 1, extra)
		require.Equal(t, value == "true", err != nil)
		_, err = svc.UpdateAccount(ctx, 1, &UpdateAccountInput{Extra: extra})
		require.Equal(t, value == "true", err != nil)
		if err == nil {
			require.Equal(t, value, repo.account.Extra[openAIImagesEditsTextAsImageKey])
			require.Equal(t, "preserved", repo.account.Extra["unrelated"])
		}
	}
}

func TestImagesEditsTextAsImageBulkRejectsBeforeWriting(t *testing.T) {
	for _, value := range []any{true, "true", nil} {
		repo := &longContextBillingRepoStub{accounts: []*Account{
			{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
			{ID: 2, Platform: PlatformAnthropic, Type: AccountTypeAPIKey},
		}}
		svc := &adminServiceImpl{accountRepo: repo}
		_, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{AccountIDs: []int64{1, 2}, Extra: map[string]any{openAIImagesEditsTextAsImageKey: value}})
		require.Error(t, err)
		require.Zero(t, repo.bulkUpdateCalls)
	}
}

func TestImagesEditsTextAsImageReplacementAndTypeChange(t *testing.T) {
	repo := &longContextBillingRepoStub{account: &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Extra: map[string]any{openAIImagesEditsTextAsImageKey: true}}}
	svc := &adminServiceImpl{accountRepo: repo}
	ctx := context.Background()
	_, err := svc.UpdateAccount(ctx, 1, &UpdateAccountInput{Name: "renamed"})
	require.NoError(t, err)
	require.True(t, repo.account.IsOpenAIImagesEditsTextAsImageEnabled())
	_, err = svc.UpdateAccount(ctx, 1, &UpdateAccountInput{Type: AccountTypeOAuth})
	require.NoError(t, err)
	require.Equal(t, false, repo.account.Extra[openAIImagesEditsTextAsImageKey])
	_, err = svc.UpdateAccount(ctx, 1, &UpdateAccountInput{Extra: map[string]any{}})
	require.NoError(t, err)
	require.NotContains(t, repo.account.Extra, openAIImagesEditsTextAsImageKey)
}

func TestImagesEditsTextAsImageCreateAndBulk(t *testing.T) {
	for _, value := range []bool{true, false} {
		repo := &longContextBillingRepoStub{}
		svc := &adminServiceImpl{accountRepo: repo}
		created, err := svc.CreateAccount(context.Background(), &CreateAccountInput{
			Name: "images", Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
			Credentials: map[string]any{"api_key": "test"}, SkipDefaultGroupBind: true,
			Extra: map[string]any{openAIImagesEditsTextAsImageKey: value},
		})
		require.NoError(t, err)
		require.Equal(t, value, created.Extra[openAIImagesEditsTextAsImageKey])
		result, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{AccountIDs: []int64{created.ID}, Extra: map[string]any{openAIImagesEditsTextAsImageKey: value}})
		require.NoError(t, err)
		require.Equal(t, 1, result.Success)
		require.Equal(t, 1, repo.bulkUpdateCalls)
	}
}

func TestImagesEditsTextAsImageCreateRejectsInvalidImportedConfig(t *testing.T) {
	// Data import forwards Extra to CreateAccount; exercise the real service
	// validation with the existing repository stub instead of mocking validation.
	for _, tc := range []struct {
		name     string
		platform string
		typ      string
		value    any
	}{
		{"string", PlatformOpenAI, AccountTypeAPIKey, "true"},
		{"number", PlatformOpenAI, AccountTypeAPIKey, float64(1)},
		{"null", PlatformOpenAI, AccountTypeAPIKey, nil},
		{"object", PlatformOpenAI, AccountTypeAPIKey, map[string]any{}},
		{"oauth", PlatformOpenAI, AccountTypeOAuth, true},
		{"other platform", PlatformAnthropic, AccountTypeAPIKey, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &longContextBillingRepoStub{}
			svc := &adminServiceImpl{accountRepo: repo}
			created, err := svc.CreateAccount(context.Background(), &CreateAccountInput{
				Name: "imported", Platform: tc.platform, Type: tc.typ,
				Credentials:          map[string]any{"api_key": "test", "access_token": "test"},
				SkipDefaultGroupBind: true,
				Extra:                map[string]any{openAIImagesEditsTextAsImageKey: tc.value},
			})
			require.ErrorContains(t, err, openAIImagesEditsTextAsImageKey)
			require.Nil(t, created)
			require.Nil(t, repo.createdAccount)
		})
	}
}

type imagesEditsTextConfigRepoStub struct {
	*longContextBillingRepoStub
	lastBulkUpdate AccountBulkUpdate
	bulkIDs        [][]int64
	extraUpdates   map[string]any
}

func (r *imagesEditsTextConfigRepoStub) BulkUpdate(_ context.Context, ids []int64, updates AccountBulkUpdate) (int64, error) {
	r.bulkUpdateCalls++
	r.lastBulkUpdate = updates
	r.bulkIDs = append(r.bulkIDs, ids)
	return int64(len(ids)), nil
}

func (r *imagesEditsTextConfigRepoStub) UpdateExtra(_ context.Context, _ int64, updates map[string]any) error {
	r.updateExtraCalls++
	r.extraUpdates = updates
	return nil
}

func TestImagesEditsTextAsImageCapabilityMatrix(t *testing.T) {
	for _, tc := range []struct {
		name         string
		capabilities any
		extra        map[string]any
		eligible     bool
	}{
		{"edits", []any{"images_edits"}, nil, true},
		{"seedream", []any{"seedream"}, nil, true},
		{"seedream with forced chat", []any{"seedream"}, map[string]any{"openai_responses_mode": "force_chat_completions"}, true},
		{"native", []any{"chat_completions"}, nil, true},
		{"both", []any{"chat_completions", "images_edits"}, nil, true},
		{"none", map[string]any{"chat_completions": false, "images_edits": false}, nil, false},
		{"empty uses defaults", []any{}, nil, true},
		{"null uses defaults", nil, nil, true},
		{"generation only", []any{"images_generations"}, nil, false},
		{"forced chat", []any{"chat_completions"}, map[string]any{"openai_responses_mode": "force_chat_completions"}, false},
		{"unsupported responses", []any{"chat_completions"}, map[string]any{"openai_responses_supported": false}, false},
		{"forced native", []any{"chat_completions"}, map[string]any{"openai_responses_mode": "force_responses", "openai_responses_supported": false}, true},
		{"edits with forced chat", []any{"images_edits", "chat_completions"}, map[string]any{"openai_responses_mode": "force_chat_completions"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			extra := map[string]any{openAIImagesEditsTextAsImageKey: true}
			maps.Copy(extra, tc.extra)
			account := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
				Credentials: map[string]any{"openai_capabilities": tc.capabilities}, Extra: extra}
			require.Equal(t, tc.eligible, account.IsOpenAIImagesEditsTextAsImageEnabled())
			require.Equal(t, !tc.eligible, ValidateOpenAIImagesEditsTextAsImageAccount(account) != nil)
			_, err := buildAccountForCreate(&CreateAccountInput{Platform: account.Platform, Type: account.Type, Credentials: account.Credentials}, maps.Clone(extra))
			require.Equal(t, !tc.eligible, err != nil)
		})
	}
}

func TestImagesEditsTextAsImageFinalUpdateState(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		for _, mode := range []string{"credentials", "extra", "extra patch", "bulk credentials", "bulk extra"} {
			t.Run(mode+"/explicit="+map[bool]string{true: "true", false: "false"}[explicit], func(t *testing.T) {
				account := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
					Credentials: map[string]any{"api_key": "secret", "openai_capabilities": []any{"chat_completions"}},
					Extra:       map[string]any{openAIImagesEditsTextAsImageKey: true, "unrelated": "keep"}}
				repo := &imagesEditsTextConfigRepoStub{longContextBillingRepoStub: &longContextBillingRepoStub{account: account, accounts: []*Account{account}}}
				svc := &adminServiceImpl{accountRepo: repo}
				extra := map[string]any{}
				if explicit {
					extra[openAIImagesEditsTextAsImageKey] = true
				}
				var err error
				switch mode {
				case "credentials":
					if !explicit {
						extra = nil
					}
					_, err = svc.UpdateAccount(context.Background(), 1, &UpdateAccountInput{Credentials: map[string]any{"openai_capabilities": []any{"images_generations"}}, Extra: extra})
				case "extra":
					extra["openai_responses_mode"] = "force_chat_completions"
					_, err = svc.UpdateAccount(context.Background(), 1, &UpdateAccountInput{Extra: extra})
				case "extra patch":
					extra["openai_responses_supported"] = false
					err = svc.UpdateAccountExtra(context.Background(), 1, extra)
				case "bulk credentials":
					_, err = svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{AccountIDs: []int64{1}, Credentials: map[string]any{"openai_capabilities": []any{"embeddings"}}, Extra: extra})
				case "bulk extra":
					extra["openai_responses_mode"] = "force_chat_completions"
					_, err = svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{AccountIDs: []int64{1}, Extra: extra})
				}
				if explicit {
					require.ErrorContains(t, err, "openai_images_edits_text_as_image")
					require.Zero(t, repo.bulkUpdateCalls)
				} else {
					require.NoError(t, err)
					if mode == "bulk credentials" || mode == "bulk extra" {
						require.Equal(t, false, repo.lastBulkUpdate.Extra[openAIImagesEditsTextAsImageKey])
					} else if mode == "extra patch" {
						require.Equal(t, false, repo.extraUpdates[openAIImagesEditsTextAsImageKey])
						require.NotContains(t, extra, openAIImagesEditsTextAsImageKey, "caller patch must remain unchanged")
					} else {
						require.False(t, repo.account.IsOpenAIImagesEditsTextAsImageEnabled())
					}
				}
			})
		}
	}
}

func TestImagesEditsTextAsImageBulkMergedCapabilities(t *testing.T) {
	for _, enableCapability := range []bool{false, true} {
		account := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
			Credentials: map[string]any{"api_key": "secret", "openai_capabilities": []any{"images_generations"}}, Extra: map[string]any{"unrelated": "keep"}}
		repo := &imagesEditsTextConfigRepoStub{longContextBillingRepoStub: &longContextBillingRepoStub{account: account}}
		svc := &adminServiceImpl{accountRepo: repo}
		patch := &BulkUpdateAccountsInput{AccountIDs: []int64{1}, Extra: map[string]any{openAIImagesEditsTextAsImageKey: true}}
		if enableCapability {
			patch.Credentials = map[string]any{"openai_capabilities": []any{"chat_completions"}}
		}
		_, err := svc.BulkUpdateAccounts(context.Background(), patch)
		if enableCapability {
			require.NoError(t, err)
			require.Equal(t, 1, repo.bulkUpdateCalls)
			require.Equal(t, []any{"images_generations"}, account.Credentials["openai_capabilities"], "validation must not mutate the stored snapshot")
		} else {
			require.ErrorContains(t, err, "requires Images Edits, Seedream or native Responses")
			require.Zero(t, repo.bulkUpdateCalls)
		}
	}
	// Removing native support only clears targets that cannot still use Edits.
	accounts := []*Account{
		{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"openai_capabilities": []any{"images_edits"}}, Extra: map[string]any{openAIImagesEditsTextAsImageKey: true}},
		{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"openai_capabilities": []any{"chat_completions"}}, Extra: map[string]any{openAIImagesEditsTextAsImageKey: true}},
	}
	repo := &imagesEditsTextConfigRepoStub{longContextBillingRepoStub: &longContextBillingRepoStub{accounts: accounts}}
	svc := &adminServiceImpl{accountRepo: repo}
	patch := map[string]any{"openai_responses_supported": false}
	_, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{AccountIDs: []int64{1, 2}, Extra: patch})
	require.NoError(t, err)
	require.Equal(t, [][]int64{{1}, {2}}, repo.bulkIDs)
	require.Equal(t, false, repo.lastBulkUpdate.Extra[openAIImagesEditsTextAsImageKey])
	require.NotContains(t, patch, openAIImagesEditsTextAsImageKey)
	require.Equal(t, true, accounts[0].Extra[openAIImagesEditsTextAsImageKey])
}

func TestImagesEditsTextAsImageBulkCapabilitySelections(t *testing.T) {
	for _, tc := range []struct {
		name         string
		capabilities any
		extra        map[string]any
		eligible     bool
	}{
		{"generation only", []any{"images_generations"}, nil, false},
		{"edits only", []any{"images_edits"}, nil, true},
		{"both images", []any{"images_generations", "images_edits"}, nil, true},
		{"four defaults", []any{"chat_completions", "embeddings", "images_generations", "images_edits"}, nil, true},
		{"seedance only array", []any{"seedance"}, nil, false},
		{"seedance frontend map", map[string]any{"chat_completions": false, "embeddings": false, "images_generations": false, "images_edits": false, "seedance": true}, nil, false},
		{"edits and seedance", []any{"images_edits", "seedance"}, nil, true},
		{"chat explicitly disabled", map[string]any{"chat_completions": false, "images_edits": true}, nil, true},
		{"all disabled", map[string]any{"chat_completions": false, "embeddings": false, "images_generations": false, "images_edits": false, "seedance": false}, nil, false},
		{"restore defaults", nil, nil, true},
		{"two text native", []any{"chat_completions", "embeddings"}, nil, true},
		{"two text chat route", []any{"chat_completions", "embeddings"}, map[string]any{"openai_responses_mode": "force_chat_completions"}, false},
		{"two text unsupported native", []any{"chat_completions", "embeddings"}, map[string]any{"openai_responses_supported": false}, false},
		{"generation and forced chat", []any{"chat_completions", "images_generations"}, map[string]any{"openai_responses_mode": "force_chat_completions"}, false},
		{"edits and forced chat", []any{"chat_completions", "images_edits"}, map[string]any{"openai_responses_mode": "force_chat_completions"}, true},
		{"forced native", []any{"chat_completions"}, map[string]any{"openai_responses_mode": "force_responses", "openai_responses_supported": false}, true},
	} {
		for _, explicit := range []bool{false, true} {
			name := tc.name + "/inherited"
			if explicit {
				name = tc.name + "/explicit"
			}
			t.Run(name, func(t *testing.T) {
				account := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
					Credentials: map[string]any{"api_key": "secret", "openai_capabilities": []any{"images_edits"}},
					Extra:       map[string]any{openAIImagesEditsTextAsImageKey: true, "unrelated": "keep"}}
				repo := &imagesEditsTextConfigRepoStub{longContextBillingRepoStub: &longContextBillingRepoStub{account: account}}
				svc := &adminServiceImpl{accountRepo: repo}
				extra := make(map[string]any)
				maps.Copy(extra, tc.extra)
				if explicit {
					extra[openAIImagesEditsTextAsImageKey] = true
				}
				result, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
					AccountIDs: []int64{1}, Credentials: map[string]any{"openai_capabilities": tc.capabilities}, Extra: extra,
				})
				if explicit && !tc.eligible {
					require.Nil(t, result)
					require.ErrorContains(t, err, "requires Images Edits, Seedream or native Responses")
					require.Zero(t, repo.bulkUpdateCalls)
				} else {
					require.NoError(t, err)
					require.Equal(t, 1, result.Success)
					require.Equal(t, 1, repo.bulkUpdateCalls)
					final := *account
					final.Credentials = maps.Clone(account.Credentials)
					final.Extra = maps.Clone(account.Extra)
					maps.Copy(final.Credentials, repo.lastBulkUpdate.Credentials)
					maps.Copy(final.Extra, repo.lastBulkUpdate.Extra)
					require.Equal(t, tc.eligible, final.IsOpenAIImagesEditsTextAsImageEnabled())
					require.Equal(t, tc.eligible, final.Extra[openAIImagesEditsTextAsImageKey])
					require.Equal(t, "keep", final.Extra["unrelated"])
					require.Equal(t, "secret", final.Credentials["api_key"])
				}
				require.Equal(t, []any{"images_edits"}, account.Credentials["openai_capabilities"])
				require.Equal(t, true, account.Extra[openAIImagesEditsTextAsImageKey])
			})
		}
	}
}

func TestImagesEditsTextAsImageBulkValidatesEveryFinalTarget(t *testing.T) {
	for _, useFilters := range []bool{false, true} {
		name := "selected IDs"
		if useFilters {
			name = "filter targets"
		}
		t.Run(name, func(t *testing.T) {
			repo := &accountRepoStubForBulkUpdate{
				resolveTargets: []BulkAccountTargetRef{
					{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
					{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
				},
				getByIDsAccounts: []*Account{
					{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
					{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Extra: map[string]any{"openai_responses_supported": false}},
				},
			}
			svc := &adminServiceImpl{accountRepo: repo}
			input := &BulkUpdateAccountsInput{AccountIDs: []int64{1, 2},
				Credentials: map[string]any{"openai_capabilities": []any{"chat_completions", "embeddings"}},
				Extra:       map[string]any{openAIImagesEditsTextAsImageKey: true}}
			if useFilters {
				input.AccountIDs = nil
				input.Filters = &AccountBulkFilter{Platform: PlatformOpenAI}
			}
			result, err := svc.BulkUpdateAccounts(context.Background(), input)
			require.Nil(t, result)
			require.ErrorContains(t, err, "requires Images Edits, Seedream or native Responses")
			require.Equal(t, []int64{1, 2}, repo.getByIDsIDs)
			require.Zero(t, repo.bulkUpdateCalls)
			require.Empty(t, repo.updatedAccounts)
		})
	}
}

func TestImagesEditsTextAsImageMergeAndNullSemantics(t *testing.T) {
	account := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"openai_capabilities": []any{"chat_completions"}},
		Extra:       map[string]any{openAIImagesEditsTextAsImageKey: true, "openai_responses_mode": "force_chat_completions"}}
	repo := &imagesEditsTextConfigRepoStub{longContextBillingRepoStub: &longContextBillingRepoStub{account: account, accounts: []*Account{account}}}
	svc := &adminServiceImpl{accountRepo: repo}
	// Bulk JSON null overrides the old mode, restoring automatic native eligibility.
	patch := map[string]any{"openai_responses_mode": nil, openAIImagesEditsTextAsImageKey: true}
	_, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{AccountIDs: []int64{0}, Extra: patch})
	require.NoError(t, err)
	require.Nil(t, repo.lastBulkUpdate.Extra["openai_responses_mode"])
	require.Equal(t, true, repo.lastBulkUpdate.Extra[openAIImagesEditsTextAsImageKey])
	require.Equal(t, "force_chat_completions", account.Extra["openai_responses_mode"])
	// A key with JSON null is still an invalid opt-in value, not a deletion.
	err = svc.UpdateAccountExtra(context.Background(), 0, map[string]any{openAIImagesEditsTextAsImageKey: nil})
	require.ErrorContains(t, err, "must be a boolean")
}

func TestImagesEditsTextAsImageDuplicatePreservesExplicitConfig(t *testing.T) {
	for _, value := range []bool{true, false} {
		extra, err := duplicateAccountExtra(map[string]any{openAIImagesEditsTextAsImageKey: value, "unrelated": "preserved"})
		require.NoError(t, err)
		require.Equal(t, value, extra[openAIImagesEditsTextAsImageKey])
		require.Equal(t, "preserved", extra["unrelated"])
	}
}
