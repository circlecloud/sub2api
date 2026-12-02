//go:build unit

package service

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/geminicli"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestAccountTestServiceGeminiImageOptionsAuthenticationAndMapping(t *testing.T) {
	for _, tc := range []struct {
		name, platform, accountType, requested, mapped, project string
	}{
		{"api_alias", PlatformGemini, AccountTypeAPIKey, "image-alias", "gemini-3.1-flash-image-preview", ""},
		{"antigravity_api_alias", PlatformAntigravity, AccountTypeAPIKey, "image-alias", "gemini-3.1-flash-image", ""},
		{"oauth_studio_uses_selected", PlatformGemini, AccountTypeOAuth, "gemini-3.1-flash-image", "gemini-2.5-flash-image", ""},
		{"oauth_code_assist_uses_selected", PlatformGemini, AccountTypeOAuth, "gemini-3.1-flash-image", "gemini-2.5-flash-image", "test-project"},
		{"service_account_alias", PlatformGemini, AccountTypeServiceAccount, "image-alias", "gemini-3.1-flash-image-preview", "test-project"},
	} {
		for _, imageURL := range []string{"", "data:image/png;base64,YQ=="} {
			t.Run(tc.name+"/"+imageURL, func(t *testing.T) {
				account := &Account{ID: 1, Platform: tc.platform, Type: tc.accountType, Credentials: map[string]any{
					"project_id": tc.project, "region": "us-central1", "api_key": "test-key",
					"model_mapping":        map[string]any{tc.requested: tc.mapped},
					"service_account_json": map[string]any{"type": "service_account", "project_id": "test-project", "private_key": "cached-token-needs-no-real-key", "client_email": "test@test-project.iam.gserviceaccount.com"},
				}}
				upstream := &accountTestImageModeUpstream{responses: []*http.Response{accountTestImageModeResponse("text/event-stream", "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"ok\"}]}}]}\n\ndata: [DONE]\n\n")}}
				svc := &AccountTestService{accountRepo: &mockAccountRepoForGemini{accountsByID: map[int64]*Account{1: account}}, httpUpstream: upstream, cfg: &config.Config{}, geminiTokenProvider: &GeminiTokenProvider{tokenCache: &fakeGeminiTokenCache{token: "cached-test-token"}}}
				ratio, size := "16:9", "2K"
				if tc.accountType == AccountTypeServiceAccount {
					ratio, size = "1:8", "512"
				}
				c, recorder := newTestContext()
				require.NoError(t, svc.TestAccountConnection(c, 1, tc.requested, "draw", "", AccountTestOptions{GeminiAspectRatio: ratio, GeminiImageSize: size, ImageDataURL: imageURL}))
				require.Len(t, upstream.bodies, 1)
				payload := upstream.bodies[0]
				prefix := ""
				if tc.accountType == AccountTypeOAuth && tc.project != "" {
					prefix = "request."
					require.Equal(t, tc.requested, gjson.GetBytes(payload, "model").String())
				} else {
					model := tc.mapped
					if tc.accountType == AccountTypeOAuth {
						model = tc.requested
					}
					require.Contains(t, upstream.requests[0].URL.Path, "/models/"+model+":streamGenerateContent")
				}
				require.Equal(t, ratio, gjson.GetBytes(payload, prefix+"generationConfig.imageConfig.aspectRatio").String())
				require.Equal(t, size, gjson.GetBytes(payload, prefix+"generationConfig.imageConfig.imageSize").String())
				require.Equal(t, "draw", gjson.GetBytes(payload, prefix+"contents.0.parts.0.text").String())
				require.Equal(t, imageURL != "", gjson.GetBytes(payload, prefix+"contents.0.parts.1.inlineData").Exists())
				require.Contains(t, recorder.Body.String(), `"type":"test_complete"`)
			})
		}
	}
}

