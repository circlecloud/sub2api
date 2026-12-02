package service

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestOpsErrorCodeRedaction(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		raw  string
		keep []string
		hide []string
	}{
		{"JSON", `{"error":{"code":"server_error"},"code":"root_code","authorization_code":"auth-secret","code_verifier":"verifier-secret","token":"token-secret"}`, []string{`"code":"server_error"`, `"code":"root_code"`}, []string{"auth-secret", "verifier-secret", "token-secret"}},
		{"truncated JSON", `{"type":"response.failed","response":{"error":{"code":"server_is_overloaded","authorization_code":"auth-secret","code_verifier":"verifier-secret","token":"token-secret"},"output":[`, []string{`"code":"server_is_overloaded"`}, []string{"auth-secret", "verifier-secret", "token-secret"}},
		{"SSE", "event: response.failed\ndata: {\"response\":{\"error\":{\"code\":\"rate_limit_exceeded\"}},\"authorization_code\":\"auth-secret\",\"code_verifier\":\"verifier-secret\",\"token\":\"token-secret\"}\n\ndata: [DONE]", []string{`"code":"rate_limit_exceeded"`, "event: response.failed", "data: [DONE]"}, []string{"auth-secret", "verifier-secret", "token-secret"}},
		{"truncated SSE", "event: error\ndata: {\"error\":{\"code\":\"overloaded_error\",\"authorization_code\":\"auth-secret\"},\"output\":[", []string{`"code":"overloaded_error"`}, []string{"auth-secret"}},
		{"plain text", `code=server_error authorization_code=auth-secret code_verifier=verifier-secret token=token-secret Bearer bearer-secret`, []string{"code=server_error"}, []string{"auth-secret", "verifier-secret", "token-secret", "bearer-secret"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for _, sanitize := range []struct {
				name string
				fn   func(string) string
			}{
				{"text", redactOpsSensitiveText},
				{"queue body", func(raw string) string { out, _ := SanitizeOpsErrorBodyForQueue(raw); return out }},
				{"queue text", func(raw string) string { return SanitizeOpsErrorTextForQueue(raw, 20*1024) }},
				{"storage", func(raw string) string { out, _ := sanitizeErrorBodyForStorage(raw, 20*1024); return out }},
			} {
				t.Run(sanitize.name, func(t *testing.T) {
					out := sanitize.fn(tt.raw)
					for _, want := range tt.keep {
						if !strings.Contains(out, want) {
							t.Errorf("missing %q in %s", want, out)
						}
					}
					for _, secret := range tt.hide {
						if strings.Contains(out, secret) {
							t.Errorf("credential %q leaked in %s", secret, out)
						}
					}
					if again := sanitize.fn(out); again != out {
						t.Errorf("not idempotent: %s -> %s", out, again)
					}
				})
			}
		})
	}
}

func TestIsSensitiveKey_TokenBudgetKeysNotRedacted(t *testing.T) {
	t.Parallel()

	for _, key := range []string{
		"max_tokens",
		"max_output_tokens",
		"max_input_tokens",
		"max_completion_tokens",
		"max_tokens_to_sample",
		"budget_tokens",
		"prompt_tokens",
		"completion_tokens",
		"input_tokens",
		"output_tokens",
		"total_tokens",
		"token_count",
	} {
		if isSensitiveKey(key) {
			t.Fatalf("expected key %q to NOT be treated as sensitive", key)
		}
	}

	for _, key := range []string{
		"authorization",
		"Authorization",
		"access_token",
		"refresh_token",
		"id_token",
		"session_token",
		"token",
		"client_secret",
		"private_key",
		"signature",
	} {
		if !isSensitiveKey(key) {
			t.Fatalf("expected key %q to be treated as sensitive", key)
		}
	}
}

func TestSanitizeAndTrimJSONPayload_PreservesTokenBudgetFields(t *testing.T) {
	t.Parallel()

	raw := []byte(`{"model":"claude-3","max_tokens":123,"thinking":{"type":"enabled","budget_tokens":456},"access_token":"abc","messages":[{"role":"user","content":"hi"}]}`)
	out, _, _ := sanitizeAndTrimJSONPayload(raw, 10*1024)
	if out == "" {
		t.Fatalf("expected non-empty sanitized output")
	}

	var decoded map[string]any
	if err := json.Unmarshal([]byte(out), &decoded); err != nil {
		t.Fatalf("unmarshal sanitized output: %v", err)
	}

	if got, ok := decoded["max_tokens"].(float64); !ok || got != 123 {
		t.Fatalf("expected max_tokens=123, got %#v", decoded["max_tokens"])
	}

	thinking, ok := decoded["thinking"].(map[string]any)
	if !ok || thinking == nil {
		t.Fatalf("expected thinking object to be preserved, got %#v", decoded["thinking"])
	}
	if got, ok := thinking["budget_tokens"].(float64); !ok || got != 456 {
		t.Fatalf("expected thinking.budget_tokens=456, got %#v", thinking["budget_tokens"])
	}

	if got := decoded["access_token"]; got != "[REDACTED]" {
		t.Fatalf("expected access_token to be redacted, got %#v", got)
	}
}

func TestShrinkToEssentials_IncludesThinking(t *testing.T) {
	t.Parallel()

	root := map[string]any{
		"model":      "claude-3",
		"max_tokens": 100,
		"thinking": map[string]any{
			"type":          "enabled",
			"budget_tokens": 200,
		},
		"messages": []any{
			map[string]any{"role": "user", "content": "first"},
			map[string]any{"role": "user", "content": "last"},
		},
	}

	out := shrinkToEssentials(root)
	if _, ok := out["thinking"]; !ok {
		t.Fatalf("expected thinking to be included in essentials: %#v", out)
	}
}
