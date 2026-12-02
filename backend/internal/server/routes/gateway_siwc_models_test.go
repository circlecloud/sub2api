package routes

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type siwcModelRoutesRepo struct {
	service.AccountRepository
	byGroup   map[int64][]service.Account
	sourceErr error
}

func (r *siwcModelRoutesRepo) GetByID(_ context.Context, id int64) (*service.Account, error) {
	for _, accounts := range r.byGroup {
		for _, account := range accounts {
			if account.ID == id {
				copy := account
				copy.Credentials = maps.Clone(account.Credentials)
				copy.Extra = maps.Clone(account.Extra)
				return &copy, nil
			}
		}
	}
	return nil, service.ErrAccountNotFound
}
func (r *siwcModelRoutesRepo) ListByGroup(_ context.Context, id int64) ([]service.Account, error) {
	return append([]service.Account(nil), r.byGroup[id]...), nil
}
func (r *siwcModelRoutesRepo) ListSchedulableByGroupID(_ context.Context, id int64) ([]service.Account, error) {
	accounts := make([]service.Account, 0)
	for _, account := range r.byGroup[id] {
		if account.IsActive() && account.Schedulable {
			accounts = append(accounts, account)
		}
	}
	return accounts, nil
}
func (r *siwcModelRoutesRepo) ListSchedulable(context.Context) ([]service.Account, error) {
	return nil, nil
}
func (r *siwcModelRoutesRepo) ListSchedulableByPlatform(_ context.Context, platform string) ([]service.Account, error) {
	accounts := make([]service.Account, 0)
	seen := make(map[int64]struct{})
	now := time.Now()
	for _, members := range r.byGroup {
		for _, account := range members {
			if account.Platform != platform || !account.IsActive() || !account.Schedulable {
				continue
			}
			if account.AutoPauseOnExpired && account.ExpiresAt != nil && !now.Before(*account.ExpiresAt) {
				continue
			}
			if (account.TempUnschedulableUntil != nil && now.Before(*account.TempUnschedulableUntil)) ||
				(account.OverloadUntil != nil && now.Before(*account.OverloadUntil)) ||
				(account.RateLimitResetAt != nil && now.Before(*account.RateLimitResetAt)) {
				continue
			}
			if _, exists := seen[account.ID]; exists {
				continue
			}
			seen[account.ID] = struct{}{}
			accounts = append(accounts, account)
		}
	}
	return accounts, nil
}
func (r *siwcModelRoutesRepo) ListModelAvailabilityCandidates(_ context.Context, id *int64, _ []string, _ bool) ([]service.Account, error) {
	if id != nil {
		return append([]service.Account(nil), r.byGroup[*id]...), nil
	}
	return nil, nil
}
func (r *siwcModelRoutesRepo) HasOpenAISiwcModelInventorySource(_ context.Context, groupID *int64) (bool, error) {
	if r.sourceErr != nil {
		return false, r.sourceErr
	}
	for id, accounts := range r.byGroup {
		if groupID != nil && id != *groupID {
			continue
		}
		for i := range accounts {
			if accounts[i].IsOpenAISiwc() {
				return true, nil
			}
		}
	}
	return false, nil
}

type siwcModelRoutesTransport struct {
	service.HTTPUpstream
	calls atomic.Int32
	do    func(*http.Request, int64) (*http.Response, error)
}

func (t *siwcModelRoutesTransport) Do(req *http.Request, _ string, id int64, _ int) (*http.Response, error) {
	t.calls.Add(1)
	if t.do != nil {
		return t.do(req, id)
	}
	return nil, errors.New("SIWC route discovery must use its published public catalog")
}

