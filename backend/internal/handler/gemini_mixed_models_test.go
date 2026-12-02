package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/gemini"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGeminiNativeModelsDiscoveryPreservesExplicitModelsAndNativeSource(t *testing.T) {
	account := service.Account{ID: 1, Platform: service.PlatformAntigravity, Extra: map[string]any{"mixed_scheduling": true}, Credentials: map[string]any{"model_mapping": map[string]any{"company-*": "gemini-3-flash", "hidden": "gemini-3-flash"}}}
	settings := googleDiscoverySettingsForTest(t, "company-visible", "unsupported")
	f := newGeminiDeclaredModelsFixture(t, []service.Account{account})
	f.handler.settingService = settings
	require.Equal(t, []string{"models/company-visible", "models/hidden"}, f.list(service.GroupModelAllowlist{}))
	require.Equal(t, http.StatusOK, f.get("hidden").Code)
	ids := []string{"unsupported"}
	_, err := settings.UpdateGoogleSettings(context.Background(), &service.GoogleSettingsPatch{AntigravityModelIDs: &ids})
	require.NoError(t, err)
	require.Equal(t, []string{"models/hidden"}, f.list(service.GroupModelAllowlist{}))
	require.Equal(t, http.StatusOK, f.get("hidden").Code)
	native := service.Account{ID: 2, Platform: service.PlatformGemini, Type: service.AccountTypeAPIKey, Credentials: map[string]any{"model_mapping": map[string]any{"hidden": "gemini-3-flash"}}}
	mixed := newGeminiDeclaredModelsFixture(t, []service.Account{account, native})
	mixed.handler.settingService = settings
	require.Equal(t, []string{"models/hidden"}, mixed.list(service.GroupModelAllowlist{}))
}

func TestGeminiNativeModelsDiscoveryEmptyPreservesExplicitCompositeAlias(t *testing.T) {
	group := &service.Group{ID: 47, Platform: service.PlatformComposite, Status: service.StatusActive}
	repo := &geminiAllowlistAccountRepoStub{gatewayModelsAccountRepoStub: gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{group.ID: {{ID: 1, Platform: service.PlatformAntigravity, Extra: map[string]any{"mixed_scheduling": true}, Credentials: map[string]any{"model_mapping": map[string]any{"hidden": "gemini-3-flash"}}}}}}}
	h := &GatewayHandler{settingService: googleDiscoverySettingsForTest(t, "unsupported"), geminiCompatService: service.NewGeminiMessagesCompatService(repo, nil, nil, nil, nil, nil, nil, nil, nil, nil)}
	routes := &gatewayModelsRouteRepoStub{routes: []service.CompositeModelRoute{{PublicModel: "public-route", MatchType: service.CompositeRouteMatchExact, TargetPlatform: service.PlatformAntigravity, UpstreamModel: "gemini-3-flash", Endpoint: service.CompositeRouteEndpointGemini, Enabled: true}}}
	c, rec := geminiCandidateModelsContext(&service.APIKey{GroupID: &group.ID, Group: group}, []*service.APIKeyGroupSelection{{Group: group}}, "")
	c.Request = c.Request.WithContext(service.WithResolvedTargetPlatform(c.Request.Context(), service.PlatformAntigravity))
	c.Set(middleware.BillingGroupCompositeResolverKey, service.NewCompositeRouteResolver(routes))
	h.GeminiV1BetaListModels(c)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var got gemini.ModelsListResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Len(t, got.Models, 1)
	require.Equal(t, "models/public-route", got.Models[0].Name)
}

func TestGeminiNativeModelsDiscoveryPathIDsAreProtocolSpecific(t *testing.T) {
	ids := []string{"gemini-ok_1.0", "custom/model:preview", "models/gemini-3-flash", "custom:preview", "自定义", strings.Repeat("a", 129)}
	mapping := make(map[string]any, len(ids))
	for _, id := range ids {
		mapping[id] = "gemini-3-flash"
	}
	f := newGeminiDeclaredModelsFixture(t, []service.Account{{ID: 1, Platform: service.PlatformAntigravity, Extra: map[string]any{"mixed_scheduling": true}, Credentials: map[string]any{"model_mapping": mapping}}})
	f.handler.settingService = googleDiscoverySettingsForTest(t, ids...)
	require.Equal(t, []string{"models/gemini-ok_1.0"}, f.list(service.GroupModelAllowlist{}))
}

func TestGeminiNativeModelsDiscoveryPermissionsKeepSourceOwnership(t *testing.T) {
	const visible = "claude-opus-4-6"
	for _, allowed := range []string{visible + "-thinking", strings.ToUpper(visible)} {
		for _, nativeContribution := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/native=%t", allowed, nativeContribution), func(t *testing.T) {
				nativeID := "native-only"
				if nativeContribution {
					nativeID = visible
				}
				f := newGeminiDeclaredModelsFixture(t, []service.Account{
					{ID: 1, Platform: service.PlatformAntigravity, Extra: map[string]any{"mixed_scheduling": true}, Credentials: map[string]any{"model_mapping": map[string]any{visible: "gemini-3-flash"}}},
					{ID: 2, Platform: service.PlatformGemini, Type: service.AccountTypeAPIKey, Credentials: map[string]any{"model_mapping": map[string]any{nativeID: "gemini-3-flash"}}},
				})
				f.handler.settingService = googleDiscoverySettingsForTest(t, visible)
				models := f.list(service.GroupModelAllowlist{Enabled: true, Models: []string{allowed}})
				if nativeContribution {
					require.Equal(t, []string{"models/" + allowed}, models)
				} else if allowed == strings.ToUpper(visible) {
					require.Equal(t, []string{"models/" + visible}, models)
				} else {
					require.Empty(t, models)
				}
			})
		}
	}
}

