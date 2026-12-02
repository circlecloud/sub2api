package service

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/tidwall/gjson"
)

const openAIImagesMaxTranscodedReferenceInputs = 16

type openAIReferenceInput struct {
	FieldName string
	Value     string
	RefID     string
	FileName  string
	Upload    *OpenAIImagesUpload
	// Excel-only provenance; never serialized into public requests.
	excelHistory bool
}

// classifyOpenAIResponsesImagesReferences is local to the Responses -> Images
// bridge. It never downloads unknown files or changes the canonical references.
// Keep route selection and multipart construction on the same classification.
func classifyOpenAIResponsesImagesReferences(task *OpenAIImageTask) ([]openAIReferenceInput, []fireFlyTextFileReference, error) {
	return classifyOpenAIResponsesImagesReferencesWithImagePolicy(task, false)
}

// Excel reference images keep original bytes; text attachments retain shared limits.
func classifyOpenAIResponsesImagesReferencesWithImagePolicy(task *OpenAIImageTask, unlimitedImages bool) ([]openAIReferenceInput, []fireFlyTextFileReference, error) {
	if task == nil {
		return nil, nil, fmt.Errorf("openai image task is required")
	}
	inputs, err := collectOpenAIReferenceInputs(&OpenAIImagesRequest{
		referenceInputs: task.referenceInputs,
		Uploads:         task.Uploads,
		InputImageURLs:  task.InputImageURLs,
		MaskUpload:      task.MaskUpload,
		MaskImageURL:    task.MaskImageURL,
	})
	if err != nil {
		return nil, nil, err
	}
	images := make([]openAIReferenceInput, 0, len(inputs))
	var files []fireFlyTextFileReference
	for index, input := range inputs {
		if strings.TrimSpace(input.RefID) != "" {
			return nil, nil, fmt.Errorf("responses images fallback does not support preupload references")
		}
		if classifyOpenAIImagesMultipartReferenceField(input.FieldName) != "file" {
			if input.Upload != nil && (!unlimitedImages || !isOpenAIReferenceInputImage(input.Upload.Data)) {
				if err := validateOpenAIReferenceInputDataSize(input.Upload.Data); err != nil {
					return nil, nil, err
				}
			}
			if unlimitedImages && input.Upload != nil && (input.Upload.ContentType == "" || input.Upload.ContentType == "application/octet-stream") {
				upload := *input.Upload
				upload.ContentType = http.DetectContentType(upload.Data)
				input.Upload = &upload
			}
			images = append(images, input)
			continue
		}
		var data []byte
		var contentType string
		fileName := input.FileName
		if input.Upload != nil {
			data, contentType = input.Upload.Data, input.Upload.ContentType
			fileName = coalesceOpenAIFileName(input.Upload.FileName, fileName)
		} else if isOpenAIReferenceDataURL(input.Value) {
			// An empty text attachment is harmless; keep the shared image/data
			// decoder's stricter empty-payload behavior for every other caller.
			header, payload, hasComma := strings.Cut(strings.TrimSpace(input.Value), ",")
			if hasComma && payload == "" && strings.HasSuffix(header, ";base64") && isFireFlyTextContentType(strings.TrimSuffix(strings.TrimPrefix(header, "data:"), ";base64")) {
				contentType = strings.TrimSuffix(strings.TrimPrefix(header, "data:"), ";base64")
			} else {
				data, contentType, err = decodeOpenAIReferenceInputDataURLWithImagePolicy(input.Value, false, unlimitedImages)
				if err != nil {
					return nil, nil, fmt.Errorf("responses images fallback input_file %d: %w", index+1, err)
				}
			}
		} else {
			return nil, nil, fmt.Errorf("responses images fallback requires inline or uploaded image/UTF-8 text input_file; remote files are not supported")
		}
		contentType = normalizeFireFlyTextContentType(contentType)
		detected := normalizeFireFlyTextContentType(http.DetectContentType(data))
		if !unlimitedImages || !isOpenAIReferenceInputImage(data) {
			if err := validateOpenAIReferenceInputDataSize(data); err != nil {
				return nil, nil, err
			}
		}
		if strings.HasPrefix(contentType, "image/") || ((contentType == "" || contentType == "application/octet-stream") && strings.HasPrefix(detected, "image/")) {
			input.FieldName = "image"
			input.Upload = &OpenAIImagesUpload{FieldName: "image", FileName: fileName, ContentType: contentType, Data: data}
			if !strings.HasPrefix(contentType, "image/") {
				input.Upload.ContentType = detected
			}
			images = append(images, input)
			continue
		}
		if (contentType != "" && contentType != "application/octet-stream" && !isFireFlyTextContentType(contentType)) || strings.EqualFold(path.Ext(fileName), ".pdf") || (len(data) > 0 && !isFireFlyTextContentType(detected)) {
			return nil, nil, fmt.Errorf("responses images fallback input_file %d must be an image or UTF-8 text; PDF and binary files are not supported", index+1)
		}
		if err := validateImageTextFileContent(data); err != nil {
			return nil, nil, fmt.Errorf("responses images fallback input_file %d: %w", index+1, err)
		}
		if strings.TrimSpace(string(data)) != "" {
			files = append(files, fireFlyTextFileReference{FileName: fireFlyTextFileName(fileName, contentType, index+1), Content: string(data)})
		}
	}
	return images, files, nil
}

func readOpenAIImagesMultipartFilePart(name string, part *multipart.Part) ([]byte, error) {
	if part == nil {
		return nil, fmt.Errorf("multipart field %s is missing", strings.TrimSpace(name))
	}
	data, err := io.ReadAll(io.LimitReader(part, openAIImageMaxUploadPartSize+1))
	if err != nil {
		return nil, fmt.Errorf("read multipart field %s: %w", strings.TrimSpace(name), err)
	}
	limit, label := openAIReferenceInputByteLimit(data)
	if len(data) > limit {
		return nil, fmt.Errorf("multipart field %s exceeds %s limit", strings.TrimSpace(name), label)
	}
	return data, nil
}

func readOpenAIImagesMultipartReferenceTextPart(name string, part *multipart.Part) ([]byte, error) {
	return readOpenAIImagesMultipartPartWithLimit(name, part, maxOpenAIImagesMultipartReferenceTextPartSize(), "max encoded 50MB image")
}