func siwcModelRoutesAccount(id int64, models []string) service.Account {
	account := service.Account{ID: id, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Credentials: map[string]any{
		"oauth_flow": "siwc", "client_id": "synthetic-issued-client-" + strings.Repeat("x", int(id)), "ext_agent_host_id": "synthetic-host", "verified_issuer": openai.SIWCIssuer, "verified_subject": "synthetic-subject", "siwc_authorization_status": "authorized", "scope": openai.SIWCScopes, "refresh_token": "synthetic-refresh", "access_token": "synthetic-access", "expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
	}}
	metadata := make(map[string]service.UpstreamModelMetadata)
	for _, model := range models {
		metadata[model] = service.UpstreamModelMetadata{ID: model, DisplayName: "Display " + model}
	}
	account.Extra = map[string]any{service.OpenAISiwcModelCatalogExtraKey: service.OpenAISiwcModelCatalogSnapshot{Version: 1, CredentialEpoch: service.OpenAISiwcCredentialEpoch(&account), SyncedAt: time.Now().UTC().Format(time.RFC3339), Models: models, Metadata: metadata}}
	return account
}

func newSIWCModelRoutes(t *testing.T, repo *siwcModelRoutesRepo, groups map[string]*service.Group, keyAllowlists ...map[string]*service.APIKeyModelAllowlist) (*gin.Engine, *siwcModelRoutesTransport) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{RunMode: config.RunModeSimple}
	upstream := &siwcModelRoutesTransport{}
	provider := service.NewOpenAITokenProvider(repo, nil, nil)
	openAIGateway := service.NewOpenAIGatewayService(repo, nil, nil, nil, nil, nil, nil, cfg, nil, nil, nil, nil, nil, upstream, nil, provider, nil, nil, nil)
	gateway := service.NewGatewayService(repo, nil, nil, nil, nil, nil, nil, nil, cfg, nil, nil, nil, nil, nil, nil, upstream, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := &handler.Handlers{Gateway: handler.NewGatewayHandler(gateway, openAIGateway, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, cfg, nil), OpenAIGateway: handler.NewOpenAIGatewayHandler(openAIGateway, nil, nil, nil, nil, nil, nil, nil, cfg), AsyncImage: handler.NewAsyncImageHandler(nil, nil)}
	router := gin.New()
	RegisterGatewayRoutes(router, h, servermiddleware.APIKeyAuthMiddleware(func(c *gin.Context) {
		key := strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer ")
		group := groups[key]
		if group == nil {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		var allowlist *service.APIKeyModelAllowlist
		if len(keyAllowlists) > 0 {
			allowlist = keyAllowlists[0][key]
		}
		c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{GroupID: &group.ID, Group: group, ModelAllowlist: allowlist})
		c.Next()
	}), nil, nil, nil, nil, nil, cfg)
	return router, upstream
}

func siwcModelsRouteRequest(router *gin.Engine, path, key string, etags ...string) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, path, nil)
	request.Header.Set("Authorization", "Bearer "+key)
	if len(etags) > 0 {
		request.Header.Set("If-None-Match", etags[0])
	}
	router.ServeHTTP(response, request)
	return response
}
func siwcModelsRouteIDs(t *testing.T, response *httptest.ResponseRecorder, codex bool) ([]string, []string) {
	t.Helper()
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var catalog struct {
		Data []struct {
			ID          string `json:"id"`
			DisplayName string `json:"display_name"`
		} `json:"data"`
		Models []struct {
			Slug        string `json:"slug"`
			DisplayName string `json:"display_name"`
		} `json:"models"`
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &catalog))
	ids, names := make([]string, 0), make([]string, 0)
	if codex {
		require.NotNil(t, catalog.Models)
		for _, model := range catalog.Models {
			ids = append(ids, model.Slug)
			names = append(names, model.DisplayName)
		}
	} else {
		require.NotNil(t, catalog.Data)
		for _, model := range catalog.Data {
			ids = append(ids, model.ID)
			names = append(names, model.DisplayName)
		}
	}
	return ids, names
}

