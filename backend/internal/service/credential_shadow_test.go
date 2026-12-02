package service

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/stretchr/testify/require"
)

// stubCredRepo 是最小化 AccountRepository stub，仅实现 GetByID，供 credential_shadow_test 使用。
// 嵌入接口满足完整方法集；未实现的方法若被调用会 panic，从而快速暴露误调用。
type stubCredRepo struct {
	AccountRepository
	parent *Account
}

func (s *stubCredRepo) GetByID(_ context.Context, _ int64) (*Account, error) {
	return s.parent, nil
}

func newStubCredRepo(parent *Account) AccountRepository {
	return &stubCredRepo{parent: parent}
}

func TestResolveCredentialAccountExcelWebOAuthUsesParentCredentials(t *testing.T) {
	parent := &Account{ID: 100, Platform: PlatformOpenAI, Type: AccountTypeWeb, Status: StatusActive, Credentials: map[string]any{
		"access_token": "excel-at", "refresh_token": "excel-rt", "client_id": openai.ExcelWebOAuthClientID,
	}}
	shadow := &Account{ID: 200, ParentAccountID: &parent.ID, Platform: PlatformOpenAI, Type: AccountTypeOAuth,
		UpstreamProtocol: UpstreamProtocolExcel, QuotaDimension: QuotaDimensionGlobal, Credentials: map[string]any{},
	}
	repo := newStubCredRepo(parent)
	resolved, err := resolveCredentialAccount(context.Background(), repo, shadow)
	require.NoError(t, err)
	require.Same(t, parent, resolved)
	require.Equal(t, openai.ExcelWebOAuthClientID, OpenAIWebClientIDFromAccount(resolved))
	require.Equal(t, "excel-rt", OpenAIWebRefreshTokenFromAccount(resolved))
	parent.Credentials = MergeOpenAIWebOAuthTokenCredentials(parent, &OpenAITokenInfo{
		AccessToken: "renewed-at", RefreshToken: "renewed-rt", ClientID: openai.ExcelWebOAuthClientID,
	})
	resolved, err = resolveCredentialAccount(context.Background(), repo, shadow)
	require.NoError(t, err)
	require.Equal(t, "renewed-at", resolved.GetCredential("access_token"))
	require.Equal(t, "renewed-rt", OpenAIWebRefreshTokenFromAccount(resolved))
	require.Empty(t, shadow.Credentials)
}

func TestResolveCredentialAccount(t *testing.T) {
	ctx := context.Background()
	pid := int64(100)

	// 普通账号（非影子）→ 返回自身
	parent := &Account{ID: 100, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive}
	repo := newStubCredRepo(parent)
	got, err := resolveCredentialAccount(ctx, repo, parent)
	require.NoError(t, err)
	require.Equal(t, int64(100), got.ID)

	// 影子账号 + 合法 OpenAI OAuth 母账号 → 返回母账号
	shadow := &Account{ID: 200, ParentAccountID: &pid, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	got, err = resolveCredentialAccount(ctx, repo, shadow)
	require.NoError(t, err)
	require.Equal(t, int64(100), got.ID)

	// 影子账号 + 母账号非 OpenAI OAuth（API Key 类型）→ 返回 error
	badRepo := newStubCredRepo(&Account{ID: 100, Platform: PlatformOpenAI, Type: AccountTypeAPIKey})
	_, err = resolveCredentialAccount(ctx, badRepo, shadow)
	require.Error(t, err)
}
