package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIsOpenAIWebAccountCanonicalType(t *testing.T) {
	cases := []struct {
		name    string
		account *Account
		want    bool
	}{
		{"canonical web", &Account{Platform: PlatformOpenAI, Type: AccountTypeWeb}, true},
		{"unsupported type", &Account{Platform: PlatformOpenAI, Type: "openai-login"}, false},
		{"other platform", &Account{Platform: PlatformAnthropic, Type: AccountTypeWeb}, false},
		{"oauth", &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth}, false},
		{"nil", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, IsOpenAIWebAccount(tc.account))
		})
	}
}
