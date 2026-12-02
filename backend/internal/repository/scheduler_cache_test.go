package repository

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestSchedulerCacheProjectionPreservesOpenAIOAuthFlow(t *testing.T) {
	now := time.Date(2026, time.November, 28, 12, 0, 0, 0, time.UTC)
	encodings := []struct {
		name   string
		encode func(service.Account) ([]byte, error)
		decode func([]byte) ([]*service.Account, error)
	}{
		{
			name: "metadata",
			encode: func(account service.Account) ([]byte, error) {
				_, payload, err := marshalSchedulerCacheAccount(account)
				return payload, err
			},
			decode: func(payload []byte) ([]*service.Account, error) {
				account, err := decodeCachedAccount(payload)
				return []*service.Account{account}, err
			},
		},
		{
			name: "compact",
			encode: func(account service.Account) ([]byte, error) {
				return encodeCompactOpenAIChunk([]service.Account{account})
			},
			decode: func(payload []byte) ([]*service.Account, error) {
				return decodeCompactOpenAIChunk(payload)
			},
		},
	}
	for _, encoding := range encodings {
		for _, tc := range []struct {
			name string
			flow string
			siwc bool
		}{
			{name: "siwc", flow: "siwc", siwc: true},
			{name: "siwc normalized", flow: " SiWc ", siwc: true},
			{name: "codex", flow: "codex"},
			{name: "legacy codex"},
		} {
			t.Run(encoding.name+"/"+tc.name, func(t *testing.T) {
				account := service.Account{
					ID: 1003, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
					Status: service.StatusActive, Schedulable: true,
					Credentials: map[string]any{
						"access_token":  "secret-access-token",
						"refresh_token": "secret-refresh-token",
						"id_token":      "secret-id-token",
						"session_token": "secret-session-token",
					},
				}
				wantCredentials := map[string]any{service.OpenAIHasRefreshTokenCredentialKey: true}
				if tc.flow != "" {
					account.Credentials["oauth_flow"] = tc.flow
					wantCredentials["oauth_flow"] = tc.flow
				}

				payload, err := encoding.encode(account)
				require.NoError(t, err)
				for _, key := range []string{"access_token", "refresh_token", "id_token", "session_token"} {
					require.NotContains(t, string(payload), account.Credentials[key])
				}
				accounts, err := encoding.decode(payload)
				require.NoError(t, err)
				require.Len(t, accounts, 1)
				got := accounts[0]
				if tc.siwc {
					require.Contains(t, got.Credentials, service.OpenAISiwcEligibilityCredentialKey)
					require.False(t, service.ProjectOpenAISiwcEligibility(got).Eligible)
					delete(got.Credentials, service.OpenAISiwcEligibilityCredentialKey)
				}
				require.Equal(t, wantCredentials, got.Credentials)
				require.Equal(t, tc.siwc, got.IsOpenAISiwc())
				require.Equal(t, !tc.siwc, got.IsSchedulableAt(now))
				require.Equal(t, !tc.siwc, got.UsesOpenAICodexProtocol())
			})
		}
	}
}

func TestFilterSchedulerCredentialsKeepsSubscriptionPlanType(t *testing.T) {
	filtered := filterSchedulerCredentials(map[string]any{
		"plan_type":     "plus",
		"access_token":  "secret-access-token",
		"refresh_token": "secret-refresh-token",
	})

	require.Equal(t, "plus", filtered["plan_type"])
	require.NotContains(t, filtered, "access_token")
	require.NotContains(t, filtered, "refresh_token")
}

