package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/setup"
	"github.com/gin-gonic/gin"
)

type openAIWebSearchRequest struct {
	Query       string `json:"query"`
	Input       string `json:"input"`
	Prompt      string `json:"prompt"`
	SessionHash string `json:"session_hash"`
}

type openAIEditableFileGenerationRequest struct {
	Prompt       string   `json:"prompt"`
	Input        string   `json:"input"`
	Base64Images []string `json:"base64_images"`
	SessionHash  string   `json:"session_hash"`
	ClientTaskID string   `json:"client_task_id"`
}

func (h *OpenAIGatewayHandler) Search(c *gin.Context) {
	if h == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"type": "api_error", "message": "OpenAI gateway service is unavailable"}})
		return
	}
	if h.gatewayService == nil {
		h.errorResponse(c, http.StatusServiceUnavailable, "api_error", "OpenAI gateway service is unavailable")
		return
	}
	apiKey, ok := middleware.GetAPIKeyFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return
	}
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusInternalServerError, "api_error", "User context not found")
		return
	}
	var req openAIWebSearchRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Invalid request body")
		return
	}
	query := firstNonEmptyOpenAIWebTaskString(req.Query, req.Input, req.Prompt)
	if query == "" {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "query is required")
		return
	}
	auditBody, err := openAIWebTaskAuditBody(query)
	if err != nil {
		h.errorResponse(c, http.StatusInternalServerError, "api_error", "Failed to prepare prompt audit input")
		return
	}
	if decision := h.checkSecurityAudit(c, nil, apiKey, subject, service.ContentModerationProtocolOpenAIWebTask, "", auditBody); decision != nil && !decision.AllowNextStage {
		h.openAISecurityAuditError(c, decision)
		return
	}
	result, err := h.gatewayService.SearchOpenAIWebBackend(c.Request.Context(), service.OpenAIWebSearchInput{
		GroupID:     apiKey.GroupID,
		Query:       query,
		SessionHash: strings.TrimSpace(req.SessionHash),
	})
	if err != nil {
		h.handleOpenAIWebTaskError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (h *OpenAIGatewayHandler) PPTGenerations(c *gin.Context) {
	h.editableFileGenerations(c, service.EditableFileTaskKindPPT)
}

func (h *OpenAIGatewayHandler) PSDGenerations(c *gin.Context) {
	h.editableFileGenerations(c, service.EditableFileTaskKindPSD)
}

func (h *OpenAIGatewayHandler) EditableFileTasks(c *gin.Context) {
	if h == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"type": "api_error", "message": "OpenAI gateway service is unavailable"}})
		return
	}
	if h.gatewayService == nil {
		h.errorResponse(c, http.StatusServiceUnavailable, "api_error", "OpenAI gateway service is unavailable")
		return
	}
	apiKey, ok := middleware.GetAPIKeyFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return
	}
	tasks, missingIDs, err := h.gatewayService.ListEditableFileTasks(c.Request.Context(), setup.GetDataDir(), openAIEditableFileTaskOwnerID(apiKey), parseOpenAIEditableFileTaskIDs(c.Query("ids")))
	if err != nil {
		h.errorResponse(c, http.StatusInternalServerError, "api_error", "Failed to list editable file tasks")
		return
	}
	c.JSON(http.StatusOK, gin.H{"object": "list", "data": service.NewEditableFileTaskPublicViews(tasks), "missing_ids": missingIDs})
}

func (h *OpenAIGatewayHandler) EditableFileDownload(c *gin.Context) {
	if h == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"type": "not_found_error", "message": "File not found"}})
		return
	}
	filePath := strings.TrimPrefix(c.Param("file_path"), "/")
	if filePath == "" {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "file path is required")
		return
	}
	resolved, err := service.ResolveEditableFileDownloadPath(setup.GetDataDir(), filePath)
	if err != nil {
		h.errorResponse(c, http.StatusNotFound, "not_found_error", "File not found")
		return
	}
	c.File(resolved)
}

func (h *OpenAIGatewayHandler) editableFileGenerations(c *gin.Context, kind service.EditableFileTaskKind) {
	if h == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"type": "api_error", "message": "OpenAI gateway service is unavailable"}})
		return
	}
	if h.gatewayService == nil {
		h.errorResponse(c, http.StatusServiceUnavailable, "api_error", "OpenAI gateway service is unavailable")
		return
	}
	apiKey, ok := middleware.GetAPIKeyFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return
	}
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusInternalServerError, "api_error", "User context not found")
		return
	}
	var req openAIEditableFileGenerationRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Invalid request body")
		return
	}
	prompt := firstNonEmptyOpenAIWebTaskString(req.Prompt, req.Input)
	if prompt == "" {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "prompt is required")
		return
	}
	if kind == service.EditableFileTaskKindPSD && len(trimNonEmptyOpenAIWebStrings(req.Base64Images)) == 0 {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "psd generations require at least one base64_images item")
		return
	}
	auditBody, err := openAIWebTaskAuditBody(prompt)
	if err != nil {
		h.errorResponse(c, http.StatusInternalServerError, "api_error", "Failed to prepare prompt audit input")
		return
	}
	var legacyModerationBody []byte
	if len(req.Base64Images) > 0 {
		legacyModerationBody, err = service.BuildOpenAIWebTaskModerationBody(prompt, req.Base64Images)
		if err != nil {
			h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", err.Error())
			return
		}
	}
	if decision := h.checkSecurityAuditWithLegacyModerationBody(c, nil, apiKey, subject, service.ContentModerationProtocolOpenAIWebTask, "", auditBody, legacyModerationBody); decision != nil && !decision.AllowNextStage {
		h.openAISecurityAuditError(c, decision)
		return
	}
	result, err := h.gatewayService.GenerateOpenAIEditableFile(c.Request.Context(), setup.GetDataDir(), kind, service.OpenAIEditableFileGenerationInput{
		GroupID:      apiKey.GroupID,
		OwnerID:      openAIEditableFileTaskOwnerID(apiKey),
		ClientTaskID: strings.TrimSpace(req.ClientTaskID),
		Prompt:       prompt,
		Base64Images: req.Base64Images,
		SessionHash:  strings.TrimSpace(req.SessionHash),
	})
	if err != nil {
		h.handleOpenAIWebTaskError(c, err)
		return
	}
	c.JSON(http.StatusOK, service.NewEditableFileTaskPublicView(result.Task))
}

func openAIWebTaskAuditBody(prompt string) ([]byte, error) {
	return json.Marshal(struct {
		Prompt string `json:"prompt"`
	}{Prompt: strings.TrimSpace(prompt)})
}

func (h *OpenAIGatewayHandler) handleOpenAIWebTaskError(c *gin.Context, err error) {
	if errors.Is(err, service.ErrNoAvailableAccounts) {
		h.errorResponse(c, http.StatusServiceUnavailable, "api_error", "No available OpenAI Web backend accounts")
		return
	}
	h.errorResponse(c, http.StatusBadGateway, "api_error", err.Error())
}

func firstNonEmptyOpenAIWebTaskString(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func trimNonEmptyOpenAIWebStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func openAIEditableFileTaskOwnerID(apiKey *service.APIKey) string {
	if apiKey == nil {
		return ""
	}
	if apiKey.ID > 0 {
		return "api_key:" + strconv.FormatInt(apiKey.ID, 10)
	}
	if apiKey.UserID > 0 {
		return "user:" + strconv.FormatInt(apiKey.UserID, 10)
	}
	return ""
}

func parseOpenAIEditableFileTaskIDs(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if id := strings.TrimSpace(part); id != "" {
			out = append(out, id)
		}
	}
	return out
}
