//go:build unit

package service

import (
	"bytes"
	"context"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func headerOverrideTestAccount(platform, accountType string, credentials map[string]any) *Account {
	return &Account{
		Platform:    platform,
		Type:        accountType,
		Credentials: credentials,
	}
}

func TestHeaderOverrideModelScope(t *testing.T) {
	creds := map[string]any{
		credKeyHeaderOverrideEnabled: true,
		credKeyHeaderOverrides: map[string]any{
			"X-Routing-Hint":             "base",
			" X-Routing-Hint : Model-A ": " scoped ",
			"x-routing-hint:model-a":     "lowercase",
			"x-extra:Model-A":            "extra",
		},
	}
	require.NoError(t, NormalizeHeaderOverrideCredentials(creds))
	acc := headerOverrideTestAccount(PlatformOpenAI, AccountTypeOAuth, creds)
	for _, tt := range []struct{ model, want string }{{"Model-A", "scoped"}, {"model-a", "lowercase"}, {"Model-B", "base"}, {"", "base"}} {
		t.Run(tt.model, func(t *testing.T) {
			for i := 0; i < 20; i++ {
				h := http.Header{"X-ROUTING-HINT": {"old"}}
				acc.ApplyHeaderOverrides(context.Background(), h, tt.model)
				require.Equal(t, tt.want, getHeaderRaw(h, "x-routing-hint"))
				value, ok := acc.HeaderOverrideValue("x-routing-hint", tt.model)
				require.True(t, ok)
				require.Equal(t, tt.want, value)
				for name := range h {
					require.NotContains(t, name, ":")
				}
			}
		})
	}
	for _, key := range []string{"x-test:", "x-test:  ", ":Model-A", "Authorization:Model-A", "Cookie:Model-A", "Session_ID:Model-A", "X-Codex-Turn-Metadata:Model-A", "Sec-WebSocket-Key:Model-A"} {
		t.Run(key, func(t *testing.T) {
			invalid := map[string]any{credKeyHeaderOverrides: map[string]any{key: "value"}}
			require.Error(t, NormalizeHeaderOverrideCredentials(invalid))
		})
	}
	dupes := map[string]any{credKeyHeaderOverrides: map[string]any{"X-Test:Model-A": "a", "x-test: Model-A ": "b"}}
	require.Error(t, NormalizeHeaderOverrideCredentials(dupes))
}

func TestHeaderOverrideModelScopeVariables(t *testing.T) {
	for _, tt := range []struct {
		name        string
		accountType string
		withScope   bool
		base        string
		scoped      string
		want        string
		static      bool
		reported    string
	}{
		{
			name: "trusted identity", accountType: AccountTypeAPIKey, withScope: true,
			base: "base", scoped: "{{user_id}}", want: "7", reported: "7",
		},
		{
			name: "missing identity removes client and default values", accountType: AccountTypeAPIKey,
			base: "base", scoped: "{{user_id}}",
		},
		{
			name: "oauth cannot expand identity", accountType: AccountTypeOAuth, withScope: true,
			base: "base", scoped: "{{user_id}}",
		},
		{
			name: "static model override replaces reported default", accountType: AccountTypeAPIKey, withScope: true,
			base: "{{user_id}}", scoped: "static-state", want: "static-state", static: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			if tt.withScope {
				groupID := int64(13)
				ctx = WithHeaderOverrideRequestScope(ctx, 7, 11, &groupID)
			}
			acc := headerOverrideTestAccount(PlatformOpenAI, tt.accountType, map[string]any{
				credKeyHeaderOverrideEnabled: true,
				credKeyHeaderOverrides: map[string]any{
					"x-routing-hint":         tt.base,
					"x-routing-hint:Model-A": tt.scoped,
					"x-extra":                "unaffected",
				},
			})
			acc.ID = 23
			h := http.Header{
				"X-ROUTING-HINT": {"client-state"},
				"x-routing-hint": {"spoofed-state"},
			}
			acc.ApplyHeaderOverrides(ctx, h, "Model-A")
			require.Equal(t, "unaffected", getHeaderRaw(h, "x-extra"))
			if tt.want == "" {
				require.Empty(t, headerValuesFold(h, "x-routing-hint"))
				require.Len(t, h, 1)
			} else {
				require.Equal(t, []string{tt.want}, headerValuesFold(h, "x-routing-hint"))
				require.Len(t, h, 2)
			}
			value, ok := acc.HeaderOverrideValue("x-routing-hint", "Model-A")
			require.Equal(t, tt.static, ok)
			if tt.static {
				require.Equal(t, tt.want, value)
			} else {
				require.Empty(t, value)
			}
			reported := headerOverrideReportedHeaders(ctx, acc.ID)
			if tt.reported == "" {
				require.Empty(t, reported)
			} else {
				require.Equal(t, map[string]string{"x-routing-hint": tt.reported}, reported)
			}
		})
	}
}

