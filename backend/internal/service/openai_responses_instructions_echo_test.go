package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const instructionsEchoMarker = "UPSTREAM-ECHOED-INSTRUCTIONS"

func TestGPT62ResponsesInstructionsHTTPWireModelsAndEcho(t *testing.T) {
	for _, kind := range []string{AccountTypeAPIKey, AccountTypeOAuth} {
		for _, passthrough := range []bool{false, true} {
			for _, stream := range []bool{false, true} {
				for _, tc := range []struct {
					requested, mapped, configured string
					migrate                       bool
				}{
					{"gpt-6.2-sol", "", "", true},
					{"gpt-6.2-astra", "", "", true},
					{"public", "gpt-6.2-astra", "", true},
					{"gpt-6.2-sol", "gpt-6.1-sol", "", false},
					{"gpt-6.2-foo", "", "", false},
					{"gpt-6.2-sol", "", `[]`, false},
					{"custom", "", `["custom"]`, true},
					{"public", "custom", `["public"]`, false},
				} {
					t.Run(fmt.Sprintf("%s/passthrough=%v/stream=%v/%s-to-%s/config=%s", kind, passthrough, stream, tc.requested, tc.mapped, tc.configured), func(t *testing.T) {
						settings, _ := newOpenAIInstructionsSettingService(t, tc.configured)
						account := instructionsEchoOAuthAccount(passthrough)
						account.Type = kind
						account.Credentials["api_key"] = "fixture-key"
						account.Extra = map[string]any{"openai_passthrough": passthrough}
						if tc.mapped != "" {
							account.Credentials["model_mapping"] = map[string]any{tc.requested: tc.mapped}
						}
						wantModel, migrate := tc.requested, tc.migrate
						if tc.mapped != "" && !passthrough {
							wantModel = tc.mapped
						}
						if passthrough {
							migrate = openAIResponsesInstructionsUseDeveloperPrefix(wantModel, parseOpenAIResponsesDeveloperPrefixModels(tc.configured))
						}
						echo := `"client rule"`
						if migrate {
							echo = "null"
						}
						upstream := instructionsEchoUpstream(echo)
						body := fmt.Sprintf(`{"model":%q,"stream":%v,"instructions":"client rule","input":[{"role":"developer","content":"existing rule"},{"role":"user","content":"Hi"}]}`, tc.requested, stream)
						result, rec, err := instructionsEchoForward(t, account, upstream, body, settings)
						require.NoError(t, err)
						require.NotNil(t, result)
						require.Equal(t, wantModel, gjson.GetBytes(upstream.lastBody, "model").String())
						input := gjson.GetBytes(upstream.lastBody, "input").Array()
						if migrate {
							require.False(t, gjson.GetBytes(upstream.lastBody, "instructions").Exists())
							require.Len(t, input, 3)
							require.Equal(t, "developer", input[0].Get("role").String())
							require.Equal(t, "client rule", input[0].Get("content").String())
							input = input[1:]
						} else {
							require.Equal(t, "client rule", gjson.GetBytes(upstream.lastBody, "instructions").String())
							require.Len(t, input, 2)
						}
						require.Equal(t, "existing rule", input[0].Get("content").String())
						require.Equal(t, "user", input[1].Get("role").String())
						if stream {
							for _, eventType := range []string{"response.created", "response.completed"} {
								require.Equal(t, "client rule", sseResponseInstructions(t, rec.Body.String(), eventType).String())
							}
						} else {
							require.Equal(t, "client rule", gjson.Get(rec.Body.String(), "instructions").String())
						}
					})
				}
			}
		}
	}
}

