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
