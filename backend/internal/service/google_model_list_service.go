package service

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const (
	googleModelListAccountCandidateLimit = 5
	googleModelListAccountSearchPageSize = 50
)

type GoogleModelListAdminService interface {
	ListAccounts(ctx context.Context, page, pageSize int, filters AccountListFilters, sortBy, sortOrder string) ([]Account, int64, error)
	GetAccount(ctx context.Context, id int64) (*Account, error)
}

type GoogleModelListTokenProvider interface {
	GetAccessToken(ctx context.Context, account *Account) (string, error)
}

type GoogleModelListAccountCandidate struct {
	ID       int64
	Name     string
	Email    string
	PlanType string
	Type     string
	Status   string
}

// GoogleModelListService updates only the requested global catalog, not account model metadata.
// Its shared token provider retains the normal OAuth refresh behavior.
type GoogleModelListService struct {
	ideManagement  *AntigravityIDEManagement
	adminService   GoogleModelListAdminService
	settingService *SettingService
	modelFetcher   GoogleModelCatalogFetcher
	tokenProvider  GoogleModelListTokenProvider
	proxyResolver  *ProxyResolver
	loadCodeAssist func(context.Context, string, string) (*antigravity.LoadCodeAssistResponse, error)
}

func NewGoogleModelListService(adminService GoogleModelListAdminService, settingService *SettingService, modelFetcher GoogleModelCatalogFetcher, tokenProvider GoogleModelListTokenProvider, proxyResolver *ProxyResolver) *GoogleModelListService {
	return &GoogleModelListService{
		adminService: adminService, settingService: settingService, modelFetcher: modelFetcher,
		tokenProvider: tokenProvider, proxyResolver: proxyResolver,
		loadCodeAssist: func(ctx context.Context, token, proxyURL string) (*antigravity.LoadCodeAssistResponse, error) {
			client, err := antigravity.NewClient(proxyURL)
			if err != nil {
				return nil, err
			}
			resp, _, err := client.LoadCodeAssist(ctx, token)
			return resp, err
		},
	}
}

func NormalizeGoogleModelListTier(tier string) string {
	switch strings.ToLower(strings.TrimSpace(tier)) {
	case "free":
		return "free"
	case "paid":
		return "paid"
	default:
		return ""
	}
}

// antigravityModelListTier classifies only explicit saved plans, not inferred defaults.
func antigravityModelListTier(account *Account) string {
	if account == nil {
		return ""
	}
	if status, exists := account.Extra["subscription_status"]; exists && status != nil {
		value, ok := status.(string)
		if !ok || strings.EqualFold(strings.TrimSpace(value), antigravitySubscriptionAbnormal) {
			return ""
		}
	}
	plan, ok := account.Credentials["plan_type"].(string)
	plan = strings.ToLower(strings.TrimSpace(plan))
	if !ok || plan == "" {
		return ""
	}
	// Older accounts saved tier IDs rather than display plan names. The
	// non-empty guard prevents the legacy normalizer's default-to-Free behavior.
	switch strings.ToLower(antigravity.TierIDToPlanType(plan)) {
	case "free":
		return "free"
	case "pro", "ultra":
		return "paid"
	default:
		return ""
	}
}

