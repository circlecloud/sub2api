package service

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPlanOpenAIImageRoute(t *testing.T) {
	t.Run("nil task", func(t *testing.T) {
		_, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{})
		require.ErrorContains(t, err, "image task is required")
	})

	t.Run("unknown downstream", func(t *testing.T) {
		task := &OpenAIImageTask{
			Model:    "gpt-image-2",
			Prompt:   "draw a cat",
			Endpoint: "/v1/responses",
		}

		_, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task})
		require.ErrorContains(t, err, "unsupported openai image downstream")
	})

	t.Run("responses nil account force backend uses backend route", func(t *testing.T) {
		task := &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolResponses,
			Model:          "gpt-image-2",
			Prompt:         "draw a cat",
			Endpoint:       openAIImagesGenerationsEndpoint,
			ResponseFormat: "url",
			N:              1,
		}

		got, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, ForceBackend: true})
		require.NoError(t, err)
		require.Equal(t, OpenAIImageRoutePlan{
			Downstream:       OpenAIImageProtocolResponses,
			Upstream:         OpenAIImageProtocolBackend,
			SelectorKind:     OpenAIImageAccountSelectorImages,
			ImagesCapability: OpenAIImagesCapabilityBasic,
			Transport:        OpenAIUpstreamTransportHTTPSSE,
		}, got)
	})

	t.Run("responses nil account native uses responses upstream", func(t *testing.T) {
		task := &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			N:          1,
		}

		got, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task})
		require.NoError(t, err)
		require.Equal(t, OpenAIImageRoutePlan{
			Downstream:         OpenAIImageProtocolResponses,
			Upstream:           OpenAIImageProtocolResponses,
			SelectorKind:       OpenAIImageAccountSelectorEndpoint,
			ImagesCapability:   OpenAIImagesCapabilityNative,
			EndpointCapability: OpenAIEndpointCapabilityResponsesNative,
			Transport:          OpenAIUpstreamTransportHTTPSSE,
		}, got)
	})

	t.Run("responses force backend happy path", func(t *testing.T) {
		task := &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolResponses,
			Model:          "gpt-image-2",
			Prompt:         "draw a cat",
			Endpoint:       openAIImagesGenerationsEndpoint,
			ResponseFormat: "url",
			N:              1,
		}

		got, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, ForceBackend: true})
		require.NoError(t, err)
		require.Equal(t, OpenAIImageRoutePlan{
			Downstream:       OpenAIImageProtocolResponses,
			Upstream:         OpenAIImageProtocolBackend,
			SelectorKind:     OpenAIImageAccountSelectorImages,
			ImagesCapability: OpenAIImagesCapabilityBasic,
			Transport:        OpenAIUpstreamTransportHTTPSSE,
		}, got)
	})

	t.Run("responses force backend tolerates hand built explicit size", func(t *testing.T) {
		task := &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			Size:       "1024x1024",
			N:          1,
		}

		got, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, ForceBackend: true})
		require.NoError(t, err)
		require.Equal(t, OpenAIImageRoutePlan{
			Downstream:       OpenAIImageProtocolResponses,
			Upstream:         OpenAIImageProtocolBackend,
			SelectorKind:     OpenAIImageAccountSelectorImages,
			ImagesCapability: OpenAIImagesCapabilityBasic,
			Transport:        OpenAIUpstreamTransportHTTPSSE,
		}, got)
		require.Equal(t, "1024x1024", task.Size)
	})

	t.Run("responses force backend accepts downgradable quality", func(t *testing.T) {
		task := &OpenAIImageTask{
			Downstream:       OpenAIImageProtocolResponses,
			Model:            "gpt-image-2",
			Prompt:           "draw a cat",
			Endpoint:         openAIImagesGenerationsEndpoint,
			Quality:          "high",
			HasNativeOptions: true,
			N:                1,
		}

		got, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, ForceBackend: true})
		require.NoError(t, err)
		require.Equal(t, OpenAIImageRoutePlan{
			Downstream:       OpenAIImageProtocolResponses,
			Upstream:         OpenAIImageProtocolBackend,
			SelectorKind:     OpenAIImageAccountSelectorImages,
			ImagesCapability: OpenAIImagesCapabilityBasic,
			Transport:        OpenAIUpstreamTransportHTTPSSE,
		}, got)
		require.Equal(t, "high", task.Quality)
		require.True(t, task.HasNativeOptions)
	})

	t.Run("responses 2048 edge keeps backend force route", func(t *testing.T) {
		task := &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolResponses,
			Model:          "gpt-image-2",
			Prompt:         "draw a cat",
			Endpoint:       openAIImagesGenerationsEndpoint,
			Size:           "1152x2048",
			ExplicitSize:   true,
			SizeTier:       "2K",
			ResponseFormat: "url",
			N:              1,
		}

		got, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, ForceBackend: true})
		require.NoError(t, err)
		require.Equal(t, OpenAIImageRoutePlan{
			Downstream:       OpenAIImageProtocolResponses,
			Upstream:         OpenAIImageProtocolBackend,
			SelectorKind:     OpenAIImageAccountSelectorImages,
			ImagesCapability: OpenAIImagesCapabilityBasic,
			Transport:        OpenAIUpstreamTransportHTTPSSE,
		}, got)
	})

	t.Run("responses force backend downgrades 4K size to backend", func(t *testing.T) {
		task := &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolResponses,
			Model:          "gpt-image-2",
			Prompt:         "draw a cat",
			Endpoint:       openAIImagesGenerationsEndpoint,
			Size:           "4096x4096",
			ExplicitSize:   true,
			SizeTier:       "4K",
			ResponseFormat: "url",
			N:              1,
		}

		got, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, ForceBackend: true})
		require.NoError(t, err)
		require.Equal(t, OpenAIImageRoutePlan{
			Downstream:       OpenAIImageProtocolResponses,
			Upstream:         OpenAIImageProtocolBackend,
			SelectorKind:     OpenAIImageAccountSelectorImages,
			ImagesCapability: OpenAIImagesCapabilityBasic,
			Transport:        OpenAIUpstreamTransportHTTPSSE,
		}, got)
	})

	t.Run("responses FireFly uses FireFly upstream", func(t *testing.T) {
		account := testOpenAIImageRoutePlannerFireFlyAccount(7)
		task := &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     "a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			N:          1,
		}

		got, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account})
		require.NoError(t, err)
		require.Equal(t, OpenAIImageProtocolFireFly, got.Upstream)
		require.Equal(t, OpenAIImageProtocolResponses, got.Downstream)
	})

	t.Run("responses FireFly allows supported text file references", func(t *testing.T) {
		account := testOpenAIImageRoutePlannerFireFlyAccount(7)
		task := &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     "draw from spec",
			Endpoint:   openAIImagesGenerationsEndpoint,
			N:          1,
			referenceInputs: []openAIReferenceInput{{
				FieldName: "file",
				Value:     "data:text/plain;base64,c3BlYw==",
				FileName:  "spec.txt",
			}},
		}

		got, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account})
		require.NoError(t, err)
		require.Equal(t, OpenAIImageProtocolFireFly, got.Upstream)
	})

	t.Run("responses native plan", func(t *testing.T) {
		task := &OpenAIImageTask{
			Downstream:       OpenAIImageProtocolResponses,
			Model:            "gpt-image-2",
			Prompt:           "draw a cat",
			Endpoint:         openAIImagesGenerationsEndpoint,
			Quality:          "high",
			HasNativeOptions: true,
			N:                2,
		}

		got, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task})
		require.NoError(t, err)
		require.Equal(t, OpenAIImageRoutePlan{
			Downstream:         OpenAIImageProtocolResponses,
			Upstream:           OpenAIImageProtocolResponses,
			SelectorKind:       OpenAIImageAccountSelectorEndpoint,
			ImagesCapability:   OpenAIImagesCapabilityNative,
			EndpointCapability: OpenAIEndpointCapabilityResponsesNative,
			Transport:          OpenAIUpstreamTransportHTTPSSE,
		}, got)
	})

	t.Run("responses rejects more than sixteen reference inputs", func(t *testing.T) {
		task := &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolResponses,
			Model:          "gpt-image-2",
			Prompt:         "edit these references",
			Endpoint:       openAIImagesEditsEndpoint,
			InputImageURLs: testOpenAIImageReferenceURLs(openAIImagesMaxTranscodedReferenceInputs + 1),
			N:              1,
		}

		_, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task})
		require.ErrorContains(t, err, "at most 16 reference inputs are supported")
	})

	t.Run("responses accepts sixteen reference inputs", func(t *testing.T) {
		task := &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolResponses,
			Model:          "gpt-image-2",
			Prompt:         "edit these references",
			Endpoint:       openAIImagesEditsEndpoint,
			InputImageURLs: testOpenAIImageReferenceURLs(openAIImagesMaxTranscodedReferenceInputs),
			N:              1,
		}

		_, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task})
		require.NoError(t, err)
	})

	t.Run("responses missing model is rejected", func(t *testing.T) {
		task := &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			N:          1,
		}

		_, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task})
		require.ErrorContains(t, err, "image model")
	})

	t.Run("images explicit size is inferred from hand built task", func(t *testing.T) {
		task := &OpenAIImageTask{
			Downstream: OpenAIImageProtocolImages,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			Size:       "1024x1024",
			N:          1,
		}

		got, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task})
		require.NoError(t, err)
		require.Equal(t, OpenAIImagesCapabilityNative, got.ImagesCapability)
	})

	t.Run("images missing model is rejected", func(t *testing.T) {
		task := &OpenAIImageTask{
			Downstream: OpenAIImageProtocolImages,
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			N:          1,
		}

		_, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task})
		require.ErrorContains(t, err, "image model")
	})

	t.Run("images API key native", func(t *testing.T) {
		task := &OpenAIImageTask{
			Downstream:       OpenAIImageProtocolImages,
			Model:            "gpt-image-2",
			Prompt:           "draw a cat",
			Endpoint:         openAIImagesGenerationsEndpoint,
			Quality:          "high",
			HasNativeOptions: true,
			N:                1,
		}

		got, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{
			Task:    task,
			Account: testOpenAIImageRoutePlannerAccount(AccountTypeAPIKey, ""),
		})
		require.NoError(t, err)
		require.Equal(t, OpenAIImageRoutePlan{
			Downstream:                     OpenAIImageProtocolImages,
			Upstream:                       OpenAIImageProtocolImages,
			SelectorKind:                   OpenAIImageAccountSelectorImages,
			ImagesCapability:               OpenAIImagesCapabilityNative,
			APIKeyImagesEndpointCapability: OpenAIEndpointCapabilityImagesGenerations,
			Transport:                      OpenAIUpstreamTransportHTTPSSE,
		}, got)
	})

	t.Run("images API key does not limit reference input count", func(t *testing.T) {
		task := &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolImages,
			Model:          "gpt-image-2",
			Prompt:         "edit these references",
			Endpoint:       openAIImagesEditsEndpoint,
			InputImageURLs: testOpenAIImageReferenceURLs(openAIImagesMaxTranscodedReferenceInputs + 1),
			N:              1,
		}

		_, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{
			Task:    task,
			Account: testOpenAIImageRoutePlannerAccount(AccountTypeAPIKey, ""),
		})
		require.NoError(t, err)
	})

	t.Run("images FireFly uses FireFly upstream without web backend guard", func(t *testing.T) {
		account := testOpenAIImageRoutePlannerFireFlyAccount(7)
		account.Credentials = map[string]any{"plan_type": "plus"}
		task := &OpenAIImageTask{
			Downstream: OpenAIImageProtocolImages,
			Model:      "gpt-image-2",
			Prompt:     "a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			N:          1,
		}

		got, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account})
		require.NoError(t, err)
		require.Equal(t, OpenAIImageProtocolFireFly, got.Upstream)
		require.Equal(t, OpenAIImageProtocolImages, got.Downstream)
		require.False(t, account.IsOpenAIOAuthPaidImagePlan())
	})

	t.Run("images OAuth backend basic", func(t *testing.T) {
		task := &OpenAIImageTask{
			Downstream: OpenAIImageProtocolImages,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			N:          1,
		}

		got, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{
			Task:    task,
			Account: testOpenAIImageRoutePlannerAccount(AccountTypeOAuth, "free"),
		})
		require.NoError(t, err)
		require.Equal(t, OpenAIImageRoutePlan{
			Downstream:       OpenAIImageProtocolImages,
			Upstream:         OpenAIImageProtocolBackend,
			SelectorKind:     OpenAIImageAccountSelectorImages,
			ImagesCapability: OpenAIImagesCapabilityBasic,
			Transport:        OpenAIUpstreamTransportHTTPSSE,
		}, got)
	})

	t.Run("images OAuth backend rejects native", func(t *testing.T) {
		task := &OpenAIImageTask{
			Downstream:       OpenAIImageProtocolImages,
			Model:            "gpt-image-2",
			Prompt:           "draw a cat",
			Endpoint:         openAIImagesGenerationsEndpoint,
			Quality:          "high",
			HasNativeOptions: true,
		}

		_, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{
			Task:    task,
			Account: testOpenAIImageRoutePlannerAccount(AccountTypeOAuth, "free"),
		})
		require.ErrorContains(t, err, "basic image capability")
	})

	t.Run("images OAuth backend rejects more than sixteen reference inputs", func(t *testing.T) {
		task := &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolImages,
			Model:          "gpt-image-2",
			Prompt:         "edit these references",
			Endpoint:       openAIImagesEditsEndpoint,
			InputImageURLs: testOpenAIImageReferenceURLs(openAIImagesMaxTranscodedReferenceInputs + 1),
			N:              1,
		}

		_, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{
			Task:    task,
			Account: testOpenAIImageRoutePlannerAccount(AccountTypeOAuth, "free"),
		})
		require.ErrorContains(t, err, "at most 16 reference inputs are supported")
	})

	t.Run("images unsupported account is rejected", func(t *testing.T) {
		task := &OpenAIImageTask{
			Downstream: OpenAIImageProtocolImages,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			N:          1,
		}

		_, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{
			Task: task,
			Account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeUpstream,
			},
		})
		require.ErrorContains(t, err, "unsupported openai image account type")
	})

	t.Run("non openai account is rejected", func(t *testing.T) {
		task := &OpenAIImageTask{
			Downstream: OpenAIImageProtocolImages,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			N:          1,
		}

		_, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{
			Task: task,
			Account: &Account{
				Platform: PlatformGemini,
				Type:     AccountTypeAPIKey,
			},
		})
		require.ErrorContains(t, err, "requires an openai account")
	})

	t.Run("images OAuth Codex native", func(t *testing.T) {
		task := &OpenAIImageTask{
			Downstream:       OpenAIImageProtocolImages,
			Model:            "gpt-image-2",
			Prompt:           "draw a cat",
			Endpoint:         openAIImagesGenerationsEndpoint,
			Quality:          "high",
			HasNativeOptions: true,
		}

		got, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{
			Task:    task,
			Account: testOpenAIImageRoutePlannerAccount(AccountTypeOAuth, "plus"),
		})
		require.NoError(t, err)
		require.Equal(t, OpenAIImageRoutePlan{
			Downstream:       OpenAIImageProtocolImages,
			Upstream:         OpenAIImageProtocolImages,
			SelectorKind:     OpenAIImageAccountSelectorImages,
			ImagesCapability: OpenAIImagesCapabilityNative,
			Transport:        OpenAIUpstreamTransportHTTPSSE,
		}, got)
	})

	t.Run("images openai web uses backend", func(t *testing.T) {
		task := &OpenAIImageTask{
			Downstream: OpenAIImageProtocolImages,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			N:          1,
		}

		got, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{
			Task: task,
			Account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeWeb,
			},
		})
		require.NoError(t, err)
		require.Equal(t, OpenAIImageRoutePlan{
			Downstream:       OpenAIImageProtocolImages,
			Upstream:         OpenAIImageProtocolBackend,
			SelectorKind:     OpenAIImageAccountSelectorImages,
			ImagesCapability: OpenAIImagesCapabilityBasic,
			Transport:        OpenAIUpstreamTransportHTTPSSE,
		}, got)
	})

	t.Run("account nil default", func(t *testing.T) {
		task := &OpenAIImageTask{
			Model:    "gpt-image-2",
			Prompt:   "draw a cat",
			Endpoint: openAIImagesGenerationsEndpoint,
			N:        1,
		}

		got, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task})
		require.NoError(t, err)
		require.Equal(t, OpenAIImageRoutePlan{
			Downstream:                     OpenAIImageProtocolImages,
			Upstream:                       OpenAIImageProtocolImages,
			SelectorKind:                   OpenAIImageAccountSelectorImages,
			ImagesCapability:               OpenAIImagesCapabilityBasic,
			APIKeyImagesEndpointCapability: OpenAIEndpointCapabilityImagesGenerations,
			Transport:                      OpenAIUpstreamTransportHTTPSSE,
		}, got)
	})

	t.Run("backend downstream", func(t *testing.T) {
		task := &OpenAIImageTask{
			Downstream:       OpenAIImageProtocolBackend,
			Model:            "gpt-image-2",
			Prompt:           "draw a cat",
			Quality:          "high",
			HasNativeOptions: true,
		}

		got, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task})
		require.NoError(t, err)
		require.Equal(t, OpenAIImageRoutePlan{
			Downstream:       OpenAIImageProtocolBackend,
			Upstream:         OpenAIImageProtocolBackend,
			SelectorKind:     OpenAIImageAccountSelectorImages,
			ImagesCapability: OpenAIImagesCapabilityBasic,
			Transport:        OpenAIUpstreamTransportHTTPSSE,
		}, got)
	})
}

