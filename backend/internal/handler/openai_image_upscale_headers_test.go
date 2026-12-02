package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func openAIUpscaleHeaderRoutes(size string) []struct{ path, body string } {
	return []struct{ path, body string }{
		{"/v1/images/generations", fmt.Sprintf(`{"model":"gpt-image-2","prompt":"draw","size":%q}`, size)},
		{"/v1/responses", fmt.Sprintf(`{"model":"gpt-image-2","input":"draw","tools":[{"type":"image_generation","size":%q}]}`, size)},
		{"/v1/chat/completions", fmt.Sprintf(`{"model":"gpt-image-2","messages":[{"role":"user","content":"draw"}],"size":%q}`, size)},
	}
}

func invokeOpenAIUpscaleHeaderRoute(h *OpenAIGatewayHandler, c *gin.Context) {
	switch c.Request.URL.Path {
	case "/v1/images/generations", "/v1/images/edits":
		h.Images(c)
	case "/v1/responses":
		h.Responses(c)
	default:
		h.ChatCompletions(c)
	}
}

func TestOpenAIImageUpscaleHeaders_InvalidParametersRejectedAtEntrypoints(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, route := range openAIUpscaleHeaderRoutes("1024x1024") {
		for _, tc := range []struct{ name, header, value, field string }{
			{"quality", "x-image-upscale-quality", "ultra", "image_upscale_quality"},
			{"size_over_limit", "x-image-upscale-size", "4097x1024", "image_upscale_size"},
			{"height_over_limit", "x-image-upscale-size", "1024*4097", "image_upscale_size"},
			{"zero_size", "x-image-upscale-size", "0x1024", "image_upscale_size"},
			{"malformed_size", "x-image-upscale-size", "1024", "image_upscale_size"},
		} {
			for _, override := range []string{"", "false"} {
				t.Run(route.path+"/"+tc.name+"/switch="+override, func(t *testing.T) {
					upstream := &openAIHandlerHTTPUpstreamStub{}
					account := newOpenAIResponsesImagesFallbackAPIKeyAccount(1, 1, 0)
					h := newOpenAIHandlerForImageSlotTestWithCache(t, []service.Account{account}, &config.Config{}, upstream, nil, nil)
					w, c := newOpenAIImagesHandlerTestContext(1, route.path, route.body)
					c.Request.Header.Set(tc.header, tc.value)
					if override != "" {
						c.Request.Header.Set("x-image-upscale", override)
					}
					invokeOpenAIUpscaleHeaderRoute(h, c)
					require.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
					require.Equal(t, "invalid_request_error", gjson.GetBytes(w.Body.Bytes(), "error.type").String())
					require.Contains(t, gjson.GetBytes(w.Body.Bytes(), "error.message").String(), tc.field)
					require.Empty(t, upstream.requests, "invalid headers must never reach the upstream")
				})
			}
		}
	}
}

func openAIUpscaleHeaderModelRoutes(size string) []struct{ path, body string } {
	return append(openAIUpscaleHeaderRoutes(size), struct{ path, body string }{
		"/v1/images/edits", fmt.Sprintf(`{"model":"gpt-image-2","prompt":"edit","size":%q,"image":"data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aD1sAAAAASUVORK5CYII="}`, size),
	})
}

func TestOpenAIImageUpscaleHeaders_ModelStrictAtEntrypoints(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, route := range openAIUpscaleHeaderModelRoutes("1024x1024") {
		for name, headers := range map[string]http.Header{
			"empty":           {"X-Image-Upscale-Model": {""}},
			"no_values":       {"X-Image-Upscale-Model": {}},
			"duplicate":       {"X-Image-Upscale-Model": {"auto", "auto"}},
			"case_duplicate":  {"X-Image-Upscale-Model": {"auto"}, "x-image-upscale-model": {"auto"}},
			"leading_space":   {"X-Image-Upscale-Model": {" RealESRNet_x4plus"}},
			"trailing_space":  {"X-Image-Upscale-Model": {"RealESRNet_x4plus "}},
			"whitespace":      {"X-Image-Upscale-Model": {"\t"}},
			"wrong_case":      {"X-Image-Upscale-Model": {"realesrnet_x4plus"}},
			"uppercase_auto":  {"X-Image-Upscale-Model": {"AUTO"}},
			"unknown_model":   {"X-Image-Upscale-Model": {"RealESRGAN_x8plus"}},
			"combined_values": {"X-Image-Upscale-Model": {"auto,auto"}},
		} {
			for _, toggle := range []string{"", "false"} {
				t.Run(route.path+"/"+name+"/switch="+toggle, func(t *testing.T) {
					upstream := &openAIHandlerHTTPUpstreamStub{}
					account := newOpenAIResponsesImagesFallbackAPIKeyAccount(1, 1, 0)
					h := newOpenAIHandlerForImageSlotTestWithCache(t, []service.Account{account}, &config.Config{}, upstream, nil, nil)
					w, c := newOpenAIImagesHandlerTestContext(1, route.path, route.body)
					for key, values := range headers {
						c.Request.Header[key] = values
					}
					if toggle != "" {
						c.Request.Header.Set("x-image-upscale", toggle)
					}
					invokeOpenAIUpscaleHeaderRoute(h, c)
					require.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
					require.Equal(t, "invalid_request_error", gjson.GetBytes(w.Body.Bytes(), "error.type").String())
					require.Contains(t, gjson.GetBytes(w.Body.Bytes(), "error.message").String(), "image_upscale_model")
					require.Empty(t, upstream.requests)
				})
			}
		}
	}
}

