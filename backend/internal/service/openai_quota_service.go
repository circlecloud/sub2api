package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/imroc/req/v3"
	"golang.org/x/sync/singleflight"
)

// ErrSparkShadowResetNotSupported is returned when ResetCredit is called on a
// spark shadow account. Shadow accounts do not hold credentials of their own;
// the caller must reset the parent account directly. It is a structured
// infraerrors value so the handler maps it to 409 Conflict (not a bare 500);
// errors.Is still matches it by identity since ResetCredit returns this var.
var ErrSparkShadowResetNotSupported = infraerrors.New(http.StatusConflict, "SPARK_SHADOW_RESET_NOT_SUPPORTED", "spark shadow account does not support credit reset; reset the parent account")

var errSIWCQuotaResetUnsupported = infraerrors.Conflict("SIWC_SHADOW_RESET_NOT_SUPPORTED", "Reset quota on the SIWC shadow's parent account")

// Endpoints used by the OpenAI/ChatGPT/Codex quota query and reset feature.
const (
	chatGPTUsageURL             = "https://chatgpt.com/backend-api/wham/usage"
	chatGPTRateLimitCreditsURL  = "https://chatgpt.com/backend-api/wham/rate-limit-reset-credits"
	chatGPTRateLimitResetURL    = "https://chatgpt.com/backend-api/wham/rate-limit-reset-credits/consume"
	openaiQuotaUpstreamTimeout  = 20 * time.Second
	openaiQuotaCodexBeta        = "codex-1"
	openaiQuotaCodexOriginator  = "Codex Desktop"
	openaiQuotaCodexLanguageTag = "zh-CN"
	openaiQuotaSecFetchSite     = "none"
	openaiQuotaSecFetchMode     = "no-cors"
	openaiQuotaSecFetchDest     = "empty"
	openaiQuotaResetCreditsKey  = "codex_reset_credit_snapshot"
	openaiQuotaCreditsKey       = "codex_credits_snapshot"
)

// OpenAIRateLimitWindow describes a single rate-limit window returned by
// /wham/usage. The upstream returns an explicit `null` window when the slot
// is unused, so consumers should treat a nil pointer as "no data".
type OpenAIRateLimitWindow struct {
	usedPercentMissing bool
	resetAfterMissing  bool
	resetAtMissing     bool
	UsedPercent        float64 `json:"used_percent"`
	LimitWindowSeconds int64   `json:"limit_window_seconds"`
	ResetAfterSeconds  int64   `json:"reset_after_seconds"`
	ResetAt            int64   `json:"reset_at"`
}

func (w *OpenAIRateLimitWindow) UnmarshalJSON(data []byte) error {
	type window OpenAIRateLimitWindow
	var decoded struct {
		*window
		UsedPercent       *float64 `json:"used_percent"`
		ResetAfterSeconds *int64   `json:"reset_after_seconds"`
		ResetAt           *int64   `json:"reset_at"`
	}
	*w = OpenAIRateLimitWindow{}
	decoded.window = (*window)(w)
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	w.usedPercentMissing = decoded.UsedPercent == nil
	w.resetAfterMissing = decoded.ResetAfterSeconds == nil
	w.resetAtMissing = decoded.ResetAt == nil
	if decoded.ResetAfterSeconds != nil {
		w.ResetAfterSeconds = *decoded.ResetAfterSeconds
	}
	if decoded.ResetAt != nil {
		w.ResetAt = *decoded.ResetAt
	}
	if decoded.UsedPercent != nil {
		w.UsedPercent = *decoded.UsedPercent
	}
	return nil
}

// OpenAIRateLimit is a rate-limit envelope (primary + optional secondary window).
type OpenAIRateLimit struct {
	Allowed         bool                   `json:"allowed"`
	LimitReached    bool                   `json:"limit_reached"`
	PrimaryWindow   *OpenAIRateLimitWindow `json:"primary_window,omitempty"`
	SecondaryWindow *OpenAIRateLimitWindow `json:"secondary_window,omitempty"`
}

// OpenAIAdditionalRateLimit describes a per-feature rate limit (e.g. Codex Spark).
type OpenAIAdditionalRateLimit struct {
	LimitName      string           `json:"limit_name"`
	MeteredFeature string           `json:"metered_feature"`
	RateLimit      *OpenAIRateLimit `json:"rate_limit,omitempty"`
}

// OpenAIRateLimitResetCreditDetail is the sanitized metadata surfaced for one
// available reset credit. Do not add upstream ids or tokens here.
type OpenAIRateLimitResetCreditDetail struct {
	ExpiresAt string `json:"expires_at,omitempty"`
}

// OpenAIRateLimitResetCredits captures the "available_count" surfaced for the
// rate_limit_reset_credit grant type, which the reset action consumes.
type OpenAIRateLimitResetCredits struct {
	AvailableCount int                                `json:"available_count"`
	Credits        []OpenAIRateLimitResetCreditDetail `json:"credits,omitempty"`
}

// OpenAICredits preserves the upstream decimal balance as a string.
type OpenAICredits struct {
	HasCredits bool    `json:"has_credits"`
	Unlimited  bool    `json:"unlimited"`
	Balance    *string `json:"balance"`
}

type openAICreditsSnapshot struct {
	Credits   *OpenAICredits `json:"credits"`
	FetchedAt int64          `json:"fetched_at"`
	// Request-start ordering survives same-second observations and delayed responses.
	// Encode nanoseconds as a string to preserve precision in JavaScript clients.
	ObservedAtUnixNano string `json:"observed_at_unix_nano,omitempty"`
}

// OpenAIQuotaUsage is the typed projection of /wham/usage we expose to the UI.
// Fields not relevant to the quota card are intentionally omitted to keep the
// surface narrow; full upstream payload preservation is unnecessary.
type OpenAIQuotaUsage struct {
	UserID                string                       `json:"user_id,omitempty"`
	AccountID             string                       `json:"account_id,omitempty"`
	Email                 string                       `json:"email,omitempty"`
	PlanType              string                       `json:"plan_type,omitempty"`
	RateLimit             *OpenAIRateLimit             `json:"rate_limit,omitempty"`
	AdditionalRateLimits  []OpenAIAdditionalRateLimit  `json:"additional_rate_limits,omitempty"`
	RateLimitResetCredits *OpenAIRateLimitResetCredits `json:"rate_limit_reset_credits,omitempty"`
	Credits               *OpenAICredits               `json:"credits,omitempty"`
	FetchedAt             int64                        `json:"fetched_at"`
	ObservedAtUnixNano    string                       `json:"observed_at_unix_nano,omitempty"`
	autoResetCandidates   []openAIAutoResetCreditCandidate
	predictionSampleAt    time.Time
	creditsScope          string // request-time owner/auth binding; never accepted from upstream JSON
	siwcParentIdentity    string
}

