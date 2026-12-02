package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const openAIImageResponsesUpstreamEndpoint = "/v1/responses"

type openAIResponsesNoImageGeneratedError struct {
	Text       string
	MessageID  string
	ResponseID string
	Model      string
}

func (e *openAIResponsesNoImageGeneratedError) Error() string {
	if e == nil {
		return "upstream did not return image output"
	}
	return "upstream did not return image output: " + strings.TrimSpace(e.Text)
}

func (s *OpenAIGatewayService) doOpenAIImageResponsesUpstream(req *http.Request, proxyURL string, account *Account) (resp *http.Response, err error) {
	if s == nil || s.httpUpstream == nil {
		return nil, fmt.Errorf("responses image upstream transport is not configured")
	}
	if account == nil {
		return s.httpUpstream.Do(req, proxyURL, 0, 0)
	}
	return s.doOpenAIHTTPUpstream(req, proxyURL, account)
}

func (s *OpenAIGatewayService) ForwardOpenAIImageToResponses(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	task *OpenAIImageTask,
	channelMappedModel string,
) (imageResult *OpenAIImageResult, imageErr error) {
	if account != nil && account.IsBasispointsExcelShadow() {
		return nil, fmt.Errorf("Excel image tasks require the Excel Images protocol")
	}
	if task == nil {
		return nil, fmt.Errorf("openai image task is required")
	}
	if c == nil || c.Request == nil {
		return nil, fmt.Errorf("openai image upstream request context is required")
	}
	if err := validateOpenAIImageTaskReferenceByteLimits(task); err != nil {
		return nil, err
	}
	if err := validateOpenAIImageResponsesUpstreamAccount(account); err != nil {
		return nil, err
	}
	if ctx == nil {
		return nil, fmt.Errorf("openai image upstream context is required")
	}
	if s == nil || s.httpUpstream == nil {
		return nil, fmt.Errorf("responses image upstream transport is not configured")
	}

	inputSize := task.imageInputSize()
	defer func() {
		if imageResult != nil {
			imageResult.ImageInputSize = inputSize
			imageResult.imageInputSizeCaptured = true
		}
	}()
	task.normalize()
	if err := validateOpenAIImageReferenceInputCountForUpstream(task, OpenAIImageProtocolResponses); err != nil {
		return nil, err
	}
	responseModel := strings.TrimSpace(task.Model)
	requestModel := resolveOpenAIImageResponsesRequestModel(task, channelMappedModel)
	if responseModel == "" {
		responseModel = requestModel
	}
	upstreamModel := resolveOpenAIImageAPIUpstreamModel(account, requestModel)
	if err := validateOpenAIImagesModel(upstreamModel); err != nil {
		return nil, err
	}

	prepared, prepareErr := PrepareOpenAIImageTaskQualityForUpstream(task, upstreamModel, OpenAIImageProtocolResponses)
	if prepareErr != nil {
		return nil, prepareErr
	}
	task = prepared

	responsesMainModel := s.resolveOpenAIImageResponsesMainModelForUpstream(ctx, requestModel)
	if account.IsOpenAIApiKey() && isImageGenerationModel(upstreamModel) {
		// Compatible Gemini image endpoints use the image model at both levels.
		responsesMainModel = upstreamModel
	}
	upstreamBody, stickySessionSeed, err := buildOpenAIImageResponsesUpstreamRequest(task, upstreamModel, responsesMainModel)
	if err != nil {
		return nil, err
	}

	if account.IsOpenAIOAuth() {
		// Native Responses image requests bypass the full Codex transform so image
		// tool models survive. Apply the OAuth wire requirements to this local body
		// only; task.Body and task.Stream still describe the downstream request.
		upstreamBody, _, err = normalizeOpenAIPassthroughOAuthBody(upstreamBody, false)
		if err != nil {
			return nil, err
		}
		if instructions := gjson.GetBytes(upstreamBody, "instructions"); instructions.Type != gjson.String {
			// Match the synthesized Images -> Responses request's empty instructions.
			upstreamBody, err = sjson.SetBytes(upstreamBody, "instructions", "")
			if err != nil {
				return nil, fmt.Errorf("normalize responses image oauth instructions: %w", err)
			}
		}
	}

	token, _, err := s.GetAccessToken(ctx, account)
	if err != nil {
		return nil, err
	}

	ctx = withOpenAIImagesSelfBuiltRequest(ctx)
	upstreamCtx, releaseUpstreamCtx := detachStreamUpstreamContext(ctx, task.Stream)
	if task.Stream {
		var cancelUpstream context.CancelFunc
		upstreamCtx, cancelUpstream = context.WithCancel(upstreamCtx)
		defer cancelUpstream()
	}
	upstreamReq, err := s.buildUpstreamRequest(upstreamCtx, c, account, upstreamBody, token, true, stickySessionSeed, false)
	releaseUpstreamCtx()
	if err != nil {
		return nil, err
	}
	upstreamReq.Header.Set("Content-Type", "application/json")
	upstreamReq.Header.Set("Accept", "text/event-stream")
	notifyOpenAIImageRoute(ctx, openAIImageResponsesUpstreamEndpoint, 0)

	proxyURL, err := s.resolveOpenAIRequestProxyURL(ctx, account, upstreamReq)
	if err != nil {
		return nil, fmt.Errorf("resolve proxy: %w", err)
	}

	startTime := time.Now()
	resp, err := s.doOpenAIImageResponsesUpstream(upstreamReq, proxyURL, account)
	SetOpsLatencyMs(c, OpsUpstreamLatencyMsKey, time.Since(startTime).Milliseconds())
	if err != nil {
		logger.LegacyPrintf("service.openai_gateway",
			"[OpenAI] Responses image upstream request failed: elapsed=%dms account=%d model=%s error=%s",
			time.Since(startTime).Milliseconds(), account.ID, responseModel, sanitizeUpstreamErrorMessage(err.Error()))
		return nil, s.handleOpenAIUpstreamTransportError(ctx, c, account, err, false)
	}
	if resp == nil {
		return nil, fmt.Errorf("upstream request failed: empty response")
	}
	firstByteTracker := trackResponseFirstByte(resp, startTime)
	defer func() { firstByteTracker.applyImageTiming(imageResult) }()
	if resp.StatusCode >= http.StatusBadRequest {
		logger.LegacyPrintf("service.openai_gateway",
			"[OpenAI] Responses image upstream error: elapsed=%dms account=%d model=%s status=%d",
			time.Since(startTime).Milliseconds(), account.ID, responseModel, resp.StatusCode)
		respBody := s.readUpstreamErrorBody(resp)
		_ = resp.Body.Close()
		resp.Body = io.NopCloser(bytes.NewReader(respBody))
		upstreamMsg := sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(respBody)))
		if s.shouldFailoverOpenAIUpstreamResponse(account, resp.StatusCode, upstreamMsg, respBody) {
			return nil, s.newOpenAIImagesUpstreamFailoverError(
				ctx,
				account,
				resp.StatusCode,
				resp.Header,
				respBody,
				requestModel,
				ShouldRetryFailoverOnSameAccount(account, resp.StatusCode),
			)
		}
		if isOpenAIImageCapabilityLossError(resp.StatusCode, respBody) {
			s.handleOpenAIAccountUpstreamErrorOutcomeWithImageIntent(ctx, account, resp.StatusCode, resp.Header, respBody, knownOpenAIImageIntent(true), true, requestModel)
		}
		return nil, closeOpenAIImageResponsesUpstreamError(resp)
	}

	// 只有 Responses 下游允许原样透传 Responses SSE。Images/Chat 下游即使
	// 请求是流式，也必须先解析成 OpenAIImageResult，再由正式 egress 写回
	// 各自协议，不能把 response.* 事件泄漏给非 Responses 客户端。
	if task.Stream && (task.Downstream == "" || task.Downstream == OpenAIImageProtocolResponses) && c != nil {
		return s.streamOpenAIImageResponsesToClient(c, resp, task, responseModel, upstreamModel, account, startTime, firstByteTracker, upstreamReq.URL.String())
	}

	defer func() { _ = resp.Body.Close() }()
	if task.imagePostProcessor != nil && task.imagePostProcessor.preview != nil {
		resp.Body = &openAIImagePreviewReader{ReadCloser: resp.Body, emitter: task.imagePostProcessor.preview}
	}

	var usagePresence openAIImageUsagePresence
	outputCounter := newOpenAIImageOutputCounter()
	results, usage, firstMeta, firstTokenMs, err := s.parseOpenAIImageResponsesUpstreamResponseWithSizes(resp, upstreamModel, startTime, outputCounter, &usagePresence)
	if err != nil && len(results) == 0 {
		var noImageErr *openAIResponsesNoImageGeneratedError
		if errors.As(err, &noImageErr) && isBillableOpenAIOAuthResponsesImageTarget(account, requestModel, upstreamModel) {
			imageInputCount, fileInputCount := task.ToImagesRequest().InputMediaCounts()
			model := responseModel
			if strings.TrimSpace(model) == "" {
				model = strings.TrimSpace(noImageErr.Model)
			}
			return &OpenAIImageResult{
				AssistantText:               strings.TrimSpace(noImageErr.Text),
				AssistantMessageID:          strings.TrimSpace(noImageErr.MessageID),
				ResponseID:                  strings.TrimSpace(noImageErr.ResponseID),
				RequestID:                   strings.TrimSpace(resp.Header.Get("x-request-id")),
				Usage:                       usage,
				usagePresence:               usagePresence,
				Model:                       model,
				UpstreamModel:               upstreamModel,
				UpstreamProtocol:            OpenAIImageProtocolResponses,
				UpstreamEndpoint:            openAIImageResponsesUpstreamEndpoint,
				ResponseHeaders:             cloneHTTPHeader(resp.Header),
				Duration:                    time.Since(startTime),
				FirstTokenMs:                cloneOpenAIImageIntPtr(firstTokenMs),
				FirstByteMs:                 cloneOpenAIImageIntPtr(firstByteTracker.Value()),
				ImageInputCount:             imageInputCount,
				FileInputCount:              fileInputCount,
				ImageSize:                   strings.TrimSpace(task.SizeTier),
				ReasoningEffort:             optionalTrimmedStringPtr(task.Quality),
				BillableFailure:             true,
				ResponsesFinalUsageCaptured: true,
			}, nil
		}
		if failoverErr := s.openAIImagesSSEUpstreamFailoverError(ctx, c, account, resp, upstreamReq.URL.String(), requestModel, err, true); failoverErr != nil {
			return nil, failoverErr
		}
		return nil, err
	}
	if len(results) == 0 {
		return nil, fmt.Errorf("upstream did not return image output")
	}

	images := make([]OpenAIImageArtifact, 0, len(results))
	for _, item := range results {
		outputFormat := strings.TrimSpace(item.OutputFormat)
		images = append(images, OpenAIImageArtifact{
			sourceItemID:      item.sourceItemID,
			sourceOutputIndex: item.sourceOutputIndex,
			URL:               strings.TrimSpace(item.URL),
			B64JSON:           strings.TrimSpace(item.Result),
			RevisedPrompt:     strings.TrimSpace(item.RevisedPrompt),
			OutputFormat:      outputFormat,
			MIMEType:          openAIImageOutputMIMEType(outputFormat),
		})
	}
	if len(images) == 0 {
		return nil, fmt.Errorf("upstream did not return image output")
	}

	imageSize := strings.TrimSpace(firstMeta.Size)
	if imageSize == "" || account.IsOpenAIApiKey() {
		imageSize = strings.TrimSpace(task.SizeTier)
	}

	imageInputCount, fileInputCount := task.ToImagesRequest().InputMediaCounts()
	return &OpenAIImageResult{
		Images:           images,
		RequestID:        strings.TrimSpace(resp.Header.Get("x-request-id")),
		Usage:            usage,
		usagePresence:    usagePresence,
		Model:            responseModel,
		UpstreamModel:    upstreamModel,
		UpstreamProtocol: OpenAIImageProtocolResponses,
		UpstreamEndpoint: openAIImageResponsesUpstreamEndpoint,
		ResponseHeaders:  cloneHTTPHeader(resp.Header),
		Duration:         time.Since(startTime),
		FirstTokenMs:     cloneOpenAIImageIntPtr(firstTokenMs),
		FirstByteMs:      cloneOpenAIImageIntPtr(firstByteTracker.Value()),
		ImageCount:       len(images),
		ImageInputCount:  imageInputCount,
		FileInputCount:   fileInputCount,
		ImageSize:        imageSize,
		ImageOutputSizes: outputCounter.Sizes(),
		ReasoningEffort:  optionalTrimmedStringPtr(task.Quality),
	}, err
}

