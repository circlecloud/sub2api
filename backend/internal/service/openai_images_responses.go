package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/util/responseheaders"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

type openAIResponsesImageResult struct {
	sourceItemID      string
	sourceOutputIndex *int
	Result            string
	URL               string
	RevisedPrompt     string
	OutputFormat      string
	Size              string
	Background        string
	Quality           string
	Model             string
}

type OpenAIImagesUpstreamError struct {
	StatusCode        int
	ErrorType         string
	Code              string
	Message           string
	Param             string
	UpstreamRequestID string
	UpstreamEndpoint  string
	ResponseHeaders   http.Header

	// httpDisplayCode preserves flat HTTP error codes for client output only.
	// Account policies and failover continue to use the structured Code field.
	httpDisplayCode string

	// ExcelSafetyViolation only controls the final client-facing error fields.
	ExcelSafetyViolation bool `json:"-"`

	// SynthesizedFromModelText marks an error the gateway inferred from the
	// model's plain-text output instead of reading it off a structured upstream
	// error frame. Such a verdict describes this one turn ("the model answered
	// with words instead of an image"), not the account — see
	// shouldCoolOpenAIImagesToolForError.
	SynthesizedFromModelText bool
	Cause                    error
}

func (e *OpenAIImagesUpstreamError) Error() string {
	if e == nil {
		return ""
	}
	code := strings.TrimSpace(e.Code)
	if code == "" {
		code = strings.TrimSpace(e.ErrorType)
	}
	message := strings.TrimSpace(e.Message)
	if code != "" && message != "" {
		return fmt.Sprintf("openai images upstream error: %s: %s", code, message)
	}
	if message != "" {
		return "openai images upstream error: " + message
	}
	if code != "" {
		return "openai images upstream error: " + code
	}
	return "openai images upstream error"
}

func (e *OpenAIImagesUpstreamError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func openAIImagesResponseHeaderTimeoutError(ctx context.Context, message string, err error) error {
	if err == nil {
		return nil
	}
	if ctx != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
	}
	if _, ok := AsUpstreamResponseHeaderTimeoutError(err); !ok {
		return nil
	}
	return &OpenAIImagesUpstreamError{
		StatusCode: http.StatusBadGateway,
		ErrorType:  "upstream_error",
		Code:       "upstream_timeout",
		Message:    strings.TrimSpace(message),
		Cause:      err,
	}
}

func (e *OpenAIImagesUpstreamError) clientStatusCode() int {
	if e == nil {
		return http.StatusBadGateway
	}
	if e.StatusCode > 0 {
		return e.StatusCode
	}
	return http.StatusBadGateway
}

func (e *OpenAIImagesUpstreamError) clientErrorType() string {
	if e == nil {
		return "upstream_error"
	}
	if trimmed := strings.TrimSpace(e.ErrorType); trimmed != "" {
		return trimmed
	}
	return "upstream_error"
}

// ClientErrorCode returns the wire-only HTTP code when no structured Code is set.
// It must not be used for account health, tool cooldown or failover decisions.
func (e *OpenAIImagesUpstreamError) ClientErrorCode() string {
	if e == nil {
		return ""
	}
	if code := strings.TrimSpace(e.Code); code != "" {
		return code
	}
	return strings.TrimSpace(e.httpDisplayCode)
}

func (e *OpenAIImagesUpstreamError) clientMessage() string {
	if e == nil {
		return "Upstream request failed"
	}
	if trimmed := strings.TrimSpace(e.Message); trimmed != "" {
		return trimmed
	}
	if trimmed := strings.TrimSpace(e.Code); trimmed != "" {
		return trimmed
	}
	return "Upstream request failed"
}

// IsOpenAIImagesRetryableUpstreamError reports whether an Images error is an
// upstream server failure that may be retried on another account.
func IsOpenAIImagesRetryableUpstreamError(err *OpenAIImagesUpstreamError) bool {
	return err != nil && err.StatusCode >= http.StatusInternalServerError
}

func openAIImagesSSEErrorStatus(errType, code string) int {
	errType = strings.ToLower(strings.TrimSpace(errType))
	code = strings.ToLower(strings.TrimSpace(code))

	switch {
	case strings.Contains(errType, "rate_limit"), strings.Contains(code, "rate_limit"):
		return http.StatusTooManyRequests
	case strings.Contains(errType, "authentication"), strings.Contains(code, "invalid_api_key"), code == "unauthorized":
		return http.StatusUnauthorized
	case strings.Contains(errType, "permission"), code == "forbidden":
		return http.StatusForbidden
	case strings.Contains(errType, "not_found"), strings.Contains(code, "not_found"):
		return http.StatusNotFound
	case strings.EqualFold(errType, "server_error"),
		strings.EqualFold(code, "server_error"):
		return http.StatusBadGateway
	case strings.Contains(errType, "invalid_request"),
		errType == "image_generation_user_error",
		code == "moderation_blocked",
		strings.Contains(code, "content_policy"),
		strings.Contains(code, "policy_violation"),
		strings.Contains(code, "safety_violation"):
		return http.StatusBadRequest
	default:
		return http.StatusBadGateway
	}
}

func openAIImagesUpstreamErrorResponseBody(err *OpenAIImagesUpstreamError) []byte {
	if err == nil {
		return nil
	}
	body := []byte(`{"error":{"type":"","message":""}}`)
	body, _ = sjson.SetBytes(body, "error.type", err.clientErrorType())
	body, _ = sjson.SetBytes(body, "error.message", err.clientMessage())
	if code := strings.TrimSpace(err.Code); code != "" {
		body, _ = sjson.SetBytes(body, "error.code", code)
	}
	if param := strings.TrimSpace(err.Param); param != "" {
		body, _ = sjson.SetBytes(body, "error.param", param)
	}
	return body
}

func openAIResponsesImageResultKey(itemID string, result openAIResponsesImageResult) string {
	if id := strings.TrimSpace(itemID); id != "" {
		return "item:" + id
	}
	if result.sourceOutputIndex != nil {
		return fmt.Sprintf("index:%d", *result.sourceOutputIndex)
	}
	if strings.TrimSpace(result.Result) != "" {
		return strings.TrimSpace(result.OutputFormat) + "|" + strings.TrimSpace(result.Result)
	}
	if strings.TrimSpace(result.URL) != "" {
		return strings.TrimSpace(result.OutputFormat) + "|url|" + strings.TrimSpace(result.URL)
	}
	return "item:" + strings.TrimSpace(itemID)
}

func appendOpenAIResponsesImageResultDedup(results *[]openAIResponsesImageResult, seen map[string]struct{}, itemID string, result openAIResponsesImageResult) bool {
	if results == nil {
		return false
	}
	if id := strings.TrimSpace(itemID); id != "" {
		result.sourceItemID = id
	}
	key := openAIResponsesImageResultKey(result.sourceItemID, result)
	if key != "" {
		if _, exists := seen[key]; exists {
			return false
		}
		seen[key] = struct{}{}
	}
	*results = append(*results, result)
	return true
}

func newOpenAIResponsesImageResultFromRaw(rawResult string, revisedPrompt string, outputFormat string, size string, background string, quality string) openAIResponsesImageResult {
	result := strings.TrimSpace(rawResult)
	entry := openAIResponsesImageResult{
		RevisedPrompt: revisedPrompt,
		OutputFormat:  outputFormat,
		Size:          size,
		Background:    background,
		Quality:       quality,
	}
	if isOpenAIImageRemoteURL(result) && !isOpenAIImageBase64DataURL(result) {
		entry.URL = result
	} else {
		entry.Result = result
	}
	return entry
}

func mergeOpenAIResponsesImageMeta(dst *openAIResponsesImageResult, src openAIResponsesImageResult) {
	if dst == nil {
		return
	}
	if trimmed := strings.TrimSpace(src.OutputFormat); trimmed != "" {
		dst.OutputFormat = trimmed
	}
	if trimmed := strings.TrimSpace(src.Size); trimmed != "" {
		dst.Size = trimmed
	}
	if trimmed := strings.TrimSpace(src.Background); trimmed != "" {
		dst.Background = trimmed
	}
	if trimmed := strings.TrimSpace(src.Quality); trimmed != "" {
		dst.Quality = trimmed
	}
	if trimmed := strings.TrimSpace(src.Model); trimmed != "" {
		dst.Model = trimmed
	}
}

func openAIResponsesImageResultSizes(results []openAIResponsesImageResult) []string {
	if len(results) == 0 {
		return nil
	}
	sizes := make([]string, 0, len(results))
	for _, result := range results {
		size := detectOpenAIImageResultSize(result.Result)
		if size == "" {
			size = strings.TrimSpace(result.Size)
		}
		sizes = append(sizes, size)
	}
	return sizes
}

func extractOpenAIResponsesImageMetaFromLifecycleEvent(payload []byte) (openAIResponsesImageResult, int64, bool) {
	switch gjson.GetBytes(payload, "type").String() {
	case "response.created", "response.in_progress", "response.completed":
	default:
		return openAIResponsesImageResult{}, 0, false
	}

	response := gjson.GetBytes(payload, "response")
	if !response.Exists() {
		return openAIResponsesImageResult{}, 0, false
	}

	meta := openAIResponsesImageResult{
		OutputFormat: strings.TrimSpace(response.Get("tools.0.output_format").String()),
		Size:         strings.TrimSpace(response.Get("tools.0.size").String()),
		Background:   strings.TrimSpace(response.Get("tools.0.background").String()),
		Quality:      strings.TrimSpace(response.Get("tools.0.quality").String()),
		Model:        strings.TrimSpace(response.Get("tools.0.model").String()),
	}
	return meta, response.Get("created_at").Int(), true
}

func buildOpenAIImagesStreamPartialPayload(
	eventType string,
	b64 string,
	partialImageIndex int64,
	responseFormat string,
	createdAt int64,
	meta openAIResponsesImageResult,
) []byte {
	if createdAt <= 0 {
		createdAt = time.Now().Unix()
	}

	payload := []byte(`{"type":"","created_at":0,"partial_image_index":0,"b64_json":""}`)
	payload, _ = sjson.SetBytes(payload, "type", eventType)
	payload, _ = sjson.SetBytes(payload, "created_at", createdAt)
	payload, _ = sjson.SetBytes(payload, "partial_image_index", partialImageIndex)
	payload, _ = sjson.SetBytes(payload, "b64_json", b64)
	if strings.EqualFold(strings.TrimSpace(responseFormat), "url") {
		payload, _ = sjson.SetBytes(payload, "url", "data:"+openAIImageOutputMIMEType(meta.OutputFormat)+";base64,"+b64)
	}
	if meta.Background != "" {
		payload, _ = sjson.SetBytes(payload, "background", meta.Background)
	}
	if meta.OutputFormat != "" {
		payload, _ = sjson.SetBytes(payload, "output_format", meta.OutputFormat)
	}
	if meta.Quality != "" {
		payload, _ = sjson.SetBytes(payload, "quality", meta.Quality)
	}
	if meta.Size != "" {
		payload, _ = sjson.SetBytes(payload, "size", meta.Size)
	}
	if meta.Model != "" {
		payload, _ = sjson.SetBytes(payload, "model", meta.Model)
	}
	return payload
}

func buildOpenAIImagesStreamCompletedPayload(
	eventType string,
	img openAIResponsesImageResult,
	responseFormat string,
	createdAt int64,
	usageRaw []byte,
) ([]byte, error) {
	if createdAt <= 0 {
		createdAt = time.Now().Unix()
	}

	payload := []byte(`{"type":"","created_at":0,"b64_json":""}`)
	payload, _ = sjson.SetBytes(payload, "type", eventType)
	payload, _ = sjson.SetBytes(payload, "created_at", createdAt)
	if strings.EqualFold(strings.TrimSpace(responseFormat), "url") {
		b64 := openAIResponsesImageResultBase64OrEmpty(img)
		payload, _ = sjson.SetBytes(payload, "b64_json", b64)
		url, err := openAIResponsesImageResultURL(img)
		if err != nil {
			return nil, err
		}
		payload, _ = sjson.SetBytes(payload, "url", url)
	} else {
		b64, err := openAIResponsesImageResultBase64(img)
		if err != nil {
			return nil, err
		}
		payload, _ = sjson.SetBytes(payload, "b64_json", b64)
	}
	if img.Background != "" {
		payload, _ = sjson.SetBytes(payload, "background", img.Background)
	}
	if img.OutputFormat != "" {
		payload, _ = sjson.SetBytes(payload, "output_format", img.OutputFormat)
	}
	if img.Quality != "" {
		payload, _ = sjson.SetBytes(payload, "quality", img.Quality)
	}
	if img.Size != "" {
		payload, _ = sjson.SetBytes(payload, "size", img.Size)
	}
	if img.Model != "" {
		payload, _ = sjson.SetBytes(payload, "model", img.Model)
	}
	if len(usageRaw) > 0 && gjson.ValidBytes(usageRaw) {
		// Upstream JSON may be pretty-printed; a newline would split the SSE data line.
		var compact bytes.Buffer
		if json.Compact(&compact, usageRaw) == nil {
			usageRaw = compact.Bytes()
		}
		payload, _ = sjson.SetRawBytes(payload, "usage", usageRaw)
	}
	return payload, nil
}

func openAIImageOutputMIMEType(outputFormat string) string {
	if outputFormat == "" {
		return "image/png"
	}
	if strings.Contains(outputFormat, "/") {
		return outputFormat
	}
	switch strings.ToLower(strings.TrimSpace(outputFormat)) {
	case "png":
		return "image/png"
	case "jpg", "jpeg":
		return "image/jpeg"
	case "webp":
		return "image/webp"
	case "gif":
		return "image/gif"
	case "svg":
		return "image/svg+xml"
	default:
		return "image/png"
	}
}

func openAIImageUploadToDataURL(upload OpenAIImagesUpload) (string, error) {
	if len(upload.Data) == 0 {
		return "", fmt.Errorf("upload %q is empty", strings.TrimSpace(upload.FileName))
	}
	contentType := strings.TrimSpace(upload.ContentType)
	if contentType == "" {
		contentType = http.DetectContentType(upload.Data)
	}
	return "data:" + contentType + ";base64," + base64.StdEncoding.EncodeToString(upload.Data), nil
}

