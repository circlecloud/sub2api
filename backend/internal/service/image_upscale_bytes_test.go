//go:build unit

package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func originalUpscaleFixture(t *testing.T, format string, width, height int) []byte {
	t.Helper()
	if format == "webp" {
		return upscaleWebP(t, width, height)
	}
	var buffer bytes.Buffer
	src := image.NewNRGBA(image.Rect(0, 0, width, height))
	if format == "png" {
		require.NoError(t, png.Encode(&buffer, src))
	} else {
		require.NoError(t, jpeg.Encode(&buffer, src, &jpeg.Options{Quality: 83}))
	}
	return buffer.Bytes()
}

func TestImageUpscaleBytesPreservesFilesAndParameters(t *testing.T) {
	for _, inputFormat := range []string{"png", "jpeg", "webp"} {
		for _, outputFormat := range []string{"png", "jpeg", "webp"} {
			t.Run(inputFormat+"_to_"+outputFormat, func(t *testing.T) {
				input := originalUpscaleFixture(t, inputFormat, 2400, 2)
				output := originalUpscaleFixture(t, outputFormat, 4800, 4)
				zero := 0
				var calls atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					require.Equal(t, "POST", r.Method)
					require.Equal(t, "/v1/upscale", r.URL.Path)
					require.Equal(t, "Bearer test-only-key", r.Header.Get("Authorization"))
					require.Equal(t, "image/"+outputFormat, r.Header.Get("Accept"))
					require.Empty(t, r.Header.Get("Idempotency-Key"))
					require.NoError(t, r.ParseMultipartForm(imageUpscaleMaxRequest))
					defer r.MultipartForm.RemoveAll()
					require.Len(t, r.MultipartForm.File, 1)
					require.Len(t, r.MultipartForm.File["image"], 1)
					require.Equal(t, map[string][]string{"size": {"auto"}, "quality": {"high"}, "output_format": {outputFormat}, "output_compression": {"0"}, "background": {"opaque"}}, r.MultipartForm.Value)
					file, header, err := r.FormFile("image")
					require.NoError(t, err)
					defer file.Close()
					require.Equal(t, "image/"+inputFormat, header.Header.Get("Content-Type"))
					require.Equal(t, "image."+inputFormat, header.Filename)
					uploaded, err := io.ReadAll(file)
					require.NoError(t, err)
					require.Equal(t, sha256.Sum256(input), sha256.Sum256(uploaded))
					w.Header().Set("Content-Type", "image/"+outputFormat)
					_, _ = w.Write(output)
				}))
				defer server.Close()
				svc, _ := newUpscaleFixture(t, server.URL)
				result, err := svc.UpscaleBytes(context.Background(), input, ImageUpscaleOptions{Size: "auto", Quality: "high", OutputFormat: outputFormat, OutputCompression: &zero, Background: "opaque"})
				require.NoError(t, err)
				require.Equal(t, sha256.Sum256(output), sha256.Sum256(result.Data))
				require.Equal(t, "image/"+outputFormat, result.MIME)
				require.Equal(t, 4800, result.Width)
				require.Equal(t, 4, result.Height)
				require.EqualValues(t, 1, calls.Load())
			})
		}
	}
}

func TestImageUpscaleBytesDefaultsIndependentOfService(t *testing.T) {
	input := originalUpscaleFixture(t, "png", 8, 4)
	output := upscaleWebP(t, 16, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseMultipartForm(imageUpscaleMaxRequest))
		defer r.MultipartForm.RemoveAll()
		require.Equal(t, map[string][]string{"size": {"auto"}, "quality": {"auto"}, "output_format": {"webp"}, "output_compression": {"90"}, "background": {"auto"}}, r.MultipartForm.Value)
		// A service whose own defaults are PNG/100 still gets an explicit WebP/90 request.
		format := r.FormValue("output_format")
		if format == "" {
			format = "png"
		}
		w.Header().Set("Content-Type", "image/"+format)
		_, _ = w.Write(output)
	}))
	defer server.Close()
	svc, _ := newUpscaleFixture(t, server.URL)
	result, err := svc.UpscaleBytes(context.Background(), input, ImageUpscaleOptions{Size: "auto"})
	require.NoError(t, err)
	require.Equal(t, output, result.Data)
}