func readOpenAIImagesMultipartTextPart(name string, part *multipart.Part) ([]byte, error) {
	return readOpenAIImagesMultipartPartWithLimit(name, part, openAIImageMaxTextPartSize, "20MB")
}

func readOpenAIImagesMultipartPartWithLimit(name string, part *multipart.Part, limit int, limitLabel string) ([]byte, error) {
	if part == nil {
		return nil, fmt.Errorf("multipart field %s is missing", strings.TrimSpace(name))
	}
	data, err := io.ReadAll(io.LimitReader(part, int64(limit)+1))
	if err != nil {
		return nil, fmt.Errorf("read multipart field %s: %w", strings.TrimSpace(name), err)
	}
	if len(data) > limit {
		return nil, fmt.Errorf("multipart field %s exceeds %s limit", strings.TrimSpace(name), strings.TrimSpace(limitLabel))
	}
	return data, nil
}

func maxOpenAIImagesMultipartReferenceTextPartSize() int {
	return base64.StdEncoding.EncodedLen(openAIImageMaxUploadPartSize) + 4096
}

func classifyOpenAIImagesMultipartReferenceField(name string) string {
	trimmed := strings.TrimSpace(name)
	switch {
	case trimmed == "mask":
		return "mask"
	case isOpenAIImagesMultipartImageField(trimmed):
		return "image"
	case isOpenAIImagesMultipartFileField(trimmed):
		return "file"
	default:
		return ""
	}
}

func isOpenAIImagesMultipartFileField(name string) bool {
	trimmed := strings.TrimSpace(name)
	switch trimmed {
	case "file", "file[]", "files", "files[]":
		return true
	}
	if strings.HasPrefix(trimmed, "file[") || strings.HasPrefix(trimmed, "files[") {
		return true
	}
	return false
}