func TestGPT62ResponsesInstructionsHTTPInjectedTemplate(t *testing.T) {
	for _, passthrough := range []bool{false, true} {
		upstream := instructionsEchoUpstream("null")
		result, rec, err := instructionsEchoForward(t, instructionsEchoOAuthAccount(passthrough), upstream,
			`{"model":"gpt-6.2-sol","stream":true,"input":[{"role":"user","content":"Hi"}]}`)
		require.NoError(t, err)
		require.NotNil(t, result)
		require.False(t, gjson.GetBytes(upstream.lastBody, "instructions").Exists())
		if passthrough {
			require.Equal(t, "user", gjson.GetBytes(upstream.lastBody, "input.0.role").String())
			require.Len(t, gjson.GetBytes(upstream.lastBody, "input").Array(), 1)
		} else {
			require.Equal(t, "developer", gjson.GetBytes(upstream.lastBody, "input.0.role").String())
			require.NotEmpty(t, gjson.GetBytes(upstream.lastBody, "input.0.content").String())
			require.Equal(t, "user", gjson.GetBytes(upstream.lastBody, "input.1.role").String())
			require.Len(t, gjson.GetBytes(upstream.lastBody, "input").Array(), 2)
		}
		require.Equal(t, gjson.Null, sseResponseInstructions(t, rec.Body.String(), "response.completed").Type)
	}
}

func TestGPT62ResponsesInstructionsHTTPCompactKeepsBody(t *testing.T) {
	body := []byte(`{"model":"gpt-6.2-sol","instructions":"compact rule","input":[{"role":"user","content":"Hi"}]}`)
	for _, passthrough := range []bool{false, true} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses/compact", nil)
		account := instructionsEchoOAuthAccount(passthrough)
		svc := &OpenAIGatewayService{cfg: &config.Config{}}
		var req *http.Request
		var err error
		if passthrough {
			req, err = svc.buildUpstreamRequestOpenAIPassthrough(context.Background(), c, account, body, "token")
		} else {
			req, err = svc.buildUpstreamRequest(context.Background(), c, account, body, "token", false, "", false)
		}
		require.NoError(t, err)
		require.Equal(t, "/backend-api/codex/responses/compact", req.URL.Path)
		wire, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		require.Equal(t, body, wire)
	}
}

func TestGPT62ResponsesInstructionsHTTPRetryUsesWireCopy(t *testing.T) {
	for _, passthrough := range []bool{false, true} {
		account := instructionsEchoOAuthAccount(passthrough)
		account.Type = AccountTypeAPIKey
		account.Credentials["api_key"] = "fixture-key"
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			newOpenAIRejectedFieldTestResponse(http.StatusBadRequest, `{"error":{"code":"unsupported_parameter","message":"Unsupported parameter: truncation.","param":"truncation"}}`),
			instructionsEchoUpstream("null").resp,
		}}
		body := `{"model":"gpt-6.2-sol","stream":true,"instructions":"client rule","truncation":"auto","input":[{"role":"developer","content":"history"},{"role":"user","content":"Hi"}]}`
		result, rec, err := instructionsEchoForward(t, account, upstream, body)
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Len(t, upstream.bodies, 2)
		for _, wire := range upstream.bodies {
			require.False(t, gjson.GetBytes(wire, "instructions").Exists())
			require.Len(t, gjson.GetBytes(wire, "input").Array(), 3)
			require.Equal(t, "client rule", gjson.GetBytes(wire, "input.0.content").String())
			require.Equal(t, "history", gjson.GetBytes(wire, "input.1.content").String())
		}
		require.True(t, gjson.GetBytes(upstream.bodies[0], "truncation").Exists())
		require.False(t, gjson.GetBytes(upstream.bodies[1], "truncation").Exists())
		require.Equal(t, "client rule", sseResponseInstructions(t, rec.Body.String(), "response.completed").String())
	}
}

