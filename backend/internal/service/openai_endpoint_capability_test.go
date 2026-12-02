package service

import (
	"errors"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/stretchr/testify/require"
)

func TestAccount_SupportsOpenAIEndpointCapability(t *testing.T) {
	chatOnly := &Account{
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Extra: map[string]any{
			openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions),
		},
	}
	responsesAPIKey := &Account{
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Extra:    map[string]any{},
	}
	oauth := &Account{
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
	}
	web := &Account{
		Platform: PlatformOpenAI,
		Type:     AccountTypeWeb,
	}

	require.True(t, chatOnly.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityResponses))
	require.False(t, chatOnly.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityResponsesNative))
	require.False(t, chatOnly.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityMessages))
	require.False(t, chatOnly.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityResponsesCompact))
	require.False(t, chatOnly.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityResponsesWebSocket))

	for _, capability := range []OpenAIEndpointCapability{
		OpenAIEndpointCapabilityResponses,
		OpenAIEndpointCapabilityResponsesNative,
		OpenAIEndpointCapabilityMessages,
		OpenAIEndpointCapabilityResponsesCompact,
		OpenAIEndpointCapabilityResponsesWebSocket,
	} {
		require.True(t, responsesAPIKey.SupportsOpenAIEndpointCapability(capability))
		require.True(t, oauth.SupportsOpenAIEndpointCapability(capability))
		require.False(t, web.SupportsOpenAIEndpointCapability(capability))
	}

	probeUnsupported := &Account{
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Extra:    map[string]any{openai_compat.ExtraKeyResponsesSupported: false},
	}
	forceResponses := &Account{
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Extra: map[string]any{
			openai_compat.ExtraKeyResponsesMode:      string(openai_compat.ResponsesSupportModeForceResponses),
			openai_compat.ExtraKeyResponsesSupported: false,
		},
	}
	require.False(t, probeUnsupported.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityResponsesNative))
	require.True(t, forceResponses.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityResponsesNative))
}

func TestAccount_OpenAIAPIKeyEndpointCapabilityDefaultsAndExplicitSubsets(t *testing.T) {
	defaultCases := []struct {
		name        string
		credentials map[string]any
	}{
		{name: "credentials missing"},
		{name: "field missing", credentials: map[string]any{"api_key": "sk-test"}},
		{name: "null", credentials: map[string]any{openAIEndpointCapabilitiesCredentialKey: nil}},
		{name: "empty array", credentials: map[string]any{openAIEndpointCapabilitiesCredentialKey: []any{}}},
		{name: "empty object", credentials: map[string]any{openAIEndpointCapabilitiesCredentialKey: map[string]any{}}},
		{name: "unknown array values", credentials: map[string]any{openAIEndpointCapabilitiesCredentialKey: []any{"unknown"}}},
		{name: "unknown object keys", credentials: map[string]any{openAIEndpointCapabilitiesCredentialKey: map[string]any{"unknown": true}}},
	}
	for _, tc := range defaultCases {
		t.Run(tc.name, func(t *testing.T) {
			account := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: tc.credentials}
			for _, capability := range defaultOpenAIAPIKeyEndpointCapabilities {
				require.Equal(t, OpenAIEndpointSupportSupported, account.OpenAIEndpointCapabilitySupport(capability), "capability=%s", capability)
				require.True(t, account.SupportsOpenAIEndpointCapability(capability), "capability=%s", capability)
			}
		})
	}

	textOnly := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{
		openAIEndpointCapabilitiesCredentialKey: []any{"chat_completions", "embeddings"},
	}}
	require.True(t, textOnly.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityChatCompletions))
	require.True(t, textOnly.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityEmbeddings))
	require.False(t, textOnly.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityImagesGenerations))
	require.False(t, textOnly.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityImagesEdits))

	generationOnly := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{
		openAIEndpointCapabilitiesCredentialKey: []any{"images_generations"},
	}}
	require.True(t, generationOnly.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityImagesGenerations))
	require.False(t, generationOnly.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityImagesEdits))
	require.False(t, generationOnly.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityChatCompletions))
	require.False(t, generationOnly.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityEmbeddings))

	editsOnly := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{
		openAIEndpointCapabilitiesCredentialKey: map[string]any{"images_generations": false, "images_edits": true},
	}}
	require.False(t, editsOnly.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityImagesGenerations))
	require.True(t, editsOnly.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityImagesEdits))

	oauth := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{
		openAIEndpointCapabilitiesCredentialKey: []any{"images_generations", "images_edits"},
	}}
	fireFly := &Account{Platform: PlatformOpenAI, Type: AccountTypeFireFly, Credentials: map[string]any{
		openAIEndpointCapabilitiesCredentialKey: []any{"images_generations", "images_edits"},
	}}
	for _, account := range []*Account{oauth, fireFly} {
		require.Equal(t, OpenAIEndpointSupportUnsupported, account.OpenAIEndpointCapabilitySupport(OpenAIEndpointCapabilityImagesGenerations))
		require.False(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityImagesEdits))
	}
}

