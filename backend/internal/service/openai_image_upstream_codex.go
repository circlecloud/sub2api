package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

type openAIImageRouteObserverKey struct{}

const openAIImageNativeHeartbeatBytesKey = "openai_image_native_heartbeat_bytes"

// Scoped to one native reader invocation; only confirmed heartbeat bytes survive attempts.
type openAIImageNativeAttempt struct {
	task           *OpenAIImageTask
	result         *OpenAIImageResult
	businessOutput bool
	safeToFailover bool
}

func notifyOpenAIImageRoute(ctx context.Context, endpoint string, fallbackStatus int) {
	if observer, ok := ctx.Value(openAIImageRouteObserverKey{}).(func(string, int)); ok {
		observer(endpoint, fallbackStatus)
	}
}

// Native Images uses the selected account's mapping exactly once. Bound
// references and files retain the protocol that owns their upstream identity.
func canUseOpenAICodexImages(task *OpenAIImageTask, account *Account) bool {
	if task == nil || account == nil || account.IsBasispointsExcelShadow() || !account.IsOpenAIOAuth() || !account.IsOpenAIOAuthPaidImagePlan() || account.ResolveOpenAIWebBackendRoute() != OpenAIImagesOAuthRouteResponses {
		return false
	}
	compatibleDownstream := task.Downstream == OpenAIImageProtocolImages ||
		(task.Downstream == OpenAIImageProtocolResponses && isOpenAIImageAnimatedOrVectorFormat(task.OutputFormat))
	if !compatibleDownstream || task.OpenAIImagePreuploadBinding() != nil || openAIImageTaskHasFileReference(task) {
		return false
	}
	// Native Codex Images remains the primary OAuth route even when the request
	// carries controls that Responses cannot faithfully reproduce. Fallback is
	// intentionally gated separately to real 404/405 no-output responses.
	model := resolveOpenAIImageTaskRequestModel(task)
	return usesCodexDirectImages(resolveOpenAIImageNativeAPIUpstreamModel(account, model))
}

func canFallbackCodexImagesToResponses(task *OpenAIImageTask) bool {
	// Responses currently cannot faithfully represent these explicit controls.
	return task != nil && task.OpenAIImagePreuploadBinding() == nil && task.InputFidelity == "" && !openAIImagesRequestRequiresNativeEndpoint(task.ToImagesRequest()) && !openAIImageTaskHasFileReference(task)
}

