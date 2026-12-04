package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	"log/slog"
	"math"
	"math/big"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/deepteams/webp"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const excelImagesEndpointPrefix = "/basispoints/api/images/"
const excelImageGenerationTimeout = 600 * time.Second
const excelImageStartedAtKey = "excel_image_started_at"

// excelImageProcessingStartedAt shares the image-processing clock across account
// attempts, after scheduling but before local text/image reference preparation.
func excelImageProcessingStartedAt(ctx context.Context, c *gin.Context) time.Time {
	if writer := OpenAIResponsesImageProgressWriterFromContext(ctx); writer != nil {
		c.Set(excelImageStartedAtKey, writer.startedAt)
		return writer.startedAt
	}
	if value, ok := c.Get(excelImageStartedAtKey); ok {
		if startedAt, ok := value.(time.Time); ok && !startedAt.IsZero() {
			return startedAt
		}
	}
	startedAt := time.Now()
	c.Set(excelImageStartedAtKey, startedAt)
	return startedAt
}

// Each generation has its own preparation/send boundaries. Only the overall
// processing start is shared with earlier account attempts.
type excelImageAttemptTiming struct {
	startedAt        time.Time
	requestStartedAt time.Time
	requestSentAt    time.Time
}

func (t *excelImageAttemptTiming) applyToResult(result *OpenAIImageResult) {
	result.Duration = time.Since(t.startedAt)
	if t.requestStartedAt.IsZero() {
		return
	}
	preparedMs := max(int(t.requestStartedAt.Sub(t.startedAt).Milliseconds()), 0)
	result.FirstByteMs = &preparedMs
	if t.requestSentAt.IsZero() {
		return
	}
	sentMs := max(int(t.requestSentAt.Sub(t.requestStartedAt).Milliseconds()), 0)
	latencyMs := max(int(t.requestSentAt.Sub(t.startedAt).Milliseconds()), 0)
	result.StreamFirstEventMs, result.FirstTokenMs = &sentMs, &latencyMs
}

type excelImageAdmissionTaskKey struct{}

// WithExcelImageAdmissionTask lets scheduler filtering use the same protocol gates
// as the planner, before a mixed pool consumes a slot or a failover attempt.
func WithExcelImageAdmissionTask(ctx context.Context, task *OpenAIImageTask) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, excelImageAdmissionTaskKey{}, task)
}

func excelImageAdmissionCompatible(ctx context.Context, account *Account) bool {
	if account == nil || !account.IsBasispointsExcelShadow() {
		return true
	}
	task, _ := ctx.Value(excelImageAdmissionTaskKey{}).(*OpenAIImageTask)
	if task == nil {
		if OpenAIImagesEndpointFromContext(ctx) {
			return true
		}
		// A text model may declare image_generation without requiring it; Excel
		// serves it as text after the tool is stripped. A forced tool cannot be
		// converted to an Excel image task and stays excluded.
		switch openAIImageGenerationToolModeFromContext(ctx) {
		case OpenAIImageGenerationToolForced:
			// A forced tool is admitted only as its derived Excel image task.
			return openAIForcedImageToolExcelPlanValid(ctx, account)
		case OpenAIImageGenerationToolOptional:
			return true
		}
		return !OpenAIImageGenerationIntentFromContext(ctx)
	}
	_, err := prepareExcelImageTask(task)
	return err == nil
}

// defaultOpenAIForcedImageToolModel is the image model used when a forced
// image_generation tool does not name one.
const defaultOpenAIForcedImageToolModel = "gpt-image-2"

type openAIForcedImageToolTaskKey struct{}

// WithOpenAIForcedImageToolTask records the image task derived from a text
// request that forces image_generation. Only Excel accounts consume it; other
// accounts keep forwarding the original request.
func WithOpenAIForcedImageToolTask(ctx context.Context, task *OpenAIImageTask) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, openAIForcedImageToolTaskKey{}, task)
}

func openAIForcedImageToolTaskFromContext(ctx context.Context) *OpenAIImageTask {
	if ctx == nil || !OpenAIImageGenerationToolForcedFromContext(ctx) {
		return nil
	}
	task, _ := ctx.Value(openAIForcedImageToolTaskKey{}).(*OpenAIImageTask)
	return task
}

// openAIForcedImageToolExcelPlanValid reports whether the derived image task
// can run on this Excel account: the image model is enabled and its
// parameters pass Excel preparation.
func openAIForcedImageToolExcelPlanValid(ctx context.Context, account *Account) bool {
	task := openAIForcedImageToolTaskFromContext(ctx)
	if task == nil || account == nil || !account.IsBasispointsExcelShadow() {
		return false
	}
	_, err := planExcelImageRoute(task, account)
	return err == nil
}

// openAIForcedImageToolSchedulingModel returns the model an account is checked
// against. An Excel account that enables the derived image model is checked
// against it, leaving parameter compatibility to image admission; every other
// account keeps the requested model.
func openAIForcedImageToolSchedulingModel(ctx context.Context, account *Account, requestedModel string) string {
	if account == nil || !account.IsBasispointsExcelShadow() {
		return requestedModel
	}
	task := openAIForcedImageToolTaskFromContext(ctx)
	if task == nil {
		return requestedModel
	}
	imageModel := resolveOpenAIImageTaskRequestModel(task)
	if _, err := resolveExcelUpstreamModel(account, imageModel); err != nil {
		return requestedModel
	}
	return imageModel
}

// BuildOpenAIForcedImageToolTask converts a text request that forces the
// image_generation tool into an image task. The tool's model wins; otherwise
// defaultOpenAIForcedImageToolModel is used. The prompt and references come
// from the last user message; tool parameters keep their existing parsing.
func BuildOpenAIForcedImageToolTask(downstream OpenAIImageProtocol, body []byte) (*OpenAIImageTask, error) {
	if len(body) == 0 || !gjson.ValidBytes(body) {
		return nil, fmt.Errorf("failed to parse request body")
	}
	tool := openAIImageResponsesBodyImageTool(body)
	model := strings.TrimSpace(tool.Get("model").String())
	if model == "" {
		model = defaultOpenAIForcedImageToolModel
	}
	switch downstream {
	case OpenAIImageProtocolResponses:
		imageBody, err := sjson.SetBytes(body, "model", model)
		if err != nil {
			return nil, err
		}
		// Responses prompt templates and background mode are text-request
		// fields, not image options.
		for _, path := range []string{"prompt", "background"} {
			if value := gjson.GetBytes(imageBody, path); value.Exists() && value.Type != gjson.String {
				if imageBody, err = sjson.DeleteBytes(imageBody, path); err != nil {
					return nil, err
				}
			}
		}
		task, err := ParseOpenAIResponsesImageTask(imageBody)
		if err != nil {
			return nil, err
		}
		task.forcedImageTool = true
		return task, nil
	case OpenAIImageProtocolChatCompletions:
		messages := gjson.GetBytes(body, "messages").Array()
		lastUser := gjson.Result{}
		for i := len(messages) - 1; i >= 0; i-- {
			if strings.TrimSpace(messages[i].Get("role").String()) == "user" {
				lastUser = messages[i]
				break
			}
		}
		if !lastUser.Exists() {
			return nil, fmt.Errorf("a user message is required")
		}
		imageBody, err := sjson.SetBytes([]byte(`{}`), "model", model)
		if err != nil {
			return nil, err
		}
		if imageBody, err = sjson.SetRawBytes(imageBody, "messages", []byte("["+lastUser.Raw+"]")); err != nil {
			return nil, err
		}
		for _, path := range []string{"stream", "stream_options"} {
			if value := gjson.GetBytes(body, path); value.Exists() {
				if imageBody, err = sjson.SetRawBytes(imageBody, path, []byte(value.Raw)); err != nil {
					return nil, err
				}
			}
		}
		for _, path := range []string{"size", "quality", "background", "output_format", "output_compression", "moderation", "input_fidelity", "partial_images", "mask"} {
			if value := tool.Get(path); value.Exists() {
				if imageBody, err = sjson.SetRawBytes(imageBody, path, []byte(value.Raw)); err != nil {
					return nil, err
				}
			}
		}
		task, err := ParseOpenAIChatCompletionsImageTask(imageBody)
		if err != nil {
			return nil, err
		}
		task.forcedImageTool = true
		return task, nil
	default:
		return nil, fmt.Errorf("unsupported forced image tool downstream: %q", downstream)
	}
}