func TestHeaderOverrideOutboundModel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	account := headerOverrideTestAccount(PlatformOpenAI, AccountTypeOAuth, map[string]any{
		"chatgpt_account_id":         "account-test",
		credKeyHeaderOverrideEnabled: true,
		credKeyHeaderOverrides: map[string]any{
			"x-routing-hint":              "base",
			"x-routing-hint:Final-A":      "final-state",
			"x-routing-hint:client-alias": "wrong-state",
			"x-custom:Final-A":            "custom-value",
		},
	})
	svc := &OpenAIGatewayService{cfg: &config.Config{}}
	for _, path := range []string{"/v1/responses", "/v1/responses/compact"} {
		for _, passthrough := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/passthrough=%v", path, passthrough), func(t *testing.T) {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"client-alias"}`))
				body := []byte(`{"model":"Final-A","input":[]}`)
				var req *http.Request
				var err error
				if passthrough {
					req, err = svc.buildUpstreamRequestOpenAIPassthrough(context.Background(), c, account, body, "token")
				} else {
					req, err = svc.buildUpstreamRequest(context.Background(), c, account, body, "token", false, "", true)
				}
				require.NoError(t, err)
				require.Equal(t, "final-state", getHeaderRaw(req.Header, "x-routing-hint"))
				require.Equal(t, "custom-value", getHeaderRaw(req.Header, "x-custom"))
			})
		}
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
	headers, _, err := svc.buildOpenAIWSHeaders(context.Background(), c, account, "token", OpenAIWSProtocolDecision{Transport: OpenAIUpstreamTransportResponsesWebsocketV2}, true, "session-state", "", "", "Final-A", "")
	require.NoError(t, err)
	require.Equal(t, "final-state", getHeaderRaw(headers, "x-routing-hint"))

	anthropic := headerOverrideTestAccount(PlatformAnthropic, AccountTypeAPIKey, map[string]any{
		credKeyHeaderOverrideEnabled: true,
		credKeyHeaderOverrides:       map[string]any{"x-custom:Claude-Final": "native-value"},
	})
	req, _, err := svc.buildNativeAnthropicUpstreamRequest(context.Background(), c, anthropic,
		[]byte(`{"model":"Claude-Final","messages":[]}`), "key", "https://example.com/v1/messages")
	require.NoError(t, err)
	require.Equal(t, "native-value", getHeaderRaw(req.Header, "x-custom"))
}

func TestHeaderOverrideBodyModel(t *testing.T) {
	require.Equal(t, "Model-A", headerOverrideBodyModel([]byte(`{"model":"Model-A"}`)))
	require.Empty(t, headerOverrideBodyModel([]byte(`{"model":3}`)))
	require.Empty(t, headerOverrideBodyModel([]byte(`{}`)))
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	require.NoError(t, writer.WriteField("model", "Image-A"))
	require.NoError(t, writer.Close())
	require.Equal(t, "Image-A", headerOverrideBodyModel(body.Bytes(), writer.FormDataContentType()))
}

func TestIsHeaderOverrideEligible(t *testing.T) {
	tests := []struct {
		name     string
		platform string
		accType  string
		want     bool
	}{
		{"anthropic apikey", PlatformAnthropic, AccountTypeAPIKey, true},
		{"openai apikey", PlatformOpenAI, AccountTypeAPIKey, true},
		{"kimi apikey", PlatformKimi, AccountTypeAPIKey, true},
		{"zhipu apikey", PlatformZhipu, AccountTypeAPIKey, true},
		{"deepseek apikey", PlatformDeepseek, AccountTypeAPIKey, true},
		{"opencode go apikey", PlatformOpenCodeGo, AccountTypeAPIKey, true},
		{"anthropic oauth", PlatformAnthropic, AccountTypeOAuth, false},
		{"openai oauth", PlatformOpenAI, AccountTypeOAuth, true},
		{"openai setup token", PlatformOpenAI, AccountTypeSetupToken, false},
		{"openai web", PlatformOpenAI, AccountTypeWeb, false},
		{"kimi oauth", PlatformKimi, AccountTypeOAuth, false},
		{"zhipu oauth", PlatformZhipu, AccountTypeOAuth, false},
		{"deepseek oauth", PlatformDeepseek, AccountTypeOAuth, false},
		{"opencode go oauth", PlatformOpenCodeGo, AccountTypeOAuth, false},
		{"gemini apikey", PlatformGemini, AccountTypeAPIKey, false},
		{"grok apikey", PlatformGrok, AccountTypeAPIKey, true},
		{"grok oauth", PlatformGrok, AccountTypeOAuth, true},
		{"antigravity apikey", PlatformAntigravity, AccountTypeAPIKey, false},
		{"anthropic bedrock", PlatformAnthropic, AccountTypeBedrock, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			acc := headerOverrideTestAccount(tt.platform, tt.accType, nil)
			require.Equal(t, tt.want, acc.IsHeaderOverrideEligible())
		})
	}

	var nilAccount *Account
	require.False(t, nilAccount.IsHeaderOverrideEligible())
	require.False(t, nilAccount.IsHeaderOverrideEnabled())
	require.Nil(t, nilAccount.GetHeaderOverrides())
}