func TestAccountTestServiceGeminiImageOptionsRejectBeforeUpstream(t *testing.T) {
	for _, tc := range []struct {
		name, platform, accountType, requested, mapped, ratio, size, want string
	}{
		{"flash_resolution", PlatformGemini, AccountTypeAPIKey, "gemini-3-pro-image", "gemini-2.5-flash-image", "16:9", "2K", "gemini_image_size 2K is not supported"},
		{"pro_512", PlatformGemini, AccountTypeServiceAccount, "alias", "gemini-3-pro-image-preview", "1:1", "512", "gemini_image_size 512 is not supported"},
		{"pro_extra_ratio", PlatformGemini, AccountTypeOAuth, "gemini-3-pro-image", "gemini-3.1-flash-image", "1:8", "", "gemini_aspect_ratio 1:8 is not supported"},
		{"lite_resolution", PlatformGemini, AccountTypeAPIKey, "alias", "gemini-3.1-flash-lite-image", "1:1", "1K", "only supports default test options"},
		{"text_model", PlatformGemini, AccountTypeAPIKey, "gemini-3.1-flash-image", "gemini-3.1-flash", "1:1", "", "require a Gemini image model"},
		{"unknown_alias", PlatformGemini, AccountTypeAPIKey, "image-alias", "image-alias", "1:1", "", "require a Gemini image model"},
		{"antigravity_claude", PlatformAntigravity, AccountTypeAPIKey, "gemini-alias", "claude-sonnet-4-6", "1:1", "", "require a Gemini image model"},
		{"antigravity_oauth_claude", PlatformAntigravity, AccountTypeOAuth, "gemini-3-pro-image", "claude-sonnet-4-6", "16:9", "2K", "require a Gemini image model"},
		{"antigravity_upstream_text", PlatformAntigravity, AccountTypeUpstream, "image-alias", "gemini-2.5-flash", "1:1", "", "require a Gemini image model"},
		{"antigravity_api_non_native_route", PlatformAntigravity, AccountTypeAPIKey, "alias", "models/GEMINI-3-PRO-IMAGE", "16:9", "2K", "require the Gemini image test route"},
		{"openai_platform", PlatformOpenAI, AccountTypeAPIKey, "gpt-image-2", "gpt-image-2", "1:1", "", "require a Gemini or Antigravity account"},
		{"claude_platform", PlatformAnthropic, AccountTypeOAuth, "claude-sonnet-4-6", "claude-sonnet-4-6", "", "2K", "require a Gemini or Antigravity account"},
		{"grok_platform", PlatformGrok, AccountTypeAPIKey, "grok-imagine-image", "grok-imagine-image", "1:1", "", "require a Gemini or Antigravity account"},
		{"invalid_ratio", PlatformGemini, AccountTypeAPIKey, "gemini-3-pro-image", "gemini-3-pro-image", "7:3", "", "invalid gemini_aspect_ratio"},
		{"invalid_size", PlatformGemini, AccountTypeAPIKey, "gemini-3-pro-image", "gemini-3-pro-image", "1:1", "8K", "invalid gemini_image_size"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := &Account{ID: 1, Platform: tc.platform, Type: tc.accountType, Credentials: map[string]any{"api_key": "test-key", "model_mapping": map[string]any{tc.requested: tc.mapped}}}
			upstream := &accountTestImageModeUpstream{}
			svc := &AccountTestService{accountRepo: &mockAccountRepoForGemini{accountsByID: map[int64]*Account{1: account}}, httpUpstream: upstream, cfg: &config.Config{}, antigravityGatewayService: &AntigravityGatewayService{}}
			c, recorder := newTestContext()
			err := svc.TestAccountConnection(c, 1, tc.requested, "draw", "", AccountTestOptions{GeminiAspectRatio: tc.ratio, GeminiImageSize: tc.size})
			require.ErrorContains(t, err, tc.want)
			require.Empty(t, upstream.requests)
			require.Contains(t, recorder.Body.String(), tc.want)
			require.Contains(t, recorder.Body.String(), `"type":"error"`)
			require.NotContains(t, recorder.Body.String(), `"type":"test_complete"`)
		})
	}
}

