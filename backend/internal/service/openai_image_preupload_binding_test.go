package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestOpenAIImagePreuploadBinding(t *testing.T) {
	ctx := context.Background()
	owner := "user:1"
	groupID := int64(42)

	t.Run("no imgref returns nil", func(t *testing.T) {
		svc := newOpenAIImagePreuploadBindingTestService(nil, nil)
		binding, err := svc.BindOpenAIImagePreuploads(ctx, owner, &OpenAIImageTask{Model: "gpt-image-2", Prompt: "draw"})
		require.NoError(t, err)
		require.Nil(t, binding)
	})

	t.Run("redis missing returns gone", func(t *testing.T) {
		svc := newOpenAIImagePreuploadBindingTestService(&openAIImagePreuploadBindingStoreStub{err: ErrOpenAIImagePreuploadNotFound}, nil)
		binding, err := svc.BindOpenAIImagePreuploads(ctx, owner, newOpenAIImagePreuploadBindingTask("imgref_missing"))
		require.Nil(t, binding)
		require.Error(t, err)
		require.Equal(t, OpenAIImagePreuploadErrorMissing, OpenAIImagePreuploadErrorKindOf(err))
		require.Equal(t, 410, OpenAIImagePreuploadHTTPStatus(err))
	})

	t.Run("redis error returns service unavailable", func(t *testing.T) {
		svc := newOpenAIImagePreuploadBindingTestService(&openAIImagePreuploadBindingStoreStub{err: errors.New("redis down")}, nil)
		binding, err := svc.BindOpenAIImagePreuploads(ctx, owner, newOpenAIImagePreuploadBindingTask("imgref_redis"))
		require.Nil(t, binding)
		require.Error(t, err)
		require.Equal(t, OpenAIImagePreuploadErrorStoreUnavailable, OpenAIImagePreuploadErrorKindOf(err))
		require.Equal(t, 503, OpenAIImagePreuploadHTTPStatus(err))
	})

	t.Run("owner mismatch returns forbidden", func(t *testing.T) {
		store := newOpenAIImagePreuploadBindingStoreWithFiles(openAIImagePreuploadBindingFile("imgref_owner", "user:2", "101", OpenAIImagePreuploadStatusReady))
		svc := newOpenAIImagePreuploadBindingTestService(store, map[int64]*Account{101: newOpenAIImagePreuploadBindingBackendAccount(101, groupID, true)})
		binding, err := svc.BindOpenAIImagePreuploads(ctx, owner, newOpenAIImagePreuploadBindingTask("imgref_owner"))
		require.Nil(t, binding)
		require.Error(t, err)
		require.Equal(t, OpenAIImagePreuploadErrorForbidden, OpenAIImagePreuploadErrorKindOf(err))
		require.Equal(t, 403, OpenAIImagePreuploadHTTPStatus(err))
	})

	t.Run("uploading returns conflict", func(t *testing.T) {
		store := newOpenAIImagePreuploadBindingStoreWithFiles(openAIImagePreuploadBindingFile("imgref_uploading", owner, "101", OpenAIImagePreuploadStatusUploading))
		svc := newOpenAIImagePreuploadBindingTestService(store, map[int64]*Account{101: newOpenAIImagePreuploadBindingBackendAccount(101, groupID, true)})
		binding, err := svc.BindOpenAIImagePreuploads(ctx, owner, newOpenAIImagePreuploadBindingTask("imgref_uploading"))
		require.Nil(t, binding)
		require.Error(t, err)
		require.Equal(t, OpenAIImagePreuploadErrorUploading, OpenAIImagePreuploadErrorKindOf(err))
		require.Equal(t, 409, OpenAIImagePreuploadHTTPStatus(err))
	})

	t.Run("failed returns conflict", func(t *testing.T) {
		store := newOpenAIImagePreuploadBindingStoreWithFiles(openAIImagePreuploadBindingFile("imgref_failed", owner, "101", OpenAIImagePreuploadStatusFailed))
		svc := newOpenAIImagePreuploadBindingTestService(store, map[int64]*Account{101: newOpenAIImagePreuploadBindingBackendAccount(101, groupID, true)})
		binding, err := svc.BindOpenAIImagePreuploads(ctx, owner, newOpenAIImagePreuploadBindingTask("imgref_failed"))
		require.Nil(t, binding)
		require.Error(t, err)
		require.Equal(t, OpenAIImagePreuploadErrorFailed, OpenAIImagePreuploadErrorKindOf(err))
		require.Equal(t, 409, OpenAIImagePreuploadHTTPStatus(err))
	})

	t.Run("multiple refs bound to different accounts return conflict", func(t *testing.T) {
		store := newOpenAIImagePreuploadBindingStoreWithFiles(
			openAIImagePreuploadBindingFile("imgref_first", owner, "101", OpenAIImagePreuploadStatusReady),
			openAIImagePreuploadBindingFile("imgref_second", owner, "102", OpenAIImagePreuploadStatusReady),
		)
		svc := newOpenAIImagePreuploadBindingTestService(store, map[int64]*Account{
			101: newOpenAIImagePreuploadBindingBackendAccount(101, groupID, true),
			102: newOpenAIImagePreuploadBindingBackendAccount(102, groupID, true),
		})
		binding, err := svc.BindOpenAIImagePreuploads(ctx, owner, &OpenAIImageTask{
			Model:           "gpt-image-2",
			Prompt:          "edit",
			referenceInputs: []openAIReferenceInput{{FieldName: "image", RefID: "imgref_first"}, {FieldName: "image", RefID: "imgref_second"}},
		})
		require.Nil(t, binding)
		require.Error(t, err)
		require.Equal(t, 409, OpenAIImagePreuploadHTTPStatus(err))
	})

	t.Run("backend disabled bound account returns conflict", func(t *testing.T) {
		store := newOpenAIImagePreuploadBindingStoreWithFiles(openAIImagePreuploadBindingFile("imgref_disabled", owner, "101", OpenAIImagePreuploadStatusReady))
		svc := newOpenAIImagePreuploadBindingTestService(store, map[int64]*Account{101: newOpenAIImagePreuploadBindingBackendAccount(101, groupID, false)})
		binding, err := svc.BindOpenAIImagePreuploads(ctx, owner, newOpenAIImagePreuploadBindingTask("imgref_disabled"))
		require.Nil(t, binding)
		require.Error(t, err)
		require.Equal(t, 409, OpenAIImagePreuploadHTTPStatus(err))
	})

	t.Run("require privacy set rejects forced bound account without privacy", func(t *testing.T) {
		account := newOpenAIImagePreuploadBindingBackendAccount(101, groupID, true)
		account.Groups = []*Group{{ID: groupID, Name: "privacy-required", RequirePrivacySet: true}}
		svc := newOpenAIImagePreuploadBindingTestService(nil, map[int64]*Account{101: account})

		selection, decision, err := svc.SelectForcedOpenAIImageAccount(ctx, &groupID, 101)

		require.Nil(t, selection)
		require.ErrorIs(t, err, ErrNoAvailableAccounts)
		require.Equal(t, "forced_account_unavailable", decision.FailureReason)
		require.Contains(t, decision.FailureDetail, "privacy")
		var selectionErr *OpenAIAccountSelectionError
		require.ErrorAs(t, err, &selectionErr)
		require.Equal(t, decision.FailureReason, selectionErr.Reason)
		require.Equal(t, decision.FailureDetail, selectionErr.Detail)
	})

	t.Run("busy forced bound account returns wait plan", func(t *testing.T) {
		account := newOpenAIImagePreuploadBindingBackendAccount(101, groupID, true)
		svc := newOpenAIImagePreuploadBindingTestService(nil, map[int64]*Account{101: account})
		svc.concurrencyService = NewConcurrencyService(schedulerTestConcurrencyCache{acquireResults: map[int64]bool{101: false}})
		svc.cfg = &config.Config{}
		svc.cfg.Gateway.Scheduling.FallbackWaitTimeout = 7 * time.Second
		svc.cfg.Gateway.Scheduling.FallbackMaxWaiting = 11

		selection, decision, err := svc.SelectForcedOpenAIImageAccount(ctx, &groupID, 101)

		require.NoError(t, err)
		require.NotNil(t, selection)
		require.NotNil(t, selection.Account)
		require.Equal(t, int64(101), selection.Account.ID)
		require.False(t, selection.Acquired)
		require.NotNil(t, selection.WaitPlan)
		require.Equal(t, int64(101), selection.WaitPlan.AccountID)
		require.Equal(t, 1, selection.WaitPlan.MaxConcurrency)
		require.Equal(t, 7*time.Second, selection.WaitPlan.Timeout)
		require.Equal(t, 11, selection.WaitPlan.MaxWaiting)
		require.Empty(t, decision.FailureReason)
	})

	t.Run("forced bound account preserves fresh DB object", func(t *testing.T) {
		stale := newOpenAIImagePreuploadBindingBackendAccount(102, groupID, true)
		stale.Concurrency = 1
		stale.Credentials = map[string]any{"access_token": "snapshot-stale"}
		fresh := *stale
		fresh.Concurrency = 6
		fresh.Credentials = map[string]any{"access_token": "db-fresh"}
		repo := stubOpenAIAccountRepo{accounts: []Account{fresh}}
		snapshotCache := &openAISnapshotCacheStub{accountsByID: map[int64]*Account{stale.ID: stale}}
		acquiredMaxConcurrency := 0
		svc := &OpenAIGatewayService{
			accountRepo: repo,
			cfg:         &config.Config{},
			concurrencyService: NewConcurrencyService(stubConcurrencyCache{acquireAccountSlotFn: func(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
				acquiredMaxConcurrency = maxConcurrency
				return true, nil
			}}),
			schedulerSnapshot: NewSchedulerSnapshotService(snapshotCache, nil, repo, nil, nil),
		}

		selection, decision, err := svc.SelectForcedOpenAIImageAccount(ctx, &groupID, stale.ID)

		require.NoError(t, err)
		require.NotNil(t, selection)
		require.NotNil(t, selection.Account)
		require.True(t, selection.Acquired)
		require.Equal(t, "db-fresh", selection.Account.GetCredential("access_token"))
		require.Equal(t, 6, selection.Account.Concurrency)
		require.Equal(t, 6, acquiredMaxConcurrency)
		require.Empty(t, decision.FailureReason)
	})

	t.Run("missing or unavailable bound account error is client safe", func(t *testing.T) {
		const upstreamFileID = "file-secret-upstream-123"
		for _, tt := range []struct {
			name       string
			repo       *openAIImagePreuploadBindingAccountRepoStub
			wantStatus int
		}{
			{
				name:       "nil account without repo error",
				repo:       &openAIImagePreuploadBindingAccountRepoStub{returnNilForMissing: true},
				wantStatus: 409,
			},
			{
				name:       "repo error contains internal ids",
				repo:       &openAIImagePreuploadBindingAccountRepoStub{missingErr: errors.New("account 123 not found for upstream file file-secret-upstream-123")},
				wantStatus: 409,
			},
		} {
			t.Run(tt.name, func(t *testing.T) {
				file := openAIImagePreuploadBindingFile("imgref_missing_account", owner, "123", OpenAIImagePreuploadStatusReady)
				file.UpstreamFileID = upstreamFileID
				store := newOpenAIImagePreuploadBindingStoreWithFiles(file)
				svc := &OpenAIGatewayService{cache: store, accountRepo: tt.repo}

				binding, err := svc.BindOpenAIImagePreuploads(ctx, owner, newOpenAIImagePreuploadBindingTask("imgref_missing_account"))

				require.Nil(t, binding)
				require.Error(t, err)
				require.Equal(t, tt.wantStatus, OpenAIImagePreuploadHTTPStatus(err))
				clientMessage := err.Error()
				require.NotContains(t, clientMessage, "123")
				require.NotContains(t, clientMessage, upstreamFileID)
				require.NotContains(t, clientMessage, "account 123")
			})
		}
	})

	t.Run("future rate limit reset is ignored for backend image binding", func(t *testing.T) {
		store := newOpenAIImagePreuploadBindingStoreWithFiles(openAIImagePreuploadBindingFile("imgref_ready", owner, "101", OpenAIImagePreuploadStatusReady))
		account := newOpenAIImagePreuploadBindingBackendAccount(101, groupID, true)
		resetAt := time.Now().Add(time.Hour)
		account.RateLimitResetAt = &resetAt
		svc := newOpenAIImagePreuploadBindingTestService(store, map[int64]*Account{101: account})
		binding, err := svc.BindOpenAIImagePreuploads(ctx, owner, newOpenAIImagePreuploadBindingTask("imgref_ready", groupID))
		require.NoError(t, err)
		require.NotNil(t, binding)
		require.Equal(t, int64(101), binding.AccountID)
		require.Equal(t, "file-imgref_ready", binding.FilesByRefID["imgref_ready"].FileID)
	})
}

