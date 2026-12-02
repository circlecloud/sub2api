package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPlanOpenAIImageRouteChatCompletions(t *testing.T) {
	t.Run("nil account uses responses image upstream", func(t *testing.T) {
		plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{
			Task: &OpenAIImageTask{
				Downstream: OpenAIImageProtocolChatCompletions,
				Model:      "gpt-image-2-all",
				Prompt:     "draw a cat",
				Endpoint:   openAIImagesGenerationsEndpoint,
				N:          1,
			},
		})

		require.NoError(t, err)
		require.Equal(t, OpenAIImageRoutePlan{
			Downstream:         OpenAIImageProtocolChatCompletions,
			Upstream:           OpenAIImageProtocolResponses,
			SelectorKind:       OpenAIImageAccountSelectorEndpoint,
			EndpointCapability: OpenAIEndpointCapabilityResponsesNative,
			Transport:          OpenAIUpstreamTransportHTTPSSE,
		}, plan)
	})

	t.Run("API key uses responses image upstream", func(t *testing.T) {
		plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{
			Task: &OpenAIImageTask{
				Downstream: OpenAIImageProtocolChatCompletions,
				Model:      "gpt-image-2-all",
				Prompt:     "draw a cat",
				Endpoint:   openAIImagesGenerationsEndpoint,
				N:          1,
			},
			Account: testOpenAIImageRoutePlannerAccount(AccountTypeAPIKey, ""),
		})

		require.NoError(t, err)
		require.Equal(t, OpenAIImageRoutePlan{
			Downstream:         OpenAIImageProtocolChatCompletions,
			Upstream:           OpenAIImageProtocolResponses,
			SelectorKind:       OpenAIImageAccountSelectorEndpoint,
			EndpointCapability: OpenAIEndpointCapabilityResponsesNative,
			Transport:          OpenAIUpstreamTransportHTTPSSE,
		}, plan)
	})

	t.Run("FireFly uses FireFly upstream", func(t *testing.T) {
		plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{
			Task: &OpenAIImageTask{
				Downstream: OpenAIImageProtocolChatCompletions,
				Model:      "gpt-image-2",
				Prompt:     "a cat",
				Endpoint:   openAIImagesGenerationsEndpoint,
				N:          1,
			},
			Account: testOpenAIImageRoutePlannerFireFlyAccount(7),
		})

		require.NoError(t, err)
		require.Equal(t, OpenAIImageProtocolFireFly, plan.Upstream)
		require.Equal(t, OpenAIImageProtocolChatCompletions, plan.Downstream)
	})

	t.Run("backend routed OAuth uses backend image upstream", func(t *testing.T) {
		plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{
			Task: &OpenAIImageTask{
				Downstream: OpenAIImageProtocolChatCompletions,
				Model:      "gpt-image-2-all",
				Prompt:     "draw a cat",
				Endpoint:   openAIImagesGenerationsEndpoint,
				N:          1,
			},
			Account: testOpenAIImageRoutePlannerAccount(AccountTypeOAuth, "free"),
		})

		require.NoError(t, err)
		require.Equal(t, OpenAIImageRoutePlan{
			Downstream:       OpenAIImageProtocolChatCompletions,
			Upstream:         OpenAIImageProtocolBackend,
			SelectorKind:     OpenAIImageAccountSelectorImages,
			ImagesCapability: OpenAIImagesCapabilityBasic,
			Transport:        OpenAIUpstreamTransportHTTPSSE,
		}, plan)
	})

	t.Run("backend routed OAuth accepts downgradable quality", func(t *testing.T) {
		task := &OpenAIImageTask{
			Downstream:       OpenAIImageProtocolChatCompletions,
			Model:            "gpt-image-2-all",
			Prompt:           "draw a cat",
			Endpoint:         openAIImagesGenerationsEndpoint,
			Quality:          "high",
			HasNativeOptions: true,
			N:                1,
		}
		plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{
			Task:    task,
			Account: testOpenAIImageRoutePlannerAccount(AccountTypeOAuth, "free"),
		})

		require.NoError(t, err)
		require.Equal(t, OpenAIImageRoutePlan{
			Downstream:       OpenAIImageProtocolChatCompletions,
			Upstream:         OpenAIImageProtocolBackend,
			SelectorKind:     OpenAIImageAccountSelectorImages,
			ImagesCapability: OpenAIImagesCapabilityBasic,
			Transport:        OpenAIUpstreamTransportHTTPSSE,
		}, plan)
		require.Equal(t, "high", task.Quality)
		require.True(t, task.HasNativeOptions)
	})
}