func TestIsHeaderOverrideEnabled(t *testing.T) {
	acc := headerOverrideTestAccount(PlatformAnthropic, AccountTypeAPIKey, map[string]any{
		credKeyHeaderOverrideEnabled: true,
	})
	require.True(t, acc.IsHeaderOverrideEnabled())

	// 未配置 / 非 bool / false 均视为未启用
	require.False(t, headerOverrideTestAccount(PlatformAnthropic, AccountTypeAPIKey, nil).IsHeaderOverrideEnabled())
	require.False(t, headerOverrideTestAccount(PlatformAnthropic, AccountTypeAPIKey, map[string]any{
		credKeyHeaderOverrideEnabled: "true",
	}).IsHeaderOverrideEnabled())
	require.False(t, headerOverrideTestAccount(PlatformAnthropic, AccountTypeAPIKey, map[string]any{
		credKeyHeaderOverrideEnabled: false,
	}).IsHeaderOverrideEnabled())

	// 不符合平台/类型条件时即使配置了 true 也不启用
	require.False(t, headerOverrideTestAccount(PlatformAnthropic, AccountTypeOAuth, map[string]any{
		credKeyHeaderOverrideEnabled: true,
	}).IsHeaderOverrideEnabled())
	require.False(t, headerOverrideTestAccount(PlatformGemini, AccountTypeAPIKey, map[string]any{
		credKeyHeaderOverrideEnabled: true,
	}).IsHeaderOverrideEnabled())
}

func TestGetHeaderOverrides(t *testing.T) {
	acc := headerOverrideTestAccount(PlatformOpenAI, AccountTypeAPIKey, map[string]any{
		credKeyHeaderOverrideEnabled: true,
		credKeyHeaderOverrides: map[string]any{
			"User-Agent":    "my-agent/1.0",  // 大写 key 归一化为小写
			" X-App ":       "cli",           // 名称去空白
			"x-empty":       "",              // 空 value（模板占位）跳过
			"authorization": "Bearer leaked", // 禁止覆写的头跳过
			"bad name":      "value",         // 非法 header 名跳过
			"x-padded":      "  padded  ",    // value 去空白
		},
	})
	overrides := acc.GetHeaderOverrides()
	require.Equal(t, map[string]string{
		"user-agent": "my-agent/1.0",
		"x-app":      "cli",
		"x-padded":   "padded",
	}, overrides)

	// 未启用时返回 nil
	disabled := headerOverrideTestAccount(PlatformOpenAI, AccountTypeAPIKey, map[string]any{
		credKeyHeaderOverrides: map[string]any{"user-agent": "x"},
	})
	require.Nil(t, disabled.GetHeaderOverrides())

	// 启用但全部为空 value 时返回 nil
	empty := headerOverrideTestAccount(PlatformOpenAI, AccountTypeAPIKey, map[string]any{
		credKeyHeaderOverrideEnabled: true,
		credKeyHeaderOverrides:       map[string]any{"user-agent": ""},
	})
	require.Nil(t, empty.GetHeaderOverrides())

	// 未经 Normalize 落库的超长数据 / WebSocket 握手头在应用时被防御性跳过
	oversizedValue := strings.Repeat("a", maxHeaderOverrideValueLength+1)
	defensive := headerOverrideTestAccount(PlatformOpenAI, AccountTypeAPIKey, map[string]any{
		credKeyHeaderOverrideEnabled: true,
		credKeyHeaderOverrides: map[string]any{
			"x-big":                    oversizedValue,
			"sec-websocket-key":        "forged",
			"content-type":             "application/json", // 名单扩充前落库的数据也要被拦截
			"x-claude-code-session-id": "pinned-session",
			"x-ok":                     "ok",
		},
	})
	require.Equal(t, map[string]string{"x-ok": "ok"}, defensive.GetHeaderOverrides())
}