// openAIImagesSelfBuiltRequestContextKey marks a request whose upstream body was
// fully constructed by buildOpenAIImagesResponsesRequest, i.e. tool_choice and the
// matching image_generation tool are always both present and never client-controlled.
type openAIImagesSelfBuiltRequestContextKey struct{}

func withOpenAIImagesSelfBuiltRequest(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, openAIImagesSelfBuiltRequestContextKey{}, true)
}

func isOpenAIImagesSelfBuiltRequest(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	selfBuilt, _ := ctx.Value(openAIImagesSelfBuiltRequestContextKey{}).(bool)
	return selfBuilt
}

func openAIFileUploadToDataURL(upload OpenAIImagesUpload) (string, error) {
	if len(upload.Data) == 0 {
		return "", fmt.Errorf("file upload %q is empty", strings.TrimSpace(upload.FileName))
	}
	contentType := strings.TrimSpace(upload.ContentType)
	if contentType == "" {
		contentType = "text/plain; charset=utf-8"
	}
	return "data:" + contentType + ";base64," + base64.StdEncoding.EncodeToString(upload.Data), nil
}

func buildOpenAIImagesResponsesRequest(parsed *OpenAIImagesRequest, toolModel string, mainModels ...string) ([]byte, error) {
	mainModel := ""
	if len(mainModels) > 0 {
		mainModel = mainModels[0]
	}
	if parsed == nil {
		return nil, fmt.Errorf("parsed images request is required")
	}
	if parsed.MarkupImageURL != "" || parsed.MarkupUpload != nil || parsed.SVG != nil || parsed.FrameCount != nil || parsed.FrameDurationMS != nil {
		return nil, fmt.Errorf("markup, SVG author options and GIF frame controls require the native Images endpoint")
	}
	prompt := strings.TrimSpace(parsed.Prompt)
	if prompt == "" {
		return nil, fmt.Errorf("prompt is required")
	}

	inputImages := make([]string, 0, len(parsed.InputImageURLs)+len(parsed.Uploads))
	for _, imageURL := range parsed.InputImageURLs {
		if trimmed := strings.TrimSpace(imageURL); trimmed != "" {
			inputImages = append(inputImages, trimmed)
		}
	}
	for _, upload := range parsed.Uploads {
		dataURL, err := openAIImageUploadToDataURL(upload)
		if err != nil {
			return nil, err
		}
		inputImages = append(inputImages, dataURL)
	}
	if parsed.IsEdits() && len(inputImages) == 0 {
		return nil, fmt.Errorf("image input is required")
	}

	req := []byte(`{"instructions":"","stream":true,"reasoning":{"effort":"medium","summary":"auto"},"parallel_tool_calls":true,"include":["reasoning.encrypted_content"],"model":"","store":false,"tool_choice":{"type":"image_generation"}}`)
	if strings.TrimSpace(mainModel) == "" {
		mainModel = openAIImagesResponsesMainModelValue()
	}
	req, _ = sjson.SetBytes(req, "model", strings.TrimSpace(mainModel))
	req, _ = sjson.SetBytes(req, "instructions", openAIImagesVerbatimPromptInstructions)

	input := []byte(`[{"type":"message","role":"user","content":[{"type":"input_text","text":""}]}]`)
	input, _ = sjson.SetBytes(input, "0.content.0.text", prompt)
	contentIndex := 1
	for _, imageURL := range inputImages {
		part := []byte(`{"type":"input_image","image_url":""}`)
		part, _ = sjson.SetBytes(part, "image_url", imageURL)
		input, _ = sjson.SetRawBytes(input, fmt.Sprintf("0.content.%d", contentIndex), part)
		contentIndex++
	}
	// Add file inputs from referenceInputs
	for _, ref := range parsed.referenceInputs {
		if classifyOpenAIImagesMultipartReferenceField(ref.FieldName) != "file" {
			continue
		}
		if ref.Upload != nil && len(ref.Upload.Data) > 0 {
			dataURL, err := openAIFileUploadToDataURL(*ref.Upload)
			if err != nil {
				return nil, err
			}
			part := []byte(`{"type":"input_file","file_data":""}`)
			part, _ = sjson.SetBytes(part, "file_data", dataURL)
			if filename := strings.TrimSpace(ref.Upload.FileName); filename != "" {
				part, _ = sjson.SetBytes(part, "filename", filename)
			}
			input, _ = sjson.SetRawBytes(input, fmt.Sprintf("0.content.%d", contentIndex), part)
			contentIndex++
		} else if trimmed := strings.TrimSpace(ref.Value); trimmed != "" {
			part := []byte(`{"type":"input_file","file_data":""}`)
			part, _ = sjson.SetBytes(part, "file_data", trimmed)
			input, _ = sjson.SetRawBytes(input, fmt.Sprintf("0.content.%d", contentIndex), part)
			contentIndex++
		}
	}
	req, _ = sjson.SetRawBytes(req, "input", input)

	action := "generate"
	if parsed.IsEdits() {
		action = "edit"
	}
	tool := []byte(`{"type":"image_generation","action":"","model":""}`)
	tool, _ = sjson.SetBytes(tool, "action", action)
	tool, _ = sjson.SetBytes(tool, "model", strings.TrimSpace(toolModel))
	if shouldPassOpenAIImagesN(toolModel, parsed.N) {
		tool, _ = sjson.SetBytes(tool, "n", parsed.N)
	}

	for _, field := range []struct {
		path  string
		value string
	}{
		{path: "size", value: parsed.Size},
		{path: "quality", value: parsed.Quality},
		{path: "complexity", value: parsed.Complexity},
		{path: "background", value: parsed.Background},
		{path: "output_format", value: parsed.OutputFormat},
		{path: "moderation", value: parsed.Moderation},
		{path: "style", value: parsed.Style},
	} {
		if trimmed := strings.TrimSpace(field.value); trimmed != "" {
			tool, _ = sjson.SetBytes(tool, field.path, trimmed)
		}
	}
	if parsed.OutputCompression != nil {
		tool, _ = sjson.SetBytes(tool, "output_compression", *parsed.OutputCompression)
	}
	if parsed.PartialImages != nil {
		tool, _ = sjson.SetBytes(tool, "partial_images", *parsed.PartialImages)
	}

	maskImageURL := strings.TrimSpace(parsed.MaskImageURL)
	if parsed.MaskUpload != nil {
		dataURL, err := openAIImageUploadToDataURL(*parsed.MaskUpload)
		if err != nil {
			return nil, err
		}
		maskImageURL = dataURL
	}
	if maskImageURL != "" {
		tool, _ = sjson.SetBytes(tool, "input_image_mask.image_url", maskImageURL)
	}

	req, _ = sjson.SetRawBytes(req, "tools", []byte(`[]`))
	req, _ = sjson.SetRawBytes(req, "tools.-1", tool)
	return req, nil
}

func shouldPassOpenAIImagesN(model string, n int) bool {
	if n <= 1 {
		return false
	}
	return !strings.EqualFold(strings.TrimSpace(model), "dall-e-3")
}

func extractOpenAIImagesFromResponsesCompleted(payload []byte) ([]openAIResponsesImageResult, int64, []byte, openAIResponsesImageResult, error) {
	if gjson.GetBytes(payload, "type").String() != "response.completed" {
		return nil, 0, nil, openAIResponsesImageResult{}, fmt.Errorf("unexpected event type")
	}

	createdAt := gjson.GetBytes(payload, "response.created_at").Int()
	if createdAt <= 0 {
		createdAt = time.Now().Unix()
	}

	var (
		results   []openAIResponsesImageResult
		firstMeta openAIResponsesImageResult
	)
	output := gjson.GetBytes(payload, "response.output")
	if output.IsArray() {
		for outputIndex, item := range output.Array() {
			if item.Get("type").String() != "image_generation_call" {
				continue
			}
			result := strings.TrimSpace(item.Get("result").String())
			if result == "" {
				continue
			}
			entry := newOpenAIResponsesImageResultFromRaw(
				result,
				strings.TrimSpace(item.Get("revised_prompt").String()),
				strings.TrimSpace(item.Get("output_format").String()),
				strings.TrimSpace(item.Get("size").String()),
				strings.TrimSpace(item.Get("background").String()),
				strings.TrimSpace(item.Get("quality").String()),
			)
			entry.sourceItemID = strings.TrimSpace(item.Get("id").String())
			entry.sourceOutputIndex = &outputIndex
			if len(results) == 0 {
				firstMeta = entry
			}
			results = append(results, entry)
		}
	}

	var usageRaw []byte
	if usage := gjson.GetBytes(payload, "response.tool_usage.image_gen"); usage.Exists() && usage.IsObject() {
		usageRaw = []byte(usage.Raw)
	}
	return results, createdAt, usageRaw, firstMeta, nil
}

func extractOpenAIImageFromResponsesOutputItemDone(payload []byte) (openAIResponsesImageResult, string, bool, error) {
	if gjson.GetBytes(payload, "type").String() != "response.output_item.done" {
		return openAIResponsesImageResult{}, "", false, fmt.Errorf("unexpected event type")
	}

	item := gjson.GetBytes(payload, "item")
	if !item.Exists() || item.Get("type").String() != "image_generation_call" {
		return openAIResponsesImageResult{}, "", false, nil
	}

	result := strings.TrimSpace(item.Get("result").String())
	if result == "" {
		return openAIResponsesImageResult{}, "", false, nil
	}

	entry := newOpenAIResponsesImageResultFromRaw(
		result,
		strings.TrimSpace(item.Get("revised_prompt").String()),
		strings.TrimSpace(item.Get("output_format").String()),
		strings.TrimSpace(item.Get("size").String()),
		strings.TrimSpace(item.Get("background").String()),
		strings.TrimSpace(item.Get("quality").String()),
	)
	entry.sourceItemID = strings.TrimSpace(item.Get("id").String())
	if index, ok := boundedJSONNonNegativeInt(gjson.GetBytes(payload, "output_index")); ok {
		entry.sourceOutputIndex = &index
	}
	return entry, entry.sourceItemID, true, nil
}

func collectOpenAIImagesFromResponsesBody(body []byte) ([]openAIResponsesImageResult, int64, []byte, openAIResponsesImageResult, bool, error) {
	var (
		fallbackResults []openAIResponsesImageResult
		fallbackSeen    = make(map[string]struct{})
		finalResults    []openAIResponsesImageResult
		finalMeta       openAIResponsesImageResult
		collectErr      error
		createdAt       int64
		usageRaw        []byte
		foundFinal      bool
		responseMeta    openAIResponsesImageResult
	)

	forEachOpenAISSEDataPayload(string(body), func(payload []byte) {
		if collectErr != nil || len(finalResults) > 0 {
			return
		}
		if !gjson.ValidBytes(payload) {
			return
		}
		if meta, eventCreatedAt, ok := extractOpenAIResponsesImageMetaFromLifecycleEvent(payload); ok {
			mergeOpenAIResponsesImageMeta(&responseMeta, meta)
			if eventCreatedAt > 0 {
				createdAt = eventCreatedAt
			}
		}

		switch gjson.GetBytes(payload, "type").String() {
		case "response.output_item.done":
			result, itemID, ok, err := extractOpenAIImageFromResponsesOutputItemDone(payload)
			if err != nil {
				collectErr = err
				return
			}
			if ok {
				mergeOpenAIResponsesImageMeta(&result, responseMeta)
				appendOpenAIResponsesImageResultDedup(&fallbackResults, fallbackSeen, itemID, result)
			}
		case "response.completed":
			results, completedAt, completedUsageRaw, firstMeta, err := extractOpenAIImagesFromResponsesCompleted(payload)
			if err != nil {
				collectErr = err
				return
			}
			foundFinal = true
			if completedAt > 0 {
				createdAt = completedAt
			}
			if len(completedUsageRaw) > 0 {
				usageRaw = completedUsageRaw
			}
			if len(results) > 0 {
				mergeOpenAIResponsesImageMeta(&firstMeta, responseMeta)
				finalResults = results
				finalMeta = firstMeta
				return
			}
			if len(fallbackResults) > 0 {
				firstMeta = fallbackResults[0]
				mergeOpenAIResponsesImageMeta(&firstMeta, responseMeta)
				finalResults = fallbackResults
				finalMeta = firstMeta
				return
			}
		}
	})
	if collectErr != nil {
		return nil, 0, nil, openAIResponsesImageResult{}, false, collectErr
	}
	if len(finalResults) > 0 {
		reconcileOpenAIResponsesImageResultSizes(finalResults, &finalMeta)
		return finalResults, createdAt, usageRaw, finalMeta, true, nil
	}

	if len(fallbackResults) > 0 {
		firstMeta := fallbackResults[0]
		mergeOpenAIResponsesImageMeta(&firstMeta, responseMeta)
		reconcileOpenAIResponsesImageResultSizes(fallbackResults, &firstMeta)
		return fallbackResults, createdAt, usageRaw, firstMeta, foundFinal, nil
	}
	return nil, createdAt, usageRaw, openAIResponsesImageResult{}, foundFinal, nil
}

func extractOpenAIImagesUpstreamError(body []byte) *OpenAIImagesUpstreamError {
	var upstreamErr *OpenAIImagesUpstreamError
	forEachOpenAISSEDataPayload(string(body), func(payload []byte) {
		if upstreamErr != nil || !gjson.ValidBytes(payload) {
			return
		}
		upstreamErr = openAIImagesUpstreamErrorFromSSEPayload(payload)
	})
	return upstreamErr
}

func openAIImagesUpstreamErrorFromSSEPayload(payload []byte) *OpenAIImagesUpstreamError {
	if !gjson.ValidBytes(payload) {
		return nil
	}
	root := gjson.ParseBytes(payload)
	switch root.Get("type").String() {
	case "error":
		errorObj := root.Get("error")
		statusCode := openAIImagesSSEStatusCode(
			errorObj.Get("status"),
			errorObj.Get("status_code"),
			root.Get("status"),
			root.Get("status_code"),
		)
		return openAIImagesUpstreamErrorFromGJSON(errorObj, "", statusCode)
	case "response.failed":
		response := root.Get("response")
		if !response.IsObject() {
			response = root
		}
		errorObj := response.Get("error")
		statusCode := openAIImagesSSEStatusCode(
			errorObj.Get("status"),
			errorObj.Get("status_code"),
			response.Get("status_code"),
			response.Get("status"),
			root.Get("status"),
			root.Get("status_code"),
		)
		return openAIImagesUpstreamErrorFromGJSON(errorObj, response.Get("id").String(), statusCode)
	case "response.incomplete":
		// 上游在生成预算内未产出图片（超时/被截断），返回 response.incomplete 而非 error。
		// 旧逻辑识别不到，统一报成模糊的 "upstream did not return image output" + 502，
		// 且不触发 failover。这里把它显式建模为可重试的上游错误，使其能换账号重试。
		return openAIImagesIncompleteUpstreamError(root.Get("response"))
	default:
		return nil
	}
}