// OpenAIQuotaResetCredit captures the redeemed credit metadata returned by the
// reset endpoint.
type OpenAIQuotaResetCredit struct {
	ID              string `json:"id,omitempty"`
	ResetType       string `json:"reset_type,omitempty"`
	Status          string `json:"status,omitempty"`
	GrantedAt       string `json:"granted_at,omitempty"`
	ExpiresAt       string `json:"expires_at,omitempty"`
	RedeemStartedAt string `json:"redeem_started_at,omitempty"`
	RedeemedAt      string `json:"redeemed_at,omitempty"`
}

// OpenAIQuotaResetResult is the typed projection of /wham/rate-limit-reset-credits/consume.
// The inner Credit also carries `redeemed_at` (RFC3339 string); we deliberately do
// NOT add a top-level redeemed_at to avoid ambiguity with the nested field.
type OpenAIQuotaResetResult struct {
	Code         string                  `json:"code"`
	Credit       *OpenAIQuotaResetCredit `json:"credit,omitempty"`
	WindowsReset int                     `json:"windows_reset"`
}

// OpenAIQuotaService queries and consumes ChatGPT/Codex rate-limit reset credits
// for OpenAI OAuth accounts. It reuses the privacy client factory so all calls
// flow through the impersonated HTTP client (Cloudflare-friendly TLS fingerprint).
type OpenAIQuotaService struct {
	quotaPredictionService *QuotaPredictionService
	accountRepo            AccountRepository
	proxyRepo              ProxyRepository
	proxyResolver          *ProxyResolver
	tokenProvider          *OpenAITokenProvider
	privacyClientFactory   PrivacyClientFactory
	referralClient         OpenAIReferralClient
	agentIdentityTaskMu    sync.Mutex
	agentIdentityWS        agentIdentityWSConnectionInvalidator
	usageFlight            singleflight.Group
}

// NewOpenAIQuotaService constructs a quota service. token provider is required —
// it ensures we always invoke upstream with a valid (refreshed-if-needed)
// access_token, sharing the same refresh/locking machinery used by the gateway.
func NewOpenAIQuotaService(
	accountRepo AccountRepository,
	proxyRepo ProxyRepository,
	tokenProvider *OpenAITokenProvider,
	privacyClientFactory PrivacyClientFactory,
	args ...any,
) *OpenAIQuotaService {
	service := &OpenAIQuotaService{
		accountRepo:          accountRepo,
		proxyRepo:            proxyRepo,
		tokenProvider:        tokenProvider,
		privacyClientFactory: privacyClientFactory,
	}
	for _, arg := range args {
		switch dependency := arg.(type) {
		case *QuotaPredictionService:
			service.quotaPredictionService = dependency
		case *ProxyResolver:
			service.proxyResolver = dependency
		case OpenAIReferralClient:
			service.referralClient = dependency
		}
	}
	return service
}

// QueryUsage fetches the latest rate-limit/usage snapshot for the given OpenAI
// OAuth account. Returns infraerrors so the handler layer can map them to
// stable error codes / HTTP statuses.
func (s *OpenAIQuotaService) QueryUsage(ctx context.Context, accountID int64) (*OpenAIQuotaUsage, error) {
	account, err := s.loadQuotaAccount(ctx, accountID)
	if err != nil {
		return nil, err
	}
	action := scopedAccountOperation(ctx, "openai.quota.read")
	if !account.IsSIWCShadow() {
		expected, _ := ctx.Value(siwcQuotaParentIdentityKey{}).(string)
		if expected != "" {
			identity, _ := SIWCShadowParentIdentity(account)
			if expected != identity || !siwcQuotaParentCanRefresh(account) {
				return nil, errSIWCQuotaUnavailable
			}
		}
		return s.queryUsageForParent(ctx, account, action, expected != "")
	}
	if action == "openai.quota.reset" {
		return nil, errSIWCQuotaResetUnsupported
	}
	parent, err := resolveSIWCQuotaParent(ctx, s.accountRepo, account, action)
	if err != nil {
		return nil, err
	}
	if (account.Status != "" && account.Status != StatusActive) || !siwcQuotaParentCanRefresh(parent) {
		return nil, errSIWCQuotaUnavailable
	}
	usage, err := s.queryUsageForParent(ctx, parent, action, true)
	if err != nil {
		return nil, err
	}
	if _, err := resolveSIWCQuotaParent(ctx, s.accountRepo, account, action); err != nil {
		return nil, err
	}
	copy := *usage
	copy.siwcParentIdentity = account.GetCredential(SIWCShadowParentIdentityCredentialKey)
	return &copy, nil
}

func (s *OpenAIQuotaService) queryUsageForParent(ctx context.Context, account *Account, action string, siwcParent bool) (*OpenAIQuotaUsage, error) {
	if err := scopedAccountAccess(ctx, s.accountRepo, account, action, true); err != nil {
		return nil, err
	}
	allowMissingWorkspace := siwcParent && openAIQuotaWorkspaceMissing(account)
	identity, err := SIWCShadowParentIdentity(account)
	postReset, _ := ctx.Value(quotaResetPostObservationKey{}).(bool)
	if err != nil || action == "openai.quota.reset" || postReset || isOpenAIAutoResetContext(ctx) {
		return s.queryUsageForAccount(ctx, account, allowMissingWorkspace)
	}
	key := fmt.Sprintf("%d:%s:%s:%s:%t", account.ID, identity, openAIQuotaFlightScope(ctx), action, allowMissingWorkspace)
	result, err, _ := s.usageFlight.Do(key, func() (any, error) {
		return s.queryUsageForAccount(ctx, account, allowMissingWorkspace)
	})
	if err != nil {
		return nil, err
	}
	return result.(*OpenAIQuotaUsage), nil
}

