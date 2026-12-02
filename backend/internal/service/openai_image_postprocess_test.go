package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOpenAIImageTextRestoreDispatch(t *testing.T) {
	for _, tc := range []struct {
		name, status string
		original     bool
		wantOriginal bool
	}{
		{name: "normal completed", status: "completed"},
		{name: "original skipped", original: true, status: "skipped"},
		{name: "invalid restoration status uses original", status: "off", wantOriginal: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := postprocessFixture(t, 16, 16)
			output := upscaleWebP(t, 16, 16)
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if postprocessLegacyProbe(w, r) {
					return
				}
				calls.Add(1)
				require.Equal(t, http.MethodPost, r.Method)
				require.Equal(t, "/v1/upscale", r.URL.Path)
				require.NoError(t, r.ParseMultipartForm(imageUpscaleMaxRequest))
				defer r.MultipartForm.RemoveAll()
				require.Equal(t, "auto", r.FormValue("text_restore"))
				require.Equal(t, "16x16", r.FormValue("size"))
				w.Header().Set("Content-Type", "image/webp")
				w.Header().Set("X-Text-Restore-Status", tc.status)
				rendered, skipped := "0", "0"
				if tc.status == "completed" {
					rendered = "1"
				} else if tc.status == "skipped" {
					skipped = "1"
				}
				w.Header().Set("X-Text-Restore-Rendered", rendered)
				w.Header().Set("X-Text-Restore-Skipped", skipped)
				_, _ = w.Write(output)
			}))
			defer server.Close()
			upscale, _ := newUpscaleFixture(t, server.URL)
			task := &OpenAIImageTask{Size: "16x16", OutputFormat: "png"}
			headers := http.Header{"X-Image-Upscale": {"true"}, "X-Image-Upscale-Text-Restore": {"auto"}, "X-Image-Upscale-Original": {strconv.FormatBool(tc.original)}}
			require.NoError(t, task.SetOpenAIImageUpscalePolicyHeaders(nil, headers))
			require.NoError(t, (&OpenAIGatewayService{imageUpscaleService: upscale}).prepareOpenAIImagePostProcessor(context.Background(), nil, task))
			defer task.imagePostProcessor.Cancel()
			for range 2 {
				result := task.imagePostProcessor.Process(original)
				if tc.wantOriginal {
					require.Equal(t, original.B64JSON, result.B64JSON)
				} else {
					require.NotEqual(t, original.B64JSON, result.B64JSON)
					if tc.original {
						require.Equal(t, base64.StdEncoding.EncodeToString(output), result.B64JSON)
					}
				}
			}
			// A same-size image still dispatches, and terminal aliases reuse its decision.
			require.EqualValues(t, 1, calls.Load())
		})
	}
}

func runOpenAIImageTextRestoreSatisfiedTarget(t *testing.T, width, height int, target, generation string) {
	t.Helper()
	original := postprocessFixture(t, width, height)
	output := upscaleWebP(t, width, height)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if postprocessLegacyProbe(w, r) {
			return
		}
		calls.Add(1)
		require.Equal(t, http.MethodPost, r.Method)
		require.NoError(t, r.ParseMultipartForm(imageUpscaleMaxRequest))
		defer r.MultipartForm.RemoveAll()
		require.Equal(t, "auto", r.FormValue("text_restore"))
		require.Equal(t, target, r.FormValue("size"))
		file, _, err := r.FormFile("image")
		require.NoError(t, err)
		defer file.Close()
		config, format, err := image.DecodeConfig(file)
		require.NoError(t, err)
		require.Equal(t, "webp", format)
		require.Equal(t, width, config.Width)
		require.Equal(t, height, config.Height)
		w.Header().Set("Content-Type", "image/webp")
		w.Header().Set("X-Text-Restore-Status", "skipped")
		_, _ = w.Write(output)
	}))
	defer server.Close()
	upscale, _ := newUpscaleFixture(t, server.URL)
	task := &OpenAIImageTask{Size: generation, OutputFormat: "png"}
	require.NoError(t, task.SetOpenAIImageUpscalePolicyHeaders(nil, http.Header{"X-Image-Upscale": {"true"}, "X-Image-Upscale-Text-Restore": {"auto"}, "X-Image-Upscale-Size": {target}}))
	require.False(t, task.imageUpscaleOriginal)
	require.NoError(t, (&OpenAIGatewayService{imageUpscaleService: upscale}).prepareOpenAIImagePostProcessor(context.Background(), nil, task))
	defer task.imagePostProcessor.Cancel()
	result := task.imagePostProcessor.Process(original)
	require.NotEqual(t, original.B64JSON, result.B64JSON)
	decoded, format := postprocessDecode(t, result)
	require.Equal(t, "png", format)
	require.Equal(t, "image/png", result.MIMEType)
	require.Equal(t, width, decoded.Bounds().Dx())
	require.Equal(t, height, decoded.Bounds().Dy())
	require.EqualValues(t, 1, calls.Load())
}

