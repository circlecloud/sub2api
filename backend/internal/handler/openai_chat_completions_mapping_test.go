package handler

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestChatCompletionsChannelMappingSchedulesCapableAccount(t *testing.T) {
	for _, tc := range []struct {
		name       string
		mapped     bool
		restricted bool
	}{
		{name: "mapped", mapped: true},
		{name: "unmapped"},
		{name: "restricted_original", restricted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mapped := tc.mapped
			const groupID int64 = 98123
			const requestedModel = "public-chat"
			const mappedModel = "gpt-4.1"
			channel := service.Channel{ID: 98124, Name: "chat-mapping", Status: service.StatusActive, GroupIDs: []int64{groupID}}
			if mapped {
				channel.ModelMapping = map[string]map[string]string{service.PlatformOpenAI: {requestedModel: mappedModel}}
			}
			if tc.restricted {
				channel.RestrictModels = true
				channel.BillingModelSource = service.BillingModelSourceRequested
				channel.ModelPricing = []service.ChannelModelPricing{{Platform: service.PlatformOpenAI, Models: []string{mappedModel}}}
			}
			channelSvc := service.NewChannelService(&gatewayModelsChannelRepoStub{
				channels: []service.Channel{channel}, groupPlatforms: map[int64]string{groupID: service.PlatformOpenAI},
			}, nil, nil, nil, nil)
			makeAccount := func(id int64, model, capability string, priority int) service.Account {
				return service.Account{ID: id, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
					Status: service.StatusActive, Schedulable: true, Concurrency: 1, Priority: priority, GroupIDs: []int64{groupID},
					Extra:       map[string]any{openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions)},
					Credentials: map[string]any{"api_key": "sk-test", "base_url": "https://upstream.test", "model_mapping": map[string]any{model: model}, "openai_capabilities": []string{capability}}}
			}
			accounts := []service.Account{
				makeAccount(98125, mappedModel, "images_generations", 0),
				makeAccount(98126, mappedModel, "chat_completions", 10),
				makeAccount(98127, requestedModel, "chat_completions", 20),
			}
			var selectedIDs []int64
			var forwardedModels []string
			upstream := &openAIHandlerHTTPUpstreamStub{responder: func(req *http.Request, accountID int64) (*http.Response, error) {
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				selectedIDs = append(selectedIDs, accountID)
				forwardedModels = append(forwardedModels, gjson.GetBytes(body, "model").String())
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"id":"chat-test","object":"chat.completion","model":"gpt-4.1","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)), Request: req}, nil
			}}
			h := newOpenAIHandlerForEndpointCapabilityTestWithOptionalDeps(t, accounts, &config.Config{}, upstream, nil, channelSvc)
			w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/chat/completions", `{"model":"public-chat","messages":[{"role":"user","content":"hello"}],"stream":false}`)
			h.ChatCompletions(c)
			require.Equal(t, requestedModel, c.GetString(opsModelKey), "client-facing request model must remain unchanged")
			if tc.restricted {
				require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
				require.Empty(t, selectedIDs, "channel restriction must reject the original alias before scheduling")
				return
			}
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			if mapped {
				require.Equal(t, []int64{98126}, selectedIDs, "must reject mapped-model account without chat capability and original-only account")
				require.Equal(t, []string{mappedModel}, forwardedModels)
			} else {
				require.Equal(t, []int64{98127}, selectedIDs)
				require.Equal(t, []string{requestedModel}, forwardedModels)
			}
		})
	}
}
