package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type openAIImageEvidenceFailingReader struct{ err error }

func (r openAIImageEvidenceFailingReader) Read([]byte) (int, error) { return 0, r.err }

func openAIImageEvidenceTestPayload() map[string]any {
	return map[string]any{"messages": []any{map[string]any{"id": "user", "author": map[string]any{"role": "user"}, "content": map[string]any{"content_type": "text", "parts": []any{"draw"}}}}}
}

// Positive fixtures explicitly model a current assistant message. Negative role,
// metadata, foreign-branch and patch cases below bypass this fixture helper.
func openAIImageEvidenceTestScopedEvent(payload string) []byte {
	var event map[string]any
	if json.Unmarshal([]byte(payload), &event) != nil {
		return []byte(payload)
	}
	message, _ := event["message"].(map[string]any)
	if message == nil {
		message = map[string]any{"id": "reply", "author": map[string]any{"role": "assistant"}}
		event["message"] = message
	}
	content, _ := message["content"].(map[string]any)
	if content == nil {
		content = map[string]any{}
		message["content"] = content
	}
	if _, exists := content["content_type"]; !exists {
		content["content_type"] = "multimodal_text"
	}
	for _, key := range []string{"parts", "b64_json", "mime_type", "download_url"} {
		if value, exists := event[key]; exists {
			content[key] = value
			delete(event, key)
		}
	}
	body, _ := json.Marshal(event)
	return body
}

func TestOpenAIImageBackendEvidenceReaderPreservesInterruptedFacts(t *testing.T) {
	failure := errors.New("connection interrupted")
	payload := `data: {"conversation_id":"conv-preserved","usage":{"input_tokens":13,"output_tokens":8},"message":{"id":"reply","author":{"role":"assistant"},"content":{"parts":["ready",{"asset_pointer":"file-service://output"}]}}}` + "\n\n"
	resp := &req.Response{Response: &http.Response{Header: http.Header{}, Body: io.NopCloser(io.MultiReader(strings.NewReader(payload), openAIImageEvidenceFailingReader{failure}))}}
	e := &openAIImageBackendEvidence{UserMessageID: "user", StartedAt: time.Now(), Submission: openAIImageBackendAccepted}
	id, pointers, usage, first, reply, err := readOpenAIImageConversationStreamObserved(resp, time.Now(), e.Observe)
	require.ErrorIs(t, err, failure)
	require.Equal(t, "conv-preserved", id)
	require.Len(t, pointers, 1)
	require.Equal(t, 13, usage.InputTokens)
	require.Equal(t, 8, usage.OutputTokens)
	require.NotNil(t, first)
	require.Equal(t, "reply", reply.MessageID)
	require.Equal(t, usage, e.Usage)
	require.False(t, e.TerminalComplete)
}

func TestOpenAIImageBackendEvidenceToolQuotaBoundary(t *testing.T) {
	for _, tc := range []struct {
		name, role, kind, text string
		want                   bool
	}{
		{"tool rejection", "tool", "system_error", "Error calling image_gen.text2im: ChatGPTAgentToolRateLimitException. Try again in 2 hours", true},
		{"assistant quote", "assistant", "text", "Error calling image_gen.text2im: ChatGPTAgentToolRateLimitException", false},
		{"user quote", "user", "system_error", "Error calling image_gen.text2im: ChatGPTAgentToolRateLimitException", false},
		{"other content", "tool", "text", "Error calling image_gen.text2im: ChatGPTAgentToolRateLimitException", false},
		{"other tool", "tool", "system_error", "Error calling python.exec: ChatGPTAgentToolRateLimitException", false},
		{"negative", "tool", "system_error", "Error calling image_gen.text2im did not raise ChatGPTAgentToolRateLimitException", false},
		{"hypothetical", "tool", "system_error", "If Error calling image_gen.text2im raises ChatGPTAgentToolRateLimitException", false},
		{"quoted", "tool", "system_error", "Quoted: Error calling image_gen.text2im: ChatGPTAgentToolRateLimitException", false},
		{"code fence", "tool", "system_error", "```Error calling image_gen.text2im: ChatGPTAgentToolRateLimitException```", false},
		{"Chinese negative", "tool", "system_error", "调用 image_gen.text2im 并未发生 ChatGPTAgentToolRateLimitException", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := &openAIImageBackendEvidence{UserMessageID: "user", StartedAt: time.Now(), Submission: openAIImageBackendAccepted}
			e.Observe([]byte(fmt.Sprintf(`{"message":{"id":"reply","author":{"role":%q},"content":{"content_type":%q,"parts":[%q]}}}`, tc.role, tc.kind, tc.text)))
			e.Observe([]byte("[DONE]"))
			require.Equal(t, tc.want, e.ToolCallRejected)
			if tc.want {
				require.Equal(t, "insufficient_quota", e.FirstError.Code)
				require.True(t, e.generationNotExecuted())
				require.WithinDuration(t, e.StartedAt.Add(2*time.Hour), e.QuotaReset, time.Second)
			} else {
				require.Nil(t, e.FirstError)
			}
		})
	}
}

