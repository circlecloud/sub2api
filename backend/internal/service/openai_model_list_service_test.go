package service

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

func TestOpenAIModelListServiceSearchCandidatesFiltersPagesAndQueries(t *testing.T) {
	ctx := context.Background()

	t.Run("free filters limits and excludes invalid accounts", func(t *testing.T) {
		webAccount := openAIModelListServiceAccount(13, "Web", "web@example.com", StatusActive, AccountTypeWeb, "free", true)
		webAccount.Extra = map[string]any{openAIOAuthWebBackendEnabledExtraKey: true}
		adminSvc := &openAIModelListAdminStub{accounts: []Account{
			openAIModelListServiceAccount(1, "Free One", "one@example.com", StatusActive, AccountTypeOAuth, "free", true),
			openAIModelListServiceAccount(2, "Free Two", "two@example.com", StatusActive, AccountTypeOAuth, "free", true),
			openAIModelListServiceAccount(3, "Free Three", "three@example.com", StatusActive, AccountTypeOAuth, "free", true),
			openAIModelListServiceAccount(4, "Free Four", "four@example.com", StatusActive, AccountTypeOAuth, "free", true),
			openAIModelListServiceAccount(5, "Free Five", "five@example.com", StatusActive, AccountTypeOAuth, "free", true),
			openAIModelListServiceAccount(6, "Free Six", "six@example.com", StatusActive, AccountTypeOAuth, "free", true),
			openAIModelListServiceAccount(7, "Paid", "paid@example.com", StatusActive, AccountTypeOAuth, "plus", true),
			openAIModelListServiceAccount(8, "Disabled", "disabled@example.com", "inactive", AccountTypeOAuth, "free", true),
			openAIModelListServiceAccount(9, "API Key", "apikey@example.com", StatusActive, AccountTypeAPIKey, "free", true),
			{ID: 11, Name: "Anthropic", Platform: PlatformAnthropic, Type: AccountTypeOAuth, Status: StatusActive, Credentials: map[string]any{"access_token": "token", "plan_type": "free", "email": "anthropic@example.com"}},
			openAIModelListServiceAccount(12, "No Token", "notoken@example.com", StatusActive, AccountTypeOAuth, "free", false),
			webAccount,
		}}
		svc := NewOpenAIModelListService(adminSvc, newKiroTestSettingService(newKiroTestSettingRepo()), nil)

		items, err := svc.SearchCandidates(ctx, "free", "")

		require.NoError(t, err)
		require.Equal(t, []int64{1, 2, 3, 4, 5}, openAIModelListServiceCandidateIDs(items))
	})

	t.Run("paid includes unknown plan and filters by email", func(t *testing.T) {
		adminSvc := &openAIModelListAdminStub{accounts: []Account{
			openAIModelListServiceAccount(20, "Paid One", "one@example.com", StatusActive, AccountTypeOAuth, "plus", true),
			openAIModelListServiceAccount(21, "Unknown", "unknown@example.com", StatusActive, AccountTypeOAuth, "", true),
			openAIModelListServiceAccount(22, "Free", "free@example.com", StatusActive, AccountTypeOAuth, "free", true),
		}}
		svc := NewOpenAIModelListService(adminSvc, newKiroTestSettingService(newKiroTestSettingRepo()), nil)

		items, err := svc.SearchCandidates(ctx, "paid", "unknown@example")

		require.NoError(t, err)
		require.Equal(t, []int64{21}, openAIModelListServiceCandidateIDs(items))
	})

	t.Run("filters by name and scans past twenty pages", func(t *testing.T) {
		adminSvc := &openAIModelListAdminStub{paginate: true}
		for id := int64(1); id <= openAIModelListAccountSearchPageSize*20; id++ {
			adminSvc.accounts = append(adminSvc.accounts, openAIModelListServiceAccount(id, "No Token", "notoken@example.com", StatusActive, AccountTypeOAuth, "free", false))
		}
		adminSvc.accounts = append(adminSvc.accounts, openAIModelListServiceAccount(1001, "Needle Free", "needle@example.com", StatusActive, AccountTypeOAuth, "free", true))
		svc := NewOpenAIModelListService(adminSvc, newKiroTestSettingService(newKiroTestSettingRepo()), nil)

		items, err := svc.SearchCandidates(ctx, "free", "needle")

		require.NoError(t, err)
		require.Equal(t, []int64{1001}, openAIModelListServiceCandidateIDs(items))
		require.Greater(t, adminSvc.listCalls, 20)
	})

	t.Run("paid includes team account when image routing is enabled", func(t *testing.T) {
		teamAccount := openAIModelListServiceAccount(30, "Team", "team@example.com", StatusActive, AccountTypeOAuth, "team", true)
		teamAccount.Extra = map[string]any{openAIOAuthWebBackendEnabledExtraKey: true}
		adminSvc := &openAIModelListAdminStub{accounts: []Account{
			teamAccount,
			openAIModelListServiceAccount(31, "Free", "free@example.com", StatusActive, AccountTypeOAuth, "free", true),
		}}
		svc := NewOpenAIModelListService(adminSvc, newKiroTestSettingService(newKiroTestSettingRepo()), nil)

		items, err := svc.SearchCandidates(ctx, "paid", "team@example")

		require.NoError(t, err)
		require.Equal(t, []int64{30}, openAIModelListServiceCandidateIDs(items))
	})
}