// forwardExcelForcedImageTool serves a forced image tool on an Excel account
// as an Excel image task, written back in the caller's ingress format.
func (s *OpenAIGatewayService) forwardExcelForcedImageTool(ctx context.Context, c *gin.Context, account *Account, task *OpenAIImageTask) (*OpenAIForwardResult, error) {
	StartExcelDashboardImageAccount(ctx, account)
	plan, err := planExcelImageRoute(task, account)
	if err != nil {
		return nil, err
	}
	return s.ForwardOpenAIImageByRoute(ctx, c, account, task, plan, "")
}

// IsExcelImagesEndpoint identifies measured Excel Images results for accounting.
func IsExcelImagesEndpoint(endpoint string) bool {
	return endpoint == excelImagesEndpointPrefix+"generations" || endpoint == excelImagesEndpointPrefix+"edits"
}

func planExcelImageRoute(task *OpenAIImageTask, account *Account) (OpenAIImageRoutePlan, error) {
	if _, err := resolveExcelUpstreamModel(account, resolveOpenAIImageTaskRequestModel(task)); err != nil {
		return OpenAIImageRoutePlan{}, err
	}
	prepared, err := prepareExcelImageTask(task)
	if err != nil {
		return OpenAIImageRoutePlan{}, err
	}
	return OpenAIImageRoutePlan{Downstream: task.Downstream, Upstream: OpenAIImageProtocolExcel, SelectorKind: OpenAIImageAccountSelectorImages, ImagesCapability: resolveOpenAIImageRoutePlanImagesCapability(prepared), EndpointCapability: ResolveOpenAIImageTaskEndpointCapability(prepared), Transport: OpenAIUpstreamTransportHTTPSSE}, nil
}

// prepareExcelImageTask adapts only the upstream protocol, preserving the
// caller's Responses stream and references for downstream egress and retries.
func prepareExcelImageTask(task *OpenAIImageTask) (*OpenAIImageTask, error) {
	if task == nil {
		return nil, fmt.Errorf("Excel image task is required")
	}
	prepared, err := PrepareOpenAIImageTaskQualityForUpstream(task, task.Model, OpenAIImageProtocolExcel)
	if err != nil {
		return nil, err
	}
	if prepared.originalSize == nil {
		originalSize := task.imageInputSize()
		prepared.originalSize = &originalSize
	}
	for _, partial := range []gjson.Result{gjson.GetBytes(prepared.Body, "partial_images"), openAIImageResponsesBodyImageTool(prepared.Body).Get("partial_images")} {
		if partial.Exists() {
			value, err := strconv.Atoi(partial.Raw)
			if partial.Type != gjson.Number || err != nil || value < 0 {
				return nil, fmt.Errorf("Excel partial_images must be a nonnegative integer")
			}
		}
	}
	if prepared.Downstream == OpenAIImageProtocolResponses {
		if len(prepared.Body) > 0 {
			if gjson.GetBytes(prepared.Body, "input").Exists() {
				inputs, err := extractExcelResponsesReferences(prepared.Body)
				if err != nil {
					return nil, err
				}
				prepared.InputImageURLs = nil
				prepared.referenceInputs = inputs
			}
		}
	}
	inputs, err := excelImageReferenceInputs(prepared)
	if err != nil {
		return nil, err
	}
	classification := *prepared
	classification.referenceInputs = inputs
	classification.Uploads, classification.InputImageURLs = nil, nil
	if prepared.excelInputMediaCounts == nil {
		imageCount, fileCount := classification.ToImagesRequest().InputMediaCounts()
		prepared.excelInputMediaCounts = &[2]int{imageCount, fileCount}
	}
	images, files, err := classifyOpenAIResponsesImagesReferencesWithImagePolicy(&classification, true)
	if err != nil {
		return nil, fmt.Errorf("Excel attachments: %w", err)
	}
	if strings.TrimSpace(prepared.Prompt) == "" && len(files) == 0 {
		return nil, fmt.Errorf("Excel images require a nonempty prompt")
	}
	prepared.referenceInputs = images
	prepared.Uploads, prepared.InputImageURLs = nil, nil
	// Adapt before text attachments so the requested dimensions follow the user's
	// prompt. The canonical auto size makes subsequent preparation idempotent.
	if _, err := adaptExcelImageParameters(prepared); err != nil {
		return nil, err
	}
	if len(files) > 0 {
		prepared.Prompt = buildImagePromptWithTextFiles(prepared.Prompt, files)
	}
	if len(inputs) > 0 && len(images) == 0 {
		prepared.Endpoint = openAIImagesGenerationsEndpoint
	}
	prepared.Stream = false // Downstream SSE is emitted by the image orchestrator.
	if err := validateExcelImageTask(prepared); err != nil {
		return nil, err
	}
	prepared.ExplicitN = prepared.ExplicitN || gjson.GetBytes(prepared.Body, "n").Exists()
	// References and text are now canonical. Dropping the envelope prevents
	// retries and route preparation from appending the same text twice.
	prepared.Body = nil
	prepared.Downstream = OpenAIImageProtocolImages
	return prepared, nil
}

// ExcelImageParameterAdaptation records bounded parameter values, never prompts.
type ExcelImageParameterAdaptation struct {
	Field    string `json:"field"`
	Value    string `json:"value"`
	Reason   string `json:"reason"`
	Original string `json:"original,omitempty"`
}

// normalizeExcelImageSize validates the downstream dimensions. Excel receives
// auto; explicit dimensions are supplied as a prompt instruction instead.
func normalizeExcelImageSize(size string) (string, error) {
	if size == "" || size == "auto" {
		return "auto", nil
	}
	parts := strings.Split(size, "x")
	if len(parts) != 2 {
		return "", fmt.Errorf("Excel image size must be auto or positive integer WxH")
	}
	values := [2]*big.Int{}
	for i, part := range parts {
		if part == "" || strings.IndexFunc(part, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
			return "", fmt.Errorf("Excel image size must be auto or positive integer WxH")
		}
		values[i], _ = new(big.Int).SetString(part, 10)
		if values[i] == nil || values[i].Sign() <= 0 {
			return "", fmt.Errorf("Excel image size dimensions must be positive integers")
		}
	}
	return "auto", nil
}

