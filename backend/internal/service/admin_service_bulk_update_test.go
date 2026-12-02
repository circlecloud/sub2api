//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"testing"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

type accountRepoStubForBulkUpdate struct {
	accountRepoStub
	bulkUpdateErr       error
	bulkUpdateIDs       []int64
	bulkUpdateCalls     int
	lastBulkUpdate      AccountBulkUpdate
	bulkUpdatePayload   AccountBulkUpdate
	bindGroupErrByID    map[int64]error
	bindGroupsCalls     []int64
	bindGroupsByAccount map[int64][]int64
	createAccount       *Account
	createID            int64
	createErr           error
	updatedAccounts     []*Account
	updatedAccount      *Account
	updateErr           error
	getByIDsAccounts    []*Account
	getByIDsErr         error
	getByIDsCalled      bool
	getByIDsIDs         []int64
	getByIDAccounts     map[int64]*Account
	getByIDErrByID      map[int64]error
	getByIDCalled       []int64
	listByGroupData     map[int64][]Account
	listByGroupErr      map[int64]error
	listData            []Account
	listResult          *pagination.PaginationResult
	listErr             error
	listCalled          bool
	resolveCalled       bool
	lastResolveFilters  AccountBulkFilter
	lastListParams      pagination.PaginationParams
	lastListFilters     AccountListFilters
	previewFilter       AccountBulkFilter
	previewResult       *BulkAccountTargetPreview
	previewErr          error
	resolveFilter       AccountBulkFilter
	resolveTargets      []BulkAccountTargetRef
	resolveErr          error
}

func (s *accountRepoStubForBulkUpdate) BulkUpdate(_ context.Context, ids []int64, updates AccountBulkUpdate) (int64, error) {
	s.bulkUpdateCalls++
	s.bulkUpdateIDs = append([]int64{}, ids...)
	s.lastBulkUpdate = updates
	s.bulkUpdatePayload = updates
	if s.bulkUpdateErr != nil {
		return 0, s.bulkUpdateErr
	}
	return int64(len(ids)), nil
}

func requireApplicationErrorReason(t *testing.T, err error, reason string) {
	t.Helper()
	var appErr *infraerrors.ApplicationError
	require.ErrorAs(t, err, &appErr)
	require.Equal(t, reason, appErr.Reason)
}

func (s *accountRepoStubForBulkUpdate) Create(_ context.Context, account *Account) error {
	s.createAccount = account
	if s.createID > 0 {
		account.ID = s.createID
	}
	return s.createErr
}

func (s *accountRepoStubForBulkUpdate) Update(_ context.Context, account *Account) error {
	s.updatedAccounts = append(s.updatedAccounts, account)
	s.updatedAccount = account
	return s.updateErr
}

func (s *accountRepoStubForBulkUpdate) BindGroups(_ context.Context, accountID int64, groupIDs []int64) error {
	s.bindGroupsCalls = append(s.bindGroupsCalls, accountID)
	if s.bindGroupsByAccount == nil {
		s.bindGroupsByAccount = make(map[int64][]int64)
	}
	s.bindGroupsByAccount[accountID] = append([]int64{}, groupIDs...)
	if err, ok := s.bindGroupErrByID[accountID]; ok {
		return err
	}
	return nil
}

func (s *accountRepoStubForBulkUpdate) GetByIDs(_ context.Context, ids []int64) ([]*Account, error) {
	s.getByIDsCalled = true
	s.getByIDsIDs = append([]int64{}, ids...)
	if s.getByIDsErr != nil {
		return nil, s.getByIDsErr
	}
	return s.getByIDsAccounts, nil
}

func (s *accountRepoStubForBulkUpdate) GetByID(_ context.Context, id int64) (*Account, error) {
	s.getByIDCalled = append(s.getByIDCalled, id)
	if err, ok := s.getByIDErrByID[id]; ok {
		return nil, err
	}
	if account, ok := s.getByIDAccounts[id]; ok {
		return account, nil
	}
	return nil, errors.New("account not found")
}

func (s *accountRepoStubForBulkUpdate) ListByGroup(_ context.Context, groupID int64) ([]Account, error) {
	if err, ok := s.listByGroupErr[groupID]; ok {
		return nil, err
	}
	if rows, ok := s.listByGroupData[groupID]; ok {
		return rows, nil
	}
	return nil, nil
}

func (s *accountRepoStubForBulkUpdate) ListAllWithFilters(context.Context, AccountListFilters) ([]Account, error) {
	return nil, nil
}

func (s *accountRepoStubForBulkUpdate) ListWithFilters(_ context.Context, params pagination.PaginationParams, filters AccountListFilters) ([]Account, *pagination.PaginationResult, error) {
	s.listCalled = true
	s.lastListParams = params
	s.lastListFilters = filters
	if s.listErr != nil {
		return nil, nil, s.listErr
	}
	if s.listResult != nil {
		return s.listData, s.listResult, nil
	}
	return s.listData, &pagination.PaginationResult{Total: int64(len(s.listData))}, nil
}

func (s *accountRepoStubForBulkUpdate) PreviewBulkUpdateTargets(_ context.Context, filter AccountBulkFilter) (*BulkAccountTargetPreview, error) {
	s.previewFilter = filter
	if s.previewErr != nil {
		return nil, s.previewErr
	}
	if s.previewResult != nil {
		return s.previewResult, nil
	}
	return &BulkAccountTargetPreview{Count: int64(len(s.listData))}, nil
}

func (s *accountRepoStubForBulkUpdate) ResolveBulkUpdateTargets(_ context.Context, filter AccountBulkFilter) ([]BulkAccountTargetRef, error) {
	s.resolveCalled = true
	s.lastResolveFilters = filter
	s.resolveFilter = filter
	if s.resolveErr != nil {
		return nil, s.resolveErr
	}
	if s.listErr != nil {
		return nil, s.listErr
	}
	if s.resolveTargets != nil {
		return append([]BulkAccountTargetRef(nil), s.resolveTargets...), nil
	}
	items := make([]BulkAccountTargetRef, 0, len(s.listData))
	for _, account := range s.listData {
		items = append(items, BulkAccountTargetRef{ID: account.ID, Platform: account.Platform, Type: account.Type})
	}
	return items, nil
}

