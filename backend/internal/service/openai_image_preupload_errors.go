package service

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/redis/go-redis/v9"
)

type OpenAIImagePreuploadErrorKind string

const (
	OpenAIImagePreuploadErrorUnknown          OpenAIImagePreuploadErrorKind = ""
	OpenAIImagePreuploadErrorInvalidRef       OpenAIImagePreuploadErrorKind = "invalid_ref"
	OpenAIImagePreuploadErrorMissing          OpenAIImagePreuploadErrorKind = "missing"
	OpenAIImagePreuploadErrorExpired          OpenAIImagePreuploadErrorKind = "expired"
	OpenAIImagePreuploadErrorStoreUnavailable OpenAIImagePreuploadErrorKind = "store_unavailable"
	OpenAIImagePreuploadErrorUploading        OpenAIImagePreuploadErrorKind = "uploading"
	OpenAIImagePreuploadErrorFailed           OpenAIImagePreuploadErrorKind = "failed"
	OpenAIImagePreuploadErrorForbidden        OpenAIImagePreuploadErrorKind = "forbidden"
)

var (
	ErrOpenAIImagePreuploadInvalidRef       = &OpenAIImagePreuploadError{Kind: OpenAIImagePreuploadErrorInvalidRef, Message: "invalid OpenAI image preupload reference"}
	ErrOpenAIImagePreuploadMissing          = &OpenAIImagePreuploadError{Kind: OpenAIImagePreuploadErrorMissing, Message: "OpenAI image preupload reference was not found"}
	ErrOpenAIImagePreuploadExpired          = &OpenAIImagePreuploadError{Kind: OpenAIImagePreuploadErrorExpired, Message: "OpenAI image preupload reference has expired"}
	ErrOpenAIImagePreuploadStoreUnavailable = &OpenAIImagePreuploadError{Kind: OpenAIImagePreuploadErrorStoreUnavailable, Message: "Preuploaded image store is temporarily unavailable"}
	ErrOpenAIImagePreuploadUploading        = &OpenAIImagePreuploadError{Kind: OpenAIImagePreuploadErrorUploading, Message: "OpenAI image preupload is still uploading"}
	ErrOpenAIImagePreuploadFailed           = &OpenAIImagePreuploadError{Kind: OpenAIImagePreuploadErrorFailed, Message: "OpenAI image preupload failed"}
	ErrOpenAIImagePreuploadForbidden        = &OpenAIImagePreuploadError{Kind: OpenAIImagePreuploadErrorForbidden, Message: "OpenAI image preupload reference is forbidden"}
)

type OpenAIImagePreuploadError struct {
	Kind                 OpenAIImagePreuploadErrorKind
	Ref                  string
	Message              string
	cause                error
	suppressCauseInError bool
}

func (e *OpenAIImagePreuploadError) Error() string {
	if e == nil {
		return "<nil>"
	}
	message := strings.TrimSpace(e.Message)
	if message == "" {
		message = defaultOpenAIImagePreuploadErrorMessage(e.Kind)
	}
	if ref := strings.TrimSpace(e.Ref); ref != "" {
		message = fmt.Sprintf("%s: %s", message, ref)
	}
	if e.cause != nil && !e.suppressCauseInError {
		message = fmt.Sprintf("%s: %v", message, e.cause)
	}
	return message
}

