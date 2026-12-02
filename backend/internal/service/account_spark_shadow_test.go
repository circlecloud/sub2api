package service

import (
	"context"
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAccountSparkShadowHelpers(t *testing.T) {
	pid := int64(100)
	normal := &Account{ID: 100}
	require.False(t, normal.IsShadow())
	require.False(t, normal.IsCredentialShadow())
	require.Equal(t, QuotaDimensionGlobal, normal.QuotaDimensionOrDefault())
	shadow := &Account{ID: 200, ParentAccountID: &pid, QuotaDimension: QuotaDimensionSpark}
	require.True(t, shadow.IsShadow())
	require.True(t, shadow.IsCredentialShadow())
	require.Equal(t, QuotaDimensionSpark, shadow.QuotaDimensionOrDefault())
}

func TestSIWCShadowResourceAndCredentialOwnership(t *testing.T) {
	parentID := int64(10)
	shadow := &Account{
		ID: 11, Platform: PlatformOpenAI, Type: AccountTypeOAuth, ParentAccountID: &parentID,
		QuotaDimension: QuotaDimensionGlobal, UpstreamProtocol: UpstreamProtocolSIWC,
		Credentials: map[string]any{"oauth_flow": "\u2002SiWC\t", "access_token": "child-token"},
	}
	require.True(t, shadow.IsSIWCShadow())
	require.True(t, shadow.IsShadow())
	require.False(t, shadow.IsCredentialShadow())
	require.Equal(t, parentID, shadow.ResourceAccountID())
	resolved, err := resolveCredentialAccount(context.Background(), nil, shadow)
	require.NoError(t, err)
	require.Same(t, shadow, resolved)

	shadow.Credentials["oauth_flow"] = "codex"
	require.False(t, shadow.IsSIWCShadow())
	require.True(t, shadow.IsShadow())
	require.Equal(t, shadow.ID, shadow.ResourceAccountID())
	resolved, err = resolveCredentialAccount(context.Background(), nil, shadow)
	require.ErrorContains(t, err, "unsupported shadow credential route")
	require.Nil(t, resolved)
	shadow.UpstreamProtocol = "unknown"
	resolved, err = resolveCredentialAccount(context.Background(), nil, shadow)
	require.ErrorContains(t, err, "unsupported shadow credential route")
	require.Nil(t, resolved)
}

func TestSIWCShadowParentIdentityUsesAuthorizedEmailAndWorkspace(t *testing.T) {
	parent := &Account{ID: 27, Platform: PlatformOpenAI, Type: AccountTypeWeb, Status: StatusError,
		Credentials: map[string]any{"access_token": "opaque-parent-token", "email": "new-input@example.test", "authorized_email": "parent@example.test"},
	}
	require.Error(t, ValidateSIWCShadowParent(parent), "bare stored email has no authorization proof")
	jwtWithEmail := func(email string) string {
		return "eyJhbGciOiJub25lIn0." + base64.RawURLEncoding.EncodeToString([]byte(`{"email":"`+email+`"}`)) + ".test"
	}
	parent.Credentials["id_token"] = jwtWithEmail("parent@example.test")
	require.Error(t, ValidateSIWCShadowParent(parent), "unverified token claim cannot establish an authorized email")

	RecordOpenAIAuthorizedIdentity(parent.Credentials, " PARENT@example.test ")
	got, err := SIWCShadowParentEmail(parent)
	require.NoError(t, err)
	require.Equal(t, "parent@example.test", got)
	initial, err := SIWCShadowParentIdentity(parent)
	require.NoError(t, err)
	require.Len(t, initial, 64)

	parent.Credentials["email"] = "changed-input@example.test"
	parent.Credentials["access_token"] = "rotated-parent-token"
	RecordOpenAIAuthorizedIdentity(parent.Credentials, "parent@example.test")
	rotated, err := SIWCShadowParentIdentity(parent)
	require.NoError(t, err)
	require.Equal(t, initial, rotated)

	parent.Credentials["chatgpt_account_id"] = "another-workspace"
	RecordOpenAIAuthorizedIdentity(parent.Credentials, "parent@example.test")
	changed, err := SIWCShadowParentIdentity(parent)
	require.NoError(t, err)
	require.NotEqual(t, initial, changed)

	parent.Credentials["id_token"] = jwtWithEmail("other@example.test")
	parent.Credentials[OpenAIAuthorizedIdentityCredentialKey] = openAIIdentityCredentialDigest(parent.Credentials, "parent@example.test")
	require.ErrorContains(t, ValidateSIWCShadowParent(parent), "conflicting authorized emails")
}