func TestOpenAIResponsesConfiguredHTTPIndexedRetry(t *testing.T) {
	for _, passthrough := range []bool{false, true} {
		for _, tc := range []struct {
			name, model, raw string
			migrated         bool
		}{
			{"custom", "custom", `["custom"]`, true},
			{"disabled", "gpt-6.2-sol", `[]`, false},
		} {
			t.Run(fmt.Sprintf("passthrough_%t/%s", passthrough, tc.name), func(t *testing.T) {
				settings, _ := newOpenAIInstructionsSettingService(t, tc.raw)
				account := instructionsEchoOAuthAccount(passthrough)
				account.Type = AccountTypeAPIKey
				account.Credentials["api_key"] = "fixture-key"
				index, echo := 1, `"client rule"`
				if tc.migrated {
					index, echo = 2, "null"
				}
				param := fmt.Sprintf("input[%d].status", index)
				upstream := &httpUpstreamRecorder{responses: []*http.Response{
					newOpenAIRejectedFieldTestResponse(http.StatusBadRequest, fmt.Sprintf(`{"error":{"code":"unknown_parameter","message":"Unknown parameter: %s.","param":%q}}`, param, param)),
					instructionsEchoUpstream(echo).resp,
				}}
				body := fmt.Sprintf(`{"model":%q,"stream":true,"instructions":"client rule","input":[{"type":"message","role":"assistant","content":"history","status":"keep"},{"type":"reasoning","summary":[],"status":"remove"}]}`, tc.model)
				result, rec, err := instructionsEchoForward(t, account, upstream, body, settings)
				require.NoError(t, err)
				require.NotNil(t, result)
				require.Len(t, upstream.bodies, 2)
				for _, wire := range upstream.bodies {
					require.Equal(t, !tc.migrated, gjson.GetBytes(wire, "instructions").Exists())
					require.Equal(t, "keep", gjson.GetBytes(wire, fmt.Sprintf("input.%d.status", index-1)).String())
				}
				require.Equal(t, "remove", gjson.GetBytes(upstream.bodies[0], fmt.Sprintf("input.%d.status", index)).String())
				require.False(t, gjson.GetBytes(upstream.bodies[1], fmt.Sprintf("input.%d.status", index)).Exists())
				require.Equal(t, "client rule", sseResponseInstructions(t, rec.Body.String(), "response.completed").String())
			})
		}
	}
}

func TestGPT62ResponsesInstructionsHTTPIndexedRetryUsesWireIndex(t *testing.T) {
	for _, passthrough := range []bool{false, true} {
		account := instructionsEchoOAuthAccount(passthrough)
		account.Type = AccountTypeAPIKey
		account.Credentials["api_key"] = "fixture-key"
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			newOpenAIRejectedFieldTestResponse(http.StatusBadRequest, `{"error":{"code":"unknown_parameter","message":"Unknown parameter: 'input[2].status'.","param":"input[2].status"}}`),
			instructionsEchoUpstream("null").resp,
		}}
		body := `{"model":"gpt-6.2-sol","stream":true,"instructions":"client rule","input":[{"type":"message","role":"assistant","content":"history","status":"keep"},{"type":"reasoning","summary":[],"status":"remove"},{"role":"user","content":"Hi"}]}`
		result, _, err := instructionsEchoForward(t, account, upstream, body)
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Len(t, upstream.bodies, 2)
		for _, wire := range upstream.bodies {
			require.False(t, gjson.GetBytes(wire, "instructions").Exists())
			require.Len(t, gjson.GetBytes(wire, "input").Array(), 4)
			require.Equal(t, "client rule", gjson.GetBytes(wire, "input.0.content").String())
			require.Equal(t, "keep", gjson.GetBytes(wire, "input.1.status").String())
		}
		require.Equal(t, "remove", gjson.GetBytes(upstream.bodies[0], "input.2.status").String())
		require.False(t, gjson.GetBytes(upstream.bodies[1], "input.2.status").Exists())
		require.Equal(t, "user", gjson.GetBytes(upstream.bodies[1], "input.3.role").String())
	}
}