func TestPlanOpenAIResponsesImageRouteCandidates(t *testing.T) {
	generation := &OpenAIImageTask{
		Downstream:   OpenAIImageProtocolResponses,
		Model:        "gpt-image-2",
		RequestModel: "gpt-image-2",
		Prompt:       "draw a cat",
		Endpoint:     openAIImagesGenerationsEndpoint,
		N:            1,
	}
	plans, err := PlanOpenAIResponsesImageRouteCandidates(OpenAIImageRoutePlanInput{Task: generation})
	require.NoError(t, err)
	require.Len(t, plans, 3)
	require.Equal(t, OpenAIImageProtocolExcel, plans[2].Upstream)
	require.Equal(t, OpenAIImageProtocolResponses, plans[0].Upstream)
	require.Equal(t, OpenAIEndpointCapabilityResponsesNative, plans[0].EndpointCapability)
	require.Equal(t, OpenAIImageProtocolImages, plans[1].Upstream)
	require.Equal(t, OpenAIEndpointCapabilityImagesGenerations, plans[1].EndpointCapability)

	editTask := cloneOpenAIImageTask(generation)
	editTask.Endpoint = openAIImagesEditsEndpoint
	editTask.InputImageURLs = []string{"data:image/png;base64," + excelImageTestPNGBase64}
	editTask.referenceInputs = []openAIReferenceInput{{FieldName: "image", Value: editTask.InputImageURLs[0]}}
	editPlans, err := PlanOpenAIResponsesImageRouteCandidates(OpenAIImageRoutePlanInput{Task: editTask})
	require.NoError(t, err)
	require.Len(t, editPlans, 3)
	require.Equal(t, OpenAIImageProtocolExcel, editPlans[2].Upstream)
	require.Equal(t, OpenAIEndpointCapabilityImagesEdits, editPlans[1].EndpointCapability)

	fileTask := cloneOpenAIImageTask(generation)
	fileTask.referenceInputs = []openAIReferenceInput{{FieldName: "file", Value: "data:text/plain;base64,SGVsbG8="}}
	filePlans, err := PlanOpenAIResponsesImageRouteCandidates(OpenAIImageRoutePlanInput{Task: fileTask})
	require.NoError(t, err)
	require.Len(t, filePlans, 3)
	require.Equal(t, OpenAIEndpointCapabilityImagesGenerations, filePlans[1].EndpointCapability)
	require.Equal(t, OpenAIImageProtocolExcel, filePlans[2].Upstream)
	require.Equal(t, OpenAIEndpointCapabilityImagesGenerations, filePlans[2].EndpointCapability)

	remoteFileTask := cloneOpenAIImageTask(fileTask)
	remoteFileTask.referenceInputs[0].Value = "https://example.com/document.pdf"
	remotePlans, err := PlanOpenAIResponsesImageRouteCandidates(OpenAIImageRoutePlanInput{Task: remoteFileTask})
	require.NoError(t, err)
	require.Len(t, remotePlans, 1)
	require.NotEqual(t, OpenAIImageProtocolImages, remotePlans[0].Upstream)

	boundTask := cloneOpenAIImageTask(editTask)
	boundTask.SetOpenAIImagePreuploadBinding(&OpenAIImagePreuploadBinding{AccountID: 99})
	boundPlans, err := PlanOpenAIResponsesImageRouteCandidates(OpenAIImageRoutePlanInput{Task: boundTask, ForceBackend: true})
	require.NoError(t, err)
	require.Len(t, boundPlans, 1)
}

