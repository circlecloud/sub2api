//go:build unit

package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/kiro"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

const accountTextTestPrompt = "  请结合说明和图片回答。\n保留换行与空白。  "
const accountTextTestDocument = "原文：你好，世界。\nsecond line\n"

func accountTextTestOptions() AccountTestOptions {
	return AccountTestOptions{
		ImageDataURL: "data:image/png;base64,YQ==",
		TextFiles:    []AccountTestTextFile{accountAttachmentText("说明.md", accountTextTestDocument)},
	}
}

func requireAccountTextTestText(t *testing.T, text string) {
	t.Helper()
	require.True(t, strings.HasPrefix(text, accountTextTestPrompt), "custom prompt must retain its exact whitespace")
	require.Contains(t, text, "说明.md")
	require.True(t, strings.HasSuffix(text, accountTextTestDocument), "file body must retain its exact contents")
}

func requireAccountTextTestContent(t *testing.T, body []byte, path, protocol string) {
	t.Helper()
	content := gjson.GetBytes(body, path)
	require.Len(t, content.Array(), 2, string(body))
	requireAccountTextTestText(t, content.Get("0.text").String())
	switch protocol {
	case APIProtocolResponses:
		require.Equal(t, "input_text", content.Get("0.type").String())
		require.Equal(t, "input_image", content.Get("1.type").String())
		require.Equal(t, "data:image/png;base64,YQ==", content.Get("1.image_url").String())
	case APIProtocolChatCompletions:
		require.Equal(t, "text", content.Get("0.type").String())
		require.Equal(t, "image_url", content.Get("1.type").String())
		require.Equal(t, "data:image/png;base64,YQ==", content.Get("1.image_url.url").String())
	case APIProtocolAnthropic:
		require.Equal(t, "text", content.Get("0.type").String())
		require.Equal(t, "image", content.Get("1.type").String())
		require.Equal(t, "base64", content.Get("1.source.type").String())
		require.Equal(t, "image/png", content.Get("1.source.media_type").String())
		require.Equal(t, "YQ==", content.Get("1.source.data").String())
	case PlatformGemini:
		require.Equal(t, "image/png", content.Get("1.inlineData.mimeType").String())
		require.Equal(t, "YQ==", content.Get("1.inlineData.data").String())
	}
}

func TestAccountTestTextInputImageOnlyFallback(t *testing.T) {
	image := "data:image/png;base64," + excelTestPNG
	for _, tc := range []struct {
		name, prompt, fallback, want string
		images                       []string
		files                        []AccountTestTextFile
		nilInput                     bool
	}{
		{name: "nil", fallback: "fallback", want: "fallback", nilInput: true},
		{name: "nil_empty_fallback", nilInput: true},
		{name: "no_attachment", fallback: "fallback", want: "fallback"},
		{name: "no_attachment_whitespace", prompt: " \n\t ", fallback: "fallback", want: "fallback"},
		{name: "single", fallback: "fallback", images: []string{image}, want: "[user sent an image]"},
		{name: "single_whitespace", prompt: " \n\t ", fallback: "fallback", images: []string{image}, want: "[user sent an image]"},
		{name: "single_empty_fallback", images: []string{image}, want: "[user sent an image]"},
		{name: "multiple", fallback: "fallback", images: []string{image, image}, want: "[user sent images]"},
		{name: "multiple_whitespace", prompt: " \n\t ", fallback: "fallback", images: []string{image, image, image}, want: "[user sent images]"},
		{name: "explicit_prompt", prompt: "  用户原文\n  ", fallback: "fallback", images: []string{image, image}, want: "  用户原文\n  "},
		{name: "text_only", fallback: "fallback", files: []AccountTestTextFile{accountAttachmentText("notes.txt", "document\n")}, want: "fallback\n\n--- notes.txt ---\ndocument\n"},
		{name: "mixed", fallback: "fallback", images: []string{image}, files: []AccountTestTextFile{accountAttachmentText("notes.txt", "document\n")}, want: "fallback\n\n--- notes.txt ---\ndocument\n"},
		{name: "empty_text_and_image", fallback: "fallback", images: []string{image}, files: []AccountTestTextFile{accountAttachmentText("empty.txt", "")}, want: "fallback\n\n--- empty.txt ---\n"},
		{name: "blank_text_and_images", prompt: " \n ", fallback: "fallback", images: []string{image, image}, files: []AccountTestTextFile{accountAttachmentText("blank.txt", " \n\t")}, want: "fallback\n\n--- blank.txt ---\n \n\t"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var input *accountTestTextInput
			if !tc.nilInput {
				var err error
				input, err = prepareAccountTestTextInput(tc.prompt, AccountTestOptions{ImageDataURLs: tc.images, TextFiles: tc.files})
				require.NoError(t, err)
			}
			require.Equal(t, tc.want, input.Text(tc.fallback))
			for _, protocol := range []struct {
				name, path string
				content    any
			}{
				{APIProtocolResponses, "0.content.0.text", input.ResponsesInput(tc.fallback)},
				{APIProtocolAnthropic, "0.text", input.AnthropicContent(tc.fallback)},
				{PlatformGemini, "0.text", input.GeminiParts(tc.fallback)},
			} {
				body, err := json.Marshal(protocol.content)
				require.NoError(t, err)
				require.Equal(t, tc.want, gjson.GetBytes(body, protocol.path).String(), protocol.name)
			}
			if len(tc.images) > 0 {
				body, err := json.Marshal(input.ChatContent(tc.fallback))
				require.NoError(t, err)
				require.Equal(t, tc.want, gjson.GetBytes(body, "0.text").String())
			} else {
				require.Equal(t, tc.want, input.ChatContent(tc.fallback))
			}
		})
	}
}