func TestAccount_SeedanceEndpointCapability(t *testing.T) {
	require.Equal(t, []OpenAIEndpointCapability{OpenAIEndpointCapabilityChatCompletions, OpenAIEndpointCapabilityEmbeddings, OpenAIEndpointCapabilityImagesGenerations, OpenAIEndpointCapabilityImagesEdits}, defaultOpenAIAPIKeyEndpointCapabilities[:])
	require.Equal(t, OpenAIEndpointCapabilitySeedance, normalizeOpenAIEndpointCapability(OpenAIEndpointCapabilitySeedance))
	require.True(t, isConfigurableOpenAIAPIKeyEndpointCapability("seedance"))
	for _, tc := range []struct {
		name         string
		raw          any
		wantSeedance bool
		wantDefaults bool
		wantChat     bool
	}{
		{name: "missing", wantDefaults: true},
		{name: "empty array", raw: []any{}, wantDefaults: true},
		{name: "empty map", raw: map[string]any{}, wantDefaults: true},
		{name: "unknown array", raw: []any{"unknown"}, wantDefaults: true},
		{name: "unknown map", raw: map[string]any{"unknown": true}, wantDefaults: true},
		{name: "invalid value", raw: map[string]any{"seedance": "true"}, wantDefaults: true},
		{name: "string array", raw: []string{"seedance"}, wantSeedance: true},
		{name: "json array", raw: []any{"seedance"}, wantSeedance: true},
		{name: "json map", raw: map[string]any{"seedance": true}, wantSeedance: true},
		{name: "bool map", raw: map[string]bool{"seedance": true}, wantSeedance: true},
		{name: "disabled", raw: map[string]any{"seedance": false}},
		{name: "disabled bool map", raw: map[string]bool{"seedance": false}},
		{name: "four defaults disabled", raw: map[string]any{"chat_completions": false, "embeddings": false, "images_generations": false, "images_edits": false, "seedance": true}, wantSeedance: true},
		{name: "mixed array", raw: []any{"chat_completions", "seedance", "unknown"}, wantSeedance: true, wantChat: true},
		{name: "mixed map", raw: map[string]any{"chat_completions": true, "seedance": true, "images_generations": false}, wantSeedance: true, wantChat: true},
		{name: "mixed disabled", raw: map[string]any{"chat_completions": true, "seedance": false}, wantChat: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "test-key", "base_url": "https://ark.cn-beijing.volces.com/api/v3"}}
			if tc.raw != nil {
				a.Credentials[openAIEndpointCapabilitiesCredentialKey] = tc.raw
			}
			require.Equal(t, tc.wantSeedance, a.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilitySeedance))
			wantState := OpenAIEndpointSupportUnsupported
			if tc.wantSeedance {
				wantState = OpenAIEndpointSupportSupported
			}
			require.Equal(t, wantState, a.OpenAIEndpointCapabilitySupport(OpenAIEndpointCapabilitySeedance))
			for _, capability := range defaultOpenAIAPIKeyEndpointCapabilities {
				want := tc.wantDefaults || (tc.wantChat && capability == OpenAIEndpointCapabilityChatCompletions)
				require.Equal(t, want, a.SupportsOpenAIEndpointCapability(capability), "capability=%s", capability)
			}
		})
	}
	for _, tc := range []struct {
		name   string
		mutate func(*Account)
	}{
		{"oauth", func(a *Account) { a.Type = AccountTypeOAuth }},
		{"firefly", func(a *Account) { a.Type = AccountTypeFireFly }},
		{"web", func(a *Account) { a.Type = AccountTypeWeb }},
		{"grok", func(a *Account) { a.Platform = PlatformGrok }},
		{"anthropic", func(a *Account) { a.Platform = PlatformAnthropic }},
		{"compatible provider", func(a *Account) { a.Platform = "deepseek" }},
		{"shadow", func(a *Account) { id := int64(1); a.ParentAccountID = &id }},
		{"missing base URL", func(a *Account) { delete(a.Credentials, "base_url") }},
		{"blank base URL", func(a *Account) { a.Credentials["base_url"] = "  \t" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "test-key", "base_url": "https://ark.cn-beijing.volces.com/api/v3", openAIEndpointCapabilitiesCredentialKey: []string{"seedance"}}}
			tc.mutate(a)
			require.False(t, a.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilitySeedance))
			require.Equal(t, OpenAIEndpointSupportUnsupported, a.OpenAIEndpointCapabilitySupport(OpenAIEndpointCapabilitySeedance))
		})
	}
	var absent *Account
	require.False(t, absent.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilitySeedance))
}