func TestApplyHeaderOverrides(t *testing.T) {
	acc := headerOverrideTestAccount(PlatformAnthropic, AccountTypeAPIKey, map[string]any{
		credKeyHeaderOverrideEnabled: true,
		credKeyHeaderOverrides: map[string]any{
			"user-agent":     "override-agent/2.0",
			"anthropic-beta": "custom-beta-1",
			"x-custom":       "custom-value",
		},
	})

	h := http.Header{}
	// 模拟转发链路：canonical key 与 wire casing 原样 key 混合存在
	h.Set("User-Agent", "claude-cli/2.1.161 (external, cli)")
	h["anthropic-beta"] = []string{"claude-code-20250219,oauth-2025-04-20"} // 非 canonical 原样 key
	h.Set("Content-Type", "application/json")

	acc.ApplyHeaderOverrides(context.Background(), h)

	// user-agent 覆盖且只有一个值（已知头恢复 wire casing）
	require.Equal(t, []string{"override-agent/2.0"}, h["User-Agent"])
	// anthropic-beta：非 canonical 旧值被清除，写入 wire casing（小写）
	require.Equal(t, []string{"custom-beta-1"}, h["anthropic-beta"])
	require.Empty(t, h["Anthropic-Beta"])
	// 新增头（未知头以小写原样键写入，与转发链路 wire casing 约定一致）
	require.Equal(t, []string{"custom-value"}, h["x-custom"])
	require.Equal(t, "custom-value", getHeaderRaw(h, "x-custom"))
	// 未覆写的头不受影响
	require.Equal(t, "application/json", h.Get("Content-Type"))

	// 覆盖后不存在任何大小写重复
	count := 0
	for k := range h {
		if k == "anthropic-beta" || k == "Anthropic-Beta" {
			count++
		}
	}
	require.Equal(t, 1, count)
}

func TestApplyHeaderOverridesNoOpPaths(t *testing.T) {
	baseline := func() http.Header {
		h := http.Header{}
		h.Set("User-Agent", "orig")
		return h
	}

	// OAuth 账号：即使配置了覆写也不生效
	oauth := headerOverrideTestAccount(PlatformAnthropic, AccountTypeOAuth, map[string]any{
		credKeyHeaderOverrideEnabled: true,
		credKeyHeaderOverrides:       map[string]any{"user-agent": "hacked"},
	})
	h := baseline()
	oauth.ApplyHeaderOverrides(context.Background(), h)
	require.Equal(t, "orig", h.Get("User-Agent"))

	// 未启用开关
	off := headerOverrideTestAccount(PlatformAnthropic, AccountTypeAPIKey, map[string]any{
		credKeyHeaderOverrides: map[string]any{"user-agent": "hacked"},
	})
	h = baseline()
	off.ApplyHeaderOverrides(context.Background(), h)
	require.Equal(t, "orig", h.Get("User-Agent"))

	// 禁止覆写的头（authorization / x-api-key / host 等）不会被应用
	blocked := headerOverrideTestAccount(PlatformOpenAI, AccountTypeAPIKey, map[string]any{
		credKeyHeaderOverrideEnabled: true,
		credKeyHeaderOverrides: map[string]any{
			"Authorization":  "Bearer evil",
			"X-Api-Key":      "evil",
			"Host":           "evil.example.com",
			"Content-Length": "0",
		},
	})
	h = http.Header{}
	h.Set("Authorization", "Bearer real-key")
	blocked.ApplyHeaderOverrides(context.Background(), h)
	require.Equal(t, "Bearer real-key", h.Get("Authorization"))
	require.Empty(t, h.Get("X-Api-Key"))
	require.Empty(t, h.Get("Host"))

	// nil header 不 panic
	blocked.ApplyHeaderOverrides(context.Background(), nil)
}

