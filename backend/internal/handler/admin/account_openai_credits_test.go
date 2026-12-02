package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type openAICreditsAdminStub struct {
	*stubAdminService
	account *service.Account
	updates map[string]any
}

func (s *openAICreditsAdminStub) GetAccount(context.Context, int64) (*service.Account, error) {
	return s.account, nil
}

func (s *openAICreditsAdminStub) UpdateAccountExtra(_ context.Context, _ int64, updates map[string]any) error {
	s.updates = updates
	for key, value := range updates {
		s.account.Extra[key] = value
	}
	return nil
}

func TestSetOpenAICredits(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name, body  string
		unsupported bool
		status      int
	}{
		{"enable", `{"allow_credits":true}`, false, 200},
		{"disable", `{"allow_credits":false}`, false, 200},
		{"missing", `{}`, false, 400},
		{"null", `{"allow_credits":null}`, false, 400},
		{"string", `{"allow_credits":"true"}`, false, 400},
		{"number", `{"allow_credits":1}`, false, 400},
		{"unsupported", `{"allow_credits":true}`, true, 400},
		{"unsupported disable", `{"allow_credits":false}`, true, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			until := time.Now().Add(time.Hour)
			account := &service.Account{ID: 12, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, RateLimitResetAt: &until,
				Extra: map[string]any{"unrelated": "preserved", "codex_credits_snapshot": "concurrent observation"}}
			if tc.unsupported {
				account.Type = service.AccountTypeAPIKey
			}
			stub := &openAICreditsAdminStub{stubAdminService: newStubAdminService(), account: account}
			h := NewAccountHandler(stub, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
			router := gin.New()
			router.PUT("/accounts/:id/openai-credits", h.SetOpenAICredits)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/accounts/12/openai-credits", strings.NewReader(tc.body)))
			require.Equal(t, tc.status, rec.Code, rec.Body.String())
			if tc.status != http.StatusOK {
				require.Nil(t, stub.updates)
				return
			}
			require.Len(t, stub.updates, 1)
			require.Equal(t, "preserved", account.Extra["unrelated"])
			require.Equal(t, "concurrent observation", account.Extra["codex_credits_snapshot"])
			require.Equal(t, &until, account.RateLimitResetAt)
			var envelope struct {
				Data struct {
					ID    int64          `json:"id"`
					Extra map[string]any `json:"extra"`
				} `json:"data"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &envelope))
			require.Equal(t, account.ID, envelope.Data.ID)
			require.Equal(t, tc.name == "enable", envelope.Data.Extra[service.OpenAIAllowCreditsExtraKey])
		})
	}
}
