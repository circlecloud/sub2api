package handler

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// excelImagesHandlerUpstream captures the resource and proxy chosen by the real
// adapter while keeping every upstream request inside the existing HTTP stub.
type excelImagesHandlerUpstream struct {
	openAIHandlerHTTPUpstreamStub
	proxies        []string
	concurrencies  []int
	remoteBytes    []byte
	remoteStatus   int
	remoteRequests []*http.Request
}

func (u *excelImagesHandlerUpstream) Do(req *http.Request, proxy string, accountID int64, concurrency int) (*http.Response, error) {
	if req.Method == http.MethodGet && req.URL.Hostname() == "cdn.example.invalid" {
		u.remoteRequests = append(u.remoteRequests, req)
		status := u.remoteStatus
		if status == 0 {
			status = http.StatusOK
		}
		return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"image/png"}}, Body: io.NopCloser(bytes.NewReader(u.remoteBytes))}, nil
	}
	u.proxies = append(u.proxies, proxy)
	u.concurrencies = append(u.concurrencies, concurrency)
	return u.openAIHandlerHTTPUpstreamStub.Do(req, proxy, accountID, concurrency)
}

func (u *excelImagesHandlerUpstream) DoWithTLS(req *http.Request, proxy string, accountID int64, concurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxy, accountID, concurrency)
}

func newExcelImagesHandlerPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

func newExcelImagesHandlerAccounts(groupID int64) []service.Account {
	parentID, parentProxyID, shadowProxyID := int64(77301), int64(77304), int64(77305)
	return []service.Account{
		{ID: parentID, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: false, Concurrency: 4,
			Credentials: map[string]any{"access_token": "fixture-parent-token", "chatgpt_account_id": "fixture-parent-account"},
			ProxyID:     &parentProxyID, Proxy: &service.Proxy{ID: parentProxyID, Protocol: "http", Host: "parent-proxy.invalid", Port: 8080}},
		{ID: 77302, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Concurrency: 2, Priority: -100,
			GroupIDs: []int64{groupID}, ParentAccountID: &parentID, UpstreamProtocol: service.UpstreamProtocolExcel, QuotaDimension: service.QuotaDimensionGlobal,
			Credentials: map[string]any{"access_token": "fixture-shadow-token", "chatgpt_account_id": "fixture-shadow-account", "model_mapping": map[string]any{"gpt-image-2": "gpt-image-2"}},
			ProxyID:     &shadowProxyID, Proxy: &service.Proxy{ID: shadowProxyID, Protocol: "http", Host: "shadow-proxy.invalid", Port: 8081}},
	}
}

func newExcelImagesHandler(t *testing.T, groupID int64, accounts []service.Account, upstream service.HTTPUpstream, usageLogRepos ...service.UsageLogRepository) *OpenAIGatewayHandler {
	t.Helper()
	cfg := &config.Config{Excel: config.DefaultExcelConfig()}
	inputPrice, outputPrice := 1e-6, 2e-6
	channels := service.NewChannelService(&openAIHandlerChannelPricingRepoStub{
		channels: []service.Channel{{ID: 77310, Status: service.StatusActive, GroupIDs: []int64{groupID}, ModelPricing: []service.ChannelModelPricing{{
			Platform: service.PlatformOpenAI, Models: []string{"gpt-image-2"}, BillingMode: service.BillingModeToken, InputPrice: &inputPrice, OutputPrice: &outputPrice,
		}}}},
		groupPlatforms: map[int64]string{groupID: service.PlatformOpenAI},
	}, nil, nil, nil, nil)
	pricing := service.NewModelPricingResolver(channels, service.NewBillingService(cfg, nil))
	var usageLogRepo service.UsageLogRepository
	if len(usageLogRepos) > 0 {
		usageLogRepo = usageLogRepos[0]
	}
	return newOpenAIHandlerForEndpointCapabilityTestWithOptionalDeps(t, accounts, cfg, upstream, usageLogRepo, channels, pricing, excelHandlerSettingsWithLegacyRows(cfg))
}

