package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"strings"
	"time"
)

const chatgptWhamUsageURL = "https://chatgpt.com/backend-api/wham/usage"

func (s *AccountUsageService) probeOpenAICodexSnapshotViaWham(ctx context.Context, account *Account, onRejected ...func(*Account)) (map[string]any, *time.Time, error) {
	if account.IsOpenAISiwc() {
		return nil, nil, ErrOpenAISiwcInferenceUnavailable
	}
	if account == nil || !account.IsOpenAIOAuth() {
		return nil, nil, nil
	}
	accessToken := ""
	if !account.IsOpenAIAgentIdentity() {
		accessToken = account.GetOpenAIAccessToken()
	}
	if accessToken == "" && !account.IsOpenAIAgentIdentity() {
		return nil, nil, fmt.Errorf("no access token available")
	}

	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, chatgptWhamUsageURL, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("create openai wham usage request: %w", err)
	}
	if err := s.applyOpenAIUsageProbeHeaders(reqCtx, req, account, accessToken, "application/json"); err != nil {
		return nil, nil, err
	}

	creditsScope := openAICodexCreditsScope(account)
	identity, _ := SIWCShadowParentIdentity(account)
	observedAt := time.Now().UTC()
	resp, err := s.doOpenAIUsageProbe(reqCtx, account, req)
	if err != nil {
		return nil, nil, fmt.Errorf("openai wham usage request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var current *Account
	if identity != "" && s.accountRepo != nil {
		current, err = s.accountRepo.GetByID(reqCtx, account.ID)
		if err != nil {
			return nil, nil, err
		}
		currentIdentity, _ := SIWCShadowParentIdentity(current)
		if currentIdentity != identity || openAICodexCreditsScope(current) != creditsScope {
			return nil, nil, errSIWCQuotaUnavailable
		}
	}
	if resp.StatusCode == http.StatusUnauthorized {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		probeErr := buildOpenAIUsageProbeUnauthorizedError(body)
		s.handleOpenAIUsageProbeUnauthorized(reqCtx, account, body, probeErr)
		return nil, nil, probeErr
	}
	if resp.StatusCode == http.StatusForbidden {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		probeErr := buildOpenAIUsageProbeForbiddenError(body)
		s.handleOpenAIUsageProbeForbidden(reqCtx, account, body, probeErr)
		return nil, nil, probeErr
	}
	if resp.StatusCode == http.StatusPaymentRequired {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		probeErr := buildOpenAIUsageProbePaymentRequiredError(body)
		s.handleOpenAIUsageProbePaymentRequired(reqCtx, account, body, probeErr)
		return nil, nil, probeErr
	}

	updates, resetAt, planType, err := extractOpenAIWhamUsageSnapshot(resp)
	if err != nil {
		return nil, nil, err
	}
	if credits, ok := updates[openaiQuotaCreditsKey].(openAICreditsSnapshot); ok {
		credits.ObservedAtUnixNano = fmt.Sprint(observedAt.UnixNano())
		updates[openaiQuotaCreditsKey] = credits
	}
	updates[openAICodexCreditsScopeKey] = creditsScope
	resetAt = codexObservationRateLimitResetAt(account, codexRateLimitResetAtFromExtra(updates, time.Now()))
	project := !isOpenAIBackendOnlyWebAccount(account) && !account.IsShadow() &&
		account.UpstreamProtocolOrDefault() != UpstreamProtocolExcel && account.QuotaDimensionOrDefault() != QuotaDimensionSpark
	if s.accountRepo != nil && project {
		if current == nil {
			current, err = s.accountRepo.GetByID(reqCtx, account.ID)
			if err != nil {
				return nil, nil, err
			}
		}
		usage := &OpenAIQuotaUsage{FetchedAt: time.Now().Unix(), ObservedAtUnixNano: fmt.Sprint(observedAt.UnixNano()), creditsScope: creditsScope}
		if accepted, err := projectOpenAIWhamUsage(reqCtx, s.accountRepo, current, usage, updates); err != nil || !accepted {
			if err == nil && current != nil && len(onRejected) > 0 && onRejected[0] != nil {
				onRejected[0](current)
			}
			return nil, nil, err
		}
		if resetAt != nil && resetAt.After(time.Now()) {
			if err := s.accountRepo.UpdateSessionWindowEnd(reqCtx, account.ID, *resetAt); err != nil {
				slog.Warn("openai_codex_probe_session_window_end_persist_failed", "account_id", account.ID, "error", err)
			}
		}
	}
	persistOpenAIUsageProbePlanType(reqCtx, s.accountRepo, account, planType)
	if len(updates) > 0 || resetAt != nil {
		return updates, resetAt, nil
	}
	return nil, nil, nil
}

// Refresh the balance for an actual 429, bypassing the display probe cache.
func (s *AccountUsageService) refreshOpenAICodexCreditsBalance(ctx context.Context, account *Account) (int, bool) {
	updates, _, err := s.probeOpenAICodexSnapshotViaWham(ctx, account)
	if err != nil || len(updates) == 0 {
		return 0, false
	}
	if err := s.applyOpenAICodexProbeSnapshot(ctx, account.ID, updates); err != nil {
		return 0, false
	}
	return openAICodexCreditsBalanceFromExtra(updates)
}

type openAIWhamUsageResponse struct {
	PlanType  string               `json:"plan_type"`
	RateLimit *openAIWhamRateLimit `json:"rate_limit"`
	Credits   *OpenAICredits       `json:"credits"`
}

type openAIWhamRateLimit struct {
	PrimaryWindow   *openAIWhamUsageWindow `json:"primary_window"`
	SecondaryWindow *openAIWhamUsageWindow `json:"secondary_window"`
}

type openAIWhamUsageWindow struct {
	UsedPercent        *float64 `json:"used_percent"`
	LimitWindowSeconds *int     `json:"limit_window_seconds"`
	ResetAfterSeconds  *int     `json:"reset_after_seconds"`
	ResetAt            *int64   `json:"reset_at"`
}

func extractOpenAIWhamUsageSnapshot(resp *http.Response) (map[string]any, *time.Time, string, error) {
	if resp == nil {
		return nil, nil, "", nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 128*1024))
	if err != nil {
		return nil, nil, "", fmt.Errorf("read openai wham usage body: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(body)))
		if msg != "" {
			msg = truncateForLog([]byte(msg), 512)
			return nil, nil, "", fmt.Errorf("openai wham usage returned status %d: %s", resp.StatusCode, msg)
		}
		trimmedBody := truncateForLog(body, 512)
		if trimmedBody != "" {
			return nil, nil, "", fmt.Errorf("openai wham usage returned status %d: %s", resp.StatusCode, trimmedBody)
		}
		return nil, nil, "", fmt.Errorf("openai wham usage returned status %d", resp.StatusCode)
	}

	var payload openAIWhamUsageResponse
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, nil, "", fmt.Errorf("decode openai wham usage body: %w", err)
	}

	planType := normalizeOpenAIPlanType(payload.PlanType)
	now := time.Now().UTC()
	snapshot := buildOpenAICodexSnapshotFromWhamUsage(payload.RateLimit, now)
	updates := buildCompleteOpenAIWhamUsageUpdates(payload.RateLimit, snapshot, now)
	if updates == nil {
		updates = make(map[string]any)
	}
	// A full response replaces the credit observation even when credits is absent.
	updates[openaiQuotaCreditsKey] = openAICreditsSnapshot{Credits: payload.Credits, FetchedAt: now.Unix()}
	resetAt := codexRateLimitResetAtFromSnapshot(snapshot, now)
	return updates, resetAt, planType, nil
}

