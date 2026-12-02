//go:build unit

package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMergePreservingSensitiveCreds_PreservesSensitiveWhenIncomingMissing(t *testing.T) {
	existing := map[string]any{
		"refresh_token": "rt-old",
		"access_token":  "at-old",
		"api_key":       "sk-old",
		"password":      "password-old",
		"session":       "session-old",
		"session_token": "session-token-old",
		"client_secret": "client-secret-old",
		"cookies":       []any{"cookie-old"},
		"base_url":      "https://old.example.com",
	}
	incoming := map[string]any{
		"base_url":      "https://new.example.com",
		"model_mapping": map[string]any{"foo": "bar"},
	}

	out := MergePreservingSensitiveCreds(existing, incoming)

	require.Equal(t, "rt-old", out["refresh_token"], "incoming 没传 refresh_token，应保留 existing")
	require.Equal(t, "at-old", out["access_token"])
	require.Equal(t, "sk-old", out["api_key"])
	require.Equal(t, "password-old", out["password"])
	require.Equal(t, "session-old", out["session"])
	require.Equal(t, "session-token-old", out["session_token"])
	require.Equal(t, "client-secret-old", out["client_secret"])
	require.Equal(t, []any{"cookie-old"}, out["cookies"])
	require.Equal(t, "https://new.example.com", out["base_url"], "非敏感键由 incoming 决定")
	require.Equal(t, map[string]any{"foo": "bar"}, out["model_mapping"])
}

func TestMergePreservingSensitiveCreds_OverwritesWhenIncomingProvidesSensitive(t *testing.T) {
	existing := map[string]any{
		"refresh_token": "rt-old",
		"api_key":       "sk-old",
	}
	incoming := map[string]any{
		"refresh_token": "rt-new",
		// 显式没传 api_key —— 应保留
	}
	out := MergePreservingSensitiveCreds(existing, incoming)
	require.Equal(t, "rt-new", out["refresh_token"], "incoming 显式传入应覆盖")
	require.Equal(t, "sk-old", out["api_key"], "incoming 没传应保留")
}

func TestMergePreservingSensitiveCreds_DoesNotMutateInputs(t *testing.T) {
	existing := map[string]any{"refresh_token": "rt"}
	incoming := map[string]any{"base_url": "x"}

	_ = MergePreservingSensitiveCreds(existing, incoming)

	require.Equal(t, "rt", existing["refresh_token"])
	require.NotContains(t, existing, "base_url")
	require.Equal(t, "x", incoming["base_url"])
	require.NotContains(t, incoming, "refresh_token")
}

func TestMergePreservingSensitiveCreds_NilInputs(t *testing.T) {
	out := MergePreservingSensitiveCreds(nil, map[string]any{"base_url": "x"})
	require.Equal(t, "x", out["base_url"])
	require.NotContains(t, out, "refresh_token")

	out2 := MergePreservingSensitiveCreds(map[string]any{"refresh_token": "rt"}, nil)
	require.Equal(t, "rt", out2["refresh_token"])
}

func TestMergePreservingSensitiveCreds_NonSensitiveDeletionAllowed(t *testing.T) {
	existing := map[string]any{
		"refresh_token": "rt",
		"base_url":      "https://old",
		"project_id":    "p1",
	}
	incoming := map[string]any{
		"base_url": "https://new",
		// 不带 project_id —— 等同删除（非敏感键由 incoming 决定）
	}
	out := MergePreservingSensitiveCreds(existing, incoming)
	require.Equal(t, "rt", out["refresh_token"], "敏感键保留")
	require.Equal(t, "https://new", out["base_url"])
	require.NotContains(t, out, "project_id", "非敏感键 incoming 不传 = 删除")
}

func TestMergeOpenAIWebCredentialEdit_PreservesHiddenCredentials(t *testing.T) {
	existing := map[string]any{
		"email":            "user@example.com",
		"mail_provider_id": int64(12),
		"mailbox_id":       int64(34),
		"refresh_token":    "rt-old",
		"session_token":    "session-old",
		"model_mapping":    map[string]any{"gpt-old": "gpt-upstream-old"},
	}
	incoming := map[string]any{
		"model_mapping": map[string]any{"gpt-new": "gpt-upstream-new"},
	}

	out := MergeOpenAIWebCredentialEdit(existing, incoming)

	require.Equal(t, "user@example.com", out["email"])
	require.Equal(t, int64(12), out["mail_provider_id"])
	require.Equal(t, int64(34), out["mailbox_id"])
	require.Equal(t, "rt-old", out["refresh_token"])
	require.Equal(t, "session-old", out["session_token"])
	require.Equal(t, incoming["model_mapping"], out["model_mapping"])
	require.Equal(t, existing["model_mapping"], map[string]any{"gpt-old": "gpt-upstream-old"}, "不得修改原 map")
}

func TestIsSensitiveCredentialKey(t *testing.T) {
	require.True(t, IsSensitiveCredentialKey("refresh_token"))
	require.True(t, IsSensitiveCredentialKey("password"))
	require.True(t, IsSensitiveCredentialKey("session"))
	require.True(t, IsSensitiveCredentialKey("cookie_header"))
	require.True(t, IsSensitiveCredentialKey("cookies"))
	require.True(t, IsSensitiveCredentialKey("api_key"))
	require.True(t, IsSensitiveCredentialKey("session"))
	require.True(t, IsSensitiveCredentialKey("cookie_header"))
	require.True(t, IsSensitiveCredentialKey("cookies"))
	require.True(t, IsSensitiveCredentialKey("private_key"))
	require.False(t, IsSensitiveCredentialKey("base_url"))
	require.False(t, IsSensitiveCredentialKey(""))
	require.False(t, IsSensitiveCredentialKey("model_mapping"))
}