func TestOpenAIImagePreuploadBindingSizeTier(t *testing.T) {
	groupID := int64(42)
	for _, tc := range []struct {
		name, size string
		tiers      []string
		rejected   bool
	}{
		{name: "4K_rejected", size: "4K", tiers: []string{"1K"}, rejected: true},
		{name: "4K_pixels_rejected", size: "3840x2160", tiers: []string{"1K"}, rejected: true},
		{name: "4K_matching", size: "4K", tiers: []string{"4K"}},
		{name: "4K_unrestricted", size: "4K"},
		{name: "auto_keeps_1K_binding", size: "auto", tiers: []string{"1K"}},
		{name: "unspecified_keeps_1K_binding", tiers: []string{"1K"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := newOpenAIImagePreuploadBindingBackendAccount(101, groupID, true)
			account.Extra[AccountExtraOpenAIImageSizeTiers] = tc.tiers
			store := newOpenAIImagePreuploadBindingStoreWithFiles(openAIImagePreuploadBindingFile("imgref_size", "user:1", "101", OpenAIImagePreuploadStatusReady))
			svc := newOpenAIImagePreuploadBindingTestService(store, map[int64]*Account{account.ID: account})
			svc.cfg = &config.Config{}
			svc.concurrencyService = NewConcurrencyService(schedulerTestConcurrencyCache{acquireResults: map[int64]bool{account.ID: false}})
			task := newOpenAIImagePreuploadBindingTask("imgref_size", groupID)
			task.Size = tc.size
			task.normalize()
			binding, err := svc.BindOpenAIImagePreuploads(context.Background(), "user:1", task)
			if tc.rejected {
				require.Error(t, err)
				require.Nil(t, binding)
				require.Equal(t, 409, OpenAIImagePreuploadHTTPStatus(err))
			} else {
				require.NoError(t, err)
				require.NotNil(t, binding)
				require.Equal(t, account.ID, binding.AccountID)
				require.Equal(t, "file-imgref_size", binding.FilesByRefID["imgref_size"].FileID)
			}
			ctx := WithOpenAIImageSizeRouting(context.Background(), tc.size)
			selection, decision, err := svc.SelectForcedOpenAIImageAccount(ctx, &groupID, account.ID)
			if tc.rejected {
				require.ErrorIs(t, err, ErrNoAvailableAccounts)
				require.Nil(t, selection)
				require.Contains(t, decision.FailureDetail, openAIImageSizeTierUnsupportedReason)
			} else {
				require.NoError(t, err)
				require.NotNil(t, selection)
				require.Equal(t, account.ID, selection.Account.ID)
				require.NotNil(t, selection.WaitPlan)
				require.NoError(t, selection.WaitPlan.ValidateAccountForWait(context.Background()))
			}
		})
	}
}

