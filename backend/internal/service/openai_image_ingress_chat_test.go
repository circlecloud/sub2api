package service

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseOpenAIChatCompletionsWebFormats(t *testing.T) {
	gifTask, err := ParseOpenAIChatCompletionsImageTask([]byte(`{"model":"gpt-image-2","messages":[{"role":"user","content":"animate"}],"output_format":"gif","frame_count":120,"frame_duration_ms":10000,"stream":true}`))
	require.NoError(t, err)
	require.Equal(t, new(120), gifTask.FrameCount)
	require.Equal(t, new(10000), gifTask.FrameDurationMS)
	require.True(t, gifTask.Stream)
	for _, model := range []string{"auto", "gpt-5"} {
		body := []byte(`{"model":"` + model + `","messages":[{"role":"user","content":[{"type":"text","text":"draw a vector icon"},{"type":"image_url","image_url":"data:image/png;base64,` + openAIImagesTestPNGBase64 + `"}]}],"output_format":"svg"}`)
		require.True(t, IsOpenAIWebBackendSVGRequest(body))
		task, err := ParseOpenAIChatCompletionsImageTask(body)
		require.NoError(t, err)
		require.True(t, IsOpenAIWebBackendSVGTask(task))
		require.Equal(t, model, task.Model)
		require.Equal(t, openAIImagesEditsEndpoint, task.Endpoint)
		require.Len(t, task.InputImageURLs, 1)
		plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: testAccountImageModeOAuth("free")})
		require.NoError(t, err)
		require.Equal(t, OpenAIImageProtocolBackend, plan.Upstream)
	}
	body := []byte(`{"model":"gpt-5","messages":[{"role":"user","content":"draw"}],"output_format":"svg","svg":{"model":"author"}}`)
	require.True(t, IsOpenAIWebBackendSVGRequest(body))
	task, err := ParseOpenAIChatCompletionsImageTask(body)
	require.NoError(t, err)
	require.True(t, IsOpenAIWebBackendSVGTask(task))
	require.Equal(t, &OpenAIImagesSVGOptions{Model: "author"}, task.SVG)
	prepared, err := PrepareOpenAIImageBackendRouteTask(task)
	require.ErrorContains(t, err, "native Images")
	require.Nil(t, prepared)
	require.Equal(t, &OpenAIImagesSVGOptions{Model: "author"}, task.SVG)

	for _, extension := range []string{"", `,"output_format":"png"`, `,"output_format":"gif"`} {
		body := []byte(`{"model":"gpt-5","messages":[{"role":"user","content":"draw"}]` + extension + `}`)
		require.False(t, IsOpenAIWebBackendSVGRequest(body))
		_, err := ParseOpenAIChatCompletionsImageTask(body)
		require.Error(t, err)
	}
	for _, field := range []string{`"frame_count":true`, `"frame_count":2.5`, `"frame_duration_ms":"200"`} {
		_, err := ParseOpenAIChatCompletionsImageTask([]byte(`{"model":"gpt-image-2","messages":[{"role":"user","content":"animate"}],"output_format":"gif",` + field + `}`))
		require.Error(t, err)
	}
}

