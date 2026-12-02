package service

import (
	"context"
	"fmt"
	"image"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestResolveOpenAIImageAutoUpscaleSize(t *testing.T) {
	for _, tc := range []struct {
		name, size, requested string
		width, height         int
		want                  string
	}{
		{"requested portrait", "auto", "1152x2048", 941, 1672, "1152x2048"},
		{"width short", "auto", "1152x2048", 1000, 2300, "1152x2048"},
		{"height short", "auto", "1152x2048", 1300, 1900, "1152x2048"},
		{"different ratio", "auto", "1152x2048", 2048, 2048, "1152x2048"},
		{"exact target", "auto", "1152x2048", 1152, 2048, "auto"},
		{"larger same ratio", "auto", "1152x2048", 2304, 4096, "auto"},
		{"rounded portrait ratio", "auto", "1152x2048", 1500, 2667, "auto"},
		{"rounded landscape ratio", "auto", "2048x1152", 2667, 1500, "auto"},
		{"one pixel ratio tolerance", "auto", "1152x2048", 2303, 4096, "auto"},
		{"ratio outside pixel tolerance", "auto", "1152x2048", 1500, 2670, "1152x2048"},
		{"one pixel short", "auto", "1152x2048", 1152, 2047, "1152x2048"},
		{"auto target", "auto", "auto", 941, 1672, "auto"},
		{"missing target", "auto", "", 941, 1672, "auto"},
		{"invalid target", "auto", "invalid", 941, 1672, "auto"},
		{"manual exact", "2048x2048", "1152x2048", 941, 1672, "2048x2048"},
		{"manual tier", "4k", "1152x2048", 941, 1672, "4k"},
		{"generation tier", "auto", "2k", 941, 1672, "2k"},
		{"generation tier satisfied", "auto", "2k", 1152, 2048, "auto"},
		{"omitted upscale size", "", "1152x2048", 941, 1672, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, resolveOpenAIImageAutoUpscaleSize(tc.size, tc.requested, tc.width, tc.height))
		})
	}
}

func TestOpenAIImageAutoUpscaleDispatchTarget(t *testing.T) {
	runOpenAIImageAutoUpscaleDispatchTarget(t, 32, 48, 64, 96)
}

func runOpenAIImageAutoUpscaleDispatchTarget(t *testing.T, sourceWidth, sourceHeight, targetWidth, targetHeight int) {
	t.Helper()
	target := fmt.Sprintf("%dx%d", targetWidth, targetHeight)
	for _, originalBytes := range []bool{false, true} {
		name := "resized input"
		if originalBytes {
			name = "original bytes"
		}
		t.Run(name, func(t *testing.T) {
			output, err := encodeOpenAIProcessedImage(image.NewNRGBA(image.Rect(0, 0, targetWidth, targetHeight)), "webp", nil)
			require.NoError(t, err)
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if postprocessLegacyProbe(w, r) {
					return
				}
				calls++
				require.NoError(t, r.ParseMultipartForm(1<<20))
				defer r.MultipartForm.RemoveAll()
				require.Equal(t, target, r.FormValue("size"))
				w.Header().Set("Content-Type", "image/webp")
				_, _ = w.Write(output)
			}))
			defer server.Close()
			service, _ := newUpscaleFixture(t, server.URL)
			task := &OpenAIImageTask{Size: target, OutputFormat: "png"}
			require.NoError(t, task.SetOpenAIImageUpscalePolicy(nil, "true", "auto", "auto"))
			require.NoError(t, task.SetOpenAIImageUpscaleOptions(originalBytes, ImageUpscaleOptions{OutputFormat: "webp"}, false))
			(&OpenAIGatewayService{imageUpscaleService: service}).prepareOpenAIImagePostProcessor(context.Background(), nil, task)
			require.NotNil(t, task.imagePostProcessor)
			defer task.imagePostProcessor.Cancel()
			result := task.imagePostProcessor.Process(postprocessFixture(t, sourceWidth, sourceHeight))
			require.Equal(t, 1, calls)
			require.Equal(t, target, result.outputSize)
			decoded, _ := postprocessDecode(t, result)
			require.Equal(t, targetWidth, decoded.Bounds().Dx())
			require.Equal(t, targetHeight, decoded.Bounds().Dy())
		})
	}
}

func TestOpenAIImageAutoUpscaleSatisfiedTargetFallback(t *testing.T) {
	runOpenAIImageAutoUpscaleSatisfiedTargetFallback(t, 64)
}

func runOpenAIImageAutoUpscaleSatisfiedTargetFallback(t *testing.T, edge int) {
	t.Helper()
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if postprocessLegacyProbe(w, r) {
			return
		}
		calls++
		require.NoError(t, r.ParseMultipartForm(1<<20))
		defer r.MultipartForm.RemoveAll()
		// A satisfied target uses auto even if preprocessing resizes the upload.
		require.Equal(t, "auto", r.FormValue("size"))
		input, _, err := r.FormFile("image")
		require.NoError(t, err)
		defer input.Close()
		cfg, _, err := image.DecodeConfig(input)
		require.NoError(t, err)
		if edge >= 2048 {
			require.Less(t, cfg.Width, edge)
		} else {
			require.Equal(t, edge, cfg.Width)
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer server.Close()
	service, _ := newUpscaleFixture(t, server.URL)
	task := &OpenAIImageTask{Size: fmt.Sprintf("%dx%d", edge, edge), OutputFormat: "png"}
	require.NoError(t, task.SetOpenAIImageUpscalePolicy(nil, "true", "auto", "auto"))
	gateway := &OpenAIGatewayService{imageUpscaleService: service}
	gateway.prepareOpenAIImagePostProcessor(context.Background(), nil, task)
	defer task.imagePostProcessor.Cancel()
	original := postprocessFixture(t, edge, edge)
	result := task.imagePostProcessor.Process(original)
	require.Equal(t, 1, calls)
	require.Equal(t, original.B64JSON, result.B64JSON)
	require.Empty(t, result.outputSize)
	// Explicitly disabling upscale still avoids the dispatcher entirely.
	require.NoError(t, task.SetOpenAIImageUpscalePolicy(nil, "false", "auto", "auto"))
	gateway.prepareOpenAIImagePostProcessor(context.Background(), nil, task)
	require.Nil(t, task.imagePostProcessor)
}
