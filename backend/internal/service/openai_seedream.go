package service

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/url"
	"reflect"
	"strconv"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

func isSeedreamImageModel(model string) bool {
	model = strings.ToLower(strings.TrimSpace(model))
	return strings.HasPrefix(model, "doubao-seedream-") || strings.HasPrefix(model, "seedream-")
}

// Validate submitted capabilities strictly, but leave untouched legacy credentials readable.
func validateSeedreamAccountCredentials(account *Account, submitted map[string]any, previous ...map[string]any) error {
	raw, submittedCapability := submitted[openAIEndpointCapabilitiesCredentialKey]
	unchanged := len(previous) > 0 && reflect.DeepEqual(raw, previous[0][openAIEndpointCapabilitiesCredentialKey])
	if submittedCapability && raw != nil && !unchanged {
		empty := false
		switch v := raw.(type) {
		case []any:
			empty = len(v) == 0
		case []string:
			empty = len(v) == 0
		case map[string]any:
			empty = len(v) == 0
		case map[string]bool:
			empty = len(v) == 0
		}
		if !empty {
			if _, _, err := normalizeBulkOpenAIEndpointCapabilities(raw); err != nil {
				return err
			}
		}
	}
	// Inspect the stored selection independently of platform/type eligibility.
	probe := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: account.Credentials}
	selected, _ := probe.openAIEndpointCapabilitySet()
	if !selected[string(OpenAIEndpointCapabilitySeedream)] {
		return nil
	}
	if !account.IsOpenAIApiKey() || account.IsShadow() {
		return infraerrors.BadRequest("OPENAI_ENDPOINT_CAPABILITIES_INVALID", "seedream requires an OpenAI API key account")
	}
	if selected[string(OpenAIEndpointCapabilityImagesGenerations)] || selected[string(OpenAIEndpointCapabilityImagesEdits)] {
		return infraerrors.BadRequest("OPENAI_ENDPOINT_CAPABILITIES_INVALID", "seedream is mutually exclusive with images_generations and images_edits")
	}
	return nil
}

func buildSeedreamImagesURL(base string) string {
	parsed, err := url.Parse(strings.TrimSpace(base))
	if err != nil {
		return base
	} // Base URL validation is performed by the caller.
	path := strings.TrimRight(parsed.Path, "/")
	if !strings.HasSuffix(path, "/images/generations") {
		if !openAIBaseURLHasVersionSuffix(path) {
			path += "/api/v3"
		}
		path += "/images/generations"
	}
	parsed.Path, parsed.RawPath, parsed.Fragment = path, "", ""
	return parsed.String()
}