func TestGeminiNativeModelsDiscoveryKeepsAllowedThinkingSourceName(t *testing.T) {
	const visible = "claude-opus-4-6-thinking"
	for _, mode := range []string{"AG-only", "declared", "native-upstream", "scope-fallback"} {
		t.Run(mode, func(t *testing.T) {
			accounts := []service.Account{{ID: 1, Platform: service.PlatformAntigravity, Extra: map[string]any{"mixed_scheduling": true}, Credentials: map[string]any{"model_mapping": map[string]any{visible: "gemini-3-flash"}}}}
			if mode != "AG-only" {
				native := service.Account{ID: 2, Platform: service.PlatformGemini, Type: service.AccountTypeAPIKey, Credentials: map[string]any{"api_key": "test"}}
				if mode == "declared" {
					native.Credentials["model_mapping"] = map[string]any{"native-only": "gemini-3-flash"}
				}
				accounts = append(accounts, native)
			}
			f := newGeminiDeclaredModelsFixture(t, accounts)
			f.handler.settingService = googleDiscoverySettingsForTest(t, visible)
			if mode == "native-upstream" || mode == "scope-fallback" {
				upstream := &geminiMixedModelsUpstream{status: http.StatusOK, body: `{"models":[{"name":"models/native-only"}]}`}
				if mode == "scope-fallback" {
					upstream.status = http.StatusForbidden
					upstream.body = `{"error":"insufficient authentication scopes"}`
				}
				repo := &geminiAllowlistAccountRepoStub{gatewayModelsAccountRepoStub: gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{f.groupID: accounts}}}
				f.handler.geminiCompatService = service.NewGeminiMessagesCompatService(repo, nil, nil, nil, nil, nil, upstream, nil, &config.Config{}, nil)
			}
			require.Equal(t, []string{"models/" + visible}, f.list(service.GroupModelAllowlist{Enabled: true, Models: []string{"claude-opus-4-6"}}))
		})
	}
}

func TestGeminiNativeModelsUsesAccountMappings(t *testing.T) {
	for _, tt := range []struct {
		name                     string
		forced, mixed, allowlist bool
		status                   int
	}{
		{"mixed", false, true, false, 200},
		{"mixed allowlist", false, true, true, 200},
		{"disabled mixed", false, false, false, 503},
		{"forced without mixed opt-in", true, false, false, 200},
		{"forced allowlist", true, false, true, 200},
	} {
		t.Run(tt.name, func(t *testing.T) {
			groupID := int64(45)
			repo := &geminiAllowlistAccountRepoStub{gatewayModelsAccountRepoStub: gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{
				groupID: {{ID: 1, Platform: service.PlatformAntigravity,
					Extra:       map[string]any{"mixed_scheduling": tt.mixed},
					Credentials: map[string]any{"model_mapping": map[string]any{"gemini-synced-custom": "gemini-3.8-flash-high", "claude-custom": "claude-sonnet-4-6"}}}},
			}}}
			h := &GatewayHandler{settingService: googleDiscoverySettingsForTest(t, mergeModelIDs(defaultModelIDsForPlatform(service.PlatformAntigravity), []string{"gemini-synced-custom"})...), geminiCompatService: service.NewGeminiMessagesCompatService(repo, nil, nil, nil, nil, nil, nil, nil, nil, nil)}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodGet, "/v1beta/models", nil)
			c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{GroupID: &groupID, Group: &service.Group{ID: groupID, Platform: service.PlatformGemini,
				ModelAllowlist: service.GroupModelAllowlist{Enabled: tt.allowlist, Models: []string{"gemini-synced-custom"}},
			}})
			if tt.forced {
				c.Set(string(middleware.ContextKeyForcePlatform), service.PlatformAntigravity)
			}
			h.GeminiV1BetaListModels(c)
			require.Equal(t, tt.status, rec.Code, rec.Body.String())
			if tt.status != 200 {
				return
			}
			var got gemini.ModelsListResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			names := []string{}
			for _, model := range got.Models {
				names = append(names, model.Name)
				require.Contains(t, model.SupportedGenerationMethods, "generateContent")
			}
			require.Contains(t, names, "models/gemini-synced-custom")
			require.NotContains(t, names, "models/claude-custom")
			require.NotContains(t, names, "models/gemini-2.0-flash")
			if tt.allowlist {
				require.Equal(t, []string{"models/gemini-synced-custom"}, names)
			}
		})
	}
}

func TestAppendUpstreamGeminiModelsPreservesMetadata(t *testing.T) {
	body := []byte(`{"models":[{"name":"models/gemini-native","inputTokenLimit":123,"custom":{"a":true}}],"nextPageToken":"next","other":42}`)
	extra := []gemini.Model{gemini.FallbackModel("gemini-native"), gemini.FallbackModel("gemini-synced-custom"), gemini.FallbackModel("gemini-synced-custom")}
	merged, ok := appendUpstreamGeminiModels(body, extra)
	require.True(t, ok)
	require.JSONEq(t, `{"models":[{"name":"models/gemini-native","inputTokenLimit":123,"custom":{"a":true}},{"name":"models/gemini-synced-custom","supportedGenerationMethods":["generateContent","streamGenerateContent"]}],"nextPageToken":"next","other":42}`, string(merged))
	filtered, dropped, ok := filterUpstreamGeminiModelsBody(merged, service.GroupModelAllowlist{Enabled: true, Models: []string{"gemini-synced-*"}})
	require.True(t, ok)
	require.True(t, dropped)
	require.NotContains(t, string(filtered), "gemini-native")
	require.Contains(t, string(filtered), "gemini-synced-custom")
	for _, invalid := range []string{`null`, `not-json`, `{"error":"bad"}`, `{"models":{}}`} {
		got, ok := appendUpstreamGeminiModels([]byte(invalid), extra)
		require.False(t, ok)
		require.Equal(t, invalid, string(got))
	}
}

// Exercise the real handler's native-upstream branch, including scope fallback.
type geminiMixedModelsUpstream struct {
	service.HTTPUpstream
	status int
	body   string
}

func (u *geminiMixedModelsUpstream) Do(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	return &http.Response{StatusCode: u.status, Header: http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {"native-id"}}, Body: io.NopCloser(strings.NewReader(u.body))}, nil
}
func TestGeminiNativeModelsMergesNativeUpstream(t *testing.T) {
	for _, tt := range []struct {
		name           string
		status         int
		body           string
		expectedNative string
	}{
		{"native", 200, `{"models":[{"name":"models/gemini-native","inputTokenLimit":123}],"nextPageToken":"next"}`, "models/gemini-native"},
		{"scope fallback", 403, `{"error":"insufficient authentication scopes"}`, "models/gemini-3.5-flash"},
		{"upstream error", 429, `{"error":"rate limited"}`, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			id := int64(46)
			repo := &geminiAllowlistAccountRepoStub{gatewayModelsAccountRepoStub: gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{id: {
				{ID: 1, Platform: service.PlatformGemini, Type: service.AccountTypeAPIKey, Credentials: map[string]any{"api_key": "test"}},
				{ID: 2, Platform: service.PlatformAntigravity, Extra: map[string]any{"mixed_scheduling": true}, Credentials: map[string]any{"model_mapping": map[string]any{"gemini-synced-custom": "gemini-3.8-flash-high"}}},
			}}}}
			upstream := &geminiMixedModelsUpstream{status: tt.status, body: tt.body}
			h := &GatewayHandler{settingService: googleDiscoverySettingsForTest(t, mergeModelIDs(defaultModelIDsForPlatform(service.PlatformAntigravity), []string{"gemini-synced-custom"})...), geminiCompatService: service.NewGeminiMessagesCompatService(repo, nil, nil, nil, nil, nil, upstream, nil, &config.Config{}, nil)}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodGet, "/v1beta/models", nil)
			c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{GroupID: &id, Group: &service.Group{ID: id, Platform: service.PlatformGemini}})
			h.GeminiV1BetaListModels(c)
			if tt.status == 429 {
				require.Equal(t, 429, rec.Code)
				require.JSONEq(t, tt.body, rec.Body.String())
				return
			}
			require.Equal(t, 200, rec.Code, rec.Body.String())
			require.Contains(t, rec.Body.String(), tt.expectedNative)
			require.Contains(t, rec.Body.String(), "models/gemini-synced-custom")
			if tt.status == 200 {
				require.Contains(t, rec.Body.String(), `"inputTokenLimit":123`)
				require.Contains(t, rec.Body.String(), `"nextPageToken":"next"`)
				require.Equal(t, "native-id", rec.Header().Get("X-Request-Id"))
			}
		})
	}
}