func TestOpenAIImageBackendEvidencePublicRefusalsAndResetPriority(t *testing.T) {
	for _, tc := range []struct {
		name, payload, code string
		status              int
	}{
		{"policy", `{"error_reason":"content_policy_violation"}`, "moderation_blocked", 400},
		{"typed error", `{"type":"error","code":"moderation_blocked","message":"private prompt"}`, "moderation_blocked", 400},
		{"nested response error", `{"type":"response.failed","response":{"error":{"code":"moderation_blocked"}}}`, "moderation_blocked", 400},
		{"input", `{"error":{"code":"context_length_exceeded","message":"private prompt"}}`, "input_too_large", 400},
		{"attachment", `{"error":{"code":"file_upload_limit","message":"attachment quota reached"}}`, "rate_limit_error", 429},
		{"Chinese image quota", `{"message":{"id":"reply","author":{"role":"assistant"},"content":{"parts":["当前图片生成额度已用完，请稍后重试。"]}}}`, "insufficient_quota", 429},
		{"English image quota", `{"message":{"id":"reply","author":{"role":"assistant"},"content":{"parts":["You've hit the free plan limit for image generation requests."]}}}`, "insufficient_quota", 429},
		{"structured code", `{"error":{"code":"generation_interrupted","message":"private prompt"}}`, "generation_interrupted", 502},
		{"boolean error", `{"error":true}`, "image_generation_failed", 502},
		{"false error markers", `{"error":false,"error_code":false,"error_reason":false}`, "", 0},
		{"user error quote", `{"error_code":"insufficient_quota","message":{"author":{"role":"user"},"content":{"parts":["quote"]}}}`, "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := &openAIImageBackendEvidence{UserMessageID: "user", StartedAt: time.Now(), Submission: openAIImageBackendAccepted}
			e.Observe([]byte(tc.payload))
			if tc.code == "" {
				require.Nil(t, e.FirstError)
				return
			}
			require.NotNil(t, e.FirstError)
			require.Equal(t, tc.code, e.FirstError.Code)
			require.Equal(t, tc.status, e.FirstError.StatusCode)
			require.NotContains(t, e.FirstError.Error(), "private prompt")
		})
	}
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	e := &openAIImageBackendEvidence{UserMessageID: "user", StartedAt: now, Submission: openAIImageBackendAccepted}
	e.Observe([]byte(`{"message":{"id":"reply","author":{"role":"tool"},"content":{"content_type":"system_error","parts":["Error calling image_gen.text2im: ChatGPTAgentToolRateLimitException. Try again in 2 hours"]}}}`))
	require.Equal(t, now.Add(2*time.Hour), e.QuotaReset)
	e.Observe([]byte(`{"type":"conversation_detail_metadata","blocked_features":[{"name":"image_gen","resets_after":"2026-03-01T01:00:00Z"}]}`))
	require.Equal(t, now.Add(time.Hour), e.QuotaReset)
	require.True(t, openAIImageBackendRelativeReset("Try again in 999 hours", now).IsZero())
}

func TestOpenAIImageBackendEvidenceAccumulatesExecutionAndFirstError(t *testing.T) {
	e := &openAIImageBackendEvidence{UserMessageID: "user", StartedAt: time.Now(), Submission: openAIImageBackendAccepted}
	e.Observe(openAIImageEvidenceTestScopedEvent(`{"tool_invoked":true,"usage":{"input_tokens":5}}`))
	e.Observe([]byte(`{"error":{"code":"moderation_blocked","message":"private content"}}`))
	e.beginTurn()
	e.Observe(openAIImageEvidenceTestScopedEvent(`{"tool_invoked":false,"error_code":"insufficient_quota","usage":{"input_tokens":7,"output_tokens":2}}`))
	e.Observe([]byte("[DONE]"))
	require.True(t, e.ToolExecuted)
	require.NotNil(t, e.ToolInvoked)
	require.False(t, *e.ToolInvoked)
	require.False(t, e.generationNotExecuted())
	require.Equal(t, "moderation_blocked", e.FirstError.Code)
	require.NotContains(t, e.FirstError.Error(), "private content")
	require.Equal(t, 12, e.Usage.InputTokens)
	require.Equal(t, 2, e.Usage.OutputTokens)
	require.False(t, e.canContinue(openAIImageBackendAssistantReply{MessageID: "id", Text: "continue"}))
}

func TestOpenAIImageBackendEvidenceContinuationRequiresVisibleTextWithoutTools(t *testing.T) {
	e := &openAIImageBackendEvidence{UserMessageID: "user", Submission: openAIImageBackendAccepted}
	e.Observe([]byte(`{"conversation_id":"same","message":{"id":"analysis","author":{"role":"assistant"},"channel":"analysis","content":{"parts":["internal plan"]}}}`))
	e.Observe([]byte("[DONE]"))
	require.False(t, e.canContinue(openAIImageBackendAssistantReply{MessageID: "analysis", Text: "internal plan"}))
	e.Observe([]byte(`{"conversation_id":"same","message":{"id":"final","author":{"role":"assistant"},"channel":"final","content":{"parts":["Please confirm the style"]}}}`))
	reply := openAIImageBackendAssistantReply{MessageID: "final", Text: "Please confirm the style"}
	require.True(t, e.canContinue(reply))
	e.Observe([]byte(`{"message":{"id":"python","author":{"role":"tool","name":"python"},"content":{"content_type":"system_error","parts":["Error calling image_gen.text2im: ChatGPTAgentToolRateLimitException"]}}}`))
	e.Observe([]byte(`{"tool_invoked":false}`))
	require.Nil(t, e.FirstError)
	require.True(t, e.ToolCallObserved)
	require.False(t, e.canContinue(reply))
	require.False(t, e.generationNotExecuted())
}

