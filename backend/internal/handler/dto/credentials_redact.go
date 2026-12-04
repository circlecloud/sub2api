// Package dto provides data transfer objects for HTTP handlers.
package dto

import "github.com/Wei-Shaw/sub2api/internal/service"

// RedactCredentials 复制一份 in，剥离 service.SensitiveCredentialKeys 列出的所有敏感子键，
// 并产出一个 has_<key> 状态 map 表示哪些敏感键存在且非零值。
//
// 输入 nil 时返回 nil, nil（避免响应里出现空对象）。
// 不修改入参；调用方拿到的 out 可安全序列化进 JSON 返回前端。
func RedactCredentials(in map[string]any) (out map[string]any, status map[string]bool) {
	if in == nil {
		return nil, nil
	}
	if in["auth_mode"] == service.FireFlyAuthModeAdobe {
		out = map[string]any{"auth_mode": service.FireFlyAuthModeAdobe}
		status = map[string]bool{}
		for _, key := range []string{"cookie_header", "access_token"} {
			present := isCredentialValuePresent(in[key])
			out["has_"+key] = present
			status["has_"+key] = present
		}
		for _, key := range []string{"auth_status", "auth_checked_at"} {
			if value, ok := in[key].(string); ok {
				out[key] = value
			}
		}
		return out, status
	}
	out = make(map[string]any, len(in))
	for k, v := range in {
		if internalOpenAICredential(k) {
			continue
		}
		if service.IsSensitiveCredentialKey(k) {
			if isCredentialValuePresent(v) {
				if status == nil {
					status = make(map[string]bool, 4)
				}
				status["has_"+k] = true
			}
			continue
		}
		out[k] = redactNestedCredentialSecrets(v)
	}
	return out, status
}

func internalOpenAICredential(key string) bool {
	return key == service.OpenAIAuthorizedIdentityCredentialKey || key == service.SIWCShadowParentIdentityCredentialKey
}

func redactNestedCredentialSecrets(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			if !service.IsSensitiveCredentialKey(key) && !internalOpenAICredential(key) {
				out[key] = redactNestedCredentialSecrets(item)
			}
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = redactNestedCredentialSecrets(item)
		}
		return out
	default:
		return value
	}
}

// isCredentialValuePresent 判断值是否"存在且非零"。空字符串、nil、false 均视为未配置；
// 其余非零类型（数字、对象、字符串等）视为已配置。
func isCredentialValuePresent(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case string:
		return x != ""
	case bool:
		return x
	default:
		return true
	}
}
