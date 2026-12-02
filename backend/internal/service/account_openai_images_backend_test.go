package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestAccount_IsOpenAIImagesBackendEnabled(t *testing.T) {
	tests := []struct {
		name    string
		account *Account
		want    bool
	}{
		{
			name: "OpenAI OAuth web backend true enables backend images",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Extra: map[string]any{
					openAIOAuthWebBackendEnabledExtraKey: true,
				},
			},
			want: true,
		},
		{
			name: "OpenAI OAuth web backend false disables legacy backend images flag",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Extra: map[string]any{
					openAIOAuthWebBackendEnabledExtraKey:    false,
					openAIOAuthImagesBackendEnabledExtraKey: true,
				},
			},
			want: false,
		},
		{
			name: "OpenAI OAuth legacy images backend true enables backend images when web key is missing",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Extra: map[string]any{
					openAIOAuthImagesBackendEnabledExtraKey: true,
				},
			},
			want: true,
		},
		{
			name: "OpenAI OAuth missing web and legacy keys defaults false",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Extra:    map[string]any{},
			},
			want: false,
		},
		{
			name: "OpenAI OAuth legacy images backend false stays false",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Extra: map[string]any{
					openAIOAuthImagesBackendEnabledExtraKey: false,
				},
			},
			want: false,
		},
		{
			name: "OpenAI OAuth web backend non bool stays false",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Extra: map[string]any{
					openAIOAuthWebBackendEnabledExtraKey: "true",
				},
			},
			want: false,
		},
		{
			name: "OpenAI APIKey web backend true stays false",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeAPIKey,
				Extra: map[string]any{
					openAIOAuthWebBackendEnabledExtraKey: true,
				},
			},
			want: false,
		},
		{
			name: "Anthropic web backend true stays false",
			account: &Account{
				Platform: PlatformAnthropic,
				Type:     AccountTypeOAuth,
				Extra: map[string]any{
					openAIOAuthWebBackendEnabledExtraKey: true,
				},
			},
			want: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, tc.account.IsOpenAIImagesBackendEnabled())
		})
	}
}

func TestAccount_IsOpenAIImagesBackendEnabled_MatchesWebBackendWrapper(t *testing.T) {
	tests := []struct {
		name    string
		account *Account
	}{
		{
			name: "web backend true",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Extra: map[string]any{
					openAIOAuthWebBackendEnabledExtraKey: true,
				},
			},
		},
		{
			name: "legacy images backend true without web key",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Extra: map[string]any{
					openAIOAuthImagesBackendEnabledExtraKey: true,
				},
			},
		},
		{
			name: "web backend false overrides legacy images backend true",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Extra: map[string]any{
					openAIOAuthWebBackendEnabledExtraKey:    false,
					openAIOAuthImagesBackendEnabledExtraKey: true,
				},
			},
		},
		{
			name: "web account",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeWeb,
			},
		},
		{
			name:    "nil account",
			account: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.account.IsOpenAIWebBackendEnabled(), tc.account.IsOpenAIImagesBackendEnabled())
		})
	}
}

func TestAccount_ChatGPTFreeFeatureSnapshot(t *testing.T) {
	t.Parallel()

	t.Run("empty extra returns zero values", func(t *testing.T) {
		a := &Account{}
		remaining, limit, resetAt, blocked := a.ChatGPTFreeFeatureSnapshot("image_gen")
		require.Nil(t, remaining)
		require.Nil(t, limit)
		require.Nil(t, resetAt)
		require.False(t, blocked)
	})

	t.Run("parses blocked snapshot", func(t *testing.T) {
		a := &Account{Extra: map[string]any{
			"chatgpt_blocked_file_upload_active":    true,
			"chatgpt_blocked_file_upload_resets_at": "2026-05-10T05:46:48.275985Z",
			"chatgpt_blocked_file_upload_limit":     3.0,
			"chatgpt_limits_file_upload_remaining":  0.0,
			"chatgpt_limits_file_upload_reset_at":   "2026-05-10T05:46:48.268279Z",
		}}
		remaining, limit, resetAt, blocked := a.ChatGPTFreeFeatureSnapshot("file_upload")
		require.NotNil(t, remaining)
		require.Equal(t, 0.0, *remaining)
		require.NotNil(t, limit)
		require.Equal(t, 3.0, *limit)
		require.NotNil(t, resetAt)
		require.True(t, blocked)
	})

	t.Run("falls back to limits reset_at when not blocked", func(t *testing.T) {
		a := &Account{Extra: map[string]any{
			"chatgpt_limits_image_gen_remaining": 5.0,
			"chatgpt_limits_image_gen_reset_at":  "2026-05-11T04:49:45.268314Z",
		}}
		remaining, _, resetAt, blocked := a.ChatGPTFreeFeatureSnapshot("image_gen")
		require.NotNil(t, remaining)
		require.Equal(t, 5.0, *remaining)
		require.NotNil(t, resetAt)
		require.False(t, blocked)
	})

	t.Run("preserves legacy blocked limit and reset without blocked state when active is false", func(t *testing.T) {
		a := &Account{Extra: map[string]any{
			"chatgpt_blocked_image_gen_active":    false,
			"chatgpt_blocked_image_gen_resets_at": "2030-01-01T00:00:00Z",
			"chatgpt_blocked_image_gen_limit":     10.0,
			"chatgpt_limits_image_gen_remaining":  9.0,
			"chatgpt_limits_image_gen_reset_at":   "2030-01-01T00:00:00Z",
		}}
		remaining, limit, resetAt, blocked := a.ChatGPTFreeFeatureSnapshot("image_gen")
		require.NotNil(t, remaining)
		require.Equal(t, 9.0, *remaining)
		require.NotNil(t, limit)
		require.Equal(t, 10.0, *limit)
		require.NotNil(t, resetAt)
		require.False(t, blocked)
	})
}

