package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
)

// antigravityIDEConfiguredProjectID shares the account configuration contract,
// independently of either request protocol's project discovery implementation.
func antigravityIDEConfiguredProjectID(account *Account) string {
	if account == nil {
		return ""
	}
	for _, value := range []string{account.GetCredential("project_id"), account.GetCredential("antigravity_project_id"), account.GetExtraString("antigravity_project_id")} {
		if project := strings.TrimSpace(value); project != "" {
			return project
		}
	}
	return ""
}

func antigravityIDEManagementOrDefault(s *AntigravityIDEManagement) *AntigravityIDEManagement {
	if s != nil {
		return s
	}
	return NewAntigravityIDEManagement()
}

func (s *AccountTestService) fetchAntigravityIDEUpstreamModels(ctx context.Context, account *Account, baseURL string) ([]string, []byte, error) {
	if s.antigravityIDETokenProvider == nil {
		return nil, nil, newUpstreamModelSyncConfigError("IDE token provider is not configured", nil)
	}
	token, err := s.antigravityIDETokenProvider.GetAccessToken(ctx, account)
	if err != nil {
		return nil, nil, newUpstreamModelSyncUpstreamError("Failed to get IDE access token", err)
	}
	proxyURL, err := ResolveAccountProxyURL(ctx, s.proxyResolver, account, baseURL)
	if err != nil {
		return nil, nil, err
	}
	project := antigravityIDEConfiguredProjectID(account)
	models, raw, err := antigravityIDEManagementOrDefault(s.antigravityIDEManagement).FetchAvailableModels(ctx, token, project, proxyURL, baseURL)
	if err != nil {
		return nil, nil, newUpstreamModelSyncUpstreamError("Failed to fetch IDE available models", err)
	}
	if models == nil || len(models.Models) == 0 {
		return nil, nil, newUpstreamModelSyncUpstreamError("Upstream returned no supported models", nil)
	}
	ids := make([]string, 0, len(models.Models))
	for id := range models.Models {
		ids = append(ids, strings.TrimSpace(id))
	}
	body, err := json.Marshal(raw)
	if err != nil {
		return nil, nil, err
	}
	return dedupeAndSortModelIDs(ids), body, nil
}

func (f *AntigravityQuotaFetcher) fetchIDEQuota(ctx context.Context, account *Account, proxyURL string) (*QuotaResult, error) {
	if f.ideTokens == nil {
		return nil, errors.New("IDE quota token provider is not configured")
	}
	token, err := f.ideTokens.GetAccessToken(ctx, account)
	if err != nil {
		return nil, err
	}
	management := antigravityIDEManagementOrDefault(f.ideManagement)
	models, raw, err := management.FetchAvailableModels(ctx, token, antigravityIDEConfiguredProjectID(account), proxyURL, "")
	if err != nil {
		var forbidden *antigravity.ForbiddenError
		if errors.As(err, &forbidden) {
			now := time.Now()
			kind := classifyForbiddenType(forbidden.Body)
			return &QuotaResult{UsageInfo: &UsageInfo{UpdatedAt: &now, IsForbidden: true, ForbiddenReason: forbidden.Body, ForbiddenType: kind, ValidationURL: extractValidationURL(forbidden.Body), NeedsVerify: kind == forbiddenTypeValidation, IsBanned: kind == forbiddenTypeViolation, ErrorCode: errorCodeForbidden}}, nil
		}
		return nil, err
	}
	var tier string
	load, _, loadErr := management.LoadCodeAssist(ctx, token, proxyURL)
	if loadErr == nil && load != nil {
		tier = load.GetTier()
	} else {
		load = nil
	}
	usage := f.buildUsageInfo(models, tier, normalizeTier(tier), load)
	if summary, err := management.RetrieveUserQuotaSummary(ctx, token, antigravityIDEConfiguredProjectID(account), proxyURL); err == nil {
		attribution := antigravityAttributionConfigurationFromSummary(summary)
		usage.antigravityAttributionConfig = &attribution
		usage.AntigravityQuotaGroups = buildAntigravityQuotaGroups(summary)
		now := time.Now().UTC()
		for _, group := range usage.AntigravityQuotaGroups {
			for _, window := range group.Windows {
				if !window.sampleInvalid && validQuotaPercent(window.Utilization) {
					window.UtilizationSampledAt = &now
				}
			}
		}
	}
	return &QuotaResult{UsageInfo: usage, Raw: raw}, nil
}
