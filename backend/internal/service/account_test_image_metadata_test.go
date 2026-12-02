package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func accountTestMetadataFixture(t *testing.T) (*accountTestOpenAIImageResponseWriter, *httptest.ResponseRecorder, context.Context) {
	t.Helper()
	recorder := httptest.NewRecorder()
	target, _ := gin.CreateTestContext(recorder)
	base, _ := gin.CreateTestContext(httptest.NewRecorder())
	adapter := newAccountTestOpenAIImageResponseWriter(base.Writer, target, OpenAIImageProtocolImages)
	adapter.imageMetadata = &accountTestImageMetadata{}
	ctx := context.WithValue(context.Background(), accountTestImageMetadataKey{}, adapter.imageMetadata)
	return adapter, recorder, ctx
}

func accountTestMetadataEvents(t *testing.T, recorder *httptest.ResponseRecorder) []TestEvent {
	t.Helper()
	var events []TestEvent
	for _, line := range strings.Split(recorder.Body.String(), "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var event TestEvent
		require.NoError(t, json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event))
		if event.Type == "image" {
			events = append(events, event)
		}
	}
	return events
}

func TestAccountTestImageMetadataRoute(t *testing.T) {
	for _, protocol := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		t.Run(string(protocol), func(t *testing.T) {
			original := postprocessFixture(t, 16, 16)
			upstream := &accountTestImageModeUpstream{responses: []*http.Response{accountTestImageModeResponse("application/json", `{"data":[{"b64_json":"`+original.B64JSON+`","output_format":"png"}]}`)}}
			svc := &AccountTestService{httpUpstream: upstream}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/test", nil)
			enabled := true
			require.NoError(t, svc.testOpenAIImageByDownstream(c, c.Request.Context(), testAccountImageModeAPIKey([]any{"images_generations"}), "gpt-image-2", "draw", protocol, AccountTestOptions{ImageSize: "8x8", ImageUpscale: &enabled}))
			events := accountTestMetadataEvents(t, recorder)
			require.Len(t, events, 2)
			require.Equal(t, "original", events[0].ImageRole)
			require.Equal(t, "upscaled", events[1].ImageRole)
			require.NotEmpty(t, events[0].ImagePairID)
			require.Equal(t, events[0].ImagePairID, events[1].ImagePairID)
			require.Positive(t, events[0].ByteSize)
			require.Positive(t, events[1].ByteSize)
		})
	}
}

func TestAccountTestImageMetadataTwoPairs(t *testing.T) {
	adapter, recorder, ctx := accountTestMetadataFixture(t)
	processor := &openAIImagePostProcessor{ctx: ctx, original: true}
	var finals []OpenAIImageArtifact
	for _, size := range []int{4, 12} {
		output := postprocessFixture(t, size*2, size*2)
		data, err := base64.StdEncoding.DecodeString(output.B64JSON)
		require.NoError(t, err)
		processor.upscaleBytes = func(context.Context, []byte) (*ImageUpscaleBytesResult, error) {
			// The original must already be visible before the external upscale starts.
			require.Len(t, accountTestMetadataEvents(t, recorder), len(finals)+1)
			return &ImageUpscaleBytesResult{Data: data, MIME: "image/png", Width: size * 2, Height: size * 2}, nil
		}
		result := processor.ProcessWithPreview(postprocessFixture(t, size, size), func(source OpenAIImageArtifact) {
			adapter.emitImageLocked("", source.B64JSON, "png", false)
		})
		finals = append(finals, result)
	}
	// Deliver final images out of order to ensure pairing never uses adjacency.
	for i := len(finals) - 1; i >= 0; i-- {
		adapter.emitImageLocked("", finals[i].B64JSON, "png", true)
	}
	events := accountTestMetadataEvents(t, recorder)
	require.Len(t, events, 4)
	require.Equal(t, "original", events[0].ImageRole)
	require.Equal(t, "original", events[1].ImageRole)
	require.Equal(t, "upscaled", events[2].ImageRole)
	require.Equal(t, "upscaled", events[3].ImageRole)
	require.NotEmpty(t, events[0].ImagePairID)
	require.NotEqual(t, events[0].ImagePairID, events[1].ImagePairID)
	require.Equal(t, events[0].ImagePairID, events[3].ImagePairID)
	require.Equal(t, events[1].ImagePairID, events[2].ImagePairID)
	for _, event := range events {
		data, err := base64.StdEncoding.DecodeString(stripOpenAIImageDataURLBase64Payload(event.ImageURL))
		require.NoError(t, err)
		require.Equal(t, int64(len(data)), event.ByteSize)
	}
}