type geminiModelsUpstreamCounter struct {
	service.HTTPUpstream
	calls int
}

func (u *geminiModelsUpstreamCounter) Do(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	u.calls++
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"models":[{"name":"gemini-4-argon-high"}]}`))}, nil
}

type geminiDeclaredModelsFixture struct {
	t        *testing.T
	groupID  int64
	handler  *GatewayHandler
	upstream *geminiModelsUpstreamCounter
}

func newGeminiDeclaredModelsFixture(t *testing.T, accounts []service.Account) *geminiDeclaredModelsFixture {
	groupID := int64(47)
	repo := &geminiAllowlistAccountRepoStub{gatewayModelsAccountRepoStub: gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{groupID: accounts}}}
	upstream := &geminiModelsUpstreamCounter{}
	return &geminiDeclaredModelsFixture{
		t:        t,
		groupID:  groupID,
		handler:  &GatewayHandler{settingService: googleDiscoverySettingsForTest(t, mergeModelIDs(defaultModelIDsForPlatform(service.PlatformAntigravity), []string{"gemini-synced-custom"})...), geminiCompatService: service.NewGeminiMessagesCompatService(repo, nil, nil, nil, nil, nil, upstream, nil, &config.Config{}, nil)},
		upstream: upstream,
	}
}

func (f *geminiDeclaredModelsFixture) context(path, model string, allowlist service.GroupModelAllowlist) (*gin.Context, *httptest.ResponseRecorder) {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, path, nil)
	if model != "" {
		c.Params = gin.Params{{Key: "model", Value: model}}
	}
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{GroupID: &f.groupID, Group: &service.Group{ID: f.groupID, Platform: service.PlatformGemini, ModelAllowlist: allowlist}})
	return c, rec
}

func (f *geminiDeclaredModelsFixture) list(allowlist service.GroupModelAllowlist) []string {
	c, rec := f.context("/v1beta/models", "", allowlist)
	f.handler.GeminiV1BetaListModels(c)
	require.Equal(f.t, http.StatusOK, rec.Code, rec.Body.String())
	var got gemini.ModelsListResponse
	require.NoError(f.t, json.Unmarshal(rec.Body.Bytes(), &got))
	names := []string{}
	for _, model := range got.Models {
		names = append(names, model.Name)
	}
	return names
}

func (f *geminiDeclaredModelsFixture) get(model string) *httptest.ResponseRecorder {
	c, rec := f.context("/v1beta/models/"+model, model, service.GroupModelAllowlist{})
	f.handler.GeminiV1BetaGetModel(c)
	return rec
}

// 分组内 Gemini 账号都声明了 model_mapping 时，列表与详情都按声明的模型应答，不透传选中账号的上游列表。
func TestGeminiNativeModelsUsesDeclaredMappings(t *testing.T) {
	f := newGeminiDeclaredModelsFixture(t, []service.Account{
		{ID: 1, Platform: service.PlatformGemini, Type: service.AccountTypeAPIKey, Priority: 10, Credentials: map[string]any{"api_key": "a", "model_mapping": map[string]any{"gemini-4-argon": "gemini-4-argon"}}},
		{ID: 2, Platform: service.PlatformGemini, Type: service.AccountTypeAPIKey, Priority: 11, Credentials: map[string]any{"api_key": "b", "model_mapping": map[string]any{"gemini-2.5-flash": "gemini-2.5-flash", "gemini-3.1-pro-preview": "gemini-3.1-pro-preview", "gemini-3.8-*": "gemini-3.8-flash"}}},
		{ID: 3, Platform: service.PlatformAntigravity, Extra: map[string]any{"mixed_scheduling": true}, Credentials: map[string]any{"model_mapping": map[string]any{"gemini-synced-custom": "gemini-3.8-flash-high"}}},
	})

	names := f.list(service.GroupModelAllowlist{})
	require.Subset(t, names, []string{"models/gemini-2.5-flash", "models/gemini-3.1-pro-preview", "models/gemini-3.8-*", "models/gemini-4-argon", "models/gemini-synced-custom"})
	require.NotContains(t, names, "models/gemini-4-argon-high")

	// 白名单与 /v1/models 同口径：通配符映射键展开为白名单中的具体模型。
	require.Equal(t, []string{"models/gemini-2.5-flash", "models/gemini-3.8-flash", "models/gemini-synced-custom"},
		f.list(service.GroupModelAllowlist{Enabled: true, Models: []string{"gemini-2.5-flash", "gemini-3.8-flash", "gemini-synced-custom"}}))

	for model, status := range map[string]int{
		"gemini-4-argon":                     http.StatusOK,
		"gemini-3.8-flash":                   http.StatusOK,
		"gemini-3.1-pro-preview-customtools": http.StatusOK,
		"gemini-synced-custom":               http.StatusOK,
		"gemini-4-argon-high":                http.StatusNotFound,
	} {
		rec := f.get(model)
		require.Equal(t, status, rec.Code, model+": "+rec.Body.String())
		if status == http.StatusOK {
			require.JSONEq(t, `{"name":"models/`+model+`","supportedGenerationMethods":["generateContent","streamGenerateContent"]}`, rec.Body.String())
		} else {
			require.Contains(t, rec.Body.String(), "models/"+model+" is not found")
		}
	}
	require.Zero(t, f.upstream.calls)
}

// 分组内有 Gemini 账号未配置映射（接受任意模型）时，模型接口仍由选中账号的上游应答。
func TestGeminiNativeModelsUnmappedAccountKeepsUpstream(t *testing.T) {
	f := newGeminiDeclaredModelsFixture(t, []service.Account{
		{ID: 1, Platform: service.PlatformGemini, Type: service.AccountTypeAPIKey, Priority: 10, Credentials: map[string]any{"api_key": "a", "model_mapping": map[string]any{"gemini-4-argon": "gemini-4-argon"}}},
		{ID: 2, Platform: service.PlatformGemini, Type: service.AccountTypeAPIKey, Priority: 11, Credentials: map[string]any{"api_key": "b"}},
	})

	require.Equal(t, []string{"gemini-4-argon-high"}, f.list(service.GroupModelAllowlist{}))
	rec := f.get("gemini-2.5-pro")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, 2, f.upstream.calls)
}

func geminiCandidateModelsContext(key *service.APIKey, candidates []*service.APIKeyGroupSelection, model string) (*gin.Context, *httptest.ResponseRecorder) {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	path := "/v1beta/models"
	if model != "" {
		path += "/" + model
		c.Params = gin.Params{{Key: "model", Value: model}}
	}
	c.Request = httptest.NewRequest(http.MethodGet, path, nil)
	c.Set(string(middleware.ContextKeyAPIKey), key)
	c.Set(string(middleware.ContextKeyBillingGroupCandidates), candidates)
	return c, rec
}

func TestGeminiNativeModelsMergesAuthorizedBillingGroups(t *testing.T) {
	first := &service.Group{ID: 71, Platform: service.PlatformGemini, Status: service.StatusActive,
		ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{"model-a", "shared"}}}
	second := &service.Group{ID: 72, Platform: service.PlatformGemini, Status: service.StatusActive,
		ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{"model-b", "shared", "gemini-3.8-pro"}}}
	composite := &service.Group{ID: 73, Platform: service.PlatformComposite, Status: service.StatusActive}
	incompatible := &service.Group{ID: 74, Platform: service.PlatformOpenAI, Status: service.StatusActive}
	disabled := &service.Group{ID: 75, Platform: service.PlatformGemini, Status: service.StatusDisabled}
	unauthorized := &service.Group{ID: 76, Platform: service.PlatformGemini, Status: service.StatusActive}
	repo := &geminiAllowlistAccountRepoStub{gatewayModelsAccountRepoStub: gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{
		first.ID:        {{ID: 1, Platform: service.PlatformGemini, Credentials: map[string]any{"model_mapping": map[string]any{"model-a": "model-a", "model-b": "model-b", "shared": "shared"}}}},
		second.ID:       {{ID: 2, Platform: service.PlatformGemini, Credentials: map[string]any{"model_mapping": map[string]any{"model-b": "model-b", "shared": "shared", "gemini-3.8-*": "gemini-3.8-flash"}}}},
		composite.ID:    {{ID: 3, Platform: service.PlatformGemini, Credentials: map[string]any{"model_mapping": map[string]any{"gemini-composite": "gemini-composite"}}}},
		incompatible.ID: {{ID: 4, Platform: service.PlatformGemini, Credentials: map[string]any{"model_mapping": map[string]any{"incompatible-only": "incompatible-only"}}}},
		disabled.ID:     {{ID: 5, Platform: service.PlatformGemini, Credentials: map[string]any{"model_mapping": map[string]any{"disabled-only": "disabled-only"}}}},
		unauthorized.ID: {{ID: 6, Platform: service.PlatformGemini, Credentials: map[string]any{"model_mapping": map[string]any{"unauthorized-only": "unauthorized-only"}}}},
	}}}
	h := &GatewayHandler{settingService: googleDiscoverySettingsForTest(t, mergeModelIDs(defaultModelIDsForPlatform(service.PlatformAntigravity), []string{"gemini-synced-custom"})...), geminiCompatService: service.NewGeminiMessagesCompatService(repo, nil, nil, nil, nil, nil, nil, nil, nil, nil)}
	candidates := []*service.APIKeyGroupSelection{{Group: first}, {Group: second}, {Group: first}, nil, {Group: composite}, {Group: incompatible}, {Group: disabled}}
	for _, tt := range []struct {
		name      string
		keyModels []string
		want      []string
	}{
		{"all authorized models", nil, []string{"models/model-a", "models/shared", "models/model-b", "models/gemini-3.8-pro", "models/gemini-composite"}},
		{"key exact intersection", []string{"model-b", "gemini-3.8-pro", "unauthorized-only"}, []string{"models/model-b", "models/gemini-3.8-pro"}},
		{"key cannot turn wildcard into authority", []string{"gemini-3.8-*"}, []string{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			key := &service.APIKey{GroupID: &first.ID, Group: first, GroupRoute: &service.APIKeyGroupRoute{Groups: []*service.Group{first, second, unauthorized}}}
			if tt.keyModels != nil {
				key.ModelAllowlist = &service.APIKeyModelAllowlist{Enabled: true, Models: tt.keyModels}
			}
			c, rec := geminiCandidateModelsContext(key, candidates, "")
			h.GeminiV1BetaListModels(c)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var got gemini.ModelsListResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			names := []string{}
			for _, model := range got.Models {
				names = append(names, model.Name)
			}
			require.Equal(t, tt.want, names)
			require.Same(t, first, key.Group)
			require.Equal(t, first.ID, *key.GroupID)
		})
	}
}

func TestGeminiNativeModelsRejectsMissingAuthorizedGroups(t *testing.T) {
	group := &service.Group{ID: 71, Platform: service.PlatformGemini, Status: service.StatusActive}
	for _, candidates := range [][]*service.APIKeyGroupSelection{
		{},
		{nil, {Group: &service.Group{ID: 72, Platform: service.PlatformGemini, Status: service.StatusDisabled}}},
		{{Group: &service.Group{ID: 73, Platform: service.PlatformOpenAI, Status: service.StatusActive}}},
	} {
		for _, model := range []string{"", "model-a"} {
			key := &service.APIKey{GroupID: &group.ID, Group: group, GroupRoute: &service.APIKeyGroupRoute{Groups: []*service.Group{group}}}
			c, rec := geminiCandidateModelsContext(key, candidates, model)
			h := &GatewayHandler{}
			if model == "" {
				h.GeminiV1BetaListModels(c)
			} else {
				h.GeminiV1BetaGetModel(c)
			}
			require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
			require.Contains(t, rec.Body.String(), "No available Gemini groups")
		}
	}
	// A configured route without an authentication preview is not authority.
	c, rec := geminiCandidateModelsContext(&service.APIKey{GroupID: &group.ID, Group: group, GroupRoute: &service.APIKeyGroupRoute{Groups: []*service.Group{group}}}, nil, "")
	delete(c.Keys, string(middleware.ContextKeyBillingGroupCandidates))
	(&GatewayHandler{}).GeminiV1BetaListModels(c)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
}

type geminiCandidateModelsUpstream struct {
	service.HTTPUpstream
	bodies       map[int64]string
	detailBodies map[int64]string
	statuses     map[int64]int
	calls        []int64
}

func (u *geminiCandidateModelsUpstream) Do(req *http.Request, _ string, accountID int64, _ int) (*http.Response, error) {
	u.calls = append(u.calls, accountID)
	status := u.statuses[accountID]
	if status == 0 {
		status = http.StatusOK
	}
	body := u.bodies[accountID]
	if u.detailBodies != nil && strings.Contains(req.URL.Path, "/v1beta/models/") {
		body = u.detailBodies[accountID]
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {"native-id"}, "Etag": {"upstream-etag"}, "Last-Modified": {"Wed, 21 Oct 2015 07:28:00 GMT"}, "Content-Length": {"999"}, "Content-Md5": {"upstream-md5"}, "Content-Encoding": {"identity"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestGeminiNativeModelsMergesCandidateMetadata(t *testing.T) {
	first := &service.Group{ID: 71, Platform: service.PlatformGemini, Status: service.StatusActive}
	second := &service.Group{ID: 72, Platform: service.PlatformGemini, Status: service.StatusActive}
	for _, restricted := range []bool{false, true} {
		repo := &geminiAllowlistAccountRepoStub{gatewayModelsAccountRepoStub: gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{
			first.ID:  {{ID: 1, Platform: service.PlatformGemini, Type: service.AccountTypeAPIKey, Credentials: map[string]any{"api_key": "first"}}},
			second.ID: {{ID: 2, Platform: service.PlatformGemini, Type: service.AccountTypeAPIKey, Credentials: map[string]any{"api_key": "second"}}},
		}}}
		upstream := &geminiCandidateModelsUpstream{bodies: map[int64]string{
			1: `{"models":[{"name":"models/shared","inputTokenLimit":123,"custom":{"source":"first"}},{"name":"models/model-a"}],"other":42}`,
			2: `{"models":[{"name":"shared","inputTokenLimit":456},{"name":"model-b","custom":{"source":"second"}}]}`,
		}}
		h := &GatewayHandler{settingService: googleDiscoverySettingsForTest(t, mergeModelIDs(defaultModelIDsForPlatform(service.PlatformAntigravity), []string{"gemini-synced-custom"})...), geminiCompatService: service.NewGeminiMessagesCompatService(repo, nil, nil, nil, nil, nil, upstream, nil, &config.Config{}, nil)}
		key := &service.APIKey{GroupID: &first.ID, Group: first}
		if restricted {
			key.ModelAllowlist = &service.APIKeyModelAllowlist{Enabled: true, Models: []string{"shared", "model-b"}}
		}
		c, rec := geminiCandidateModelsContext(key, []*service.APIKeyGroupSelection{{Group: first}, {Group: second}}, "")
		h.GeminiV1BetaListModels(c)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		want := `{"models":[{"name":"models/shared","inputTokenLimit":123,"custom":{"source":"first"}},{"name":"models/model-a"},{"name":"models/model-b","custom":{"source":"second"}}],"other":42}`
		if restricted {
			want = `{"models":[{"name":"models/shared","inputTokenLimit":123,"custom":{"source":"first"}},{"name":"models/model-b","custom":{"source":"second"}}],"other":42}`
		}
		require.JSONEq(t, want, rec.Body.String())
		require.Equal(t, "native-id", rec.Header().Get("X-Request-Id"))
		for _, header := range []string{"Etag", "Last-Modified", "Content-Length", "Content-Md5", "Content-Encoding"} {
			require.Empty(t, rec.Header().Get(header), header)
		}
		require.Equal(t, []int64{1, 2}, upstream.calls)

		// One source remains a transparent native catalogue, including its
		// pagination envelope and entity validators.
		upstream.bodies[1] = `{"models":[{"name":"models/shared","inputTokenLimit":123}],"nextPageToken":"first-page"}`
		c, rec = geminiCandidateModelsContext(key, []*service.APIKeyGroupSelection{{Group: first}}, "")
		h.GeminiV1BetaListModels(c)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), `"nextPageToken":"first-page"`)
		require.Equal(t, "upstream-etag", rec.Header().Get("Etag"))
	}
}

func TestGeminiNativeModelsRejectsPaginatedCandidates(t *testing.T) {
	first := &service.Group{ID: 71, Platform: service.PlatformGemini, Status: service.StatusActive}
	second := &service.Group{ID: 72, Platform: service.PlatformGemini, Status: service.StatusActive}
	for _, paginatedAccount := range []int64{1, 2} {
		repo := &geminiAllowlistAccountRepoStub{gatewayModelsAccountRepoStub: gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{
			first.ID:  {{ID: 1, Platform: service.PlatformGemini, Type: service.AccountTypeAPIKey, Credentials: map[string]any{"api_key": "first"}}},
			second.ID: {{ID: 2, Platform: service.PlatformGemini, Type: service.AccountTypeAPIKey, Credentials: map[string]any{"api_key": "second"}}},
		}}}
		upstream := &geminiCandidateModelsUpstream{bodies: map[int64]string{1: `{"models":[{"name":"models/model-a"}]}`, 2: `{"models":[{"name":"models/model-b"}]}`}}
		upstream.bodies[paginatedAccount] = `{"models":[{"name":"models/first-page-model"}],"nextPageToken":"more-models"}`
		h := &GatewayHandler{settingService: googleDiscoverySettingsForTest(t, mergeModelIDs(defaultModelIDsForPlatform(service.PlatformAntigravity), []string{"gemini-synced-custom"})...), geminiCompatService: service.NewGeminiMessagesCompatService(repo, nil, nil, nil, nil, nil, upstream, nil, &config.Config{}, nil)}
		c, rec := geminiCandidateModelsContext(&service.APIKey{GroupID: &first.ID, Group: first}, []*service.APIKeyGroupSelection{{Group: first}, {Group: second}}, "")
		h.GeminiV1BetaListModels(c)
		require.Equal(t, http.StatusBadGateway, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), "Paginated Gemini model catalogues cannot be merged")
		require.NotContains(t, rec.Body.String(), "first-page-model")
	}
}

func TestGeminiNativeModelsPreservesCandidateErrors(t *testing.T) {
	first := &service.Group{ID: 71, Platform: service.PlatformGemini, Status: service.StatusActive}
	second := &service.Group{ID: 72, Platform: service.PlatformGemini, Status: service.StatusActive}
	for _, tt := range []struct {
		name           string
		upstreamStatus int
		body           string
		noAccounts     bool
		wantStatus     int
		wantMessage    string
	}{
		{"upstream status", http.StatusTooManyRequests, `{"error":"rate limited"}`, false, http.StatusTooManyRequests, "rate limited"},
		{"malformed catalogue", http.StatusOK, `{"models":{}}`, false, http.StatusBadGateway, "Invalid model catalogue"},
		{"no accounts", 0, "", true, http.StatusServiceUnavailable, "No available Gemini accounts"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo := &geminiAllowlistAccountRepoStub{gatewayModelsAccountRepoStub: gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{
				first.ID: {{ID: 1, Platform: service.PlatformGemini, Credentials: map[string]any{"model_mapping": map[string]any{"model-a": "model-a"}}}},
			}}}
			if !tt.noAccounts {
				repo.byGroup[second.ID] = []service.Account{{ID: 2, Platform: service.PlatformGemini, Type: service.AccountTypeAPIKey, Credentials: map[string]any{"api_key": "second"}}}
			}
			upstream := &geminiCandidateModelsUpstream{bodies: map[int64]string{2: tt.body}, statuses: map[int64]int{2: tt.upstreamStatus}}
			h := &GatewayHandler{settingService: googleDiscoverySettingsForTest(t, mergeModelIDs(defaultModelIDsForPlatform(service.PlatformAntigravity), []string{"gemini-synced-custom"})...), geminiCompatService: service.NewGeminiMessagesCompatService(repo, nil, nil, nil, nil, nil, upstream, nil, &config.Config{}, nil)}
			c, rec := geminiCandidateModelsContext(&service.APIKey{GroupID: &first.ID, Group: first}, []*service.APIKeyGroupSelection{{Group: first}, {Group: second}}, "")
			h.GeminiV1BetaListModels(c)
			require.Equal(t, tt.wantStatus, rec.Code, rec.Body.String())
			require.Contains(t, rec.Body.String(), tt.wantMessage)
			require.NotContains(t, rec.Body.String(), "models/model-a")
		})
	}
}

func TestGeminiNativeModelsCandidateDetails(t *testing.T) {
	first := &service.Group{ID: 71, Platform: service.PlatformGemini, Status: service.StatusActive}
	second := &service.Group{ID: 72, Platform: service.PlatformGemini, Status: service.StatusActive}
	repo := &geminiAllowlistAccountRepoStub{gatewayModelsAccountRepoStub: gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{
		first.ID:  {{ID: 1, Platform: service.PlatformGemini, Credentials: map[string]any{"model_mapping": map[string]any{"model-a": "model-a"}}}},
		second.ID: {{ID: 2, Platform: service.PlatformGemini, Credentials: map[string]any{"model_mapping": map[string]any{"model-b": "model-b"}}}},
	}}}
	h := &GatewayHandler{settingService: googleDiscoverySettingsForTest(t, mergeModelIDs(defaultModelIDsForPlatform(service.PlatformAntigravity), []string{"gemini-synced-custom"})...), geminiCompatService: service.NewGeminiMessagesCompatService(repo, nil, nil, nil, nil, nil, nil, nil, nil, nil)}
	for _, restrictedGroup := range []bool{false, true} {
		for _, restrictedKey := range []bool{false, true} {
			first.ModelAllowlist = service.GroupModelAllowlist{Enabled: restrictedGroup, Models: []string{"model-a"}}
			key := &service.APIKey{GroupID: &first.ID, Group: first}
			if restrictedKey {
				key.ModelAllowlist = &service.APIKeyModelAllowlist{Enabled: true, Models: []string{"model-a"}}
			}
			c, rec := geminiCandidateModelsContext(key, []*service.APIKeyGroupSelection{{Group: first}, {Group: second}}, "model-b")
			h.GeminiV1BetaGetModel(c)
			if restrictedKey {
				require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
				require.Contains(t, rec.Body.String(), "not available for this API key")
			} else {
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				require.Contains(t, rec.Body.String(), `"name":"models/model-b"`)
			}
		}
	}
}

func TestGeminiNativeModelsCandidateUpstreamDetails(t *testing.T) {
	first := &service.Group{ID: 71, Platform: service.PlatformGemini, Status: service.StatusActive}
	second := &service.Group{ID: 72, Platform: service.PlatformGemini, Status: service.StatusActive}
	for _, status := range []int{http.StatusNotFound, http.StatusTooManyRequests} {
		repo := &geminiAllowlistAccountRepoStub{gatewayModelsAccountRepoStub: gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{
			first.ID:  {{ID: 1, Platform: service.PlatformGemini, Type: service.AccountTypeAPIKey, Credentials: map[string]any{"api_key": "first"}}},
			second.ID: {{ID: 2, Platform: service.PlatformGemini, Type: service.AccountTypeAPIKey, Credentials: map[string]any{"api_key": "second"}}},
		}}}
		upstream := &geminiCandidateModelsUpstream{bodies: map[int64]string{1: `{"error":"first group error"}`, 2: `{"name":"models/model-b","inputTokenLimit":123,"custom":true}`}, statuses: map[int64]int{1: status}}
		h := &GatewayHandler{settingService: googleDiscoverySettingsForTest(t, mergeModelIDs(defaultModelIDsForPlatform(service.PlatformAntigravity), []string{"gemini-synced-custom"})...), geminiCompatService: service.NewGeminiMessagesCompatService(repo, nil, nil, nil, nil, nil, upstream, nil, &config.Config{}, nil)}
		c, rec := geminiCandidateModelsContext(&service.APIKey{GroupID: &first.ID, Group: first}, []*service.APIKeyGroupSelection{{Group: first}, {Group: second}}, "model-b")
		h.GeminiV1BetaGetModel(c)
		if status == http.StatusNotFound {
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.JSONEq(t, upstream.bodies[2], rec.Body.String())
			require.Equal(t, []int64{1, 2}, upstream.calls)
		} else {
			require.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
			require.JSONEq(t, upstream.bodies[1], rec.Body.String())
			require.Equal(t, []int64{1}, upstream.calls)
		}
	}
}

func TestGeminiNativeModelsCandidateDetailsPrefersUpstreamBeforeFallback(t *testing.T) {
	const model = "gemini-3-flash"
	require.True(t, gemini.HasFallbackModel(model))
	first := &service.Group{ID: 71, Platform: service.PlatformGemini, Status: service.StatusActive}
	second := &service.Group{ID: 72, Platform: service.PlatformGemini, Status: service.StatusActive}
	for _, tt := range []struct {
		name         string
		single       bool
		secondStatus int
		wantMetadata bool
	}{
		{"second upstream", false, http.StatusOK, true},
		{"all absent fallback", false, http.StatusNotFound, false},
		{"single group fallback", true, http.StatusOK, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo := &geminiAllowlistAccountRepoStub{gatewayModelsAccountRepoStub: gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{
				first.ID:  {{ID: 1, Platform: service.PlatformGemini, Type: service.AccountTypeAPIKey, Credentials: map[string]any{"api_key": "first"}}},
				second.ID: {{ID: 2, Platform: service.PlatformGemini, Type: service.AccountTypeAPIKey, Credentials: map[string]any{"api_key": "second"}}},
			}}}
			upstream := &geminiCandidateModelsUpstream{bodies: map[int64]string{1: `{"error":"not found"}`, 2: `{"name":"models/gemini-3-flash","inputTokenLimit":123,"custom":{"source":"second"}}`}, statuses: map[int64]int{1: http.StatusNotFound, 2: tt.secondStatus}}
			h := &GatewayHandler{settingService: googleDiscoverySettingsForTest(t, mergeModelIDs(defaultModelIDsForPlatform(service.PlatformAntigravity), []string{"gemini-synced-custom"})...), geminiCompatService: service.NewGeminiMessagesCompatService(repo, nil, nil, nil, nil, nil, upstream, nil, &config.Config{}, nil)}
			candidates := []*service.APIKeyGroupSelection{{Group: first}, {Group: second}}
			if tt.single {
				candidates = candidates[:1]
			}
			c, rec := geminiCandidateModelsContext(&service.APIKey{GroupID: &first.ID, Group: first}, candidates, model)
			h.GeminiV1BetaGetModel(c)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			if tt.wantMetadata {
				require.JSONEq(t, upstream.bodies[2], rec.Body.String())
			} else {
				body, err := json.Marshal(gemini.FallbackModel(model))
				require.NoError(t, err)
				require.JSONEq(t, string(body), rec.Body.String())
			}
			if tt.single {
				require.Equal(t, []int64{1}, upstream.calls)
			} else {
				require.Equal(t, []int64{1, 2}, upstream.calls)
			}
		})
	}
}

func TestGeminiNativeModelsCompositeCandidatesResolvePublicRoutes(t *testing.T) {
	first := &service.Group{ID: 71, Platform: service.PlatformGemini, Status: service.StatusActive}
	composite := &service.Group{ID: 72, Platform: service.PlatformComposite, Status: service.StatusActive}
	routes := &gatewayModelsRouteRepoStub{routes: []service.CompositeModelRoute{
		{PublicModel: "public-alias", MatchType: service.CompositeRouteMatchExact, TargetPlatform: service.PlatformGemini, UpstreamModel: "gemini-native", Endpoint: service.CompositeRouteEndpointGemini, Enabled: true},
		{PublicModel: "gemini-routed-openai", MatchType: service.CompositeRouteMatchExact, TargetPlatform: service.PlatformOpenAI, UpstreamModel: "gpt-5", Endpoint: service.CompositeRouteEndpointGemini, Enabled: true},
		{PublicModel: "gemini-3.8-denied", MatchType: service.CompositeRouteMatchExact, TargetPlatform: service.PlatformOpenAI, UpstreamModel: "gpt-5", Endpoint: service.CompositeRouteEndpointGemini, Enabled: true},
		{PublicModel: "gemini-ag-claude", MatchType: service.CompositeRouteMatchExact, TargetPlatform: service.PlatformAntigravity, UpstreamModel: "claude-sonnet-4-6", Endpoint: service.CompositeRouteEndpointGemini, Enabled: true},
		{PublicModel: "image-alias", MatchType: service.CompositeRouteMatchExact, TargetPlatform: service.PlatformGemini, UpstreamModel: "gemini-native", Endpoint: service.CompositeRouteEndpointImages, Enabled: true},
		{PublicModel: "prefix-", MatchType: service.CompositeRouteMatchPrefix, TargetPlatform: service.PlatformGemini, UpstreamModel: "gemini-native", Endpoint: service.CompositeRouteEndpointGemini, Enabled: true},
		{PublicModel: "disabled-alias", MatchType: service.CompositeRouteMatchExact, TargetPlatform: service.PlatformGemini, UpstreamModel: "gemini-native", Endpoint: service.CompositeRouteEndpointGemini, Enabled: false},
	}}
	for _, tt := range []struct {
		name            string
		keyModels       []string
		groupRestricted bool
		want            []string
	}{
		{"compatible native and exact alias", nil, false, []string{"models/gemini-first", "models/gemini-native", "models/gemini-3.8-*", "models/public-alias"}},
		{"key alias", []string{"public-alias"}, false, []string{"models/public-alias"}},
		{"key wildcard source resolves concrete overrides", []string{"gemini-3.8-allowed", "gemini-3.8-denied"}, false, []string{"models/gemini-3.8-allowed"}},
		{"group exact alias", nil, true, []string{"models/gemini-first", "models/public-alias"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			composite.ModelAllowlist = service.GroupModelAllowlist{Enabled: tt.groupRestricted, Models: []string{"public-alias"}}
			repo := &geminiAllowlistAccountRepoStub{gatewayModelsAccountRepoStub: gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{
				first.ID:     {{ID: 1, Platform: service.PlatformGemini, Credentials: map[string]any{"model_mapping": map[string]any{"gemini-first": "gemini-first"}}}},
				composite.ID: {{ID: 2, Platform: service.PlatformGemini, Type: service.AccountTypeAPIKey, Credentials: map[string]any{"api_key": "composite"}}},
			}}}
			upstream := &geminiCandidateModelsUpstream{bodies: map[int64]string{2: `{"models":[{"name":"models/gemini-native","inputTokenLimit":123,"custom":{"source":"native"}},{"name":"models/gemini-routed-openai"},{"name":"models/unresolved-public"},{"name":"models/gemini-ag-claude"},{"name":"models/gemini-3.8-*"}]}`}, detailBodies: map[int64]string{2: `{"name":"models/gemini-native","custom":{"source":"native"}}`}}
			h := &GatewayHandler{settingService: googleDiscoverySettingsForTest(t, mergeModelIDs(defaultModelIDsForPlatform(service.PlatformAntigravity), []string{"gemini-synced-custom"})...), geminiCompatService: service.NewGeminiMessagesCompatService(repo, nil, nil, nil, nil, nil, upstream, nil, &config.Config{}, nil)}
			key := &service.APIKey{GroupID: &first.ID, Group: first}
			if tt.keyModels != nil {
				key.ModelAllowlist = &service.APIKeyModelAllowlist{Enabled: true, Models: tt.keyModels}
			}
			candidates := []*service.APIKeyGroupSelection{{Group: first}, {Group: composite}}
			c, rec := geminiCandidateModelsContext(key, candidates, "")
			c.Set(middleware.BillingGroupCompositeResolverKey, service.NewCompositeRouteResolver(routes))
			h.GeminiV1BetaListModels(c)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var got struct {
				Models []struct {
					Name   string            `json:"name"`
					Custom map[string]string `json:"custom"`
				} `json:"models"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			names := []string{}
			for _, model := range got.Models {
				names = append(names, model.Name)
				if model.Name == "models/public-alias" {
					require.Equal(t, "native", model.Custom["source"])
				}
			}
			require.Equal(t, tt.want, names)
			if tt.name == "key alias" {
				c, rec = geminiCandidateModelsContext(key, candidates, "public-alias")
				c.Set(middleware.BillingGroupCompositeResolverKey, service.NewCompositeRouteResolver(routes))
				h.GeminiV1BetaGetModel(c)
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				require.JSONEq(t, `{"name":"models/public-alias","custom":{"source":"native"}}`, rec.Body.String())
			}
		})
	}
}

