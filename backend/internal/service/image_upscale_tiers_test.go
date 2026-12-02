package service

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestImageUpscaleTierUpstreamBody(t *testing.T) {
	for _, size := range []string{"1k", "2k", "4k"} {
		body := []byte(fmt.Sprintf(`{"model":"gpt-image-2","size":%q}`, size))
		original := string(body)
		rewritten, _, err := rewriteOpenAIImagesModel(body, "application/json", "gpt-image-2")
		require.NoError(t, err)
		require.Equal(t, "auto", gjson.GetBytes(rewritten, "size").String())
		require.Equal(t, original, string(body))
		var form bytes.Buffer
		writer := multipart.NewWriter(&form)
		require.NoError(t, writer.WriteField("size", size))
		require.NoError(t, writer.WriteField("prompt", "draw"))
		require.NoError(t, writer.Close())
		original = form.String()
		rewritten, contentType, err := rewriteOpenAIImagesModel(form.Bytes(), writer.FormDataContentType(), "gpt-image-2")
		require.NoError(t, err)
		_, params, err := mime.ParseMediaType(contentType)
		require.NoError(t, err)
		parsed, err := multipart.NewReader(bytes.NewReader(rewritten), params["boundary"]).ReadForm(1 << 20)
		require.NoError(t, err)
		require.Equal(t, "auto", parsed.Value["size"][0])
		require.Equal(t, original, form.String())
		for _, withToolSize := range []bool{false, true} {
			toolSize := ""
			if withToolSize {
				toolSize = fmt.Sprintf(`,"size":%q`, size)
			}
			body = []byte(fmt.Sprintf(`{"model":"gpt-image-2","size":%q,"tools":[{"type":"image_generation"%s},{"type":"function","size":"4k"}]}`, size, toolSize))
			original = string(body)
			rewritten, err = rewriteOpenAIImageResponsesPassThroughBody(body, "gpt-image-2", "")
			require.NoError(t, err)
			require.Equal(t, "auto", gjson.GetBytes(rewritten, "size").String())
			if withToolSize {
				require.Equal(t, "auto", gjson.GetBytes(rewritten, "tools.0.size").String())
			}
			require.Equal(t, "4k", gjson.GetBytes(rewritten, "tools.1.size").String())
			require.Equal(t, original, string(body))
			require.False(t, strings.Contains(string(rewritten), `"size":"1k"`))
		}
	}
}

func TestImageUpscaleTierIngress(t *testing.T) {
	for _, size := range []string{"1k", "2k", "4k"} {
		normalized, err := NormalizeAccountTestImageSize(size)
		require.NoError(t, err)
		require.Equal(t, size, normalized)
		bodies := []struct {
			parse func([]byte) (*OpenAIImageTask, error)
			body  string
		}{
			{ParseOpenAIResponsesImageTask, fmt.Sprintf(`{"model":"gpt-image-2","input":"draw","tools":[{"type":"image_generation","size":%q}]}`, size)},
			{ParseOpenAIChatCompletionsImageTask, fmt.Sprintf(`{"model":"gpt-image-2","messages":[{"role":"user","content":"draw"}],"size":%q}`, size)},
		}
		for _, tc := range bodies {
			task, err := tc.parse([]byte(tc.body))
			require.NoError(t, err)
			require.Equal(t, "auto", task.Size)
			require.Equal(t, size, task.imageInputSize())
			cloned := cloneOpenAIImageTask(task)
			require.Equal(t, size, cloned.ToImagesRequest().imageInputSize())
			require.Equal(t, "auto", cloned.ToImagesRequest().Size)
			require.Equal(t, strings.ToUpper(size), cloned.ToImagesRequest().SizeTier)
		}
	}
}


func TestImageUpscaleStringTargetPolicy(t *testing.T) {
	for _, tc := range []struct {
		generation, target, toggle, quality string
		enabled                             bool
		want                                string
	}{
		{"auto", "", "", "", false, ""},
		{"auto", "", "true", "high", false, ""},
		{"auto", "auto", "true", "high", true, "auto"},
		{"auto", "auto", "false", "high", false, ""},
		{"1k", "", "", "", true, "1k"},
		{"2k", "", "false", "high", false, ""},
		{"4k", "1k", "", "", true, "1k"},
		{"4k", "auto", "", "", true, "auto"},
		{"4k", "2880x2880", "", "", true, "2880x2880"},
	} {
		task := &OpenAIImageTask{Size: tc.generation}
		task.normalize()
		require.NoError(t, task.SetOpenAIImageUpscalePolicy(nil, tc.toggle, tc.quality, tc.target))
		(&OpenAIGatewayService{}).prepareOpenAIImagePostProcessor(context.Background(), nil, task)
		require.Equal(t, tc.enabled, task.imagePostProcessor != nil, "%+v", tc)
		if task.imagePostProcessor != nil {
			require.Equal(t, tc.want, task.imagePostProcessor.targetSize)
			task.imagePostProcessor.Cancel()
		}
	}
}

func TestImageUpscaleTierResponseBounds(t *testing.T) {
	for _, tc := range []imageUpscaleResponseBoundsCase{
		{"auto", 64, 32, true}, {"1k", 64, 32, false},
		{"64x64", 64, 32, false},
	} {
		runImageUpscaleResponseBounds(t, tc)
	}
}

func TestImageUpscaleAutomaticTargetDispatch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if postprocessLegacyProbe(w, r) {
			return
		}
		require.NoError(t, r.ParseMultipartForm(12<<20))
		require.Equal(t, "auto", r.FormValue("size"))
		require.Equal(t, "medium", r.FormValue("quality"))
		require.NotEmpty(t, r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "image/webp")
		_, _ = w.Write(upscaleWebP(t, 64, 32))
	}))
	defer server.Close()
	upscale, _ := newUpscaleFixture(t, server.URL)
	task := &OpenAIImageTask{Size: "auto"}
	require.NoError(t, task.SetOpenAIImageUpscalePolicy(nil, "true", "medium", "auto"))
	(&OpenAIGatewayService{imageUpscaleService: upscale}).prepareOpenAIImagePostProcessor(context.Background(), nil, task)
	require.NotNil(t, task.imagePostProcessor)
	defer task.imagePostProcessor.Cancel()
	result := task.imagePostProcessor.Process(postprocessFixture(t, 16, 8))
	img, _ := postprocessDecode(t, result)
	require.Equal(t, image.Pt(64, 32), img.Bounds().Size())
}