func TestOpenAIImageBackendEvidenceFalseFlagCannotClearPendingCalls(t *testing.T) {
	e := &openAIImageBackendEvidence{UserMessageID: "user", Submission: openAIImageBackendAccepted, StartedAt: time.Now()}
	e.Observe([]byte(`{"message":{"id":"call-1","author":{"role":"assistant"},"recipient":"image_gen.text2im","content":{"parts":["draw"]}}}`))
	e.Observe([]byte(`{"tool_invoked":false}`))
	e.Observe([]byte("[DONE]"))
	require.False(t, e.generationNotExecuted())
	e.Observe([]byte(`{"message":{"id":"rejection-1","author":{"role":"tool"},"content":{"content_type":"system_error","parts":["Error calling image_gen.text2im: ChatGPTAgentToolRateLimitException"]}}}`))
	require.False(t, e.generationNotExecuted())
	e.Observe([]byte(`{"message":{"id":"call-2","author":{"role":"assistant"},"recipient":"image_gen.text2im","content":{"parts":["draw"]}}}`))
	e.Observe([]byte(`{"tool_invoked":false}`))
	require.False(t, e.generationNotExecuted())
}

func TestOpenAIImageBackendEvidenceUsageSnapshotsStayMeasured(t *testing.T) {
	e := &openAIImageBackendEvidence{UserMessageID: "user"}
	payload := openAIImageEvidenceTestScopedEvent(`{"usage":{"input_tokens":100,"output_tokens":90,"input_tokens_details":{"text_tokens":80,"image_tokens":20,"cached_tokens":10,"cached_tokens_details":{"image_tokens":3}},"output_tokens_details":{"image_tokens":70,"text_tokens":15,"reasoning_tokens":5}}}`)
	e.Observe(payload)
	e.Observe(payload)
	require.Equal(t, 100, e.Usage.InputTokens)
	require.Equal(t, 90, e.Usage.OutputTokens)
	require.Equal(t, 3, e.Usage.ImageCacheReadTokens)
	require.True(t, e.UsagePresence.input)
	require.True(t, e.UsagePresence.output)
	require.True(t, e.UsagePresence.imageInput)
	require.True(t, e.UsagePresence.imageOutput)
	e.Observe(openAIImageEvidenceTestScopedEvent(`{"usage":{"output_tokens":0,"output_tokens_details":{"image_tokens":0}}}`))
	require.Equal(t, 100, e.Usage.InputTokens)
	require.Equal(t, 20, e.Usage.ImageInputTokens)
	require.Zero(t, e.Usage.OutputTokens)
	require.Zero(t, e.Usage.ImageOutputTokens)
	require.True(t, e.UsagePresence.imageOutput)
	e.beginTurn()
	e.Observe(openAIImageEvidenceTestScopedEvent(`{"usage":{"input_tokens":7,"output_tokens":2}}`))
	require.Equal(t, 107, e.Usage.InputTokens)
	require.Equal(t, 2, e.Usage.OutputTokens)
	require.Equal(t, 3, e.Usage.ImageCacheReadTokens)
	require.False(t, e.UsagePresence.imageOutput)
}

func TestOpenAIImageBackendEvidencePatchPreservesExecutionAcrossFalseAndQuota(t *testing.T) {
	for _, batched := range []bool{false, true} {
		t.Run(fmt.Sprint(batched), func(t *testing.T) {
			e := &openAIImageBackendEvidence{UserMessageID: "user", Phase: "read_stream", Submission: openAIImageBackendAccepted}
			e.Observe([]byte(`{"conversation_id":"same","message":{"id":"reply","author":{"role":"assistant"},"content":{"content_type":"text","parts":["Please confirm the style"]}}}`))
			operation := `{"p":"/message/metadata/tool_invoked","o":"replace","v":true}`
			if batched {
				operation = `{"o":"patch","v":[` + operation + `]}`
			}
			e.Observe([]byte(operation))
			e.Observe([]byte("[DONE]"))
			require.True(t, e.ToolExecuted)
			require.False(t, e.canContinue(openAIImageBackendAssistantReply{MessageID: "reply", Text: "Please confirm the style"}))
			e.Observe([]byte(`{"p":"/message/metadata/tool_invoked","o":"replace","v":false}`))
			e.Observe([]byte(`{"p":"/message/metadata/error_code","o":"add","v":"insufficient_quota"}`))
			require.True(t, e.ToolExecuted)
			require.False(t, *e.ToolInvoked)
			require.False(t, e.generationNotExecuted())
			classified := (&OpenAIGatewayService{}).classifyOpenAIImageBackendAttemptError(context.Background(), testOpenAIImageBackendAccount(), e, e.FirstError)
			var failover *UpstreamFailoverError
			require.False(t, errors.As(classified, &failover))
		})
	}
}

func TestOpenAIImageBackendEvidenceObservedToolRejectionDoesNotReplay(t *testing.T) {
	e := &openAIImageBackendEvidence{UserMessageID: "user", Phase: "read_stream", Submission: openAIImageBackendAccepted}
	e.Observe([]byte(`{"message":{"id":"tool","author":{"role":"tool","name":"image_gen"},"content":{"content_type":"system_error","parts":["Error calling image_gen.text2im: "]}}}`))
	require.False(t, e.generationNotExecuted())
	e.Observe([]byte(`{"p":"/message/content/parts/0","o":"append","v":"ChatGPTAgentToolRateLimitException"}`))
	e.Observe([]byte("[DONE]"))
	require.False(t, e.ToolExecuted)
	require.True(t, e.ToolCallObserved)
	require.False(t, e.quotaFailoverAllowed())
}

