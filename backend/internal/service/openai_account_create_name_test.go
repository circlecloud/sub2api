package service

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestResolveOpenAIAccountCreateName(t *testing.T) {
	for _, tc := range []struct {
		label, platform, name string
		credentials, extra    map[string]any
		want                  string
	}{
		{"blank", PlatformOpenAI, "", map[string]any{"email": " person@example.com "}, nil, "person@example.com"},
		{"whitespace", PlatformOpenAI, "  ", nil, map[string]any{"email": "person@example.com"}, "person@example.com"},
		{"custom", PlatformOpenAI, "My account", map[string]any{"email": "person@example.com"}, nil, "My account"},
		{"unknown", PlatformOpenAI, "", nil, nil, ""},
		{"non string", PlatformOpenAI, "", map[string]any{"email": 42}, nil, ""},
		{"anthropic unchanged", PlatformAnthropic, "", map[string]any{"email": "person@example.com"}, nil, ""},
		{"gemini unchanged", PlatformGemini, "  ", map[string]any{"client_email": "person@example.com"}, nil, "  "},
		{"grok unchanged", PlatformGrok, "custom", map[string]any{"email": "person@example.com"}, nil, "custom"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			require.Equal(t, tc.want, ResolveOpenAIAccountCreateName(tc.platform, tc.name, tc.credentials, tc.extra))
		})
	}
}

func TestBuildOpenAIAccountForCreateDefaultsName(t *testing.T) {
	for _, accountType := range []string{AccountTypeOAuth, AccountTypeWeb, AccountTypeAPIKey} {
		for _, name := range []string{"", "  ", "Custom"} {
			account, err := buildAccountForCreate(&CreateAccountInput{Platform: PlatformOpenAI, Type: accountType, Name: name, Credentials: map[string]any{"email": "person@example.com"}}, nil)
			require.NoError(t, err)
			want := "person@example.com"
			if name == "Custom" {
				want = name
			}
			require.Equal(t, want, account.Name)
		}
	}
}