func TestExcelResponsesImagesHandlerRejectsUnsupportedTasks(t *testing.T) {
	const groupID int64 = 77303
	for _, body := range []string{
		`{"model":"gpt-image-2","input":"draw","tools":[{"type":"image_generation","output_format":"gif"}]}`,
		`{"model":"gpt-image-2","input":"draw","tools":[{"type":"image_generation","partial_images":0.5}]}`,
		`{"model":"gpt-image-2","input":[{"role":"user","content":[{"type":"input_text","text":"draw"},{"type":"input_image","image_url":"http://localhost/image.png"}]}]}`,
	} {
		upstream := &excelImagesHandlerUpstream{}
		h := newExcelImagesHandler(t, groupID, newExcelImagesHandlerAccounts(groupID), upstream)
		rec, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", body)
		h.Responses(c)
		require.GreaterOrEqual(t, rec.Code, 400)
		require.Empty(t, upstream.requests)
	}
}

func TestExcelRemoteReferenceHandlerReasoning(t *testing.T) {
	const groupID int64 = 77303
	pngBytes := newExcelImagesHandlerPNG(t)
	encoded := base64.StdEncoding.EncodeToString(pngBytes)
	for _, stream := range []bool{false, true} {
		for _, failed := range []bool{false, true} {
			upstream := &excelImagesHandlerUpstream{remoteBytes: pngBytes, openAIHandlerHTTPUpstreamStub: openAIHandlerHTTPUpstreamStub{
				statusCode: 200, headers: http.Header{"Content-Type": {"application/json"}}, body: `{"data":[{"b64_json":"` + encoded + `"}],"usage":{"input_tokens":3,"output_tokens":7}}`,
			}}
			if failed {
				upstream.remoteStatus = 404
			}
			h := newExcelImagesHandler(t, groupID, newExcelImagesHandlerAccounts(groupID), upstream)
			payload := map[string]any{"model": "gpt-image-2", "stream": stream, "input": []any{map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "input_text", "text": "draw"},
				map[string]any{"type": "input_image", "image_url": "https://cdn.example.invalid/a.png?signature=private-secret"},
			}}}}
			body, err := json.Marshal(payload)
			require.NoError(t, err)
			rec, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", string(body))
			h.Responses(c)
			require.Len(t, upstream.remoteRequests, 1)
			require.NotContains(t, rec.Body.String(), "private-secret")
			if failed {
				require.Empty(t, upstream.requests, "input download failure must not submit generation")
				require.Contains(t, rec.Body.String(), "reference image download failed")
				continue
			}
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Len(t, upstream.requests, 1)
			if !stream {
				require.Contains(t, rec.Body.String(), "image_generation_call")
				continue
			}
			var deltas, done []string
			var final, imageDone gjson.Result
			for _, line := range strings.Split(rec.Body.String(), "\n") {
				if !strings.HasPrefix(line, "data: ") {
					continue
				}
				event := gjson.Parse(strings.TrimPrefix(line, "data: "))
				switch event.Get("type").String() {
				case "response.reasoning_summary_text.delta":
					deltas = append(deltas, event.Get("delta").String())
				case "response.reasoning_summary_text.done":
					done = append(done, event.Get("text").String())
				case "response.output_item.done":
					if event.Get("item.type").String() == "image_generation_call" {
						imageDone = event.Get("item")
					}
				case "response.completed":
					final = event.Get("response")
				}
			}
			joined := strings.Join(deltas, "")
			require.Equal(t, joined, strings.Join(done, ""))
			for _, stage := range []string{"构建生成请求", "正在下载 a.png", "正在请求上游", "正在读取响应", "图片生成成功 耗时"} {
				require.Equal(t, 1, strings.Count(joined, stage), joined)
			}
			require.Contains(t, joined, "耗时:")
			require.Equal(t, "completed", final.Get("status").String())
			var summary []string
			var imageResult string
			for _, output := range final.Get("output").Array() {
				if output.Get("type").String() == "reasoning" {
					for _, item := range output.Get("summary").Array() {
						summary = append(summary, item.Get("text").String())
					}
				}
				if output.Get("type").String() == "image_generation_call" {
					require.Equal(t, imageDone.Get("id").String(), output.Get("id").String())
					require.Equal(t, imageDone.Get("result").String(), output.Get("result").String())
					imageResult = output.Get("result").String()
				}
			}
			require.Equal(t, joined, strings.Join(summary, ""))
			require.Equal(t, encoded, imageResult)
		}
	}
}