func TestOpenAIImageTextRestoreOrchestratorFallbackKeepsUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	original := postprocessFixture(t, 8, 8)
	for _, tc := range []struct {
		name, size    string
		protocol      OpenAIImageProtocol
		probeNotReady bool
	}{
		{name: "images", size: "8x8", protocol: OpenAIImageProtocolImages},
		{name: "responses", size: "8x8", protocol: OpenAIImageProtocolResponses},
		{name: "default_size", protocol: OpenAIImageProtocolImages},
		{name: "images probe unavailable", size: "8x8", protocol: OpenAIImageProtocolImages, probeNotReady: true},
		{name: "responses probe unavailable", size: "8x8", protocol: OpenAIImageProtocolResponses, probeNotReady: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			protocol := tc.protocol
			var calls, probes atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && r.URL.Path == "/readyz" {
					probes.Add(1)
					if tc.probeNotReady {
						_, _ = io.WriteString(w, `{"ready":false}`)
						return
					}
				}
				if postprocessLegacyProbe(w, r) {
					return
				}
				calls.Add(1)
				require.Equal(t, http.MethodPost, r.Method)
				if tc.size == "" {
					require.NoError(t, r.ParseMultipartForm(imageUpscaleMaxRequest))
					defer r.MultipartForm.RemoveAll()
					require.Equal(t, "auto", r.FormValue("size"))
					require.Equal(t, "auto", r.FormValue("text_restore"))
				}
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"detail":"text restoration unavailable"}`))
			}))
			defer server.Close()
			upscale, _ := newUpscaleFixture(t, server.URL)
			response := `{"data":[{"b64_json":"` + original.B64JSON + `","output_format":"png"}],"usage":{"input_tokens":11,"output_tokens":22}}`
			upstream := &httpUpstreamRecorder{resp: &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(response))}}
			gateway := &OpenAIGatewayService{httpUpstream: upstream, imageUpscaleService: upscale}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
			c.Request.Header.Set("X-Image-Upscale", "true")
			c.Request.Header.Set("X-Image-Upscale-Text-Restore", "auto")
			c.Request.Header.Set("X-Image-Upscale-Original", strconv.FormatBool(protocol == OpenAIImageProtocolResponses))
			task := &OpenAIImageTask{Downstream: protocol, Model: "gpt-image-2", Prompt: "cat", Endpoint: openAIImagesGenerationsEndpoint, N: 1, Size: tc.size}
			require.NoError(t, task.SetOpenAIImageUpscalePolicyHeaders(nil, c.Request.Header))
			result, err := gateway.ForwardOpenAIImageByRoute(context.Background(), c, testOpenAIImageImagesAPIKeyAccount(nil), task, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolImages, Downstream: protocol}, "")
			require.NoError(t, err)
			require.NotNil(t, result)
			require.Equal(t, 22, result.Usage.OutputTokens)
			require.Equal(t, 1, result.ImageCount)
			require.Len(t, upstream.requests, 1)
			require.EqualValues(t, 1, probes.Load())
			if tc.probeNotReady {
				require.Zero(t, calls.Load())
			} else {
				require.EqualValues(t, 1, calls.Load())
			}
			require.Equal(t, http.StatusOK, recorder.Code)
			require.Contains(t, recorder.Body.String(), original.B64JSON)
			for key := range upstream.lastReq.Header {
				require.False(t, IsOpenAIImageUpscaleHeader(key))
			}
		})
	}
}

func TestOpenAIImageOriginalTransferBytesAndPreview(t *testing.T) {
	for _, format := range []string{"png", "jpeg", "webp"} {
		t.Run(format, func(t *testing.T) {
			original := postprocessFixture(t, 16, 16)
			input, err := base64.StdEncoding.DecodeString(original.B64JSON)
			require.NoError(t, err)
			zero := 0
			output, err := encodeOpenAIProcessedImage(image.NewNRGBA(image.Rect(0, 0, 16, 16)), format, &zero)
			require.NoError(t, err)
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if postprocessLegacyProbe(w, r) {
					return
				}
				calls.Add(1)
				require.NoError(t, r.ParseMultipartForm(1<<20))
				defer r.MultipartForm.RemoveAll()
				require.Equal(t, map[string][]string{"size": {"16x16"}, "quality": {"auto"}, "output_format": {format}, "output_compression": {"0"}, "background": {"auto"}}, r.MultipartForm.Value)
				f, _, err := r.FormFile("image")
				require.NoError(t, err)
				defer f.Close()
				got, err := io.ReadAll(f)
				require.NoError(t, err)
				require.Equal(t, input, got)
				w.Header().Set("Content-Type", "image/"+format)
				_, _ = w.Write(output)
			}))
			defer server.Close()
			upscale, _ := newUpscaleFixture(t, server.URL)
			task := &OpenAIImageTask{Size: "16x16", OutputFormat: "png"}
			require.NoError(t, task.SetOpenAIImageUpscalePolicy(nil, "true"))
			require.NoError(t, task.SetOpenAIImageUpscaleOptions(true, ImageUpscaleOptions{OutputFormat: format, OutputCompression: &zero}, true))
			cloned := cloneOpenAIImageTask(task)
			require.True(t, cloned.imageUpscaleOriginal)
			require.Equal(t, 0, *cloned.imageUpscaleOptions.OutputCompression)
			require.NotSame(t, task.imageUpscaleOptions.OutputCompression, cloned.imageUpscaleOptions.OutputCompression)
			(&OpenAIGatewayService{imageUpscaleService: upscale}).prepareOpenAIImagePostProcessor(context.Background(), nil, cloned)
			defer cloned.imagePostProcessor.Cancel()
			for i := 0; i < 2; i++ {
				previewCount := 0
				result := cloned.imagePostProcessor.ProcessWithPreview(original, func(preview OpenAIImageArtifact) {
					previewCount++
					require.Equal(t, original.B64JSON, preview.B64JSON)
				})
				require.Equal(t, 1, previewCount)
				got, err := base64.StdEncoding.DecodeString(result.B64JSON)
				require.NoError(t, err)
				require.Equal(t, output, got)
				require.Equal(t, "image/"+format, result.MIMEType)
				require.Equal(t, format, result.OutputFormat)
				require.Equal(t, original.Width, result.Width)
				require.Equal(t, original.Height, result.Height)
				mime, err := resolveOpenAIChatImageObjectStorageContentType(cloned, &result, "", got)
				require.NoError(t, err)
				require.Equal(t, result.MIMEType, mime)
			}
			require.Equal(t, int32(1), calls.Load())
		})
	}
}

func TestOpenAIImageOriginalOrchestratorStorageBytes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	original := postprocessFixture(t, 8, 8)
	output := upscaleWebP(t, 8, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if postprocessLegacyProbe(w, r) {
			return
		}
		require.NoError(t, r.ParseMultipartForm(1<<20))
		defer r.MultipartForm.RemoveAll()
		require.Equal(t, "RealESRNet_x4plus", r.FormValue("model"))
		f, _, err := r.FormFile("image")
		require.NoError(t, err)
		defer f.Close()
		data, err := io.ReadAll(f)
		require.NoError(t, err)
		require.Equal(t, original.B64JSON, base64.StdEncoding.EncodeToString(data))
		w.Header().Set("Content-Type", "image/webp")
		_, _ = w.Write(output)
	}))
	defer server.Close()
	upscale, _ := newUpscaleFixture(t, server.URL)
	for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		response := `{"data":[{"b64_json":"` + original.B64JSON + `","output_format":"png"}],"usage":{"input_tokens":11,"output_tokens":22}}`
		upstream := &httpUpstreamRecorder{resp: &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(response))}}
		storage := &postprocessStorage{}
		gateway := &OpenAIGatewayService{httpUpstream: upstream, openAIChatImageObjectStorage: storage, imageUpscaleService: upscale}
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
		c.Request.Header.Set("x-image-upscale", "true")
		c.Request.Header.Set("x-image-upscale-original", "true")
		c.Request.Header.Set("x-image-upscale-model", "RealESRNet_x4plus")
		task := &OpenAIImageTask{Downstream: downstream, Model: "gpt-image-2", Prompt: "cat", Endpoint: openAIImagesGenerationsEndpoint, N: 1, Size: "8x8", ResponseFormat: "url"}
		require.NoError(t, task.SetOpenAIImageUpscalePolicyHeaders(nil, c.Request.Header))
		result, err := gateway.ForwardOpenAIImageByRoute(context.Background(), c, testOpenAIImageImagesAPIKeyAccount(nil), task, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolImages, Downstream: downstream}, "")
		require.NoError(t, err)
		require.Equal(t, 22, result.Usage.OutputTokens)
		require.Len(t, storage.seen, 1)
		require.Equal(t, base64.StdEncoding.EncodeToString(output), storage.seen[0].B64JSON)
		require.Equal(t, "image/webp", storage.seen[0].MIMEType)
		require.Equal(t, "webp", storage.seen[0].OutputFormat)
		for key := range upstream.lastReq.Header {
			require.False(t, IsOpenAIImageUpscaleHeader(key))
		}
	}
}

func TestOpenAIImageOriginalAutomaticTarget(t *testing.T) {
	task := &OpenAIImageTask{Size: "auto"}
	require.NoError(t, task.SetOpenAIImageUpscalePolicyHeaders(nil, http.Header{"x-image-upscale": {"true"}, "x-image-upscale-original": {"true"}}))
	(&OpenAIGatewayService{}).prepareOpenAIImagePostProcessor(context.Background(), nil, task)
	require.NotNil(t, task.imagePostProcessor)
	defer task.imagePostProcessor.Cancel()
	require.Equal(t, "auto", task.imagePostProcessor.targetSize)
	require.Equal(t, "webp", task.imageUpscaleOptions.OutputFormat)
	require.Equal(t, 90, *task.imageUpscaleOptions.OutputCompression)
	require.Equal(t, "auto", task.imageUpscaleOptions.Background)
	require.Equal(t, "auto", task.imageUpscaleQuality)
}

func TestOpenAIImageOriginalHeadersStrictAndIndependent(t *testing.T) {
	for _, header := range []string{"x-image-upscale", "x-image-upscale-model", "x-image-upscale-original", "x-image-upscale-size", "x-image-upscale-quality", "x-image-upscale-output-format", "x-image-upscale-output-compression", "x-image-upscale-background", "x-image-upscale-text-restore"} {
		for _, values := range [][]string{{}, {""}, {" "}, {"true", "true"}, {"true,true"}, {"UPPER"}} {
			t.Run(header+strings.Join(values, "/"), func(t *testing.T) {
				task := &OpenAIImageTask{}
				require.Error(t, task.SetOpenAIImageUpscalePolicyHeaders(nil, http.Header{header: values}))
			})
		}
	}
	for _, headers := range []http.Header{
		{"x-image-upscale-original": {"true"}, "X-Image-Upscale-Original": {"true"}},
		{"x-image-upscale-output-format": {"webp"}},
		{"x-image-upscale-original": {"true"}, "x-image-upscale-output-format": {"jpeg"}, "x-image-upscale-background": {"transparent"}},
		{"x-image-upscale-original": {"true"}, "x-image-upscale-output-compression": {"101"}},
	} {
		require.Error(t, (&OpenAIImageTask{}).SetOpenAIImageUpscalePolicyHeaders(nil, headers))
	}
	group := int64(7)
	gateway := &OpenAIGatewayService{imageUpscaleService: &ImageUpscaleService{repo: postprocessSettingsRepo{value: `{"enabled_group_ids":[7]}`}}}
	for _, enabled := range []bool{false, true} {
		for _, disabled := range []bool{false, true} {
			headers := http.Header{"x-image-upscale-original": {"true"}, "x-image-upscale-size": {"16x16"}, "x-image-upscale-quality": {"high"}, "x-image-upscale-output-compression": {"0"}}
			if disabled {
				headers.Set("x-image-upscale", "false")
			}
			task := &OpenAIImageTask{Size: "auto"}
			var id *int64
			if enabled {
				id = &group
			}
			require.NoError(t, task.SetOpenAIImageUpscalePolicyHeaders(id, headers))
			gateway.prepareOpenAIImagePostProcessor(context.Background(), nil, task)
			require.Equal(t, enabled && !disabled, task.imagePostProcessor != nil)
			task.imagePostProcessor.Cancel()
		}
	}
}

type postprocessStorage struct{ seen []OpenAIImageArtifact }

func (m *postprocessStorage) MaterializeChatImages(_ context.Context, _ *OpenAIImageTask, result *OpenAIImageResult) error {
	m.seen = append(m.seen, result.Images...)
	for i := range result.Images {
		result.Images[i].PublicURL = "https://storage.test/final.png"
	}
	return nil
}

func TestOpenAIImagePostprocessOrchestratorStorageAndUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	original := postprocessFixture(t, 16, 16)
	for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		for _, target := range []string{"8x8", "32x32"} {
			t.Run(string(downstream)+target, func(t *testing.T) {
				response := `{"data":[{"b64_json":"` + original.B64JSON + `","output_format":"png"}],"usage":{"input_tokens":11,"output_tokens":22,"output_tokens_details":{"image_tokens":7}}}`
				upstream := &httpUpstreamRecorder{resp: &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(response))}}
				storage := &postprocessStorage{}
				s := &OpenAIGatewayService{httpUpstream: upstream, openAIChatImageObjectStorage: storage}
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
				c.Request.Header.Set("x-image-upscale", "true")
				c.Request.Header["x-ImAgE-uPsCaLe-QuAlItY"] = []string{"high"}
				for _, key := range []string{"x-image-upscale-model", "x-image-upscale-original", "x-image-upscale-output-format", "x-image-upscale-output-compression", "x-image-upscale-background", "x-image-upscale-size"} {
					c.Request.Header[key] = []string{"internal-policy"}
				}
				task := &OpenAIImageTask{Downstream: downstream, Model: "gpt-image-2", Prompt: "cat", Endpoint: openAIImagesGenerationsEndpoint, N: 1, Size: "1024x1024", originalSize: &target, ResponseFormat: "url"}
				require.NoError(t, task.SetOpenAIImageUpscalePolicy(nil, "true"))
				require.NoError(t, task.SetOpenAIImageUpscaleOptions(false, ImageUpscaleOptions{Model: "RealESRNet_x4plus"}, false))
				result, err := s.ForwardOpenAIImageByRoute(context.Background(), c, testOpenAIImageImagesAPIKeyAccount(nil), task, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolImages, Downstream: downstream}, "")
				require.NoError(t, err)
				require.NotNil(t, result)
				require.Len(t, storage.seen, 1)
				img, _ := postprocessDecode(t, storage.seen[0])
				expected := 8
				if target == "32x32" {
					expected = 16
					require.Equal(t, original.B64JSON, storage.seen[0].B64JSON)
				}
				require.Equal(t, expected, img.Bounds().Dx())
				require.Equal(t, 11, result.Usage.InputTokens)
				require.Equal(t, 22, result.Usage.OutputTokens)
				require.Equal(t, 7, result.Usage.ImageOutputTokens)
				require.False(t, result.UpstreamError)
				require.False(t, result.BillableFailure)
				require.Contains(t, rec.Body.String(), "https://storage.test/final.png")
				require.Equal(t, "true", c.GetHeader("x-image-upscale"))
				require.NotNil(t, upstream.lastReq)
				require.Empty(t, upstream.lastReq.Header.Get("x-image-upscale"))
				for key := range upstream.lastReq.Header {
					require.False(t, IsOpenAIImageUpscaleHeader(key), key)
				}
				require.Equal(t, []string{"high"}, c.Request.Header["x-ImAgE-uPsCaLe-QuAlItY"])
				require.Len(t, upstream.requests, 1, "postprocessing never retries generation")
				if downstream == OpenAIImageProtocolImages {
					require.Equal(t, "https://storage.test/final.png", gjson.Get(rec.Body.String(), "data.0.url").String())
				}
			})
		}
	}
}

type postprocessSettingsRepo struct {
	SettingRepository
	value string
}

func (r postprocessSettingsRepo) GetValue(context.Context, string) (string, error) {
	return r.value, nil
}

func TestOpenAIImageUpscaleRequestPolicy(t *testing.T) {
	group, other := int64(7), int64(8)
	s := &OpenAIGatewayService{imageUpscaleService: &ImageUpscaleService{repo: postprocessSettingsRepo{value: `{"enabled_group_ids":[7]}`}}}
	for _, tc := range []struct {
		name, header, size string
		group              *int64
		enabled            bool
	}{
		{"group", "", "8x8", &group, true}, {"different group", "", "8x8", &other, false},
		{"true override", "true", "8x8", &other, true}, {"false override", "false", "8x8", &group, false},
		{"invalid switch", "yes", "8x8", &group, false}, {"uppercase invalid", "TRUE", "8x8", &other, false},
		{"auto", "true", "auto", &group, false}, {"missing size", "true", "", &group, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := &OpenAIImageTask{Size: tc.size}
			err := task.SetOpenAIImageUpscalePolicy(tc.group, tc.header)
			if tc.header == "yes" || tc.header == "TRUE" {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			s.prepareOpenAIImagePostProcessor(context.Background(), nil, task)
			require.Equal(t, tc.enabled, task.imagePostProcessor != nil)
			cloned := cloneOpenAIImageTask(task)
			require.Equal(t, task.imageUpscaleGroupID, cloned.imageUpscaleGroupID)
			require.Equal(t, task.imageUpscaleOverride, cloned.imageUpscaleOverride)
			require.Same(t, task.imagePostProcessor, cloned.imagePostProcessor)
		})
	}
	task := &OpenAIImageTask{Size: "8x8"}
	task.SetOpenAIImageUpscalePolicy(&group, "")
	task.SetOpenAIImageUpscalePolicy(&other, "")
	s.prepareOpenAIImagePostProcessor(context.Background(), nil, task)
	require.Nil(t, task.imagePostProcessor)
}

func TestImageUpscaleOptionNormalization(t *testing.T) {
	for _, quality := range []string{"", "auto", "low", "medium", "high"} {
		got, err := NormalizeImageUpscaleQuality(quality)
		require.NoError(t, err)
		if quality == "" {
			quality = "auto"
		}
		require.Equal(t, quality, got)
	}
	for _, quality := range []string{"max", "xhigh", "HIGH", "90"} {
		_, err := NormalizeImageUpscaleQuality(quality)
		require.Error(t, err)
	}
	for input, want := range map[string]string{"": "", "auto": "auto", "1024*1024": "1024x1024", "1024x1024": "1024x1024", "1*4096": "1x4096"} {
		got, err := NormalizeImageUpscaleSize(input)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	for _, size := range []string{"0x1", "4097x1", "1x4097", "-1x1", "1xx1", "1024", "Auto"} {
		_, err := NormalizeImageUpscaleSize(size)
		require.Error(t, err)
	}
}

func TestOpenAIImageUpscaleQualityPolicy(t *testing.T) {
	for _, header := range []string{"", "true", "false"} {
		for _, quality := range []string{"", "auto", "low", "medium", "high"} {
			task := &OpenAIImageTask{Size: "8x8", imageUpscaleSize: "4x4"}
			require.NoError(t, task.SetOpenAIImageUpscalePolicy(nil, header, quality))
			s := &OpenAIGatewayService{}
			s.prepareOpenAIImagePostProcessor(context.Background(), nil, task)
			require.Equal(t, header == "true", task.imagePostProcessor != nil)
			want := quality
			if want == "" {
				want = "auto"
			}
			require.Equal(t, want, task.imageUpscaleQuality)
			cloned := cloneOpenAIImageTask(task)
			require.Equal(t, task.imageUpscaleQuality, cloned.imageUpscaleQuality)
			require.Equal(t, task.imageUpscaleSize, cloned.imageUpscaleSize)
			if task.imagePostProcessor != nil {
				task.imagePostProcessor.Cancel()
			}
		}
	}
	task := &OpenAIImageTask{}
	require.Error(t, task.SetOpenAIImageUpscalePolicy(nil, "true", "max"))
}

func TestOpenAIImageUpscaleQualityDispatch(t *testing.T) {
	for _, quality := range []string{"auto", "low", "medium", "high"} {
		t.Run(quality, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if postprocessLegacyProbe(w, r) {
					return
				}
				require.NoError(t, r.ParseMultipartForm(1<<20))
				require.Equal(t, map[string][]string{"size": {"32x32"}, "quality": {quality}, "output_format": {"webp"}, "output_compression": {"90"}, "background": {"auto"}}, r.MultipartForm.Value)
				require.Len(t, r.MultipartForm.File, 1)
				require.Len(t, r.MultipartForm.File["image"], 1)
				w.Header().Set("Content-Type", "image/webp")
				_, _ = w.Write(upscaleWebP(t, 32, 32))
			}))
			defer server.Close()
			upscale, _ := newUpscaleFixture(t, server.URL)
			s := &OpenAIGatewayService{imageUpscaleService: upscale}
			task := &OpenAIImageTask{Size: "auto", imageUpscaleSize: "32*32"}
			require.NoError(t, task.SetOpenAIImageUpscalePolicy(nil, "true", quality))
			s.prepareOpenAIImagePostProcessor(context.Background(), nil, task)
			require.NotNil(t, task.imagePostProcessor)
			defer task.imagePostProcessor.Cancel()
			result := task.imagePostProcessor.Process(postprocessFixture(t, 16, 16))
			img, _ := postprocessDecode(t, result)
			require.Equal(t, image.Pt(32, 32), img.Bounds().Size())
			require.Equal(t, "auto", task.Size)
		})
	}
}

func TestOpenAIImageUpscaleModelDispatch(t *testing.T) {
	original := postprocessFixture(t, 16, 8)
	input, err := base64.StdEncoding.DecodeString(original.B64JSON)
	require.NoError(t, err)
	output := upscaleWebP(t, 32, 16)
	for _, originalMode := range []bool{false, true} {
		for _, model := range []string{"", "auto", "realesr-general-x4v3", "RealESRGAN_x2plus", "RealESRGAN_x4plus", "RealESRNet_x4plus"} {
			t.Run(model+"/original="+strconv.FormatBool(originalMode), func(t *testing.T) {
				var calls atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if postprocessLegacyProbe(w, r) {
						return
					}
					calls.Add(1)
					require.NoError(t, r.ParseMultipartForm(1<<20))
					defer r.MultipartForm.RemoveAll()
					expected := map[string][]string{"size": {"auto"}, "quality": {"medium"}, "output_format": {"webp"}, "output_compression": {"90"}, "background": {"auto"}}
					if model != "" {
						expected["model"] = []string{model}
					}
					require.Equal(t, expected, r.MultipartForm.Value)
					file, header, err := r.FormFile("image")
					require.NoError(t, err)
					defer file.Close()
					data, err := io.ReadAll(file)
					require.NoError(t, err)
					if originalMode {
						require.Equal(t, "image/png", header.Header.Get("Content-Type"))
						require.Equal(t, input, data)
					} else {
						require.Equal(t, "image/webp", header.Header.Get("Content-Type"))
						cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
						require.NoError(t, err)
						require.Equal(t, "webp", format)
						require.Equal(t, 16, cfg.Width)
						require.Equal(t, 8, cfg.Height)
					}
					w.Header().Set("Content-Type", "image/webp")
					_, _ = w.Write(output)
				}))
				defer server.Close()
				upscale, _ := newUpscaleFixture(t, server.URL)
				task := &OpenAIImageTask{Model: "gpt-image-2", Size: "auto", Quality: "high", OutputFormat: "png"}
				headers := http.Header{"X-Image-Upscale": {"true"}, "X-Image-Upscale-Size": {"auto"}, "X-Image-Upscale-Quality": {"medium"}, "X-Image-Upscale-Original": {strconv.FormatBool(originalMode)}}
				if model != "" {
					headers.Set("x-image-upscale-model", model)
				}
				require.NoError(t, task.SetOpenAIImageUpscalePolicyHeaders(nil, headers))
				cloned := cloneOpenAIImageTask(task)
				require.Equal(t, model, cloned.imageUpscaleOptions.Model)
				(&OpenAIGatewayService{imageUpscaleService: upscale}).prepareOpenAIImagePostProcessor(context.Background(), nil, cloned)
				require.NotNil(t, cloned.imagePostProcessor)
				defer cloned.imagePostProcessor.Cancel()
				result := cloned.imagePostProcessor.Process(original)
				img, format := postprocessDecode(t, result)
				require.Equal(t, image.Pt(32, 16), img.Bounds().Size())
				if originalMode {
					require.Equal(t, "webp", format)
					require.Equal(t, base64.StdEncoding.EncodeToString(output), result.B64JSON)
				} else {
					require.Equal(t, "png", format)
				}
				require.Equal(t, original.Width, result.Width)
				require.Equal(t, original.Height, result.Height)
				require.Equal(t, "gpt-image-2", cloned.Model)
				require.Equal(t, "auto", cloned.Size)
				require.Equal(t, "high", cloned.Quality)
				require.EqualValues(t, 1, calls.Load())
			})
		}
	}
}

func TestOpenAIImageUpscaleModelPolicyAndRebinding(t *testing.T) {
	group, other := int64(7), int64(8)
	gateway := &OpenAIGatewayService{imageUpscaleService: &ImageUpscaleService{repo: postprocessSettingsRepo{value: `{"enabled_group_ids":[7]}`}}}
	for _, model := range []string{"auto", "realesr-general-x4v3", "RealESRGAN_x2plus", "RealESRGAN_x4plus", "RealESRNet_x4plus"} {
		for _, override := range []string{"", "false", "true"} {
			headers := http.Header{"x-image-upscale-model": {model}}
			if override != "" {
				headers.Set("x-image-upscale", override)
			}
			task := &OpenAIImageTask{Size: "16x16"}
			require.NoError(t, task.SetOpenAIImageUpscalePolicyHeaders(&other, headers))
			gateway.prepareOpenAIImagePostProcessor(context.Background(), nil, task)
			require.Equal(t, override == "true", task.imagePostProcessor != nil)
			task.imagePostProcessor.Cancel()
			require.NoError(t, task.SetOpenAIImageUpscalePolicyHeaders(&group, headers))
			cloned := cloneOpenAIImageTask(task)
			require.Equal(t, model, cloned.imageUpscaleOptions.Model)
			require.Equal(t, &group, cloned.imageUpscaleGroupID)
			gateway.prepareOpenAIImagePostProcessor(context.Background(), nil, cloned)
			require.Equal(t, override != "false", cloned.imagePostProcessor != nil)
			cloned.imagePostProcessor.Cancel()
		}
	}
}

func TestOpenAIImageUpscaleIndependentHeaders(t *testing.T) {
	group, other := int64(7), int64(8)
	s := &OpenAIGatewayService{imageUpscaleService: &ImageUpscaleService{repo: postprocessSettingsRepo{value: `{"enabled_group_ids":[7]}`}}}
	for _, tc := range []struct {
		name, toggle, quality, target, generation string
		group                                     *int64
		wantSize                                  string
		enabled, invalid                          bool
	}{
		{name: "size only", target: "4096*4096", generation: "1024x1024", wantSize: "4096x4096"},
		{name: "quality only", quality: "high", generation: "1024x1024"},
		{name: "true defaults", toggle: "true", generation: "1024x1024", enabled: true},
		{name: "false wins", toggle: "false", quality: "high", target: "4096x4096", generation: "1024x1024", group: &group, wantSize: "4096x4096"},
		{name: "unlisted group", quality: "low", target: "2048x2048", generation: "1024x1024", group: &other, wantSize: "2048x2048"},
		{name: "generation auto independent target", toggle: "true", target: "2048x2048", generation: "auto", wantSize: "2048x2048", enabled: true},
		{name: "explicit target auto", toggle: "true", target: "auto", generation: "1024x1024", group: &group, wantSize: "auto", enabled: true},
		{name: "quality only generation auto", quality: "high", generation: "auto"},
		{name: "whitespace parameters", quality: " ", target: "\t", generation: "1024x1024"},
		{name: "group default", generation: "1024x1024", group: &group, enabled: true},
		{name: "invalid width", target: "4097x1024", invalid: true},
		{name: "invalid dimensions", target: "cat", invalid: true},
		{name: "invalid quality", quality: "max", invalid: true},
		{name: "false invalid quality", toggle: "false", quality: "max", invalid: true},
		{name: "false invalid dimensions", toggle: "false", target: "0x1", invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := &OpenAIImageTask{Size: tc.generation, Quality: "medium"}
			err := task.SetOpenAIImageUpscalePolicy(tc.group, tc.toggle, tc.quality, tc.target)
			if tc.invalid {
				require.Error(t, err)
				require.Nil(t, task.imageUpscaleOverride)
				return
			}
			require.NoError(t, err)
			s.prepareOpenAIImagePostProcessor(context.Background(), nil, task)
			require.Equal(t, tc.enabled, task.imagePostProcessor != nil)
			defer task.imagePostProcessor.Cancel()
			require.Equal(t, tc.generation, task.Size)
			require.Equal(t, "medium", task.Quality)
			require.Equal(t, tc.wantSize, task.imageUpscaleSize)
			cloned := cloneOpenAIImageTask(task)
			require.Equal(t, task.imageUpscaleSize, cloned.imageUpscaleSize)
			require.Equal(t, task.imageUpscaleQuality, cloned.imageUpscaleQuality)
			if tc.enabled {
				target := tc.wantSize
				if target == "" {
					target = tc.generation
				}
				w, h, ok := openAIImageUpscaleTarget(target)
				require.Equal(t, target != "auto", ok)
				require.Equal(t, w, task.imagePostProcessor.width)
				require.Equal(t, h, task.imagePostProcessor.height)
			}
		})
	}
	// Rebinding a request to another group retains explicit parameters, while
	// omission on a later binding clears the previous request override.
	task := &OpenAIImageTask{Size: "1024x1024"}
	require.NoError(t, task.SetOpenAIImageUpscalePolicy(&group, "", "high", "2048x2048"))
	require.NoError(t, task.SetOpenAIImageUpscalePolicy(&other, "", "high", "2048x2048"))
	s.prepareOpenAIImagePostProcessor(context.Background(), nil, task)
	require.Nil(t, task.imagePostProcessor)
	require.NoError(t, task.SetOpenAIImageUpscalePolicy(&other, "", "", ""))
	s.prepareOpenAIImagePostProcessor(context.Background(), nil, task)
	require.Nil(t, task.imagePostProcessor)
	require.Empty(t, task.imageUpscaleSize)
}

func TestOpenAIImageUpscaleHeadersActualDimensions(t *testing.T) {
	for _, tc := range []struct {
		name, generation, target string
		actual, want             int
	}{
		{"quality only auto", "auto", "", 16, 16},
		{"equal actual dimensions", "1024x1024", "16x16", 16, 16},
		{"larger actual dimensions", "1024x1024", "8x8", 16, 8},
		{"request smaller than actual", "8x8", "", 16, 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if postprocessLegacyProbe(w, r) {
					return
				}
				calls.Add(1)
				w.WriteHeader(http.StatusInternalServerError)
			}))
			defer server.Close()
			upscale, _ := newUpscaleFixture(t, server.URL)
			s := &OpenAIGatewayService{imageUpscaleService: upscale}
			task := &OpenAIImageTask{Size: tc.generation}
			require.NoError(t, task.SetOpenAIImageUpscalePolicy(nil, "true", "high", tc.target))
			s.prepareOpenAIImagePostProcessor(context.Background(), nil, task)
			defer task.imagePostProcessor.Cancel()
			original := postprocessFixture(t, tc.actual, tc.actual)
			// Metadata is not authoritative; decode the actual bytes for geometry.
			original.Width, original.Height = 1, 1
			output := task.imagePostProcessor.Process(original)
			img, _ := postprocessDecode(t, output)
			require.Equal(t, image.Pt(tc.want, tc.want), img.Bounds().Size())
			require.Zero(t, calls.Load())
			if tc.actual == tc.want {
				require.Equal(t, original, output)
			}
		})
	}
}

func runOpenAIImageUpscaleIndependentTargetOrchestrator(t *testing.T, sourceEdge, targetEdge int) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	generation := fmt.Sprintf("%dx%d", sourceEdge, sourceEdge)
	target := fmt.Sprintf("%dx%d", targetEdge, targetEdge)
	original := postprocessFixture(t, sourceEdge, sourceEdge)
	upscaled := upscaleWebP(t, targetEdge, targetEdge)
	for _, protocol := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		t.Run(string(protocol), func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if postprocessLegacyProbe(w, r) {
					return
				}
				calls.Add(1)
				require.NoError(t, r.ParseMultipartForm(1<<20))
				require.Equal(t, target, r.FormValue("size"))
				require.Equal(t, "auto", r.FormValue("quality"))
				w.Header().Set("Content-Type", "image/webp")
				_, _ = w.Write(upscaled)
			}))
			defer server.Close()
			upscale, _ := newUpscaleFixture(t, server.URL)
			response := `{"data":[{"b64_json":"` + original.B64JSON + `","output_format":"png"}]}`
			account := testOpenAIImageImagesAPIKeyAccount(nil)
			sizePath, qualityPath := "size", "quality"
			if protocol == OpenAIImageProtocolResponses {
				response = `{"id":"resp_upscale","object":"response","output":[{"type":"image_generation_call","result":"` + original.B64JSON + `","output_format":"png"}]}`
				account = testOpenAIImageResponsesAPIKeyAccount()
				sizePath, qualityPath = "tools.0.size", "tools.0.quality"
			}
			upstream := &httpUpstreamRecorder{resp: &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(response))}}
			storage := &postprocessStorage{}
			s := &OpenAIGatewayService{httpUpstream: upstream, imageUpscaleService: upscale, openAIChatImageObjectStorage: storage}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
			c.Request.Header.Set("x-image-upscale", "true")
			c.Request.Header.Set("x-image-upscale-quality", "auto")
			c.Request.Header.Set("x-image-upscale-size", fmt.Sprintf("%d*%d", targetEdge, targetEdge))
			task := &OpenAIImageTask{Downstream: protocol, Model: "gpt-image-2", Prompt: "cat", Endpoint: openAIImagesGenerationsEndpoint, N: 1, Size: generation, Quality: "medium", ResponseFormat: "url"}
			require.NoError(t, task.SetOpenAIImageUpscalePolicy(nil, c.GetHeader("x-image-upscale"), c.GetHeader("x-image-upscale-quality"), c.GetHeader("x-image-upscale-size")))
			_, err := s.ForwardOpenAIImageByRoute(context.Background(), c, account, task, OpenAIImageRoutePlan{Upstream: protocol, Downstream: protocol}, "")
			require.NoError(t, err)
			require.Len(t, upstream.requests, 1)
			require.Equal(t, generation, gjson.GetBytes(upstream.lastBody, sizePath).String())
			require.Equal(t, "medium", gjson.GetBytes(upstream.lastBody, qualityPath).String())
			require.Equal(t, int32(1), calls.Load())
			require.Len(t, storage.seen, 1)
			img, _ := postprocessDecode(t, storage.seen[0])
			require.Equal(t, image.Pt(targetEdge, targetEdge), img.Bounds().Size())
			for _, header := range []string{"x-image-upscale", "x-image-upscale-size", "x-image-upscale-quality"} {
				require.Empty(t, upstream.lastReq.Header.Get(header))
				require.NotEmpty(t, c.GetHeader(header))
			}
		})
	}
}

func TestOpenAIImageUpscalePreservesResponsesOriginalSize(t *testing.T) {
	for _, body := range []string{
		`{"model":"gpt-image-1","prompt":"test","size":"8x8"}`,
		`{"model":"gpt-image-1","prompt":"test","tools":[{"type":"image_generation","size":"8x8"}]}`,
		`{"model":"gpt-image-1","prompt":"test"}`,
	} {
		task, err := ParseOpenAIResponsesImageTask([]byte(body))
		require.NoError(t, err)
		original := task.Size
		task.Size = "1024x1024"
		require.Equal(t, original, task.imageInputSize())
		require.Equal(t, original, cloneOpenAIImageTask(task).imageInputSize())
	}
}

func postprocessFixture(t *testing.T, w, h int) OpenAIImageArtifact {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 200, A: 255})
		}
	}
	var data bytes.Buffer
	require.NoError(t, png.Encode(&data, img))
	return OpenAIImageArtifact{B64JSON: base64.StdEncoding.EncodeToString(data.Bytes()), MIMEType: "image/png", OutputFormat: "png", Width: w, Height: h, RevisedPrompt: "original"}
}
func postprocessDecode(t *testing.T, a OpenAIImageArtifact) (image.Image, string) {
	t.Helper()
	data, err := base64.StdEncoding.DecodeString(a.B64JSON)
	require.NoError(t, err)
	img, format, err := image.Decode(bytes.NewReader(data))
	require.NoError(t, err)
	return img, format
}
func postprocessor(w, h int) *openAIImagePostProcessor {
	return &openAIImagePostProcessor{ctx: context.Background(), width: w, height: h, cache: make(map[[32]byte]OpenAIImageArtifact)}
}

func TestOpenAIImagePostprocessLocalGeometryAndFormats(t *testing.T) {
	original := postprocessFixture(t, 16, 8)
	for _, format := range []string{"png", "jpeg", "webp"} {
		t.Run(format, func(t *testing.T) {
			p := postprocessor(8, 8)
			p.format = format
			p.upscale = func(context.Context, image.Image, int, int) (image.Image, error) {
				t.Fatal("local resize called dispatcher")
				return nil, nil
			}
			output := p.Process(original)
			img, actualFormat := postprocessDecode(t, output)
			require.Equal(t, format, actualFormat)
			require.Equal(t, image.Rect(0, 0, 8, 8), img.Bounds())
			_, _, _, alpha := img.At(0, 0).RGBA()
			if format == "jpeg" {
				r, g, b, _ := img.At(0, 0).RGBA()
				require.Greater(t, r, uint32(60000))
				require.Greater(t, g, uint32(60000))
				require.Greater(t, b, uint32(60000))
			} else {
				require.Zero(t, alpha)
			}
			require.Equal(t, 16, output.Width)
			require.Equal(t, 8, output.Height)
			require.Equal(t, "8x8", output.outputSize)
		})
	}
	p := postprocessor(16, 8)
	p.format = "jpeg"
	require.Equal(t, original, p.Process(original), "equal dimensions preserve bytes and format")
}

func TestOpenAIImagePostprocessDispatchOnceAndFallback(t *testing.T) {
	original := postprocessFixture(t, 8, 8)
	for _, failure := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "fallback"}[failure], func(t *testing.T) {
			p := postprocessor(16, 4)
			calls := 0
			p.upscale = func(ctx context.Context, src image.Image, w, h int) (image.Image, error) {
				calls++
				require.Equal(t, 16, w)
				require.Equal(t, 4, h)
				if failure {
					return nil, errors.New("unavailable")
				}
				return fitOpenAIImageCanvas(src, w, h), nil
			}
			var wg sync.WaitGroup
			outputs := make([]OpenAIImageArtifact, 5)
			for i := range outputs {
				wg.Add(1)
				go func(i int) { defer wg.Done(); outputs[i] = p.Process(original) }(i)
			}
			wg.Wait()
			require.Equal(t, 1, calls)
			for _, output := range outputs {
				require.Equal(t, outputs[0], output)
				if failure {
					require.Equal(t, original, output)
				} else {
					img, _ := postprocessDecode(t, output)
					require.Equal(t, image.Rect(0, 0, 16, 4), img.Bounds())
				}
			}
		})
	}
	p := postprocessor(16, 16)
	p.format = "invalid"
	p.upscale = func(context.Context, image.Image, int, int) (image.Image, error) {
		return image.NewNRGBA(image.Rect(0, 0, 16, 16)), nil
	}
	require.Equal(t, original, p.Process(original), "encoding failure retains entire original")
}

func TestOpenAIImagePostprocessURLAndCancellation(t *testing.T) {
	original := postprocessFixture(t, 16, 8)
	remote := original
	remote.B64JSON = ""
	remote.URL = "https://example.test/result.png?secret=private"
	p := postprocessor(8, 8)
	fetches := 0
	p.fetch = func(ctx context.Context, url string) (string, error) {
		fetches++
		require.Equal(t, remote.URL, url)
		return original.B64JSON, nil
	}
	output := p.Process(remote)
	require.Empty(t, output.URL)
	require.Empty(t, output.PublicURL)
	require.NotEmpty(t, output.B64JSON)
	require.Equal(t, output, p.Process(remote))
	require.Equal(t, 1, fetches)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p = postprocessor(32, 32)
	p.ctx = ctx
	p.upscale = func(context.Context, image.Image, int, int) (image.Image, error) {
		t.Fatal("cancelled request dispatched")
		return nil, nil
	}
	require.Equal(t, original, p.Process(original))
	p = postprocessor(8, 8)
	p.fetch = func(context.Context, string) (string, error) { return "", errors.New("download failed") }
	require.Equal(t, remote, p.Process(remote))
}