func TestImageUpscaleOptionsValidation(t *testing.T) {
	options, err := NormalizeImageUpscaleOptions(ImageUpscaleOptions{})
	require.NoError(t, err)
	require.Equal(t, "webp", options.OutputFormat)
	require.Equal(t, 90, *options.OutputCompression)
	require.Equal(t, "auto", options.Background)
	require.Equal(t, "auto", options.Quality)
	require.Equal(t, "off", options.TextRestore)
	for _, value := range []int{0, 100, -1, 101} {
		t.Run(strconv.Itoa(value), func(t *testing.T) {
			for _, format := range []string{"png", "jpeg", "webp"} {
				got, err := NormalizeImageUpscaleOptions(ImageUpscaleOptions{OutputFormat: format, OutputCompression: &value})
				if value < 0 || value > 100 {
					require.Error(t, err)
				} else {
					require.NoError(t, err)
					require.Equal(t, value, *got.OutputCompression)
				}
			}
		})
	}
	for _, options := range []ImageUpscaleOptions{
		{OutputFormat: "PNG"}, {OutputFormat: "jpg"}, {OutputFormat: "image/png"}, {Background: "white"},
		{OutputFormat: "jpeg", Background: "transparent"}, {Quality: "highest"}, {Size: "8192x8192"},
	} {
		_, err := NormalizeImageUpscaleOptions(options)
		require.Error(t, err, "%+v", options)
	}
	for _, background := range []string{"auto", "opaque", "transparent"} {
		for _, format := range []string{"png", "webp"} {
			_, err := NormalizeImageUpscaleOptions(ImageUpscaleOptions{OutputFormat: format, Background: background})
			require.NoError(t, err)
		}
	}
}

func TestImageUpscaleModelOptionsValidation(t *testing.T) {
	for _, model := range []string{"", "auto", "realesr-general-x4v3", "RealESRGAN_x2plus", "RealESRGAN_x4plus", "RealESRNet_x4plus"} {
		t.Run("valid/"+model, func(t *testing.T) {
			options, err := NormalizeImageUpscaleOptions(ImageUpscaleOptions{Model: model, Quality: "medium", Size: "auto"})
			require.NoError(t, err)
			require.Equal(t, model, options.Model)
			require.Equal(t, "medium", options.Quality)
			require.Equal(t, "auto", options.Size)
		})
	}
	for _, model := range []string{"AUTO", "realesrnet_x4plus", "RealESRGAN_X4plus", "RealESRGAN_x8plus", " auto", "auto ", " ", "auto,auto", "RealESRNet_x4plus\n"} {
		t.Run("invalid/"+model, func(t *testing.T) {
			_, err := NormalizeImageUpscaleOptions(ImageUpscaleOptions{Model: model})
			require.ErrorContains(t, err, "image_upscale_model")
		})
	}
}

func TestImageUpscaleBytesModelMultipart(t *testing.T) {
	input := originalUpscaleFixture(t, "png", 8, 4)
	output := upscaleWebP(t, 16, 8)
	for _, model := range []string{"", "auto", "realesr-general-x4v3", "RealESRGAN_x2plus", "RealESRGAN_x4plus", "RealESRNet_x4plus"} {
		t.Run(model, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				require.NoError(t, r.ParseMultipartForm(imageUpscaleMaxRequest))
				defer r.MultipartForm.RemoveAll()
				expected := map[string][]string{"size": {"auto"}, "quality": {"medium"}, "output_format": {"webp"}, "output_compression": {"90"}, "background": {"auto"}}
				if model != "" {
					expected["model"] = []string{model}
				}
				require.Equal(t, expected, r.MultipartForm.Value)
				file, header, err := r.FormFile("image")
				require.NoError(t, err)
				defer file.Close()
				require.Equal(t, "image/png", header.Header.Get("Content-Type"))
				uploaded, err := io.ReadAll(file)
				require.NoError(t, err)
				require.Equal(t, input, uploaded)
				w.Header().Set("Content-Type", "image/webp")
				_, _ = w.Write(output)
			}))
			defer server.Close()
			svc, _ := newUpscaleFixture(t, server.URL)
			result, err := svc.UpscaleBytes(context.Background(), input, ImageUpscaleOptions{Size: "auto", Quality: "medium", Model: model})
			require.NoError(t, err)
			require.Equal(t, output, result.Data)
			require.Equal(t, 16, result.Width)
			require.Equal(t, 8, result.Height)
			require.EqualValues(t, 1, calls.Load())
		})
	}
}

func TestImageUpscaleBytesModelNativeScaleDoesNotChangeAutoTarget(t *testing.T) {
	input := originalUpscaleFixture(t, "png", 8, 4)
	output := upscaleWebP(t, 32, 16)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseMultipartForm(imageUpscaleMaxRequest))
		defer r.MultipartForm.RemoveAll()
		require.Equal(t, "auto", r.FormValue("size"))
		require.Equal(t, "medium", r.FormValue("quality"))
		require.Equal(t, "RealESRNet_x4plus", r.FormValue("model"))
		w.Header().Set("Content-Type", "image/webp")
		_, _ = w.Write(output)
	}))
	defer server.Close()
	svc, _ := newUpscaleFixture(t, server.URL)
	_, err := svc.UpscaleBytes(context.Background(), input, ImageUpscaleOptions{Size: "auto", Quality: "medium", Model: "RealESRNet_x4plus"})
	var upscaleErr *ImageUpscaleError
	require.ErrorAs(t, err, &upscaleErr)
	require.Equal(t, "response_dimensions", upscaleErr.Code)
}

