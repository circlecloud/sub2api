package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type excelModelRouterSettingRepo struct {
	*gatewayForwardingSettingRepoStub
	reads atomic.Int32
}

func (r *excelModelRouterSettingRepo) GetValue(ctx context.Context, key string) (string, error) {
	if key == SettingKeyOpenAIModelRouterBlock {
		r.reads.Add(1)
	}
	return r.gatewayForwardingSettingRepoStub.GetValue(ctx, key)
}

func excelModelRouterSettings(t *testing.T, enabled bool, requestModel string) (*SettingService, *excelModelRouterSettingRepo) {
	t.Helper()
	gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
	t.Cleanup(func() { gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil)) })
	rule := OpenAIModelRouterBlockConfig{Enabled: enabled, Rules: []OpenAIModelRouterBlockRule{{RequestModel: requestModel, ResponseModel: "blocked-model", CooldownMinutes: 10}}}
	repo := &excelModelRouterSettingRepo{gatewayForwardingSettingRepoStub: &gatewayForwardingSettingRepoStub{values: map[string]string{
		SettingKeyOpenAIModelRouterBlock:        string(excelJSON(t, rule)),
		SettingKeyOpenAIExcelRetryIntervals:     "[1,1,1]",
		SettingKeyOpenAIExcelRetryStatusCodes:   "[429]",
		SettingKeyOpenAIExcelRetrySSEErrorCodes: `["rate_limit_exceeded"]`,
	}}}
	return NewSettingService(repo, &config.Config{}), repo
}

func TestExcelModelRouterPublicIngress(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, stream := range []bool{false, true} {
			for _, late := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/stream=%t/late=%t", ingress, stream, late), func(t *testing.T) {
					settings, settingsRepo := excelModelRouterSettings(t, true, "gpt-5.6-sol")
					account := excelTestAccount()
					account.Credentials["model_mapping"] = map[string]any{"client-alias": "gpt-5.6-sol"}
					existing := time.Now().Add(time.Hour)
					account.Extra = map[string]any{"model_rate_limits": map[string]any{"gpt-5.6-sol": map[string]any{"rate_limit_reset_at": existing.Format(time.RFC3339)}}}
					parent := excelTestParent()
					cooldown := &modelRouterCooldownRepo{AccountRepository: &excelTestRepo{parent: parent, route: account}}
					transport := &excelTestHTTP{do: func(req *http.Request, _ string, id int64, _ int) (*http.Response, error) {
						require.Equal(t, parent.ID, id)
						require.Equal(t, "gpt-5.6-sol", openAIOutboundRequestModel(req))
						response := excelCompletedResponse([]any{})
						response["model"] = "blocked-model"
						typ := "response.created"
						wire := ""
						if late {
							wire = excelFrame(t, map[string]any{"type": "response.created", "response": map[string]any{"id": "resp_safe", "model": "gpt-5.6-sol"}})
							wire += excelFrame(t, map[string]any{"type": "response.output_text.delta", "item_id": "msg_safe", "output_index": 0, "content_index": 0, "delta": "visible text"})
							typ = "response.completed"
						}
						wire += excelFrame(t, map[string]any{"type": typ, "response": response})
						return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(wire))}, nil
					}}
					svc := excelPublicTestService(t, transport)
					svc.settingService, svc.accountRepo = settings, cooldown
					payload := excelPublicRequest(ingress, stream)
					payload["model"] = "client-alias"
					raw := excelJSON(t, payload)
					c, w := excelTestContext(string(raw))
					result, err := excelPublicForward(svc, c, account, raw, ingress)
					require.True(t, IsModelRouterBlocked(err), "%v; body=%s", err, w.Body.String())
					require.NotNil(t, result)
					require.NotNil(t, result.FirstByteMs, "raw timing survives a blocked first frame")
					require.False(t, result.BillableFailure)
					require.False(t, result.StreamCompleted)
					require.False(t, result.ResponsesFinalUsageCaptured)
					require.Equal(t, OpenAIUsage{}, result.Usage)
					require.NotContains(t, w.Body.String(), "excel_protocol_error")
					require.NotContains(t, w.Body.String(), "invalid upstream stream")
					if !stream {
						require.False(t, c.Writer.Written(), "buffered policy errors belong to the ingress handler")
					}
					require.NotContains(t, w.Body.String(), "blocked-model")
					require.Equal(t, 1, transport.calls)
					require.False(t, ExcelRetryExhausted(c))
					require.Equal(t, int32(1), settingsRepo.reads.Load())
					require.Len(t, cooldown.writes, 1)
					require.Equal(t, account.ID, cooldown.writes[0].accountID)
					require.Equal(t, "gpt-5.6-sol", cooldown.writes[0].model)
					require.Equal(t, OpenAIModelRouterBlockCooldownReason, cooldown.writes[0].reason)
					require.WithinDuration(t, existing, cooldown.writes[0].resetAt, time.Second, "preserve the shadow's longer cooldown")
					require.Empty(t, parent.Extra["model_rate_limits"])
				})
			}
		}
	}
}