func TestOpenAIImagePreuploadForcedAccountUsesOriginalSizeAndFreshTiers(t *testing.T) {
	groupID := int64(42)
	stale := newOpenAIImagePreuploadBindingBackendAccount(101, groupID, true)
	stale.Extra[AccountExtraOpenAIImageSizeTiers] = []string{"4K"}
	fresh := newOpenAIImagePreuploadBindingBackendAccount(101, groupID, true)
	fresh.Extra[AccountExtraOpenAIImageSizeTiers] = []string{"1K"}
	repo := stubOpenAIAccountRepo{accounts: []Account{*fresh}}
	svc := &OpenAIGatewayService{
		accountRepo: repo,
		schedulerSnapshot: NewSchedulerSnapshotService(&openAISnapshotCacheStub{
			accountsByID: map[int64]*Account{stale.ID: stale},
		}, nil, repo, nil, nil),
	}
	originalSize := "3840x2160"
	task := &OpenAIImageTask{Size: "auto", originalSize: &originalSize}
	ctx := WithOpenAIImageSizeRouting(context.Background(), "auto")
	ctx = context.WithValue(ctx, openAIImageSchedulingContextKey{}, &OpenAIImageSchedulingRequirements{Task: task})
	selection, decision, err := svc.SelectForcedOpenAIImageAccount(ctx, &groupID, stale.ID)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Nil(t, selection)
	require.Contains(t, decision.FailureDetail, openAIImageSizeTierUnsupportedReason)
}

