package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func setupMailCodeRouter(fake *stubMailCodeAdminService) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	h := NewMailCodeHandler(fake)
	router.POST("/providers", h.CreateProvider)
	router.POST("/providers/:provider_id/mailboxes/import", h.ImportMailboxes)
	router.POST("/providers/:provider_id/mailboxes", h.CreateMailbox)
	router.PUT("/providers/:provider_id/mailboxes/:mailbox_id", h.UpdateMailbox)
	router.POST("/providers/:provider_id/mailboxes/:mailbox_id/test", h.TestMailbox)
	router.POST("/providers/:provider_id/test", h.TestProvider)
	router.POST("/providers/:provider_id/mailboxes/:mailbox_id/bind", h.BindMailboxAccount)
	return router
}

func TestMailCodeHandlerCreateProviderValidatesRequiredFields(t *testing.T) {
	fake := &stubMailCodeAdminService{}
	router := setupMailCodeRouter(fake)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/providers", strings.NewReader(`{"type":"inbucket"}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Zero(t, fake.createProviderCalls)
}

func TestMailCodeHandlerImportMailboxesValidatesItems(t *testing.T) {
	fake := &stubMailCodeAdminService{}
	router := setupMailCodeRouter(fake)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/providers/1/mailboxes/import", strings.NewReader(`{"items":[]}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Zero(t, fake.importMailboxesCalls)
}

func TestMailCodeHandlerTestProviderReturnsFrontendSuccessContract(t *testing.T) {
	fake := &stubMailCodeAdminService{}
	router := setupMailCodeRouter(fake)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/providers/1/test", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"success":true`)
	require.Contains(t, rec.Body.String(), `"ok":true`)
	require.Contains(t, rec.Body.String(), `"message":"Provider test passed"`)
}

func TestMailCodeHandlerMailboxTestUsesSuccessContract(t *testing.T) {
	fake := &stubMailCodeAdminService{}
	router := setupMailCodeRouter(fake)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/providers/1/mailboxes/2/test", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"success":true`)
	require.Equal(t, 1, fake.testMailboxCalls)
	fake.testMailboxError = service.NewTerminalMailCodeError("MAIL_CODE_AUTH_FAILED", "mailbox authentication failed")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/providers/1/mailboxes/2/test", nil))
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "mailbox authentication failed")
}

func TestMailCodeHandlerMailboxRequestsPassCredentialsAndReturnPublicDTO(t *testing.T) {
	fake := &stubMailCodeAdminService{providerType: service.MailCodeProviderTypeOutlook}
	router := setupMailCodeRouter(fake)
	for _, tc := range []struct{ method, path string }{{http.MethodPost, "/providers/1/mailboxes"}, {http.MethodPut, "/providers/1/mailboxes/2"}} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{"email":"one@example.com","credentials":{"client_id":"public-client","refresh_token":"refresh-canary"}}`))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "refresh-canary", fake.lastMailboxInput.Credentials["refresh_token"])
		require.Contains(t, rec.Body.String(), `"credentials_configured":true`)
		require.Contains(t, rec.Body.String(), `"oauth_client_id":"public-client"`)
		require.NotContains(t, rec.Body.String(), "refresh-canary")
		require.NotContains(t, rec.Body.String(), "refresh_token")
	}
}

func TestMailCodeHandlerCredentialsImportRequiresStructuredItems(t *testing.T) {
	for _, providerType := range []string{service.MailCodeProviderTypeOutlook, service.MailCodeProviderTypeIMAP} {
		for _, body := range []string{`{"text":"one@example.com----password-canary----refresh-canary"}`, `{"emails":["one@example.com----refresh-canary"]}`} {
			fake := &stubMailCodeAdminService{providerType: providerType}
			router := setupMailCodeRouter(fake)
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/providers/1/mailboxes/import", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(rec, req)
			require.Equal(t, http.StatusBadRequest, rec.Code)
			require.Zero(t, fake.importMailboxesCalls)
			require.NotContains(t, rec.Body.String(), "canary")
		}
	}
	fake := &stubMailCodeAdminService{providerType: service.MailCodeProviderTypeOutlook, importResult: &service.MailCodeMailboxImportResult{Created: 1, Mailboxes: []service.MailCodeMailbox{{ProviderType: service.MailCodeProviderTypeOutlook, Credentials: map[string]any{"client_id": "public-client", "refresh_token": "refresh-canary"}}}}}
	router := setupMailCodeRouter(fake)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/providers/1/mailboxes/import", strings.NewReader(`{"items":[{"email":"one@example.com","credentials":{"client_id":"public-client","refresh_token":"refresh-canary"}}]}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "refresh-canary", fake.lastImportMailboxesInput.Items[0].Credentials["refresh_token"])
	require.NotContains(t, rec.Body.String(), "refresh-canary")
	require.NotContains(t, rec.Body.String(), "refresh_token")
}

