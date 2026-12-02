//go:build unit

package service

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAntigravityAPIKeyTest_UsesWildcardMappingOnce(t *testing.T) {
	for _, tc := range []struct {
		name, pattern, requested, target string
		response                         *http.Response
	}{
		{"Gemini", "gemini-*", "gemini-4-hydrogen-low", "gemini-3-flash", newJSONResponse(http.StatusOK, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"ok\"}]}}]}\n\ndata: [DONE]\n\n")},
		{"Claude", "hydrogen-*", "hydrogen-override", "claude-sonnet-4-6", adaptiveCNAnthropicTestResponse()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := &Account{ID: 718, Platform: PlatformAntigravity, Type: AccountTypeAPIKey, Credentials: map[string]any{
				"api_key": "test-key", "base_url": "https://provider.example",
				"model_mapping": map[string]any{tc.pattern: tc.target, tc.target: "different-target"},
			}}
			svc, upstream := adaptiveCNAccountTestService(account, tc.response)
			c, _ := newTestContext()
			require.NoError(t, svc.TestAccountConnection(c, account.ID, tc.requested, "hi", ""))
			require.Len(t, upstream.bodies, 1)
			if tc.name == "Gemini" {
				require.Contains(t, upstream.lastReq.URL.Path, "/models/"+tc.target+":")
			} else {
				var body map[string]any
				require.NoError(t, json.Unmarshal(upstream.lastBody, &body))
				require.Equal(t, tc.target, body["model"])
			}
		})
	}
}

func TestAntigravityConnectionTestModel(t *testing.T) {
	t.Parallel()

	require.Equal(t, "claude-sonnet-4-6", antigravityConnectionTestModel(""))
	require.Equal(t, "gemini-3.1-pro-preview", antigravityConnectionTestModel("gemini-3.1-pro-preview"))
}

func TestAntigravityBuildGeminiTestRequest_IncludesValidatedToolConfig(t *testing.T) {
	t.Parallel()

	svc := &AntigravityGatewayService{}
	raw, err := svc.buildGeminiTestRequestWithPrompt("proj-123", "gemini-3.8-flash-high", "")
	require.NoError(t, err)

	var v1Req map[string]any
	require.NoError(t, json.Unmarshal(raw, &v1Req))
	require.Equal(t, "proj-123", v1Req["project"])
	require.Equal(t, "gemini-3.8-flash-high", v1Req["model"])

	inner, ok := v1Req["request"].(map[string]any)
	require.True(t, ok)
	toolCfg, ok := inner["toolConfig"].(map[string]any)
	require.True(t, ok, "expected toolConfig to be present in Gemini test request")
	fcCfg, ok := toolCfg["functionCallingConfig"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "VALIDATED", fcCfg["mode"])
}

func TestAntigravityBuildGeminiTestRequestWithPrompt_ImageModel(t *testing.T) {
	t.Parallel()

	svc := &AntigravityGatewayService{}
	raw, err := svc.buildGeminiTestRequestWithPrompt("proj-123", "gemini-3.1-flash-image", "a cute cat")
	require.NoError(t, err)

	var v1Req map[string]any
	require.NoError(t, json.Unmarshal(raw, &v1Req))
	inner, ok := v1Req["request"].(map[string]any)
	require.True(t, ok)

	genCfg, ok := inner["generationConfig"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, []any{"TEXT", "IMAGE"}, genCfg["responseModalities"])

	contents, ok := inner["contents"].([]any)
	require.True(t, ok)
	require.Len(t, contents, 1)
	firstContent := contents[0].(map[string]any)
	parts := firstContent["parts"].([]any)
	require.Equal(t, "a cute cat", parts[0].(map[string]any)["text"])
}

func TestExtractContentFromSSEResponse_ExtractsTextAndInlineImages(t *testing.T) {
	t.Parallel()

	for _, sse := range []string{
		`data: {"response":{"candidates":[{"content":{"parts":[{"thought":true,"text":"private thought"},{"text":"Here is your image"},{"inlineData":{"mimeType":"image/png","data":"iVBORw0KGgo="}}]}}]}}` + "\n\n",
		// Existing streams may end at EOF without blank event separators.
		": keepalive\nevent: message\n" + `data: {"candidates":[{"content":{"parts":[{"text":"Here is your image"},{"inlineData":{"mimeType":"image/png","data":"iVBORw0KGgo="}}]}}]}` + "\ndata: [DONE]\n",
	} {
		text, images, err := extractContentFromSSEResponse([]byte(sse))
		require.NoError(t, err)
		require.Equal(t, "Here is your image", text)
		require.Len(t, images, 1)
		require.Equal(t, "image/png", images[0].MimeType)
		require.Equal(t, "data:image/png;base64,iVBORw0KGgo=", images[0].ImageURL)
	}
}