func TestOpenAIImageBackendEvidenceEarlierRejectionCannotProveLaterCall(t *testing.T) {
	e := &openAIImageBackendEvidence{UserMessageID: "user", Phase: "read_stream", Submission: openAIImageBackendAccepted}
	e.Observe([]byte(`{"message":{"id":"rejected","author":{"role":"tool"},"content":{"content_type":"system_error","parts":["Error calling image_gen.text2im: ChatGPTAgentToolRateLimitException"]}}}`))
	e.Observe([]byte(`{"message":{"id":"later-call","author":{"role":"assistant"},"recipient":"image_gen.text2im","content":{"parts":["draw"]}}}`))
	e.Observe([]byte("[DONE]"))
	require.False(t, e.generationNotExecuted())
	require.False(t, e.quotaFailoverAllowed())
}

func TestOpenAIImageBackendEvidenceIdentityPatchInvalidatesDelivery(t *testing.T) {
	for _, path := range []string{"/message/author/role", "/message/parent_id", "/message/id"} {
		t.Run(path, func(t *testing.T) {
			e := &openAIImageBackendEvidence{UserMessageID: "user", Submission: openAIImageBackendAccepted}
			e.Observe(openAIImageEvidenceTestScopedEvent(`{"parts":[{"asset_pointer":"file-service://output"}],"usage":{"input_tokens":99}}`))
			require.Len(t, e.ScopedAssets(), 1)
			e.Observe([]byte(fmt.Sprintf(`{"p":%q,"o":"replace","v":"other"}`, path)))
			require.Empty(t, e.ScopedAssets())
			require.Len(t, e.Assets, 1)
			require.Zero(t, e.Usage.InputTokens)
			require.False(t, e.generationNotExecuted())
		})
	}
}

func TestOpenAIImageBackendEvidenceUsageFollowsCurrentBranch(t *testing.T) {
	e := &openAIImageBackendEvidence{UserMessageID: "user", Submission: openAIImageBackendAccepted}
	e.Observe([]byte(`{"parent_id":"user","message":{"id":"a","author":{"role":"assistant"},"content":{"parts":["a"]},"usage":{"input_tokens":99}}}`))
	require.Equal(t, 99, e.Usage.InputTokens)
	e.Observe([]byte(`{"parent_id":"user","message":{"id":"b","author":{"role":"assistant"},"content":{"parts":["b"]}}}`))
	require.Zero(t, e.Usage.InputTokens)
	e.Observe([]byte(`{"p":"/current_node","o":"replace","v":"a"}`))
	require.Equal(t, 99, e.Usage.InputTokens)
	e.Observe([]byte(`{"p":"/current_node","o":"replace","v":"b"}`))
	require.Zero(t, e.Usage.InputTokens)
	e.Observe([]byte(`{"type":"response.completed","response":{"usage":{"input_tokens":13,"output_tokens":8}}}`))
	require.Equal(t, 13, e.Usage.InputTokens)
	require.Equal(t, 8, e.Usage.OutputTokens)
	e.Observe([]byte(`{"p":"/current_node","o":"replace","v":"a"}`))
	require.Equal(t, 13, e.Usage.InputTokens)
}

func TestOpenAIImageBackendEvidenceMalformedFrameStopsReplay(t *testing.T) {
	e := &openAIImageBackendEvidence{UserMessageID: "user", Phase: "read_stream", Submission: openAIImageBackendAccepted}
	e.Observe(openAIImageEvidenceTestScopedEvent(`{"conversation_id":"same","tool_invoked":false,"usage":{"input_tokens":13,"output_tokens":8}}`))
	e.Observe([]byte(`{"message":`))
	e.Observe([]byte("[DONE]"))
	require.Equal(t, "upstream_stream_incomplete", e.FirstError.Code)
	require.False(t, e.generationNotExecuted())
	require.False(t, e.quotaFailoverAllowed())
	require.False(t, e.canContinue(openAIImageBackendAssistantReply{MessageID: "reply", Text: "confirm"}))
	require.Equal(t, 13, e.Usage.InputTokens)
}