// Keep provider extensions in JSON and discard OpenAI-only editing options.
// Image uploads are collected separately so dropping a mask retains the reference.
func seedreamRequestFields(parsed *OpenAIImagesRequest, classifiedFiles ...bool) (map[string]any, error) {
	fields := make(map[string]any)
	if len(parsed.Body) == 0 {
		return fields, nil
	}
	mediaType, params, _ := mime.ParseMediaType(parsed.ContentType)
	if mediaType != "multipart/form-data" {
		decoder := json.NewDecoder(bytes.NewReader(parsed.Body))
		decoder.UseNumber()
		if err := decoder.Decode(&fields); err != nil || fields == nil {
			return nil, fmt.Errorf("seedream requires a JSON object")
		}
		if len(classifiedFiles) > 0 && classifiedFiles[0] {
			// Direct Images JSON does not parse file attachments. Do not forward
			// their contents while promising text-as-image conversion.
			for name := range fields {
				if isOpenAIImagesMultipartFileField(name) {
					return nil, openAITextInputError("Direct Images JSON file attachments are not supported; use Responses input_file or multipart file fields")
				}
			}
		}
		return fields, nil
	}
	if params["boundary"] == "" {
		return nil, fmt.Errorf("multipart boundary is required")
	}
	reader := multipart.NewReader(bytes.NewReader(parsed.Body), params["boundary"])
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		name := part.FormName()
		kind := classifyOpenAIImagesMultipartReferenceField(name)
		if kind == "image" || kind == "mask" || (kind == "file" && len(classifiedFiles) > 0 && classifiedFiles[0]) {
			_ = part.Close()
			continue
		}
		if part.FileName() != "" {
			_ = part.Close()
			return nil, fmt.Errorf("seedream does not support multipart field %s", name)
		}
		data, err := readOpenAIImagesMultipartTextPart(name, part)
		_ = part.Close()
		if err != nil {
			return nil, err
		}
		switch name {
		case "mask", "quality", "moderation", "input_fidelity", "style", "output_compression", "partial_images", "user":
			continue
		case "model", "prompt", "size", "response_format", "output_format", "background", "sequential_image_generation":
			fields[name] = string(data)
		case "n", "stream", "watermark", "layer_decomposition", "tools", "sequential_image_generation_options", "optimize_prompt_options":
			var value any
			decoder := json.NewDecoder(bytes.NewReader(data))
			decoder.UseNumber()
			if err := decoder.Decode(&value); err != nil {
				if name == "n" {
					return nil, fmt.Errorf("invalid seedream field %s", name)
				}
				continue
			}
			fields[name] = value
		default:
			// Unknown text options have no established Ark representation.
			continue
		}
	}
	return fields, nil
}

