package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

type OpenAIChatImageMaterializer interface {
	MaterializeChatImages(ctx context.Context, task *OpenAIImageTask, result *OpenAIImageResult) error
}

type openAIImageRouteAttemptBudgetContextKey struct{}

type fireFlyImageRequestRetryStateContextKey struct{}

type openAIImageRouteAttemptBudget struct {
	mu        sync.Mutex
	remaining int
}

type fireFlyImageRequestRetryState struct {
	mu sync.Mutex

	session429Configured bool
	session429Remaining  int
	session429Used       int
	freshRequired        bool
	freshDevice          *FireFlyAnonymousDevice
}

// WithOpenAIImageRequestRetryState binds all mutable FireFly retry bookkeeping
// to the standard request context. Handlers call it once before account
// selection so proxy attempts and account failover share one request-scoped
// state without concurrent gin.Context reads or writes.
func WithOpenAIImageRequestRetryState(ctx context.Context) context.Context {
	ctx, _ = ensureOpenAIImageRouteAttemptBudget(ctx, nil, fireFlyImageRouteMaxAttempts)
	ctx, _ = ensureFireFlyImageRequestRetryState(ctx)
	return ctx
}

func ensureOpenAIImageRouteAttemptBudget(ctx context.Context, _ *gin.Context, maxAttempts int) (context.Context, *openAIImageRouteAttemptBudget) {
	if ctx == nil {
		ctx = context.Background()
	}
	if budget := openAIImageRouteAttemptBudgetFromContext(ctx); budget != nil {
		return ctx, budget
	}
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	budget := &openAIImageRouteAttemptBudget{remaining: maxAttempts}
	return context.WithValue(ctx, openAIImageRouteAttemptBudgetContextKey{}, budget), budget
}

func ensureFireFlyImageRequestRetryState(ctx context.Context) (context.Context, *fireFlyImageRequestRetryState) {
	if ctx == nil {
		ctx = context.Background()
	}
	if state := fireFlyImageRequestRetryStateFromContext(ctx); state != nil {
		return ctx, state
	}
	state := &fireFlyImageRequestRetryState{}
	return context.WithValue(ctx, fireFlyImageRequestRetryStateContextKey{}, state), state
}

func fireFlyImageRequestRetryStateFromContext(ctx context.Context) *fireFlyImageRequestRetryState {
	if ctx == nil {
		return nil
	}
	state, _ := ctx.Value(fireFlyImageRequestRetryStateContextKey{}).(*fireFlyImageRequestRetryState)
	return state
}