func TestPlanOpenAIResponsesImageRouteCandidatesPreserveBackendRoute(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input OpenAIImageRoutePlanInput
	}{
		{name: "force backend", input: OpenAIImageRoutePlanInput{ForceBackend: true}},
		{name: "avoid firefly", input: OpenAIImageRoutePlanInput{AvoidFireFly: true}},
		{name: "firefly constraint", input: OpenAIImageRoutePlanInput{FireFlyConstraint: &FireFlyImageConstraintResult{Avoid: true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := &OpenAIImageTask{
				Downstream:   OpenAIImageProtocolResponses,
				Model:        "gpt-image-2",
				RequestModel: "gpt-image-2",
				Prompt:       "draw a cat",
				Endpoint:     openAIImagesGenerationsEndpoint,
				N:            1,
			}
			_, err := prepareExcelImageTask(task)
			require.NoError(t, err)
			input := tc.input
			input.Task = task
			plans, err := PlanOpenAIResponsesImageRouteCandidates(input)
			require.NoError(t, err)
			if input.ForceBackend {
				require.Len(t, plans, 1)
				require.Equal(t, OpenAIImageProtocolBackend, plans[0].Upstream)
			} else {
				require.Len(t, plans, 3)
				require.Equal(t, OpenAIImageProtocolResponses, plans[0].Upstream)
			}
		})
	}
}