func TestAccountTestImageMetadataFallbackAndCompatibility(t *testing.T) {
	for _, mode := range []string{"failed", "unchanged", "disabled"} {
		t.Run(mode, func(t *testing.T) {
			adapter, recorder, ctx := accountTestMetadataFixture(t)
			original := postprocessFixture(t, 4, 4)
			data, err := base64.StdEncoding.DecodeString(original.B64JSON)
			require.NoError(t, err)
			var processor *openAIImagePostProcessor
			if mode != "disabled" {
				processor = &openAIImagePostProcessor{ctx: ctx, original: true, upscaleBytes: func(context.Context, []byte) (*ImageUpscaleBytesResult, error) {
					if mode == "failed" {
						return nil, errors.New("upscale unavailable")
					}
					return &ImageUpscaleBytesResult{Data: data, MIME: "image/png", Width: 4, Height: 4}, nil
				}}
			}
			result := processor.ProcessWithPreview(original, func(source OpenAIImageArtifact) {
				adapter.emitImageLocked("", source.B64JSON, "png", false)
			})
			adapter.emitImageLocked("", result.B64JSON, "png", true)
			events := accountTestMetadataEvents(t, recorder)
			require.Len(t, events, 1)
			require.True(t, adapter.hasFinalImage)
			require.NotEqual(t, "upscaled", events[0].ImageRole)
			require.Equal(t, int64(len(data)), events[0].ByteSize)
			if mode == "disabled" {
				require.Empty(t, events[0].ImagePairID)
			}
		})
	}
	event := withAccountTestImageByteSize(TestEvent{Type: "image", ImageURL: "https://example.invalid/image.png"})
	serialized, err := json.Marshal(event)
	require.NoError(t, err)
	require.NotContains(t, string(serialized), "byte_size")
	require.NotContains(t, string(serialized), "image_pair_id")
	require.NotContains(t, string(serialized), "image_role")
	require.Zero(t, accountTestImageEncodedSize("invalid!"))
}

func TestAccountTestImageMetadataStreamingStorageURL(t *testing.T) {
	adapter, recorder, ctx := accountTestMetadataFixture(t)
	partials := 1
	task := &OpenAIImageTask{Downstream: OpenAIImageProtocolResponses, ResponseFormat: "url", PartialImages: &partials,
		imagePostProcessor: &openAIImagePostProcessor{ctx: ctx, width: 4, height: 4, format: "png"}}
	stream := newOpenAIImageStreamPostProcessor(task, &postprocessStorage{})
	original := postprocessFixture(t, 8, 8)
	payload := `{"type":"response.image_generation_call.completed","item_id":"one","result":"` + original.B64JSON + `","output_format":"png"}`
	final := stream.Rewrite(payload, func(preview string) error {
		adapter.consumeResponsesPayloadLocked([]byte(preview))
		return nil
	})
	adapter.consumeResponsesPayloadLocked([]byte(final))
	events := accountTestMetadataEvents(t, recorder)
	require.Len(t, events, 2)
	require.Equal(t, "original", events[0].ImageRole)
	require.Equal(t, "upscaled", events[1].ImageRole)
	require.Equal(t, events[0].ImagePairID, events[1].ImagePairID)
	require.Equal(t, "https://storage.test/final.png", events[1].ImageURL)
	require.Positive(t, events[1].ByteSize)
}

func TestAccountTestImageMetadataStorageURLAndAmbiguousPayload(t *testing.T) {
	adapter, _, ctx := accountTestMetadataFixture(t)
	artifact := postprocessFixture(t, 4, 4)
	pair := [32]byte{1}
	recordAccountTestImageMetadata(ctx, artifact, pair, "upscaled")
	artifact.PublicURL = "https://example.invalid/stored.png"
	bindAccountTestImageDeliveryMetadata(ctx, []OpenAIImageArtifact{artifact})
	event := adapter.imageMetadata.enrich(TestEvent{Type: "image", ImageURL: artifact.PublicURL})
	require.Equal(t, "upscaled", event.ImageRole)
	data, err := base64.StdEncoding.DecodeString(artifact.B64JSON)
	require.NoError(t, err)
	require.Equal(t, int64(len(data)), event.ByteSize)
	recordAccountTestImageMetadata(ctx, artifact, [32]byte{2}, "upscaled")
	event = adapter.imageMetadata.enrich(TestEvent{Type: "image", ImageURL: artifact.PublicURL})
	require.Empty(t, event.ImagePairID)
	require.Empty(t, event.ImageRole)
	require.Equal(t, int64(len(data)), event.ByteSize)
}