func (s *fireFlyImageRequestRetryState) configureSession429Switches(maxSwitches int) {
	if s == nil {
		return
	}
	if maxSwitches < 0 {
		maxSwitches = 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.session429Configured {
		return
	}
	s.session429Configured = true
	s.session429Remaining = maxSwitches
}

func (s *fireFlyImageRequestRetryState) consumeSession429Switch(device *FireFlyAnonymousDevice) (used int, remaining int, ok bool) {
	if s == nil {
		return 0, 0, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.session429Configured || s.session429Remaining <= 0 {
		return s.session429Used, max(s.session429Remaining, 0), false
	}
	s.session429Remaining--
	s.session429Used++
	s.freshRequired = true
	s.freshDevice = cloneFireFlyAnonymousDeviceIdentity(device)
	return s.session429Used, s.session429Remaining, true
}

func (s *fireFlyImageRequestRetryState) freshSessionRequirement() (bool, *FireFlyAnonymousDevice) {
	if s == nil {
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.freshRequired, cloneFireFlyAnonymousDeviceIdentity(s.freshDevice)
}

func (s *fireFlyImageRequestRetryState) markFreshSessionBound() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.freshRequired = false
	s.freshDevice = nil
	s.mu.Unlock()
}

func (s *fireFlyImageRequestRetryState) session429Snapshot() (remaining int, used int, freshRequired bool) {
	if s == nil {
		return 0, 0, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.session429Remaining, s.session429Used, s.freshRequired
}

func openAIImageRouteAttemptBudgetFromContext(ctx context.Context) *openAIImageRouteAttemptBudget {
	if ctx == nil {
		return nil
	}
	budget, _ := ctx.Value(openAIImageRouteAttemptBudgetContextKey{}).(*openAIImageRouteAttemptBudget)
	return budget
}

func consumeOpenAIImageRouteAttempt(ctx context.Context) bool {
	budget := openAIImageRouteAttemptBudgetFromContext(ctx)
	if budget == nil {
		return true
	}
	budget.mu.Lock()
	defer budget.mu.Unlock()
	if budget.remaining <= 0 {
		return false
	}
	budget.remaining--
	return true
}

func openAIImageRouteAttemptsRemaining(ctx context.Context) int {
	budget := openAIImageRouteAttemptBudgetFromContext(ctx)
	if budget == nil {
		return fireFlyImageRouteMaxAttempts
	}
	budget.mu.Lock()
	defer budget.mu.Unlock()
	if budget.remaining < 0 {
		return 0
	}
	return budget.remaining
}

func openAIImageRouteAttemptBudgetExhausted(ctx context.Context) bool {
	budget := openAIImageRouteAttemptBudgetFromContext(ctx)
	if budget == nil {
		return false
	}
	budget.mu.Lock()
	defer budget.mu.Unlock()
	return budget.remaining <= 0
}

func (s *OpenAIGatewayService) ForwardOpenAIImageByRoute(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	task *OpenAIImageTask,
	plan OpenAIImageRoutePlan,
	channelMappedModel string,
) (*OpenAIForwardResult, error) {
	if s == nil {
		return nil, fmt.Errorf("openai gateway service is required")
	}
	if ctx == nil {
		return nil, fmt.Errorf("openai image upstream context is required")
	}
	if c == nil {
		return nil, fmt.Errorf("openai image request context is required")
	}
	if account == nil {
		return nil, fmt.Errorf("openai image account is required")
	}
	StartExcelDashboardImageAccount(ctx, account)
	if task == nil {
		return nil, fmt.Errorf("openai image task is required")
	}
	if openAIImageTaskUsesSeparateToolModel(task) {
		channelMappedModel = ""
	}
	if _, active := openAIImageSizeRoutingFromContext(ctx); active || openAIImageHTTPSizeAdmission(ctx) || openAIImageSizePolicyProbe(ctx) {
		local := cloneOpenAIImageTask(task)
		if strings.TrimSpace(channelMappedModel) != "" {
			local.RequestModel = channelMappedModel
		}
		if err := ValidateOpenAIImageSizeForAccount(ctx, account, local, plan); err != nil {
			return nil, err
		}
	}
	if plan.Upstream == OpenAIImageProtocolExcel {
		excelImageProcessingStartedAt(ctx, c)
	}

	if plan.Upstream != OpenAIImageProtocolExcel {
		if err := validateOpenAIImageTaskReferenceByteLimits(task); err != nil {
			return nil, err
		}
	}

	finalDownstream, err := resolveOpenAIImageOrchestratorDownstream(c, task, plan)
	if err != nil {
		return nil, err
	}
	if finalDownstream == OpenAIImageProtocolBackend {
		return nil, fmt.Errorf("unsupported openai image downstream: %q", finalDownstream)
	}

	if err := s.prepareOpenAIImagePostProcessor(ctx, account, task); err != nil {
		return nil, err
	}
	defer task.imagePostProcessor.Cancel()
	// This policy header is local-only, including permissive upstream adapters.
	if c.Request != nil {
		originalHeader := c.Request.Header
		c.Request.Header = originalHeader.Clone()
		for key := range c.Request.Header {
			if IsOpenAIImageUpscaleHeader(key) {
				delete(c.Request.Header, key)
			}
		}
		defer func() { c.Request.Header = originalHeader }()
	}
	preparedTask, err := prepareOpenAIImageRouteTextTask(task, plan.Upstream)
	if err != nil {
		return nil, err
	}
	effectiveTask := *preparedTask
	effectiveTask.Downstream = finalDownstream

	var fireFlyTiming *fireFlyAttemptTiming
	if plan.Upstream == OpenAIImageProtocolFireFly {
		ctx = WithOpenAIImageRequestRetryState(ctx)
		fireFlyTiming = newFireFlyAttemptTiming(time.Now(), effectiveTask.Stream)
		ctx = withFireFlyAttemptTiming(ctx, fireFlyTiming)
		if c.Request != nil {
			originalRequest := c.Request
			c.Request = c.Request.WithContext(ctx)
			defer func() { c.Request = originalRequest }()
		}
	}

	stopKeepalive := func() {}
	if effectiveTask.Stream && effectiveTask.imagePostProcessor != nil && (finalDownstream == OpenAIImageProtocolImages || (finalDownstream == OpenAIImageProtocolResponses && plan.Upstream != OpenAIImageProtocolResponses)) {
		preview := newOpenAIImagePreviewEmitter(c, &effectiveTask, resolveUpstreamResponseReadLimit(s.cfg))
		effectiveTask.imagePostProcessor.preview = preview
		if preview.pw == nil {
			effectiveTask.imagePostProcessor.ctx = context.WithValue(effectiveTask.imagePostProcessor.ctx, imageUpscaleStageObserverContextKey{}, preview.emitUpscaleStage)
		}
		stopKeepalive = preview.startKeepalive(s.openAIImageStreamKeepaliveInterval(ctx))
		defer stopKeepalive()
	} else if effectiveTask.Stream && finalDownstream == OpenAIImageProtocolResponses && plan.Upstream != OpenAIImageProtocolResponses {
		if progressWriter := OpenAIResponsesImageProgressWriterFromContext(ctx); progressWriter != nil {
			stopKeepalive = progressWriter.StartKeepalive(s.openAIImageStreamKeepaliveInterval(ctx))
			defer stopKeepalive()
		}
	}

	imagesResponses := plan.Upstream == OpenAIImageProtocolImages && finalDownstream == OpenAIImageProtocolResponses
	result, err := s.forwardOpenAIImageByRouteUpstream(ctx, c, account, &effectiveTask, plan.Upstream, channelMappedModel)
	if plan.Upstream == OpenAIImageProtocolFireFly {
		copyFireFlyReferenceCaches(task, &effectiveTask)
	}
	if !imagesResponses && effectiveTask.imagePostProcessor == nil {
		stopKeepalive()
	}
	if err != nil {
		if result != nil {
			if result.UpstreamProtocol == OpenAIImageProtocolBackend {
				// Retain measured usage and any partial output with one failed terminal.
				if outputErr := writeOpenAIImageBackendFailureEgress(c, &effectiveTask, result, finalDownstream, err); outputErr != nil {
					return openAIImageResultToForwardResult(&effectiveTask, result), outputErr
				}
			} else if result.ImageCount > 0 || result.BillableFailure {
				applyOpenAIImageTokenUsageFallback(&effectiveTask, result)
			}
			return openAIImageResultToForwardResult(&effectiveTask, result), err
		}
		return nil, s.mapOpenAIImageByRouteUpstreamError(ctx, c, account, plan.Upstream, channelMappedModel, err)
	}
	if result == nil {
		return nil, fmt.Errorf("openai image upstream returned no result")
	}
	applyFireFlyAttemptTimingToImageResult(result, fireFlyTiming)
	if result.UpstreamProtocol != OpenAIImageProtocolBackend {
		applyOpenAIImageTokenUsageFallback(&effectiveTask, result)
	}
	// 流式透传已完成，跳过 egress 和 object storage
	if result.StreamedDirect {
		return openAIImageResultToForwardResult(&effectiveTask, result), nil
	}
	if effectiveTask.imagePostProcessor != nil {
		effectiveTask.imagePostProcessor.preview.bindFinalImages(result.Images)
		for i := range result.Images {
			result.Images[i] = effectiveTask.imagePostProcessor.ProcessWithPreview(result.Images[i], func(original OpenAIImageArtifact) {
				effectiveTask.imagePostProcessor.preview.emit(original, i, true)
			})
		}
		result.ImageOutputSizes = make([]string, len(result.Images))
		for i, artifact := range result.Images {
			result.ImageOutputSizes[i] = artifact.outputSize
			if result.ImageOutputSizes[i] == "" {
				result.ImageOutputSizes[i] = detectOpenAIImageResultSize(artifact.B64JSON)
			}
		}
		result.ImageOutputSize = firstDisplayImageOutputSize(result.ImageOutputSizes)
		if cancelErr := effectiveTask.imagePostProcessor.ctx.Err(); cancelErr != nil {
			result.ClientDisconnected = true
			result.StreamIncomplete = effectiveTask.Stream
			result.StreamEndReason = OpenAIImageStreamEndReasonClientDisconnected
			return openAIImageResultToForwardResult(&effectiveTask, result), cancelErr
		}
		if postErr := effectiveTask.imagePostProcessor.Err(); postErr != nil {
			return openAIImageResultToForwardResult(&effectiveTask, result), postErr
		}
	}
	if shouldMaterializeOpenAIImageForObjectStorage(finalDownstream, &effectiveTask) && s.openAIChatImageObjectStorage != nil {
		if err := s.openAIChatImageObjectStorage.MaterializeChatImages(ctx, &effectiveTask, result); err != nil {
			return openAIImageResultToForwardResult(&effectiveTask, result), err
		}
	}
	forwardResult := openAIImageResultToForwardResult(&effectiveTask, result)
	// Images upstreams may return remote URLs, while Responses carries inline images.
	// Materialize default/base64 output; explicit URL output
	// retains its existing egress contract. Conversion failures keep billable usage
	// and must not enter upstream retry/failover after generation has succeeded.
	if imagesResponses && !strings.EqualFold(strings.TrimSpace(effectiveTask.ResponseFormat), "url") {
		var progress *imageProgressReporter
		if effectiveTask.Stream {
			progress = OpenAIResponsesImageProgressWriterFromContext(ctx).imagesProgressReporter()
		}
		for i := range result.Images {
			image := &result.Images[i]
			if strings.TrimSpace(image.B64JSON) != "" || strings.TrimSpace(image.URL) == "" {
				continue
			}
			if err := ctx.Err(); err != nil {
				return forwardResult, err
			}
			if isHTTPURL(strings.TrimSpace(image.URL)) {
				if err := progress.DownloadingResult(i + 1); err != nil {
					return forwardResult, err
				}
			}
			encoded, err := s.fetchOpenAIImageURLBase64(ctx, account, strings.TrimSpace(image.URL))
			if err != nil {
				_ = progress.StageFailed(false, err)
				return forwardResult, fmt.Errorf("convert upstream image %d for responses output: %w", i+1, err)
			}
			image.B64JSON = encoded
		}
		if err := progress.Completed(); err != nil {
			return forwardResult, err
		}
	}
	stopKeepalive()
	if err := validateOpenAIImageByRouteEgressCompatibility(result, finalDownstream, &effectiveTask); err != nil {
		return forwardResult, err
	}
	writeErr := writeOpenAIImageByRouteEgress(c, &effectiveTask, result, finalDownstream)
	forwardResult.Usage = result.Usage
	applyFireFlyAttemptTimingToImageResult(result, fireFlyTiming)
	applyFireFlyAttemptTimingToForwardResult(forwardResult, fireFlyTiming)
	if result.UpstreamProtocol == OpenAIImageProtocolExcel && (writeErr != nil || ctx.Err() != nil) {
		forwardResult.ClientDisconnected = true
		if writeErr == nil {
			writeErr = ctx.Err()
		}
	}
	if writeErr != nil {
		return forwardResult, writeErr
	}

	if result.UpstreamProtocol == OpenAIImageProtocolExcel && effectiveTask.Stream {
		forwardResult.StreamCompleted = true
	}
	return forwardResult, nil
}

func shouldMaterializeOpenAIImageForObjectStorage(downstream OpenAIImageProtocol, task *OpenAIImageTask) bool {
	switch downstream {
	case OpenAIImageProtocolChatCompletions:
		return true
	case OpenAIImageProtocolImages, OpenAIImageProtocolResponses:
		return task != nil && strings.EqualFold(strings.TrimSpace(task.ResponseFormat), "url")
	default:
		return false
	}
}

func resolveOpenAIImageOrchestratorDownstream(c *gin.Context, task *OpenAIImageTask, plan OpenAIImageRoutePlan) (OpenAIImageProtocol, error) {
	if task == nil {
		return "", fmt.Errorf("openai image task is required")
	}

	resolvedTask := *task
	if plan.Downstream != "" {
		resolvedTask.Downstream = plan.Downstream
	}
	if strings.TrimSpace(resolvedTask.Endpoint) == "" && c != nil && c.Request != nil && c.Request.URL != nil {
		resolvedTask.Endpoint = c.Request.URL.Path
	}
	return resolveOpenAIImageRoutePlanDownstream(&resolvedTask)
}

func (s *OpenAIGatewayService) forwardOpenAIImageByRouteUpstream(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	task *OpenAIImageTask,
	upstream OpenAIImageProtocol,
	channelMappedModel string,
) (*OpenAIImageResult, error) {
	if account != nil && account.IsBasispointsExcelShadow() && upstream != OpenAIImageProtocolExcel {
		return nil, fmt.Errorf("Excel image tasks require the Excel Images protocol")
	}
	switch upstream {
	case OpenAIImageProtocolExcel:
		return s.forwardExcelImages(ctx, c, account, task, channelMappedModel)
	case OpenAIImageProtocolBackend:
		return s.ForwardOpenAIImageToBackend(ctx, account, task, channelMappedModel)
	case OpenAIImageProtocolResponses:
		return s.ForwardOpenAIImageToResponses(ctx, c, account, task, channelMappedModel)
	case OpenAIImageProtocolImages:
		if account.IsOpenAIOAuth() {
			return s.forwardOpenAIImageToCodexImages(ctx, c, account, task, channelMappedModel)
		}
		return s.ForwardOpenAIImageToImages(ctx, c, account, task, channelMappedModel)
	case OpenAIImageProtocolFireFly:
		return s.ForwardOpenAIImageToFireFly(ctx, account, task, channelMappedModel)
	default:
		return nil, fmt.Errorf("unsupported openai image upstream: %q", upstream)
	}
}

func (s *OpenAIGatewayService) mapOpenAIImageByRouteUpstreamError(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	upstream OpenAIImageProtocol,
	channelMappedModel string,
	err error,
) error {
	if upstream != OpenAIImageProtocolFireFly || err == nil {
		return err
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if account.IsFireFlyAdobe() {
		var unknown *fireFlyImageSubmitOutcomeUnknownError
		if isFireFlyImageSubmissionAcceptedError(err) || errors.As(err, &unknown) {
			return err
		}
	}
	if isFireFlyReferenceUploadTimeoutError(err) {
		return openAIImageFireFlyReferenceUploadTimeoutRouteError(ctx, c, account, err)
	}
	if mappedErr := openAIImagesResponseHeaderTimeoutError(ctx, "firefly image upstream response header timeout", err); mappedErr != nil {
		var upstreamErr *OpenAIImagesUpstreamError
		if errors.As(err, &upstreamErr) {
			return err
		}
		return mappedErr
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if terminalErr, ok := FireFlyImageSubmitTerminalErrorDetail(err); ok {
		return s.mapFireFlyImageSubmitTerminalError(ctx, c, account, channelMappedModel, terminalErr, err)
	}
	mappedCause := err
	terminalAttempt := openAIImageRouteAttemptBudgetExhausted(ctx) || isFireFlyImageRouteTerminalError(err)
	var fireflyErr *FireFlyImageUpstreamError
	if !errors.As(mappedCause, &fireflyErr) || fireflyErr == nil {
		if !terminalAttempt && isFireFlyImageTransientDeviceAcquireError(mappedCause) {
			return s.openAIImageFireFlyTransientFailoverError(ctx, c, account, channelMappedModel, mappedCause)
		}
		if terminalAttempt {
			message := sanitizeFireFlyImageUpstreamError(mappedCause)
			if message == "" {
				message = "FireFly image route failed"
			}
			setOpsUpstreamError(c, http.StatusBadGateway, message, mappedCause.Error())
		}
		return err
	}
	upstreamErr := fireflyErr.Cause
	if upstreamErr == nil {
		upstreamErr = openAIImagesUpstreamErrorFromHTTP(fireflyErr.StatusCode, fireflyErr.Header, fireflyErr.Body)
	}
	body := openAIImagesUpstreamErrorBody(upstreamErr)
	message := upstreamErr.clientMessage()
	upstreamDetail := s.openAIImageUpstreamErrorBodyDetail(fireflyErr.Body)
	anonymousCredentialFailure := isFireFlyAnonymousCredentialFailure(fireflyErr)
	if !terminalAttempt && (anonymousCredentialFailure || s.shouldFailoverOpenAIUpstreamResponse(account, fireflyErr.StatusCode, message, body)) {
		platform := ""
		accountID := int64(0)
		accountName := ""
		if account != nil {
			platform = account.Platform
			accountID = account.ID
			accountName = account.Name
		}
		appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
			Platform:           platform,
			AccountID:          accountID,
			AccountName:        accountName,
			UpstreamStatusCode: fireflyErr.StatusCode,
			UpstreamRequestID:  upstreamErr.UpstreamRequestID,
			UpstreamURL:        openAIImagesGenerationsEndpoint,
			Kind:               "failover",
			Message:            message,
			Detail:             upstreamDetail,
		})
		var outcome openAIAccountUpstreamErrorOutcome
		if account != nil && !shouldSkipFireFlyAccountStateMutation(account, fireflyErr) {
			outcome = s.handleOpenAIImageAccountUpstreamError(ctx, account, fireflyErr.StatusCode, fireflyErr.Header, fireflyErr.Body, channelMappedModel)
		}
		return (&UpstreamFailoverError{
			Origin:                   gatewayFailureOriginFromError(err, GatewayFailureOriginUpstream),
			StatusCode:               fireflyErr.StatusCode,
			ResponseBody:             append([]byte(nil), body...),
			ResponseHeaders:          cloneHTTPHeader(fireflyErr.Header),
			RetryableOnSameAccount:   account != nil && ShouldRetryFailoverOnSameAccount(account, fireflyErr.StatusCode),
			SafeToFailoverAfterWrite: isFireFlyPreSubmissionFailoverStatus(fireflyErr.StatusCode),
			Cause:                    upstreamErr,
		}).withOpenAIAccountUpstreamErrorOutcome(outcome)
	}
	if upstreamDetail == "" {
		upstreamDetail = err.Error()
	}
	setOpsUpstreamError(c, fireflyErr.StatusCode, message, upstreamDetail)
	return upstreamErr
}

func (s *OpenAIGatewayService) mapFireFlyImageSubmitTerminalError(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	channelMappedModel string,
	terminalErr FireFlyImageSubmitTerminalError,
	originalErr error,
) error {
	cause := terminalErr.FireFlyImageTerminalCause()
	message := strings.TrimSpace(terminalErr.FireFlyImageTerminalClientMessage())
	if message == "" {
		message = sanitizeFireFlyImageUpstreamError(cause)
	}
	if message == "" {
		message = "Upstream request failed"
	}
	statusCode := terminalErr.FireFlyImageTerminalStatusCode()
	if statusCode <= 0 {
		statusCode = http.StatusBadGateway
	}
	header := terminalErr.FireFlyImageTerminalResponseHeaders()

	var fireflyErr *FireFlyImageUpstreamError
	if errors.As(cause, &fireflyErr) && fireflyErr != nil {
		upstreamErr := fireflyErr.Cause
		if upstreamErr == nil {
			upstreamErr = openAIImagesUpstreamErrorFromHTTP(fireflyErr.StatusCode, fireflyErr.Header, fireflyErr.Body)
		}
		body := openAIImagesUpstreamErrorBody(upstreamErr)
		detail := s.openAIImageUpstreamErrorBodyDetail(fireflyErr.Body)
		if s.shouldFailoverOpenAIUpstreamResponse(account, fireflyErr.StatusCode, upstreamErr.clientMessage(), body) {
			platform, accountID, accountName := "", int64(0), ""
			if account != nil {
				platform, accountID, accountName = account.Platform, account.ID, account.Name
			}
			appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
				Platform:           platform,
				AccountID:          accountID,
				AccountName:        accountName,
				UpstreamStatusCode: fireflyErr.StatusCode,
				UpstreamRequestID:  upstreamErr.UpstreamRequestID,
				UpstreamURL:        openAIImagesGenerationsEndpoint,
				Kind:               "failover",
				Message:            message,
				Detail:             detail,
			})
			var outcome openAIAccountUpstreamErrorOutcome
			if account != nil && !shouldSkipFireFlyAccountStateMutation(account, fireflyErr) {
				outcome = s.handleOpenAIImageAccountUpstreamError(ctx, account, fireflyErr.StatusCode, fireflyErr.Header, fireflyErr.Body, channelMappedModel)
			}
			return (&UpstreamFailoverError{
				Origin:                   gatewayFailureOriginFromError(originalErr, GatewayFailureOriginUpstream),
				StatusCode:               fireflyErr.StatusCode,
				ResponseBody:             append([]byte(nil), body...),
				ResponseHeaders:          cloneHTTPHeader(header),
				SafeToFailoverAfterWrite: true,
				ClientStatusCode:         statusCode,
				ClientMessage:            message,
				Cause:                    upstreamErr,
			}).withOpenAIAccountUpstreamErrorOutcome(outcome)
		}
		setOpsUpstreamError(c, statusCode, message, detail)
		return originalErr
	}

	if isFireFlySafeSubmitEstablishmentError(cause) {
		appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
			UpstreamStatusCode: http.StatusBadGateway,
			Kind:               "failover",
			Message:            message,
			Detail:             message,
		})
		return &UpstreamFailoverError{
			Origin:                   gatewayFailureOriginFromError(originalErr, GatewayFailureOriginUpstream),
			StatusCode:               http.StatusBadGateway,
			ResponseBody:             []byte(`{"error":{"type":"server_error","message":"Upstream request failed"}}`),
			SafeToFailoverAfterWrite: true,
			ClientStatusCode:         http.StatusBadGateway,
			ClientMessage:            message,
			Cause:                    cause,
		}
	}

	setOpsUpstreamError(c, statusCode, message, sanitizeFireFlyImageUpstreamError(cause))
	if c != nil {
		appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
			UpstreamStatusCode: statusCode,
			UpstreamRequestID:  header.Get("X-Request-Id"),
			Kind:               "http_error",
			Message:            message,
			Detail:             sanitizeFireFlyImageUpstreamError(cause),
		})
	}
	return originalErr
}