func TestAccountTestServiceAntigravityImageOptionsUseFinalVariant(t *testing.T) {
	for _, accountType := range []string{AccountTypeOAuth, AccountTypeUpstream} {
		for _, tc := range []struct {
			name, requested, variant, size, wantModel, wantError string
			inherited                                            bool
		}{
			{"variant_to_flash25", "gemini-3-pro-image", "gemini-2.5-flash-image", "2K", "", "gemini_image_size 2K is not supported", false},
			{"variant_to_pro", "gemini-2.5-flash-image", "gemini-3-pro-image", "2K", "gemini-3-pro-image", "", false},
			{"explicit_pro", "gemini-3-pro-image", "", "2K", "gemini-3-pro-image", "", false},
			{"inherited_pro_to_flash31", "gemini-3-pro-image", "", "512", "gemini-3.1-flash-image", "", true},
		} {
			t.Run(accountType+"/"+tc.name, func(t *testing.T) {
				account := &Account{ID: 1, Platform: PlatformAntigravity, Type: accountType, Credentials: map[string]any{"access_token": "test-token", "api_key": "test-token", "project_id": "test-project"}}
				if !tc.inherited {
					mapping := map[string]any{tc.requested: tc.requested}
					if tc.variant != "" {
						mapping[tc.requested+"-high"] = tc.variant
					}
					account.Credentials["model_mapping"] = mapping
				}
				settings := NewSettingService(&antigravitySettingRepoStub{values: map[string]string{SettingKeyAntigravityModelIDs: `["gemini-3-pro-image"]`}}, nil)
				upstream := &queuedHTTPUpstreamStub{responses: []*http.Response{accountTestImageModeResponse("text/event-stream", "data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"inlineData\":{\"mimeType\":\"image/png\",\"data\":\"aGVsbG8=\"}}]},\"finishReason\":\"STOP\"}]}}\n\n")}}
				gateway := &AntigravityGatewayService{settingService: settings, tokenProvider: &AntigravityTokenProvider{}, httpUpstream: upstream}
				svc := &AccountTestService{accountRepo: &mockAccountRepoForGemini{accountsByID: map[int64]*Account{1: account}}, antigravityGatewayService: gateway, settingService: settings}
				c, recorder := newTestContext()
				err := svc.TestAccountConnection(c, 1, tc.requested, "draw", "", AccountTestOptions{GeminiAspectRatio: "16:9", GeminiImageSize: tc.size})
				if tc.wantError != "" {
					require.ErrorContains(t, err, tc.wantError)
					require.Zero(t, upstream.callCount)
					require.Contains(t, recorder.Body.String(), tc.wantError)
					return
				}
				require.NoError(t, err)
				require.Equal(t, 1, upstream.callCount)
				require.Equal(t, tc.wantModel, gjson.GetBytes(upstream.requestBodies[0], "model").String())
				require.Equal(t, tc.size, gjson.GetBytes(upstream.requestBodies[0], "request.generationConfig.imageConfig.imageSize").String())
				require.Equal(t, "16:9", gjson.GetBytes(upstream.requestBodies[0], "request.generationConfig.imageConfig.aspectRatio").String())
				require.Contains(t, recorder.Body.String(), `"type":"test_complete"`)
			})
		}
	}
}