func (s *OpenAIQuotaService) queryUsageForAccount(ctx context.Context, account *Account, allowMissingWorkspace bool) (*OpenAIQuotaUsage, error) {
	accountID := account.ID
	accessToken, chatGPTAccountID, proxyURL, fedRAMP, releaseProxy, err := s.prepareQuotaAccountWithLease(ctx, account, allowMissingWorkspace)
	if err != nil {
		return nil, err
	}
	defer releaseProxy()

	client, err := s.privacyClientFactory(proxyURL)
	if err != nil {
		return nil, infraerrors.Newf(http.StatusBadGateway, "OPENAI_QUOTA_CLIENT_ERROR", "failed to build upstream client: %v", err)
	}

	callCtx, cancel := context.WithTimeout(ctx, openaiQuotaUpstreamTimeout)
	defer cancel()
	agentIdentity := s.isAgentIdentityAccount(ctx, accountID)

	ownerID, err := s.quotaSnapshotAccountID(ctx, accountID)
	if err != nil {
		return nil, err
	}
	var payload OpenAIQuotaUsage
	payload.creditsScope = openAICodexCreditsScopeForIdentity(ownerID, chatGPTAccountID, accessToken)
	for recovered := false; ; {
		quotaHeaders, expectedTaskID, headerErr := s.buildCodexQuotaHeaders(callCtx, accountID, accessToken, chatGPTAccountID, fedRAMP)
		if headerErr != nil {
			return nil, infraerrors.Newf(http.StatusBadGateway, "OPENAI_QUOTA_AUTH_FAILED", "failed to build upstream authentication: %v", headerErr)
		}
		// Order quota observations by request start, not response arrival: an
		// in-flight pre-reset response must not revive the ended cycle.
		payload.predictionSampleAt = time.Now().UTC()
		resp, err := client.R().
			SetContext(callCtx).
			SetHeaders(quotaHeaders).
			SetSuccessResult(&payload).
			Get(chatGPTUsageURL)
		if err != nil {
			return nil, infraerrors.Newf(http.StatusBadGateway, "OPENAI_QUOTA_REQUEST_FAILED", "upstream request failed: %v", err)
		}
		if !resp.IsSuccessState() {
			if agentIdentity && !recovered && isAgentIdentityTaskInvalidHTTPResponse(resp.StatusCode, []byte(resp.String())) {
				recovered = true
				if err := s.recoverAgentIdentityTask(ctx, accountID, expectedTaskID); err != nil {
					return nil, infraerrors.Newf(http.StatusBadGateway, "OPENAI_QUOTA_AUTH_FAILED", "agent identity task recovery failed: %v", err)
				}
				continue
			}
			status := resp.StatusCode
			if isOpenAIAutoResetContext(ctx) {
				slog.Warn("openai_quota_query_failed", "account_id", accountID, "status", status, "source", "auto_reset")
				return nil, infraerrors.Newf(mapUpstreamStatus(status), "OPENAI_QUOTA_UPSTREAM_ERROR", "upstream returned %d", status)
			}
			body := truncate(s.redactQuotaErrorBody(ctx, accountID, resp.String()), 240)
			slog.Warn("openai_quota_query_failed", "account_id", accountID, "status", status, "body", body)
			return nil, infraerrors.Newf(mapUpstreamStatus(status), "OPENAI_QUOTA_UPSTREAM_ERROR", "upstream returned %d: %s", status, body)
		}
		break
	}

	observedAt := time.Now().UTC()
	payload.FetchedAt = observedAt.Unix()
	payload.ObservedAtUnixNano = fmt.Sprint(payload.predictionSampleAt.UnixNano())
	s.observeQuotaPrediction(ctx, accountID, &payload, observedAt)
	details := s.queryResetCreditDetails(callCtx, client, accessToken, chatGPTAccountID, fedRAMP, accountID)
	if details != nil {
		payload.autoResetCandidates = details.AutoResetCandidates
		hasDetailCount := details.AvailableCount != nil
		if payload.RateLimitResetCredits == nil {
			payload.RateLimitResetCredits = &OpenAIRateLimitResetCredits{}
		}
		if details.CreditListPresent {
			payload.RateLimitResetCredits.Credits = details.Credits
		}
		switch {
		case hasDetailCount:
			payload.RateLimitResetCredits.AvailableCount = *details.AvailableCount
		case details.CreditListPresent:
			payload.RateLimitResetCredits.AvailableCount = details.AvailableCreditCount
		}
	}
	return &payload, nil
}

// CacheResetCreditsSnapshot persists a complete reset-credit snapshot after an
// explicit UI refresh. Excel and SIWC share their parent's cache. Spark keeps a
// per-account cache.
//
// Missing expiration details leave the old cache intact:
// a snapshot claiming N>0 available credits without their expiration timestamps
// cannot be aged out by readers, so it would keep showing (and offering to
// consume) credits that already expired. Callers must treat this rejection as a
// partial success — the upstream read itself is still valid.
func (s *OpenAIQuotaService) CacheResetCreditsSnapshot(ctx context.Context, accountID int64, credits *OpenAIRateLimitResetCredits) error {
	return s.cacheResetCreditsSnapshot(ctx, accountID, credits, nil)
}

// CacheQuotaRefreshResetCredits persists the reset-credit portion of a quota query.
func (s *OpenAIQuotaService) CacheQuotaRefreshResetCredits(ctx context.Context, accountID int64, usage *OpenAIQuotaUsage) error {
	if usage.siwcParentIdentity != "" {
		ctx = context.WithValue(ctx, siwcQuotaParentIdentityKey{}, usage.siwcParentIdentity)
	}
	return s.CacheResetCreditsSnapshot(ctx, accountID, usage.RateLimitResetCredits)
}

// CacheCreditsSnapshot persists points independently of reset-credit details.
// A successful query with no credits invalidates the previous points snapshot.
func (s *OpenAIQuotaService) CacheCreditsSnapshot(ctx context.Context, accountID int64, usage *OpenAIQuotaUsage) error {
	if err := scopedAccountIDAccess(ctx, s.accountRepo, accountID, scopedAccountOperation(ctx, "openai.quota.read"), true); err != nil {
		return err
	}
	if usage == nil {
		return infraerrors.New(http.StatusBadGateway, "OPENAI_QUOTA_CREDITS_REFRESH_FAILED", "quota usage is missing")
	}
	if usage.siwcParentIdentity != "" {
		ctx = context.WithValue(ctx, siwcQuotaParentIdentityKey{}, usage.siwcParentIdentity)
	}
	ownerID, err := s.quotaSnapshotAccountID(ctx, accountID)
	if err != nil {
		return err
	}
	updates := make(map[string]any)
	account, err := s.accountRepo.GetByID(ctx, ownerID)
	if err != nil {
		return err
	}
	if account != nil && (!account.IsShadow() || account.IsBasispointsExcelShadow()) {
		if windows := buildOpenAIAutoResetUsageUpdates(usage, time.Now()); windows != nil {
			updates = windows
		}
	}
	updates[openaiQuotaCreditsKey] = openAICreditsSnapshot{Credits: usage.Credits, FetchedAt: usage.FetchedAt, ObservedAtUnixNano: usage.ObservedAtUnixNano}
	updates[openAICodexCreditsScopeKey] = usage.creditsScope
	projectionRepo := s.accountRepo
	if adminaccess.RestrictedFromContext(ctx) != nil {
		// Keep identity/order validation without allowing quota reads to write scheduler state.
		projectionRepo = nil
	}
	if accepted, err := projectOpenAIWhamUsage(ctx, projectionRepo, account, usage, updates); err != nil || !accepted {
		return err
	}
	if err := s.accountRepo.UpdateExtra(ctx, ownerID, updates); err != nil {
		return infraerrors.New(http.StatusInternalServerError, "OPENAI_QUOTA_CACHE_WRITE_FAILED", "failed to cache credits").WithCause(err)
	}
	return nil
}