func validateOpenAIImageResponsesUpstreamAccount(account *Account) error {
	const unsupportedAccountError = "responses image upstream requires an openai api key account or paid openai oauth responses route"

	if account == nil || !account.IsOpenAI() {
		return fmt.Errorf(unsupportedAccountError)
	}
	if account.IsOpenAIApiKey() {
		return nil
	}
	if account.IsOpenAIOAuth() {
		if account.ResolveOpenAIImagesOAuthRoute() == OpenAIImagesOAuthRouteResponses {
			return nil
		}
		return fmt.Errorf("responses image upstream does not support backend-routed openai oauth image accounts")
	}
	return fmt.Errorf(unsupportedAccountError)
}

func isBillableOpenAIOAuthResponsesImageTarget(account *Account, models ...string) bool {
	if account == nil || !account.IsOpenAIOAuth() || account.ResolveOpenAIImagesOAuthRoute() != OpenAIImagesOAuthRouteResponses {
		return false
	}
	for _, model := range models {
		if isOpenAIImageGenerationModel(strings.TrimSpace(model)) {
			return true
		}
	}
	return false
}

func resolveOpenAIImageResponsesRequestModel(task *OpenAIImageTask, channelMappedModel string) string {
	if mapped := strings.TrimSpace(channelMappedModel); IsOpenAIImageGenerationModel(mapped) {
		return mapped
	}
	if model := resolveOpenAIImageResponsesPassThroughModel(task); model != "" {
		return model
	}
	if task != nil {
		if model := resolveOpenAIImageTaskRequestModel(task); model != "" {
			return model
		}
	}
	return "gpt-image-2"
}

func buildOpenAIImageResponsesUpstreamRequest(task *OpenAIImageTask, requestModel string, mainModel string) ([]byte, string, error) {
	body, seed, err := buildOpenAIImageResponsesUpstreamRequestBody(task, requestModel, mainModel)
	if err != nil {
		return nil, "", err
	}
	body, _, err = rewriteOpenAIImageUpstreamPartialBudget(task, body, "application/json", true)
	return body, seed, err
}

func buildOpenAIImageResponsesUpstreamRequestBody(task *OpenAIImageTask, requestModel string, mainModel string) ([]byte, string, error) {
	if task == nil {
		return nil, "", fmt.Errorf("openai image task is required")
	}
	task.normalize()
	if shouldPassThroughOpenAIImageResponsesUpstreamBody(task) {
		body, err := rewriteOpenAIImageResponsesPassThroughBody(task.Body, requestModel, mainModel)
		if err != nil {
			return nil, "", err
		}
		return body, openAIImageResponsesStickySessionSeed(task), nil
	}

	parsed := task.ToImagesRequest()
	if parsed == nil {
		return nil, "", fmt.Errorf("failed to build images request")
	}
	body, err := buildOpenAIImagesResponsesRequest(parsed, requestModel, mainModel)
	if err != nil {
		return nil, "", err
	}
	return body, parsed.StickySessionSeed(), nil
}

