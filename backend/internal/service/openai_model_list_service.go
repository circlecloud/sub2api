package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const (
	openAIModelListAccountCandidateLimit = 5
	openAIModelListAccountSearchPageSize = 50
)

// OpenAIModelListAdminService is the narrow admin dependency needed by OpenAIModelListService.
type OpenAIModelListAdminService interface {
	ListAccounts(ctx context.Context, page, pageSize int, filters AccountListFilters, sortBy, sortOrder string) ([]Account, int64, error)
	GetAccount(ctx context.Context, id int64) (*Account, error)
}

// UpstreamModelFetcher fetches live upstream model IDs for an account.
type UpstreamModelFetcher interface {
	FetchUpstreamSupportedModels(ctx context.Context, account *Account) ([]string, error)
}

// OpenAIModelListAccountCandidate is an admin-selectable account for syncing OpenAI model lists.
type OpenAIModelListAccountCandidate struct {
	ID       int64
	Name     string
	Email    string
	PlanType string
	Type     string
	Status   string
}

// OpenAIModelListService owns OpenAI free/paid model-list candidate search and sync.
type OpenAIModelListService struct {
	adminService   OpenAIModelListAdminService
	settingService *SettingService
	modelFetcher   UpstreamModelFetcher
}

func NewOpenAIModelListService(adminService OpenAIModelListAdminService, settingService *SettingService, modelFetcher UpstreamModelFetcher) *OpenAIModelListService {
	return &OpenAIModelListService{
		adminService:   adminService,
		settingService: settingService,
		modelFetcher:   modelFetcher,
	}
}

