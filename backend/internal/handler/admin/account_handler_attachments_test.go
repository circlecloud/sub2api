package admin

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAccountRequestGeminiImageOptions(t *testing.T) {
	var req TestAccountRequest
	require.NoError(t, json.Unmarshal([]byte(`{"gemini_aspect_ratio":"16:9","gemini_image_size":"2K","image_size":"2048x1024","quality":"high","output_format":"webp"}`), &req))
	require.Equal(t, "16:9", req.GeminiAspectRatio)
	require.Equal(t, "2K", req.GeminiImageSize)
	require.Equal(t, "2048x1024", req.ImageSize)
	require.Equal(t, "high", req.Quality)
	require.Equal(t, "webp", req.OutputFormat)
	var legacy TestAccountRequest
	require.NoError(t, json.Unmarshal([]byte(`{}`), &legacy))
	require.Empty(t, legacy.GeminiAspectRatio)
	require.Empty(t, legacy.GeminiImageSize)
}

func TestAccountRequestGeminiImageOptionsRejectsInvalid(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`{"gemini_aspect_ratio":"7:3"}`, "invalid gemini_aspect_ratio"},
		{`{"gemini_image_size":"512px"}`, "invalid gemini_image_size"},
		{`{"gemini_image_size":"1024x1024"}`, "invalid gemini_image_size"},
		{`{"gemini_aspect_ratio":42}`, "Invalid test request"},
		{`{"gemini_aspect_ratio":false}`, "Invalid test request"},
		{`{"gemini_image_size":512}`, "Invalid test request"},
		{`{"gemini_image_size":[]}`, "Invalid test request"},
		{`{"gemini_image_size":{}}`, "Invalid test request"},
	} {
		t.Run(tc.body, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest("POST", "/1/test", strings.NewReader(tc.body))
			c.Params = gin.Params{{Key: "id", Value: "1"}}
			(&AccountHandler{}).Test(c)
			require.Equal(t, 400, recorder.Code)
			require.Contains(t, recorder.Body.String(), tc.want)
		})
	}
}

func TestAccountRequestGeminiImageOptionsReachMappedModelValidation(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"normalized_size", `{"gemini_aspect_ratio":" 16:9 ","gemini_image_size":" 2k "}`, "gemini_image_size 2K is not supported"},
		{"normalized_ratio", `{"gemini_aspect_ratio":" 1:8 "}`, "gemini_aspect_ratio 1:8 is not supported"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := &service.Account{ID: 1, Platform: service.PlatformGemini, Type: service.AccountTypeAPIKey, Credentials: map[string]any{"model_mapping": map[string]any{"alias": "gemini-2.5-flash-image"}}}
			repo := &accountImageOptionsTestRepo{account: account}
			handler := &AccountHandler{accountTestService: service.NewAccountTestService(repo, nil, nil, nil, nil)}
			var body map[string]any
			require.NoError(t, json.Unmarshal([]byte(tc.body), &body))
			body["model_id"] = "alias"
			encoded, err := json.Marshal(body)
			require.NoError(t, err)
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest("POST", "/1/test", strings.NewReader(string(encoded)))
			c.Params = gin.Params{{Key: "id", Value: "1"}}
			handler.Test(c)
			require.Equal(t, 1, repo.calls)
			require.Contains(t, recorder.Header().Get("Content-Type"), "text/event-stream")
			require.Contains(t, recorder.Body.String(), tc.want)
		})
	}
}

func TestAccountRequestImageSize(t *testing.T) {
	var req TestAccountRequest
	require.NoError(t, json.Unmarshal([]byte(`{"image_size":"3000x2000","mode":"image_responses"}`), &req))
	require.Equal(t, "3000x2000", req.ImageSize)
	var legacy TestAccountRequest
	require.NoError(t, json.Unmarshal([]byte(`{}`), &legacy))
	require.Empty(t, legacy.ImageSize)
}

func TestAccountImageSizeRejectsInvalidRequest(t *testing.T) {
	for _, size := range []string{"large", "0x1024", "1024x-1"} {
		t.Run(size, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest("POST", "/1/test", strings.NewReader(`{"mode":"image","image_size":"`+size+`"}`))
			c.Params = gin.Params{{Key: "id", Value: "1"}}
			(&AccountHandler{}).Test(c)
			require.Equal(t, 400, recorder.Code)
			require.Contains(t, recorder.Body.String(), "invalid image_size")
		})
	}
}

