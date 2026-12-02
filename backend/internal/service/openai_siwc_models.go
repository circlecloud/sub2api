package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const OpenAISiwcModelsURL = "https://api.openai.com/v1/models"
const OpenAISiwcModelCatalogExtraKey = "openai_siwc_model_catalog"
const OpenAISiwcModelCatalogRevisionExtraKey = "openai_siwc_model_catalog_revision"
const openAISiwcModelCatalogTTL = 6 * time.Hour

// OpenAISiwcModelCatalogSnapshot is account-specific and tied to its current
// registration/credential epoch, including authoritative empty catalogs.
type OpenAISiwcModelCatalogSnapshot struct {
	Version         int                              `json:"version"`
	CredentialEpoch string                           `json:"credential_epoch"`
	SyncedAt        string                           `json:"synced_at"`
	RefreshRevision int64                            `json:"refresh_revision,omitempty"`
	Models          []string                         `json:"models"`
	Metadata        map[string]UpstreamModelMetadata `json:"metadata,omitempty"`
}

type openAISiwcModelCatalogRepository interface {
	BeginOpenAISiwcModelCatalogRefresh(context.Context, int64, string) (int64, error)
	UpdateOpenAISiwcModelCatalogIfUnchanged(context.Context, int64, string, OpenAISiwcModelCatalogSnapshot) (bool, error)
}

func validOpenAISiwcModelSlug(slug string) bool {
	return slug != "" && len(slug) <= 256 && slug == strings.TrimSpace(slug) && !strings.ContainsAny(slug, "*?\\") && strings.IndexFunc(slug, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) < 0
}

// parseOpenAISiwcModelCatalog accepts only the public SIWC .models contract.
// The slug is the request ID; id and display_name never grant model access.
func parseOpenAISiwcModelCatalog(body []byte) (*UpstreamModelCatalog, []byte, error) {
	_, entries, err := modelCatalogEntries(body, "models")
	if err != nil {
		return nil, nil, err
	}
	catalog := &UpstreamModelCatalog{Models: make([]string, 0, len(entries)), Metadata: make(map[string]UpstreamModelMetadata), DiscoverySource: "openai_siwc"}
	public := make([]map[string]any, 0, len(entries))
	seen := make(map[string]bool)
	for _, raw := range entries {
		var object map[string]json.RawMessage
		if json.Unmarshal(raw, &object) != nil || object == nil {
			return nil, nil, fmt.Errorf("SIWC model entry must be an object")
		}
		var entry struct {
			Slug         string          `json:"slug"`
			DisplayName  string          `json:"display_name"`
			Visibility   string          `json:"visibility"`
			Capabilities json.RawMessage `json:"capabilities"`
		}
		if err := json.Unmarshal(raw, &entry); err != nil {
			return nil, nil, fmt.Errorf("invalid SIWC model entry")
		}
		if entry.Visibility == "" {
			return nil, nil, fmt.Errorf("SIWC model entry has no visibility")
		}
		if entry.Visibility != "list" {
			continue
		}
		if !validOpenAISiwcModelSlug(entry.Slug) {
			return nil, nil, fmt.Errorf("invalid visible SIWC model slug")
		}
		if seen[entry.Slug] {
			continue
		}
		seen[entry.Slug] = true
		metadata := UpstreamModelMetadata{ID: entry.Slug, DisplayName: strings.TrimSpace(entry.DisplayName)}
		// Only explicit boolean capability facts are retained. Unknown fields and
		// malformed values cannot manufacture capabilities from the model name.
		var capabilities map[string]json.RawMessage
		if len(entry.Capabilities) > 0 && json.Unmarshal(entry.Capabilities, &capabilities) == nil {
			metadata.Capabilities = make(map[string]bool)
			for _, key := range []string{"reasoning", "vision", "image_input", "file_input", "web_search", "function_calling", "custom_tools"} {
				var supported bool
				value, exists := capabilities[key]
				if exists && string(value) != "null" && json.Unmarshal(value, &supported) == nil {
					metadata.Capabilities[key] = supported
				}
			}
			if reasoning, ok := metadata.Capabilities["reasoning"]; ok {
				metadata.Reasoning = &reasoning
			}
		}
		catalog.Models = append(catalog.Models, entry.Slug)
		catalog.Metadata[entry.Slug] = metadata
		model := map[string]any{"id": entry.Slug, "object": "model", "created": 0, "owned_by": "openai"}
		if metadata.DisplayName != "" {
			model["display_name"] = metadata.DisplayName
		}
		if len(metadata.Capabilities) > 0 {
			model["capabilities"] = metadata.Capabilities
		}
		public = append(public, model)
	}
	standard, err := json.Marshal(struct {
		Object string           `json:"object"`
		Data   []map[string]any `json:"data"`
	}{"list", public})
	return catalog, standard, err
}