func TestOpenAIModelListServiceSync(t *testing.T) {
	ctx := context.Background()

	t.Run("free success updates only free list", func(t *testing.T) {
		repo := newKiroTestSettingRepo()
		repo.data[SettingKeyOpenAIFreeModelIDs] = `["free-existing"]`
		repo.data[SettingKeyOpenAIPaidModelIDs] = `["paid-existing"]`
		settingSvc := NewSettingService(repo, &config.Config{})
		adminSvc := &openAIModelListAdminStub{accounts: []Account{openAIModelListServiceAccount(51, "Free Sync", "free-sync@example.com", StatusActive, AccountTypeOAuth, "free", true)}}
		svc := NewOpenAIModelListService(adminSvc, settingSvc, &openAIModelListFetcherServiceStub{models: []string{" gpt-free-a ", "gpt-free-a", "", "gpt-free-b"}})

		settings, err := svc.Sync(ctx, "free", 51)

		require.NoError(t, err)
		require.Equal(t, []string{"gpt-free-a", "gpt-free-b"}, settings.FreeModelIDs)
		require.Equal(t, []string{"paid-existing"}, settings.PaidModelIDs)
		require.JSONEq(t, `["gpt-free-a","gpt-free-b"]`, repo.data[SettingKeyOpenAIFreeModelIDs])
		require.JSONEq(t, `["paid-existing"]`, repo.data[SettingKeyOpenAIPaidModelIDs])
	})

	t.Run("paid success updates only paid list", func(t *testing.T) {
		repo := newKiroTestSettingRepo()
		repo.data[SettingKeyOpenAIFreeModelIDs] = `["free-existing"]`
		repo.data[SettingKeyOpenAIPaidModelIDs] = `["paid-existing"]`
		settingSvc := NewSettingService(repo, &config.Config{})
		adminSvc := &openAIModelListAdminStub{accounts: []Account{openAIModelListServiceAccount(61, "Paid Sync", "paid-sync@example.com", StatusActive, AccountTypeOAuth, "plus", true)}}
		svc := NewOpenAIModelListService(adminSvc, settingSvc, &openAIModelListFetcherServiceStub{models: []string{"gpt-paid-a", " gpt-paid-b ", "gpt-paid-a"}})

		settings, err := svc.Sync(ctx, "paid", 61)

		require.NoError(t, err)
		require.Equal(t, []string{"free-existing"}, settings.FreeModelIDs)
		require.Equal(t, []string{"gpt-paid-a", "gpt-paid-b"}, settings.PaidModelIDs)
		require.JSONEq(t, `["free-existing"]`, repo.data[SettingKeyOpenAIFreeModelIDs])
		require.JSONEq(t, `["gpt-paid-a","gpt-paid-b"]`, repo.data[SettingKeyOpenAIPaidModelIDs])
	})

	t.Run("tier mismatch does not fetch or save", func(t *testing.T) {
		repo := newKiroTestSettingRepo()
		repo.data[SettingKeyOpenAIFreeModelIDs] = `["free-existing"]`
		repo.data[SettingKeyOpenAIPaidModelIDs] = `["paid-existing"]`
		fetcher := &openAIModelListFetcherServiceStub{models: []string{"should-not-fetch"}}
		adminSvc := &openAIModelListAdminStub{accounts: []Account{openAIModelListServiceAccount(71, "Paid Sync", "paid-sync@example.com", StatusActive, AccountTypeOAuth, "plus", true)}}
		svc := NewOpenAIModelListService(adminSvc, NewSettingService(repo, &config.Config{}), fetcher)

		_, err := svc.Sync(ctx, "free", 71)

		require.ErrorContains(t, err, "not a valid OpenAI free")
		require.False(t, fetcher.called)
		require.JSONEq(t, `["free-existing"]`, repo.data[SettingKeyOpenAIFreeModelIDs])
		require.JSONEq(t, `["paid-existing"]`, repo.data[SettingKeyOpenAIPaidModelIDs])
	})

	t.Run("empty upstream result does not save", func(t *testing.T) {
		repo := newKiroTestSettingRepo()
		repo.data[SettingKeyOpenAIFreeModelIDs] = `["free-existing"]`
		repo.data[SettingKeyOpenAIPaidModelIDs] = `["paid-existing"]`
		adminSvc := &openAIModelListAdminStub{accounts: []Account{openAIModelListServiceAccount(81, "Free Sync", "free-sync@example.com", StatusActive, AccountTypeOAuth, "free", true)}}
		svc := NewOpenAIModelListService(adminSvc, NewSettingService(repo, &config.Config{}), &openAIModelListFetcherServiceStub{models: []string{" ", ""}})

		_, err := svc.Sync(ctx, "free", 81)

		require.ErrorContains(t, err, "empty")
		require.Equal(t, http.StatusBadRequest, infraerrors.Code(err))
		require.JSONEq(t, `["free-existing"]`, repo.data[SettingKeyOpenAIFreeModelIDs])
		require.JSONEq(t, `["paid-existing"]`, repo.data[SettingKeyOpenAIPaidModelIDs])
	})

	t.Run("persist failure is not reported as bad request", func(t *testing.T) {
		repo := &openAIModelListFailingSetRepo{
			kiroTestSettingRepo: newKiroTestSettingRepo(),
			err:                 errors.New("database unavailable"),
		}
		repo.data[SettingKeyOpenAIFreeModelIDs] = `["free-existing"]`
		repo.data[SettingKeyOpenAIPaidModelIDs] = `["paid-existing"]`
		adminSvc := &openAIModelListAdminStub{accounts: []Account{openAIModelListServiceAccount(91, "Free Sync", "free-sync@example.com", StatusActive, AccountTypeOAuth, "free", true)}}
		svc := NewOpenAIModelListService(adminSvc, NewSettingService(repo, &config.Config{}), &openAIModelListFetcherServiceStub{models: []string{"gpt-free-new"}})

		_, err := svc.Sync(ctx, "free", 91)

		require.ErrorContains(t, err, "persist openai model list settings")
		require.NotEqual(t, http.StatusBadRequest, infraerrors.Code(err))
		require.Equal(t, http.StatusInternalServerError, infraerrors.Code(err))
		require.JSONEq(t, `["free-existing"]`, repo.data[SettingKeyOpenAIFreeModelIDs])
		require.JSONEq(t, `["paid-existing"]`, repo.data[SettingKeyOpenAIPaidModelIDs])
	})
}