// Full WHAM responses share the same patch contract across all write sources.
// Response headers deliberately use buildCodexUsageExtraUpdates instead.
func buildCompleteOpenAIWhamUsageUpdates(rateLimit *openAIWhamRateLimit, snapshot *OpenAICodexUsageSnapshot, now time.Time) map[string]any {
	updates := buildCodexUsageExtraUpdates(snapshot, now)
	if updates == nil {
		return nil
	}
	if completeOpenAIWhamWindows(rateLimit) {
		// A successful full body, unlike response headers, confirms absent windows.
		// Keep its own timestamp: partial header samples must not renew this proof.
		updates["codex_usage_complete_at"] = now.UTC().Format(time.RFC3339)
		// UpdateExtra merges JSONB. Explicit nulls replace old quota/reset fields
		// when a window disappears or its primary/secondary mapping changes.
		for _, window := range []string{"primary", "secondary", "5h", "7d"} {
			for _, field := range []string{"used_percent", "reset_after_seconds", "window_minutes"} {
				key := "codex_" + window + "_" + field
				if _, exists := updates[key]; !exists {
					updates[key] = nil
				}
			}
		}
		for _, window := range []string{"5h", "7d"} {
			for _, field := range []string{"reset_at", "reset_at_relative"} {
				key := "codex_" + window + "_" + field
				if _, exists := updates[key]; !exists {
					updates[key] = nil
				}
			}
		}
		updates["codex_primary_over_secondary_percent"] = nil
	}
	return updates
}

// completeOpenAIWhamWindows requires usable data for every declared window.
// Empty or partially decoded bodies do not establish window absence.
func completeOpenAIWhamWindows(rateLimit *openAIWhamRateLimit) bool {
	if rateLimit == nil || (rateLimit.PrimaryWindow == nil && rateLimit.SecondaryWindow == nil) {
		return false
	}
	for _, window := range []*openAIWhamUsageWindow{rateLimit.PrimaryWindow, rateLimit.SecondaryWindow} {
		if window != nil && (validOpenAIWhamUsedPercent(window.UsedPercent) == nil || whamWindowMinutes(window.LimitWindowSeconds) == nil) {
			return false
		}
	}
	return true
}

