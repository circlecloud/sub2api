package service

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
)

func ParseOpenAIResponsesImageTask(body []byte) (*OpenAIImageTask, error) {
	if len(body) == 0 || !gjson.ValidBytes(body) {
		return nil, fmt.Errorf("failed to parse request body")
	}

	model := strings.TrimSpace(gjson.GetBytes(body, "model").String())
	requestModel := model
	imageTool := openAIImageResponsesBodyImageTool(body)
	formatOption := gjson.GetBytes(body, "output_format")
	if !formatOption.Exists() {
		formatOption = imageTool.Get("output_format")
	}
	if isOpenAIImageAnimatedOrVectorFormat(formatOption.String()) {
		if toolModel := imageTool.Get("model"); toolModel.Exists() && (toolModel.Type != gjson.String || strings.TrimSpace(toolModel.String()) == "") {
			return nil, fmt.Errorf("image_generation.model must be a non-empty string")
		}
	}
	if IsOpenAIImageSpecialFormatRequest(body) {
		if toolModel := imageTool.Get("model"); toolModel.Exists() {
			requestModel = strings.TrimSpace(toolModel.String())
		}
	} else if !IsOpenAIImageGenerationModel(requestModel) {
		return nil, fmt.Errorf("responses image route requires an image model")
	}

	prompt := strings.TrimSpace(gjson.GetBytes(body, "prompt").String())
	var inputPrompt string
	var inputImages []string
	var referenceInputs []openAIReferenceInput
	if input := gjson.GetBytes(body, "input"); input.Exists() {
		var err error
		inputPrompt, inputImages, referenceInputs, err = extractOpenAIResponsesImageInput(body)
		if err != nil {
			return nil, err
		}
	}
	if prompt == "" {
		prompt = inputPrompt
	}
	if strings.TrimSpace(prompt) == "" {
		return nil, fmt.Errorf("prompt or input text is required")
	}

	task := &OpenAIImageTask{
		Downstream:      OpenAIImageProtocolResponses,
		Model:           model,
		RequestModel:    requestModel,
		Prompt:          prompt,
		InputImageURLs:  cloneOpenAIImageStringSlice(inputImages),
		referenceInputs: cloneOpenAIReferenceInputs(referenceInputs),
		Endpoint:        openAIImagesGenerationsEndpoint,
		ContentType:     "application/json",
		N:               1,
		ExplicitModel:   true,
		Body:            cloneOpenAIImageBytes(body),
		bodyHash:        hashOpenAIImageBody(body),
	}
	if len(task.InputImageURLs) > 0 || len(task.referenceInputs) > 0 {
		task.Endpoint = openAIImagesEditsEndpoint
	}

	if stream := gjson.GetBytes(body, "stream"); stream.Exists() {
		if stream.Type != gjson.True && stream.Type != gjson.False {
			return nil, fmt.Errorf("invalid stream field type")
		}
		task.Stream = stream.Bool()
	}
	n := imageTool.Get("n")
	if !n.Exists() {
		n = gjson.GetBytes(body, "n")
	}
	if n.Exists() {
		if n.Type != gjson.Number || n.Int() <= 0 || n.Float() != float64(n.Int()) {
			return nil, fmt.Errorf("n must be a positive integer")
		}
		task.N, task.ExplicitN = int(n.Int()), true
	}
	// Responses declares partial_images on the image_generation tool.
	partialLimit := int(imageTool.Get("partial_images").Int())
	task.downstreamPartialImages = &partialLimit
	imageStringOption := func(path string) string {
		if value := strings.TrimSpace(gjson.GetBytes(body, path).String()); value != "" {
			return value
		}
		if imageTool.Exists() {
			return strings.TrimSpace(imageTool.Get(path).String())
		}
		return ""
	}
	imageNumberOption := func(path string) gjson.Result {
		value := gjson.GetBytes(body, path)
		if value.Exists() {
			return value
		}
		if imageTool.Exists() {
			return imageTool.Get(path)
		}
		return gjson.Result{}
	}
	imageOption := func(path string) gjson.Result {
		value := gjson.GetBytes(body, path)
		if value.Exists() {
			return value
		}
		if imageTool.Exists() {
			return imageTool.Get(path)
		}
		return gjson.Result{}
	}

	for _, field := range []struct {
		name string
		dest any
	}{
		{"frame_count", &task.FrameCount},
		{"frame_duration_ms", &task.FrameDurationMS},
		{"svg", &task.SVG},
	} {
		if value := imageOption(field.name); value.Exists() {
			if field.name == "svg" {
				task.svgPresent = true
			}
			if err := json.Unmarshal([]byte(value.Raw), field.dest); err != nil {
				return nil, fmt.Errorf("invalid %s field: %w", field.name, err)
			}
			task.HasNativeOptions = true
		}
	}
	if complexity := imageStringOption("complexity"); complexity != "" {
		task.Complexity = complexity
		task.HasNativeOptions = true
	}
	if imageOption("markup").Exists() {
		return nil, fmt.Errorf("markup requires a native Images request")
	}
	if mask := imageOption("mask"); mask.Exists() {
		maskURL, maskRefID, err := extractOpenAIResponsesMaskReference(mask)
		if err != nil {
			return nil, err
		}
		task.HasMask = true
		task.Endpoint = openAIImagesEditsEndpoint
		if maskURL != "" {
			task.MaskImageURL = maskURL
			task.referenceInputs = appendOpenAIImagesMaskReferenceInput(task.referenceInputs, openAIReferenceInput{FieldName: "mask", Value: maskURL})
		}
		if maskRefID != "" {
			task.referenceInputs = appendOpenAIImagesMaskReferenceInput(task.referenceInputs, openAIReferenceInput{FieldName: "mask", RefID: maskRefID})
		}
	}

	if size := imageStringOption("size"); size != "" {
		task.Size = size
		task.ExplicitSize = true
	}
	originalSize := task.Size
	task.originalSize = &originalSize
	if quality := imageStringOption("quality"); quality != "" {
		task.Quality = quality
		task.HasNativeOptions = true
	}
	if background := imageStringOption("background"); background != "" {
		task.Background = background
		task.HasNativeOptions = true
	}
	if outputFormat := imageStringOption("output_format"); outputFormat != "" {
		task.OutputFormat = outputFormat
		task.HasNativeOptions = true
	}
	if moderation := imageStringOption("moderation"); moderation != "" {
		task.Moderation = moderation
		task.HasNativeOptions = true
	}
	if inputFidelity := imageStringOption("input_fidelity"); inputFidelity != "" {
		task.InputFidelity = inputFidelity
		task.HasNativeOptions = true
	}
	if style := imageStringOption("style"); style != "" {
		task.Style = style
		task.HasNativeOptions = true
	}
	if outputCompression := imageNumberOption("output_compression"); outputCompression.Exists() {
		if outputCompression.Type != gjson.Number {
			return nil, fmt.Errorf("invalid output_compression field type")
		}
		value := int(outputCompression.Int())
		task.OutputCompression = &value
		task.HasNativeOptions = true
	}
	partialImages := imageNumberOption("partial_images")
	if imageTool.Exists() {
		partialImages = imageTool.Get("partial_images")
	}
	if partialImages.Exists() {
		if partialImages.Type != gjson.Number {
			return nil, fmt.Errorf("invalid partial_images field type")
		}
		value := int(partialImages.Int())
		task.PartialImages = &value
		task.HasNativeOptions = true
	}
	task.ResponseFormat = strings.ToLower(strings.TrimSpace(gjson.GetBytes(body, "response_format").String()))
	task.normalize()
	if err := captureOpenAIImageQualityInput(task); err != nil {
		return nil, err
	}
	if err := normalizeOpenAIImageTaskReferenceValues(task); err != nil {
		return nil, err
	}
	if task.HasMask && openAIImageTaskHasFileReference(task) {
		return nil, fmt.Errorf("mask cannot be combined with input_file")
	}
	// Native preupload image references are valid here even when the Images
	// fallback cannot materialize them. File+mask was rejected above.
	if task.HasMask && len(task.InputImageURLs) == 0 && len(task.Uploads) == 0 && openAIResponsesImagesReferenceImageCount(task.referenceInputs) == 0 {
		return nil, fmt.Errorf("mask requires at least one image reference")
	}
	return task, nil
}