func TestAccount_SupportsOpenAIResponsesImagesFallback(t *testing.T) {
	defaultNative := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	defaultChatOnly := &Account{
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Extra: map[string]any{
			openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions),
		},
	}
	imagesOnly := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{
		openAIEndpointCapabilitiesCredentialKey: []any{"images_generations"},
	}}
	responsesAndImages := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{
		openAIEndpointCapabilitiesCredentialKey: []any{"chat_completions", "images_generations"},
	}}
	oauth := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth}

	require.True(t, defaultNative.SupportsOpenAIResponsesImagesFallback(OpenAIEndpointCapabilityImagesGenerations))
	require.True(t, defaultChatOnly.SupportsOpenAIResponsesImagesFallback(OpenAIEndpointCapabilityImagesGenerations))
	require.True(t, imagesOnly.SupportsOpenAIResponsesImagesFallback(OpenAIEndpointCapabilityImagesGenerations))
	require.False(t, imagesOnly.SupportsOpenAIResponsesImagesFallback(OpenAIEndpointCapabilityImagesEdits))
	require.True(t, responsesAndImages.SupportsOpenAIResponsesImagesFallback(OpenAIEndpointCapabilityImagesGenerations))
	require.False(t, oauth.SupportsOpenAIResponsesImagesFallback(OpenAIEndpointCapabilityImagesGenerations))
}

func TestShouldTryOpenAIResponsesImagesFallbackAfterSelectionError(t *testing.T) {
	require.False(t, ShouldTryOpenAIResponsesImagesFallbackAfterSelectionError(nil))
	require.True(t, ShouldTryOpenAIResponsesImagesFallbackAfterSelectionError(ErrNoAvailableAccounts))
	for _, reason := range []string{
		OpenAISelectionFailureReasonEndpointIncompatible,
		OpenAISelectionFailureReasonImageCapabilityMismatch,
	} {
		err := &OpenAIAccountSelectionError{Reason: reason, Cause: errors.New("selection failed")}
		require.True(t, ShouldTryOpenAIResponsesImagesFallbackAfterSelectionError(err), "reason=%s", reason)
	}

	for _, err := range []error{
		errors.New("endpoint mismatch"),
		&OpenAIAccountSelectionError{Reason: OpenAISelectionFailureReasonChannelModelRestricted, Cause: errors.New("restricted")},
		&OpenAIAccountSelectionError{Reason: "invalid_request", Cause: errors.New("invalid parameter")},
	} {
		require.False(t, ShouldTryOpenAIResponsesImagesFallbackAfterSelectionError(err))
	}
}

func TestAccount_SupportsOpenAIEndpointCapability_AlphaSearchIdentityMatrix(t *testing.T) {
	tests := []struct {
		name    string
		account *Account
		want    bool
	}{
		{
			name:    "oauth",
			account: &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth},
			want:    true,
		},
		{
			name:    "api key",
			account: &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
			want:    true,
		},
		{
			name: "web agent identity",
			account: &Account{Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{
				"auth_mode": OpenAIAuthModeAgentIdentity,
			}},
			want: true,
		},
		{
			name:    "plain web",
			account: &Account{Platform: PlatformOpenAI, Type: AccountTypeWeb},
			want:    false,
		},
		{
			name: "web personal access token",
			account: &Account{Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{
				"auth_mode": OpenAIAuthModePersonalAccessToken,
			}},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, tt.account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityAlphaSearch))
		})
	}
}

func TestOpenAIWebAccountDoesNotEnableCodexOnlyControls(t *testing.T) {
	web := &Account{Platform: PlatformOpenAI, Type: AccountTypeWeb, Extra: map[string]any{"codex_cli_only": true}}

	require.False(t, web.IsCodexCLIOnlyEnabled())
	require.False(t, web.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityMessages))
	require.False(t, web.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityResponsesCompact))
	require.False(t, web.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityResponsesWebSocket))
}

func TestNormalizeOpenAIEndpointCapability_PreservesResponsesNative(t *testing.T) {
	require.Equal(t,
		OpenAIEndpointCapabilityResponsesNative,
		normalizeOpenAIEndpointCapability(OpenAIEndpointCapabilityResponsesNative),
	)
}

func TestResolveOpenAIEndpointCapabilityClientMessage(t *testing.T) {
	require.Equal(t,
		"No available OpenAI accounts support /v1/messages; chat_completions upstream accounts are incompatible.",
		ResolveOpenAIEndpointCapabilityClientMessage(OpenAISelectionFailureReasonEndpointIncompatible, OpenAIEndpointCapabilityMessages),
	)
	require.Equal(t,
		"No available OpenAI accounts support native /v1/responses semantics; chat_completions upstream accounts are incompatible.",
		ResolveOpenAIEndpointCapabilityClientMessage(OpenAISelectionFailureReasonEndpointIncompatible, OpenAIEndpointCapabilityResponsesNative),
	)
	require.Equal(t,
		"No available OpenAI accounts support /v1/responses/compact; chat_completions upstream accounts are incompatible.",
		ResolveOpenAIEndpointCapabilityClientMessage(OpenAISelectionFailureReasonEndpointIncompatible, OpenAIEndpointCapabilityResponsesCompact),
	)
	require.Empty(t,
		ResolveOpenAIEndpointCapabilityClientMessage("transport_incompatible", OpenAIEndpointCapabilityMessages),
	)
}