func TestExcelResponsesImagesHandlerEndToEnd(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 77303
	pngBase64 := base64.StdEncoding.EncodeToString(newExcelImagesHandlerPNG(t))
	for _, stream := range []bool{false, true} {
		for _, editing := range []bool{false, true} {
			mixedModes := []bool{false}
			if stream && editing {
				mixedModes = append(mixedModes, true)
			}
			for _, mixed := range mixedModes {
				accounts := newExcelImagesHandlerAccounts(groupID)
				if mixed {
					other := newOpenAIResponsesImagesFallbackAPIKeyAccount(77306, groupID, 10)
					other.Credentials["openai_capabilities"] = []any{"images_generations", "images_edits"}
					accounts = append(accounts, other)
				}
				upstream := &excelImagesHandlerUpstream{openAIHandlerHTTPUpstreamStub: openAIHandlerHTTPUpstreamStub{
					statusCode: http.StatusOK, headers: http.Header{"Content-Type": {"application/json"}},
					body: `{"data":[{"b64_json":"` + pngBase64 + `"}],"usage":{"input_tokens":3,"output_tokens":7}}`,
				}}
				h := newExcelImagesHandler(t, groupID, accounts, upstream)
				payload := map[string]any{"model": "gpt-image-2", "input": "draw a square", "stream": stream, "tools": []any{map[string]any{"type": "image_generation", "quality": "high"}}}
				if editing {
					payload["input"] = []any{map[string]any{"role": "user", "content": []any{map[string]any{"type": "input_text", "text": "draw a square"}, map[string]any{"type": "input_image", "image_url": "data:image/png;base64," + pngBase64}}}}
				}
				body, err := json.Marshal(payload)
				require.NoError(t, err)
				rec, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", string(body))
				h.Responses(c)
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				require.Contains(t, rec.Body.String(), "image_generation_call")
				require.Contains(t, rec.Body.String(), pngBase64)
				expectedID := int64(77301)
				prefix := "/basispoints/api/images/"
				require.Equal(t, []int64{expectedID}, upstream.accountIDs)
				endpoint := "generations"
				if editing {
					endpoint = "edits"
				}
				require.Contains(t, upstream.lastReq.URL.Path, prefix+endpoint)
				if stream {
					require.Contains(t, rec.Body.String(), "response.completed")
				}
			}
		}
	}
}