func TestFilterSchedulerCredentialsKeepsGeminiExplicitCacheKeys(t *testing.T) {
	filtered := filterSchedulerCredentials(map[string]any{
		"api_key":              "k",
		"base_url":             "https://gw.example.com",
		"auth_mode":            "apikey",
		"service_account_json": "secret",
		service.GeminiExplicitCacheUpstreamCredentialKey:       true,
		service.GeminiExplicitCacheUpstreamMaxTTLCredentialKey: 3600,
	})

	require.Equal(t, "https://gw.example.com", filtered["base_url"])
	require.Equal(t, "apikey", filtered["auth_mode"])
	require.Equal(t, true, filtered[service.GeminiExplicitCacheUpstreamCredentialKey])
	require.Equal(t, 3600, filtered[service.GeminiExplicitCacheUpstreamMaxTTLCredentialKey])
	require.NotContains(t, filtered, "service_account_json")
}

func TestSchedulerMetadataAccountKeepsOpenAISubscriptionIdentity(t *testing.T) {
	account := service.Account{
		ID:       24,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeOAuth,
		Credentials: map[string]any{
			"plan_type":    "plus",
			"access_token": "secret-access-token",
		},
	}

	metadata := buildSchedulerMetadataAccount(account)

	require.True(t, metadata.IsOpenAIChatGPTSubscription())
	require.Empty(t, metadata.GetCredential("access_token"))
}
func TestCompactOpenAIChunkRoundTrip_PreservesSchedulingFieldsAndStripsSecrets(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	rateReset := now.Add(3 * time.Minute)
	overloadUntil := now.Add(2 * time.Minute)
	loadFactor := 7
	rateMultiplier := 1.5
	groupID := int64(321)
	account := service.Account{
		ID:               1001,
		Name:             "openai-compact",
		Platform:         service.PlatformOpenAI,
		Type:             service.AccountTypeOAuth,
		Status:           service.StatusActive,
		Schedulable:      true,
		Concurrency:      3,
		Priority:         2,
		RateMultiplier:   &rateMultiplier,
		LoadFactor:       &loadFactor,
		LastUsedAt:       &now,
		RateLimitResetAt: &rateReset,
		OverloadUntil:    &overloadUntil,
		GroupIDs:         []int64{groupID},
		Groups:           []*service.Group{{ID: groupID, Name: "OpenAI G321", Platform: service.PlatformOpenAI}},
		Credentials: map[string]any{
			"model_mapping": map[string]any{"gpt-5.4": "gpt-5.4"},
			"api_key":       "sk-secret-should-not-be-cached",
			"access_token":  "oauth-secret-should-not-be-cached",
			"refresh_token": "rt-secret-should-not-be-cached",
		},
		Extra: map[string]any{
			"privacy_mode":                              service.PrivacyModeTrainingOff,
			"model_rate_limits":                         map[string]any{"gpt-5.4": map[string]any{"rate_limit_reset_at": rateReset.Format(time.RFC3339)}},
			"openai_ws_force_http":                      true,
			"openai_oauth_responses_websockets_v2_mode": service.OpenAIWSIngressModeCtxPool,
			"codex_cli_only":                            true,
			"refresh_token":                             "should-not-be-cached",
		},
	}

	payload, err := encodeCompactOpenAIChunk([]service.Account{account})
	require.NoError(t, err)
	require.NotContains(t, string(payload), "sk-secret-should-not-be-cached")
	require.NotContains(t, string(payload), "oauth-secret-should-not-be-cached")
	require.NotContains(t, string(payload), "should-not-be-cached")

	decoded, err := decodeCompactOpenAIChunk(payload)
	require.NoError(t, err)
	require.Len(t, decoded, 1)
	got := decoded[0]
	require.NotNil(t, got)
	require.Equal(t, account.ID, got.ID)
	require.Equal(t, account.Name, got.Name)
	require.Equal(t, account.Platform, got.Platform)
	require.Equal(t, account.Type, got.Type)
	require.Equal(t, account.Concurrency, got.Concurrency)
	require.Equal(t, account.Priority, got.Priority)
	require.Equal(t, account.GroupIDs, got.GroupIDs)
	require.Len(t, got.Groups, 1)
	require.Equal(t, groupID, got.Groups[0].ID)
	require.Equal(t, "OpenAI G321", got.Groups[0].Name)
	require.NotNil(t, got.Credentials)
	require.True(t, got.IsModelSupported("gpt-5.4"))
	require.Equal(t, service.PrivacyModeTrainingOff, got.GetExtraString("privacy_mode"))
	require.True(t, got.IsOpenAIWSForceHTTPEnabled())
	require.Equal(t, service.OpenAIWSIngressModeCtxPool, got.ResolveOpenAIResponsesWebSocketV2Mode(service.OpenAIWSIngressModeOff))
	require.True(t, got.IsPrivacySet())
	require.Equal(t, rateReset, *got.RateLimitResetAt)
	require.Equal(t, overloadUntil, *got.OverloadUntil)
	require.Empty(t, got.GetCredential("api_key"))
	require.Empty(t, got.GetCredential("access_token"))
	require.Empty(t, got.GetOpenAIRefreshToken())
	require.Empty(t, got.GetExtraString("refresh_token"))
	require.True(t, got.HasOpenAIRefreshToken())
	require.False(t, got.IsCodexCLIOnlyEnabled(), "非调度字段不应进入快照")
}