func TestNormalizeHeaderOverrideCredentials(t *testing.T) {
	t.Run("nil credentials no-op", func(t *testing.T) {
		require.NoError(t, NormalizeHeaderOverrideCredentials(nil))
	})

	t.Run("missing keys no-op", func(t *testing.T) {
		creds := map[string]any{"api_key": "sk-xxx"}
		require.NoError(t, NormalizeHeaderOverrideCredentials(creds))
		_, exists := creds[credKeyHeaderOverrides]
		require.False(t, exists)
	})

	t.Run("normalizes names and values", func(t *testing.T) {
		creds := map[string]any{
			credKeyHeaderOverrideEnabled: true,
			credKeyHeaderOverrides: map[string]any{
				" User-Agent ": " my-agent ",
				"X-App":        "",
				"":             "", // 完全空行被丢弃
			},
		}
		require.NoError(t, NormalizeHeaderOverrideCredentials(creds))
		require.Equal(t, map[string]any{
			"user-agent": "my-agent",
			"x-app":      "",
		}, creds[credKeyHeaderOverrides])
	})

	t.Run("accepts map[string]string input", func(t *testing.T) {
		creds := map[string]any{
			credKeyHeaderOverrides: map[string]string{"X-App": "cli"},
		}
		require.NoError(t, NormalizeHeaderOverrideCredentials(creds))
		require.Equal(t, map[string]any{"x-app": "cli"}, creds[credKeyHeaderOverrides])
	})

	t.Run("rejects non-bool enabled", func(t *testing.T) {
		err := NormalizeHeaderOverrideCredentials(map[string]any{
			credKeyHeaderOverrideEnabled: "yes",
		})
		require.Error(t, err)
	})

	t.Run("rejects non-object overrides", func(t *testing.T) {
		err := NormalizeHeaderOverrideCredentials(map[string]any{
			credKeyHeaderOverrides: []any{"user-agent"},
		})
		require.Error(t, err)
	})

	t.Run("rejects non-string value", func(t *testing.T) {
		err := NormalizeHeaderOverrideCredentials(map[string]any{
			credKeyHeaderOverrides: map[string]any{"x-app": 123},
		})
		require.Error(t, err)
	})

	t.Run("rejects invalid header name", func(t *testing.T) {
		for _, name := range []string{"bad name", "bad:", "bad\nname", "值"} {
			err := NormalizeHeaderOverrideCredentials(map[string]any{
				credKeyHeaderOverrides: map[string]any{name: "v"},
			})
			require.Error(t, err, "name %q should be rejected", name)
		}
	})

	t.Run("rejects empty name with value", func(t *testing.T) {
		err := NormalizeHeaderOverrideCredentials(map[string]any{
			credKeyHeaderOverrides: map[string]any{"  ": "v"},
		})
		require.Error(t, err)
	})

	t.Run("rejects blocked headers", func(t *testing.T) {
		for _, name := range []string{
			"Authorization", "x-api-key", "Host", "content-length", "Transfer-Encoding",
			"connection", "accept-encoding", "Sec-WebSocket-Key", "session_id",
			"conversation_id", "chatgpt-account-id",
			"Content-Type", "Cookie", "x-goog-api-key",
			"X-Claude-Code-Session-Id", "x-client-request-id",
		} {
			err := NormalizeHeaderOverrideCredentials(map[string]any{
				credKeyHeaderOverrides: map[string]any{name: "v"},
			})
			require.Error(t, err, "blocked header %q should be rejected", name)
		}
	})

	t.Run("allows tab inside value", func(t *testing.T) {
		creds := map[string]any{
			credKeyHeaderOverrides: map[string]any{"x-app": "a\tb"},
		}
		require.NoError(t, NormalizeHeaderOverrideCredentials(creds))
		require.Equal(t, map[string]any{"x-app": "a\tb"}, creds[credKeyHeaderOverrides])
	})

	t.Run("rejects invalid value", func(t *testing.T) {
		err := NormalizeHeaderOverrideCredentials(map[string]any{
			credKeyHeaderOverrides: map[string]any{"x-app": "bad\nvalue"},
		})
		require.Error(t, err)
	})

	t.Run("rejects duplicate names case-insensitively", func(t *testing.T) {
		err := NormalizeHeaderOverrideCredentials(map[string]any{
			credKeyHeaderOverrides: map[string]any{
				"User-Agent": "a",
				"user-agent": "b",
			},
		})
		require.Error(t, err)
	})

	t.Run("rejects too many entries", func(t *testing.T) {
		entries := make(map[string]any, maxHeaderOverrideEntries+1)
		for i := 0; i <= maxHeaderOverrideEntries; i++ {
			entries["x-h-"+string(rune('a'+i%26))+string(rune('a'+(i/26)%26))+string(rune('a'+(i/676)%26))] = "v"
		}
		err := NormalizeHeaderOverrideCredentials(map[string]any{
			credKeyHeaderOverrides: entries,
		})
		require.Error(t, err)
	})

	t.Run("rejects oversized value", func(t *testing.T) {
		big := make([]byte, maxHeaderOverrideValueLength+1)
		for i := range big {
			big[i] = 'a'
		}
		err := NormalizeHeaderOverrideCredentials(map[string]any{
			credKeyHeaderOverrides: map[string]any{"x-app": string(big)},
		})
		require.Error(t, err)
	})
}