func persistOpenAIUsageProbePlanType(ctx context.Context, repo AccountRepository, account *Account, rawPlanType string) {
	if repo == nil || account == nil || account.Platform != PlatformOpenAI || account.Type != AccountTypeOAuth {
		return
	}
	planType := normalizeOpenAIPlanType(rawPlanType)
	if planType == "" {
		return
	}
	current := normalizeOpenAIPlanType(account.GetCredential("plan_type"))
	if current == planType {
		return
	}
	if _, err := repo.BulkUpdate(ctx, []int64{account.ID}, AccountBulkUpdate{
		Credentials: map[string]any{"plan_type": planType},
	}); err != nil {
		slog.Warn("openai_usage_probe_plan_type_sync_failed", "account_id", account.ID, "plan_type", planType, "error", err)
		return
	}
	if account.Credentials == nil {
		account.Credentials = make(map[string]any, 1)
	}
	account.Credentials["plan_type"] = planType
	slog.Info("openai_usage_probe_plan_type_synced", "account_id", account.ID, "previous_plan_type", current, "plan_type", planType)
}

func buildOpenAICodexSnapshotFromWhamUsage(rateLimit *openAIWhamRateLimit, now time.Time) *OpenAICodexUsageSnapshot {
	if rateLimit == nil {
		return nil
	}
	snapshot := &OpenAICodexUsageSnapshot{
		UpdatedAt: now.UTC().Format(time.RFC3339),
	}
	hasData := false
	if rateLimit.PrimaryWindow != nil {
		snapshot.PrimaryUsedPercent = validOpenAIWhamUsedPercent(rateLimit.PrimaryWindow.UsedPercent)
		snapshot.PrimaryResetAfterSeconds = whamResetAfterSeconds(rateLimit.PrimaryWindow.ResetAfterSeconds, rateLimit.PrimaryWindow.ResetAt, now)
		snapshot.PrimaryResetAt = whamResetAt(rateLimit.PrimaryWindow.ResetAt)
		snapshot.PrimaryWindowMinutes = whamWindowMinutes(rateLimit.PrimaryWindow.LimitWindowSeconds)
		hasData = hasData || snapshot.PrimaryUsedPercent != nil || snapshot.PrimaryResetAfterSeconds != nil || snapshot.PrimaryWindowMinutes != nil
	}
	if rateLimit.SecondaryWindow != nil {
		snapshot.SecondaryUsedPercent = validOpenAIWhamUsedPercent(rateLimit.SecondaryWindow.UsedPercent)
		snapshot.SecondaryResetAfterSeconds = whamResetAfterSeconds(rateLimit.SecondaryWindow.ResetAfterSeconds, rateLimit.SecondaryWindow.ResetAt, now)
		snapshot.SecondaryResetAt = whamResetAt(rateLimit.SecondaryWindow.ResetAt)
		snapshot.SecondaryWindowMinutes = whamWindowMinutes(rateLimit.SecondaryWindow.LimitWindowSeconds)
		hasData = hasData || snapshot.SecondaryUsedPercent != nil || snapshot.SecondaryResetAfterSeconds != nil || snapshot.SecondaryWindowMinutes != nil
	}
	if !hasData {
		return nil
	}
	return snapshot
}

func validOpenAIWhamUsedPercent(value *float64) *float64 {
	if value == nil || *value < 0 || math.IsNaN(*value) || math.IsInf(*value, 0) {
		return nil
	}
	return cloneOptionalFloat64(value)
}

func cloneOptionalFloat64(value *float64) *float64 {
	if value == nil {
		return nil
	}
	copied := *value
	return &copied
}

func whamWindowMinutes(limitWindowSeconds *int) *int {
	if limitWindowSeconds == nil || *limitWindowSeconds <= 0 {
		return nil
	}
	minutes := *limitWindowSeconds / 60
	if minutes <= 0 {
		return nil
	}
	return &minutes
}

// Preserve the upstream boundary separately; rounded relative seconds cannot reconstruct it.
func whamResetAt(resetAt *int64) *time.Time {
	if resetAt == nil || *resetAt <= 0 {
		return nil
	}
	value := time.Unix(*resetAt, 0).UTC()
	return &value
}

func whamResetAfterSeconds(resetAfter *int, resetAt *int64, now time.Time) *int {
	if resetAfter != nil && *resetAfter >= 0 {
		copied := *resetAfter
		return &copied
	}
	if resetAt == nil || *resetAt <= 0 {
		return nil
	}
	seconds := int(time.Unix(*resetAt, 0).Sub(now) / time.Second)
	if seconds < 0 {
		seconds = 0
	}
	return &seconds
}