func isOpenAIImagesMultipartImageField(name string) bool {
	trimmed := strings.TrimSpace(name)
	switch trimmed {
	case "image", "image[]", "images", "images[]":
		return true
	}
	if strings.HasPrefix(trimmed, "image[") || strings.HasPrefix(trimmed, "images[") {
		return true
	}
	if !strings.HasPrefix(trimmed, "image_") {
		return false
	}
	for _, r := range strings.TrimPrefix(trimmed, "image_") {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func appendOpenAIImagesReferenceValue(req *OpenAIImagesRequest, fieldName string, value string) error {
	if req == nil {
		return fmt.Errorf("parsed images request is required")
	}
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		kind := classifyOpenAIImagesMultipartReferenceField(fieldName)
		if kind == "image" || kind == "mask" {
			return fmt.Errorf("%s image reference must not be empty", kind)
		}
		return nil
	}
	if refID, ok := parseOpenAIImagePreuploadRefFromString(trimmed); ok {
		return appendOpenAIImagesReferenceRefID(req, fieldName, refID)
	}

	rawFieldName := strings.TrimSpace(fieldName)
	switch classifyOpenAIImagesMultipartReferenceField(rawFieldName) {
	case "image":
		req.InputImageURLs = append(req.InputImageURLs, trimmed)
		req.referenceInputs = append(req.referenceInputs, openAIReferenceInput{
			FieldName: rawFieldName,
			Value:     trimmed,
		})
	case "mask":
		req.MaskImageURL = trimmed
		req.MaskUpload = nil
		req.HasMask = true
		req.referenceInputs = appendOpenAIImagesMaskReferenceInput(req.referenceInputs, openAIReferenceInput{
			FieldName: rawFieldName,
			Value:     trimmed,
		})
	case "file":
		req.referenceInputs = append(req.referenceInputs, openAIReferenceInput{
			FieldName: rawFieldName,
			Value:     trimmed,
		})
	default:
		return nil
	}
	return nil
}

func appendOpenAIImagesReferenceRefID(req *OpenAIImagesRequest, fieldName string, refID string) error {
	if req == nil {
		return fmt.Errorf("parsed images request is required")
	}
	validated, err := parseOpenAIImagePreuploadRefFromFileID(refID)
	if err != nil {
		return err
	}

	rawFieldName := strings.TrimSpace(fieldName)
	switch classifyOpenAIImagesMultipartReferenceField(rawFieldName) {
	case "image":
		req.referenceInputs = append(req.referenceInputs, openAIReferenceInput{
			FieldName: rawFieldName,
			RefID:     validated,
		})
	case "mask":
		req.MaskImageURL = ""
		req.MaskUpload = nil
		req.HasMask = true
		req.referenceInputs = appendOpenAIImagesMaskReferenceInput(req.referenceInputs, openAIReferenceInput{
			FieldName: rawFieldName,
			RefID:     validated,
		})
	case "file":
		req.referenceInputs = append(req.referenceInputs, openAIReferenceInput{
			FieldName: rawFieldName,
			RefID:     validated,
		})
	default:
		return nil
	}
	return nil
}

func appendOpenAIImagesReferenceUpload(req *OpenAIImagesRequest, upload OpenAIImagesUpload) error {
	if req == nil {
		return fmt.Errorf("parsed images request is required")
	}
	fieldName := strings.TrimSpace(upload.FieldName)
	switch classifyOpenAIImagesMultipartReferenceField(fieldName) {
	case "image":
		req.Uploads = append(req.Uploads, upload)
		uploadCopy := upload
		req.referenceInputs = append(req.referenceInputs, openAIReferenceInput{
			FieldName: fieldName,
			Upload:    &uploadCopy,
		})
	case "mask":
		if len(upload.Data) == 0 {
			return fmt.Errorf("mask image reference must not be empty")
		}
		req.HasMask = true
		req.MaskImageURL = ""
		maskUpload := upload
		req.MaskUpload = &maskUpload
		maskCopy := maskUpload
		req.referenceInputs = appendOpenAIImagesMaskReferenceInput(req.referenceInputs, openAIReferenceInput{
			FieldName: fieldName,
			Upload:    &maskCopy,
		})
	case "file":
		if len(upload.Data) == 0 {
			return nil
		}
		uploadCopy := upload
		req.referenceInputs = append(req.referenceInputs, openAIReferenceInput{
			FieldName: fieldName,
			Upload:    &uploadCopy,
		})
	default:
		return nil
	}
	return nil
}

func appendOpenAIImagesMaskReferenceInput(inputs []openAIReferenceInput, input openAIReferenceInput) []openAIReferenceInput {
	filtered := inputs[:0]
	for _, existing := range inputs {
		if isOpenAIImagesMaskReferenceInput(existing) {
			continue
		}
		filtered = append(filtered, existing)
	}
	return append(filtered, input)
}

func isOpenAIImagesMaskReferenceInput(input openAIReferenceInput) bool {
	return classifyOpenAIImagesMultipartReferenceField(input.FieldName) == "mask"
}

func hasOpenAIImagesImageReferenceInput(req *OpenAIImagesRequest) bool {
	if req == nil {
		return false
	}
	for _, imageURL := range req.InputImageURLs {
		if strings.TrimSpace(imageURL) != "" {
			return true
		}
	}
	for _, upload := range req.Uploads {
		if classifyOpenAIImagesMultipartReferenceField(upload.FieldName) == "image" && len(upload.Data) > 0 {
			return true
		}
	}
	for _, input := range req.referenceInputs {
		if classifyOpenAIImagesMultipartReferenceField(input.FieldName) != "image" {
			continue
		}
		if input.Upload != nil && len(input.Upload.Data) > 0 || strings.TrimSpace(input.Value) != "" || strings.TrimSpace(input.RefID) != "" {
			return true
		}
	}
	return false
}

func openAIImagesReferenceInputCount(req *OpenAIImagesRequest) int {
	if req == nil {
		return 0
	}
	if len(req.referenceInputs) > 0 {
		return len(req.referenceInputs)
	}
	count := len(req.Uploads) + len(req.InputImageURLs)
	if req.MaskUpload != nil || strings.TrimSpace(req.MaskImageURL) != "" {
		count++
	}
	return count
}

func validateOpenAIReferenceInputCount(count int, max int) error {
	if max > 0 && count > max {
		return fmt.Errorf("at most %d reference inputs are supported", max)
	}
	return nil
}

func validateOpenAIImageReferenceInputCountForUpstream(task *OpenAIImageTask, upstream OpenAIImageProtocol) error {
	switch upstream {
	case OpenAIImageProtocolBackend, OpenAIImageProtocolResponses:
		return validateOpenAIReferenceInputCount(openAIImageTaskReferenceInputCount(task), openAIImagesMaxTranscodedReferenceInputs)
	case OpenAIImageProtocolFireFly:
		return validateFireFlyImageRequestSupported(task.ToImagesRequest())
	default:
		return nil
	}
}

func openAIImageTaskReferenceInputCount(task *OpenAIImageTask) int {
	if task == nil {
		return 0
	}
	if len(task.referenceInputs) > 0 {
		return len(task.referenceInputs)
	}
	count := len(task.Uploads) + len(task.InputImageURLs)
	if task.MaskUpload != nil || strings.TrimSpace(task.MaskImageURL) != "" {
		count++
	}
	return count
}

func openAIImageTaskHasFileReference(task *OpenAIImageTask) bool {
	if task == nil {
		return false
	}
	for _, upload := range task.Uploads {
		if classifyOpenAIImagesMultipartReferenceField(upload.FieldName) == "file" {
			return true
		}
	}
	for _, input := range task.referenceInputs {
		if classifyOpenAIImagesMultipartReferenceField(input.FieldName) == "file" {
			return true
		}
	}
	return false
}

// validateOpenAIImageTaskReferenceByteLimits applies the ordinary providers'
// typed byte limits without fetching URLs. Images using the larger allowance
// pass bounded decoding; Excel retains its own image byte policy.
func validateOpenAIImageTaskReferenceByteLimits(task *OpenAIImageTask) error {
	if task == nil {
		return fmt.Errorf("openai image task is required")
	}
	inputs, err := collectOpenAIReferenceInputs(&OpenAIImagesRequest{
		referenceInputs: task.referenceInputs, Uploads: task.Uploads,
		InputImageURLs: task.InputImageURLs, MaskUpload: task.MaskUpload, MaskImageURL: task.MaskImageURL,
	})
	if err != nil {
		return err
	}
	for _, input := range inputs {
		if input.Upload != nil {
			if err := validateOpenAIReferenceInputDataSize(input.Upload.Data); err != nil {
				return err
			}
			continue
		}
		value := strings.TrimSpace(input.Value)
		if !strings.HasPrefix(strings.ToLower(value), "data:") {
			continue
		}
		comma := strings.IndexByte(value, ',')
		if comma < 0 {
			continue
		}
		payload := strings.TrimRight(strings.TrimSpace(value[comma+1:]), "=")
		payload += strings.Repeat("=", (4-len(payload)%4)%4)
		decodedLen := base64.StdEncoding.DecodedLen(len(payload))
		if decodedLen <= openAIImageMaxTextPartSize {
			continue
		}
		decoder := base64.NewDecoder(base64.StdEncoding, strings.NewReader(payload))
		// Decode at most the ordinary image limit plus one byte for validation;
		// a short magic header alone must not promote text to the image allowance.
		data, err := io.ReadAll(io.LimitReader(decoder, openAIImageMaxUploadPartSize+1))
		if err != nil {
			return fmt.Errorf("decode reference input: %w", err)
		}
		if err := validateOpenAIReferenceInputDataSize(data); err != nil {
			return err
		}
	}
	return nil
}

func validateOpenAIReferenceInputSize(size int) error {
	if size > openAIImageMaxUploadPartSize {
		return fmt.Errorf("reference input exceeds 50MB limit")
	}
	return nil
}

func isOpenAIReferenceInputImage(data []byte) bool {
	if !strings.HasPrefix(http.DetectContentType(data), "image/") {
		return false
	}
	if len(data) <= openAIImageMaxTextPartSize {
		return true
	}
	// Only a fully decoded image may use the larger byte allowance. Reuse the
	// dimension and allocation guards before decoding compressed image pixels.
	_, err := validateExcelReferenceImageBytes(data)
	return err == nil
}

func openAIReferenceInputByteLimit(data []byte) (int, string) {
	if isOpenAIReferenceInputImage(data) {
		return openAIImageMaxUploadPartSize, "50MB"
	}
	return openAIImageMaxTextPartSize, "20MB"
}

func validateOpenAIReferenceTextInputSize(size int) error {
	if size > openAIImageMaxTextPartSize {
		return fmt.Errorf("reference input exceeds 20MB limit")
	}
	return nil
}

func validateOpenAIReferenceInputDataSize(data []byte) error {
	limit, _ := openAIReferenceInputByteLimit(data)
	if limit == openAIImageMaxUploadPartSize {
		return validateOpenAIReferenceInputSize(len(data))
	}
	return validateOpenAIReferenceTextInputSize(len(data))
}

// normalizeOpenAIImageReferenceURL validates and canonicalizes an image/mask
// reference. File references intentionally do not use this helper.
func normalizeOpenAIImageReferenceURL(raw string) (string, error) {
	return normalizeOpenAIImageReferenceURLWithImagePolicy(raw, false)
}

func normalizeOpenAIImageReferenceURLWithImagePolicy(raw string, unlimitedImages bool) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return trimmed, nil
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "data:") {
		return normalizeOpenAIImageDataURLWithImagePolicy(trimmed, unlimitedImages)
	}
	if _, ok := parseOpenAIImagePreuploadRefFromString(trimmed); ok {
		return trimmed, nil
	}
	if hasOpenAIImageReferenceScheme(trimmed) {
		parsed, err := url.Parse(trimmed)
		if err != nil || parsed == nil {
			return "", fmt.Errorf("invalid image reference URL")
		}
		scheme := strings.ToLower(strings.TrimSpace(parsed.Scheme))
		if scheme != "http" && scheme != "https" {
			return "", fmt.Errorf("unsupported image reference scheme %q", parsed.Scheme)
		}
		if parsed.Host == "" {
			return "", fmt.Errorf("image reference URL must include a host")
		}
		return trimmed, nil
	}
	if hasOpenAIImageURIReferenceScheme(trimmed) {
		parsed, _ := url.Parse(trimmed)
		scheme := ""
		if parsed != nil {
			scheme = strings.TrimSpace(parsed.Scheme)
		}
		if scheme == "" {
			if colon := strings.IndexByte(trimmed, ':'); colon > 0 {
				scheme = trimmed[:colon]
			}
		}
		return "", fmt.Errorf("unsupported image reference scheme %q", scheme)
	}
	encoded := normalizeOpenAIImageBase64(trimmed)
	if encoded == "" {
		return "", fmt.Errorf("image reference must be an HTTP(S) URL, data:image base64 URL, pre-upload reference, or valid base64 image")
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(decoded) == 0 {
		return "", fmt.Errorf("image reference must be an HTTP(S) URL, data:image base64 URL, pre-upload reference, or valid base64 image")
	}
	contentType, err := normalizeOpenAIImageContentType(decoded)
	if err != nil {
		return "", err
	}
	if !unlimitedImages {
		if err := validateOpenAIReferenceInputSize(len(decoded)); err != nil {
			return "", err
		}
	}
	return "data:" + contentType + ";base64," + base64.StdEncoding.EncodeToString(decoded), nil
}

