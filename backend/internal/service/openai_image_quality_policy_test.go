package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func qualityPolicyTask(t *testing.T, options string) *OpenAIImageTask {
	t.Helper()
	body := []byte(`{"model":"gpt-image-2","input":"draw"` + options + `}`)
	task, err := ParseOpenAIResponsesImageTask(body)
	require.NoError(t, err)
	return task
}

func TestOpenAIImageQualityPolicyPriority(t *testing.T) {
	for _, tc := range []struct {
		name, options, original, quality, source string
	}{
		{"top quality", `,"quality":"medium","tools":[{"type":"image_generation","quality":"high"}],"reasoning":{"effort":"max"},"reasoning_effort":"low"`, "medium", "medium", "quality"},
		{"tool quality", `,"tools":[{"type":"web_search"},{"type":"image_generation","quality":"medium"},{"type":"image_generation","quality":"low"}],"reasoning":{"effort":"high"}`, "medium", "medium", "tool.quality"},
		{"nested effort", `,"reasoning":{"effort":"minimal"},"reasoning_effort":"high"`, "minimal", "low", "reasoning.effort"},
		{"flat effort", `,"reasoning_effort":"medium"`, "medium", "medium", "reasoning_effort"},
		{"quality auto", `,"quality":"auto","reasoning":{"effort":"max"}`, "auto", "auto", "quality"},
		{"tool auto", `,"tools":[{"type":"image_generation","quality":"auto"}],"reasoning_effort":"max"`, "auto", "auto", "tool.quality"},
		{"empty quality", `,"quality":"","reasoning_effort":"medium"`, "medium", "medium", "reasoning_effort"},
		{"non-string quality", `,"quality":false,"reasoning_effort":"medium"`, "medium", "medium", "reasoning_effort"},
		{"invalid effort", `,"reasoning":{"effort":"unknown"},"reasoning_effort":"medium"`, "medium", "medium", "reasoning_effort"},
		{"none", `,"reasoning_effort":"none"`, "none", "", "reasoning_effort"},
		{"omitted", ``, "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := qualityPolicyTask(t, tc.options)
			require.NoError(t, ApplyOpenAIImageTaskReasoningEffortPolicy(task, "", nil, ""))
			require.Equal(t, tc.quality, task.Quality)
			require.Equal(t, tc.original, valueOfOpenAIImageString(task.RequestedReasoningEffort()))
			require.Equal(t, tc.source, task.originalQualitySource)
			require.False(t, gjson.GetBytes(task.Body, "reasoning.effort").Exists())
			require.False(t, gjson.GetBytes(task.Body, "reasoning_effort").Exists())
			if openAIImageResponsesBodyImageTool(task.Body).Exists() {
				require.False(t, gjson.GetBytes(task.Body, "quality").Exists())
				for _, tool := range gjson.GetBytes(task.Body, "tools").Array() {
					if tool.Get("type").String() == "image_generation" {
						require.Equal(t, tc.quality, tool.Get("quality").String())
					}
				}
			} else {
				require.Equal(t, tc.quality, gjson.GetBytes(task.Body, "quality").String())
			}
		})
	}
}