func TestGPT62ResponsesInstructionsHTTPCompatibilityBridges(t *testing.T) {
	for _, kind := range []string{AccountTypeAPIKey, AccountTypeOAuth} {
		for _, protocol := range []string{"chat", "messages"} {
			t.Run(kind+"/"+protocol, func(t *testing.T) {
				body := []byte(`{"model":"public","messages":[{"role":"system","content":"bridge rule"},{"role":"user","content":"hello"}]}`)
				if protocol == "messages" {
					body = []byte(`{"model":"public","system":"bridge rule","max_tokens":1000,"messages":[{"role":"user","content":"hello"}]}`)
				}
				upstream := instructionsEchoUpstream("null")
				cfg := &config.Config{}
				if protocol == "messages" && kind == AccountTypeOAuth {
					cfg.Gateway.ForcedCodexInstructionsTemplate = "bridge prefix\n\n{{ .ExistingInstructions }}"
				}
				svc := &OpenAIGatewayService{cfg: cfg, httpUpstream: upstream}
				account := instructionsEchoOAuthAccount(false)
				account.Type = kind
				account.Credentials["api_key"] = "fixture-key"
				account.Credentials["model_mapping"] = map[string]any{"public": "gpt-6.2-sol"}
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/"+protocol, bytes.NewReader(body))
				var result *OpenAIForwardResult
				var err error
				if protocol == "messages" {
					result, err = svc.ForwardAsAnthropic(context.Background(), c, account, body, "", "")
				} else {
					result, err = svc.ForwardAsChatCompletions(context.Background(), c, account, body, "", "")
				}
				require.NoError(t, err)
				require.NotNil(t, result)
				wantPath := "/v1/responses"
				if kind == AccountTypeOAuth {
					wantPath = "/backend-api/codex/responses"
				}
				require.Equal(t, wantPath, upstream.lastReq.URL.Path)
				require.Equal(t, "gpt-6.2-sol", gjson.GetBytes(upstream.lastBody, "model").String())
				require.False(t, gjson.GetBytes(upstream.lastBody, "instructions").Exists())
				require.Contains(t, gjson.GetBytes(upstream.lastBody, "input.0.content").Raw, "bridge rule")
				if kind == AccountTypeOAuth {
					require.Equal(t, "developer", gjson.GetBytes(upstream.lastBody, "input.0.role").String())
					require.Equal(t, gjson.String, gjson.GetBytes(upstream.lastBody, "input.0.content").Type)
					if protocol == "messages" {
						require.Contains(t, gjson.GetBytes(upstream.lastBody, "input.0.content").String(), "bridge prefix")
					}
				}
			})
		}
	}
}

func TestGPT62ResponsesInstructionsImageWire(t *testing.T) {
	t.Setenv("SUB2API_IMAGES_MAIN_MODEL", "gpt-6.2-sol")
	for _, oauth := range []bool{false, true} {
		body := []byte(`{"model":"gpt-image-2","instructions":"Draw precisely.","input":[{"role":"user","content":[{"type":"input_text","text":"draw a cat"},{"type":"input_image","image_url":"data:image/png;base64,aGVsbG8="}]}],"tools":[{"type":"image_generation","model":"gpt-image-2","quality":"high"}],"tool_choice":{"type":"image_generation"}}`)
		task := &OpenAIImageTask{Downstream: OpenAIImageProtocolResponses, Model: "gpt-image-2", Prompt: "draw a cat", Endpoint: openAIImagesGenerationsEndpoint, Body: bytes.Clone(body), N: 1}
		account := testOpenAIImageResponsesAPIKeyAccount()
		if oauth {
			account = testOpenAIImageResponsesOAuthAccount()
		}
		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader("data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_image\",\"output\":[{\"type\":\"image_generation_call\",\"result\":\"aGVsbG8=\",\"output_format\":\"png\"}]}}\n\ndata: [DONE]\n\n")),
		}}
		svc := &OpenAIGatewayService{httpUpstream: upstream}
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
		result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, account, task, "gpt-image-9")
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, body, task.Body)
		require.Equal(t, "gpt-6.2-sol", gjson.GetBytes(upstream.lastBody, "model").String())
		require.False(t, gjson.GetBytes(upstream.lastBody, "instructions").Exists())
		require.Equal(t, "developer", gjson.GetBytes(upstream.lastBody, "input.0.role").String())
		require.Equal(t, "Draw precisely.", gjson.GetBytes(upstream.lastBody, "input.0.content").String())
		require.JSONEq(t, gjson.GetBytes(body, "input.0").Raw, gjson.GetBytes(upstream.lastBody, "input.1").Raw)
		require.Equal(t, "gpt-image-9", gjson.GetBytes(upstream.lastBody, "tools.0.model").String())
		require.Equal(t, "high", gjson.GetBytes(upstream.lastBody, "tools.0.quality").String())
	}
}

