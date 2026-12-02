package admin

import (
	"context"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type mailCodeAdminService interface {
	CreateProvider(ctx context.Context, input service.MailCodeProviderInput) (*service.MailCodeProvider, error)
	ListProviders(ctx context.Context) ([]service.MailCodeProvider, error)
	GetProvider(ctx context.Context, id int64) (*service.MailCodeProvider, error)
	GetDefaultProvider(ctx context.Context) (*service.MailCodeProvider, error)
	UpdateProvider(ctx context.Context, id int64, input service.MailCodeProviderInput) (*service.MailCodeProvider, error)
	DeleteProvider(ctx context.Context, id int64) error
	SetDefaultProvider(ctx context.Context, id int64) (*service.MailCodeProvider, error)
	TestProvider(ctx context.Context, id int64) error
	TestMailbox(ctx context.Context, providerID, mailboxID int64) error

	CreateMailbox(ctx context.Context, providerID int64, input service.MailCodeMailboxInput) (*service.MailCodeMailbox, error)
	ListMailboxes(ctx context.Context, providerID int64) ([]service.MailCodeMailbox, error)
	GetMailbox(ctx context.Context, providerID, mailboxID int64) (*service.MailCodeMailbox, error)
	UpdateMailbox(ctx context.Context, providerID, mailboxID int64, input service.MailCodeMailboxInput) (*service.MailCodeMailbox, error)
	DeleteMailbox(ctx context.Context, providerID, mailboxID int64) error
	ImportMailboxes(ctx context.Context, providerID int64, input service.MailCodeMailboxImportInput) (*service.MailCodeMailboxImportResult, error)
	ListMessages(ctx context.Context, providerID, mailboxID int64) ([]service.MailCodeMessageSummary, error)
	GetMessage(ctx context.Context, providerID, mailboxID int64, messageID string) (*service.MailCodeMessage, error)
	BindMailboxAccount(ctx context.Context, providerID, mailboxID, accountID int64) (*service.MailCodeMailbox, error)
	UnbindMailboxAccount(ctx context.Context, providerID, mailboxID int64) (*service.MailCodeMailbox, error)
}

// MailCodeHandler handles admin mail code provider/mailbox management.
type MailCodeHandler struct {
	mailCodeService mailCodeAdminService
}

func NewMailCodeHandler(mailCodeService mailCodeAdminService) *MailCodeHandler {
	return &MailCodeHandler{mailCodeService: mailCodeService}
}

type mailCodeProviderRequest struct {
	Name      string         `json:"name" binding:"required"`
	Type      string         `json:"type" binding:"required"`
	Enabled   *bool          `json:"enabled"`
	IsDefault bool           `json:"is_default"`
	Config    map[string]any `json:"config"`
}

type mailCodeProviderUpdateRequest struct {
	Name      string         `json:"name"`
	Type      string         `json:"type"`
	Enabled   *bool          `json:"enabled"`
	IsDefault bool           `json:"is_default"`
	Config    map[string]any `json:"config"`
}

type mailCodeMailboxRequest struct {
	Email       string         `json:"email" binding:"required"`
	Mailbox     string         `json:"mailbox"`
	Status      string         `json:"status" binding:"omitempty,oneof=active disabled"`
	Notes       *string        `json:"notes"`
	Metadata    map[string]any `json:"metadata"`
	Credentials map[string]any `json:"credentials"`
}

type mailCodeMailboxUpdateRequest struct {
	Email       string         `json:"email"`
	Mailbox     string         `json:"mailbox"`
	Status      string         `json:"status" binding:"omitempty,oneof=active disabled"`
	Notes       *string        `json:"notes"`
	Metadata    map[string]any `json:"metadata"`
	Credentials map[string]any `json:"credentials"`
}

type mailCodeMailboxImportRequest struct {
	Emails []string                 `json:"emails"`
	Text   string                   `json:"text"`
	Items  []mailCodeMailboxRequest `json:"items"`
}

type mailCodeBindAccountRequest struct {
	AccountID int64 `json:"account_id" binding:"required,gt=0"`
}

func (h *MailCodeHandler) ListProviders(c *gin.Context) {
	providers, err := h.mailCodeService.ListProviders(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := make([]dto.MailCodeProvider, 0, len(providers))
	for i := range providers {
		out = append(out, *dto.MailCodeProviderFromService(&providers[i]))
	}
	response.Success(c, out)
}

func (h *MailCodeHandler) GetProvider(c *gin.Context) {
	providerID, ok := parseMailCodeID(c, "provider_id", "Invalid provider ID")
	if !ok {
		return
	}
	provider, err := h.mailCodeService.GetProvider(c.Request.Context(), providerID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, dto.MailCodeProviderFromService(provider))
}

func (h *MailCodeHandler) GetDefaultProvider(c *gin.Context) {
	provider, err := h.mailCodeService.GetDefaultProvider(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, dto.MailCodeProviderFromService(provider))
}

func (h *MailCodeHandler) CreateProvider(c *gin.Context) {
	var req mailCodeProviderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request")
		return
	}
	provider, err := h.mailCodeService.CreateProvider(c.Request.Context(), service.MailCodeProviderInput{
		Name:      req.Name,
		Type:      req.Type,
		Enabled:   req.Enabled,
		IsDefault: req.IsDefault,
		Config:    req.Config,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, dto.MailCodeProviderFromService(provider))
}

func (h *MailCodeHandler) UpdateProvider(c *gin.Context) {
	providerID, ok := parseMailCodeID(c, "provider_id", "Invalid provider ID")
	if !ok {
		return
	}
	var req mailCodeProviderUpdateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request")
		return
	}
	provider, err := h.mailCodeService.UpdateProvider(c.Request.Context(), providerID, service.MailCodeProviderInput{
		Name:      req.Name,
		Type:      req.Type,
		Enabled:   req.Enabled,
		IsDefault: req.IsDefault,
		Config:    req.Config,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, dto.MailCodeProviderFromService(provider))
}

func (h *MailCodeHandler) DeleteProvider(c *gin.Context) {
	providerID, ok := parseMailCodeID(c, "provider_id", "Invalid provider ID")
	if !ok {
		return
	}
	if err := h.mailCodeService.DeleteProvider(c.Request.Context(), providerID); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"message": "Mail code provider deleted successfully"})
}