func TestOpenAIImageQualityPolicyMappingAndCeiling(t *testing.T) {
	for _, tc := range []struct {
		name, input, to, max, overLimit, quality string
		denied, compatibility                    bool
	}{
		{name: "map then cap", input: "low", to: "max", max: "medium", quality: "medium"},
		{name: "mapped below cap", input: "high", to: "low", max: "medium", overLimit: "deny", quality: "low"},
		{name: "mapping deny", input: "medium", to: "deny", denied: true},
		{name: "none mapping", input: "none", to: "medium", quality: "medium"},
		{name: "none deny", input: "none", to: "deny", denied: true},
		{name: "compatibility none remains omitted", input: "none", max: "minimal", overLimit: "deny", compatibility: true},
		{name: "native none remains adapter-owned", input: "none", max: "minimal", overLimit: "deny", quality: "none"},
		{name: "compatibility minimal converts", input: "minimal", max: "minimal", overLimit: "deny", quality: "low", compatibility: true},
		{name: "native minimal remains adapter-owned", input: "minimal", max: "low", overLimit: "deny", quality: "minimal"},
		{name: "native minimal mapping", input: "minimal", to: "medium", quality: "medium"},
		{name: "max downgrade", input: "max", max: "high", quality: "high"},
		{name: "xhigh deny", input: "xhigh", max: "high", overLimit: "deny", denied: true},
		{name: "auto bypasses none rule", input: "auto", to: "deny", max: "minimal", overLimit: "deny", quality: "auto"},
		{name: "omitted bypasses none rule", to: "deny", max: "minimal", overLimit: "deny"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options := ""
			if tc.input != "" {
				field := "quality"
				if tc.compatibility {
					field = "reasoning_effort"
				}
				options = fmt.Sprintf(`,%q:%q`, field, tc.input)
			}
			task := qualityPolicyTask(t, options)
			var mappings []ReasoningEffortMapping
			if tc.to != "" {
				from := tc.input
				if from == "" || from == "auto" {
					from = "none"
				}
				mappings = []ReasoningEffortMapping{{From: from, To: tc.to}}
			}
			before := cloneOpenAIImageBytes(task.Body)
			err := ApplyOpenAIImageTaskReasoningEffortPolicy(task, tc.max, mappings, tc.overLimit)
			if tc.denied {
				require.True(t, IsReasoningEffortPolicyDenied(err))
				require.Equal(t, before, task.Body)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.quality, task.Quality)
		})
	}
}

func TestOpenAIImageQualityPolicyOriginalModelAndRetry(t *testing.T) {
	for _, match := range []struct{ kind, model string }{{"exact", "client-image"}, {"prefix", "client-"}, {"suffix", "-image"}} {
		t.Run(match.kind, func(t *testing.T) {
			task := qualityPolicyTask(t, `,"quality":"high"`)
			task.ReasoningEffortRequestModel = "client-image"
			mappings := []ReasoningEffortMapping{{From: "high", To: "medium", MatchType: match.kind, Model: match.model}, {From: "medium", To: "low"}}
			require.NoError(t, ApplyOpenAIImageTaskReasoningEffortPolicy(task, "", mappings, ""))
			require.Equal(t, "medium", task.Quality)
			cloned := cloneOpenAIImageTask(task)
			require.NotSame(t, task.originalQuality, cloned.originalQuality)
			require.Equal(t, task.ReasoningEffortRequestModel, cloned.ReasoningEffortRequestModel)
			require.NoError(t, ApplyOpenAIImageTaskReasoningEffortPolicy(cloned, "", mappings, ""))
			require.Equal(t, "medium", cloned.Quality, "retry must not map medium to low")
			for _, model := range []string{"gpt-image-1", "gpt-image-2.5-flare"} {
				prepared, err := PrepareOpenAIImageTaskQualityForUpstream(cloned, model, OpenAIImageProtocolImages)
				require.NoError(t, err)
				require.Equal(t, "medium", prepared.Quality)
				require.Equal(t, "high", *prepared.RequestedReasoningEffort())
			}
			require.NoError(t, ApplyOpenAIImageTaskReasoningEffortPolicy(cloned, "", []ReasoningEffortMapping{{From: "high", To: "low"}}, ""))
			require.Equal(t, "low", cloned.Quality)
			require.NoError(t, ApplyOpenAIImageTaskReasoningEffortPolicy(cloned, "", nil, ""))
			require.Equal(t, "high", cloned.Quality, "group with no policy restores the inbound quality")
			require.Equal(t, "high", gjson.GetBytes(cloned.Body, "quality").String())
			require.Equal(t, "medium", task.Quality)
		})
	}
}

func TestOpenAIImageQualityClonePreservesOriginalSnapshotPresence(t *testing.T) {
	for _, tc := range []struct {
		name     string
		original *string
	}{
		{name: "uncaptured"},
		{name: "captured omission", original: new(string)},
		{name: "captured medium", original: optionalTrimmedStringPtr("medium")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := &OpenAIImageTask{Model: "gpt-image-2", originalQuality: tc.original}
			cloned := cloneOpenAIImageTask(task)
			if tc.original == nil {
				require.Nil(t, cloned.originalQuality)
				return
			}
			require.NotNil(t, cloned.originalQuality)
			require.NotSame(t, task.originalQuality, cloned.originalQuality)
			require.Equal(t, *task.originalQuality, *cloned.originalQuality)
			*cloned.originalQuality = "changed"
			require.NotEqual(t, *task.originalQuality, *cloned.originalQuality)
		})
	}
}