// extractOpenAIImagesModelText collects textual terminal output from an image
// request. A text response is evidence that the image tool did not produce an
// image; its semantics still need classification before choosing a client error.
func extractOpenAIImagesModelText(body []byte) string {
	var b strings.Builder
	collect := func(s string) {
		if s = strings.TrimSpace(s); s != "" {
			if b.Len() > 0 {
				_ = b.WriteByte(' ')
			}
			_, _ = b.WriteString(s)
		}
	}
	consumePayload := func(payload []byte) {
		if !gjson.ValidBytes(payload) {
			return
		}
		switch gjson.GetBytes(payload, "type").String() {
		case "response.output_text.delta":
			collect(gjson.GetBytes(payload, "delta").String())
		case "response.completed", "response.output_item.done":
			gjson.GetBytes(payload, "response.output").ForEach(func(_, item gjson.Result) bool {
				if item.Get("type").String() == "message" {
					item.Get("content").ForEach(func(_, part gjson.Result) bool {
						if part.Get("type").String() == "output_text" {
							collect(part.Get("text").String())
						}
						return true
					})
				}
				return true
			})
			if item := gjson.GetBytes(payload, "item"); item.Get("type").String() == "message" {
				item.Get("content").ForEach(func(_, part gjson.Result) bool {
					if part.Get("type").String() == "output_text" {
						collect(part.Get("text").String())
					}
					return true
				})
			}
		}
	}
	if gjson.ValidBytes(body) {
		consumePayload(body)
	} else {
		forEachOpenAISSEDataPayload(string(body), consumePayload)
	}
	text := strings.TrimSpace(b.String())
	const maxText = 600
	if len(text) > maxText {
		return text[:maxText]
	}
	return text
}

func isOpenAIImagesContentPolicyRefusal(text string) bool {
	lower := strings.ToLower(text)
	for _, marker := range []string{
		"content policy", "content_policy", "content filter", "content_filter",
		"safety system", "safety policy", "safety violation", "moderation",
		"安全系统", "安全策略", "安全政策", "内容政策", "内容审核", "违规内容", "不适合生成",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// extractOpenAIImagesModelRefusal returns only text with an explicit safety or
// moderation signal. Plain prompt suggestions are capability failures instead.
func extractOpenAIImagesModelRefusal(body []byte) string {
	text := extractOpenAIImagesModelText(body)
	if !isOpenAIImagesContentPolicyRefusal(text) {
		return ""
	}
	return text
}

func openAIImagesTextFallbackError(body []byte) *OpenAIImagesUpstreamError {
	return openAIImagesTextFallbackErrorForText(extractOpenAIImagesModelText(body))
}

func openAIImagesTextFallbackErrorForText(text string) *OpenAIImagesUpstreamError {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	if isOpenAIImagesContentPolicyRefusal(text) {
		return &OpenAIImagesUpstreamError{
			StatusCode: http.StatusBadRequest,
			ErrorType:  "image_generation_user_error",
			Code:       "content_policy_violation",
			Message:    sanitizeUpstreamErrorMessage(text),
		}
	}
	return &OpenAIImagesUpstreamError{
		StatusCode: http.StatusBadGateway,
		ErrorType:  "upstream_error",
		Code:       "image_generation_unavailable",
		Message:    "Upstream did not execute image generation",
		// Inferred from the model's own words, not from an upstream error frame:
		// good enough to fail this turn over to another account, not evidence that
		// this account's image tool is down for the next 30 minutes.
		SynthesizedFromModelText: true,
	}
}

// summarizeOpenAIImagesNoOutputBody 从上游 SSE 响应体提取诊断摘要，用于软失败时
// 记录到 ops 日志（上游无图、无标准错误的场景）。提取最终事件类型、response.status、
// incomplete_details.reason，并附 body 截断片段，便于事后定位上游到底返回了什么。
func summarizeOpenAIImagesNoOutputBody(body []byte) string {
	var lastType, status, incompleteReason string
	forEachOpenAISSEDataPayload(string(body), func(payload []byte) {
		if !gjson.ValidBytes(payload) {
			return
		}
		if t := strings.TrimSpace(gjson.GetBytes(payload, "type").String()); t != "" {
			lastType = t
		}
		if resp := gjson.GetBytes(payload, "response"); resp.Exists() {
			if s := strings.TrimSpace(resp.Get("status").String()); s != "" {
				status = s
			}
			if r := strings.TrimSpace(resp.Get("incomplete_details.reason").String()); r != "" {
				incompleteReason = r
			}
		}
	})
	var b strings.Builder
	_, _ = b.WriteString("no_image_output")
	if lastType != "" {
		fmt.Fprintf(&b, " last_event=%s", lastType)
	}
	if status != "" {
		fmt.Fprintf(&b, " status=%s", status)
	}
	if incompleteReason != "" {
		fmt.Fprintf(&b, " incomplete_reason=%s", incompleteReason)
	}
	// 附 body 截断片段（脱敏后），上限 1KB，避免日志膨胀。
	snippet := strings.TrimSpace(string(body))
	const maxSnippet = 1024
	if len(snippet) > maxSnippet {
		snippet = snippet[:maxSnippet] + "...(truncated)"
	}
	if snippet != "" {
		fmt.Fprintf(&b, " body=%s", snippet)
	}
	return b.String()
}

// openAIImagesIncompleteUpstreamError 从 response.incomplete 事件构建可重试的上游错误。
// incomplete_details.reason 常见取值：max_output_tokens / content_filter 等。
// content_filter 视为客户端错误（400，重试无意义）；其余（生成超时/截断）视为
// 可重试的 502，触发 failover 换账号重试。
func openAIImagesIncompleteUpstreamError(response gjson.Result) *OpenAIImagesUpstreamError {
	if !response.Exists() {
		return nil
	}
	reason := strings.TrimSpace(response.Get("incomplete_details.reason").String())
	statusCode := http.StatusBadGateway // 默认可重试（生成未完成）
	errType := "incomplete_error"
	if strings.Contains(strings.ToLower(reason), "content_filter") ||
		strings.Contains(strings.ToLower(reason), "moderation") {
		statusCode = http.StatusBadRequest // 内容过滤，重试无意义
		errType = "image_generation_user_error"
	}
	message := "Upstream did not complete image generation"
	if reason != "" {
		message = fmt.Sprintf("Upstream image generation incomplete: %s", reason)
	}
	return &OpenAIImagesUpstreamError{
		StatusCode:        statusCode,
		ErrorType:         errType,
		Code:              "response_incomplete",
		Message:           sanitizeUpstreamErrorMessage(message),
		UpstreamRequestID: strings.TrimSpace(response.Get("id").String()),
	}
}

func openAIImagesSSEStatusCode(values ...gjson.Result) int {
	for _, value := range values {
		if !value.Exists() {
			continue
		}
		statusCode := int(value.Int())
		if statusCode > 0 {
			return statusCode
		}
	}
	return 0
}

func openAIImagesUpstreamErrorFromGJSON(errorObj gjson.Result, upstreamRequestID string, statusCode int) *OpenAIImagesUpstreamError {
	if !errorObj.Exists() {
		return nil
	}
	code := strings.TrimSpace(errorObj.Get("code").String())
	errType := strings.TrimSpace(errorObj.Get("type").String())
	message := strings.TrimSpace(errorObj.Get("message").String())
	param := strings.TrimSpace(errorObj.Get("param").String())
	if statusCode <= 0 {
		statusCode = openAIImagesSSEErrorStatus(errType, code)
	}
	if statusCode <= 0 {
		switch {
		case strings.EqualFold(code, "token_invalidated"), strings.EqualFold(code, "token_revoked"), strings.EqualFold(errType, "authentication_error"):
			statusCode = http.StatusUnauthorized
		case strings.EqualFold(code, "moderation_blocked"), strings.EqualFold(errType, "image_generation_user_error"):
			statusCode = http.StatusBadRequest
		}
	}
	if errType == "" && statusCode > 0 {
		errType = openAIImagesErrorTypeForStatus(statusCode)
	}
	if message == "" {
		message = "Upstream request failed"
	}
	return &OpenAIImagesUpstreamError{
		StatusCode:        statusCode,
		ErrorType:         errType,
		Code:              code,
		Message:           sanitizeUpstreamErrorMessage(message),
		Param:             param,
		UpstreamRequestID: strings.TrimSpace(upstreamRequestID),
	}
}

// openAIImagesErrorTypeForStatus returns an OpenAI-style error type when the
// upstream body does not provide one of its own.
func openAIImagesErrorTypeForStatus(status int) string {
	switch {
	case status == http.StatusBadRequest:
		return "invalid_request_error"
	case status == http.StatusUnauthorized:
		return "authentication_error"
	case status == http.StatusForbidden:
		return "permission_error"
	case status == http.StatusNotFound:
		return "not_found_error"
	case status == http.StatusTooManyRequests:
		return "rate_limit_error"
	case status >= 500:
		return "api_error"
	default:
		return "upstream_error"
	}
}

// openAIImagesUpstreamErrorFromHTTP builds an OpenAIImagesUpstreamError from a
// non-2xx upstream HTTP response, preserving the real status code, type, code,
// message and param so the client sees the actual upstream error instead of a
// generic 502.
func openAIImagesUpstreamErrorFromHTTP(statusCode int, header http.Header, body []byte) *OpenAIImagesUpstreamError {
	errType := strings.TrimSpace(gjson.GetBytes(body, "error.type").String())
	code := strings.TrimSpace(extractUpstreamErrorCode(body))
	displayCode := ""
	if code == "" {
		if flat := gjson.GetBytes(body, "code"); flat.Type == gjson.String || flat.Type == gjson.Number {
			displayCode = strings.TrimSpace(flat.String())
		}
	}
	param := strings.TrimSpace(gjson.GetBytes(body, "error.param").String())
	message := sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(body)))
	if message == "" {
		if statusCode == http.StatusTooManyRequests {
			message = "Upstream rate limit exceeded, please retry later"
		} else {
			message = fmt.Sprintf("Upstream request failed (status %d)", statusCode)
		}
	}
	if errType == "" {
		errType = openAIImagesErrorTypeForStatus(statusCode)
	}
	requestID := ""
	if header != nil {
		requestID = strings.TrimSpace(header.Get("x-request-id"))
	}
	return &OpenAIImagesUpstreamError{
		StatusCode:        statusCode,
		ErrorType:         errType,
		Code:              code,
		Message:           message,
		Param:             param,
		UpstreamRequestID: requestID,
		ResponseHeaders:   header.Clone(),
		httpDisplayCode:   displayCode,
	}
}

func openAIImagesUpstreamFailoverErrorFromHTTP(statusCode int, header http.Header, body []byte, retryableOnSameAccount bool) *UpstreamFailoverError {
	message := extractUpstreamErrorMessage(body)
	if isOpenAIHTTPUpstreamAccessStateError(statusCode, message, body) {
		failover := newOpenAIUpstreamFailoverError(statusCode, header, body, message, retryableOnSameAccount)
		failover.Cause = openAIImagesUpstreamErrorFromHTTP(statusCode, header, body)
		return failover
	}
	return &UpstreamFailoverError{
		Origin:                 GatewayFailureOriginUpstream,
		StatusCode:             statusCode,
		ResponseBody:           body,
		ResponseHeaders:        header.Clone(),
		RetryableOnSameAccount: retryableOnSameAccount,
		Cause:                  openAIImagesUpstreamErrorFromHTTP(statusCode, header, body),
	}
}

func (s *OpenAIGatewayService) newOpenAIImagesUpstreamFailoverError(
	ctx context.Context,
	account *Account,
	statusCode int,
	header http.Header,
	body []byte,
	canonicalModel string,
	retryableOnSameAccount bool,
	upstreamErrors ...*OpenAIImagesUpstreamError,
) *UpstreamFailoverError {
	imageIntent := knownOpenAIImageIntent(true)
	imageIntent.deferOAuth429Cooldown = statusCode == http.StatusTooManyRequests
	upstreamErr := openAIImagesUpstreamErrorFromHTTP(statusCode, header, body)
	if len(upstreamErrors) > 0 {
		// Preserve provenance that is intentionally absent from the wire body.
		upstreamErr = upstreamErrors[0]
	}
	if upstreamErr != nil && upstreamErr.Code == "image_generation_unavailable" {
		imageIntent.deferOAuth429Cooldown = false
		if shouldCoolOpenAIImagesToolForError(upstreamErr) {
			s.coolOpenAIImagesOAuthTool(ctx, account)
		}
	}
	outcome := s.handleOpenAIAccountUpstreamErrorOutcomeWithImageIntent(ctx, account, statusCode, header, body, imageIntent, true, canonicalModel)
	oauth429Retry := s.shouldRetryOpenAIOAuth429OnSameAccountWithResponse(account, statusCode, outcome.shouldDisable, header, body, ctx)
	if isOpenAIOAuthAccount(account) && statusCode == http.StatusTooManyRequests {
		// OAuth 429 uses the bounded provider retry policy, not the ordinary
		// pool budget: hard quota and expired windows must not fall through.
		retryableOnSameAccount = oauth429Retry
	}
	failoverErr := openAIImagesUpstreamFailoverErrorFromHTTP(
		statusCode,
		header,
		body,
		retryableOnSameAccount && !outcome.shouldDisable,
	).withOpenAIAccountUpstreamErrorOutcome(outcome)
	if oauth429Retry {
		failoverErr.SameAccountRetryDeadline = s.openAIOAuth429RetryDeadline(account)
		failoverErr.SameAccountRetryDelay = openAIOAuth429SameAccountRetryDelay(header, failoverErr.SameAccountRetryDeadline)
	}
	return failoverErr
}