func buildSeedreamImagesBody(task *OpenAIImageTask, parsed *OpenAIImagesRequest, model string, textRenderOptions ...openAITextRenderBodyOptions) ([]byte, string, error) {
	if parsed == nil || task == nil {
		return nil, "", fmt.Errorf("seedream image task is required")
	}
	local := *parsed
	textAsImage := len(textRenderOptions) > 0
	var files []fireFlyTextFileReference
	if textAsImage {
		if err := textRenderOptions[0].Context.Err(); err != nil {
			return nil, "", err
		}
		if err := checkOpenAITextRequestBudget(len(parsed.Body), textRenderOptions[0].MaxBytes); err != nil {
			return nil, "", err
		}
	}
	classifyFiles := task.Downstream == OpenAIImageProtocolResponses || textAsImage || openAIImageTaskHasFileReference(task)
	if classifyFiles {
		// Drop masks before shared classification, which rejects preupload IDs.
		// Copy reference slices so the canonical task remains unchanged.
		classifiable := *task
		classifiable.HasMask, classifiable.MaskUpload, classifiable.MaskImageURL = false, nil, ""
		classifiable.referenceInputs = make([]openAIReferenceInput, 0, len(task.referenceInputs))
		for _, input := range task.referenceInputs {
			if classifyOpenAIImagesMultipartReferenceField(input.FieldName) != "mask" {
				classifiable.referenceInputs = append(classifiable.referenceInputs, input)
			}
		}
		classifiable.Uploads = make([]OpenAIImagesUpload, 0, len(task.Uploads))
		for _, upload := range task.Uploads {
			if classifyOpenAIImagesMultipartReferenceField(upload.FieldName) != "mask" {
				classifiable.Uploads = append(classifiable.Uploads, upload)
			}
		}
		inputs, texts, err := classifyOpenAIResponsesImagesReferences(&classifiable)
		if err != nil {
			return nil, "", err
		}
		files = texts
		local.referenceInputs = inputs
		local.Uploads, local.InputImageURLs = nil, nil
		if task.Downstream == OpenAIImageProtocolResponses {
			local.Body = nil
		}
		local.Prompt = task.Prompt
		if !textAsImage {
			local.Prompt = buildImagePromptWithTextFiles(task.Prompt, files)
		}
	}
	fields, err := seedreamRequestFields(&local, classifyFiles)
	if err != nil {
		return nil, "", err
	}
	if task.Downstream == OpenAIImageProtocolResponses {
		// Responses rebuilds the body; retain the explicitly supplied Ark watermark.
		original, err := seedreamRequestFields(parsed)
		if err != nil {
			return nil, "", err
		}
		if watermark, exists := original["watermark"]; exists {
			fields["watermark"] = watermark
		}
	}
	for _, name := range []string{"mask", "quality", "moderation", "input_fidelity", "style", "output_compression", "partial_images", "user"} {
		delete(fields, name)
	}
	if strings.TrimSpace(model) == "" {
		return nil, "", fmt.Errorf("seedream model is required")
	}
	fields["model"] = model
	if _, exists := fields["background"]; !exists && local.Background != "" {
		fields["background"] = local.Background
	}
	// Preserve Ark output formats; OpenAI-only formats are omitted below.
	if _, exists := fields["output_format"]; !exists && local.OutputFormat != "" {
		fields["output_format"] = local.OutputFormat
	}
	if _, exists := fields["prompt"]; !exists || len(files) > 0 {
		fields["prompt"] = local.Prompt
	}
	if prompt, ok := fields["prompt"].(string); (!ok || strings.TrimSpace(prompt) == "") && fields["layer_decomposition"] != true {
		return nil, "", fmt.Errorf("seedream prompt is required")
	}
	if _, exists := fields["size"]; !exists && local.ExplicitSize {
		fields["size"] = local.Size
	}
	if _, exists := fields["response_format"]; !exists {
		if local.ResponseFormat != "" {
			fields["response_format"] = local.ResponseFormat
		} else if task.Downstream == OpenAIImageProtocolResponses {
			// Responses defaults to inline output; ask Ark for it directly.
			// Explicit formats and the Images upstream default remain unchanged.
			fields["response_format"] = "b64_json"
		}
	}
	// Downstream streaming is rendered by the shared egress; Responses does not
	// require the provider to stream. Direct native streaming is preserved.
	inputs, err := collectOpenAIReferenceInputs(&local)
	if err != nil {
		return nil, "", err
	}
	retained := inputs[:0]
	for _, input := range inputs {
		if classifyOpenAIImagesMultipartReferenceField(input.FieldName) != "mask" {
			retained = append(retained, input)
		}
	}
	inputs = retained
	renderText := textAsImage && len(files) > 0
	if renderText {
		// Keep the user's generation instruction; only attachment contents become
		// reference pages, using the same short guidance as native Images Edits.
		rendered, err := renderOpenAITextReferencePages(textRenderOptions[0].Context, files, len(inputs), false)
		if err != nil {
			return nil, "", err
		}
		fields["prompt"] = local.Prompt + "\n\n" + openAITextReferenceNote
		for _, upload := range rendered {
			inputs = append(inputs, openAIReferenceInput{FieldName: "image", Upload: &upload})
		}
	}
	images := make([]string, 0, len(inputs))
	encodedImageBytes := 0
	for i, input := range inputs {
		if input.RefID != "" || (classifyOpenAIImagesMultipartReferenceField(input.FieldName) != "image") {
			return nil, "", fmt.Errorf("seedream only supports image URL or uploaded image references")
		}
		value := input.Value
		if input.Upload != nil {
			upload := *input.Upload
			if err := validateOpenAIReferenceInputSize(len(upload.Data)); err != nil {
				return nil, "", err
			}
			if strings.EqualFold(upload.ContentType, "application/octet-stream") {
				upload.ContentType = ""
			}
			upload.ContentType, err = normalizeOpenAIReferenceContentType(upload.ContentType, upload.Data, true)
			if err != nil {
				return nil, "", err
			}
			inputs[i].Upload = &upload
			value = "data:" + upload.ContentType + ";base64,"
			encodedImageBytes += base64.StdEncoding.EncodedLen(len(upload.Data))
		}
		images = append(images, value)
	}
	if len(images) > 0 {
		if len(images) == 1 {
			fields["image"] = images[0]
		} else {
			fields["image"] = images
		}
		delete(fields, "images")
	}
	if n, exists := fields["n"]; exists {
		number, ok := n.(json.Number)
		if !ok {
			return nil, "", fmt.Errorf("seedream n must be a positive integer")
		}
		count, err := number.Int64()
		if err != nil || count < 1 {
			return nil, "", fmt.Errorf("seedream n must be a positive integer")
		}
		local.N = 1
		if count <= 15 {
			local.N = int(count)
		}
		delete(fields, "n")
	}
	if local.N > 1 {
		// Explicit Ark sequence settings take precedence over OpenAI's n.
		if _, exists := fields["sequential_image_generation_options"]; !exists && fields["sequential_image_generation"] != "disabled" {
			fields["sequential_image_generation_options"] = map[string]any{"max_images": local.N}
			fields["sequential_image_generation"] = "auto"
		}
	}
	normalizeSeedreamImageOptions(fields, model)
	if err := validateSeedreamImageFields(fields, model); err != nil {
		return nil, "", err
	}
	if _, exists := fields["watermark"]; !exists {
		fields["watermark"] = false
	}
	if renderText {
		// Image entries currently contain their data-URL headers only. Base64
		// needs no JSON escaping, so count its exact length once, alongside
		// the final retained fields and the encoder's terminating newline.
		metadata, err := json.Marshal(fields)
		if err != nil {
			return nil, "", openAITextSerializationError(err)
		}
		if err := checkOpenAITextRequestBudget(len(metadata)+encodedImageBytes+1, textRenderOptions[0].MaxBytes); err != nil {
			return nil, "", err
		}
	}
	for i, input := range inputs {
		if input.Upload != nil {
			images[i], err = openAIImageUploadToDataURL(*input.Upload)
			if err != nil {
				return nil, "", err
			}
		}
	}
	if len(images) == 1 {
		fields["image"] = images[0]
	}
	if renderText {
		var body bytes.Buffer
		writer := &openAITextRequestWriter{ctx: textRenderOptions[0].Context, dst: &body, remaining: textRenderOptions[0].MaxBytes}
		if err := json.NewEncoder(writer).Encode(fields); err != nil {
			return nil, "", openAITextSerializationError(err)
		}
		return body.Bytes(), "application/json", nil
	}
	body, err := json.Marshal(fields)
	return body, "application/json", err
}

