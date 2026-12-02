package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func (s *OpenAIGatewayService) ForwardOpenAIImageToImages(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	task *OpenAIImageTask,
	channelMappedModel string,
) (imageResult *OpenAIImageResult, imageErr error) {
	if task == nil {
		return nil, fmt.Errorf("openai image task is required")
	}
	if c == nil || c.Request == nil {
		return nil, fmt.Errorf("openai image upstream request context is required")
	}
	if err := validateOpenAIImageImagesUpstreamAccount(account); err != nil {
		return nil, err
	}
	if ctx == nil {
		return nil, fmt.Errorf("openai image upstream context is required")
	}
	if s == nil || s.httpUpstream == nil {
		return nil, fmt.Errorf("images image upstream transport is not configured")
	}

	if err := validateOpenAIImageTaskReferenceByteLimits(task); err != nil {
		return nil, err
	}
	inputSize := task.imageInputSize()
	task.normalize()
	requestModel := resolveOpenAIImageImagesRequestModel(task, channelMappedModel)
	if err := validateOpenAIImagesModel(requestModel); err != nil && !openAIImageTaskHasNativeModelIntent(task) {
		// A client alias is valid when the selected account maps it to an image
		// model. Keep the alias until the single upstream mapping below.
		if mappedErr := validateOpenAIImagesModel(resolveOpenAIImageNativeAPIUpstreamModel(account, requestModel)); mappedErr != nil {
			return nil, err
		}
	}
	responseModel := strings.TrimSpace(task.Model)
	if responseModel == "" {
		responseModel = requestModel
	}
	upstreamModel := resolveOpenAIImageNativeAPIUpstreamModel(account, requestModel)
	if strings.TrimSpace(upstreamModel) == "" {
		return nil, fmt.Errorf("images endpoint requires an upstream model")
	}
	prepared, prepareErr := PrepareOpenAIImageTaskQualityForUpstream(task, upstreamModel, OpenAIImageProtocolImages)
	if prepareErr != nil {
		return nil, prepareErr
	}
	task = prepared
	parsed := task.ToImagesRequest()
	if strings.TrimSpace(parsed.Endpoint) == "" {
		parsed.Endpoint = normalizeOpenAIImagesEndpointPath(c.Request.URL.Path)
	}
	if strings.TrimSpace(parsed.ContentType) == "" {
		parsed.ContentType = strings.TrimSpace(c.Request.Header.Get("Content-Type"))
	}

	var progress *imageProgressReporter
	if task.Downstream == OpenAIImageProtocolResponses && task.Stream {
		progress = OpenAIResponsesImageProgressWriterFromContext(ctx).imagesProgressReporter()
	}
	defer func() {
		if imageErr != nil && ctx.Err() == nil {
			_ = progress.StageFailed(false, imageErr)
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := progress.BuildingRequest(); err != nil {
		return nil, err
	}
	if progress.Enabled() && openAIImageTaskHasFileReference(task) {
		if err := progress.startStage("正在处理参考文件…"); err != nil {
			return nil, err
		}
	}

	var forwardBody []byte
	var forwardContentType string
	var err error
	if account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilitySeedream) {
		var options []openAITextRenderBodyOptions
		if account.IsOpenAIImagesEditsTextAsImageEnabled() {
			options = append(options, openAITextRenderBodyOptions{Context: ctx, MaxBytes: s.openAITextRequestLimit()})
		}
		forwardBody, forwardContentType, err = buildSeedreamImagesBody(task, parsed, upstreamModel, options...)
		if err != nil {
			var textErr *OpenAIImagesTextRenderError
			if errors.As(err, &textErr) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return nil, err
			}
			return nil, &OpenAIImagesUpstreamError{StatusCode: http.StatusBadRequest, ErrorType: "invalid_request_error", Code: "invalid_seedream_request", Message: err.Error()}
		}
		parsed.Endpoint = openAIImagesGenerationsEndpoint
	} else {
		forwardBody, forwardContentType, err = s.buildOpenAIImageImagesUpstreamBody(ctx, task, parsed, upstreamModel, account.IsOpenAIImagesEditsTextAsImageEnabled())
	}
	if err != nil {
		return nil, err
	}
	upstreamEndpoint := strings.TrimSpace(parsed.Endpoint)
	SetActualOpenAIUpstreamEndpoint(c, upstreamEndpoint)
	notifyOpenAIImageRoute(ctx, upstreamEndpoint, 0)

	token, _, err := s.GetAccessToken(ctx, account)
	if err != nil {
		return nil, err
	}
	upstreamReq, err := s.buildOpenAIImagesRequest(ctx, c, account, forwardBody, forwardContentType, token, parsed.Endpoint)
	if err != nil {
		return nil, err
	}

	proxyURL, err := ResolveAccountProxyURL(ctx, s.proxyResolver, account, upstreamReq.URL.String())
	if err != nil {
		return nil, fmt.Errorf("resolve proxy: %w", err)
	}

	upstreamReq, finishRequest, err := progress.traceGeneration(upstreamReq)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	startTime := time.Now()
	upstreamReq, seedreamTiming := traceSeedreamAttempt(upstreamReq, account, startTime)
	resp, err := s.doOpenAIHTTPUpstream(upstreamReq, proxyURL, account)
	progressErr := finishRequest()
	SetOpsLatencyMs(c, OpsUpstreamLatencyMsKey, time.Since(startTime).Milliseconds())
	if err != nil {
		transportErr := s.handleOpenAIUpstreamTransportError(ctx, c, account, err, false)
		var failoverErr *UpstreamFailoverError
		if progress != nil && errors.As(transportErr, &failoverErr) {
			// Only preserve failovers already approved by the transport classifier.
			s.decorateOpenAIResponsesImagesFallbackFailoverError(failoverErr, task, nil, upstreamEndpoint)
		}
		return nil, transportErr
	}
	if resp == nil {
		return nil, fmt.Errorf("upstream request failed: empty response")
	}
	firstByteTracker := trackResponseFirstByte(resp, startTime)
	defer func() {
		firstByteTracker.applyImageTiming(imageResult)
		seedreamTiming.applyImageTiming(imageResult)
	}()
	if resp.StatusCode >= http.StatusBadRequest {
		respBody := s.readUpstreamErrorBody(resp)
		_ = resp.Body.Close()
		upstreamMsg := sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(respBody)))
		if s.shouldFailoverOpenAIUpstreamResponse(account, resp.StatusCode, upstreamMsg, respBody) {
			failoverErr := s.newOpenAIImagesUpstreamFailoverError(
				ctx,
				account,
				resp.StatusCode,
				resp.Header,
				respBody,
				upstreamModel,
				ShouldRetryFailoverOnSameAccount(account, resp.StatusCode),
			)
			s.decorateOpenAIResponsesImagesFallbackFailoverError(failoverErr, task, resp.Header, upstreamEndpoint)
			return nil, failoverErr
		}
		upstreamErr := openAIImagesUpstreamErrorFromHTTP(resp.StatusCode, resp.Header, respBody)
		if IsOpenAIImagesSafetyRefusal(upstreamErr) ||
			(!task.Stream && task.Downstream == OpenAIImageProtocolImages && c.GetHeader("X-Codex-Image-Turn-Id") != "") {
			return nil, upstreamErr
		}
		resp.Body = io.NopCloser(bytes.NewReader(respBody))
		return nil, closeOpenAIImageImagesUpstreamError(resp)
	}
	defer func() { _ = resp.Body.Close() }()
	bodyReader := &imageProgressBody{ReadCloser: resp.Body}
	resp.Body = bodyReader
	if task.imagePostProcessor != nil && task.imagePostProcessor.preview != nil {
		resp.Body = &openAIImagePreviewReader{ReadCloser: resp.Body, emitter: task.imagePostProcessor.preview}
	}

	// Response headers do not imply generation is complete. Read the response
	// and its usage even if the downstream disconnected.
	if progressErr == nil {
		progressErr = progress.startStage("正在读取响应…")
	}
	var usagePresence openAIImageUsagePresence
	var createdAt int64
	images, usage, firstTokenMs, imageCount, err := s.parseOpenAIImageImagesUpstreamResponse(resp, task, startTime, &createdAt, &usagePresence)
	if progressErr == nil {
		progressErr = progress.finishReading(bodyReader)
	}
	if len(images) == 0 && progressErr != nil {
		return nil, progressErr
	}
	if err != nil && len(images) == 0 {
		return nil, s.classifyOpenAIResponsesImagesFallbackSemanticError(
			ctx,
			c,
			account,
			task,
			resp.Header,
			upstreamEndpoint,
			upstreamModel,
			err,
		)
	}
	if len(images) == 0 {
		return nil, s.classifyOpenAIResponsesImagesFallbackSemanticError(
			ctx,
			c,
			account,
			task,
			resp.Header,
			upstreamEndpoint,
			upstreamModel,
			newOpenAIImageImagesNoOutputError(),
		)
	}
	if imageCount <= 0 {
		imageCount = len(images)
	}

	outputSizes := make([]string, 0, len(images))
	for _, image := range images {
		outputSizes = append(outputSizes, image.outputSize)
	}
	imageInputCount, fileInputCount := parsed.InputMediaCounts()
	if err == nil && progressErr == nil {
		progressErr = progress.Completed()
	}
	if err == nil {
		err = progressErr
	}
	return &OpenAIImageResult{
		ClientDisconnected:     progressErr != nil,
		Images:                 images,
		CreatedAt:              createdAt,
		RequestID:              strings.TrimSpace(resp.Header.Get("x-request-id")),
		Usage:                  usage,
		usagePresence:          usagePresence,
		Model:                  responseModel,
		UpstreamModel:          upstreamModel,
		UpstreamProtocol:       OpenAIImageProtocolImages,
		UpstreamEndpoint:       strings.TrimSpace(parsed.Endpoint),
		ResponseHeaders:        cloneHTTPHeader(resp.Header),
		Duration:               time.Since(startTime),
		FirstTokenMs:           cloneOpenAIImageIntPtr(firstTokenMs),
		FirstByteMs:            cloneOpenAIImageIntPtr(firstByteTracker.Value()),
		ImageCount:             imageCount,
		ImageInputCount:        imageInputCount,
		FileInputCount:         fileInputCount,
		ImageSize:              strings.TrimSpace(parsed.SizeTier),
		ImageInputSize:         inputSize,
		imageInputSizeCaptured: true,
		ImageOutputSizes:       outputSizes,
		ReasoningEffort:        optionalTrimmedStringPtr(task.Quality),
	}, err
}