// TestAdminService_BulkUpdateAccounts_AllSuccessIDs 验证批量更新成功时返回 success_ids/failed_ids。
func TestAdminService_BulkUpdateAccounts_AllSuccessIDs(t *testing.T) {
	repo := &accountRepoStubForBulkUpdate{getByIDsAccounts: []*Account{
		{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive},
		{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive},
		{ID: 3, Platform: PlatformAnthropic, Type: AccountTypeOAuth, Status: StatusActive},
	}}
	svc := &adminServiceImpl{accountRepo: repo}

	schedulable := true
	input := &BulkUpdateAccountsInput{
		AccountIDs:  []int64{1, 2, 3},
		Schedulable: &schedulable,
	}

	result, err := svc.BulkUpdateAccounts(context.Background(), input)
	require.NoError(t, err)
	require.Equal(t, 3, result.Success)
	require.Equal(t, 0, result.Failed)
	require.ElementsMatch(t, []int64{1, 2, 3}, result.SuccessIDs)
	require.Empty(t, result.FailedIDs)
	require.Len(t, result.Results, 3)
	require.True(t, repo.getByIDsCalled)
	require.Equal(t, []int64{1, 2, 3}, repo.getByIDsIDs)
	require.Equal(t, 1, repo.bulkUpdateCalls)
	require.Equal(t, []int64{1, 2, 3}, repo.bulkUpdateIDs)
	require.NotNil(t, repo.lastBulkUpdate.Schedulable)
	require.True(t, *repo.lastBulkUpdate.Schedulable)
}

func TestAdminService_BulkUpdateAccounts_RejectsRateChangeForSyncedAccounts(t *testing.T) {
	repo := &accountRepoStubForBulkUpdate{
		getByIDsAccounts: []*Account{
			{
				ID: 1,
				Extra: map[string]any{
					UpstreamBillingProbeEnabledExtraKey:    true,
					UpstreamBillingRateSyncEnabledExtraKey: true,
				},
			},
			{ID: 2, Extra: map[string]any{}},
		},
	}
	svc := &adminServiceImpl{accountRepo: repo}
	rateMultiplier := 0.5

	result, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		AccountIDs:     []int64{1, 2},
		RateMultiplier: &rateMultiplier,
	})

	require.Nil(t, result)
	require.Error(t, err)
	var appErr *infraerrors.ApplicationError
	require.ErrorAs(t, err, &appErr)
	require.Equal(t, int32(http.StatusConflict), appErr.Code)
	require.Equal(t, "UPSTREAM_BILLING_RATE_SYNC_BULK_CONFLICT", appErr.Reason)
	require.Equal(t, "1", appErr.Metadata["count"])
	require.True(t, repo.getByIDsCalled)
	require.Empty(t, repo.bulkUpdateIDs, "rate conflict must be rejected before any write")
}

// TestAdminService_BulkUpdateAccounts_PartialFailureIDs 验证部分失败时 success_ids/failed_ids 正确。
func TestAdminService_BulkUpdateAccounts_PartialFailureIDs(t *testing.T) {
	repo := &accountRepoStubForBulkUpdate{
		bindGroupErrByID: map[int64]error{
			2: errors.New("bind failed"),
		},
	}
	svc := &adminServiceImpl{
		accountRepo: repo,
		groupRepo:   &groupRepoStubForAdmin{getByID: &Group{ID: 10, Name: "g10"}},
	}

	groupIDs := []int64{10}
	schedulable := false
	input := &BulkUpdateAccountsInput{
		AccountIDs:            []int64{1, 2, 3},
		GroupIDs:              &groupIDs,
		Schedulable:           &schedulable,
		SkipMixedChannelCheck: true,
	}

	result, err := svc.BulkUpdateAccounts(context.Background(), input)
	require.Nil(t, result)
	require.Error(t, err)
	require.Contains(t, err.Error(), "bind failed")
	require.Equal(t, []int64{1, 2}, repo.bindGroupsCalls)
}

func TestAdminService_BulkUpdateAccounts_NilGroupRepoReturnsError(t *testing.T) {
	repo := &accountRepoStubForBulkUpdate{}
	svc := &adminServiceImpl{accountRepo: repo}

	groupIDs := []int64{10}
	input := &BulkUpdateAccountsInput{
		AccountIDs: []int64{1},
		GroupIDs:   &groupIDs,
	}

	result, err := svc.BulkUpdateAccounts(context.Background(), input)
	require.Nil(t, result)
	require.Error(t, err)
	require.Contains(t, err.Error(), "group repository not configured")
}

// TestAdminService_BulkUpdateAccounts_MixedChannelPreCheckBlocksOnExistingConflict verifies
// that the global pre-check detects a conflict with existing group members and returns an
// error before any DB write is performed.
func TestAdminService_BulkUpdateAccounts_MixedChannelPreCheckBlocksOnExistingConflict(t *testing.T) {
	repo := &accountRepoStubForBulkUpdate{
		getByIDsAccounts: []*Account{
			{ID: 1, Platform: PlatformAntigravity},
		},
		// Group 10 already contains an Anthropic account.
		listByGroupData: map[int64][]Account{
			10: {{ID: 99, Platform: PlatformAnthropic}},
		},
	}
	svc := &adminServiceImpl{
		accountRepo: repo,
		groupRepo:   &groupRepoStubForAdmin{getByID: &Group{ID: 10, Name: "target-group"}},
	}

	groupIDs := []int64{10}
	input := &BulkUpdateAccountsInput{
		AccountIDs: []int64{1},
		GroupIDs:   &groupIDs,
	}

	result, err := svc.BulkUpdateAccounts(context.Background(), input)
	require.Nil(t, result)
	require.Error(t, err)
	require.Contains(t, err.Error(), "mixed channel")
	// No BindGroups should have been called since the check runs before any write.
	require.Empty(t, repo.bindGroupsCalls)
}

