package service

import (
	"fmt"
	"strings"
)

const (
	openAIImagePreuploadRefScheme = "sub2api-image-ref://"
	openAIImagePreuploadRefPrefix = "imgref_"
)

func parseOpenAIImagePreuploadRefFromString(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, openAIImagePreuploadRefScheme) {
		return "", false
	}

	ref := strings.TrimPrefix(trimmed, openAIImagePreuploadRefScheme)
	if !isOpenAIImagePreuploadRef(ref) {
		return "", false
	}
	return ref, true
}

func parseOpenAIImagePreuploadRefFromFileID(raw string) (string, error) {
	ref := strings.TrimSpace(raw)
	if ref == "" {
		return "", fmt.Errorf("image preupload file_id is required")
	}
	if !isOpenAIImagePreuploadRef(ref) {
		return "", fmt.Errorf("upstream file_id is not supported for image preupload refs; expected %s...", openAIImagePreuploadRefPrefix)
	}
	return ref, nil
}

func isOpenAIImagePreuploadRef(ref string) bool {
	return strings.HasPrefix(ref, openAIImagePreuploadRefPrefix) && len(ref) > len(openAIImagePreuploadRefPrefix)
}