func TestExcelModelRouterAllowMatrix(t *testing.T) {
	for _, mode := range []string{"disabled", "request_mismatch", "response_mismatch", "missing", "nested"} {
		t.Run(mode, func(t *testing.T) {
			model := "gpt-5.6-sol"
			if mode == "request_mismatch" {
				model = "client-alias"
			}
			settings, _ := excelModelRouterSettings(t, mode != "disabled", model)
			transport := &excelTestHTTP{do: func(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				response := excelCompletedResponse([]any{})
				response["model"] = "blocked-model"
				switch mode {
				case "response_mismatch":
					response["model"] = "Blocked-model"
				case "missing", "nested":
					delete(response, "model")
				}
				wire := ""
				if mode == "nested" {
					wire = excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": map[string]any{"id": "msg_nested", "type": "message", "role": "assistant", "model": "blocked-model", "content": []any{}}})
				}
				wire += excelFrame(t, map[string]any{"type": "response.completed", "response": response})
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(wire))}, nil
			}}
			svc := excelPublicTestService(t, transport)
			svc.settingService = settings
			raw := excelJSON(t, excelPublicRequest("responses", false))
			c, w := excelTestContext(string(raw))
			result, err := excelPublicForward(svc, c, excelTestAccount(), raw, "responses")
			require.NoError(t, err, w.Body.String())
			require.True(t, result.StreamCompleted)
		})
	}
}

func TestExcelModelRouterAdapterPreservesErrorAndReplay(t *testing.T) {
	settings, _ := excelModelRouterSettings(t, true, "gpt-5.6-sol")
	native := excelTestDirectCall("lookup", "policy_call", `{"q":"policy"}`)
	native["call_id"] = "call_" + excelDigest(t.Name())[:24]
	response := excelCompletedResponse([]any{native})
	response["model"] = "blocked-model"
	wire := excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": native})
	wire += excelFrame(t, map[string]any{"type": "response.completed", "response": response})
	req, err := http.NewRequest(http.MethodPost, "https://example.com/v1/responses", strings.NewReader(`{"model":"gpt-5.6-sol"}`))
	require.NoError(t, err)
	resp := &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(wire))}
	svc := &OpenAIGatewayService{}
	svc.guardOpenAIModelRouterResponse(req, resp, excelTestAccount(), settings.GetOpenAIModelRouterBlockSnapshot(context.Background()), "gpt-5.6-sol")
	catalog := excelTestCatalog(map[string]string{"lookup": "function"})
	body := newExcelStreamBodyWithOptions(context.Background(), resp.Body, catalog, t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON})
	defer body.Close()
	raw, err := io.ReadAll(body)
	require.True(t, IsModelRouterBlocked(err), "%v", err)
	require.NotContains(t, string(raw), "excel_protocol_error")
	require.NotContains(t, string(raw), "event: error")
	body.confirmDelivery(false)
	require.NoError(t, body.Close())
	<-body.done
	_, _, _, stateErr := body.state.snapshot()
	require.True(t, IsModelRouterBlocked(stateErr))
	calls, _, err := decodeExcelToolBatch(native, catalog, excelToolOptions{Protocol: ExcelToolProtocolJSON})
	require.NoError(t, err)
	for _, call := range calls {
		_, committed := excelToolReplay.get(t.Name(), call["call_id"].(string))
		require.False(t, committed)
	}
}

func TestExcelModelRouterRetrySnapshotAndCache(t *testing.T) {
	for _, retry := range []string{"http", "sse"} {
		t.Run(retry, func(t *testing.T) {
			settings, repo := excelModelRouterSettings(t, true, "gpt-5.6-sol")
			attempts := 0
			transport := &excelTestHTTP{do: func(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				attempts++
				if attempts == 1 {
					// A concurrent save refreshes the cache, but this forwarding owns its snapshot.
					settings.refreshModelRouterBlockCache(OpenAIModelRouterBlockConfig{})
					if retry == "http" {
						return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After-Ms": []string{"1"}}, Body: io.NopCloser(strings.NewReader(`{"error":{"code":"rate_limit_exceeded"}}`))}, nil
					}
					wire := excelFrame(t, map[string]any{"type": "error", "error": map[string]any{"code": "rate_limit_exceeded", "headers": map[string]any{"retry-after-ms": "1"}}})
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(wire))}, nil
				}
				response := excelCompletedResponse([]any{})
				response["model"] = "blocked-model"
				wire := excelFrame(t, map[string]any{"type": "response.completed", "response": response})
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(wire))}, nil
			}}
			svc := excelPublicTestService(t, transport)
			svc.settingService = settings
			svc.accountRepo = &modelRouterCooldownRepo{AccountRepository: svc.accountRepo}
			raw := excelJSON(t, excelPublicRequest("responses", false))
			c, _ := excelTestContext(string(raw))
			_, err := excelPublicForward(svc, c, excelTestAccount(), raw, "responses")
			require.True(t, IsModelRouterBlocked(err), "%v", err)
			require.Equal(t, 2, attempts)
			require.Equal(t, int32(1), repo.reads.Load())
			for i := 0; i < 2; i++ {
				c, _ = excelTestContext(string(raw))
				_, err = excelPublicForward(svc, c, excelTestAccount(), raw, "responses")
				require.NoError(t, err)
			}
			require.Equal(t, int32(1), repo.reads.Load(), "valid cached settings serve subsequent text forwards")
		})
	}
}