func TestAccountTestServiceGeminiImageAttachmentsReachUpstream(t *testing.T) {
	const model = "gemini-2.5-flash-image"
	const pngURL = "data:image/png;base64,YQ=="
	const webpURL = "data:image/webp;base64,Yg=="
	const pngPart = `{"inlineData":{"mimeType":"image/png","data":"YQ=="}}`
	const webpPart = `{"inlineData":{"mimeType":"image/webp","data":"Yg=="}}`
	files := []AccountTestTextFile{
		accountAttachmentText("说明.md", accountTextTestDocument),
		accountAttachmentText("empty.txt", " \t"),
	}
	const documentSuffix = "\n\n--- 说明.md ---\n" + accountTextTestDocument + "\n\n--- empty.txt ---\n \t"
	for _, route := range []struct {
		platform, accountType, authHeader, authValue string
		wrapped                                      bool
	}{
		{PlatformGemini, AccountTypeAPIKey, "x-goog-api-key", "test-key", false},
		{PlatformGemini, AccountTypeServiceAccount, "Authorization", "Bearer cached-test-token", false},
		{PlatformAntigravity, AccountTypeAPIKey, "x-goog-api-key", "test-key", false},
		{PlatformAntigravity, AccountTypeOAuth, "Authorization", "Bearer test-token", true},
		{PlatformAntigravity, AccountTypeUpstream, "Authorization", "Bearer test-key", true},
	} {
		for _, tc := range []struct {
			name, requested, prompt, wantText, wantError string
			opts                                         AccountTestOptions
			wantImages                                   []string
		}{
			{name: "default", requested: model, wantText: defaultGeminiImageTestPrompt},
			{name: "image_only", requested: model, prompt: " \n ", opts: AccountTestOptions{ImageDataURL: pngURL}, wantText: defaultGeminiImageTestPrompt, wantImages: []string{pngPart}},
			{name: "text_only_alias", requested: "image-alias", opts: AccountTestOptions{TextFiles: files}, wantText: defaultGeminiImageTestPrompt + documentSuffix},
			{name: "mixed_direct", requested: model, prompt: accountTextTestPrompt, opts: AccountTestOptions{ImageDataURLs: []string{webpURL, pngURL}, TextFiles: files}, wantText: accountTextTestPrompt + documentSuffix, wantImages: []string{webpPart, pngPart}},
			{name: "mixed_alias", requested: "image-alias", prompt: accountTextTestPrompt, opts: AccountTestOptions{ImageDataURL: pngURL, ImageDataURLs: []string{webpURL, pngURL}, TextFiles: files}, wantText: accountTextTestPrompt + documentSuffix, wantImages: []string{webpPart, pngPart}},
			{name: "invalid_image", requested: model, opts: AccountTestOptions{ImageDataURL: "data:text/plain;base64,YQ=="}, wantError: "reference image must use"},
			{name: "invalid_text_alias", requested: "image-alias", opts: AccountTestOptions{ImageDataURL: pngURL, TextFiles: []AccountTestTextFile{accountAttachmentText("file.txt", "%PDF-1.7\n")}}, wantError: "binary"},
		} {
			t.Run(route.platform+"/"+route.accountType+"/"+tc.name, func(t *testing.T) {
				account := &Account{ID: 1, Platform: route.platform, Type: route.accountType, Concurrency: 1, Credentials: map[string]any{
					"api_key": "test-key", "access_token": "test-token", "project_id": "test-project", "region": "us-central1",
					"model_mapping":        map[string]any{model: model, "image-alias": model},
					"service_account_json": map[string]any{"type": "service_account", "project_id": "test-project", "private_key": "cached-token-needs-no-real-key", "client_email": "test@test-project.iam.gserviceaccount.com"},
				}}
				response := `{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":"QUJD"}}]},"finishReason":"STOP"}]}`
				if route.wrapped {
					response = `{"response":` + response + `}`
				}
				upstream := &queuedHTTPUpstreamStub{
					responses: []*http.Response{accountTestImageModeResponse("text/event-stream", "data: "+response+"\n\n")},
					onCall: func(req *http.Request, _ *queuedHTTPUpstreamStub) {
						require.Equal(t, route.authValue, req.Header.Get(route.authHeader))
						if route.wrapped {
							require.Equal(t, "/v1internal:streamGenerateContent", req.URL.Path)
						} else {
							require.Contains(t, req.URL.Path, "/models/"+model+":streamGenerateContent")
						}
					},
				}
				svc := &AccountTestService{
					accountRepo: &mockAccountRepoForGemini{accountsByID: map[int64]*Account{1: account}}, httpUpstream: upstream, cfg: &config.Config{},
					geminiTokenProvider:       &GeminiTokenProvider{tokenCache: &fakeGeminiTokenCache{token: "cached-test-token"}},
					antigravityGatewayService: &AntigravityGatewayService{tokenProvider: &AntigravityTokenProvider{}, httpUpstream: upstream},
				}
				c, recorder := newTestContext()
				err := svc.TestAccountConnection(c, account.ID, tc.requested, tc.prompt, "", tc.opts)
				if tc.wantError != "" {
					require.ErrorContains(t, err, tc.wantError)
					require.Zero(t, upstream.callCount)
					return
				}
				require.NoError(t, err)
				require.Equal(t, 1, upstream.callCount)
				request := gjson.ParseBytes(upstream.requestBodies[0])
				if route.wrapped {
					require.Equal(t, model, request.Get("model").String())
					require.Equal(t, "test-project", request.Get("project").String())
					request = request.Get("request")
					require.NotEmpty(t, request.Get("systemInstruction.parts.0.text").String())
					require.NotContains(t, request.Get("systemInstruction.parts.0.text").String(), "说明.md")
				} else {
					require.False(t, request.Get("systemInstruction").Exists())
				}
				require.Equal(t, "user", request.Get("contents.0.role").String())
				parts := request.Get("contents.0.parts").Array()
				require.Len(t, parts, 1+len(tc.wantImages))
				wantTextPart, err := json.Marshal(map[string]string{"text": tc.wantText})
				require.NoError(t, err)
				require.JSONEq(t, string(wantTextPart), parts[0].Raw)
				for index, image := range tc.wantImages {
					require.JSONEq(t, image, parts[index+1].Raw)
				}
				require.JSONEq(t, `["TEXT","IMAGE"]`, request.Get("generationConfig.responseModalities").Raw)
				require.JSONEq(t, `{"aspectRatio":"1:1"}`, request.Get("generationConfig.imageConfig").Raw)
				require.Contains(t, recorder.Body.String(), `"image_url":"data:image/png;base64,QUJD"`)
				require.Contains(t, recorder.Body.String(), `"type":"test_complete"`)
			})
		}
	}
}