// CachePostResetSnapshot persists the credits and usage windows observed after a reset.
func (s *OpenAIQuotaService) CachePostResetSnapshot(ctx context.Context, accountID int64, usage *OpenAIQuotaUsage) error {
	action := scopedAccountOperation(ctx, "openai.quota.reset")
	ctx = WithScopedAdminAccountOperation(ctx, action)
	if err := scopedAccountIDAccess(ctx, s.accountRepo, accountID, action, true); err != nil {
		return err
	}
	if usage == nil {
		return s.cacheResetCreditsSnapshot(ctx, accountID, nil, nil)
	}
	ownerID, err := s.quotaSnapshotAccountID(ctx, accountID)
	if err != nil {
		return err
	}
	account, err := s.accountRepo.GetByID(ctx, ownerID)
	if err != nil {
		return err
	}
	var updates map[string]any
	if account != nil && (!account.IsShadow() || account.IsBasispointsExcelShadow()) {
		updates = buildOpenAIAutoResetUsageUpdates(usage, time.Now())
	}
	if updates == nil {
		updates = make(map[string]any, 1)
	}
	updates[openaiQuotaCreditsKey] = openAICreditsSnapshot{Credits: usage.Credits, FetchedAt: usage.FetchedAt, ObservedAtUnixNano: usage.ObservedAtUnixNano}
	updates[openAICodexCreditsScopeKey] = usage.creditsScope
	if accepted, err := projectOpenAIWhamUsage(ctx, s.accountRepo, account, usage, updates); err != nil || !accepted {
		return err
	}
	// Persist the accepted usage even when reset-card details are unavailable.
	credits := usage.RateLimitResetCredits
	if credits == nil || credits.AvailableCount > 0 && len(credits.Credits) == 0 {
		if err := s.accountRepo.UpdateExtra(ctx, ownerID, updates); err != nil {
			return err
		}
		return s.cacheResetCreditsSnapshot(ctx, ownerID, credits, nil)
	}
	updates[openaiQuotaResetCreditsKey] = credits
	if err := s.accountRepo.UpdateExtra(ctx, ownerID, updates); err != nil {
		return infraerrors.New(
			http.StatusInternalServerError,
			"OPENAI_QUOTA_CACHE_WRITE_FAILED",
			"failed to cache reset-credit details",
		).WithCause(err)
	}
	return nil
}

func (s *OpenAIQuotaService) cacheResetCreditsSnapshot(ctx context.Context, accountID int64, credits *OpenAIRateLimitResetCredits, updates map[string]any) error {
	if err := scopedAccountIDAccess(ctx, s.accountRepo, accountID, scopedAccountOperation(ctx, "openai.quota.read"), true); err != nil {
		return err
	}
	if credits == nil || (credits.AvailableCount > 0 && len(credits.Credits) == 0) {
		return infraerrors.New(
			http.StatusBadGateway,
			"OPENAI_QUOTA_RESET_CREDITS_REFRESH_FAILED",
			"failed to refresh reset-credit expiration details; cached data was preserved",
		)
	}
	if _, err := s.quotaSnapshotAccountID(ctx, accountID); err != nil {
		return err
	}
	if updates == nil {
		updates = make(map[string]any, 1)
	}
	updates[openaiQuotaResetCreditsKey] = credits
	if err := s.updateOAuthSnapshot(ctx, accountID, updates); err != nil {
		return infraerrors.New(
			http.StatusInternalServerError,
			"OPENAI_QUOTA_CACHE_WRITE_FAILED",
			"failed to cache reset-credit details",
		).WithCause(err)
	}
	return nil
}

type siwcQuotaParentIdentityKey struct{}

// quotaSnapshotAccountID resolves the shared quota resource for Excel and SIWC.
// Spark keeps a separate display cache.
func (s *OpenAIQuotaService) quotaSnapshotAccountID(ctx context.Context, accountID int64) (int64, error) {
	if s == nil || s.accountRepo == nil {
		return 0, infraerrors.New(http.StatusInternalServerError, "OPENAI_QUOTA_NOT_CONFIGURED", "openai quota service is not configured")
	}
	account, err := s.accountRepo.GetByID(ctx, accountID)
	if err != nil {
		return 0, infraerrors.Newf(http.StatusNotFound, "OPENAI_QUOTA_ACCOUNT_NOT_FOUND", "account not found: %v", err)
	}
	if account == nil {
		return 0, infraerrors.New(http.StatusNotFound, "OPENAI_QUOTA_ACCOUNT_NOT_FOUND", "account not found")
	}
	if !matchesSIWCUsageSourceBinding(ctx, account) {
		return 0, errSIWCQuotaUnavailable
	}
	if account.IsSIWCShadow() {
		action := scopedAccountOperation(ctx, "openai.quota.read")
		if action == "openai.quota.reset" {
			return 0, errSIWCQuotaResetUnsupported
		}
		expected, _ := ctx.Value(siwcQuotaParentIdentityKey{}).(string)
		if expected != "" && expected != account.GetCredential(SIWCShadowParentIdentityCredentialKey) {
			return 0, errSIWCQuotaUnavailable
		}
		parent, err := resolveSIWCQuotaParent(ctx, s.accountRepo, account, action)
		if err != nil {
			return 0, err
		}
		return parent.ID, nil
	}
	if account.IsOpenAISiwc() {
		return 0, errSIWCQuotaUnavailable
	}
	if !account.IsBasispointsExcelShadow() {
		return accountID, nil
	}
	if !account.IsOpenAIOAuth() {
		return 0, infraerrors.New(http.StatusBadRequest, "OPENAI_QUOTA_INVALID_TYPE", "Excel shadow is not an OpenAI OAuth account")
	}
	parent, err := resolveExcelQuotaSnapshotAccount(ctx, s.accountRepo, account)
	if err != nil {
		return 0, infraerrors.Newf(http.StatusBadGateway, "OPENAI_QUOTA_SHADOW_RESOLVE_FAILED", "failed to resolve shadow account: %v", err)
	}
	return parent.ID, nil
}

func (s *OpenAIQuotaService) queryResetCreditDetails(ctx context.Context, client *req.Client, accessToken, chatGPTAccountID string, fedRAMP bool, accountID int64) *openAIRateLimitResetCreditDetails {
	quotaHeaders, _, headerErr := s.buildCodexQuotaHeaders(ctx, accountID, accessToken, chatGPTAccountID, fedRAMP)
	if headerErr != nil {
		slog.Warn("openai_quota_reset_credit_details_auth_failed", "account_id", accountID, "error", headerErr)
		return nil
	}
	resp, err := client.R().
		SetContext(ctx).
		SetHeaders(quotaHeaders).
		Get(chatGPTRateLimitCreditsURL)
	if err != nil {
		slog.Warn("openai_quota_reset_credit_details_failed", "account_id", accountID, "error", err)
		return nil
	}
	if !resp.IsSuccessState() {
		slog.Warn("openai_quota_reset_credit_details_failed", "account_id", accountID, "status", resp.StatusCode)
		return nil
	}

	details, err := parseOpenAIRateLimitResetCreditDetails(resp.Bytes())
	if err != nil {
		slog.Warn("openai_quota_reset_credit_details_parse_failed", "account_id", accountID, "error", err)
		if details.AvailableCount == nil {
			return nil
		}
	}
	if details.AvailableCount == nil && !details.CreditListPresent {
		return nil
	}
	return &details
}