// Ark image-generation API (82379/1541523): 5.0 pro/flash support single
// generation, 1K/1.5K/2K, and 921600..4624220 pixels, unlike 4.x/5.0 lite.
func normalizeSeedreamImageOptions(fields map[string]any, model string) {
	model = strings.ToLower(model)
	single := strings.Contains(model, "seedream-5-0-pro") || strings.Contains(model, "seedream-5-0-flash")
	if single {
		delete(fields, "sequential_image_generation")
		delete(fields, "sequential_image_generation_options")
		delete(fields, "stream")
	}
	if fields["background"] == "auto" {
		delete(fields, "background")
	}
	if format, exists := fields["output_format"]; exists && format != "png" && format != "jpeg" {
		delete(fields, "output_format")
	}
	normalizeSeedreamImageSizeFields(fields, model)
}

// Shared by payload construction and account-local scheduling; this is the
// only model-specific size conversion table.
func normalizeSeedreamImageSizeFields(fields map[string]any, model string) {
	model = strings.ToLower(model)
	single := strings.Contains(model, "seedream-5-0-pro") || strings.Contains(model, "seedream-5-0-flash")
	raw, exists := fields["size"]
	if !exists {
		return
	}
	size, ok := raw.(string)
	if !ok || strings.EqualFold(strings.TrimSpace(size), "auto") {
		delete(fields, "size")
		return
	}
	size = strings.TrimSpace(size)
	minPixels, maxPixels := int64(0), int64(0)
	tiers := ""
	switch {
	case single:
		minPixels, maxPixels, tiers = 921600, 4624220, "|1K|1.5K|2K|"
	case strings.Contains(model, "seedream-4-0"):
		minPixels, maxPixels, tiers = 921600, 16777216, "|1K|2K|4K|"
	case strings.Contains(model, "seedream-4-5"):
		minPixels, maxPixels, tiers = 3686400, 16777216, "|2K|4K|"
	case strings.Contains(model, "seedream-5-0-lite"):
		minPixels, maxPixels, tiers = 3686400, 16777216, "|2K|3K|4K|"
	}
	if tiers != "" && strings.Contains(tiers, "|"+size+"|") {
		fields["size"] = size
		return
	}
	width, height, found := strings.Cut(size, "x")
	w, werr := strconv.ParseInt(width, 10, 32)
	h, herr := strconv.ParseInt(height, 10, 32)
	validPixels := found && werr == nil && herr == nil && w > 0 && h > 0
	if validPixels && (tiers == "" || (fields["layer_decomposition"] != true && w*h >= minPixels && w*h <= maxPixels && w <= 16*h && h <= 16*w)) {
		fields["size"] = size
		return
	}
	// Endpoint IDs hide the model: retain recognized Ark tiers without guessing
	// their limits, but omit malformed optional sizes.
	if tiers == "" && (size == "1K" || size == "1.5K" || size == "2K" || size == "3K" || size == "4K") {
		return
	}
	delete(fields, "size")
	if tiers != "" && (validPixels || size == "1K" || size == "1.5K" || size == "3K" || size == "4K") {
		fields["size"] = "2K"
		if validPixels && w*h > maxPixels && strings.Contains(tiers, "|4K|") {
			fields["size"] = "4K"
		}
	}
}