type openAIModelListFailingSetRepo struct {
	*kiroTestSettingRepo
	err error
}

func (r *openAIModelListFailingSetRepo) SetMultiple(context.Context, map[string]string) error {
	return r.err
}

type openAIModelListAdminStub struct {
	accounts  []Account
	paginate  bool
	listCalls int
}

func (s *openAIModelListAdminStub) ListAccounts(_ context.Context, page, pageSize int, filters AccountListFilters, _, _ string) ([]Account, int64, error) {
	s.listCalls++
	filtered := make([]Account, 0, len(s.accounts))
	for _, account := range s.accounts {
		if filters.Platform != "" && account.Platform != filters.Platform {
			continue
		}
		if filters.AccountType != "" && account.Type != filters.AccountType {
			continue
		}
		if filters.Status != "" && account.Status != filters.Status {
			continue
		}
		filtered = append(filtered, account)
	}
	if !s.paginate || pageSize <= 0 {
		return filtered, int64(len(filtered)), nil
	}
	start := (page - 1) * pageSize
	if start >= len(filtered) {
		return []Account{}, int64(len(filtered)), nil
	}
	end := start + pageSize
	if end > len(filtered) {
		end = len(filtered)
	}
	return append([]Account(nil), filtered[start:end]...), int64(len(filtered)), nil
}

func (s *openAIModelListAdminStub) GetAccount(_ context.Context, id int64) (*Account, error) {
	for i := range s.accounts {
		if s.accounts[i].ID == id {
			account := s.accounts[i]
			return &account, nil
		}
	}
	return nil, nil
}

type openAIModelListFetcherServiceStub struct {
	models []string
	called bool
	err    error
}

func (s *openAIModelListFetcherServiceStub) FetchUpstreamSupportedModels(context.Context, *Account) ([]string, error) {
	s.called = true
	if s.err != nil {
		return nil, s.err
	}
	return append([]string(nil), s.models...), nil
}

func openAIModelListServiceAccount(id int64, name, email, status, accountType, planType string, hasAccessToken bool) Account {
	credentials := map[string]any{
		"email":     email,
		"plan_type": planType,
	}
	if hasAccessToken {
		credentials["access_token"] = "access-token"
	}
	return Account{
		ID:          id,
		Name:        name,
		Platform:    PlatformOpenAI,
		Type:        accountType,
		Status:      status,
		Credentials: credentials,
	}
}

func openAIModelListServiceCandidateIDs(items []OpenAIModelListAccountCandidate) []int64 {
	ids := make([]int64, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	return ids
}