func isFireFlyAnonymousCredentialFailure(err *FireFlyImageUpstreamError) bool {
	if err == nil {
		return false
	}
	switch err.Category {
	case FireFlyErrorInvalidUsage, FireFlyErrorUnauthorized, FireFlyErrorTasteExhausted:
		return true
	default:
		return false
	}
}

func isFireFlyPreSubmissionFailoverStatus(statusCode int) bool {
	return statusCode == http.StatusUnauthorized || statusCode == http.StatusTooManyRequests
}

func openAIImageFireFlyReferenceUploadTimeoutRouteError(ctx context.Context, c *gin.Context, account *Account, err error) error {
	upstreamErr := &OpenAIImagesUpstreamError{
		StatusCode:       http.StatusBadGateway,
		ErrorType:        "server_error",
		Code:             fireFlyReferenceUploadTimeoutErrCode,
		Message:          "FireFly reference image upload timed out after retry attempts",
		UpstreamEndpoint: defaultFireFlyUploadImagePath,
		Cause:            err,
	}
	body := openAIImagesUpstreamErrorBody(upstreamErr)
	if openAIImageRouteAttemptBudgetExhausted(ctx) {
		setOpsUpstreamError(c, upstreamErr.StatusCode, upstreamErr.clientMessage(), err.Error())
		return upstreamErr
	}

	platform := ""
	accountID := int64(0)
	accountName := ""
	if account != nil {
		platform = account.Platform
		accountID = account.ID
		accountName = account.Name
	}
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		Platform:           platform,
		AccountID:          accountID,
		AccountName:        accountName,
		UpstreamStatusCode: upstreamErr.StatusCode,
		UpstreamURL:        upstreamErr.UpstreamEndpoint,
		Kind:               "failover",
		Message:            upstreamErr.Message,
		Detail:             err.Error(),
	})
	return &UpstreamFailoverError{
		Origin:                    gatewayFailureOriginFromError(err, GatewayFailureOriginUpstream),
		StatusCode:                upstreamErr.StatusCode,
		ResponseBody:              body,
		RetryableOnSameAccount:    account != nil && ShouldRetryFailoverOnSameAccount(account, upstreamErr.StatusCode),
		ProxyPoolTransportFailure: account != nil && account.Proxy != nil && account.Proxy.IsPool(),
		SafeToFailoverAfterWrite:  true,
		Cause:                     upstreamErr,
	}
}

