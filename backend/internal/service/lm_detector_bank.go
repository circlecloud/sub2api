package service

import (
	"errors"
	"io/fs"
	"net"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/lmdetector"
)

var ErrLMDetectorBankUnavailable = errors.New("LM Detector reference package unavailable")
var ErrLMDetectorBankNotConfigured = errors.New("LM Detector reference package not configured")
var ErrLMDetectorBankInvalidFormat = errors.New("LM Detector reference package format is incompatible")
var ErrLMDetectorBankTooLarge = errors.New("LM Detector reference ZIP exceeds the size limit")
var ErrLMDetectorBankDownload = errors.New("LM Detector reference download failed")

// LMDetectorBankErrorCode classifies failures without exposing storage or network details.
func LMDetectorBankErrorCode(err error) string {
	var pathErr *fs.PathError
	var netErr net.Error
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrLMDetectorBankInvalidFormat):
		return "bank_invalid_format"
	case errors.Is(err, ErrLMDetectorBankTooLarge):
		return "bank_too_large"
	case errors.Is(err, ErrLMDetectorBankDownload):
		return "bank_download_failed"
	case errors.Is(err, ErrLMDetectorBankUnavailable), errors.Is(err, ErrLMDetectorBankNotConfigured):
		return "bank_unavailable"
	case errors.As(err, &pathErr), errors.As(err, &netErr):
		return "bank_storage_unavailable"
	default:
		return "bank_update_failed"
	}
}

type LMDetectorBankStatus struct {
	Engine            string               `json:"engine"`
	Metadata          *lmdetector.Metadata `json:"metadata,omitempty"`
	Models            []string             `json:"models"`
	Hash              string               `json:"hash"`
	Available         bool                 `json:"available"`
	Configured        bool                 `json:"configured"`
	LastCheckedAt     *time.Time           `json:"last_checked_at"`
	LastUpdatedAt     *time.Time           `json:"last_updated_at"`
	Source            string               `json:"source"`
	Error             string               `json:"error"`
	ErrorCode         string               `json:"error_code"`
	UpdateError       string               `json:"update_error"`
	UpdateErrorCode   string               `json:"update_error_code"`
	AutoUpdateEnabled bool                 `json:"auto_update_enabled"`
}
