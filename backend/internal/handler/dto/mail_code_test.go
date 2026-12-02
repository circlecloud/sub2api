package dto

import (
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestMailCodeMailboxDTOOnlyExposesPublicCredentialFields(t *testing.T) {
	for _, tc := range []struct {
		providerType       string
		credentials        map[string]any
		clientID, username string
	}{
		{service.MailCodeProviderTypeOutlook, map[string]any{"client_id": "public-client", "refresh_token": "refresh-canary"}, "public-client", ""},
		{service.MailCodeProviderTypeIMAP, map[string]any{"username": "public-username", "password": "password-canary"}, "", "public-username"},
	} {
		t.Run(tc.providerType, func(t *testing.T) {
			box := service.MailCodeMailbox{ID: 1, ProviderType: tc.providerType, Credentials: tc.credentials, Metadata: map[string]any{"safe": "visible", "credentials": tc.credentials, "password": "metadata-canary"}}
			out := MailCodeMailboxFromService(&box)
			require.True(t, out.CredentialsConfigured)
			require.Equal(t, tc.clientID, out.OAuthClientID)
			require.Equal(t, tc.username, out.IMAPUsername)
			raw, err := json.Marshal(out)
			require.NoError(t, err)
			for _, secret := range []string{"refresh-canary", "password-canary", "metadata-canary", "refresh_token", `"credentials":`} {
				require.NotContains(t, string(raw), secret)
			}
			require.Contains(t, string(raw), `"credentials_configured":true`)
			result := MailCodeMailboxImportResultFromService(&service.MailCodeMailboxImportResult{Created: 1, Mailboxes: []service.MailCodeMailbox{box}})
			raw, err = json.Marshal(result)
			require.NoError(t, err)
			require.NotContains(t, string(raw), "canary")
			box.Credentials = nil
			require.False(t, MailCodeMailboxFromService(&box).CredentialsConfigured)
		})
	}
	require.True(t, MailCodeMailboxFromService(&service.MailCodeMailbox{ProviderType: service.MailCodeProviderTypeInbucket}).CredentialsConfigured)
}

func TestMailCodeProviderDTOFiltersNestedCredentialObjects(t *testing.T) {
	provider := &service.MailCodeProvider{Config: map[string]any{"host": "imap.example.com", "credentials": map[string]any{"password": "canary"}, "nested": []any{map[string]any{"refresh_token": "canary", "safe": "yes"}}}}
	raw, err := json.Marshal(MailCodeProviderFromService(provider))
	require.NoError(t, err)
	require.NotContains(t, string(raw), "canary")
	require.NotContains(t, string(raw), `"credentials":`)
	require.Contains(t, string(raw), "imap.example.com")
}