func TestOpenAIImageQualityCloneKeepsOmissionThroughProviderDefault(t *testing.T) {
	task := excelImageTaskFixture()
	require.NoError(t, ApplyOpenAIImageTaskReasoningEffortPolicy(task, "", nil, ""))
	require.NotNil(t, task.originalQuality)
	require.Empty(t, *task.originalQuality)
	prepared, err := prepareExcelImageTask(task)
	require.NoError(t, err)
	require.Equal(t, "auto", prepared.Quality)
	cloned := cloneOpenAIImageTask(prepared)
	require.NotNil(t, cloned.originalQuality)
	require.Empty(t, *cloned.originalQuality)
	require.Nil(t, cloned.RequestedReasoningEffort())
	require.NoError(t, ApplyOpenAIImageTaskReasoningEffortPolicy(cloned, "minimal", []ReasoningEffortMapping{{From: "none", To: "deny"}}, "deny"))
	require.Empty(t, cloned.Quality)
	require.Nil(t, cloned.RequestedReasoningEffort())
	retried, err := prepareExcelImageTask(cloned)
	require.NoError(t, err)
	require.Equal(t, "auto", retried.Quality)
	require.NotNil(t, retried.originalQuality)
	require.Empty(t, *retried.originalQuality)
	require.Nil(t, retried.RequestedReasoningEffort())
}

func TestOpenAIImageQualityPolicyProviderCapabilities(t *testing.T) {
	for _, input := range []string{"xhigh", "max"} {
		for _, tc := range []struct {
			model    string
			protocol OpenAIImageProtocol
			extended bool
		}{
			{"gpt-image-1", OpenAIImageProtocolImages, false},
			{"gpt-image-2", OpenAIImageProtocolResponses, false},
			{"gpt-image-2.5", OpenAIImageProtocolImages, false},
			{"gpt-image-2.5-flare-future", OpenAIImageProtocolImages, false},
			{"gpt-image-2.5-flare", OpenAIImageProtocolImages, true},
			{"gpt-image-2.5-flare-2026-09-08", OpenAIImageProtocolResponses, true},
			{"gpt-image-2.5-sunburst", OpenAIImageProtocolChatCompletions, true},
			{"gpt-image-2.5-sunburst-2026-09-08", OpenAIImageProtocolImages, true},
			{"gpt-image-2.5-flare", OpenAIImageProtocolExcel, false},
			{"gpt-image-2.5-sunburst", OpenAIImageProtocolFireFly, false},
			{"gpt-image-2.5-flare", OpenAIImageProtocolBackend, false},
		} {
			t.Run(input+"/"+tc.model+"/"+string(tc.protocol), func(t *testing.T) {
				task := qualityPolicyTask(t, fmt.Sprintf(`,"reasoning_effort":%q`, input))
				require.NoError(t, ApplyOpenAIImageTaskReasoningEffortPolicy(task, "", nil, ""))
				prepared, err := PrepareOpenAIImageTaskQualityForUpstream(task, tc.model, tc.protocol)
				require.NoError(t, err)
				want := "high"
				if tc.extended {
					want = input
				}
				require.Equal(t, want, prepared.Quality)
				require.Equal(t, input, *prepared.RequestedReasoningEffort())
				require.Equal(t, input, task.Quality)
			})
		}
	}
	for _, input := range []string{"standard", "hd", "none", "minimal", "xhigh", "max"} {
		t.Run("native/"+input, func(t *testing.T) {
			task := qualityPolicyTask(t, fmt.Sprintf(`,"quality":%q`, input))
			require.NoError(t, ApplyOpenAIImageTaskReasoningEffortPolicy(task, "", nil, ""))
			prepared, err := PrepareOpenAIImageTaskQualityForUpstream(task, "gpt-image-1", OpenAIImageProtocolImages)
			require.NoError(t, err)
			require.Equal(t, input, prepared.Quality)
			require.Equal(t, input, gjson.GetBytes(prepared.Body, "quality").String())
		})
	}
	for _, input := range []string{"none", "minimal"} {
		t.Run("native tool/"+input, func(t *testing.T) {
			task := qualityPolicyTask(t, fmt.Sprintf(`,"tools":[{"type":"image_generation","quality":%q}],"reasoning_effort":"high"`, input))
			require.NoError(t, ApplyOpenAIImageTaskReasoningEffortPolicy(task, "", nil, ""))
			prepared, err := PrepareOpenAIImageTaskQualityForUpstream(task, "gpt-image-1", OpenAIImageProtocolResponses)
			require.NoError(t, err)
			require.Equal(t, input, prepared.Quality)
			require.Equal(t, input, gjson.GetBytes(prepared.Body, "tools.0.quality").String())
			require.Equal(t, input, *prepared.RequestedReasoningEffort())
		})
	}
	task := qualityPolicyTask(t, `,"quality":"medium"`)
	require.NoError(t, ApplyOpenAIImageTaskReasoningEffortPolicy(task, "", []ReasoningEffortMapping{{From: "medium", To: "max"}}, ""))
	prepared, err := PrepareOpenAIImageTaskQualityForUpstream(task, "gpt-image-1", OpenAIImageProtocolImages)
	require.NoError(t, err)
	require.Equal(t, "high", prepared.Quality, "policy output is provider-compatible even for native input")
}