// ResetCredit consumes one rate_limit_reset_credit for the given OpenAI account.
// It targets the credit that expires first when the credit details name it,
// and otherwise lets upstream choose. The redeem_request_id is auto-generated
// (uuid-like) — upstream uses it for idempotency. Returns the consumed credit
// metadata so the UI can refresh.
func (s *OpenAIQuotaService) ResetCredit(ctx context.Context, accountID int64) (*OpenAIQuotaResetResult, error) {
	redeemRequestID, err := generateRedeemRequestID()
	if err != nil {
		return nil, infraerrors.Newf(http.StatusInternalServerError, "OPENAI_QUOTA_REDEEM_ID_FAILED", "failed to generate redeem id: %v", err)
	}
	return s.resetCredit(ctx, accountID, "", redeemRequestID, false)
}

// ResetCreditTargeted 使用固定卡 ID 与兑换 ID执行自动消费。调用方必须在重试时
// 复用同一组参数；本方法不会回退到不带 credit_id 的旧消费方式。
func (s *OpenAIQuotaService) ResetCreditTargeted(ctx context.Context, accountID int64, creditID, redeemRequestID string) (*OpenAIQuotaResetResult, error) {
	creditID = strings.TrimSpace(creditID)
	redeemRequestID = strings.TrimSpace(redeemRequestID)
	if creditID == "" || redeemRequestID == "" {
		return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_QUOTA_TARGETED_RESET_INVALID", "credit_id and redeem_request_id are required")
	}
	return s.resetCredit(ctx, accountID, creditID, redeemRequestID, true)
}

func (s *OpenAIQuotaService) resetCredit(ctx context.Context, accountID int64, creditID, redeemRequestID string, targeted bool) (*OpenAIQuotaResetResult, error) {
	ctx = WithScopedAdminAccountOperation(ctx, "openai.quota.reset")
	if err := scopedAccountIDAccess(ctx, s.accountRepo, accountID, "openai.quota.reset", false); err != nil {
		return nil, err
	}
	predictionEligible := false
	// Excel acts on its validated shared parent resource. Other shadows cannot
	// reset quota. Load and relationship failures stop before any upstream call.
	if s.accountRepo != nil {
		acc, loadErr := s.accountRepo.GetByID(ctx, accountID)
		if loadErr != nil {
			return nil, infraerrors.Newf(http.StatusNotFound, "OPENAI_QUOTA_ACCOUNT_NOT_FOUND", "account not found: %v", loadErr)
		}
		if acc == nil {
			return nil, ErrAccountNotFound
		}
		if acc.IsShadow() {
			if acc.IsSIWCShadow() {
				return nil, errSIWCQuotaResetUnsupported
			}
			if !acc.IsBasispointsExcelShadow() {
				return nil, ErrSparkShadowResetNotSupported
			}
			if acc.Platform != PlatformOpenAI || acc.Type != AccountTypeOAuth || acc.QuotaDimensionOrDefault() != QuotaDimensionGlobal {
				return nil, infraerrors.BadRequest("OPENAI_QUOTA_INVALID_TYPE", "invalid Excel shadow identity")
			}
			parent, err := resolveCredentialAccount(ctx, s.accountRepo, acc)
			if err != nil {
				return nil, err
			}
			accountID, acc = parent.ID, parent
		}
		predictionEligible = acc != nil && acc.IsOpenAIOAuth() && !IsOpenAIWebAccount(acc)
	}

	accessToken, chatGPTAccountID, proxyURL, fedRAMP, releaseProxy, err := s.prepareUpstreamCallWithLease(ctx, accountID)
	if err != nil {
		return nil, err
	}
	defer releaseProxy()

	client, err := s.privacyClientFactory(proxyURL)
	if err != nil {
		return nil, infraerrors.Newf(http.StatusBadGateway, "OPENAI_QUOTA_CLIENT_ERROR", "failed to build upstream client: %v", err)
	}

	var prepared *QuotaPredictionResetPreparation
	if predictionEligible && s.quotaPredictionService != nil {
		sample, _ := ctx.Value(quotaResetSampleKey{}).(quotaResetSample)
		fresh := false
		if sample.accountID == accountID && sample.usage != nil {
			at := time.Unix(sample.usage.FetchedAt, 0)
			p := openAIQuotaLongProgress(sample.usage.RateLimit, at)
			now := time.Now()
			duration, valid := codexWindowDuration(p, usagePredictionWindow)
			fresh = p != nil && valid && p.ResetsAt != nil && !at.After(now) && now.Sub(at) <= 5*time.Minute && at.Before(*p.ResetsAt) && !p.ResetsAt.Add(-duration).After(at)
			if fresh {
				s.observeQuotaPrediction(ctx, accountID, sample.usage, at)
			}
		}
		if !fresh {
			sample.usage, _ = s.QueryUsage(ctx, accountID)
		}
		var fallback *QuotaPredictionCycle
		if sample.usage != nil {
			at := time.Unix(sample.usage.FetchedAt, 0)
			p := openAIQuotaLongProgress(sample.usage.RateLimit, at)
			duration, valid := codexWindowDuration(p, usagePredictionWindow)
			now := time.Now()
			if p != nil && valid && p.ResetsAt != nil && !at.After(now) && now.Sub(at) <= 5*time.Minute && at.Before(*p.ResetsAt) && !p.ResetsAt.Add(-duration).After(at) {
				start := p.ResetsAt.Add(-duration)
				fallback = &QuotaPredictionCycle{CycleID: fmt.Sprintf("%d:%d:%d", *p.WindowMinutes, p.ResetsAt.UnixNano(), start.UnixNano()), Start: start, ResetAt: *p.ResetsAt, WindowMinutes: *p.WindowMinutes, MaxUsedPercent: p.Utilization, Latest: QuotaPredictionObservation{Time: at, Percent: p.Utilization}}
			}
		}
		prepared = s.quotaPredictionService.PrepareResetCycle(ctx, accountID, time.Now(), fallback)
	}
	callCtx, cancel := context.WithTimeout(ctx, openaiQuotaUpstreamTimeout)
	defer cancel()
	agentIdentity := s.isAgentIdentityAccount(ctx, accountID)
	if !targeted {
		// A manual reset spends the credit that expires first, like the automatic reset.
		creditID = earliestOpenAIResetCreditID(s.queryResetCreditDetails(callCtx, client, accessToken, chatGPTAccountID, fedRAMP, accountID))
	}

	var payload OpenAIQuotaResetResult
	for recovered := false; ; {
		headers, expectedTaskID, headerErr := s.buildCodexQuotaHeaders(callCtx, accountID, accessToken, chatGPTAccountID, fedRAMP)
		if headerErr != nil {
			return nil, infraerrors.Newf(http.StatusBadGateway, "OPENAI_QUOTA_AUTH_FAILED", "failed to build upstream authentication: %v", headerErr)
		}
		headers["content-type"] = "application/json"
		body := map[string]string{"redeem_request_id": redeemRequestID}
		if creditID != "" {
			body["credit_id"] = creditID
		}
		resp, err := client.R().
			SetContext(callCtx).
			SetHeaders(headers).
			SetBody(body).
			SetSuccessResult(&payload).
			Post(chatGPTRateLimitResetURL)
		if err != nil {
			return nil, infraerrors.Newf(http.StatusBadGateway, "OPENAI_QUOTA_RESET_REQUEST_FAILED", "upstream request failed: %v", err)
		}
		if !resp.IsSuccessState() {
			if agentIdentity && !recovered && isAgentIdentityTaskInvalidHTTPResponse(resp.StatusCode, []byte(resp.String())) {
				recovered = true
				if err := s.recoverAgentIdentityTask(ctx, accountID, expectedTaskID); err != nil {
					return nil, infraerrors.Newf(http.StatusBadGateway, "OPENAI_QUOTA_AUTH_FAILED", "agent identity task recovery failed: %v", err)
				}
				continue
			}
			status := resp.StatusCode
			if targeted {
				slog.Warn("openai_quota_targeted_reset_failed", "account_id", accountID, "status", status)
				return nil, infraerrors.Newf(mapUpstreamStatus(status), "OPENAI_QUOTA_RESET_UPSTREAM_ERROR", "upstream returned %d", status)
			}
			body := truncate(s.redactQuotaErrorBody(callCtx, accountID, resp.String()), 240)
			slog.Warn("openai_quota_reset_failed", "account_id", accountID, "status", status, "body", body)
			return nil, infraerrors.Newf(mapUpstreamStatus(status), "OPENAI_QUOTA_RESET_UPSTREAM_ERROR", "upstream returned %d: %s", status, body)
		}
		break
	}

	if quotaPredictionLongWindowReset(&payload) {
		s.quotaPredictionService.CompleteReset(ctx, accountID, prepared, time.Now().UTC())
	}
	slog.Info("openai_quota_reset_success",
		"account_id", accountID,
		"code", payload.Code,
		"windows_reset", payload.WindowsReset,
	)
	return &payload, nil
}