func TestGPT62ResponsesInstructionsExcelKeepsDedicatedPrefix(t *testing.T) {
	body := []byte(`{"model":"gpt-6.2-sol","instructions":"client rule","input":[{"role":"user","content":"hello"}],"tools":[{"type":"function","name":"lookup","parameters":{"type":"object"}}]}`)
	account := excelTestAccount()
	account.Credentials["model_mapping"] = map[string]any{"gpt-6.2-sol": "gpt-6.2-sol"}
	parent := &Account{ID: 41, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"access_token": "fixture-token", "chatgpt_account_id": "parent-id"}}
	svc := &OpenAIGatewayService{accountRepo: &excelTestRepo{parent: parent}}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
	want, err := normalizeExcelResponsesBody(withExcelIdentity(context.Background(), c), account, body, nil, false, excelRequestSettings(context.Background(), nil, account))
	require.NoError(t, err)
	req, err := svc.buildUpstreamRequest(context.Background(), c, account, body, "fixture-token", false, "", false)
	require.NoError(t, err)
	wire, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	require.JSONEq(t, string(want), string(wire))
	require.False(t, gjson.GetBytes(wire, "instructions").Exists())
	require.Equal(t, gjson.JSON, gjson.GetBytes(wire, "input.0.content").Type)
	require.Contains(t, string(wire), "client rule")
}

func TestGPT62ResponsesInstructionsNativeChatKeepsMessages(t *testing.T) {
	body := []byte(`{"model":"gpt-6.2-sol","messages":[{"role":"system","content":"native rule"},{"role":"user","content":"hello"}]}`)
	upstream := &httpUpstreamRecorder{resp: &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"id":"chatcmpl_1","model":"gpt-6.2-sol","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))}}
	svc := &OpenAIGatewayService{cfg: rawChatCompletionsTestConfig(), httpUpstream: upstream}
	account := rawChatCompletionsTestAccount()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
	result, err := svc.forwardAsRawChatCompletions(context.Background(), c, account, body, "")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, "/v1/chat/completions", upstream.lastReq.URL.Path)
	require.False(t, gjson.GetBytes(upstream.lastBody, "input").Exists())
	require.JSONEq(t, gjson.GetBytes(body, "messages").Raw, gjson.GetBytes(upstream.lastBody, "messages").Raw)
}

func instructionsEchoUpstreamSSE(echo string) string {
	return strings.Join([]string{
		`data: {"type":"response.created","response":{"id":"resp_echo","status":"in_progress","instructions":` + echo + `}}`,
		"",
		`data: {"type":"response.output_text.delta","delta":"OK"}`,
		"",
		`data: {"type":"response.completed","response":{"id":"resp_echo","status":"completed","instructions":` + echo + `,"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"OK"}]}],"usage":{"input_tokens":11,"output_tokens":5,"total_tokens":16}}}`,
		"",
		"data: [DONE]",
		"",
	}, "\n")
}

func instructionsEchoUpstream(echo string) *httpUpstreamRecorder {
	return &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_echo"}},
		Body:       io.NopCloser(strings.NewReader(instructionsEchoUpstreamSSE(echo))),
	}}
}