func adaptExcelImageParameters(task *OpenAIImageTask) ([]ExcelImageParameterAdaptation, error) {
	size, err := normalizeExcelImageSize(task.Size)
	if err != nil {
		return nil, err
	}
	if task.OutputFormat != "" && task.OutputFormat != "png" && task.OutputFormat != "jpeg" && task.OutputFormat != "webp" {
		return nil, fmt.Errorf("Excel images require png, jpeg or webp output_format")
	}
	if task.OutputCompression != nil && (*task.OutputCompression < 0 || *task.OutputCompression > 100) {
		return nil, fmt.Errorf("Excel output_compression must be between 0 and 100")
	}
	var changes []ExcelImageParameterAdaptation
	set := func(field string, target *string, value string) {
		if *target != value {
			original := *target
			if len(original) > 128 {
				original = original[:128]
			}
			*target = value
			changes = append(changes, ExcelImageParameterAdaptation{Field: field, Value: value, Original: original, Reason: "excel_parameter_adapted"})
		}
	}
	if task.Size != "" && task.Size != "auto" {
		task.Prompt += "\n图片尺寸: " + task.Size
	}
	set("size", &task.Size, size)
	task.SizeTier = normalizeOpenAIImageSizeTier(task.Size)
	set("output_format", &task.OutputFormat, "png")
	switch task.Quality {
	case "auto", "low", "medium", "high":
	default:
		set("quality", &task.Quality, "auto")
	}
	switch task.Background {
	case "auto", "opaque":
	default:
		set("background", &task.Background, "auto")
	}
	set("moderation", &task.Moderation, "")
	set("input_fidelity", &task.InputFidelity, "")
	set("style", &task.Style, "")
	if task.OutputCompression != nil {
		original := strconv.Itoa(*task.OutputCompression)
		task.OutputCompression = nil
		changes = append(changes, ExcelImageParameterAdaptation{Field: "output_compression", Value: "omitted", Original: original, Reason: "excel_parameter_adapted"})
	}
	if (task.PartialImages != nil && *task.PartialImages != 0) || gjson.GetBytes(task.Body, "partial_images").Int() != 0 || openAIImageResponsesBodyImageTool(task.Body).Get("partial_images").Int() != 0 {
		task.PartialImages = nil
		changes = append(changes, ExcelImageParameterAdaptation{Field: "partial_images", Value: "omitted", Reason: "excel_synchronous_upstream"})
	}
	return changes, nil
}

func validateExcelImageTask(task *OpenAIImageTask) error {
	if task == nil {
		return fmt.Errorf("Excel image task is required")
	}
	downstreamSupported := task.Downstream == OpenAIImageProtocolImages || task.Downstream == OpenAIImageProtocolResponses ||
		(task.forcedImageTool && task.Downstream == OpenAIImageProtocolChatCompletions)
	if !downstreamSupported || ResolveOpenAIImageTaskEndpointCapability(task) == OpenAIEndpointCapabilityAny {
		return fmt.Errorf("Excel supports only Images generation and editing")
	}
	if strings.TrimSpace(task.Prompt) == "" {
		return fmt.Errorf("Excel images require a nonempty prompt")
	}
	if task.Stream || (task.PartialImages != nil && *task.PartialImages != 0) || task.HasMask || task.MaskUpload != nil || task.MaskImageURL != "" || task.preuploadBinding != nil {
		return fmt.Errorf("Excel images do not support streaming, progressive images, masks or preuploads")
	}
	for _, option := range []struct {
		name, value string
		allowed     []string
	}{
		{"size", task.Size, []string{"", "auto", "1024x1024", "1536x1024", "1024x1536", "1280x720", "720x1280"}},
		{"quality", task.Quality, []string{"", "auto", "low", "medium", "high"}},
		{"background", task.Background, []string{"", "auto", "opaque"}},
		{"output_format", task.OutputFormat, []string{"", "png"}},
		{"response_format", task.ResponseFormat, []string{"", "b64_json", "url"}},
	} {
		valid := false
		for _, value := range option.allowed {
			if option.value == value {
				valid = true
				break
			}
		}
		if !valid {
			return fmt.Errorf("Excel images do not support %s=%q", option.name, option.value)
		}
	}
	if task.Moderation != "" || task.InputFidelity != "" || task.Style != "" || task.OutputCompression != nil {
		return fmt.Errorf("Excel images do not support the requested native options")
	}
	if task.N < 0 || task.N > 3 || (task.ExplicitN && task.N == 0) {
		return fmt.Errorf("Excel images n must be an integer between 1 and 3")
	}
	if !task.Multipart && len(task.Body) > 0 {
		if task.Downstream == OpenAIImageProtocolImages && normalizeOpenAIImagesEndpointPath(task.Endpoint) == openAIImagesGenerationsEndpoint {
			for _, field := range []string{"image", "images", "image_url", "image_urls"} {
				if gjson.GetBytes(task.Body, field).Exists() {
					return fmt.Errorf("Excel generations do not accept input images")
				}
			}
		}
		if task.Downstream == OpenAIImageProtocolImages {
			hasFile := false
			gjson.ParseBytes(task.Body).ForEach(func(key, value gjson.Result) bool {
				if isOpenAIImagesMultipartFileField(key.String()) || key.String() == "file_id" || key.String() == "file_ids" {
					hasFile = true
				}
				return !hasFile
			})
			if hasFile {
				return fmt.Errorf("Excel images do not support file references")
			}
		}
		if !gjson.ValidBytes(task.Body) {
			return fmt.Errorf("invalid Excel image JSON")
		}
		if prompt := gjson.GetBytes(task.Body, "prompt"); prompt.Exists() && prompt.Type != gjson.String {
			return fmt.Errorf("Excel image prompt must be a string")
		}
		if gjson.GetBytes(task.Body, "mask").Exists() {
			return fmt.Errorf("Excel images do not support masks")
		}
		n := gjson.GetBytes(task.Body, "n")
		if n.Exists() {
			value, err := strconv.Atoi(n.Raw)
			if n.Type != gjson.Number || err != nil || value < 1 || value > 3 {
				return fmt.Errorf("Excel images n must be an integer between 1 and 3")
			}
		}
	}
	inputs, err := collectOpenAIReferenceInputs(&OpenAIImagesRequest{referenceInputs: task.referenceInputs, Uploads: task.Uploads, InputImageURLs: task.InputImageURLs})
	if err != nil {
		return err
	}
	if len(inputs) > 32 {
		return fmt.Errorf("Excel edit image count exceeds safety limit of 32")
	}
	for _, input := range inputs {
		if input.RefID != "" || classifyOpenAIImagesMultipartReferenceField(input.FieldName) != "image" {
			return fmt.Errorf("Excel edits require image references")
		}
		if input.Upload == nil && !strings.HasPrefix(input.Value, "data:image/") {
			if err := validateExcelRemoteImageURL(input.Value); err != nil {
				return err
			}
			continue // Remote bytes are inspected only during execution.
		}
		var data []byte
		var contentType string
		if input.Upload != nil {
			data, contentType = input.Upload.Data, input.Upload.ContentType
		} else {
			var reason string
			contentType, data, reason = decodeExcelReferencePicture(input.Value)
			if reason != "" {
				return fmt.Errorf("Excel edit input: %s", reason)
			}
		}
		if len(data) == 0 || excelPictureExtension(contentType) == "" || http.DetectContentType(data) != contentType {
			return fmt.Errorf("Excel edit image has invalid MIME")
		}
		// Admission checks headers and integer safety without allocating pixels.
		c, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || validateExcelReferenceDimensions(c.Width, c.Height) != nil {
			return fmt.Errorf("Excel edit image has invalid or overflowing dimensions")
		}
	}
	editing := normalizeOpenAIImagesEndpointPath(task.Endpoint) == openAIImagesEditsEndpoint
	if editing && len(inputs) == 0 {
		return fmt.Errorf("Excel edits require at least one image")
	}
	if !editing && len(inputs) != 0 {
		return fmt.Errorf("Excel generations do not accept input images")
	}
	return nil
}