func TestGatewayRoutesSIWCModelsPreservePublicCatalogAcrossClientVersionAndPinnedModes(t *testing.T) {
	for _, pinned := range []bool{false, true} {
		for _, mapped := range []bool{false, true} {
			group := &service.Group{ID: 11, Platform: service.PlatformOpenAI, CodexModelsManifestConfig: service.GroupCodexModelsManifestConfig{Enabled: pinned, AccountIDs: []int64{1}}}
			account := siwcModelRoutesAccount(1, []string{"z-visible", "a-visible"})
			want := []string{"z-visible", "a-visible"}
			if mapped {
				account.Credentials["model_mapping"] = map[string]any{"z-alias": "z-visible", "a-alias": "a-visible", "forged": "not-in-directory"}
				want = []string{"z-alias", "a-alias"}
			}
			members := []service.Account{account}
			if pinned {
				members = append(members, siwcModelRoutesAccount(3, []string{"same-group-unpinned-model"}))
			}
			repo := &siwcModelRoutesRepo{byGroup: map[int64][]service.Account{11: members, 22: {siwcModelRoutesAccount(2, []string{"other-key-model"})}}}
			router, upstream := newSIWCModelRoutes(t, repo, map[string]*service.Group{"first-key": group, "other-key": {ID: 22, Platform: service.PlatformOpenAI}})
			for _, path := range []string{"/v1/models", "/models", "/v1/models?client_version=" + service.CodexCanonicalClientVersion(), "/models?client_version=" + service.CodexCanonicalClientVersion()} {
				codex := strings.Contains(path, "client_version")
				response := siwcModelsRouteRequest(router, path, "first-key")
				ids, names := siwcModelsRouteIDs(t, response, codex)
				require.Equal(t, want, ids, path)
				require.Equal(t, []string{"Display z-visible", "Display a-visible"}, names, path)
				require.NotContains(t, response.Body.String(), "other-key-model")
				require.NotContains(t, response.Body.String(), "same-group-unpinned-model")
				require.NotContains(t, response.Body.String(), "forged")
				if codex {
					require.NotContains(t, response.Body.String(), "context_window")
					require.NotContains(t, response.Body.String(), "default_reasoning_level")
					require.NotContains(t, response.Body.String(), "model_messages")
				}
			}
			require.Equal(t, http.StatusUnauthorized, siwcModelsRouteRequest(router, "/v1/models?client_version=x", "wrong-key").Code)
			other, _ := siwcModelsRouteIDs(t, siwcModelsRouteRequest(router, "/v1/models?client_version=x", "other-key"), true)
			require.Equal(t, []string{"other-key-model"}, other)
			require.Zero(t, upstream.calls.Load(), "public snapshots never contact private Codex transport")
		}
	}
}

func TestGatewayRoutesSIWCModelsEffectiveEmptyNeverFallsBack(t *testing.T) {
	for _, state := range []string{"empty", "missing", "expired", "revoked", "disabled", "mapping outside catalog", "group rejects all"} {
		t.Run(state, func(t *testing.T) {
			account := siwcModelRoutesAccount(1, []string{"only-visible"})
			group := &service.Group{ID: 11, Platform: service.PlatformOpenAI}
			switch state {
			case "empty":
				account = siwcModelRoutesAccount(1, []string{})
			case "missing":
				account.Extra = nil
			case "expired":
				catalog := account.Extra[service.OpenAISiwcModelCatalogExtraKey].(service.OpenAISiwcModelCatalogSnapshot)
				catalog.SyncedAt = time.Now().Add(-7 * time.Hour).UTC().Format(time.RFC3339)
				account.Extra[service.OpenAISiwcModelCatalogExtraKey] = catalog
			case "revoked":
				account.Credentials["siwc_authorization_status"] = "revoked"
			case "disabled":
				account.Schedulable = false
			case "mapping outside catalog":
				account.Credentials["model_mapping"] = map[string]any{"forged": "not-visible"}
			case "group rejects all":
				group.ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: []string{"forged"}}
			}
			router, upstream := newSIWCModelRoutes(t, &siwcModelRoutesRepo{byGroup: map[int64][]service.Account{11: {account}}}, map[string]*service.Group{"key": group})
			for _, path := range []string{"/v1/models", "/models", "/v1/models?client_version=x", "/models?client_version=x"} {
				ids, _ := siwcModelsRouteIDs(t, siwcModelsRouteRequest(router, path, "key"), strings.Contains(path, "client_version"))
				require.Empty(t, ids, path)
			}
			require.Zero(t, upstream.calls.Load())
		})
	}
}