func TestCompactOpenAIChunkRoundTrip_PreservesAutoResetCreditExtra(t *testing.T) {
	extra := map[string]any{
		service.OpenAIAutoResetCreditEnabledExtraKey:     true,
		service.OpenAIAutoResetCredit5hThresholdExtraKey: 0.95,
		service.OpenAIAutoResetCredit7dThresholdExtraKey: 0.90,
		service.OpenAIAutoResetCreditStateExtraKey:       map[string]any{"status": "success"},
	}
	account := service.Account{
		ID:       1002,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeOAuth,
		Extra:    extra,
	}

	metadata := buildSchedulerMetadataAccount(account)
	require.Equal(t, extra, metadata.Extra)
	require.Equal(t, metadata.Extra, newCompactOpenAIAccount(account).Extra)

	payload, err := encodeCompactOpenAIChunk([]service.Account{account})
	require.NoError(t, err)
	decoded, err := decodeCompactOpenAIChunk(payload)
	require.NoError(t, err)
	require.Len(t, decoded, 1)
	require.Equal(t, extra, decoded[0].Extra)
}

func TestCompactOpenAIAccount_SynthesizesGroupIDsFromAccountGroups(t *testing.T) {
	account := service.Account{
		ID:            2001,
		Platform:      service.PlatformOpenAI,
		Type:          service.AccountTypeOAuth,
		Status:        service.StatusActive,
		Schedulable:   true,
		AccountGroups: []service.AccountGroup{{GroupID: 11}, {GroupID: 12}, {GroupID: 11}},
	}

	compact := newCompactOpenAIAccount(account)
	require.ElementsMatch(t, []int64{11, 12}, compact.GroupIDs)
}

func TestSchedulerMetadataAccountKeepsProArgonQuotaIsolation(t *testing.T) {
	account := service.Account{
		ID: 25, Platform: service.PlatformAntigravity, Type: service.AccountTypeOAuth,
		Status: service.StatusActive, Schedulable: true,
		Credentials: map[string]any{
			"plan_type": "Pro", "access_token": "secret-access-token", "refresh_token": "secret-refresh-token",
		},
		Extra: map[string]any{
			"model_rate_limits": map[string]any{
				"antigravity:gemini:argon": map[string]any{
					"rate_limit_reset_at": time.Now().Add(time.Hour).Format(time.RFC3339),
				},
			},
		},
	}
	_, payload, err := marshalSchedulerCacheAccount(account)
	require.NoError(t, err)
	var metadata service.Account
	require.NoError(t, json.Unmarshal([]byte(payload), &metadata))
	require.Equal(t, "Pro", metadata.GetCredential("plan_type"))
	require.Empty(t, metadata.GetCredential("access_token"))
	require.Empty(t, metadata.GetCredential("refresh_token"))
	require.False(t, metadata.IsSchedulableForModel("gemini-4-argon-low"))
	require.Positive(t, metadata.GetRateLimitRemainingTime("gemini-4-argon-low"))
	require.True(t, metadata.IsSchedulableForModel("gemini-3.8-flash"))
	require.Zero(t, metadata.GetRateLimitRemainingTime("gemini-3.8-flash"))
}