func TestExcelImagesHandlerMockUpstreamEndToEnd(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 77303
	pngBytes := newExcelImagesHandlerPNG(t)
	pngBase64 := base64.StdEncoding.EncodeToString(pngBytes)
	for _, tc := range []struct {
		name, path string
		multipart  bool
	}{
		{"generation_json", "/v1/images/generations", false},
		{"edit_json", "/v1/images/edits", false},
		{"edit_multipart", "/v1/images/edits", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := &excelImagesHandlerUpstream{openAIHandlerHTTPUpstreamStub: openAIHandlerHTTPUpstreamStub{
				statusCode: http.StatusOK, headers: http.Header{"Content-Type": {"application/json"}},
				body: `{"data":[{"b64_json":"` + pngBase64 + `"}],"usage":{"input_tokens":3,"output_tokens":7}}`,
			}}
			h := newExcelImagesHandler(t, groupID, newExcelImagesHandlerAccounts(groupID), upstream)
			payload := map[string]any{"model": "gpt-image-2", "prompt": "draw a red square", "n": 1, "size": "1024x1024", "quality": "high"}
			editing := tc.path == "/v1/images/edits"
			if editing {
				payload["image"] = "data:image/png;base64," + pngBase64
			}
			body, err := json.Marshal(payload)
			require.NoError(t, err)
			rec, c := newOpenAIImagesHandlerTestContext(groupID, tc.path, string(body))
			if tc.multipart {
				var buf bytes.Buffer
				writer := multipart.NewWriter(&buf)
				for _, field := range [][2]string{{"model", "gpt-image-2"}, {"prompt", "draw a red square"}, {"n", "1"}, {"size", "1024x1024"}, {"quality", "high"}} {
					require.NoError(t, writer.WriteField(field[0], field[1]))
				}
				part, err := writer.CreatePart(textproto.MIMEHeader{
					"Content-Disposition": {`form-data; name="image"; filename="source.png"`},
					"Content-Type":        {"image/png"},
				})
				require.NoError(t, err)
				_, err = part.Write(pngBytes)
				require.NoError(t, err)
				require.NoError(t, writer.Close())
				c.Request = httptest.NewRequest(http.MethodPost, tc.path, &buf)
				c.Request.Header.Set("Content-Type", writer.FormDataContentType())
			}
			// Start at the public handler: parsing, scheduler and planner are not bypassed.
			h.Images(c)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Equal(t, pngBase64, gjson.Get(rec.Body.String(), "data.0.b64_json").String())
			require.Len(t, gjson.Get(rec.Body.String(), "data").Array(), 1)
			require.True(t, service.OpenAIImagesEndpointFromContext(c.Request.Context()))
			require.Equal(t, []int64{77301}, upstream.accountIDs, "egress uses the parent resource")
			require.Equal(t, []int{4}, upstream.concurrencies)
			require.Equal(t, []string{"http://shadow-proxy.invalid:8081"}, upstream.proxies)
			require.Len(t, upstream.requests, 1)
			req := upstream.requests[0]
			require.Equal(t, http.MethodPost, req.Method)
			require.Equal(t, "https://bps.openai.com/basispoints/api/images/"+map[bool]string{false: "generations", true: "edits"}[editing], req.URL.String())
			require.Equal(t, "Bearer fixture-parent-token", req.Header.Get("Authorization"))
			require.Equal(t, "fixture-parent-account", req.Header.Get("ChatGPT-Account-ID"))
			require.Equal(t, "excel", req.Header.Get("X-OpenAI-Internal-Basispoints-Client-Editor"))
			require.Nil(t, req.GetBody, "image submissions must not be replayed")
			if editing {
				require.NoError(t, req.ParseMultipartForm(1<<20))
				t.Cleanup(func() { _ = req.MultipartForm.RemoveAll() })
				require.Len(t, req.MultipartForm.File, 1)
				require.Len(t, req.MultipartForm.File["image"], 1)
				file := req.MultipartForm.File["image"][0]
				require.Equal(t, "image/webp", file.Header.Get("Content-Type"))
				require.True(t, strings.HasSuffix(file.Filename, ".webp"))
				reader, err := file.Open()
				require.NoError(t, err)
				data, err := io.ReadAll(reader)
				require.NoError(t, err)
				require.NoError(t, reader.Close())
				require.Equal(t, "image/webp", http.DetectContentType(data))
				for key, want := range map[string]string{"model": "gpt-image-2", "prompt": "draw a red square\n图片尺寸: 1024x1024", "output_format": "png", "n": "1", "quality": "high", "size": "auto", "background": "auto"} {
					require.Equal(t, want, req.FormValue(key), key)
				}
			} else {
				require.Equal(t, "application/json", req.Header.Get("Content-Type"))
				require.JSONEq(t, `{"model":"gpt-image-2","prompt":"draw a red square\n图片尺寸: 1024x1024","output_format":"png","n":1,"size":"auto","quality":"high","background":"auto"}`, string(upstream.bodies[0]))
			}
		})
	}
}

func TestExcelImagesHandlerUnauthorizedSwitchesAccounts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 77303
	accounts := newExcelImagesHandlerAccounts(groupID)
	accounts[0].Credentials["refresh_token"] = "fixture-refresh-token"
	second := newExcelImagesHandlerAccounts(groupID)
	second[0].ID += 10
	second[1].ID += 10
	second[1].ParentAccountID = &second[0].ID
	second[1].Priority++
	accounts = append(accounts, second...)
	pngBase64 := base64.StdEncoding.EncodeToString(newExcelImagesHandlerPNG(t))
	upstream := &excelImagesHandlerUpstream{openAIHandlerHTTPUpstreamStub: openAIHandlerHTTPUpstreamStub{
		responses: []openAIHandlerHTTPUpstreamStub{
			{statusCode: http.StatusUnauthorized, body: `{"error":{"type":"invalid_request_error","code":"employee_api_key_requires_corporate_network","message":"Your IP is not authorized to make this request."}}`},
			{statusCode: http.StatusOK, headers: http.Header{"Content-Type": {"application/json"}}, body: `{"data":[{"b64_json":"` + pngBase64 + `"}],"usage":{"input_tokens":3,"output_tokens":7}}`},
		},
	}}
	h := newExcelImagesHandler(t, groupID, accounts, upstream)
	rec, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/images/generations", `{"model":"gpt-image-2","prompt":"draw a square"}`)
	h.Images(c)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, []int64{accounts[0].ID, second[0].ID}, upstream.accountIDs)
	require.Len(t, upstream.requests, 2)
	require.Len(t, gjson.Get(rec.Body.String(), "data").Array(), 1)
	require.Equal(t, pngBase64, gjson.Get(rec.Body.String(), "data.0.b64_json").String())
	require.False(t, gjson.Get(rec.Body.String(), "error").Exists())
	require.NotContains(t, rec.Body.String(), "corporate_network")
}