func TestAccountTestTextInputImageOnlyProtocolRequests(t *testing.T) {
	for _, protocol := range []struct {
		name, platform, accountType, model, contentPath, wireProtocol string
	}{
		{"openai_responses", PlatformOpenAI, AccountTypeAPIKey, "gpt-5", "input.0.content", APIProtocolResponses},
		{"openai_oauth", PlatformOpenAI, AccountTypeOAuth, "gpt-5", "input.0.content", APIProtocolResponses},
		{"openai_chat", PlatformOpenAI, AccountTypeAPIKey, "gpt-5", "messages.0.content", APIProtocolChatCompletions},
		{"anthropic", PlatformAnthropic, AccountTypeAPIKey, "claude-sonnet-4-6", "messages.0.content", APIProtocolAnthropic},
		{"gemini", PlatformGemini, AccountTypeAPIKey, "gemini-2.5-flash", "contents.0.parts", PlatformGemini},
		{"grok", PlatformGrok, AccountTypeAPIKey, "grok-4.5", "input.0.content", APIProtocolResponses},
		{"antigravity_apikey_claude", PlatformAntigravity, AccountTypeAPIKey, "claude-sonnet-4-6", "messages.0.content", APIProtocolAnthropic},
		{"antigravity_apikey_gemini", PlatformAntigravity, AccountTypeAPIKey, "gemini-2.5-flash", "contents.0.parts", PlatformGemini},
	} {
		for _, tc := range []struct {
			name, prompt, want string
			count              int
		}{
			{"single_empty", "", "[user sent an image]", 1},
			{"single_whitespace", " \n\t ", "[user sent an image]", 1},
			{"multiple_whitespace", " \n\t ", "[user sent images]", 2},
			{"explicit_prompt", "  用户原文\n  ", "  用户原文\n  ", 1},
		} {
			if protocol.platform == PlatformGrok && tc.count > 1 {
				continue // Grok retains its existing single-image input limit.
			}
			t.Run(protocol.name+"/"+tc.name, func(t *testing.T) {
				account := &Account{ID: 720, Platform: protocol.platform, Type: protocol.accountType, Credentials: map[string]any{
					"api_key": "test-key", "access_token": "test-token", "base_url": "https://provider.example",
				}, Extra: map[string]any{openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceResponses)}}
				response := adaptiveCNResponsesTestResponse()
				switch protocol.wireProtocol {
				case APIProtocolChatCompletions:
					account.Extra[openai_compat.ExtraKeyResponsesMode] = string(openai_compat.ResponsesSupportModeForceChatCompletions)
					response = adaptiveCNChatTestResponse()
				case APIProtocolAnthropic:
					response = adaptiveCNAnthropicTestResponse()
				case PlatformGemini:
					response = newJSONResponse(http.StatusOK, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"ok\"}]}}]}\n\ndata: [DONE]\n\n")
				}
				svc, upstream := adaptiveCNAccountTestService(account, response)
				images := make([]string, tc.count)
				for i := range images {
					images[i] = "data:image/png;base64," + excelTestPNG
				}
				c, _ := newTestContext()
				require.NoError(t, svc.TestAccountConnection(c, account.ID, protocol.model, tc.prompt, "", AccountTestOptions{ImageDataURLs: images}))
				require.Len(t, upstream.bodies, 1)
				content := gjson.GetBytes(upstream.lastBody, protocol.contentPath)
				require.Equal(t, tc.want, content.Get("0.text").String())
				require.Len(t, content.Array(), 1+tc.count)
			})
		}
	}
}

func TestAccountTestTextInputImageOnlyMediaDefaults(t *testing.T) {
	options := AccountTestOptions{ImageDataURL: "data:image/png;base64," + excelTestPNG}
	body, err := accountTestGeminiPayload("gemini-2.5-flash-image", " \n\t ", options)
	require.NoError(t, err)
	require.Equal(t, defaultGeminiImageTestPrompt, gjson.GetBytes(body, "contents.0.parts.0.text").String())
	body, err = (&AntigravityGatewayService{}).buildGeminiTestRequestWithPrompt("test-project", "gemini-2.5-flash-image", " \n\t ", options)
	require.NoError(t, err)
	require.Equal(t, defaultGeminiImageTestPrompt, gjson.GetBytes(body, "request.contents.0.parts.0.text").String())
}