// SearchCandidates filters by the saved tier. An omitted tier includes all active
// OAuth sources for quota discovery, including accounts with an unknown plan.
func (s *GoogleModelListService) SearchCandidates(ctx context.Context, tier, q string) ([]GoogleModelListAccountCandidate, error) {
	rawTier := strings.TrimSpace(tier)
	tier = NormalizeGoogleModelListTier(tier)
	if rawTier != "" && tier == "" {
		return nil, infraerrors.BadRequest("INVALID_GOOGLE_MODEL_LIST_TIER", "tier must be free or paid")
	}
	if s == nil || s.adminService == nil {
		return nil, infraerrors.InternalServer("GOOGLE_MODEL_LIST_NOT_CONFIGURED", "Google model list account search dependencies are not configured")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	query := strings.ToLower(strings.TrimSpace(q))
	items := make([]GoogleModelListAccountCandidate, 0, googleModelListAccountCandidateLimit)
	seen := make(map[int64]struct{}, googleModelListAccountCandidateLimit)
	for page := 1; len(items) < googleModelListAccountCandidateLimit; page++ {
		accounts, total, err := s.adminService.ListAccounts(ctx, page, googleModelListAccountSearchPageSize, AccountListFilters{
			Platform: PlatformAntigravity, AccountType: AccountTypeOAuth, Status: StatusActive,
		}, "id", "asc")
		if err != nil {
			return nil, err
		}
		for i := range accounts {
			account := &accounts[i]
			if _, ok := seen[account.ID]; ok {
				continue
			}
			if !isGoogleModelListSourceAccount(account) || (tier != "" && antigravityModelListTier(account) != tier) {
				continue
			}
			email := googleModelListAccountEmail(account)
			if query != "" && !strings.Contains(strings.ToLower(account.Name), query) && !strings.Contains(strings.ToLower(email), query) {
				continue
			}
			candidate := GoogleModelListAccountCandidate{
				ID: account.ID, Name: strings.TrimSpace(account.Name), Email: email,
				PlanType: strings.TrimSpace(account.GetCredential("plan_type")), Type: account.Type, Status: account.Status,
			}
			items = append(items, candidate)
			seen[account.ID] = struct{}{}
			if len(items) == googleModelListAccountCandidateLimit {
				break
			}
		}
		if len(accounts) < googleModelListAccountSearchPageSize || (total > 0 && int64(page*googleModelListAccountSearchPageSize) >= total) {
			break
		}
	}
	return items, nil
}

func (s *GoogleModelListService) Sync(ctx context.Context, tier string, accountID int64) (*GoogleSettings, error) {
	tier = NormalizeGoogleModelListTier(tier)
	if tier == "" {
		return nil, infraerrors.BadRequest("INVALID_GOOGLE_MODEL_LIST_TIER", "tier must be free or paid")
	}
	if accountID <= 0 {
		return nil, infraerrors.BadRequest("INVALID_GOOGLE_MODEL_LIST_ACCOUNT", "account_id is required")
	}
	if s == nil || s.adminService == nil || s.settingService == nil || s.modelFetcher == nil || s.tokenProvider == nil || s.loadCodeAssist == nil {
		return nil, infraerrors.InternalServer("GOOGLE_MODEL_LIST_NOT_CONFIGURED", "Google model list sync dependencies are not configured")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	account, err := s.adminService.GetAccount(ctx, accountID)
	if err != nil || account == nil {
		return nil, infraerrors.BadRequest("INVALID_GOOGLE_MODEL_LIST_ACCOUNT", "Antigravity account not found").WithCause(err)
	}
	if !isGoogleModelListSourceAccount(account) {
		return nil, infraerrors.BadRequest("INVALID_GOOGLE_MODEL_LIST_ACCOUNT", "account must be an active Antigravity OAuth account with credentials")
	}
	// Read before contacting upstream; a storage outage must not become a successful sync.
	if _, err := s.settingService.GetGoogleSettings(ctx); err != nil {
		return nil, err
	}
	token, err := s.tokenProvider.GetAccessToken(ctx, account)
	if err != nil {
		return nil, googleModelListFetchError(accountID, err)
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, infraerrors.BadRequest("INVALID_GOOGLE_MODEL_LIST_ACCOUNT", "No Antigravity access token is available")
	}
	targetURL := ""
	if len(antigravity.BaseURLs) > 0 {
		targetURL = antigravity.BaseURLs[0]
	}
	proxyURL, err := ResolveAccountProxyURL(ctx, s.proxyResolver, account, targetURL)
	if err != nil {
		return nil, googleModelListFetchError(accountID, err)
	}
	var resp *antigravity.LoadCodeAssistResponse
	if account.UsesAntigravityIDE() {
		resp, _, err = antigravityIDEManagementOrDefault(s.ideManagement).LoadCodeAssist(ctx, token, proxyURL)
	} else {
		resp, err = s.loadCodeAssist(ctx, token, proxyURL)
	}
	if err != nil {
		return nil, googleModelListFetchError(accountID, err)
	}
	if actualTier := googleModelListUpstreamTier(resp); actualTier == "" || actualTier != tier {
		return nil, infraerrors.BadRequest("GOOGLE_MODEL_LIST_TIER_MISMATCH", "upstream subscription is unknown, abnormal, or does not match the requested tier")
	}
	// The model endpoint depends on the subscription. Use the live evidence only
	// on a request-local copy, preserving stored credentials and model mappings.
	source := *account
	source.Credentials = maps.Clone(account.Credentials)
	source.Credentials["plan_type"] = googleModelListUpstreamPlan(resp)
	catalog, err := s.modelFetcher.FetchAntigravityModelCatalog(ctx, &source)
	if err != nil {
		return nil, googleModelListFetchError(accountID, err)
	}
	if catalog == nil {
		return nil, infraerrors.BadRequest("INVALID_GOOGLE_UPSTREAM_MODELS", "upstream model catalog is empty")
	}
	catalog.All, err = normalizeAntigravityModelIDs(catalog.All)
	if err != nil {
		return nil, infraerrors.BadRequest("INVALID_GOOGLE_UPSTREAM_MODELS", "upstream model catalog has no valid complete list")
	}
	settings, err := s.settingService.saveGoogleUpstreamModelCatalog(ctx, tier, catalog)
	if err != nil {
		return nil, err
	}
	if len(catalog.Recommended) == 0 {
		settings.ModelSyncWarnings = append(settings.ModelSyncWarnings, GoogleModelSyncWarning{Code: "recommended_unavailable"})
	}
	if catalog.InvalidRecommendedModels > 0 {
		settings.ModelSyncWarnings = append(settings.ModelSyncWarnings, GoogleModelSyncWarning{Code: "invalid_recommended_models", Count: catalog.InvalidRecommendedModels})
	}
	return settings, nil
}

func isGoogleModelListSourceAccount(account *Account) bool {
	return account != nil && account.Platform == PlatformAntigravity && account.Type == AccountTypeOAuth && account.Status == StatusActive &&
		(strings.TrimSpace(account.GetCredential("access_token")) != "" || strings.TrimSpace(account.GetCredential("refresh_token")) != "")
}

func googleModelListUpstreamTier(resp *antigravity.LoadCodeAssistResponse) string {
	switch googleModelListUpstreamPlan(resp) {
	case "Free":
		return "free"
	case "Pro", "Ultra":
		return "paid"
	default:
		return ""
	}
}

func googleModelListUpstreamPlan(resp *antigravity.LoadCodeAssistResponse) string {
	if resp == nil || len(resp.IneligibleTiers) != 0 {
		return ""
	}
	tierID := ""
	if resp.PaidTier != nil {
		tierID = strings.TrimSpace(resp.PaidTier.ID)
	}
	if tierID == "" && resp.CurrentTier != nil {
		tierID = strings.TrimSpace(resp.CurrentTier.ID)
	}
	if tierID == "" {
		return ""
	}
	// Normalize the raw ID first so unknown IDs cannot masquerade as plan names
	// through TierIDToPlanType's passthrough fallback.
	switch plan := antigravity.TierIDToPlanType(strings.ToLower(tierID)); plan {
	case "Free", "Pro", "Ultra":
		return plan
	default:
		return ""
	}
}

func googleModelListAccountEmail(account *Account) string {
	for _, key := range []string{"email", "account_email", "profile_email"} {
		if value := strings.TrimSpace(account.GetCredential(key)); value != "" {
			return value
		}
		if value, ok := account.Extra[key].(string); ok && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func googleModelListFetchError(accountID int64, err error) error {
	var syncErr *UpstreamModelSyncError
	if errors.As(err, &syncErr) {
		if syncErr.Kind == UpstreamModelSyncErrorConfiguration || syncErr.Kind == UpstreamModelSyncErrorUnsupported {
			return infraerrors.New(http.StatusBadRequest, "GOOGLE_MODEL_LIST_FETCH_FAILED", syncErr.SafeMessage())
		}
	}
	slog.Warn("google_model_list_sync_fetch_failed", "account_id", accountID)
	// ErrorFrom logs server errors, so untrusted upstream bodies and transport
	// causes must not be attached even though the HTTP message is already safe.
	return infraerrors.New(http.StatusBadGateway, "GOOGLE_MODEL_LIST_FETCH_FAILED", "Failed to fetch Antigravity models or subscription from upstream")
}