// Keep raw reference values: generic ingress normalization may repair MIME or
// whitespace, whereas Excel must validate the caller's declared image bytes.
func excelImageReferenceInputs(task *OpenAIImageTask) ([]openAIReferenceInput, error) {
	req := &OpenAIImagesRequest{referenceInputs: task.referenceInputs, Uploads: task.Uploads, InputImageURLs: task.InputImageURLs, MaskUpload: task.MaskUpload, MaskImageURL: task.MaskImageURL}
	if len(task.Body) > 0 {
		raw := &OpenAIImagesRequest{}
		var err error
		if task.Downstream == OpenAIImageProtocolResponses {
			if gjson.GetBytes(task.Body, "input").Exists() {
				raw.referenceInputs, err = extractExcelResponsesReferences(task.Body)
			}
		} else if task.Multipart {
			err = parseOpenAIImagesMultipartRequestWithImagePolicy(task.Body, task.ContentType, raw, true)
		} else if normalizeOpenAIImagesEndpointPath(task.Endpoint) == openAIImagesEditsEndpoint {
			err = parseOpenAIImagesJSONEditReferenceInputs(task.Body, raw)
		} else {
			for _, field := range []string{"image", "images", "image_url", "image_urls", "file_id", "file_ids", "mask"} {
				if gjson.GetBytes(task.Body, field).Exists() {
					return nil, fmt.Errorf("Excel generations do not accept input images")
				}
			}
		}
		if err != nil {
			return nil, err
		}
		if len(raw.referenceInputs) > 0 {
			req = raw
		}
	}
	return collectOpenAIReferenceInputs(req)
}

// validateExcelRemoteImageURL is deliberately DNS-free for scheduler admission.
// Never include a signed URL in validation errors or scheduling diagnostics.
func validateExcelRemoteImageURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil || u.User != nil || u.Fragment != "" {
		return fmt.Errorf("Excel reference image URL is invalid")
	}
	if _, err := urlvalidator.ValidateHTTPURL(raw, true, urlvalidator.ValidationOptions{}); err != nil {
		return fmt.Errorf("Excel reference image URL must use HTTP(S) and a public host")
	}
	return nil
}

// Materialize a prepared clone once before multipart construction. Repeated URLs
// share downloaded bytes within this request, while retaining every image slot.
func (s *OpenAIGatewayService) materializeExcelImageReferences(ctx context.Context, task *OpenAIImageTask, cfg config.ExcelConfig, progress *imageProgressReporter) (*OpenAIImageTask, error) {
	prepared, err := prepareExcelImageTask(task)
	if err != nil {
		return nil, err
	}
	if len(prepared.referenceInputs) > cfg.MaxImagesPerRequest {
		return nil, fmt.Errorf("Excel edit image count exceeds local limit")
	}
	cache := make(map[string]OpenAIImagesUpload)
	for i, input := range prepared.referenceInputs {
		if input.Upload != nil || strings.HasPrefix(input.Value, "data:image/") {
			continue
		}
		upload, cached := cache[input.Value]
		if !cached {
			if err := progress.DownloadingInput(openAIReferenceInputProgressLabel(input, i+1)); err != nil {
				return nil, err
			}
			downloadCtx, cancel := context.WithTimeout(WithHTTPUpstreamPinnedPublicDownload(ctx), openAIImageURLDownloadTimeout)
			data, contentType, downloadErr := s.downloadOpenAIReferenceInputLimited(downloadCtx, input.Value, true, 0)
			cancel()
			if downloadErr != nil {
				return nil, excelReferenceImageDownloadError(downloadErr)
			}
			if excelPictureExtension(contentType) == "" || http.DetectContentType(data) != contentType {
				return nil, excelReferenceImageDownloadError(fmt.Errorf("invalid image MIME"))
			}
			if _, err := validateExcelReferenceImageBytes(data); err != nil {
				return nil, excelReferenceImageDownloadError(err)
			}
			upload = OpenAIImagesUpload{FieldName: "image", ContentType: contentType, Data: data}
			cache[input.Value] = upload
		}
		// Cache bytes and MIME, but keep each slot's filename and upload independent.
		upload.FileName = coalesceOpenAIFileName(input.FileName, buildOpenAIReferenceInputFileName(input.Value, upload.ContentType, i+1))
		input.Value = ""
		input.Upload = &upload
		prepared.referenceInputs[i] = input
	}
	if err := validateExcelImageTask(prepared); err != nil {
		return nil, excelReferenceImageDownloadError(err)
	}
	return prepared, nil
}

// IsExcelReferenceImageDownloadError identifies input preparation failures that
// must not affect the selected account's health or scheduling success metrics.
func IsExcelReferenceImageDownloadError(err error) bool {
	var failure *OpenAIImagesUpstreamError
	return errors.As(err, &failure) && failure.Code == "reference_image_download_failed"
}

func excelReferenceImageDownloadError(cause error) error {
	// Transport errors commonly embed signed URLs. Keep only context sentinels.
	var safeCause error
	if errors.Is(cause, context.Canceled) {
		safeCause = context.Canceled
	} else if errors.Is(cause, context.DeadlineExceeded) {
		safeCause = context.DeadlineExceeded
	}
	return &OpenAIImagesUpstreamError{StatusCode: http.StatusBadRequest, ErrorType: "invalid_request_error", Code: "reference_image_download_failed", Message: "Excel reference image download failed or image data is invalid", Cause: safeCause}
}

// Bound decoded allocations as well as compressed request/response bytes.
func validateExcelImageBytes(data []byte) (image.Config, error) {
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return image.Config{}, err
	}
	const maxPixels = 16 * 1024 * 1024
	if config.Width <= 0 || config.Height <= 0 || config.Width > maxPixels/config.Height {
		return image.Config{}, fmt.Errorf("Excel image exceeds decoded pixel limit")
	}
	if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
		return image.Config{}, err
	}
	return config, nil
}

