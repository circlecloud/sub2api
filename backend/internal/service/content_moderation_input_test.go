package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// 当末尾有效消息不是用户消息时（典型场景：Agent 工具循环结束于 tool/assistant），
// 应直接跳过审计——不再回溯查找历史中的某条用户消息。Anthropic 会先跳过末尾 system。

func TestExtractContentModerationInput_AnthropicAgentToolLoopSkipsAudit(t *testing.T) {
	body := []byte(`{
		"messages": [
			{"role":"user","content":"调用一下天气工具"},
			{"role":"assistant","content":[{"type":"tool_use","id":"tool_1","name":"weather","input":{}}]},
			{"role":"user","content":[{"type":"tool_result","tool_use_id":"tool_1","content":"晴 25 度"}]}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolAnthropicMessages, body)

	require.Empty(t, input.Text)
	require.Empty(t, input.Images)
}

func TestExtractContentModerationInput_AnthropicFirstTurnExtractsUser(t *testing.T) {
	body := []byte(`{
		"messages": [
			{"role":"user","content":"Q1"}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolAnthropicMessages, body)

	require.Equal(t, "Q1", input.Text)
}

func TestExtractContentModerationInput_AnthropicMultiTurnExtractsLatestUser(t *testing.T) {
	body := []byte(`{
		"messages": [
			{"role":"user","content":"Q1"},
			{"role":"assistant","content":"A1"},
			{"role":"user","content":"Q2"}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolAnthropicMessages, body)

	require.Equal(t, "Q2", input.Text)
}

func TestExtractContentModerationInput_AnthropicLastNonSystemRoleBoundary(t *testing.T) {
	for _, role := range []string{"user", "system", "assistant", "tool"} {
		t.Run(role, func(t *testing.T) {
			body := []byte(`{"messages":[
				{"role":"user","content":"historical-keyword"},
				{"role":"assistant","content":"A1"},
				{"role":"user","content":"Q2"},
				{"role":"` + role + `","content":[
					{"type":"text","text":"latest-keyword"},
					{"type":"image","source":{"type":"base64","media_type":"image/png","data":"aW1n"}}
				]}
			]}`)
			input := ExtractContentModerationInput(ContentModerationProtocolAnthropicMessages, body)
			keywordText := extractContentModerationKeywordText(ContentModerationProtocolAnthropicMessages, body)
			if role == "user" {
				require.Equal(t, "latest-keyword", input.Text)
				require.Equal(t, []string{"data:image/png;base64,aW1n"}, input.Images)
				require.Equal(t, "latest-keyword", keywordText)
			} else if role == "system" {
				require.Equal(t, "Q2", input.Text)
				require.Empty(t, input.Images)
				require.Equal(t, "Q2", keywordText)
			} else {
				require.Empty(t, input.Text)
				require.Empty(t, input.Images)
				require.Empty(t, keywordText)
			}
			_, historicalHit := matchBlockedKeyword(keywordText, []string{"historical-keyword"})
			require.False(t, historicalHit)
			_, latestHit := matchBlockedKeyword(keywordText, []string{"latest-keyword"})
			require.Equal(t, role == "user", latestHit)
		})
	}
}

func TestExtractContentModerationInput_AnthropicStreamResendExtractsResend(t *testing.T) {
	body := []byte(`{
		"messages": [
			{"role":"user","content":"原问题"},
			{"role":"assistant","content":"部分回答……"},
			{"role":"user","content":"重发"}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolAnthropicMessages, body)

	require.Equal(t, "重发", input.Text)
}

func TestExtractContentModerationInput_OpenAIChatAgentToolLoopSkipsAudit(t *testing.T) {
	body := []byte(`{
		"messages": [
			{"role":"system","content":"sys"},
			{"role":"user","content":"列出我的订单"},
			{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"orders","arguments":"{}"}}]},
			{"role":"tool","tool_call_id":"call_1","content":"[]"}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolOpenAIChat, body)

	require.Empty(t, input.Text)
	require.Empty(t, input.Images)
}

func TestExtractContentModerationInput_OpenAIChatMultiTurnExtractsLatestUser(t *testing.T) {
	body := []byte(`{
		"messages": [
			{"role":"user","content":"Q1"},
			{"role":"assistant","content":"A1"},
			{"role":"user","content":"Q2"}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolOpenAIChat, body)

	require.Equal(t, "Q2", input.Text)
}

func TestExtractContentModerationInput_GeminiAgentToolLoopSkipsAudit(t *testing.T) {
	body := []byte(`{
		"contents": [
			{"role":"user","parts":[{"text":"查询天气"}]},
			{"role":"model","parts":[{"functionCall":{"name":"weather","args":{}}}]},
			{"role":"user","parts":[{"functionResponse":{"name":"weather","response":{"temp":25}}}]}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolGemini, body)

	require.Empty(t, input.Text)
	require.Empty(t, input.Images)
}

func TestExtractContentModerationInput_GeminiFirstTurnExtractsUser(t *testing.T) {
	body := []byte(`{
		"contents": [
			{"role":"user","parts":[{"text":"你好"}]}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolGemini, body)

	require.Equal(t, "你好", input.Text)
}

func TestExtractContentModerationInput_GeminiMultiTurnExtractsLatestUser(t *testing.T) {
	body := []byte(`{
		"contents": [
			{"role":"user","parts":[{"text":"Q1"}]},
			{"role":"model","parts":[{"text":"A1"}]},
			{"role":"user","parts":[{"text":"Q2"}]}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolGemini, body)

	require.Equal(t, "Q2", input.Text)
}

func TestExtractContentModerationInput_ResponsesAgentToolLoopSkipsAudit(t *testing.T) {
	body := []byte(`{
		"input":[
			{"type":"message","role":"user","content":[{"type":"input_text","text":"运行测试"}]},
			{"type":"function_call","call_id":"call_1","name":"run_tests","arguments":"{}"},
			{"type":"function_call_output","call_id":"call_1","output":"all passed"}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolOpenAIResponses, body)

	require.Empty(t, input.Text)
	require.Empty(t, input.Images)
}

func TestExtractContentModerationInput_ResponsesLastUserMessageExtracted(t *testing.T) {
	body := []byte(`{
		"input":[
			{"type":"message","role":"user","content":[{"type":"input_text","text":"first"}]},
			{"type":"message","role":"assistant","content":[{"type":"output_text","text":"answer"}]},
			{"type":"message","role":"user","content":[{"type":"input_text","text":"latest"}]}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolOpenAIResponses, body)

	require.Equal(t, "latest", input.Text)
}

func TestExtractContentModerationInput_ResponsesLastIsAssistantSkipped(t *testing.T) {
	body := []byte(`{
		"input":[
			{"type":"message","role":"user","content":[{"type":"input_text","text":"q1"}]},
			{"type":"message","role":"assistant","content":[{"type":"output_text","text":"a1"}]}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolOpenAIResponses, body)

	require.Empty(t, input.Text)
	require.Empty(t, input.Images)
}

// Anthropic URL image sources are forwarded upstream unchanged (including to the
// OpenAI Responses bridge), so moderation must collect them like base64 images.
func TestExtractContentModerationInput_AnthropicURLImageSources(t *testing.T) {
	for _, tc := range []struct {
		name  string
		url   string
		image string
	}{
		{name: "https", url: "https://example.com/a.png", image: "https://example.com/a.png"},
		{name: "data_uri", url: "data:image/png;base64,QUJDRA==", image: "data:image/png;base64,QUJDRA=="},
		{name: "unsupported_scheme", url: "file:///etc/passwd"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{"messages":[{"role":"user","content":[{"type":"text","text":"describe"},{"type":"image","source":{"type":"url","url":"` + tc.url + `"}}]}]}`)
			input := ExtractContentModerationInput(ContentModerationProtocolAnthropicMessages, body)
			require.Equal(t, "describe", input.Text)
			if tc.image == "" {
				require.Empty(t, input.Images)
				return
			}
			require.Equal(t, []string{tc.image}, input.Images)
		})
	}
}

func TestExtractContentModerationInput_OpenAIWebTaskExtractsCanonicalPrompt(t *testing.T) {
	input := ExtractContentModerationInput(ContentModerationProtocolOpenAIWebTask, []byte(`{"prompt":"build a quarterly deck"}`))

	require.Equal(t, "build a quarterly deck", input.Text)
	require.Empty(t, input.Images)
}

func TestExtractContentModerationInput_OpenAIWebTaskExtractsPromptAndImages(t *testing.T) {
	const imageURL = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAAB"
	input := ExtractContentModerationInput(ContentModerationProtocolOpenAIWebTask, []byte(`{"prompt":"review deck","images":[{"image_url":"`+imageURL+`"}]}`))

	require.Equal(t, "review deck", input.Text)
	require.Equal(t, []string{imageURL}, input.Images)
}

func TestBuildOpenAIWebTaskModerationBodyCanonicalizesBareAndDataURLImages(t *testing.T) {
	const imageBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="
	for _, image := range []string{imageBase64, "data:image/png;base64," + imageBase64, "data:image/jpeg;base64," + imageBase64} {
		body, err := BuildOpenAIWebTaskModerationBody("review deck", []string{image})
		require.NoError(t, err)
		input := ExtractContentModerationInput(ContentModerationProtocolOpenAIWebTask, body)
		require.Equal(t, "review deck", input.Text)
		require.Equal(t, []string{"data:image/png;base64," + imageBase64}, input.Images)
	}

	_, err := BuildOpenAIWebTaskModerationBody("review deck", []string{"aW1n"})
	require.ErrorContains(t, err, "not an image")
}