func (s *OpenAIGatewayService) forwardOpenAIImageToCodexImages(ctx context.Context, c *gin.Context, account *Account, task *OpenAIImageTask, mapped string) (result *OpenAIImageResult, resultErr error) {
	if task == nil || c == nil || c.Request == nil || ctx == nil {
		return nil, fmt.Errorf("Codex Images requires a task and request context")
	}
	// Carry the channel name into both adapters before the selected account's
	// mapping; arbitrary aliases must not disappear on the Responses attempt.
	local := *task
	if mapped = strings.TrimSpace(mapped); mapped != "" {
		local.RequestModel = mapped
	}
	task = &local
	if task.Downstream == OpenAIImageProtocolResponses && isOpenAIImageAnimatedOrVectorFormat(task.OutputFormat) {
		// Downstream Responses may stream progress; the native Images request
		// itself must remain a single buffered GIF/SVG result.
		task.Stream = false
		task.PartialImages = nil
	}
	if !canUseOpenAICodexImages(task, account) {
		model := resolveOpenAIImageNativeAPIUpstreamModel(account, resolveOpenAIImageTaskRequestModel(task))
		if requiresCodexDirectImages(model) {
			return nil, fmt.Errorf("image model %s requires the native Images endpoint and cannot use Codex Responses", model)
		}
		return s.ForwardOpenAIImageToResponses(ctx, c, account, task, "")
	}
	inputSize := task.imageInputSize()
	task.normalize()
	model := resolveOpenAIImageNativeAPIUpstreamModel(account, resolveOpenAIImageTaskRequestModel(task))
	prepared, prepareErr := PrepareOpenAIImageTaskQualityForUpstream(task, model, OpenAIImageProtocolImages)
	if prepareErr != nil {
		return nil, prepareErr
	}
	task = prepared
	parsed := task.ToImagesRequest()
	// The normalized prompt is canonical for both protocols, including suffixes.
	parsed.Body = nil
	body, target, err := buildOpenAIImageCodexUpstreamPayload(task, parsed, model)
	if err != nil {
		return nil, err
	}
	token, _, err := s.GetAccessToken(ctx, account)
	if err != nil {
		return nil, err
	}
	upstreamCtx, release := detachStreamUpstreamContext(ctx, task.Stream)
	defer release()
	upstreamCtx, cancel := context.WithCancel(upstreamCtx)
	defer cancel()
	req, err := s.buildUpstreamRequest(withOpenAIImagesSelfBuiltRequest(upstreamCtx), c, account, body, token, true, parsed.StickySessionSeed(), false)
	if err != nil {
		return nil, err
	}
	req.URL, err = url.Parse(target)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Del("OpenAI-Beta")
	if task.Stream {
		req.Header.Set("Accept", "text/event-stream")
	}
	endpoint := req.URL.Path
	SetActualOpenAIUpstreamEndpoint(c, endpoint)
	notifyOpenAIImageRoute(ctx, endpoint, 0)
	SetOpsUpstreamModel(c, model)
	proxy, err := s.resolveOpenAIRequestProxyURL(ctx, account, req)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	resp, err := s.doOpenAIImageResponsesUpstream(req, proxy, account)
	SetOpsLatencyMs(c, OpsUpstreamLatencyMsKey, time.Since(start).Milliseconds())
	if err != nil {
		return nil, s.handleOpenAIUpstreamTransportError(ctx, c, account, err, false)
	}
	if resp == nil {
		return nil, fmt.Errorf("empty Codex Images response")
	}
	defer resp.Body.Close()
	tracker := trackResponseFirstByte(resp, start)
	defer func() {
		if resp.StatusCode < http.StatusBadRequest {
			tracker.applyImageTiming(result)
		}
	}()
	if resp.StatusCode >= 400 {
		body := s.readUpstreamErrorBody(resp)
		_ = resp.Body.Close()
		if !requiresCodexDirectImages(model) && (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed) && ctx.Err() == nil && c.Request.Context().Err() == nil && !OpenAIImageStreamHasDownstreamOutput(c) && canFallbackCodexImagesToResponses(task) && !isEventStreamResponse(resp.Header) && !looksLikeOpenAIImageResponsesSSEBody(body) && !gjson.GetBytes(body, "usage").Exists() && !gjson.GetBytes(body, "data").Exists() {
			notifyOpenAIImageRoute(ctx, openAIImageResponsesUpstreamEndpoint, resp.StatusCode)
			SetActualOpenAIUpstreamEndpoint(c, openAIImageResponsesUpstreamEndpoint)
			return s.ForwardOpenAIImageToResponses(ctx, c, account, task, "")
		}
		body = s.redactAgentIdentitySensitiveBody(upstreamCtx, account, body)
		upstreamErr := openAIImagesUpstreamErrorFromHTTP(resp.StatusCode, resp.Header, body)
		upstreamErr.UpstreamEndpoint = endpoint
		usage, _ := codexDirectImagesUsage(body)
		images := collectOpenAIImageArtifactsFromJSONArray(gjson.GetBytes(body, "data"), task)
		count := len(images)
		if count > 0 || usage.InputTokens > 0 || usage.OutputTokens > 0 {
			return &OpenAIImageResult{
				Images: images, ImageCount: count, Usage: usage, Model: task.Model,
				ImageInputSize: inputSize, imageInputSizeCaptured: true,
				ImageOutputSizes: collectOpenAIResponseImageOutputSizesFromJSONBytes(body),
				usagePresence:    nativeImageUsagePresence(openAIImageUsageValue(body)),
				UpstreamModel:    model, UpstreamProtocol: OpenAIImageProtocolImages,
				UpstreamEndpoint: endpoint, RequestID: resp.Header.Get("x-request-id"),
				ResponseHeaders: cloneHTTPHeader(resp.Header), Duration: time.Since(start),
				UpstreamError: true, BillableFailure: true,
			}, upstreamErr
		}
		if s.shouldFailoverOpenAIUpstreamResponse(account, resp.StatusCode, upstreamErr.clientMessage(), body) {
			failover := s.newOpenAIImagesUpstreamFailoverError(ctx, account, resp.StatusCode, resp.Header, body, model, ShouldRetryFailoverOnSameAccount(account, resp.StatusCode))
			failover.UpstreamEndpoint = endpoint
			return nil, failover
		}
		return nil, upstreamErr
	}
	inputs, files := parsed.InputMediaCounts()
	result = &OpenAIImageResult{Model: task.Model, UpstreamModel: model, UpstreamProtocol: OpenAIImageProtocolImages, UpstreamEndpoint: endpoint, RequestID: resp.Header.Get("x-request-id"), ResponseHeaders: cloneHTTPHeader(resp.Header), ImageInputCount: inputs, FileInputCount: files, ImageSize: task.SizeTier, ImageInputSize: inputSize, imageInputSizeCaptured: true, ReasoningEffort: optionalTrimmedStringPtr(task.Quality)}
	beginUpstreamResponseModelObservation(c)
	defer func() {
		if result == nil {
			return
		}
		result.Duration = time.Since(start)
		result.UpstreamResponseModel = observedUpstreamResponseModel(c)
		result.UpstreamResponseModelConflict = observedUpstreamResponseModelConflict(c)
	}()
	if task.Stream && isEventStreamResponse(resp.Header) {
		result.StreamedDirect = true
		attempt := &openAIImageNativeAttempt{task: task, result: result}
		result.Usage, result.ImageCount, result.ImageOutputSizes, result.FirstTokenMs, err = s.handleOpenAIImagesStreamingResponse(resp, c, start, parsed, account, attempt)
		result.StreamCompleted = err == nil
		result.StreamIncomplete = err != nil
		result.UpstreamError = err != nil
		result.ClientDisconnected = result.ClientDisconnected || c.Request.Context().Err() != nil
		if err != nil {
			result.StreamEndReason = OpenAIImageStreamEndReasonUpstreamError
			// A server error received before any downstream flush is still a
			// failover-eligible upstream failure; preserve its typed semantics.
			if attempt.safeToFailover && result.ImageCount == 0 && result.Usage.InputTokens == 0 && result.Usage.OutputTokens == 0 {
				var upstreamErr *OpenAIImagesUpstreamError
				if errors.As(err, &upstreamErr) && s.shouldFailoverOpenAIImagesSSEUpstreamError(account, upstreamErr) {
					failover := s.newOpenAIImagesUpstreamFailoverError(ctx, account, upstreamErr.StatusCode, resp.Header, openAIImagesUpstreamErrorBody(upstreamErr), model, ShouldRetryFailoverOnSameAccount(account, upstreamErr.StatusCode))
					failover.UpstreamEndpoint = endpoint
					failover.SafeToFailoverAfterWrite = true
					return nil, failover
				}
			}
		} else {
			result.StreamEndReason = OpenAIImageStreamEndReasonCompleted
		}
		if result.ClientDisconnected {
			result.StreamEndReason = OpenAIImageStreamEndReasonClientDisconnected
		}
		result.BillableFailure = err != nil && (result.ImageCount > 0 || result.Usage.InputTokens > 0 || result.Usage.OutputTokens > 0)
		if err != nil && attempt.safeToFailover && !result.BillableFailure {
			return nil, err
		}
		return result, err
	}
	responseBody, err := ReadUpstreamResponseBody(resp.Body, s.cfg, nil, nil)
	result.ClientDisconnected = c.Request.Context().Err() != nil
	if err != nil {
		if result.ClientDisconnected {
			result.StreamEndReason = OpenAIImageStreamEndReasonClientDisconnected
			return result, err
		}
		return nil, newOpenAIUpstreamStreamReadError(err)
	}
	result.Usage, _ = codexDirectImagesUsage(responseBody)
	result.usagePresence = nativeImageUsagePresence(openAIImageUsageValue(responseBody))
	images, err := parseCodexDirectImagesResponse(responseBody)
	if err != nil && !gjson.ValidBytes(responseBody) {
		err = newOpenAIUpstreamStreamReadError(err)
	}
	if observer := upstreamResponseModelObserverFromContext(c); observer != nil {
		observer.Observe(gjson.GetBytes(responseBody, "model").String(), true)
		for _, image := range images {
			observer.Observe(image.Model, true)
		}
	}
	for _, image := range images {
		result.Images = append(result.Images, OpenAIImageArtifact{B64JSON: image.Result, URL: image.URL, RevisedPrompt: image.RevisedPrompt, OutputFormat: firstNonEmpty(image.OutputFormat, task.OutputFormat), MIMEType: openAIImageOutputMIMEType(firstNonEmpty(image.OutputFormat, task.OutputFormat)), sourceItemID: image.sourceItemID, sourceOutputIndex: cloneOpenAIImageIntPtr(image.sourceOutputIndex)})
		size := detectOpenAIImageResultSize(image.Result)
		if size == "" {
			size = image.Size
		}
		result.ImageOutputSizes = append(result.ImageOutputSizes, size)
	}
	if err != nil && len(result.Images) == 0 {
		result.Images = collectOpenAIImageArtifactsFromJSONArray(gjson.GetBytes(responseBody, "data"), task, gjson.GetBytes(responseBody, "output_format").String())
		result.ImageOutputSizes = collectOpenAIResponseImageOutputSizesFromJSONBytes(responseBody)
	}
	result.ImageCount = len(result.Images)
	result.UpstreamError = err != nil
	result.BillableFailure = err != nil && (result.ImageCount > 0 || result.Usage.InputTokens > 0 || result.Usage.OutputTokens > 0)
	if err != nil && !result.BillableFailure && !result.ClientDisconnected {
		var upstreamErr *OpenAIImagesUpstreamError
		if errors.As(err, &upstreamErr) && s.shouldFailoverOpenAIImagesSSEUpstreamError(account, upstreamErr) {
			failover := s.newOpenAIImagesUpstreamFailoverError(ctx, account, upstreamErr.StatusCode, resp.Header, responseBody, model, ShouldRetryFailoverOnSameAccount(account, upstreamErr.StatusCode))
			failover.UpstreamEndpoint = endpoint
			return nil, failover
		}
		return nil, err
	}
	return result, err
}
