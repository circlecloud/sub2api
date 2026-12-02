package service

import (
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestAccountTestImageSizeTransportMatrix(t *testing.T) {
	reference := testFireFlyPNGBytes(t)
	imageURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(reference)
	for _, size := range []string{"auto", "1k", "2k", "4k", "1536x1024"} {
		wireSize := size
		if size == "1k" || size == "2k" || size == "4k" {
			wireSize = "auto"
		}
		for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
			for _, route := range []string{"images", "responses", "codex", "codex404", "codex405"} {
				if downstream == OpenAIImageProtocolResponses && (route == "codex404" || route == "codex405") {
					continue
				}
				for _, editing := range []bool{false, true} {
					name := size + "/" + string(downstream) + "/" + route
					if editing {
						name += "/edit"
					}
					t.Run(name, func(t *testing.T) {
						account := testAccountImageModeAPIKey([]any{"images_generations", "images_edits"})
						if route == "responses" {
							account = testAccountImageModeAPIKey([]any{"chat_completions"})
						}
						if strings.HasPrefix(route, "codex") {
							account = testAccountImageModeOAuth("plus")
						}
						response := accountTestImageModeResponse("application/json", `{"data":[{"b64_json":"aGVsbG8="}]}`)
						responseRoute := route == "responses" || strings.HasPrefix(route, "codex") && downstream == OpenAIImageProtocolResponses
						if responseRoute || route == "codex404" || route == "codex405" {
							response = accountTestImageModeResponse("text/event-stream", "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"image_generation_call\",\"result\":\"aGVsbG8=\"}]}}\n\n")
						}
						upstream := &accountTestImageModeUpstream{responses: []*http.Response{response}}
						fallback := (route == "codex404" || route == "codex405") && downstream == OpenAIImageProtocolImages
						if fallback {
							failure := accountTestImageModeResponse("application/json", `{"error":{"message":"unsupported endpoint"}}`)
							failure.StatusCode = http.StatusNotFound
							if route == "codex405" {
								failure.StatusCode = http.StatusMethodNotAllowed
							}
							upstream.responses = append([]*http.Response{failure}, upstream.responses...)
						}
						svc := &AccountTestService{httpUpstream: upstream}
						c, _ := gin.CreateTestContext(httptest.NewRecorder())
						c.Request = httptest.NewRequest(http.MethodPost, "/test", nil)
						disabled := false
						opts := AccountTestOptions{ImageSize: size, ImageUpscale: &disabled, ImageUpscaleSize: "2k", Quality: "low"}
						if editing {
							opts.ImageDataURL = imageURL
						}
						require.NoError(t, svc.testOpenAIImageByDownstream(c, c.Request.Context(), account, "gpt-image-2", "draw", downstream, opts))
						count := 1
						if fallback {
							count = 2
						}
						require.Len(t, upstream.requests, count)
						for i, req := range upstream.requests {
							if strings.HasPrefix(req.Header.Get("Content-Type"), "multipart/form-data") {
								require.NoError(t, req.ParseMultipartForm(1<<20))
								defer req.MultipartForm.RemoveAll()
								require.Equal(t, wireSize, req.FormValue("size"))
								files := req.MultipartForm.File["image[]"]
								if len(files) == 0 {
									files = req.MultipartForm.File["image"]
								}
								require.Len(t, files, 1)
								file, err := files[0].Open()
								require.NoError(t, err)
								data, err := io.ReadAll(file)
								require.NoError(t, err)
								require.NoError(t, file.Close())
								require.Equal(t, reference, data)
							} else {
								path := "size"
								if strings.HasSuffix(req.URL.Path, "/responses") {
									path = "tools.0.size"
								}
								require.Equal(t, wireSize, gjson.GetBytes(upstream.bodies[i], path).String())
								if editing {
									require.Contains(t, string(upstream.bodies[i]), imageURL)
								}
							}
						}
					})
				}
			}
		}
	}
}