func TestExcelImagesHandlerMixedPoolStreamUsesExcelPriority(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 77303
	pngBase64 := base64.StdEncoding.EncodeToString(newExcelImagesHandlerPNG(t))
	for _, path := range []string{"/v1/images/generations", "/v1/images/edits"} {
		t.Run(path, func(t *testing.T) {
			accounts := newExcelImagesHandlerAccounts(groupID)
			other := newOpenAIResponsesNativeAndImagesAPIKeyAccount(77306, groupID, []any{"images_generations", "images_edits"})
			other.Priority = 10
			accounts = append(accounts, other)
			upstream := &excelImagesHandlerUpstream{openAIHandlerHTTPUpstreamStub: openAIHandlerHTTPUpstreamStub{
				statusCode: http.StatusOK, headers: http.Header{"Content-Type": {"application/json"}},
				body: `{"data":[{"b64_json":"` + pngBase64 + `"}],"usage":{"input_tokens":3,"output_tokens":7}}`,
			}}
			h := newExcelImagesHandler(t, groupID, accounts, upstream)
			payload := map[string]any{"model": "gpt-image-2", "prompt": "draw a red square", "stream": true}
			if path == "/v1/images/edits" {
				payload["image"] = "data:image/png;base64," + pngBase64
			}
			body, err := json.Marshal(payload)
			require.NoError(t, err)
			rec, c := newOpenAIImagesHandlerTestContext(groupID, path, string(body))
			h.Images(c)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Contains(t, rec.Header().Get("Content-Type"), "text/event-stream")
			event := "image_generation.completed"
			if path == "/v1/images/edits" {
				event = "image_edit.completed"
			}
			require.Contains(t, rec.Body.String(), event)
			require.Contains(t, rec.Body.String(), pngBase64)
			require.Equal(t, []int64{77301}, upstream.accountIDs, "Excel shares the priority pool and calls upstream through its parent")
			require.Len(t, upstream.requests, 1)
			req := upstream.requests[0]
			require.Equal(t, strings.Replace(path, "/v1/", "/basispoints/api/", 1), req.URL.Path)
			require.Equal(t, "bps.openai.com", req.URL.Host)
			require.Equal(t, []string{"http://shadow-proxy.invalid:8081"}, upstream.proxies)
			require.Zero(t, h.gatewayService.SnapshotOpenAIAccountSchedulerMetrics().AccountSwitchTotal)
		})
	}
}