func (h *MailCodeHandler) SetDefaultProvider(c *gin.Context) {
	providerID, ok := parseMailCodeID(c, "provider_id", "Invalid provider ID")
	if !ok {
		return
	}
	provider, err := h.mailCodeService.SetDefaultProvider(c.Request.Context(), providerID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, dto.MailCodeProviderFromService(provider))
}

func (h *MailCodeHandler) TestProvider(c *gin.Context) {
	providerID, ok := parseMailCodeID(c, "provider_id", "Invalid provider ID")
	if !ok {
		return
	}
	if err := h.mailCodeService.TestProvider(c.Request.Context(), providerID); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"ok": true, "success": true, "message": "Provider test passed"})
}

func (h *MailCodeHandler) TestMailbox(c *gin.Context) {
	providerID, mailboxID, ok := h.parseProviderMailboxIDs(c)
	if !ok {
		return
	}
	if err := h.mailCodeService.TestMailbox(c.Request.Context(), providerID, mailboxID); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"success": true, "message": "Mailbox test passed"})
}

func (h *MailCodeHandler) ListMailboxes(c *gin.Context) {
	providerID, ok := parseMailCodeID(c, "provider_id", "Invalid provider ID")
	if !ok {
		return
	}
	mailboxes, err := h.mailCodeService.ListMailboxes(c.Request.Context(), providerID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := make([]dto.MailCodeMailbox, 0, len(mailboxes))
	for i := range mailboxes {
		out = append(out, *dto.MailCodeMailboxFromService(&mailboxes[i]))
	}
	response.Success(c, out)
}

func (h *MailCodeHandler) GetMailbox(c *gin.Context) {
	providerID, mailboxID, ok := h.parseProviderMailboxIDs(c)
	if !ok {
		return
	}
	mailbox, err := h.mailCodeService.GetMailbox(c.Request.Context(), providerID, mailboxID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, dto.MailCodeMailboxFromService(mailbox))
}

func (h *MailCodeHandler) CreateMailbox(c *gin.Context) {
	providerID, ok := parseMailCodeID(c, "provider_id", "Invalid provider ID")
	if !ok {
		return
	}
	var req mailCodeMailboxRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request")
		return
	}
	mailbox, err := h.mailCodeService.CreateMailbox(c.Request.Context(), providerID, service.MailCodeMailboxInput{
		Email:       req.Email,
		Mailbox:     req.Mailbox,
		Status:      req.Status,
		Notes:       req.Notes,
		Metadata:    req.Metadata,
		Credentials: req.Credentials,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, dto.MailCodeMailboxFromService(mailbox))
}

func (h *MailCodeHandler) UpdateMailbox(c *gin.Context) {
	providerID, mailboxID, ok := h.parseProviderMailboxIDs(c)
	if !ok {
		return
	}
	var req mailCodeMailboxUpdateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request")
		return
	}
	mailbox, err := h.mailCodeService.UpdateMailbox(c.Request.Context(), providerID, mailboxID, service.MailCodeMailboxInput{
		Email:       req.Email,
		Mailbox:     req.Mailbox,
		Status:      req.Status,
		Notes:       req.Notes,
		Metadata:    req.Metadata,
		Credentials: req.Credentials,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, dto.MailCodeMailboxFromService(mailbox))
}

func (h *MailCodeHandler) DeleteMailbox(c *gin.Context) {
	providerID, mailboxID, ok := h.parseProviderMailboxIDs(c)
	if !ok {
		return
	}
	if err := h.mailCodeService.DeleteMailbox(c.Request.Context(), providerID, mailboxID); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"message": "Mail code mailbox deleted successfully"})
}

