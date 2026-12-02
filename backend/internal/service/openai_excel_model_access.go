package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
)

const excelModelAccessURL = "https://bps.openai.com/basispoints/api/responses/access?include_models=true"
const excelModelAccessTimeout = 10 * time.Second

// Excel shadows retain the parent's OAuth client; BPS confirms model access.
// The routing proxy stays on the shadow; manual parent disable is independent.
func resolveExcelModelCredential(ctx context.Context, account *Account, get func(context.Context, int64) (*Account, error)) (*Account, error) {
	if account == nil || !account.IsOpenAI() || account.Status != StatusActive || (account.IsShadow() && !account.IsBasispointsExcelShadow()) {
		return nil, newUpstreamModelSyncConfigError("An active Excel account is required", nil)
	}
	parent := account
	if account.IsBasispointsExcelShadow() {
		if get == nil {
			return nil, newUpstreamModelSyncConfigError("Excel credential repository is unavailable", nil)
		}
		var err error
		parent, err = get(ctx, *account.ParentAccountID)
		if err != nil || parent == nil || parent.ID != *account.ParentAccountID || parent.IsShadow() || !parent.IsOpenAIOAuth() {
			return nil, newUpstreamModelSyncConfigError("Excel credential parent is unavailable", nil)
		}
	}
	if !(parent.IsOpenAIOAuth() || IsOpenAIWebAccount(parent)) || (!account.IsBasispointsExcelShadow() && strings.TrimSpace(parent.GetCredential("client_id")) != openai.ExcelWebOAuthClientID) {
		return nil, newUpstreamModelSyncConfigError("Excel authorization is required for model discovery", nil)
	}
	if strings.TrimSpace(parent.GetCredential("access_token")) == "" || strings.TrimSpace(parent.GetCredential("chatgpt_account_id")) == "" {
		return nil, newUpstreamModelSyncConfigError("Excel access token and account ID are required", nil)
	}
	// Discovery does not consume inference quota. Keep credential safety checks
	// independent of the parent's rate limit, overload and quota auto-pause.
	credentialState := parent
	if IsAccountSchedulingThresholdReason(parent.TempUnschedulableReason) {
		// Project only the documented business pause away; never mutate the
		// repository account or weaken status/expiry checks used by scheduling.
		copy := *parent
		copy.TempUnschedulableUntil = nil
		credentialState = &copy
	}
	if !credentialState.IsCredentialUsableForExcel() {
		return nil, newUpstreamModelSyncConfigError("Excel shared credentials are unavailable", nil)
	}
	return parent, nil
}

func isExcelModelDiscoveryAccount(account *Account) bool {
	return account != nil && account.IsOpenAI() && (account.IsBasispointsExcelShadow() || (!account.IsShadow() && strings.TrimSpace(account.GetCredential("client_id")) == openai.ExcelWebOAuthClientID))
}

// FetchExcelModelCatalog is fresh-only and shared by explicit account sync and
// the global settings sync. It never persists account mappings or capabilities.
func (s *AccountTestService) FetchExcelModelCatalog(ctx context.Context, account *Account) (*UpstreamModelCatalog, error) {
	if s == nil || s.httpUpstream == nil {
		return nil, newUpstreamModelSyncInternalError("Excel model discovery is not configured", nil)
	}
	ctx, cancel := context.WithTimeout(ctx, excelModelAccessTimeout)
	defer cancel()
	var get func(context.Context, int64) (*Account, error)
	if s.accountRepo != nil {
		get = s.accountRepo.GetByID
	}
	parent, err := resolveExcelModelCredential(ctx, account, get)
	if err != nil {
		return nil, err
	}
	if s.openaiGatewayService != nil && s.openaiGatewayService.peekOpenAIAccountRuntimeBlock(parent).discoveryBlockedAt(time.Now()) {
		return nil, newUpstreamModelSyncConfigError("Excel shared credentials are temporarily unavailable", nil)
	}
	token := strings.TrimSpace(parent.GetCredential("access_token"))
	if s.openAITokenProvider != nil {
		token, err = s.openAITokenProvider.GetAccessToken(ctx, parent)
		if err != nil {
			return nil, newUpstreamModelSyncUpstreamError("Excel authorization could not be refreshed", nil)
		}
	}
	if strings.TrimSpace(token) == "" {
		return nil, newUpstreamModelSyncConfigError("Excel access token is unavailable", nil)
	}
	req, err := http.NewRequestWithContext(WithHTTPUpstreamRedirectsDisabled(WithHTTPUpstreamProfile(ctx, HTTPUpstreamProfileOpenAI)), http.MethodGet, excelModelAccessURL, nil)
	if err != nil {
		return nil, newUpstreamModelSyncInternalError("Excel model discovery request is invalid", nil)
	}
	applyExcelProductHeaders(req.Header, parent)
	pinExcelCredentialHeaders(req.Header, parent, "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if ua := parent.GetOpenAIUserAgent(); ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	proxy, err := ResolveAccountProxyURL(ctx, s.proxyResolver, account, excelModelAccessURL)
	if err != nil {
		return nil, newUpstreamModelSyncConfigError("Excel discovery proxy is unavailable", nil)
	}
	resp, err := s.httpUpstream.Do(req, proxy, parent.ID, parent.Concurrency)
	if err != nil {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		return nil, excelModelDiscoveryRequestError(ctx, err, "Excel model discovery request failed")
	}
	if resp == nil || resp.Body == nil {
		return nil, newUpstreamModelSyncUpstreamError("Excel model discovery returned no response", nil)
	}
	defer resp.Body.Close()
	stop := context.AfterFunc(ctx, func() { _ = resp.Body.Close() })
	defer stop()
	if resp.StatusCode != http.StatusOK {
		return nil, newUpstreamModelSyncUpstreamError(fmt.Sprintf("Excel model discovery returned HTTP %d", resp.StatusCode), nil)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, upstreamModelsBodyLimit+1))
	if err != nil || ctx.Err() != nil {
		return nil, excelModelDiscoveryRequestError(ctx, err, "Excel model catalog could not be read")
	}
	if int64(len(raw)) > upstreamModelsBodyLimit {
		return nil, newUpstreamModelSyncUpstreamError("Excel model catalog exceeds response size limit", nil)
	}
	return parseExcelModelAccess(raw)
}