func TestAccountTestTextInputImageOnlyKiroRequests(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		count      int
	}{{"single", "[user sent an image]", 1}, {"multiple", "[user sent images]", 2}} {
		t.Run(tc.name, func(t *testing.T) {
			received := make(chan []byte, 1)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				received <- body
				w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
				_, _ = w.Write(kiroTestEventStream(kiroTestFrame("assistantResponseEvent", `{"content":"ok"}`)))
			}))
			defer upstream.Close()
			account := &Account{ID: 721, Platform: PlatformKiro, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "kiro-test-key"}}
			svc := &AccountTestService{accountRepo: &kiroAccountTestRepo{accountsByID: map[int64]*Account{account.ID: account}}, kiroGatewayService: newTestKiroGatewayService(upstream.URL)}
			images := make([]string, tc.count)
			for i := range images {
				images[i] = "data:image/png;base64," + excelTestPNG
			}
			c, _ := newTestContext()
			require.NoError(t, svc.TestAccountConnection(c, account.ID, "claude-sonnet-4.6", " \n\t ", "", AccountTestOptions{ImageDataURLs: images}))
			message := gjson.GetBytes(<-received, "conversationState.currentMessage.userInputMessage")
			require.Equal(t, tc.want, message.Get("content").String())
			require.Len(t, message.Get("images").Array(), tc.count)
		})
	}
}

func TestAccountTestTextInputImageOnlyAntigravityRequests(t *testing.T) {
	for _, accountType := range []string{AccountTypeOAuth, AccountTypeUpstream} {
		for _, model := range []string{"gemini-2.5-flash", "claude-sonnet-4-6"} {
			for _, tc := range []struct {
				name, want string
				count      int
			}{{"single", "[user sent an image]", 1}, {"multiple", "[user sent images]", 2}} {
				t.Run(accountType+"/"+model+"/"+tc.name, func(t *testing.T) {
					upstream := &queuedHTTPUpstreamStub{responses: []*http.Response{{
						StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}},
						Body: io.NopCloser(strings.NewReader("data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"ok\"}]},\"finishReason\":\"STOP\"}]}}\n\n")),
					}}}
					account := &Account{ID: 722, Platform: PlatformAntigravity, Type: accountType, Status: StatusActive, Concurrency: 1, Credentials: map[string]any{
						"access_token": "test-token", "api_key": "test-token", "project_id": "test-project", "model_mapping": map[string]any{model: model},
					}}
					svc := &AccountTestService{accountRepo: &mockAccountRepoForGemini{accountsByID: map[int64]*Account{account.ID: account}}, antigravityGatewayService: &AntigravityGatewayService{
						settingService: NewSettingService(&antigravitySettingRepoStub{}, &config.Config{}), tokenProvider: &AntigravityTokenProvider{}, httpUpstream: upstream,
					}}
					images := make([]string, tc.count)
					for i := range images {
						images[i] = "data:image/png;base64," + excelTestPNG
					}
					c, _ := newTestContext()
					require.NoError(t, svc.TestAccountConnection(c, account.ID, model, " \n\t ", "", AccountTestOptions{ImageDataURLs: images}))
					require.Len(t, upstream.requestBodies, 1)
					parts := gjson.GetBytes(upstream.requestBodies[0], "request.contents.0.parts")
					require.Equal(t, tc.want, parts.Get("0.text").String())
					require.Len(t, parts.Array(), 1+tc.count)
				})
			}
		}
	}
}

func TestAccountTestTextInputImageOnlyExcelRequests(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		count      int
	}{{"single", "[user sent an image]", 1}, {"multiple", "[user sent images]", 2}} {
		t.Run(tc.name, func(t *testing.T) {
			parent, child := excelTestParent(), excelTestAccount()
			child.Credentials = map[string]any{"model_mapping": map[string]any{"text-alias": "gpt-5.6-sol"}}
			uploads, requests := 0, 0
			transport := &excelTestHTTP{do: func(req *http.Request, _ string, id int64, _ int) (*http.Response, error) {
				require.Equal(t, parent.ID, id)
				if req.URL.String() == excelAttachmentsURL {
					uploads++
					return excelTestResponse(http.StatusOK, `{"openai_file_id":"file_image_only"}`), nil
				}
				requests++
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				parts := excelConnectionUserMessage(t, excelObject(t, body))["content"].([]any)
				require.Equal(t, map[string]any{"type": "input_text", "text": tc.want}, parts[0])
				require.Greater(t, len(parts), 1)
				require.Equal(t, basispointsExcelResponsesURL, req.URL.String())
				require.NotEmpty(t, parts[1].(map[string]any)["file_id"])
				return excelTestSSE(t), nil
			}}
			repo := &excelRuntimeProbeRepo{parent: parent, child: child}
			svc := &AccountTestService{accountRepo: repo, httpUpstream: transport, rateLimitService: newExcelTestRateLimiter(t, repo)}
			images := make([]string, tc.count)
			for i := range images {
				images[i] = "data:image/png;base64," + excelTestPNG
			}
			c, _ := excelTestContext("{}")
			require.NoError(t, svc.TestAccountConnection(c, child.ID, "text-alias", " \n\t ", "", AccountTestOptions{ImageDataURLs: images}))
			require.Equal(t, 1, requests)
			require.Positive(t, uploads)
		})
	}
}