func TestAdminService_BulkUpdateAccounts_SendsExpiresAtToRepo(t *testing.T) {
	repo := &accountRepoStubForBulkUpdate{}
	svc := &adminServiceImpl{accountRepo: repo}

	expiresAt := int64(1893456240)
	input := &BulkUpdateAccountsInput{
		AccountIDs: []int64{1, 2},
		ExpiresAt:  &NullableInt64Update{Value: &expiresAt},
	}

	result, err := svc.BulkUpdateAccounts(context.Background(), input)
	require.NoError(t, err)
	require.Equal(t, 2, result.Success)
	require.Equal(t, []int64{1, 2}, repo.bulkUpdateIDs)
	require.NotNil(t, repo.bulkUpdatePayload.ExpiresAt)
	require.NotNil(t, repo.bulkUpdatePayload.ExpiresAt.Value)
	require.Equal(t, expiresAt, *repo.bulkUpdatePayload.ExpiresAt.Value)
}

func TestAdminService_BulkUpdateAccounts_SendsClearExpiresAtToRepo(t *testing.T) {
	repo := &accountRepoStubForBulkUpdate{}
	svc := &adminServiceImpl{accountRepo: repo}

	input := &BulkUpdateAccountsInput{
		AccountIDs: []int64{1},
		ExpiresAt:  &NullableInt64Update{},
	}

	result, err := svc.BulkUpdateAccounts(context.Background(), input)
	require.NoError(t, err)
	require.Equal(t, 1, result.Success)
	require.NotNil(t, repo.bulkUpdatePayload.ExpiresAt)
	require.Nil(t, repo.bulkUpdatePayload.ExpiresAt.Value)
}

func TestAdminService_BulkUpdateAccounts_SendsAutoPauseOnExpiredToRepo(t *testing.T) {
	repo := &accountRepoStubForBulkUpdate{}
	svc := &adminServiceImpl{accountRepo: repo}

	autoPause := false
	input := &BulkUpdateAccountsInput{
		AccountIDs:         []int64{1},
		AutoPauseOnExpired: &autoPause,
	}

	result, err := svc.BulkUpdateAccounts(context.Background(), input)
	require.NoError(t, err)
	require.Equal(t, 1, result.Success)
	require.NotNil(t, repo.bulkUpdatePayload.AutoPauseOnExpired)
	require.False(t, *repo.bulkUpdatePayload.AutoPauseOnExpired)
}

func TestAdminService_BulkUpdateAccounts_LeavesExpiryAndAutoPauseUnsetWhenAbsent(t *testing.T) {
	repo := &accountRepoStubForBulkUpdate{getByIDsAccounts: []*Account{
		{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive},
	}}
	svc := &adminServiceImpl{accountRepo: repo}

	schedulable := true
	input := &BulkUpdateAccountsInput{
		AccountIDs:  []int64{1},
		Schedulable: &schedulable,
	}

	result, err := svc.BulkUpdateAccounts(context.Background(), input)
	require.NoError(t, err)
	require.Equal(t, 1, result.Success)
	require.Equal(t, []int64{1}, repo.getByIDsIDs)
	require.Equal(t, 1, repo.bulkUpdateCalls)
	require.Nil(t, repo.bulkUpdatePayload.ExpiresAt)
	require.Nil(t, repo.bulkUpdatePayload.AutoPauseOnExpired)
}

func TestAdminServiceBulkUpdateAccounts_ResolvesIDsFromFilters(t *testing.T) {
	repo := &accountRepoStubForBulkUpdate{
		listData: []Account{
			{ID: 7, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive},
			{ID: 11, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive},
		},
		getByIDsAccounts: []*Account{
			{ID: 7, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive},
			{ID: 11, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive},
		},
		listResult: &pagination.PaginationResult{Total: 2},
	}
	svc := &adminServiceImpl{accountRepo: repo}

	schedulable := true
	priority := 10
	input := &BulkUpdateAccountsInput{
		Schedulable: &schedulable,
		Priority:    &priority,
		Filters: &AccountBulkFilter{
			Platform:    PlatformOpenAI,
			AccountType: AccountTypeOAuth,
			Status:      StatusActive,
			GroupIDs:    "12",
			PrivacyMode: PrivacyModeCFBlocked,
			Search:      "bulk-target",
		},
	}

	result, err := svc.BulkUpdateAccounts(context.Background(), input)
	require.NoError(t, err)
	require.True(t, repo.resolveCalled, "expected filter-target bulk update to resolve matching IDs")
	require.Equal(t, PlatformOpenAI, repo.lastResolveFilters.Platform)
	require.Equal(t, AccountTypeOAuth, repo.lastResolveFilters.AccountType)
	require.Equal(t, StatusActive, repo.lastResolveFilters.Status)
	require.Equal(t, "bulk-target", repo.lastResolveFilters.Search)
	require.Equal(t, "12", repo.lastResolveFilters.GroupIDs)
	require.Equal(t, PrivacyModeCFBlocked, repo.lastResolveFilters.PrivacyMode)
	require.Equal(t, repo.lastResolveFilters, repo.resolveFilter)
	require.Equal(t, []int64{7, 11}, repo.getByIDsIDs)
	require.Equal(t, 1, repo.bulkUpdateCalls)
	require.Equal(t, []int64{7, 11}, repo.bulkUpdateIDs)
	require.Equal(t, 2, result.Success)
	require.Equal(t, 0, result.Failed)
	require.Equal(t, []int64{7, 11}, result.SuccessIDs)
}

func TestAdminServiceBulkUpdateAccounts_NormalizesOpenAISettings(t *testing.T) {
	repo := &accountRepoStubForBulkUpdate{getByIDsAccounts: []*Account{
		{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
		{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
	}}
	svc := &adminServiceImpl{accountRepo: repo}

	result, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		AccountIDs: []int64{1, 2},
		Credentials: map[string]any{
			openAIEndpointCapabilitiesCredentialKey: []any{"chat_completions", "embeddings"},
		},
		Extra: map[string]any{
			openAILongContextBillingEnabledKey: true,
			"openai_responses_mode":            "auto",
		},
	})

	require.NoError(t, err)
	require.Equal(t, 2, result.Success)
	require.Zero(t, result.LongContextInheritedCount)
	require.Equal(t, 1, repo.bulkUpdateCalls)
	require.Contains(t, repo.lastBulkUpdate.Credentials, openAIEndpointCapabilitiesCredentialKey)
	require.Equal(t, []string{"chat_completions", "embeddings"}, repo.lastBulkUpdate.Credentials[openAIEndpointCapabilitiesCredentialKey])
	require.Equal(t, true, repo.lastBulkUpdate.Extra[openAILongContextBillingEnabledKey])
	require.Contains(t, repo.lastBulkUpdate.Extra, "openai_responses_mode")
	require.Nil(t, repo.lastBulkUpdate.Extra["openai_responses_mode"])
}