func TestAccountRequestImageOutput(t *testing.T) {
	var req TestAccountRequest
	require.NoError(t, json.Unmarshal([]byte(`{"quality":"max","output_format":"webp"}`), &req))
	require.Equal(t, "max", req.Quality)
	require.Equal(t, "webp", req.OutputFormat)
	var legacy TestAccountRequest
	require.NoError(t, json.Unmarshal([]byte(`{}`), &legacy))
	require.Empty(t, legacy.Quality)
	require.Empty(t, legacy.OutputFormat)
	for _, body := range []string{`{"quality":"ultra"}`, `{"output_format":"jpg"}`, `{"quality":42}`, `{"output_format":false}`} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest("POST", "/1/test", strings.NewReader(body))
		c.Params = gin.Params{{Key: "id", Value: "1"}}
		(&AccountHandler{}).Test(c)
		require.Equal(t, 400, recorder.Code)
	}
}

func TestAccountRequestNativeImageOptions(t *testing.T) {
	var gif TestAccountRequest
	require.NoError(t, json.Unmarshal([]byte(`{"output_format":"gif","frame_count":9,"frame_duration_ms":200}`), &gif))
	require.Equal(t, new(9), gif.FrameCount)
	require.Equal(t, new(200), gif.FrameDurationMS)
	var svg TestAccountRequest
	require.NoError(t, json.Unmarshal([]byte(`{"output_format":"svg","svg":{"model":"author","reasoning":{"effort":"high"}}}`), &svg))
	require.Equal(t, "author", svg.SVG.Model)
	require.Equal(t, "high", svg.SVG.Reasoning.Effort)
	var legacy TestAccountRequest
	require.NoError(t, json.Unmarshal([]byte(`{}`), &legacy))
	require.Nil(t, legacy.FrameCount)
	require.Nil(t, legacy.FrameDurationMS)
	require.Nil(t, legacy.SVG)
	for _, body := range []string{
		`{"output_format":"gif","frame_count":2.5}`,
		`{"output_format":"gif","frame_count":"9"}`,
		`{"output_format":"gif","frame_duration_ms":true}`,
		`{"output_format":"svg","svg":{"model":42}}`,
	} {
		t.Run(body, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest("POST", "/1/test", strings.NewReader(body))
			c.Params = gin.Params{{Key: "id", Value: "1"}}
			(&AccountHandler{}).Test(c)
			require.Equal(t, 400, recorder.Code)
		})
	}
}

type accountImageOptionsTestRepo struct {
	service.AccountRepository
	account *service.Account
	calls   int
}

func (r *accountImageOptionsTestRepo) GetByID(context.Context, int64) (*service.Account, error) {
	r.calls++
	return r.account, nil
}

