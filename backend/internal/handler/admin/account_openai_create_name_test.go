package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type openAICreateNameService struct {
	*stubAdminService
	created *service.CreateAccountInput
}

func (s *openAICreateNameService) CreateAccount(_ context.Context, input *service.CreateAccountInput) (*service.Account, error) {
	s.created = input
	return &service.Account{ID: 1, Name: input.Name, Platform: input.Platform, Type: input.Type}, nil
}
func TestAccountCreateEmailNameOnlyOpenAI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		label, platform, name, email, want string
		status                             int
	}{
		{"openai blank", "openai", "", "person@example.com", "person@example.com", 200},
		{"openai whitespace", "openai", "  ", "person@example.com", "person@example.com", 200},
		{"openai custom", "openai", "Custom", "person@example.com", "Custom", 200},
		{"openai unknown", "openai", "", "", "", 400},
		{"anthropic blank", "anthropic", "", "person@example.com", "", 400},
		{"gemini blank", "gemini", "", "person@example.com", "", 400},
		{"grok blank", "grok", "", "person@example.com", "", 400},
		{"anthropic custom", "anthropic", "Custom", "person@example.com", "Custom", 200},
	} {
		t.Run(tc.label, func(t *testing.T) {
			svc := &openAICreateNameService{stubAdminService: newStubAdminService()}
			h := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
			r := gin.New()
			r.POST("/accounts", h.Create)
			body, err := json.Marshal(map[string]any{"platform": tc.platform, "name": tc.name, "type": "oauth", "credentials": map[string]any{"email": tc.email}})
			require.NoError(t, err)
			req := httptest.NewRequest(http.MethodPost, "/accounts", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			res := httptest.NewRecorder()
			r.ServeHTTP(res, req)
			require.Equal(t, tc.status, res.Code, res.Body.String())
			if tc.status == 200 {
				require.NotNil(t, svc.created)
				require.Equal(t, tc.want, svc.created.Name)
			} else {
				require.Nil(t, svc.created)
			}
		})
	}
}

func TestCodexCreateNameUsesEmailForBlankName(t *testing.T) {
	item := &codexImportAccount{Email: "person@example.com", Name: "Session display name"}
	require.Equal(t, "person@example.com", buildCodexCreateAccountName("  ", item, 1, 1))
	require.Equal(t, "Custom", buildCodexCreateAccountName("Custom", item, 1, 1))
	require.Equal(t, "Session display name", buildCodexCreateAccountName("", &codexImportAccount{Name: "Session display name"}, 1, 1))
}
