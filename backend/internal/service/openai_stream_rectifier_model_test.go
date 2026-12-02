package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestResolveOpenAIStreamRectifierUpstreamModelUsesAccountMappingAndNormalization(t *testing.T) {
	account := &Account{
		Type: AccountTypeOAuth,
		Credentials: map[string]any{
			"model_mapping": map[string]any{
				"gpt-5": "gpt-5.4-mini",
			},
		},
	}

	got := ResolveOpenAIStreamRectifierUpstreamModel(account, "gpt-5", "")

	require.Equal(t, "gpt-5.4-mini", got)
}

func TestResolveOpenAIStreamRectifierUpstreamModelFallsBackToRequestedModel(t *testing.T) {
	got := ResolveOpenAIStreamRectifierUpstreamModel(nil, " gpt-5.5 ", "")

	require.Equal(t, "gpt-5.5", got)
}

func TestResolveOpenAIStreamRectifierUpstreamModelUsesDefaultMappedModelForClaudeMessages(t *testing.T) {
	got := ResolveOpenAIStreamRectifierUpstreamModel(nil, "claude-sonnet-4-5", "gpt-5.5")

	require.Equal(t, "gpt-5.5", got)
}
