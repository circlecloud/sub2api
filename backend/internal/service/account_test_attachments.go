package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/textproto"
	"path"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
)

// AccountTestTextFile is an inline UTF-8 document supplied by an administrator.
type AccountTestTextFile struct {
	Filename string `json:"filename"`
	FileData string `json:"file_data"`
}

// validateAccountTestAttachments applies budgets before blank or unsupported
// documents can be discarded by the selected provider.
func validateAccountTestAttachments(opts AccountTestOptions) ([]string, []OpenAIImagesUpload, error) {
	images := opts.ImageDataURLs
	if len(images) == 0 && strings.TrimSpace(opts.ImageDataURL) != "" {
		images = []string{opts.ImageDataURL}
	}
	if len(images)+len(opts.TextFiles) > 16 {
		return nil, nil, fmt.Errorf("at most 16 attachments are allowed")
	}
	normalized := make([]string, 0, len(images))
	imageBytes := 0
	for _, raw := range images {
		if strings.TrimSpace(raw) == "" {
			return nil, nil, fmt.Errorf("reference image must not be empty")
		}
		value, err := validateAccountTestReferenceImage(raw)
		if err != nil {
			return nil, nil, err
		}
		data, _, _ := decodeAccountTestDataURL(value)
		imageBytes += len(data)
		if imageBytes > 24<<20 {
			return nil, nil, fmt.Errorf("reference images exceed 24 MiB total limit")
		}
		normalized = append(normalized, value)
	}
	var uploads []OpenAIImagesUpload
	textBytes := 0
	for _, file := range opts.TextFiles {
		switch strings.ToLower(path.Ext(strings.TrimSpace(file.Filename))) {
		case ".json", ".md", ".txt", ".csv", ".log", ".yaml", ".yml", ".xml":
		default:
			return nil, nil, fmt.Errorf("unsupported text filename extension")
		}
		header, payload, ok := strings.Cut(strings.TrimSpace(file.FileData), ",")
		if !ok || !strings.HasPrefix(header, "data:") || !strings.HasSuffix(header, ";base64") {
			return nil, nil, fmt.Errorf("text file must use an inline base64 data URL")
		}
		contentType, params, err := mime.ParseMediaType(strings.TrimSuffix(strings.TrimPrefix(header, "data:"), ";base64"))
		if err != nil || !isFireFlyTextContentType(contentType) || (params["charset"] != "" && !strings.EqualFold(params["charset"], "utf-8")) {
			return nil, nil, fmt.Errorf("text file must use a UTF-8 text MIME type")
		}
		if len(payload) > base64.StdEncoding.EncodedLen(64<<10) {
			return nil, nil, fmt.Errorf("text attachments exceed 64 KiB total limit")
		}
		data, err := base64.StdEncoding.Strict().DecodeString(payload)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid text file base64: %w", err)
		}
		textBytes += len(data)
		if textBytes > 64<<10 {
			return nil, nil, fmt.Errorf("text attachments exceed 64 KiB total limit")
		}
		upload := OpenAIImagesUpload{FieldName: "file", FileName: strings.TrimSpace(file.Filename), ContentType: contentType, Data: data}
		// Use exactly the same binary sniffing and UTF-8 classification as routing.
		_, files, err := classifyOpenAIResponsesImagesReferences(&OpenAIImageTask{Uploads: []OpenAIImagesUpload{upload}})
		if err != nil {
			return nil, nil, err
		}
		if len(files) > 0 {
			uploads = append(uploads, upload)
		}
	}
	return normalized, uploads, nil
}

// accountTestTextInput is validated, request-local input for connectivity tests.
type accountTestTextInput struct {
	Prompt    string
	Images    []string
	TextFiles []OpenAIImagesUpload
}

func prepareAccountTestTextInput(prompt string, opts AccountTestOptions) (*accountTestTextInput, error) {
	images, files, err := validateAccountTestAttachments(opts)
	if err != nil {
		return nil, err
	}
	// Media routing omits blank documents after safety validation. Text tests
	// preserve every supplied document, including its original whitespace.
	if len(files) != len(opts.TextFiles) {
		files = make([]OpenAIImagesUpload, 0, len(opts.TextFiles))
		for _, file := range opts.TextFiles {
			header, payload, _ := strings.Cut(strings.TrimSpace(file.FileData), ",")
			contentType, _, _ := mime.ParseMediaType(strings.TrimSuffix(strings.TrimPrefix(header, "data:"), ";base64"))
			data, _ := base64.StdEncoding.Strict().DecodeString(payload)
			files = append(files, OpenAIImagesUpload{FieldName: "file", FileName: strings.TrimSpace(file.Filename), ContentType: contentType, Data: data})
		}
	}
	return &accountTestTextInput{Prompt: prompt, Images: images, TextFiles: files}, nil
}