func normalizeOpenAIImageDataURL(raw string) (string, error) {
	return normalizeOpenAIImageDataURLWithImagePolicy(raw, false)
}

func normalizeOpenAIImageDataURLWithImagePolicy(raw string, unlimitedImages bool) (string, error) {
	trimmed := strings.TrimSpace(raw)
	comma := strings.IndexByte(trimmed, ',')
	if comma <= len("data:") || comma == len(trimmed)-1 {
		return "", fmt.Errorf("invalid image data URL")
	}
	header := strings.TrimSpace(trimmed[len("data:"):comma])
	parts := strings.Split(header, ";")
	mediaType := strings.TrimSpace(parts[0])
	if mediaType == "" || !strings.HasPrefix(strings.ToLower(mediaType), "image/") {
		return "", fmt.Errorf("image data URL must declare an image MIME type")
	}
	if _, _, err := mime.ParseMediaType(mediaType); err != nil {
		return "", fmt.Errorf("image data URL has invalid MIME type")
	}
	isBase64 := false
	for _, part := range parts[1:] {
		if strings.EqualFold(strings.TrimSpace(part), "base64") {
			isBase64 = true
			break
		}
	}
	if !isBase64 {
		return "", fmt.Errorf("image data URL must be base64 encoded")
	}
	encoded := normalizeOpenAIImageBase64(trimmed[comma+1:])
	if encoded == "" {
		return "", fmt.Errorf("image data URL payload is empty or invalid base64")
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(decoded) == 0 {
		return "", fmt.Errorf("image data URL payload is empty or invalid base64")
	}
	contentType, err := normalizeOpenAIImageContentType(decoded)
	if err != nil {
		return "", err
	}
	if !unlimitedImages {
		if err := validateOpenAIReferenceInputSize(len(decoded)); err != nil {
			return "", err
		}
	}
	return "data:" + contentType + ";base64," + base64.StdEncoding.EncodeToString(decoded), nil
}

func normalizeOpenAIImageContentType(data []byte) (string, error) {
	contentType := strings.ToLower(strings.TrimSpace(http.DetectContentType(data)))
	if !strings.HasPrefix(contentType, "image/") {
		return "", fmt.Errorf("reference input is not an image")
	}
	if !isOpenAIReferenceInputImage(data) {
		return "", validateOpenAIReferenceTextInputSize(len(data))
	}
	return contentType, nil
}

func hasOpenAIImageReferenceScheme(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "data:") {
		_, err := normalizeOpenAIImageDataURL(trimmed)
		return err == nil
	}
	if _, ok := parseOpenAIImagePreuploadRefFromString(trimmed); ok {
		return true
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil {
		return false
	}
	scheme := strings.ToLower(strings.TrimSpace(parsed.Scheme))
	return (scheme == "http" || scheme == "https") && parsed.Host != ""
}

func hasOpenAIImageURIReferenceScheme(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	if parsed, err := url.Parse(trimmed); err == nil && parsed != nil && strings.TrimSpace(parsed.Scheme) != "" {
		return true
	}
	// Keep malformed URI-like values out of the bare-base64 path too. A URI
	// scheme follows RFC 3986's ALPHA *( ALPHA / DIGIT / "+" / "-" / "." )
	// shape, regardless of whether the remainder parses as a valid URL.
	colon := strings.IndexByte(trimmed, ':')
	if colon <= 0 {
		return false
	}
	for i, r := range trimmed[:colon] {
		if i == 0 {
			if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')) {
				return false
			}
			continue
		}
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '+' || r == '-' || r == '.') {
			return false
		}
	}
	return true
}