func TestOpenAIImageUpscaleHeaders_ModelOnlyPreservesGenerationAtEntrypoints(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var source bytes.Buffer
	require.NoError(t, png.Encode(&source, image.NewRGBA(image.Rect(0, 0, 8, 8))))
	original := base64.StdEncoding.EncodeToString(source.Bytes())
	for _, route := range openAIUpscaleHeaderModelRoutes("1024x1024") {
		for _, model := range []string{"auto", "realesr-general-x4v3", "RealESRGAN_x2plus", "RealESRGAN_x4plus", "RealESRNet_x4plus"} {
			t.Run(route.path+"/"+model, func(t *testing.T) {
				upstream := &openAIHandlerHTTPUpstreamStub{statusCode: http.StatusOK, headers: http.Header{"Content-Type": {"application/json"}}, body: fmt.Sprintf(`{"data":[{"b64_json":%q,"output_format":"png"}]}`, original)}
				account := newOpenAIResponsesNativeAndImagesAPIKeyAccount(1, 1, []any{"images_generations", "images_edits"})
				if route.path == "/v1/chat/completions" {
					account = newOpenAIResponsesNativeAndImagesAPIKeyAccount(1, 1, []any{"responses", "images_generations"})
					upstream.body = fmt.Sprintf(`{"id":"resp_model","object":"response","model":"gpt-image-2","output":[{"type":"image_generation_call","result":%q,"output_format":"png"}]}`, original)
				}
				h := newOpenAIUpscaleHeaderHandler(t, account, upstream)
				w, c := newOpenAIImagesHandlerTestContext(1, route.path, route.body)
				c.Request.Header.Set("x-ImAgE-uPsCaLe-MoDeL", model)
				c.Request.Header.Set("x-image-upscale-size", "4x4")
				c.Request.Header.Set("x-image-upscale-quality", "medium")
				invokeOpenAIUpscaleHeaderRoute(h, c)
				require.Equal(t, http.StatusOK, w.Code, w.Body.String())
				require.Len(t, upstream.requests, 1)
				for key := range upstream.lastReq.Header {
					require.False(t, service.IsOpenAIImageUpscaleHeader(key), key)
				}
				if route.path == "/v1/images/edits" {
					require.Contains(t, upstream.lastReq.Header.Get("Content-Type"), "application/json")
					require.Equal(t, "gpt-image-2-vip", gjson.GetBytes(upstream.lastBody, "model").String())
					require.Equal(t, "1024x1024", gjson.GetBytes(upstream.lastBody, "size").String())
					require.Equal(t, gjson.Get(route.body, "image").String(), gjson.GetBytes(upstream.lastBody, "image").String())
				} else if route.path == "/v1/chat/completions" {
					require.Equal(t, "gpt-6-luna", gjson.GetBytes(upstream.lastBody, "model").String())
					require.Equal(t, "image_generation", gjson.GetBytes(upstream.lastBody, "tools.0.type").String())
					require.Equal(t, "gpt-image-2-vip", gjson.GetBytes(upstream.lastBody, "tools.0.model").String())
					require.Equal(t, "1024x1024", gjson.GetBytes(upstream.lastBody, "tools.0.size").String())
				} else {
					require.Equal(t, "gpt-image-2-vip", gjson.GetBytes(upstream.lastBody, "model").String())
				}
				require.NotContains(t, string(upstream.lastBody), "image_upscale")
				if model != "auto" {
					require.NotContains(t, string(upstream.lastBody), model)
				}
				require.Contains(t, w.Body.String(), original, "model selection alone must not enable resizing")
			})
		}
	}
}

