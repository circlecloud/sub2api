package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFireFlyImageConstraintsFileAndPromptBoundaries(t *testing.T) {
	textDataURL := func(contentType string, value string) string {
		return "data:" + contentType + ";base64," + base64.StdEncoding.EncodeToString([]byte(value))
	}

	t.Run("text files below 30KB and non gif image urls are allowed", func(t *testing.T) {
		jsonFile := `{"商品":"测试夹克","卖点":"轻薄保暖"}`
		htmlFile := `<html><body>商品说明</body></html>`
		result := ComputeFireFlyImageConstraintsForRequest(&OpenAIImagesRequest{
			Prompt:         "生成一张中英文产品介绍图",
			InputImageURLs: []string{"https://example.test/source.jpg", "https://example.test/style.png"},
			referenceInputs: []openAIReferenceInput{
				{FieldName: "file", Value: textDataURL("application/json", jsonFile), FileName: "商品信息.json"},
				{FieldName: "file", Value: textDataURL("text/html", htmlFile), FileName: "说明.html"},
			},
		})

		require.False(t, result.Avoid)
	})

	t.Run("text file total exactly 30KB avoids FireFly", func(t *testing.T) {
		result := ComputeFireFlyImageConstraintsForRequest(&OpenAIImagesRequest{
			Prompt: "draw",
			referenceInputs: []openAIReferenceInput{{
				FieldName: "file",
				Value:     textDataURL("text/plain", strings.Repeat("a", fireFlyRouteTextFilesMaxBytes)),
				FileName:  "spec.txt",
			}},
		})

		require.True(t, result.Avoid)
		require.Equal(t, FireFlyImageConstraintReasonTextFilesExceed30KB, result.Reason)
	})

	t.Run("binary file below 30KB avoids FireFly", func(t *testing.T) {
		binaryData := bytes.Repeat([]byte{0xff, 0x00, 0x01, 0x02}, 8)
		result := ComputeFireFlyImageConstraintsForRequest(&OpenAIImagesRequest{
			Prompt: "draw",
			referenceInputs: []openAIReferenceInput{{
				FieldName: "file",
				Value:     "data:application/octet-stream;base64," + base64.StdEncoding.EncodeToString(binaryData),
				FileName:  "spec.bin",
			}},
		})

		require.True(t, result.Avoid)
		require.Equal(t, FireFlyImageConstraintReasonNonTextFile, result.Reason)
	})

	t.Run("remote file URL avoids FireFly because size and type are unknown", func(t *testing.T) {
		result := ComputeFireFlyImageConstraintsForRequest(&OpenAIImagesRequest{
			Prompt: "draw",
			referenceInputs: []openAIReferenceInput{{
				FieldName: "file",
				Value:     "https://example.test/spec.txt",
				FileName:  "spec.txt",
			}},
		})

		require.True(t, result.Avoid)
		require.Equal(t, FireFlyImageConstraintReasonUnknownFile, result.Reason)
	})

	t.Run("gif image url and data url are allowed for FireFly upload conversion", func(t *testing.T) {
		result := ComputeFireFlyImageConstraintsForRequest(&OpenAIImagesRequest{
			Prompt:         "draw",
			InputImageURLs: []string{"https://example.test/source.GIF?download=1"},
			referenceInputs: []openAIReferenceInput{{
				FieldName: "image",
				Value:     "data:image/gif;base64,R0lGODlhAQABAIAAAAUEBA==",
			}},
		})

		require.False(t, result.Avoid)
	})

	t.Run("prompt plus attached text files over 32000 unicode characters avoids FireFly", func(t *testing.T) {
		result := ComputeFireFlyImageConstraintsForRequest(&OpenAIImagesRequest{
			Prompt: strings.Repeat("猫", fireFlyPromptMaxCharacters-10),
			referenceInputs: []openAIReferenceInput{{
				FieldName: "file",
				Value:     textDataURL("text/plain", strings.Repeat("狗", 20)),
				FileName:  "spec.txt",
			}},
		})

		require.True(t, result.Avoid)
		require.Equal(t, FireFlyImageConstraintReasonPromptExceeds32000, result.Reason)
	})
}