func TestAccountTestServiceGeminiReferenceOptions(t *testing.T) {
	for _, platform := range []string{PlatformGemini, PlatformAntigravity} {
		for _, imageURL := range []string{"", "data:image/png;base64,YQ==", "data:text/plain;base64,YQ=="} {
			t.Run(platform+imageURL, func(t *testing.T) {
				account := &Account{ID: 1, Platform: platform, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "test-key"}}
				repo := &mockAccountRepoForGemini{accountsByID: map[int64]*Account{1: account}}
				upstream := &accountTestImageModeUpstream{responses: []*http.Response{accountTestImageModeResponse("text/event-stream", "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"ok\"}]}}]}\n\ndata: [DONE]\n\n")}}
				svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: &config.Config{}}
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest("POST", "/test", nil)
				err := svc.TestAccountConnection(c, 1, "gemini-2.5-flash-image", "edit", "", AccountTestOptions{ImageDataURL: imageURL})
				if strings.Contains(imageURL, "text/plain") {
					require.Error(t, err)
					require.Empty(t, upstream.requests)
					return
				}
				require.NoError(t, err)
				require.Len(t, upstream.bodies, 1)
				parts := gjson.GetBytes(upstream.bodies[0], "contents.0.parts")
				require.Equal(t, "edit", parts.Get("0.text").String())
				if imageURL == "" {
					require.Len(t, parts.Array(), 1)
				} else {
					require.Equal(t, "image/png", parts.Get("1.inlineData.mimeType").String())
					require.Equal(t, "YQ==", parts.Get("1.inlineData.data").String())
				}
			})
		}
	}
}

func TestAccountTestServiceGeminiReferenceAuthenticationRoutes(t *testing.T) {
	for _, tc := range []struct {
		name, accountType, project, host, path, partsPath string
	}{
		{"oauth studio", AccountTypeOAuth, "", "generativelanguage.googleapis.com", "/v1beta/models/gemini-2.5-flash-image:streamGenerateContent", "contents.0.parts"},
		{"oauth code assist", AccountTypeOAuth, "test-project", "cloudcode-pa.googleapis.com", "/v1internal:streamGenerateContent", "request.contents.0.parts"},
		{"service account vertex", AccountTypeServiceAccount, "test-project", "us-central1-aiplatform.googleapis.com", "/v1/projects/test-project/locations/us-central1/publishers/google/models/gemini-2.5-flash-image:streamGenerateContent", "contents.0.parts"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := &Account{ID: 1, Platform: PlatformGemini, Type: tc.accountType, Credentials: map[string]any{
				"project_id": tc.project, "region": "us-central1", "api_key": "must-not-use",
				"service_account_json": map[string]any{"type": "service_account", "project_id": "test-project", "private_key": "cached-token-needs-no-real-key", "client_email": "test@test-project.iam.gserviceaccount.com"},
			}}
			upstream := &accountTestImageModeUpstream{responses: []*http.Response{accountTestImageModeResponse("text/event-stream", "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"ok\"}]}}]}\n\ndata: [DONE]\n\n")}}
			svc := &AccountTestService{accountRepo: &mockAccountRepoForGemini{accountsByID: map[int64]*Account{1: account}}, httpUpstream: upstream, cfg: &config.Config{}, geminiTokenProvider: &GeminiTokenProvider{tokenCache: &fakeGeminiTokenCache{token: "cached-test-token"}}}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/test", nil)
			require.NoError(t, svc.TestAccountConnection(c, 1, "gemini-2.5-flash-image", " \n ", "", AccountTestOptions{
				ImageDataURLs: []string{"data:image/png;base64,YQ==", "data:image/webp;base64,Yg=="},
				TextFiles:     []AccountTestTextFile{accountAttachmentText("说明.md", accountTextTestDocument)},
			}))
			require.Len(t, upstream.requests, 1)
			req := upstream.requests[0]
			require.Equal(t, tc.host, req.URL.Host)
			require.Equal(t, tc.path, req.URL.Path)
			require.Equal(t, "Bearer cached-test-token", req.Header.Get("Authorization"))
			require.Empty(t, req.Header.Get("x-goog-api-key"))
			require.Empty(t, req.URL.Query().Get("key"))
			parts := gjson.GetBytes(upstream.bodies[0], tc.partsPath).Array()
			require.Len(t, parts, 3)
			require.Equal(t, defaultGeminiImageTestPrompt+"\n\n--- 说明.md ---\n"+accountTextTestDocument, parts[0].Get("text").String())
			require.JSONEq(t, `{"inlineData":{"mimeType":"image/png","data":"YQ=="}}`, parts[1].Raw)
			require.JSONEq(t, `{"inlineData":{"mimeType":"image/webp","data":"Yg=="}}`, parts[2].Raw)
			if tc.name == "oauth code assist" {
				require.Equal(t, tc.project, gjson.GetBytes(upstream.bodies[0], "project").String())
				require.Equal(t, "gemini-2.5-flash-image", gjson.GetBytes(upstream.bodies[0], "model").String())
			}
		})
	}
}