func TestGeminiNativeModelsCompositeRouteLookupFailure(t *testing.T) {
	first := &service.Group{ID: 71, Platform: service.PlatformGemini, Status: service.StatusActive}
	composite := &service.Group{ID: 72, Platform: service.PlatformComposite, Status: service.StatusActive}
	repo := &geminiAllowlistAccountRepoStub{gatewayModelsAccountRepoStub: gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{
		first.ID:     {{ID: 1, Platform: service.PlatformGemini, Credentials: map[string]any{"model_mapping": map[string]any{"gemini-first": "gemini-first"}}}},
		composite.ID: {{ID: 2, Platform: service.PlatformGemini, Credentials: map[string]any{"model_mapping": map[string]any{"gemini-composite": "gemini-composite"}}}},
	}}}
	h := &GatewayHandler{settingService: googleDiscoverySettingsForTest(t, mergeModelIDs(defaultModelIDsForPlatform(service.PlatformAntigravity), []string{"gemini-synced-custom"})...), geminiCompatService: service.NewGeminiMessagesCompatService(repo, nil, nil, nil, nil, nil, nil, nil, nil, nil)}
	c, rec := geminiCandidateModelsContext(&service.APIKey{GroupID: &first.ID, Group: first}, []*service.APIKeyGroupSelection{{Group: first}, {Group: composite}}, "")
	c.Set(middleware.BillingGroupCompositeResolverKey, service.NewCompositeRouteResolver(&gatewayModelsRouteRepoStub{err: errors.New("lookup unavailable")}))
	h.GeminiV1BetaListModels(c)
	require.Equal(t, http.StatusInternalServerError, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "Failed to resolve composite model route")
	require.NotContains(t, rec.Body.String(), "models/gemini-first")
}

