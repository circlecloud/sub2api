package dto

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFireFlyAdobeCredentialsWhitelist(t *testing.T) {
	input := map[string]any{"auth_mode": "adobe", "cookie_header": "secret-cookie", "access_token": "secret-token", "adobe_user_id": "secret-user", "expires_at": "9999999999", "auth_status": "valid", "auth_checked_at": "2026-09-18T00:00:00Z", "unknown": map[string]any{"secret": "hidden"}}
	out, status := RedactCredentials(input)
	require.Equal(t, map[string]any{"auth_mode": "adobe", "has_cookie_header": true, "has_access_token": true, "auth_status": "valid", "auth_checked_at": "2026-09-18T00:00:00Z"}, out)
	require.Equal(t, map[string]bool{"has_cookie_header": true, "has_access_token": true}, status)
	require.Equal(t, "secret-cookie", input["cookie_header"])
}