const accountTestHasAttachmentsKey = "account_test_has_attachments"

// Attachment response errors expose structured status only: upstream free text
// can echo arbitrary fragments, which cannot be safely treated as credentials.
func rememberAccountTestAttachmentInput(c *gin.Context, input *accountTestTextInput) {
	if c == nil || input == nil {
		return
	}
	c.Set(accountTestHasAttachmentsKey, len(input.Images) > 0 || len(input.TextFiles) > 0)
}

func withAccountTestAttachmentPrivacy(c *gin.Context, event TestEvent) TestEvent {
	if !c.GetBool(accountTestHasAttachmentsKey) || (event.Type != "error" && !(event.Type == "test_complete" && !event.Success)) {
		return event
	}
	if event.UpstreamStatusCode > 0 {
		_, event.Error = safeAccountTestError(event.Error)
		event.Text = ""
	}
	event.ErrorResponseBody = nil
	return event
}

func accountTestStoredError(c *gin.Context, message string) string {
	if c.GetBool(accountTestHasAttachmentsKey) {
		_, message = safeAccountTestError(message)
	}
	return sanitizeAccountTestLog(c, message)
}

func accountTestTextInputFromOptions(opts ...AccountTestOptions) (*accountTestTextInput, error) {
	options := firstAccountTestOptions(opts)
	prompt := ""
	if options.textInput != nil {
		prompt = options.textInput.Prompt
	}
	return prepareAccountTestTextInput(prompt, options)
}

func (input *accountTestTextInput) Text(fallback string) string {
	text := fallback
	if input == nil {
		return text
	}
	if strings.TrimSpace(input.Prompt) != "" {
		text = input.Prompt
	} else if len(input.Images) > 0 && len(input.TextFiles) == 0 {
		text = "[user sent an image]"
		if len(input.Images) > 1 {
			text = "[user sent images]"
		}
	}
	for _, file := range input.TextFiles {
		text += "\n\n--- " + file.FileName + " ---\n" + string(file.Data)
	}
	return text
}

func (input *accountTestTextInput) HasCustomInput() bool {
	return input != nil && (strings.TrimSpace(input.Prompt) != "" || len(input.Images) > 0 || len(input.TextFiles) > 0)
}

func (input *accountTestTextInput) ResponsesInput(fallback string) []map[string]any {
	content := []map[string]any{{"type": "input_text", "text": input.Text(fallback)}}
	if input != nil {
		for _, image := range input.Images {
			content = append(content, map[string]any{"type": "input_image", "image_url": image})
		}
	}
	return []map[string]any{{"role": "user", "content": content}}
}