// Keep discovery details in Message so the admin API exposes the original error.
func excelModelDiscoveryRequestError(ctx context.Context, err error, message string) error {
	if err == nil {
		err = ctx.Err()
	}
	var networkError net.Error
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &networkError) && networkError.Timeout()) {
		message = "Excel model discovery timeout"
	}
	if err != nil {
		message += ": " + err.Error()
	}
	return newUpstreamModelSyncUpstreamError(message, nil)
}

func validExcelModelID(id string) bool {
	return id != "" && utf8.ValidString(id) && strings.IndexFunc(id, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) < 0
}

func parseExcelModelAccess(raw []byte) (*UpstreamModelCatalog, error) {
	var envelope struct {
		Allowed    *bool    `json:"allowed"`
		Restricted []string `json:"restricted_models"`
		Catalog    *struct {
			Models     *[]json.RawMessage `json:"models"`
			Restricted []string           `json:"restricted_models"`
		} `json:"model_catalog"`
	}
	invalid := func() (*UpstreamModelCatalog, error) {
		return nil, newUpstreamModelSyncUpstreamError("Invalid Excel model catalog response", nil)
	}
	if json.Unmarshal(raw, &envelope) != nil || envelope.Allowed == nil {
		return invalid()
	}
	if !*envelope.Allowed {
		return nil, newUpstreamModelSyncUpstreamError("Excel model access was denied", nil)
	}
	if envelope.Catalog == nil || envelope.Catalog.Models == nil {
		return invalid()
	}
	result := &UpstreamModelCatalog{Models: []string{}, Metadata: map[string]UpstreamModelMetadata{}}
	restricted := map[string]bool{}
	for _, id := range append(envelope.Restricted, envelope.Catalog.Restricted...) {
		restricted[id] = true
	}
	seen := map[string]bool{}
	for _, rawEntry := range *envelope.Catalog.Models {
		var entry struct {
			ID        string `json:"id"`
			Label     string `json:"label"`
			Available *bool  `json:"available"`
			Enabled   *bool  `json:"enabled"`
			Picker    *bool  `json:"model_picker_enabled"`
			Policy    *struct {
				State string `json:"state"`
			} `json:"policy"`
			Efforts []struct {
				Value string `json:"value"`
			} `json:"efforts"`
		}
		if json.Unmarshal(rawEntry, &entry) != nil || !validExcelModelID(entry.ID) {
			return invalid()
		}
		if restricted[entry.ID] || seen[entry.ID] {
			continue
		}
		if entry.Available != nil && !*entry.Available || entry.Enabled != nil && !*entry.Enabled || entry.Picker != nil && !*entry.Picker || entry.Policy != nil && (entry.Policy.State == "disabled" || entry.Policy.State == "unconfigured") {
			continue
		}
		levels := []string{}
		for _, effort := range entry.Efforts {
			switch effort.Value {
			case "low", "medium", "high", "xhigh":
				levels = append(levels, effort.Value)
			}
		}
		result.Models = append(result.Models, entry.ID)
		result.Metadata[entry.ID] = UpstreamModelMetadata{ID: entry.ID, DisplayName: strings.TrimSpace(entry.Label), SupportedReasoningLevels: normalizeReasoningLevels(levels)}
		seen[entry.ID] = true
	}
	return result, nil
}