func TestPlanOpenAIResponsesImageRouteRejectsBoundImagesOnlyAPIKey(t *testing.T) {
	task := &OpenAIImageTask{
		Downstream: OpenAIImageProtocolResponses,
		Model:      "gpt-image-2",
		Prompt:     "draw a cat",
		Endpoint:   "/v1/responses",
		N:          1,
	}
	imagesOnly := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{
		openAIEndpointCapabilitiesCredentialKey: []any{"images_generations"},
	}}

	_, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: imagesOnly})
	require.ErrorContains(t, err, "responses_native capability")
}

func TestPlanOpenAIResponsesToImagesFallbackRouteUsesSharedEligibility(t *testing.T) {
	task := &OpenAIImageTask{
		Downstream:   OpenAIImageProtocolResponses,
		Model:        "gpt-image-2",
		RequestModel: "gpt-image-2",
		Prompt:       "draw a cat",
		Endpoint:     openAIImagesGenerationsEndpoint,
		N:            1,
	}
	defaultNative := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: defaultNative, ResponsesImagesFallback: true})
	require.NoError(t, err)
	require.Equal(t, OpenAIImageProtocolImages, plan.Upstream)

	oauth := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{
		openAIEndpointCapabilitiesCredentialKey: []any{"images_generations"},
	}}
	_, err = PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: oauth, ResponsesImagesFallback: true})
	require.ErrorContains(t, err, "openai api key account")

	imagesOnly := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{
		openAIEndpointCapabilitiesCredentialKey: []any{"images_generations"},
	}}
	plan, err = PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: imagesOnly, ResponsesImagesFallback: true})
	require.NoError(t, err)
	require.Equal(t, OpenAIImageProtocolImages, plan.Upstream)
	require.Equal(t, OpenAIEndpointCapabilityImagesGenerations, plan.APIKeyImagesEndpointCapability)

	imagesDisabled := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{
		openAIEndpointCapabilitiesCredentialKey: []any{"images_edits"},
	}}
	_, err = PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: imagesDisabled, ResponsesImagesFallback: true})
	require.ErrorContains(t, err, "images_generations")
}

