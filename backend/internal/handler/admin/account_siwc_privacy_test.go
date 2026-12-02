package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type siwcPrivacyAdminStub struct {
	service.AdminService
	account      *service.Account
	privateCalls int
}

func (s *siwcPrivacyAdminStub) GetAccount(context.Context, int64) (*service.Account, error) {
	return s.account, nil
}
func (s *siwcPrivacyAdminStub) ForceOpenAIPrivacy(context.Context, *service.Account) string {
	s.privateCalls++
	return "training_disabled"
}

func TestSIWCExplicitPrivacyRejectsEachAccountBeforePrivateClient(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, state := range []string{"authorized", "revoked", ""} {
		admin := &siwcPrivacyAdminStub{account: &service.Account{ID: 10, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Credentials: map[string]any{"oauth_flow": "siwc", "siwc_authorization_status": state, "access_token": "synthetic-private-token"}}}
		handler := &AccountHandler{adminService: admin}
		router := gin.New()
		router.POST("/accounts/:id/set-privacy", handler.SetPrivacy)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/accounts/10/set-privacy", nil))
		require.Equal(t, http.StatusBadRequest, response.Code)
		require.Contains(t, response.Body.String(), "OPENAI_SIWC_PRIVACY_UNSUPPORTED")
		require.Zero(t, admin.privateCalls)
		require.NotContains(t, response.Body.String(), "synthetic-private-token")
	}
}