func TestOpenAIImageOriginalHeadersRejectedBeforeGeneration(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, route := range openAIUpscaleHeaderRoutes("1024x1024") {
		for name, headers := range map[string]http.Header{
			"duplicate":                  {"X-Image-Upscale-Original": {"true", "true"}},
			"empty":                      {"X-Image-Upscale-Original": {""}},
			"uppercase":                  {"X-Image-Upscale-Original": {"TRUE"}},
			"encoding_requires_original": {"X-Image-Upscale-Output-Format": {"webp"}},
			"jpeg_transparent":           {"X-Image-Upscale-Original": {"true"}, "X-Image-Upscale-Output-Format": {"jpeg"}, "X-Image-Upscale-Background": {"transparent"}},
			"compression":                {"X-Image-Upscale-Original": {"true"}, "X-Image-Upscale-Output-Compression": {"101"}},
		} {
			t.Run(route.path+"/"+name, func(t *testing.T) {
				upstream := &openAIHandlerHTTPUpstreamStub{}
				account := newOpenAIResponsesImagesFallbackAPIKeyAccount(1, 1, 0)
				h := newOpenAIHandlerForImageSlotTestWithCache(t, []service.Account{account}, &config.Config{}, upstream, nil, nil)
				w, c := newOpenAIImagesHandlerTestContext(1, route.path, route.body)
				for key, values := range headers {
					c.Request.Header[key] = values
				}
				invokeOpenAIUpscaleHeaderRoute(h, c)
				require.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
				require.Empty(t, upstream.requests)
			})
		}
	}
}