func (h *MailCodeHandler) ImportMailboxes(c *gin.Context) {
	providerID, ok := parseMailCodeID(c, "provider_id", "Invalid provider ID")
	if !ok {
		return
	}
	var req mailCodeMailboxImportRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request")
		return
	}
	if len(req.Emails) > 0 || strings.TrimSpace(req.Text) != "" {
		provider, err := h.mailCodeService.GetProvider(c.Request.Context(), providerID)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		if service.MailCodeProviderRequiresCredentials(provider.Type) {
			response.BadRequest(c, "This provider requires structured mailbox items with credentials")
			return
		}
	}
	items := make([]service.MailCodeMailboxInput, 0, len(req.Items)+len(req.Emails))
	for _, email := range req.Emails {
		items = append(items, service.MailCodeMailboxInput{Email: email})
	}
	for _, email := range splitMailCodeImportText(req.Text) {
		items = append(items, service.MailCodeMailboxInput{Email: email})
	}
	for _, item := range req.Items {
		items = append(items, service.MailCodeMailboxInput{
			Email:       item.Email,
			Mailbox:     item.Mailbox,
			Status:      item.Status,
			Notes:       item.Notes,
			Metadata:    item.Metadata,
			Credentials: item.Credentials,
		})
	}
	if len(items) == 0 {
		response.BadRequest(c, "No mailboxes to import")
		return
	}
	middleware.SetAuditExtra(c, map[string]any{"requested_count": len(items), "result": "failed"})
	result, err := h.mailCodeService.ImportMailboxes(c.Request.Context(), providerID, service.MailCodeMailboxImportInput{Items: items})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	middleware.SetAuditExtra(c, map[string]any{"result": "success"})
	response.Success(c, dto.MailCodeMailboxImportResultFromService(result))
}

func (h *MailCodeHandler) ListMessages(c *gin.Context) {
	providerID, mailboxID, ok := h.parseProviderMailboxIDs(c)
	if !ok {
		return
	}
	messages, err := h.mailCodeService.ListMessages(c.Request.Context(), providerID, mailboxID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, messages)
}

func (h *MailCodeHandler) GetMessage(c *gin.Context) {
	providerID, mailboxID, ok := h.parseProviderMailboxIDs(c)
	if !ok {
		return
	}
	messageID := c.Param("message_id")
	if messageID == "" {
		messageID = c.Query("message_id")
	}
	if messageID == "" {
		response.BadRequest(c, "Invalid message ID")
		return
	}
	message, err := h.mailCodeService.GetMessage(c.Request.Context(), providerID, mailboxID, messageID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, message)
}

func (h *MailCodeHandler) BindMailboxAccount(c *gin.Context) {
	providerID, mailboxID, ok := h.parseProviderMailboxIDs(c)
	if !ok {
		return
	}
	var req mailCodeBindAccountRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request")
		return
	}
	mailbox, err := h.mailCodeService.BindMailboxAccount(c.Request.Context(), providerID, mailboxID, req.AccountID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, dto.MailCodeMailboxFromService(mailbox))
}

func (h *MailCodeHandler) UnbindMailboxAccount(c *gin.Context) {
	providerID, mailboxID, ok := h.parseProviderMailboxIDs(c)
	if !ok {
		return
	}
	mailbox, err := h.mailCodeService.UnbindMailboxAccount(c.Request.Context(), providerID, mailboxID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, dto.MailCodeMailboxFromService(mailbox))
}

func splitMailCodeImportText(text string) []string {
	fields := strings.FieldsFunc(text, func(r rune) bool {
		return r == '\n' || r == '\r' || r == ',' || r == ';' || r == '\t' || r == ' '
	})
	items := make([]string, 0, len(fields))
	for _, field := range fields {
		if trimmed := strings.TrimSpace(field); trimmed != "" {
			items = append(items, trimmed)
		}
	}
	return items
}

func (h *MailCodeHandler) parseProviderMailboxIDs(c *gin.Context) (int64, int64, bool) {
	providerID, ok := parseMailCodeID(c, "provider_id", "Invalid provider ID")
	if !ok {
		return 0, 0, false
	}
	mailboxID, ok := parseMailCodeID(c, "mailbox_id", "Invalid mailbox ID")
	if !ok {
		return 0, 0, false
	}
	return providerID, mailboxID, true
}

func parseMailCodeID(c *gin.Context, paramName, message string) (int64, bool) {
	raw := c.Param(paramName)
	if raw == "" && (paramName == "provider_id" || paramName == "mailbox_id") {
		raw = c.Param("id")
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, message)
		return 0, false
	}
	return id, true
}