func TestAdminServiceBulkUpdateAccounts_EndpointCapabilitySelections(t *testing.T) {
	capabilities := []string{"chat_completions", "embeddings", "images_generations", "images_edits", "seedance"}
	type testCase struct {
		name    string
		raw     any
		want    any
		enabled map[string]bool
	}
	tests := []testCase{
		{name: "null restores four defaults", enabled: map[string]bool{"chat_completions": true, "embeddings": true, "images_generations": true, "images_edits": true}},
		{name: "duplicate images", raw: []any{"images_edits", "images_edits"}, want: []string{"images_edits"}, enabled: map[string]bool{"images_edits": true}},
	}
	// Exercise every non-empty selection, including every two-item combination.
	// JSON maps match the frontend serializer's four false keys for Seedance-only.
	for mask := 0; mask < 1<<len(capabilities); mask++ {
		selected := make([]string, 0, len(capabilities))
		enabled := make(map[string]bool, len(capabilities))
		for i, capability := range capabilities {
			enabled[capability] = mask&(1<<i) != 0
			if enabled[capability] {
				selected = append(selected, capability)
			}
		}
		forms := map[string]any{"boolean map": enabled}
		if mask != 0 {
			forms["array"] = selected
		}
		for form, raw := range forms {
			for _, jsonPayload := range []bool{false, true} {
				value := raw
				if jsonPayload {
					encoded, err := json.Marshal(raw)
					require.NoError(t, err)
					require.NoError(t, json.Unmarshal(encoded, &value))
				}
				tests = append(tests, testCase{fmt.Sprintf("%s/%v/json=%t", form, selected, jsonPayload), value, raw, enabled})
			}
		}
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			accounts := []*Account{
				{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "first", "base_url": "https://example.com", "openai_capabilities": map[string]any{"images_edits": true, "future_endpoint": true}}},
				{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "second", "base_url": "https://example.com", "openai_capabilities": map[string]any{"chat_completions": false, "other_extension": true}}},
			}
			repo := &accountRepoStubForBulkUpdate{getByIDsAccounts: accounts}
			svc := &adminServiceImpl{accountRepo: repo}
			result, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
				AccountIDs:  []int64{1, 2},
				Credentials: map[string]any{openAIEndpointCapabilitiesCredentialKey: tt.raw},
			})
			require.NoError(t, err)
			require.Equal(t, 2, result.Success)
			require.Equal(t, 1, repo.bulkUpdateCalls)
			require.Equal(t, []int64{1, 2}, repo.bulkUpdateIDs)
			require.Equal(t, map[string]any{openAIEndpointCapabilitiesCredentialKey: tt.want}, repo.lastBulkUpdate.Credentials)
			if tt.enabled["chat_completions"] {
				require.NotContains(t, repo.lastBulkUpdate.Extra, "openai_responses_mode")
			} else {
				require.Contains(t, repo.lastBulkUpdate.Extra, "openai_responses_mode")
				require.Nil(t, repo.lastBulkUpdate.Extra["openai_responses_mode"])
			}
			// Apply the repository's top-level JSON merge contract, then check routing.
			for _, account := range accounts {
				final := *account
				final.Credentials = maps.Clone(account.Credentials)
				maps.Copy(final.Credentials, repo.lastBulkUpdate.Credentials)
				require.Equal(t, account.Credentials["api_key"], final.Credentials["api_key"])
				for _, capability := range capabilities {
					require.Equal(t, tt.enabled[capability], final.SupportsOpenAIEndpointCapability(OpenAIEndpointCapability(capability)), capability)
				}
			}
			require.Equal(t, map[string]any{"images_edits": true, "future_endpoint": true}, accounts[0].Credentials["openai_capabilities"])
			require.Equal(t, map[string]any{"chat_completions": false, "other_extension": true}, accounts[1].Credentials["openai_capabilities"])
		})
	}
}

func TestAdminServiceBulkUpdateAccounts_EndpointCapabilitiesNotApplied(t *testing.T) {
	for _, raw := range []any{nil, []any{"images_edits", "seedance"}, map[string]any{"chat_completions": false, "images_edits": false, "future_endpoint": true}} {
		t.Run(fmt.Sprint(raw), func(t *testing.T) {
			account := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
				Credentials: map[string]any{"api_key": "old", "openai_capabilities": raw}}
			repo := &accountRepoStubForBulkUpdate{getByIDsAccounts: []*Account{account}}
			svc := &adminServiceImpl{accountRepo: repo}
			result, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
				AccountIDs: []int64{1}, Name: "renamed", Credentials: map[string]any{"api_key": "new"},
			})
			require.NoError(t, err)
			require.Equal(t, 1, result.Success)
			require.Equal(t, 1, repo.bulkUpdateCalls)
			require.Equal(t, map[string]any{"api_key": "new"}, repo.lastBulkUpdate.Credentials)
			require.NotContains(t, repo.lastBulkUpdate.Extra, "openai_responses_mode")
			require.Equal(t, raw, account.Credentials["openai_capabilities"])
		})
	}
}

func TestAdminServiceBulkUpdateAccounts_AcceptsLongContextAccountTypes(t *testing.T) {
	for _, accountType := range []string{AccountTypeOAuth, AccountTypeSetupToken, AccountTypeAPIKey} {
		t.Run(accountType, func(t *testing.T) {
			repo := &accountRepoStubForBulkUpdate{getByIDsAccounts: []*Account{{
				ID: 1, Platform: PlatformOpenAI, Type: accountType,
			}}}
			svc := &adminServiceImpl{accountRepo: repo}

			result, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
				AccountIDs: []int64{1},
				Extra:      map[string]any{openAILongContextBillingEnabledKey: false},
			})

			require.NoError(t, err)
			require.Equal(t, 1, result.Success)
			require.Equal(t, 1, repo.bulkUpdateCalls)
		})
	}
}