func TestOpenAIImagePreuploadSizeWaitValidator(t *testing.T) {
	groupID := int64(42)
	for _, size := range []string{"4K", "auto", ""} {
		t.Run("size="+size, func(t *testing.T) {
			account := newOpenAIImagePreuploadBindingBackendAccount(101, groupID, true)
			account.Extra[AccountExtraOpenAIImageSizeTiers] = []string{"4K"}
			svc := newOpenAIImagePreuploadBindingTestService(nil, map[int64]*Account{account.ID: account})
			svc.cfg = &config.Config{}
			svc.concurrencyService = NewConcurrencyService(schedulerTestConcurrencyCache{acquireResults: map[int64]bool{account.ID: false}})
			ctx := WithOpenAIImageSizeRouting(context.Background(), size)
			selection, _, err := svc.SelectForcedOpenAIImageAccount(ctx, &groupID, account.ID)
			require.NoError(t, err)
			require.NotNil(t, selection)
			require.NotNil(t, selection.WaitPlan)
			require.NotNil(t, selection.WaitPlan.ValidateAccountForWait)
			require.NoError(t, selection.WaitPlan.ValidateAccountForWait(context.Background()))
			account.Extra[AccountExtraOpenAIImageSizeTiers] = []string{"1K"}
			err = selection.WaitPlan.ValidateAccountForWait(context.Background())
			if size == "4K" {
				var invalid *AccountWaitPlanInvalidError
				require.ErrorAs(t, err, &invalid)
				require.Equal(t, AccountWaitPlanInvalidUnschedulable, invalid.Reason)
			} else {
				require.NoError(t, err)
			}
			account.Extra[AccountExtraOpenAIImageSizeTiers] = []string{"4K"}
			account.Extra[openAIOAuthWebBackendEnabledExtraKey] = false
			require.Error(t, selection.WaitPlan.ValidateAccountForWait(context.Background()))
		})
	}
}