func TestOpenAIImageUpscaleHeaders_PolicyAndGenerationParametersAtEntrypoints(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var source bytes.Buffer
	require.NoError(t, png.Encode(&source, image.NewRGBA(image.Rect(0, 0, 8, 8))))
	original := base64.StdEncoding.EncodeToString(source.Bytes())
	for _, reselectGroup := range []bool{false, true} {
		for _, tc := range []struct {
			name, generationSize, override, size, quality string
			wantWidth                                     int
		}{
			{"size_keeps_disabled", "1024x1024", "", "4*4", "", 8},
			{"quality_keeps_disabled", "4x4", "", "", "high", 8},
			{"true_uses_original_size", "4x4", "true", "", "", 4},
			{"false_overrides_size_and_quality", "1024x1024", "false", "4x4", "high", 8},
			{"explicit_auto_skips", "4x4", "true", "auto", "high", 8},
			{"quality_with_generation_auto_skips", "auto", "", "", "high", 8},
			{"absent_headers_use_group_default", "4x4", "", "", "", 8},
			{"independent_maximum_size", "1024x1024", "false", "4096x4096", "high", 8},
			{"effective_group_enabled", "4x4", "", "", "", 4},
			{"other_group_enabled", "4x4", "", "", "", 8},
			{"false_overrides_enabled_group", "4x4", "false", "4x4", "high", 8},
		} {
			for _, route := range openAIUpscaleHeaderRoutes(tc.generationSize) {
				t.Run(fmt.Sprintf("%s/%s/reselect=%t", route.path, tc.name, reselectGroup), func(t *testing.T) {
					upstream := &openAIHandlerHTTPUpstreamStub{statusCode: http.StatusOK, headers: http.Header{"Content-Type": []string{"application/json"}}, body: fmt.Sprintf(`{"created":1710000000,"data":[{"b64_json":%q,"output_format":"png"}]}`, original)}
					account := newOpenAIResponsesImagesFallbackAPIKeyAccount(1, 1, 0)
					sizePath := "size"
					if route.path == "/v1/chat/completions" {
						account = newOpenAIResponsesNativeAndImagesAPIKeyAccount(1, 1, []any{"responses", "images_generations"})
						upstream.body = fmt.Sprintf(`{"id":"resp_upscale","object":"response","model":"gpt-image-2","output":[{"type":"image_generation_call","result":%q,"output_format":"png"}]}`, original)
						sizePath = "tools.0.size"
					}
					groupID := int64(1)
					if reselectGroup {
						groupID = 2
						account.GroupIDs = []int64{groupID}
					}
					h := newOpenAIUpscaleHeaderHandler(t, account, upstream)
					switch tc.name {
					case "effective_group_enabled", "false_overrides_enabled_group", "other_group_enabled":
						enabledGroup := groupID
						if tc.name == "other_group_enabled" {
							enabledGroup = 3 - groupID
						}
						repo := openAIUpscaleHeaderSettingsRepo{value: fmt.Sprintf(`{"enabled_group_ids":[%d]}`, enabledGroup)}
						h.gatewayService.SetImageUpscaleService(service.NewImageUpscaleService(repo, nil, nil, nil))
					}
					w, c := newOpenAIImagesHandlerTestContext(1, route.path, route.body)
					if reselectGroup {
						key, _ := middleware2.GetAPIKeyFromContext(c)
						first := key.Group
						first.Platform, first.Status = service.PlatformOpenAI, service.StatusActive
						second := &service.Group{ID: 2, Platform: service.PlatformOpenAI, Status: service.StatusActive, AllowImageGeneration: true}
						c.Set(string(middleware2.ContextKeyBillingGroupSelection), &service.APIKeyGroupSelection{Group: first})
						c.Set(string(middleware2.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{{Group: first}, {Group: second, SortOrder: 1}})
					}
					for key, value := range map[string]string{"x-image-upscale": tc.override, "x-image-upscale-model": "RealESRNet_x4plus", "x-image-upscale-size": tc.size, "x-image-upscale-quality": tc.quality} {
						if value != "" {
							c.Request.Header.Set(key, value)
						}
					}
					invokeOpenAIUpscaleHeaderRoute(h, c)
					require.Equal(t, http.StatusOK, w.Code, w.Body.String())
					require.Len(t, upstream.requests, 1)
					require.Equal(t, tc.generationSize, gjson.GetBytes(upstream.lastBody, sizePath).String(), "generation size remains independent of upscale target")
					for _, header := range []string{"x-image-upscale", "x-image-upscale-model", "x-image-upscale-size", "x-image-upscale-quality"} {
						require.Empty(t, upstream.lastReq.Header.Get(header), header)
					}
					var encoded string
					switch route.path {
					case "/v1/images/generations":
						encoded = gjson.GetBytes(w.Body.Bytes(), "data.0.b64_json").String()
					case "/v1/responses":
						encoded = gjson.GetBytes(w.Body.Bytes(), "output.0.result").String()
					default:
						text := gjson.GetBytes(w.Body.Bytes(), "choices.0.message.content").String()
						_, encoded, _ = strings.Cut(text, "base64,")
						encoded, _, _ = strings.Cut(encoded, ")")
					}
					raw, err := base64.StdEncoding.DecodeString(encoded)
					require.NoError(t, err)
					decoded, err := png.Decode(bytes.NewReader(raw))
					require.NoError(t, err, w.Body.String())
					require.Equal(t, image.Rect(0, 0, tc.wantWidth, tc.wantWidth), decoded.Bounds())
					key, ok := middleware2.GetAPIKeyFromContext(c)
					require.True(t, ok)
					require.Equal(t, groupID, *key.GroupID)
				})
			}
		}
	}
}

type openAIUpscaleHeaderSettingsRepo struct {
	service.SettingRepository
	value string
}

func (r openAIUpscaleHeaderSettingsRepo) GetValue(context.Context, string) (string, error) {
	return r.value, nil
}

func newOpenAIUpscaleHeaderHandler(t *testing.T, account service.Account, upstream service.HTTPUpstream) *OpenAIGatewayHandler {
	t.Helper()
	cfg := &config.Config{RunMode: config.RunModeStandard}
	concurrency := service.NewConcurrencyService(newOpenAIImageSlotTestConcurrencyCache())
	billing := service.NewBillingCacheService(nil, openAIHandlerUserRepoStub{user: &service.User{ID: 1, Balance: 100}}, nil, nil, nil, nil, cfg)
	gateway := service.NewOpenAIGatewayService(openAIHandlerAccountRepoStub{accounts: []service.Account{account}}, nil, nil, nil, nil, nil, nil, cfg, nil, concurrency, service.NewBillingService(cfg, nil), nil, billing, upstream, &service.DeferredService{}, nil, nil, nil, nil)
	return NewOpenAIGatewayHandler(gateway, nil, concurrency, billing, &service.APIKeyService{}, nil, nil, nil, nil, cfg)
}
