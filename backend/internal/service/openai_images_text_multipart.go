package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/textproto"
	"strings"
	"unicode"
	"unicode/utf8"
)

// validateImageTextFileContent checks the actual decoded text independently of
// MIME sniffing, which may stop at a BOM and miss binary bytes later in a file.
// Signature normalization is inspection-only: callers retain the original bytes.
func validateImageTextFileContent(data []byte) error {
	if !utf8.Valid(data) {
		return fmt.Errorf("image text attachment must be UTF-8 text")
	}
	text := string(data)
	signature := strings.TrimLeftFunc(text, func(r rune) bool { return r == '\ufeff' || unicode.IsSpace(r) })
	if strings.HasPrefix(signature, "%PDF-") {
		return fmt.Errorf("PDF and binary files are not supported as image text attachments")
	}
	for _, r := range text {
		if unicode.IsControl(r) && r != '\t' && r != '\n' && r != '\r' && r != '\f' {
			return fmt.Errorf("binary control characters are not supported in image text attachments")
		}
	}
	return nil
}

// buildImagePromptWithTextFiles only formats validated text. Provider-specific
// byte and prompt limits remain in the corresponding upstream adapter.
func buildImagePromptWithTextFiles(prompt string, files []fireFlyTextFileReference) string {
	var builder strings.Builder
	builder.WriteString(strings.TrimSpace(prompt))
	for _, file := range files {
		if strings.TrimSpace(file.Content) == "" {
			continue
		}
		name := strings.TrimSpace(file.FileName)
		if name == "" {
			name = "file.txt"
		}
		if builder.Len() > 0 {
			builder.WriteString("\n\n")
		}
		builder.WriteString("附加文件 ")
		builder.WriteString(name)
		builder.WriteString("\n")
		builder.WriteString(file.Content)
	}
	return builder.String()
}

// prepareOpenAIImageRouteTextTask runs only after selecting the actual upstream.
// Adapters with native files, text prompts or explicit rendering own their text
// policy; the remaining routes receive only validated image references.
func prepareOpenAIImageRouteTextTask(task *OpenAIImageTask, upstream OpenAIImageProtocol) (*OpenAIImageTask, error) {
	local := *task
	if upstream == OpenAIImageProtocolExcel {
		// Excel owns attachment classification and prompt construction, while
		// retaining the original downstream stream for the progress reporter.
		return &local, nil
	}
	if upstream == OpenAIImageProtocolResponses || upstream == OpenAIImageProtocolFireFly || upstream == OpenAIImageProtocolImages || !openAIImageTaskHasFileReference(task) {
		return &local, nil
	}
	inputs, _, err := classifyOpenAIResponsesImagesReferences(task)
	if err != nil {
		return nil, err
	}
	local.referenceInputs = inputs
	local.Uploads, local.InputImageURLs = nil, nil
	local.Body = nil
	return &local, nil
}

