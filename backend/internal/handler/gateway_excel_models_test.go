package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGatewayExcelModelsRouteGroupsPreserveAnthropicAllowlistDefaults(t *testing.T) {
	gin.SetMode(gin.TestMode)
	group := &service.Group{ID: 1, Platform: service.PlatformAnthropic, ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{"claude-opus-4-6", "custom-alias"}}}
	h := newGatewayModelsHandlerForTest(&gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{1: {{ID: 1, Platform: service.PlatformAnthropic, Credentials: map[string]any{"model_mapping": map[string]any{"custom-alias": "claude-sonnet-4-6"}}}}}})
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{Group: group})
	c.Set(string(middleware2.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{{Group: group}})
	h.Models(c)
	require.Equal(t, http.StatusOK, rec.Code)
	var body gatewayModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.ElementsMatch(t, []string{"claude-opus-4-6", "custom-alias"}, modelIDsForTest(body.Data))
}

type gatewayExcelModelsRepo struct{ gatewayModelsAccountRepoStub }

func (*gatewayExcelModelsRepo) GetByID(context.Context, int64) (*service.Account, error) {
	return nil, service.ErrAccountNotFound
}

func TestGatewayExcelModelsEmptyInventoryDoesNotFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)
	id := int64(10)
	for _, platform := range []string{service.PlatformOpenAI, service.PlatformComposite} {
		for _, allowlist := range []bool{false, true} {
			for _, codex := range []bool{false, true} {
				t.Run(platform+"/"+map[bool]string{true: "allow", false: "all"}[allowlist]+"/"+map[bool]string{true: "codex", false: "models"}[codex], func(t *testing.T) {
					repo := &gatewayExcelModelsRepo{gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{1: {{ID: 11, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, ParentAccountID: &id, UpstreamProtocol: service.UpstreamProtocolExcel}}}}}
					h := newGatewayModelsHandlerForTest(repo)
					rec := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(rec)
					c.Request = httptest.NewRequest(http.MethodGet, "/models", nil)
					c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{Group: &service.Group{ID: 1, Platform: platform, ModelAllowlist: service.GroupModelAllowlist{Enabled: allowlist, Models: []string{"gpt-5"}}}})
					if codex {
						h.CodexModels(c)
					} else {
						h.Models(c)
					}
					require.Equal(t, 200, rec.Code, rec.Body.String())
					if codex {
						var body codexModelsResponseForTest
						require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
						require.Empty(t, body.Models)
					} else {
						var body gatewayModelsResponseForTest
						require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
						require.NotNil(t, body.Data)
						require.Empty(t, body.Data)
					}
				})
			}
		}
	}
}