func TestExtractContentFromSSEResponse_RejectsInvalidOutput(t *testing.T) {
	t.Parallel()

	const visibleFrame = `data: {"response":{"candidates":[{"content":{"parts":[{"text":"private generated output"}]}}]}}` + "\n"
	for _, tc := range []struct {
		name string
		sse  string
		want string
	}{
		{name: "EmptyBody", want: "上游返回空响应"},
		{name: "ThoughtOnly", sse: `data: {"response":{"candidates":[{"content":{"parts":[{"thought":true,"text":"private thought"}]}}]}}`, want: "未返回可见文本或图片"},
		{name: "MaxTokens", sse: `data: {"response":{"candidates":[{"content":{"parts":[{"thought":true,"text":"private thought"}]},"finishReason":"MAX_TOKENS"}]}}`, want: "finishReason: MAX_TOKENS"},
		{name: "WhitespaceOnly", sse: `data: {"candidates":[{"content":{"parts":[{"text":" \t\n"}]},"finishReason":"STOP"}]}`, want: "finishReason: STOP"},
		{name: "PromptBlocked", sse: `data: {"response":{"promptFeedback":{"blockReason":"SAFETY","blockReasonMessage":"private block message"}}}`, want: "promptFeedback.blockReason: SAFETY"},
		{name: "UnknownReason", sse: `data: {"promptFeedback":{"blockReason":"private block reason"}}`, want: "请求被拦截"},
		{name: "RootErrorAfterText", sse: visibleFrame + `data: {"error":{"message":"private upstream error"}}`, want: "上游响应包含错误事件"},
		{name: "WrappedError", sse: `data: {"response":{"error":{"message":"private upstream error"}}}`, want: "上游响应包含错误事件"},
		{name: "SSEErrorAfterText", sse: visibleFrame + "event: error\ndata: {\"message\":\"private upstream error\"}\n", want: "上游响应包含错误事件"},
		{name: "InvalidJSON", sse: "data: private invalid JSON", want: "无效或截断的 JSON"},
		{name: "NullJSONAfterText", sse: visibleFrame + "data: null\n", want: "无效或截断的 JSON"},
		{name: "TruncatedJSONAfterText", sse: visibleFrame + `data: {"response":{"candidates":[{"content":{"parts":[{"text":"private truncated output`, want: "无效或截断的 JSON"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text, images, err := extractContentFromSSEResponse([]byte(tc.sse))
			require.ErrorContains(t, err, tc.want)
			require.Empty(t, text)
			require.Empty(t, images)
			require.NotContains(t, err.Error(), "private")
		})
	}
}

func TestAntigravityShouldUseGeminiTestBuilder_UsesMappedModel(t *testing.T) {
	t.Parallel()

	require.True(t, shouldUseAntigravityGeminiTestRequest("custom-alias", "gemini-2.5-flash"))
	require.True(t, shouldUseAntigravityGeminiTestRequest("gemini-3.1-pro", "gemini-pro-agent"))
	require.False(t, shouldUseAntigravityGeminiTestRequest("gemini-alias", "claude-sonnet-4-6"))
	require.False(t, shouldUseAntigravityGeminiTestRequest("claude-sonnet-4-6", "claude-sonnet-4-6"))
}

// Every other platform's connection test sends the admin's prompt (default "hi") and lets the
// model answer. The Antigravity text test sent "." with maxOutputTokens 1, ignoring the prompt,
// so thinking models (gemini-4-argon, gemini-3.8-flash) spent that token thinking and the test
// showed "sent: hi" with an empty response.
func TestAntigravityBuildGeminiTestRequest_UsesPromptAndRoomToAnswer(t *testing.T) {
	t.Parallel()

	svc := &AntigravityGatewayService{}
	for _, tc := range []struct{ prompt, want string }{{"hello there", "hello there"}, {"", "hi"}, {"   ", "hi"}} {
		raw, err := svc.buildGeminiTestRequestWithPrompt("proj-123", "gemini-4-argon-high", tc.prompt)
		require.NoError(t, err)
		var v1Req map[string]any
		require.NoError(t, json.Unmarshal(raw, &v1Req))
		inner := v1Req["request"].(map[string]any)
		parts := inner["contents"].([]any)[0].(map[string]any)["parts"].([]any)
		require.Equal(t, tc.want, parts[0].(map[string]any)["text"], "prompt %q", tc.prompt)
		genCfg := inner["generationConfig"].(map[string]any)
		require.EqualValues(t, antigravityTestMaxOutputTokens, genCfg["maxOutputTokens"])
		require.GreaterOrEqual(t, antigravityTestMaxOutputTokens, 128, "a thinking model needs room to answer")
	}
}

func TestAntigravityBuildClaudeTestRequest_UsesPromptAndRoomToAnswer(t *testing.T) {
	t.Parallel()

	svc := &AntigravityGatewayService{}
	raw, err := svc.buildClaudeTestRequest("proj-123", "claude-sonnet-4-6", "hello there")
	require.NoError(t, err)
	require.Contains(t, string(raw), "hello there")
	require.NotContains(t, string(raw), `"text":"."`)

	raw, err = svc.buildClaudeTestRequest("proj-123", "claude-sonnet-4-6", "")
	require.NoError(t, err)
	require.Contains(t, string(raw), `"hi"`)
}
