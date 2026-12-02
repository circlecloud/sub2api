package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGetOpenAICodexUserAgentValidatesRawHeaderBeforeCaching(t *testing.T) {
	const valid = "codex_cli_rs/0.140.0 (Linux)\tterminal"
	for _, tt := range []struct {
		name, raw, want string
	}{
		{"leading_cr", "\r" + valid, DefaultOpenAICodexUserAgent},
		{"trailing_lf", valid + "\n", DefaultOpenAICodexUserAgent},
		{"injected_header", valid + "\r\nX-Injected: yes", DefaultOpenAICodexUserAgent},
		{"nul", valid + "\x00", DefaultOpenAICodexUserAgent},
		{"del", valid + "\x7f", DefaultOpenAICodexUserAgent},
		{"leading_vertical_tab", "\v" + valid, DefaultOpenAICodexUserAgent},
		{"trailing_form_feed", valid + "\f", DefaultOpenAICodexUserAgent},
		{"valid_tab_and_spaces", " \t" + valid + " ", valid},
		{"empty", " \t", DefaultOpenAICodexUserAgent},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo := newCodexVersionSyncSettingRepoStub(map[string]string{SettingKeyOpenAICodexUserAgent: tt.raw})
			svc := NewSettingService(repo, nil)
			require.Equal(t, tt.want, svc.GetOpenAICodexUserAgent(t.Context()))
			cached, ok := svc.openAICodexUACache.Load().(*cachedOpenAICodexUserAgent)
			require.True(t, ok)
			require.Equal(t, tt.want, cached.value)
			require.Equal(t, tt.want, svc.GetOpenAICodexUserAgent(t.Context()), "cache hit must remain safe")
		})
	}
}

func TestCanonicalCodexIdentityValidatesBeforeTrimming(t *testing.T) {
	codexCanonicalUAMu.RLock()
	previous := codexCanonicalUAResolver
	codexCanonicalUAMu.RUnlock()
	t.Cleanup(func() { SetCodexCanonicalUserAgentResolver(previous) })

	for _, raw := range []string{
		"\ncodex-tui/0.200.1 (Windows)",
		"codex-tui/0.200.1 (Windows)\n",
		"codex-tui/0.200.1 bad\x00",
	} {
		SetCodexCanonicalUserAgentResolver(func() string { return raw })
		identity := resolveCodexOutboundIdentity("")
		require.Equal(t, codexCLIUserAgent, identity.userAgent)
		require.Equal(t, codexCLIVersion, identity.version)
	}

	SetCodexCanonicalUserAgentResolver(nil)
	identity := resolveCodexOutboundIdentity("codex_cli_rs/0.145.2 (Windows)\n")
	require.Equal(t, codexCLIUserAgent, identity.userAgent)
}