func extractOpenAIResponsesMaskReference(value gjson.Result) (string, string, error) {
	if value.Type == gjson.String {
		trimmed := strings.TrimSpace(value.String())
		if trimmed == "" {
			return "", "", fmt.Errorf("mask must not be empty")
		}
		if refID, ok := parseOpenAIImagePreuploadRefFromString(trimmed); ok {
			return "", refID, nil
		}
		return trimmed, "", nil
	}
	if !value.IsObject() {
		return "", "", fmt.Errorf("mask must be a string or object with image_url")
	}
	if fileID := value.Get("file_id"); fileID.Exists() {
		if fileID.Type != gjson.String {
			return "", "", fmt.Errorf("mask.file_id must be a string")
		}
		refID, err := parseOpenAIImagePreuploadRefFromFileID(fileID.String())
		if err != nil {
			return "", "", fmt.Errorf("mask.file_id is not supported: %w", err)
		}
		return "", refID, nil
	}
	for _, path := range []string{"image_url", "url"} {
		candidate := value.Get(path)
		if !candidate.Exists() {
			continue
		}
		if candidate.Type != gjson.String {
			return "", "", fmt.Errorf("mask.%s must be a string", path)
		}
		trimmed := strings.TrimSpace(candidate.String())
		if trimmed == "" {
			return "", "", fmt.Errorf("mask.%s must not be empty", path)
		}
		if refID, ok := parseOpenAIImagePreuploadRefFromString(trimmed); ok {
			return "", refID, nil
		}
		return trimmed, "", nil
	}
	return "", "", fmt.Errorf("mask must contain image_url")
}