func TestCompactOpenAISnapshotMeta_JSONRoundTrip(t *testing.T) {
	meta := compactSnapshotMeta{
		Encoding:   schedulerCompactSnapshotEncodingOpenAI,
		ChunkCount: 3,
		Count:      2048,
	}
	payload, err := json.Marshal(meta)
	require.NoError(t, err)
	var decoded compactSnapshotMeta
	require.NoError(t, json.Unmarshal(payload, &decoded))
	require.Equal(t, meta, decoded)
}

func TestSchedulerMetadataAccountProjectsUpstreamBillingProbe(t *testing.T) {
	lastError := strings.Repeat("upstream diagnostic ", 512)
	probe := map[string]any{
		"status": "ok",
		"data": map[string]any{
			"billing_scope":             "token",
			"resolved_rate_multiplier":  0.03,
			"peak_rate_enabled":         true,
			"peak_start":                "09:00",
			"peak_end":                  "18:00",
			"peak_rate_multiplier":      2.0,
			"timezone":                  "Asia/Shanghai",
			"effective_rate_multiplier": 0.03,
			"remote_diagnostic":         lastError,
		},
		"received_at":   "2026-07-13T10:00:00Z",
		"fresh_until":   "2026-07-13T11:00:00Z",
		"next_probe_at": "2026-07-13T10:30:00Z",
		"http_status":   502,
		"last_error":    lastError,
	}
	account := service.Account{
		ID: 42,
		Extra: map[string]any{
			"upstream_billing_probe": probe,
			"unused_large_field":     "drop-me",
		},
	}

	metadata := buildSchedulerMetadataAccount(account)
	fullPayload, metaPayload, err := marshalSchedulerCacheAccount(account)
	require.NoError(t, err)

	filtered, ok := metadata.Extra["upstream_billing_probe"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "ok", filtered["status"])
	require.Equal(t, "2026-07-13T10:00:00Z", filtered["received_at"])
	require.Equal(t, "2026-07-13T11:00:00Z", filtered["fresh_until"])
	require.Equal(t, "2026-07-13T10:30:00Z", filtered["next_probe_at"])
	require.NotContains(t, filtered, "http_status")
	require.NotContains(t, filtered, "last_error")
	filteredData, ok := filtered["data"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "token", filteredData["billing_scope"])
	require.Equal(t, 0.03, filteredData["resolved_rate_multiplier"])
	require.Equal(t, true, filteredData["peak_rate_enabled"])
	require.Equal(t, "09:00", filteredData["peak_start"])
	require.Equal(t, "18:00", filteredData["peak_end"])
	require.Equal(t, 2.0, filteredData["peak_rate_multiplier"])
	require.Equal(t, "Asia/Shanghai", filteredData["timezone"])
	require.NotContains(t, filteredData, "effective_rate_multiplier")
	require.NotContains(t, filteredData, "remote_diagnostic")
	require.NotContains(t, metadata.Extra, "unused_large_field")
	require.Contains(t, string(fullPayload), lastError)
	require.NotContains(t, string(metaPayload), "last_error")
	require.Less(t, len(metaPayload)*4, len(fullPayload))
}

func TestSchedulerMetadataAccountDropsInvalidUpstreamBillingProbe(t *testing.T) {
	for _, probe := range []any{
		"invalid",
		map[string]any{},
		map[string]any{"status": ""},
	} {
		metadata := buildSchedulerMetadataAccount(service.Account{
			Extra: map[string]any{service.UpstreamBillingProbeExtraKey: probe},
		})

		require.NotContains(t, metadata.Extra, service.UpstreamBillingProbeExtraKey)
	}
}