func TestAccountTestTextInputPreservesPromptDocumentsAndNilDefaults(t *testing.T) {
	input, err := prepareAccountTestTextInput(accountTextTestPrompt, accountTextTestOptions())
	require.NoError(t, err)
	require.True(t, input.HasCustomInput())
	requireAccountTextTestText(t, input.Text("fallback"))
	for _, body := range []string{"", " \n\t"} {
		t.Run("document/"+body, func(t *testing.T) {
			input, err := prepareAccountTestTextInput(" \n", AccountTestOptions{TextFiles: []AccountTestTextFile{accountAttachmentText("empty.txt", body)}})
			require.NoError(t, err)
			require.True(t, input.HasCustomInput())
			require.Len(t, input.TextFiles, 1)
			require.Equal(t, "fallback\n\n--- empty.txt ---\n"+body, input.Text("fallback"))
		})
	}
	for _, prompt := range []string{"", " \n\t"} {
		input, err := prepareAccountTestTextInput(prompt, AccountTestOptions{})
		require.NoError(t, err)
		require.False(t, input.HasCustomInput())
		require.Equal(t, "fallback", input.Text("fallback"))
	}
	var empty *accountTestTextInput
	require.False(t, empty.HasCustomInput())
	require.Equal(t, "fallback", empty.Text("fallback"))
	require.Len(t, empty.ResponsesInput("fallback"), 1)
	require.Len(t, empty.AnthropicContent("fallback"), 1)
	require.Len(t, empty.GeminiParts("fallback"), 1)
	require.Equal(t, "fallback", empty.ChatContent("fallback"))
}

func TestAccountTestTextInputOpenAIRequests(t *testing.T) {
	for _, kind := range []string{"oauth", "responses", "chat"} {
		for _, withImage := range []bool{false, true} {
			t.Run(kind+"/image="+map[bool]string{false: "false", true: "true"}[withImage], func(t *testing.T) {
				account := &Account{ID: 701, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{
					"api_key": "test-key", "base_url": "https://openai.example",
				}, Extra: map[string]any{openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceResponses)}}
				response := adaptiveCNResponsesTestResponse()
				if kind == "oauth" {
					account.Type = AccountTypeOAuth
					account.Credentials["access_token"] = "test-oauth-token"
				}
				if kind == "chat" {
					account.Extra[openai_compat.ExtraKeyResponsesMode] = string(openai_compat.ResponsesSupportModeForceChatCompletions)
					response = adaptiveCNChatTestResponse()
				}
				svc, upstream := adaptiveCNAccountTestService(account, response)
				options := accountTextTestOptions()
				if !withImage {
					options.ImageDataURL = ""
				}
				c, _ := newTestContext()
				require.NoError(t, svc.TestAccountConnection(c, account.ID, "gpt-5", accountTextTestPrompt, "", options))
				require.Len(t, upstream.bodies, 1)
				if kind == "chat" {
					if withImage {
						requireAccountTextTestContent(t, upstream.lastBody, "messages.0.content", APIProtocolChatCompletions)
					} else {
						require.Equal(t, gjson.String, gjson.GetBytes(upstream.lastBody, "messages.0.content").Type)
						requireAccountTextTestText(t, gjson.GetBytes(upstream.lastBody, "messages.0.content").String())
					}
				} else if withImage {
					requireAccountTextTestContent(t, upstream.lastBody, "input.0.content", APIProtocolResponses)
				} else {
					requireAccountTextTestText(t, gjson.GetBytes(upstream.lastBody, "input.0.content.0.text").String())
					require.Len(t, gjson.GetBytes(upstream.lastBody, "input.0.content").Array(), 1)
				}
			})
		}
	}
}

func TestAccountTestTextInputAnthropicAuthenticationRequests(t *testing.T) {
	for _, kind := range []string{"apikey", "oauth", "vertex", "bedrock"} {
		t.Run(kind, func(t *testing.T) {
			account := &Account{ID: 702, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Credentials: map[string]any{
				"api_key": "test-key", "base_url": "https://anthropic.example",
			}}
			response := adaptiveCNAnthropicTestResponse()
			switch kind {
			case "oauth":
				account.Type = AccountTypeOAuth
				account.Credentials["access_token"] = "test-oauth-token"
			case "vertex":
				account.Type = AccountTypeServiceAccount
				account.Credentials = map[string]any{"project_id": "test-project", "region": "us-central1", "service_account_json": map[string]any{
					"type": "service_account", "project_id": "test-project", "private_key": "unused-cached-token", "client_email": "test@test-project.iam.gserviceaccount.com",
				}}
			case "bedrock":
				account.Type = AccountTypeBedrock
				account.Credentials = map[string]any{"auth_mode": "apikey", "api_key": "bedrock-key", "aws_region": "us-east-1"}
				response = newJSONResponse(http.StatusOK, `{"content":[{"type":"text","text":"ok"}]}`)
			}
			svc, upstream := adaptiveCNAccountTestService(account, response)
			svc.claudeTokenProvider = &ClaudeTokenProvider{tokenCache: &fakeGeminiTokenCache{token: "cached-vertex-token"}}
			c, _ := newTestContext()
			require.NoError(t, svc.TestAccountConnection(c, account.ID, "claude-sonnet-4-6", accountTextTestPrompt, "", accountTextTestOptions()))
			require.Len(t, upstream.bodies, 1)
			requireAccountTextTestContent(t, upstream.lastBody, "messages.0.content", APIProtocolAnthropic)
		})
	}
}