func ValidateOpenAIImageBackendRouteTask(task *OpenAIImageTask) error {
	if task == nil {
		return fmt.Errorf("parsed image task is required")
	}
	if task.N > 1 && task.Downstream == OpenAIImageProtocolResponses {
		return fmt.Errorf("responses image backend route supports only one image per request")
	}
	if task.N > 1 && strings.EqualFold(strings.TrimSpace(task.OutputFormat), "svg") {
		return fmt.Errorf("WebBackend SVG supports only one image per request")
	}
	if err := validateOpenAIImageBackendFormatTask(task); err != nil {
		return err
	}
	if err := validateOpenAIImageReferenceInputCountForUpstream(task, OpenAIImageProtocolBackend); err != nil {
		return err
	}
	return nil
}

// prepareOpenAIImageBackendRoutePlanTask keeps backend capability adaptation
// local to an account without consuming the options needed by the adapter.
func prepareOpenAIImageBackendRoutePlanTask(task *OpenAIImageTask) (*OpenAIImageTask, error) {
	prepared := cloneOpenAIImageTask(task)
	if prepared == nil {
		return nil, fmt.Errorf("parsed image task is required")
	}
	if err := ValidateOpenAIImageBackendRouteTask(prepared); err != nil {
		return nil, err
	}
	request := prepared.ToImagesRequest()
	if isOpenAIImageAnimatedOrVectorFormat(prepared.OutputFormat) {
		request.OutputFormat = ""
		request.FrameCount = nil
		request.FrameDurationMS = nil
		request.OutputCompression = nil
	}
	if openAIImagesRequestHasUndowngradableBackendParams(request) {
		return nil, fmt.Errorf("image backend route cannot downgrade parameters: %s", strings.Join(collectOpenAIImagesUndowngradableParams(request), ", "))
	}
	prepared.ImagesCapability = OpenAIImagesCapabilityBasic
	return prepared, nil
}

func PrepareOpenAIImageBackendRouteTask(task *OpenAIImageTask) (*OpenAIImageTask, error) {
	if err := ValidateOpenAIImageBackendRouteTask(task); err != nil {
		return nil, err
	}
	prepared := cloneOpenAIImageTask(task)
	if prepared == nil {
		return nil, fmt.Errorf("parsed image task is required")
	}
	size := task.imageInputSize()
	prepared.originalSize = &size
	originalSizeTier := normalizeOpenAIImageSizeTier(prepared.Size)
	prepared.Prompt = maybeAppendOpenAIImageBackendPromptHints(prepared)
	prepared.Size = ""
	prepared.SizeTier = ""
	prepared.ExplicitSize = false
	prepared.Quality = ""
	prepared.Background = ""
	if !isOpenAIImageAnimatedOrVectorFormat(prepared.OutputFormat) {
		prepared.OutputFormat = ""
	}
	prepared.Moderation = ""
	prepared.InputFidelity = ""
	prepared.Style = ""
	prepared.OutputCompression = nil
	prepared.PartialImages = nil
	prepared.HasNativeOptions = false
	prepared.ImagesCapability = OpenAIImagesCapabilityBasic
	prepared.normalize()
	if strings.TrimSpace(task.Size) != "" {
		prepared.SizeTier = originalSizeTier
	}
	return prepared, nil
}

const openAIImageBackendDefaultMaxPromptLength = 1024