func TestAccount_IsChatGPTFreeFeatureExhausted(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 5, 10, 5, 0, 0, 0, time.UTC)

	t.Run("no extra data is not exhausted", func(t *testing.T) {
		a := &Account{}
		require.False(t, a.IsChatGPTFreeFeatureExhausted("file_upload", now))
	})

	t.Run("blocked with future resetAt is exhausted", func(t *testing.T) {
		a := &Account{Extra: map[string]any{
			"chatgpt_blocked_file_upload_active":    true,
			"chatgpt_blocked_file_upload_resets_at": "2026-05-10T05:46:48.275985Z",
			"chatgpt_blocked_file_upload_limit":     3.0,
		}}
		require.True(t, a.IsChatGPTFreeFeatureExhausted("file_upload", now))
	})

	t.Run("legacy blocked reset and limit without active marker is not exhausted when remaining is positive", func(t *testing.T) {
		a := &Account{Extra: map[string]any{
			"chatgpt_blocked_image_gen_resets_at":   "2026-05-10T06:00:00Z",
			"chatgpt_blocked_image_gen_limit":       10.0,
			"chatgpt_limits_image_gen_remaining":    9.0,
			"chatgpt_limits_image_gen_reset_at":     "2026-05-10T06:00:00Z",
			"chatgpt_blocked_image_gen_title":       nil,
			"chatgpt_blocked_image_gen_active":      false,
			"chatgpt_blocked_image_gen_description": nil,
		}}
		require.False(t, a.IsChatGPTFreeFeatureExhausted("image_gen", now))
	})

	t.Run("remaining zero with future resetAt is exhausted", func(t *testing.T) {
		a := &Account{Extra: map[string]any{
			"chatgpt_limits_image_gen_remaining": 0.0,
			"chatgpt_limits_image_gen_reset_at":  "2026-05-10T06:00:00Z",
		}}
		require.True(t, a.IsChatGPTFreeFeatureExhausted("image_gen", now))
	})

	t.Run("expired resetAt is not exhausted", func(t *testing.T) {
		a := &Account{Extra: map[string]any{
			"chatgpt_blocked_file_upload_resets_at": "2026-05-10T04:00:00Z",
		}}
		require.False(t, a.IsChatGPTFreeFeatureExhausted("file_upload", now))
	})

	t.Run("remaining positive is not exhausted", func(t *testing.T) {
		a := &Account{Extra: map[string]any{
			"chatgpt_limits_image_gen_remaining": 2.0,
			"chatgpt_limits_image_gen_reset_at":  "2026-05-10T06:00:00Z",
		}}
		require.False(t, a.IsChatGPTFreeFeatureExhausted("image_gen", now))
	})
}

func TestAccount_ChatGPTFreeInitUpdatedAt(t *testing.T) {
	t.Parallel()

	t.Run("missing returns nil", func(t *testing.T) {
		a := &Account{}
		require.Nil(t, a.ChatGPTFreeInitUpdatedAt())
	})

	t.Run("parses RFC3339", func(t *testing.T) {
		a := &Account{Extra: map[string]any{
			"chatgpt_init_updated_at": "2026-05-10T04:48:00Z",
		}}
		ts := a.ChatGPTFreeInitUpdatedAt()
		require.NotNil(t, ts)
		require.Equal(t, time.Date(2026, 5, 10, 4, 48, 0, 0, time.UTC), ts.UTC())
	})
}