func TestGatewayRoutesSIWCModelsMixedGroupOnlyAddsVerifiedContribution(t *testing.T) {
	siwc := siwcModelRoutesAccount(1, []string{"siwc-visible"})
	siwc.Credentials["model_mapping"] = map[string]any{"siwc-alias": "siwc-visible", "forged": "not-visible"}
	ordinary := service.Account{ID: 3, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Credentials: map[string]any{"api_key": "synthetic-key", "model_mapping": map[string]any{"ordinary-model": "ordinary-upstream"}}}
	group := &service.Group{ID: 11, Platform: service.PlatformOpenAI}
	router, upstream := newSIWCModelRoutes(t, &siwcModelRoutesRepo{byGroup: map[int64][]service.Account{11: {siwc, ordinary}}}, map[string]*service.Group{"key": group})
	for _, path := range []string{"/v1/models", "/v1/models?client_version=x"} {
		ids, _ := siwcModelsRouteIDs(t, siwcModelsRouteRequest(router, path, "key"), strings.Contains(path, "client_version"))
		require.ElementsMatch(t, []string{"siwc-alias", "ordinary-model"}, ids)
	}
	require.Zero(t, upstream.calls.Load())
}

func TestGatewayRoutesSIWCModelsGroupAllowlistOnlyNarrowsObservedCatalog(t *testing.T) {
	account := siwcModelRoutesAccount(1, []string{"z-visible", "a-visible"})
	group := &service.Group{ID: 11, Platform: service.PlatformOpenAI, ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{"a-visible", "forged"}}}
	router, upstream := newSIWCModelRoutes(t, &siwcModelRoutesRepo{byGroup: map[int64][]service.Account{11: {account}}}, map[string]*service.Group{"key": group})
	for _, path := range []string{"/v1/models", "/models?client_version=x"} {
		ids, names := siwcModelsRouteIDs(t, siwcModelsRouteRequest(router, path, "key"), strings.Contains(path, "client_version"))
		require.Equal(t, []string{"a-visible"}, ids)
		require.Equal(t, []string{"Display a-visible"}, names)
	}
	require.Zero(t, upstream.calls.Load())
}

func TestGatewayRoutesSIWCPinnedOrdinaryAccountDoesNotMergeUnpinnedSIWC(t *testing.T) {
	group := &service.Group{ID: 11, Platform: service.PlatformOpenAI, CodexModelsManifestConfig: service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{3}}}
	ordinary := service.Account{ID: 3, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Credentials: map[string]any{"api_key": "synthetic-key", "base_url": "https://ordinary.example.invalid/v1"}}
	repo := &siwcModelRoutesRepo{byGroup: map[int64][]service.Account{11: {ordinary, siwcModelRoutesAccount(1, []string{"unpinned-siwc-only"})}}}
	router, upstream := newSIWCModelRoutes(t, repo, map[string]*service.Group{"key": group})
	upstream.do = func(req *http.Request, id int64) (*http.Response, error) {
		require.Equal(t, int64(3), id)
		require.Equal(t, "ordinary.example.invalid", req.URL.Host)
		body := `{"data":[{"id":"ordinary-only"}]}`
		if req.URL.Query().Has("client_version") {
			body = `{"models":[{"slug":"ordinary-only"}]}`
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	}
	for _, path := range []string{"/v1/models", "/v1/models?client_version=x"} {
		response := siwcModelsRouteRequest(router, path, "key")
		ids, _ := siwcModelsRouteIDs(t, response, strings.Contains(path, "client_version"))
		require.Equal(t, []string{"ordinary-only"}, ids)
		require.NotContains(t, response.Body.String(), "unpinned-siwc-only")
	}
	require.Equal(t, int32(2), upstream.calls.Load())
}

