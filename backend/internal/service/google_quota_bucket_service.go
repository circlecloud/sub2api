package service

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const googleQuotaBucketFetchTimeout = 30 * time.Second

// GoogleQuotaBucketAccountReader deliberately exposes no account or settings writes.
type GoogleQuotaBucketAccountReader interface {
	GetAccount(ctx context.Context, id int64) (*Account, error)
}

type GoogleQuotaBucket struct {
	GroupKey         string `json:"group_key"`
	Window           string `json:"window"`
	BucketID         string `json:"bucket_id"`
	DisplayName      string `json:"display_name"`
	GroupName        string `json:"group_name"`
	GroupDescription string `json:"group_description"`
	Mappable         bool   `json:"mappable"`
	Warning          string `json:"warning,omitempty"`
}

type GoogleQuotaBucketFetchResult struct {
	Buckets []GoogleQuotaBucket `json:"buckets"`
}

// GoogleQuotaBucketService discovers candidates without observing usage or saving settings.
// The shared token provider may perform its normal OAuth refresh and token cache updates.
type GoogleQuotaBucketService struct {
	ideManagement *AntigravityIDEManagement
	accounts      GoogleQuotaBucketAccountReader
	tokens        GoogleModelListTokenProvider
	proxyResolver *ProxyResolver
	fetchSummary  func(ctx context.Context, proxyURL, token, projectID string) (*antigravity.QuotaSummaryResponse, error)
}

func NewGoogleQuotaBucketService(accounts GoogleQuotaBucketAccountReader, tokens GoogleModelListTokenProvider, proxyResolver *ProxyResolver) *GoogleQuotaBucketService {
	return &GoogleQuotaBucketService{
		accounts: accounts, tokens: tokens, proxyResolver: proxyResolver,
		fetchSummary: func(ctx context.Context, proxyURL, token, projectID string) (*antigravity.QuotaSummaryResponse, error) {
			client, err := antigravity.NewClient(proxyURL)
			if err != nil {
				return nil, err
			}
			// Match the usage fetcher's production-first BaseURLs and configured overrides.
			return client.RetrieveUserQuotaSummary(ctx, token, projectID)
		},
	}
}

func (s *GoogleQuotaBucketService) Fetch(ctx context.Context, accountID int64) (*GoogleQuotaBucketFetchResult, error) {
	if accountID <= 0 {
		return nil, infraerrors.BadRequest("INVALID_GOOGLE_QUOTA_BUCKET_ACCOUNT", "account_id must be a positive integer")
	}
	if s == nil || s.accounts == nil || s.tokens == nil || s.fetchSummary == nil {
		return nil, infraerrors.InternalServer("GOOGLE_QUOTA_BUCKET_NOT_CONFIGURED", "Google quota bucket dependencies are not configured")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, googleQuotaBucketFetchTimeout)
	defer cancel()

	account, err := s.accounts.GetAccount(ctx, accountID)
	if err != nil || account == nil {
		return nil, infraerrors.BadRequest("INVALID_GOOGLE_QUOTA_BUCKET_ACCOUNT", "Antigravity account not found")
	}
	// Bucket identities do not depend on the account's subscription tier.
	if !isGoogleModelListSourceAccount(account) {
		return nil, infraerrors.BadRequest("INVALID_GOOGLE_QUOTA_BUCKET_ACCOUNT", "account must be an active Antigravity OAuth account with credentials")
	}
	token, err := s.tokens.GetAccessToken(ctx, account)
	if err != nil || strings.TrimSpace(token) == "" {
		return nil, googleQuotaBucketFetchError()
	}
	targetURL := antigravity.CloudCodeBaseURL
	if len(antigravity.BaseURLs) > 0 {
		targetURL = antigravity.BaseURLs[0]
	}
	proxyURL, err := ResolveAccountProxyURL(ctx, s.proxyResolver, account, targetURL)
	if err != nil {
		return nil, googleQuotaBucketFetchError()
	}
	var summary *antigravity.QuotaSummaryResponse
	if account.UsesAntigravityIDE() {
		summary, err = antigravityIDEManagementOrDefault(s.ideManagement).RetrieveUserQuotaSummary(ctx, token, antigravityIDEConfiguredProjectID(account), proxyURL)
	} else {
		summary, err = s.fetchSummary(ctx, proxyURL, token, account.GetCredential("project_id"))
	}
	if err != nil {
		return nil, googleQuotaBucketFetchError()
	}
	if summary != nil {
		for _, group := range summary.Groups {
			if err := validateAntigravityQuotaGroupDescription(group.Description); err != nil {
				return nil, googleQuotaBucketFetchError()
			}
		}
	}
	return googleQuotaBucketsFromSummary(summary), nil
}

func googleQuotaBucketFetchError() error {
	// Upstream bodies and transport errors can contain tokens, proxy URLs or account data.
	return infraerrors.New(http.StatusBadGateway, "GOOGLE_QUOTA_BUCKET_FETCH_FAILED", "Failed to retrieve Antigravity quota buckets")
}

func googleQuotaBucketsFromSummary(summary *antigravity.QuotaSummaryResponse) *GoogleQuotaBucketFetchResult {
	result := &GoogleQuotaBucketFetchResult{Buckets: []GoogleQuotaBucket{}}
	if summary == nil {
		return result
	}
	for _, group := range summary.Groups {
		key := antigravityQuotaGroupKey(group)
		for _, bucket := range group.Buckets {
			candidate := GoogleQuotaBucket{
				GroupKey: key, Window: bucket.Window, BucketID: bucket.BucketID,
				DisplayName: bucket.DisplayName, GroupName: group.DisplayName, GroupDescription: group.Description, Mappable: key != "",
			}
			if candidate.Mappable {
				candidate.Window = normalizeAntigravityQuotaIdentifier(bucket.Window)
			} else {
				candidate.Warning = "Quota bucket identity is incomplete, invalid, or conflicts with its group"
			}
			result.Buckets = append(result.Buckets, candidate)
		}
	}
	return result
}
