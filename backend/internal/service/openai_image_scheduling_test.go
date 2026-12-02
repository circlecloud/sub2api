package service

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestImageSchedulingBackendParametersAreAccountLocal(t *testing.T) {
	for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		for _, test := range []struct {
			name   string
			mutate func(*OpenAIImageTask)
			reason string
		}{
			{name: "normalized defaults"},
			{name: "size and quality hints", mutate: func(task *OpenAIImageTask) {
				task.Size, task.Quality, task.Style, task.ExplicitSize = "1536x1024", "high", "vivid", true
			}},
			{name: "jpeg", mutate: func(task *OpenAIImageTask) { task.OutputFormat = "jpeg" }, reason: "image_backend_parameters"},
			{name: "webp", mutate: func(task *OpenAIImageTask) { task.OutputFormat = "webp" }, reason: "image_backend_parameters"},
			{name: "multiple images", mutate: func(task *OpenAIImageTask) { task.N = 2 }, reason: "image_backend_parameters"},
		} {
			t.Run(string(downstream)+"/"+test.name, func(t *testing.T) {
				partialImages := 1
				task := &OpenAIImageTask{
					Downstream: downstream, Model: "gpt-image-2", Prompt: "draw a cat", N: 1,
					Endpoint: openAIImagesGenerationsEndpoint, Size: "auto", Quality: "auto", OutputFormat: "png",
					PartialImages: &partialImages, HasNativeOptions: true, ImagesCapability: OpenAIImagesCapabilityNative,
				}
				if test.mutate != nil {
					test.mutate(task)
				}
				before := *task
				requirements := NewOpenAIImageSchedulingRequirements(task, "", false, nil)
				plan, reason := EvaluateOpenAIImageAccount(requirements, testOpenAIImageRoutePlannerAccount(AccountTypeOAuth, "free"))
				require.Equal(t, test.reason, reason)
				if reason == "" {
					require.Equal(t, OpenAIImageProtocolBackend, plan.Upstream)
					require.Equal(t, OpenAIImagesCapabilityBasic, plan.ImagesCapability)
				}
				require.Equal(t, &before, task)
				// Backend adaptation must not weaken another account's native route.
				plan, reason = EvaluateOpenAIImageAccount(requirements, testOpenAIImageRoutePlannerAccount(AccountTypeOAuth, "plus"))
				require.Empty(t, reason)
				if downstream == OpenAIImageProtocolImages {
					require.Equal(t, OpenAIImageProtocolImages, plan.Upstream)
				} else {
					require.Equal(t, OpenAIImageProtocolResponses, plan.Upstream)
				}
				require.Equal(t, &before, task)
			})
		}
	}
}

func TestUserErrorProjectionHistoricalSchedulingForms(t *testing.T) {
	for _, body := range []string{
		`{"layer":"load_balance","failure_reason":"no_available_accounts","candidate_count":4}`,
		`{"layer":"load_balance","failure_reason":"no_available_accounts","failure_detail":"internal-selection","error":"internal scheduler","candidate_count":4,"image_scheduling":{},"rectifier_retry_count":1}`,
		`{"error":{"message":"safe","openai_account_select_failure":{"account_id":42}}}`,
		"safe\n\nopenai_account_select_failure={\"layer\":\"load_balance\",\"failure_reason\":\"no_available_accounts\"}",
	} {
		result := userVisibleOpsErrorBody(body)
		require.NotContains(t, result, "load_balance")
		require.NotContains(t, result, "account_id")
		require.NotContains(t, result, "candidate_count")
		require.NotContains(t, result, "internal-selection")
		require.NotContains(t, result, "internal scheduler")
		if strings.Contains(body, "safe") {
			require.Contains(t, result, "safe")
		}
	}
}