func openAISiwcModelCatalogSnapshot(account *Account) *OpenAISiwcModelCatalogSnapshot {
	if account == nil || !account.IsOpenAISiwc() || !openAISiwcSchedulingEligible(account) || account.Extra == nil {
		return nil
	}
	body, err := json.Marshal(account.Extra[OpenAISiwcModelCatalogExtraKey])
	if err != nil {
		return nil
	}
	var snapshot OpenAISiwcModelCatalogSnapshot
	if json.Unmarshal(body, &snapshot) != nil || snapshot.Version != 1 || snapshot.Models == nil || snapshot.CredentialEpoch == "" || snapshot.CredentialEpoch != OpenAISiwcCredentialEpoch(account) {
		return nil
	}
	syncedAt, err := time.Parse(time.RFC3339, snapshot.SyncedAt)
	if err != nil || syncedAt.After(time.Now().Add(time.Minute)) || !time.Now().Before(syncedAt.Add(openAISiwcModelCatalogTTL)) {
		return nil
	}
	return &snapshot
}

// OpenAISiwcConfiguredModelIDs returns only this account's observed models,
// narrowed by its mapping. Unknown or stale catalogs return no models.
func OpenAISiwcConfiguredModelIDs(account *Account) []string {
	snapshot := openAISiwcModelCatalogSnapshot(account)
	if snapshot == nil {
		return nil
	}
	models := make([]string, 0, len(snapshot.Models))
	mapping := account.GetModelMapping()
	aliases := make([]string, 0, len(mapping))
	for alias := range mapping {
		aliases = append(aliases, alias)
	}
	sort.Strings(aliases)
	for _, slug := range snapshot.Models {
		if len(mapping) == 0 {
			models = append(models, slug)
			continue
		}
		if target, matched := account.ResolveMappedModel(slug); matched && target == slug {
			models = append(models, slug)
		}
		// Public aliases keep their actual target's upstream order.
		for _, alias := range aliases {
			if strings.ContainsAny(alias, "*?") || siwcCatalogContains(models, alias) {
				continue
			}
			if target, matched := account.ResolveMappedModel(alias); matched && target == slug {
				models = append(models, alias)
			}
		}
	}
	return models
}

func siwcCatalogContains(models []string, model string) bool {
	for _, candidate := range models {
		if candidate == model {
			return true
		}
	}
	return false
}

func openAISiwcConfiguredModelSupported(account *Account, model string) bool {
	snapshot := openAISiwcModelCatalogSnapshot(account)
	if snapshot == nil {
		return false
	}
	target, matched := account.ResolveMappedModel(strings.TrimSpace(model))
	if len(account.GetModelMapping()) > 0 && !matched {
		return false
	}
	return siwcCatalogContains(snapshot.Models, target)
}