func TestExcelShadowCooldownAdmissionFromRealResponsesAndChatHandlers(t *testing.T) {
	resetAt := time.Now().Add(time.Hour)
	for _, ingress := range []string{"/v1/responses", "/responses", "/v1/chat/completions"} {
		for _, mixed := range []bool{false, true} {
			parentID, shadowID, groupID, otherID := int64(77201), int64(77202), int64(77203), int64(77204)
			accounts := []service.Account{
				{ID: parentID, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: false, Concurrency: 2, Credentials: map[string]any{"access_token": "test-parent"}},
				{ID: shadowID, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Concurrency: 2, Priority: -100, GroupIDs: []int64{groupID}, ParentAccountID: &parentID, UpstreamProtocol: service.UpstreamProtocolExcel, QuotaDimension: service.QuotaDimensionGlobal, Credentials: map[string]any{"model_mapping": map[string]any{"gpt-image-2": "gpt-image-2", "gpt-5.4": "gpt-5.4"}}},
			}
			accounts[1].RateLimitResetAt = &resetAt
			if mixed {
				accounts = append(accounts, service.Account{ID: otherID, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Concurrency: 2, Priority: 10, GroupIDs: []int64{groupID}, Extra: map[string]any{openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceResponses)}, Credentials: map[string]any{"api_key": "fixture", "openai_capabilities": []any{"chat_completions", "images_generations"}}})
			}
			upstream := &openAIHandlerHTTPUpstreamStub{statusCode: http.StatusOK, headers: http.Header{"Content-Type": {"application/json"}}, body: `{"data":[{"b64_json":"ZGF0YQ=="}],"usage":{"input_tokens":1,"output_tokens":1}}`}
			body := `{"model":"gpt-5.4","input":"draw a cat","tools":[{"type":"image_generation"}]}`
			if ingress == "/v1/chat/completions" {
				body = `{"model":"gpt-image-2","messages":[{"role":"user","content":"draw a cat"}]}`
			}
			h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, &config.Config{Excel: config.DefaultExcelConfig()}, upstream, nil)
			rec, c := newOpenAIImagesHandlerTestContext(groupID, ingress, body)
			if ingress == "/v1/chat/completions" {
				h.ChatCompletions(c)
			} else {
				h.Responses(c)
			}
			require.True(t, service.OpenAIImageGenerationIntentFromContext(c.Request.Context()), ingress)
			require.False(t, service.OpenAIImagesEndpointFromContext(c.Request.Context()), ingress)
			if mixed {
				require.NotEmpty(t, upstream.accountIDs, ingress+": "+rec.Body.String())
				for _, id := range upstream.accountIDs {
					require.Equal(t, otherID, id, ingress)
				}
			} else {
				require.Empty(t, upstream.accountIDs, ingress)
				require.Empty(t, upstream.requests, ingress)
			}
		}
	}
}

func TestExcelImagesHTTPErrorCodeHandler(t *testing.T) {
	const groupID int64 = 77303
	for _, path := range []string{"/v1/images/generations", "/v1/responses"} {
		for _, tc := range []struct {
			name, body, wantCode string
		}{
			{"flat moderation", `{"code":"moderation_blocked","message":"blocked"}`, "moderation_blocked"},
			{"numeric flat", `{"code":400,"message":"blocked"}`, "400"},
			{"nested wins", `{"error":{"code":"nested","message":"blocked"},"code":"flat"}`, "nested"},
			{"detail wins", `{"error":{"message":"blocked"},"detail":{"code":"nested"},"code":"flat"}`, "nested"},
			{"object omitted", `{"code":{"private":"diagnostic"},"message":"blocked"}`, ""},
			{"array omitted", `{"code":["private"],"message":"blocked"}`, ""},
			{"boolean omitted", `{"code":true,"message":"blocked"}`, ""},
			{"null omitted", `{"code":null,"message":"blocked"}`, ""},
			{"unavailable display", `{"code":"image_generation_unavailable","message":"blocked"}`, "image_generation_unavailable"},
		} {
			t.Run(path+"/"+tc.name, func(t *testing.T) {
				upstream := &excelImagesHandlerUpstream{openAIHandlerHTTPUpstreamStub: openAIHandlerHTTPUpstreamStub{
					statusCode: http.StatusBadRequest,
					headers:    http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {"req_flat_excel_error"}},
					body:       tc.body,
				}}
				h := newExcelImagesHandler(t, groupID, newExcelImagesHandlerAccounts(groupID), upstream)
				body := `{"model":"gpt-image-2","prompt":"draw a square"}`
				if path == "/v1/responses" {
					body = `{"model":"gpt-image-2","input":"draw a square","tools":[{"type":"image_generation"}]}`
				}
				recorder, c := newOpenAIImagesHandlerTestContext(groupID, path, body)
				if path == "/v1/responses" {
					h.Responses(c)
				} else {
					h.Images(c)
				}
				require.Len(t, upstream.requests, 1, "must exercise the real Excel HTTP adapter and terminal handler")
				require.Contains(t, upstream.lastReq.URL.Path, "/basispoints/api/images/generations")
				require.Equal(t, []int64{77301}, upstream.accountIDs)
				require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
				require.Equal(t, "req_flat_excel_error", recorder.Header().Get("X-Request-Id"))
				require.Equal(t, "blocked", gjson.Get(recorder.Body.String(), "error.message").String())
				require.Equal(t, tc.wantCode, gjson.Get(recorder.Body.String(), "error.code").String())
				if tc.wantCode == "" {
					require.False(t, gjson.Get(recorder.Body.String(), "error.code").Exists())
				}
				require.NotContains(t, recorder.Body.String(), "private")
			})
		}
	}
}