func buildExcelImageBody(task *OpenAIImageTask, model string, cfg config.ExcelConfig, previews ...func(OpenAIImagesUpload)) ([]byte, string, error) {
	prepared, err := prepareExcelImageTask(task)
	if err != nil {
		return nil, "", err
	}
	task = prepared
	fields := map[string]any{"model": model, "prompt": task.Prompt, "output_format": "png"}
	for key, value := range map[string]string{"size": task.Size, "quality": task.Quality, "background": task.Background} {
		if value != "" {
			fields[key] = value
		}
	}
	// Raw JSON retains omission; multipart parsers retain explicitness on the task.
	if task.ExplicitN || (!task.Multipart && gjson.GetBytes(task.Body, "n").Exists()) || (len(task.Body) == 0 && task.N > 1) {
		fields["n"] = task.N
	}
	if normalizeOpenAIImagesEndpointPath(task.Endpoint) == openAIImagesGenerationsEndpoint {
		body, err := json.Marshal(fields)
		return body, "application/json", err
	}
	inputs, err := excelImageReferenceInputs(task)
	if err != nil {
		return nil, "", err
	}
	if len(inputs) > cfg.MaxImagesPerRequest {
		return nil, "", fmt.Errorf("Excel edit image count exceeds local limit")
	}
	uploads := make([]OpenAIImagesUpload, 0, len(inputs))
	for _, input := range inputs {
		var upload OpenAIImagesUpload
		if input.Upload != nil {
			upload = *input.Upload
		} else {
			mime, data, reason := decodeExcelReferencePicture(input.Value)
			if reason != "" {
				return nil, "", fmt.Errorf("Excel edit input: %s", reason)
			}
			upload.ContentType, upload.Data = mime, data
		}
		if len(upload.Data) == 0 || excelPictureExtension(upload.ContentType) == "" || http.DetectContentType(upload.Data) != upload.ContentType {
			return nil, "", fmt.Errorf("Excel edit image has invalid MIME")
		}
		uploads = append(uploads, upload)
	}
	labeled := len(uploads) > 1
	if len(uploads) > 0 {
		var combined OpenAIImagesUpload
		if labeled {
			labels := excelReferenceLabels(inputs)
			combined, err = composeExcelLabeledUploads(uploads, labels, excelUploadMaxBytes, encodeExcelUploadImage)
			fields["prompt"] = excelReferencePrompt(task.Prompt, labels)
		} else {
			combined, err = composeExcelImageUploads(uploads, excelUploadMaxBytes)
		}
		if err != nil {
			return nil, "", err
		}
		uploads = []OpenAIImagesUpload{combined}
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for key, value := range fields {
		if err := writer.WriteField(key, fmt.Sprint(value)); err != nil {
			return nil, "", err
		}
	}
	field := "image"
	for i, upload := range uploads {
		header := make(textproto.MIMEHeader)
		header.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename=%q`, field, fmt.Sprintf("image-%d.%s", i+1, excelPictureExtension(upload.ContentType))))
		header.Set("Content-Type", upload.ContentType)
		part, err := writer.CreatePart(header)
		if err != nil {
			return nil, "", err
		}
		if _, err := part.Write(upload.Data); err != nil {
			return nil, "", err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, "", err
	}
	if labeled {
		for _, preview := range previews {
			if preview != nil {
				preview(uploads[0])
			}
		}
	}
	return body.Bytes(), writer.FormDataContentType(), nil
}

func (s *OpenAIGatewayService) forwardExcelImages(ctx context.Context, c *gin.Context, account *Account, task *OpenAIImageTask, channelModel string) (result *OpenAIImageResult, imageErr error) {
	if s == nil || s.httpUpstream == nil || c == nil || ctx == nil {
		return nil, fmt.Errorf("Excel image transport is not configured")
	}
	StartExcelDashboardImageAccount(ctx, account)
	defer func() { recordExcelDashboardError(ctx, "images.forward", imageErr) }()
	excelSettings := excelRequestSettings(ctx, s.settingService, account)
	if excelSettings.ConfigUnavailable {
		return nil, &OpenAIImagesUpstreamError{StatusCode: http.StatusServiceUnavailable, ErrorType: "upstream_error", Code: "configuration_unavailable", Message: "Excel configuration is temporarily unavailable"}
	}
	ctx = withOpenAIExcelTempUnschedulableRules(ctx, excelSettings)
	timing := &excelImageAttemptTiming{startedAt: excelImageProcessingStartedAt(ctx, c)}
	var progress *imageProgressReporter
	if task != nil && task.Downstream == OpenAIImageProtocolResponses && task.Stream {
		progress = OpenAIResponsesImageProgressWriterFromContext(ctx).imagesProgressReporter()
	}
	defer func() {
		if imageErr != nil {
			_ = progress.StageFailed(false, imageErr)
		}
	}()
	prepared, err := prepareExcelImageTask(task)
	if err != nil {
		return nil, err
	}
	outputFormat, outputCompression := task.OutputFormat, cloneOpenAIImageIntPtr(task.OutputCompression)
	if outputFormat == "" {
		outputFormat = "png"
	}
	task = prepared
	if err := progress.BuildingRequest(); err != nil {
		return nil, err
	}
	requestModel := strings.TrimSpace(channelModel)
	if requestModel == "" {
		requestModel = resolveOpenAIImageTaskRequestModel(task)
	}
	ctx = WithExcelImageAdmissionTask(ctx, task)
	parent, runtimeAccount, err := s.resolveExcelForwardAccount(ctx, account, excelSettings)
	if err != nil {
		return nil, err
	}
	account = runtimeAccount
	model, err := resolveExcelUpstreamModel(account, requestModel)
	if err != nil {
		return nil, err
	}
	if task.ResponseFormat == "url" {
		ready, ok := s.openAIChatImageObjectStorage.(interface{ ValidateImageURLReady(context.Context) error })
		if !ok {
			return nil, fmt.Errorf("Excel URL output requires configured image object storage")
		}
		if err := ready.ValidateImageURLReady(ctx); err != nil {
			return nil, err
		}
	}
	var apiKey *APIKey
	if value, ok := c.Get("api_key"); ok {
		apiKey, _ = value.(*APIKey)
	}
	forceImageCount := imageCountBillingApplies(apiKey, task.Downstream == OpenAIImageProtocolImages)
	if s.billingService == nil {
		return nil, fmt.Errorf("Excel image pricing is unavailable")
	}
	if priced, _ := s.hasIdentifiedOpenAIResponsePricing(ctx, model, apiKey); !priced && !s.excelImagesHaveCountPricing(ctx, model, apiKey, forceImageCount) {
		return nil, fmt.Errorf("Excel billing model %q has no configured pricing", model)
	}
	imageTokenBilling := apiKey != nil && apiKey.Group.IsImageTokenBillingEnabled()
	if forceImageCount || (!imageTokenBilling && s.excelImagesHaveCountPricing(ctx, model, apiKey, forceImageCount)) {
		sizes := []string{task.Size}
		if task.Size == "" || task.Size == "auto" {
			sizes = []string{ImageBillingSize1K, ImageBillingSize2K, ImageBillingSize4K}
		}
		for _, size := range sizes {
			if _, err := s.calculateExcelImageCountCost(ctx, model, apiKey, max(task.N, 1), size, 1, forceImageCount); err != nil {
				return nil, err
			}
		}
	}
	cfg := config.DefaultExcelConfig()
	if s.cfg != nil {
		cfg = s.cfg.Excel
	}
	task, err = s.materializeExcelImageReferences(ctx, task, cfg, progress)
	if err != nil {
		return nil, err
	}
	if len(task.referenceInputs) > 1 {
		if err := progress.startStage("正在拼接参考图片…"); err != nil {
			return nil, err
		}
	}
	preview, _ := ctx.Value(excelCollagePreviewKey{}).(func(OpenAIImagesUpload))
	body, contentType, err := buildExcelImageBody(task, model, cfg, preview)
	if err != nil {
		return nil, err
	}
	token, _, err := s.GetAccessToken(ctx, parent)
	if err != nil {
		return nil, err
	}
	endpoint := excelImagesEndpointPrefix + "generations"
	if normalizeOpenAIImagesEndpointPath(task.Endpoint) == openAIImagesEditsEndpoint {
		endpoint = excelImagesEndpointPrefix + "edits"
	}
	timeout := excelImageGenerationTimeout
	if cfg.ImageGenerationTimeoutSeconds > 0 {
		timeout = time.Duration(cfg.ImageGenerationTimeoutSeconds) * time.Second
	}
	requestCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	requestCtx = WithHTTPUpstreamResponseHeaderTimeout(requestCtx, timeout)
	req, err := s.buildExcelProductRequest(requestCtx, runtimeAccount, parent, "https://bps.openai.com"+endpoint, body, token, model, contentType, "application/json")
	if err != nil {
		return nil, err
	}
	proxy, err := ResolveAccountProxyURL(ctx, s.proxyResolver, runtimeAccount, req.URL.String())
	if err != nil {
		return nil, err
	}
	// Reconnect retries in the shared transport require GetBody. Generation and
	// edits are non-idempotent, including EOF/reset after a possible submission.
	req.GetBody = nil
	SetActualOpenAIUpstreamEndpoint(c, endpoint)
	notifyOpenAIImageRoute(ctx, endpoint, 0)
	diagnostic := struct {
		Stage      string `json:"error_stage"`
		TargetType string `json:"target_type"`
		Cause      string `json:"error_cause"`
	}{TargetType: "direct"}
	recordIOError := func(stage, message string, cause error, response *http.Response) {
		diagnostic.Stage = stage
		diagnostic.Cause = cause.Error()
		if token != "" {
			diagnostic.Cause = strings.ReplaceAll(diagnostic.Cause, token, "[redacted]")
		}
		diagnostic.Cause = string(s.redactAgentIdentitySensitiveBody(ctx, runtimeAccount, []byte(diagnostic.Cause)))
		// Redact the complete error before bounding it; never retain request or response bodies.
		diagnostic.Cause = truncateString(sanitizeExcelHTTPErrorText(diagnostic.Cause), 2048)
		detail, _ := json.Marshal(diagnostic)
		setOpsUpstreamError(c, http.StatusBadGateway, message, string(detail))
		proxyID, proxyName := opsUpstreamProxyID(runtimeAccount), opsUpstreamProxyName(runtimeAccount)
		if proxy == "" {
			proxyID, proxyName = nil, opsProxyNameDirect
		}
		event := OpsUpstreamErrorEvent{
			ProxyID: proxyID, ProxyName: proxyName,
			Platform: runtimeAccount.Platform, AccountID: runtimeAccount.ID, AccountName: runtimeAccount.Name,
			Kind: "request_error", Stage: diagnostic.Stage, Message: message, Detail: string(detail),
		}
		if response != nil {
			event.UpstreamStatusCode = response.StatusCode
			event.UpstreamRequestID = response.Header.Get("x-request-id")
		}
		appendOpsUpstreamError(c, event)
	}
	defer func() {
		count, class := 0, ""
		if result != nil {
			count = result.ImageCount
		}
		if imageErr != nil {
			class = "protocol_error"
			var failure *OpenAIImagesUpstreamError
			if errors.As(imageErr, &failure) {
				class = failure.Code
				if class == "" {
					class = failure.ErrorType
				}
			}
			if errors.Is(imageErr, context.Canceled) {
				class = "canceled"
			}
		}
		slog.InfoContext(ctx, "excel.images.completed", "protocol", OpenAIImageProtocolExcel, "endpoint", endpoint, "account_id", account.ID, "resource_account_id", parent.ID, "request_model", task.Model, "upstream_model", model, "image_count", count, "error_class", class, "error_stage", diagnostic.Stage, "target_type", diagnostic.TargetType, "error_cause", diagnostic.Cause)
	}()
	req, finishRequest, err := progress.traceGeneration(req, timing)
	if err != nil {
		return nil, err
	}
	req = req.WithContext(WithHTTPUpstreamRedirectsDisabled(req.Context()))
	rememberAccountTestDiagnosticProxy(req, proxy)
	resp, err := observeAccountTestExchange(req, func() (*http.Response, error) {
		return captureExcelDashboardHTTP(s.httpUpstream, req, "initial", func(req *http.Request) (*http.Response, error) {
			return s.httpUpstream.Do(req, proxy, parent.ID, parent.Concurrency)
		})
	})
	progressErr := finishRequest()
	if err != nil {
		// Submission may already have executed. Rules only cool down this route;
		// they must never make this non-idempotent request replayable.
		if s.rateLimitService != nil && ctx.Err() == nil && !errors.Is(err, context.Canceled) {
			stateCtx, done := openAIAccountStateContext(ctx)
			s.rateLimitService.HandleTempUnschedulable(stateCtx, runtimeAccount, 0, []byte(sanitizeUpstreamErrorMessage(err.Error())), model)
			done()
		}
		recordIOError("request_send", "Excel image transport failed", err, resp)
		if errors.Is(err, context.Canceled) {
			return nil, context.Canceled
		}
		if errors.Is(err, context.DeadlineExceeded) || requestCtx.Err() == context.DeadlineExceeded {
			return nil, &OpenAIImagesUpstreamError{StatusCode: http.StatusGatewayTimeout, ErrorType: "upstream_error", Code: "upstream_timeout", Message: "Excel image request timed out; execution status is unknown"}
		}
		return nil, &OpenAIImagesUpstreamError{StatusCode: http.StatusBadGateway, ErrorType: "upstream_error", Code: "transport_error", Message: "Excel image transport failed; execution status is unknown"}
	}
	if resp == nil || resp.Body == nil {
		return nil, newOpenAIImageImagesInvalidResponseError("Excel image response is empty")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		failure := s.readUpstreamErrorBody(resp)
		failure = s.redactAgentIdentitySensitiveBody(ctx, runtimeAccount, failure)
		shouldDisable, localRuleMatched := false, false
		if s.rateLimitService != nil {
			stateCtx, done := openAIAccountStateContext(ctx)
			shouldDisable, localRuleMatched = s.rateLimitService.handleExcelUpstreamErrorPolicy(stateCtx, runtimeAccount, parent, resp.StatusCode, resp.Header, failure, model)
			done()
		}
		upstreamErr := openAIImagesUpstreamErrorFromHTTP(resp.StatusCode, resp.Header, failure)
		upstreamErr.Message = sanitizeExcelHTTPErrorText(upstreamErr.Message)
		markExcelImageSafetyViolation(upstreamErr, resp.StatusCode, failure)
		detail := ""
		if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
			limit := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
			if limit <= 0 {
				limit = 2048
			}
			// Only complete JSON can be safely structurally redacted before truncation.
			redacted := "Upstream error body is not complete valid JSON; original contents cannot be safely retained"
			if json.Valid(failure) {
				redacted, _ = sanitizeErrorBodyForStorage(string(failure), math.MaxInt)
			}
			detail = truncateString(redacted, limit)
		}
		setOpsUpstreamError(c, resp.StatusCode, upstreamErr.Message, detail)
		proxyID, proxyName := opsUpstreamProxyID(runtimeAccount), opsUpstreamProxyName(runtimeAccount)
		if proxy == "" {
			proxyID, proxyName = nil, opsProxyNameDirect
		}
		appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
			ProxyID: proxyID, ProxyName: proxyName,
			Platform: runtimeAccount.Platform, AccountID: runtimeAccount.ID, AccountName: runtimeAccount.Name,
			UpstreamStatusCode: resp.StatusCode, UpstreamRequestID: resp.Header.Get("x-request-id"),
			Kind: "http_error", Message: upstreamErr.Message, Detail: detail,
		})
		if progressErr != nil {
			return nil, progressErr
		}
		if requestCtx.Err() != nil {
			return nil, requestCtx.Err()
		}
		if localRuleMatched || (resp.StatusCode == http.StatusUnauthorized && shouldDisable) {
			// Shared authentication or an explicitly matched route rule has settled
			// the policy. Only its public image error crosses the scheduler boundary.
			return nil, &UpstreamFailoverError{
				Origin:                   GatewayFailureOriginUpstream,
				StatusCode:               resp.StatusCode,
				ResponseBody:             openAIImagesUpstreamErrorBody(upstreamErr),
				HideResponseBodyInError:  true,
				ResponseHeaders:          resp.Header.Clone(),
				UpstreamRequestID:        upstreamErr.UpstreamRequestID,
				SafeToFailoverAfterWrite: progress.Enabled() && !progress.writer.HasSemanticOutput() && !IsResponseCommitted(c),
				Cause:                    upstreamErr,
			}
		}
		return nil, upstreamErr
	}
	// Headers do not imply generation is complete: the upstream may still be
	// producing the body. Keep reading usage even if the progress write fails.
	if progressErr == nil {
		progressErr = progress.startStage("正在读取响应…")
	}
	bodyReader := &imageProgressBody{ReadCloser: resp.Body}
	responseBody, err := ReadUpstreamResponseBody(bodyReader, s.cfg, nil, nil)
	if progressErr == nil {
		progressErr = progress.finishReading(bodyReader)
	}
	if err != nil {
		recordIOError("response_body_read", "Excel image response read failed", err, resp)
		if errors.Is(err, context.Canceled) || requestCtx.Err() == context.Canceled {
			return nil, context.Canceled
		}
		if errors.Is(err, context.DeadlineExceeded) || requestCtx.Err() == context.DeadlineExceeded {
			return nil, &OpenAIImagesUpstreamError{StatusCode: http.StatusGatewayTimeout, ErrorType: "upstream_error", Code: "upstream_timeout", Message: "Excel image response timed out; execution status is unknown"}
		}
		return nil, newOpenAIImageImagesInvalidResponseError("Excel image response read failed")
	}
	if !gjson.ValidBytes(responseBody) {
		return nil, newOpenAIImageImagesInvalidResponseError("Excel image response is not JSON")
	}
	measured := gjson.GetBytes(responseBody, "usage")
	if err := validateExcelImageUsage(measured); err != nil {
		return nil, err
	}
	usage := excelImageMeasuredUsage(measured)
	presence := imageUsagePresence(measured)
	requestID := strings.TrimSpace(resp.Header.Get("x-request-id"))
	if requestID == "" {
		requestID = generateRequestID()
	}
	result = &OpenAIImageResult{Usage: usage, usagePresence: presence, Model: task.Model, UpstreamModel: model, BillingModel: model, UpstreamProtocol: OpenAIImageProtocolExcel, UpstreamEndpoint: endpoint, RequestID: requestID, ResponseHeaders: resp.Header.Clone(), ImageSize: task.SizeTier, ImageInputSize: task.imageInputSize(), imageInputSizeCaptured: true, ResponsesFinalUsageCaptured: presence.input && presence.output}
	result.ReasoningEffort = optionalTrimmedStringPtr(task.Quality)
	timing.applyToResult(result)
	result.measuredImageUsage = &usage
	if task.excelInputMediaCounts != nil {
		result.ImageInputCount, result.FileInputCount = task.excelInputMediaCounts[0], task.excelInputMediaCounts[1]
	}
	protocolFailure := func(err error) (*OpenAIImageResult, error) {
		result.UpstreamError = true
		// Trusted image tokens remain billable even when a count fallback is configured.
		// A count-priced failure without valid images cannot be charged as a request.
		result.BillableFailure = (imageTokenBilling && hasTrustedImageTokenUsage(openAIImageResultToForwardResult(task, result))) ||
			(result.ResponsesFinalUsageCaptured && !s.excelImagesHaveLegacyCountPricing(ctx, model, apiKey))
		return result, err
	}
	images, _, _, err := parseOpenAIImageImagesJSONBody(responseBody, task)
	if err != nil {
		markExcelImageSafetyViolation(err, resp.StatusCode, responseBody)
		return protocolFailure(err)
	}
	if len(images) != len(gjson.GetBytes(responseBody, "data").Array()) {
		return protocolFailure(newOpenAIImageImagesInvalidResponseError("Excel image response contains invalid images"))
	}
	outputSizes := make([]string, 0, len(images))
	for i, artifact := range images {
		if strings.ContainsAny(artifact.B64JSON, "\r\n\t ") {
			return protocolFailure(newOpenAIImageImagesInvalidResponseError("Excel image response contains invalid base64 data"))
		}
		data, err := base64.StdEncoding.Strict().DecodeString(artifact.B64JSON)
		if err != nil || len(data) == 0 || http.DetectContentType(data) != "image/png" {
			return protocolFailure(newOpenAIImageImagesInvalidResponseError("Excel image response contains invalid PNG data"))
		}
		dimensions, err := validateExcelImageBytes(data)
		if err != nil {
			return protocolFailure(newOpenAIImageImagesInvalidResponseError("Excel image response contains invalid PNG data"))
		}
		// Never materialize an upstream URL in preference to verified inline bytes.
		images[i].URL, images[i].PublicURL = "", ""
		images[i].Width, images[i].Height = dimensions.Width, dimensions.Height
		images[i].MIMEType, images[i].OutputFormat = "image/png", "png"
		outputSizes = append(outputSizes, fmt.Sprintf("%dx%d", dimensions.Width, dimensions.Height))
	}
	result.Images, result.ImageCount = images, len(images)
	result.ImageOutputSizes = outputSizes
	// Conversion is local and happens after measuring the generated artifacts.
	// Its failure must retain upstream usage and never trigger another generation.
	for i := range result.Images {
		if outputFormat == "png" {
			continue
		}
		data, _ := base64.StdEncoding.Strict().DecodeString(result.Images[i].B64JSON)
		converted, err := transcodeExcelImagePNG(data, outputFormat, outputCompression)
		if err != nil {
			result.UpstreamError = true
			result.BillableFailure = result.ResponsesFinalUsageCaptured || s.excelImagesHaveCountPricing(ctx, model, apiKey, forceImageCount)
			return result, newOpenAIImageImagesInvalidResponseError("Excel image output conversion failed")
		}
		result.Images[i].B64JSON = base64.StdEncoding.EncodeToString(converted)
		result.Images[i].OutputFormat = outputFormat
		result.Images[i].MIMEType = "image/" + outputFormat
	}
	if !result.ResponsesFinalUsageCaptured && !s.excelImagesHaveCountPricing(ctx, model, apiKey, forceImageCount) {
		// Keep observed artifacts for diagnostics but do not settle unmeasured tokens.
		result.UpstreamError = true
		return result, newOpenAIImageImagesInvalidResponseError("Excel image response has no settleable measured usage for token pricing")
	}
	if progressErr == nil {
		progressErr = progress.Completed()
	}
	if progressErr != nil {
		result.ClientDisconnected = true
		return result, progressErr
	}
	return result, nil
}

// markExcelImageSafetyViolation only annotates parsed Excel error messages for
// final client serialization; upstream error fields retain their original values.
func markExcelImageSafetyViolation(err error, statusCode int, body []byte) {
	var upstreamErr *OpenAIImagesUpstreamError
	if !errors.As(err, &upstreamErr) || upstreamErr == nil ||
		!strings.Contains(strings.ToLower(upstreamErr.Message), "safety_violations") {
		return
	}
	root := gjson.ParseBytes(body)
	message := root.Get("error.message")
	if statusCode >= 200 && statusCode < 300 {
		if !root.Get("error").IsObject() {
			message = root.Get("data.0.error.message")
		}
	} else if strings.TrimSpace(message.String()) != "" {
		if message.Type == gjson.String {
			inner := strings.TrimSpace(message.Str)
			if strings.HasPrefix(inner, "{") {
				if nested := gjson.Get(inner, "error.message"); strings.TrimSpace(nested.String()) != "" {
					message = nested
				}
			}
		}
	} else {
		message = root.Get("detail")
		if strings.TrimSpace(message.String()) == "" {
			message = root.Get("message")
		}
	}
	// Shared parsing stringifies structured values. Only a real message string
	// may trigger this mapping, never a prompt embedded in an error object.
	if message.Type != gjson.String {
		return
	}
	upstreamErr.ExcelSafetyViolation = true
}

// Only copy measured counters. Generic Responses parsing infers missing splits.
// transcodeExcelImagePNG uses the existing image codecs. JPEG has no alpha, so
// composite on white rather than turning transparent pixels black.
func transcodeExcelImagePNG(data []byte, format string, compression *int) ([]byte, error) {
	if format == "png" {
		return data, nil
	}
	decoded, sourceFormat, err := image.Decode(bytes.NewReader(data))
	if err != nil || sourceFormat != "png" {
		return nil, fmt.Errorf("invalid PNG for image output conversion")
	}
	quality := 100
	if compression != nil {
		quality = *compression
	}
	var output bytes.Buffer
	switch format {
	case "jpeg":
		canvas := image.NewRGBA(decoded.Bounds())
		draw.Draw(canvas, canvas.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
		draw.Draw(canvas, canvas.Bounds(), decoded, decoded.Bounds().Min, draw.Over)
		err = jpeg.Encode(&output, canvas, &jpeg.Options{Quality: max(quality, 1)})
	case "webp":
		err = webp.Encode(&output, decoded, &webp.EncoderOptions{Quality: float32(quality)})
	default:
		return nil, fmt.Errorf("unsupported image output conversion")
	}
	if err != nil {
		return nil, err
	}
	return output.Bytes(), nil
}

func excelImageMeasuredUsage(value gjson.Result) OpenAIUsage {
	return OpenAIUsage{
		InputTokens: int(value.Get("input_tokens").Int()), OutputTokens: int(value.Get("output_tokens").Int()),
		TextInputTokens: int(value.Get("input_tokens_details.text_tokens").Int()), ImageInputTokens: int(value.Get("input_tokens_details.image_tokens").Int()),
		TextOutputTokens: int(value.Get("output_tokens_details.text_tokens").Int()), ImageOutputTokens: int(value.Get("output_tokens_details.image_tokens").Int()),
		CacheReadInputTokens:     int(value.Get("input_tokens_details.cached_tokens").Int()),
		CacheCreationInputTokens: int(value.Get("input_tokens_details.cache_write_tokens").Int()),
		ImageCacheReadTokens:     int(value.Get("input_tokens_details.cached_tokens_details.image_tokens").Int()),
	}
}

func validateExcelImageUsage(value gjson.Result) error {
	if !value.Exists() || value.Type == gjson.Null {
		return nil
	}
	if !value.IsObject() {
		return newOpenAIImageImagesInvalidResponseError("Excel image usage is not an object")
	}
	for _, path := range []string{"input_tokens_details", "output_tokens_details", "input_tokens_details.cached_tokens_details"} {
		if detail := value.Get(path); detail.Exists() && !detail.IsObject() {
			return newOpenAIImageImagesInvalidResponseError("Excel image usage contains invalid token details")
		}
	}
	for _, path := range []string{"input_tokens_details.cache_write_tokens", "input_tokens_details.cached_tokens_details.image_tokens", "input_tokens", "output_tokens", "total_tokens", "input_tokens_details.text_tokens", "input_tokens_details.image_tokens", "input_tokens_details.cached_tokens", "output_tokens_details.image_tokens", "output_tokens_details.text_tokens"} {
		counter := value.Get(path)
		if !counter.Exists() {
			continue
		}
		n, err := strconv.ParseInt(counter.Raw, 10, 64)
		if counter.Type != gjson.Number || err != nil || n < 0 || uint64(n) > uint64(^uint(0)>>1) {
			return newOpenAIImageImagesInvalidResponseError("Excel image usage contains an invalid counter")
		}
	}
	imageCache := value.Get("input_tokens_details.cached_tokens_details.image_tokens")
	if imageCache.Int() > 0 && (!value.Get("input_tokens_details.cached_tokens").Exists() || !value.Get("input_tokens_details.image_tokens").Exists()) {
		return newOpenAIImageImagesInvalidResponseError("Excel image cache usage lacks parent counters")
	}
	// Only compare supplied counters; absent details are never inferred.
	for _, relation := range []struct {
		parent   string
		children []string
	}{
		{"input_tokens", []string{"input_tokens_details.text_tokens", "input_tokens_details.image_tokens"}},
		{"output_tokens", []string{"output_tokens_details.text_tokens", "output_tokens_details.image_tokens"}},
		{"input_tokens", []string{"input_tokens_details.cached_tokens", "input_tokens_details.cache_write_tokens"}},
		{"input_tokens_details.cached_tokens", []string{"input_tokens_details.cached_tokens_details.image_tokens"}},
		{"input_tokens_details.image_tokens", []string{"input_tokens_details.cached_tokens_details.image_tokens"}},
		{"input_tokens", []string{"input_tokens_details.cached_tokens_details.image_tokens"}},
		{"total_tokens", []string{"input_tokens", "output_tokens"}},
	} {
		parent := value.Get(relation.parent)
		if !parent.Exists() {
			continue
		}
		remaining := parent.Int()
		for _, path := range relation.children {
			if child := value.Get(path); child.Exists() {
				if child.Int() > remaining {
					return newOpenAIImageImagesInvalidResponseError("Excel image usage contains inconsistent token totals")
				}
				remaining -= child.Int()
			}
		}
	}
	return nil
}

func (s *OpenAIGatewayService) calculateExcelImageCountCost(ctx context.Context, model string, key *APIKey, count int, size string, multiplier float64, forceImageCount ...bool) (cost *CostBreakdown, err error) {
	defer func() {
		if cost != nil {
			cost.BillingMode = string(BillingModeImage)
			cost.ImageOutputCost = 0 // Count prices are not image-token charges.
		}
	}()
	resolved := s.resolveOpenAIChannelPricing(ctx, model, key)
	tier := NormalizeImageBillingTierOrDefault(size)
	groupCount := resolved != nil && resolved.Source == PricingSourceGroup && (resolved.Mode == BillingModeImage || resolved.Mode == BillingModePerRequest)
	forceCount := len(forceImageCount) > 0 && forceImageCount[0]
	if !groupCount && apiKeyHasConfiguredImagePrice(key, tier) && (resolved == nil || resolved.Mode != BillingModeToken || key.Group.IsImageTokenBillingEnabled() || forceCount) {
		return s.billingService.CalculateImageCost(model, tier, count, imagePriceConfigFromAPIKey(key), multiplier), nil
	}
	if key != nil && key.Group.IsImageTokenBillingEnabled() && (resolved == nil || (resolved.Mode != BillingModeImage && resolved.Mode != BillingModePerRequest)) {
		return s.billingService.CalculateImageCost(model, tier, count, imagePriceConfigFromAPIKey(key), multiplier), nil
	}
	if resolved == nil || key == nil || key.Group == nil || (resolved.Mode != BillingModeImage && resolved.Mode != BillingModePerRequest) {
		return nil, fmt.Errorf("Excel image count pricing is unavailable")
	}
	tierLabel := NormalizeImageBillingTierOrDefault(size)
	var price *float64
	for _, tier := range resolved.RequestTiers {
		if tier.TierLabel == tierLabel && tier.PerRequestPrice != nil {
			price = tier.PerRequestPrice
			break
		}
	}
	if price == nil && resolved.channelPricing != nil {
		price = resolved.channelPricing.PerRequestPrice
	}
	if price == nil || *price < 0 {
		return nil, fmt.Errorf("Excel image count price is not configured for %s", tierLabel)
	}
	// Pin the matched price so an explicitly free tier cannot fall through.
	priced := *resolved
	priced.Mode = BillingModeImage
	priced.RequestTiers = nil
	priced.DefaultPerRequestPrice = *price
	gid := key.Group.ID
	return s.billingService.CalculateCostUnified(CostInput{Ctx: ctx, Model: model, GroupID: &gid, Group: key.Group, RequestCount: count, RateMultiplier: multiplier, Resolver: s.resolver, Resolved: &priced})
}

func (s *OpenAIGatewayService) excelImagesHaveLegacyCountPricing(ctx context.Context, model string, apiKey *APIKey) bool {
	resolved := s.resolveOpenAIChannelPricing(ctx, model, apiKey)
	if resolved != nil {
		return resolved.Mode == BillingModeImage || resolved.Mode == BillingModePerRequest
	}
	for _, tier := range []string{ImageBillingSize1K, ImageBillingSize2K, ImageBillingSize4K} {
		if apiKeyHasConfiguredImagePrice(apiKey, tier) {
			return true
		}
	}
	return false
}

func (s *OpenAIGatewayService) excelImagesHaveCountPricing(ctx context.Context, model string, apiKey *APIKey, forceImageCount ...bool) bool {
	if apiKey != nil && apiKey.Group.IsImageTokenBillingEnabled() {
		return true
	}
	if len(forceImageCount) > 0 && forceImageCount[0] {
		for _, tier := range []string{ImageBillingSize1K, ImageBillingSize2K, ImageBillingSize4K} {
			if apiKeyHasConfiguredImagePrice(apiKey, tier) {
				return true
			}
		}
	}
	return s.excelImagesHaveLegacyCountPricing(ctx, model, apiKey)
}