func TestMailCodeHandlerMalformedCredentialRequestsHaveSafeErrors(t *testing.T) {
	fake := &stubMailCodeAdminService{}
	router := setupMailCodeRouter(fake)
	for _, body := range []string{`{"items":[{"email":"one@example.com","credentials":"refresh-canary"}]}`, `{"items":[{"email":{"token":"secret-canary"}}]}`} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/providers/1/mailboxes/import", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.NotContains(t, rec.Body.String(), "canary")
	}
}

func TestMailCodeHandlerBindMailboxAccountValidatesAccountID(t *testing.T) {
	fake := &stubMailCodeAdminService{}
	router := setupMailCodeRouter(fake)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/providers/1/mailboxes/2/bind", strings.NewReader(`{"account_id":0}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Zero(t, fake.bindMailboxAccountCalls)
}

type stubMailCodeAdminService struct {
	providerType             string
	testMailboxCalls         int
	testMailboxError         error
	lastMailboxInput         service.MailCodeMailboxInput
	importResult             *service.MailCodeMailboxImportResult
	createProviderCalls      int
	importMailboxesCalls     int
	bindMailboxAccountCalls  int
	lastCreateProviderInput  service.MailCodeProviderInput
	lastImportMailboxesInput service.MailCodeMailboxImportInput
}

func (s *stubMailCodeAdminService) CreateProvider(_ context.Context, input service.MailCodeProviderInput) (*service.MailCodeProvider, error) {
	s.createProviderCalls++
	s.lastCreateProviderInput = input
	return &service.MailCodeProvider{ID: 1, Name: input.Name, Type: input.Type, Enabled: true, Config: input.Config}, nil
}

func (s *stubMailCodeAdminService) ListProviders(context.Context) ([]service.MailCodeProvider, error) {
	return nil, nil
}

func (s *stubMailCodeAdminService) GetProvider(context.Context, int64) (*service.MailCodeProvider, error) {
	providerType := s.providerType
	if providerType == "" {
		providerType = service.MailCodeProviderTypeInbucket
	}
	return &service.MailCodeProvider{ID: 1, Name: "main", Type: providerType, Enabled: true, Config: map[string]any{}}, nil
}

func (s *stubMailCodeAdminService) GetDefaultProvider(context.Context) (*service.MailCodeProvider, error) {
	return &service.MailCodeProvider{ID: 1, Name: "main", Type: service.MailCodeProviderTypeInbucket, Enabled: true, IsDefault: true, Config: map[string]any{}}, nil
}

func (s *stubMailCodeAdminService) UpdateProvider(_ context.Context, id int64, input service.MailCodeProviderInput) (*service.MailCodeProvider, error) {
	return &service.MailCodeProvider{ID: id, Name: input.Name, Type: input.Type, Enabled: true, Config: input.Config}, nil
}

func (s *stubMailCodeAdminService) DeleteProvider(context.Context, int64) error { return nil }

