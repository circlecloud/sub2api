//go:build unit

package service

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestAccountTestNativeImageOptionsValidation(t *testing.T) {
	for _, test := range []struct {
		name    string
		options AccountTestOptions
		want    string
	}{
		{name: "few frames", options: AccountTestOptions{OutputFormat: "gif", FrameCount: new(1)}, want: "frame_count"},
		{name: "many frames", options: AccountTestOptions{OutputFormat: "gif", FrameCount: new(17)}, want: "frame_count"},
		{name: "short frames", options: AccountTestOptions{OutputFormat: "gif", FrameDurationMS: new(19)}, want: "frame_duration_ms"},
		{name: "long frames", options: AccountTestOptions{OutputFormat: "gif", FrameDurationMS: new(2001)}, want: "frame_duration_ms"},
		{name: "raster frames", options: AccountTestOptions{FrameCount: new(9)}, want: "output_format=gif"},
		{name: "vector frames", options: AccountTestOptions{OutputFormat: "svg", FrameDurationMS: new(200)}, want: "output_format=gif"},
		{name: "raster author", options: AccountTestOptions{SVG: &OpenAIImagesSVGOptions{Model: "author"}}, want: "output_format=svg"},
		{name: "empty author", options: AccountTestOptions{OutputFormat: "svg", SVG: &OpenAIImagesSVGOptions{Model: " "}}, want: "svg.model"},
		{name: "vector edit", options: AccountTestOptions{OutputFormat: "svg", ImageDataURL: "data:image/png;base64," + openAIImagesTestPNGBase64}, want: "without reference images"},
		{name: "vector multi edit", options: AccountTestOptions{OutputFormat: "svg", ImageDataURLs: []string{"data:image/png;base64," + openAIImagesTestPNGBase64}}, want: "without reference images"},
		{name: "animated upscale", options: AccountTestOptions{OutputFormat: "gif", ImageUpscale: new(true)}, want: "upscaling"},
		{name: "vector upscale", options: AccountTestOptions{OutputFormat: "svg", ImageUpscale: new(true)}, want: "upscaling"},
		{name: "original encoding", options: AccountTestOptions{OutputFormat: "gif", ImageUpscaleOriginal: new(true)}, want: "upscaling"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, _, err := buildAccountTestOpenAIImageTask(testAccountImageModeAPIKey(nil), "gpt-image-2.6-flare", "draw", OpenAIImageProtocolImages, test.options)
			require.ErrorContains(t, err, test.want)
		})
	}
	for _, effort := range []string{"none", "minimal", "low", "medium", "high", "xhigh", "max", "invalid"} {
		t.Run("effort/"+effort, func(t *testing.T) {
			var svg OpenAIImagesSVGOptions
			require.NoError(t, json.Unmarshal([]byte(fmt.Sprintf(`{"model":"author-with-access","reasoning":{"effort":%q}}`, effort)), &svg))
			err := (AccountTestOptions{OutputFormat: "svg", SVG: &svg}).ValidateImageOutputOptions()
			if effort == "invalid" {
				require.ErrorContains(t, err, "svg.reasoning.effort")
			} else {
				require.NoError(t, err)
			}
		})
	}
	for _, format := range []string{"gif", "svg"} {
		account := testAccountImageModeAPIKey([]any{"images_generations"})
		task, body, err := buildAccountTestOpenAIImageTask(account, "gpt-image-2.6-flare", "draw", OpenAIImageProtocolResponses, AccountTestOptions{OutputFormat: format})
		require.NoError(t, err)
		require.Equal(t, format, gjson.GetBytes(body, "tools.0.output_format").String())
		plan, err := planAccountTestOpenAIImageRoute(account, task)
		require.NoError(t, err)
		require.Equal(t, OpenAIImageProtocolResponses, plan.Downstream)
		require.Equal(t, OpenAIImageProtocolImages, plan.Upstream)
	}
	require.NoError(t, (AccountTestOptions{OutputFormat: "gif", FrameCount: new(2), FrameDurationMS: new(20)}).ValidateImageOutputOptions())
	for _, format := range []string{"gif", "svg"} {
		options := AccountTestOptions{OutputFormat: format, TextFiles: []AccountTestTextFile{accountAttachmentText("notes.txt", "reference")}}
		if format == "gif" {
			options.FrameCount, options.FrameDurationMS = new(9), new(200)
		} else {
			options.SVG = &OpenAIImagesSVGOptions{Model: "author"}
		}
		task, body, err := buildAccountTestOpenAIImageTask(testAccountImageModeAPIKey(nil), "gpt-image-2.6-flare", "draw", OpenAIImageProtocolImages, options)
		require.NoError(t, err)
		require.True(t, task.Multipart)
		require.Equal(t, openAIImagesGenerationsEndpoint, task.Endpoint)
		parsed := &OpenAIImagesRequest{}
		require.NoError(t, parseOpenAIImagesRequestBody(task.ContentType, body, parsed))
		require.Equal(t, options.FrameCount, parsed.FrameCount)
		require.Equal(t, options.FrameDurationMS, parsed.FrameDurationMS)
		require.Equal(t, options.SVG, parsed.SVG)
		require.Nil(t, parsed.PartialImages)
		require.False(t, parsed.Stream)
	}
}

