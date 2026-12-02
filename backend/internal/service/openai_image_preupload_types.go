package service

import (
	"context"
	"errors"
	"time"
)

const (
	OpenAIImagePreuploadStatusUploading = "uploading"
	OpenAIImagePreuploadStatusReady     = "ready"
	OpenAIImagePreuploadStatusFailed    = "failed"
)

var ErrOpenAIImagePreuploadNotFound = errors.New("openai image preupload not found")

type OpenAIImagePreuploadSession struct {
	ID           string         `json:"id,omitempty"`
	Owner        string         `json:"owner"`
	Account      string         `json:"account"`
	RefIDs       []string       `json:"ref_ids,omitempty"`
	Metadata     map[string]any `json:"metadata,omitempty"`
	Status       string         `json:"status"`
	ErrorMessage string         `json:"error_message,omitempty"`
	Expires      time.Time      `json:"expires"`
}

type OpenAIImagePreuploadFile struct {
	RefID          string         `json:"ref_id,omitempty"`
	Owner          string         `json:"owner"`
	Account        string         `json:"account"`
	UpstreamFileID string         `json:"upstream_file_id"`
	Metadata       map[string]any `json:"metadata"`
	Status         string         `json:"status"`
	ErrorMessage   string         `json:"error_message,omitempty"`
	Expires        time.Time      `json:"expires"`
}

type OpenAIImagePreuploadUploadedFile struct {
	RefID          string         `json:"ref_id"`
	UpstreamFileID string         `json:"upstream_file_id"`
	Metadata       map[string]any `json:"metadata"`
}

type OpenAIImagePreuploadStore interface {
	StoreUploading(ctx context.Context, session OpenAIImagePreuploadSession, files []OpenAIImagePreuploadFile, ttl time.Duration) error
	StoreReady(ctx context.Context, sessionID string, uploaded []OpenAIImagePreuploadUploadedFile, ttl time.Duration) error
	StoreFailed(ctx context.Context, sessionID string, message string, ttl time.Duration) error
	GetFilesByRefIDs(ctx context.Context, refIDs []string) ([]OpenAIImagePreuploadFile, error)
}
