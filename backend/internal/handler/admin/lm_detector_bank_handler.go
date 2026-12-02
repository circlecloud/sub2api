package admin

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// LMDetectorBankHandler manages the server-owned LM Detector reference ZIP.
type LMDetectorBankHandler struct{ settings *service.SettingService }

func NewLMDetectorBankHandler(settings *service.SettingService) *LMDetectorBankHandler {
	return &LMDetectorBankHandler{settings: settings}
}

func publicBankStatus(status service.LMDetectorBankStatus) service.LMDetectorBankStatus {
	if status.Models == nil {
		status.Models = []string{}
	}
	status.Error, status.ErrorCode = publicBankError(status.Error, status.ErrorCode)
	status.UpdateError, status.UpdateErrorCode = publicBankError(status.UpdateError, status.UpdateErrorCode)
	status.Source = publicBankSource(status.Source)
	if status.Metadata != nil {
		metadata := *status.Metadata
		metadata.Source = publicBankSource(metadata.Source)
		status.Metadata = &metadata
	}
	return status
}
func publicBankSource(source string) string {
	if u, err := url.Parse(source); err == nil && u.Scheme == "https" && u.Host != "" {
		return (&url.URL{Scheme: u.Scheme, Host: u.Host}).String()
	}
	if source != "" {
		return "upload"
	}
	return ""
}
func publicBankError(message, code string) (string, string) {
	if message == "" {
		return "", ""
	}
	if _, ok := bankErrorMessages[code]; !ok {
		code = "bank_update_failed"
	}
	return bankErrorMessages[code], code
}

var bankErrorMessages = map[string]string{
	"bank_invalid_format":      "Reference ZIP format is incompatible",
	"bank_too_large":           "Reference ZIP exceeds the size limit",
	"bank_download_failed":     "Reference download failed; the current package is retained",
	"bank_storage_unavailable": "Reference package storage is unavailable",
	"bank_unavailable":         "Reference package is unavailable",
	"bank_update_failed":       "Reference package operation failed; the current package is retained",
}

func bankError(c *gin.Context, status int, code string) {
	response.ErrorWithDetails(c, status, bankErrorMessages[code], code, nil)
}
func (h *LMDetectorBankHandler) available(c *gin.Context) bool {
	if h == nil || h.settings == nil {
		bankError(c, http.StatusServiceUnavailable, "bank_unavailable")
		return false
	}
	return true
}
func (h *LMDetectorBankHandler) Status(c *gin.Context) {
	if !h.available(c) {
		return
	}
	response.Success(c, publicBankStatus(h.settings.LMDetectorBankStatus(c.Request.Context())))
}
func (h *LMDetectorBankHandler) Import(c *gin.Context) {
	if !h.available(c) {
		return
	}
	h.importReferenceZIP(c)
}

// Update only downloads the pinned server-owned reference source.
func (h *LMDetectorBankHandler) Update(c *gin.Context) {
	if c.Request.URL.RawQuery != "" {
		response.Error(c, http.StatusBadRequest, "Reference package update does not accept parameters")
		return
	}
	if c.Request.Body != nil {
		decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1024))
		decoder.DisallowUnknownFields()
		var input struct{}
		if err := decoder.Decode(&input); err != nil && err != io.EOF {
			response.Error(c, http.StatusBadRequest, "Reference package update expects an empty object")
			return
		}
		var extra any
		if err := decoder.Decode(&extra); err != io.EOF {
			response.Error(c, http.StatusBadRequest, "Reference package update expects an empty object")
			return
		}
	}
	if !h.available(c) {
		return
	}
	status, err := h.settings.UpdateLMDetectorBank(c.Request.Context(), nil, 0)
	if err != nil {
		bankError(c, http.StatusBadGateway, service.LMDetectorBankErrorCode(err))
		return
	}
	response.Success(c, publicBankStatus(status))
}
