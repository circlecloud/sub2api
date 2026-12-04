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
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type siwcModelRoutesRepo struct {
	service.AccountRepository
	byGroup   map[int64][]service.Account
	plans     map[int64]string
	sourceErr error
}

func (r *siwcModelRoutesRepo) GetByID(_ context.Context, id int64) (*service.Account, error) {
	for _, accounts := range r.byGroup {
		for _, account := range accounts {
			if account.IsSIWCShadow() && *account.ParentAccountID == id {
				parent := siwcModelRoutesParent(account.ID)
				if plan, ok := r.plans[account.ID]; ok {
					parent.Credentials["plan_type"] = plan
				}
				return &parent, nil
			}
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

func (r *siwcModelRoutesRepo) GetByIDs(ctx context.Context, ids []int64) ([]*service.Account, error) {
	accounts := make([]*service.Account, 0, len(ids))
	for _, id := range ids {
		account, err := r.GetByID(ctx, id)
		if errors.Is(err, service.ErrAccountNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		accounts = append(accounts, account)
	}
	return accounts, nil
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
	calls atomic.Int32
	do    func(*http.Request, int64) (*http.Response, error)
}

func (t *siwcModelRoutesTransport) Do(req *http.Request, _ string, id int64, _ int) (*http.Response, error) {
	t.calls.Add(1)
	if t.do != nil {
		return t.do(req, id)
	}
	return nil, errors.New("unexpected HTTP request during SIWC model discovery")
}

func (t *siwcModelRoutesTransport) DoWithTLS(req *http.Request, proxy string, id int64, concurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return t.Do(req, proxy, id, concurrency)
}

func siwcModelRoutesParent(childID int64) service.Account {
	credentials := map[string]any{"access_token": "synthetic-model-parent-access", "plan_type": "free"}
	service.RecordOpenAIAuthorizedIdentity(credentials, "siwc-model-parent@example.invalid")
	return service.Account{ID: 100000 + childID, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusError, Credentials: credentials}
}

func siwcModelRoutesAccount(id int64) service.Account {
	parent := siwcModelRoutesParent(id)
	identity, err := service.SIWCShadowParentIdentity(&parent)
	if err != nil {
		panic(err)
	}
	account := service.Account{ID: id, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true,
		ParentAccountID: &parent.ID, QuotaDimension: service.QuotaDimensionGlobal, UpstreamProtocol: service.UpstreamProtocolSIWC, Credentials: map[string]any{
			service.SIWCShadowParentIdentityCredentialKey: identity,
			"oauth_flow": "siwc", "client_id": "synthetic-issued-client-" + strings.Repeat("x", int(id)), "ext_agent_host_id": "synthetic-host", "verified_issuer": openai.SIWCIssuer, "verified_subject": "synthetic-subject", "siwc_authorization_status": "authorized", "scope": openai.SIWCScopes, "refresh_token": "synthetic-refresh", "access_token": "synthetic-access", "expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		}}
	return account
}

func setSIWCModelRoutesLegacyCatalog(account *service.Account, syncedAt time.Time, models []string) {
	account.Extra = map[string]any{service.OpenAISiwcModelCatalogExtraKey: map[string]any{
		"version":          1,
		"credential_epoch": service.OpenAISiwcCredentialEpoch(account),
		"synced_at":        syncedAt.UTC().Format(time.RFC3339),
		"models":           models,
		"metadata": map[string]any{
			"z-visible": map[string]any{"id": "z-visible", "display_name": "legacy-forged-display-name"},
		},
	}}
}

type siwcModelRoutesSettings struct {
	service.SettingRepository
	err error
}

func (r siwcModelRoutesSettings) GetValue(context.Context, string) (string, error) {
	return "", service.ErrSettingNotFound
}

func (r siwcModelRoutesSettings) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	values := make(map[string]string)
	for _, key := range keys {
		switch key {
		case service.SettingKeyOpenAISIWCFreeModelIDs:
			values[key] = `["z-visible","a-visible"]`
		case service.SettingKeyOpenAISIWCPaidModelIDs:
			values[key] = `["paid-visible","different-model"]`
		}
	}
	if len(values) > 0 && r.err != nil {
		return nil, r.err
	}
	return values, nil
}

type siwcModelRoutesOptions struct {
	keyAllowlists   map[string]*service.APIKeyModelAllowlist
	candidateGroups map[string][]*service.Group
	settingsErr     error
}

func newSIWCModelRoutes(t *testing.T, repo *siwcModelRoutesRepo, groups map[string]*service.Group, options ...siwcModelRoutesOptions) (*gin.Engine, *siwcModelRoutesTransport) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	var opts siwcModelRoutesOptions
	if len(options) > 0 {
		opts = options[0]
	}
	cfg := &config.Config{RunMode: config.RunModeSimple}
	upstream := &siwcModelRoutesTransport{}
	settings := service.NewSettingService(siwcModelRoutesSettings{err: opts.settingsErr}, cfg)
	provider := service.NewOpenAITokenProvider(repo, nil, nil)
	openAIGateway := service.NewOpenAIGatewayService(repo, nil, nil, nil, nil, nil, nil, cfg, nil, nil, nil, nil, nil, upstream, nil, provider, nil, nil, nil, settings)
	gateway := service.NewGatewayService(repo, nil, nil, nil, nil, nil, nil, nil, cfg, nil, nil, nil, nil, nil, nil, upstream, nil, nil, nil, nil, nil, settings, nil, nil, nil, nil, nil)
	h := &handler.Handlers{Gateway: handler.NewGatewayHandler(gateway, openAIGateway, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, cfg, settings), OpenAIGateway: handler.NewOpenAIGatewayHandler(openAIGateway, cfg, settings), AsyncImage: handler.NewAsyncImageHandler(nil, nil)}
	router := gin.New()
	RegisterGatewayRoutes(router, h, servermiddleware.APIKeyAuthMiddleware(func(c *gin.Context) {
		key := strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer ")
		group := groups[key]
		if group == nil {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{GroupID: &group.ID, Group: group, ModelAllowlist: opts.keyAllowlists[key]})
		if groups, ok := opts.candidateGroups[key]; ok {
			candidates := make([]*service.APIKeyGroupSelection, 0, len(groups))
			for _, candidate := range groups {
				candidates = append(candidates, &service.APIKeyGroupSelection{Group: candidate})
			}
			c.Set(string(servermiddleware.ContextKeyBillingGroupCandidates), candidates)
		}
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

func TestGatewayRoutesSIWCModelsUseParentTierAcrossClientVersionAndPinnedModes(t *testing.T) {
	for _, pinned := range []bool{false, true} {
		for _, mapped := range []bool{false, true} {
			group := &service.Group{ID: 11, Platform: service.PlatformOpenAI, CodexModelsManifestConfig: service.GroupCodexModelsManifestConfig{Enabled: pinned, AccountIDs: []int64{1}}}
			free := siwcModelRoutesAccount(1)
			free.Credentials["plan_type"] = "plus"
			paid := siwcModelRoutesAccount(2)
			paid.Credentials["plan_type"] = "free"
			want := []string{"z-visible", "a-visible"}
			if mapped {
				free.Credentials["model_mapping"] = map[string]any{"z-alias": "z-visible", "a-alias": "a-visible", "forged": "legacy-forged-model", "paid-alias": "paid-visible"}
				setSIWCModelRoutesLegacyCatalog(&free, time.Now(), []string{"z-visible", "legacy-forged-model", "paid-visible"})
				want = []string{"z-alias", "a-alias"}
			}
			members := []service.Account{free}
			if pinned {
				members = append(members, siwcModelRoutesAccount(3))
			}
			repo := &siwcModelRoutesRepo{
				byGroup: map[int64][]service.Account{11: members, 22: {paid}},
				plans:   map[int64]string{2: "plus", 3: "pro"},
			}
			router, upstream := newSIWCModelRoutes(t, repo, map[string]*service.Group{"first-key": group, "other-key": {ID: 22, Platform: service.PlatformOpenAI}})
			for _, path := range []string{"/v1/models", "/models", "/v1/models?client_version=" + service.CodexCanonicalClientVersion(), "/models?client_version=" + service.CodexCanonicalClientVersion()} {
				codex := strings.Contains(path, "client_version")
				response := siwcModelsRouteRequest(router, path, "first-key")
				ids, names := siwcModelsRouteIDs(t, response, codex)
				require.ElementsMatch(t, want, ids, path)
				if codex || !pinned {
					require.Equal(t, ids, names, path)
				}
				require.NotContains(t, response.Body.String(), "forged")
				if codex {
					require.NotContains(t, response.Body.String(), "context_window")
					require.NotContains(t, response.Body.String(), "default_reasoning_level")
					require.NotContains(t, response.Body.String(), "model_messages")
				}
				other, _ := siwcModelsRouteIDs(t, siwcModelsRouteRequest(router, path, "other-key"), codex)
				require.ElementsMatch(t, []string{"paid-visible", "different-model"}, other)
			}
			require.Equal(t, http.StatusUnauthorized, siwcModelsRouteRequest(router, "/v1/models?client_version=x", "wrong-key").Code)
			require.Zero(t, upstream.calls.Load())
		}
	}
}

func TestGatewayRoutesSIWCModelsIgnoreLegacyCatalog(t *testing.T) {
	for _, state := range []string{"empty", "missing", "expired", "forged"} {
		t.Run(state, func(t *testing.T) {
			account := siwcModelRoutesAccount(1)
			switch state {
			case "empty":
				setSIWCModelRoutesLegacyCatalog(&account, time.Now(), []string{})
			case "expired":
				setSIWCModelRoutesLegacyCatalog(&account, time.Now().Add(-24*time.Hour), []string{"legacy-forged-model"})
			case "forged":
				setSIWCModelRoutesLegacyCatalog(&account, time.Now(), []string{"z-visible", "legacy-forged-model"})
			}
			for _, pinned := range []bool{false, true} {
				group := &service.Group{ID: 11, Platform: service.PlatformOpenAI, CodexModelsManifestConfig: service.GroupCodexModelsManifestConfig{Enabled: pinned, AccountIDs: []int64{1}}}
				router, upstream := newSIWCModelRoutes(t, &siwcModelRoutesRepo{byGroup: map[int64][]service.Account{11: {account}}}, map[string]*service.Group{"key": group})
				for _, path := range []string{"/v1/models", "/models?client_version=x"} {
					response := siwcModelsRouteRequest(router, path, "key")
					ids, _ := siwcModelsRouteIDs(t, response, strings.Contains(path, "client_version"))
					require.ElementsMatch(t, []string{"z-visible", "a-visible"}, ids, path)
					require.NotContains(t, response.Body.String(), "legacy-forged")
				}
				require.Zero(t, upstream.calls.Load())
			}
		})
	}
}

func TestGatewayRoutesSIWCModelsEffectiveEmptyKeepsOtherModelsOut(t *testing.T) {
	for _, state := range []string{"revoked", "disabled", "mapping outside catalog", "group rejects all", "settings unavailable"} {
		t.Run(state, func(t *testing.T) {
			account := siwcModelRoutesAccount(1)
			setSIWCModelRoutesLegacyCatalog(&account, time.Now(), []string{"legacy-forged-model"})
			group := &service.Group{ID: 11, Platform: service.PlatformOpenAI}
			var options siwcModelRoutesOptions
			switch state {
			case "revoked":
				account.Credentials["siwc_authorization_status"] = "revoked"
			case "disabled":
				account.Schedulable = false
			case "mapping outside catalog":
				account.Credentials["model_mapping"] = map[string]any{"forged": "legacy-forged-model"}
			case "group rejects all":
				group.ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: []string{"forged"}}
			case "settings unavailable":
				options.settingsErr = errors.New("synthetic SIWC settings failure")
			}
			router, upstream := newSIWCModelRoutes(t, &siwcModelRoutesRepo{byGroup: map[int64][]service.Account{11: {account}}}, map[string]*service.Group{"key": group}, options)
			for _, path := range []string{"/v1/models", "/models", "/v1/models?client_version=x", "/models?client_version=x"} {
				ids, _ := siwcModelsRouteIDs(t, siwcModelsRouteRequest(router, path, "key"), strings.Contains(path, "client_version"))
				require.Empty(t, ids, path)
			}
			require.Zero(t, upstream.calls.Load())
		})
	}
}

func TestGatewayRoutesSIWCModelsMixedGroupOnlyAddsVerifiedContribution(t *testing.T) {
	siwc := siwcModelRoutesAccount(1)
	siwc.Credentials["model_mapping"] = map[string]any{"siwc-alias": "z-visible", "forged": "not-visible"}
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
	account := siwcModelRoutesAccount(1)
	group := &service.Group{ID: 11, Platform: service.PlatformOpenAI, ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{"a-visible", "forged"}}}
	router, upstream := newSIWCModelRoutes(t, &siwcModelRoutesRepo{byGroup: map[int64][]service.Account{11: {account}}}, map[string]*service.Group{"key": group})
	for _, path := range []string{"/v1/models", "/models?client_version=x"} {
		ids, names := siwcModelsRouteIDs(t, siwcModelsRouteRequest(router, path, "key"), strings.Contains(path, "client_version"))
		require.Equal(t, []string{"a-visible"}, ids)
		require.Equal(t, []string{"a-visible"}, names)
	}
	require.Zero(t, upstream.calls.Load())
}

func TestGatewayRoutesSIWCModelsHonorAuthorizedGroupCandidates(t *testing.T) {
	freeGroup := &service.Group{ID: 11, Platform: service.PlatformOpenAI, ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{"a-visible"}}}
	paidGroup := &service.Group{ID: 22, Platform: service.PlatformOpenAI, CodexModelsManifestConfig: service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{2}}}
	hiddenGroup := &service.Group{ID: 33, Platform: service.PlatformOpenAI}
	hiddenAccount := siwcModelRoutesAccount(3)
	hiddenAccount.Credentials["model_mapping"] = map[string]any{"hidden-group-model": "z-visible"}
	repo := &siwcModelRoutesRepo{
		byGroup: map[int64][]service.Account{11: {siwcModelRoutesAccount(1)}, 22: {siwcModelRoutesAccount(2)}, 33: {hiddenAccount}},
		plans:   map[int64]string{2: "plus"},
	}
	router, upstream := newSIWCModelRoutes(t, repo, map[string]*service.Group{"candidate-key": hiddenGroup}, siwcModelRoutesOptions{
		candidateGroups: map[string][]*service.Group{"candidate-key": {freeGroup, paidGroup}},
		keyAllowlists:   map[string]*service.APIKeyModelAllowlist{"candidate-key": {Enabled: true, Models: []string{"a-visible", "paid-visible", "hidden-group-model"}}},
	})
	for _, path := range []string{"/v1/models", "/models?client_version=x"} {
		ids, _ := siwcModelsRouteIDs(t, siwcModelsRouteRequest(router, path, "candidate-key"), strings.Contains(path, "client_version"))
		require.ElementsMatch(t, []string{"a-visible", "paid-visible"}, ids)
	}
	require.Zero(t, upstream.calls.Load())
}

func TestGatewayRoutesSIWCPinnedOrdinaryAccountDoesNotMergeUnpinnedSIWC(t *testing.T) {
	group := &service.Group{ID: 11, Platform: service.PlatformOpenAI, CodexModelsManifestConfig: service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{3}}}
	ordinary := service.Account{ID: 3, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Credentials: map[string]any{"api_key": "synthetic-key", "base_url": "https://ordinary.example.invalid/v1"}}
	repo := &siwcModelRoutesRepo{byGroup: map[int64][]service.Account{11: {ordinary, siwcModelRoutesAccount(1)}}}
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
		require.NotContains(t, response.Body.String(), "z-visible")
	}
	require.Equal(t, int32(2), upstream.calls.Load())
}

func TestGatewayRoutesSIWCModelsSameGroupKeyAllowlistAndETagIsolation(t *testing.T) {
	for _, pinned := range []bool{false, true} {
		group := &service.Group{ID: 11, Platform: service.PlatformOpenAI, CodexModelsManifestConfig: service.GroupCodexModelsManifestConfig{Enabled: pinned, AccountIDs: []int64{1}}}
		repo := &siwcModelRoutesRepo{byGroup: map[int64][]service.Account{11: {siwcModelRoutesAccount(1)}}}
		router, upstream := newSIWCModelRoutes(t, repo, map[string]*service.Group{"full": group, "limited": group}, siwcModelRoutesOptions{keyAllowlists: map[string]*service.APIKeyModelAllowlist{"limited": {Enabled: true, Models: []string{"a-visible", "paid-visible"}}}})
		for _, path := range []string{"/v1/models", "/models?client_version=x"} {
			codex := strings.Contains(path, "client_version")
			full := siwcModelsRouteRequest(router, path, "full")
			ids, _ := siwcModelsRouteIDs(t, full, codex)
			require.ElementsMatch(t, []string{"z-visible", "a-visible"}, ids)
			limited := siwcModelsRouteRequest(router, path, "limited", full.Header().Get("ETag"))
			ids, names := siwcModelsRouteIDs(t, limited, codex)
			require.Equal(t, []string{"a-visible"}, ids)
			if codex || !pinned {
				require.Equal(t, ids, names)
			}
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
			require.ElementsMatch(t, []string{"z-visible", "a-visible"}, ids)
		}
		require.Zero(t, upstream.calls.Load())
	}
}

func TestGatewayRoutesSIWCModelPriorityKeepsFallbackDiscoveryVisible(t *testing.T) {
	for _, priorityAvailable := range []bool{false, true} {
		fallback := siwcModelRoutesAccount(1)
		fallback.Credentials["model_mapping"] = map[string]any{"fallback-model": "z-visible"}
		priority := siwcModelRoutesAccount(2)
		priority.Credentials["model_mapping"] = map[string]any{"different-model": "different-model"}
		priority.Schedulable = priorityAvailable
		group := &service.Group{ID: 11, Platform: service.PlatformOpenAI, ModelRoutingEnabled: true, ModelRouting: map[string][]int64{"fallback-model": {2}}}
		repo := &siwcModelRoutesRepo{byGroup: map[int64][]service.Account{11: {fallback, priority}}, plans: map[int64]string{2: "plus"}}
		router, upstream := newSIWCModelRoutes(t, repo, map[string]*service.Group{"key": group})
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