// prepareUpstreamCall loads the account, validates it, obtains a fresh access
// token via the shared TokenProvider, and resolves the chatgpt-account-id and
// proxy URL. Centralized so QueryUsage / ResetCredit share validation.
func (s *OpenAIQuotaService) prepareUpstreamCallWithLease(ctx context.Context, accountID int64) (accessToken, chatGPTAccountID, proxyURL string, fedRAMP bool, release func(), err error) {
	account, err := s.loadQuotaAccount(ctx, accountID)
	if err != nil {
		return "", "", "", false, func() {}, err
	}
	return s.prepareQuotaAccountWithLease(ctx, account, false)
}

func (s *OpenAIQuotaService) loadQuotaAccount(ctx context.Context, accountID int64) (*Account, error) {
	if s == nil || s.accountRepo == nil || s.privacyClientFactory == nil {
		return nil, infraerrors.New(http.StatusInternalServerError, "OPENAI_QUOTA_NOT_CONFIGURED", "openai quota service is not configured")
	}
	account, err := s.accountRepo.GetByID(ctx, accountID)
	if err != nil {
		return nil, infraerrors.Newf(http.StatusNotFound, "OPENAI_QUOTA_ACCOUNT_NOT_FOUND", "account not found: %v", err)
	}
	if account == nil {
		return nil, infraerrors.New(http.StatusNotFound, "OPENAI_QUOTA_ACCOUNT_NOT_FOUND", "account not found")
	}
	if !matchesSIWCUsageSourceBinding(ctx, account) {
		return nil, errSIWCQuotaUnavailable
	}
	return account, nil
}

func (s *OpenAIQuotaService) prepareQuotaAccountWithLease(ctx context.Context, account *Account, allowMissingWorkspace bool) (accessToken, chatGPTAccountID, proxyURL string, fedRAMP bool, release func(), err error) {
	if err := scopedAccountAccess(ctx, s.accountRepo, account, scopedAccountOperation(ctx, "openai.quota.read"), true); err != nil {
		return "", "", "", false, func() {}, err
	}
	if account.IsOpenAISiwc() {
		return "", "", "", false, func() {}, ErrOpenAISiwcInferenceUnavailable
	}
	if account.Platform != PlatformOpenAI {
		return "", "", "", false, func() {}, infraerrors.New(http.StatusBadRequest, "OPENAI_QUOTA_INVALID_PLATFORM", "account is not an OpenAI account")
	}
	if !account.IsOpenAIOAuth() {
		return "", "", "", false, func() {}, infraerrors.New(http.StatusBadRequest, "OPENAI_QUOTA_INVALID_TYPE", "account is not an OAuth account")
	}

	// Spark shadow accounts do not hold their own credentials; resolve to the
	// parent account so that chatgpt_account_id / access_token / proxy all come
	// from the parent. This must happen BEFORE the chatgpt_account_id check.
	if account.IsShadow() {
		resolve := resolveCredentialAccount
		if account.IsBasispointsExcelShadow() {
			resolve = resolveExcelQuotaSnapshotAccount
		}
		resolved, rerr := resolve(ctx, s.accountRepo, account)
		if rerr != nil {
			return "", "", "", false, func() {}, infraerrors.Newf(http.StatusBadGateway, "OPENAI_QUOTA_SHADOW_RESOLVE_FAILED", "failed to resolve shadow account: %v", rerr)
		}
		account = resolved
		if err := scopedAccountAccess(ctx, s.accountRepo, account, scopedAccountOperation(ctx, "openai.quota.read"), false); err != nil {
			return "", "", "", false, func() {}, err
		}
	}

	chatGPTAccountID = strings.TrimSpace(account.GetCredential("chatgpt_account_id"))
	if chatGPTAccountID == "" && IsOpenAIWebAccount(account) {
		if credential, err := OpenAIWebSessionCredentialFromAccount(account); err == nil {
			chatGPTAccountID = strings.TrimSpace(credential.ChatGPTAccountID)
			if chatGPTAccountID == "" {
				chatGPTAccountID = strings.TrimSpace(credential.OrganizationID)
			}
		}
	}
	if chatGPTAccountID == "" {
		// Fall back to organization_id — some legacy accounts only persisted poid.
		chatGPTAccountID = strings.TrimSpace(account.GetCredential("organization_id"))
	}
	if chatGPTAccountID == "" && !allowMissingWorkspace {
		return "", "", "", false, func() {}, infraerrors.New(http.StatusBadRequest, "OPENAI_QUOTA_MISSING_ACCOUNT_ID", "chatgpt_account_id is missing; please re-authorize this account")
	}

	if !account.IsOpenAIAgentIdentity() {
		if s.tokenProvider == nil {
			return "", "", "", false, func() {}, infraerrors.New(http.StatusInternalServerError, "OPENAI_QUOTA_NOT_CONFIGURED", "openai quota token provider is not configured")
		}
		accessToken, err = s.tokenProvider.GetAccessToken(ctx, account)
		if err != nil {
			return "", "", "", false, func() {}, infraerrors.Newf(http.StatusBadGateway, "OPENAI_QUOTA_TOKEN_UNAVAILABLE", "failed to acquire access token: %v", err)
		}
		if strings.TrimSpace(accessToken) == "" {
			return "", "", "", false, func() {}, infraerrors.New(http.StatusBadGateway, "OPENAI_QUOTA_TOKEN_UNAVAILABLE", "access token is empty")
		}
	}
	fedRAMP = account.IsChatGPTAccountFedRAMP()

	proxyAccount := account
	if account.ProxyID != nil && account.Proxy == nil && s.proxyRepo != nil {
		proxy, proxyErr := s.proxyRepo.GetByID(ctx, *account.ProxyID)
		if proxyErr != nil {
			return "", "", "", false, func() {}, infraerrors.Newf(http.StatusBadGateway, "OPENAI_QUOTA_PROXY_UNAVAILABLE", "failed to load quota proxy: %v", proxyErr)
		}
		if proxy != nil {
			accountCopy := *account
			accountCopy.Proxy = proxy
			proxyAccount = &accountCopy
		}
	}
	var releaseProxy func()
	if s.proxyResolver != nil {
		proxyURL, releaseProxy, err = s.proxyResolver.ResolveURLWithLease(ctx, proxyAccount, chatGPTUsageURL)
	} else {
		proxyURL, err = ResolveAccountProxyURL(ctx, nil, proxyAccount, chatGPTUsageURL)
		releaseProxy = func() {}
	}
	if err != nil {
		return "", "", "", false, func() {}, infraerrors.Newf(http.StatusBadGateway, "OPENAI_QUOTA_PROXY_UNAVAILABLE", "failed to resolve quota proxy: %v", err)
	}

	return accessToken, chatGPTAccountID, proxyURL, fedRAMP, releaseProxy, nil
}