func normalizeOpenAIImageTaskReferenceValues(task *OpenAIImageTask) error {
	if task == nil {
		return nil
	}
	key := openAIImageTaskReferenceNormalizationKey(task)
	if task.referenceValuesNormalized && task.referenceNormalizationKey == key {
		return nil
	}
	if task.referenceNormalizationError != nil && task.referenceNormalizationKey == key {
		return task.referenceNormalizationError
	}
	task.referenceValuesNormalized = false
	task.referenceNormalizationError = nil
	task.referenceNormalizationKey = key
	cache := make(map[string]string)
	var inputImageURLs []string
	if task.InputImageURLs != nil {
		inputImageURLs = make([]string, len(task.InputImageURLs))
	}
	for i, raw := range task.InputImageURLs {
		normalized, err := normalizeOpenAIImageReferenceValueCached(raw, cache)
		if err != nil {
			normalizationErr := fmt.Errorf("input image reference %d is invalid: %w", i+1, err)
			task.referenceNormalizationError = normalizationErr
			return normalizationErr
		}
		inputImageURLs[i] = normalized
	}
	normalizedMask, err := normalizeOpenAIImageReferenceValueCached(task.MaskImageURL, cache)
	if err != nil {
		normalizationErr := fmt.Errorf("mask image reference is invalid: %w", err)
		task.referenceNormalizationError = normalizationErr
		return normalizationErr
	}
	referenceInputs := cloneOpenAIReferenceInputs(task.referenceInputs)
	for i := range referenceInputs {
		kind := classifyOpenAIImagesMultipartReferenceField(referenceInputs[i].FieldName)
		if kind != "image" && kind != "mask" {
			continue
		}
		normalized, err := normalizeOpenAIImageReferenceValueCached(referenceInputs[i].Value, cache)
		if err != nil {
			normalizationErr := fmt.Errorf("reference image %d is invalid: %w", i+1, err)
			task.referenceNormalizationError = normalizationErr
			return normalizationErr
		}
		referenceInputs[i].Value = normalized
	}
	task.InputImageURLs = inputImageURLs
	task.MaskImageURL = normalizedMask
	task.referenceInputs = referenceInputs
	task.referenceValuesNormalized = true
	task.referenceNormalizationKey = openAIImageTaskReferenceNormalizationKey(task)
	return nil
}

func openAIImageTaskReferenceNormalizationKey(task *OpenAIImageTask) string {
	if task == nil {
		return ""
	}
	values := make([]string, 0, len(task.InputImageURLs)+len(task.referenceInputs)+1)
	values = append(values, task.InputImageURLs...)
	values = append(values, task.MaskImageURL)
	for _, input := range task.referenceInputs {
		values = append(values, input.FieldName, input.Value, input.RefID)
	}
	return openAIImageReferenceNormalizationKey(values)
}

func openAIImagesRequestReferenceNormalizationKey(req *OpenAIImagesRequest) string {
	if req == nil {
		return ""
	}
	values := make([]string, 0, len(req.InputImageURLs)+len(req.referenceInputs)+1)
	values = append(values, req.InputImageURLs...)
	values = append(values, req.MaskImageURL)
	for _, input := range req.referenceInputs {
		values = append(values, input.FieldName, input.Value, input.RefID)
	}
	return openAIImageReferenceNormalizationKey(values)
}

