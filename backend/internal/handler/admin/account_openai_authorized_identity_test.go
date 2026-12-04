package admin

import (
	"bytes"
	"context"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type openAIIdentityAccountTestRepo struct {
	service.AdminAccountRepository
	account *service.Account
	created *service.Account
}

func (r *openAIIdentityAccountTestRepo) GetByID(_ context.Context, id int64) (*service.Account, error) {
	if r.account.ID != id {
		return nil, service.ErrAccountNotFound
	}
	out := *r.account
	out.Credentials = maps.Clone(r.account.Credentials)
	return &out, nil
}

func (r *openAIIdentityAccountTestRepo) GetByIDs(ctx context.Context, ids []int64) ([]*service.Account, error) {
	result := make([]*service.Account, 0, len(ids))
	for _, id := range ids {
		account, err := r.GetByID(ctx, id)
		if err != nil {
			return nil, err
		}
		result = append(result, account)
	}
	return result, nil
}

func (r *openAIIdentityAccountTestRepo) Create(_ context.Context, account *service.Account) error {
	account.ID = 22
	r.created = account
	return nil
}

func (r *openAIIdentityAccountTestRepo) UpdateWithAccountBillingSettings(_ context.Context, account *service.Account, _ service.AccountBillingSettingsUpdate) error {
	r.account = account
	return nil
}

type openAIIdentityGrantTestCache struct {
	service.GeminiTokenCache
	lookupKey string
	grants    map[string]string
}

func (c *openAIIdentityGrantTestCache) GetAccessToken(_ context.Context, key string) (string, error) {
	c.lookupKey = key
	return c.grants[key], nil
}

func TestOpenAIAuthorizedIdentityGenericAccountBodies(t *testing.T) {
	const authorizedEmail = "owner@example.invalid"
	for _, accountType := range []string{service.AccountTypeOAuth, service.AccountTypeWeb} {
		t.Run(accountType, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			repo := &openAIIdentityAccountTestRepo{account: &service.Account{
				ID: 21, Name: "parent", Platform: service.PlatformOpenAI, Type: accountType,
				Credentials: map[string]any{"email": "editable@example.invalid", "access_token": "synthetic-access", "chatgpt_account_id": "synthetic-workspace"},
			}}
			service.RecordOpenAIAuthorizedIdentity(repo.account.Credentials, authorizedEmail)
			admin := service.NewAdminService(
				nil, nil, nil, repo, nil, nil, nil, nil, nil,
				nil, nil, nil, nil, nil, nil, nil, nil, nil,
				nil, nil, nil, nil, nil, nil, nil, nil, nil,
			)
			cache := &openAIIdentityGrantTestCache{grants: make(map[string]string)}
			oauth := service.ProvideOpenAIOAuthService(nil, nil, nil, nil, nil, nil, cache, nil)
			t.Cleanup(oauth.Stop)
			h := &AccountHandler{adminService: admin, openaiOAuthService: oauth}
			router := gin.New()
			router.POST("/accounts", h.Create)
			router.PUT("/accounts/:id", h.Update)
			router.POST("/accounts/bulk-update", h.BulkUpdate)
			call := func(method, route, body string) *httptest.ResponseRecorder {
				t.Helper()
				req := httptest.NewRequest(method, route, strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				response := httptest.NewRecorder()
				router.ServeHTTP(response, req)
				return response
			}

			for _, credentials := range []string{
				`{"authorized_email":"injected@example.invalid","access_token":"unverified"}`,
				`{"openai_authorized_identity":"injected","access_token":"unverified"}`,
			} {
				create := call(http.MethodPost, "/accounts", `{"name":"test","platform":"openai","type":"`+accountType+`","credentials":`+credentials+`}`)
				require.Equal(t, http.StatusBadRequest, create.Code, create.Body.String())
				require.Nil(t, repo.created)
				update := call(http.MethodPut, "/accounts/21", `{"credentials":`+credentials+`}`)
				require.Equal(t, http.StatusBadRequest, update.Code, update.Body.String())
				bulk := call(http.MethodPost, "/accounts/bulk-update", `{"account_ids":[21],"credentials":`+credentials+`}`)
				require.Equal(t, http.StatusBadRequest, bulk.Code, bulk.Body.String())
			}
			identity, err := service.SIWCShadowParentEmail(repo.account)
			require.NoError(t, err)
			require.Equal(t, authorizedEmail, identity)

			metadata := call(http.MethodPut, "/accounts/21", `{"credentials":{"email":"another-edit@example.invalid","model_mapping":{"fixture":"fixture"}}}`)
			require.Equal(t, http.StatusOK, metadata.Code, metadata.Body.String())
			identity, err = service.SIWCShadowParentEmail(repo.account)
			require.NoError(t, err)
			require.Equal(t, authorizedEmail, identity)

			changedToken := call(http.MethodPut, "/accounts/21", `{"credentials":{"access_token":"replaced-without-authorization"}}`)
			require.Equal(t, http.StatusOK, changedToken.Code, changedToken.Body.String())
			_, err = service.SIWCShadowParentEmail(repo.account)
			require.Error(t, err)

			const grantBody = `{"email":"editable@example.invalid","access_token":"synthetic-grant","chatgpt_account_id":"granted-workspace"}`
			createBody := `{"name":"test","platform":"openai","type":"` + accountType + `","credentials":` + grantBody + `}`
			plainCreate := call(http.MethodPost, "/accounts", createBody)
			require.Equal(t, http.StatusOK, plainCreate.Code, plainCreate.Body.String())
			_, err = service.SIWCShadowParentEmail(repo.created)
			require.Error(t, err)

			// Simulate the authorization node registering this exact grant before this
			// node receives a generic create or reauthorization request.
			require.NotEmpty(t, cache.lookupKey)
			cache.grants[cache.lookupKey] = authorizedEmail
			verifiedCreate := call(http.MethodPost, "/accounts", createBody)
			require.Equal(t, http.StatusOK, verifiedCreate.Code, verifiedCreate.Body.String())
			identity, err = service.SIWCShadowParentEmail(repo.created)
			require.NoError(t, err)
			require.Equal(t, authorizedEmail, identity)
			verifiedUpdate := call(http.MethodPut, "/accounts/21", `{"credentials":`+grantBody+`}`)
			require.Equal(t, http.StatusOK, verifiedUpdate.Code, verifiedUpdate.Body.String())
			identity, err = service.SIWCShadowParentEmail(repo.account)
			require.NoError(t, err)
			require.Equal(t, authorizedEmail, identity)
		})
	}
}

func TestOpenAIAuthorizedIdentityPortableDataImport(t *testing.T) {
	router, admin := setupAccountDataRouter()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/data", bytes.NewBufferString(`{
		"data":{"type":"sub2api-data","version":1,"proxies":[],"accounts":[{
			"name":"import","platform":"openai","type":"web","concurrency":1,"priority":1,
			"credentials":{"authorized_email":"injected@example.invalid","openai_authorized_identity":"forged","email":"editable@example.invalid","access_token":"synthetic-import"}
		}]},"skip_default_group_bind":true
	}`))
	req.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Len(t, admin.createdAccounts, 1)
	credentials := admin.createdAccounts[0].Credentials
	require.Equal(t, "editable@example.invalid", credentials["email"])
	require.NotContains(t, credentials, "authorized_email")
	require.NotContains(t, credentials, service.OpenAIAuthorizedIdentityCredentialKey)
}