func validateSeedreamImageFields(fields map[string]any, model string) error {
	count := 0
	if image, exists := fields["image"]; exists {
		switch value := image.(type) {
		case string:
			if strings.TrimSpace(value) == "" {
				return fmt.Errorf("seedream image cannot be empty")
			}
			count = 1
		case []string:
			count = len(value)
		case []any:
			count = len(value)
			for _, item := range value {
				if v, ok := item.(string); !ok || strings.TrimSpace(v) == "" {
					return fmt.Errorf("seedream image array must contain non-empty strings")
				}
			}
		default:
			return fmt.Errorf("seedream image must be a string or string array")
		}
	}
	maxImages := 1
	mode, exists := fields["sequential_image_generation"]
	if exists && mode != "auto" && mode != "disabled" {
		delete(fields, "sequential_image_generation")
		delete(fields, "sequential_image_generation_options")
		mode = nil
	}
	if options, exists := fields["sequential_image_generation_options"]; exists {
		encoded, _ := json.Marshal(options)
		var opts struct {
			MaxImages int `json:"max_images"`
		}
		if err := json.Unmarshal(encoded, &opts); err != nil || opts.MaxImages < 1 || opts.MaxImages > 15 {
			delete(fields, "sequential_image_generation_options")
			fields["sequential_image_generation"] = "disabled"
		} else {
			maxImages = opts.MaxImages
		}
	} else if mode == "auto" {
		maxImages = 15 - count
	}
	if count > 14 {
		return fmt.Errorf("seedream supports at most 14 reference images")
	}
	if maxImages < 1 || count+maxImages > 15 {
		delete(fields, "sequential_image_generation_options")
		fields["sequential_image_generation"] = "disabled"
	}
	if format, exists := fields["response_format"]; exists && format != "url" && format != "b64_json" {
		delete(fields, "response_format")
	}
	for _, key := range []string{"watermark", "stream"} {
		if value, exists := fields[key]; exists {
			if _, ok := value.(bool); !ok {
				delete(fields, key)
			}
		}
	}
	model = strings.ToLower(model)
	if strings.Contains(model, "seedream-5-0-pro") || strings.Contains(model, "seedream-5-0-flash") {
		if count > 10 {
			return fmt.Errorf("this seedream model supports at most 10 reference images")
		}
	}
	return nil
}
