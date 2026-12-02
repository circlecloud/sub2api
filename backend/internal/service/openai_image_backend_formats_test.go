//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/gif"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOpenAIImageBackendFormatPromptPreservesOptionalFrames(t *testing.T) {
	request := &OpenAIImagesRequest{OutputFormat: "gif"}
	prompt := openAIImageBackendFormatPrompt(request, "animate a ball")
	require.Contains(t, prompt, "real animated GIF")
	require.NotContains(t, prompt, "frame_count=")
	require.NotContains(t, prompt, "frame_duration_ms=")
	count, duration := 120, 10000
	request.FrameCount, request.FrameDurationMS = &count, &duration
	prompt = openAIImageBackendFormatPrompt(request, "animate a ball")
	require.Contains(t, prompt, "frame_count=120")
	require.Contains(t, prompt, "frame_duration_ms=10000")
}

func TestOpenAIImageBackendGIFKeepsActualBytes(t *testing.T) {
	palette := color.Palette{color.Black, color.White}
	first := image.NewPaletted(image.Rect(0, 0, 2, 2), palette)
	second := image.NewPaletted(image.Rect(0, 0, 2, 2), palette)
	second.SetColorIndex(0, 0, 1)
	var encoded bytes.Buffer
	require.NoError(t, gif.EncodeAll(&encoded, &gif.GIF{Image: []*image.Paletted{first, second}, Delay: []int{7, 13}}))
	item := newOpenAIImageBackendBytesItem(encoded.Bytes(), "image/gif", "gif", "", "animate", "b64_json")
	items, err := validateOpenAIImageBackendGIFItems(context.Background(), []openAIImageOutputItem{item}, "url")
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, "data:image/gif;base64,"+base64.StdEncoding.EncodeToString(encoded.Bytes()), items[0].URL)
	require.Equal(t, "2x2", items[0].Size)
	static := newOpenAIImageBackendBytesItem([]byte("PNG"), "image/png", "png", "", "animate", "b64_json")
	items, err = validateOpenAIImageBackendGIFItems(context.Background(), []openAIImageOutputItem{static}, "b64_json")
	require.Error(t, err)
	require.Empty(t, items)
	static.OutputFormat, static.FrameCount, static.FrameDurationsMS = "gif", 2, []int{70, 130}
	items, err = validateOpenAIImageBackendGIFItems(context.Background(), []openAIImageOutputItem{static}, "b64_json")
	require.Error(t, err)
	require.Empty(t, items)
}

func TestOpenAIImageBackendSVGProducesValidatedArtifact(t *testing.T) {
	text := `<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16"><path d="M0 0 L16 16" stroke="black"/></svg>`
	request := &OpenAIImagesRequest{OutputFormat: "svg", Size: "16x16", ResponseFormat: "b64_json"}
	item, err := buildOpenAIImageBackendSVGItem(text, request)
	require.NoError(t, err)
	require.Equal(t, "svg", item.OutputFormat)
	require.Equal(t, "16x16", item.Size)
	decoded, err := base64.StdEncoding.DecodeString(item.B64JSON)
	require.NoError(t, err)
	require.Equal(t, text, string(decoded))
	_, err = buildOpenAIImageBackendSVGItem(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`, request)
	require.Error(t, err)
}

func TestOpenAIImageBackendSVGTextPayloadDoesNotForceImageTool(t *testing.T) {
	payload := map[string]any{"system_hints": []string{"picture_v2"}, "messages": []any{map[string]any{
		"metadata": map[string]any{"system_hints": []string{"picture_v2"}, "attachments": []string{"reference"}},
	}}}
	prepareOpenAIImageBackendSVGConversationPayload(payload, &OpenAIImagesRequest{Body: []byte(`{"reasoning":{"effort":"high"}}`)})
	require.NotContains(t, payload, "system_hints")
	require.Equal(t, "high", payload["thinking_effort"])
	message := payload["messages"].([]any)[0].(map[string]any)
	metadata := message["metadata"].(map[string]any)
	require.NotContains(t, metadata, "system_hints")
	require.Equal(t, []string{"reference"}, metadata["attachments"])
}
