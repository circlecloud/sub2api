package service

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
)

const (
	OpenAIImagePreuploadRefScheme       = "sub2api-image-ref://"
	OpenAIImagePreuploadSessionIDPrefix = "ipu_"
	OpenAIImagePreuploadFileRefPrefix   = "imgref_"
)

func NewOpenAIImagePreuploadSessionID() (string, error) {
	return newOpenAIImagePreuploadID(OpenAIImagePreuploadSessionIDPrefix)
}

func NewOpenAIImagePreuploadFileRefID() (string, error) {
	return newOpenAIImagePreuploadID(OpenAIImagePreuploadFileRefPrefix)
}

func newOpenAIImagePreuploadID(prefix string) (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("generate OpenAI image preupload id: %w", err)
	}
	return prefix + hex.EncodeToString(buf[:]), nil
}

func IsOpenAIImagePreuploadSessionID(id string) bool {
	return isOpenAIImagePreuploadID(id, OpenAIImagePreuploadSessionIDPrefix)
}

func IsOpenAIImagePreuploadFileRefID(id string) bool {
	return isOpenAIImagePreuploadID(id, OpenAIImagePreuploadFileRefPrefix)
}

func isOpenAIImagePreuploadID(id, prefix string) bool {
	trimmed := strings.TrimSpace(id)
	if !strings.HasPrefix(trimmed, prefix) || len(trimmed) <= len(prefix) {
		return false
	}
	for _, r := range strings.TrimPrefix(trimmed, prefix) {
		if !isOpenAIImagePreuploadIDSuffixRune(r) {
			return false
		}
	}
	return true
}

func isOpenAIImagePreuploadIDSuffixRune(r rune) bool {
	return (r >= 'a' && r <= 'z') ||
		(r >= 'A' && r <= 'Z') ||
		(r >= '0' && r <= '9') ||
		r == '_' ||
		r == '-'
}

func ParseOpenAIImagePreuploadRef(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, OpenAIImagePreuploadRefScheme) {
		return "", NewOpenAIImagePreuploadInvalidRefError(trimmed, nil)
	}
	return ValidateOpenAIImagePreuploadFileID(strings.TrimPrefix(trimmed, OpenAIImagePreuploadRefScheme))
}

func ValidateOpenAIImagePreuploadFileID(fileID string) (string, error) {
	trimmed := strings.TrimSpace(fileID)
	if !IsOpenAIImagePreuploadFileRefID(trimmed) {
		return "", NewOpenAIImagePreuploadInvalidRefError(trimmed, nil)
	}
	return trimmed, nil
}

func BuildOpenAIImagePreuploadRefURI(fileID string) (string, error) {
	validated, err := ValidateOpenAIImagePreuploadFileID(fileID)
	if err != nil {
		return "", err
	}
	return OpenAIImagePreuploadRefScheme + validated, nil
}
