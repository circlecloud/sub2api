package dto

import (
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestSIWCAccountDTORedactsTokensAndLoginCredentials(t *testing.T) {
	account := &service.Account{ID: 10, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Credentials: map[string]any{
		service.OpenAISiwcCreationDraftKey: "synthetic-draft-owner-hash",
		"oauth_flow":                       "siwc", "client_id": "app_synthetic_registered", "access_token": "synthetic-secret-access", "refresh_token": "synthetic-secret-refresh", "id_token": "synthetic-secret-id", "password": "synthetic-secret-password", "totp_secret": "synthetic-secret-totp", "verified_issuer": "https://auth.openai.com", "verified_subject": "synthetic-subject", "siwc_authorization_status": "authorized", "scope": "openid email", "granted_scopes": []string{"openid", "email"},
	}}
	for _, value := range []any{AccountFromService(account), AccountFromServiceShallow(account)} {
		encoded, err := json.Marshal(value)
		require.NoError(t, err)
		for _, secret := range []string{"synthetic-secret-access", "synthetic-secret-refresh", "synthetic-secret-id", "synthetic-secret-password", "synthetic-secret-totp", "synthetic-draft-owner-hash", service.OpenAISiwcCreationDraftKey} {
			require.NotContains(t, string(encoded), secret)
		}
		require.Contains(t, string(encoded), `"oauth_flow":"siwc"`)
		require.Contains(t, string(encoded), `"client_id":"app_synthetic_registered"`)
		require.Contains(t, string(encoded), `"siwc_authorization_status":"authorized"`)
	}
	require.Equal(t, "synthetic-secret-refresh", account.GetCredential("refresh_token"))
}

func TestAccountDTOOmitsAuthorizedParentProof(t *testing.T) {
	parent := &service.Account{
		Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
		Credentials: map[string]any{
			"authorized_email": "parent@example.invalid",
			service.OpenAIAuthorizedIdentityCredentialKey: "internal-test-proof",
		},
	}
	for _, response := range siwcDTOAccountResponses(parent) {
		encoded, err := json.Marshal(response)
		require.NoError(t, err)
		require.NotContains(t, string(encoded), service.OpenAIAuthorizedIdentityCredentialKey)
		require.NotContains(t, string(encoded), "internal-test-proof")
	}
}

func TestSIWCAccountDTOEligibility(t *testing.T) {
	cases := []struct {
		name        string
		key         string
		value       any
		reason      string
		schedulable bool
	}{
		{name: "authorized administrator enabled", schedulable: true},
		{name: "authorized administrator disabled"},
		{name: "access token missing but refreshable", key: "access_token", value: ""},
		{name: "actual scope missing resource invoke", key: "scope", value: "openid profile email offline_access chatgpt.tokens.use.direct", reason: "OPENAI_SIWC_SCOPE_INSUFFICIENT", schedulable: true},
		{name: "actual scope missing", key: "scope", value: "", reason: "OPENAI_SIWC_SCOPE_INSUFFICIENT"},
		{name: "registration missing", key: "client_id", reason: "OPENAI_SIWC_REGISTRATION_INVALID"},
		{name: "registration host missing", key: "ext_agent_host_id", reason: "OPENAI_SIWC_REGISTRATION_INVALID"},
		{name: "verified issuer missing", key: "verified_issuer", reason: "OPENAI_SIWC_IDENTITY_UNVERIFIED"},
		{name: "verified subject missing", key: "verified_subject", reason: "OPENAI_SIWC_IDENTITY_UNVERIFIED"},
		{name: "refresh credential missing", key: "refresh_token", reason: "OPENAI_SIWC_REFRESH_TOKEN_REQUIRED", schedulable: true},
		{name: "pending", key: "siwc_authorization_status", value: "pending", reason: "OPENAI_SIWC_AUTHORIZATION_REQUIRED", schedulable: true},
		{name: "revoked", key: "siwc_authorization_status", value: "revoked", reason: "OPENAI_SIWC_REVOKED", schedulable: true},
		{name: "authorization unknown", key: "siwc_authorization_status", value: "unknown", reason: "OPENAI_SIWC_AUTHORIZATION_UNKNOWN"},
		{name: "authorization missing", key: "siwc_authorization_status", reason: "OPENAI_SIWC_AUTHORIZATION_REQUIRED"},
		{name: "scope insufficient", key: "siwc_authorization_status", value: "scope_insufficient", reason: "OPENAI_SIWC_SCOPE_INSUFFICIENT"},
		{name: "reauthorization required", key: "siwc_authorization_status", value: "reauthorization_required", reason: "OPENAI_SIWC_REAUTHORIZATION_REQUIRED"},
		{name: "invalid token type", key: "token_type", value: "Basic", reason: "OPENAI_SIWC_TOKEN_TYPE_INVALID"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			account := siwcDTOEligibleAccount()
			account.Schedulable = tc.schedulable
			if tc.key != "" {
				if tc.value == nil {
					delete(account.Credentials, tc.key)
				} else {
					account.Credentials[tc.key] = tc.value
				}
			}
			for name, value := range siwcDTOAccountResponses(account) {
				t.Run(name, func(t *testing.T) {
					encoded, err := json.Marshal(value)
					require.NoError(t, err)
					var decoded struct {
						Eligibility *OpenAISiwcEligibility `json:"openai_siwc_eligibility"`
						Schedulable bool                   `json:"schedulable"`
					}
					require.NoError(t, json.Unmarshal(encoded, &decoded))
					require.Equal(t, &OpenAISiwcEligibility{Version: 1, Eligible: tc.reason == "", Reason: tc.reason}, decoded.Eligibility)
					require.Equal(t, tc.schedulable, decoded.Schedulable)
				})
			}
		})
	}
}