func (e *OpenAIImagePreuploadError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

func (e *OpenAIImagePreuploadError) Is(target error) bool {
	if e == nil || target == nil {
		return false
	}
	if target == ErrOpenAIImagePreuploadNotFound {
		return e.Kind == OpenAIImagePreuploadErrorMissing
	}
	var targetErr *OpenAIImagePreuploadError
	if !errors.As(target, &targetErr) || targetErr == nil {
		return false
	}
	if targetErr.Kind != OpenAIImagePreuploadErrorUnknown && e.Kind != targetErr.Kind {
		return false
	}
	if strings.TrimSpace(targetErr.Ref) != "" && strings.TrimSpace(e.Ref) != strings.TrimSpace(targetErr.Ref) {
		return false
	}
	return true
}

func NewOpenAIImagePreuploadInvalidRefError(ref string, cause error) *OpenAIImagePreuploadError {
	return newOpenAIImagePreuploadError(OpenAIImagePreuploadErrorInvalidRef, ref, cause)
}

func NewOpenAIImagePreuploadMissingError(ref string, cause error) *OpenAIImagePreuploadError {
	return newOpenAIImagePreuploadError(OpenAIImagePreuploadErrorMissing, ref, cause)
}

func NewOpenAIImagePreuploadExpiredError(ref string, cause error) *OpenAIImagePreuploadError {
	return newOpenAIImagePreuploadError(OpenAIImagePreuploadErrorExpired, ref, cause)
}

func NewOpenAIImagePreuploadStoreUnavailableError(ref string, cause error) *OpenAIImagePreuploadError {
	err := newOpenAIImagePreuploadError(OpenAIImagePreuploadErrorStoreUnavailable, ref, cause)
	err.suppressCauseInError = true
	return err
}

func NewOpenAIImagePreuploadUploadingError(ref string, cause error) *OpenAIImagePreuploadError {
	return newOpenAIImagePreuploadError(OpenAIImagePreuploadErrorUploading, ref, cause)
}

func NewOpenAIImagePreuploadFailedError(ref string, cause error) *OpenAIImagePreuploadError {
	return newOpenAIImagePreuploadError(OpenAIImagePreuploadErrorFailed, ref, cause)
}

func NewOpenAIImagePreuploadForbiddenError(ref string, cause error) *OpenAIImagePreuploadError {
	return newOpenAIImagePreuploadError(OpenAIImagePreuploadErrorForbidden, ref, cause)
}

func newOpenAIImagePreuploadError(kind OpenAIImagePreuploadErrorKind, ref string, cause error) *OpenAIImagePreuploadError {
	return &OpenAIImagePreuploadError{
		Kind:    kind,
		Ref:     strings.TrimSpace(ref),
		Message: defaultOpenAIImagePreuploadErrorMessage(kind),
		cause:   cause,
	}
}

func defaultOpenAIImagePreuploadErrorMessage(kind OpenAIImagePreuploadErrorKind) string {
	switch kind {
	case OpenAIImagePreuploadErrorInvalidRef:
		return "invalid OpenAI image preupload reference"
	case OpenAIImagePreuploadErrorMissing:
		return "OpenAI image preupload reference was not found"
	case OpenAIImagePreuploadErrorExpired:
		return "OpenAI image preupload reference has expired"
	case OpenAIImagePreuploadErrorStoreUnavailable:
		return "Preuploaded image store is temporarily unavailable"
	case OpenAIImagePreuploadErrorUploading:
		return "OpenAI image preupload is still uploading"
	case OpenAIImagePreuploadErrorFailed:
		return "OpenAI image preupload failed"
	case OpenAIImagePreuploadErrorForbidden:
		return "OpenAI image preupload reference is forbidden"
	default:
		return "OpenAI image preupload error"
	}
}

func safeOpenAIImagePreuploadFailureMessage(err error) string {
	if IsOpenAIImagePreuploadStoreUnavailable(err) {
		return defaultOpenAIImagePreuploadErrorMessage(OpenAIImagePreuploadErrorStoreUnavailable)
	}
	return defaultOpenAIImagePreuploadErrorMessage(OpenAIImagePreuploadErrorFailed)
}

func OpenAIImagePreuploadErrorKindOf(err error) OpenAIImagePreuploadErrorKind {
	if errors.Is(err, ErrOpenAIImagePreuploadNotFound) {
		return OpenAIImagePreuploadErrorMissing
	}
	var preuploadErr *OpenAIImagePreuploadError
	if errors.As(err, &preuploadErr) && preuploadErr != nil {
		return preuploadErr.Kind
	}
	return OpenAIImagePreuploadErrorUnknown
}

func IsOpenAIImagePreuploadMissing(err error) bool {
	return errors.Is(err, ErrOpenAIImagePreuploadMissing) || errors.Is(err, ErrOpenAIImagePreuploadNotFound)
}

func IsOpenAIImagePreuploadExpired(err error) bool {
	return errors.Is(err, ErrOpenAIImagePreuploadExpired)
}

func IsOpenAIImagePreuploadStoreUnavailable(err error) bool {
	return errors.Is(err, ErrOpenAIImagePreuploadStoreUnavailable)
}

func IsOpenAIImagePreuploadUploading(err error) bool {
	return errors.Is(err, ErrOpenAIImagePreuploadUploading)
}

func IsOpenAIImagePreuploadFailed(err error) bool {
	return errors.Is(err, ErrOpenAIImagePreuploadFailed)
}

func IsOpenAIImagePreuploadForbidden(err error) bool {
	return errors.Is(err, ErrOpenAIImagePreuploadForbidden)
}

func MapOpenAIImagePreuploadRedisError(err error, ref string) error {
	if err == nil {
		return nil
	}
	if isOpenAIImagePreuploadRedisMissing(err) {
		return NewOpenAIImagePreuploadMissingError(ref, err)
	}
	return NewOpenAIImagePreuploadStoreUnavailableError(ref, err)
}

func isOpenAIImagePreuploadRedisMissing(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, redis.Nil) || strings.TrimSpace(err.Error()) == "redis: nil"
}

func OpenAIImagePreuploadHTTPStatus(err error) int {
	if err == nil {
		return http.StatusOK
	}
	switch OpenAIImagePreuploadErrorKindOf(err) {
	case OpenAIImagePreuploadErrorInvalidRef:
		return http.StatusBadRequest
	case OpenAIImagePreuploadErrorMissing, OpenAIImagePreuploadErrorExpired:
		return http.StatusGone
	case OpenAIImagePreuploadErrorStoreUnavailable:
		return http.StatusServiceUnavailable
	case OpenAIImagePreuploadErrorUploading, OpenAIImagePreuploadErrorFailed:
		return http.StatusConflict
	case OpenAIImagePreuploadErrorForbidden:
		return http.StatusForbidden
	default:
		return http.StatusInternalServerError
	}
}