// Rewrite the original part sequence, not a whitelist: unknown headers/fields,
// duplicate prompts/options and original image/mask bytes all survive.
func (s *OpenAIGatewayService) buildOpenAINativeTextReferenceBody(ctx context.Context, parsed *OpenAIImagesRequest, model string) ([]byte, string, error) {
	inputs, files, err := classifyOpenAIResponsesImagesReferences(&OpenAIImageTask{
		referenceInputs: parsed.referenceInputs, Uploads: parsed.Uploads, InputImageURLs: parsed.InputImageURLs, MaskUpload: parsed.MaskUpload, MaskImageURL: parsed.MaskImageURL,
	})
	if err != nil {
		return nil, "", openAITextInputError("Images edits attachments must be inline images or supported UTF-8 text")
	}
	imageCount := 0
	for _, input := range inputs {
		if classifyOpenAIImagesMultipartReferenceField(input.FieldName) != "mask" {
			imageCount++
		}
	}
	if imageCount == 0 || len(files) == 0 {
		return rewriteOpenAIImagesModel(parsed.Body, parsed.ContentType, model)
	}
	if err := checkOpenAITextRequestBudget(len(parsed.Body), s.openAITextRequestLimit()); err != nil {
		return nil, "", err
	}
	imageCount, files, converted, promptCount, err := scanOpenAINativeTextParts(ctx, parsed)
	if err != nil {
		return nil, "", err
	}
	rendered, err := renderOpenAITextReferences(ctx, files, imageCount)
	if err != nil {
		return nil, "", err
	}
	budget := len(parsed.Body) + (len(rendered)+2)*2048 + max(promptCount, 1)*(len(openAITextReferenceNote)+2) + len(parsed.Prompt) + max(promptCount, 1)*len(model)
	for _, upload := range rendered {
		budget += len(upload.Data)
	}
	if err := checkOpenAITextRequestBudget(budget, s.openAITextRequestLimit()); err != nil {
		return nil, "", err
	}
	_, params, err := mime.ParseMediaType(parsed.ContentType)
	if err != nil {
		return nil, "", openAITextInputError("Invalid multipart content type")
	}
	reader := multipart.NewReader(bytes.NewReader(parsed.Body), params["boundary"])
	var body bytes.Buffer
	writer := multipart.NewWriter(&openAITextRequestWriter{ctx: ctx, dst: &body, remaining: s.openAITextRequestLimit()})
	sawPrompt, sawModel := false, false
	for partIndex := 0; ; partIndex++ {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		part, err := reader.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, "", openAITextInputError("Invalid multipart text reference request")
		}
		data, err := io.ReadAll(part)
		if err != nil {
			return nil, "", openAITextInputError("Cannot read multipart text reference request")
		}
		name := part.FormName()
		if converted[partIndex] {
			continue
		}
		if part.FileName() == "" {
			if name == "response_format" && IsGPTImageGenerationModel(model) {
				continue
			}
			if (name == "prompt" || name == "model") && strings.EqualFold(part.Header.Get("Content-Transfer-Encoding"), "quoted-printable") {
				data, err = io.ReadAll(quotedprintable.NewReader(bytes.NewReader(data)))
				if err != nil {
					return nil, "", openAITextInputError("Cannot decode multipart text reference field")
				}
				// Rewritten fields contain decoded bytes, just like NextPart.
				part.Header.Del("Content-Transfer-Encoding")
			}
			switch name {
			case "model":
				data = []byte(model)
				sawModel = true
			case "prompt":
				data = append(append([]byte(nil), data...), []byte("\n\n"+openAITextReferenceNote)...)
				sawPrompt = true
			}
		}
		target, err := writer.CreatePart(part.Header)
		if err != nil {
			return nil, "", openAITextSerializationError(err)
		}
		if _, err = target.Write(data); err != nil {
			return nil, "", openAITextSerializationError(err)
		}
	}
	if !sawPrompt {
		if err := writer.WriteField("prompt", parsed.Prompt+"\n\n"+openAITextReferenceNote); err != nil {
			return nil, "", openAITextSerializationError(err)
		}
	}
	if !sawModel {
		if err := writer.WriteField("model", model); err != nil {
			return nil, "", openAITextSerializationError(err)
		}
	}
	for _, upload := range rendered {
		header := make(textproto.MIMEHeader)
		header.Set("Content-Disposition", fmt.Sprintf(`form-data; name="image[]"; filename=%q`, upload.FileName))
		header.Set("Content-Type", "image/png")
		target, err := writer.CreatePart(header)
		if err != nil {
			return nil, "", openAITextSerializationError(err)
		}
		if _, err = target.Write(upload.Data); err != nil {
			return nil, "", openAITextSerializationError(err)
		}
	}
	if err := writer.Close(); err != nil {
		return nil, "", openAITextSerializationError(err)
	}
	if err := checkOpenAITextRequestBudget(body.Len(), s.openAITextRequestLimit()); err != nil {
		return nil, "", err
	}
	return body.Bytes(), writer.FormDataContentType(), nil
}