func instructionsEchoOAuthAccount(passthrough bool) *Account {
	account := &Account{
		ID: 501, Name: "oauth", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Concurrency: 1,
		Credentials: map[string]any{"access_token": "oauth-token", "chatgpt_account_id": "chatgpt-acc"},
		Status:      StatusActive, Schedulable: true, RateMultiplier: f64p(1),
	}
	if passthrough {
		account.Extra = map[string]any{"openai_passthrough": true}
	}
	return account
}

func instructionsEchoForward(t *testing.T, account *Account, upstream *httpUpstreamRecorder, body string, settings ...*SettingService) (*OpenAIForwardResult, *httptest.ResponseRecorder, error) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))
	c.Request.Header.Set("User-Agent", "OpenAI/Python 2.8.0")
	SetOpenAIClientTransport(c, OpenAIClientTransportHTTP)
	svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream}
	if len(settings) > 0 {
		svc.settingService = settings[0]
	}
	result, err := svc.Forward(context.Background(), c, account, []byte(body))
	return result, rec, err
}

func sseResponseInstructions(t *testing.T, body, eventType string) gjson.Result {
	t.Helper()
	for _, line := range strings.Split(body, "\n") {
		data, ok := extractOpenAISSEDataLine(line)
		if !ok || gjson.Get(data, "type").String() != eventType {
			continue
		}
		return gjson.Get(data, "response.instructions")
	}
	t.Fatalf("event %s not found in body: %s", eventType, body)
	return gjson.Result{}
}

func TestOpenAIResponsesInstructionsEchoRestoreHelpers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tt := range []struct {
		name        string
		clientBody  string
		upstream    string
		wantRestore string
	}{
		{name: "missing then injected restores null", clientBody: `{"model":"m"}`, upstream: `{"instructions":"injected"}`, wantRestore: "null"},
		{name: "blank then injected restores blank", clientBody: `{"instructions":" "}`, upstream: `{"instructions":"injected"}`, wantRestore: `" "`},
		{name: "client text appended restores client text", clientBody: `{"instructions":"mine"}`, upstream: `{"instructions":"mine\n\nbridge"}`, wantRestore: `"mine"`},
		{name: "unchanged text keeps upstream echo", clientBody: `{"instructions":"mine"}`, upstream: `{"instructions":"mine"}`, wantRestore: ""},
		{name: "escaped spelling of same text keeps upstream echo", clientBody: `{"instructions":"a\/b"}`, upstream: `{"instructions":"a/b"}`, wantRestore: ""},
		{name: "reformatted object keeps upstream echo", clientBody: "{\"instructions\": {\n  \"k\": [1, 2]\n}}", upstream: `{"instructions":{"k":[1,2]}}`, wantRestore: ""},
		{name: "multi-line object then injected restores single line", clientBody: "{\"instructions\": [\n  {\"role\": \"developer\", \"content\": \"x\"}\n]}", upstream: `{"instructions":"injected"}`, wantRestore: `[{"role":"developer","content":"x"}]`},
		{name: "missing on both sides keeps upstream echo", clientBody: `{"model":"m"}`, upstream: `{"model":"m"}`, wantRestore: ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			rememberOpenAIResponsesClientInstructions(c, []byte(tt.clientBody))
			syncOpenAIResponsesInstructionsEcho(c, []byte(tt.upstream))
			require.Equal(t, tt.wantRestore, openAIResponsesInstructionsEchoRestoreValue(c))
		})
	}

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	event := []byte(`{"type":"response.created","response":{"id":"r","instructions":"injected"}}`)
	delta := []byte(`{"type":"response.output_text.delta","delta":"the word \"instructions\" in text"}`)
	require.Equal(t, event, restoreOpenAIResponsesInstructionsEchoInEvent(c, event), "unregistered context must not rewrite")

	rememberOpenAIResponsesClientInstructions(c, []byte(`{"model":"m"}`))
	syncOpenAIResponsesInstructionsEcho(c, []byte(`{"instructions":"injected"}`))
	require.JSONEq(t, `{"type":"response.created","response":{"id":"r","instructions":null}}`, string(restoreOpenAIResponsesInstructionsEchoInEvent(c, event)))
	require.Equal(t, delta, restoreOpenAIResponsesInstructionsEchoInEvent(c, delta))
	require.JSONEq(t, `{"id":"r","instructions":null}`, string(restoreOpenAIResponsesInstructionsEchoInResponse(c, []byte(`{"id":"r","instructions":"injected"}`))))
	sseBody := "event: response.created\ndata: " + string(event) + "\n\ndata: " + string(delta) + "\n"
	restoredSSE := restoreOpenAIResponsesInstructionsEchoInSSEBody(c, sseBody)
	require.NotContains(t, restoredSSE, `"instructions":"injected"`)
	require.Contains(t, restoredSSE, `"instructions":null`)
	require.Contains(t, restoredSSE, string(delta))

	rememberOpenAIResponsesClientInstructions(c, []byte(`{"model":"m"}`))
	require.Equal(t, event, restoreOpenAIResponsesInstructionsEchoInEvent(c, event), "a new attempt clears the previous restore value")
}