func openAIImagesUpstreamErrorBody(err *OpenAIImagesUpstreamError) []byte {
	body := []byte(`{"error":{}}`)
	if err == nil {
		return body
	}
	if err.ErrorType != "" {
		body, _ = sjson.SetBytes(body, "error.type", err.ErrorType)
	}
	if err.Code != "" {
		body, _ = sjson.SetBytes(body, "error.code", err.Code)
	}
	if err.Message != "" {
		body, _ = sjson.SetBytes(body, "error.message", err.Message)
	}
	if err.Param != "" {
		body, _ = sjson.SetBytes(body, "error.param", err.Param)
	}
	if err.StatusCode > 0 {
		body, _ = sjson.SetBytes(body, "error.status", err.StatusCode)
	}
	return body
}

func (s *OpenAIGatewayService) shouldFailoverOpenAIImagesSSEUpstreamError(account *Account, err *OpenAIImagesUpstreamError) bool {
	if err == nil || err.StatusCode <= 0 {
		return false
	}
	if strings.EqualFold(err.Code, "moderation_blocked") || strings.EqualFold(err.ErrorType, "image_generation_user_error") {
		return false
	}
	if strings.EqualFold(err.Code, "server_error") || strings.EqualFold(err.ErrorType, "server_error") {
		return true
	}
	body := openAIImagesUpstreamErrorBody(err)
	return s.shouldFailoverOpenAIUpstreamResponse(account, err.StatusCode, err.clientMessage(), body)
}

func (s *OpenAIGatewayService) openAIImagesSSEUpstreamFailoverError(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	resp *http.Response,
	upstreamURL string,
	requestModel string,
	err error,
	recordOpsEvent bool,
) *UpstreamFailoverError {
	var upstreamErr *OpenAIImagesUpstreamError
	if !errors.As(err, &upstreamErr) {
		return nil
	}
	if upstreamErr.StatusCode == 0 && (strings.EqualFold(upstreamErr.ErrorType, "server_error") || strings.EqualFold(upstreamErr.Code, "server_error")) {
		upstreamErr.StatusCode = http.StatusBadGateway
	}
	if !s.shouldFailoverOpenAIImagesSSEUpstreamError(account, upstreamErr) &&
		!(upstreamErr.StatusCode == http.StatusBadGateway &&
			(strings.EqualFold(upstreamErr.ErrorType, "server_error") || strings.EqualFold(upstreamErr.Code, "server_error"))) {
		return nil
	}
	body := openAIImagesUpstreamErrorBody(upstreamErr)
	setOpsUpstreamError(c, upstreamErr.StatusCode, upstreamErr.clientMessage(), "")
	header := http.Header{}
	requestID := strings.TrimSpace(upstreamErr.UpstreamRequestID)
	if resp != nil {
		header = resp.Header.Clone()
		if requestID == "" {
			requestID = strings.TrimSpace(resp.Header.Get("x-request-id"))
		}
	}
	if requestID != "" && strings.TrimSpace(header.Get("x-request-id")) == "" {
		header.Set("x-request-id", requestID)
	}
	if upstreamErr.Code == "image_generation_unavailable" && !recordOpsEvent {
		// The response-error path owns cooldown after downstream output.
		return nil
	}
	if recordOpsEvent {
		appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
			Platform:           account.Platform,
			AccountID:          account.ID,
			AccountName:        account.Name,
			UpstreamStatusCode: upstreamErr.StatusCode,
			UpstreamRequestID:  requestID,
			UpstreamURL:        safeUpstreamURL(upstreamURL),
			Kind:               "failover",
			Message:            upstreamErr.clientMessage(),
		})
	}
	return s.newOpenAIImagesUpstreamFailoverError(
		ctx,
		account,
		upstreamErr.StatusCode,
		header,
		body,
		requestModel,
		ShouldRetryFailoverOnSameAccount(account, upstreamErr.StatusCode),
		upstreamErr,
	)
}

// handleOpenAIImagesErrorResponse is the non-failover error handler for the
// images endpoints (/v1/images/generations and /v1/images/edits). Unlike the
// generic handleErrorResponse — which collapses every non-failover upstream
// error into a generic 502 "Upstream request failed" — it surfaces the real
// upstream status code and error message/type/code/param to the client. This
// mirrors how the Chat Completions and Messages compat paths use
// handleCompatErrorResponse.
//
// It returns an *OpenAIImagesUpstreamError (already written to the client) so
// the images handler treats it as a terminal user-facing error rather than
// re-writing a fallback response.
func (s *OpenAIGatewayService) handleOpenAIImagesErrorResponse(
	ctx context.Context,
	resp *http.Response,
	c *gin.Context,
	account *Account,
	requestedModel ...string,
) (forwardResult *OpenAIForwardResult, forwardErr error) {
	body := s.readUpstreamErrorBody(resp)

	upstreamMsg := sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(body)))
	upstreamDetail := ""
	if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
		maxBytes := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
		if maxBytes <= 0 {
			maxBytes = 2048
		}
		upstreamDetail = truncateString(string(body), maxBytes)
	}
	setOpsUpstreamError(c, resp.StatusCode, upstreamMsg, upstreamDetail)

	if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
		logger.LegacyPrintf("service.openai_gateway",
			"OpenAI images upstream error %d (account=%d platform=%s type=%s): %s",
			resp.StatusCode,
			account.ID,
			account.Platform,
			account.Type,
			truncateForLog(body, s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes),
		)
	}

	// Honor admin-configured error passthrough rules first.
	if status, errType, errMsg, matched := applyErrorPassthroughRule(
		c,
		account.Platform,
		resp.StatusCode,
		body,
		http.StatusBadGateway,
		"upstream_error",
		"Upstream request failed",
	); matched {
		upErr := &OpenAIImagesUpstreamError{
			StatusCode:        status,
			ErrorType:         errType,
			Message:           errMsg,
			UpstreamRequestID: strings.TrimSpace(resp.Header.Get("x-request-id")),
		}
		writeOpenAIImagesUpstreamErrorResponse(c, upErr)
		return nil, upErr
	}

	// If the account is not configured to handle this status code, fall back to
	// a generic gateway error without exposing upstream internals (mirrors
	// handleCompatErrorResponse).
	if !account.ShouldHandleErrorCode(resp.StatusCode) {
		appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
			ProxyID:            opsUpstreamProxyID(account),
			ProxyName:          opsUpstreamProxyName(account),
			Platform:           account.Platform,
			AccountID:          account.ID,
			AccountName:        account.Name,
			UpstreamStatusCode: resp.StatusCode,
			UpstreamRequestID:  resp.Header.Get("x-request-id"),
			Kind:               "http_error",
			Message:            upstreamMsg,
			Detail:             upstreamDetail,
		})
		upErr := &OpenAIImagesUpstreamError{
			StatusCode:        http.StatusInternalServerError,
			ErrorType:         "upstream_error",
			Message:           "Upstream gateway error",
			UpstreamRequestID: strings.TrimSpace(resp.Header.Get("x-request-id")),
		}
		writeOpenAIImagesUpstreamErrorResponse(c, upErr)
		return nil, upErr
	}

	// 主控不可用不代表图片模型配额耗尽，直接透传，避免误冷却整个图片账号池。
	if account.IsOpenAIOAuthLike() && isOpenAIImagesMainModelError(resp.StatusCode, body) {
		upErr := openAIImagesUpstreamErrorFromHTTP(resp.StatusCode, resp.Header, body)
		writeOpenAIImagesUpstreamErrorResponse(c, upErr)
		return nil, upErr
	}
	// Track rate limits / decide whether to disable the account (secondary failover).
	var modelForCooldown string
	if len(requestedModel) > 0 {
		modelForCooldown = strings.TrimSpace(requestedModel[0])
	}
	shouldDisable := s.handleOpenAIAccountUpstreamError(ctx, account, resp.StatusCode, resp.Header, body, modelForCooldown)
	failoverErr := s.newOpenAIAccountFailoverError(
		account,
		resp.StatusCode,
		resp.Header,
		body,
		upstreamMsg,
		shouldDisable,
		false,
		ctx,
	)
	shouldFailover := shouldDisable || (account.IsOpenAIOAuthLike() && resp.StatusCode == http.StatusTooManyRequests && failoverErr.RetryableOnSameAccount)
	kind := "http_error"
	if shouldFailover {
		kind = "failover"
	}
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		ProxyID:            opsUpstreamProxyID(account),
		ProxyName:          opsUpstreamProxyName(account),
		Platform:           account.Platform,
		AccountID:          account.ID,
		AccountName:        account.Name,
		UpstreamStatusCode: resp.StatusCode,
		UpstreamRequestID:  resp.Header.Get("x-request-id"),
		Kind:               kind,
		Message:            upstreamMsg,
		Detail:             upstreamDetail,
	})
	if shouldFailover {
		if shouldDisable {
			return nil, openAIImagesUpstreamFailoverErrorFromHTTP(
				resp.StatusCode,
				resp.Header,
				body,
				ShouldRetryFailoverOnSameAccount(account, resp.StatusCode),
			)
		}
		return nil, failoverErr
	}

	// Surface the real upstream error to the client.
	upErr := openAIImagesUpstreamErrorFromHTTP(resp.StatusCode, resp.Header, body)
	writeOpenAIImagesUpstreamErrorResponse(c, upErr)
	return nil, upErr
}

func openAIResponsesImageResultBase64OrEmpty(img openAIResponsesImageResult) string {
	b64, _ := openAIResponsesImageResultBase64(img)
	return b64
}

func openAIResponsesImageResultBase64(img openAIResponsesImageResult) (string, error) {
	if b64 := normalizeOpenAIImageArtifactBase64Payload(img.Result); b64 != "" {
		return b64, nil
	}
	if b64 := normalizeOpenAIImageArtifactBase64Payload(img.URL); b64 != "" {
		return b64, nil
	}
	if strings.TrimSpace(img.URL) != "" || isOpenAIImageRemoteURL(strings.TrimSpace(img.Result)) {
		return "", fmt.Errorf("image result contains remote URL but response format requires base64 payload")
	}
	return "", fmt.Errorf("image result is missing base64 payload")
}

func openAIResponsesImageResultURL(img openAIResponsesImageResult) (string, error) {
	if url := strings.TrimSpace(img.URL); isOpenAIImageRemoteURL(url) {
		return url, nil
	}
	if url := strings.TrimSpace(img.Result); isOpenAIImageRemoteURL(url) && !isOpenAIImageBase64DataURL(url) {
		return url, nil
	}
	b64, err := openAIResponsesImageResultBase64(img)
	if err != nil {
		return "", err
	}
	return "data:" + openAIImageOutputMIMEType(img.OutputFormat) + ";base64," + b64, nil
}

func buildOpenAIImagesAPIResponse(
	results []openAIResponsesImageResult,
	createdAt int64,
	usageRaw []byte,
	firstMeta openAIResponsesImageResult,
	responseFormat string,
) ([]byte, error) {
	if createdAt <= 0 {
		createdAt = time.Now().Unix()
	}
	out := []byte(`{"created":0,"data":[]}`)
	out, _ = sjson.SetBytes(out, "created", createdAt)

	format := strings.ToLower(strings.TrimSpace(responseFormat))
	if format == "" {
		format = "b64_json"
	}
	for _, img := range results {
		item := []byte(`{}`)
		if format == "url" {
			url, err := openAIResponsesImageResultURL(img)
			if err != nil {
				return nil, fmt.Errorf("image result %d %w", len(gjson.GetBytes(out, "data").Array()), err)
			}
			item, _ = sjson.SetBytes(item, "url", url)
		} else {
			b64, err := openAIResponsesImageResultBase64(img)
			if err != nil {
				return nil, fmt.Errorf("image result %d %w", len(gjson.GetBytes(out, "data").Array()), err)
			}
			item, _ = sjson.SetBytes(item, "b64_json", b64)
		}
		if img.RevisedPrompt != "" {
			item, _ = sjson.SetBytes(item, "revised_prompt", img.RevisedPrompt)
		}
		out, _ = sjson.SetRawBytes(out, "data.-1", item)
	}
	if firstMeta.Background != "" {
		out, _ = sjson.SetBytes(out, "background", firstMeta.Background)
	}
	if firstMeta.OutputFormat != "" {
		out, _ = sjson.SetBytes(out, "output_format", firstMeta.OutputFormat)
	}
	if firstMeta.Quality != "" {
		out, _ = sjson.SetBytes(out, "quality", firstMeta.Quality)
	}
	if firstMeta.Size != "" {
		out, _ = sjson.SetBytes(out, "size", firstMeta.Size)
	}
	if firstMeta.Model != "" {
		out, _ = sjson.SetBytes(out, "model", firstMeta.Model)
	}
	if len(usageRaw) > 0 && gjson.ValidBytes(usageRaw) {
		out, _ = sjson.SetRawBytes(out, "usage", usageRaw)
	}
	return out, nil
}

func openAIImagesStreamPrefix(parsed *OpenAIImagesRequest) string {
	if parsed != nil && parsed.IsEdits() {
		return "image_edit"
	}
	return "image_generation"
}

func buildOpenAIImagesStreamErrorBody(message string) []byte {
	body := []byte(`{"type":"error","error":{"type":"upstream_error","message":""}}`)
	if strings.TrimSpace(message) == "" {
		message = "upstream request failed"
	}
	body, _ = sjson.SetBytes(body, "error.message", message)
	return body
}

func buildOpenAIImagesStreamErrorBodyFromUpstream(err *OpenAIImagesUpstreamError) []byte {
	if err == nil {
		return buildOpenAIImagesStreamErrorBody("")
	}
	body := buildOpenAIImagesStreamErrorBody(err.clientMessage())
	body, _ = sjson.SetBytes(body, "error.type", err.clientErrorType())
	if code := err.ClientErrorCode(); code != "" {
		body, _ = sjson.SetBytes(body, "error.code", code)
	}
	if param := strings.TrimSpace(err.Param); param != "" {
		body, _ = sjson.SetBytes(body, "error.param", param)
	}
	return body
}