// Count the actual original parts (including duplicate images) because the
// native rewrite deliberately does not apply the bridge's deduplication.
func scanOpenAINativeTextParts(ctx context.Context, parsed *OpenAIImagesRequest) (int, []fireFlyTextFileReference, map[int]bool, int, error) {
	_, params, err := mime.ParseMediaType(parsed.ContentType)
	if err != nil {
		return 0, nil, nil, 0, openAITextInputError("Invalid multipart content type")
	}
	reader := multipart.NewReader(bytes.NewReader(parsed.Body), params["boundary"])
	images, prompts := 0, 0
	converted := make(map[int]bool)
	var files []fireFlyTextFileReference
	for index := 0; ; index++ {
		if err := ctx.Err(); err != nil {
			return 0, nil, nil, 0, err
		}
		part, err := reader.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, nil, nil, 0, openAITextInputError("Invalid multipart text reference request")
		}
		if part.FormName() == "prompt" || part.FormName() == "model" {
			prompts++
		}
		kind := classifyOpenAIImagesMultipartReferenceField(part.FormName())
		if kind == "image" {
			images++
			continue
		}
		if kind != "file" {
			continue
		}
		// Match NextPart decoding for classification/rendering, but keep the
		// original raw part untouched when it is not converted by the rewrite.
		var source io.Reader = part
		if strings.EqualFold(part.Header.Get("Content-Transfer-Encoding"), "quoted-printable") {
			source = quotedprintable.NewReader(part)
		}
		data, err := io.ReadAll(source)
		if err != nil {
			return 0, nil, nil, 0, openAITextInputError("Cannot read text reference attachment")
		}
		input := openAIReferenceInput{FieldName: part.FormName(), Value: string(data)}
		if part.FileName() != "" {
			input.Value = ""
			input.Upload = &OpenAIImagesUpload{FieldName: part.FormName(), FileName: part.FileName(), ContentType: part.Header.Get("Content-Type"), Data: data}
		}
		refs, texts, err := classifyOpenAIResponsesImagesReferences(&OpenAIImageTask{referenceInputs: []openAIReferenceInput{input}})
		if err != nil {
			return 0, nil, nil, 0, openAITextInputError("Unsupported text reference attachment")
		}
		images += len(refs)
		if len(texts) > 0 {
			converted[index] = true
			files = append(files, texts...)
		}
	}
	return images, files, converted, prompts, nil
}

// Remove only validated text parts, retaining all unrelated native fields and
// original image bytes. Classification happens before this rewrite is called.
func buildOpenAIImagesBodyWithoutTextFiles(parsed *OpenAIImagesRequest, model string) ([]byte, string, error) {
	_, params, err := mime.ParseMediaType(parsed.ContentType)
	if err != nil {
		return nil, "", err
	}
	reader := multipart.NewReader(bytes.NewReader(parsed.Body), params["boundary"])
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for {
		part, err := reader.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, "", err
		}
		data, err := io.ReadAll(part)
		if err != nil {
			return nil, "", err
		}
		if classifyOpenAIImagesMultipartReferenceField(part.FormName()) == "file" {
			decoded := data
			if strings.EqualFold(part.Header.Get("Content-Transfer-Encoding"), "quoted-printable") {
				decoded, err = io.ReadAll(quotedprintable.NewReader(bytes.NewReader(data)))
				if err != nil {
					return nil, "", err
				}
			}
			input := openAIReferenceInput{FieldName: part.FormName(), Value: string(decoded)}
			if part.FileName() != "" {
				input.Value = ""
				input.Upload = &OpenAIImagesUpload{FieldName: part.FormName(), FileName: part.FileName(), ContentType: part.Header.Get("Content-Type"), Data: decoded}
			}
			images, _, err := classifyOpenAIResponsesImagesReferences(&OpenAIImageTask{referenceInputs: []openAIReferenceInput{input}})
			if err != nil {
				return nil, "", err
			}
			if len(images) == 0 {
				continue
			}
		}
		target, err := writer.CreatePart(part.Header)
		if err != nil {
			return nil, "", err
		}
		if _, err := target.Write(data); err != nil {
			return nil, "", err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, "", err
	}
	return rewriteOpenAIImagesModel(body.Bytes(), writer.FormDataContentType(), model)
}

// Keep the media type check insensitive to case and boundary formatting.
func isOpenAITextMultipart(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	return err == nil && strings.EqualFold(mediaType, "multipart/form-data")
}