func TestPlanOpenAIImagesRouteAPIKeyEndpointCapability(t *testing.T) {
	generationTask := &OpenAIImageTask{
		Downstream: OpenAIImageProtocolImages,
		Model:      "gpt-image-2",
		Prompt:     "draw a cat",
		Endpoint:   openAIImagesGenerationsEndpoint,
		N:          1,
	}
	defaultAccount := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: generationTask, Account: defaultAccount})
	require.NoError(t, err)
	require.Equal(t, OpenAIEndpointCapabilityImagesGenerations, plan.APIKeyImagesEndpointCapability)

	editsOnly := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{
		openAIEndpointCapabilitiesCredentialKey: []any{"images_edits"},
	}}
	_, err = PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: generationTask, Account: editsOnly})
	require.ErrorContains(t, err, "does not support images_generations")

	editTask := cloneOpenAIImageTask(generationTask)
	editTask.Endpoint = openAIImagesEditsEndpoint
	editTask.InputImageURLs = []string{"data:image/png;base64,iVBORw0KGgo="}
	editTask.referenceInputs = []openAIReferenceInput{{FieldName: "image", Value: editTask.InputImageURLs[0]}}
	plan, err = PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: editTask, Account: editsOnly})
	require.NoError(t, err)
	require.Equal(t, OpenAIEndpointCapabilityImagesEdits, plan.APIKeyImagesEndpointCapability)

	oauth := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"plan_type": "plus"}}
	_, err = PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: generationTask, Account: oauth})
	require.NoError(t, err)
}