func (s *OpenAIGatewayService) openAIImageUpstreamErrorBodyDetail(body []byte) string {
	if s == nil || s.cfg == nil || !s.cfg.Gateway.LogUpstreamErrorBody || len(body) == 0 {
		return ""
	}
	maxBytes := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
	if maxBytes <= 0 {
		maxBytes = 2048
	}
	return truncateString(string(body), maxBytes)
}

func shouldSkipFireFlyAccountStateMutation(account *Account, err error) bool {
	if !IsOpenAIFireFlyAccount(account) || account.IsFireFlyAdobe() || err == nil {
		return false
	}
	var fireflyErr *FireFlyImageUpstreamError
	if errors.As(err, &fireflyErr) && fireflyErr != nil {
		if isFireFlyAnonymousCredentialFailure(fireflyErr) || fireflyErr.StatusCode == http.StatusTooManyRequests {
			return true
		}
	}
	return isFireFlySessionAuthInvalidError(err)
}

func (s *OpenAIGatewayService) openAIImageFireFlyTransientFailoverError(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	channelMappedModel string,
	err error,
) error {
	upstreamErr := &OpenAIImagesUpstreamError{
		StatusCode: http.StatusBadGateway,
		ErrorType:  "server_error",
		Code:       "firefly_device_acquire_failed",
		Message:    err.Error(),
	}
	body := openAIImagesUpstreamErrorBody(upstreamErr)
	platform := ""
	accountID := int64(0)
	accountName := ""
	if account != nil {
		platform = account.Platform
		accountID = account.ID
		accountName = account.Name
	}
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		Platform:           platform,
		AccountID:          accountID,
		AccountName:        accountName,
		UpstreamStatusCode: http.StatusBadGateway,
		UpstreamURL:        fireFlyBFPEndpoint,
		Kind:               "failover",
		Message:            upstreamErr.Message,
	})
	if account != nil && !IsOpenAIFireFlyAccount(account) {
		s.handleOpenAIAccountUpstreamError(ctx, account, http.StatusBadGateway, nil, body, channelMappedModel)
	}
	return &UpstreamFailoverError{
		Origin:                 gatewayFailureOriginFromError(err, GatewayFailureOriginUpstream),
		StatusCode:             http.StatusBadGateway,
		ResponseBody:           body,
		RetryableOnSameAccount: account != nil && ShouldRetryFailoverOnSameAccount(account, http.StatusBadGateway),
		Cause:                  upstreamErr,
	}
}