func TestOpenAIImageQualityPolicyIngressAndScope(t *testing.T) {
	chat, err := ParseOpenAIChatCompletionsImageTask([]byte(`{"model":"gpt-image-2","messages":[{"role":"user","content":"draw"}],"reasoning_effort":"medium"}`))
	require.NoError(t, err)
	require.Equal(t, "medium", *chat.RequestedReasoningEffort())
	require.NoError(t, ApplyOpenAIImageTaskReasoningEffortPolicy(chat, "", nil, ""))
	require.Equal(t, "medium", gjson.GetBytes(chat.Body, "quality").String())
	require.True(t, chat.HasNativeOptions)
	require.Equal(t, OpenAIImagesCapabilityNative, chat.ImagesCapability)
	none := qualityPolicyTask(t, `,"reasoning_effort":"none"`)
	require.NoError(t, ApplyOpenAIImageTaskReasoningEffortPolicy(none, "", []ReasoningEffortMapping{{From: "none", To: "medium"}}, ""))
	require.True(t, none.HasNativeOptions)
	require.Equal(t, OpenAIImagesCapabilityNative, none.ImagesCapability)
	require.NoError(t, ApplyOpenAIImageTaskReasoningEffortPolicy(none, "", nil, ""))
	require.False(t, none.HasNativeOptions)
	require.Equal(t, OpenAIImagesCapabilityBasic, none.ImagesCapability)
	alias, err := OpenAIImagesRequestToTask(&OpenAIImagesRequest{Model: "public-alias", RequestModel: "gpt-image-2", Quality: "high", Prompt: "draw"}, []byte(`{"model":"public-alias","quality":"high"}`))
	require.NoError(t, err)
	alias.ReasoningEffortRequestModel = "public-alias"
	require.NoError(t, ApplyOpenAIImageTaskReasoningEffortPolicy(alias, "", []ReasoningEffortMapping{{From: "high", To: "medium", Model: "public-alias", MatchType: "exact"}}, ""))
	require.Equal(t, "medium", alias.Quality)
	for _, model := range []string{"gpt-5", "seedream-4.0", "grok-imagine-image"} {
		task := &OpenAIImageTask{Model: model, Quality: "high", Body: []byte(`{"quality":"high","reasoning":{"effort":"max"},"tools":[{"type":"image_generation","quality":"low"}]}`)}
		before := cloneOpenAIImageBytes(task.Body)
		require.NoError(t, ApplyOpenAIImageTaskReasoningEffortPolicy(task, "low", []ReasoningEffortMapping{{From: "high", To: "deny"}}, "deny"))
		require.Equal(t, before, task.Body)
		require.Equal(t, "high", task.Quality)
		require.Nil(t, task.RequestedReasoningEffort())
	}
}