func (s *stubMailCodeAdminService) SetDefaultProvider(_ context.Context, id int64) (*service.MailCodeProvider, error) {
	return &service.MailCodeProvider{ID: id, Name: "main", Type: service.MailCodeProviderTypeInbucket, Enabled: true, IsDefault: true, Config: map[string]any{}}, nil
}

func (s *stubMailCodeAdminService) TestProvider(context.Context, int64) error { return nil }
func (s *stubMailCodeAdminService) TestMailbox(context.Context, int64, int64) error {
	s.testMailboxCalls++
	return s.testMailboxError
}

func (s *stubMailCodeAdminService) CreateMailbox(_ context.Context, providerID int64, input service.MailCodeMailboxInput) (*service.MailCodeMailbox, error) {
	s.lastMailboxInput = input
	return &service.MailCodeMailbox{ID: 1, ProviderID: providerID, ProviderType: s.providerType, Credentials: input.Credentials, Email: input.Email, Mailbox: input.Mailbox, Status: service.MailCodeMailboxStatusActive, Metadata: input.Metadata}, nil
}

func (s *stubMailCodeAdminService) ListMailboxes(context.Context, int64) ([]service.MailCodeMailbox, error) {
	return nil, nil
}

func (s *stubMailCodeAdminService) GetMailbox(_ context.Context, providerID, mailboxID int64) (*service.MailCodeMailbox, error) {
	return &service.MailCodeMailbox{ID: mailboxID, ProviderID: providerID, Email: "user@example.com", Mailbox: "user", Status: service.MailCodeMailboxStatusActive, Metadata: map[string]any{}}, nil
}

func (s *stubMailCodeAdminService) UpdateMailbox(_ context.Context, providerID, mailboxID int64, input service.MailCodeMailboxInput) (*service.MailCodeMailbox, error) {
	s.lastMailboxInput = input
	return &service.MailCodeMailbox{ID: mailboxID, ProviderID: providerID, ProviderType: s.providerType, Credentials: input.Credentials, Email: input.Email, Mailbox: input.Mailbox, Status: service.MailCodeMailboxStatusActive, Metadata: input.Metadata}, nil
}

func (s *stubMailCodeAdminService) DeleteMailbox(context.Context, int64, int64) error { return nil }

func (s *stubMailCodeAdminService) ImportMailboxes(_ context.Context, _ int64, input service.MailCodeMailboxImportInput) (*service.MailCodeMailboxImportResult, error) {
	s.importMailboxesCalls++
	s.lastImportMailboxesInput = input
	if s.importResult != nil {
		return s.importResult, nil
	}
	return &service.MailCodeMailboxImportResult{}, nil
}

func (s *stubMailCodeAdminService) ListMessages(context.Context, int64, int64) ([]service.MailCodeMessageSummary, error) {
	return nil, nil
}

func (s *stubMailCodeAdminService) GetMessage(context.Context, int64, int64, string) (*service.MailCodeMessage, error) {
	return &service.MailCodeMessage{}, nil
}

func (s *stubMailCodeAdminService) BindMailboxAccount(_ context.Context, providerID, mailboxID, accountID int64) (*service.MailCodeMailbox, error) {
	s.bindMailboxAccountCalls++
	return &service.MailCodeMailbox{ID: mailboxID, ProviderID: providerID, BoundAccountID: &accountID, Email: "user@example.com", Mailbox: "user", Status: service.MailCodeMailboxStatusActive, Metadata: map[string]any{}}, nil
}

func (s *stubMailCodeAdminService) UnbindMailboxAccount(_ context.Context, providerID, mailboxID int64) (*service.MailCodeMailbox, error) {
	return &service.MailCodeMailbox{ID: mailboxID, ProviderID: providerID, Email: "user@example.com", Mailbox: "user", Status: service.MailCodeMailboxStatusActive, Metadata: map[string]any{}}, nil
}