func TestAdminServiceBulkUpdateAccounts_EmbeddingsOnlyResetsResponsesMode(t *testing.T) {
	repo := &accountRepoStubForBulkUpdate{getByIDsAccounts: []*Account{
		{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
	}}
	svc := &adminServiceImpl{accountRepo: repo}

	_, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		AccountIDs: []int64{1},
		Credentials: map[string]any{
			openAIEndpointCapabilitiesCredentialKey: []string{"embeddings"},
		},
	})

	require.NoError(t, err)
	require.Equal(t, []string{"embeddings"}, repo.lastBulkUpdate.Credentials[openAIEndpointCapabilitiesCredentialKey])
	require.Contains(t, repo.lastBulkUpdate.Extra, "openai_responses_mode")
	require.Nil(t, repo.lastBulkUpdate.Extra["openai_responses_mode"])
}

func TestAdminServiceBulkUpdateAccounts_RejectsInvalidOpenAISettingValuesBeforeWrite(t *testing.T) {
	tests := []struct {
		name        string
		credentials map[string]any
		extra       map[string]any
		reason      string
	}{
		{name: "long context type", extra: map[string]any{openAILongContextBillingEnabledKey: "true"}, reason: "OPENAI_LONG_CONTEXT_BILLING_INVALID"},
		{name: "empty capabilities", credentials: map[string]any{openAIEndpointCapabilitiesCredentialKey: []any{}}, reason: "OPENAI_ENDPOINT_CAPABILITIES_INVALID"},
		{name: "unknown capability", credentials: map[string]any{openAIEndpointCapabilitiesCredentialKey: []any{"responses"}}, reason: "OPENAI_ENDPOINT_CAPABILITIES_INVALID"},
		{name: "capabilities type", credentials: map[string]any{openAIEndpointCapabilitiesCredentialKey: "chat_completions"}, reason: "OPENAI_ENDPOINT_CAPABILITIES_INVALID"},
		{name: "empty string array", credentials: map[string]any{openAIEndpointCapabilitiesCredentialKey: []string{}}, reason: "OPENAI_ENDPOINT_CAPABILITIES_INVALID"},
		{name: "empty map", credentials: map[string]any{openAIEndpointCapabilitiesCredentialKey: map[string]any{}}, reason: "OPENAI_ENDPOINT_CAPABILITIES_INVALID"},
		{name: "empty boolean map", credentials: map[string]any{openAIEndpointCapabilitiesCredentialKey: map[string]bool{}}, reason: "OPENAI_ENDPOINT_CAPABILITIES_INVALID"},
		{name: "non string item", credentials: map[string]any{openAIEndpointCapabilitiesCredentialKey: []any{"images_edits", true}}, reason: "OPENAI_ENDPOINT_CAPABILITIES_INVALID"},
		{name: "unknown alongside images", credentials: map[string]any{openAIEndpointCapabilitiesCredentialKey: []string{"images_generations", "responses"}}, reason: "OPENAI_ENDPOINT_CAPABILITIES_INVALID"},
		{name: "unknown map key false", credentials: map[string]any{openAIEndpointCapabilitiesCredentialKey: map[string]any{"seedance": true, "future_endpoint": false}}, reason: "OPENAI_ENDPOINT_CAPABILITIES_INVALID"},
		{name: "unknown boolean map key", credentials: map[string]any{openAIEndpointCapabilitiesCredentialKey: map[string]bool{"images_edits": true, "responses": true}}, reason: "OPENAI_ENDPOINT_CAPABILITIES_INVALID"},
		{name: "string boolean", credentials: map[string]any{openAIEndpointCapabilitiesCredentialKey: map[string]any{"images_edits": "false"}}, reason: "OPENAI_ENDPOINT_CAPABILITIES_INVALID"},
		{name: "numeric boolean", credentials: map[string]any{openAIEndpointCapabilitiesCredentialKey: map[string]any{"images_edits": float64(1)}}, reason: "OPENAI_ENDPOINT_CAPABILITIES_INVALID"},
		{name: "null boolean", credentials: map[string]any{openAIEndpointCapabilitiesCredentialKey: map[string]any{"seedance": true, "chat_completions": nil}}, reason: "OPENAI_ENDPOINT_CAPABILITIES_INVALID"},
		{name: "responses mode", extra: map[string]any{"openai_responses_mode": "sometimes"}, reason: "OPENAI_RESPONSES_MODE_INVALID"},
		{name: "responses type", extra: map[string]any{"openai_responses_mode": true}, reason: "OPENAI_RESPONSES_MODE_INVALID"},
		{
			name:        "embeddings conflict",
			credentials: map[string]any{openAIEndpointCapabilitiesCredentialKey: []any{"embeddings"}},
			extra:       map[string]any{"openai_responses_mode": "force_responses"},
			reason:      "OPENAI_RESPONSES_MODE_INVALID",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &accountRepoStubForBulkUpdate{}
			svc := &adminServiceImpl{accountRepo: repo}
			result, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
				AccountIDs:  []int64{1},
				Credentials: tt.credentials,
				Extra:       tt.extra,
			})
			require.Nil(t, result)
			requireApplicationErrorReason(t, err, tt.reason)
			require.Zero(t, repo.bulkUpdateCalls)
		})
	}
}

func TestAdminServiceBulkUpdateAccounts_RejectsInvalidOpenAITargetsBeforeWrite(t *testing.T) {
	tests := []struct {
		name     string
		accounts []*Account
		input    *BulkUpdateAccountsInput
	}{
		{
			name:     "missing account",
			accounts: []*Account{{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth}},
			input: &BulkUpdateAccountsInput{
				AccountIDs: []int64{1, 2},
				Extra:      map[string]any{openAILongContextBillingEnabledKey: true},
			},
		},
		{
			name:     "mixed platform long context",
			accounts: []*Account{{ID: 1, Platform: PlatformAnthropic, Type: AccountTypeOAuth}},
			input: &BulkUpdateAccountsInput{
				AccountIDs: []int64{1},
				Extra:      map[string]any{openAILongContextBillingEnabledKey: true},
			},
		},
		{
			name:     "oauth endpoint capabilities",
			accounts: []*Account{{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth}},
			input: &BulkUpdateAccountsInput{
				AccountIDs:  []int64{1},
				Credentials: map[string]any{openAIEndpointCapabilitiesCredentialKey: nil},
			},
		},
		{
			name:     "unsupported OpenAI long context account type",
			accounts: []*Account{{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeServiceAccount}},
			input: &BulkUpdateAccountsInput{
				AccountIDs: []int64{1},
				Extra:      map[string]any{openAILongContextBillingEnabledKey: true},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &accountRepoStubForBulkUpdate{getByIDsAccounts: tt.accounts}
			svc := &adminServiceImpl{accountRepo: repo}
			result, err := svc.BulkUpdateAccounts(context.Background(), tt.input)
			require.Nil(t, result)
			requireApplicationErrorReason(t, err, "OPENAI_BULK_TARGET_INVALID")
			require.Zero(t, repo.bulkUpdateCalls)
		})
	}
}