func newOpenAIImagePreuploadBindingTask(refID string, groupIDs ...int64) *OpenAIImageTask {
	task := &OpenAIImageTask{
		Model:           "gpt-image-2",
		Prompt:          "edit",
		referenceInputs: []openAIReferenceInput{{FieldName: "image", RefID: refID}},
	}
	if len(groupIDs) > 0 {
		groupID := groupIDs[0]
		task.SetOpenAIImagePreuploadGroupID(&groupID)
	}
	return task
}

func newOpenAIImagePreuploadBindingTestService(store *openAIImagePreuploadBindingStoreStub, accounts map[int64]*Account) *OpenAIGatewayService {
	return &OpenAIGatewayService{
		cache:       store,
		accountRepo: &openAIImagePreuploadBindingAccountRepoStub{accounts: accounts},
	}
}

func newOpenAIImagePreuploadBindingBackendAccount(id int64, groupID int64, backendEnabled bool) *Account {
	extra := map[string]any{}
	if backendEnabled {
		extra[openAIOAuthWebBackendEnabledExtraKey] = true
	}
	return &Account{
		ID:          id,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"access_token": "token", "plan_type": "free"},
		Extra:       extra,
	}
}

func openAIImagePreuploadBindingFile(refID string, owner string, account string, status string) OpenAIImagePreuploadFile {
	return OpenAIImagePreuploadFile{
		RefID:          refID,
		Owner:          owner,
		Account:        account,
		UpstreamFileID: "file-" + refID,
		Metadata: map[string]any{
			"field_name": "image",
			"filename":   refID + ".png",
			"mime_type":  "image/png",
			"size_bytes": 123,
			"width":      10,
			"height":     20,
		},
		Status:  status,
		Expires: time.Now().Add(time.Hour),
	}
}

