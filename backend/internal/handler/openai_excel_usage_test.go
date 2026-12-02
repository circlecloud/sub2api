package handler

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestExcelCompatHandlerCompletedUsage(t *testing.T) {
	testExcelCompatHandlerTerminalUsage(t, "completed")
}

func TestExcelCompatHandlerTokenLimitUsage(t *testing.T) {
	testExcelCompatHandlerTerminalUsage(t, "incomplete")
}

func TestExcelCompatHandlerFailureUsage(t *testing.T) {
	for _, terminal := range []string{"failed", "cancelled"} {
		t.Run(terminal, func(t *testing.T) {
			testExcelCompatHandlerTerminalUsage(t, terminal)
		})
	}
}

func TestExcelMessages_ClientDisconnectPreservesMeasuredUsageGuard(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, measured := range []bool{true, false} {
		t.Run(fmt.Sprintf("measured=%t", measured), func(t *testing.T) {
			parentID, shadowID, groupID := int64(99111), int64(99112), int64(99113)
			parent := service.Account{ID: parentID, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Concurrency: 2, Credentials: map[string]any{"access_token": "test-parent-token", "chatgpt_account_id": "test-parent-account"}}
			shadow := service.Account{ID: shadowID, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Concurrency: 2, GroupIDs: []int64{groupID}, ParentAccountID: &parentID, UpstreamProtocol: service.UpstreamProtocolExcel, QuotaDimension: service.QuotaDimensionGlobal, Credentials: map[string]any{"model_mapping": map[string]any{"gpt-5.6-sol": "gpt-5.6-sol"}}}
			response := map[string]any{
				"id": "resp_excel_disconnect", "status": "failed", "model": "gpt-5.6-sol",
				"error":  map[string]any{"code": "server_error", "message": "upstream failed"},
				"output": []any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "partial answer"}}}},
			}
			if measured {
				response["usage"] = map[string]any{"input_tokens": 100, "output_tokens": 10, "total_tokens": 110}
			}
			frame, err := json.Marshal(map[string]any{"type": "response.failed", "response": response})
			require.NoError(t, err)
			upstream := &openAIHandlerHTTPUpstreamStub{
				statusCode: http.StatusOK, headers: http.Header{"Content-Type": {"text/event-stream"}, "X-Request-Id": {"req_excel_disconnect"}},
				body: "event: response.failed\ndata: " + string(frame) + "\n\n",
			}
			usageRepo := &openAIHandlerUsageLogRepoStub{}
			billingRepo := &openAIHandlerUsageBillingRepoStub{}
			user := &service.User{ID: 1, Balance: 100, Concurrency: 1}
			cfg := &config.Config{RunMode: config.RunModeStandard, Excel: config.DefaultExcelConfig()}
			cfg.Default.RateMultiplier = 1
			h := newOpenAIHandlerForEndpointCapabilityTestWithUsageBillingDeps(t, []service.Account{parent, shadow}, cfg, upstream, usageRepo, billingRepo, &openAIHandlerUserRepoStub{user: user}, &openAIHandlerUserSubscriptionRepoStub{})
			requestCtx, cancelRequest := context.WithCancel(context.Background())
			defer cancelRequest()
			writer := &openAIHandlerFailingStreamWriter{failSubstring: "error", onFailure: cancelRequest}
			c, _ := gin.CreateTestContext(writer)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"gpt-5.6-sol","messages":[{"role":"user","content":"hello"}],"max_tokens":10,"stream":true}`)).WithContext(requestCtx)
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 99114, UserID: user.ID, User: user, GroupID: &groupID, Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, Status: service.StatusActive, RateMultiplier: 1, AllowMessagesDispatch: true}, Status: service.StatusActive})
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: user.ID, Concurrency: 1})

			h.Messages(c)

			require.Equal(t, []int64{parentID}, upstream.accountIDs, "disconnect must not retry")
			require.ErrorIs(t, requestCtx.Err(), context.Canceled)
			logged := usageRepo.snapshot()
			if !measured {
				require.Zero(t, logged.calls)
				require.Zero(t, billingRepo.calls)
				return
			}
			require.Equal(t, 1, logged.calls)
			require.Equal(t, 1, billingRepo.calls)
			require.Equal(t, parentID, logged.lastLog.AccountID)
			require.Equal(t, 100, logged.lastLog.InputTokens)
			require.Equal(t, 10, logged.lastLog.OutputTokens)
			require.Positive(t, billingRepo.lastCommand.BalanceCost)
		})
	}
}

func excelHandlerSettingsWithLegacyRows(cfg *config.Config) *service.SettingService {
	return service.NewSettingService(&contentModerationHandlerSettingRepo{values: map[string]string{
		"openai_excel_passthrough_url":           "https://retired-excel-bridge.invalid/v1",
		"openai_excel_passthrough_text_enabled":  "true",
		"openai_excel_passthrough_image_enabled": "true",
	}}, cfg)
}

func testExcelCompatHandlerTerminalUsage(t *testing.T, terminal string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ingresses, streams, measurements := []string{"chat", "messages"}, []bool{false, true}, []bool{true, false}
	for _, ingress := range ingresses {
		for _, stream := range streams {
			for _, measured := range measurements {
				t.Run(fmt.Sprintf("%s/stream=%t/usage=%t", ingress, stream, measured), func(t *testing.T) {
					parentID, shadowID, groupID := int64(99101), int64(99102), int64(99103)
					rate := 0.4
					parent := service.Account{ID: parentID, Name: "excel-parent", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Concurrency: 2, RateMultiplier: &rate, Credentials: map[string]any{"access_token": "test-parent-token", "chatgpt_account_id": "test-parent-account"}}
					shadow := service.Account{ID: shadowID, Name: "excel-route", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Concurrency: 2, GroupIDs: []int64{groupID}, ParentAccountID: &parentID, UpstreamProtocol: service.UpstreamProtocolExcel, QuotaDimension: service.QuotaDimensionGlobal, Credentials: map[string]any{"model_mapping": map[string]any{"gpt-5.6-sol": "gpt-5.6-sol"}}}
					response := map[string]any{"id": "resp_excel_limit", "object": "response", "status": "incomplete", "model": "gpt-5.6-sol", "incomplete_details": map[string]any{"reason": "max_output_tokens"}, "output": []any{map[string]any{"id": "msg_excel_limit", "type": "message", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": "partial answer", "annotations": []any{}}}}}}
					response["status"] = terminal
					if terminal != "incomplete" {
						delete(response, "incomplete_details")
					}
					if terminal == "failed" || terminal == "cancelled" {
						response["error"] = map[string]any{"code": "server_error", "message": "upstream " + terminal}
					}
					if measured {
						response["usage"] = map[string]any{"input_tokens": 100, "output_tokens": 10, "total_tokens": 110, "input_tokens_details": map[string]any{"cached_tokens": 20}}
					}
					frame, err := json.Marshal(map[string]any{"type": "response." + terminal, "response": response})
					require.NoError(t, err)
					upstream := &openAIHandlerHTTPUpstreamStub{statusCode: http.StatusOK, headers: http.Header{"Content-Type": {"text/event-stream"}, "X-Request-Id": {"req_excel_limit"}}, body: "event: response." + terminal + "\ndata: " + string(frame) + "\n\n"}
					usageRepo := &openAIHandlerUsageLogRepoStub{}
					billingRepo := &openAIHandlerUsageBillingRepoStub{}
					user := &service.User{ID: 1, Balance: 100, Concurrency: 1}
					cfg := &config.Config{RunMode: config.RunModeStandard, Excel: config.DefaultExcelConfig()}
					cfg.Default.RateMultiplier = 1
					h := newOpenAIHandlerForEndpointCapabilityTestWithUsageBillingDeps(t, []service.Account{parent, shadow}, cfg, upstream, usageRepo, billingRepo, &openAIHandlerUserRepoStub{user: user}, &openAIHandlerUserSubscriptionRepoStub{}, excelHandlerSettingsWithLegacyRows(cfg))
					payload := fmt.Sprintf(`{"model":"gpt-5.6-sol","messages":[{"role":"user","content":"hello"}],"max_tokens":10,"stream":%t}`, stream)
					path := "/v1/chat/completions"
					if ingress == "messages" {
						path = "/v1/messages"
					}
					w := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(w)
					c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(payload))
					c.Request.Header.Set("Content-Type", "application/json")
					c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 99104, UserID: user.ID, User: user, GroupID: &groupID, Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, Status: service.StatusActive, RateMultiplier: 1, AllowMessagesDispatch: true}, Status: service.StatusActive})
					c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: user.ID, Concurrency: 1})
					if ingress == "chat" {
						h.ChatCompletions(c)
					} else {
						h.Messages(c)
					}
					require.Equalf(t, []int64{parentID}, upstream.accountIDs, "one upstream attempt using parent credentials; status=%d body=%s", w.Code, w.Body.String())
					require.Equal(t, "https://bps.openai.com/basispoints/api/responses", upstream.lastReq.URL.String())
					require.Equal(t, "Bearer test-parent-token", upstream.lastReq.Header.Get("Authorization"))
					logged := usageRepo.snapshot()
					if !measured {
						require.Zero(t, logged.calls, "missing usage must not produce a zero-cost success record")
						require.Zero(t, billingRepo.calls)
						require.NotContains(t, w.Body.String(), `"finish_reason":"length"`)
						require.NotContains(t, w.Body.String(), `"stop_reason":"max_tokens"`)
						require.NotContains(t, w.Body.String(), `"finish_reason":"stop"`)
						require.NotContains(t, w.Body.String(), `"stop_reason":"end_turn"`)
						require.NotContains(t, w.Body.String(), "[DONE]")
						require.NotContains(t, w.Body.String(), `"type":"message_stop"`)
						require.Contains(t, w.Body.String(), `"error"`)
						return
					}
					if terminal == "incomplete" {
						require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
						if ingress == "chat" {
							require.Contains(t, w.Body.String(), `"finish_reason":"length"`)
						} else {
							require.Contains(t, w.Body.String(), `"stop_reason":"max_tokens"`)
						}
					} else if terminal == "completed" {
						require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
						require.NotContains(t, w.Body.String(), `"error"`)
						if ingress == "chat" {
							require.Contains(t, w.Body.String(), `"finish_reason":"stop"`)
						} else {
							require.Contains(t, w.Body.String(), `"stop_reason":"end_turn"`)
						}
					} else {
						require.Contains(t, w.Body.String(), `"error"`)
						require.NotContains(t, w.Body.String(), "[DONE]")
						require.NotContains(t, w.Body.String(), `"type":"message_stop"`)
					}
					require.Equal(t, 1, logged.calls)
					require.Equal(t, 1, billingRepo.calls)
					require.Equal(t, parentID, logged.lastLog.AccountID)
					require.Equal(t, user.ID, logged.lastLog.UserID)
					require.Equal(t, int64(99104), logged.lastLog.APIKeyID)
					require.Equal(t, 80, logged.lastLog.InputTokens)
					require.Equal(t, 20, logged.lastLog.CacheReadTokens)
					require.Equal(t, 10, logged.lastLog.OutputTokens)
					require.Positive(t, logged.lastLog.TotalCost)
					require.Equal(t, parentID, billingRepo.lastCommand.AccountID)
					require.Positive(t, billingRepo.lastCommand.BalanceCost)
					require.Equal(t, groupID, billingRepo.lastCommand.ActualGroupID)
					require.Equal(t, user.ID, billingRepo.lastCommand.UserID)
					require.Equal(t, int64(99104), billingRepo.lastCommand.APIKeyID)
					require.Equal(t, rate, *logged.lastLog.AccountRateMultiplier)
					require.Nil(t, logged.lastLog.SubscriptionID)
					require.Zero(t, billingRepo.lastCommand.SubscriptionCost)
				})
			}
		}
	}
}

func TestExcelHandlerImageGenerationToolAdmission(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const forcedChoice = `,"tool_choice":{"type":"image_generation"}`
	for _, tc := range []struct {
		name    string
		ingress string
		choice  string
		forced  bool
	}{
		{"responses_optional", "responses", "", false},
		{"responses_auto", "responses", `,"tool_choice":"auto"`, false},
		{"responses_forced", "responses", forcedChoice, true},
		{"chat_optional", "chat", "", false},
		{"chat_forced", "chat", forcedChoice, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parentID, shadowID, groupID := int64(99301), int64(99302), int64(99303)
			parent := service.Account{ID: parentID, Name: "excel-parent", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Concurrency: 2, Credentials: map[string]any{"access_token": "test-parent-token", "chatgpt_account_id": "test-parent-account"}}
			shadow := service.Account{ID: shadowID, Name: "excel-route", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Concurrency: 2, GroupIDs: []int64{groupID}, ParentAccountID: &parentID, UpstreamProtocol: service.UpstreamProtocolExcel, QuotaDimension: service.QuotaDimensionGlobal, Credentials: map[string]any{"model_mapping": map[string]any{"gpt-5.6-sol": "gpt-5.6-sol"}}}
			response := map[string]any{"id": "resp_excel_tool", "object": "response", "status": "completed", "model": "gpt-5.6-sol", "output": []any{map[string]any{"id": "msg_excel_tool", "type": "message", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": "answer", "annotations": []any{}}}}}, "usage": map[string]any{"input_tokens": 10, "output_tokens": 2, "total_tokens": 12}}
			frame, err := json.Marshal(map[string]any{"type": "response.completed", "response": response})
			require.NoError(t, err)
			upstream := &openAIHandlerHTTPUpstreamStub{statusCode: http.StatusOK, headers: http.Header{"Content-Type": {"text/event-stream"}}, body: "event: response.completed\ndata: " + string(frame) + "\n\n"}
			user := &service.User{ID: 1, Balance: 100, Concurrency: 1}
			cfg := &config.Config{RunMode: config.RunModeStandard, Excel: config.DefaultExcelConfig()}
			cfg.Default.RateMultiplier = 1
			h := newOpenAIHandlerForEndpointCapabilityTestWithUsageBillingDeps(t, []service.Account{parent, shadow}, cfg, upstream, &openAIHandlerUsageLogRepoStub{}, &openAIHandlerUsageBillingRepoStub{}, &openAIHandlerUserRepoStub{user: user}, &openAIHandlerUserSubscriptionRepoStub{})
			path := "/v1/responses"
			payload := `{"model":"gpt-5.6-sol","input":"hello","stream":false,"tools":[{"type":"image_generation"}]` + tc.choice + `}`
			if tc.ingress == "chat" {
				path = "/v1/chat/completions"
				payload = `{"model":"gpt-5.6-sol","messages":[{"role":"user","content":"hello"}],"stream":false,"tools":[{"type":"image_generation"}]` + tc.choice + `}`
			}
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(payload))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 99304, UserID: user.ID, User: user, GroupID: &groupID, Group: &service.Group{ID: groupID, Name: "excel-pool", Platform: service.PlatformOpenAI, Status: service.StatusActive, RateMultiplier: 1, AllowImageGeneration: true}, Status: service.StatusActive})
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: user.ID, Concurrency: 1})
			if tc.ingress == "chat" {
				h.ChatCompletions(c)
			} else {
				h.Responses(c)
			}
			if tc.forced {
				require.Equalf(t, http.StatusServiceUnavailable, w.Code, "body=%s", w.Body.String())
				require.Empty(t, upstream.accountIDs)
				require.Contains(t, w.Body.String(), `"type":"api_error"`)
				require.Contains(t, w.Body.String(), fmt.Sprintf("当前分组 excel-pool(#%d) 没有可以用的生图账号", groupID))
				require.NotContains(t, w.Body.String(), "model_not_found")
				return
			}
			require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
			require.Equal(t, []int64{parentID}, upstream.accountIDs)
			require.NotContains(t, string(upstream.lastBody), "image_generation", "Excel receives the request as plain text")
		})
	}
}

func TestForcedImageToolNoAccountMessage(t *testing.T) {
	id := int64(7)
	for _, tc := range []struct {
		name   string
		apiKey *service.APIKey
		hide   bool
		want   string
	}{
		{"name_and_id", &service.APIKey{GroupID: &id, Group: &service.Group{ID: id, Name: "pool"}}, false, "当前分组 pool(#7) 没有可以用的生图账号"},
		{"id_only", &service.APIKey{GroupID: &id}, false, "当前分组 #7 没有可以用的生图账号"},
		{"hidden", &service.APIKey{GroupID: &id, Group: &service.Group{ID: id, Name: "pool"}}, true, "当前分组没有可以用的生图账号"},
		{"ungrouped", &service.APIKey{}, false, "当前分组没有可以用的生图账号"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, forcedImageToolNoAccountMessage(tc.apiKey, tc.hide))
		})
	}
}

func TestExcelHandlerForcedImageToolServesExcelImageTask(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 77303
	pngBase64 := base64.StdEncoding.EncodeToString(newExcelImagesHandlerPNG(t))
	const forced = `"tools":[{"type":"image_generation","size":"1024x1024"}],"tool_choice":{"type":"image_generation"}`
	for _, tc := range []struct {
		name      string
		path      string
		body      string
		imageOff  bool
		wantParts []string
	}{
		{"responses", "/v1/responses", `{"model":"gpt-6-luna","input":"draw a square",` + forced + `}`, false, []string{"image_generation_call", pngBase64}},
		{"responses_stream", "/v1/responses", `{"model":"gpt-6-luna","stream":true,"input":"draw a square",` + forced + `}`, false, []string{"image_generation_call", "response.completed"}},
		{"chat", "/v1/chat/completions", `{"model":"gpt-6-luna","messages":[{"role":"user","content":"draw a square"}],` + forced + `}`, false, []string{"chat.completion", "data:image/png;base64,"}},
		{"chat_image_model_disabled", "/v1/chat/completions", `{"model":"gpt-6-luna","messages":[{"role":"user","content":"draw a square"}],` + forced + `}`, true, nil},
		{"responses_image_model_disabled", "/v1/responses", `{"model":"gpt-6-luna","input":"draw a square",` + forced + `}`, true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			accounts := newExcelImagesHandlerAccounts(groupID)
			mapping := map[string]any{"gpt-6-luna": "gpt-6-luna", "gpt-image-2": "gpt-image-2"}
			if tc.imageOff {
				delete(mapping, "gpt-image-2")
			}
			accounts[1].Credentials["model_mapping"] = mapping
			upstream := &excelImagesHandlerUpstream{openAIHandlerHTTPUpstreamStub: openAIHandlerHTTPUpstreamStub{
				statusCode: http.StatusOK, headers: http.Header{"Content-Type": {"application/json"}},
				body: `{"data":[{"b64_json":"` + pngBase64 + `"}],"usage":{"input_tokens":3,"output_tokens":7}}`,
			}}
			h := newExcelImagesHandler(t, groupID, accounts, upstream)
			rec, c := newOpenAIImagesHandlerTestContext(groupID, tc.path, tc.body)
			c.MustGet(string(middleware.ContextKeyAPIKey)).(*service.APIKey).Group.Name = "excel-pool"
			if tc.path == "/v1/responses" {
				h.Responses(c)
			} else {
				h.ChatCompletions(c)
			}
			if tc.imageOff {
				require.Equalf(t, http.StatusServiceUnavailable, rec.Code, "body=%s", rec.Body.String())
				require.Empty(t, upstream.accountIDs)
				require.Contains(t, rec.Body.String(), fmt.Sprintf("当前分组 excel-pool(#%d) 没有可以用的生图账号", groupID))
				return
			}
			require.Equalf(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
			require.Equal(t, []int64{77301}, upstream.accountIDs)
			require.Equal(t, "https://bps.openai.com/basispoints/api/images/generations", upstream.lastReq.URL.String())
			require.Equal(t, "Bearer fixture-parent-token", upstream.lastReq.Header.Get("Authorization"))
			require.Contains(t, string(upstream.lastBody), "gpt-image-2")
			require.Contains(t, string(upstream.lastBody), "draw a square")
			for _, part := range tc.wantParts {
				require.Contains(t, rec.Body.String(), part)
			}
		})
	}
}