func TestGeminiNativeModelsClearsChangedEntityHeaders(t *testing.T) {
	for _, mode := range []string{"group allowlist", "key allowlist", "antigravity merge"} {
		t.Run(mode, func(t *testing.T) {
			group := &service.Group{ID: 71, Platform: service.PlatformGemini, Status: service.StatusActive,
				ModelAllowlist: service.GroupModelAllowlist{Enabled: mode == "group allowlist", Models: []string{"gemini-allowed"}}}
			repo := &geminiAllowlistAccountRepoStub{gatewayModelsAccountRepoStub: gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{
				group.ID: {{ID: 1, Platform: service.PlatformGemini, Type: service.AccountTypeAPIKey, Credentials: map[string]any{"api_key": "native"}}},
			}}}
			if mode == "antigravity merge" {
				repo.byGroup[group.ID] = append(repo.byGroup[group.ID], service.Account{ID: 2, Platform: service.PlatformAntigravity, Extra: map[string]any{"mixed_scheduling": true}, Credentials: map[string]any{"model_mapping": map[string]any{"gemini-extra": "gemini-3.8-flash-high"}}})
			}
			upstream := &geminiCandidateModelsUpstream{bodies: map[int64]string{1: `{"models":[{"name":"models/gemini-allowed"},{"name":"models/gemini-denied"}]}`}}
			h := &GatewayHandler{settingService: googleDiscoverySettingsForTest(t, mergeModelIDs(defaultModelIDsForPlatform(service.PlatformAntigravity), []string{"gemini-synced-custom"})...), geminiCompatService: service.NewGeminiMessagesCompatService(repo, nil, nil, nil, nil, nil, upstream, nil, &config.Config{}, nil)}
			key := &service.APIKey{GroupID: &group.ID, Group: group}
			if mode == "key allowlist" {
				key.ModelAllowlist = &service.APIKeyModelAllowlist{Enabled: true, Models: []string{"gemini-allowed"}}
			}
			c, rec := geminiCandidateModelsContext(key, []*service.APIKeyGroupSelection{{Group: group}}, "")
			h.GeminiV1BetaListModels(c)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			for _, header := range []string{"Etag", "Last-Modified", "Content-Encoding"} {
				require.Empty(t, rec.Header().Get(header), header)
			}
			require.Equal(t, "native-id", rec.Header().Get("X-Request-Id"))
		})
	}
}