type openAIImagePreuploadBindingStoreStub struct {
	files map[string]OpenAIImagePreuploadFile
	err   error
}

func newOpenAIImagePreuploadBindingStoreWithFiles(files ...OpenAIImagePreuploadFile) *openAIImagePreuploadBindingStoreStub {
	store := &openAIImagePreuploadBindingStoreStub{files: make(map[string]OpenAIImagePreuploadFile, len(files))}
	for _, file := range files {
		store.files[file.RefID] = file
	}
	return store
}

func (s *openAIImagePreuploadBindingStoreStub) StoreUploading(context.Context, OpenAIImagePreuploadSession, []OpenAIImagePreuploadFile, time.Duration) error {
	panic("unexpected StoreUploading call")
}

func (s *openAIImagePreuploadBindingStoreStub) StoreReady(context.Context, string, []OpenAIImagePreuploadUploadedFile, time.Duration) error {
	panic("unexpected StoreReady call")
}

func (s *openAIImagePreuploadBindingStoreStub) StoreFailed(context.Context, string, string, time.Duration) error {
	panic("unexpected StoreFailed call")
}

func (s *openAIImagePreuploadBindingStoreStub) GetSessionAccountID(context.Context, int64, string) (int64, error) {
	return 0, errors.New("sticky session not found")
}

func (s *openAIImagePreuploadBindingStoreStub) SetSessionAccountID(context.Context, int64, string, int64, time.Duration) error {
	return nil
}

func (s *openAIImagePreuploadBindingStoreStub) RefreshSessionTTL(context.Context, int64, string, time.Duration) error {
	return nil
}

func (s *openAIImagePreuploadBindingStoreStub) DeleteSessionAccountID(context.Context, int64, string) error {
	return nil
}

func (s *openAIImagePreuploadBindingStoreStub) SetGrokVideoPendingBilling(context.Context, string, []byte, time.Duration) error {
	return nil
}

func (s *openAIImagePreuploadBindingStoreStub) GetGrokVideoPendingBilling(context.Context, string) ([]byte, error) {
	return nil, nil
}

func (s *openAIImagePreuploadBindingStoreStub) ClaimGrokVideoBilled(context.Context, string, time.Duration) (bool, error) {
	return true, nil
}

func (s *openAIImagePreuploadBindingStoreStub) ReleaseGrokVideoBilled(context.Context, string) error {
	return nil
}

func (s *openAIImagePreuploadBindingStoreStub) SetReasoningContent(context.Context, string, string, time.Duration) error {
	return nil
}

func (s *openAIImagePreuploadBindingStoreStub) GetReasoningContent(context.Context, string) (string, error) {
	return "", ErrReasoningContentNotFound
}

func (s *openAIImagePreuploadBindingStoreStub) GetFilesByRefIDs(_ context.Context, refIDs []string) ([]OpenAIImagePreuploadFile, error) {
	if s.err != nil {
		return nil, s.err
	}
	files := make([]OpenAIImagePreuploadFile, 0, len(refIDs))
	for _, refID := range refIDs {
		file, ok := s.files[refID]
		if !ok {
			return nil, ErrOpenAIImagePreuploadNotFound
		}
		files = append(files, file)
	}
	return files, nil
}

type openAIImagePreuploadBindingAccountRepoStub struct {
	AccountRepository
	accounts            map[int64]*Account
	missingErr          error
	returnNilForMissing bool
}

func (s *openAIImagePreuploadBindingAccountRepoStub) GetByID(_ context.Context, id int64) (*Account, error) {
	account := s.accounts[id]
	if account == nil {
		if s.returnNilForMissing {
			return nil, nil
		}
		if s.missingErr != nil {
			return nil, s.missingErr
		}
		return nil, errors.New("account not found")
	}
	copyAccount := *account
	copyAccount.GroupIDs = append([]int64(nil), account.GroupIDs...)
	copyAccount.Credentials = cloneOpenAIImagePreuploadBindingMap(account.Credentials)
	copyAccount.Extra = cloneOpenAIImagePreuploadBindingMap(account.Extra)
	return &copyAccount, nil
}

func cloneOpenAIImagePreuploadBindingMap(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	dst := make(map[string]any, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}