func TestAdminServiceBulkUpdateAccounts_EndpointCapabilitiesForcedResponses(t *testing.T) {
	for _, mode := range []string{"force_responses", "force_chat_completions"} {
		for _, tc := range []struct {
			name        string
			raw         any
			includeChat bool
		}{
			{"images only", []any{"images_generations", "images_edits"}, false},
			{"seedance only", map[string]any{"chat_completions": false, "embeddings": false, "images_generations": false, "images_edits": false, "seedance": true}, false},
			{"chat explicitly disabled", map[string]any{"chat_completions": false, "images_edits": true}, false},
			{"all disabled", map[string]bool{"chat_completions": false, "embeddings": false, "images_generations": false, "images_edits": false, "seedance": false}, false},
			{"chat and images", []string{"chat_completions", "images_edits"}, true},
			{"chat and seedance map", map[string]any{"chat_completions": true, "images_edits": false, "seedance": true}, true},
			{"restore defaults", nil, true},
		} {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				repo := &accountRepoStubForBulkUpdate{getByIDsAccounts: []*Account{{
					ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
					Credentials: map[string]any{"openai_capabilities": []any{"images_generations"}},
				}}}
				svc := &adminServiceImpl{accountRepo: repo}
				result, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
					AccountIDs: []int64{1}, Credentials: map[string]any{"openai_capabilities": tc.raw},
					Extra: map[string]any{"openai_responses_mode": mode},
				})
				if !tc.includeChat {
					require.Nil(t, result)
					requireApplicationErrorReason(t, err, "OPENAI_RESPONSES_MODE_INVALID")
					require.Zero(t, repo.bulkUpdateCalls)
					return
				}
				require.NoError(t, err)
				require.Equal(t, 1, result.Success)
				require.Equal(t, 1, repo.bulkUpdateCalls)
				require.Equal(t, mode, repo.lastBulkUpdate.Extra["openai_responses_mode"])
			})
		}
	}
}

func TestAdminServiceBulkUpdateAccounts_EndpointCapabilitiesRejectInvalidTargets(t *testing.T) {
	for _, useFilters := range []bool{false, true} {
		for _, target := range []*Account{
			nil,
			{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeOAuth},
			{ID: 2, Platform: PlatformAnthropic, Type: AccountTypeAPIKey},
		} {
			for _, raw := range []any{[]any{"images_edits"}, map[string]any{"chat_completions": false, "embeddings": false, "images_generations": false, "images_edits": false, "seedance": true}} {
				t.Run(fmt.Sprintf("filters=%t/target=%v/capabilities=%v", useFilters, target, raw), func(t *testing.T) {
					accounts := []*Account{{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}}
					if target != nil {
						accounts = append(accounts, target)
					}
					repo := &accountRepoStubForBulkUpdate{getByIDsAccounts: accounts, resolveTargets: []BulkAccountTargetRef{
						{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
						{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
					}}
					svc := &adminServiceImpl{accountRepo: repo}
					input := &BulkUpdateAccountsInput{AccountIDs: []int64{1, 2}, Credentials: map[string]any{"openai_capabilities": raw}}
					if useFilters {
						input.AccountIDs = nil
						input.Filters = &AccountBulkFilter{Platform: PlatformOpenAI}
					}
					result, err := svc.BulkUpdateAccounts(context.Background(), input)
					require.Nil(t, result)
					requireApplicationErrorReason(t, err, "OPENAI_BULK_TARGET_INVALID")
					require.Equal(t, []int64{1, 2}, repo.getByIDsIDs)
					require.Zero(t, repo.bulkUpdateCalls)
					require.Empty(t, repo.updatedAccounts)
					require.Empty(t, repo.bindGroupsCalls)
				})
			}
		}
	}
}

func TestAdminServiceBulkUpdateAccounts_ForcedResponsesRequiresChatCapability(t *testing.T) {
	for _, raw := range []any{
		[]any{"embeddings"},
		[]any{"images_edits"},
		map[string]any{"chat_completions": false, "embeddings": false, "images_generations": false, "images_edits": false, "seedance": false},
	} {
		for _, mode := range []string{"force_responses", "force_chat_completions"} {
			t.Run(fmt.Sprintf("%v/%s", raw, mode), func(t *testing.T) {
				repo := &accountRepoStubForBulkUpdate{getByIDsAccounts: []*Account{{
					ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
					Credentials: map[string]any{openAIEndpointCapabilitiesCredentialKey: raw},
				}}}
				svc := &adminServiceImpl{accountRepo: repo}
				result, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
					AccountIDs: []int64{1}, Extra: map[string]any{"openai_responses_mode": mode},
				})
				require.Nil(t, result)
				requireApplicationErrorReason(t, err, "OPENAI_BULK_TARGET_INVALID")
				require.Zero(t, repo.bulkUpdateCalls)
			})
		}
	}
}

func TestAdminServiceBulkUpdateAccounts_ForcedResponsesAcceptsChatCapabilityUpdate(t *testing.T) {
	repo := &accountRepoStubForBulkUpdate{getByIDsAccounts: []*Account{{
		ID:       1,
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			openAIEndpointCapabilitiesCredentialKey: []any{"embeddings"},
		},
	}}}
	svc := &adminServiceImpl{accountRepo: repo}

	_, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		AccountIDs: []int64{1},
		Credentials: map[string]any{
			openAIEndpointCapabilitiesCredentialKey: []any{"chat_completions"},
		},
		Extra: map[string]any{"openai_responses_mode": "force_responses"},
	})

	require.NoError(t, err)
	require.Equal(t, 1, repo.bulkUpdateCalls)
}

