package service

import (
	"strings"
	"time"
)

const openAIOAuthImagesBackendEnabledExtraKey = "openai_oauth_images_backend_enabled"

// IsOpenAIImagesBackendEnabled reports whether an OpenAI account can use the
// ChatGPT web backend for image routing.
//
// This is a compatibility wrapper for IsOpenAIWebBackendEnabled. OAuth accounts
// should use accounts.extra.openai_oauth_web_backend_enabled; the legacy
// accounts.extra.openai_oauth_images_backend_enabled key is only a fallback when
// the web key is absent.
func (a *Account) IsOpenAIImagesBackendEnabled() bool {
	return a.IsOpenAIWebBackendEnabled()
}

// IsOpenAIBackendImageLogin reports whether the account is an OpenAI Web
// account (canonical or legacy login) that can only be used for backend image routing.
func (a *Account) IsOpenAIBackendImageLogin() bool {
	return IsOpenAIWebAccount(a)
}

// ChatGPTFreeFeatureSnapshot 返回 free 账号某功能在 account.extra 中缓存的配额快照：
// remaining / limit / resetAt / blocked（blocked 表示命中 blocked_features 中的该条目）。
// 所有返回值均可能为 nil / 零值，调用方应按需检查。
func (a *Account) ChatGPTFreeFeatureSnapshot(feature string) (remaining, limit *float64, resetAt *time.Time, blocked bool) {
	if a == nil || len(a.Extra) == 0 {
		return nil, nil, nil, false
	}
	feature = strings.TrimSpace(feature)
	if feature == "" {
		return nil, nil, nil, false
	}

	if raw, ok := a.Extra["chatgpt_limits_"+feature+"_remaining"]; ok && raw != nil {
		v := parseExtraFloat64(raw)
		remaining = &v
	}

	blockedResetRaw, hasBlockedReset := a.Extra["chatgpt_blocked_"+feature+"_resets_at"]
	if hasBlockedReset && blockedResetRaw != nil {
		if str, ok := blockedResetRaw.(string); ok && strings.TrimSpace(str) != "" {
			if ts, err := parseChatGPTInitTime(str); err == nil {
				resetAt = &ts
			}
		}
	}
	if _, ok := a.Extra["chatgpt_blocked_"+feature+"_active"]; ok {
		blocked = resolveAccountExtraBool(a.Extra, "chatgpt_blocked_"+feature+"_active")
	} else {
		blocked = hasLegacyChatGPTBlockedState(a.Extra, feature)
	}

	if raw, ok := a.Extra["chatgpt_blocked_"+feature+"_limit"]; ok && raw != nil {
		v := parseExtraFloat64(raw)
		limit = &v
	}

	// 若无 blocked reset，但 limits_progress 提供了 reset_at，则采用之。
	if resetAt == nil {
		if raw, ok := a.Extra["chatgpt_limits_"+feature+"_reset_at"]; ok && raw != nil {
			if str, ok := raw.(string); ok && strings.TrimSpace(str) != "" {
				if ts, err := parseChatGPTInitTime(str); err == nil {
					resetAt = &ts
				}
			}
		}
	}

	return remaining, limit, resetAt, blocked
}

func hasLegacyChatGPTBlockedState(extra map[string]any, feature string) bool {
	for _, suffix := range []string{"_title", "_description", "_resets_after_text", "_call_to_action", "_block_reason"} {
		if raw, ok := extra["chatgpt_blocked_"+feature+suffix]; ok && raw != nil {
			if str, ok := raw.(string); ok && strings.TrimSpace(str) != "" {
				return true
			}
		}
	}
	return false
}

// IsChatGPTFreeFeatureExhausted 判定 free 账号某功能当前是否耗尽，不可再用。
//
// 判据：
//   - 若 resetAt == nil，视为未耗尽。
//   - 若 blocked=true 且 now.Before(*resetAt)，耗尽。
//   - 若 remaining != nil 且 remaining == 0 且 now.Before(*resetAt)，耗尽。
//   - resetAt 已过，视为已重置 → 未耗尽。
func (a *Account) IsChatGPTFreeFeatureExhausted(feature string, now time.Time) bool {
	remaining, _, resetAt, blocked := a.ChatGPTFreeFeatureSnapshot(feature)
	if resetAt == nil {
		return false
	}
	if !now.Before(*resetAt) {
		return false
	}
	if blocked {
		return true
	}
	if remaining != nil && *remaining == 0 {
		return true
	}
	return false
}

// ChatGPTFreeInitUpdatedAt 返回上次 chatgpt init probe 的写入时间（来自 account.extra）。
func (a *Account) ChatGPTFreeInitUpdatedAt() *time.Time {
	if a == nil || len(a.Extra) == 0 {
		return nil
	}
	raw, ok := a.Extra["chatgpt_init_updated_at"]
	if !ok || raw == nil {
		return nil
	}
	str, ok := raw.(string)
	if !ok || strings.TrimSpace(str) == "" {
		return nil
	}
	ts, err := parseChatGPTInitTime(str)
	if err != nil {
		return nil
	}
	return &ts
}