func (s *OpenAIQuotaService) prepareUpstreamCall(ctx context.Context, accountID int64) (accessToken, chatGPTAccountID, proxyURL string, fedRAMP bool, err error) {
	accessToken, chatGPTAccountID, proxyURL, fedRAMP, release, err := s.prepareUpstreamCallWithLease(ctx, accountID)
	if release != nil {
		release()
	}
	return accessToken, chatGPTAccountID, proxyURL, fedRAMP, err
}

func (s *OpenAIQuotaService) recoverAgentIdentityTask(ctx context.Context, accountID int64, expectedTaskID string) error {
	if s == nil || s.accountRepo == nil {
		return fmt.Errorf("account repository is unavailable")
	}
	account, err := s.accountRepo.GetByID(ctx, accountID)
	if err != nil || account == nil {
		return fmt.Errorf("account is unavailable")
	}
	if scopeErr := scopedAccountAccess(ctx, s.accountRepo, account, scopedAccountOperation(ctx, "openai.quota.read"), true); scopeErr != nil {
		return scopeErr
	}
	if account.IsShadow() {
		account, err = resolveCredentialAccount(ctx, s.accountRepo, account)
		if err != nil || account == nil {
			return fmt.Errorf("credential account is unavailable")
		}
	}
	if scopeErr := scopedAccountAccess(ctx, s.accountRepo, account, scopedAccountOperation(ctx, "openai.quota.read"), false); scopeErr != nil {
		return scopeErr
	}
	if !account.IsOpenAIAgentIdentity() {
		return nil
	}
	return ensureAgentIdentityTaskForAccount(ctx, s.accountRepo, s.agentIdentityWS, &s.agentIdentityTaskMu, account, expectedTaskID)
}

func (s *OpenAIQuotaService) isAgentIdentityAccount(ctx context.Context, accountID int64) bool {
	if s == nil || s.accountRepo == nil {
		return false
	}
	account, err := s.accountRepo.GetByID(ctx, accountID)
	if err != nil || account == nil {
		return false
	}
	if account.IsShadow() {
		account, err = resolveCredentialAccount(ctx, s.accountRepo, account)
		if err != nil || account == nil {
			return false
		}
	}
	return account.IsOpenAIAgentIdentity()
}

func (s *OpenAIQuotaService) buildCodexQuotaHeaders(ctx context.Context, accountID int64, accessToken, chatGPTAccountID string, fedRAMP bool) (map[string]string, string, error) {
	headers := buildCodexCommonHeaders(accessToken, chatGPTAccountID, fedRAMP)
	if s == nil || s.accountRepo == nil {
		if adminaccess.RestrictedFromContext(ctx) != nil {
			return nil, "", infraerrors.NotFound("SCOPED_ACCOUNT_NOT_FOUND", "账户不存在")
		}
		return headers, "", nil
	}
	account, err := s.accountRepo.GetByID(ctx, accountID)
	if scopeErr := scopedAccountAccess(ctx, s.accountRepo, account, scopedAccountOperation(ctx, "openai.quota.read"), true); scopeErr != nil {
		return nil, "", scopeErr
	}
	if err != nil || account == nil {
		if adminaccess.RestrictedFromContext(ctx) != nil {
			return nil, "", infraerrors.NotFound("SCOPED_ACCOUNT_NOT_FOUND", "账户不存在")
		}
		if strings.TrimSpace(accessToken) == "" {
			return nil, "", fmt.Errorf("agent identity account credentials are unavailable")
		}
		return headers, "", nil
	}
	if account.IsShadow() {
		if resolved, resolveErr := resolveCredentialAccount(ctx, s.accountRepo, account); resolveErr == nil && resolved != nil {
			account = resolved
			if scopeErr := scopedAccountAccess(ctx, s.accountRepo, account, scopedAccountOperation(ctx, "openai.quota.read"), false); scopeErr != nil {
				return nil, "", scopeErr
			}
		} else if adminaccess.RestrictedFromContext(ctx) != nil {
			return nil, "", infraerrors.NotFound("SCOPED_ACCOUNT_NOT_FOUND", "账户不存在")
		} else if strings.TrimSpace(accessToken) == "" {
			return nil, "", fmt.Errorf("agent identity shadow credentials are unavailable")
		}
	}
	if !account.IsOpenAIAgentIdentity() {
		return headers, "", nil
	}
	if err := ensureAgentIdentityTaskForAccount(ctx, s.accountRepo, s.agentIdentityWS, &s.agentIdentityTaskMu, account, ""); err != nil {
		return nil, "", err
	}
	key, err := agentIdentityKeyFromAccount(account)
	if err != nil {
		return nil, "", err
	}
	assertion, err := buildAgentAssertion(key, time.Now())
	if err != nil {
		return nil, "", err
	}
	headers["authorization"] = assertion
	return headers, key.taskID, nil
}

