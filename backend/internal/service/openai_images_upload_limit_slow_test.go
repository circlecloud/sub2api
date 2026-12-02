//go:build slow

package service

import (
	"fmt"
	"testing"
)

func TestSlowParseOpenAIImagesRequest_MultipartKeepsUploadAbove20MB(t *testing.T) {
	for _, sizeMiB := range []int{21, 33} {
		t.Run(fmt.Sprintf("%dMiB", sizeMiB), func(t *testing.T) {
			runParseOpenAIImagesMultipartKeepsUpload(t, sizeMiB<<20)
		})
	}
}

func TestSlowParseOpenAIImagesRequest_MultipartPreservesImageForRouteSelection(t *testing.T) {
	runParseOpenAIImagesMultipartRouteSelection(t, openAIImageMaxUploadPartSize+1)
}

func TestSlowParseGrokMediaRequest_MultipartKeepsUploadAbove20MB(t *testing.T) {
	runParseGrokMediaMultipartKeepsUpload(t, 21<<20)
}

func TestSlowOpenAIReferenceInputTextLimitsUseContent(t *testing.T) {
	runOpenAIReferenceInputTextLimitsUseContent(t, openAIImageMaxTextPartSize+1)
}

func TestSlowOpenAIReferenceInputGIFSignatureTextLimits(t *testing.T) {
	runOpenAIReferenceInputGIFSignatureTextLimits(t, openAIImageMaxTextPartSize+1)
}
