package service

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/textproto"
	"path"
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