func TestAccountTestTextInputGeminiAuthenticationRequests(t *testing.T) {
	for _, kind := range []string{"apikey", "oauth studio", "oauth code assist", "service account"} {
		t.Run(kind, func(t *testing.T) {
			account := &Account{ID: 703, Platform: PlatformGemini, Type: AccountTypeAPIKey, Credentials: map[string]any{
				"api_key": "test-key", "region": "us-central1",
				"service_account_json": map[string]any{"type": "service_account", "project_id": "test-project", "private_key": "unused-cached-token", "client_email": "test@test-project.iam.gserviceaccount.com"},
			}}
			partsPath := "contents.0.parts"
			switch kind {
			case "oauth studio":
				account.Type = AccountTypeOAuth
			case "oauth code assist":
				account.Type = AccountTypeOAuth
				account.Credentials["project_id"] = "test-project"
				partsPath = "request.contents.0.parts"
			case "service account":
				account.Type = AccountTypeServiceAccount
				account.Credentials["project_id"] = "test-project"
			}
			upstream := &accountTestImageModeUpstream{responses: []*http.Response{accountTestImageModeResponse("text/event-stream", "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"ok\"}]}}]}\n\ndata: [DONE]\n\n")}}
			svc := &AccountTestService{accountRepo: &mockAccountRepoForGemini{accountsByID: map[int64]*Account{account.ID: account}}, httpUpstream: upstream, cfg: &config.Config{}, geminiTokenProvider: &GeminiTokenProvider{tokenCache: &fakeGeminiTokenCache{token: "cached-gemini-token"}}}
			c, _ := newTestContext()
			require.NoError(t, svc.TestAccountConnection(c, account.ID, "gemini-2.5-flash", accountTextTestPrompt, "", accountTextTestOptions()))
			require.Len(t, upstream.bodies, 1)
			requireAccountTextTestContent(t, upstream.bodies[0], partsPath, PlatformGemini)
		})
	}
}

func TestAccountTestTextInputAntigravityAPIKeyRequests(t *testing.T) {
	for _, tc := range []struct {
		model, path, protocol string
		response              *http.Response
	}{
		{"claude-sonnet-4-6", "messages.0.content", APIProtocolAnthropic, adaptiveCNAnthropicTestResponse()},
		{"gemini-2.5-flash", "contents.0.parts", PlatformGemini, newJSONResponse(http.StatusOK, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"ok\"}]}}]}\n\ndata: [DONE]\n\n")},
	} {
		t.Run(tc.model, func(t *testing.T) {
			account := &Account{ID: 718, Platform: PlatformAntigravity, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "test-key", "base_url": "https://provider.example"}}
			svc, upstream := adaptiveCNAccountTestService(account, tc.response)
			c, _ := newTestContext()
			require.NoError(t, svc.TestAccountConnection(c, account.ID, tc.model, accountTextTestPrompt, "", accountTextTestOptions()))
			require.Len(t, upstream.bodies, 1)
			requireAccountTextTestContent(t, upstream.lastBody, tc.path, tc.protocol)
		})
	}
}

func TestAccountTestTextInputCNAdaptiveAndModelRoutedRequests(t *testing.T) {
	account := adaptiveCNAccountTestAccount(704, PlatformDeepseek)
	svc, upstream := adaptiveCNAccountTestService(account, adaptiveCNChatTestResponse(), adaptiveCNAnthropicTestResponse(), adaptiveCNResponsesTestResponse())
	c, _ := newTestContext()
	require.NoError(t, svc.TestAccountConnection(c, account.ID, "deepseek-chat", accountTextTestPrompt, "", accountTextTestOptions()))
	require.Len(t, upstream.bodies, 3)
	requireAccountTextTestContent(t, upstream.bodies[0], "messages.0.content", APIProtocolChatCompletions)
	requireAccountTextTestContent(t, upstream.bodies[1], "messages.0.content", APIProtocolAnthropic)
	requireAccountTextTestContent(t, upstream.bodies[2], "input.0.content", APIProtocolResponses)

	for _, tc := range []struct {
		model, path, protocol string
		response              func() *http.Response
	}{
		{"grok-4.6", "input.0.content", APIProtocolResponses, adaptiveCNResponsesTestResponse},
		{"minimax-m3", "messages.0.content", APIProtocolAnthropic, adaptiveCNAnthropicTestResponse},
		{"deepseek-v4-flash", "messages.0.content", APIProtocolChatCompletions, adaptiveCNChatTestResponse},
	} {
		t.Run(tc.protocol, func(t *testing.T) {
			account := openCodeGoTestAccount(705)
			svc, upstream := adaptiveCNAccountTestService(account, tc.response())
			c, _ := newTestContext()
			require.NoError(t, svc.TestAccountConnection(c, account.ID, tc.model, accountTextTestPrompt, "", accountTextTestOptions()))
			require.Len(t, upstream.bodies, 1)
			requireAccountTextTestContent(t, upstream.bodies[0], tc.path, tc.protocol)
		})
	}
}