// FetchSIWCModelCatalog returns the current account catalog without permitting
// Codex defaults, registry enrichment, custom URLs or cross-account fallback.
func (s *OpenAIGatewayService) FetchSIWCModelCatalog(ctx context.Context, account *Account, force bool) (*OpenAIModelsResponse, error) {
	if s == nil || s.openAITokenProvider == nil || s.httpUpstream == nil {
		return nil, newUpstreamModelSyncConfigError("SIWC model discovery is not configured", nil)
	}
	ctx, releaseProxy, err := s.prepareSIWCProxyRequest(ctx, account)
	if err != nil {
		return nil, err
	}
	defer releaseProxy()
	auth, err := s.openAITokenProvider.GetSIWCAuthSnapshot(ctx, account)
	if err != nil {
		return nil, err
	}
	if !force && openAISiwcModelCatalogSnapshot(auth.Account) != nil {
		response, err := siwcModelCatalogResponseFromSnapshot(auth.Account)
		if err != nil {
			return nil, err
		}
		fresh, err := s.openAITokenProvider.RevalidateSIWCAuthSnapshot(ctx, auth, false)
		if err != nil {
			return nil, err
		}
		if err := validateSIWCModelCatalogResponse(fresh, response); err != nil {
			return nil, err
		}
		return response, nil
	}
	return s.fetchSIWCModelCatalogWithAuth(ctx, auth, force)
}