func shouldPassThroughOpenAIImageResponsesUpstreamBody(task *OpenAIImageTask) bool {
	if task == nil || task.Downstream != OpenAIImageProtocolResponses || len(task.Body) == 0 || !gjson.ValidBytes(task.Body) {
		return false
	}
	return openAIImageResponsesBodyImageTool(task.Body).Exists()
}

func resolveOpenAIImageResponsesPassThroughModel(task *OpenAIImageTask) string {
	if !shouldPassThroughOpenAIImageResponsesUpstreamBody(task) {
		return ""
	}
	if model := strings.TrimSpace(task.RequestModel); model != "" {
		return model
	}
	if model := strings.TrimSpace(gjson.GetBytes(task.Body, "model").String()); IsOpenAIImageGenerationModel(model) {
		return model
	}
	return strings.TrimSpace(task.Model)
}

func openAIImageResponsesBodyImageTool(body []byte) gjson.Result {
	tools := gjson.GetBytes(body, "tools")
	if !tools.IsArray() {
		return gjson.Result{}
	}
	for _, tool := range tools.Array() {
		if strings.TrimSpace(tool.Get("type").String()) == "image_generation" {
			return tool
		}
	}
	return gjson.Result{}
}

func rewriteOpenAIImageResponsesPassThroughBody(body []byte, upstreamModel string, mainModel string) ([]byte, error) {
	if len(body) == 0 {
		return nil, nil
	}
	rewritten := cloneOpenAIImageBytes(body)
	if !gjson.ValidBytes(rewritten) {
		return rewritten, nil
	}
	// Rewrite top-level model to the configured responses main model
	if trimmedMain := strings.TrimSpace(mainModel); trimmedMain != "" {
		next, err := sjson.SetBytes(rewritten, "model", trimmedMain)
		if err != nil {
			return nil, fmt.Errorf("rewrite responses top-level model: %w", err)
		}
		rewritten = next
	}
	if imageUpscaleTierEdge(gjson.GetBytes(rewritten, "size").String()) > 0 {
		var err error
		rewritten, err = sjson.SetBytes(rewritten, "size", "auto")
		if err != nil {
			return nil, fmt.Errorf("rewrite responses image size: %w", err)
		}
	}
	// Rewrite only image-generation tools, preserving all other tool options.
	tools := gjson.GetBytes(rewritten, "tools")
	if !tools.IsArray() {
		return rewritten, nil
	}
	for index, tool := range tools.Array() {
		if strings.TrimSpace(tool.Get("type").String()) != "image_generation" {
			continue
		}
		if imageUpscaleTierEdge(tool.Get("size").String()) > 0 {
			next, err := sjson.SetBytes(rewritten, fmt.Sprintf("tools.%d.size", index), "auto")
			if err != nil {
				return nil, fmt.Errorf("rewrite responses image tool size: %w", err)
			}
			rewritten = next
		}
		if strings.TrimSpace(upstreamModel) != "" {
			next, err := sjson.SetBytes(rewritten, fmt.Sprintf("tools.%d.model", index), strings.TrimSpace(upstreamModel))
			if err != nil {
				return nil, fmt.Errorf("rewrite responses image tool model: %w", err)
			}
			rewritten = next
		}
	}
	return rewritten, nil
}

func openAIImageResponsesStickySessionSeed(task *OpenAIImageTask) string {
	if task == nil {
		return ""
	}
	task.normalize()
	if task.bodyHash != "" {
		return "openai-image-responses|body=" + task.bodyHash
	}
	parts := []string{
		"openai-image-responses",
		strings.TrimSpace(task.Endpoint),
		strings.TrimSpace(task.Model),
		strings.TrimSpace(task.Prompt),
	}
	return strings.Join(parts, "|")
}

