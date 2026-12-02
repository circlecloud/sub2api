package service

import (
	"context"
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

func TestBuildAccountTestImageSizePolicyDefaults(t *testing.T) {
	for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		for _, requested := range []string{"", "auto"} {
			for _, test := range []struct {
				name    string
				account func() *Account
				model   string
				tiers   []any
				want    string
			}{
				{name: "native 2K", account: func() *Account { return testAccountImageModeAPIKey([]any{"images_generations"}) }, model: "gpt-image-2", tiers: []any{"2K"}, want: "1536x1024"},
				{name: "native disjoint", account: func() *Account { return testAccountImageModeAPIKey([]any{"images_generations"}) }, model: "gpt-image-2", tiers: []any{"1K", "4K"}, want: "1024x1024"},
				{name: "backend basic", account: func() *Account { return testAccountImageModeOAuth("free") }, model: "gpt-image-2", tiers: []any{"2K"}, want: "1536x1024"},
				{name: "seedream normalized tier", account: func() *Account { return testAccountImageModeAPIKey([]any{"seedream"}) }, model: "doubao-seedream-4-5-251128", tiers: []any{"1K", "4K"}, want: "3840x2160"},
				{name: "seedream lowest compatible", account: func() *Account { return testAccountImageModeAPIKey([]any{"seedream"}) }, model: "doubao-seedream-4-5-251128", tiers: []any{"1K", "2K"}, want: "1024x1024"},
			} {
				t.Run(string(downstream)+"/"+requested+"/"+test.name, func(t *testing.T) {
					account := test.account()
					if account.Extra == nil {
						account.Extra = map[string]any{}
					}
					account.Extra[AccountExtraOpenAIImageSizeTiers] = test.tiers
					before := cloneExcelObject(account.Extra)
					task, body, err := buildAccountTestOpenAIImageTask(account, test.model, "draw", downstream, AccountTestOptions{ImageSize: requested})
					require.NoError(t, err)
					require.Equal(t, test.want, task.imageInputSize())
					path := "size"
					if downstream == OpenAIImageProtocolResponses {
						path = "tools.0.size"
					} else {
						require.Equal(t, requested != "", task.ExplicitSize, "default completion is not a user size choice")
						if test.model == "gpt-image-2" && requested == "" {
							require.Equal(t, OpenAIImagesCapabilityBasic, task.ImagesCapability)
						}
					}
					require.Equal(t, test.want, gjson.GetBytes(body, path).String())
					plan, err := planAccountTestOpenAIImageRoute(account, task)
					require.NoError(t, err)
					require.NoError(t, ValidateOpenAIImageSizeForAccount(PrepareOpenAIImageSizeRouting(context.Background(), task), account, task, plan))
					require.Equal(t, before, cloneExcelObject(account.Extra))
					if plan.Upstream == OpenAIImageProtocolBackend && downstream == OpenAIImageProtocolImages {
						prepared, err := PrepareOpenAIImageBackendRouteTask(task)
						require.NoError(t, err)
						require.Equal(t, "draw", prepared.ToImagesRequest().decodedPrompt, "Images backend keeps the original decoded prompt")
					}
				})
			}
		}
	}
}

func TestBuildAccountTestImageSizeUnrestrictedDefaults(t *testing.T) {
	for _, tiers := range []any{nil, []any{}, []any{"1K", "2K", "4K"}, []any{"legacy-value"}} {
		for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
			account := testAccountImageModeAPIKey([]any{"images_generations"})
			account.Extra = map[string]any{AccountExtraOpenAIImageSizeTiers: tiers}
			task, _, err := buildAccountTestOpenAIImageTask(account, "gpt-image-2", "draw", downstream)
			require.NoError(t, err)
			require.Equal(t, "auto", task.imageInputSize())
		}
	}
}

func TestAccountTestImageSizePolicyDefaultDispatch(t *testing.T) {
	for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		for _, protocol := range []string{"images", "responses"} {
			t.Run(string(downstream)+"/"+protocol, func(t *testing.T) {
				account := testAccountImageModeAPIKey([]any{"images_generations"})
				response := accountTestImageModeResponse("application/json", `{"data":[{"b64_json":"aGVsbG8="}]}`)
				if protocol == "responses" {
					account = testAccountImageModeAPIKey([]any{"chat_completions"})
					response = accountTestImageModeResponse("text/event-stream", "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"image_generation_call\",\"result\":\"aGVsbG8=\"}]}}\n\n")
				}
				account.Extra = map[string]any{AccountExtraOpenAIImageSizeTiers: []any{"2K"}}
				upstream := &accountTestImageModeUpstream{responses: []*http.Response{response}}
				svc := &AccountTestService{httpUpstream: upstream}
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(http.MethodPost, "/account/test", nil)
				require.NoError(t, svc.testOpenAIImageByDownstream(c, c.Request.Context(), account, "gpt-image-2", "draw", downstream))
				require.Len(t, upstream.requests, 1)
				path := "size"
				if protocol == "responses" {
					path = "tools.0.size"
				}
				require.Equal(t, "1536x1024", gjson.GetBytes(upstream.bodies[0], path).String())
				events := parseAccountTestImageModeEvents(t, recorder.Body.String())
				requestEndpoint := openAIImagesGenerationsEndpoint
				if downstream == OpenAIImageProtocolResponses {
					requestEndpoint = openAIImageResponsesUpstreamEndpoint
				}
				require.Equal(t, TestEvent{Type: "status", Text: "请求协议: " + requestEndpoint}, events[1])
				require.Contains(t, collectAccountTestImageModeStatusText(events), "请求图片尺寸: 未填写（auto）")
				require.Contains(t, collectAccountTestImageModeStatusText(events), "默认测试尺寸: 1536x1024")
				require.NotContains(t, collectAccountTestImageModeText(events), "超出当前图片尺寸调度配置")
				require.Equal(t, 1, countAccountTestImageModeEvents(events, "test_complete"))
				require.Zero(t, countAccountTestImageModeEvents(events, "error"))
			})
		}
	}
}

