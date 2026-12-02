package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestExcelShadowParentRouting(t *testing.T) {
	parentID := int64(10)
	excel := &Account{ID: 11, ParentAccountID: &parentID, QuotaDimension: QuotaDimensionGlobal, UpstreamProtocol: UpstreamProtocolExcel}
	spark := &Account{ID: 12, ParentAccountID: &parentID, QuotaDimension: QuotaDimensionSpark}
	future := time.Now().Add(time.Hour)
	past := time.Now().Add(-time.Hour)
	tests := []struct {
		name             string
		mutate           func(*Account)
		excelOK, sparkOK bool
		excelReason      string
	}{
		{"healthy", func(*Account) {}, true, true, ""},
		// Parent business state belongs to its own route.
		{"global 429", func(a *Account) { a.RateLimitResetAt = &future }, true, true, ""},
		{"global overload", func(a *Account) { a.OverloadUntil = &future }, true, true, ""},
		{"expired cooldown", func(a *Account) { a.RateLimitResetAt = &past; a.OverloadUntil = &past }, true, true, ""},
		// 运维主动关闭母号、只跑 Excel 影子是合法运营场景,不连坐。
		{"manual pause", func(a *Account) { a.Schedulable = false }, true, true, ""},
		{"inactive", func(a *Account) { a.Status = StatusDisabled }, true, false, ""},
		{"error status", func(a *Account) { a.Status = StatusError }, false, false, openAIExcelParentStatusErrorReason},
		{"manual pause and inactive", func(a *Account) { a.Schedulable = false; a.Status = StatusDisabled }, true, false, ""},
		// 真实凭据问题仍然 fail-closed,即使母号已被运维停用也不放宽。
		{"temporary pause", func(a *Account) { a.TempUnschedulableUntil = &future }, true, false, ""},
		{"token expired", func(a *Account) { a.AutoPauseOnExpired = true; a.ExpiresAt = &past }, true, false, ""},
		{"token expired while disabled", func(a *Account) {
			a.Status, a.AutoPauseOnExpired, a.ExpiresAt = StatusDisabled, true, &past
		}, true, false, ""},
		{"missing tokens", func(a *Account) { a.Credentials = nil }, false, true, openAIExcelParentCredentialReason},
		{"wrong type", func(a *Account) { a.Type = AccountTypeAPIKey }, false, false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parent := &Account{ID: parentID, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Credentials: openAITestOAuthRefreshCredentials()}
			tt.mutate(parent)
			lookup := func(id int64) *Account { require.Equal(t, parentID, id); return parent }
			require.Equal(t, tt.excelOK, parentHealthyForShadow(excel, lookup))
			require.Equal(t, tt.sparkOK, parentHealthyForShadow(spark, lookup))
			if tt.excelOK {
				require.Empty(t, excelShadowParentBlockReason(parent))
			} else if tt.excelReason != "" {
				require.Equal(t, tt.excelReason, excelShadowParentBlockReason(parent))
			}
		})
	}
	require.False(t, parentHealthyForShadow(excel, func(int64) *Account { return nil }))
	require.True(t, parentHealthyForShadow(&Account{}, nil))
	require.True(t, parentHealthyForShadow(nil, nil))
	require.Equal(t, openAIExcelParentUnresolvableReason, excelShadowParentBlockReason(nil))
	require.Equal(t, openAIExcelResourcesFallbackReason, orExcelResourceReason(""))
	require.Equal(t, openAIExcelParentRateLimitedReason, orExcelResourceReason(openAIExcelParentRateLimitedReason))
}
