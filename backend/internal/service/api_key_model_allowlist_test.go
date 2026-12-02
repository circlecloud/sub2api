package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAPIKeyModelAllowlistAllowsExactClientIDs(t *testing.T) {
	var unloaded *APIKeyModelAllowlist
	require.True(t, unloaded.Allows("anything"))
	require.True(t, (&APIKeyModelAllowlist{}).Allows("anything"))
	list := &APIKeyModelAllowlist{Enabled: true, Models: []string{"gpt-x", "gemini-pro", "CustomModel", "claude-opus"}}
	for _, model := range []string{"gpt-x", " gpt-x ", "gemini-pro", "CustomModel", "claude-opus"} {
		require.True(t, list.Allows(model), model)
	}
	for _, model := range []string{"", "GPT-X", "custommodel", "gpt-x-high", "gpt-x-thinking", "claude-opus-thinking", "mapped-model", "gpt-*", "models/gemini-pro", "models/models/gemini-pro"} {
		require.False(t, list.Allows(model), model)
	}
	require.False(t, (&APIKeyModelAllowlist{Enabled: true}).Allows("gpt-x"))
}

func TestAPIKeyModelAllowlistPreservesPublicAliasPrefixes(t *testing.T) {
	for _, tc := range []struct {
		allowed string
		denied  string
	}{
		{allowed: "foo", denied: "models/foo"},
		{allowed: "models/foo", denied: "foo"},
	} {
		list := &APIKeyModelAllowlist{Enabled: true, Models: []string{" " + tc.allowed + " "}}
		require.NoError(t, list.Validate())
		list = list.Normalize()
		require.Equal(t, []string{tc.allowed}, list.Models)
		require.True(t, list.Allows(" "+tc.allowed+" "))
		require.False(t, list.Allows(tc.denied))
	}
}

func TestAPIKeyModelAllowlistNormalizeAndValidate(t *testing.T) {
	var unloaded *APIKeyModelAllowlist
	require.Nil(t, unloaded.Normalize())
	require.NoError(t, unloaded.Validate())
	require.NoError(t, (&APIKeyModelAllowlist{}).Validate())
	list := &APIKeyModelAllowlist{Enabled: true, Models: []string{" models/gemini-pro ", "models/gemini-pro", "gemini-pro", "GPT-X"}}
	require.NoError(t, list.Validate())
	normalized := list.Normalize()
	require.Equal(t, []string{"models/gemini-pro", "gemini-pro", "GPT-X"}, normalized.Models)
	normalized.Models[0] = "changed"
	require.Equal(t, " models/gemini-pro ", list.Models[0])
	for _, list := range []*APIKeyModelAllowlist{
		{Enabled: true},
		{Enabled: true, Models: []string{" "}},
		{Enabled: true, Models: []string{"gpt-*"}},
		{Enabled: false, Models: []string{"*"}},
		{Enabled: true, Models: []string{"gpt x"}},
		{Enabled: true, Models: []string{"gpt\nx"}},
	} {
		require.Error(t, list.Validate(), "%#v", list)
	}
}