func TestExcelImageSafetyErrorOutput(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 77303
	const message = "Your request was rejected by the safety system. safety_violations=[sexual]."
	const requestID = "req-excel-safety-output"
	const upstreamError = "openai images upstream error: moderation_blocked: " + message
	for _, tc := range []struct {
		name, path, body string
		stream           bool
		recordUsage      bool
		httpError        bool
		ruleFailover     bool
		wantStatus       int
		wantMessage      string
	}{
		{name: "images_json", path: "/v1/images/generations", body: `{"model":"gpt-image-2","prompt":"draw a square"}`, recordUsage: true, wantStatus: http.StatusBadGateway, wantMessage: "Upstream request failed"},
		{name: "images_rule_failover", path: "/v1/images/generations", body: `{"model":"gpt-image-2","prompt":"draw a square"}`, httpError: true, ruleFailover: true, wantStatus: http.StatusBadGateway, wantMessage: "Upstream request failed"},
		{name: "responses_sse", path: "/v1/responses", body: `{"model":"gpt-image-2","input":"draw a square","tools":[{"type":"image_generation"}],"stream":true}`, stream: true, recordUsage: true, wantStatus: http.StatusOK, wantMessage: upstreamError},
		{name: "images_http_error", path: "/v1/images/generations", body: `{"model":"gpt-image-2","prompt":"draw a square"}`, httpError: true, wantStatus: http.StatusBadRequest, wantMessage: message},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec, c := newOpenAIImagesHandlerTestContext(groupID, tc.path, tc.body)
			body := `{"data":[{"error":{"type":"upstream_error","code":"moderation_blocked","message":"` + message + `","status":400}}],"usage":{"input_tokens":3,"output_tokens":7}}`
			headers := http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {requestID}}
			upstream := &excelImagesHandlerUpstream{openAIHandlerHTTPUpstreamStub: openAIHandlerHTTPUpstreamStub{
				statusCode: http.StatusOK, headers: headers, body: body,
			}}
			accounts := newExcelImagesHandlerAccounts(groupID)
			if tc.httpError {
				upstream.statusCode = http.StatusBadRequest
				upstream.body = `{"error":{"type":"upstream_error","code":"moderation_blocked","message":"` + message + `"}}`
			}
			if tc.ruleFailover {
				accounts[1].Credentials["temp_unschedulable_enabled"] = true
				accounts[1].Credentials["temp_unschedulable_rules"] = []any{map[string]any{
					"error_code": http.StatusBadRequest, "keywords": []any{"safety_violations"}, "duration_minutes": 1,
				}}
			}
			usageRepo := &openAIHandlerUsageLogRepoStub{created: make(chan *service.UsageLog, 1)}
			h := newExcelImagesHandler(t, groupID, accounts, upstream, usageRepo)
			if tc.path == "/v1/responses" {
				h.Responses(c)
			} else {
				h.Images(c)
			}
			output := rec.Body.String()
			require.Equal(t, tc.wantStatus, rec.Code, output)
			terminalPayload := gjson.Parse(output)
			errorObj := terminalPayload.Get("error")
			if tc.stream {
				require.Equal(t, 1, strings.Count(output, "event: response.failed\n"), output)
				for _, line := range strings.Split(output, "\n") {
					if !strings.HasPrefix(line, "data: ") {
						continue
					}
					event := gjson.Parse(strings.TrimPrefix(line, "data: "))
					if candidate := event.Get("response.error"); candidate.Exists() {
						terminalPayload, errorObj = event, candidate
						require.True(t, event.Get("response.usage").Exists())
					}
				}
				require.True(t, service.OpenAIImageStreamErrorCommunicated(c))
				require.NotContains(t, output, "event: response.completed\n")
				require.NotContains(t, output, "[DONE]")
				value, exists := c.Get(service.OpsStreamErrorKey)
				require.True(t, exists)
				streamError, ok := value.(service.OpsStreamError)
				require.True(t, ok)
				require.Equal(t, "upstream_error", streamError.ErrType)
				require.Equal(t, upstreamError, streamError.Message)
				require.Equal(t, http.StatusBadGateway, streamError.IntendedStatus)
				require.Empty(t, streamError.Code)
			}
			require.Equal(t, "image_generation_user_error", errorObj.Get("type").String(), output)
			require.Equal(t, "content_policy_violation", errorObj.Get("code").String(), output)
			require.Equal(t, tc.wantMessage, errorObj.Get("message").String(), output)
			if tc.httpError {
				require.Equal(t, requestID, rec.Header().Get("X-Request-Id"))
				require.Equal(t, http.StatusBadRequest, c.GetInt(service.OpsUpstreamStatusCodeKey))
				require.Equal(t, message, c.GetString(service.OpsUpstreamErrorMessageKey))
				if tc.ruleFailover {
					require.Empty(t, c.GetString(service.OpsUpstreamErrorDetailKey))
				} else {
					require.Equal(t, upstreamError, c.GetString(service.OpsUpstreamErrorDetailKey))
				}
			} else {
				require.Empty(t, rec.Header().Get("X-Request-Id"))
				require.Zero(t, c.GetInt(service.OpsUpstreamStatusCodeKey))
				require.Empty(t, c.GetString(service.OpsUpstreamErrorMessageKey))
				require.Empty(t, c.GetString(service.OpsUpstreamErrorDetailKey))
			}
			if tc.ruleFailover {
				require.Equal(t, "failover_exhausted", errorObj.Get("reason").String())
				require.Equal(t, int64(http.StatusBadRequest), errorObj.Get("metadata.upstream_status_code").Int())
				require.Equal(t, requestID, errorObj.Get("metadata.upstream_request_id").String())
			} else {
				require.False(t, errorObj.Get("reason").Exists())
				require.False(t, errorObj.Get("metadata").Exists())
			}
			require.False(t, errorObj.Get("metadata.retryable").Exists())
			require.False(t, terminalPayload.Get("retryable").Exists())
			require.False(t, c.GetBool(excelImageSafetyViolationOutputKey))
			if tc.recordUsage {
				usage := awaitOpenAIHandlerUsageLog(t, usageRepo.created)
				require.Equal(t, 3, usage.InputTokens)
				require.Equal(t, 7, usage.OutputTokens)
				require.Equal(t, requestID, usage.RequestID)
				require.Equal(t, 1, usageRepo.snapshot().calls)
			}
			require.Len(t, upstream.requests, 1)
			require.Zero(t, h.gatewayService.SnapshotOpenAIAccountSchedulerMetrics().AccountSwitchTotal)
		})
	}
}