func newOpenAIImageImagesNoOutputError() *OpenAIImagesUpstreamError {
	return &OpenAIImagesUpstreamError{
		StatusCode: http.StatusBadGateway,
		ErrorType:  "api_error",
		Code:       "no_image_output",
		Message:    "Upstream did not return final image output",
	}
}

func newOpenAIImageImagesInvalidResponseError(message string) *OpenAIImagesUpstreamError {
	message = strings.TrimSpace(message)
	if message == "" {
		message = "Upstream returned an invalid image response"
	}
	return &OpenAIImagesUpstreamError{
		StatusCode: http.StatusBadGateway,
		ErrorType:  "api_error",
		Code:       "invalid_image_response",
		Message:    message,
	}
}

func (s *OpenAIGatewayService) classifyOpenAIResponsesImagesFallbackSemanticError(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	task *OpenAIImageTask,
	header http.Header,
	upstreamEndpoint string,
	upstreamModel string,
	err error,
) error {
	if err == nil || task == nil || task.Downstream != OpenAIImageProtocolResponses {
		return err
	}
	var upstreamErr *OpenAIImagesUpstreamError
	if !errors.As(err, &upstreamErr) || upstreamErr == nil {
		return err
	}
	if upstreamErr.StatusCode < http.StatusBadRequest {
		upstreamErr.StatusCode = http.StatusBadGateway
	}
	upstreamErr.ResponseHeaders = cloneHTTPHeader(header)
	upstreamErr.UpstreamEndpoint = strings.TrimSpace(upstreamEndpoint)
	if strings.TrimSpace(upstreamErr.UpstreamRequestID) == "" {
		upstreamErr.UpstreamRequestID = strings.TrimSpace(header.Get("x-request-id"))
	}
	if requestID := strings.TrimSpace(upstreamErr.UpstreamRequestID); requestID != "" && strings.TrimSpace(upstreamErr.ResponseHeaders.Get("x-request-id")) == "" {
		upstreamErr.ResponseHeaders.Set("x-request-id", requestID)
	}

	body := openAIImagesUpstreamErrorBody(upstreamErr)
	if !s.shouldFailoverOpenAIImagesSSEUpstreamError(account, upstreamErr) {
		setOpsUpstreamError(c, upstreamErr.StatusCode, upstreamErr.clientMessage(), "")
		return upstreamErr
	}

	setOpsUpstreamError(c, upstreamErr.StatusCode, upstreamErr.clientMessage(), "")
	if c != nil && account != nil {
		appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
			Platform:           account.Platform,
			AccountID:          account.ID,
			AccountName:        account.Name,
			UpstreamStatusCode: upstreamErr.StatusCode,
			UpstreamRequestID:  upstreamErr.UpstreamRequestID,
			UpstreamURL:        safeUpstreamURL(upstreamEndpoint),
			Kind:               "failover",
			Message:            upstreamErr.clientMessage(),
		})
	}
	failoverErr := s.newOpenAIImagesUpstreamFailoverError(
		ctx,
		account,
		upstreamErr.StatusCode,
		upstreamErr.ResponseHeaders,
		body,
		upstreamModel,
		ShouldRetryFailoverOnSameAccount(account, upstreamErr.StatusCode),
	)
	failoverErr.Cause = upstreamErr
	s.decorateOpenAIResponsesImagesFallbackFailoverError(failoverErr, task, upstreamErr.ResponseHeaders, upstreamEndpoint)
	failoverErr.UpstreamRequestID = strings.TrimSpace(upstreamErr.UpstreamRequestID)
	return failoverErr
}