func TestGeminiNativeModelsForcedCandidateKeepsSelectedGroup(t *testing.T) {
	first := &service.Group{ID: 71, Platform: service.PlatformGemini, Status: service.StatusActive}
	second := &service.Group{ID: 72, Platform: service.PlatformGemini, Status: service.StatusActive}
	repo := &geminiAllowlistAccountRepoStub{gatewayModelsAccountRepoStub: gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{
		first.ID:  {{ID: 1, Platform: service.PlatformAntigravity, Credentials: map[string]any{"model_mapping": map[string]any{"gemini-forced": "gemini-3.8-flash-high"}}}},
		second.ID: {{ID: 2, Platform: service.PlatformAntigravity, Credentials: map[string]any{"model_mapping": map[string]any{"gemini-other": "gemini-3.8-flash-high"}}}},
	}}}
	h := &GatewayHandler{settingService: googleDiscoverySettingsForTest(t, "gemini-forced", "gemini-other"), geminiCompatService: service.NewGeminiMessagesCompatService(repo, nil, nil, nil, nil, nil, nil, nil, nil, nil)}
	c, rec := geminiCandidateModelsContext(&service.APIKey{GroupID: &first.ID, Group: first}, []*service.APIKeyGroupSelection{{Group: first}, {Group: second}}, "")
	c.Set(string(middleware.ContextKeyForcePlatform), service.PlatformAntigravity)
	h.GeminiV1BetaListModels(c)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "models/gemini-forced")
	require.NotContains(t, rec.Body.String(), "gemini-other")
}
