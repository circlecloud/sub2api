//go:build unit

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

type privacyAdminServiceStub struct {
	*stubAdminService
	account          *service.Account
	openAICalls      int
	antigravityCalls int
	mode             string
}

func (s *privacyAdminServiceStub) GetAccount(context.Context, int64) (*service.Account, error) {
	return s.account, nil
}

func (s *privacyAdminServiceStub) ForceOpenAIPrivacy(context.Context, *service.Account) string {
	s.openAICalls++
	return s.mode
}

func (s *privacyAdminServiceStub) ForceAntigravityPrivacy(context.Context, *service.Account) string {
	s.antigravityCalls++
	return s.mode
}

func TestAccountHandler_SetPrivacy_AccountTypes(t *testing.T) {
	for _, tc := range []struct {
		name             string
		platform         string
		accountType      string
		mode             string
		wantStatus       int
		openAICalls      int
		antigravityCalls int
	}{
		{"openai_oauth", service.PlatformOpenAI, service.AccountTypeOAuth, service.PrivacyModeTrainingOff, http.StatusOK, 1, 0},
		{"openai_web", service.PlatformOpenAI, service.AccountTypeWeb, service.PrivacyModeTrainingOff, http.StatusOK, 1, 0},
		{"antigravity_oauth", service.PlatformAntigravity, service.AccountTypeOAuth, "privacy_set", http.StatusOK, 0, 1},
		{"openai_apikey", service.PlatformOpenAI, service.AccountTypeAPIKey, "", http.StatusBadRequest, 0, 0},
		{"other_web", service.PlatformAntigravity, service.AccountTypeWeb, "", http.StatusBadRequest, 0, 0},
		{"other_oauth", service.PlatformAnthropic, service.AccountTypeOAuth, "", http.StatusBadRequest, 0, 0},
		{"web_missing_token", service.PlatformOpenAI, service.AccountTypeWeb, "", http.StatusBadRequest, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &privacyAdminServiceStub{
				stubAdminService: newStubAdminService(),
				account:          &service.Account{ID: 42, Platform: tc.platform, Type: tc.accountType},
				mode:             tc.mode,
			}
			handler := &AccountHandler{adminService: svc}
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/42/set-privacy", nil)
			ctx.Params = gin.Params{{Key: "id", Value: "42"}}

			handler.SetPrivacy(ctx)

			require.Equal(t, tc.wantStatus, recorder.Code, recorder.Body.String())
			require.Equal(t, tc.openAICalls, svc.openAICalls)
			require.Equal(t, tc.antigravityCalls, svc.antigravityCalls)
		})
	}
}