type accountTestImageSizePolicyRepo struct {
	AccountRepository
	account      *Account
	extraUpdates []map[string]any
}

func (r *accountTestImageSizePolicyRepo) GetByID(context.Context, int64) (*Account, error) {
	return r.account, nil
}

func (r *accountTestImageSizePolicyRepo) UpdateExtra(_ context.Context, _ int64, updates map[string]any) error {
	r.extraUpdates = append(r.extraUpdates, cloneExcelObject(updates))
	return nil
}

func TestAccountTestImageSizeExplicitPolicyProbe(t *testing.T) {
	for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		t.Run(string(downstream), func(t *testing.T) {
			account := testAccountImageModeAPIKey([]any{"images_generations"})
			account.Extra = map[string]any{AccountExtraOpenAIImageSizeTiers: []any{"1K"}}
			before := cloneExcelObject(account.Extra)
			repo := &accountTestImageSizePolicyRepo{account: account}
			upstream := &accountTestImageModeUpstream{responses: []*http.Response{accountTestImageModeResponse("application/json", `{"data":[{"b64_json":"aGVsbG8="}]}`)}}
			svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/account/test", nil)
			options := AccountTestOptions{ImageSize: "3840x2160"}
			require.False(t, openAIImageSizePolicyProbe(c.Request.Context()))
			require.NoError(t, svc.testOpenAIImageByDownstream(c, c.Request.Context(), account, "gpt-image-2", "draw", downstream, options))
			require.Len(t, upstream.requests, 1)
			require.True(t, openAIImageSizePolicyProbe(upstream.requests[0].Context()))
			require.Equal(t, "3840x2160", gjson.GetBytes(upstream.bodies[0], "size").String())
			events := parseAccountTestImageModeEvents(t, recorder.Body.String())
			require.Contains(t, collectAccountTestImageModeStatusText(events), "请求图片尺寸: 3840x2160")
			require.Contains(t, collectAccountTestImageModeText(events), "超出当前图片尺寸调度配置")
			require.Equal(t, 1, countAccountTestImageModeEvents(events, "test_complete"))
			require.Zero(t, countAccountTestImageModeEvents(events, "error"))
			require.NotContains(t, recorder.Body.String(), "test-key")
			require.Equal(t, before, cloneExcelObject(account.Extra))
			for _, updates := range repo.extraUpdates {
				require.NotContains(t, updates, AccountExtraOpenAIImageSizeTiers)
			}
			task, _, err := buildAccountTestOpenAIImageTask(account, "gpt-image-2", "draw", downstream, options)
			require.NoError(t, err)
			plan, err := planAccountTestOpenAIImageRoute(account, task)
			require.NoError(t, err)
			require.True(t, IsOpenAIImageSizePolicyRejection(ValidateOpenAIImageSizeForAccount(c.Request.Context(), account, task, plan)), "public contexts retain configuration enforcement")
		})
	}
}

func TestAccountTestImageSizeNoExecutableDefault(t *testing.T) {
	for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		t.Run(string(downstream), func(t *testing.T) {
			account := testAccountImageModeAPIKey([]any{"seedream"})
			account.Extra = map[string]any{AccountExtraOpenAIImageSizeTiers: []any{"1K"}}
			before := cloneExcelObject(account.Extra)
			upstream := &accountTestImageModeUpstream{}
			svc := &AccountTestService{httpUpstream: upstream}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/account/test", nil)
			err := svc.testOpenAIImageByDownstream(c, c.Request.Context(), account, "doubao-seedream-4-5-251128", "draw", downstream, AccountTestOptions{ImageSize: "auto"})
			require.ErrorContains(t, err, "没有该线路可执行的默认测试样例")
			require.Empty(t, upstream.requests)
			events := parseAccountTestImageModeEvents(t, recorder.Body.String())
			require.Equal(t, 1, countAccountTestImageModeEvents(events, "error"))
			require.Zero(t, countAccountTestImageModeEvents(events, "test_complete"))
			require.Equal(t, before, cloneExcelObject(account.Extra))
		})
	}
}