func (s *OpenAIGatewayService) fetchSIWCModelCatalogWithAuth(ctx context.Context, auth *OpenAISiwcAuthSnapshot, force bool) (*OpenAIModelsResponse, error) {
	ctx, releaseProxy, err := s.prepareSIWCProxyRequest(ctx, auth.Account)
	if err != nil {
		return nil, err
	}
	defer releaseProxy()
	catalogRepo, ok := s.accountRepo.(openAISiwcModelCatalogRepository)
	if !ok {
		return nil, newUpstreamModelSyncConfigError("SIWC model catalog persistence is unavailable", nil)
	}
	cachePrefix := "siwc:" + fmt.Sprint(auth.Account.ID) + ":" + auth.CredentialEpoch + ":"
	var publishedRevision int64
	if catalog := openAISiwcModelCatalogSnapshot(auth.Account); catalog != nil {
		publishedRevision = catalog.RefreshRevision
	}
	cacheKey := cachePrefix + fmt.Sprint(publishedRevision)
	if force {
		s.openAIModelsCache.mu.Lock()
		delete(s.openAIModelsCache.entries, cacheKey)
		s.openAIModelsCache.mu.Unlock()
	}
	if cached, state := s.openAIModelsCache.get(cacheKey, time.Now()); state == openAIModelsCacheFresh && !force {
		fresh, err := s.openAITokenProvider.RevalidateSIWCAuthSnapshot(ctx, auth, false)
		if err != nil {
			return nil, err
		}
		if err := validateSIWCModelCatalogResponse(fresh, cached); err != nil {
			return nil, err
		}
		return openAIModelsResponseForClient(cached, ""), nil
	}
	refreshKey := cacheKey
	if proxyURL, selected := siwcAuthorizationProxyURLFromContext(ctx, auth.Account.ID); selected {
		refreshKey += fmt.Sprintf(":authorization:%x", sha256.Sum256([]byte(proxyURL)))
	} else if pinned, _ := ctx.Value(siwcProxyContextKey{}).(*siwcRequestProxy); pinned != nil && pinned.resolved != nil && pinned.resolved.IsPool {
		refreshKey += fmt.Sprintf(":lease:%s:%s:%p", pinned.resolved.requestID, pinned.resolved.leaseToken, proxyPoolRequestDone(ctx))
	}
	resultCh := s.openAIModelsCache.refresh.DoChan(refreshKey, func() (any, error) {
		if !force {
			if cached, state := s.openAIModelsCache.get(cacheKey, time.Now()); state == openAIModelsCacheFresh {
				return cached, nil
			}
		}
		requestCtx, cancel := context.WithTimeout(ctx, codexModelsManifestRequestTimeout)
		defer cancel()
		fresh, err := s.openAITokenProvider.RevalidateSIWCAuthSnapshot(requestCtx, auth, false)
		if err != nil {
			return nil, err
		}
		revision, err := catalogRepo.BeginOpenAISiwcModelCatalogRefresh(requestCtx, fresh.ID, auth.CredentialEpoch)
		if err != nil {
			return nil, err
		}
		if revision <= 0 {
			return nil, infraerrors.New(http.StatusConflict, "OPENAI_SIWC_CREDENTIAL_CHANGED", "SIWC credentials changed before model discovery")
		}
		req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, OpenAISiwcModelsURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+auth.AccessToken)
		req.Header.Set("Accept", "application/json")
		proxyURL, selected := siwcAuthorizationProxyURLFromContext(requestCtx, fresh.ID)
		if !selected {
			proxyURL, err = resolveSIWCProxyURL(requestCtx, s.proxyResolver, fresh, OpenAISiwcModelsURL)
			if err != nil {
				return nil, err
			}
		}
		// Preserve the normal OpenAI transport's proxy, TLS and safety profile;
		// no Codex plugin or private account headers participate in this request.
		req = req.WithContext(WithHTTPUpstreamRedirectsDisabled(WithHTTPUpstreamProfile(req.Context(), HTTPUpstreamProfileOpenAI)))
		if fresh, err = s.openAITokenProvider.RevalidateSIWCAuthSnapshot(requestCtx, auth, false); err != nil {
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
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, &UpstreamModelSyncError{Kind: UpstreamModelSyncErrorUpstream, StatusCode: resp.StatusCode, Message: fmt.Sprintf("SIWC model catalog request failed with HTTP %d", resp.StatusCode)}
		}
		limit := resolveModelsListReadLimit(s.cfg)
		body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		if err != nil {
			return nil, newUpstreamModelSyncUpstreamError("Failed to read SIWC model catalog", err)
		}
		if int64(len(body)) > limit {
			return nil, newUpstreamModelSyncUpstreamError("SIWC model catalog exceeds the response limit", nil)
		}
		catalog, standard, err := parseOpenAISiwcModelCatalog(body)
		if err != nil {
			return nil, newUpstreamModelSyncUpstreamError("Invalid SIWC model catalog", err)
		}
		if _, err := s.openAITokenProvider.RevalidateSIWCAuthSnapshot(requestCtx, auth, false); err != nil {
			return nil, err
		}
		snapshot := OpenAISiwcModelCatalogSnapshot{Version: 1, CredentialEpoch: auth.CredentialEpoch, SyncedAt: time.Now().UTC().Format(time.RFC3339), RefreshRevision: revision, Models: catalog.Models, Metadata: catalog.Metadata}
		applied, err := catalogRepo.UpdateOpenAISiwcModelCatalogIfUnchanged(requestCtx, fresh.ID, auth.CredentialEpoch, snapshot)
		if err != nil {
			return nil, newUpstreamModelSyncInternalError("Failed to save SIWC model catalog", err)
		}
		if !applied {
			return nil, infraerrors.New(http.StatusConflict, "OPENAI_SIWC_CATALOG_SUPERSEDED", "SIWC model discovery was superseded by a newer refresh")
		}
		response := &OpenAIModelsResponse{Body: standard, ETag: siwcModelCatalogETag(standard, auth.CredentialEpoch, revision), upstreamSourceBody: body}
		s.openAIModelsCache.set(cachePrefix+fmt.Sprint(revision), response, time.Now())
		return response, nil
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case result := <-resultCh:
		if result.Err != nil {
			return nil, result.Err
		}
		fresh, err := s.openAITokenProvider.RevalidateSIWCAuthSnapshot(ctx, auth, false)
		if err != nil {
			return nil, err
		}
		response, ok := result.Val.(*OpenAIModelsResponse)
		if !ok || response == nil {
			return nil, newUpstreamModelSyncInternalError("Invalid SIWC model discovery result", nil)
		}
		if err := validateSIWCModelCatalogResponse(fresh, response); err != nil {
			return nil, err
		}
		return openAIModelsResponseForClient(response, ""), nil
	}
}

func siwcModelCatalogETag(body []byte, epoch string, revision int64) string {
	versioned := append([]byte(fmt.Sprint(revision)+":"+epoch+"\n"), body...)
	return codexModelsManifestBodyETag(versioned)
}