func TestBuildAccountTestWebBackendFormatOptions(t *testing.T) {
	for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		for _, test := range []struct {
			name, model string
			options     AccountTestOptions
		}{
			{name: "GIF omitted", model: "gpt-image-2", options: AccountTestOptions{OutputFormat: "gif"}},
			{name: "GIF maximum", model: "gpt-image-2", options: AccountTestOptions{OutputFormat: "gif", FrameCount: new(120), FrameDurationMS: new(10000)}},
			{name: "SVG auto with references", model: "auto", options: AccountTestOptions{OutputFormat: "svg", ImageDataURL: "data:image/png;base64," + openAIImagesTestPNGBase64, TextFiles: []AccountTestTextFile{accountAttachmentText("notes.txt", "reference")}}},
		} {
			t.Run(string(downstream)+"/"+test.name, func(t *testing.T) {
				account := testAccountImageModeOAuth("free")
				task, body, err := buildAccountTestOpenAIImageTask(account, test.model, "draw", downstream, test.options)
				require.NoError(t, err)
				plan, err := planAccountTestOpenAIImageRoute(account, task)
				require.NoError(t, err)
				require.Equal(t, OpenAIImageProtocolBackend, plan.Upstream)
				require.Equal(t, downstream, plan.Downstream)
				require.Equal(t, test.options.FrameCount, task.FrameCount)
				require.Equal(t, test.options.FrameDurationMS, task.FrameDurationMS)
				require.Equal(t, test.options.OutputFormat, task.OutputFormat)
				require.Nil(t, task.SVG)
				if downstream == OpenAIImageProtocolResponses {
					require.Equal(t, test.model, gjson.GetBytes(body, "tools.0.model").String())
					require.False(t, gjson.GetBytes(body, "tools.0.partial_images").Exists())
					require.Equal(t, test.options.FrameCount != nil, gjson.GetBytes(body, "tools.0.frame_count").Exists())
					require.Equal(t, test.options.FrameDurationMS != nil, gjson.GetBytes(body, "tools.0.frame_duration_ms").Exists())
				} else {
					parsed := &OpenAIImagesRequest{}
					require.NoError(t, parseOpenAIImagesRequestBody(task.ContentType, body, parsed))
					require.Equal(t, test.options.FrameCount, parsed.FrameCount)
					require.Equal(t, test.options.FrameDurationMS, parsed.FrameDurationMS)
					require.Nil(t, parsed.PartialImages)
				}
			})
		}
		for _, options := range []AccountTestOptions{
			{OutputFormat: "gif", FrameCount: new(121)},
			{OutputFormat: "gif", FrameDurationMS: new(10001)},
			{OutputFormat: "svg", SVG: &OpenAIImagesSVGOptions{Model: "author"}},
			{OutputFormat: "svg", ImageUpscale: new(true)},
		} {
			_, _, err := buildAccountTestOpenAIImageTask(testAccountImageModeOAuth("free"), "auto", "draw", downstream, options)
			require.Error(t, err)
		}
		for _, options := range []AccountTestOptions{{OutputFormat: "gif", FrameCount: new(17)}, {OutputFormat: "gif", FrameDurationMS: new(2001)}} {
			_, _, err := buildAccountTestOpenAIImageTask(testAccountImageModeAPIKey(nil), "gpt-image-2", "draw", downstream, options)
			require.Error(t, err, "native admin frame limits remain unchanged")
		}
	}
}

func TestAccountTestResponsesNativeFormatUnavailableRoute(t *testing.T) {
	for _, test := range []struct {
		name, model string
		account     *Account
		options     AccountTestOptions
	}{
		{name: "Responses only GIF", model: "gpt-image-2", account: testAccountImageModeAPIKey([]any{"chat_completions"}), options: AccountTestOptions{OutputFormat: "gif"}},
		{name: "Responses only SVG", model: "gpt-image-2", account: testAccountImageModeAPIKey([]any{"chat_completions"}), options: AccountTestOptions{OutputFormat: "svg"}},
		{name: "OAuth native unsupported", model: "gpt-image-1", account: testAccountImageModeOAuth("plus"), options: AccountTestOptions{OutputFormat: "gif"}},
		{name: "OAuth files", model: "gpt-image-2", account: testAccountImageModeOAuth("plus"), options: AccountTestOptions{OutputFormat: "gif", TextFiles: []AccountTestTextFile{accountAttachmentText("notes.txt", "reference")}}},
		{name: "native SVG reference", model: "gpt-image-2", account: testAccountImageModeAPIKey(nil), options: AccountTestOptions{OutputFormat: "svg", ImageDataURL: "data:image/png;base64," + openAIImagesTestPNGBase64}},
	} {
		t.Run(test.name, func(t *testing.T) {
			upstream := &accountTestImageModeUpstream{}
			svc := &AccountTestService{httpUpstream: upstream}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/test", nil)
			require.Error(t, svc.testOpenAIAccountConnection(c, test.account, test.model, "draw", AccountTestModeImageResponses, test.options))
			require.Empty(t, upstream.requests)
			events := parseAccountTestImageModeEvents(t, recorder.Body.String())
			require.Equal(t, 1, countAccountTestImageModeEvents(events, "error"))
			require.Zero(t, countAccountTestImageModeEvents(events, "test_complete"))
			require.Zero(t, countAccountTestImageModeEvents(events, "image"))
		})
	}
}