func writeOpenAIImagesUpstreamErrorResponse(c *gin.Context, err *OpenAIImagesUpstreamError) bool {
	if c == nil || c.Writer == nil || err == nil {
		return false
	}
	if c.Writer.Written() && OpenAIImagesJSONKeepaliveAdjustedWrittenSize(c) >= 0 {
		return false
	}
	StopOpenAIImagesJSONKeepaliveCommitted(c)
	errorObj := gin.H{
		"type":    err.clientErrorType(),
		"message": err.clientMessage(),
	}
	if code := err.ClientErrorCode(); code != "" {
		errorObj["code"] = code
	}
	if param := strings.TrimSpace(err.Param); param != "" {
		errorObj["param"] = param
	}
	MarkResponseCommitted(c)
	c.JSON(err.clientStatusCode(), gin.H{
		"error": errorObj,
	})
	return true
}

type openAIImageStreamUpstreamError struct {
	message string
}

func (e *openAIImageStreamUpstreamError) Error() string {
	if e == nil || strings.TrimSpace(e.message) == "" {
		return "upstream returned error event during image generation stream"
	}
	return e.message
}

func newOpenAIImageStreamUpstreamError(message string) *openAIImageStreamUpstreamError {
	message = sanitizeUpstreamErrorMessage(strings.TrimSpace(message))
	if message == "" {
		message = "upstream returned error event during image generation stream"
	}
	return &openAIImageStreamUpstreamError{message: message}
}

const openAIImageStreamErrorCommunicatedKey = "openai_image_stream_error_communicated"

func MarkOpenAIImageStreamErrorCommunicated(c *gin.Context) {
	if c != nil {
		c.Set(openAIImageStreamErrorCommunicatedKey, true)
	}
}

func OpenAIImageStreamErrorCommunicated(c *gin.Context) bool {
	if c == nil {
		return false
	}
	value, exists := c.Get(openAIImageStreamErrorCommunicatedKey)
	communicated, _ := value.(bool)
	return exists && communicated
}

// OpenAIImageStreamHasSemanticOutput reports business progress without using
// the global ResponseWriter.Written bit, which can also be set by headers or
// keepalive frames.
func OpenAIImageStreamHasSemanticOutput(c *gin.Context) bool {
	if c == nil || c.Request == nil {
		return false
	}
	writer := OpenAIResponsesImageProgressWriterFromContext(c.Request.Context())
	return writer != nil && writer.HasSemanticOutput()
}

// OpenAIImageStreamHasDownstreamOutput excludes only native heartbeats already
// confirmed by a previous attempt. Unknown bytes remain irreversible output.
func OpenAIImageStreamHasDownstreamOutput(c *gin.Context) bool {
	if OpenAIImageStreamHasSemanticOutput(c) || OpenAIImageStreamErrorCommunicated(c) {
		return true
	}
	return c != nil && c.Writer != nil && max(c.Writer.Size(), 0) != c.GetInt(openAIImageNativeHeartbeatBytesKey)
}

func extractOpenAIImageStreamErrorMessage(dataBytes []byte) (string, bool) {
	if len(dataBytes) == 0 || !gjson.ValidBytes(dataBytes) {
		return "", false
	}
	eventType := strings.ToLower(strings.TrimSpace(gjson.GetBytes(dataBytes, "type").String()))
	eventKind := strings.ToLower(strings.TrimSpace(gjson.GetBytes(dataBytes, "kind").String()))
	responseStatus := strings.ToLower(strings.TrimSpace(gjson.GetBytes(dataBytes, "response.status").String()))
	message := strings.TrimSpace(extractUpstreamErrorMessage(dataBytes))
	if message == "" {
		message = strings.TrimSpace(gjson.GetBytes(dataBytes, "response.error.message").String())
	}
	if message == "" {
		message = strings.TrimSpace(gjson.GetBytes(dataBytes, "response.incomplete_details.reason").String())
	}
	isError := eventType == "error" || eventType == "response.failed" || responseStatus == "failed" || eventKind == "stream_error" || eventKind == "error"
	if !isError && message != "" {
		isError = gjson.GetBytes(dataBytes, "error").Exists() || gjson.GetBytes(dataBytes, "response.error").Exists()
	}
	if !isError {
		return "", false
	}
	if message == "" {
		message = "upstream returned error event during image generation stream"
	}
	return sanitizeUpstreamErrorMessage(message), true
}

func recordOpenAIImageStreamUpstreamError(c *gin.Context, account *Account, resp *http.Response, upstreamURL string, message string) {
	if c == nil {
		return
	}
	streamErr := newOpenAIImageStreamUpstreamError(message)
	statusCode := 0
	requestID := ""
	if resp != nil {
		statusCode = resp.StatusCode
		requestID = strings.TrimSpace(resp.Header.Get("x-request-id"))
		if requestID == "" {
			requestID = strings.TrimSpace(resp.Header.Get("X-Request-Id"))
		}
		if strings.TrimSpace(upstreamURL) == "" && resp.Request != nil && resp.Request.URL != nil {
			upstreamURL = resp.Request.URL.String()
		}
	}
	setOpsUpstreamError(c, statusCode, streamErr.message, "")
	if account == nil {
		return
	}
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		Platform:           account.Platform,
		AccountID:          account.ID,
		AccountName:        account.Name,
		UpstreamStatusCode: statusCode,
		UpstreamRequestID:  requestID,
		UpstreamURL:        safeUpstreamURL(upstreamURL),
		Kind:               "stream_error",
		Message:            streamErr.message,
	})
}

func (s *OpenAIGatewayService) writeOpenAIImagesStreamEvent(c *gin.Context, flusher http.Flusher, eventName string, payload []byte) error {
	_, errorPayload := extractOpenAIImageStreamErrorMessage(payload)
	terminalError := eventName == "error" || eventName == "response.failed" || errorPayload
	if terminalError && OpenAIImageStreamErrorCommunicated(c) {
		return nil
	}
	frame := ""
	if strings.TrimSpace(eventName) != "" {
		frame = fmt.Sprintf("event: %s\n", eventName)
	}
	frame += fmt.Sprintf("data: %s\n\n", payload)
	n, err := io.WriteString(c.Writer, frame)
	if err != nil {
		return err
	}
	if n != len(frame) {
		return io.ErrShortWrite
	}
	if terminalError {
		MarkOpenAIImageStreamErrorCommunicated(c)
	}
	flusher.Flush()
	if c.Request != nil {
		markFireFlyAttemptStreamEvent(c.Request.Context(), payload)
	}
	return nil
}

func (s *OpenAIGatewayService) tryWriteOpenAIImagesStreamEvent(
	c *gin.Context,
	flusher http.Flusher,
	clientDisconnected *bool,
	lastWriteAt *time.Time,
	eventName string,
	payload []byte,
) bool {
	if clientDisconnected != nil && *clientDisconnected {
		return false
	}
	if err := s.writeOpenAIImagesStreamEvent(c, flusher, eventName, payload); err != nil {
		if clientDisconnected != nil {
			*clientDisconnected = true
		}
		logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Images stream client disconnected, continue draining upstream for billing")
		return false
	}
	if lastWriteAt != nil {
		*lastWriteAt = time.Now()
	}
	return true
}

func (s *OpenAIGatewayService) tryWriteOpenAIImagesStreamLimitError(c *gin.Context, flusher http.Flusher, clientDisconnected *bool, lastWriteAt *time.Time) {
	if c.Request != nil && c.Request.Context().Err() != nil {
		return
	}
	payload := buildOpenAIImagesStreamErrorBodyFromUpstream(&OpenAIImagesUpstreamError{
		Code:    "response_too_large",
		Message: "upstream image stream exceeded transport limits",
	})
	s.tryWriteOpenAIImagesStreamEvent(c, flusher, clientDisconnected, lastWriteAt, "error", payload)
}

func (s *OpenAIGatewayService) parseOpenAIImagesSSEUsageBytes(data []byte, usage *OpenAIUsage) {
	if usage == nil || !gjson.ValidBytes(data) {
		return
	}
	if gjson.GetBytes(data, "type").String() != "response.completed" {
		s.parseSSEUsageBytes(data, usage)
		return
	}

	if toolUsage, ok := openAIImagesToolUsageFromGJSON(gjson.GetBytes(data, "response.tool_usage.image_gen")); ok {
		*usage = toolUsage
		return
	}
	// The shared parser intentionally aggregates response.tool_usage into the
	// response usage. Images billing instead treats image_gen as an atomic,
	// strictly validated override; an invalid override must fall back to the
	// response usage without incorporating any of its malformed fields.
	if responseUsage, ok := openAIUsageFromGJSON(gjson.GetBytes(data, "response.usage")); ok {
		*usage = responseUsage
		return
	}
	if topLevelUsage, ok := openAIUsageFromGJSON(gjson.GetBytes(data, "usage")); ok {
		*usage = topLevelUsage
	}
}

func openAIImagesToolUsageFromGJSON(value gjson.Result) (OpenAIUsage, bool) {
	if !value.Exists() || !value.IsObject() {
		return OpenAIUsage{}, false
	}
	inputTokens, inputOK := boundedJSONNonNegativeInt(value.Get("input_tokens"))
	outputTokens, outputOK := boundedJSONNonNegativeInt(value.Get("output_tokens"))
	imageOutputTokens, imageOutputOK := boundedJSONNonNegativeInt(value.Get("output_tokens_details.image_tokens"))
	if !inputOK || !outputOK || !imageOutputOK || imageOutputTokens > outputTokens {
		return OpenAIUsage{}, false
	}
	imageInputTokens, _ := boundedJSONNonNegativeInt(value.Get("input_tokens_details.image_tokens"))
	imageInputTokens = min(imageInputTokens, inputTokens)
	cacheRead, _ := boundedJSONNonNegativeInt(value.Get("input_tokens_details.cached_tokens"))
	cacheWrite, _ := boundedJSONNonNegativeInt(value.Get("input_tokens_details.cache_write_tokens"))
	cache30m, cache12h := openAICacheCreationTTLTokensFromUsage(value, cacheWrite)
	imageCache, _ := boundedJSONNonNegativeInt(value.Get("input_tokens_details.cached_tokens_details.image_tokens"))
	return OpenAIUsage{
		CacheReadInputTokens:        cacheRead,
		CacheCreationInputTokens:    cacheWrite,
		CacheCreation30mInputTokens: cache30m,
		CacheCreation12hInputTokens: cache12h,
		ImageCacheReadTokens:        imageCache,
		InputTokens:                 inputTokens,
		ImageInputTokens:            imageInputTokens,
		OutputTokens:                outputTokens,
		TextInputTokens:             inputTokens - imageInputTokens,
		TextOutputTokens:            outputTokens - imageOutputTokens,
		ImageOutputTokens:           imageOutputTokens,
	}, true
}

// boundedJSONNonNegativeInt parses integral JSON exponent notation without
// invoking an arbitrary-precision parser on an upstream-controlled exponent.
func boundedJSONNonNegativeInt(value gjson.Result) (int, bool) {
	if !value.Exists() || value.Type != gjson.Number {
		return 0, false
	}
	raw := value.Raw
	if len(raw) == 0 || len(raw) > 64 || raw[0] == '-' {
		return 0, false
	}

	mantissaEnd := len(raw)
	for i, c := range raw {
		if c != 'e' && c != 'E' {
			continue
		}
		mantissaEnd = i
		break
	}

	digits := raw[:mantissaEnd]
	fractionDigits := 0
	digitCount := 0
	dotSeen := false
	mantissaIsZero := true
	for _, c := range digits {
		switch {
		case c == '.' && !dotSeen:
			dotSeen = true
		case c >= '0' && c <= '9':
			digitCount++
			mantissaIsZero = mantissaIsZero && c == '0'
			if dotSeen {
				fractionDigits++
			}
		default:
			return 0, false
		}
	}

	exponent := 0
	if mantissaEnd < len(raw) {
		exponentRaw := raw[mantissaEnd+1:]
		negative := false
		if len(exponentRaw) > 0 && (exponentRaw[0] == '+' || exponentRaw[0] == '-') {
			negative = exponentRaw[0] == '-'
			exponentRaw = exponentRaw[1:]
		}
		if len(exponentRaw) == 0 {
			return 0, false
		}
		for len(exponentRaw) > 1 && exponentRaw[0] == '0' {
			exponentRaw = exponentRaw[1:]
		}
		for _, digit := range exponentRaw {
			if digit < '0' || digit > '9' {
				return 0, false
			}
		}
		if mantissaIsZero {
			return 0, true
		}
		if len(exponentRaw) > 3 {
			return 0, false
		}
		for _, digit := range exponentRaw {
			exponent = exponent*10 + int(digit-'0')
		}
		if exponent > 100 {
			return 0, false
		}
		if negative {
			exponent = -exponent
		}
	}

	trailingZeros := exponent - fractionDigits
	scaleReduction := 0
	if trailingZeros < 0 {
		scaleReduction = -trailingZeros
		remaining := scaleReduction
		allZeros := true
		for i := len(digits) - 1; i >= 0; i-- {
			if digits[i] == '.' {
				continue
			}
			if digits[i] != '0' {
				allZeros = false
				if remaining > 0 {
					return 0, false
				}
			}
			if remaining > 0 {
				remaining--
			}
		}
		if remaining > 0 {
			if allZeros {
				return 0, true
			}
			return 0, false
		}
	}

	maxInt := int(^uint(0) >> 1)
	parsed := 0
	digitsToAccumulate := digitCount - scaleReduction
	for _, c := range digits {
		if c == '.' {
			continue
		}
		if digitsToAccumulate <= 0 {
			break
		}
		if parsed > (maxInt-int(c-'0'))/10 {
			return 0, false
		}
		parsed = parsed*10 + int(c-'0')
		digitsToAccumulate--
	}
	if trailingZeros < 0 {
		return parsed, true
	}
	for ; trailingZeros > 0; trailingZeros-- {
		if parsed > maxInt/10 {
			return 0, false
		}
		parsed *= 10
	}
	return parsed, true
}

