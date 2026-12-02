package handler

import (
)

type canceledChatImageResponseWriter struct {
	*httptest.ResponseRecorder
	writeCalls int
}

func TestOpenAIChatCompletions_ImageModelRoutesThroughImagePipeline(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(2)
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers: http.Header{
			"Content-Type": []string{"application/json"},
			"X-Request-Id": []string{"req_chat_image"},
		},
		body: `{"id":"resp_img","object":"response","model":"gpt-image-2-all","usage":{"input_tokens":3,"output_tokens":4,"output_tokens_details":{"image_tokens":1}},"tools":[{"type":"image_generation","output_format":"png"}],"output":[{"type":"image_generation_call","result":"aGVsbG8=","revised_prompt":"draw a cat","output_format":"png"}]}`,
	}
	accounts := []service.Account{{
		ID:          901,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "sk-chat-image"},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, &config.Config{}, upstream, usageRepo)

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/openai/v1/chat/completions", `{
		"model":"gpt-image-2-all",
		"messages":[{"role":"user","content":[
			{"type":"text","text":"参考素材画一只猫"},
			{"type":"image_url","image_url":{"url":"https://example.com/ref.png"}}
		]}],
		"stream":false
	}`)
	h.ChatCompletions(c)

	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.NotNil(t, upstream.lastReq)
	require.Contains(t, upstream.lastReq.URL.Path, "responses")
	require.Equal(t, "image_generation", gjson.GetBytes(upstream.lastBody, "tools.0.type").String())
	require.Equal(t, "edit", gjson.GetBytes(upstream.lastBody, "tools.0.action").String())
	require.Equal(t, "input_image", gjson.GetBytes(upstream.lastBody, "input.0.content.1.type").String())
	require.Equal(t, "chat.completion", gjson.Get(w.Body.String(), "object").String())
	require.Contains(t, gjson.Get(w.Body.String(), "choices.0.message.content").String(), "![image](data:image/png;base64,aGVsbG8=)")
	require.Equal(t, 1, usageRepo.snapshot().calls)
	require.NotNil(t, usageRepo.snapshot().lastLog)
	require.Equal(t, 1, usageRepo.snapshot().lastLog.ImageCount)
	require.Equal(t, 1, usageRepo.snapshot().lastLog.ImageInputCount)
	require.Equal(t, 0, usageRepo.snapshot().lastLog.FileInputCount)
	require.NotNil(t, usageRepo.snapshot().lastLog.InboundEndpoint)
	require.Equal(t, EndpointChatCompletions, *usageRepo.snapshot().lastLog.InboundEndpoint)
	require.NotNil(t, usageRepo.snapshot().lastLog.UpstreamEndpoint)
	require.Equal(t, EndpointResponses, *usageRepo.snapshot().lastLog.UpstreamEndpoint)
}

func TestResolveOpenAIChatCompletionsImageNoAvailableAccountMessage_ChannelModelRestriction(t *testing.T) {
	decision := service.OpenAIAccountScheduleDecision{
		FailureReason: "channel_model_restricted",
		FailureDetail: "当前分组 订阅分组测试(5) 不支持 gpt-image-2 模型",
	}

	got := resolveOpenAIChatCompletionsImageNoAvailableAccountMessage(decision, service.ErrNoAvailableAccounts)

	require.Equal(t, "当前分组 订阅分组测试(5) 不支持 gpt-image-2 模型", got)
}

func TestOpenAIChatCompletions_ImageModelFallsBackToOpenAILoginBackendAccount(t *testing.T) {
	gin.SetMode(gin.TestMode)

	backendClient, backendCalls, pngBase64 := newOpenAIImageScopedBackendSuccessClientForHandlerTest(t)
	withOpenAIWebBackendAPIClientFactoryForHandlerTest(t, func(proxyURL string) (*req.Client, error) {
		return backendClient, nil
	})

	groupID := int64(2)
	accounts := []service.Account{
		{
			ID:          903,
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeOAuth,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"access_token": "oauth-token", "plan_type": "free"},
			Extra:       map[string]any{"openai_oauth_web_backend_enabled": false},
		},
		{
			ID:          904,
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeWeb,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    1,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"access_token": "login-token", "session": map[string]any{"access_token": "login-token"}},
		},
	}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, &config.Config{}, &openAIHandlerHTTPUpstreamStub{}, nil)

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/openai/v1/chat/completions", `{"model":"gpt-image-2","messages":[{"role":"user","content":"画一只猫"}],"stream":false}`)
	h.ChatCompletions(c)

	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.NotContains(t, w.Body.String(), "No available compatible accounts")
	require.GreaterOrEqual(t, backendCalls.Load(), int32(1))
	require.Equal(t, "chat.completion", gjson.Get(w.Body.String(), "object").String())
	require.Contains(t, gjson.Get(w.Body.String(), "choices.0.message.content").String(), "![image](data:image/png;base64,"+pngBase64+")")
}

func TestOpenAIChatCompletions_ImageQualityPolicyKeepsAliasRoutingBoundary(t *testing.T) {
	_, c := newOpenAIImagesHandlerTestContext(1, "/v1/chat/completions", "")
	key, _ := middleware2.GetAPIKeyFromContext(c)
	key.Group.Platform = service.PlatformOpenAI
	h := &OpenAIGatewayHandler{gatewayService: &service.OpenAIGatewayService{}}
	body := []byte(`{"model":"image-alias","messages":[{"role":"user","content":"draw"}],"quality":"high","reasoning_effort":"medium"}`)
	task, err := h.prepareChatCompletionsImageTask(c, key, body, "image-alias")
	require.NoError(t, err)
	require.Nil(t, task)
	require.False(t, h.maybeHandleChatCompletionsImageRoute(c, key, middleware2.AuthSubject{}, nil, body, "image-alias", false,
		service.ChannelMappingResult{Mapped: true, MappedModel: "gpt-image-2"}, time.Time{}, nil, nil))
}

func TestOpenAIChatCompletions_DirectImageQualityUsesFinalModelAndRecordsOriginal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct{ name, model, options, requested, quality string }{
		{"mapped medium", "gpt-image-2", `,"quality":"high","reasoning_effort":"low"`, "high", "medium"},
		{"three tier compatibility", "gpt-image-2", `,"reasoning":{"effort":"xhigh"}`, "xhigh", "high"},
		{"extended compatibility", "gpt-image-2.5-sunburst", `,"reasoning":{"effort":"xhigh"}`, "xhigh", "xhigh"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := &openAIHandlerHTTPUpstreamStub{
				statusCode: http.StatusOK,
				headers:    http.Header{"Content-Type": {"application/json"}},
				body:       `{"id":"chatcmpl_quality","object":"chat.completion","model":"gpt-image-2","choices":[{"index":0,"message":{"role":"assistant","content":"![image](https://files.example.com/generated.png)"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`,
			}
			account := service.Account{ID: 1, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{1},
				Credentials: map[string]any{"api_key": "sk-chat-quality", "model_mapping": map[string]any{"gpt-image-2": tc.model}},
				Extra:       map[string]any{openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions)},
			}
			usageRepo := &openAIHandlerUsageLogRepoStub{}
			h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, []service.Account{account}, &config.Config{}, upstream, usageRepo)
			w, c := newOpenAIImagesHandlerTestContext(1, "/v1/chat/completions", `{"model":"gpt-image-2","messages":[{"role":"user","content":"draw"}]`+tc.options+`}`)
			key, _ := middleware2.GetAPIKeyFromContext(c)
			key.Group.Platform = service.PlatformOpenAI
			key.Group.ReasoningEffortMappings = []service.ReasoningEffortMapping{{From: "high", To: "medium"}, {From: "medium", To: "low"}, {From: "low", To: "deny"}}

			h.ChatCompletions(c)

			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.Len(t, upstream.requests, 1)
			require.Equal(t, "/v1/chat/completions", upstream.lastReq.URL.Path)
			require.Equal(t, tc.model, gjson.GetBytes(upstream.lastBody, "model").String())
			require.Equal(t, tc.quality, gjson.GetBytes(upstream.lastBody, "quality").String())
			require.False(t, gjson.GetBytes(upstream.lastBody, "reasoning_effort").Exists())
			require.False(t, gjson.GetBytes(upstream.lastBody, "reasoning.effort").Exists())
			usage := usageRepo.snapshot()
			require.Equal(t, 1, usage.calls)
			require.Equal(t, tc.requested, valueOfOpenAIImagePolicyTestString(usage.lastLog.RequestedReasoningEffort))
			require.Equal(t, tc.quality, valueOfOpenAIImagePolicyTestString(usage.lastLog.ReasoningEffort))
		})
	}
}

func TestOpenAIChatCompletions_ImageModelKeepsDirectChatUpstream(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(2)
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers:    http.Header{"Content-Type": []string{"application/json"}},
		body:       `{"id":"chatcmpl_direct","object":"chat.completion","created":1710000000,"model":"gpt-image-2-all","choices":[{"index":0,"message":{"role":"assistant","content":"![image](https://files.example.com/generated.png)"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`,
	}
	accounts := []service.Account{{
		ID:          902,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "sk-chat-image", "base_url": "https://upstream.example.com"},
		Extra: map[string]any{
			openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions),
		},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUpstream(t, accounts, &config.Config{}, upstream)

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/openai/v1/chat/completions", `{"model":"gpt-image-2-all","messages":[{"role":"user","content":"画一只猫"}],"stream":false}`)
	h.ChatCompletions(c)

	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.NotNil(t, upstream.lastReq)
	require.Equal(t, "/v1/chat/completions", upstream.lastReq.URL.Path)
	require.Equal(t, "chat.completion", gjson.Get(w.Body.String(), "object").String())
	require.Equal(t, "![image](https://files.example.com/generated.png)", gjson.Get(w.Body.String(), "choices.0.message.content").String())
}