func (s *OpenAIGatewayService) decorateOpenAIResponsesImagesFallbackFailoverError(
	failoverErr *UpstreamFailoverError,
	task *OpenAIImageTask,
	header http.Header,
	upstreamEndpoint string,
) {
	if failoverErr == nil || task == nil || task.Downstream != OpenAIImageProtocolResponses {
		return
	}
	failoverErr.SafeToFailoverAfterWrite = true
	failoverErr.UpstreamEndpoint = strings.TrimSpace(upstreamEndpoint)
	if strings.TrimSpace(failoverErr.UpstreamRequestID) == "" {
		failoverErr.UpstreamRequestID = strings.TrimSpace(header.Get("x-request-id"))
	}
}

func validateOpenAIImageImagesUpstreamAccount(account *Account) error {
	const unsupportedAccountError = "images image upstream requires an openai api key account"

	if account == nil || !account.IsOpenAI() {
		return fmt.Errorf(unsupportedAccountError)
	}
	if account.IsOpenAIApiKey() {
		return nil
	}
	if account.IsOpenAIOAuth() {
		return fmt.Errorf("images image upstream does not support openai oauth accounts")
	}
	return fmt.Errorf(unsupportedAccountError)
}

func resolveOpenAIImageImagesRequestModel(task *OpenAIImageTask, channelMappedModel string) string {
	if mapped := strings.TrimSpace(channelMappedModel); mapped != "" && (IsOpenAIImageGenerationModel(mapped) || (task != nil && isOpenAIImageAnimatedOrVectorFormat(task.OutputFormat) && openAIImageTaskHasNativeModelIntent(task))) {
		return mapped
	}
	if task != nil {
		return resolveOpenAIImageTaskRequestModel(task)
	}
	return ""
}

