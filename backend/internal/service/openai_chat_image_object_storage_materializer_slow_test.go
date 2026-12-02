//go:build unit && slow

package service

import "testing"

func TestSlowOpenAIChatImageObjectStorageService_MaterializeChatImagesUploadTimeout(t *testing.T) {
	testOpenAIChatImageObjectStorageUploadTermination(t, true)
}