func TestImageUpscaleBytesDimensions(t *testing.T) {
	for _, tc := range []struct {
		name, size   string
		sw, sh, w, h int
		valid        bool
	}{
		{"auto8k", "auto", 4096, 4096, 8192, 8192, true},
		{"autoMismatch", "auto", 16, 8, 64, 32, false},
		{"autoSafetyLimit", "auto", 8192, 4096, 16384, 8192, false},
		{"tierKeepLarge", "1k", 2400, 1600, 2400, 1600, true},
		{"tierRejectShrink", "1k", 2400, 1600, 1024, 683, false},
		{"tierGrow", "2k", 800, 600, 2048, 1536, true},
		{"tierRounding", "1k", 700, 300, 1024, 439, true},
		{"tierRejectRatio", "1k", 700, 300, 1024, 1024, false},
		{"explicitCanvas", "64x64", 16, 8, 64, 64, true},
		{"explicitWrong", "64x64", 16, 8, 64, 32, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.valid, validImageUpscaleOriginalDimensions(tc.size, tc.sw, tc.sh, tc.w, tc.h))
		})
	}
	for _, tc := range []struct {
		size         string
		sw, sh, w, h int
	}{
		{"auto", 4096, 1, 8192, 2}, {"1k", 1500, 2, 1500, 2}, {"8x8", 8, 4, 8, 8},
	} {
		t.Run(tc.size, func(t *testing.T) {
			input := originalUpscaleFixture(t, "png", tc.sw, tc.sh)
			output := originalUpscaleFixture(t, "png", tc.w, tc.h)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.NoError(t, r.ParseMultipartForm(imageUpscaleMaxRequest))
				defer r.MultipartForm.RemoveAll()
				w.Header().Set("Content-Type", "image/png")
				_, _ = w.Write(output)
			}))
			defer server.Close()
			svc, _ := newUpscaleFixture(t, server.URL)
			result, err := svc.UpscaleBytes(context.Background(), input, ImageUpscaleOptions{Size: tc.size, OutputFormat: "png"})
			require.NoError(t, err)
			require.Equal(t, output, result.Data)
		})
	}
}