func (s *OpenAIGatewayService) handleOpenAIImagesOAuthNonStreamingResponse(
	ctx context.Context,
	resp *http.Response,
	c *gin.Context,
	account *Account,
	responseFormat string,
	fallbackModel string,
) (OpenAIUsage, int, []string, error) {
	body, err := ReadUpstreamResponseBody(resp.Body, s.cfg, c, openAITooLargeError)
	if err != nil {
		if shouldClassifyOpenAIUpstreamStreamReadError(err, c.Request.Context()) {
			err = newOpenAIUpstreamStreamReadError(err)
		}
		return OpenAIUsage{}, 0, nil, err
	}

	var usage OpenAIUsage
	forEachOpenAISSEDataPayload(string(body), func(data []byte) {
		s.parseOpenAIImagesSSEUsageBytes(data, &usage)
	})
	results, createdAt, usageRaw, firstMeta, _, err := collectOpenAIImagesFromResponsesBody(body)
	if err != nil {
		return OpenAIUsage{}, 0, nil, err
	}
	if len(results) == 0 {
		if upstreamErr := extractOpenAIImagesUpstreamError(body); upstreamErr != nil {
			setOpsUpstreamError(c, upstreamErr.clientStatusCode(), upstreamErr.clientMessage(), "")
			if !s.shouldFailoverOpenAIImagesSSEUpstreamError(account, upstreamErr) {
				writeOpenAIImagesUpstreamErrorResponse(c, upstreamErr)
			}
			return OpenAIUsage{}, 0, nil, upstreamErr
		}
		if textFallbackErr := openAIImagesTextFallbackError(body); textFallbackErr != nil {
			setOpsUpstreamError(c, textFallbackErr.clientStatusCode(), textFallbackErr.clientMessage(), summarizeOpenAIImagesNoOutputBody(body))
			if !IsOpenAIImagesRetryableUpstreamError(textFallbackErr) {
				writeOpenAIImagesUpstreamErrorResponse(c, textFallbackErr)
			}
			return OpenAIUsage{}, 0, nil, textFallbackErr
		}
		// 真空响应：既无图也无文字输出。它保持短暂可重试语义，优先同账号重试。
		// (B) 真空响应：记录上游诊断摘要到 ops（last_event/status/model/body 片段）便于
		// 排查，并返回 UpstreamFailoverError 触发重试。账号副作用必须先执行；仅当账号
		// 未被禁用且账号 pool-mode / 代理池策略允许时，才标记 RetryableOnSameAccount，
		// 由 handler 在同账号预算内快速重试，用尽后再自然换账号 failover。
		setOpsUpstreamError(c, http.StatusBadGateway, "upstream did not return image output", summarizeOpenAIImagesNoOutputBody(body))
		shouldDisable := s.handleOpenAIAccountUpstreamError(ctx, account, http.StatusBadGateway, resp.Header, body, fallbackModel)
		return OpenAIUsage{}, 0, nil, openAIImagesUpstreamFailoverErrorFromHTTP(
			http.StatusBadGateway,
			resp.Header,
			body,
			!shouldDisable && ShouldRetryFailoverOnSameAccount(account, http.StatusBadGateway),
		)
	}
	if strings.TrimSpace(firstMeta.Model) == "" {
		firstMeta.Model = strings.TrimSpace(fallbackModel)
	}

	responseBody, err := buildOpenAIImagesAPIResponse(results, createdAt, usageRaw, firstMeta, responseFormat)
	if err != nil {
		return OpenAIUsage{}, 0, nil, err
	}
	responseheaders.WriteFilteredHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
	c.Data(resp.StatusCode, "application/json; charset=utf-8", responseBody)
	return usage, len(results), openAIResponsesImageResultSizes(results), nil
}

func (s *OpenAIGatewayService) handleOpenAIImagesOAuthStreamingResponse(
	resp *http.Response,
	c *gin.Context,
	account *Account,
	startTime time.Time,
	responseFormat string,
	streamPrefix string,
	fallbackModel string,
) (OpenAIUsage, int, []string, *int, error) {
	responseheaders.WriteFilteredHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Status(resp.StatusCode)

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		return OpenAIUsage{}, 0, nil, nil, fmt.Errorf("streaming is not supported by response writer")
	}

	format := strings.ToLower(strings.TrimSpace(responseFormat))
	if format == "" {
		format = "b64_json"
	}

	usage := OpenAIUsage{}
	imageCount := 0
	var imageOutputSizes []string
	var firstTokenMs *int
	emitted := make(map[string]struct{})
	pendingResults := make([]openAIResponsesImageResult, 0, 1)
	pendingSeen := make(map[string]struct{})
	streamMeta := openAIResponsesImageResult{Model: strings.TrimSpace(fallbackModel)}
	var fallbackText strings.Builder
	appendFallbackText := func(text string) {
		if text == "" || fallbackText.Len() >= 600 {
			return
		}
		remaining := 600 - fallbackText.Len()
		if len(text) > remaining {
			text = text[:remaining]
		}
		_, _ = fallbackText.WriteString(text)
	}
	var createdAt int64
	clientDisconnected := false
	lastDownstreamWriteAt := time.Now()
	var sseData openAISSEDataAccumulator
	var processDataErr error
	processDataDone := false
	writerSizeBeforeResponse := OpenAIImagesJSONKeepaliveAdjustedWrittenSize(c)
	upstreamStreamErrorSeen := false
	upstreamStreamErrorMessage := ""

	upstreamTiming := streamResponseTiming(resp, startTime)
	processData := func(dataBytes []byte) {
		if processDataDone || processDataErr != nil {
			return
		}
		if upstreamErr := openAIImagesUpstreamErrorFromSSEPayload(dataBytes); upstreamErr != nil {
			setOpsUpstreamError(c, upstreamErr.clientStatusCode(), upstreamErr.clientMessage(), "")
			responseWritten := c != nil && c.Writer != nil && OpenAIImagesJSONKeepaliveAdjustedWrittenSize(c) != writerSizeBeforeResponse
			if (!s.shouldFailoverOpenAIImagesSSEUpstreamError(account, upstreamErr) || responseWritten) && !clientDisconnected {
				s.tryWriteOpenAIImagesStreamEvent(c, flusher, &clientDisconnected, &lastDownstreamWriteAt, "error", buildOpenAIImagesStreamErrorBodyFromUpstream(upstreamErr))
			}
			processDataErr = upstreamErr
			processDataDone = true
			return
		}
		if message, ok := extractOpenAIImageStreamErrorMessage(dataBytes); ok {
			if upstreamErr := openAIImagesUpstreamErrorFromSSEPayload(dataBytes); upstreamErr != nil {
				retryable := IsOpenAIImagesRetryableUpstreamError(upstreamErr)
				serverError := strings.EqualFold(upstreamErr.Code, "server_error") || strings.EqualFold(upstreamErr.ErrorType, "server_error")
				if !clientDisconnected && (!retryable || (OpenAIImagesJSONKeepaliveAdjustedWrittenSize(c) != writerSizeBeforeResponse && !serverError)) {
					s.tryWriteOpenAIImagesStreamEvent(c, flusher, &clientDisconnected, &lastDownstreamWriteAt, "error", buildOpenAIImagesStreamErrorBodyFromUpstream(upstreamErr))
				}
				setOpsUpstreamError(c, upstreamErr.clientStatusCode(), upstreamErr.clientMessage(), "")
				processDataErr = upstreamErr
				processDataDone = true
				return
			}
			upstreamStreamErrorSeen = true
			if strings.TrimSpace(message) != "" {
				upstreamStreamErrorMessage = message
			}
			return
		}
		if firstTokenMs == nil {
			firstTokenMs, _ = upstreamTiming.RecordOutputAt(time.Now())
		}
		s.parseOpenAIImagesSSEUsageBytes(dataBytes, &usage)
		if !gjson.ValidBytes(dataBytes) {
			return
		}
		if meta, eventCreatedAt, ok := extractOpenAIResponsesImageMetaFromLifecycleEvent(dataBytes); ok {
			mergeOpenAIResponsesImageMeta(&streamMeta, meta)
			if eventCreatedAt > 0 {
				createdAt = eventCreatedAt
			}
		}
		if gjson.GetBytes(dataBytes, "type").String() == "response.output_text.delta" {
			appendFallbackText(gjson.GetBytes(dataBytes, "delta").String())
		}
		switch gjson.GetBytes(dataBytes, "type").String() {
		case "response.image_generation_call.partial_image":
			b64 := strings.TrimSpace(gjson.GetBytes(dataBytes, "partial_image_b64").String())
			if b64 == "" {
				return
			}
			eventName := streamPrefix + ".partial_image"
			partialMeta := streamMeta
			mergeOpenAIResponsesImageMeta(&partialMeta, openAIResponsesImageResult{
				OutputFormat: strings.TrimSpace(gjson.GetBytes(dataBytes, "output_format").String()),
				Background:   strings.TrimSpace(gjson.GetBytes(dataBytes, "background").String()),
			})
			payload := buildOpenAIImagesStreamPartialPayload(
				eventName,
				b64,
				gjson.GetBytes(dataBytes, "partial_image_index").Int(),
				format,
				createdAt,
				partialMeta,
			)
			s.tryWriteOpenAIImagesStreamEvent(c, flusher, &clientDisconnected, &lastDownstreamWriteAt, eventName, payload)
		case "response.output_item.done":
			img, itemID, ok, extractErr := extractOpenAIImageFromResponsesOutputItemDone(dataBytes)
			if extractErr != nil {
				s.tryWriteOpenAIImagesStreamEvent(c, flusher, &clientDisconnected, &lastDownstreamWriteAt, "error", buildOpenAIImagesStreamErrorBody(extractErr.Error()))
				processDataErr = extractErr
				processDataDone = true
				return
			}
			if !ok {
				return
			}
			mergeOpenAIResponsesImageMeta(&streamMeta, img)
			mergeOpenAIResponsesImageMeta(&img, streamMeta)
			key := openAIResponsesImageResultKey(itemID, img)
			if _, exists := emitted[key]; exists {
				return
			}
			if _, exists := pendingSeen[key]; exists {
				return
			}
			pendingSeen[key] = struct{}{}
			pendingResults = append(pendingResults, img)
		case "response.completed":
			results, _, usageRaw, firstMeta, extractErr := extractOpenAIImagesFromResponsesCompleted(dataBytes)
			if extractErr != nil {
				s.tryWriteOpenAIImagesStreamEvent(c, flusher, &clientDisconnected, &lastDownstreamWriteAt, "error", buildOpenAIImagesStreamErrorBody(extractErr.Error()))
				processDataErr = extractErr
				processDataDone = true
				return
			}
			mergeOpenAIResponsesImageMeta(&streamMeta, firstMeta)
			finalResults := make([]openAIResponsesImageResult, 0, len(results)+len(pendingResults))
			finalSeen := make(map[string]struct{})
			for _, img := range results {
				mergeOpenAIResponsesImageMeta(&img, streamMeta)
				appendOpenAIResponsesImageResultDedup(&finalResults, finalSeen, "", img)
			}
			for _, img := range pendingResults {
				mergeOpenAIResponsesImageMeta(&img, streamMeta)
				appendOpenAIResponsesImageResultDedup(&finalResults, finalSeen, "", img)
			}
			reconcileOpenAIResponsesImageResultSizes(finalResults, nil)
			if len(finalResults) == 0 {
				textFallbackErr := openAIImagesTextFallbackErrorForText(fallbackText.String())
				if textFallbackErr == nil {
					textFallbackErr = openAIImagesTextFallbackError(dataBytes)
				}
				if textFallbackErr != nil {
					retryable := IsOpenAIImagesRetryableUpstreamError(textFallbackErr)
					setOpsUpstreamError(c, textFallbackErr.clientStatusCode(), textFallbackErr.clientMessage(), summarizeOpenAIImagesNoOutputBody(dataBytes))
					if !retryable && !clientDisconnected {
						s.tryWriteOpenAIImagesStreamEvent(c, flusher, &clientDisconnected, &lastDownstreamWriteAt, "error", buildOpenAIImagesStreamErrorBodyFromUpstream(textFallbackErr))
					}
					processDataErr = textFallbackErr
					processDataDone = true
					return
				}
				outputErr := fmt.Errorf("upstream did not return image output")
				setOpsUpstreamError(c, http.StatusBadGateway, "upstream did not return image output", summarizeOpenAIImagesNoOutputBody(dataBytes))
				s.tryWriteOpenAIImagesStreamEvent(c, flusher, &clientDisconnected, &lastDownstreamWriteAt, "error", buildOpenAIImagesStreamErrorBody(outputErr.Error()))
				processDataErr = outputErr
				processDataDone = true
				return
			}
			eventName := streamPrefix + ".completed"
			for _, img := range finalResults {
				key := openAIResponsesImageResultKey("", img)
				if _, exists := emitted[key]; exists {
					continue
				}
				payload, payloadErr := buildOpenAIImagesStreamCompletedPayload(eventName, img, format, createdAt, usageRaw)
				if payloadErr != nil {
					s.tryWriteOpenAIImagesStreamEvent(c, flusher, &clientDisconnected, &lastDownstreamWriteAt, "error", buildOpenAIImagesStreamErrorBody(payloadErr.Error()))
					processDataErr = payloadErr
					processDataDone = true
					return
				}
				emitted[key] = struct{}{}
				s.tryWriteOpenAIImagesStreamEvent(c, flusher, &clientDisconnected, &lastDownstreamWriteAt, eventName, payload)
			}
			imageCount = len(emitted)
			imageOutputSizes = openAIResponsesImageResultSizes(finalResults)
			processDataDone = true
		case "error", "response.failed":
			if upstreamErr := openAIImagesUpstreamErrorFromSSEPayload(dataBytes); upstreamErr != nil {
				retryable := IsOpenAIImagesRetryableUpstreamError(upstreamErr)
				serverError := strings.EqualFold(upstreamErr.Code, "server_error") || strings.EqualFold(upstreamErr.ErrorType, "server_error")
				if !clientDisconnected && (!retryable || (OpenAIImagesJSONKeepaliveAdjustedWrittenSize(c) != writerSizeBeforeResponse && !serverError)) {
					s.tryWriteOpenAIImagesStreamEvent(c, flusher, &clientDisconnected, &lastDownstreamWriteAt, "error", buildOpenAIImagesStreamErrorBodyFromUpstream(upstreamErr))
				}
				setOpsUpstreamError(c, upstreamErr.clientStatusCode(), upstreamErr.clientMessage(), "")
				processDataErr = upstreamErr
				processDataDone = true
				return
			}
		}
	}

	processLine := func(line []byte) (bool, error) {
		if len(line) == 0 {
			return false, nil
		}
		sseData.AddLine(string(line), processData)
		if processDataErr != nil {
			return true, processDataErr
		}
		return processDataDone, nil
	}

	flushData := func() (bool, error) {
		sseData.Flush(processData)
		if processDataErr != nil {
			return true, processDataErr
		}
		return processDataDone, nil
	}

	finalizePending := func() error {
		// processDataErr already represents the structured upstream failure. Do
		// not synthesize a second generic stream error frame, regardless of
		// whether a partial image was emitted.
		if processDataErr != nil {
			return processDataErr
		}
		if imageCount > 0 {
			return nil
		}
		if upstreamStreamErrorSeen {
			streamErr := newOpenAIImageStreamUpstreamError(upstreamStreamErrorMessage)
			s.tryWriteOpenAIImagesStreamEvent(c, flusher, &clientDisconnected, &lastDownstreamWriteAt, "error", buildOpenAIImagesStreamErrorBody(streamErr.message))
			return streamErr
		}
		if len(pendingResults) > 0 {
			eventName := streamPrefix + ".completed"
			finalResults := append([]openAIResponsesImageResult(nil), pendingResults...)
			for i := range finalResults {
				mergeOpenAIResponsesImageMeta(&finalResults[i], streamMeta)
			}
			reconcileOpenAIResponsesImageResultSizes(finalResults, nil)
			for _, img := range finalResults {
				key := openAIResponsesImageResultKey("", img)
				if _, exists := emitted[key]; exists {
					continue
				}
				payload, payloadErr := buildOpenAIImagesStreamCompletedPayload(eventName, img, format, createdAt, nil)
				if payloadErr != nil {
					s.tryWriteOpenAIImagesStreamEvent(c, flusher, &clientDisconnected, &lastDownstreamWriteAt, "error", buildOpenAIImagesStreamErrorBody(payloadErr.Error()))
					return payloadErr
				}
				emitted[key] = struct{}{}
				s.tryWriteOpenAIImagesStreamEvent(c, flusher, &clientDisconnected, &lastDownstreamWriteAt, eventName, payload)
			}
			imageCount = len(emitted)
			imageOutputSizes = openAIResponsesImageResultSizes(finalResults)
			return nil
		}

		streamErr := fmt.Errorf("stream disconnected before image generation completed")
		s.tryWriteOpenAIImagesStreamEvent(c, flusher, &clientDisconnected, &lastDownstreamWriteAt, "error", buildOpenAIImagesStreamErrorBody(streamErr.Error()))
		return streamErr
	}

	streamInterval := s.openAIImageStreamDataInterval()
	keepaliveInterval := s.openAIImageStreamKeepaliveInterval(c.Request.Context())
	if streamInterval <= 0 && keepaliveInterval <= 0 {
		reader := newBoundedSSELineReader(resp.Body, s.cfg)
		for {
			line, err := reader.ReadLine()
			if errors.Is(err, errSSETransportLimit) {
				s.tryWriteOpenAIImagesStreamLimitError(c, flusher, &clientDisconnected, &lastDownstreamWriteAt)
				_ = resp.Body.Close()
				return usage, imageCount, imageOutputSizes, firstTokenMs, err
			}
			done, processErr := processLine(line)
			if processErr != nil {
				return usage, imageCount, imageOutputSizes, firstTokenMs, processErr
			}
			if done {
				return usage, imageCount, imageOutputSizes, firstTokenMs, nil
			}
			if err == io.EOF {
				break
			}
			if err != nil {
				if IsModelRouterBlocked(err) {
					return OpenAIUsage{}, 0, nil, nil, err
				}
				if done, processErr := flushData(); processErr != nil {
					return usage, imageCount, imageOutputSizes, firstTokenMs, processErr
				} else if done {
					return usage, imageCount, imageOutputSizes, firstTokenMs, nil
				}
				if shouldClassifyOpenAIUpstreamStreamReadError(err, c.Request.Context()) {
					err = newOpenAIUpstreamStreamReadError(err)
				}
				return usage, imageCount, imageOutputSizes, firstTokenMs, err
			}
		}
		if done, processErr := flushData(); processErr != nil {
			return usage, imageCount, imageOutputSizes, firstTokenMs, processErr
		} else if done {
			return usage, imageCount, imageOutputSizes, firstTokenMs, nil
		}
		if err := finalizePending(); err != nil {
			return usage, imageCount, imageOutputSizes, firstTokenMs, err
		}
		return usage, imageCount, imageOutputSizes, firstTokenMs, nil
	}

	type readEvent struct {
		line []byte
		err  error
	}
	events := make(chan readEvent, 16)
	done := make(chan struct{})
	queueBudget := newSSEQueueBudget(s.cfg)
	sendEvent := func(ev readEvent) bool {
		if !queueBudget.acquire(len(ev.line), done) {
			return false
		}
		select {
		case events <- ev:
			return true
		case <-done:
			queueBudget.release(len(ev.line))
			return false
		}
	}
	var lastReadAt int64
	atomic.StoreInt64(&lastReadAt, time.Now().UnixNano())
	go func() {
		defer close(events)
		reader := newBoundedSSELineReader(resp.Body, s.cfg)
		for {
			line, err := reader.ReadLine()
			if len(line) > 0 {
				atomic.StoreInt64(&lastReadAt, time.Now().UnixNano())
			}
			if len(line) > 0 && !sendEvent(readEvent{line: line}) {
				return
			}
			if err == io.EOF {
				return
			}
			if err != nil {
				_ = sendEvent(readEvent{err: err})
				return
			}
		}
	}()
	defer close(done)

	var intervalTicker *time.Ticker
	if streamInterval > 0 {
		intervalTicker = time.NewTicker(streamInterval)
		defer intervalTicker.Stop()
	}
	var intervalCh <-chan time.Time
	if intervalTicker != nil {
		intervalCh = intervalTicker.C
	}

	var keepaliveTicker *time.Ticker
	if keepaliveInterval > 0 {
		keepaliveTicker = time.NewTicker(keepaliveInterval)
		defer keepaliveTicker.Stop()
	}
	var keepaliveCh <-chan time.Time
	if keepaliveTicker != nil {
		keepaliveCh = keepaliveTicker.C
	}

	for {
		select {
		case ev, ok := <-events:
			if ok {
				queueBudget.release(len(ev.line))
			}
			if !ok {
				if done, processErr := flushData(); processErr != nil {
					return usage, imageCount, imageOutputSizes, firstTokenMs, processErr
				} else if done {
					return usage, imageCount, imageOutputSizes, firstTokenMs, nil
				}
				if err := finalizePending(); err != nil {
					return usage, imageCount, imageOutputSizes, firstTokenMs, err
				}
				return usage, imageCount, imageOutputSizes, firstTokenMs, nil
			}
			if ev.err != nil {
				if errors.Is(ev.err, errSSETransportLimit) {
					s.tryWriteOpenAIImagesStreamLimitError(c, flusher, &clientDisconnected, &lastDownstreamWriteAt)
					_ = resp.Body.Close()
					return usage, imageCount, imageOutputSizes, firstTokenMs, ev.err
				}
				if IsModelRouterBlocked(ev.err) {
					return OpenAIUsage{}, 0, nil, nil, ev.err
				}
				if done, processErr := flushData(); processErr != nil {
					return usage, imageCount, imageOutputSizes, firstTokenMs, processErr
				} else if done {
					return usage, imageCount, imageOutputSizes, firstTokenMs, nil
				}
				if shouldClassifyOpenAIUpstreamStreamReadError(ev.err, c.Request.Context()) {
					ev.err = newOpenAIUpstreamStreamReadError(ev.err)
				}
				return usage, imageCount, imageOutputSizes, firstTokenMs, ev.err
			}
			done, processErr := processLine(ev.line)
			if processErr != nil {
				return usage, imageCount, imageOutputSizes, firstTokenMs, processErr
			}
			if done {
				return usage, imageCount, imageOutputSizes, firstTokenMs, nil
			}
		case <-intervalCh:
			lastRead := time.Unix(0, atomic.LoadInt64(&lastReadAt))
			if time.Since(lastRead) < streamInterval {
				continue
			}
			if clientDisconnected {
				return usage, imageCount, imageOutputSizes, firstTokenMs, fmt.Errorf("image stream incomplete after timeout")
			}
			logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Images responses stream data interval timeout: interval=%s", streamInterval)
			s.tryWriteOpenAIImagesStreamEvent(c, flusher, &clientDisconnected, &lastDownstreamWriteAt, "error", buildOpenAIImagesStreamErrorBody(fmt.Sprintf("upstream image stream idle for %s", streamInterval)))
			return usage, imageCount, imageOutputSizes, firstTokenMs, fmt.Errorf("image stream data interval timeout")
		case <-keepaliveCh:
			if clientDisconnected || time.Since(lastDownstreamWriteAt) < keepaliveInterval {
				continue
			}
			if _, writeErr := io.WriteString(c.Writer, ":\n\n"); writeErr != nil {
				clientDisconnected = true
				logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Images responses stream client disconnected during keepalive, continue draining upstream for billing")
				continue
			}
			flusher.Flush()
			lastDownstreamWriteAt = time.Now()
		}
	}
}