func TestOpenAIImageQualityPolicyPreservesBackendGroupDowngrade(t *testing.T) {
	for _, mapped := range []bool{false, true} {
		t.Run(fmt.Sprintf("mapped=%t", mapped), func(t *testing.T) {
			body := []byte(`{"model":"gpt-image-2","prompt":"draw","quality":"high"}`)
			parsed := &OpenAIImagesRequest{Model: "gpt-image-2", Prompt: "draw", N: 1, Quality: "high", HasNativeOptions: true, RequiredCapability: OpenAIImagesCapabilityNative, Endpoint: openAIImagesGenerationsEndpoint, ContentType: "application/json", Body: body}
			downgradeOpenAIImagesRequestForBackend(parsed)
			task, err := OpenAIImagesRequestToTask(parsed, body)
			require.NoError(t, err)
			var mappings []ReasoningEffortMapping
			if mapped {
				mappings = []ReasoningEffortMapping{{From: "high", To: "medium"}}
			}
			require.NoError(t, ApplyOpenAIImageTaskReasoningEffortPolicy(task, "", mappings, ""))
			require.Equal(t, "high", *task.RequestedReasoningEffort())
			require.Empty(t, task.Quality)
			require.Equal(t, OpenAIImagesCapabilityBasic, task.ImagesCapability)
			require.False(t, gjson.GetBytes(task.Body, "quality").Exists())
			plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: testOpenAIImageRoutePlannerAccount(AccountTypeOAuth, "free")})
			require.NoError(t, err)
			require.Equal(t, OpenAIImageProtocolBackend, plan.Upstream)
			cloned := cloneOpenAIImageTask(task)
			require.NoError(t, ApplyOpenAIImageTaskReasoningEffortPolicy(cloned, "", mappings, ""))
			require.Equal(t, OpenAIImagesCapabilityBasic, cloned.ImagesCapability)
			forward := openAIImageResultToForwardResult(cloned, &OpenAIImageResult{})
			require.Nil(t, forward.ReasoningEffort)
			require.Equal(t, "high", *forward.RequestedReasoningEffort)
			require.True(t, IsReasoningEffortPolicyDenied(ApplyOpenAIImageTaskReasoningEffortPolicy(cloned, "", []ReasoningEffortMapping{{From: "high", To: "deny"}}, "")))
		})
	}
}

func TestOpenAIImageQualityPolicyImagesWireAndUsage(t *testing.T) {
	for _, stream := range []bool{false, true} {
		for _, input := range []string{"medium", "high"} {
			t.Run(fmt.Sprintf("%s/stream=%t", input, stream), func(t *testing.T) {
				body := []byte(fmt.Sprintf(`{"model":"gpt-image-2","prompt":"draw","quality":%q,"stream":%t}`, input, stream))
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, bytes.NewReader(body))
				c.Request.Header.Set("Content-Type", "application/json")
				svc := &OpenAIGatewayService{}
				parsed, err := svc.ParseOpenAIImagesRequest(c, body)
				require.NoError(t, err)
				task, err := OpenAIImagesRequestToTask(parsed, body)
				require.NoError(t, err)
				require.NoError(t, ApplyOpenAIImageTaskReasoningEffortPolicy(task, "", []ReasoningEffortMapping{{From: "high", To: "medium"}}, ""))
				response, contentType := excelImageResponseFixture(`{"input_tokens":10,"output_tokens":20}`), "application/json"
				if stream {
					response = fmt.Sprintf("data: {\"type\":\"image_generation.completed\",\"b64_json\":%q,\"usage\":{\"input_tokens\":10,\"output_tokens\":20}}\n\n", excelImageTestPNGBase64)
					contentType = "text/event-stream"
				}
				upstream := &httpUpstreamRecorder{resp: &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {contentType}}, Body: io.NopCloser(strings.NewReader(response))}}
				svc.httpUpstream = upstream
				result, err := svc.ForwardOpenAIImageToImages(context.Background(), c, testOpenAIImageImagesAPIKeyAccount(nil), task, "")
				require.NoError(t, err)
				require.Equal(t, "medium", gjson.GetBytes(upstream.lastBody, "quality").String())
				forward := openAIImageResultToForwardResult(task, result)
				require.Equal(t, "medium", *forward.ReasoningEffort)
				require.Equal(t, input, *forward.RequestedReasoningEffort)
			})
		}
	}
}