func TestAccountInterfaceCompat_FireFlyImageCapability(t *testing.T) {
	account := testOpenAIImageRoutePlannerFireFlyAccount(7)

	require.True(t, AccountCanServeInterface(account, PlatformOpenAI, AccountInterfaceCapabilityOpenAIImages, false))
	require.False(t, AccountCanServeInterface(account, PlatformOpenAI, AccountInterfaceCapabilityText, false))
	require.False(t, AccountCanServeInterface(account, PlatformOpenAI, AccountInterfaceCapabilityOpenAIChat, false))
	require.False(t, AccountCanServeInterface(account, PlatformOpenAI, AccountInterfaceCapabilityOpenAIResponses, false))
	require.False(t, AccountCanServeInterface(account, PlatformOpenAI, AccountInterfaceCapabilityOpenAIWebBackend, false))
	require.True(t, account.SupportsOpenAIImageCapability(OpenAIImagesCapabilityBasic))
	require.True(t, account.SupportsOpenAIImageCapability(OpenAIImagesCapabilityNative))
	require.False(t, account.IsOpenAIOAuthPaidImagePlan())
}

func testOpenAIImageRoutePlannerAccount(accountType string, planType string) *Account {
	account := &Account{
		Platform: PlatformOpenAI,
		Type:     accountType,
	}
	if planType != "" {
		account.Credentials = map[string]any{"plan_type": planType}
	}
	if accountType == AccountTypeOAuth {
		account.Extra = map[string]any{openAIOAuthWebBackendEnabledExtraKey: true}
	}
	return account
}

func testOpenAIImageRoutePlannerFireFlyAccount(proxyID int64) *Account {
	return &Account{
		Platform: PlatformOpenAI,
		Type:     AccountTypeFireFly,
		ProxyID:  &proxyID,
	}
}

func testOpenAIImageReferenceURLs(count int) []string {
	urls := make([]string, 0, count)
	for i := 0; i < count; i++ {
		urls = append(urls, fmt.Sprintf("https://example.com/ref-%02d.png", i+1))
	}
	return urls
}