func TestAccountTestTextInputKiroParsedRawAndTranslatedRequest(t *testing.T) {
	input, err := prepareAccountTestTextInput(accountTextTestPrompt, accountTextTestOptions())
	require.NoError(t, err)
	parsed, raw, err := buildAccountTestKiroRequest("claude-sonnet-4.6", input)
	require.NoError(t, err)
	var fromRaw kiro.AnthropicRequest
	require.NoError(t, json.Unmarshal(raw, &fromRaw))
	require.JSONEq(t, string(parsed.Messages[0].Content), string(fromRaw.Messages[0].Content))
	requireAccountTextTestContent(t, raw, "messages.0.content", APIProtocolAnthropic)

	received := make(chan []byte, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		received <- body
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(kiroTestEventStream(kiroTestFrame("assistantResponseEvent", `{"content":"ok"}`)))
	}))
	defer upstream.Close()
	account := &Account{ID: 706, Platform: PlatformKiro, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "kiro-test-key"}}
	svc := &AccountTestService{accountRepo: &kiroAccountTestRepo{accountsByID: map[int64]*Account{account.ID: account}}, kiroGatewayService: newTestKiroGatewayService(upstream.URL)}
	c, _ := newTestContext()
	require.NoError(t, svc.TestAccountConnection(c, account.ID, "claude-sonnet-4.6", accountTextTestPrompt, "", accountTextTestOptions()))
	message := gjson.GetBytes(<-received, "conversationState.currentMessage.userInputMessage")
	requireAccountTextTestText(t, message.Get("content").String())
	require.Len(t, message.Get("images").Array(), 1)
	require.Equal(t, "png", message.Get("images.0.format").String())
	require.Equal(t, "YQ==", message.Get("images.0.source.bytes").String())
}