func TestAdminServiceBulkUpdateAccounts_ReportsLongContextShadowInheritance(t *testing.T) {
	for _, quota := range []string{"", QuotaDimensionGlobal, QuotaDimensionSpark} {
		for _, filtered := range []bool{false, true} {
			t.Run(fmt.Sprintf("quota=%s/filters=%t", quota, filtered), func(t *testing.T) {
				parentID := int64(1)
				repo := &accountRepoStubForBulkUpdate{getByIDsAccounts: []*Account{
					{ID: parentID, Platform: PlatformOpenAI, Type: AccountTypeOAuth},
					{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeOAuth, ParentAccountID: &parentID, QuotaDimension: quota, UpstreamProtocol: UpstreamProtocolDefault},
				}, resolveTargets: []BulkAccountTargetRef{{ID: parentID, Platform: PlatformOpenAI, Type: AccountTypeOAuth}, {ID: 2, Platform: PlatformOpenAI, Type: AccountTypeOAuth}}}
				require.True(t, SummarizeBulkAccountCapabilities(repo.getByIDsAccounts).CanEditLongContext)
				svc := &adminServiceImpl{accountRepo: repo}
				input := &BulkUpdateAccountsInput{AccountIDs: []int64{parentID, 2}, Extra: map[string]any{openAILongContextBillingEnabledKey: true}}
				if filtered {
					input.AccountIDs = nil
					input.Filters = &AccountBulkFilter{Platform: PlatformOpenAI}
				}
				result, err := svc.BulkUpdateAccounts(context.Background(), input)
				require.NoError(t, err)
				require.True(t, repo.getByIDsCalled)
				require.ElementsMatch(t, []int64{parentID, 2}, repo.bulkUpdateIDs)
				require.Equal(t, 1, result.LongContextInheritedCount)
				require.Equal(t, 1, repo.bulkUpdateCalls)
				require.True(t, repo.lastBulkUpdate.SkipExtraForShadows)
				require.Equal(t, true, repo.lastBulkUpdate.Extra[openAILongContextBillingEnabledKey])
			})
		}
	}
}

func TestAdminServiceBulkUpdateAccounts_RequiresParentForShadowOnlyLongContextUpdate(t *testing.T) {
	parentID := int64(10)
	repo := &accountRepoStubForBulkUpdate{getByIDsAccounts: []*Account{
		{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, ParentAccountID: &parentID},
		{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeOAuth, ParentAccountID: &parentID},
	}}
	svc := &adminServiceImpl{accountRepo: repo}

	result, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		AccountIDs: []int64{1, 2},
		Extra:      map[string]any{openAILongContextBillingEnabledKey: true},
	})

	require.Nil(t, result)
	requireApplicationErrorReason(t, err, "OPENAI_LONG_CONTEXT_PARENT_REQUIRED")
	require.Zero(t, repo.bulkUpdateCalls)
}

func TestAdminServiceBulkUpdateAccounts_ShadowLongContextAllowsOtherUpdates(t *testing.T) {
	parentID := int64(10)
	repo := &accountRepoStubForBulkUpdate{getByIDsAccounts: []*Account{{
		ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, ParentAccountID: &parentID,
	}}}
	svc := &adminServiceImpl{accountRepo: repo}
	status := StatusDisabled

	result, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		AccountIDs: []int64{1},
		Status:     status,
		Extra:      map[string]any{openAILongContextBillingEnabledKey: false},
	})

	require.NoError(t, err)
	require.Equal(t, 1, result.LongContextInheritedCount)
	require.Equal(t, 1, repo.bulkUpdateCalls)
	require.True(t, repo.lastBulkUpdate.SkipExtraForShadows)
	require.NotNil(t, repo.lastBulkUpdate.Status)
	require.Equal(t, status, *repo.lastBulkUpdate.Status)
}

func TestAdminServiceBulkUpdateAccounts_ShadowLongContextRejectsOtherInheritedFields(t *testing.T) {
	parentID := int64(10)
	probeEnabled := true
	for _, tt := range []struct {
		name  string
		input *BulkUpdateAccountsInput
	}{
		{
			name: "extra",
			input: &BulkUpdateAccountsInput{
				AccountIDs: []int64{1},
				Extra: map[string]any{
					openAILongContextBillingEnabledKey: true,
					"codex_usage_updated_at":           "2026-09-05T00:00:00Z",
				},
			},
		},
		{
			name: "probe",
			input: &BulkUpdateAccountsInput{
				AccountIDs:   []int64{1},
				Extra:        map[string]any{openAILongContextBillingEnabledKey: true},
				ProbeEnabled: &probeEnabled,
			},
		},
		{
			name: "proxy_pool",
			input: &BulkUpdateAccountsInput{
				AccountIDs:      []int64{1},
				Extra:           map[string]any{openAILongContextBillingEnabledKey: true},
				ProxyPoolConfig: &AccountProxyPoolConfig{Count: 1},
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			accountType := AccountTypeOAuth
			if tt.name == "probe" {
				accountType = AccountTypeAPIKey
			}
			repo := &accountRepoStubForBulkUpdate{getByIDsAccounts: []*Account{{
				ID: 1, Platform: PlatformOpenAI, Type: accountType, ParentAccountID: &parentID,
			}}}
			svc := &adminServiceImpl{accountRepo: repo}

			result, err := svc.BulkUpdateAccounts(context.Background(), tt.input)

			require.Nil(t, result)
			requireApplicationErrorReason(t, err, "SPARK_SHADOW_EXTRA_INHERITED")
			require.Zero(t, repo.bulkUpdateCalls)
		})
	}
}

func TestAdminServiceBulkUpdateAccounts_ValidatesFilterResolvedOpenAITargets(t *testing.T) {
	repo := &accountRepoStubForBulkUpdate{
		listData:         []Account{{ID: 7}},
		listResult:       &pagination.PaginationResult{Total: 1},
		getByIDsAccounts: []*Account{{ID: 7, Platform: PlatformAnthropic, Type: AccountTypeOAuth}},
	}
	svc := &adminServiceImpl{accountRepo: repo}

	result, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		Filters: &BulkUpdateAccountFilters{Platform: PlatformOpenAI},
		Extra:   map[string]any{openAILongContextBillingEnabledKey: true},
	})

	require.Nil(t, result)
	requireApplicationErrorReason(t, err, "OPENAI_BULK_TARGET_INVALID")
	require.Equal(t, []int64{7}, repo.getByIDsIDs)
	require.Zero(t, repo.bulkUpdateCalls)
}