func openAIImageReferenceNormalizationKey(values []string) string {
	hash := sha256.New()
	for _, value := range values {
		_, _ = hash.Write([]byte{0})
		_, _ = hash.Write([]byte(value))
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func normalizeOpenAIImageReferenceValueCached(raw string, cache map[string]string) (string, error) {
	key := strings.TrimSpace(raw)
	if normalized, ok := cache[key]; ok {
		return normalized, nil
	}
	// Ingress is bounded by the HTTP body limit. Provider byte limits are
	// enforced after account selection, so Excel can retain original images.
	normalized, err := normalizeOpenAIImageReferenceURLWithImagePolicy(key, true)
	if err != nil {
		return "", err
	}
	cache[key] = normalized
	return normalized, nil
}

func normalizeOpenAIImagesRequestReferenceValues(req *OpenAIImagesRequest) error {
	if req == nil {
		return nil
	}
	key := openAIImagesRequestReferenceNormalizationKey(req)
	if req.referenceValuesNormalized && req.referenceNormalizationKey == key {
		return nil
	}
	if req.referenceNormalizationError != nil && req.referenceNormalizationKey == key {
		return req.referenceNormalizationError
	}
	req.referenceValuesNormalized = false
	req.referenceNormalizationError = nil
	req.referenceNormalizationKey = key
	cache := make(map[string]string)
	for i, raw := range req.InputImageURLs {
		normalized, err := normalizeOpenAIImageReferenceValueCached(raw, cache)
		if err != nil {
			normalizationErr := fmt.Errorf("input image reference %d is invalid: %w", i+1, err)
			req.referenceNormalizationError = normalizationErr
			return normalizationErr
		}
		req.InputImageURLs[i] = normalized
	}
	normalized, err := normalizeOpenAIImageReferenceValueCached(req.MaskImageURL, cache)
	if err != nil {
		normalizationErr := fmt.Errorf("mask image reference is invalid: %w", err)
		req.referenceNormalizationError = normalizationErr
		return normalizationErr
	}
	req.MaskImageURL = normalized
	for i := range req.referenceInputs {
		kind := classifyOpenAIImagesMultipartReferenceField(req.referenceInputs[i].FieldName)
		if kind != "image" && kind != "mask" {
			continue
		}
		normalized, err := normalizeOpenAIImageReferenceValueCached(req.referenceInputs[i].Value, cache)
		if err != nil {
			normalizationErr := fmt.Errorf("reference image %d is invalid: %w", i+1, err)
			req.referenceNormalizationError = normalizationErr
			return normalizationErr
		}
		req.referenceInputs[i].Value = normalized
	}
	req.referenceValuesNormalized = true
	req.referenceNormalizationKey = openAIImagesRequestReferenceNormalizationKey(req)
	return nil
}

func cloneOpenAIReferenceInputs(inputs []openAIReferenceInput) []openAIReferenceInput {
	cloned := make([]openAIReferenceInput, 0, len(inputs))
	for _, input := range inputs {
		entry := openAIReferenceInput{
			FieldName:    input.FieldName,
			Value:        input.Value,
			RefID:        input.RefID,
			FileName:     input.FileName,
			excelHistory: input.excelHistory,
		}
		if input.Upload != nil {
			uploadCopy := *input.Upload
			uploadCopy.Data = cloneOpenAIImageBytes(input.Upload.Data)
			entry.Upload = &uploadCopy
		}
		cloned = append(cloned, entry)
	}
	return cloned
}

func collectOpenAIReferenceInputs(req *OpenAIImagesRequest) ([]openAIReferenceInput, error) {
	if req == nil {
		return nil, fmt.Errorf("parsed images request is required")
	}
	if req.referenceNormalizationError != nil {
		return nil, req.referenceNormalizationError
	}
	if len(req.referenceInputs) > 0 {
		return cloneOpenAIReferenceInputs(req.referenceInputs), nil
	}
	inputs := make([]openAIReferenceInput, 0, len(req.Uploads)+len(req.InputImageURLs)+1)
	for _, upload := range req.Uploads {
		uploadCopy := upload
		inputs = append(inputs, openAIReferenceInput{
			FieldName: strings.TrimSpace(upload.FieldName),
			Upload:    &uploadCopy,
		})
	}
	for _, raw := range req.InputImageURLs {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		inputs = append(inputs, openAIReferenceInput{
			FieldName: "image",
			Value:     trimmed,
		})
	}
	if req.MaskUpload != nil {
		maskCopy := *req.MaskUpload
		inputs = append(inputs, openAIReferenceInput{
			FieldName: "mask",
			Upload:    &maskCopy,
		})
	} else if trimmed := strings.TrimSpace(req.MaskImageURL); trimmed != "" {
		inputs = append(inputs, openAIReferenceInput{
			FieldName: "mask",
			Value:     trimmed,
		})
	}
	return inputs, nil
}

func appendOpenAIImagesJSONEditImageReference(req *OpenAIImagesRequest, fieldName string, path string, value gjson.Result) error {
	if value.Type == gjson.String {
		return appendOpenAIImagesReferenceValue(req, fieldName, value.String())
	}
	if !value.IsObject() {
		return fmt.Errorf("%s must be a string or object with image_url or file_id", path)
	}
	if fileID := value.Get("file_id"); fileID.Exists() {
		if fileID.Type != gjson.String {
			return fmt.Errorf("%s.file_id must be a string", path)
		}
		refID, err := parseOpenAIImagePreuploadRefFromFileID(fileID.String())
		if err != nil {
			return fmt.Errorf("%s.file_id is not supported: %w", path, err)
		}
		return appendOpenAIImagesReferenceRefID(req, fieldName, refID)
	}
	if imageURL := value.Get("image_url"); imageURL.Exists() {
		if imageURL.Type != gjson.String {
			return fmt.Errorf("%s.image_url must be a string", path)
		}
		return appendOpenAIImagesReferenceValue(req, fieldName, imageURL.String())
	}
	if url := value.Get("url"); url.Exists() {
		if url.Type != gjson.String {
			return fmt.Errorf("%s.url must be a string", path)
		}
		return appendOpenAIImagesReferenceValue(req, fieldName, url.String())
	}
	return fmt.Errorf("%s must contain image_url or file_id", path)
}

func parseOpenAIImagesJSONEditReferenceInputs(body []byte, req *OpenAIImagesRequest) error {
	if req == nil {
		return fmt.Errorf("parsed images request is required")
	}

	var parseErr error
	gjson.ParseBytes(body).ForEach(func(key, value gjson.Result) bool {
		switch key.String() {
		case "image":
			if value.IsArray() {
				for _, item := range value.Array() {
					if err := appendOpenAIImagesJSONEditImageReference(req, "image", "image[]", item); err != nil {
						parseErr = err
						return false
					}
				}
				break
			}
			if err := appendOpenAIImagesJSONEditImageReference(req, "image", "image", value); err != nil {
				parseErr = err
				return false
			}
		case "images":
			if !value.IsArray() {
				parseErr = fmt.Errorf("invalid images field type")
				return false
			}
			for _, item := range value.Array() {
				if err := appendOpenAIImagesJSONEditImageReference(req, "image", "images[]", item); err != nil {
					parseErr = err
					return false
				}
			}
		case "mask":
			if value.Type == gjson.String {
				if err := appendOpenAIImagesReferenceValue(req, "mask", value.String()); err != nil {
					parseErr = err
					return false
				}
				break
			}
			if !value.IsObject() {
				parseErr = fmt.Errorf("mask must be a string or object with image_url")
				return false
			}
			if value.Get("file_id").Exists() {
				parseErr = fmt.Errorf("mask.file_id is not supported (use mask.image_url instead)")
				return false
			}
			maskImageURL := value.Get("image_url")
			if !maskImageURL.Exists() {
				parseErr = fmt.Errorf("mask must contain image_url")
				return false
			}
			if maskImageURL.Type != gjson.String {
				parseErr = fmt.Errorf("mask.image_url must be a string")
				return false
			}
			if err := appendOpenAIImagesReferenceValue(req, "mask", maskImageURL.String()); err != nil {
				parseErr = err
				return false
			}
		}
		return true
	})
	if parseErr != nil {
		return parseErr
	}
	if !hasOpenAIImagesImageReferenceInput(req) {
		return fmt.Errorf("image input is required")
	}
	return nil
}

func (s *OpenAIGatewayService) decodeOpenAIReferenceInputs(ctx context.Context, inputs []openAIReferenceInput) ([]OpenAIImagesUpload, error) {
	return s.decodeOpenAIReferenceInputsForRequest(ctx, nil, inputs)
}

func (s *OpenAIGatewayService) decodeOpenAIReferenceInputsForRequest(ctx context.Context, req *OpenAIImagesRequest, inputs []openAIReferenceInput) ([]OpenAIImagesUpload, error) {
	decoded := make([]OpenAIImagesUpload, 0, len(inputs))
	for index, input := range inputs {
		cacheKey := openAIReferenceInputDecodedCacheKey(input, index+1)
		if cached, ok := req.getDecodedReferenceUpload(cacheKey); ok {
			decoded = append(decoded, cached)
			continue
		}

		if input.Upload != nil {
			upload := *input.Upload
			if upload.FieldName == "" {
				upload.FieldName = strings.TrimSpace(input.FieldName)
			}
			if err := validateOpenAIReferenceInputDataSize(upload.Data); err != nil {
				return nil, fmt.Errorf("decode reference input %d: %w", index+1, err)
			}
			req.setDecodedReferenceUpload(cacheKey, upload)
			decoded = append(decoded, cloneOpenAIImagesUpload(upload))
			continue
		}
		upload, err := s.decodeOpenAIReferenceInput(ctx, input, index+1)
		if err != nil {
			return nil, err
		}
		req.setDecodedReferenceUpload(cacheKey, upload)
		decoded = append(decoded, cloneOpenAIImagesUpload(upload))
	}
	return decoded, nil
}

func openAIReferenceInputDecodedCacheKey(input openAIReferenceInput, index int) string {
	if openAIBackendReferenceInputPreuploadRefID(input) != "" {
		return ""
	}
	parts := []string{
		fmt.Sprintf("%d", index),
		strings.TrimSpace(input.FieldName),
		strings.TrimSpace(input.Value),
		strings.TrimSpace(input.RefID),
		strings.TrimSpace(input.FileName),
	}
	if input.Upload != nil {
		dataHash := sha256.Sum256(input.Upload.Data)
		parts = append(parts, "upload")
		parts = append(parts, strings.TrimSpace(input.Upload.FieldName), strings.TrimSpace(input.Upload.FileName), strings.TrimSpace(input.Upload.ContentType), fmt.Sprintf("%x", dataHash))
	} else {
		parts = append(parts, "value")
	}
	return strings.Join(parts, "\x00")
}

func cloneOpenAIImagesUpload(upload OpenAIImagesUpload) OpenAIImagesUpload {
	cloned := upload
	cloned.Data = cloneOpenAIImageBytes(upload.Data)
	return cloned
}

func (r *OpenAIImagesRequest) getDecodedReferenceUpload(key string) (OpenAIImagesUpload, bool) {
	if r == nil || strings.TrimSpace(key) == "" || r.decodedReferenceUploadByKey == nil {
		return OpenAIImagesUpload{}, false
	}
	upload, ok := r.decodedReferenceUploadByKey[key]
	if !ok {
		return OpenAIImagesUpload{}, false
	}
	return cloneOpenAIImagesUpload(upload), true
}

func (r *OpenAIImagesRequest) setDecodedReferenceUpload(key string, upload OpenAIImagesUpload) {
	if r == nil || strings.TrimSpace(key) == "" {
		return
	}
	if r.decodedReferenceUploadByKey == nil {
		r.decodedReferenceUploadByKey = make(map[string]OpenAIImagesUpload)
	}
	r.decodedReferenceUploadByKey[key] = cloneOpenAIImagesUpload(upload)
}

func (s *OpenAIGatewayService) decodeOpenAIReferenceInput(ctx context.Context, input openAIReferenceInput, index int) (OpenAIImagesUpload, error) {
	raw := strings.TrimSpace(input.Value)
	if raw == "" {
		return OpenAIImagesUpload{}, fmt.Errorf("decode reference input %d: value is empty", index)
	}

	fieldName := strings.TrimSpace(input.FieldName)
	if fieldName == "" {
		fieldName = "image"
	}

	requireImage := classifyOpenAIImagesMultipartReferenceField(fieldName) != "file"
	if isHTTPURL(raw) {
		if err := emitOpenAIReferenceDownloadReasoning(ctx, input, index); err != nil {
			return OpenAIImagesUpload{}, fmt.Errorf("decode reference input %d: %w", index, err)
		}
		data, contentType, err := s.downloadOpenAIReferenceInput(ctx, raw, requireImage)
		if err != nil {
			return OpenAIImagesUpload{}, fmt.Errorf("decode reference input %d: %w", index, err)
		}
		return OpenAIImagesUpload{
			FieldName:   fieldName,
			FileName:    coalesceOpenAIFileName(input.FileName, buildOpenAIReferenceInputFileName(raw, contentType, index)),
			ContentType: contentType,
			Data:        data,
		}, nil
	}

	if isOpenAIReferenceDataURL(raw) {
		data, contentType, err := decodeOpenAIReferenceInputDataURL(raw, requireImage)
		if err != nil {
			return OpenAIImagesUpload{}, fmt.Errorf("decode reference input %d: %w", index, err)
		}
		return OpenAIImagesUpload{
			FieldName:   fieldName,
			FileName:    coalesceOpenAIFileName(input.FileName, buildOpenAIReferenceInputFileName("", contentType, index)),
			ContentType: contentType,
			Data:        data,
		}, nil
	}

	normalized := normalizeOpenAIImageBase64(raw)
	if normalized == "" {
		return OpenAIImagesUpload{}, fmt.Errorf("decode reference input %d: unsupported reference input", index)
	}
	data, err := base64.StdEncoding.DecodeString(normalized)
	if err != nil {
		return OpenAIImagesUpload{}, fmt.Errorf("decode reference input %d: decode base64: %w", index, err)
	}
	if err := validateOpenAIReferenceInputDataSize(data); err != nil {
		return OpenAIImagesUpload{}, fmt.Errorf("decode reference input %d: %w", index, err)
	}
	contentType, err := normalizeOpenAIReferenceContentType("", data, requireImage)
	if err != nil {
		return OpenAIImagesUpload{}, fmt.Errorf("decode reference input %d: %w", index, err)
	}
	return OpenAIImagesUpload{
		FieldName:   fieldName,
		FileName:    coalesceOpenAIFileName(input.FileName, buildOpenAIReferenceInputFileName("", contentType, index)),
		ContentType: contentType,
		Data:        data,
	}, nil
}

func (s *OpenAIGatewayService) downloadOpenAIReferenceInput(ctx context.Context, rawURL string, requireImage bool) ([]byte, string, error) {
	return s.downloadOpenAIReferenceInputLimited(ctx, rawURL, requireImage, openAIImageMaxDownloadBytes)
}

func (s *OpenAIGatewayService) downloadOpenAIReferenceInputLimited(ctx context.Context, rawURL string, requireImage bool, maxBytes int64) ([]byte, string, error) {
	if s == nil || s.httpUpstream == nil {
		return nil, "", fmt.Errorf("http upstream is required for remote reference inputs")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	upstreamReq, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSpace(rawURL), nil)
	if err != nil {
		return nil, "", err
	}
	upstreamReq.Header.Set("Accept", "image/*,*/*;q=0.8")
	upstreamReq.Header.Set("User-Agent", openAIImageBackendUserAgent)

	// 复用现有 httpUpstream，继续走当前服务已有的上游/host 校验边界。
	resp, err := s.httpUpstream.Do(upstreamReq, "", 0, 0)
	if err != nil {
		if mappedErr := openAIImagesResponseHeaderTimeoutError(ctx, "failed to download remote image from upstream", err); mappedErr != nil {
			return nil, "", mappedErr
		}
		return nil, "", err
	}
	if resp == nil {
		return nil, "", fmt.Errorf("remote reference input returned no response")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, "", fmt.Errorf("remote reference input returned status %d", resp.StatusCode)
	}
	var reader io.Reader = resp.Body
	if maxBytes > 0 {
		reader = io.LimitReader(reader, maxBytes+1)
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, "", err
	}
	if maxBytes > 0 && int64(len(data)) > maxBytes {
		return nil, "", fmt.Errorf("remote reference image exceeds download byte limit")
	}
	// A zero limit is reserved for Excel image references; ordinary callers
	// retain the independent download limit and typed attachment validation.
	if maxBytes > 0 || !requireImage {
		if err := validateOpenAIReferenceInputDataSize(data); err != nil {
			return nil, "", err
		}
	}
	contentType, err := normalizeOpenAIReferenceContentType(resp.Header.Get("Content-Type"), data, requireImage)
	if err != nil {
		return nil, "", err
	}
	return data, contentType, nil
}

func decodeOpenAIReferenceInputDataURL(raw string, requireImage bool) ([]byte, string, error) {
	return decodeOpenAIReferenceInputDataURLWithImagePolicy(raw, requireImage, false)
}

func decodeOpenAIReferenceInputDataURLWithImagePolicy(raw string, requireImage, unlimitedImages bool) ([]byte, string, error) {
	trimmed := strings.TrimSpace(raw)
	comma := strings.Index(trimmed, ",")
	if comma <= 0 || comma == len(trimmed)-1 {
		return nil, "", fmt.Errorf("invalid data url reference input")
	}
	mediaType := strings.TrimSpace(strings.TrimPrefix(trimmed[:comma], "data:"))
	if !strings.Contains(strings.ToLower(mediaType), ";base64") {
		return nil, "", fmt.Errorf("data url reference input must be base64 encoded")
	}
	contentType := strings.TrimSpace(mediaType)
	if semi := strings.Index(contentType, ";"); semi >= 0 {
		contentType = strings.TrimSpace(contentType[:semi])
	}
	if contentType == "" {
		return nil, "", fmt.Errorf("invalid data url reference input")
	}
	encoded := normalizeOpenAIImageBase64(trimmed[comma+1:])
	if encoded == "" {
		return nil, "", fmt.Errorf("invalid data url reference input")
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, "", fmt.Errorf("decode data url reference input: %w", err)
	}
	if !unlimitedImages || !isOpenAIReferenceInputImage(data) {
		if err := validateOpenAIReferenceInputDataSize(data); err != nil {
			return nil, "", err
		}
	}
	contentType, err = normalizeOpenAIReferenceContentType(contentType, data, requireImage)
	if err != nil {
		return nil, "", err
	}
	return data, contentType, nil
}

func normalizeOpenAIReferenceContentType(contentType string, data []byte, requireImage bool) (string, error) {
	trimmed := strings.TrimSpace(contentType)
	if trimmed != "" {
		if parsed, _, err := mime.ParseMediaType(trimmed); err == nil {
			trimmed = parsed
		}
	}
	if trimmed == "" {
		trimmed = http.DetectContentType(data)
	}
	if requireImage && !strings.HasPrefix(strings.ToLower(trimmed), "image/") {
		return "", fmt.Errorf("reference input is not an image")
	}
	return trimmed, nil
}

func emitOpenAIReferenceDownloadReasoning(ctx context.Context, input openAIReferenceInput, index int) error {
	progressWriter := OpenAIResponsesImageProgressWriterFromContext(ctx)
	if progressWriter == nil {
		return nil
	}
	label := openAIReferenceInputProgressLabel(input, index)
	return progressWriter.EmitReasoning(fmt.Sprintf("正在下载 %s", label))
}

func openAIReferenceInputProgressLabel(input openAIReferenceInput, index int) string {
	return openAIReferenceProgressLabel(input.FieldName, input.FileName, input.Value, index)
}

func openAIReferenceUploadProgressLabel(upload OpenAIImagesUpload, index int) string {
	return openAIReferenceProgressLabel(upload.FieldName, upload.FileName, "", index)
}

func openAIReferenceProgressLabel(fieldName string, fileName string, rawURL string, index int) string {
	if trimmed := strings.TrimSpace(fileName); trimmed != "" {
		return trimmed
	}
	if parsedURL, err := url.Parse(strings.TrimSpace(rawURL)); err == nil && parsedURL != nil {
		base := strings.TrimSpace(path.Base(parsedURL.Path))
		if base != "" && base != "." && base != "/" {
			return base
		}
		if host := strings.TrimSpace(parsedURL.Host); host != "" {
			return host
		}
	}
	if classifyOpenAIImagesMultipartReferenceField(fieldName) == "file" {
		return fmt.Sprintf("第 %d 个文件", index)
	}
	return fmt.Sprintf("第 %d 张参考图", index)
}

func buildOpenAIReferenceInputFileName(rawURL string, contentType string, index int) string {
	if parsedURL, err := url.Parse(strings.TrimSpace(rawURL)); err == nil {
		base := strings.TrimSpace(path.Base(parsedURL.Path))
		if base != "" && base != "." && base != "/" {
			if path.Ext(base) != "" {
				return base
			}
			if ext := openAIReferenceInputExtension(contentType); ext != "" {
				return base + ext
			}
			return base
		}
	}
	base := fmt.Sprintf("reference_%d", index)
	if ext := openAIReferenceInputExtension(contentType); ext != "" {
		return base + ext
	}
	return base
}

func openAIReferenceInputExtension(contentType string) string {
	switch strings.ToLower(strings.TrimSpace(contentType)) {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	case "text/plain":
		return ".txt"
	}
	extensions, err := mime.ExtensionsByType(strings.TrimSpace(contentType))
	if err != nil || len(extensions) == 0 {
		return ""
	}
	return extensions[0]
}

func isHTTPURL(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

func isOpenAIImageDataURL(raw string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(raw)), "data:image/")
}

func isOpenAIReferenceDataURL(raw string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(raw)), "data:")
}