// SearchCandidates returns up to five active standard OpenAI OAuth accounts matching tier and query.
func (s *OpenAIModelListService) SearchCandidates(ctx context.Context, tier, q string) ([]OpenAIModelListAccountCandidate, error) {
	tier = NormalizeOpenAIModelListTier(tier)
	if tier == "" {
		return nil, infraerrors.New(http.StatusBadRequest, "", "tier must be free or paid")
	}
	if s == nil || s.adminService == nil {
		return nil, infraerrors.New(http.StatusInternalServerError, "", "OpenAI model list account search dependencies are not configured")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	query := strings.ToLower(strings.TrimSpace(q))
	items := make([]OpenAIModelListAccountCandidate, 0, openAIModelListAccountCandidateLimit)
	seenAccountIDs := make(map[int64]struct{}, openAIModelListAccountCandidateLimit)
	for page := 1; len(items) < openAIModelListAccountCandidateLimit; page++ {
		accounts, total, err := s.adminService.ListAccounts(ctx, page, openAIModelListAccountSearchPageSize, AccountListFilters{
			Platform:    PlatformOpenAI,
			AccountType: AccountTypeOAuth,
			Status:      StatusActive,
		}, "id", "asc")
		if err != nil {
			return nil, err
		}
		for i := range accounts {
			account := &accounts[i]
			if _, seen := seenAccountIDs[account.ID]; seen {
				continue
			}
			if !IsOpenAIModelListAccountCandidate(account, tier) {
				continue
			}
			if query != "" && !openAIModelListAccountMatchesQuery(account, query) {
				continue
			}
			seenAccountIDs[account.ID] = struct{}{}
			items = append(items, openAIModelListAccountCandidateFromAccount(account))
			if len(items) >= openAIModelListAccountCandidateLimit {
				break
			}
		}
		if len(accounts) == 0 || (total > 0 && int64(page*openAIModelListAccountSearchPageSize) >= total) {
			break
		}
	}
	return items, nil
}

// Sync fetches upstream model IDs from a candidate account and persists only the requested tier.
func (s *OpenAIModelListService) Sync(ctx context.Context, tier string, accountID int64) (*OpenAIModelListSettings, error) {
	tier = NormalizeOpenAIModelListTier(tier)
	if tier == "" {
		return nil, infraerrors.New(http.StatusBadRequest, "", "tier must be free or paid")
	}
	if accountID <= 0 {
		return nil, infraerrors.New(http.StatusBadRequest, "", "account_id is required")
	}
	if s == nil || s.adminService == nil || s.modelFetcher == nil || s.settingService == nil {
		return nil, infraerrors.New(http.StatusInternalServerError, "", "OpenAI model list sync dependencies are not configured")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	account, err := s.adminService.GetAccount(ctx, accountID)
	if err != nil || account == nil {
		return nil, infraerrors.New(http.StatusBadRequest, "", "OpenAI account not found").WithCause(err)
	}
	if account.IsOpenAISiwc() {
		return nil, ErrOpenAISiwcInferenceUnavailable
	}
	if !IsOpenAIModelListAccountCandidate(account, tier) {
		return nil, infraerrors.New(http.StatusBadRequest, "", "account is not a valid OpenAI "+tier+" model list sync candidate")
	}

	models, err := s.modelFetcher.FetchUpstreamSupportedModels(ctx, account)
	if err != nil {
		return nil, openAIModelListFetchError(account.ID, err)
	}
	ids := normalizeOpenAIModelIDs(models)
	if len(ids) == 0 {
		return nil, infraerrors.New(http.StatusBadRequest, "", "fetched OpenAI model list is empty")
	}

	current, err := s.settingService.GetOpenAIModelListSettings(ctx)
	if err != nil {
		return nil, err
	}
	merged := &OpenAIModelListSettings{}
	if current != nil {
		merged.FreeModelIDs = append([]string(nil), current.FreeModelIDs...)
		merged.PaidModelIDs = append([]string(nil), current.PaidModelIDs...)
	}
	if tier == "free" {
		merged.FreeModelIDs = ids
	} else {
		merged.PaidModelIDs = ids
	}
	if err := s.settingService.UpdateOpenAIModelListSettings(ctx, merged); err != nil {
		return nil, infraerrors.New(http.StatusInternalServerError, "", err.Error()).WithCause(err)
	}
	return merged, nil
}

func openAIModelListFetchError(accountID int64, err error) error {
	var syncErr *UpstreamModelSyncError
	if errors.As(err, &syncErr) {
		switch syncErr.Kind {
		case UpstreamModelSyncErrorConfiguration, UpstreamModelSyncErrorUnsupported:
			return infraerrors.New(http.StatusBadRequest, "", syncErr.SafeMessage()).WithCause(err)
		default:
			slog.Warn("openai_model_list_sync_fetch_failed", "account_id", accountID, "kind", syncErr.Kind)
			return infraerrors.New(http.StatusBadGateway, "", syncErr.SafeMessage()).WithCause(err)
		}
	}
	slog.Warn("openai_model_list_sync_fetch_failed", "account_id", accountID)
	return infraerrors.New(http.StatusBadGateway, "", "Failed to fetch OpenAI models from upstream").WithCause(err)
}

func NormalizeOpenAIModelListTier(tier string) string {
	switch strings.ToLower(strings.TrimSpace(tier)) {
	case "free":
		return "free"
	case "paid":
		return "paid"
	default:
		return ""
	}
}

func IsOpenAIModelListAccountCandidate(account *Account, tier string) bool {
	if account == nil || account.IsOpenAISiwc() || account.Platform != PlatformOpenAI || account.Type != AccountTypeOAuth || account.Status != StatusActive {
		return false
	}
	if IsOpenAIWebAccount(account) || account.IsOpenAIBackendImageLogin() {
		return false
	}
	if strings.TrimSpace(account.GetCredential("access_token")) == "" {
		return false
	}
	switch NormalizeOpenAIModelListTier(tier) {
	case "free":
		return IsOpenAIModelListFreeTierAccount(account)
	case "paid":
		return IsOpenAIModelListPaidTierAccount(account)
	default:
		return false
	}
}

func openAIModelListAccountMatchesQuery(account *Account, query string) bool {
	if account == nil {
		return false
	}
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return true
	}
	if strings.Contains(strings.ToLower(strings.TrimSpace(account.Name)), query) {
		return true
	}
	return strings.Contains(strings.ToLower(openAIModelListAccountEmail(account)), query)
}

func openAIModelListAccountCandidateFromAccount(account *Account) OpenAIModelListAccountCandidate {
	if account == nil {
		return OpenAIModelListAccountCandidate{}
	}
	return OpenAIModelListAccountCandidate{
		ID:       account.ID,
		Name:     strings.TrimSpace(account.Name),
		Email:    openAIModelListAccountEmail(account),
		PlanType: account.GetOpenAIPlanType(),
		Type:     strings.TrimSpace(account.Type),
		Status:   strings.TrimSpace(account.Status),
	}
}

func openAIModelListAccountEmail(account *Account) string {
	if account == nil {
		return ""
	}
	for _, key := range []string{"email", "account_email", "profile_email", "chatgpt_email"} {
		if value := strings.TrimSpace(account.GetCredential(key)); value != "" {
			return value
		}
	}
	if account.Extra != nil {
		for _, key := range []string{"email", "account_email", "profile_email", "chatgpt_email"} {
			if value, ok := account.Extra[key].(string); ok {
				if trimmed := strings.TrimSpace(value); trimmed != "" {
					return trimmed
				}
			}
		}
	}
	return ""
}

func (c OpenAIModelListAccountCandidate) String() string {
	return fmt.Sprintf("%d:%s", c.ID, c.Name)
}