func isFireFlySubmitTransientError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || isFireFlyTimeoutError(err) {
		return true
	}
	var transportErr *fireFlyTransportError
	return errors.As(err, &transportErr)
}

func isFireFlyImageTransientDeviceAcquireError(err error) bool {
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "firefly bfp capture") {
		return false
	}
	if errors.Is(err, io.EOF) {
		return true
	}
	var urlErr *url.Error
	return errors.As(err, &urlErr) && urlErr != nil && strings.EqualFold(strings.TrimSpace(urlErr.URL), fireFlyBFPEndpoint)
}

func validateOpenAIImageByRouteEgressCompatibility(result *OpenAIImageResult, downstream OpenAIImageProtocol, taskOpt ...*OpenAIImageTask) error {
	var task *OpenAIImageTask
	if len(taskOpt) > 0 {
		task = taskOpt[0]
	}
	if task != nil && strings.EqualFold(strings.TrimSpace(task.ResponseFormat), "url") {
		return nil
	}
	if result == nil || downstream != OpenAIImageProtocolResponses {
		return nil
	}
	for _, image := range result.Images {
		if strings.TrimSpace(image.B64JSON) != "" {
			continue
		}
		url := strings.TrimSpace(image.URL)
		if url == "" || isOpenAIImageBase64DataURL(url) {
			continue
		}
		return fmt.Errorf("responses image downstream cannot encode remote image URL; request base64 image output or route to images downstream")
	}
	return nil
}