func resolveOpenAIImageNativeAPIUpstreamModel(account *Account, requestModel string) string {
	requestModel = strings.TrimSpace(requestModel)
	if account == nil {
		return requestModel
	}
	mappedModel, matched := account.ResolveMappedModel(requestModel)
	mappedModel = strings.TrimSpace(mappedModel)
	if matched && mappedModel != "" {
		return mappedModel
	}
	return requestModel
}

func resolveOpenAIImageAPIUpstreamModel(account *Account, requestModel string) string {
	requestModel = strings.TrimSpace(requestModel)
	if account == nil {
		return requestModel
	}
	mappedModel, matched := account.ResolveMappedModel(requestModel)
	mappedModel = strings.TrimSpace(mappedModel)
	if matched && IsOpenAIImageGenerationModel(mappedModel) {
		return mappedModel
	}
	return requestModel
}

func (s *OpenAIGatewayService) buildOpenAIImageImagesUpstreamBody(ctx context.Context, task *OpenAIImageTask, parsed *OpenAIImagesRequest, upstreamModel string, textAsImage ...bool) ([]byte, string, error) {
	body, contentType, err := s.buildOpenAIImageImagesUpstreamBodyWithReferences(ctx, task, parsed, upstreamModel, textAsImage...)
	if err != nil {
		return nil, "", err
	}
	return rewriteOpenAIImageUpstreamPartialBudget(task, body, contentType, false)
}

func (s *OpenAIGatewayService) buildOpenAIImageImagesUpstreamBodyWithReferences(ctx context.Context, task *OpenAIImageTask, parsed *OpenAIImagesRequest, upstreamModel string, textAsImage ...bool) ([]byte, string, error) {
	if parsed == nil {
		return nil, "", fmt.Errorf("images request is required")
	}
	if task != nil && (task.Downstream == OpenAIImageProtocolResponses || task.Downstream == OpenAIImageProtocolChatCompletions) {
		return s.buildOpenAIResponsesImagesBridgeBody(ctx, task, parsed, upstreamModel, textAsImage...)
	}
	referenceTask := &OpenAIImageTask{
		Prompt: parsed.Prompt, HasMask: parsed.HasMask,
		referenceInputs: parsed.referenceInputs, Uploads: parsed.Uploads,
		InputImageURLs: parsed.InputImageURLs, MaskUpload: parsed.MaskUpload, MaskImageURL: parsed.MaskImageURL,
	}
	if openAIImageTaskHasFileReference(referenceTask) {
		inputs, files, err := classifyOpenAIResponsesImagesReferences(referenceTask)
		if err != nil {
			return nil, "", err
		}
		if len(textAsImage) > 0 && textAsImage[0] && len(files) > 0 && openAIResponsesImagesReferenceImageCount(inputs) > 0 && parsed.IsEdits() && isOpenAITextMultipart(parsed.ContentType) {
			return s.buildOpenAINativeTextReferenceBody(ctx, parsed, upstreamModel)
		}
		if isOpenAITextMultipart(parsed.ContentType) && openAIResponsesImagesReferenceImageCount(inputs) > 0 {
			return buildOpenAIImagesBodyWithoutTextFiles(parsed, upstreamModel)
		}
		// Structured requests and text-only edits use the same validated bridge.
		// Its generation path intentionally ignores text instead of rendering it.
		return s.buildOpenAIResponsesImagesBridgeBody(ctx, referenceTask, parsed, upstreamModel, textAsImage...)
	}
	if len(parsed.Body) > 0 {
		return rewriteOpenAIImagesModel(parsed.Body, parsed.ContentType, upstreamModel)
	}
	return buildOpenAIImageImagesMinimalJSONBody(parsed, upstreamModel)
}

func (s *OpenAIGatewayService) buildOpenAIResponsesImagesBridgeBody(ctx context.Context, task *OpenAIImageTask, parsed *OpenAIImagesRequest, upstreamModel string, textAsImage ...bool) ([]byte, string, error) {
	capability, err := validateOpenAIResponsesToImagesFallbackTask(task)
	if err != nil {
		return nil, "", err
	}
	inputs, files, err := classifyOpenAIResponsesImagesReferences(task)
	if err != nil {
		return nil, "", err
	}
	// Use a local request and the canonical prompt on every attempt, so text
	// attachments are never appended twice and other routes retain their files.
	localCopy := *parsed
	local := &localCopy
	if IsGPTImageGenerationModel(upstreamModel) {
		local.ResponseFormat = ""
	} else if task.Downstream == OpenAIImageProtocolResponses && strings.TrimSpace(local.ResponseFormat) == "" {
		local.ResponseFormat = "b64_json"
	}
	local.Prompt = task.Prompt
	local.Body = nil
	local.InputImageURLs = nil
	local.Uploads = nil
	local.referenceInputs = inputs
	parsed.Endpoint = openAIImagesGenerationsEndpoint
	local.Endpoint = parsed.Endpoint
	if capability == OpenAIEndpointCapabilityImagesGenerations {
		local.ContentType = "application/json"
		return buildOpenAIImageImagesMinimalJSONBody(local, upstreamModel)
	}

	parsed.Endpoint = openAIImagesEditsEndpoint
	local.Endpoint = parsed.Endpoint
	uploads, err := s.decodeOpenAIReferenceInputsForRequest(ctx, local, inputs)
	if err != nil {
		return nil, "", err
	}
	if len(textAsImage) > 0 && textAsImage[0] && len(files) > 0 {
		originalImages := 0
		for _, upload := range uploads {
			if classifyOpenAIImagesMultipartReferenceField(upload.FieldName) != "mask" {
				originalImages++
			}
		}
		rendered, err := renderOpenAITextReferences(ctx, files, originalImages)
		if err != nil {
			return nil, "", err
		}
		local.Prompt = task.Prompt + "\n\n" + openAITextReferenceNote
		uploads = append(uploads, rendered...)
		budget := len(local.Prompt) + (len(uploads)+32)*1024
		for _, upload := range uploads {
			budget += len(upload.Data)
		}
		if err := checkOpenAITextRequestBudget(budget, s.openAITextRequestLimit()); err != nil {
			return nil, "", err
		}
		body, contentType, err := buildOpenAIResponsesImagesEditMultipartBody(local, uploads, upstreamModel, openAITextRenderBodyOptions{Context: ctx, MaxBytes: s.openAITextRequestLimit()})
		if err != nil {
			return nil, "", err
		}
		if err := checkOpenAITextRequestBudget(len(body), s.openAITextRequestLimit()); err != nil {
			return nil, "", err
		}
		return body, contentType, nil
	}
	return buildOpenAIResponsesImagesEditMultipartBody(local, uploads, upstreamModel)
}