func TestGatewayRoutesSIWCModelsSameGroupKeyAllowlistAndETagIsolation(t *testing.T) {
	for _, pinned := range []bool{false, true} {
		group := &service.Group{ID: 11, Platform: service.PlatformOpenAI, CodexModelsManifestConfig: service.GroupCodexModelsManifestConfig{Enabled: pinned, AccountIDs: []int64{1}}}
		repo := &siwcModelRoutesRepo{byGroup: map[int64][]service.Account{11: {siwcModelRoutesAccount(1, []string{"z-visible", "a-visible"})}}}
		router, upstream := newSIWCModelRoutes(t, repo, map[string]*service.Group{"full": group, "limited": group}, map[string]*service.APIKeyModelAllowlist{"limited": {Enabled: true, Models: []string{"a-visible"}}})
		for _, path := range []string{"/v1/models", "/models?client_version=x"} {
			codex := strings.Contains(path, "client_version")
			full := siwcModelsRouteRequest(router, path, "full")
			ids, _ := siwcModelsRouteIDs(t, full, codex)
			require.Equal(t, []string{"z-visible", "a-visible"}, ids)
			limited := siwcModelsRouteRequest(router, path, "limited", full.Header().Get("ETag"))
			ids, names := siwcModelsRouteIDs(t, limited, codex)
			require.Equal(t, []string{"a-visible"}, ids)
			require.Equal(t, []string{"Display a-visible"}, names)
			require.NotEmpty(t, full.Header().Get("ETag"))
			require.NotEmpty(t, limited.Header().Get("ETag"))
			require.NotEqual(t, full.Header().Get("ETag"), limited.Header().Get("ETag"))
			require.Equal(t, service.CodexModelsManifestETag(full.Body.Bytes()), full.Header().Get("ETag"))
			require.Equal(t, service.CodexModelsManifestETag(limited.Body.Bytes()), limited.Header().Get("ETag"))
			unchanged := siwcModelsRouteRequest(router, path, "limited", limited.Header().Get("ETag"))
			require.Equal(t, http.StatusNotModified, unchanged.Code)
			require.Empty(t, unchanged.Body.String())
			fullAgain := siwcModelsRouteRequest(router, path, "full", limited.Header().Get("ETag"))
			ids, _ = siwcModelsRouteIDs(t, fullAgain, codex)
			require.Equal(t, []string{"z-visible", "a-visible"}, ids)
		}
		require.Zero(t, upstream.calls.Load())
	}
}

func TestGatewayRoutesSIWCModelPriorityKeepsFallbackDiscoveryVisible(t *testing.T) {
	for _, priorityAvailable := range []bool{false, true} {
		fallback := siwcModelRoutesAccount(1, []string{"fallback-model"})
		priority := siwcModelRoutesAccount(2, []string{"different-model"})
		priority.Schedulable = priorityAvailable
		group := &service.Group{ID: 11, Platform: service.PlatformOpenAI, ModelRoutingEnabled: true, ModelRouting: map[string][]int64{"fallback-model": {2}}}
		router, upstream := newSIWCModelRoutes(t, &siwcModelRoutesRepo{byGroup: map[int64][]service.Account{11: {fallback, priority}}}, map[string]*service.Group{"key": group})
		for _, path := range []string{"/v1/models", "/v1/models?client_version=x"} {
			ids, _ := siwcModelsRouteIDs(t, siwcModelsRouteRequest(router, path, "key"), strings.Contains(path, "client_version"))
			require.Contains(t, ids, "fallback-model")
		}
		group.ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: []string{"different-model"}}
		for _, path := range []string{"/v1/models", "/v1/models?client_version=x"} {
			ids, _ := siwcModelsRouteIDs(t, siwcModelsRouteRequest(router, path, "key"), strings.Contains(path, "client_version"))
			require.NotContains(t, ids, "fallback-model")
		}
		require.Zero(t, upstream.calls.Load())
	}
}

func TestGatewayRoutesSIWCModelsSourceFailureReturnsErrorWithoutStaticFallback(t *testing.T) {
	group := &service.Group{ID: 11, Platform: service.PlatformOpenAI}
	repo := &siwcModelRoutesRepo{byGroup: map[int64][]service.Account{}, sourceErr: errors.New("synthetic source failure")}
	router, upstream := newSIWCModelRoutes(t, repo, map[string]*service.Group{"key": group})
	for _, path := range []string{"/v1/models", "/v1/models?client_version=x"} {
		response := siwcModelsRouteRequest(router, path, "key")
		require.GreaterOrEqual(t, response.Code, 400)
		require.NotContains(t, response.Body.String(), `"models"`)
		require.NotContains(t, response.Body.String(), `"data"`)
	}
	require.Zero(t, upstream.calls.Load())
}