func TestAccountImageOptionsUseSelectedAccount(t *testing.T) {
	const reference = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+iA0QAAAAASUVORK5CYII="
	for _, mode := range []string{service.AccountTestModeImage, service.AccountTestModeImageResponses} {
		for _, tc := range []struct {
			name, body, want string
			web              bool
		}{
			{"web_gif_extended", `{"output_format":"gif","frame_count":17,"frame_duration_ms":2001}`, "", true},
			{"web_gif_maximum", `{"output_format":"gif","frame_count":120,"frame_duration_ms":10000}`, "", true},
			{"web_svg_reference", `{"output_format":"svg","image_data_url":"` + reference + `"}`, "", true},
			{"native_many_frames", `{"output_format":"gif","frame_count":17}`, "frame_count must be between 2 and 16", false},
		} {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				account := &service.Account{ID: 1, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true}
				if tc.web {
					account.Type = service.AccountTypeOAuth
					account.Credentials = map[string]any{"plan_type": "free"}
					account.Extra = map[string]any{"openai_oauth_web_backend_enabled": true}
				}
				repo := &accountImageOptionsTestRepo{account: account}
				testService := service.NewAccountTestService(repo, nil, nil, nil, nil)
				handler := &AccountHandler{accountTestService: testService}
				var body map[string]any
				require.NoError(t, json.Unmarshal([]byte(tc.body), &body))
				body["mode"] = mode
				body["model_id"] = "gpt-image-2"
				if tc.web && body["output_format"] == "svg" {
					body["model_id"] = "auto"
				}
				encoded, err := json.Marshal(body)
				require.NoError(t, err)
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest("POST", "/1/test", strings.NewReader(string(encoded)))
				c.Request.Header.Set("Content-Type", "application/json")
				c.Params = gin.Params{{Key: "id", Value: "1"}}
				handler.Test(c)
				require.Equal(t, 1, repo.calls)
				require.Contains(t, recorder.Body.String(), "data: ")
				if tc.want != "" {
					require.Contains(t, recorder.Body.String(), tc.want)
					require.NotContains(t, recorder.Body.String(), "请求协议:")
				} else {
					// Empty credentials stop before upstream I/O, after account-aware
					// option validation and the real image route have both completed.
					require.Contains(t, recorder.Header().Get("Content-Type"), "text/event-stream")
					require.Contains(t, recorder.Body.String(), "请求协议:")
					require.Contains(t, recorder.Body.String(), "上游协议: /backend-api/f/conversation")
				}
			})
		}
	}
}

func TestAccountRequestImageUpscale(t *testing.T) {
	var options TestAccountRequest
	require.NoError(t, json.Unmarshal([]byte(`{"image_size":"auto","quality":"max","image_upscale":true,"image_upscale_size":"1024*1024","image_upscale_quality":"high"}`), &options))
	require.Equal(t, "1024*1024", options.ImageUpscaleSize)
	require.Equal(t, "high", options.ImageUpscaleQuality)
	require.Equal(t, "auto", options.ImageSize)
	require.Equal(t, "max", options.Quality)
	for _, tc := range []struct {
		body string
		want *bool
	}{
		{body: `{}`},
		{body: `{"image_upscale":null}`},
		{body: `{"image_upscale":true}`, want: new(true)},
		{body: `{"image_upscale":false}`, want: new(false)},
	} {
		var req TestAccountRequest
		require.NoError(t, json.Unmarshal([]byte(tc.body), &req))
		require.Equal(t, tc.want, req.ImageUpscale)
	}
	for _, body := range []string{`{"image_upscale":"true"}`, `{"image_upscale":1}`, `{"image_upscale_size":1024}`, `{"image_upscale_quality":true}`, `{"image_upscale_quality":"max"}`, `{"image_upscale_size":"4097x1"}`, `{"image_upscale_size":"0*1"}`} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest("POST", "/1/test", strings.NewReader(body))
		c.Params = gin.Params{{Key: "id", Value: "1"}}
		(&AccountHandler{}).Test(c)
		require.Equal(t, 400, recorder.Code)
	}
}

func TestAccountRequestImageUpscaleOriginal(t *testing.T) {
	var omitted TestAccountRequest
	require.NoError(t, json.Unmarshal([]byte(`{}`), &omitted))
	require.Nil(t, omitted.ImageUpscaleOriginal)
	require.Nil(t, omitted.ImageUpscaleOutputFormat)
	require.Nil(t, omitted.ImageUpscaleOutputCompression)
	require.Nil(t, omitted.ImageUpscaleBackground)
	var explicit TestAccountRequest
	require.NoError(t, json.Unmarshal([]byte(`{"image_upscale_original":false,"image_upscale_output_compression":0,"image_upscale_output_format":"webp","image_upscale_background":"auto"}`), &explicit))
	require.Equal(t, new(false), explicit.ImageUpscaleOriginal)
	require.Equal(t, new(0), explicit.ImageUpscaleOutputCompression)
	require.Equal(t, new("webp"), explicit.ImageUpscaleOutputFormat)
	require.Equal(t, new("auto"), explicit.ImageUpscaleBackground)
	for _, body := range []string{
		`{"image_upscale_original":"true"}`,
		`{"image_upscale_output_format":"webp"}`,
		`{"image_upscale_original":false,"image_upscale_output_compression":0}`,
		`{"image_upscale_original":true,"image_upscale_output_format":""}`,
		`{"image_upscale_original":true,"image_upscale_background":""}`,
		`{"image_upscale_original":true,"image_upscale_output_format":"jpg"}`,
		`{"image_upscale_original":true,"image_upscale_output_format":"jpeg","image_upscale_background":"transparent"}`,
		`{"image_upscale_original":true,"image_upscale_output_compression":-1}`,
		`{"image_upscale_original":true,"image_upscale_output_compression":101}`,
		`{"image_upscale_original":true,"image_upscale_output_compression":0.5}`,
		`{"image_upscale_original":true,"image_upscale_background":"remove"}`,
	} {
		t.Run(body, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest("POST", "/1/test", strings.NewReader(body))
			c.Params = gin.Params{{Key: "id", Value: "1"}}
			(&AccountHandler{}).Test(c)
			require.Equal(t, 400, recorder.Code)
		})
	}
}