func TestAccountTestImageSizeProbePreservesTechnicalFailures(t *testing.T) {
	for _, test := range []struct {
		name    string
		account *Account
		options AccountTestOptions
		message string
	}{
		{name: "syntax", account: testAccountImageModeAPIKey([]any{"images_generations"}), options: AccountTestOptions{ImageSize: "invalid"}, message: "invalid image_size"},
		{name: "backend output format", account: testAccountImageModeOAuth("free"), options: AccountTestOptions{ImageSize: "3840x2160", OutputFormat: "webp"}, message: "output_format=webp"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.account.Extra == nil {
				test.account.Extra = map[string]any{}
			}
			test.account.Extra[AccountExtraOpenAIImageSizeTiers] = []any{"1K"}
			upstream := &accountTestImageModeUpstream{}
			svc := &AccountTestService{httpUpstream: upstream}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/account/test", nil)
			err := svc.testOpenAIImageByDownstream(c, c.Request.Context(), test.account, "gpt-image-2", "draw", OpenAIImageProtocolImages, test.options)
			require.ErrorContains(t, err, test.message)
			require.Empty(t, upstream.requests)
			events := parseAccountTestImageModeEvents(t, recorder.Body.String())
			require.Equal(t, 1, countAccountTestImageModeEvents(events, "error"))
			require.Zero(t, countAccountTestImageModeEvents(events, "test_complete"))
		})
	}
	for _, status := range []int{http.StatusUnauthorized, http.StatusTooManyRequests} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			account := testAccountImageModeAPIKey([]any{"images_generations"})
			account.Extra = map[string]any{AccountExtraOpenAIImageSizeTiers: []any{"1K"}}
			transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
				response := accountTestImageModeResponse("application/json", `{"error":{"message":"upstream denied"}}`)
				response.StatusCode = status
				return response, nil
			}}
			svc := &AccountTestService{httpUpstream: transport}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/account/test", nil)
			require.Error(t, svc.testOpenAIImageByDownstream(c, c.Request.Context(), account, "gpt-image-2", "draw", OpenAIImageProtocolImages, AccountTestOptions{ImageSize: "3840x2160"}))
			require.Positive(t, transport.calls)
			events := parseAccountTestImageModeEvents(t, recorder.Body.String())
			require.Equal(t, 1, countAccountTestImageModeEvents(events, "error"))
			require.Zero(t, countAccountTestImageModeEvents(events, "test_complete"))
		})
	}
}

func TestAccountTestExcelImageSizeUsesShadowPolicy(t *testing.T) {
	for _, mode := range []string{AccountTestModeImage, AccountTestModeImageResponses} {
		for _, test := range []struct {
			name  string
			tiers []any
			want  string
		}{
			{name: "shadow 2K", tiers: []any{"2K"}, want: "1536x1024"},
			{name: "shadow unrestricted", want: "auto"},
		} {
			t.Run(mode+"/"+test.name, func(t *testing.T) {
				child, parent := excelImageAccountFixture(), excelTestParent()
				child.Extra = map[string]any{}
				if test.tiers != nil {
					child.Extra[AccountExtraOpenAIImageSizeTiers] = test.tiers
				}
				parent.Extra = map[string]any{AccountExtraOpenAIImageSizeTiers: []any{"1K"}}
				childBefore, parentBefore := cloneExcelObject(child.Extra), cloneExcelObject(parent.Extra)
				repo := &excelRuntimeProbeRepo{parent: parent, child: child}
				transport := &excelTestHTTP{do: func(request *http.Request, _ string, id int64, _ int) (*http.Response, error) {
					require.Equal(t, parent.ID, id)
					require.True(t, openAIImageSizePolicyProbe(request.Context()))
					return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(excelImageResponseFixture(`{"input_tokens":1,"output_tokens":2}`)))}, nil
				}}
				svc := &AccountTestService{accountRepo: repo, httpUpstream: transport, openaiGatewayService: excelImageServiceFixture(transport)}
				c, recorder := excelTestContext("{}")
				require.NoError(t, svc.TestAccountConnection(c, child.ID, "gpt-image-2", "draw", mode))
				require.Equal(t, 1, transport.calls)
				events := parseAccountTestImageModeEvents(t, recorder.Body.String())
				require.Contains(t, collectAccountTestImageModeStatusText(events), "默认测试尺寸: "+test.want)
				require.NotContains(t, collectAccountTestImageModeText(events), "超出当前图片尺寸调度配置")
				require.Equal(t, 1, countAccountTestImageModeEvents(events, "test_complete"))
				require.Zero(t, countAccountTestImageModeEvents(events, "error"))
				require.Equal(t, childBefore, cloneExcelObject(child.Extra))
				require.Equal(t, parentBefore, cloneExcelObject(parent.Extra))
			})
		}
	}
}
