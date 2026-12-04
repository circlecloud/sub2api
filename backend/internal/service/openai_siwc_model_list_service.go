package service

import (
	"context"
	"errors"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

type siwcModelListAdminService interface {
	OpenAIModelListAdminService
	GetAccountsByIDs(context.Context, []int64) ([]*Account, error)
}

type siwcSettingsModelFetcher interface {
	FetchSIWCSettingsModelIDs(context.Context, *Account) ([]string, error)
}

type OpenAISIWCModelListService struct {
	admin    siwcModelListAdminService
	settings *SettingService
	fetcher  siwcSettingsModelFetcher
}

func NewOpenAISIWCModelListService(admin siwcModelListAdminService, settings *SettingService, fetcher siwcSettingsModelFetcher) *OpenAISIWCModelListService {
	return &OpenAISIWCModelListService{admin: admin, settings: settings, fetcher: fetcher}
}

var (
	errSIWCModelListAccount = infraerrors.NotFound("SIWC_MODEL_ACCOUNT_NOT_FOUND", "SIWC model list account is unavailable")
	errSIWCModelListConfig  = infraerrors.InternalServer("SIWC_MODEL_CONFIG", "SIWC model discovery is not configured")
)

func siwcModelListChild(ctx context.Context, account *Account) error {
	if account == nil || account.Status != StatusActive {
		return errSIWCModelListAccount
	}
	if err := scopedAccountAccess(ctx, nil, account, "accounts.read", false); err != nil {
		return errSIWCModelListAccount
	}
	return ValidateOpenAISiwcInferenceAccount(account)
}

func siwcModelListParent(ctx context.Context, account, parent *Account, tier string) error {
	if parent == nil {
		return errSIWCModelListAccount
	}
	if err := scopedAccountAccess(ctx, nil, parent, "accounts.read", false); err != nil {
		return errSIWCModelListAccount
	}
	if err := validateSIWCModelParent(account, parent); err != nil {
		return err
	}
	if siwcModelListTierForPlan(parent.GetOpenAIPlanType()) != tier {
		return infraerrors.BadRequest("SIWC_MODEL_ACCOUNT_TIER", "SIWC account does not match the requested tier")
	}
	return nil
}

func (s *OpenAISIWCModelListService) SearchCandidates(ctx context.Context, tier, q string) ([]OpenAIModelListAccountCandidate, error) {
	tier = NormalizeOpenAIModelListTier(tier)
	if tier == "" {
		return nil, infraerrors.BadRequest("SIWC_MODEL_TIER", "tier must be free or paid")
	}
	if s == nil || s.admin == nil {
		return nil, errSIWCModelListConfig
	}
	query := strings.ToLower(strings.TrimSpace(q))
	items := make([]OpenAIModelListAccountCandidate, 0, openAIModelListAccountCandidateLimit)
	seen := make(map[int64]struct{}, openAIModelListAccountCandidateLimit)
	for page := 1; ; page++ {
		// ListAccounts supplies authoritative child credentials and group bindings.
		// The active list filter also checks scheduling. Use siwcModelListChild
		// for the child status check shared with manual sync.
		accounts, total, err := s.admin.ListAccounts(ctx, page, openAIModelListAccountSearchPageSize, AccountListFilters{
			Platform: PlatformOpenAI, AccountType: AccountTypeOAuth, ShadowType: UpstreamProtocolSIWC,
		}, "id", "asc")
		if err != nil {
			return nil, err
		}
		children := make([]*Account, 0, len(accounts))
		parentIDs := make([]int64, 0, len(accounts))
		for i := range accounts {
			account := &accounts[i]
			if _, ok := seen[account.ID]; ok || siwcModelListChild(ctx, account) != nil {
				continue
			}
			children = append(children, account)
			parentIDs = append(parentIDs, *account.ParentAccountID)
		}
		lastPage := len(accounts) == 0 || int64(page*openAIModelListAccountSearchPageSize) >= total
		if len(children) == 0 {
			if lastPage {
				return items, nil
			}
			continue
		}
		parents, err := s.admin.GetAccountsByIDs(ctx, parentIDs)
		if err != nil {
			return nil, err
		}
		parentsByID := make(map[int64]*Account, len(parents))
		for _, parent := range parents {
			if parent != nil {
				parentsByID[parent.ID] = parent
			}
		}
		for _, account := range children {
			parent := parentsByID[*account.ParentAccountID]
			if siwcModelListParent(ctx, account, parent, tier) != nil {
				continue
			}
			var email string
			if scopedAccountAccess(ctx, nil, account, "accounts.identity.read", false) == nil &&
				scopedAccountAccess(ctx, nil, parent, "accounts.identity.read", false) == nil {
				email, _ = SIWCShadowParentEmail(parent)
			}
			if query != "" && !strings.Contains(strings.ToLower(account.Name), query) &&
				!strings.Contains(strings.ToLower(parent.Name), query) && !strings.Contains(strings.ToLower(email), query) {
				continue
			}
			item := openAIModelListAccountCandidateFromAccount(account)
			item.PlanType, item.Email = parent.GetOpenAIPlanType(), email
			items = append(items, item)
			seen[account.ID] = struct{}{}
			if len(items) == openAIModelListAccountCandidateLimit {
				return items, nil
			}
		}
		if lastPage {
			return items, nil
		}
	}
}

func (s *OpenAISIWCModelListService) syncAccount(ctx context.Context, tier string, id int64) (*Account, error) {
	account, err := s.admin.GetAccount(ctx, id)
	if err != nil && !errors.Is(err, ErrAccountNotFound) {
		return nil, err
	}
	if account == nil || account.ID != id {
		return nil, errSIWCModelListAccount
	}
	if err := siwcModelListChild(ctx, account); err != nil {
		return nil, err
	}
	parent, err := s.admin.GetAccount(ctx, *account.ParentAccountID)
	if err != nil && !errors.Is(err, ErrAccountNotFound) {
		return nil, err
	}
	if err := siwcModelListParent(ctx, account, parent, tier); err != nil {
		return nil, err
	}
	return account, nil
}

func (s *OpenAISIWCModelListService) Sync(ctx context.Context, tier string, accountID int64) ([]string, error) {
	tier = NormalizeOpenAIModelListTier(tier)
	if tier == "" || accountID <= 0 {
		return nil, infraerrors.BadRequest("SIWC_MODEL_REQUEST", "A valid tier and account_id are required")
	}
	if s == nil || s.admin == nil || s.fetcher == nil || s.settings == nil {
		return nil, errSIWCModelListConfig
	}
	account, err := s.syncAccount(ctx, tier, accountID)
	if err != nil {
		return nil, err
	}
	parentID := *account.ParentAccountID
	binding := account.GetCredential(SIWCShadowParentIdentityCredentialKey)
	subject := account.GetCredential("verified_subject")
	models, err := s.fetcher.FetchSIWCSettingsModelIDs(ctx, account)
	if err != nil {
		return nil, openAIModelListFetchError(accountID, err)
	}
	// The upstream request may overlap a plan change, reassignment, or reauthorization.
	current, err := s.syncAccount(ctx, tier, accountID)
	if err != nil {
		return nil, err
	}
	if *current.ParentAccountID != parentID || current.GetCredential(SIWCShadowParentIdentityCredentialKey) != binding || current.GetCredential("verified_subject") != subject {
		return nil, infraerrors.Conflict("SIWC_MODEL_ACCOUNT_CHANGED", "SIWC account identity changed during model discovery")
	}
	return s.settings.UpdateOpenAISIWCModelList(ctx, tier, models)
}