func TestOpenAIImageQualityPolicyFinalAccountModelAndRetryWire(t *testing.T) {
	body := []byte(`{"model":"gpt-image-2.5-flare","prompt":"draw","reasoning_effort":"max"}`)
	task, err := OpenAIImagesRequestToTask(&OpenAIImagesRequest{Model: "gpt-image-2.5-flare", Prompt: "draw", Endpoint: openAIImagesGenerationsEndpoint, ContentType: "application/json"}, body)
	require.NoError(t, err)
	require.NoError(t, ApplyOpenAIImageTaskReasoningEffortPolicy(task, "", []ReasoningEffortMapping{{From: "max", To: "xhigh"}, {From: "xhigh", To: "low"}}, ""))
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		{StatusCode: http.StatusServiceUnavailable, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"unavailable"}}`))},
		{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(excelImageResponseFixture(`{"input_tokens":10,"output_tokens":20}`)))},
	}}
	svc := &OpenAIGatewayService{httpUpstream: upstream}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, nil)
	_, err = svc.ForwardOpenAIImageToImages(context.Background(), c, testOpenAIImageImagesAPIKeyAccount(map[string]any{"gpt-image-2.5-flare": "gpt-image-1"}), task, "")
	require.Error(t, err)
	result, err := svc.ForwardOpenAIImageToImages(context.Background(), c, testOpenAIImageImagesAPIKeyAccount(map[string]any{"gpt-image-2.5-flare": "gpt-image-2.5-sunburst-2026-09-08"}), task, "")
	require.NoError(t, err)
	require.Len(t, upstream.bodies, 2)
	require.Equal(t, "gpt-image-1", gjson.GetBytes(upstream.bodies[0], "model").String())
	require.Equal(t, "high", gjson.GetBytes(upstream.bodies[0], "quality").String())
	require.Equal(t, "gpt-image-2.5-sunburst-2026-09-08", gjson.GetBytes(upstream.bodies[1], "model").String())
	require.Equal(t, "xhigh", gjson.GetBytes(upstream.bodies[1], "quality").String())
	require.Equal(t, "xhigh", task.Quality)
	forward := openAIImageResultToForwardResult(task, result)
	require.Equal(t, "max", *forward.RequestedReasoningEffort)
	require.Equal(t, "xhigh", *forward.ReasoningEffort)
}

func TestOpenAIImageQualityPolicyMultipartWire(t *testing.T) {
	for _, native := range []bool{false, true} {
		t.Run(fmt.Sprintf("native=%t", native), func(t *testing.T) {
			var original bytes.Buffer
			writer := multipart.NewWriter(&original)
			fields := map[string]string{"model": "gpt-image-2", "prompt": "draw", "reasoning_effort": "max", "custom": "keep"}
			if native {
				fields["quality"] = "high"
			}
			for name, value := range fields {
				require.NoError(t, writer.WriteField(name, value))
			}
			for _, name := range []string{"image", "mask"} {
				part, err := writer.CreateFormFile(name, name+".png")
				require.NoError(t, err)
				_, err = part.Write([]byte(name + "-bytes"))
				require.NoError(t, err)
			}
			require.NoError(t, writer.Close())
			body, contentType := original.Bytes(), writer.FormDataContentType()
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, openAIImagesEditsEndpoint, bytes.NewReader(body))
			c.Request.Header.Set("Content-Type", contentType)
			svc := &OpenAIGatewayService{}
			parsed, err := svc.ParseOpenAIImagesRequest(c, body)
			require.NoError(t, err)
			task, err := OpenAIImagesRequestToTask(parsed, body)
			require.NoError(t, err)
			mappings := []ReasoningEffortMapping{{From: "high", To: "medium"}, {From: "max", To: "medium"}}
			require.NoError(t, ApplyOpenAIImageTaskReasoningEffortPolicy(task, "", mappings, ""))
			upstream := &httpUpstreamRecorder{resp: &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(excelImageResponseFixture(`{"input_tokens":10,"output_tokens":20}`)))}}
			svc.httpUpstream = upstream
			result, err := svc.ForwardOpenAIImageToImages(context.Background(), c, testOpenAIImageImagesAPIKeyAccount(nil), task, "")
			require.NoError(t, err)
			_, params, err := mime.ParseMediaType(upstream.lastReq.Header.Get("Content-Type"))
			require.NoError(t, err)
			form, err := multipart.NewReader(bytes.NewReader(upstream.lastBody), params["boundary"]).ReadForm(1 << 20)
			require.NoError(t, err)
			defer form.RemoveAll()
			require.Equal(t, []string{"medium"}, form.Value["quality"])
			require.Equal(t, []string{"keep"}, form.Value["custom"])
			require.Empty(t, form.Value["reasoning_effort"])
			for _, name := range []string{"image", "mask"} {
				file, err := form.File[name][0].Open()
				require.NoError(t, err)
				data, err := io.ReadAll(file)
				_ = file.Close()
				require.NoError(t, err)
				require.Equal(t, name+"-bytes", string(data))
			}
			require.Equal(t, "medium", *result.ReasoningEffort)
		})
	}
}

func TestOpenAIImageQualityPolicyMultipartEffortSources(t *testing.T) {
	for _, tc := range []struct {
		name              string
		fields            map[string]string
		quality, original string
	}{
		{"nested field", map[string]string{"reasoning.effort": "minimal", "reasoning_effort": "max"}, "low", "minimal"},
		{"reasoning object", map[string]string{"reasoning": `{"effort":"medium","summary":"auto"}`, "reasoning_effort": "high"}, "medium", "medium"},
		{"auto priority", map[string]string{"quality": "auto", "reasoning_effort": "max"}, "auto", "auto"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var input bytes.Buffer
			writer := multipart.NewWriter(&input)
			for name, value := range tc.fields {
				require.NoError(t, writer.WriteField(name, value))
			}
			require.NoError(t, writer.Close())
			task := &OpenAIImageTask{Model: "gpt-image-2", Downstream: OpenAIImageProtocolImages, Multipart: true, Body: input.Bytes(), ContentType: writer.FormDataContentType()}
			require.NoError(t, ApplyOpenAIImageTaskReasoningEffortPolicy(task, "", nil, ""))
			require.Equal(t, tc.original, *task.RequestedReasoningEffort())
			_, params, err := mime.ParseMediaType(task.ContentType)
			require.NoError(t, err)
			form, err := multipart.NewReader(bytes.NewReader(task.Body), params["boundary"]).ReadForm(1 << 20)
			require.NoError(t, err)
			defer form.RemoveAll()
			require.Equal(t, []string{tc.quality}, form.Value["quality"])
			require.Empty(t, form.Value["reasoning.effort"])
			require.Empty(t, form.Value["reasoning_effort"])
			if tc.name == "reasoning object" {
				require.JSONEq(t, `{"summary":"auto"}`, form.Value["reasoning"][0])
			}
		})
	}
}

func TestOpenAIImageQualityPolicyResponsesWireAndUsage(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			task := qualityPolicyTask(t, fmt.Sprintf(`,"quality":"high","reasoning":{"effort":"max","summary":"auto"},"stream":%t,"tools":[{"type":"web_search"},{"type":"image_generation","quality":"low","background":"opaque"}]`, stream))
			require.NoError(t, ApplyOpenAIImageTaskReasoningEffortPolicy(task, "", []ReasoningEffortMapping{{From: "high", To: "medium"}}, ""))
			item := fmt.Sprintf(`{"type":"image_generation_call","id":"img","result":%q}`, excelImageTestPNGBase64)
			response := fmt.Sprintf(`{"id":"resp","output":[%s],"usage":{"input_tokens":10,"output_tokens":20}}`, item)
			contentType := "application/json"
			if stream {
				response = fmt.Sprintf("data: {\"type\":\"response.completed\",\"response\":%s}\n\ndata: [DONE]\n\n", response)
				contentType = "text/event-stream"
			}
			upstream := &httpUpstreamRecorder{resp: &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {contentType}}, Body: io.NopCloser(strings.NewReader(response))}}
			svc := &OpenAIGatewayService{httpUpstream: upstream}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, testOpenAIImageResponsesAPIKeyAccount(), task, "")
			require.NoError(t, err)
			require.Equal(t, "medium", gjson.GetBytes(upstream.lastBody, "tools.1.quality").String())
			require.Equal(t, "opaque", gjson.GetBytes(upstream.lastBody, "tools.1.background").String())
			require.Equal(t, "web_search", gjson.GetBytes(upstream.lastBody, "tools.0.type").String())
			require.Equal(t, "auto", gjson.GetBytes(upstream.lastBody, "reasoning.summary").String())
			require.False(t, gjson.GetBytes(upstream.lastBody, "quality").Exists())
			require.False(t, gjson.GetBytes(upstream.lastBody, "reasoning.effort").Exists())
			forward := openAIImageResultToForwardResult(task, result)
			require.Equal(t, "medium", *forward.ReasoningEffort)
			require.Equal(t, "high", *forward.RequestedReasoningEffort)
		})
	}
}

func TestOpenAIImageQualityPolicyFireFlyOrchestratorTokenFallback(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
		fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/quality"}}}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/image.png"}]}`),
		fireFlyImageHTTPResponse(http.StatusOK, string(testPNGBytes(t, 48, 32))),
	}}
	svc := testFireFlyImageService(upstream, "https://firefly-native.test")
	account := testFireFlyImageAccount()
	svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, testFireFlyAnonymousDevice())
	task, err := OpenAIImagesRequestToTask(&OpenAIImagesRequest{Model: "gpt-image-2", Prompt: "draw", Endpoint: openAIImagesGenerationsEndpoint, ResponseFormat: "b64_json", ContentType: "application/json", N: 1}, []byte(`{"model":"gpt-image-2","prompt":"draw","reasoning_effort":"max"}`))
	require.NoError(t, err)
	require.NoError(t, ApplyOpenAIImageTaskReasoningEffortPolicy(task, "", nil, ""))
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, nil)
	forward, err := svc.ForwardOpenAIImageByRoute(context.Background(), c, account, task, planOpenAIFireFlyImageRoute(OpenAIImageProtocolImages), "")
	require.NoError(t, err)
	require.Equal(t, "high", gjson.GetBytes(upstream.bodies[1], "modelSpecificPayload.quality").String())
	require.Equal(t, "high", *forward.ReasoningEffort)
	require.Equal(t, "max", *forward.RequestedReasoningEffort)
	require.Equal(t, 9, forward.Usage.ImageOutputTokens)
	require.Equal(t, "max", task.Quality)
}