func TestAccountTestTextInputKiroPartialEchoUsesSafeError(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"secret document"}}`))
	}))
	defer upstream.Close()
	account := &Account{ID: 716, Platform: PlatformKiro, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "kiro-test-key"}}
	svc := &AccountTestService{accountRepo: &kiroAccountTestRepo{accountsByID: map[int64]*Account{account.ID: account}}, kiroGatewayService: newTestKiroGatewayService(upstream.URL)}
	c, recorder := newTestContext()
	err := svc.TestAccountConnection(c, account.ID, "claude-sonnet-4.6", "message", "", AccountTestOptions{
		TextFiles: []AccountTestTextFile{accountAttachmentText("notes.txt", "secret document content")},
	})
	require.Error(t, err)
	require.NotContains(t, err.Error(), "secret document")
	require.NotContains(t, recorder.Body.String(), "secret document")
	require.Contains(t, recorder.Body.String(), "Account test request failed")
}

func TestAccountTestTextInputGrokResponsesRequest(t *testing.T) {
	account := &Account{ID: 707, Platform: PlatformGrok, Type: AccountTypeOAuth, Credentials: map[string]any{
		"access_token": "test-token", "refresh_token": "test-refresh", "expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
	}}
	svc, upstream := adaptiveCNAccountTestService(account, adaptiveCNResponsesTestResponse())
	svc.grokTokenProvider = NewGrokTokenProvider(svc.accountRepo, nil)
	c, _ := newTestContext()
	require.NoError(t, svc.TestAccountConnection(c, account.ID, "grok-4.5", accountTextTestPrompt, "text", accountTextTestOptions()))
	require.Len(t, upstream.bodies, 1)
	requireAccountTextTestContent(t, upstream.bodies[0], "input.0.content", APIProtocolResponses)
	probe, err := buildGrokQuotaProbeBody("grok-4.5")
	require.NoError(t, err)
	require.Equal(t, grokQuotaProbeInput, gjson.GetBytes(probe, "input").String())
}

func TestAccountTestTextInputEmptyDefaultsAndLegacyCalls(t *testing.T) {
	for _, prompt := range []string{"", " \n\t"} {
		payload := createOpenAIChatCompletionsTestPayload("model", prompt)
		body, err := json.Marshal(payload)
		require.NoError(t, err)
		require.Equal(t, "hi", gjson.GetBytes(body, "messages.0.content").String())
		body, err = accountTestGeminiPayload("gemini-2.5-flash", prompt, AccountTestOptions{})
		require.NoError(t, err)
		require.Equal(t, "hi", gjson.GetBytes(body, "contents.0.parts.0.text").String())
	}
	payload, err := createTestPayload("model")
	require.NoError(t, err)
	body, err := json.Marshal(payload)
	require.NoError(t, err)
	require.Equal(t, "hi", gjson.GetBytes(body, "messages.0.content.0.text").String())
	account := &Account{ID: 708, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"access_token": "test-token"}}
	svc, upstream := adaptiveCNAccountTestService(account, adaptiveCNResponsesTestResponse())
	c, _ := newTestContext()
	require.NoError(t, svc.testOpenAIAccountConnection(c, account, "gpt-5", " \n", ""))
	require.Equal(t, "hi", gjson.GetBytes(upstream.lastBody, "input.0.content.0.text").String())
}

func TestAccountTestTextInputInvalidAttachmentsRejectedBeforeRequests(t *testing.T) {
	invalid := []AccountTestOptions{
		{ImageDataURLs: []string{"https://example.invalid/image.png"}},
		{ImageDataURLs: []string{"data:image/png;base64,!!!!"}},
		{TextFiles: []AccountTestTextFile{accountAttachmentText("file.pdf", "document")}},
		{TextFiles: []AccountTestTextFile{accountAttachmentText("file.txt", "a\x00b")}},
		{TextFiles: []AccountTestTextFile{accountAttachmentText("file.txt", string([]byte{0xff}))}},
		{TextFiles: []AccountTestTextFile{accountAttachmentText("file.txt", strings.Repeat("a", (64<<10)+1))}},
		{ImageDataURLs: make([]string, 17)},
	}
	for _, platform := range []string{PlatformOpenAI, PlatformAnthropic, PlatformGemini, PlatformKiro, PlatformAntigravity, PlatformDeepseek, PlatformGrok} {
		for index, options := range invalid {
			t.Run(platform+"/"+string(rune('a'+index)), func(t *testing.T) {
				account := &Account{ID: 709, Platform: platform, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "test-key"}}
				svc, upstream := adaptiveCNAccountTestService(account)
				c, _ := newTestContext()
				require.Error(t, svc.TestAccountConnection(c, account.ID, "model", "message", "", options))
				require.Empty(t, upstream.requests)
			})
		}
	}
}

func TestAccountTestTextInputSpecialModes(t *testing.T) {
	for _, options := range []AccountTestOptions{{ImageDataURL: "data:image/png;base64,YQ=="}, {TextFiles: []AccountTestTextFile{accountAttachmentText("empty.txt", "")}}} {
		for _, platform := range []string{PlatformOpenAI, PlatformTypeSafe} {
			account := &Account{ID: 710, Platform: platform, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "test-key"}}
			svc, upstream := adaptiveCNAccountTestService(account)
			mode := AccountTestModeDefault
			if platform == PlatformOpenAI {
				mode = AccountTestModeCompact
			}
			c, _ := newTestContext()
			err := svc.TestAccountConnection(c, account.ID, "model", "raw state", mode, options)
			require.ErrorContains(t, err, "do not support attachments")
			require.Empty(t, upstream.requests)
		}
	}
	account := &Account{ID: 711, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"access_token": "test-token"}}
	svc, upstream := adaptiveCNAccountTestService(account, newJSONResponse(http.StatusOK, compactProbeSSESuccessBody))
	c, _ := newTestContext()
	require.NoError(t, svc.TestAccountConnection(c, account.ID, "gpt-5", "ordinary custom prompt", AccountTestModeCompact))
	require.NotContains(t, string(upstream.lastBody), "ordinary custom prompt")
	items := gjson.GetBytes(upstream.lastBody, "input").Array()
	require.Equal(t, "compaction_trigger", items[len(items)-1].Get("type").String())

	typeSafe, _, requests, typeSafeContext, _ := newTypeSafeAccountTestFixture(t, http.StatusOK, `{"answers":{}}`)
	state := "  raw native state\n  "
	require.NoError(t, typeSafe.TestAccountConnection(typeSafeContext, 31, "", state, ""))
	body, err := io.ReadAll((*requests)[0].Body)
	require.NoError(t, err)
	require.Equal(t, strings.TrimSpace(state), gjson.GetBytes(body, "state").String())
}

func TestAccountTestTextInputGrokStandaloneAttachmentRejection(t *testing.T) {
	for _, mode := range []string{AccountTestModeGrokSearch, AccountTestModeGrokTTS, AccountTestModeGrokSTT, AccountTestModeGrokRealtime} {
		account := &Account{ID: 714, Platform: PlatformGrok, Type: AccountTypeOAuth}
		svc, upstream := adaptiveCNAccountTestService(account)
		c, _ := newTestContext()
		err := svc.TestAccountConnection(c, account.ID, "", "message", mode, accountTextTestOptions())
		require.ErrorContains(t, err, "do not support image or text attachments")
		require.Empty(t, upstream.requests)
	}
	account := &Account{ID: 715, Platform: PlatformGrok, Type: AccountTypeOAuth, Credentials: map[string]any{
		"access_token": "test-token", "refresh_token": "test-refresh", "expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		"model_mapping": map[string]any{"alias": "grok-imagine-image"},
	}}
	svc, upstream := adaptiveCNAccountTestService(account)
	svc.grokTokenProvider = NewGrokTokenProvider(svc.accountRepo, nil)
	c, _ := newTestContext()
	err := svc.TestAccountConnection(c, account.ID, "alias", "message", "", accountTextTestOptions())
	require.ErrorContains(t, err, "does not support text attachments")
	require.Empty(t, upstream.requests)
}

func TestAccountTestTextInputRequestLocalOptionsRemainValidated(t *testing.T) {
	options := accountTextTestOptions()
	input, err := prepareAccountTestTextInput("message", options)
	require.NoError(t, err)
	options.textInput = input
	options.ImageDataURL = "https://example.invalid/image.png"
	_, err = prepareAccountTestTextInput("message", options)
	require.Error(t, err, "request-local normalized input must not mask changed attachment options")
}

func TestAccountTestTextInputUpstreamEchoErrorPrivacy(t *testing.T) {
	options := accountTextTestOptions()
	for _, platform := range []string{PlatformOpenAI, PlatformAnthropic} {
		core, logs := observer.New(zap.WarnLevel)
		account := &Account{ID: 713, Platform: platform, Type: AccountTypeAPIKey, Credentials: map[string]any{
			"api_key": "test-key", "base_url": "https://provider.example",
		}, Extra: map[string]any{openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceResponses)}}
		echo, err := json.Marshal(map[string]any{"error": map[string]any{"message": accountTextTestDocument, "image": options.ImageDataURL, "file_data": base64.StdEncoding.EncodeToString([]byte(accountTextTestDocument))}})
		require.NoError(t, err)
		svc, _ := adaptiveCNAccountTestService(account, newJSONResponse(http.StatusForbidden, string(echo)))
		c, recorder := newTestContext()
		c.Request = c.Request.WithContext(logger.IntoContext(context.Background(), zap.New(core)))
		err = svc.TestAccountConnection(c, account.ID, "model", "message", "", options)
		require.Error(t, err)
		for _, text := range []string{accountTextTestDocument, strings.TrimSpace(accountTextTestDocument), base64.StdEncoding.EncodeToString([]byte(accountTextTestDocument)), "data:image/png;base64,YQ==", "YQ=="} {
			require.NotContains(t, err.Error(), text)
			require.NotContains(t, recorder.Body.String(), text)
			for _, entry := range logs.All() {
				require.NotContains(t, entry.ContextMap()["error"], text)
			}
			require.NotContains(t, svc.accountRepo.(*openAIAccountTestRepo).errorMessage, text)
		}
		require.NotEmpty(t, logs.FilterMessage("account_test.failed").All())
		require.NotContains(t, recorder.Body.String(), "error_response_body\"")
		require.Contains(t, recorder.Body.String(), "\"upstream_status_code\":403")
	}
}

func TestAccountTestTextInputTransportPartialEchoUsesSafeError(t *testing.T) {
	for _, platform := range []string{PlatformOpenAI, PlatformAnthropic, PlatformGemini, PlatformDeepseek, PlatformGrok} {
		t.Run(platform, func(t *testing.T) {
			account := &Account{ID: 719, Platform: platform, Type: AccountTypeAPIKey, Credentials: map[string]any{
				"api_key": "test-key", "base_url": "https://provider.example", "api_protocol": APIProtocolChatCompletions,
			}, Extra: map[string]any{openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceResponses)}}
			svc, upstream := adaptiveCNAccountTestService(account)
			upstream.err = errors.New("secret document")
			c, recorder := newTestContext()
			err := svc.TestAccountConnection(c, account.ID, "grok-4.5", "message", "", AccountTestOptions{TextFiles: []AccountTestTextFile{accountAttachmentText("notes.txt", "secret document content")}})
			require.EqualError(t, err, accountTestSafeErrors["request_failed"])
			require.NotContains(t, recorder.Body.String(), "secret document")
			require.Len(t, upstream.requests, 1)
		})
	}
}

func TestAccountTestTextInputShortDocumentErrorSummary(t *testing.T) {
	core, logs := observer.New(zap.WarnLevel)
	account := &Account{ID: 717, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{
		"api_key": "test-key", "base_url": "https://provider.example",
	}, Extra: map[string]any{openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceResponses)}}
	svc, _ := adaptiveCNAccountTestService(account, newJSONResponse(http.StatusBadRequest, `{"error":{"code":"invalid_request","message":"echo: e"}}`))
	c, recorder := newTestContext()
	c.Request = c.Request.WithContext(logger.IntoContext(context.Background(), zap.New(core)))
	err := svc.TestAccountConnection(c, account.ID, "model", "message", "", AccountTestOptions{TextFiles: []AccountTestTextFile{accountAttachmentText("one.txt", "e")}})
	require.EqualError(t, err, accountTestSafeErrors["upstream_http_error"])
	require.NotContains(t, recorder.Body.String(), "[REDACTED]")
	require.NotContains(t, recorder.Body.String(), "echo: e")
	require.Contains(t, recorder.Body.String(), "\"upstream_status_code\":400")
	entries := logs.FilterMessage("account_test.failed").All()
	require.Len(t, entries, 1)
	require.Equal(t, accountTestSafeErrors["upstream_http_error"], entries[0].ContextMap()["error"])
	if known, ok := c.Get(accountTestSecretsKey); ok {
		require.NotContains(t, known.([]string), "e")
	}
}

func TestAccountTestTextInputMultipleDocumentsPreserveOrder(t *testing.T) {
	options := AccountTestOptions{TextFiles: []AccountTestTextFile{
		accountAttachmentText("first.txt", "\ufefffirst\n"),
		{Filename: "second.json", FileData: "data:application/json;base64," + base64.StdEncoding.EncodeToString([]byte("{\"key\":\"你好\"}\n"))},
	}}
	input, err := prepareAccountTestTextInput("message", options)
	require.NoError(t, err)
	require.Equal(t, "message\n\n--- first.txt ---\n\ufefffirst\n\n\n--- second.json ---\n{\"key\":\"你好\"}\n", input.Text("fallback"))
}