func (s *OpenAIGatewayService) forwardOpenAIImagesOAuth(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	parsed *OpenAIImagesRequest,
	channelMappedModel string,
) (forwardResult *OpenAIForwardResult, forwardErr error) {
	startTime := time.Now()
	requestModel := resolveOpenAIImagesRequestModel(parsed)
	if mapped := strings.TrimSpace(channelMappedModel); mapped != "" {
		requestModel = mapped
	}
	if requestModel == "" {
		requestModel = "gpt-image-2"
	}
	if err := validateOpenAIImagesModel(requestModel); err != nil {
		return nil, err
	}
	upstreamModel := account.GetMappedModel(requestModel)
	if err := validateOpenAIImagesModel(upstreamModel); err != nil {
		return nil, err
	}
	direct := usesCodexDirectImages(upstreamModel) && !isOpenAIImagesForceResponses(ctx)
	beginUpstreamResponseModelObservation(c)
	SetOpsUpstreamModel(c, upstreamModel)
	uploadParts := make([]string, 0, len(parsed.Uploads))
	for _, upload := range parsed.Uploads {
		uploadParts = append(uploadParts, fmt.Sprintf("%s:%d", upload.ContentType, len(upload.Data)))
	}
	logger.LegacyPrintf(
		"service.openai_gateway",
		"[OpenAI] Images request routing request_model=%s endpoint=%s account_type=%s uploads=%d upload_parts=%v",
		requestModel,
		parsed.Endpoint,
		account.Type,
		len(parsed.Uploads),
		uploadParts,
	)
	upstreamCtx, releaseUpstreamCtx := detachUpstreamContext(ctx, s.openAIImageDrainTimeout())
	defer releaseUpstreamCtx()

	token, _, err := s.GetAccessToken(upstreamCtx, account)
	if err != nil {
		return nil, err
	}

	var responsesBody []byte
	var targetURL string
	if direct {
		responsesBody, targetURL, err = buildOpenAIImagesOAuthPayload(parsed, upstreamModel)
	} else {
		responsesBody, err = buildOpenAIImagesResponsesRequest(parsed, upstreamModel, "")
		targetURL = chatgptCodexURL
	}
	if err != nil {
		return nil, err
	}
	upstreamCtx = withOpenAIImagesSelfBuiltRequest(upstreamCtx)
	upstreamReq, err := s.buildUpstreamRequest(upstreamCtx, c, account, responsesBody, token, true, parsed.StickySessionSeed(), false)
	if err != nil {
		return nil, err
	}
	// 复用 Codex 认证、影子账号及指纹头；仅切换已构造请求的端点和响应协议。
	upstreamReq.URL, err = url.Parse(targetURL)
	if err != nil {
		return nil, err
	}
	upstreamReq.Header.Set("Content-Type", "application/json")
	upstreamReq.Header.Set("Accept", "text/event-stream")
	if direct {
		upstreamReq.Header.Del("OpenAI-Beta")
		if !parsed.Stream {
			upstreamReq.Header.Set("Accept", "application/json")
		}
	} else {
		upstreamReq.Header.Set("OpenAI-Beta", "responses=experimental")
	}

	proxyURL, err := s.resolveOpenAIRequestProxyURL(ctx, account, upstreamReq)
	if err != nil {
		return nil, fmt.Errorf("resolve proxy: %w", err)
	}
	upstreamStart := time.Now()
	resp, err := s.doOpenAIImageResponsesUpstream(upstreamReq, proxyURL, account)
	SetOpsLatencyMs(c, OpsUpstreamLatencyMsKey, time.Since(upstreamStart).Milliseconds())
	if err != nil {
		return nil, s.handleOpenAIUpstreamTransportError(ctx, c, account, err, false)
	}
	firstByteTracker := trackResponseFirstByte(resp, upstreamStart)
	defer func() {
		if resp.StatusCode < http.StatusBadRequest {
			firstByteTracker.applyOpenAITiming(forwardResult)
		}
	}()
	if resp.StatusCode >= 400 {
		respBody := s.readUpstreamErrorBody(resp)
		_ = resp.Body.Close()
		respBody = s.redactAgentIdentitySensitiveBody(upstreamCtx, account, respBody)
		if direct && !requiresCodexDirectImages(upstreamModel) && (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed) {
			return s.forwardOpenAIImagesOAuth(withOpenAIImagesForceResponses(ctx), c, account, parsed, channelMappedModel)
		}
		if !agentIdentityTaskRecoveryWasTried(ctx) && s.isAgentIdentityAccount(ctx, account) && isAgentIdentityTaskInvalidHTTPResponse(resp.StatusCode, respBody) {
			expectedTaskID := account.GetCredential("task_id")
			if err := s.recoverAgentIdentityTask(ctx, account, expectedTaskID); err != nil {
				return nil, fmt.Errorf("agent identity task recovery failed: %w", err)
			}
			return s.forwardOpenAIImagesOAuth(markAgentIdentityTaskRecoveryTried(ctx), c, account, parsed, channelMappedModel)
		}
		resp.Body = io.NopCloser(bytes.NewReader(respBody))
		if !direct && isOpenAIImagesMainModelError(resp.StatusCode, respBody) {
			return s.handleOpenAIImagesErrorResponse(upstreamCtx, resp, c, account, upstreamModel)
		}
		upstreamMsg := strings.TrimSpace(extractUpstreamErrorMessage(respBody))
		upstreamMsg = sanitizeUpstreamErrorMessage(upstreamMsg)
		if s.shouldFailoverOpenAIUpstreamResponse(account, resp.StatusCode, upstreamMsg, respBody) {
			appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
				ProxyID:            opsUpstreamProxyID(account),
				ProxyName:          opsUpstreamProxyName(account),
				Platform:           account.Platform,
				AccountID:          account.ID,
				AccountName:        account.Name,
				UpstreamStatusCode: resp.StatusCode,
				UpstreamRequestID:  resp.Header.Get("x-request-id"),
				UpstreamURL:        safeUpstreamURL(upstreamReq.URL.String()),
				Kind:               "failover",
				Message:            upstreamMsg,
			})
			return nil, s.newOpenAIImagesUpstreamFailoverError(
				upstreamCtx,
				account,
				resp.StatusCode,
				resp.Header,
				respBody,
				upstreamModel,
				ShouldRetryFailoverOnSameAccount(account, resp.StatusCode),
			)
		}
		return s.handleOpenAIImagesErrorResponse(upstreamCtx, resp, c, account, upstreamModel)
	}
	defer func() { _ = resp.Body.Close() }()

	imageInputCount, fileInputCount := parsed.InputMediaCounts()
	var (
		usage            OpenAIUsage
		imageCount       int
		imageOutputSizes []string
		firstTokenMs     *int
	)
	// 与 handleOpenAIImagesOAuthResponseError 的比较端同口径：排除非流式 JSON
	// keepalive 心跳字节，避免 failover 第 2 轮起把上一轮心跳残留误判为已写响应。
	writerSizeBeforeResponse := OpenAIImagesJSONKeepaliveAdjustedWrittenSize(c)
	if parsed.Stream {
		if direct {
			usage, imageCount, imageOutputSizes, firstTokenMs, err = s.handleOpenAIImagesStreamingResponse(resp, c, startTime, parsed, account)
		} else {
			usage, imageCount, imageOutputSizes, firstTokenMs, err = s.handleOpenAIImagesOAuthStreamingResponse(resp, c, account, startTime, parsed.ResponseFormat, openAIImagesStreamPrefix(parsed), upstreamModel)
		}
		if err != nil {
			responseWritten := c != nil && c.Writer != nil && OpenAIImagesJSONKeepaliveAdjustedWrittenSize(c) != writerSizeBeforeResponse
			if failoverErr := s.openAIImagesSSEUpstreamFailoverError(upstreamCtx, c, account, resp, upstreamReq.URL.String(), requestModel, err, !responseWritten); failoverErr != nil {
				if !responseWritten {
					return nil, failoverErr
				}
				failoverErr.FinalizePendingOpenAIImageCooldown(upstreamCtx)
			}
			if streamErr, ok := err.(*openAIImageStreamUpstreamError); ok {
				recordOpenAIImageStreamUpstreamError(c, account, resp, upstreamReq.URL.String(), streamErr.message)
			}
			if responseWritten && imageCount == 0 {
				_ = s.handleOpenAIImagesOAuthResponseError(upstreamCtx, c, account, upstreamModel, safeUpstreamURL(upstreamReq.URL.String()), resp, writerSizeBeforeResponse, err)
				return nil, err
			}
			if imageCount > 0 {
				return &OpenAIForwardResult{
					RequestID:                     resp.Header.Get("x-request-id"),
					UpstreamHeaders:               resp.Header,
					Usage:                         usage,
					Model:                         requestModel,
					UpstreamModel:                 upstreamModel,
					UpstreamEndpoint:              upstreamReq.URL.Path,
					UpstreamResponseModel:         observedUpstreamResponseModel(c),
					UpstreamResponseModelConflict: observedUpstreamResponseModelConflict(c),
					ReasoningEffort:               optionalTrimmedStringPtr(parsed.Quality),
					Stream:                        parsed.Stream,
					ResponseHeaders:               resp.Header.Clone(),
					Duration:                      time.Since(startTime),
					FirstTokenMs:                  firstTokenMs,
					FirstByteMs:                   firstByteTracker.Value(),
					ImageEndpoint:                 true,
					ImageCount:                    imageCount,
					ImageInputCount:               imageInputCount,
					FileInputCount:                fileInputCount,
					ImageSize:                     parsed.SizeTier,
					ImageInputSize:                parsed.imageInputSize(),
					imageInputSizeCaptured:        true,
					ImageOutputSizes:              imageOutputSizes,
				}, err
			}
			return nil, s.handleOpenAIImagesOAuthResponseError(
				upstreamCtx,
				c,
				account,
				upstreamModel,
				safeUpstreamURL(upstreamReq.URL.String()),
				resp,
				writerSizeBeforeResponse,
				err,
			)
		}
	} else {
		if direct {
			usage, imageCount, imageOutputSizes, err = s.handleCodexDirectImagesNonStreamingResponse(resp, c, parsed)
		} else {
			usage, imageCount, imageOutputSizes, err = s.handleOpenAIImagesOAuthNonStreamingResponse(upstreamCtx, resp, c, account, parsed.ResponseFormat, requestModel)
		}
		if err != nil {
			if failoverErr := s.openAIImagesSSEUpstreamFailoverError(upstreamCtx, c, account, resp, upstreamReq.URL.String(), requestModel, err, true); failoverErr != nil {
				return nil, failoverErr
			}
			return nil, s.handleOpenAIImagesOAuthResponseError(
				upstreamCtx,
				c,
				account,
				upstreamModel,
				safeUpstreamURL(upstreamReq.URL.String()),
				resp,
				writerSizeBeforeResponse,
				err,
			)
		}
	}
	imageCount = resolveBillableImageCount(imageCount, parsed.N, imageCountBillingEnabled(getAPIKeyFromContext(c)))
	return &OpenAIForwardResult{
		RequestID:                     resp.Header.Get("x-request-id"),
		UpstreamHeaders:               resp.Header,
		Usage:                         usage,
		Model:                         requestModel,
		UpstreamModel:                 upstreamModel,
		UpstreamEndpoint:              upstreamReq.URL.Path,
		UpstreamResponseModel:         observedUpstreamResponseModel(c),
		UpstreamResponseModelConflict: observedUpstreamResponseModelConflict(c),
		ReasoningEffort:               optionalTrimmedStringPtr(parsed.Quality),
		Stream:                        parsed.Stream,
		ResponseHeaders:               resp.Header.Clone(),
		Duration:                      time.Since(startTime),
		FirstTokenMs:                  firstTokenMs,
		FirstByteMs:                   firstByteTracker.Value(),
		ImageEndpoint:                 true,
		ImageCount:                    imageCount,
		ImageInputCount:               imageInputCount,
		FileInputCount:                fileInputCount,
		ImageSize:                     parsed.SizeTier,
		ImageInputSize:                parsed.imageInputSize(),
		imageInputSizeCaptured:        true,
		ImageOutputSizes:              imageOutputSizes,
	}, nil
}