func TestOpenAIGatewayService_OAuthPassthrough_CodexBlankInstructionsForwardedAsIs(t *testing.T) {
	for _, raw := range []string{`""`, `" "`, `{"text":"x"}`} {
		t.Run(raw, func(t *testing.T) {
			upstream := instructionsEchoUpstream(raw)
			result, rec, err := instructionsEchoForward(t, instructionsEchoOAuthAccount(true), upstream,
				`{"model":"gpt-5.3-codex","stream":true,"instructions":`+raw+`,"input":[{"type":"message","role":"user","content":"Hi"}]}`)
			require.NoError(t, err)
			require.NotNil(t, result)
			require.Equal(t, http.StatusOK, rec.Code)
			require.JSONEq(t, raw, gjson.GetBytes(upstream.lastBody, "instructions").Raw)
			require.JSONEq(t, raw, sseResponseInstructions(t, rec.Body.String(), "response.completed").Raw)
		})
	}
}

func TestOpenAIGatewayService_OAuthPassthrough_MissingInstructionsForwardedWithoutField(t *testing.T) {
	upstream := instructionsEchoUpstream("null")
	result, rec, err := instructionsEchoForward(t, instructionsEchoOAuthAccount(true), upstream,
		`{"model":"gpt-6.1-sol","stream":true,"input":[{"type":"message","role":"user","content":"Hi"}]}`)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.False(t, gjson.GetBytes(upstream.lastBody, "instructions").Exists())
	require.Equal(t, gjson.Null, sseResponseInstructions(t, rec.Body.String(), "response.created").Type)
	require.Equal(t, gjson.Null, sseResponseInstructions(t, rec.Body.String(), "response.completed").Type)
}

func TestOpenAIGatewayService_OAuthPassthrough_InjectedCodexInstructionsEchoRestored(t *testing.T) {
	upstream := instructionsEchoUpstream(`"` + instructionsEchoMarker + `"`)
	result, rec, err := instructionsEchoForward(t, instructionsEchoOAuthAccount(true), upstream,
		`{"model":"gpt-5.3-codex","stream":true,"input":[{"type":"message","role":"user","content":"Hi"}]}`)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.NotEmpty(t, gjson.GetBytes(upstream.lastBody, "instructions").String())
	require.NotContains(t, rec.Body.String(), instructionsEchoMarker)
	require.Equal(t, gjson.Null, sseResponseInstructions(t, rec.Body.String(), "response.created").Type)
	require.Equal(t, gjson.Null, sseResponseInstructions(t, rec.Body.String(), "response.completed").Type)

	nonStreamUpstream := instructionsEchoUpstream(`"` + instructionsEchoMarker + `"`)
	result, rec, err = instructionsEchoForward(t, instructionsEchoOAuthAccount(true), nonStreamUpstream,
		`{"model":"gpt-5.3-codex","stream":false,"input":[{"type":"message","role":"user","content":"Hi"}]}`)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.NotContains(t, rec.Body.String(), instructionsEchoMarker)
	instructions := gjson.Get(rec.Body.String(), "instructions")
	require.True(t, instructions.Exists())
	require.Equal(t, gjson.Null, instructions.Type)
}