func TestExcelImagesDisconnectedBillingEligibility(t *testing.T) {
	for _, endpoint := range []string{"/basispoints/api/images/generations", "/basispoints/api/images/edits"} {
		result := &service.OpenAIForwardResult{UpstreamEndpoint: endpoint, ImageCount: 1, ClientDisconnected: true}
		require.True(t, hasBillableCodexImagesResult(result), "completed images stay billable after downstream disconnect")
		result.ImageCount = 0
		require.False(t, hasBillableCodexImagesResult(result))
		result.ImageCount = 1
		result.UpstreamError = true
		require.False(t, hasBillableCodexImagesResult(result))
		result.BillableFailure = true
		require.True(t, hasBillableCodexImagesResult(result))
		result.ImageCount = 0
		result.ResponsesFinalUsageCaptured = true
		require.True(t, hasBillableCodexImagesResult(result), "measured zero usage remains recordable on protocol failure")
		result.Stream = true
		require.True(t, responsesImageRouteHasReliableUsage(result))
		require.Empty(t, responsesImageRouteNoBillingReason(result))
	}
	require.False(t, hasBillableCodexImagesResult(nil))
	require.False(t, hasBillableCodexImagesResult(&service.OpenAIForwardResult{UpstreamEndpoint: "/v1/images/generations", ImageCount: 1}))
	require.True(t, hasBillableCodexImagesResult(&service.OpenAIForwardResult{UpstreamEndpoint: "/backend-api/codex/images/generations", ImageCount: 1}))
}