const (
	openAIImagesOAuthUnavailableDefaultCooldown = 30 * time.Minute
	openAIImagesOAuthUnavailableReason          = "openai_images_oauth_tool_unavailable"
)

// shouldCoolOpenAIImagesToolForError decides whether an image_generation_unavailable
// verdict is durable enough to park the account's image tool for
// openAIImagesOAuthUnavailableCooldown.
//
// Only an upstream error frame that names the condition qualifies. A verdict the
// gateway synthesized from the model's plain-text reply does not: it merely says
// this prompt produced words instead of an image, which is prompt-dependent and
// happens on healthy accounts. Writing a 30-minute account-level cooldown from it
// is doubly wrong because the very same error is classified retryable
// (IsOpenAIImagesRetryableUpstreamError: status >= 500) and drives
// newOpenAIAccountFailoverError — so one such reply walks the pool and cools every
// account the retry touches.
//
// This mirrors the rule the alpha/search path already states in words: a
// tool-endpoint failure "仍允许本次请求换号，但不修改任何账号状态"
// (see shouldApplyOpenAIAlphaSearchAccountErrorSideEffects).
func shouldCoolOpenAIImagesToolForError(upstreamErr *OpenAIImagesUpstreamError) bool {
	return upstreamErr != nil && !upstreamErr.SynthesizedFromModelText
}

func (s *OpenAIGatewayService) coolOpenAIImagesOAuthTool(ctx context.Context, account *Account) {
	if s == nil || s.accountRepo == nil || account == nil || account.Platform != PlatformOpenAI {
		return
	}
	stateCtx, cancel := openAIAccountStateContext(ctx)
	defer cancel()
	cooldown := openAIImagesOAuthUnavailableDefaultCooldown
	if s.settingService != nil {
		settings, err := s.settingService.GetOpenAIImagesOAuthUnavailableCooldownSettings(stateCtx)
		if err != nil {
			logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Images OAuth tool cooldown setting read failed error=%v", err)
		} else {
			cooldown = time.Duration(settings.CooldownMinutes) * time.Minute
		}
	}
	resetAt := time.Now().Add(cooldown)
	if err := s.accountRepo.SetModelRateLimit(stateCtx, account.ID, openAIImageGenerationRateLimitKey, resetAt, openAIImagesOAuthUnavailableReason); err != nil {
		logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Images OAuth tool cooldown write failed account_id=%d error=%v", account.ID, err)
		return
	}
	logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Images OAuth tool unavailable account_id=%d reset_in=%s", account.ID, time.Until(resetAt).Truncate(time.Second))
}

func (s *OpenAIGatewayService) handleOpenAIImagesOAuthResponseError(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	requestedModel string,
	upstreamURL string,
	resp *http.Response,
	writerSizeBeforeResponse int,
	err error,
) error {
	responseWritten := c != nil && c.Writer != nil && OpenAIImagesJSONKeepaliveAdjustedWrittenSize(c) != writerSizeBeforeResponse
	if code, message, ok := OpenAIUpstreamStreamReadErrorDetails(err); ok {
		// A body transport failure after a successful HTTP status is retryable only
		// until real image output has reached the client. Keep the upstream headers
		// and request ID available to the failover/error passthrough path.
		headers := http.Header(nil)
		requestID := ""
		statusCode := http.StatusBadGateway
		if resp != nil {
			headers = resp.Header.Clone()
			requestID = strings.TrimSpace(resp.Header.Get("x-request-id"))
		}
		kind := "failover"
		if responseWritten {
			kind = "retry_exhausted_failover"
		}
		appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
			ProxyID:   opsUpstreamProxyID(account),
			ProxyName: opsUpstreamProxyName(account),
			Platform:  account.Platform, AccountID: account.ID, AccountName: account.Name,
			UpstreamStatusCode: statusCode, UpstreamRequestID: requestID, UpstreamURL: upstreamURL,
			Kind: kind, Message: message,
		})
		if responseWritten {
			return err
		}
		responseBody := []byte(fmt.Sprintf(`{"error":{"type":"upstream_error","code":%q,"message":%q}}`, code, message))
		shouldDisable := s.handleOpenAIAccountUpstreamError(ctx, account, statusCode, headers, responseBody, requestedModel)
		return s.newOpenAIAccountFailoverError(
			account,
			statusCode,
			headers,
			responseBody,
			message,
			shouldDisable,
			!shouldDisable && account.IsPoolMode() && account.IsPoolModeRetryableStatus(statusCode),
			ctx,
		)
	}
	var upstreamErr *OpenAIImagesUpstreamError
	if !errors.As(err, &upstreamErr) {
		return err
	}
	if isOpenAIImagesMainModelError(upstreamErr.StatusCode, openAIImagesUpstreamErrorResponseBody(upstreamErr)) {
		if !responseWritten {
			writeOpenAIImagesUpstreamErrorResponse(c, upstreamErr)
		}
		return err
	}

	if upstreamErr.StatusCode == 0 && (strings.EqualFold(upstreamErr.ErrorType, "server_error") || strings.EqualFold(upstreamErr.Code, "server_error")) {
		upstreamErr.StatusCode = http.StatusBadGateway
	}
	retryable := IsOpenAIImagesRetryableUpstreamError(upstreamErr)
	kind := "http_error"
	if retryable {
		kind = "failover"
		if responseWritten {
			kind = "retry_exhausted_failover"
		}
	}

	requestID := strings.TrimSpace(upstreamErr.UpstreamRequestID)
	headers := http.Header{}
	if resp != nil {
		headers = resp.Header.Clone()
		if requestID == "" {
			requestID = strings.TrimSpace(resp.Header.Get("x-request-id"))
		}
	}
	if requestID != "" && strings.TrimSpace(headers.Get("x-request-id")) == "" {
		headers.Set("x-request-id", requestID)
	}
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		ProxyID:            opsUpstreamProxyID(account),
		ProxyName:          opsUpstreamProxyName(account),
		Platform:           account.Platform,
		AccountID:          account.ID,
		AccountName:        account.Name,
		UpstreamStatusCode: upstreamErr.StatusCode,
		UpstreamRequestID:  requestID,
		UpstreamURL:        upstreamURL,
		Kind:               kind,
		Message:            upstreamErr.clientMessage(),
	})

	responseBody := openAIImagesUpstreamErrorResponseBody(upstreamErr)
	if upstreamErr.Code == "image_generation_unavailable" {
		if shouldCoolOpenAIImagesToolForError(upstreamErr) {
			s.coolOpenAIImagesOAuthTool(ctx, account)
		}
		if responseWritten {
			return err
		}
		return s.newOpenAIAccountFailoverError(
			account,
			upstreamErr.StatusCode,
			headers,
			responseBody,
			upstreamErr.clientMessage(),
			false,
			false,
			ctx,
		)
	}
	serverError := strings.EqualFold(upstreamErr.Code, "server_error") || strings.EqualFold(upstreamErr.ErrorType, "server_error")
	if !retryable || (responseWritten && !serverError) {
		return err
	}
	responseBody = openAIImagesUpstreamErrorResponseBody(upstreamErr)
	failoverErr := s.newOpenAIImagesUpstreamFailoverError(
		ctx,
		account,
		upstreamErr.StatusCode,
		headers,
		responseBody,
		requestedModel,
		ShouldRetryFailoverOnSameAccount(account, upstreamErr.StatusCode),
	)
	failoverErr.Cause = upstreamErr
	return failoverErr
}
