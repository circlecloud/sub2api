package service

import (
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestAccountIsCredentialUsableForExcel(t *testing.T) {
	future := time.Now().Add(time.Hour)
	past := time.Now().Add(-time.Hour)
	tests := []struct {
		name              string
		account           *Account
		excelOK, shadowOK bool
	}{
		{"nil", nil, false, false},
		{"active", &Account{Status: StatusActive, Schedulable: true}, true, true},
		{"disabled", &Account{Status: StatusDisabled}, true, false},
		{"inactive", &Account{Status: "inactive"}, true, false},
		{"manual pause", &Account{Status: StatusActive, Schedulable: false}, true, true},
		{"error", &Account{Status: StatusError}, false, false},
		{"token expired", &Account{Status: StatusActive, AutoPauseOnExpired: true, ExpiresAt: &past}, true, false},
		{"token expired while inactive", &Account{Status: StatusDisabled, AutoPauseOnExpired: true, ExpiresAt: &past}, true, false},
		{"token valid", &Account{Status: StatusActive, AutoPauseOnExpired: true, ExpiresAt: &future}, true, true},
		{"expiry auto pause off", &Account{Status: StatusActive, ExpiresAt: &past}, true, true},
		{"expiry unspecified", &Account{Status: StatusActive, AutoPauseOnExpired: true}, true, true},
		{"temporary cooldown", &Account{Status: StatusActive, TempUnschedulableUntil: &future}, true, false},
		{"cooldown while inactive", &Account{Status: StatusDisabled, TempUnschedulableUntil: &future}, true, false},
		{"cooldown expired", &Account{Status: StatusActive, TempUnschedulableUntil: &past}, true, true},
		{"quota windows checked separately", &Account{Status: StatusActive, RateLimitResetAt: &future, OverloadUntil: &future}, true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.account != nil {
				tt.account.Platform, tt.account.Type = PlatformOpenAI, AccountTypeOAuth
				tt.account.Credentials = openAITestOAuthRefreshCredentials()
			}
			require.Equal(t, tt.excelOK, tt.account.IsCredentialUsableForExcel())
			require.Equal(t, tt.shadowOK, tt.account.IsCredentialUsableForShadow())
		})
	}
}

func TestExcelCredentialSourceRequiresUsableIdentity(t *testing.T) {
	parent, _, _ := excelResourceAccounts()
	for _, tc := range []struct {
		name   string
		mutate func(*Account)
		usable bool
	}{
		{"missing tokens", func(a *Account) { a.Credentials = nil }, false},
		{"refresh only", func(a *Account) { a.Credentials = map[string]any{"refresh_token": "refresh"} }, true},
		{"wrong type", func(a *Account) { a.Type = AccountTypeAPIKey }, false},
		{"wrong platform", func(a *Account) { a.Platform = PlatformAnthropic }, false},
		{"nested shadow", func(a *Account) { id := int64(123); a.ParentAccountID = &id }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := *parent
			tc.mutate(&account)
			require.Equal(t, tc.usable, account.IsCredentialUsableForExcel())
		})
	}
}

func TestAccountExcelShadowHelpers(t *testing.T) {
	parentID := int64(10)
	tests := []struct {
		name         string
		account      *Account
		protocol     string
		excel, spark bool
		resourceID   int64
	}{
		{"nil", nil, UpstreamProtocolDefault, false, false, 0},
		{"legacy", &Account{ID: 10}, UpstreamProtocolDefault, false, false, 10},
		{"blank", &Account{ID: 10, UpstreamProtocol: " "}, UpstreamProtocolDefault, false, false, 10},
		{"spark", &Account{ID: 11, ParentAccountID: &parentID, QuotaDimension: QuotaDimensionSpark}, UpstreamProtocolDefault, false, true, 11},
		{"excel", &Account{ID: 12, ParentAccountID: &parentID, QuotaDimension: QuotaDimensionGlobal, UpstreamProtocol: UpstreamProtocolExcel}, UpstreamProtocolExcel, true, false, 10},
		{"protocol without parent", &Account{ID: 13, UpstreamProtocol: UpstreamProtocolExcel}, UpstreamProtocolExcel, false, false, 13},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.protocol, tt.account.UpstreamProtocolOrDefault())
			require.Equal(t, tt.excel, tt.account.IsBasispointsExcelShadow())
			require.Equal(t, tt.spark, tt.account.IsSparkShadow())
			require.Equal(t, tt.resourceID, tt.account.ResourceAccountID())
			require.False(t, tt.account.IsBasispointsExcelShadow() && tt.account.IsSparkShadow())
		})
	}
}

func TestExcelShadowModelMappingUsesProductIDs(t *testing.T) {
	ids := excelShadowModelIDs()
	require.ElementsMatch(t, []string{"gpt-5.6-sol", "gpt-5.6-luna", "gpt-5.6-terra", "gpt-6-astra", "gpt-6-sol", "gpt-6-luna"}, ids)
	mapping := defaultExcelShadowModelMapping()
	require.Len(t, mapping, len(ids))
	for _, id := range ids {
		require.Equal(t, id, mapping[id])
	}
	ids[0] = "mutated"
	require.NotContains(t, excelShadowModelIDs(), "mutated")
}