// truncateOpenAIImageBackendPromptToFile 当 prompt 超过指定长度时，
// 只保留最后一行作为 prompt，前面的内容转为 txt 附件通过 referenceInputs 上传。
// maxLength <= 0 时使用默认值 1024。
func truncateOpenAIImageBackendPromptToFile(task *OpenAIImageTask, maxLength int) error {
	if maxLength <= 0 {
		maxLength = openAIImageBackendDefaultMaxPromptLength
	}
	if task == nil || len(task.Prompt) <= maxLength {
		return nil
	}
	lines := strings.Split(task.Prompt, "\n")
	if len(lines) <= 1 {
		return fmt.Errorf("prompt too long for backend image route (max %d characters, got %d)", maxLength, len(task.Prompt))
	}
	// 最后一行作为新 prompt
	lastLine := strings.TrimSpace(lines[len(lines)-1])
	if lastLine == "" {
		// 最后一行为空时往前找
		for i := len(lines) - 2; i >= 0; i-- {
			if trimmed := strings.TrimSpace(lines[i]); trimmed != "" {
				lastLine = trimmed
				lines = lines[:i]
				break
			}
		}
	} else {
		lines = lines[:len(lines)-1]
	}
	if lastLine == "" {
		return fmt.Errorf("prompt too long for backend image route (max %d characters, got %d)", maxLength, len(task.Prompt))
	}
	// 前面的内容编码为 txt 附件
	prefix := strings.Join(lines, "\n")
	encoded := base64.StdEncoding.EncodeToString([]byte(prefix))
	dataURL := "data:text/plain;base64," + encoded
	task.referenceInputs = append(task.referenceInputs, openAIReferenceInput{
		FieldName: "file",
		Value:     dataURL,
	})
	task.Prompt = lastLine
	return nil
}

// truncateOpenAIImageBackendRequestPromptToFile 对 OpenAIImagesRequest 执行 prompt 截断。
func truncateOpenAIImageBackendRequestPromptToFile(req *OpenAIImagesRequest, maxLength int) error {
	if maxLength <= 0 {
		maxLength = openAIImageBackendDefaultMaxPromptLength
	}
	if req == nil || len(req.Prompt) <= maxLength {
		return nil
	}
	lines := strings.Split(req.Prompt, "\n")
	if len(lines) <= 1 {
		return fmt.Errorf("prompt too long for backend image route (max %d characters, got %d)", maxLength, len(req.Prompt))
	}
	lastLine := strings.TrimSpace(lines[len(lines)-1])
	if lastLine == "" {
		for i := len(lines) - 2; i >= 0; i-- {
			if trimmed := strings.TrimSpace(lines[i]); trimmed != "" {
				lastLine = trimmed
				lines = lines[:i]
				break
			}
		}
	} else {
		lines = lines[:len(lines)-1]
	}
	if lastLine == "" {
		return fmt.Errorf("prompt too long for backend image route (max %d characters, got %d)", maxLength, len(req.Prompt))
	}
	prefix := strings.Join(lines, "\n")
	encoded := base64.StdEncoding.EncodeToString([]byte(prefix))
	dataURL := "data:text/plain;base64," + encoded
	req.referenceInputs = append(req.referenceInputs, openAIReferenceInput{
		FieldName: "file",
		Value:     dataURL,
	})
	req.Prompt = lastLine
	return nil
}

func maybeAppendOpenAIImageBackendPromptHints(task *OpenAIImageTask) string {
	if task == nil {
		return ""
	}
	trimmedPrompt := strings.TrimSpace(task.Prompt)
	hints := []string{}
	if trimmedSize := strings.TrimSpace(task.Size); trimmedSize != "" {
		hints = append(hints, "Image size: "+trimmedSize)
	}
	if trimmedStyle := strings.TrimSpace(task.Style); trimmedStyle != "" {
		hints = append(hints, "Style: "+trimmedStyle)
	}
	if trimmedQuality := strings.TrimSpace(task.Quality); trimmedQuality != "" {
		hints = append(hints, "Quality: "+trimmedQuality)
	}
	if trimmedBackground := strings.TrimSpace(task.Background); trimmedBackground != "" {
		hints = append(hints, "Background: "+trimmedBackground)
	}
	if len(hints) == 0 {
		return trimmedPrompt
	}
	appended := make([]string, 0, len(hints))
	for _, hint := range hints {
		if strings.Contains(trimmedPrompt, hint) {
			continue
		}
		appended = append(appended, hint)
	}
	if len(appended) == 0 {
		return trimmedPrompt
	}
	if trimmedPrompt == "" {
		return strings.Join(appended, "\n")
	}
	return trimmedPrompt + "\n\n" + strings.Join(appended, "\n")
}
