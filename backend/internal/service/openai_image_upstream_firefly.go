package service

import (
	"fmt"
	_ "image/png"
	"mime"
	"net/http"
	"path"
	"strings"

	_ "golang.org/x/image/webp"
)

func validateFireFlyImageRequestSupported(parsed *OpenAIImagesRequest) error {
	if parsed == nil {
		return fmt.Errorf("firefly image request is required")
	}
	if parsed.referenceNormalizationError != nil {
		return parsed.referenceNormalizationError
	}
	if strings.TrimSpace(parsed.MaskImageURL) != "" || parsed.MaskUpload != nil || parsed.HasMask {
		return fmt.Errorf("firefly image upstream mask unsupported")
	}
	for _, ref := range parsed.referenceInputs {
		if classifyOpenAIImagesMultipartReferenceField(ref.FieldName) != "image" {
			continue
		}
		if strings.TrimSpace(ref.RefID) != "" {
			return fmt.Errorf("firefly image upstream does not support pre-upload image references")
		}
	}
	for _, raw := range parsed.InputImageURLs {
		if _, ok := parseOpenAIImagePreuploadRefFromString(raw); ok {
			return fmt.Errorf("firefly image upstream does not support pre-upload image references")
		}
	}
	return validateFireFlyFileReferenceMetadataSupported(parsed)
}

type fireFlyTextFileReference struct {
	FileName string
	Content  string
}

func validateFireFlyFileReferenceMetadataSupported(parsed *OpenAIImagesRequest) error {
	refs := collectFireFlyTextFileReferenceInputs(parsed)
	for _, ref := range refs {
		if ref.Upload != nil {
			if err := validateFireFlyTextFileUpload(*ref.Upload); err != nil {
				return err
			}
			continue
		}
		if strings.TrimSpace(ref.URL) == "" {
			return fmt.Errorf("firefly image upstream file references unsupported")
		}
		if isOpenAIReferenceDataURL(ref.URL) {
			continue
		}
		if !isFireFlyTextFileName(ref.FileName) && !isFireFlyTextContentType(ref.ContentType) && !isFireFlyTextReferenceURL(ref.URL) {
			return fmt.Errorf("firefly image upstream only supports text file references")
		}
	}
	return nil
}

func (s *OpenAIGatewayService) cacheAvailableFireFlyReferenceBytes(ctx context.Context, account *Account, task *OpenAIImageTask, references []fireFlyNativeReferenceInput, settings *FireFlySettings) {
	for index, ref := range references {
		if _, ok := reusableFireFlyReferenceBytes(task, references, index); ok {
			continue
		}
		reference, err := s.fireFlyReferenceBytes(ctx, account, ref, settings)
		if err != nil || len(reference.Data) == 0 {
			continue
		}
		cacheFireFlyReferenceBytes(task, references, index, reference)
	}
}

func reusableFireFlyReferenceBytes(task *OpenAIImageTask, references []fireFlyNativeReferenceInput, index int) (fireFlyNativeReferenceBytes, bool) {
	if task == nil || index < 0 || index >= len(references) || len(references) == 0 || len(task.fireFlyReferenceBytes) != len(references) {
		return fireFlyNativeReferenceBytes{}, false
	}
	cached := task.fireFlyReferenceBytes[index]
	if cached.Key == "" || cached.Key != fireFlyReferenceBytesCacheKey(references[index]) || len(cached.Data) == 0 {
		return fireFlyNativeReferenceBytes{}, false
	}
	return fireFlyNativeReferenceBytes{Data: cloneOpenAIImageBytes(cached.Data), ContentType: cached.ContentType}, true
}

func fireFlyReferenceBytesCacheKey(ref fireFlyNativeReferenceInput) string {
	if ref.Upload != nil {
		key := openAIInputMediaUploadKey(classifyOpenAIImagesMultipartReferenceField(ref.Upload.FieldName), ref.Upload)
		if key == "" {
			return ""
		}
		return "upload\x00" + key
	}
	if url := strings.TrimSpace(ref.URL); url != "" {
		return "url\x00" + openAIInputMediaValueKey("image", url)
	}
	return ""
}

type fireFlyNativeReferenceInput struct {
	URL         string
	Upload      *OpenAIImagesUpload
	FileName    string
	ContentType string
}

type fireFlyNativeReferenceBytes struct {
	Data        []byte
	ContentType string
}

func collectFireFlyNativeReferenceInputs(parsed *OpenAIImagesRequest) []fireFlyNativeReferenceInput {
	if parsed == nil {
		return nil
	}
	refs := make([]fireFlyNativeReferenceInput, 0, len(parsed.InputImageURLs)+len(parsed.Uploads)+len(parsed.referenceInputs))
	seen := make(map[string]struct{}, len(parsed.InputImageURLs)+len(parsed.Uploads)+len(parsed.referenceInputs))
	appendURL := func(rawURL string) {
		trimmed := strings.TrimSpace(rawURL)
		if trimmed == "" {
			return
		}
		key := "url\x00" + trimmed
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		refs = append(refs, fireFlyNativeReferenceInput{URL: trimmed})
	}
	appendUpload := func(upload *OpenAIImagesUpload) {
		if upload == nil || len(upload.Data) == 0 {
			return
		}
		key := "upload\x00" + openAIInputMediaUploadKey(classifyOpenAIImagesMultipartReferenceField(upload.FieldName), upload)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		refs = append(refs, fireFlyNativeReferenceInput{Upload: upload})
	}
	// Preserve the established FireFly order: URL aggregates, then multipart uploads,
	// then referenceInputs-only entries. Uploads and blob cache keys both use this slice.
	for _, imageURL := range parsed.InputImageURLs {
		appendURL(imageURL)
	}
	for i := range parsed.Uploads {
		upload := &parsed.Uploads[i]
		if classifyOpenAIImagesMultipartReferenceField(upload.FieldName) == "image" {
			appendUpload(upload)
		}
	}
	for i := range parsed.referenceInputs {
		ref := &parsed.referenceInputs[i]
		kind := classifyOpenAIImagesMultipartReferenceField(ref.FieldName)
		if kind != "" && kind != "image" {
			continue
		}
		if value := strings.TrimSpace(ref.Value); value != "" {
			appendURL(value)
			continue
		}
		if ref.Upload == nil {
			refs = append(refs, fireFlyNativeReferenceInput{URL: strings.TrimSpace(ref.Value)})
			continue
		}
		appendUpload(ref.Upload)
	}
	return refs
}