func validateSIWCModelCatalogResponse(fresh *Account, response *OpenAIModelsResponse) error {
	catalog := openAISiwcModelCatalogSnapshot(fresh)
	if catalog == nil || response == nil || response.ETag != siwcModelCatalogETag(response.Body, OpenAISiwcCredentialEpoch(fresh), catalog.RefreshRevision) {
		return infraerrors.New(http.StatusConflict, "OPENAI_SIWC_CATALOG_CHANGED", "SIWC model catalog changed during discovery; retry with the current catalog")
	}
	return nil
}

// ValidateSIWCModel resolves a configured alias only when its actual target was
// explicitly listed by this account's current SIWC registration.
func (s *OpenAIGatewayService) ValidateSIWCModel(ctx context.Context, account *Account, requestedModel string) (string, error) {
	if s == nil || s.openAITokenProvider == nil {
		return "", newUpstreamModelSyncConfigError("SIWC model discovery is not configured", nil)
	}
	ctx, releaseProxy, err := s.prepareSIWCProxyRequest(ctx, account)
	if err != nil {
		return "", err
	}
	defer releaseProxy()
	auth, err := s.openAITokenProvider.GetSIWCAuthSnapshot(ctx, account)
	if err != nil {
		return "", err
	}
	response, err := s.fetchSIWCModelCatalogWithAuth(ctx, auth, false)
	if err != nil {
		return "", err
	}
	fresh, err := s.openAITokenProvider.RevalidateSIWCAuthSnapshot(ctx, auth, false)
	if err != nil {
		return "", err
	}
	if err := validateSIWCModelCatalogResponse(fresh, response); err != nil {
		return "", err
	}
	_, entries, err := modelCatalogEntries(response.Body, "data")
	if err != nil {
		return "", err
	}
	target, matched := fresh.ResolveMappedModel(strings.TrimSpace(requestedModel))
	if len(fresh.GetModelMapping()) > 0 && !matched {
		return "", siwcBadRequest("MODEL_NOT_AVAILABLE", "model is outside this SIWC account's model configuration")
	}
	for _, raw := range entries {
		var entry struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &entry) == nil && target == entry.ID {
			return target, nil
		}
	}
	return "", siwcBadRequest("MODEL_NOT_AVAILABLE", "model is not present in this SIWC account's visible catalog")
}

// RefreshSIWCModelCatalogAfterCredentialUpdate never refreshes credentials. The
// caller invokes it only after all credential locks have been released.
func (s *OpenAIGatewayService) RefreshSIWCModelCatalogAfterCredentialUpdate(ctx context.Context, account *Account) error {
	if s == nil || s.openAITokenProvider == nil || s.httpUpstream == nil || account == nil {
		return newUpstreamModelSyncConfigError("SIWC model discovery is not configured", nil)
	}
	fresh, err := s.accountRepo.GetByID(ctx, account.ID)
	if err != nil {
		return err
	}
	if err := ValidateOpenAISiwcInferenceAccount(fresh); err != nil {
		return err
	}
	if OpenAISiwcCredentialEpoch(fresh) != OpenAISiwcCredentialEpoch(account) {
		return siwcBadRequest("CREDENTIAL_CHANGED", "SIWC credentials changed before model discovery")
	}
	expiresAt := fresh.GetCredentialAsTime("expires_at")
	if expiresAt == nil || !time.Now().Before(*expiresAt) || strings.TrimSpace(fresh.GetCredential("access_token")) == "" {
		return siwcBadRequest("TOKEN_EXPIRED", "SIWC access token has expired")
	}
	_, err = s.fetchSIWCModelCatalogWithAuth(ctx, &OpenAISiwcAuthSnapshot{Account: fresh, AccessToken: strings.TrimSpace(fresh.GetCredential("access_token")), CredentialEpoch: OpenAISiwcCredentialEpoch(fresh)}, true)
	return err
}
