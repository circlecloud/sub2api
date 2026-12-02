package service

import (
	"context"
	"strings"
	"unicode"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

type ExcelModelCatalogFetcher interface {
	FetchExcelModelCatalog(context.Context, *Account) (*UpstreamModelCatalog, error)
}

type OpenAIExcelModelListService struct {
	admin    OpenAIModelListAdminService
	settings *SettingService
	fetcher  ExcelModelCatalogFetcher
}

func NewOpenAIExcelModelListService(admin OpenAIModelListAdminService, settings *SettingService, fetcher ExcelModelCatalogFetcher) *OpenAIExcelModelListService {
	return &OpenAIExcelModelListService{admin: admin, settings: settings, fetcher: fetcher}
}

func (s *OpenAIExcelModelListService) candidate(ctx context.Context, account *Account, tier string) (*Account, error) {
	if account == nil || !account.IsBasispointsExcelShadow() {
		return nil, newUpstreamModelSyncConfigError("An Excel shadow account is required", nil)
	}
	parent, err := resolveExcelModelCredential(ctx, account, s.admin.GetAccount)
	if err != nil {
		return nil, err
	}
	if planTier := excelModelListPlanTier(parent.GetOpenAIPlanType()); planTier == "" || planTier != tier {
		return nil, newUpstreamModelSyncConfigError("Excel account does not match the requested tier", nil)
	}
	return parent, nil
}

// Excel settings require an identified subscription SKU. Keep this allowlist in
// sync with frontend/src/utils/planType.ts without changing ordinary model lists.
func excelModelListPlanTier(plan string) string {
	key := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || r == '_' || r == '-' {
			return -1
		}
		return unicode.ToLower(r)
	}, plan)
	switch key {
	case "free", "basic":
		return "free"
	case "go", "plus", "prolite", "pro", "promax", "chatgptpro", "chatgptprolite",
		"team", "selfservebusinessusagebased", "selfservebusinessprolite", "selfservebusinesspro", "business",
		"enterprise", "ent26", "enterprisecbpusagebased", "enterprisecbpautomation",
		"edu", "eduplus", "edupro", "k12":
		return "paid"
	default:
		return ""
	}
}

func (s *OpenAIExcelModelListService) SearchCandidates(ctx context.Context, tier, q string) ([]OpenAIModelListAccountCandidate, error) {
	tier = NormalizeOpenAIModelListTier(tier)
	if tier == "" {
		return nil, infraerrors.BadRequest("EXCEL_MODEL_TIER", "tier must be free or paid")
	}
	if s == nil || s.admin == nil {
		return nil, infraerrors.InternalServer("EXCEL_MODEL_CONFIG", "Excel model discovery is not configured")
	}
	query := strings.ToLower(strings.TrimSpace(q))
	items := make([]OpenAIModelListAccountCandidate, 0, openAIModelListAccountCandidateLimit)
	seen := map[int64]bool{}
	for page := 1; len(items) < openAIModelListAccountCandidateLimit; page++ {
		// Plan and query filtering use the current parent, not shadow snapshots.
		accounts, total, err := s.admin.ListAccounts(ctx, page, openAIModelListAccountSearchPageSize, AccountListFilters{Platform: PlatformOpenAI, Status: StatusActive, ShadowType: "excel"}, "id", "asc")
		if err != nil {
			return nil, err
		}
		for i := range accounts {
			account := &accounts[i]
			if seen[account.ID] {
				continue
			}
			seen[account.ID] = true
			parent, err := s.candidate(ctx, account, tier)
			if err != nil {
				continue
			}
			if query != "" && !openAIModelListAccountMatchesQuery(account, query) && !openAIModelListAccountMatchesQuery(parent, query) {
				continue
			}
			item := openAIModelListAccountCandidateFromAccount(account)
			item.PlanType = parent.GetOpenAIPlanType()
			item.Email = openAIModelListAccountEmail(parent)
			items = append(items, item)
			if len(items) == openAIModelListAccountCandidateLimit {
				break
			}
		}
		if len(accounts) == 0 || total > 0 && int64(page*openAIModelListAccountSearchPageSize) >= total {
			break
		}
	}
	return items, nil
}

// Sync writes exactly one global key. A failed or empty discovery never writes.
func (s *OpenAIExcelModelListService) Sync(ctx context.Context, tier string, accountID int64) ([]string, error) {
	tier = NormalizeOpenAIModelListTier(tier)
	if tier == "" || accountID <= 0 {
		return nil, infraerrors.BadRequest("EXCEL_MODEL_REQUEST", "A valid tier and account_id are required")
	}
	if s == nil || s.admin == nil || s.fetcher == nil || s.settings == nil {
		return nil, infraerrors.InternalServer("EXCEL_MODEL_CONFIG", "Excel model discovery is not configured")
	}
	account, err := s.admin.GetAccount(ctx, accountID)
	if err != nil || account == nil {
		return nil, infraerrors.BadRequest("EXCEL_MODEL_ACCOUNT", "Excel account not found")
	}
	if _, err := s.candidate(ctx, account, tier); err != nil {
		return nil, openAIModelListFetchError(accountID, err)
	}
	catalog, err := s.fetcher.FetchExcelModelCatalog(ctx, account)
	if err != nil {
		return nil, openAIModelListFetchError(accountID, err)
	}
	if catalog == nil || len(catalog.Models) == 0 {
		return nil, infraerrors.BadRequest("EXCEL_MODEL_EMPTY", "Excel model catalog is empty; existing settings were preserved")
	}
	ids := normalizeOpenAIModelIDs(catalog.Models)
	if err := s.settings.UpdateOpenAIExcelModelList(ctx, tier, ids); err != nil {
		return nil, err
	}
	return ids, nil
}