func TestSIWCAccountDTOEligibilityIncompleteAccount(t *testing.T) {
	account := &service.Account{
		Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
		Credentials: map[string]any{"oauth_flow": "siwc", "siwc_authorization_status": "authorized"},
	}
	for name, value := range siwcDTOAccountResponses(account) {
		t.Run(name, func(t *testing.T) {
			encoded, err := json.Marshal(value)
			require.NoError(t, err)
			var decoded struct {
				Eligibility *OpenAISiwcEligibility `json:"openai_siwc_eligibility"`
			}
			require.NoError(t, json.Unmarshal(encoded, &decoded))
			require.Equal(t, &OpenAISiwcEligibility{Version: 1, Reason: "OPENAI_SIWC_REGISTRATION_INVALID"}, decoded.Eligibility)
		})
	}
}

func TestSIWCAccountDTOEligibilityRejectsStaleCache(t *testing.T) {
	cases := []struct {
		name, status, reason string
	}{
		{"authorized missing registration and refresh", "authorized", "OPENAI_SIWC_REGISTRATION_INVALID"},
		{"unknown missing registration and refresh", "unknown", "OPENAI_SIWC_AUTHORIZATION_UNKNOWN"},
		{"revoked missing registration and refresh", "revoked", "OPENAI_SIWC_REVOKED"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			account := siwcDTOEligibleAccount()
			delete(account.Credentials, "client_id")
			delete(account.Credentials, "refresh_token")
			account.Credentials["siwc_authorization_status"] = tc.status
			account.Credentials[service.OpenAISiwcEligibilityCredentialKey] = map[string]any{
				"version": 1, "eligible": true, "credential_epoch": "synthetic-stale-eligible-epoch",
			}
			before, err := json.Marshal(account)
			require.NoError(t, err)
			for name, value := range siwcDTOAccountResponses(account) {
				t.Run(name, func(t *testing.T) {
					encoded, err := json.Marshal(value)
					require.NoError(t, err)
					var decoded struct {
						Eligibility *OpenAISiwcEligibility `json:"openai_siwc_eligibility"`
					}
					require.NoError(t, json.Unmarshal(encoded, &decoded))
					require.Equal(t, &OpenAISiwcEligibility{Version: 1, Reason: tc.reason}, decoded.Eligibility)
					require.NotContains(t, string(encoded), "synthetic-stale-eligible-epoch")
				})
			}
			after, err := json.Marshal(account)
			require.NoError(t, err)
			require.JSONEq(t, string(before), string(after))
		})
	}
}