func TestOpenAIImageQualityPolicyExcelUsage(t *testing.T) {
	for _, input := range []string{"", "auto", "medium", "high"} {
		t.Run(input, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, nil)
			task := excelImageTaskFixture()
			task.Quality = input
			require.NoError(t, ApplyOpenAIImageTaskReasoningEffortPolicy(task, "", []ReasoningEffortMapping{{From: "high", To: "medium"}}, ""))
			want := "medium"
			if input == "" || input == "auto" {
				want = "auto"
			}
			transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				require.Equal(t, want, gjson.GetBytes(body, "quality").String())
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(excelImageResponseFixture(`{"input_tokens":10,"output_tokens":20}`)))}, nil
			}}
			result, err := excelImageServiceFixture(transport).forwardExcelImages(context.Background(), c, excelImageAccountFixture(), task, "")
			require.NoError(t, err)
			forward := openAIImageResultToForwardResult(task, result)
			require.Equal(t, want, *forward.ReasoningEffort)
			if input == "" {
				require.Nil(t, forward.RequestedReasoningEffort)
			} else {
				require.Equal(t, input, *forward.RequestedReasoningEffort)
			}
		})
	}
}

func TestOpenAIImageQualityPolicyExcelNativeAndCompatibility(t *testing.T) {
	for _, native := range []bool{false, true} {
		task := excelImageTaskFixture()
		if native {
			task.Quality = "xhigh"
		} else {
			task.Body = []byte(`{"reasoning_effort":"xhigh"}`)
		}
		require.NoError(t, ApplyOpenAIImageTaskReasoningEffortPolicy(task, "", nil, ""))
		prepared, err := prepareExcelImageTask(task)
		require.NoError(t, err)
		want := "high"
		if native {
			want = "auto"
		}
		require.Equal(t, want, prepared.Quality)
		require.Equal(t, "xhigh", *prepared.RequestedReasoningEffort())
	}
	backend := qualityPolicyTask(t, `,"reasoning_effort":"medium"`)
	require.NoError(t, ApplyOpenAIImageTaskReasoningEffortPolicy(backend, "", nil, ""))
	prepared, err := PrepareOpenAIImageBackendRouteTask(backend)
	require.NoError(t, err)
	require.Empty(t, prepared.Quality)
	forward := openAIImageResultToForwardResult(prepared, &OpenAIImageResult{})
	require.Nil(t, forward.ReasoningEffort, "prompt-only quality is not a structured sent effort")
	require.Equal(t, "medium", *forward.RequestedReasoningEffort)
}