func TestAccountTestGeminiPayload_ImageModel(t *testing.T) {
	t.Parallel()

	payload, err := accountTestGeminiPayload("gemini-2.5-flash-image", "draw a tiny robot", AccountTestOptions{})
	require.NoError(t, err)

	var parsed struct {
		Contents []struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"contents"`
		GenerationConfig struct {
			ResponseModalities []string `json:"responseModalities"`
			ImageConfig        struct {
				AspectRatio string `json:"aspectRatio"`
			} `json:"imageConfig"`
		} `json:"generationConfig"`
	}

	require.NoError(t, json.Unmarshal(payload, &parsed))
	require.Len(t, parsed.Contents, 1)
	require.Len(t, parsed.Contents[0].Parts, 1)
	require.Equal(t, "draw a tiny robot", parsed.Contents[0].Parts[0].Text)
	require.Equal(t, []string{"TEXT", "IMAGE"}, parsed.GenerationConfig.ResponseModalities)
	require.Equal(t, "1:1", parsed.GenerationConfig.ImageConfig.AspectRatio)
	require.False(t, gjson.GetBytes(payload, "generationConfig.imageConfig.imageSize").Exists())
}

func TestProcessGeminiStream_EmitsImageEvent(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)

	ctx, recorder := newTestContext()
	svc := &AccountTestService{}

	stream := strings.NewReader("data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"ok\"},{\"inlineData\":{\"mimeType\":\"image/png\",\"data\":\"QUJD\"}}]}}]}\n\ndata: [DONE]\n\n")

	err := svc.processGeminiStream(ctx, stream)
	require.NoError(t, err)

	body := recorder.Body.String()
	require.Contains(t, body, "\"type\":\"content\"")
	require.Contains(t, body, "\"text\":\"ok\"")
	require.Contains(t, body, "\"type\":\"image\"")
	require.Contains(t, body, "\"image_url\":\"data:image/png;base64,QUJD\"")
	require.Contains(t, body, "\"mime_type\":\"image/png\"")
}

func TestGeminiDefaultTestModel(t *testing.T) {
	t.Parallel()

	googleOne := &Account{Platform: PlatformGemini, Type: AccountTypeOAuth, Credentials: map[string]any{"oauth_type": "google_one"}}
	require.Equal(t, geminicli.GoogleOneModels[0].ID, geminiDefaultTestModel(googleOne))
	require.Contains(t, googleOne.GetModelMapping(), geminiDefaultTestModel(googleOne))

	apiKey := &Account{Platform: PlatformGemini, Type: AccountTypeAPIKey}
	require.Equal(t, geminicli.DefaultTestModel, geminiDefaultTestModel(apiKey))
}