func TestPlanOpenAIImageRouteFireFlyConstraint(t *testing.T) {
	constraint := FireFlyImageConstraintResult{Avoid: true, Reason: FireFlyImageConstraintReasonTextFilesExceed30KB, Message: "avoid firefly"}
	task := &OpenAIImageTask{
		Downstream: OpenAIImageProtocolImages,
		Model:      "gpt-image-2",
		Prompt:     "draw",
		Endpoint:   openAIImagesGenerationsEndpoint,
		N:          1,
	}

	t.Run("FireFly account is rejected", func(t *testing.T) {
		_, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: testOpenAIImageRoutePlannerFireFlyAccount(7), FireFlyConstraint: &constraint})

		require.ErrorContains(t, err, "avoid firefly")
	})

	t.Run("API key keeps its Images route", func(t *testing.T) {
		account := testOpenAIImageRoutePlannerAccount(AccountTypeAPIKey, "")
		account.Extra = map[string]any{"use_responses_api": true}
		plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account, FireFlyConstraint: &constraint})

		require.NoError(t, err)
		require.Equal(t, OpenAIImageProtocolImages, plan.Upstream)
		require.Equal(t, OpenAIImageAccountSelectorImages, plan.SelectorKind)
		require.Equal(t, OpenAIEndpointCapabilityAny, plan.EndpointCapability)
		require.Equal(t, OpenAIImagesCapabilityBasic, plan.ImagesCapability)
	})

	t.Run("backend routed OAuth keeps backend", func(t *testing.T) {
		plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: testOpenAIImageRoutePlannerAccount(AccountTypeOAuth, "free"), FireFlyConstraint: &constraint})

		require.NoError(t, err)
		require.Equal(t, OpenAIImageProtocolBackend, plan.Upstream)
		require.Equal(t, OpenAIImageAccountSelectorImages, plan.SelectorKind)
		require.Equal(t, OpenAIImagesCapabilityBasic, plan.ImagesCapability)
	})

	t.Run("responses downstream falls back from backend to Responses for API key", func(t *testing.T) {
		responsesTask := *task
		responsesTask.Downstream = OpenAIImageProtocolResponses
		account := testOpenAIImageRoutePlannerAccount(AccountTypeAPIKey, "")
		account.Extra = map[string]any{"use_responses_api": true}
		plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: &responsesTask, Account: account, FireFlyConstraint: &constraint})

		require.NoError(t, err)
		require.Equal(t, OpenAIImageProtocolResponses, plan.Upstream)
		require.Equal(t, OpenAIImageAccountSelectorEndpoint, plan.SelectorKind)
	})
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForFireFlyPreferredImagesLogsFireFlyFailure(t *testing.T) {
	ctx := context.Background()
	groupID := int64(72004)
	backendOnly := newBackendImageLoginEligibilityTestAccount(720041, groupID)
	svc := newBackendImageSchedulerTestService([]Account{backendOnly})

	selection, decision, err := svc.SelectAccountWithSchedulerForFireFlyPreferredImages(ctx, &groupID, "", "gpt-image-2", nil, OpenAIImagesCapabilityNative)

	require.Nil(t, selection)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Equal(t, "login_backend_only", decision.FailureReason)
	require.Contains(t, decision.FailureDetail, "FireFly:")
	require.Contains(t, decision.FailureDetail, "required_platform=openai:firefly")
	require.Contains(t, decision.FailureDetail, "Fallback:")
	require.Contains(t, decision.FailureDetail, "login_backend_only")
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForFireFlyConstrainedImages(t *testing.T) {
	ctx := context.Background()
	groupID := int64(72001)

	t.Run("prefers Web Backend over Responses", func(t *testing.T) {
		backend := newBackendImageEligibilityTestAccount(720011, groupID, true)
		backend.Priority = 0
		paid := newBackendImageEligibilityTestAccount(720012, groupID, true)
		paid.Credentials = map[string]any{"access_token": "paid-token", "plan_type": "plus"}
		paid.Extra = map[string]any{}
		paid.Priority = 100
		svc := newBackendImageSchedulerTestService([]Account{backend, paid})

		selection, _, err := svc.SelectAccountWithSchedulerForFireFlyConstrainedImages(ctx, &groupID, "", "gpt-image-2", nil)

		require.NoError(t, err)
		require.NotNil(t, selection)
		require.Equal(t, backend.ID, selection.Account.ID)
		require.Equal(t, OpenAIWebBackendRoute, selection.Account.ResolveOpenAIWebBackendRoute())
	})

	t.Run("falls back to Responses native", func(t *testing.T) {
		paid := newBackendImageEligibilityTestAccount(720022, groupID, true)
		paid.Credentials = map[string]any{"access_token": "paid-token", "plan_type": "plus"}
		paid.Extra = map[string]any{}
		svc := newBackendImageSchedulerTestService([]Account{paid})

		selection, _, err := svc.SelectAccountWithSchedulerForFireFlyConstrainedImages(ctx, &groupID, "", "gpt-image-2", nil)

		require.NoError(t, err)
		require.NotNil(t, selection)
		require.Equal(t, paid.ID, selection.Account.ID)
		require.Equal(t, OpenAIImagesOAuthRouteResponses, selection.Account.ResolveOpenAIWebBackendRoute())
	})

	t.Run("only FireFly returns no available", func(t *testing.T) {
		proxyID := int64(1)
		firefly := Account{ID: 720031, Platform: PlatformOpenAI, Type: AccountTypeFireFly, Status: StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID}, ProxyID: &proxyID}
		svc := newBackendImageSchedulerTestService([]Account{firefly})

		selection, decision, err := svc.SelectAccountWithSchedulerForFireFlyConstrainedImages(ctx, &groupID, "", "gpt-image-2", nil)

		require.Nil(t, selection)
		require.Error(t, err)
		require.True(t, errors.Is(err, ErrNoAvailableAccounts))
		require.Contains(t, decision.FailureDetail, "Web Backend")
		require.Contains(t, decision.FailureDetail, "Responses")
	})
}