func closeOpenAIImageResponsesUpstreamError(resp *http.Response) error {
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

func (s *OpenAIGatewayService) parseOpenAIImageResponsesUpstreamResponse(
	resp *http.Response,
	fallbackModel string,
	startTime time.Time,
	presence ...*openAIImageUsagePresence,
) ([]openAIResponsesImageResult, OpenAIUsage, openAIResponsesImageResult, *int, error) {
	return s.parseOpenAIImageResponsesUpstreamResponseWithSizes(resp, fallbackModel, startTime, nil, presence...)
}

func (s *OpenAIGatewayService) parseOpenAIImageResponsesUpstreamResponseWithSizes(
	resp *http.Response,
	fallbackModel string,
	startTime time.Time,
	outputCounter *openAIImageOutputCounter,
	presence ...*openAIImageUsagePresence,
) ([]openAIResponsesImageResult, OpenAIUsage, openAIResponsesImageResult, *int, error) {
	if resp == nil || resp.Body == nil {
		return nil, OpenAIUsage{}, openAIResponsesImageResult{}, nil, fmt.Errorf("response body is nil")
	}

	if isEventStreamResponse(resp.Header) {
		body, firstTokenMs, readErr := readOpenAIImageResponsesSSEBody(resp.Body, s.cfg, startTime)
		if readErr != nil && (len(body) == 0 || outputCounter == nil) {
			return nil, OpenAIUsage{}, openAIResponsesImageResult{}, nil, readErr
		}
		outputCounter.AddSSEBody(string(body))
		results, usage, firstMeta, err := s.parseOpenAIImageResponsesSSEBody(body, fallbackModel, presence...)
		if readErr != nil {
			err = readErr
		}
		return results, usage, firstMeta, firstTokenMs, err
	}

	body, err := ReadUpstreamResponseBody(resp.Body, s.cfg, nil, nil)
	if err != nil {
		return nil, OpenAIUsage{}, openAIResponsesImageResult{}, nil, err
	}
	if looksLikeOpenAIImageResponsesSSEBody(body) {
		outputCounter.AddSSEBody(string(body))
		results, usage, firstMeta, parseErr := s.parseOpenAIImageResponsesSSEBody(body, fallbackModel, presence...)
		ms := 0
		return results, usage, firstMeta, &ms, parseErr
	}
	if !gjson.ValidBytes(body) {
		return nil, OpenAIUsage{}, openAIResponsesImageResult{}, nil, fmt.Errorf("parse response: invalid json response")
	}
	outputCounter.AddJSONResponse(body)
	results, usage, firstMeta, err := parseOpenAIImageResponsesJSONBody(body, fallbackModel, presence...)
	return results, usage, firstMeta, nil, err
}

func readOpenAIImageResponsesSSEBody(reader io.Reader, cfg *config.Config, startTime time.Time) ([]byte, *int, error) {
	if reader == nil {
		return nil, nil, fmt.Errorf("response body is nil")
	}
	maxBytes := resolveUpstreamResponseReadLimit(cfg)
	buffer := bytes.NewBuffer(nil)
	bufReader := bufio.NewReader(reader)
	var (
		totalBytes   int64
		firstTokenMs *int
	)
	for {
		line, err := bufReader.ReadBytes('\n')
		if len(line) > 0 {
			totalBytes += int64(len(line))
			if totalBytes > maxBytes {
				return nil, nil, fmt.Errorf("%w: limit=%d", ErrUpstreamResponseBodyTooLarge, maxBytes)
			}
			_, _ = buffer.Write(line)
			if firstTokenMs == nil {
				trimmedLine := strings.TrimRight(string(line), "\r\n")
				if data, ok := extractOpenAISSEDataLine(trimmedLine); ok && data != "" && data != "[DONE]" {
					if tracked, ok := reader.(*firstByteReadCloser); ok {
						firstTokenMs, _ = tracked.tracker.RecordOutputAt(time.Now())
					} else {
						ms := int(time.Since(startTime).Milliseconds())
						firstTokenMs = &ms
					}
				}
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return buffer.Bytes(), firstTokenMs, err
		}
	}
	return buffer.Bytes(), firstTokenMs, nil
}

func looksLikeOpenAIImageResponsesSSEBody(body []byte) bool {
	for _, line := range bytes.Split(body, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 || line[0] == ':' {
			continue
		}
		lineStr := string(line)
		if strings.HasPrefix(lineStr, "event:") {
			return true
		}
		_, ok := extractOpenAISSEDataLine(lineStr)
		return ok
	}
	return false
}

func (s *OpenAIGatewayService) parseOpenAIImageResponsesSSEBody(body []byte, fallbackModel string, presence ...*openAIImageUsagePresence) ([]openAIResponsesImageResult, OpenAIUsage, openAIResponsesImageResult, error) {
	var usage OpenAIUsage
	var usagePresence openAIImageUsagePresence
	if len(presence) > 0 && presence[0] != nil {
		defer func() { *presence[0] = usagePresence }()
	}
	for _, line := range bytes.Split(body, []byte("\n")) {
		line = bytes.TrimRight(line, "\r")
		data, ok := extractOpenAISSEDataLine(string(line))
		if !ok || data == "" || data == "[DONE]" {
			continue
		}
		dataBytes := []byte(data)
		s.parseImageUsageSnapshot(dataBytes, &usage, &usagePresence)
	}

	results, _, _, firstMeta, _, err := collectOpenAIImagesFromResponsesBody(body)
	if err != nil {
		return nil, OpenAIUsage{}, openAIResponsesImageResult{}, err
	}
	if strings.TrimSpace(firstMeta.Model) == "" {
		firstMeta.Model = strings.TrimSpace(fallbackModel)
	}
	for index := range results {
		mergeOpenAIResponsesImageMeta(&results[index], firstMeta)
	}
	if upstreamErr := extractOpenAIImagesUpstreamError(body); upstreamErr != nil {
		return results, usage, firstMeta, upstreamErr
	}
	if len(results) == 0 {
		if noImageErr, ok := extractOpenAIResponsesNoImageGeneratedFromSSE(body); ok {
			if noImageErr.Model == "" {
				noImageErr.Model = strings.TrimSpace(firstMeta.Model)
			}
			return nil, usage, firstMeta, noImageErr
		}
		return nil, usage, firstMeta, fmt.Errorf("upstream did not return image output")
	}
	return results, usage, firstMeta, nil
}

// BuildOpenAIResponsesImageRouteUsageFields builds usage display metadata for the
// /v1/responses image route, using the top-level Responses main model as the
// upstream display model while preserving channel-mapped image model billing data.
// API-key Gemini requests use their actual image model at both request levels.
func BuildOpenAIResponsesImageRouteUsageFields(ctx context.Context, gatewayService *OpenAIGatewayService, channelMapping ChannelMappingResult, reqModel string, account *Account, result *OpenAIForwardResult) ChannelUsageFields {
	upstreamModel := ""
	if result != nil {
		upstreamModel = strings.TrimSpace(result.UpstreamModel)
		if strings.EqualFold(strings.TrimSpace(result.UpstreamEndpoint), openAIImageResponsesUpstreamEndpoint) &&
			!(account != nil && account.IsOpenAIApiKey() && isImageGenerationModel(upstreamModel)) {
			mainModelRequestModel := reqModel
			if channelMapping.Mapped && strings.TrimSpace(channelMapping.MappedModel) != "" {
				mainModelRequestModel = channelMapping.MappedModel
			}
			if mainModel := strings.TrimSpace(gatewayService.resolveOpenAIImageResponsesMainModelForUpstream(ctx, mainModelRequestModel)); mainModel != "" {
				upstreamModel = mainModel
			}
		}
	}
	return channelMapping.ToUsageFields(reqModel, upstreamModel)
}

func (s *OpenAIGatewayService) resolveOpenAIImageResponsesMainModelForUpstream(ctx context.Context, requestedImageModel string) string {
	if s == nil || s.settingService == nil {
		return openAIImagesResponsesMainModelValue()
	}
	resolved, err := s.settingService.ResolveOpenAIImageResponsesMainModel(ctx, requestedImageModel)
	if err != nil || strings.TrimSpace(resolved) == "" {
		return openAIImagesResponsesMainModelValue()
	}
	return resolved
}

func (s *OpenAIGatewayService) streamOpenAIImageResponsesToClient(
	c *gin.Context,
	resp *http.Response,
	task *OpenAIImageTask,
	responseModel string,
	upstreamModel string,
	account *Account,
	startTime time.Time,
	firstByteTracker *FirstByteTracker,
	upstreamURL string,
) (imageResult *OpenAIImageResult, imageErr error) {
	defer func() { _ = resp.Body.Close() }()

	// 设置 SSE 响应头（如果 handler 层尚未写入）
	if !c.Writer.Written() {
		c.Header("Content-Type", "text/event-stream")
		c.Header("Cache-Control", "no-cache")
		c.Header("Connection", "keep-alive")
		c.Header("X-Accel-Buffering", "no")
		c.Status(http.StatusOK)
	}

	flusher, _ := c.Writer.(http.Flusher)

	// 从 context 获取 progress writer 的 route metadata
	var routeMetadata map[string]any
	if pw := OpenAIResponsesImageProgressWriterFromContext(c.Request.Context()); pw != nil {
		pw.mu.Lock()
		routeMetadata = pw.routeMetadata
		pw.mu.Unlock()
	}

	scanner := bufio.NewScanner(resp.Body)
	maxLineSize := defaultMaxLineSize
	if s.cfg != nil && s.cfg.Gateway.MaxLineSize > 0 {
		maxLineSize = s.cfg.Gateway.MaxLineSize
	}
	scanner.Buffer(make([]byte, 0, 256*1024), maxLineSize)

	var (
		usage                       OpenAIUsage
		usagePresence               openAIImageUsagePresence
		firstTokenMs                *int
		zeroCostSSECapture          = newOpenAIZeroCostSSECaptureForModel(responseModel)
		needReplace                 = strings.TrimSpace(upstreamModel) != "" && upstreamModel != responseModel
		completedImageItemIDs       = make(map[string]struct{})
		imageOutputIndexByItemID    = make(map[string]int64)
		imageItemIDByOutputIndex    = make(map[int64]string)
		imageCount                  int
		imageSizeCounter            = newOpenAIImageOutputCounter()
		responsesFinalUsageCaptured bool
		pendingEventLine            string
		sawUpstreamError            bool
		upstreamErrorMessage        string
		noImageInfo                 *openAIResponsesNoImageGeneratedError
		billableFailure             bool
	)
	billableNoImageTarget := isBillableOpenAIOAuthResponsesImageTarget(account, responseModel, upstreamModel)

	var clientDisconnected atomic.Bool
	streamInterval := s.openAIImageStreamDataInterval()
	var streamTimedOut atomic.Bool
	var processingImage atomic.Bool
	var lastUpstreamReadAt atomic.Int64
	lastUpstreamReadAt.Store(time.Now().UnixNano())
	var streamTimeoutDone chan struct{}
	if streamInterval > 0 {
		streamTimeoutDone = make(chan struct{})
		streamTimeoutTicker := time.NewTicker(streamInterval)
		defer streamTimeoutTicker.Stop()
		go func() {
			for {
				select {
				case <-streamTimeoutDone:
					return
				case <-streamTimeoutTicker.C:
					if processingImage.Load() {
						continue
					}
					lastRead := time.Unix(0, lastUpstreamReadAt.Load())
					if time.Since(lastRead) < streamInterval {
						continue
					}
					streamTimedOut.Store(true)
					_ = resp.Body.Close()
					return
				}
			}
		}()
		defer close(streamTimeoutDone)
	}
	resolveImageStreamItemID := func(itemID string, outputIndex int64) string {
		itemID = strings.TrimSpace(itemID)
		if itemID == "" && outputIndex >= 0 {
			itemID = imageItemIDByOutputIndex[outputIndex]
		}
		if itemID == "" {
			itemID = fmt.Sprintf("output:%d", outputIndex)
		}
		if outputIndex < 0 {
			if knownOutputIndex, exists := imageOutputIndexByItemID[itemID]; exists {
				outputIndex = knownOutputIndex
			}
		}
		if outputIndex >= 0 {
			imageOutputIndexByItemID[itemID] = outputIndex
			imageItemIDByOutputIndex[outputIndex] = itemID
		}
		return itemID
	}

	// 心跳与主循环共享 ResponseWriter；所有写入和 flush 都必须持有同一把锁，
	// 否则 gin.ResponseWriter 与底层 bufio.Writer 会发生竞态并交错 SSE 帧。
	downstreamWriteMu := &sync.Mutex{}
	if pw := OpenAIResponsesImageProgressWriterFromContext(c.Request.Context()); pw != nil {
		downstreamWriteMu = &pw.mu
	}
	writeAndFlush := func(payload string, flush bool) error {
		downstreamWriteMu.Lock()
		defer downstreamWriteMu.Unlock()
		if payload != "" {
			n, err := io.WriteString(c.Writer, payload)
			if err != nil {
				return err
			}
			if n != len(payload) {
				return io.ErrShortWrite
			}
		}
		if flush && flusher != nil {
			flusher.Flush()
		}
		return nil
	}

	// 心跳：默认每 10 秒向客户端发送 SSE comment 保活，防止客户端因无数据超时断开。
	keepaliveInterval := s.openAIImageStreamKeepaliveInterval(c.Request.Context())
	var (
		keepaliveTicker *time.Ticker
		keepaliveDone   chan struct{}
		keepaliveWG     sync.WaitGroup
		stopKeepalive   sync.Once
	)
	if keepaliveInterval > 0 {
		keepaliveTicker = time.NewTicker(keepaliveInterval)
		keepaliveDone = make(chan struct{})
		keepaliveWG.Add(1)
		go func() {
			defer keepaliveWG.Done()
			for {
				select {
				case <-keepaliveDone:
					return
				case <-keepaliveTicker.C:
					if clientDisconnected.Load() {
						continue
					}
					select {
					case <-keepaliveDone:
						return
					default:
					}
					if err := writeAndFlush(":\n\n", true); err != nil {
						clientDisconnected.Store(true)
						task.imagePostProcessor.Cancel()
					}
				}
			}
		}()
	}
	stopKeepaliveAndWait := func() {
		stopKeepalive.Do(func() {
			if keepaliveTicker == nil {
				return
			}
			keepaliveTicker.Stop()
			close(keepaliveDone)
			keepaliveWG.Wait()
		})
	}
	defer stopKeepaliveAndWait()

	// Direct Responses owns its upstream response/item IDs. Local progress must
	// not create a second synthetic response or reuse output index zero.
	if task.imagePostProcessor != nil {
		task.imagePostProcessor.ctx = context.WithValue(task.imagePostProcessor.ctx, openAIResponsesImageProgressWriterContextKey{}, (*OpenAIResponsesImageProgressWriter)(nil))
		task.imagePostProcessor.ctx = context.WithValue(task.imagePostProcessor.ctx, imageUpscaleStageObserverContextKey{}, func(started bool) {
			if clientDisconnected.Load() {
				return
			}
			kind := "image_upscale.finished"
			if started {
				kind = "image_upscale.started"
			}
			payload := fmt.Sprintf("event: %s\ndata: {\"type\":%q,\"target_width\":%d,\"target_height\":%d}\n\n", kind, kind, task.imagePostProcessor.width, task.imagePostProcessor.height)
			if err := writeAndFlush(payload, true); err != nil {
				clientDisconnected.Store(true)
				task.imagePostProcessor.Cancel()
			}
		})
	}
	imagePostProcessor := newOpenAIImageStreamPostProcessor(task, s.openAIChatImageObjectStorage)
	var streamReceivedDone bool
	var streamParseErr error
	for scanner.Scan() {
		if keepaliveTicker != nil {
			keepaliveTicker.Reset(keepaliveInterval)
		}
		line := scanner.Text()
		lastUpstreamReadAt.Store(time.Now().UnixNano())
		zeroCostSSECapture.AddLine(line)

		data, isDataLine := extractOpenAISSEDataLine(line)
		trimmedData := strings.TrimSpace(data)

		// 记录 first token；兼容 data:xxx 与 data: xxx。
		if firstTokenMs == nil && isDataLine && trimmedData != "[DONE]" && fireFlyMeaningfulSSEData([]byte(data)) {
			firstTokenMs, _ = responseFirstByteTracker(resp, startTime).RecordOutputAt(time.Now())
		}

		// 缓存 event: 行，等 data: 行到来时一起输出，避免插入事件打乱顺序。
		if eventValue, ok := extractOpenAISSEEventLine(line); ok {
			pendingEventLine = line
			if strings.EqualFold(eventValue, "error") {
				sawUpstreamError = true
			}
			continue
		}

		// 对 data 行做处理。
		if isDataLine {
			if data != "" && trimmedData != "[DONE]" {
				if !gjson.Valid(data) {
					streamParseErr = newOpenAIUpstreamStreamReadError(fmt.Errorf("invalid image stream JSON"))
					pendingEventLine = ""
					continue
				}
				// 注入 metadata 到第一个 response.created 事件
				if routeMetadata != nil && gjson.Get(data, "type").String() == "response.created" {
					data = injectOpenAIImageStreamMetadata(data, routeMetadata)
					routeMetadata = nil // 只注入一次
				}
				eventType := gjson.Get(data, "type").String()
				imageSizeCounter.AddSSEData([]byte(data))
				if info, ok := extractOpenAIResponsesNoImageGenerated([]byte(data)); ok {
					noImageInfo = mergeOpenAIResponsesNoImageGeneratedInfo(noImageInfo, info)
				}
				if noImageInfo != nil {
					if response := gjson.Get(data, "response"); response.Exists() && response.IsObject() {
						if id := strings.TrimSpace(response.Get("id").String()); id != "" {
							noImageInfo.ResponseID = id
						}
						if model := strings.TrimSpace(response.Get("model").String()); model != "" {
							noImageInfo.Model = model
						}
					}
				}
				if count := countOpenAIResponsesImageGenerationCalls([]byte(data)); count > imageCount {
					imageCount = count
				}
				if msg, ok := extractOpenAIImageStreamErrorMessage([]byte(data)); ok {
					sawUpstreamError = true
					if strings.TrimSpace(msg) != "" {
						upstreamErrorMessage = msg
					}
				} else if pendingEvent, ok := extractOpenAISSEEventLine(pendingEventLine); ok && strings.EqualFold(pendingEvent, "error") {
					sawUpstreamError = true
					if msg := strings.TrimSpace(gjson.Get(data, "message").String()); msg != "" {
						upstreamErrorMessage = sanitizeUpstreamErrorMessage(msg)
					}
				}
				if isOpenAIResponsesImageTerminalStreamEvent(eventType, data) {
					streamReceivedDone = true
				}
				if isOpenAIImageOutputAddedEvent(eventType, data) || isOpenAIImageGenerationLifecycleEvent(eventType) {
					resolveImageStreamItemID(openAIImageStreamItemID(eventType, data), openAIImageStreamOutputIndex(data))
				}
				if isOpenAIImageOutputDoneEvent(eventType, data) || (eventType == "image_generation.completed" && hasOpenAIImageCompletedOutput(data)) {
					itemID := resolveImageStreamItemID(openAIImageStreamItemID(eventType, data), openAIImageStreamOutputIndex(data))
					if _, exists := completedImageItemIDs[itemID]; !exists {
						completedImageItemIDs[itemID] = struct{}{}
						imageCount++
					}
				}
				// model 名替换（精确替换 JSON 字段，不影响 reasoning 文本内容）
				if needReplace {
					data = replaceOpenAIImageStreamModelField(data, upstreamModel, responseModel)
				}
				// 仅终态 response.completed/response.done 中的 usage 可作为断连后计费依据；
				// response.output_item.done 等非终态 usage 仍可用于正常响应统计，但不能提升断连计费可信度。
				dataBytes := []byte(data)
				if isOpenAIResponsesFinalUsageEvent(eventType) {
					if _, ok := extractOpenAIUsageFromJSONBytes(dataBytes); ok {
						responsesFinalUsageCaptured = true
					}
				}
				s.parseImageUsageSnapshot(dataBytes, &usage, &usagePresence)
				if imagePostProcessor != nil {
					processingImage.Store(true)
					data = imagePostProcessor.Rewrite(data, func(preview string) error {
						if clientDisconnected.Load() {
							return context.Canceled
						}
						err := writeAndFlush("event: "+gjson.Get(preview, "type").String()+"\ndata: "+preview+"\n\n", true)
						if err != nil {
							clientDisconnected.Store(true)
							task.imagePostProcessor.Cancel()
						}
						return err
					})
					lastUpstreamReadAt.Store(time.Now().UnixNano())
					processingImage.Store(false)
					if data == "" {
						pendingEventLine = ""
						continue
					}
				}
				if billableNoImageTarget && isOpenAIResponsesImageTerminalStreamEvent(eventType, data) && imageCount == 0 && noImageInfo != nil && strings.TrimSpace(noImageInfo.Text) != "" {
					failedData, rewriteErr := rewriteOpenAIResponsesNoImageTerminalEvent(data, responseModel, noImageInfo.Text)
					if rewriteErr != nil {
						return nil, rewriteErr
					}
					data = failedData
					pendingEventLine = "event: response.failed"
					billableFailure = true
				}
			}
			line = "data: " + data
		}

		// 检测流是否完整结束（收到 [DONE]）。下游已断开时仍要继续 drain 上游并解析终态。
		if isDataLine && trimmedData == "[DONE]" {
			streamReceivedDone = true
		}
		if c.Request.Context().Err() != nil {
			clientDisconnected.Store(true)
			task.imagePostProcessor.Cancel()
		}
		if clientDisconnected.Load() || task.imagePostProcessor.Err() != nil {
			pendingEventLine = ""
			continue
		}

		// event 与对应 data 在同一临界区写入，避免心跳插进 SSE 帧中间。
		var frame strings.Builder
		frameErrorEvent := false
		if pendingEventLine != "" {
			event, _ := extractOpenAISSEEventLine(pendingEventLine)
			frameErrorEvent = strings.EqualFold(event, "error") || strings.EqualFold(event, "response.failed")
			frame.WriteString(pendingEventLine)
			frame.WriteByte('\n')
			pendingEventLine = ""
		}
		frame.WriteString(line)
		frame.WriteByte('\n')
		// Data is emitted as a complete frame, including the terminating blank line.
		if isDataLine {
			frame.WriteByte('\n')
		}
		if line == "" || (OpenAIImageStreamErrorCommunicated(c) && trimmedData != "[DONE]") {
			continue
		}
		if err := writeAndFlush(frame.String(), line == "" || isDataLine); err != nil {
			clientDisconnected.Store(true)
			task.imagePostProcessor.Cancel()
			continue
		}
		if isDataLine {
			_, errorPayload := extractOpenAIImageStreamErrorMessage([]byte(data))
			if errorPayload || frameErrorEvent {
				MarkOpenAIImageStreamErrorCommunicated(c)
			}
		}
	}
	stopKeepaliveAndWait()
	if IsModelRouterBlocked(scanner.Err()) {
		return nil, scanner.Err()
	}
	// 仅在确有业务图片事件输出后提交响应；错误事件/keepalive 不应阻断上层 failover。
	if imageCount > 0 || streamReceivedDone {
		_ = writeAndFlush("", true)
	}

	// 记录流式透传的完成状态
	scanErr := scanner.Err()
	if scanErr == nil {
		scanErr = streamParseErr
	}
	if sawUpstreamError && scanErr == nil && !clientDisconnected.Load() && !OpenAIImageStreamErrorCommunicated(c) {
		scanErr = newOpenAIImageStreamUpstreamError(upstreamErrorMessage)
	}
	if streamTimedOut.Load() {
		scanErr = fmt.Errorf("image stream data interval timeout")
	}
	if postErr := task.imagePostProcessor.Err(); postErr != nil && !clientDisconnected.Load() {
		scanErr = postErr
		sawUpstreamError = true
		upstreamErrorMessage = "Image output validation failed"
		billableFailure = imageCount > 0 || usage.InputTokens > 0 || usage.OutputTokens > 0
		if !clientDisconnected.Load() {
			_ = writeOpenAIImageBackendFailureEgress(c, task, &OpenAIImageResult{Usage: usage, Model: responseModel, ResponseID: openAIResponsesNoImageResponseID(noImageInfo)}, OpenAIImageProtocolResponses, postErr)
		}
	}
	elapsed := time.Since(startTime)
	streamCompleted := streamReceivedDone
	downstreamDisconnected := clientDisconnected.Load()
	streamIncomplete := !streamCompleted || scanErr != nil || downstreamDisconnected
	streamEndReason := OpenAIImageStreamEndReasonCompleted
	upstreamError := false

	if sawUpstreamError {
		streamEndReason = OpenAIImageStreamEndReasonUpstreamError
		upstreamError = true
	} else if downstreamDisconnected && imageCount == 0 && !streamCompleted {
		streamEndReason = OpenAIImageStreamEndReasonClientDisconnected
	} else if !downstreamDisconnected && !streamCompleted {
		streamEndReason = OpenAIImageStreamEndReasonUpstreamIncomplete
		upstreamError = true
		if scanErr == nil {
			scanErr = fmt.Errorf("upstream stream ended unexpectedly without completion")
		}
	} else if imageCount > 0 {
		switch {
		case streamCompleted && scanErr == nil:
			streamEndReason = OpenAIImageStreamEndReasonCompleted
		case downstreamDisconnected:
			streamEndReason = OpenAIImageStreamEndReasonClientDisconnected
		case !streamCompleted || scanErr != nil:
			streamEndReason = OpenAIImageStreamEndReasonUpstreamIncomplete
		default:
			streamEndReason = OpenAIImageStreamEndReasonCompleted
		}
	}
	streamIncomplete = streamEndReason != OpenAIImageStreamEndReasonCompleted || scanErr != nil

	if downstreamDisconnected {
		logger.LegacyPrintf("service.openai_gateway",
			"[OpenAI] Responses image stream: client disconnected elapsed=%dms account=%d model=%s images=%d received_done=%v",
			elapsed.Milliseconds(), account.ID, responseModel, imageCount, streamReceivedDone)
	} else if scanErr != nil {
		logger.LegacyPrintf("service.openai_gateway",
			"[OpenAI] Responses image stream ended with error: elapsed=%dms account=%d model=%s images=%d error=%v",
			elapsed.Milliseconds(), account.ID, responseModel, imageCount, scanErr)
	} else if !streamReceivedDone {
		logger.LegacyPrintf("service.openai_gateway",
			"[OpenAI] Responses image stream ended without terminal event: elapsed=%dms account=%d model=%s images=%d (possible upstream disconnect)",
			elapsed.Milliseconds(), account.ID, responseModel, imageCount)
	} else {
		logger.LegacyPrintf("service.openai_gateway",
			"[OpenAI] Responses image stream completed: elapsed=%dms account=%d model=%s images=%d",
			elapsed.Milliseconds(), account.ID, responseModel, imageCount)
	}

	// 当检测到上游错误事件或上游无终端结束且没有成功生成图片时，记录到 ops 上游错误上下文。
	// 只记录最后一条结构化 error 消息，不把完整流式响应体写入错误日志。
	if sawUpstreamError {
		streamErr := newOpenAIImageStreamUpstreamError(upstreamErrorMessage)
		recordOpenAIImageStreamUpstreamError(c, account, resp, upstreamURL, streamErr.message)
		logger.LegacyPrintf("service.openai_gateway",
			"[OpenAI] Responses image stream upstream error detected: elapsed=%dms account=%d model=%s error=%s",
			elapsed.Milliseconds(), account.ID, responseModel, streamErr.message)
	} else if streamEndReason == OpenAIImageStreamEndReasonUpstreamIncomplete && imageCount == 0 {
		message := "upstream stream ended unexpectedly without completion"
		if scanErr != nil && strings.TrimSpace(scanErr.Error()) != "" {
			message = scanErr.Error()
		}
		recordOpenAIImageStreamUpstreamError(c, account, resp, upstreamURL, message)
		logger.LegacyPrintf("service.openai_gateway",
			"[OpenAI] Responses image stream upstream incomplete detected: elapsed=%dms account=%d model=%s error=%s",
			elapsed.Milliseconds(), account.ID, responseModel, message)
	}

	imageSize := strings.TrimSpace(task.SizeTier)
	if imageSize == "" {
		imageSize = strings.TrimSpace(task.Size)
	}

	imageInputCount, fileInputCount := task.ToImagesRequest().InputMediaCounts()
	return &OpenAIImageResult{
		StreamedDirect:              true,
		RequestID:                   strings.TrimSpace(resp.Header.Get("x-request-id")),
		Usage:                       usage,
		usagePresence:               usagePresence,
		Model:                       responseModel,
		UpstreamModel:               upstreamModel,
		UpstreamProtocol:            OpenAIImageProtocolResponses,
		UpstreamEndpoint:            openAIImageResponsesUpstreamEndpoint,
		ResponseHeaders:             cloneHTTPHeader(resp.Header),
		Duration:                    time.Since(startTime),
		FirstTokenMs:                firstTokenMs,
		FirstByteMs:                 firstByteTracker.Value(),
		ImageCount:                  imageCount,
		ImageInputCount:             imageInputCount,
		FileInputCount:              fileInputCount,
		ImageSize:                   imageSize,
		ImageOutputSizes:            imageSizeCounter.Sizes(),
		ReasoningEffort:             optionalTrimmedStringPtr(task.Quality),
		ResponsesFinalUsageCaptured: responsesFinalUsageCaptured,
		StreamCompleted:             streamCompleted,
		StreamIncomplete:            streamIncomplete,
		ClientDisconnected:          downstreamDisconnected,
		StreamEndReason:             streamEndReason,
		UpstreamError:               upstreamError,
		BillableFailure:             billableFailure,
		ResponseID:                  openAIResponsesNoImageResponseID(noImageInfo),
		AssistantText:               openAIResponsesNoImageText(noImageInfo),
		AssistantMessageID:          openAIResponsesNoImageMessageID(noImageInfo),
		ZeroCostSSESnapshot:         zeroCostSSECapture.Snapshot(),
	}, scanErr
}

// A usage snapshot alone is not an image artifact, even on a completed event.
func hasOpenAIImageCompletedOutput(data string) bool {
	for _, path := range []string{"b64_json", "result", "url", "data.b64_json", "data.result", "data.url"} {
		value := gjson.Get(data, path)
		if value.Type == gjson.String && strings.TrimSpace(value.Str) != "" {
			return true
		}
	}
	return false
}

func isOpenAIResponsesFinalUsageEvent(eventType string) bool {
	switch strings.TrimSpace(eventType) {
	case "response.completed", "response.done":
		return true
	default:
		return false
	}
}

func isOpenAIResponsesImageTerminalStreamEvent(eventType string, data string) bool {
	switch strings.TrimSpace(eventType) {
	case "response.completed", "response.done":
		return true
	}
	return strings.EqualFold(strings.TrimSpace(gjson.Get(data, "response.status").String()), "completed")
}

func injectOpenAIImageStreamMetadata(data string, metadata map[string]any) string {
	responsePath := gjson.Get(data, "response")
	if !responsePath.Exists() || !responsePath.IsObject() {
		return data
	}
	metadataJSON, err := json.Marshal(metadata)
	if err != nil {
		return data
	}
	result, err := sjson.Set(data, "response.metadata", json.RawMessage(metadataJSON))
	if err != nil {
		return data
	}
	return result
}

// replaceOpenAIImageStreamModelField 精确替换 SSE data JSON 里的 model 字段，
// 只替换顶层 "model" 和 "response.model"，不影响 reasoning delta 等文本内容。
func replaceOpenAIImageStreamModelField(data string, fromModel, toModel string) string {
	if !strings.Contains(data, fromModel) {
		return data
	}
	dataBytes := []byte(data)
	modelValues := gjson.GetManyBytes(dataBytes, "model", "response.model")
	replaced := data
	if modelValues[0].Exists() && modelValues[0].Str == fromModel {
		if next, err := sjson.Set(replaced, "model", toModel); err == nil {
			replaced = next
		}
	}
	if modelValues[1].Exists() && modelValues[1].Str == fromModel {
		if next, err := sjson.Set(replaced, "response.model", toModel); err == nil {
			replaced = next
		}
	}
	return replaced
}

func openAIImageStreamOutputIndex(data string) int64 {
	outputIndex := gjson.Get(data, "output_index")
	if !outputIndex.Exists() {
		return -1
	}
	return outputIndex.Int()
}

func openAIImageStreamItemID(eventType, data string) string {
	if eventType == "response.output_item.added" || eventType == "response.output_item.done" {
		if itemID := strings.TrimSpace(gjson.Get(data, "item.id").String()); itemID != "" {
			return itemID
		}
	}
	if itemID := strings.TrimSpace(gjson.Get(data, "item_id").String()); itemID != "" {
		return itemID
	}
	return strings.TrimSpace(gjson.Get(data, "item.id").String())
}

func isOpenAIImageGenerationLifecycleEvent(eventType string) bool {
	return strings.HasPrefix(strings.TrimSpace(eventType), "response.image_generation_call.")
}

// isOpenAIImageOutputAddedEvent 检测是否是图片输出占位事件。
func isOpenAIImageOutputAddedEvent(eventType, data string) bool {
	if eventType != "response.output_item.added" {
		return false
	}
	itemType := gjson.Get(data, "item.type").String()
	return itemType == "image_generation_call" || itemType == "image_generation"
}

// isOpenAIImageOutputDoneEvent 检测是否是图片输出完成事件。
func isOpenAIImageOutputDoneEvent(eventType, data string) bool {
	if eventType != "response.output_item.done" {
		return false
	}
	itemType := gjson.Get(data, "item.type").String()
	return itemType == "image_generation_call" || itemType == "image_generation"
}

func extractOpenAIResponsesNoImageGenerated(body []byte) (*openAIResponsesNoImageGeneratedError, bool) {
	if len(body) == 0 || !gjson.ValidBytes(body) {
		return nil, false
	}
	root := gjson.ParseBytes(body)
	response := root
	if nested := root.Get("response"); nested.Exists() && nested.IsObject() {
		response = nested
	}

	info := &openAIResponsesNoImageGeneratedError{
		ResponseID: strings.TrimSpace(response.Get("id").String()),
		Model:      strings.TrimSpace(response.Get("model").String()),
	}
	texts := make([]string, 0)
	appendMessage := func(message gjson.Result) {
		if !message.IsObject() || strings.TrimSpace(message.Get("type").String()) != "message" {
			return
		}
		if id := strings.TrimSpace(message.Get("id").String()); id != "" {
			info.MessageID = id
		}
		for _, part := range message.Get("content").Array() {
			if strings.TrimSpace(part.Get("type").String()) != "output_text" {
				continue
			}
			if text := strings.TrimSpace(part.Get("text").String()); text != "" {
				texts = append(texts, text)
			}
		}
	}
	for _, output := range response.Get("output").Array() {
		appendMessage(output)
	}
	appendMessage(root.Get("item"))
	if part := root.Get("part"); strings.TrimSpace(part.Get("type").String()) == "output_text" {
		if text := strings.TrimSpace(part.Get("text").String()); text != "" {
			texts = append(texts, text)
		}
	}
	if eventType := strings.TrimSpace(root.Get("type").String()); eventType == "response.output_text.done" {
		if text := strings.TrimSpace(root.Get("text").String()); text != "" {
			texts = append(texts, text)
		}
	}
	if len(texts) == 0 {
		return nil, false
	}
	info.Text = strings.TrimSpace(strings.Join(texts, "\n"))
	return info, info.Text != ""
}

func openAIResponsesNoImageText(info *openAIResponsesNoImageGeneratedError) string {
	if info == nil {
		return ""
	}
	return strings.TrimSpace(info.Text)
}

func openAIResponsesNoImageMessageID(info *openAIResponsesNoImageGeneratedError) string {
	if info == nil {
		return ""
	}
	return strings.TrimSpace(info.MessageID)
}

func openAIResponsesNoImageResponseID(info *openAIResponsesNoImageGeneratedError) string {
	if info == nil {
		return ""
	}
	return strings.TrimSpace(info.ResponseID)
}

func mergeOpenAIResponsesNoImageGeneratedInfo(current, next *openAIResponsesNoImageGeneratedError) *openAIResponsesNoImageGeneratedError {
	if next == nil {
		return current
	}
	if current == nil {
		copy := *next
		return &copy
	}
	if strings.TrimSpace(next.Text) != "" {
		current.Text = strings.TrimSpace(next.Text)
	}
	if strings.TrimSpace(next.MessageID) != "" {
		current.MessageID = strings.TrimSpace(next.MessageID)
	}
	if strings.TrimSpace(next.ResponseID) != "" {
		current.ResponseID = strings.TrimSpace(next.ResponseID)
	}
	if strings.TrimSpace(next.Model) != "" {
		current.Model = strings.TrimSpace(next.Model)
	}
	return current
}

func countOpenAIResponsesImageGenerationCalls(body []byte) int {
	if len(body) == 0 || !gjson.ValidBytes(body) {
		return 0
	}
	root := gjson.ParseBytes(body)
	response := root
	if nested := root.Get("response"); nested.Exists() && nested.IsObject() {
		response = nested
	}
	count := 0
	for _, output := range response.Get("output").Array() {
		switch strings.TrimSpace(output.Get("type").String()) {
		case "image_generation_call", "image_generation":
			count++
		}
	}
	return count
}

func rewriteOpenAIResponsesNoImageTerminalEvent(data string, responseModel string, text string) (string, error) {
	var envelope map[string]any
	if err := json.Unmarshal([]byte(data), &envelope); err != nil {
		return "", fmt.Errorf("rewrite no-image terminal event: %w", err)
	}
	response, ok := envelope["response"].(map[string]any)
	if !ok {
		response = envelope
		envelope = map[string]any{"response": response}
	}
	response["status"] = "failed"
	response["output"] = []any{}
	if strings.TrimSpace(responseModel) != "" {
		response["model"] = strings.TrimSpace(responseModel)
	}
	response["error"] = map[string]any{
		"type":    "server_error",
		"code":    "no_image_generated",
		"message": strings.TrimSpace(text),
	}
	envelope["type"] = "response.failed"
	encoded, err := json.Marshal(envelope)
	if err != nil {
		return "", fmt.Errorf("rewrite no-image terminal event: %w", err)
	}
	return string(encoded), nil
}

func extractOpenAIResponsesNoImageGeneratedFromSSE(body []byte) (*openAIResponsesNoImageGeneratedError, bool) {
	var latest *openAIResponsesNoImageGeneratedError
	for _, line := range bytes.Split(body, []byte("\n")) {
		data, ok := extractOpenAISSEDataLine(strings.TrimRight(string(line), "\r"))
		if !ok || data == "" || data == "[DONE]" {
			continue
		}
		info, found := extractOpenAIResponsesNoImageGenerated([]byte(data))
		if !found {
			if latest != nil && gjson.Valid(data) {
				payload := gjson.Parse(data)
				response := payload.Get("response")
				if response.Exists() && response.IsObject() {
					if id := strings.TrimSpace(response.Get("id").String()); id != "" {
						latest.ResponseID = id
					}
					if model := strings.TrimSpace(response.Get("model").String()); model != "" {
						latest.Model = model
					}
				}
			}
			continue
		}
		if latest == nil {
			latest = info
			continue
		}
		if info.Text != "" {
			latest.Text = info.Text
		}
		if info.MessageID != "" {
			latest.MessageID = info.MessageID
		}
		if info.ResponseID != "" {
			latest.ResponseID = info.ResponseID
		}
		if info.Model != "" {
			latest.Model = info.Model
		}
	}
	return latest, latest != nil && strings.TrimSpace(latest.Text) != ""
}

func parseOpenAIImageResponsesJSONBody(body []byte, fallbackModel string, presence ...*openAIImageUsagePresence) ([]openAIResponsesImageResult, OpenAIUsage, openAIResponsesImageResult, error) {
	responseBody := body
	if gjson.GetBytes(body, "type").String() == "response.completed" {
		if response := gjson.GetBytes(body, "response"); response.Exists() && response.Type == gjson.JSON && strings.TrimSpace(response.Raw) != "" {
			responseBody = []byte(response.Raw)
		}
	}
	if len(responseBody) == 0 || !gjson.ValidBytes(responseBody) {
		return nil, OpenAIUsage{}, openAIResponsesImageResult{}, fmt.Errorf("parse response: invalid json response")
	}

	usage, _ := extractOpenAIUsageFromJSONBytes(responseBody)
	if len(presence) > 0 && presence[0] != nil {
		*presence[0] = imageUsagePresence(openAIImageUsageValue(responseBody))
	}
	completedPayload := body
	if gjson.GetBytes(body, "type").String() != "response.completed" || !gjson.GetBytes(body, "response").Exists() {
		completedPayload = []byte(`{"type":"response.completed","response":{}}`)
		completedPayload, _ = sjson.SetRawBytes(completedPayload, "response", responseBody)
	}

	results, _, _, firstMeta, err := extractOpenAIImagesFromResponsesCompleted(completedPayload)
	if err != nil {
		return nil, OpenAIUsage{}, openAIResponsesImageResult{}, err
	}
	if meta, _, ok := extractOpenAIResponsesImageMetaFromLifecycleEvent(completedPayload); ok {
		mergeOpenAIResponsesImageMeta(&firstMeta, meta)
	}
	if strings.TrimSpace(firstMeta.Model) == "" {
		firstMeta.Model = strings.TrimSpace(fallbackModel)
	}
	for index := range results {
		mergeOpenAIResponsesImageMeta(&results[index], firstMeta)
	}
	if len(results) == 0 {
		if upstreamErr := extractOpenAIImagesUpstreamError(body); upstreamErr != nil {
			return nil, usage, firstMeta, upstreamErr
		}
		if noImageErr, ok := extractOpenAIResponsesNoImageGenerated(responseBody); ok {
			if noImageErr.Model == "" {
				noImageErr.Model = strings.TrimSpace(firstMeta.Model)
			}
			return nil, usage, firstMeta, noImageErr
		}
		return nil, usage, firstMeta, fmt.Errorf("upstream did not return image output")
	}
	return results, usage, firstMeta, nil
}