func TestOpenAIGatewayService_OAuthResponses_MultiLineInstructionsEchoKeepsSSEFraming(t *testing.T) {
	upstream := instructionsEchoUpstream(`"` + instructionsEchoMarker + `"`)
	result, rec, err := instructionsEchoForward(t, instructionsEchoOAuthAccount(false), upstream,
		"{\"model\":\"gpt-6.1-sol\",\"stream\":true,\"instructions\": [\n  {\"role\": \"developer\", \"content\": \"x\"}\n],\"input\":[{\"type\":\"message\",\"role\":\"user\",\"content\":\"Hi\"}]}")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.NotContains(t, rec.Body.String(), instructionsEchoMarker)
	for _, line := range strings.Split(rec.Body.String(), "\n") {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "event:") || strings.HasPrefix(line, ":") {
			continue
		}
		data, ok := extractOpenAISSEDataLine(line)
		require.True(t, ok, "unexpected non-data line %q", line)
		if data == "[DONE]" {
			continue
		}
		require.True(t, gjson.Valid(data), "data line must stay a complete JSON document: %q", data)
	}
	require.JSONEq(t, `[{"role":"developer","content":"x"}]`, sseResponseInstructions(t, rec.Body.String(), "response.completed").Raw)
}

func TestOpenAIGatewayService_OAuthResponses_InjectedInstructionsEchoRestored(t *testing.T) {
	t.Run("stream", func(t *testing.T) {
		upstream := instructionsEchoUpstream(`"` + instructionsEchoMarker + `"`)
		result, rec, err := instructionsEchoForward(t, instructionsEchoOAuthAccount(false), upstream,
			`{"model":"gpt-6.1-sol","stream":true,"input":[{"type":"message","role":"user","content":"Hi"}]}`)
		require.NoError(t, err)
		require.NotNil(t, result)
		require.NotEmpty(t, gjson.GetBytes(upstream.lastBody, "instructions").String())
		require.NotContains(t, rec.Body.String(), instructionsEchoMarker)
		require.Equal(t, gjson.Null, sseResponseInstructions(t, rec.Body.String(), "response.created").Type)
		require.Equal(t, gjson.Null, sseResponseInstructions(t, rec.Body.String(), "response.completed").Type)
	})

	t.Run("non-stream", func(t *testing.T) {
		upstream := instructionsEchoUpstream(`"` + instructionsEchoMarker + `"`)
		result, rec, err := instructionsEchoForward(t, instructionsEchoOAuthAccount(false), upstream,
			`{"model":"gpt-6.1-sol","stream":false,"input":[{"type":"message","role":"user","content":"Hi"}]}`)
		require.NoError(t, err)
		require.NotNil(t, result)
		require.NotContains(t, rec.Body.String(), instructionsEchoMarker)
		instructions := gjson.Get(rec.Body.String(), "instructions")
		require.True(t, instructions.Exists())
		require.Equal(t, gjson.Null, instructions.Type)
	})

	t.Run("client instructions kept", func(t *testing.T) {
		upstream := instructionsEchoUpstream(`"client rule"`)
		result, rec, err := instructionsEchoForward(t, instructionsEchoOAuthAccount(false), upstream,
			`{"model":"gpt-6.1-sol","stream":true,"instructions":"client rule","input":[{"type":"message","role":"user","content":"Hi"}]}`)
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, "client rule", gjson.GetBytes(upstream.lastBody, "instructions").String())
		require.Equal(t, "client rule", sseResponseInstructions(t, rec.Body.String(), "response.completed").String())
	})
}