func (input *accountTestTextInput) AnthropicContent(fallback string) []map[string]any {
	content := []map[string]any{{"type": "text", "text": input.Text(fallback)}}
	if input != nil {
		for _, image := range input.Images {
			data, mime, _ := decodeAccountTestDataURL(image)
			content = append(content, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": mime, "data": base64.StdEncoding.EncodeToString(data)}})
		}
	}
	return content
}

func (input *accountTestTextInput) GeminiParts(fallback string) []map[string]any {
	parts := []map[string]any{{"text": input.Text(fallback)}}
	if input != nil {
		for _, image := range input.Images {
			data, mime, _ := decodeAccountTestDataURL(image)
			parts = append(parts, map[string]any{"inlineData": map[string]any{"mimeType": mime, "data": base64.StdEncoding.EncodeToString(data)}})
		}
	}
	return parts
}

// ChatContent retains string content for text-only compatible endpoints.
func (input *accountTestTextInput) ChatContent(fallback string) any {
	if input == nil || len(input.Images) == 0 {
		return input.Text(fallback)
	}
	content := []map[string]any{{"type": "text", "text": input.Text(fallback)}}
	for _, image := range input.Images {
		content = append(content, map[string]any{"type": "image_url", "image_url": map[string]any{"url": image}})
	}
	return content
}

// NormalizeAccountTestGeminiImageOptions validates the native Gemini image enums.
func NormalizeAccountTestGeminiImageOptions(aspectRatio, imageSize string) (string, string, error) {
	aspectRatio = strings.TrimSpace(aspectRatio)
	imageSize = strings.ToUpper(strings.TrimSpace(imageSize))
	switch aspectRatio {
	case "", "1:1", "2:3", "3:2", "3:4", "4:3", "4:5", "5:4", "9:16", "16:9", "21:9", "1:4", "4:1", "1:8", "8:1":
	default:
		return "", "", fmt.Errorf("invalid gemini_aspect_ratio: unsupported aspect ratio %q", aspectRatio)
	}
	switch imageSize {
	case "", "512", "1K", "2K", "4K":
	default:
		return "", "", fmt.Errorf("invalid gemini_image_size: expected 512, 1K, 2K or 4K")
	}
	return aspectRatio, imageSize, nil
}

func (opts AccountTestOptions) hasGeminiImageOptions() bool {
	return strings.TrimSpace(opts.GeminiAspectRatio) != "" || strings.TrimSpace(opts.GeminiImageSize) != ""
}

// GeminiImageCapabilities describes explicit options for one final account-test model.
type GeminiImageCapabilities struct {
	ModelID      string   `json:"model_id"`
	AspectRatios []string `json:"aspect_ratios"`
	ImageSizes   []string `json:"image_sizes"`
}

func accountTestGeminiImageCapabilities(model string) *GeminiImageCapabilities {
	if !isImageGenerationModel(model) {
		return nil
	}
	capabilities := &GeminiImageCapabilities{ModelID: model, AspectRatios: []string{}, ImageSizes: []string{}}
	normalized := strings.TrimPrefix(strings.ToLower(model), "models/")
	for _, family := range []string{"gemini-2.5-flash-image", "gemini-3-pro-image", "gemini-3.1-flash-image"} {
		if normalized != family && !strings.HasPrefix(normalized, family+"-") {
			continue
		}
		capabilities.AspectRatios = []string{"1:1", "2:3", "3:2", "3:4", "4:3", "4:5", "5:4", "9:16", "16:9", "21:9"}
		if family != "gemini-2.5-flash-image" {
			capabilities.ImageSizes = []string{"1K", "2K", "4K"}
		}
		if family == "gemini-3.1-flash-image" {
			capabilities.AspectRatios = append(capabilities.AspectRatios, "1:4", "4:1", "1:8", "8:1")
			capabilities.ImageSizes = append([]string{"512"}, capabilities.ImageSizes...)
		}
		break
	}
	return capabilities
}

func accountTestGeminiModel(account *Account, model string) string {
	if model == "" {
		model = geminiDefaultTestModel(account)
	}
	if account.Platform == PlatformAntigravity {
		return mapAntigravityModel(account, model)
	}
	if account.Type == AccountTypeAPIKey || account.Type == AccountTypeServiceAccount {
		if mapped, exists := account.GetModelMapping()[model]; exists {
			return mapped
		}
	}
	return model
}

// AccountTestGeminiImageCapabilities resolves the same model and protocol as connection tests.
// It only reads local account/settings data; it does not authenticate or discover upstream models.
func AccountTestGeminiImageCapabilities(ctx context.Context, settings *SettingService, account *Account, modelIDs []string) (map[string]*GeminiImageCapabilities, error) {
	result := make(map[string]*GeminiImageCapabilities)
	if account == nil || (!account.IsGemini() && account.Platform != PlatformAntigravity) || account.IsBasispointsExcelShadow() {
		return result, nil
	}
	var err error
	account, err = hydrateAntigravityModelDefaults(ctx, settings, account)
	if err != nil {
		return nil, err
	}
	for _, id := range modelIDs {
		var model string
		if account.UsesAntigravityIDE() {
			model, err = ResolveAntigravityIDEModel(account, id)
			if err != nil || !strings.HasPrefix(model, "gemini-") {
				continue
			}
		} else if account.Platform == PlatformAntigravity {
			switch account.Type {
			case AccountTypeAPIKey:
				model = mapAntigravityModel(account, id)
				if !strings.HasPrefix(model, "gemini-") {
					continue
				}
			case AccountTypeOAuth, AccountTypeUpstream:
				model = (&AntigravityGatewayService{}).getMappedModel(account, id)
				if !shouldUseAntigravityGeminiTestRequest(id, model) {
					continue
				}
			default:
				continue
			}
		} else {
			switch account.Type {
			case AccountTypeAPIKey, AccountTypeOAuth, AccountTypeServiceAccount:
				model = accountTestGeminiModel(account, id)
			default:
				continue
			}
		}
		if capabilities := accountTestGeminiImageCapabilities(model); capabilities != nil {
			result[id] = capabilities
		}
	}
	return result, nil
}

// accountTestGeminiImageConfig uses the final upstream model, not its requested alias.
func accountTestGeminiImageConfig(model string, opts AccountTestOptions) (map[string]any, error) {
	aspectRatio, imageSize, err := NormalizeAccountTestGeminiImageOptions(opts.GeminiAspectRatio, opts.GeminiImageSize)
	if err != nil {
		return nil, err
	}
	capabilities := accountTestGeminiImageCapabilities(model)
	if capabilities == nil {
		if opts.hasGeminiImageOptions() {
			return nil, fmt.Errorf("Gemini image options require a Gemini image model; got %q", model)
		}
		return nil, nil
	}
	if aspectRatio == "" {
		aspectRatio = "1:1"
	}
	if len(capabilities.AspectRatios) == 0 && (aspectRatio != "1:1" || imageSize != "") {
		return nil, fmt.Errorf("Gemini image model %q only supports default test options", model)
	}
	if aspectRatio != "1:1" && !slices.Contains(capabilities.AspectRatios, aspectRatio) {
		return nil, fmt.Errorf("gemini_aspect_ratio %s is not supported by model %q", aspectRatio, model)
	}
	if imageSize != "" && !slices.Contains(capabilities.ImageSizes, imageSize) {
		return nil, fmt.Errorf("gemini_image_size %s is not supported by model %q", imageSize, model)
	}
	config := map[string]any{"aspectRatio": aspectRatio}
	if imageSize != "" {
		config["imageSize"] = imageSize
	}
	return config, nil
}

func accountTestGeminiPayload(model, prompt string, opts AccountTestOptions) ([]byte, error) {
	imageConfig, err := accountTestGeminiImageConfig(model, opts)
	if err != nil {
		return nil, err
	}
	input, err := prepareAccountTestTextInput(prompt, opts)
	if err != nil {
		return nil, err
	}
	if imageConfig != nil {
		return json.Marshal(accountTestGeminiImageRequest(input, imageConfig))
	}
	return json.Marshal(map[string]any{
		"contents": []map[string]any{{"role": "user", "parts": input.GeminiParts(defaultGeminiTextTestPrompt)}},
		"systemInstruction": map[string]any{
			"parts": []map[string]any{{"text": "You are a helpful AI assistant."}},
		},
	})
}

func accountTestGeminiImageRequest(input *accountTestTextInput, imageConfig map[string]any) map[string]any {
	imageInput := *input
	// A generation probe always needs an instruction, even with only reference images.
	if strings.TrimSpace(imageInput.Prompt) == "" {
		imageInput.Prompt = defaultGeminiImageTestPrompt
	}
	return map[string]any{
		"contents": []map[string]any{{"role": "user", "parts": imageInput.GeminiParts(defaultGeminiImageTestPrompt)}},
		"generationConfig": map[string]any{
			"responseModalities": []string{"TEXT", "IMAGE"},
			"imageConfig":        imageConfig,
		},
	}
}

func buildAccountTestTextOnlyMultipart(request map[string]any) ([]byte, string, error) {
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	for name, value := range request {
		text, ok := value.(string)
		if !ok {
			encoded, err := json.Marshal(value)
			if err != nil {
				return nil, "", err
			}
			text = string(encoded)
		}
		if err := writer.WriteField(name, text); err != nil {
			return nil, "", err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), writer.FormDataContentType(), nil
}

// appendAccountTestMultipartTextFiles preserves native image parts and appends
// documents as file parts for the final route's text policy.
func appendAccountTestMultipartTextFiles(body []byte, contentType string, files []OpenAIImagesUpload) ([]byte, string, error) {
	if len(files) == 0 {
		return body, contentType, nil
	}
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return nil, "", err
	}
	reader := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, "", err
		}
		dst, err := writer.CreatePart(part.Header)
		if err != nil {
			return nil, "", err
		}
		if _, err = io.Copy(dst, part); err != nil {
			return nil, "", err
		}
	}
	for _, file := range files {
		header := make(textproto.MIMEHeader)
		header.Set("Content-Disposition", mime.FormatMediaType("form-data", map[string]string{"name": "file[]", "filename": file.FileName}))
		header.Set("Content-Type", file.ContentType)
		part, err := writer.CreatePart(header)
		if err != nil {
			return nil, "", err
		}
		if _, err = part.Write(file.Data); err != nil {
			return nil, "", err
		}
	}
	if err = writer.Close(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), writer.FormDataContentType(), nil
}