func buildOpenAIResponsesImagesEditMultipartBody(parsed *OpenAIImagesRequest, uploads []OpenAIImagesUpload, upstreamModel string, textRenderOptions ...openAITextRenderBodyOptions) ([]byte, string, error) {
	if parsed == nil {
		return nil, "", fmt.Errorf("images request is required")
	}
	imageCount := 0
	maskCount := 0
	for _, upload := range uploads {
		switch classifyOpenAIImagesMultipartReferenceField(upload.FieldName) {
		case "image", "file":
			imageCount++
		case "mask":
			maskCount++
		}
	}
	if imageCount == 0 {
		return nil, "", fmt.Errorf("image input is required for /v1/images/edits fallback")
	}
	if maskCount > 1 {
		return nil, "", fmt.Errorf("at most one mask is supported")
	}

	var buffer bytes.Buffer
	var destination io.Writer = &buffer
	if len(textRenderOptions) > 0 {
		destination = &openAITextRequestWriter{ctx: textRenderOptions[0].Context, dst: &buffer, remaining: textRenderOptions[0].MaxBytes}
	}
	writer := multipart.NewWriter(destination)
	writeField := func(name string, value string) error {
		value = strings.TrimSpace(value)
		if value == "" {
			return nil
		}
		return writer.WriteField(name, value)
	}
	for _, field := range []struct {
		name  string
		value string
	}{
		{name: "model", value: upstreamModel},
		{name: "prompt", value: parsed.Prompt},
		{name: "size", value: parsed.Size},
		{name: "response_format", value: parsed.ResponseFormat},
		{name: "quality", value: parsed.Quality},
		{name: "background", value: parsed.Background},
		{name: "output_format", value: parsed.OutputFormat},
		{name: "moderation", value: parsed.Moderation},
		{name: "input_fidelity", value: parsed.InputFidelity},
		{name: "style", value: parsed.Style},
	} {
		if err := writeField(field.name, field.value); err != nil {
			return nil, "", fmt.Errorf("write images edit field %s: %w", field.name, err)
		}
	}
	if parsed.N > 0 {
		if err := writer.WriteField("n", strconv.Itoa(parsed.N)); err != nil {
			return nil, "", fmt.Errorf("write images edit field n: %w", err)
		}
	}
	if parsed.Stream {
		if err := writer.WriteField("stream", "true"); err != nil {
			return nil, "", fmt.Errorf("write images edit field stream: %w", err)
		}
	}
	if parsed.OutputCompression != nil {
		if err := writer.WriteField("output_compression", strconv.Itoa(*parsed.OutputCompression)); err != nil {
			return nil, "", fmt.Errorf("write images edit field output_compression: %w", err)
		}
	}
	if parsed.PartialImages != nil {
		if err := writer.WriteField("partial_images", strconv.Itoa(*parsed.PartialImages)); err != nil {
			return nil, "", fmt.Errorf("write images edit field partial_images: %w", err)
		}
	}
	for _, field := range []struct {
		name  string
		value *int
	}{
		{name: "frame_count", value: parsed.FrameCount},
		{name: "frame_duration_ms", value: parsed.FrameDurationMS},
	} {
		if field.value != nil {
			if err := writer.WriteField(field.name, strconv.Itoa(*field.value)); err != nil {
				return nil, "", fmt.Errorf("write images edit field %s: %w", field.name, err)
			}
		}
	}

	imageIndex := 0
	for _, upload := range uploads {
		kind := classifyOpenAIImagesMultipartReferenceField(upload.FieldName)
		if kind != "image" && kind != "file" && kind != "mask" {
			continue
		}
		fieldName := "mask"
		if kind == "image" || kind == "file" {
			imageIndex++
			fieldName = "image"
			if imageCount > 1 {
				fieldName = "image[]"
			}
		}
		fileName := strings.TrimSpace(upload.FileName)
		if fileName == "" {
			fileName = fmt.Sprintf("%s-%d.png", kind, max(imageIndex, 1))
		}
		header := make(textproto.MIMEHeader)
		header.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename=%q`, fieldName, fileName))
		contentType := strings.TrimSpace(upload.ContentType)
		if contentType == "" {
			contentType = http.DetectContentType(upload.Data)
		}
		header.Set("Content-Type", contentType)
		part, err := writer.CreatePart(header)
		if err != nil {
			return nil, "", fmt.Errorf("create images edit %s part: %w", kind, err)
		}
		if _, err := part.Write(upload.Data); err != nil {
			return nil, "", fmt.Errorf("write images edit %s part: %w", kind, err)
		}
	}
	if err := writer.Close(); err != nil {
		return nil, "", fmt.Errorf("finalize images edit multipart body: %w", err)
	}
	return buffer.Bytes(), writer.FormDataContentType(), nil
}

func buildOpenAIImageImagesMinimalJSONBody(parsed *OpenAIImagesRequest, upstreamModel string) ([]byte, string, error) {
	if parsed == nil {
		return nil, "", fmt.Errorf("images request is required")
	}
	if parsed.IsEdits() || len(parsed.InputImageURLs) > 0 || len(parsed.Uploads) > 0 || strings.TrimSpace(parsed.MaskImageURL) != "" || parsed.MaskUpload != nil || strings.TrimSpace(parsed.MarkupImageURL) != "" || parsed.MarkupUpload != nil || len(parsed.referenceInputs) > 0 {
		return nil, "", fmt.Errorf("original images request body is required for structured image requests")
	}
	if strings.TrimSpace(parsed.Prompt) == "" {
		return nil, "", fmt.Errorf("prompt is required")
	}
	body := []byte(`{}`)
	var err error

	if body, err = sjson.SetBytes(body, "model", strings.TrimSpace(upstreamModel)); err != nil {
		return nil, "", fmt.Errorf("build images request model: %w", err)
	}
	if prompt := strings.TrimSpace(parsed.Prompt); prompt != "" {
		if body, err = sjson.SetBytes(body, "prompt", prompt); err != nil {
			return nil, "", fmt.Errorf("build images request prompt: %w", err)
		}
	}
	if parsed.N > 0 {
		if body, err = sjson.SetBytes(body, "n", parsed.N); err != nil {
			return nil, "", fmt.Errorf("build images request n: %w", err)
		}
	}
	if size := strings.TrimSpace(parsed.Size); size != "" {
		if body, err = sjson.SetBytes(body, "size", size); err != nil {
			return nil, "", fmt.Errorf("build images request size: %w", err)
		}
	}
	if responseFormat := strings.TrimSpace(parsed.ResponseFormat); responseFormat != "" && !IsGPTImageGenerationModel(upstreamModel) {
		if body, err = sjson.SetBytes(body, "response_format", responseFormat); err != nil {
			return nil, "", fmt.Errorf("build images request response_format: %w", err)
		}
	}
	if parsed.Stream {
		if body, err = sjson.SetBytes(body, "stream", true); err != nil {
			return nil, "", fmt.Errorf("build images request stream: %w", err)
		}
	}
	for _, field := range []struct {
		path  string
		value string
	}{
		{path: "quality", value: parsed.Quality},
		{path: "complexity", value: parsed.Complexity},
		{path: "background", value: parsed.Background},
		{path: "output_format", value: parsed.OutputFormat},
		{path: "moderation", value: parsed.Moderation},
		{path: "input_fidelity", value: parsed.InputFidelity},
		{path: "style", value: parsed.Style},
	} {
		if value := strings.TrimSpace(field.value); value != "" {
			if body, err = sjson.SetBytes(body, field.path, value); err != nil {
				return nil, "", fmt.Errorf("build images request %s: %w", field.path, err)
			}
		}
	}
	if parsed.OutputCompression != nil {
		if body, err = sjson.SetBytes(body, "output_compression", *parsed.OutputCompression); err != nil {
			return nil, "", fmt.Errorf("build images request output_compression: %w", err)
		}
	}
	if parsed.PartialImages != nil {
		if body, err = sjson.SetBytes(body, "partial_images", *parsed.PartialImages); err != nil {
			return nil, "", fmt.Errorf("build images request partial_images: %w", err)
		}
	}
	for _, field := range []struct {
		path  string
		value *int
	}{
		{path: "frame_count", value: parsed.FrameCount},
		{path: "frame_duration_ms", value: parsed.FrameDurationMS},
	} {
		if field.value != nil {
			if body, err = sjson.SetBytes(body, field.path, *field.value); err != nil {
				return nil, "", fmt.Errorf("build images request %s: %w", field.path, err)
			}
		}
	}
	if parsed.SVG != nil {
		if body, err = sjson.SetBytes(body, "svg", parsed.SVG); err != nil {
			return nil, "", fmt.Errorf("build images request svg: %w", err)
		}
	}
	return body, "application/json", nil
}

func closeOpenAIImageImagesUpstreamError(resp *http.Response) error {
	if resp == nil {
		return fmt.Errorf("upstream request failed: empty response")
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	_ = resp.Body.Close()
	message := strings.TrimSpace(extractUpstreamErrorMessage(body))
	message = sanitizeUpstreamErrorMessage(message)
	if message == "" {
		message = strings.TrimSpace(string(bytes.TrimSpace(body)))
		message = sanitizeUpstreamErrorMessage(message)
	}
	if message == "" {
		message = http.StatusText(resp.StatusCode)
	}
	if message == "" {
		return fmt.Errorf("upstream returned status %d", resp.StatusCode)
	}
	return fmt.Errorf("upstream returned status %d: %s", resp.StatusCode, message)
}

func (s *OpenAIGatewayService) parseOpenAIImageImagesUpstreamResponse(
	resp *http.Response,
	task *OpenAIImageTask,
	startTime time.Time,
	createdAt *int64,
	presence ...*openAIImageUsagePresence,
) ([]OpenAIImageArtifact, OpenAIUsage, *int, int, error) {
	if resp == nil || resp.Body == nil {
		return nil, OpenAIUsage{}, nil, 0, fmt.Errorf("response body is nil")
	}
	if isEventStreamResponse(resp.Header) {
		body, firstTokenMs, readErr := readOpenAIImageResponsesSSEBody(resp.Body, s.cfg, startTime)
		if readErr != nil && len(body) == 0 {
			return nil, OpenAIUsage{}, nil, 0, readErr
		}
		images, usage, imageCount, err := parseOpenAIImageImagesSSEBody(body, task, presence...)
		if readErr != nil {
			err = readErr
		}
		return images, usage, firstTokenMs, imageCount, err
	}

	// Some image providers return SSE with a JSON Content-Type. Observe data
	// lines while reading so their output timing uses the same predicate and
	// tracker as declared SSE; synchronous JSON has no output event timing.
	body, firstTokenMs, err := readOpenAIImageResponsesSSEBody(resp.Body, s.cfg, startTime)
	if err != nil {
		return nil, OpenAIUsage{}, nil, 0, err
	}
	if looksLikeOpenAIImageResponsesSSEBody(body) {
		images, usage, imageCount, parseErr := parseOpenAIImageImagesSSEBody(body, task, presence...)
		return images, usage, firstTokenMs, imageCount, parseErr
	}
	images, usage, imageCount, err := parseOpenAIImageImagesJSONBody(body, task, presence...)
	if createdAt != nil {
		if value, ok := boundedJSONNonNegativeInt(gjson.GetBytes(body, "created")); ok {
			*createdAt = int64(value)
		}
	}
	return images, usage, nil, imageCount, err
}

func parseOpenAIImageImagesJSONBody(body []byte, task *OpenAIImageTask, presence ...*openAIImageUsagePresence) ([]OpenAIImageArtifact, OpenAIUsage, int, error) {
	if len(body) == 0 || !gjson.ValidBytes(body) {
		return nil, OpenAIUsage{}, 0, newOpenAIImageImagesInvalidResponseError("Upstream returned invalid JSON for image generation")
	}
	usage, _ := extractOpenAIUsageFromJSONBytes(body)
	applyImageCacheUsageSnapshot(&usage, openAIImageUsageValue(body))
	if len(presence) > 0 && presence[0] != nil {
		*presence[0] = imageUsagePresence(openAIImageUsageValue(body))
	}
	if upstreamErr := openAIImageImagesJSONUpstreamError(body); upstreamErr != nil {
		return nil, usage, 0, upstreamErr
	}
	data := gjson.GetBytes(body, "data")
	if !data.Exists() || !data.IsArray() {
		return nil, usage, 0, newOpenAIImageImagesNoOutputError()
	}
	imageCount := len(data.Array())
	images := collectOpenAIImageArtifactsFromJSONArray(data, task, gjson.GetBytes(body, "output_format").String())
	if len(images) == 0 {
		return nil, usage, imageCount, newOpenAIImageImagesNoOutputError()
	}
	return images, usage, imageCount, nil
}

func openAIImageImagesJSONUpstreamError(body []byte) *OpenAIImagesUpstreamError {
	root := gjson.ParseBytes(body)
	for _, candidate := range []gjson.Result{root.Get("error"), root.Get("data.0.error")} {
		if !candidate.Exists() || !candidate.IsObject() {
			continue
		}
		statusCode := openAIImagesSSEStatusCode(
			candidate.Get("status"),
			candidate.Get("status_code"),
			root.Get("status"),
			root.Get("status_code"),
		)
		return openAIImagesUpstreamErrorFromGJSON(candidate, root.Get("id").String(), statusCode)
	}
	return nil
}

func parseOpenAIImageImagesSSEBody(body []byte, task *OpenAIImageTask, presence ...*openAIImageUsagePresence) ([]OpenAIImageArtifact, OpenAIUsage, int, error) {
	var usage OpenAIUsage
	var usagePresence openAIImageUsagePresence
	if len(presence) > 0 && presence[0] != nil {
		defer func() { *presence[0] = usagePresence }()
	}
	images := make([]OpenAIImageArtifact, 0, 2)
	imageIndex := make(map[string]int)
	actualSizes := make(map[string]bool)
	upstreamErr := extractOpenAIImagesUpstreamError(body)

	for _, line := range bytes.Split(body, []byte("\n")) {
		line = bytes.TrimRight(line, "\r")
		data, ok := extractOpenAISSEDataLine(string(line))
		if !ok || data == "" || data == "[DONE]" {
			continue
		}
		dataBytes := []byte(data)
		if event := gjson.GetBytes(dataBytes, "type").String(); event == "image_generation.completed" || event == "image_edit.completed" {
			if parsed, ok := codexDirectImagesUsage(dataBytes); ok {
				mergeImageUsageSnapshot(&usage, &usagePresence, parsed, nativeImageUsagePresence(openAIImageUsageValue(dataBytes)))
			}
		} else if parsed, ok := extractOpenAIUsageFromJSONBytes(dataBytes); ok {
			applyImageCacheUsageSnapshot(&parsed, openAIImageUsageValue(dataBytes))
			mergeImageUsageSnapshot(&usage, &usagePresence, parsed, imageUsagePresence(openAIImageUsageValue(dataBytes)))
		}
		if !gjson.ValidBytes(dataBytes) || shouldSkipOpenAIImageImagesSSEEvent(dataBytes) {
			continue
		}
		item := gjson.ParseBytes(dataBytes)
		result := firstOpenAIImageOutputString(item, "b64_json", "url")
		key := firstOpenAIImageOutputString(item, "id", "call_id")
		if key == "" {
			key = hashOpenAIImageOutputResult(result)
		}
		size, actual := openAIImageOutputSize(item)
		if index, exists := imageIndex[key]; exists {
			if size != "" && (images[index].outputSize == "" || actual && !actualSizes[key]) {
				images[index].outputSize = size
				actualSizes[key] = actual
			}
			continue
		}
		artifact, ok := openAIImageArtifactFromResult(task, item)
		if !ok {
			continue
		}
		imageIndex[key] = len(images)
		actualSizes[key] = actual
		images = append(images, artifact)
	}
	if upstreamErr != nil {
		return images, usage, len(images), upstreamErr
	}
	if len(images) == 0 {
		return nil, usage, 0, newOpenAIImageImagesNoOutputError()
	}
	return images, usage, len(images), nil
}

func shouldSkipOpenAIImageImagesSSEEvent(body []byte) bool {
	eventType := strings.ToLower(strings.TrimSpace(gjson.GetBytes(body, "type").String()))
	if eventType == "" {
		return false
	}
	// Ark emits each completed image as partial_succeeded; these are final
	// artifacts, unlike OpenAI's partial_image preview events.
	return strings.Contains(eventType, "partial") && eventType != "image_generation.partial_succeeded"
}

func collectOpenAIImageArtifactsFromJSONArray(data gjson.Result, task *OpenAIImageTask, outputFormats ...string) []OpenAIImageArtifact {
	if len(outputFormats) > 0 && strings.TrimSpace(outputFormats[0]) != "" {
		fallback := OpenAIImageTask{}
		if task != nil {
			fallback = *task
		}
		fallback.OutputFormat = strings.TrimSpace(outputFormats[0])
		task = &fallback
	}
	items := data.Array()
	images := make([]OpenAIImageArtifact, 0, len(items))
	for index, item := range items {
		artifact, ok := openAIImageArtifactFromResult(task, item)
		if !ok {
			continue
		}
		if artifact.sourceOutputIndex == nil {
			artifact.sourceOutputIndex = &index
		}
		images = append(images, artifact)
	}
	return images
}

func openAIImageArtifactFromResult(task *OpenAIImageTask, item gjson.Result) (OpenAIImageArtifact, bool) {
	artifact := OpenAIImageArtifact{
		B64JSON:       strings.TrimSpace(item.Get("b64_json").String()),
		URL:           strings.TrimSpace(item.Get("url").String()),
		MIMEType:      strings.TrimSpace(item.Get("mime_type").String()),
		OutputFormat:  strings.TrimSpace(item.Get("output_format").String()),
		RevisedPrompt: strings.TrimSpace(item.Get("revised_prompt").String()),
		sourceItemID:  strings.TrimSpace(item.Get("item_id").String()),
	}
	if artifact.sourceItemID == "" {
		artifact.sourceItemID = strings.TrimSpace(item.Get("id").String())
	}
	if index, ok := boundedJSONNonNegativeInt(item.Get("output_index")); ok {
		artifact.sourceOutputIndex = &index
	}
	if strings.TrimSpace(artifact.B64JSON) == "" && strings.TrimSpace(artifact.URL) == "" {
		return OpenAIImageArtifact{}, false
	}
	if isOpenAIImageBase64DataURL(artifact.URL) {
		if artifact.B64JSON == "" {
			artifact.B64JSON = strings.TrimSpace(stripOpenAIImageDataURLBase64Payload(artifact.URL))
		}
		if artifact.MIMEType == "" {
			artifact.MIMEType = openAIImageDataURLMIMEType(artifact.URL)
		}
	}
	if isOpenAIImageBase64DataURL(artifact.B64JSON) {
		if artifact.MIMEType == "" {
			artifact.MIMEType = openAIImageDataURLMIMEType(artifact.B64JSON)
		}
		artifact.B64JSON = strings.TrimSpace(stripOpenAIImageDataURLBase64Payload(artifact.B64JSON))
	}
	artifact.outputSize, _ = openAIImageOutputSize(item)
	artifact.OutputFormat = resolveOpenAIImageArtifactOutputFormat(task, artifact)
	artifact.MIMEType = resolveOpenAIImageArtifactMIMEType(task, artifact)
	return artifact, true
}