func TestAdminServiceBulkUpdateAccountsFilterCredentialsLoadFullTargetsForSparkShadow(t *testing.T) {
	parentID := int64(7)
	repo := &accountRepoStubForBulkUpdate{
		resolveTargets: []BulkAccountTargetRef{{ID: 42, Platform: PlatformOpenAI, Type: AccountTypeOAuth}},
		getByIDsAccounts: []*Account{{
			ID:              42,
			Platform:        PlatformOpenAI,
			Type:            AccountTypeOAuth,
			ParentAccountID: &parentID,
			QuotaDimension:  QuotaDimensionSpark,
		}},
	}
	svc := &adminServiceImpl{accountRepo: repo}

	result, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		Filters:     &AccountBulkFilter{Platform: PlatformOpenAI},
		Credentials: map[string]any{"api_key": "must-not-reach-shadow"},
	})

	require.Nil(t, result)
	require.Equal(t, http.StatusBadRequest, infraerrors.Code(err))
	require.True(t, repo.getByIDsCalled)
	require.Equal(t, []int64{42}, repo.getByIDsIDs)
	require.Empty(t, repo.bulkUpdateIDs)
}

func TestAdminServiceCreateAccountRejectsInvalidFireFlyCredentials(t *testing.T) {
	repo := &accountRepoStubForBulkUpdate{}
	svc := &adminServiceImpl{accountRepo: repo}

	account, err := svc.CreateAccount(context.Background(), &CreateAccountInput{
		Name:                 "FireFly",
		Platform:             PlatformOpenAI,
		Type:                 AccountTypeFireFly,
		Credentials:          map[string]any{"api_key": "unsupported"},
		SkipDefaultGroupBind: true,
	})

	require.Nil(t, account)
	require.Equal(t, http.StatusBadRequest, infraerrors.Code(err))
	require.Contains(t, err.Error(), "anonymous_credential_count")
}

func TestAdminServiceUpdateAccountValidatesFireFlyCredentialsWhenTypeOmitted(t *testing.T) {
	repo := &accountRepoStubForBulkUpdate{
		getByIDAccounts: map[int64]*Account{
			42: {
				ID:          42,
				Platform:    PlatformOpenAI,
				Type:        AccountTypeFireFly,
				Credentials: map[string]any{"anonymous_credential_count": int64(8)},
			},
		},
	}
	svc := &adminServiceImpl{accountRepo: repo}

	account, err := svc.UpdateAccount(context.Background(), 42, &UpdateAccountInput{
		Credentials: map[string]any{"api_key": "unsupported"},
	})

	require.Nil(t, account)
	require.Equal(t, http.StatusBadRequest, infraerrors.Code(err))
	require.Nil(t, repo.updatedAccount)
}

func TestAdminServiceUpdateAccountReplacesLegacyFireFlyCredentials(t *testing.T) {
	repo := &accountRepoStubForBulkUpdate{
		getByIDAccounts: map[int64]*Account{
			42: {
				ID:       42,
				Platform: PlatformOpenAI,
				Type:     AccountTypeFireFly,
				Credentials: map[string]any{
					"anonymous_credential_count": int64(8),
					"api_key":                    "legacy-secret",
				},
			},
		},
	}
	svc := &adminServiceImpl{accountRepo: repo}

	account, err := svc.UpdateAccount(context.Background(), 42, &UpdateAccountInput{
		Credentials: map[string]any{"anonymous_credential_count": "16"},
	})

	require.NoError(t, err)
	require.NotNil(t, account)
	require.Equal(t, map[string]any{"anonymous_credential_count": int64(16)}, account.Credentials)
	require.Equal(t, account, repo.updatedAccount)
}

func TestAdminServiceBulkUpdateAccountsRejectsInvalidFireFlyCredentials(t *testing.T) {
	repo := &accountRepoStubForBulkUpdate{
		getByIDsAccounts: []*Account{{
			ID:       42,
			Platform: PlatformOpenAI,
			Type:     AccountTypeFireFly,
		}},
	}
	svc := &adminServiceImpl{accountRepo: repo}

	result, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		AccountIDs:  []int64{42},
		Credentials: map[string]any{"api_key": "unsupported"},
	})

	require.Nil(t, result)
	require.Equal(t, http.StatusBadRequest, infraerrors.Code(err))
	require.Empty(t, repo.bulkUpdateIDs)
}

func TestAdminServiceBulkUpdateAccountsNormalizesFireFlyCredentials(t *testing.T) {
	repo := &accountRepoStubForBulkUpdate{
		getByIDsAccounts: []*Account{{
			ID:       42,
			Platform: PlatformOpenAI,
			Type:     AccountTypeFireFly,
		}},
	}
	svc := &adminServiceImpl{accountRepo: repo}

	result, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		AccountIDs:  []int64{42},
		Credentials: map[string]any{"anonymous_credential_count": "24"},
	})

	require.NoError(t, err)
	require.Equal(t, 1, result.Success)
	require.Equal(t, map[string]any{"anonymous_credential_count": int64(24)}, repo.bulkUpdatePayload.Credentials)
	require.True(t, repo.bulkUpdatePayload.ReplaceCredentials)
}

func TestAdminServiceBulkUpdateAccountsRejectsMixedFireFlyCredentialTargets(t *testing.T) {
	repo := &accountRepoStubForBulkUpdate{
		getByIDsAccounts: []*Account{
			{ID: 42, Platform: PlatformOpenAI, Type: AccountTypeFireFly},
			{ID: 43, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
		},
	}
	svc := &adminServiceImpl{accountRepo: repo}

	result, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		AccountIDs:  []int64{42, 43},
		Credentials: map[string]any{"anonymous_credential_count": "24"},
	})

	require.Nil(t, result)
	require.Equal(t, http.StatusBadRequest, infraerrors.Code(err))
	require.Contains(t, err.Error(), "cannot include non-firefly accounts")
	require.Empty(t, repo.bulkUpdateIDs)
}