func TestParseOpenAIChatCompletionsImageTask(t *testing.T) {
	t.Run("parses API易 text prompt", func(t *testing.T) {
		body := []byte(`{"model":"gpt-image-2-all","messages":[{"role":"user","content":"画一只橘猫"}],"stream":false,"n":2,"size":"1024x1024","response_format":"url"}`)

		task, err := ParseOpenAIChatCompletionsImageTask(body)
		require.NoError(t, err)
		require.Equal(t, OpenAIImageProtocolChatCompletions, task.Downstream)
		require.Equal(t, "gpt-image-2-all", task.Model)
		require.Equal(t, "画一只橘猫", task.Prompt)
		require.Equal(t, openAIImagesGenerationsEndpoint, task.Endpoint)
		require.Equal(t, 2, task.N)
		require.Equal(t, "1024x1024", task.Size)
		require.True(t, task.ExplicitSize)
		require.Equal(t, "url", task.ResponseFormat)
		require.False(t, task.Stream)
		require.Empty(t, task.InputImageURLs)
	})

	t.Run("parses multimodal image_url references from messages", func(t *testing.T) {
		body := []byte(`{
			"model":"gpt-image-2-all",
			"messages":[
				{"role":"system","content":"保持写实风格"},
				{"role":"user","content":[
					{"type":"text","text":"参考这些素材生成一张海报"},
					{"type":"image_url","image_url":{"url":"https://example.com/ref1.png"}},
					{"type":"image_url","image_url":"data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+iA0QAAAAASUVORK5CYII="}
				]}
			],
			"stream":true,
			"stream_options":{"include_usage":true},
			"quality":"high",
			"output_format":"png"
		}`)

		task, err := ParseOpenAIChatCompletionsImageTask(body)
		require.NoError(t, err)
		require.Equal(t, openAIImagesEditsEndpoint, task.Endpoint)
		require.Equal(t, []string{"https://example.com/ref1.png", "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+iA0QAAAAASUVORK5CYII="}, task.InputImageURLs)
		require.Contains(t, task.Prompt, "system: 保持写实风格")
		require.Contains(t, task.Prompt, "user: 参考这些素材生成一张海报")
		require.True(t, task.Stream)
		require.True(t, task.IncludeUsage)
		require.Equal(t, "high", task.Quality)
		require.Equal(t, "png", task.OutputFormat)
		require.True(t, task.HasNativeOptions)
	})

	t.Run("ignores top level reference_images extension", func(t *testing.T) {
		body := []byte(`{"model":"gpt-image-2-all","messages":[{"role":"user","content":"只按文本生成"}],"reference_images":["https://example.com/ref.png"]}`)

		task, err := ParseOpenAIChatCompletionsImageTask(body)
		require.NoError(t, err)
		require.Equal(t, openAIImagesGenerationsEndpoint, task.Endpoint)
		require.Empty(t, task.InputImageURLs)
	})

	t.Run("parses more than sixteen message image_url references", func(t *testing.T) {
		parts := make([]string, 0, openAIImagesMaxTranscodedReferenceInputs+1)
		for i := 0; i < openAIImagesMaxTranscodedReferenceInputs+1; i++ {
			parts = append(parts, `{"type":"image_url","image_url":{"url":"https://example.com/ref`+string(rune('0'+i))+`.png"}}`)
		}
		body := []byte(`{"model":"gpt-image-2-all","messages":[{"role":"user","content":[{"type":"text","text":"合成"},` + strings.Join(parts, ",") + `]}]}`)

		task, err := ParseOpenAIChatCompletionsImageTask(body)
		require.NoError(t, err)
		require.Len(t, task.InputImageURLs, openAIImagesMaxTranscodedReferenceInputs+1)
	})

	t.Run("rejects invalid n type", func(t *testing.T) {
		body := []byte(`{"model":"gpt-image-2-all","messages":[{"role":"user","content":"画图"}],"n":"2"}`)

		_, err := ParseOpenAIChatCompletionsImageTask(body)
		require.ErrorContains(t, err, "invalid n field type")
	})

	t.Run("rejects unsupported image URL scheme", func(t *testing.T) {
		body := []byte(`{"model":"gpt-image-2-all","messages":[{"role":"user","content":[{"type":"text","text":"edit"},{"type":"image_url","image_url":"ftp://example.com/ref.png"}]}]}`)

		_, err := ParseOpenAIChatCompletionsImageTask(body)
		require.ErrorContains(t, err, "unsupported image reference scheme")
	})

	t.Run("normalizes bare base64 image URL", func(t *testing.T) {
		body := []byte(`{"model":"gpt-image-2-all","messages":[{"role":"user","content":[{"type":"text","text":"edit"},{"type":"image_url","image_url":"` + openAIImagesTestPNGBase64 + `"}]}]}`)

		task, err := ParseOpenAIChatCompletionsImageTask(body)
		require.NoError(t, err)
		require.Equal(t, []string{"data:image/png;base64," + openAIImagesTestPNGBase64}, task.InputImageURLs)
	})

	t.Run("rejects empty image URL values", func(t *testing.T) {
		for _, imageURL := range []string{`""`, `{}`} {
			body := []byte(`{"model":"gpt-image-2-all","messages":[{"role":"user","content":[{"type":"text","text":"edit"},{"type":"image_url","image_url":` + imageURL + `}]}]}`)
			_, err := ParseOpenAIChatCompletionsImageTask(body)
			require.Error(t, err)
		}
	})

	t.Run("rejects empty mask", func(t *testing.T) {
		_, err := ParseOpenAIChatCompletionsImageTask([]byte(`{"model":"gpt-image-2-all","messages":[{"role":"user","content":"draw"}],"mask":""}`))
		require.ErrorContains(t, err, "mask must not be empty")
	})
}