func TestSIWCAccountDTOEligibilityJSONRedactsInternalState(t *testing.T) {
	account := siwcDTOEligibleAccount()
	account.Credentials[service.OpenAISiwcEligibilityCredentialKey] = map[string]any{
		"version": 1, "eligible": false, "reason": "OPENAI_SIWC_REVOKED", "credential_epoch": "synthetic-cached-epoch",
	}
	account.Credentials["id_token"] = "synthetic-secret-id"
	account.Extra = map[string]any{
		service.OpenAISiwcModelCatalogExtraKey: map[string]any{
			"version": 1, "credential_epoch": "synthetic-catalog-epoch", "refresh_revision": 7, "models": []string{"visible-model"},
		},
		service.OpenAISiwcModelCatalogRevisionExtraKey: int64(7),
		"ordinary": "preserved",
	}
	before, err := json.Marshal(account)
	require.NoError(t, err)
	epoch := service.OpenAISiwcCredentialEpoch(account)
	require.NotEmpty(t, epoch)

	for name, value := range siwcDTOAccountResponses(account) {
		t.Run(name, func(t *testing.T) {
			encoded, err := json.Marshal(value)
			require.NoError(t, err)
			var decoded struct {
				Eligibility map[string]any `json:"openai_siwc_eligibility"`
				Credentials map[string]any `json:"credentials"`
				Extra       map[string]any `json:"extra"`
			}
			require.NoError(t, json.Unmarshal(encoded, &decoded))
			require.Equal(t, map[string]any{"version": float64(1), "eligible": true}, decoded.Eligibility)
			for _, key := range []string{"access_token", "refresh_token", "id_token", "verified_issuer", "verified_subject", service.OpenAISiwcEligibilityCredentialKey} {
				require.NotContains(t, decoded.Credentials, key)
			}
			require.Equal(t, "siwc", decoded.Credentials["oauth_flow"])
			require.Equal(t, "authorized", decoded.Credentials["siwc_authorization_status"])
			require.Equal(t, map[string]any{"ordinary": "preserved"}, decoded.Extra)
			for _, secret := range []string{"synthetic-secret-access", "synthetic-secret-refresh", "synthetic-secret-id", "synthetic-verified-subject", "synthetic-cached-epoch", "synthetic-catalog-epoch", "credential_epoch", "refresh_revision", epoch} {
				require.NotContains(t, string(encoded), secret)
			}
		})
	}
	after, err := json.Marshal(account)
	require.NoError(t, err)
	require.JSONEq(t, string(before), string(after), "DTO projection preserves the original credentials and extra maps")
}

func TestSIWCAccountDTOEligibilityNonSIWCOmitsField(t *testing.T) {
	cases := []struct {
		name, platform, accountType, flow string
	}{
		{"openai codex oauth", service.PlatformOpenAI, service.AccountTypeOAuth, ""},
		{"openai api key", service.PlatformOpenAI, service.AccountTypeAPIKey, "siwc"},
		{"openai web", service.PlatformOpenAI, service.AccountTypeWeb, "siwc"},
		{"another provider", service.PlatformAnthropic, service.AccountTypeOAuth, "siwc"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			account := siwcDTOEligibleAccount()
			account.Platform, account.Type = tc.platform, tc.accountType
			account.Credentials["oauth_flow"] = tc.flow
			account.Extra = map[string]any{"ordinary": "preserved"}
			for name, value := range siwcDTOAccountResponses(account) {
				t.Run(name, func(t *testing.T) {
					encoded, err := json.Marshal(value)
					require.NoError(t, err)
					var decoded map[string]any
					require.NoError(t, json.Unmarshal(encoded, &decoded))
					require.NotContains(t, decoded, "openai_siwc_eligibility")
					require.Equal(t, map[string]any{"ordinary": "preserved"}, decoded["extra"])
				})
			}
		})
	}
}

func TestSIWCAccountDTOEligibilityLitePreservesMissingProjection(t *testing.T) {
	account := &Account{Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Credentials: map[string]any{
		"oauth_flow": "siwc", "siwc_authorization_status": "authorized",
	}}
	item := AccountListItemFromAccount(account)
	require.Nil(t, item.OpenAISiwcEligibility)
	encoded, err := json.Marshal(item)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "openai_siwc_eligibility")
}

func siwcDTOEligibleAccount() *service.Account {
	return &service.Account{
		ID: 10, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
		Status: service.StatusActive, Schedulable: true,
		Credentials: map[string]any{
			"oauth_flow": "siwc", "client_id": "synthetic-issued-id", "ext_agent_host_id": "synthetic-host",
			"verified_issuer": openai.SIWCIssuer, "verified_subject": "synthetic-verified-subject",
			"siwc_authorization_status": "authorized", "scope": openai.SIWCScopes,
			"granted_scopes": openai.SIWCGrantedScopes(openai.SIWCScopes), "token_type": "Bearer",
			"access_token": "synthetic-secret-access", "refresh_token": "synthetic-secret-refresh",
		},
	}
}

func siwcDTOAccountResponses(account *service.Account) map[string]any {
	detail := AccountFromService(account)
	shallow := AccountFromServiceShallow(account)
	return map[string]any{
		"detail": detail, "shallow": shallow,
		"lite detail": AccountListItemFromAccount(detail), "lite shallow": AccountListItemFromAccount(shallow),
	}
}
