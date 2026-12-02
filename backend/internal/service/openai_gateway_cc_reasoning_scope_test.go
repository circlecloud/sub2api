package service

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestSendCCUpstreamRequest_DeepSeekHistoryUnchanged(t *testing.T) {
	gin.SetMode(gin.TestMode)
	accounts := []struct {
		name    string
		account *Account
	}{
		{name: "openai_deepseek", account: openaiPlatformDeepSeekAccount()},
		{name: "native_deepseek", account: &Account{
			ID: 19, Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
			Credentials: map[string]any{"base_url": DefaultDeepseekBaseURL},
		}},
		{name: "opencode_go", account: &Account{
			ID: 24, Platform: PlatformOpenCodeGo, Type: AccountTypeAPIKey,
			Credentials: map[string]any{"base_url": DefaultOpenCodeGoBaseURL},
		}},
	}
	histories := []struct {
		name string
		body string
	}{
		{name: "missing_reasoning", body: `{"model":"deepseek-chat","messages":[{"role":"assistant","content":"answer"}]}`},
		{name: "null_reasoning", body: `{"model":"deepseek-chat","messages":[{"role":"assistant","reasoning_content":null,"content":"answer"}]}`},
		{name: "empty_reasoning", body: `{"model":"deepseek-chat","messages":[{"role":"assistant","reasoning_content":"","content":"answer"}]}`},
		{name: "plaintext_reasoning", body: `{"model":"deepseek-chat","messages":[{"role":"assistant","reasoning_content":"original thinking","content":"answer"}]}`},
	}
	for _, account := range accounts {
		for _, history := range histories {
			t.Run(account.name+"/"+history.name, func(t *testing.T) {
				body := []byte(history.body)
				upstream := newOKChatCompletionsUpstream("reasoning-scope", deepSeekChatFallbackOKBody)
				svc := &OpenAIGatewayService{cfg: deepSeekChatFallbackTestConfig(), httpUpstream: upstream}
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))

				resp, _, err := svc.sendCCUpstreamRequest(
					context.Background(), c, account.account,
					account.account.GetBaseURL()+"/chat/completions", body, false, "token", "", "",
				)
				require.NoError(t, err)
				require.NoError(t, resp.Body.Close())
				require.Len(t, upstream.requests, 1)
				require.Equal(t, history.body, string(upstream.lastBody))
			})
		}
	}
}

func TestSendCCUpstreamRequest_GeminiThoughtSignature(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"model":"gemini-4-neon","messages":[{"role":"assistant","tool_calls":[{"id":"call_a","type":"function","function":{"name":"exec","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_a","content":"ok"}]}`)
	upstream := newOKChatCompletionsUpstream("gemini-signature-scope", deepSeekChatFallbackOKBody)
	svc := &OpenAIGatewayService{cfg: deepSeekChatFallbackTestConfig(), httpUpstream: upstream}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))

	resp, _, err := svc.sendCCUpstreamRequest(
		context.Background(), c, aiStudioOpenAIAccount(),
		"https://generativelanguage.googleapis.com/v1beta/openai/chat/completions", body, false, "token", "", "",
	)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, geminiDummyThoughtSignature, gjson.GetBytes(upstream.lastBody, "messages.0.tool_calls.0.extra_content.google.thought_signature").String())
	require.Equal(t, "call_a", gjson.GetBytes(upstream.lastBody, "messages.0.tool_calls.0.id").String())
	require.Equal(t, "call_a", gjson.GetBytes(upstream.lastBody, "messages.1.tool_call_id").String())
}
