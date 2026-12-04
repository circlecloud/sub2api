package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

const (
	openAISiwcSettingsModelsURL      = "https://api.openai.com/v1/models"
	siwcSettingsModelsRequestTimeout = 15 * time.Second
)

// FetchSIWCSettingsModelIDs performs a one-time directory read for the admin settings page.
// The selected SIWC child's authorization supplies the bearer for the read.
func (s *OpenAIGatewayService) FetchSIWCSettingsModelIDs(ctx context.Context, account *Account) ([]string, error) {
	if s == nil || s.openAITokenProvider == nil || s.openAITokenProvider.accountRepo == nil || s.httpUpstream == nil {
		return nil, newUpstreamModelSyncConfigError("SIWC model discovery is not configured", nil)
	}
	provider := s.openAITokenProvider
	fresh, _, err := resolveSIWCModelAccount(ctx, provider.accountRepo, account)
	if err != nil {
		return nil, err
	}
	if *fresh.ParentAccountID != *account.ParentAccountID {
		return nil, siwcBadRequest("PARENT_IDENTITY_MISMATCH", "SIWC parent binding changed before model discovery")
	}
	if err := validateSIWCSettingsModelAccount(fresh); err != nil {
		return nil, err
	}
	ctx, releaseProxy, err := s.prepareSIWCProxyRequest(ctx, fresh)
	if err != nil {
		return nil, err
	}
	defer releaseProxy()
	auth, err := provider.GetSIWCAuthSnapshotForExpected(ctx, account)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(ctx, siwcSettingsModelsRequestTimeout)
	defer cancel()
	proxyURL, err := resolveSIWCProxyURL(ctx, s.proxyResolver, auth.Account, openAISiwcSettingsModelsURL)
	if err != nil {
		return nil, err
	}
	reqCtx := WithHTTPUpstreamRedirectsDisabled(WithHTTPUpstreamProfile(ctx, HTTPUpstreamProfileOpenAI))
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, openAISiwcSettingsModelsURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+auth.AccessToken)
	req.Header.Set("Accept", "application/json")

	fresh, err = provider.RevalidateSIWCAuthSnapshot(ctx, auth, false)
	if err != nil {
		return nil, err
	}
	if err := validateSIWCSettingsModelAccount(fresh); err != nil {
		return nil, err
	}
	resp, err := s.httpUpstream.Do(req, proxyURL, fresh.ID, fresh.Concurrency)
	if err != nil {
		return nil, newUpstreamModelSyncUpstreamError("Failed to fetch SIWC model catalog", err)
	}
	if resp == nil || resp.Body == nil {
		return nil, newUpstreamModelSyncUpstreamError("Invalid SIWC model catalog response", nil)
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, &UpstreamModelSyncError{
			Kind:       UpstreamModelSyncErrorUpstream,
			StatusCode: resp.StatusCode,
			Message:    fmt.Sprintf("SIWC model catalog request failed with HTTP %d", resp.StatusCode),
		}
	}
	body, err := readUpstreamResponseBodyLimited(resp.Body, resolveModelsListReadLimit(s.cfg))
	if errors.Is(err, ErrUpstreamResponseBodyTooLarge) {
		return nil, newUpstreamModelSyncUpstreamError("SIWC model catalog exceeds the response limit", err)
	}
	if err != nil {
		return nil, newUpstreamModelSyncUpstreamError("Failed to read SIWC model catalog", err)
	}
	ids, err := parseSIWCSettingsModelIDs(body)
	if err != nil {
		return nil, newUpstreamModelSyncUpstreamError("Invalid SIWC model catalog", err)
	}
	if len(ids) == 0 {
		return nil, newUpstreamModelSyncUpstreamError("SIWC model catalog contains no visible models", nil)
	}
	fresh, err = provider.RevalidateSIWCAuthSnapshot(ctx, auth, false)
	if err != nil {
		return nil, err
	}
	if err := validateSIWCSettingsModelAccount(fresh); err != nil {
		return nil, err
	}
	return ids, nil
}

func validateSIWCSettingsModelAccount(account *Account) error {
	if !account.IsActive() {
		return siwcBadRequest("ACCOUNT_UNAVAILABLE", "SIWC account is inactive")
	}
	return nil
}

func parseSIWCSettingsModelIDs(body []byte) ([]string, error) {
	// SIWC lists expose visibility through models. The generic data field has no visibility contract.
	_, entries, err := modelCatalogEntries(body, "models")
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(entries))
	seen := make(map[string]struct{}, len(entries))
	for _, raw := range entries {
		var entry struct {
			Slug       string `json:"slug"`
			Visibility string `json:"visibility"`
		}
		if err := json.Unmarshal(raw, &entry); err != nil {
			return nil, errors.New("invalid SIWC model entry")
		}
		if entry.Visibility == "" {
			return nil, errors.New("SIWC model entry has no visibility")
		}
		if entry.Visibility != "list" {
			continue
		}
		if !validOpenAISiwcModelSlug(entry.Slug) {
			return nil, errors.New("invalid visible SIWC model slug")
		}
		if _, ok := seen[entry.Slug]; ok {
			continue
		}
		seen[entry.Slug] = struct{}{}
		ids = append(ids, entry.Slug)
	}
	return ids, nil
}