func (s *OpenAIQuotaService) redactQuotaErrorBody(ctx context.Context, accountID int64, body string) string {
	if s == nil || s.accountRepo == nil {
		return body
	}
	account, err := s.accountRepo.GetByID(ctx, accountID)
	if err != nil || account == nil {
		return body
	}
	return string(redactAgentIdentitySensitiveBodyForAccount(ctx, s.accountRepo, account, []byte(body)))
}

// buildCodexCommonHeaders sets the request headers expected by the chatgpt.com
// backend so calls succeed past Cloudflare/WASM checks.
func buildCodexCommonHeaders(accessToken, chatGPTAccountID string, fedRAMP bool) map[string]string {
	headers := map[string]string{
		"authorization":      "Bearer " + accessToken,
		"chatgpt-account-id": chatGPTAccountID,
		"openai-beta":        openaiQuotaCodexBeta,
		"oai-language":       openaiQuotaCodexLanguageTag,
		"originator":         openaiQuotaCodexOriginator,
		"accept":             "application/json",
		"sec-fetch-site":     openaiQuotaSecFetchSite,
		"sec-fetch-mode":     openaiQuotaSecFetchMode,
		"sec-fetch-dest":     openaiQuotaSecFetchDest,
		"priority":           "u=4, i",
	}
	if fedRAMP {
		headers["x-openai-fedramp"] = "true"
	}
	return headers
}

// generateRedeemRequestID produces a UUID-v4-shaped string without pulling in a
// new dependency. ChatGPT uses this as an idempotency key for the consume call.
func generateRedeemRequestID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	// Set version (4) and variant (RFC 4122) bits.
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	hexStr := hex.EncodeToString(b)
	return fmt.Sprintf("%s-%s-%s-%s-%s", hexStr[0:8], hexStr[8:12], hexStr[12:16], hexStr[16:20], hexStr[20:]), nil
}

// buildCodexSparkWindowExtraUpdates extracts Codex Spark usage windows from the
// /wham/usage response body's additional_rate_limits, matching the entry with
// MeteredFeature == "codex_bengalfox". It produces plain codex_* keys (NOT the
// Method-Z "codex_spark_" prefix) so that a spark shadow account's extra map
// is populated with the same key names used by the scheduling / frontend layers.
// Returns nil when no codex_bengalfox entry is present or when the RateLimit
// yields no window data.
func buildCodexSparkWindowExtraUpdates(usage *OpenAIQuotaUsage, now time.Time) map[string]any {
	if usage == nil {
		return nil
	}
	var spark *OpenAIRateLimit
	for i := range usage.AdditionalRateLimits {
		a := usage.AdditionalRateLimits[i]
		if a.MeteredFeature == "codex_bengalfox" {
			spark = a.RateLimit
			break
		}
	}
	if spark == nil {
		return nil
	}

	// Reuse OpenAICodexUsageSnapshot / Normalize to map primary/secondary windows
	// to canonical 5h/7d buckets (same logic as probeOpenAICodexSnapshot).
	snap := &OpenAICodexUsageSnapshot{}
	if w := spark.PrimaryWindow; w != nil {
		p := w.UsedPercent
		snap.PrimaryUsedPercent = &p
		ra := int(w.ResetAfterSeconds)
		snap.PrimaryResetAfterSeconds = &ra
		if w.ResetAt > 0 {
			reset := time.Unix(w.ResetAt, 0).UTC()
			snap.PrimaryResetAt = &reset
		}
		wm := int(w.LimitWindowSeconds / 60)
		snap.PrimaryWindowMinutes = &wm
	}
	if w := spark.SecondaryWindow; w != nil {
		p := w.UsedPercent
		snap.SecondaryUsedPercent = &p
		ra := int(w.ResetAfterSeconds)
		snap.SecondaryResetAfterSeconds = &ra
		if w.ResetAt > 0 {
			reset := time.Unix(w.ResetAt, 0).UTC()
			snap.SecondaryResetAt = &reset
		}
		wm := int(w.LimitWindowSeconds / 60)
		snap.SecondaryWindowMinutes = &wm
	}

	normalized := snap.Normalize()
	if normalized == nil {
		return nil
	}

	updates := make(map[string]any)
	if normalized.Used5hPercent != nil {
		updates["codex_5h_used_percent"] = *normalized.Used5hPercent
	}
	if normalized.Reset5hSeconds != nil {
		updates["codex_5h_reset_after_seconds"] = *normalized.Reset5hSeconds
	}
	if normalized.Window5hMinutes != nil {
		updates["codex_5h_window_minutes"] = *normalized.Window5hMinutes
	}
	if normalized.Used7dPercent != nil {
		updates["codex_7d_used_percent"] = *normalized.Used7dPercent
	}
	if normalized.Reset7dSeconds != nil {
		updates["codex_7d_reset_after_seconds"] = *normalized.Reset7dSeconds
	}
	if normalized.Window7dMinutes != nil {
		updates["codex_7d_window_minutes"] = *normalized.Window7dMinutes
	}
	if normalized.Reset5hAt != nil {
		updates["codex_5h_reset_at"] = normalized.Reset5hAt.UTC().Format(time.RFC3339)
		updates["codex_5h_reset_at_relative"] = false
	} else if r := codexResetAtRFC3339(now, normalized.Reset5hSeconds); r != nil {
		updates["codex_5h_reset_at"] = *r
		updates["codex_5h_reset_at_relative"] = true
	}
	if normalized.Reset7dAt != nil {
		updates["codex_7d_reset_at"] = normalized.Reset7dAt.UTC().Format(time.RFC3339)
		updates["codex_7d_reset_at_relative"] = false
	} else if r := codexResetAtRFC3339(now, normalized.Reset7dSeconds); r != nil {
		updates["codex_7d_reset_at"] = *r
		updates["codex_7d_reset_at_relative"] = true
	}
	if len(updates) == 0 {
		return nil
	}
	updates["codex_usage_updated_at"] = now.Format(time.RFC3339)
	return updates
}

// mapUpstreamStatus collapses upstream HTTP statuses into a stable set we
// surface from the admin handler. 4xx upstream errors are surfaced as 502
// (BadGateway) so callers can distinguish "your input is bad" (400) from
// "upstream said no" (502); 401/403 are bubbled directly to hint at re-auth.
func mapUpstreamStatus(status int) int {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return status
	case status == http.StatusTooManyRequests:
		return http.StatusTooManyRequests
	case status >= 400 && status < 500:
		return http.StatusBadGateway
	case status >= 500:
		return http.StatusBadGateway
	default:
		return http.StatusBadGateway
	}
}