func TestOpenAIImageBackendEvidenceOnlyCurrentStructuredOutputIsBillable(t *testing.T) {
	for _, tc := range []struct{ name, raw string }{
		{"user", `{"message":{"id":"user","author":{"role":"user"},"content":{"parts":[{"asset_pointer":"file-service://fake"}]},"usage":{"input_tokens":99}},"usage":{"input_tokens":99}}`},
		{"system", `{"message":{"id":"system","author":{"role":"system"},"content":{"parts":[{"asset_pointer":"file-service://fake"}]},"usage":{"input_tokens":99}},"usage":{"input_tokens":99}}`},
		{"account metadata", `{"type":"conversation_detail_metadata","usage":{"input_tokens":99},"parts":[{"asset_pointer":"file-service://fake"}]}`},
		{"root pointer", `{"usage":{"input_tokens":99},"parts":[{"asset_pointer":"file-service://fake"}]}`},
		{"assistant metadata", `{"message":{"id":"reply","author":{"role":"assistant"},"metadata":{"asset_pointer":"file-service://fake","usage":{"input_tokens":99}},"content":{"parts":["done"]}}}`},
		{"assistant quoted text", `{"message":{"id":"reply","author":{"role":"assistant"},"content":{"parts":["file-service://fake and {\\\"asset_pointer\\\":\\\"file-service://fake\\\"}"]}}}`},
		{"code", `{"message":{"id":"reply","author":{"role":"assistant"},"recipient":"python","content":{"content_type":"code","parts":[{"asset_pointer":"file-service://fake"}]}}}`},
		{"analysis", `{"message":{"id":"reply","author":{"role":"assistant"},"channel":"analysis","content":{"parts":[{"asset_pointer":"file-service://fake"}]}}}`},
		{"foreign parent", `{"parent_id":"other-user","message":{"id":"reply","author":{"role":"assistant"},"content":{"parts":[{"asset_pointer":"file-service://fake"}]},"usage":{"input_tokens":99}},"usage":{"input_tokens":99}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := &openAIImageBackendEvidence{UserMessageID: "user", Phase: "read_stream", Submission: openAIImageBackendAccepted}
			require.True(t, gjson.Valid(tc.raw))
			e.Observe([]byte(tc.raw))
			e.Observe([]byte("[DONE]"))
			require.Empty(t, e.Assets)
			require.Empty(t, e.ScopedAssets())
			require.Equal(t, OpenAIUsage{}, e.Usage)
		})
	}
	e := &openAIImageBackendEvidence{UserMessageID: "user", Phase: "read_stream", Submission: openAIImageBackendAccepted}
	e.Observe([]byte(`{"conversation_id":"same","message":{"id":"tool","author":{"role":"tool","name":"image_gen"},"content":{"content_type":"multimodal_text","parts":[{"asset_pointer":"file-service://real"}]},"usage":{"input_tokens":13,"output_tokens":8}}}`))
	require.Len(t, e.Assets, 1)
	require.Len(t, e.ScopedAssets(), 1)
	require.Equal(t, 13, e.Usage.InputTokens)
	e.Observe([]byte(`{"p":"/message/content/parts/0/asset_pointer","o":"replace","v":"file-service://updated"}`))
	require.Len(t, e.Assets, 2)
	require.Len(t, e.ScopedAssets(), 1)
	require.Equal(t, "file-service://updated", e.ScopedAssets()[0].Pointer)
}

func TestOpenAIImageBackendEvidenceDetailRequiresExactRequestUser(t *testing.T) {
	e := &openAIImageBackendEvidence{UserMessageID: "user", ConversationID: "same", Phase: "read_stream", Submission: openAIImageBackendAccepted}
	e.Observe([]byte(`{"message":{"id":"stream","author":{"role":"tool","name":"image_gen"},"content":{"parts":[{"asset_pointer":"file-service://stream"}]}}}`))
	require.Len(t, e.ScopedAssets(), 1)
	foreign := []byte(`{"id":"same","current_node":"foreign-tool","mapping":{"foreign-tool":{"parent":"foreign-user","message":{"id":"foreign-tool","author":{"role":"tool"},"content":{"parts":[{"asset_pointer":"file-service://foreign"}]},"usage":{"input_tokens":99}}},"foreign-user":{"message":{"id":"foreign-user","author":{"role":"user"}}}}}`)
	e.Phase = "poll"
	e.ObserveConversationDetail(foreign)
	require.Empty(t, e.ScopedAssets())
	require.Len(t, e.Assets, 1)
	require.Zero(t, e.Usage.InputTokens)
	valid := []byte(`{"id":"same","current_node":"current-tool","mapping":{"current-tool":{"parent":"user","message":{"id":"current-tool","author":{"role":"tool"},"content":{"parts":[{"asset_pointer":"file-service://current"}]},"usage":{"input_tokens":13}}},"user":{"message":{"id":"user","author":{"role":"user"}}},"sibling":{"parent":"user","message":{"id":"sibling","author":{"role":"tool"},"content":{"parts":[{"asset_pointer":"file-service://sibling"}]},"usage":{"input_tokens":99}}}}}`)
	e.ObserveConversationDetail(valid)
	require.Len(t, e.ScopedAssets(), 1)
	require.Equal(t, "file-service://current", e.ScopedAssets()[0].Pointer)
	require.Len(t, e.Assets, 2)
	require.Equal(t, 13, e.Usage.InputTokens)
}

func TestOpenAIImageBackendEvidenceRecoveryErrorsNeverFailover(t *testing.T) {
	for _, phase := range []string{"poll", "download", "sandbox_detail", "sandbox_download", "format_validation"} {
		for _, status := range []int{401, 429, 503} {
			t.Run(fmt.Sprintf("%s/%d", phase, status), func(t *testing.T) {
				e := &openAIImageBackendEvidence{UserMessageID: "user", Phase: "read_stream", Submission: openAIImageBackendAccepted}
				e.Observe([]byte(`{"message":{"id":"reply","author":{"role":"assistant"},"metadata":{"tool_invoked":false},"content":{"parts":["done"]}}}`))
				e.Observe([]byte("[DONE]"))
				require.True(t, e.generationNotExecuted())
				e.Phase = phase
				cause := &openAIImageStatusError{StatusCode: status, Phase: phase, ResponseBody: []byte(`{"error":{"code":"insufficient_quota"}}`)}
				classified := (&OpenAIGatewayService{}).classifyOpenAIImageBackendAttemptError(context.Background(), testOpenAIImageBackendAccount(), e, cause)
				var failover *UpstreamFailoverError
				require.False(t, errors.As(classified, &failover))
				var public *OpenAIImagesUpstreamError
				require.ErrorAs(t, classified, &public)
				require.Nil(t, public.Cause)
				require.True(t, e.irreversible())
			})
		}
	}
	// Detail-sourced quota is diagnostic only, even if a caller restores an
	// earlier stream phase before wrapping it.
	e := &openAIImageBackendEvidence{UserMessageID: "user", Phase: "read_stream", Submission: openAIImageBackendAccepted}
	e.ObserveConversationDetail([]byte(`{"current_node":"reply","mapping":{"reply":{"parent":"user","message":{"id":"reply","author":{"role":"assistant"},"metadata":{"tool_invoked":false,"error_code":"insufficient_quota"},"status":"finished_successfully","end_turn":true,"content":{"parts":["quota"]}}},"user":{"message":{"id":"user","author":{"role":"user"}}}}}`))
	require.NotNil(t, e.FirstError)
	require.False(t, e.quotaFailoverAllowed())
}

func TestOpenAIImageBackendSharedReaderKeepsSearchTextContract(t *testing.T) {
	payload := "data: " + `{"message":{"id":"reply","author":{"role":"assistant"},"content":{"parts":["ChatGPTAgentToolRateLimitException is a quoted term"]}},"type":"conversation_detail_metadata","blocked_features":[{"name":"image_gen","resets_after":"2099-01-01T00:00:00Z"}]}` + "\n\ndata: [DONE]\n\n"
	resp := &req.Response{Response: &http.Response{Header: http.Header{}, Body: io.NopCloser(strings.NewReader(payload))}}
	_, _, _, _, reply, err := readOpenAIImageConversationStream(resp, time.Now())
	require.NoError(t, err)
	require.Contains(t, reply.Text, "quoted term")
}

func TestOpenAIImageBackendAttemptPostCountsAndMeasuredUsage(t *testing.T) {
	for _, tc := range []struct {
		name         string
		postStatus   int
		stream       string
		postError    bool
		pollStatus   int
		wantPosts    int
		wantFailover bool
		wantResult   bool
		wantImages   int
		wantCode     string
	}{
		{"uncertain network", 0, "", true, 0, 1, false, true, 0, "image_generation_failed"},
		{"post 408", 408, `{"error":{"code":"timeout"}}`, false, 0, 1, false, true, 0, "timeout"},
		{"post 409", 409, `{"error":{"code":"conflict"}}`, false, 0, 1, false, true, 0, "conflict"},
		{"post 503", 503, `{"error":{"code":"server_error"}}`, false, 0, 1, false, true, 0, "server_error"},
		{"confirmed image rejection", 429, `{"error":{"code":"insufficient_quota"}}`, false, 0, 1, true, false, 0, "insufficient_quota"},
		{"rejected HTTP limit preserves existing retry", 429, `{"error":{"code":"rate_limit_exceeded"}}`, false, 0, 1, true, false, 0, "rate_limit_exceeded"},
		{"input HTTP rejection", 413, `{"error":{"message":"request body exceeds size"}}`, false, 0, 1, false, false, 0, "input_too_large"},
		{"confirmed attachment rejection", 200, `{"tool_invoked":false,"error":{"code":"file_upload_limit","message":"attachment quota reached"}}`, false, 0, 1, true, false, 0, "rate_limit_error"},
		{"quota after execution", 200, `{"tool_invoked":true,"usage":{"input_tokens":13,"output_tokens":8},"error_code":"insufficient_quota"}`, false, 0, 1, false, true, 0, "insufficient_quota"},
		{"policy", 200, `{"tool_invoked":false,"error_code":"moderation_blocked","usage":{"input_tokens":13,"output_tokens":8}}`, false, 0, 1, false, true, 0, "moderation_blocked"},
		{"poll 401", 200, `{"conversation_id":"same","tool_invoked":true,"usage":{"input_tokens":13,"output_tokens":8}}`, false, 401, 1, false, true, 0, "image_generation_failed"},
		{"poll 429", 200, `{"conversation_id":"same","tool_invoked":true,"usage":{"input_tokens":13,"output_tokens":8}}`, false, 429, 1, false, true, 0, "image_generation_failed"},
		{"poll 503", 200, `{"conversation_id":"same","tool_invoked":true,"usage":{"input_tokens":13,"output_tokens":8}}`, false, 503, 1, false, true, 0, "image_generation_failed"},
		{"ordinary continuation bounded", 200, `{"conversation_id":"same","message":{"id":"text","author":{"role":"assistant"},"content":{"parts":["Please confirm the style"]}},"usage":{"input_tokens":13,"output_tokens":8}}`, false, 0, 2, false, true, 0, "no_image_generated"},
		{"valid image before quota", 200, `{"tool_invoked":true,"b64_json":"` + excelImageTestPNGBase64 + `","mime_type":"image/png","error_code":"insufficient_quota","usage":{"input_tokens":13,"output_tokens":8}}`, false, 0, 1, false, true, 1, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			posts := 0
			polls := 0
			client := newOpenAIImageTestReqClient(t, func(request *http.Request) (*http.Response, error) {
				if request.Method == http.MethodPost {
					posts++
					if tc.postError {
						return nil, errors.New("network write result unknown")
					}
					body := tc.stream
					if tc.postStatus == 200 {
						// Each continuation gets its own real request user seed.
						requestBody, readErr := io.ReadAll(request.Body)
						require.NoError(t, readErr)
						userID := gjson.GetBytes(requestBody, "messages.0.id").String()
						var event map[string]any
						require.NoError(t, json.Unmarshal(openAIImageEvidenceTestScopedEvent(body), &event))
						event["parent_id"] = userID
						scoped, marshalErr := json.Marshal(event)
						require.NoError(t, marshalErr)
						body = "data: " + string(scoped) + "\n\ndata: [DONE]\n\n"
					}
					return newOpenAIImageTestHTTPResponse(request, tc.postStatus, nil, []byte(body)), nil
				}
				polls++
				require.Equal(t, "https://chatgpt.com/backend-api/conversation/same", request.URL.String())
				return newOpenAIImageTestHTTPResponse(request, tc.pollStatus, nil, []byte(`{"error":{"message":"read failed"}}`)), nil
			})
			timing := openAIImageBackendTimingOptions{PollTimeout: 15 * time.Millisecond, InitialPollDelay: -1, PollMinInterval: time.Millisecond, RetryBackoffBase: time.Millisecond, RetryBackoffMax: time.Millisecond, RawFallbackDelay: time.Millisecond}
			result, err := (&OpenAIGatewayService{}).executeOpenAIImageBackendConversation(context.Background(), nil, testOpenAIImageBackendAccount(), &OpenAIImagesRequest{Model: "gpt-image-2", N: 1}, client, nil, nil, openAIImageEvidenceTestPayload(), nil, "auto", 1, timing, 4096)
			require.Equal(t, tc.wantPosts, posts)
			var failover *UpstreamFailoverError
			require.Equal(t, tc.wantFailover, errors.As(err, &failover))
			require.Equal(t, tc.wantResult, result != nil)
			if tc.wantCode == "" {
				require.NoError(t, err)
			} else {
				var public *OpenAIImagesUpstreamError
				if !errors.As(err, &public) && failover != nil {
					require.Equal(t, tc.wantCode, gjson.GetBytes(failover.ResponseBody, "error.code").String())
				} else {
					require.ErrorAs(t, err, &public)
					require.Equal(t, tc.wantCode, public.Code)
				}
			}
			if result != nil {
				require.Equal(t, tc.wantImages, result.ImageCount)
				if strings.Contains(tc.stream, "input_tokens") {
					multiplier := tc.wantPosts
					require.Equal(t, 13*multiplier, result.Usage.InputTokens)
					require.Equal(t, 8*multiplier, result.Usage.OutputTokens)
				}
				require.Zero(t, result.Usage.ImageOutputTokens)
			}
			if tc.pollStatus != 0 {
				require.Positive(t, polls)
			}
		})
	}
}

func TestOpenAIImageBackendDownloadFailurePreservesPartialOutput(t *testing.T) {
	for _, status := range []int{401, 429, 503} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			posts := 0
			client := newOpenAIImageTestReqClient(t, func(request *http.Request) (*http.Response, error) {
				if request.Method == http.MethodPost {
					posts++
					payload := `{"usage":{"input_tokens":13,"output_tokens":8},"parts":[{"b64_json":"` + excelImageTestPNGBase64 + `","mime_type":"image/png"},{"download_url":"https://files.oaiusercontent.com/result.png"}]}`
					return newOpenAIImageTestHTTPResponse(request, 200, nil, []byte("data: "+string(openAIImageEvidenceTestScopedEvent(payload))+"\n\ndata: [DONE]\n\n")), nil
				}
				require.Equal(t, "https://files.oaiusercontent.com/result.png", request.URL.String())
				return newOpenAIImageTestHTTPResponse(request, status, nil, []byte(`{"error":{"code":"download_failed"}}`)), nil
			})
			previousFactory := openAIWebSandboxDownloaderFactory
			openAIWebSandboxDownloaderFactory = func(_ *req.Client, headers http.Header, budget *openAIWebSandboxBudget) *openAIWebSandboxDownloader {
				downloader := newOpenAIWebSandboxDownloader(client, headers, budget)
				downloader.accountHTTP.Transport = client.GetTransport().Clone()
				downloader.publicHTTP.Transport = client.GetTransport().Clone()
				downloader.validateTarget = func(context.Context, *url.URL) error { return nil }
				return downloader
			}
			t.Cleanup(func() { openAIWebSandboxDownloaderFactory = previousFactory })
			timing := openAIImageBackendTimingOptions{PollTimeout: time.Millisecond, PollMinInterval: time.Millisecond, RetryBackoffBase: time.Millisecond, RetryBackoffMax: time.Millisecond}
			result, err := (&OpenAIGatewayService{}).executeOpenAIImageBackendConversation(context.Background(), nil, testOpenAIImageBackendAccount(), &OpenAIImagesRequest{Model: "gpt-image-2", N: 2}, client, nil, nil, openAIImageEvidenceTestPayload(), nil, "auto", 2, timing, 4096)
			require.Error(t, err)
			var failover *UpstreamFailoverError
			require.False(t, errors.As(err, &failover))
			require.Equal(t, 1, posts)
			require.NotNil(t, result)
			require.Len(t, result.Items, 1)
			require.Equal(t, 1, result.ImageCount)
			require.Equal(t, 13, result.Usage.InputTokens)
			require.Equal(t, 8, result.Usage.OutputTokens)
			require.Zero(t, result.Usage.ImageOutputTokens)
		})
	}
}

func TestOpenAIImageBackendRecoveryKeepsRemainingContextBudget(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	posts, polls := 0, 0
	client := newOpenAIImageTestReqClient(t, func(request *http.Request) (*http.Response, error) {
		actual, ok := request.Context().Deadline()
		require.True(t, ok)
		require.Equal(t, deadline, actual)
		if request.Method == http.MethodPost {
			posts++
			return newOpenAIImageTestHTTPResponse(request, 200, nil, []byte("data: "+string(openAIImageEvidenceTestScopedEvent(`{"conversation_id":"same","tool_invoked":true,"usage":{"input_tokens":13,"output_tokens":8}}`))+"\n\ndata: [DONE]\n\n")), nil
		}
		polls++
		cancel()
		return newOpenAIImageTestHTTPResponse(request, 503, nil, []byte(`{"error":{"code":"read_failed"}}`)), nil
	})
	timing := openAIImageBackendTimingOptions{PollTimeout: time.Hour, InitialPollDelay: -1, PollMinInterval: time.Millisecond, RetryBackoffBase: time.Millisecond, RetryBackoffMax: time.Millisecond}
	result, err := (&OpenAIGatewayService{}).executeOpenAIImageBackendConversation(ctx, nil, testOpenAIImageBackendAccount(), &OpenAIImagesRequest{Model: "gpt-image-2", N: 1}, client, nil, nil, openAIImageEvidenceTestPayload(), nil, "auto", 1, timing, 4096)
	require.Error(t, err)
	require.Equal(t, 1, posts)
	require.Positive(t, polls)
	require.NotNil(t, result)
	require.Equal(t, 13, result.Usage.InputTokens)
	require.Equal(t, 8, result.Usage.OutputTokens)
}

func TestOpenAIImageBackendInterruptedPostKeepsUsageWithoutContinuation(t *testing.T) {
	posts := 0
	client := newOpenAIImageTestReqClient(t, func(request *http.Request) (*http.Response, error) {
		posts++
		response := newOpenAIImageTestHTTPResponse(request, 200, nil, nil)
		payload := "data: " + `{"message":{"id":"text","author":{"role":"assistant"},"content":{"parts":["please confirm"]}},"usage":{"input_tokens":13,"output_tokens":8}}` + "\n\n"
		response.Body = io.NopCloser(io.MultiReader(strings.NewReader(payload), openAIImageEvidenceFailingReader{io.ErrUnexpectedEOF}))
		return response, nil
	})
	result, err := (&OpenAIGatewayService{}).executeOpenAIImageBackendConversation(context.Background(), nil, testOpenAIImageBackendAccount(), &OpenAIImagesRequest{Model: "gpt-image-2", N: 1}, client, nil, nil, openAIImageEvidenceTestPayload(), nil, "auto", 1, defaultOpenAIImageBackendTimingOptions(), 4096)
	require.Error(t, err)
	require.Equal(t, 1, posts)
	require.NotNil(t, result)
	require.Equal(t, 13, result.Usage.InputTokens)
	require.Equal(t, 8, result.Usage.OutputTokens)
	require.Zero(t, result.ImageCount)
	require.True(t, result.Incomplete)
}

func TestOpenAIImageBackendFailureEgressThreeProtocols(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, protocol := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses, OpenAIImageProtocolChatCompletions} {
		for _, stream := range []bool{false, true} {
			for _, imageCount := range []int{0, 1} {
				t.Run(fmt.Sprintf("%s/stream=%t/images=%d", protocol, stream, imageCount), func(t *testing.T) {
					recorder := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(recorder)
					c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
					task := &OpenAIImageTask{Model: "gpt-image-2", Downstream: protocol, ResponseFormat: "b64_json", Stream: stream, N: 2}
					result := &OpenAIImageResult{Model: task.Model, UpstreamProtocol: OpenAIImageProtocolBackend, ImageCount: imageCount, Usage: OpenAIUsage{InputTokens: 13, OutputTokens: 8, TextInputTokens: 8, ImageInputTokens: 5, CacheReadInputTokens: 4, ImageCacheReadTokens: 2, CacheCreationInputTokens: 3, CacheCreation30mInputTokens: 1, CacheCreation12hInputTokens: 2, ImageOutputTokens: 6, TextOutputTokens: 1, ThinkingTokens: 1}}
					if imageCount > 0 {
						result.Images = []OpenAIImageArtifact{{B64JSON: excelImageTestPNGBase64, MIMEType: "image/png", OutputFormat: "png"}}
					}
					cause := openAIImageBackendPublicError("upstream_incomplete", "")
					require.NoError(t, writeOpenAIImageBackendFailureEgress(c, task, result, protocol, cause))
					body := recorder.Body.String()
					terminal := body
					if stream {
						for _, event := range parseOpenAIImageTestSSEEvents(body) {
							if event.Name == "response.failed" {
								terminal = gjson.Get(event.Data, "response").Raw
							}
							if event.Name == "error" {
								terminal = event.Data
							}
						}
					}
					detailsField := "usage.input_tokens_details"
					if protocol == OpenAIImageProtocolChatCompletions {
						detailsField = "usage.prompt_tokens_details"
					}
					require.Equal(t, int64(4), gjson.Get(terminal, detailsField+".cached_tokens").Int())
					require.Equal(t, int64(2), gjson.Get(terminal, detailsField+".cached_tokens_details.image_tokens").Int())
					require.Equal(t, int64(5), gjson.Get(terminal, detailsField+".image_tokens").Int())
					require.Equal(t, int64(8), gjson.Get(terminal, detailsField+".text_tokens").Int())
					for field, expected := range map[string]int64{"cache_read_input_tokens": 4, "image_cache_read_tokens": 2, "cache_creation_input_tokens": 3, "cache_creation_30m_input_tokens": 1, "cache_creation_12h_input_tokens": 2} {
						require.Equal(t, expected, gjson.Get(terminal, "usage."+field).Int(), field)
					}
					require.Contains(t, body, "upstream_incomplete")
					require.True(t, OpenAIImageStreamErrorCommunicated(c))
					if imageCount > 0 {
						require.Contains(t, body, excelImageTestPNGBase64)
					}
					if stream {
						require.Equal(t, 1, strings.Count(body, "data: [DONE]"))
						require.NotContains(t, body, "event: response.completed")
						if protocol == OpenAIImageProtocolResponses {
							require.Equal(t, 1, strings.Count(body, "event: response.failed"))
						}
					} else {
						require.Equal(t, 502, recorder.Code)
						require.Equal(t, "failed", gjson.Get(body, "status").String())
						usageField := "usage.input_tokens"
						if protocol == OpenAIImageProtocolChatCompletions {
							usageField = "usage.prompt_tokens"
						}
						require.Equal(t, int64(13), gjson.Get(body, usageField).Int())
					}
					require.NoError(t, writeOpenAIImageBackendFailureEgress(c, task, result, protocol, cause))
					require.Equal(t, body, recorder.Body.String())
				})
			}
		}
	}
}