func TestImageUpscaleBytesRejectsInvalidResponses(t *testing.T) {
	input := originalUpscaleFixture(t, "png", 8, 4)
	for _, tc := range []struct {
		name, mime string
		status     int
		data       []byte
	}{
		{"json200", "application/json", 200, []byte(`{"detail":"failure"}`)},
		{"jsonImageMIME", "image/png", 200, []byte(`{"detail":"failure"}`)},
		{"signatureMismatch", "image/png", 200, originalUpscaleFixture(t, "jpeg", 16, 8)},
		{"wrongFormat", "image/jpeg", 200, originalUpscaleFixture(t, "jpeg", 16, 8)},
		{"wrongDimensions", "image/png", 200, originalUpscaleFixture(t, "png", 15, 8)},
		{"errorJSON", "application/json", 422, []byte(`{"detail":"failure"}`)},
		{"retryableStatus", "application/json", 503, []byte(`{"detail":"failure"}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", tc.mime)
				w.WriteHeader(tc.status)
				_, _ = w.Write(tc.data)
			}))
			defer server.Close()
			svc, _ := newUpscaleFixture(t, server.URL)
			_, err := svc.UpscaleBytes(context.Background(), input, ImageUpscaleOptions{Size: "auto", OutputFormat: "png"})
			require.Error(t, err)
			require.EqualValues(t, 1, calls.Load())
		})
	}
}

func TestImageUpscaleBytesInputSafety(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer server.Close()
	svc, _ := newUpscaleFixture(t, server.URL)
	pngData := originalUpscaleFixture(t, "png", 8, 4)
	animatedPNG := append(append([]byte{}, pngData...), []byte("\x00\x00\x00\x00acTL\x00\x00\x00\x00")...)
	for _, data := range [][]byte{nil, []byte(`{"detail":"error"}`), animatedPNG, appendAnimationChunk(upscaleWebP(t, 8, 4)), make([]byte, imageUpscaleMaxRequest+1)} {
		_, err := svc.UpscaleBytes(context.Background(), data, ImageUpscaleOptions{Size: "auto"})
		require.Error(t, err)
	}
	_, err := svc.UpscaleBytes(context.Background(), pngData, ImageUpscaleOptions{})
	require.ErrorContains(t, err, "invalid_dimensions")
	for _, format := range []string{"png", "jpeg", "webp"} {
		_, err := inspectImageUpscaleBytes(originalUpscaleFixture(t, format, 8, 4), 16, "input")
		require.Error(t, err, format)
	}
	require.Zero(t, calls.Load())
}

// malformedOriginalUpscalePayload keeps a readable image header while removing
// or corrupting compressed pixels, including valid PNG CRCs and RIFF lengths.
func malformedOriginalUpscalePayload(t *testing.T, format string, truncated bool) []byte {
	t.Helper()
	data := append([]byte{}, originalUpscaleFixture(t, format, 16, 8)...)
	switch format {
	case "png":
		if truncated {
			return data[:33]
		} // Signature and complete IHDR.
		for off := 8; off+12 <= len(data); {
			n := int(binary.BigEndian.Uint32(data[off : off+4]))
			if string(data[off+4:off+8]) == "IDAT" {
				for i := off + 8; i < off+8+n; i++ {
					data[i] = 0xff
				}
				binary.BigEndian.PutUint32(data[off+8+n:off+12+n], crc32.ChecksumIEEE(data[off+4:off+8+n]))
				return data
			}
			off += n + 12
		}
	case "jpeg":
		for off := 2; off+4 <= len(data); {
			require.Equal(t, byte(0xff), data[off])
			n := int(binary.BigEndian.Uint16(data[off+2 : off+4]))
			if data[off+1] == 0xda {
				start := off + 2 + n
				if truncated {
					return data[:start]
				}
				for i := start; i < len(data)-2; i++ {
					data[i] = 0xff
				}
				return data
			}
			off += 2 + n
		}
	case "webp":
		for off := 12; off+8 <= len(data); {
			n := int(binary.LittleEndian.Uint32(data[off+4 : off+8]))
			kind := string(data[off : off+4])
			if kind == "VP8 " || kind == "VP8L" {
				headerSize := 10
				if kind == "VP8L" {
					headerSize = 5
				}
				if truncated {
					data = data[:off+8+headerSize]
					if headerSize%2 != 0 {
						data = append(data, 0)
					}
					binary.LittleEndian.PutUint32(data[off+4:off+8], uint32(headerSize))
					binary.LittleEndian.PutUint32(data[4:8], uint32(len(data)-8))
					return data
				}
				for i := off + 8 + headerSize; i < off+8+n; i++ {
					data[i] = 0xff
				}
				return data
			}
			off += 8 + n + (n & 1)
		}
	}
	t.Fatalf("missing pixel payload in %s fixture", format)
	return nil
}

func TestImageUpscaleBytesRejectsIncompletePayload(t *testing.T) {
	for _, format := range []string{"png", "jpeg", "webp"} {
		for _, truncated := range []bool{true, false} {
			t.Run(format+"/truncated="+strconv.FormatBool(truncated), func(t *testing.T) {
				malformed := malformedOriginalUpscalePayload(t, format, truncated)
				config, decodedFormat, err := image.DecodeConfig(bytes.NewReader(malformed))
				require.NoError(t, err, "fixture must pass header-only validation")
				require.Equal(t, format, decodedFormat)
				require.Equal(t, 16, config.Width)
				var calls atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					w.Header().Set("Content-Type", "image/"+format)
					_, _ = w.Write(malformed)
				}))
				defer server.Close()
				svc, _ := newUpscaleFixture(t, server.URL)
				options := ImageUpscaleOptions{Size: "auto", OutputFormat: format}
				_, err = svc.UpscaleBytes(context.Background(), malformed, options)
				require.ErrorContains(t, err, "input_decode")
				require.Zero(t, calls.Load())
				validInput := originalUpscaleFixture(t, format, 8, 4)
				_, err = svc.UpscaleBytes(context.Background(), validInput, options)
				require.ErrorContains(t, err, "response_decode")
				require.EqualValues(t, 1, calls.Load())
			})
		}
	}
}

func TestImageUpscaleBytesTimeout(t *testing.T) {
	input := originalUpscaleFixture(t, "png", 8, 4)
	entered := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(entered); <-release }))
	defer server.Close()
	defer close(release)
	svc, _ := newUpscaleFixture(t, server.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, err := svc.UpscaleBytes(ctx, input, ImageUpscaleOptions{Size: "auto"})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	select {
	case <-entered:
	default:
		t.Fatal("request did not reach mock server")
	}
}