func TestAccountRequestImageUpscaleModel(t *testing.T) {
	for _, model := range []string{"", "auto", "realesr-general-x4v3", "RealESRGAN_x2plus", "RealESRGAN_x4plus", "RealESRNet_x4plus"} {
		body, err := json.Marshal(map[string]any{"model_id": "gpt-image-2", "image_upscale_model": model})
		require.NoError(t, err)
		var req TestAccountRequest
		require.NoError(t, json.Unmarshal(body, &req))
		require.Equal(t, model, req.ImageUpscaleModel)
		require.Equal(t, "gpt-image-2", req.ModelID)
		opts := service.AccountTestOptions{ImageUpscaleModel: req.ImageUpscaleModel}
		require.NoError(t, opts.ApplyImageUpscaleEncoding(&service.OpenAIImageTask{}))
	}
	var omitted TestAccountRequest
	require.NoError(t, json.Unmarshal([]byte(`{}`), &omitted))
	require.Empty(t, omitted.ImageUpscaleModel)
	require.NoError(t, (service.AccountTestOptions{}).ApplyImageUpscaleEncoding(&service.OpenAIImageTask{}))
	for _, body := range []string{
		`{"image_upscale_model":42}`,
		`{"image_upscale_model":true}`,
		`{"image_upscale_model":[]}`,
		`{"image_upscale_model":"AUTO"}`,
		`{"image_upscale_model":"realesrnet_x4plus"}`,
		`{"image_upscale_model":"RealESRGAN_x8plus"}`,
		`{"image_upscale_model":" auto"}`,
		`{"image_upscale_model":"auto "}`,
		`{"image_upscale_model":" "}`,
		`{"image_upscale":false,"image_upscale_model":"invalid"}`,
		`{"image_upscale":false,"image_upscale_model":"RealESRNet_x4plus "}`,
	} {
		t.Run(body, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest("POST", "/1/test", strings.NewReader(body))
			c.Params = gin.Params{{Key: "id", Value: "1"}}
			// A nil service proves validation completes before generation or SSE.
			(&AccountHandler{}).Test(c)
			require.Equal(t, 400, recorder.Code)
			require.Contains(t, recorder.Header().Get("Content-Type"), "application/json")
			require.NotContains(t, recorder.Body.String(), "event:")
		})
	}
}

func TestAccountRequestAttachmentFields(t *testing.T) {
	var req TestAccountRequest
	require.NoError(t, json.Unmarshal([]byte(`{"image_data_url":"legacy","image_data_urls":["first","second"],"text_files":[{"filename":"资料.md","file_data":"data:text/plain;base64,YQ=="}]}`), &req))
	require.Equal(t, "legacy", req.ImageDataURL)
	require.Equal(t, []string{"first", "second"}, req.ImageDataURLs)
	require.Len(t, req.TextFiles, 1)
	require.Equal(t, "资料.md", req.TextFiles[0].Filename)
	require.Equal(t, "data:text/plain;base64,YQ==", req.TextFiles[0].FileData)
	var legacy TestAccountRequest
	require.NoError(t, json.Unmarshal([]byte(`{"image_data_url":"legacy"}`), &legacy))
	require.Equal(t, "legacy", legacy.ImageDataURL)
	require.Empty(t, legacy.ImageDataURLs)
	require.Empty(t, legacy.TextFiles)
}