func writeOpenAIImageByRouteEgress(c *gin.Context, task *OpenAIImageTask, result *OpenAIImageResult, downstream OpenAIImageProtocol) error {
	if c != nil && c.Request != nil && result != nil {
		bindAccountTestImageDeliveryMetadata(c.Request.Context(), result.Images)
	}
	switch downstream {
	case OpenAIImageProtocolResponses:
		return WriteOpenAIImageResponsesEgress(c, task, result)
	case OpenAIImageProtocolImages:
		return WriteOpenAIImageImagesEgress(c, task, result)
	case OpenAIImageProtocolChatCompletions:
		return WriteOpenAIImageChatCompletionsEgress(c, task, result)
	case OpenAIImageProtocolBackend:
		return fmt.Errorf("unsupported openai image downstream: %q", downstream)
	default:
		return fmt.Errorf("unsupported openai image downstream: %q", downstream)
	}
}

func openAIImageResultToForwardResult(task *OpenAIImageTask, result *OpenAIImageResult) *OpenAIForwardResult {
	if result == nil {
		return nil
	}

	model := strings.TrimSpace(result.Model)
	if model == "" && task != nil {
		model = strings.TrimSpace(task.Model)
	}
	imageCount := result.ImageCount
	if imageCount <= 0 {
		imageCount = len(result.Images)
	}
	stream := false
	var requestedReasoningEffort *string
	if task != nil {
		stream = task.Stream
		requestedReasoningEffort = task.RequestedReasoningEffort()
	}

	imageInputCount := result.ImageInputCount
	fileInputCount := result.FileInputCount
	if task != nil && imageInputCount == 0 && fileInputCount == 0 {
		imageInputCount, fileInputCount = task.ToImagesRequest().InputMediaCounts()
	}

	imageOutputSize := strings.TrimSpace(result.ImageOutputSize)
	if imageOutputSize == "" {
		imageOutputSize = largestDisplayImageOutputSize(result.ImageOutputSizes)
		if result.imageInputSizeCaptured {
			imageOutputSize = firstDisplayImageOutputSize(result.ImageOutputSizes)
		}
	}
	return &OpenAIForwardResult{
		RequestID:                     strings.TrimSpace(result.RequestID),
		ResponseID:                    strings.TrimSpace(result.ResponseID),
		Usage:                         result.Usage,
		measuredImageUsage:            result.measuredImageUsage,
		webBackendTextImage:           result.webBackendTextImage,
		imageUsagePresence:            result.usagePresence,
		Model:                         model,
		UpstreamModel:                 strings.TrimSpace(result.UpstreamModel),
		BillingModel:                  result.BillingModel,
		UpstreamResponseModel:         result.UpstreamResponseModel,
		UpstreamResponseModelConflict: result.UpstreamResponseModelConflict,
		UpstreamHeaders:               cloneHTTPHeader(result.ResponseHeaders),
		UpstreamEndpoint:              strings.TrimSpace(result.UpstreamEndpoint),
		ReasoningEffort:               cloneOpenAIImageStringPtr(result.ReasoningEffort),
		RequestedReasoningEffort:      requestedReasoningEffort,
		Stream:                        stream,
		ResponseHeaders:               cloneHTTPHeader(result.ResponseHeaders),
		Duration:                      result.Duration,
		FirstTokenMs:                  cloneOpenAIImageIntPtr(result.FirstTokenMs),
		FirstByteMs:                   cloneOpenAIImageIntPtr(result.FirstByteMs),
		StreamFirstEventMs:            cloneOpenAIImageIntPtr(result.StreamFirstEventMs),
		ImageEndpoint:                 task != nil && task.Downstream == OpenAIImageProtocolImages,
		ImageCount:                    imageCount,
		ImageInputCount:               imageInputCount,
		FileInputCount:                fileInputCount,
		ImageSize:                     strings.TrimSpace(result.ImageSize),
		ImageInputSize:                strings.TrimSpace(result.ImageInputSize),
		imageInputSizeCaptured:        result.imageInputSizeCaptured,
		ImageOutputSize:               imageOutputSize,
		ImageOutputSizes:              append([]string(nil), result.ImageOutputSizes...),
		ImageTokenInputSizes:          append([]string(nil), result.ImageTokenInputSizes...),
		ImageTokenOutputSizes:         append([]string(nil), result.ImageTokenOutputSizes...),
		UpstreamError:                 result.UpstreamError,
		BillableFailure:               result.BillableFailure,
		ZeroCostSSESnapshot:           result.ZeroCostSSESnapshot,
		ResponsesFinalUsageCaptured:   result.ResponsesFinalUsageCaptured,
		StreamCompleted:               result.StreamCompleted,
		StreamIncomplete:              result.StreamIncomplete,
		ClientDisconnected:            result.ClientDisconnected,
		StreamEndReason:               result.StreamEndReason,
	}
}
