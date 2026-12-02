package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image/gif"
	_ "image/png"
	"io"
	"math"
	"mime"
	"net"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	webpencoder "github.com/deepteams/webp"
	"github.com/tidwall/gjson"
	_ "golang.org/x/image/webp"
)

const (
	fireFlyImageRouteMaxAttempts         = 2
	fireFlyAnonymousSessionMaxAttempts   = 2
	fireFlyReferenceUploadMaxAttempts    = 4
	fireFlyReferenceUploadTimeout        = 15 * time.Second
	fireFlyReferenceUploadBackoffBase    = 100 * time.Millisecond
	fireFlyReferenceUploadBackoffMax     = 800 * time.Millisecond
	fireFlyReferenceUploadRetryAfterMax  = 5 * time.Second
	fireFlyReferenceUploadTimeoutErrCode = "firefly_reference_upload_timeout"
)

type fireFlyReferenceUploadWaitFunc func(ctx context.Context, delay time.Duration) error

type fireFlyImageRouteBudgetExhaustedError struct {
	Err error
}

type fireFlyReferenceUploadTimeoutError struct{}

func (*fireFlyReferenceUploadTimeoutError) Error() string {
	return "firefly reference image upload timed out after retry attempts"
}

func (e *fireFlyReferenceUploadTimeoutError) ProxyPoolNetworkError() bool { return e != nil }

func isFireFlyReferenceUploadTimeoutError(err error) bool {
	var timeoutErr *fireFlyReferenceUploadTimeoutError
	return errors.As(err, &timeoutErr)
}

func (e *fireFlyImageRouteBudgetExhaustedError) Error() string {
	if e == nil || e.Err == nil {
		return "firefly image route attempt budget exhausted"
	}
	return e.Err.Error()
}

func (e *fireFlyImageRouteBudgetExhaustedError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func (e *fireFlyImageRouteBudgetExhaustedError) ProxyPoolStatusCode() int { return 0 }

func (e *fireFlyImageRouteBudgetExhaustedError) ProxyPoolNetworkError() bool { return false }

type fireFlyImageSubmissionAcceptedError struct {
	Err error
}

func (e *fireFlyImageSubmissionAcceptedError) Error() string {
	if e == nil || e.Err == nil {
		return "firefly image request failed after submit was accepted"
	}
	return e.Err.Error()
}

func (e *fireFlyImageSubmissionAcceptedError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func (e *fireFlyImageSubmissionAcceptedError) ProxyPoolStatusCode() int { return 0 }

func (e *fireFlyImageSubmissionAcceptedError) ProxyPoolNetworkError() bool { return false }

type fireFlyImageSubmitOutcomeUnknownError struct {
	Err error
}

func (e *fireFlyImageSubmitOutcomeUnknownError) Error() string {
	if e == nil || e.Err == nil {
		return "firefly image submit outcome is unknown"
	}
	return e.Err.Error()
}

func (e *fireFlyImageSubmitOutcomeUnknownError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func (e *fireFlyImageSubmitOutcomeUnknownError) ProxyPoolStatusCode() int { return 0 }

func (e *fireFlyImageSubmitOutcomeUnknownError) ProxyPoolNetworkError() bool { return false }

type FireFlyImageSubmitTerminalError interface {
	error
	FireFlyImageTerminalStatusCode() int
	FireFlyImageTerminalResponseHeaders() http.Header
	FireFlyImageTerminalCause() error
	FireFlyImageTerminalClientMessage() string
}

type fireFlyImageSubmitTerminalError struct {
	message    string
	cause      error
	statusCode int
	header     http.Header
}

func newFireFlyImageSubmitTerminalError(cause error) error {
	if cause == nil {
		return nil
	}
	message := sanitizeFireFlyImageUpstreamError(cause)
	if strings.TrimSpace(message) == "" {
		message = "Upstream request failed"
	}
	statusCode := http.StatusBadGateway
	var header http.Header
	var upstreamErr *FireFlyImageUpstreamError
	if errors.As(cause, &upstreamErr) && upstreamErr != nil {
		if upstreamErr.StatusCode > 0 {
			statusCode = upstreamErr.StatusCode
		}
		header = fireFlyImageTerminalResponseHeaders(upstreamErr.Header)
		if upstreamErr.StatusCode >= http.StatusInternalServerError {
			message = fmt.Sprintf("HTTP %d: %s", upstreamErr.StatusCode, message)
		}
	}
	return &fireFlyImageSubmitTerminalError{message: message, cause: cause, statusCode: statusCode, header: header}
}

func (e *fireFlyImageSubmitTerminalError) Error() string {
	if e == nil {
		return ""
	}
	return e.message
}

func (e *fireFlyImageSubmitTerminalError) ProxyPoolStatusCode() int { return 0 }

func (e *fireFlyImageSubmitTerminalError) ProxyPoolNetworkError() bool {
	return e != nil && isFireFlySafeSubmitEstablishmentError(e.cause)
}

func (e *fireFlyImageSubmitTerminalError) FireFlyImageTerminalStatusCode() int {
	if e == nil || e.statusCode <= 0 {
		return http.StatusBadGateway
	}
	return e.statusCode
}

func (e *fireFlyImageSubmitTerminalError) FireFlyImageTerminalResponseHeaders() http.Header {
	if e == nil {
		return nil
	}
	return cloneHTTPHeader(e.header)
}

func (e *fireFlyImageSubmitTerminalError) FireFlyImageTerminalCause() error {
	if e == nil {
		return nil
	}
	return e.cause
}

func (e *fireFlyImageSubmitTerminalError) FireFlyImageTerminalClientMessage() string {
	if e == nil {
		return ""
	}
	return e.message
}

func fireFlyImageTerminalResponseHeaders(header http.Header) http.Header {
	if len(header) == 0 {
		return nil
	}
	filtered := make(http.Header)
	for _, name := range []string{"Retry-After", "X-Request-Id", "Request-Id"} {
		for _, value := range header.Values(name) {
			if value = strings.TrimSpace(value); value != "" {
				filtered.Add(name, value)
			}
		}
	}
	if len(filtered) == 0 {
		return nil
	}
	return filtered
}

func FireFlyImageSubmitTerminalErrorDetail(err error) (FireFlyImageSubmitTerminalError, bool) {
	var terminalErr FireFlyImageSubmitTerminalError
	if !errors.As(err, &terminalErr) || terminalErr == nil {
		return nil, false
	}
	return terminalErr, true
}

func fireFlyImageSubmitTerminalCause(err error) error {
	terminalErr, ok := FireFlyImageSubmitTerminalErrorDetail(err)
	if !ok {
		return nil
	}
	return terminalErr.FireFlyImageTerminalCause()
}

func FireFlyImageTerminalClientMessage(err error) (string, bool) {
	terminalErr, ok := FireFlyImageSubmitTerminalErrorDetail(err)
	if !ok {
		return "", false
	}
	message := strings.TrimSpace(terminalErr.FireFlyImageTerminalClientMessage())
	if message == "" {
		message = "Upstream request failed"
	}
	return message, true
}

func isFireFlyImageSubmissionAcceptedError(err error) bool {
	var acceptedErr *fireFlyImageSubmissionAcceptedError
	return errors.As(err, &acceptedErr)
}

func isFireFlyImageRouteTerminalError(err error) bool {
	if isFireFlyImageSubmissionAcceptedError(err) || isFireFlyDownloadArtifactError(err) {
		return true
	}
	var submitTerminalErr *fireFlyImageSubmitTerminalError
	if errors.As(err, &submitTerminalErr) {
		return true
	}
	var unknownErr *fireFlyImageSubmitOutcomeUnknownError
	return errors.As(err, &unknownErr)
}

func markFireFlyImageSubmissionAcceptedError(ctx context.Context, err error) error {
	if err == nil || isFireFlyImageSubmissionAcceptedError(err) {
		return err
	}
	if mappedErr := openAIImagesResponseHeaderTimeoutError(ctx, "firefly image request failed after submit was accepted", err); mappedErr != nil {
		if ctx != nil && ctx.Err() != nil {
			return mappedErr
		}
		return &fireFlyImageSubmissionAcceptedError{Err: mappedErr}
	}
	return &fireFlyImageSubmissionAcceptedError{Err: err}
}

func submitFireFlyImageWithRouteRetry(
	client *FireFlyImageClient,
	httpCtx context.Context,
	account *Account,
	token string,
	guestID string,
	arp string,
	payload *FireFlyGenerateRequest,
	settings *FireFlySettings,
) (*FireFlySubmitResponse, FireFlyRequestMeta, error) {
	if client == nil {
		return nil, FireFlyRequestMeta{}, newFireFlyImageSubmitTerminalError(fmt.Errorf("firefly image upstream transport is not configured"))
	}
	var meta FireFlyRequestMeta
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		submit, attemptMeta, err := client.SubmitWithMeta(httpCtx, account, token, guestID, arp, payload, settings)
		meta = attemptMeta
		if err == nil {
			return submit, meta, nil
		}
		lastErr = err
		if !account.IsFireFlyAdobe() && attempt == 0 && isFireFlyRouteSubmitRetryableError(err) {
			continue
		}
		break
	}
	if account.IsFireFlyAdobe() {
		var responseErr *FireFlyImageUpstreamError
		rejected := errors.As(lastErr, &responseErr) && responseErr.StatusCode >= 400 && responseErr.StatusCode < 500
		if !rejected && !isFireFlySafeSubmitEstablishmentError(lastErr) {
			return nil, meta, &fireFlyImageSubmitOutcomeUnknownError{Err: lastErr}
		}
	}
	if errors.Is(lastErr, context.Canceled) {
		return nil, meta, lastErr
	}
	if errors.Is(lastErr, context.DeadlineExceeded) {
		return nil, meta, &fireFlyImageSubmitOutcomeUnknownError{Err: lastErr}
	}
	if _, ok := AsUpstreamResponseHeaderTimeoutError(lastErr); ok {
		return nil, meta, lastErr
	}
	if errors.Is(lastErr, io.EOF) || errors.Is(lastErr, io.ErrUnexpectedEOF) {
		return nil, meta, &fireFlyImageSubmitOutcomeUnknownError{Err: lastErr}
	}
	return nil, meta, newFireFlyImageSubmitTerminalError(lastErr)
}

func (s *OpenAIGatewayService) ForwardOpenAIImageToFireFly(
	ctx context.Context,
	account *Account,
	task *OpenAIImageTask,
	channelMappedModel string,
) (result *OpenAIImageResult, err error) {
	if s == nil {
		return nil, fmt.Errorf("openai gateway service is required")
	}
	if ctx == nil {
		return nil, fmt.Errorf("firefly image context is required")
	}
	routeBudgetProvided := openAIImageRouteAttemptBudgetFromContext(ctx) != nil
	ctx, _ = ensureOpenAIImageRouteAttemptBudget(ctx, nil, fireFlyImageRouteMaxAttempts)
	ctx, requestRetryState := ensureFireFlyImageRequestRetryState(ctx)
	if task == nil {
		return nil, fmt.Errorf("openai image task is required")
	}
	if !IsOpenAIFireFlyAccount(account) {
		return nil, fmt.Errorf("firefly image upstream requires a firefly account")
	}
	if account.IsFireFlyAdobe() {
		if s.fireFlyAdobeAuth == nil {
			return nil, ErrFireFlyAdobeConfiguration
		}
		account, err = s.fireFlyAdobeAuth.accounts.GetByID(ctx, account.ID)
		if err != nil {
			return nil, err
		}
		if !account.IsFireFlyAdobe() {
			return nil, ErrFireFlyAdobeConflict
		}
	}
	task.normalize()
	parsed := task.ToImagesRequest()
	if parsed == nil {
		return nil, fmt.Errorf("failed to build firefly images request")
	}
	if err := validateFireFlyImageRequestSupported(parsed); err != nil {
		return nil, err
	}
	if account.IsFireFlyAdobe() && parsed.N > 1 {
		return nil, fmt.Errorf("Adobe login supports one image per request")
	}
	requestModel := resolveFireFlyImageRequestModel(task, channelMappedModel)
	if strings.TrimSpace(requestModel) == "" {
		return nil, fmt.Errorf("firefly image model is required")
	}
	fireFlySettings, err := s.resolveFireFlySettings(ctx)
	if err != nil {
		return nil, err
	}
	fireFlySettings = resolveFireFlyClientSettings(fireFlySettings)
	notifyOpenAIImageRoute(ctx, fireFlyEndpointPath(fireFlySettings.GeneratePath), 0)
	requestRetryState.configureSession429Switches(fireFlySettings.Session429Switches)
	modelID, modelVersion, upstreamModel := resolveFireFlyNativeModel(account, requestModel, fireFlySettings)
	prepared, prepareErr := PrepareOpenAIImageTaskQualityForUpstream(task, upstreamModel, OpenAIImageProtocolFireFly)
	if prepareErr != nil {
		return nil, prepareErr
	}
	originalTask := task
	task = prepared
	defer func() { copyFireFlyReferenceCaches(originalTask, task) }()
	parsed = task.ToImagesRequest()
	client := s.fireFlyImageClientForRequest()
	if client == nil {
		return nil, fmt.Errorf("firefly image upstream transport is not configured")
	}
	pool := s.fireFlyAnonymousPoolForRequest()
	poolMode := normalizeFireFlySessionPoolMode(fireFlySettings.SessionPoolMode)

	ctx, attemptTiming := ensureFireFlyAttemptTiming(ctx, task.Stream)
	startTime := attemptTiming.startedAt
	progress := newImageProgressReporter(ctx)
	progress.AppendRouteMetadata(map[string]any{
		"route":      string(OpenAIImageProtocolFireFly),
		"account":    account.Name,
		"account_id": account.ID,
		"model":      requestModel,
		"upstream":   fireFlyEndpointPath(fireFlySettings.GeneratePath),
	})
	if err := progress.AcquiringSession(); err != nil {
		return nil, err
	}

	var session *FireFlyAnonymousSession
	var identity *fireFlyRequestIdentity
	var adobeExecutor fireFlyHTTPExecutor
	adobeExecutorProxy := ""
	adobeRecovered := false
	recoverAdobe := func(recoveryCtx context.Context, cause error) bool {
		if !account.IsFireFlyAdobe() || adobeRecovered || !isFireFlyAdobeAuthenticationError(cause) {
			return false
		}
		adobeRecovered = true
		fresh, refreshErr := s.fireFlyAdobeAuth.EnsureIdentity(recoveryCtx, account.ID, true)
		if refreshErr != nil {
			return false
		}
		// A replaced identity must never take over an already submitted task.
		if identity != nil && identity.NonceID != fresh.UserID {
			return false
		}
		identity.Token, identity.NonceID = fresh.AccessToken, fresh.UserID
		return true
	}
	var attemptTask *OpenAIImageTask
	var attemptParsed *OpenAIImagesRequest
	var payload *FireFlyGenerateRequest
	var pollURL string
	var presignedURLs []string
	var images []OpenAIImageArtifact
	downloadIndex := 0
	invalidSessionAttempts := 0
	requestFixedProxyURL, requestProxyFixed := fireFlyFixedProxyURL(ctx)
	maxProxyAttempts := proxyPoolMaxDistinctTries(account.Proxy)
	if requestProxyFixed {
		maxProxyAttempts = 1
	}
	retryTotal := maxProxyAttempts - 1
	if retryTotal < 0 {
		retryTotal = 0
	}
	submissionAccepted := false
	releaseSkipConsume := false
	finalProxyURL := ""
	acquiringSession := true
	waitingForResult := false
	previousAttemptProxyURL := ""
	var pendingProxyRetry struct {
		err   error
		retry int
	}

	defer func() {
		if adobeExecutor != nil {
			adobeExecutor.CloseIdleConnections()
		}
		if attemptTask != nil {
			copyFireFlyReferenceCaches(task, attemptTask)
		}
		releaseErr := err
		if terminalCause := fireFlyImageSubmitTerminalCause(err); terminalCause != nil {
			releaseErr = terminalCause
		}
		releaseFireFlyAnonymousSession(pool, account.ID, session, releaseErr, submissionAccepted, poolMode, releaseSkipConsume)
		if session != nil && !isFireFlyAnonymousSessionInvalidError(releaseErr) {
			client.refillAnonymousSessionsAsync(ctx, pool, account, fireFlySettings, finalProxyURL)
		}
		if submissionAccepted && err != nil {
			err = markFireFlyImageSubmissionAcceptedError(ctx, err)
		}
		err = s.wrapFireFlyProxyError(ctx, account, err)
		if routeBudgetProvided && openAIImageRouteAttemptBudgetExhausted(ctx) && isFireFlyAnonymousSessionInvalidError(err) {
			err = openAIImageFireFlyInvalidSessionFailoverError(err)
		}
	}()

	if !consumeOpenAIImageRouteAttempt(ctx) {
		return nil, &fireFlyImageRouteBudgetExhaustedError{}
	}
	err = s.proxyResolver.RunWithProxyPoolFailover(ctx, ProxyPoolFailoverInput{
		Account:   account,
		TargetURL: fireFlySettings.IMSTokenURL,
		MaxTries:  maxProxyAttempts,
		BeforeRetry: func(retryCtx context.Context, retryErr error, retry int) error {
			if strings.Contains(strings.ToLower(retryErr.Error()), "rebind") {
				pendingProxyRetry = struct {
					err   error
					retry int
				}{}
				return nil
			}
			pendingProxyRetry.err = retryErr
			pendingProxyRetry.retry = retry
			return nil
		},
		Do: func(attemptCtx context.Context) (attemptErr error) {
			acquiringSession = true
			waitingForResult = false
			resetFireFlyAttemptTiming(ctx)
			if task.Downstream == OpenAIImageProtocolResponses && task.Stream && progress.Enabled() {
				if progressErr := progress.AcquiringSession(); progressErr != nil {
					return progressErr
				}
			}
			if ctxErr := attemptCtx.Err(); ctxErr != nil {
				return ctxErr
			}
			var resolvedProxy *ResolvedProxy
			proxyURL := requestFixedProxyURL
			if !requestProxyFixed {
				var resolveErr error
				resolvedProxy, resolveErr = fireFlyResolveAccountProxy(attemptCtx, s.proxyResolver, account, fireFlySettings.IMSTokenURL)
				if resolveErr != nil {
					return fmt.Errorf("resolve firefly proxy: %w", resolveErr)
				}
				proxyURL = resolvedProxy.URL()
			}
			sessionCtx := withFireFlyFixedProxyURL(attemptCtx, proxyURL)
			defer func() {
				if s.proxyResolver != nil && resolvedProxy != nil && fireFlyProxyAttemptCanReportSuccess(account, attemptCtx, attemptErr) {
					s.proxyResolver.ReportResolvedSuccess(attemptCtx, resolvedProxy)
				}
			}()

			if session != nil && strings.TrimSpace(session.ProxyURL) != strings.TrimSpace(proxyURL) {
				if rebindErr := pool.RebindSessionProxyURL(session, proxyURL); rebindErr != nil {
					return rebindErr
				}
				finalProxyURL = proxyURL
			} else {
				finalProxyURL = proxyURL
			}
			if pendingProxyRetry.err != nil && strings.TrimSpace(proxyURL) != previousAttemptProxyURL && task.Downstream == OpenAIImageProtocolResponses && task.Stream && progress.Enabled() {
				if progressErr := progress.StageRetryFailed(waitingForResult, pendingProxyRetry.err); progressErr != nil {
					return progressErr
				}
				if progressErr := progress.ProxySwitching(pendingProxyRetry.retry, retryTotal); progressErr != nil {
					return progressErr
				}
				pendingProxyRetry.err = nil
			}
			previousAttemptProxyURL = strings.TrimSpace(proxyURL)
			if account.IsFireFlyAdobe() && identity == nil {
				login, loginErr := s.fireFlyAdobeAuth.EnsureIdentity(sessionCtx, account.ID, false)
				if loginErr != nil {
					return loginErr
				}
				identity = &fireFlyRequestIdentity{Mode: FireFlyAuthModeAdobe, Token: login.AccessToken, NonceID: login.UserID}
			}
			if account.IsFireFlyAdobe() {
				if adobeExecutor == nil || adobeExecutorProxy != proxyURL {
					if adobeExecutor != nil {
						adobeExecutor.CloseIdleConnections()
					}
					adobeExecutor, attemptErr = snapshotFireFlyRuntimeHooks().browserExecutorFactory(proxyURL, fireFlySettings, fireFlyOutboundValidator(client.httpUpstream))
					if attemptErr != nil {
						return attemptErr
					}
					if browser, ok := adobeExecutor.(*fireFlyBrowserExecutor); ok {
						browser.cookieFree = true
					}
					adobeExecutorProxy = proxyURL
				}
				identity.Executor = adobeExecutor
			}
			if session != nil || identity != nil {
				markFireFlyAttemptSessionSuccess(ctx)
			}

			for {
				acquiringSession = true
				waitingForResult = false
				if session == nil && !account.IsFireFlyAdobe() {
					freshRequired, freshDevice := requestRetryState.freshSessionRequirement()
					if freshRequired {
						if freshDevice != nil {
							session, attemptErr = client.AcquireFreshSessionWithDevice(sessionCtx, pool, account, fireFlySettings, proxyURL, freshDevice)
						} else {
							session, attemptErr = client.AcquireFreshSession(sessionCtx, pool, account, fireFlySettings, proxyURL)
						}
						if attemptErr == nil && session == nil {
							attemptErr = fmt.Errorf("firefly fresh anonymous session is required")
						}
						if attemptErr == nil && strings.TrimSpace(session.ProxyURL) != strings.TrimSpace(proxyURL) {
							attemptErr = pool.RebindSessionProxyURL(session, proxyURL)
						}
						if attemptErr != nil {
							if session != nil {
								releaseFireFlyAnonymousSession(pool, account.ID, session, attemptErr, false, poolMode, true)
								session = nil
							}
							return attemptErr
						}
						requestRetryState.markFreshSessionBound()
						markFireFlyAttemptSessionSuccess(ctx)
					} else {
						session, attemptErr = client.AcquireSession(sessionCtx, pool, account, fireFlySettings, proxyURL)
						if attemptErr != nil {
							if isFireFlyAnonymousSessionInvalidError(attemptErr) {
								invalidSessionAttempts++
								if invalidSessionAttempts < fireFlyAnonymousSessionMaxAttempts {
									continue
								}
							}
							return attemptErr
						}
						markFireFlyAttemptSessionSuccess(ctx)
					}
				}
				if !account.IsFireFlyAdobe() {
					if session.Device == nil {
						return fmt.Errorf("firefly anonymous session device is required")
					}
					identity = &fireFlyRequestIdentity{Mode: FireFlyAuthModeAnonymous, Token: session.AccessToken, NonceID: strings.TrimSpace(firstNonEmpty(session.GuestID, session.Device.ForterID)), ARP: session.Device.ARP, Executor: fireFlyAnonymousSessionExecutor(session)}
				}
				token, nonceGuestID := identity.Token, identity.NonceID
				httpCtx := withFireFlyHTTPExecutor(sessionCtx, identity.Executor)
				acquiringSession = false

				if attemptParsed == nil {
					if progressErr := progress.ProcessingTextReferences(); progressErr != nil {
						return progressErr
					}
					textFiles, textErr := s.collectFireFlyTextFileReferences(httpCtx, account, parsed, fireFlySettings)
					if textErr != nil {
						return textErr
					}
					attemptParsed = parsed
					if len(textFiles) > 0 {
						attemptParsed = cloneOpenAIImagesRequestForFireFly(parsed)
						attemptParsed.Prompt = buildImagePromptWithTextFiles(parsed.Prompt, textFiles)
					}
					if validation := validateFireFlyPromptCharacterLimit(attemptParsed.Prompt); validation.Avoid {
						return validation.Err()
					}
				}

				if attemptTask == nil {
					if progressErr := progress.BuildingRequest(); progressErr != nil {
						return progressErr
					}
					attemptTask = cloneOpenAIImageTask(task)
				}
				if payload == nil {
					referenceBlobs, uploadErr := s.uploadFireFlyImageReferences(httpCtx, account, attemptTask, client, token, identity.ARP, attemptParsed, fireFlySettings, progress)
					if uploadErr != nil {
						if recoverAdobe(httpCtx, uploadErr) {
							continue
						}
						return uploadErr
					}
					payload, attemptErr = buildFireFlyGenerateRequest(attemptParsed, modelID, modelVersion, referenceBlobs)
					if attemptErr != nil {
						return attemptErr
					}
					if account.IsFireFlyAdobe() {
						submodule := "ff-image-generate"
						if strings.HasSuffix(attemptParsed.Endpoint, "/edits") {
							submodule = "ff-image-editor"
						}
						payload.GenerationMetadata = &FireFlyGenerationMetadata{Module: "text2image", Submodule: submodule}
					}
				}

				if pollURL == "" {
					if progressErr := progress.SubmittingTask(); progressErr != nil {
						return progressErr
					}
					submit, submitMeta, submitErr := submitFireFlyImageWithRouteRetry(client, httpCtx, account, token, nonceGuestID, identity.ARP, payload, fireFlySettings)
					if submitErr != nil {
						if recoverAdobe(httpCtx, submitErr) {
							continue
						}
						return submitErr
					}
					submissionAccepted = true
					markFireFlyAttemptSubmissionAccepted(ctx)
					pollURL = fireFlySubmitPollURL(submit, submitMeta)
					if pollURL == "" {
						return fmt.Errorf("firefly submit response missing resultUrl")
					}
					if progressErr := progress.WaitingResult(); progressErr != nil {
						return progressErr
					}
					waitingForResult = true
				}

				if len(presignedURLs) == 0 {
					if progressErr := progress.WaitingResult(); progressErr != nil {
						return progressErr
					}
					waitingForResult = true
					presignedURLs, attemptErr = client.PollResultWithRetry(httpCtx, account, token, nonceGuestID, payload.Prompt, pollURL, fireFlySettings, func(retryErr error, _, _ int) error {
						if task.Downstream != OpenAIImageProtocolResponses || !task.Stream || !progress.Enabled() {
							return nil
						}
						if progressErr := progress.StageRetryFailed(true, retryErr); progressErr != nil {
							return progressErr
						}
						return progress.WaitingResult()
					})
					if attemptErr != nil {
						if recoverAdobe(httpCtx, attemptErr) {
							continue
						}
						return attemptErr
					}
				}
				waitingForResult = false
				for downloadIndex < len(presignedURLs) {
					if progressErr := progress.DownloadingResult(downloadIndex + 1); progressErr != nil {
						return progressErr
					}
					artifact, ok, downloadErr := fireFlyImageArtifactFromPresignedURL(httpCtx, client, account, presignedURLs[downloadIndex], attemptTask, fireFlySettings)
					if downloadErr != nil {
						return downloadErr
					}
					if ok {
						images = append(images, artifact)
						markFireFlyAttemptArtifact(httpCtx)
					}
					downloadIndex++
				}
				if len(images) == 0 {
					return fmt.Errorf("upstream did not return image output")
				}
				finishFireFlyAttemptTiming(httpCtx)
				if account.IsFireFlyAdobe() && s.fireFlyAdobeCredits != nil {
					s.fireFlyAdobeCredits.MarkStale(account.ID)
				}
				if !account.IsFireFlyAdobe() && syncFireFlyFeatureAuthQuotaBestEffort(httpCtx, client, account, session, proxyURL, fireFlySettings) {
					releaseSkipConsume = true
				}
				return nil
			}
		},
	})
	if err != nil {
		_ = progress.StageFailed(waitingForResult, err)
		if acquiringSession {
			err = openAIImageFireFlySessionAcquireFailoverError(err)
		}
		return nil, err
	}
	if err := progress.Completed(); err != nil {
		return nil, err
	}
	if attemptParsed != nil {
		parsed = attemptParsed
	}
	imageInputCount, fileInputCount := parsed.InputMediaCounts()
	responseModel := strings.TrimSpace(task.Model)
	if responseModel == "" {
		responseModel = requestModel
	}
	metadataTask := attemptTask
	if metadataTask == nil {
		metadataTask = task
	}
	outputSizes := fireFlyArtifactImageSizes(images)
	sentQuality, _ := payload.ModelSpecificPayload["quality"].(string)
	result = &OpenAIImageResult{
		Images:                 images,
		Model:                  responseModel,
		UpstreamModel:          upstreamModel,
		UpstreamProtocol:       OpenAIImageProtocolFireFly,
		UpstreamEndpoint:       fireFlyEndpointPath(fireFlySettings.GeneratePath),
		ResponseHeaders:        http.Header{},
		Duration:               time.Since(startTime),
		ImageCount:             len(images),
		ImageInputCount:        imageInputCount,
		FileInputCount:         fileInputCount,
		ImageSize:              strings.TrimSpace(parsed.SizeTier),
		ImageInputSize:         task.imageInputSize(),
		imageInputSizeCaptured: true,
		ImageOutputSize:        largestDisplayImageOutputSize(outputSizes),
		ImageOutputSizes:       outputSizes,
		ImageTokenInputSizes:   fireFlyReferenceImageSizes(metadataTask),
		ImageTokenOutputSizes:  outputSizes,
		ReasoningEffort:        optionalTrimmedStringPtr(sentQuality),
	}
	applyFireFlyAttemptTimingToImageResult(result, attemptTiming)
	return result, nil
}

func isFireFlyAnonymousSessionInvalidError(err error) bool {
	var fireflyErr *FireFlyImageUpstreamError
	if err == nil || !errors.As(err, &fireflyErr) || fireflyErr == nil {
		return false
	}
	return isFireFlyAnonymousCredentialFailure(fireflyErr) || isFireFlySessionAuthInvalidError(err)
}

func releaseFireFlyAnonymousSession(pool *FireFlyAnonymousPool, accountID int64, session *FireFlyAnonymousSession, err error, submissionAccepted bool, poolMode string, skipConsume bool) {
	if pool == nil || session == nil {
		return
	}
	if isFireFlyAnonymousSessionInvalidError(err) && session.Device != nil {
		// invalid_usage, unauthorized and taste_exhausted identify a dead anonymous
		// identity. Force eviction even when the device still advertises spare uses.
		session.Device.UsesRemaining = 0
	}
	pool.ReleaseSessionWithReleaseOptions(accountID, session, FireFlyAnonymousSessionReleaseOptions{
		Err:         fireFlyAnonymousReleaseError(err, submissionAccepted),
		Mode:        poolMode,
		SkipConsume: skipConsume,
	})
}

func cloneFireFlyAnonymousDeviceIdentity(device *FireFlyAnonymousDevice) *FireFlyAnonymousDevice {
	if device == nil {
		return nil
	}
	return &FireFlyAnonymousDevice{
		FP:                 device.FP,
		ARP:                device.ARP,
		ForterID:           device.ForterID,
		UsesRemaining:      device.UsesRemaining,
		MintedAt:           device.MintedAt,
		ExpiresAt:          device.ExpiresAt,
		ProxyURL:           device.ProxyURL,
		LastLeaseAccountID: device.LastLeaseAccountID,
	}
}

func fireFlyProxyAttemptCanReportSuccess(account *Account, ctx context.Context, err error) bool {
	if err == nil {
		return true
	}
	if ctx == nil || ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if isFireFlyImageRouteTerminalError(err) {
		return false
	}
	var budgetErr *fireFlyImageRouteBudgetExhaustedError
	if errors.As(err, &budgetErr) {
		return false
	}
	if account == nil || account.Proxy == nil || !account.Proxy.IsPool() {
		return false
	}
	if proxyPoolNetworkErrorFromError(err) {
		return false
	}
	statusCode := proxyPoolUpstreamStatusCodeFromError(err)
	return statusCode <= 0 || !account.Proxy.IsPoolSwitchStatus(statusCode)
}

func (s *OpenAIGatewayService) wrapFireFlyProxyError(ctx context.Context, account *Account, err error) error {
	if err == nil {
		return nil
	}
	if ctx != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
	}
	if _, ok := AsUpstreamResponseHeaderTimeoutError(err); ok {
		return err
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || isFireFlyImageRouteTerminalError(err) {
		return err
	}
	var budgetErr *fireFlyImageRouteBudgetExhaustedError
	if errors.As(err, &budgetErr) {
		return err
	}
	if errors.Is(err, ErrNoProxyPoolMembersAvailable) {
		return &UpstreamFailoverError{
			Origin:       GatewayFailureOriginLocal,
			StatusCode:   http.StatusBadGateway,
			ResponseBody: []byte(`{"error":{"type":"server_error","message":"No proxy pool members are available"}}`),
			Cause:        err,
		}
	}
	var transportErr *fireFlyTransportError
	if !errors.As(err, &transportErr) || s == nil || s.proxyResolver == nil || account == nil || account.Proxy == nil || !account.Proxy.IsPool() {
		return err
	}
	s.proxyResolver.ReportTransportFailureForContext(ctx, account, "", err)
	return &UpstreamFailoverError{
		Origin:                 gatewayFailureOriginFromError(err, GatewayFailureOriginUpstream),
		StatusCode:             http.StatusBadGateway,
		ResponseBody:           []byte(`{"error":{"type":"server_error","message":"FireFly proxy transport failed"}}`),
		RetryableOnSameAccount: true,
	}
}

func fireFlySubmitPollURL(submit *FireFlySubmitResponse, meta FireFlyRequestMeta) string {
	if pollURL := strings.TrimSpace(meta.OverrideStatusLink); pollURL != "" {
		return pollURL
	}
	if submit == nil {
		return ""
	}
	if pollURL := strings.TrimSpace(submit.Links.Result.Href); pollURL != "" {
		return pollURL
	}
	return strings.TrimSpace(submit.ResultURL)
}

func fireFlyQuotaRemainingUses(remaining float64) int {
	if remaining <= 0 || math.IsNaN(remaining) {
		return 0
	}
	if remaining > float64(math.MaxInt) {
		return math.MaxInt
	}
	return int(math.Floor(remaining))
}

func openAIImageFireFlySessionAcquireFailoverError(err error) error {
	return openAIImageFireFlySessionFailoverError(err, "firefly_session_acquire_failed")
}

func openAIImageFireFlyInvalidSessionFailoverError(err error) error {
	return openAIImageFireFlySessionFailoverError(err, "firefly_session_invalid")
}

func openAIImageFireFlySessionFailoverError(err error, code string) error {
	if err == nil {
		return nil
	}
	origin := GatewayFailureOriginLocal
	var transportErr *fireFlyTransportError
	var responseErr *FireFlyImageUpstreamError
	if errors.As(err, &transportErr) || errors.As(err, &responseErr) {
		origin = GatewayFailureOriginUpstream
	}
	origin = gatewayFailureOriginFromError(err, origin)
	if errors.Is(err, errFireFlyIMSTokenResponseMissingAccessToken) {
		upstreamErr := &OpenAIImagesUpstreamError{
			StatusCode: http.StatusBadGateway,
			ErrorType:  "server_error",
			Code:       code,
			Message:    fireFlyIMSTokenMissingAccessTokenClientMessage,
		}
		return &UpstreamFailoverError{
			Origin:           origin,
			StatusCode:       http.StatusBadGateway,
			ResponseBody:     openAIImagesUpstreamErrorBody(upstreamErr),
			ClientStatusCode: http.StatusBadGateway,
			ClientMessage:    fireFlyIMSTokenMissingAccessTokenClientMessage,
			Cause:            err,
		}
	}
	var fireflyErr *FireFlyImageUpstreamError
	hasFireFlyError := errors.As(err, &fireflyErr) && fireflyErr != nil
	if hasFireFlyError && fireflyErr.StatusCode >= http.StatusInternalServerError && fireflyErr.StatusCode <= 599 {
		return &UpstreamFailoverError{
			Origin:          origin,
			StatusCode:      fireflyErr.StatusCode,
			ResponseBody:    append([]byte(nil), fireflyErr.Body...),
			ResponseHeaders: cloneHTTPHeader(fireflyErr.Header),
			Cause:           fireflyErr,
		}
	}
	upstreamErr := &OpenAIImagesUpstreamError{
		StatusCode: http.StatusBadGateway,
		ErrorType:  "server_error",
		Code:       code,
		Message:    err.Error(),
	}
	return &UpstreamFailoverError{
		Origin:                   origin,
		StatusCode:               http.StatusBadGateway,
		ResponseBody:             openAIImagesUpstreamErrorBody(upstreamErr),
		SafeToFailoverAfterWrite: hasFireFlyError && isFireFlyPreSubmissionFailoverStatus(fireflyErr.StatusCode),
		Cause:                    upstreamErr,
	}
}

func syncFireFlyFeatureAuthQuotaBestEffort(ctx context.Context, client *FireFlyImageClient, account *Account, session *FireFlyAnonymousSession, proxyURL string, settings *FireFlySettings) bool {
	if client == nil || session == nil {
		return false
	}
	if settings != nil && (settings.SessionWarmPoolEnabled || settings.SessionWarmPoolTargetReady > 0 || settings.SessionWarmPoolLowWatermark > 0) {
		return false
	}
	quota, err := client.queryFireFlyFeatureAuthProfile(ctx, account, session, proxyURL, settings)
	if err != nil {
		logFireFlyFeatureAuthQuotaSyncFailed(account, err)
		return false
	}
	applyFireFlyFeatureAuthQuota(session, quota)
	return true
}

func applyFireFlyFeatureAuthQuota(session *FireFlyAnonymousSession, quota fireFlyFeatureAuthQuotaResult) {
	if session != nil && session.Device != nil {
		session.Device.UsesRemaining = fireFlyQuotaRemainingUses(quota.RemainingQuota)
	}
}

func logFireFlyFeatureAuthQuotaSyncFailed(account *Account, err error) {
	if err == nil {
		return
	}
	accountID := int64(0)
	if account != nil {
		accountID = account.ID
	}
	logger.LegacyPrintf("service.firefly", "Warning: firefly feature-auth-profile quota sync failed account=%d: %v (fail-open)", accountID, err)
}

func fireFlyAnonymousReleaseError(err error, submissionAccepted bool) error {
	if err == nil {
		return nil
	}
	if !submissionAccepted {
		return err
	}
	var fireflyErr *FireFlyImageUpstreamError
	if errors.As(err, &fireflyErr) && fireflyErr != nil {
		switch fireflyErr.Category {
		case FireFlyErrorInvalidUsage, FireFlyErrorUnauthorized:
			return err
		}
	}
	return nil
}

func resolveFireFlyImageRequestModel(task *OpenAIImageTask, channelMappedModel string) string {
	if mapped := strings.TrimSpace(channelMappedModel); mapped != "" {
		return mapped
	}
	if task != nil {
		return resolveOpenAIImageTaskRequestModel(task)
	}
	return ""
}

func validateFireFlyImageRequestSupported(parsed *OpenAIImagesRequest) error {
	if parsed == nil {
		return fmt.Errorf("firefly image request is required")
	}
	if parsed.referenceNormalizationError != nil {
		return parsed.referenceNormalizationError
	}
	if strings.TrimSpace(parsed.MaskImageURL) != "" || parsed.MaskUpload != nil || parsed.HasMask {
		return fmt.Errorf("firefly image upstream mask unsupported")
	}
	for _, ref := range parsed.referenceInputs {
		if classifyOpenAIImagesMultipartReferenceField(ref.FieldName) != "image" {
			continue
		}
		if strings.TrimSpace(ref.RefID) != "" {
			return fmt.Errorf("firefly image upstream does not support pre-upload image references")
		}
	}
	for _, raw := range parsed.InputImageURLs {
		if _, ok := parseOpenAIImagePreuploadRefFromString(raw); ok {
			return fmt.Errorf("firefly image upstream does not support pre-upload image references")
		}
	}
	return validateFireFlyFileReferenceMetadataSupported(parsed)
}

type fireFlyTextFileReference struct {
	FileName string
	Content  string
}

func cloneOpenAIImagesRequestForFireFly(parsed *OpenAIImagesRequest) *OpenAIImagesRequest {
	if parsed == nil {
		return nil
	}
	cloned := *parsed
	cloned.InputImageURLs = cloneOpenAIImageStringSlice(parsed.InputImageURLs)
	cloned.Uploads = cloneOpenAIImagesUploadSlice(parsed.Uploads)
	cloned.MaskUpload = cloneOpenAIImagesUploadPtr(parsed.MaskUpload)
	cloned.referenceInputs = cloneOpenAIReferenceInputs(parsed.referenceInputs)
	cloned.Body = cloneOpenAIImageBytes(parsed.Body)
	cloned.preuploadBinding = cloneOpenAIImagePreuploadBinding(parsed.preuploadBinding)
	return &cloned
}

func validateFireFlyFileReferenceMetadataSupported(parsed *OpenAIImagesRequest) error {
	refs := collectFireFlyTextFileReferenceInputs(parsed)
	for _, ref := range refs {
		if ref.Upload != nil {
			if err := validateFireFlyTextFileUpload(*ref.Upload); err != nil {
				return err
			}
			continue
		}
		if strings.TrimSpace(ref.URL) == "" {
			return fmt.Errorf("firefly image upstream file references unsupported")
		}
		if isOpenAIReferenceDataURL(ref.URL) {
			continue
		}
		if !isFireFlyTextFileName(ref.FileName) && !isFireFlyTextContentType(ref.ContentType) && !isFireFlyTextReferenceURL(ref.URL) {
			return fmt.Errorf("firefly image upstream only supports text file references")
		}
	}
	return nil
}

func (s *OpenAIGatewayService) collectFireFlyTextFileReferences(ctx context.Context, account *Account, parsed *OpenAIImagesRequest, settings *FireFlySettings) ([]fireFlyTextFileReference, error) {
	inputs := collectFireFlyTextFileReferenceInputs(parsed)
	if len(inputs) == 0 {
		return nil, nil
	}
	files := make([]fireFlyTextFileReference, 0, len(inputs))
	for index, input := range inputs {
		file, err := s.fireFlyTextFileReference(ctx, account, input, index+1, settings)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(file.Content) == "" {
			continue
		}
		files = append(files, file)
	}
	return files, nil
}

func collectFireFlyTextFileReferenceInputs(parsed *OpenAIImagesRequest) []fireFlyNativeReferenceInput {
	if parsed == nil {
		return nil
	}
	refs := make([]fireFlyNativeReferenceInput, 0, len(parsed.referenceInputs))
	for i := range parsed.referenceInputs {
		ref := &parsed.referenceInputs[i]
		if classifyOpenAIImagesMultipartReferenceField(ref.FieldName) != "file" {
			continue
		}
		if ref.Upload != nil {
			refs = append(refs, fireFlyNativeReferenceInput{Upload: ref.Upload, FileName: ref.Upload.FileName, ContentType: ref.Upload.ContentType})
			continue
		}
		if value := strings.TrimSpace(ref.Value); value != "" {
			refs = append(refs, fireFlyNativeReferenceInput{URL: value, FileName: ref.FileName})
		}
	}
	return refs
}

func (s *OpenAIGatewayService) fireFlyTextFileReference(ctx context.Context, account *Account, ref fireFlyNativeReferenceInput, index int, settings *FireFlySettings) (fireFlyTextFileReference, error) {
	if ref.Upload != nil {
		if err := validateFireFlyTextFileUpload(*ref.Upload); err != nil {
			return fireFlyTextFileReference{}, err
		}
		return fireFlyTextFileReference{
			FileName: fireFlyTextFileName(ref.Upload.FileName, ref.Upload.ContentType, index),
			Content:  string(ref.Upload.Data),
		}, nil
	}
	rawURL := strings.TrimSpace(ref.URL)
	if rawURL == "" {
		return fireFlyTextFileReference{}, fmt.Errorf("firefly text file reference %d is empty", index)
	}
	if isOpenAIReferenceDataURL(rawURL) {
		data, contentType, err := decodeOpenAIReferenceInputDataURL(rawURL, false)
		if err != nil {
			return fireFlyTextFileReference{}, fmt.Errorf("decode firefly text file reference %d: %w", index, err)
		}
		if err := validateFireFlyTextFileData(data, contentType, ref.FileName); err != nil {
			return fireFlyTextFileReference{}, err
		}
		return fireFlyTextFileReference{
			FileName: fireFlyTextFileName(ref.FileName, contentType, index),
			Content:  string(data),
		}, nil
	}
	if !isOpenAIImageRemoteURL(rawURL) {
		return fireFlyTextFileReference{}, fmt.Errorf("firefly text file reference url is invalid")
	}
	client := s.fireFlyImageClientForRequest()
	if client == nil {
		return fireFlyTextFileReference{}, fmt.Errorf("firefly image upstream transport is not configured")
	}
	data, header, err := client.DownloadReferenceArtifact(ctx, account, rawURL, settings)
	if err != nil {
		if mappedErr := openAIImagesResponseHeaderTimeoutError(ctx, "failed to download remote text reference from upstream", err); mappedErr != nil {
			return fireFlyTextFileReference{}, mappedErr
		}
		return fireFlyTextFileReference{}, err
	}
	contentType := strings.TrimSpace(header.Get("Content-Type"))
	if err := validateFireFlyTextFileData(data, contentType, ref.FileName); err != nil {
		return fireFlyTextFileReference{}, err
	}
	return fireFlyTextFileReference{
		FileName: fireFlyTextFileName(coalesceOpenAIFileName(ref.FileName, fireFlyFileNameFromURL(rawURL, contentType, index)), contentType, index),
		Content:  string(data),
	}, nil
}

func validateFireFlyTextFileUpload(upload OpenAIImagesUpload) error {
	return validateFireFlyTextFileData(upload.Data, upload.ContentType, upload.FileName)
}

func validateFireFlyTextFileData(data []byte, contentType string, fileName string) error {
	if err := validateImageTextFileContent(data); err != nil {
		return fmt.Errorf("firefly text file references: %w", err)
	}
	if !isFireFlyTextFileName(fileName) && !isFireFlyTextContentType(contentType) {
		if detected := http.DetectContentType(data); isFireFlyTextContentType(detected) {
			return nil
		}
		return fmt.Errorf("firefly image upstream only supports text file references")
	}
	return nil
}

func isFireFlyTextFileName(fileName string) bool {
	ext := strings.ToLower(strings.TrimSpace(path.Ext(strings.TrimSpace(fileName))))
	switch ext {
	case ".txt", ".json", ".html", ".htm":
		return true
	default:
		return false
	}
}

func isFireFlyTextContentType(contentType string) bool {
	normalized := strings.ToLower(strings.TrimSpace(normalizeFireFlyTextContentType(contentType)))
	if strings.HasPrefix(normalized, "text/") {
		return true
	}
	switch normalized {
	case "application/json", "application/javascript", "application/xml", "application/xhtml+xml", "application/yaml", "application/x-yaml":
		return true
	default:
		return false
	}
}

func normalizeFireFlyTextContentType(contentType string) string {
	trimmed := strings.TrimSpace(contentType)
	if trimmed == "" {
		return ""
	}
	if parsed, _, err := mime.ParseMediaType(trimmed); err == nil {
		trimmed = parsed
	}
	return strings.ToLower(strings.TrimSpace(trimmed))
}

func isFireFlyTextReferenceURL(rawURL string) bool {
	return isFireFlyTextFileName(fireFlyFileNameFromURL(rawURL, "", 0))
}

func fireFlyTextFileName(fileName string, contentType string, index int) string {
	trimmed := strings.TrimSpace(fileName)
	if trimmed != "" {
		return trimmed
	}
	base := fmt.Sprintf("file_%d", index)
	if isFireFlyTextContentType(contentType) {
		switch strings.ToLower(strings.TrimSpace(normalizeFireFlyTextContentType(contentType))) {
		case "application/json", "text/json":
			return base + ".json"
		default:
			return base + ".txt"
		}
	}
	return base + ".txt"
}

func fireFlyFileNameFromURL(rawURL string, contentType string, index int) string {
	fileName := buildOpenAIReferenceInputFileName(rawURL, contentType, index)
	if strings.TrimSpace(fileName) == "" || fileName == fmt.Sprintf("reference_%d", index) {
		return fireFlyTextFileName("", contentType, index)
	}
	return fileName
}

func buildFireFlyGenerateRequest(parsed *OpenAIImagesRequest, modelID, modelVersion string, referenceBlobs []FireFlyReferenceBlob) (*FireFlyGenerateRequest, error) {
	if parsed == nil {
		return nil, fmt.Errorf("firefly image request is required")
	}
	prompt := strings.TrimSpace(parsed.Prompt)
	if prompt == "" {
		return nil, fmt.Errorf("prompt is required")
	}
	if result := validateFireFlyPromptCharacterLimit(prompt); result.Avoid {
		return nil, result.Err()
	}
	payload := &FireFlyGenerateRequest{
		N:                    parsed.N,
		Output:               FireFlyGenerateOutput{StoreInputs: true},
		Prompt:               prompt,
		Size:                 resolveFireFlyImageSize(parsed),
		ReferenceBlobs:       referenceBlobs,
		ModelSpecificPayload: fireFlyModelSpecificPayload(parsed),
		ModelID:              strings.TrimSpace(modelID),
		ModelVersion:         strings.TrimSpace(modelVersion),
		GenerationMetadata:   &FireFlyGenerationMetadata{Module: "text2image", Submodule: "ff-image-editor"},
	}
	if payload.N <= 0 {
		payload.N = 1
	}
	payload.Seeds = fireFlyGenerateSeeds(payload.N)
	if payload.ModelSpecificPayload == nil {
		payload.ModelSpecificPayload = map[string]any{}
	}
	if payload.ModelID == "gpt-image" {
		payload.GenerationSettings = &FireFlyGenerationSettings{DetailLevel: 3}
	}
	return payload, nil
}

func (s *OpenAIGatewayService) uploadFireFlyImageReferences(ctx context.Context, account *Account, task *OpenAIImageTask, client *FireFlyImageClient, token, arp string, parsed *OpenAIImagesRequest, settings *FireFlySettings, progress *imageProgressReporter) ([]FireFlyReferenceBlob, error) {
	references := collectFireFlyNativeReferenceInputs(parsed)
	if len(references) == 0 {
		return nil, nil
	}
	if cached := reusableFireFlyReferenceBlobs(task, references); len(cached) > 0 {
		s.cacheAvailableFireFlyReferenceBytes(ctx, account, task, references, settings)
		if err := progress.ReusingReferenceBlobs(); err != nil {
			return nil, err
		}
		return cached, nil
	}
	blobs := reusableFireFlyReferenceBlobPrefix(task, references)
	if blobs == nil {
		blobs = make([]FireFlyReferenceBlob, 0, len(references))
	}
	for index := len(blobs); index < len(references); index++ {
		ref := references[index]
		inputNumber := index + 1
		reference, ok := reusableFireFlyReferenceBytes(task, references, index)
		if !ok {
			if progress.Enabled() && strings.TrimSpace(ref.URL) != "" && !isOpenAIImageBase64DataURL(ref.URL) {
				label := fireFlyReferenceInputProgressLabel(ref, inputNumber)
				if err := progress.DownloadingInput(label); err != nil {
					return nil, err
				}
			}
			var err error
			reference, err = s.fireFlyReferenceBytes(ctx, account, ref, settings)
			if err != nil {
				return nil, err
			}
		}
		if len(reference.Data) == 0 {
			// Keep any earlier, index-aligned blob prefix, but never compact later
			// references into this empty slot or submit an incomplete payload.
			return nil, fmt.Errorf("firefly reference image %d is empty", inputNumber)
		}
		if !ok {
			cacheFireFlyReferenceBytes(task, references, index, reference)
		}
		wasGIFReference := isFireFlyReferenceGIF(reference.Data)
		uploadData, mediaType, err := fireFlyReferenceImageUpload(reference.Data, reference.ContentType)
		if err != nil {
			return nil, err
		}
		if progress.Enabled() {
			label := fireFlyReferenceInputProgressLabel(ref, inputNumber)
			if wasGIFReference && mediaType == "image/webp" {
				if err := progress.ConvertingInputToWebP(label); err != nil {
					return nil, err
				}
			}
			if err := progress.UploadingInput(label); err != nil {
				return nil, err
			}
		}
		uploaded, err := uploadFireFlyReferenceImageWithRetry(ctx, client, account, token, arp, uploadData, mediaType, settings, s.fireFlyReferenceUploadWait, func(retryErr error, nextAttempt, totalAttempts int) error {
			return progress.UploadingInputRetry(inputNumber, nextAttempt, totalAttempts, retryErr)
		})
		if err != nil {
			return nil, err
		}
		id := strings.TrimSpace(firstNonEmpty(uploaded.ID, uploaded.BlobID))
		blobs = append(blobs, FireFlyReferenceBlob{
			ID:    id,
			Usage: "subject",
		})
		cacheFireFlyReferenceBlobPrefix(task, references, blobs)
	}
	if progress.Enabled() && len(blobs) > 0 {
		if err := progress.InputUploadCompleted(); err != nil {
			return nil, err
		}
	}
	return blobs, nil
}

func uploadFireFlyReferenceImageWithRetry(ctx context.Context, client *FireFlyImageClient, account *Account, token, arp string, uploadData []byte, mediaType string, settings *FireFlySettings, wait fireFlyReferenceUploadWaitFunc, onRetry func(retryErr error, nextAttempt, totalAttempts int) error) (*FireFlyUploadImageResponse, error) {
	if wait == nil {
		wait = waitForFireFlyReferenceUploadRetry
	}
	var lastErr error
	for attempt := 0; attempt < fireFlyReferenceUploadMaxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		uploadCtx, cancel := context.WithTimeout(ctx, fireFlyReferenceUploadTimeout)
		uploaded, err := client.UploadImage(uploadCtx, account, token, arp, uploadData, mediaType, settings)
		cancel()
		if err == nil {
			return uploaded, nil
		}
		lastErr = err
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		if !isFireFlyReferenceUploadRetryableError(err) {
			return nil, err
		}
		if attempt+1 >= fireFlyReferenceUploadMaxAttempts {
			break
		}
		if onRetry != nil {
			if retryErr := onRetry(err, attempt+2, fireFlyReferenceUploadMaxAttempts); retryErr != nil {
				return nil, retryErr
			}
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		if waitErr := wait(ctx, fireFlyReferenceUploadRetryDelay(err, attempt)); waitErr != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			return nil, waitErr
		}
	}
	var upstreamErr *FireFlyImageUpstreamError
	if errors.As(lastErr, &upstreamErr) && upstreamErr != nil {
		return nil, lastErr
	}
	if isFireFlyTimeoutError(lastErr) {
		return nil, &fireFlyReferenceUploadTimeoutError{}
	}
	return nil, lastErr
}

func isFireFlyReferenceUploadRetryableError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	var upstreamErr *FireFlyImageUpstreamError
	if errors.As(err, &upstreamErr) && upstreamErr != nil {
		return upstreamErr.StatusCode == http.StatusRequestTimeout ||
			upstreamErr.StatusCode == http.StatusTooManyRequests ||
			(upstreamErr.StatusCode >= http.StatusInternalServerError && upstreamErr.StatusCode <= 599)
	}
	if isFireFlyTimeoutError(err) {
		return true
	}
	var transportErr *fireFlyTransportError
	if errors.As(err, &transportErr) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && (netErr.Timeout() || netErr.Temporary())
}

func fireFlyReferenceUploadRetryDelay(err error, failedAttempt int) time.Duration {
	var upstreamErr *FireFlyImageUpstreamError
	if errors.As(err, &upstreamErr) && upstreamErr != nil {
		if retryAfter := upstreamErr.ProxyPoolRetryAfter(); retryAfter > 0 {
			return min(retryAfter, fireFlyReferenceUploadRetryAfterMax)
		}
	}
	if failedAttempt < 0 {
		failedAttempt = 0
	}
	delay := fireFlyReferenceUploadBackoffBase * time.Duration(1<<min(failedAttempt, 3))
	return min(delay, fireFlyReferenceUploadBackoffMax)
}

func waitForFireFlyReferenceUploadRetry(ctx context.Context, delay time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func isFireFlyTimeoutError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var timeoutErr interface{ Timeout() bool }
	if errors.As(err, &timeoutErr) && timeoutErr.Timeout() {
		return true
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "context deadline exceeded") || strings.Contains(text, "timeout") || strings.Contains(text, "timed out")
}

func reusableFireFlyReferenceBlobs(task *OpenAIImageTask, references []fireFlyNativeReferenceInput) []FireFlyReferenceBlob {
	blobs := reusableFireFlyReferenceBlobPrefix(task, references)
	if len(blobs) != len(references) {
		return nil
	}
	return blobs
}

func reusableFireFlyReferenceBlobPrefix(task *OpenAIImageTask, references []fireFlyNativeReferenceInput) []FireFlyReferenceBlob {
	if task == nil || len(references) == 0 || len(task.fireFlyReferenceBlobs) == 0 || len(task.fireFlyReferenceBlobs) > len(references) || !fireFlyReferenceBlobInputsValid(references, len(task.fireFlyReferenceBlobs)) || !fireFlyReferenceBlobCacheMatches(task, references) {
		return nil
	}
	for _, blob := range task.fireFlyReferenceBlobs {
		if strings.TrimSpace(blob.ID) == "" {
			return nil
		}
	}
	return cloneFireFlyReferenceBlobs(task.fireFlyReferenceBlobs)
}

func cacheFireFlyReferenceBlobPrefix(task *OpenAIImageTask, references []fireFlyNativeReferenceInput, blobs []FireFlyReferenceBlob) {
	if task == nil || len(references) == 0 || len(blobs) == 0 || len(blobs) > len(references) || !fireFlyReferenceBlobInputsValid(references, len(blobs)) {
		return
	}
	cacheKey := fireFlyReferenceBlobsCacheKey(references)
	if cacheKey == "" {
		return
	}
	for _, blob := range blobs {
		if strings.TrimSpace(blob.ID) == "" {
			return
		}
	}
	task.fireFlyReferenceBlobs = cloneFireFlyReferenceBlobs(blobs)
	task.fireFlyReferenceBlobsKey = cacheKey
}

func fireFlyReferenceBlobInputsValid(references []fireFlyNativeReferenceInput, count int) bool {
	if count <= 0 || count > len(references) {
		return false
	}
	for _, ref := range references[:count] {
		if ref.Upload != nil {
			if len(ref.Upload.Data) == 0 || fireFlyReferenceBytesCacheKey(ref) == "" {
				return false
			}
			continue
		}
		url := strings.TrimSpace(ref.URL)
		if url == "" {
			return false
		}
		if isOpenAIImageBase64DataURL(url) {
			if openAIInputMediaDataURLHash(url) == "" {
				return false
			}
			continue
		}
		if !isOpenAIImageRemoteURL(url) {
			return false
		}
	}
	return true
}

func fireFlyReferenceBlobCacheMatches(task *OpenAIImageTask, references []fireFlyNativeReferenceInput) bool {
	if task == nil || strings.TrimSpace(task.fireFlyReferenceBlobsKey) == "" {
		return false
	}
	return task.fireFlyReferenceBlobsKey == fireFlyReferenceBlobsCacheKey(references)
}

func fireFlyReferenceBlobsCacheKey(references []fireFlyNativeReferenceInput) string {
	if len(references) == 0 {
		return ""
	}
	keys := make([]string, len(references))
	for index, ref := range references {
		key := fireFlyReferenceBytesCacheKey(ref)
		if key == "" {
			return ""
		}
		keys[index] = key
	}
	encoded, err := json.Marshal(keys)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(encoded)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (s *OpenAIGatewayService) cacheAvailableFireFlyReferenceBytes(ctx context.Context, account *Account, task *OpenAIImageTask, references []fireFlyNativeReferenceInput, settings *FireFlySettings) {
	for index, ref := range references {
		if _, ok := reusableFireFlyReferenceBytes(task, references, index); ok {
			continue
		}
		reference, err := s.fireFlyReferenceBytes(ctx, account, ref, settings)
		if err != nil || len(reference.Data) == 0 {
			continue
		}
		cacheFireFlyReferenceBytes(task, references, index, reference)
	}
}

func reusableFireFlyReferenceBytes(task *OpenAIImageTask, references []fireFlyNativeReferenceInput, index int) (fireFlyNativeReferenceBytes, bool) {
	if task == nil || index < 0 || index >= len(references) || len(references) == 0 || len(task.fireFlyReferenceBytes) != len(references) {
		return fireFlyNativeReferenceBytes{}, false
	}
	cached := task.fireFlyReferenceBytes[index]
	if cached.Key == "" || cached.Key != fireFlyReferenceBytesCacheKey(references[index]) || len(cached.Data) == 0 {
		return fireFlyNativeReferenceBytes{}, false
	}
	return fireFlyNativeReferenceBytes{Data: cloneOpenAIImageBytes(cached.Data), ContentType: cached.ContentType}, true
}

func cacheFireFlyReferenceBytes(task *OpenAIImageTask, references []fireFlyNativeReferenceInput, index int, reference fireFlyNativeReferenceBytes) {
	if task == nil || index < 0 || index >= len(references) || len(references) == 0 || len(reference.Data) == 0 {
		return
	}
	cache := task.fireFlyReferenceBytes
	if len(cache) != len(references) {
		cache = make([]fireFlyReferenceBytesCache, len(references))
	} else {
		cache = cloneFireFlyReferenceBytesCache(cache)
	}
	cache[index] = fireFlyReferenceBytesCache{
		Key:         fireFlyReferenceBytesCacheKey(references[index]),
		Data:        cloneOpenAIImageBytes(reference.Data),
		ContentType: reference.ContentType,
	}
	task.fireFlyReferenceBytes = cache
}

func fireFlyReferenceBytesCacheKey(ref fireFlyNativeReferenceInput) string {
	if ref.Upload != nil {
		key := openAIInputMediaUploadKey(classifyOpenAIImagesMultipartReferenceField(ref.Upload.FieldName), ref.Upload)
		if key == "" {
			return ""
		}
		return "upload\x00" + key
	}
	if url := strings.TrimSpace(ref.URL); url != "" {
		return "url\x00" + openAIInputMediaValueKey("image", url)
	}
	return ""
}

type fireFlyNativeReferenceInput struct {
	URL         string
	Upload      *OpenAIImagesUpload
	FileName    string
	ContentType string
}

type fireFlyNativeReferenceBytes struct {
	Data        []byte
	ContentType string
}

func fireFlyReferenceInputProgressLabel(ref fireFlyNativeReferenceInput, index int) string {
	if ref.Upload != nil {
		return openAIReferenceUploadProgressLabel(*ref.Upload, index)
	}
	return openAIReferenceProgressLabel("image", ref.FileName, ref.URL, index)
}

func collectFireFlyNativeReferenceInputs(parsed *OpenAIImagesRequest) []fireFlyNativeReferenceInput {
	if parsed == nil {
		return nil
	}
	refs := make([]fireFlyNativeReferenceInput, 0, len(parsed.InputImageURLs)+len(parsed.Uploads)+len(parsed.referenceInputs))
	seen := make(map[string]struct{}, len(parsed.InputImageURLs)+len(parsed.Uploads)+len(parsed.referenceInputs))
	appendURL := func(rawURL string) {
		trimmed := strings.TrimSpace(rawURL)
		if trimmed == "" {
			return
		}
		key := "url\x00" + trimmed
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		refs = append(refs, fireFlyNativeReferenceInput{URL: trimmed})
	}
	appendUpload := func(upload *OpenAIImagesUpload) {
		if upload == nil || len(upload.Data) == 0 {
			return
		}
		key := "upload\x00" + openAIInputMediaUploadKey(classifyOpenAIImagesMultipartReferenceField(upload.FieldName), upload)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		refs = append(refs, fireFlyNativeReferenceInput{Upload: upload})
	}
	// Preserve the established FireFly order: URL aggregates, then multipart uploads,
	// then referenceInputs-only entries. Uploads and blob cache keys both use this slice.
	for _, imageURL := range parsed.InputImageURLs {
		appendURL(imageURL)
	}
	for i := range parsed.Uploads {
		upload := &parsed.Uploads[i]
		if classifyOpenAIImagesMultipartReferenceField(upload.FieldName) == "image" {
			appendUpload(upload)
		}
	}
	for i := range parsed.referenceInputs {
		ref := &parsed.referenceInputs[i]
		kind := classifyOpenAIImagesMultipartReferenceField(ref.FieldName)
		if kind != "" && kind != "image" {
			continue
		}
		if value := strings.TrimSpace(ref.Value); value != "" {
			appendURL(value)
			continue
		}
		if ref.Upload == nil {
			refs = append(refs, fireFlyNativeReferenceInput{URL: strings.TrimSpace(ref.Value)})
			continue
		}
		appendUpload(ref.Upload)
	}
	return refs
}

func (s *OpenAIGatewayService) fireFlyReferenceBytes(ctx context.Context, account *Account, ref fireFlyNativeReferenceInput, settings *FireFlySettings) (fireFlyNativeReferenceBytes, error) {
	if ref.Upload != nil {
		data := append([]byte(nil), ref.Upload.Data...)
		return fireFlyNativeReferenceBytes{Data: data, ContentType: normalizeFireFlyReferenceImageMIME(ref.Upload.ContentType, data)}, nil
	}
	url := strings.TrimSpace(ref.URL)
	if url == "" {
		return fireFlyNativeReferenceBytes{}, nil
	}
	if isOpenAIImageBase64DataURL(url) {
		data, err := base64.StdEncoding.DecodeString(stripOpenAIImageDataURLBase64Payload(url))
		if err != nil {
			return fireFlyNativeReferenceBytes{}, fmt.Errorf("decode firefly reference data url: %w", err)
		}
		return fireFlyNativeReferenceBytes{Data: data, ContentType: normalizeFireFlyReferenceImageMIME(openAIImageDataURLMIMEType(url), data)}, nil
	}
	if !isOpenAIImageRemoteURL(url) {
		return fireFlyNativeReferenceBytes{}, fmt.Errorf("firefly reference image url is invalid")
	}
	client := s.fireFlyImageClientForRequest()
	if client == nil {
		return fireFlyNativeReferenceBytes{}, fmt.Errorf("firefly image upstream transport is not configured")
	}
	data, header, err := client.DownloadReferenceArtifact(ctx, account, url, settings)
	if err != nil {
		return fireFlyNativeReferenceBytes{}, invalidFireFlyReferenceImageURLError(ctx, url, header, err)
	}
	return fireFlyNativeReferenceBytes{Data: data, ContentType: normalizeFireFlyReferenceImageMIME(header.Get("Content-Type"), data)}, nil
}

func invalidFireFlyReferenceImageURLError(ctx context.Context, rawURL string, header http.Header, err error) error {
	if err == nil {
		return nil
	}
	if mappedErr := openAIImagesResponseHeaderTimeoutError(ctx, "failed to download remote image reference from upstream", err); mappedErr != nil {
		return mappedErr
	}
	statusCode := http.StatusBadRequest
	downstreamStatusCode := 0
	var fireflyErr *FireFlyImageUpstreamError
	if errors.As(err, &fireflyErr) && fireflyErr != nil {
		if fireflyErr.StatusCode > 0 {
			downstreamStatusCode = fireflyErr.StatusCode
		}
		if header == nil {
			header = fireflyErr.Header
		}
	}
	message := fmt.Sprintf("Invalid image URL: %s", strings.TrimSpace(redactURLUserInfoInString(rawURL)))
	if downstreamStatusCode > 0 {
		message = fmt.Sprintf("%s returned status code %d", message, downstreamStatusCode)
	} else {
		message = fmt.Sprintf("%s could not be downloaded", message)
	}
	cause := &OpenAIImagesUpstreamError{
		StatusCode: statusCode,
		ErrorType:  "invalid_request_error",
		Code:       "invalid_image_url",
		Message:    message,
	}
	return &FireFlyImageUpstreamError{
		StatusCode: statusCode,
		Header:     cloneHTTPHeader(header),
		Body:       openAIImagesUpstreamErrorBody(cause),
		Cause:      cause,
		Category:   FireFlyErrorBadRequest,
		Code:       cause.Code,
		Message:    cause.Message,
		Retryable:  false,
		Failover:   false,
	}
}

func fireFlyImageArtifactsFromPresignedURLs(ctx context.Context, client *FireFlyImageClient, account *Account, urls []string, task *OpenAIImageTask, settings *FireFlySettings, progress *imageProgressReporter) ([]OpenAIImageArtifact, error) {
	if len(urls) == 0 {
		return nil, fmt.Errorf("upstream did not return image output")
	}
	images := make([]OpenAIImageArtifact, 0, len(urls))
	for index, imageURL := range urls {
		if err := progress.DownloadingResult(index + 1); err != nil {
			return nil, err
		}
		artifact, ok, err := fireFlyImageArtifactFromPresignedURL(ctx, client, account, imageURL, task, settings)
		if err != nil {
			return nil, err
		}
		if ok {
			images = append(images, artifact)
			markFireFlyAttemptArtifact(ctx)
		}
	}
	if len(images) == 0 {
		return nil, fmt.Errorf("upstream did not return image output")
	}
	return images, nil
}

func fireFlyImageArtifactFromPresignedURL(ctx context.Context, client *FireFlyImageClient, account *Account, imageURL string, task *OpenAIImageTask, settings *FireFlySettings) (OpenAIImageArtifact, bool, error) {
	data, header, err := client.DownloadArtifact(ctx, account, imageURL, settings)
	if err != nil {
		return OpenAIImageArtifact{}, false, err
	}
	b64 := base64.StdEncoding.EncodeToString(data)
	format := strings.ToLower(strings.TrimSpace(task.ResponseFormat))
	outputFormat, mimeType := fireFlyDownloadedImageFormat(data, header)
	raw := map[string]any{"mime_type": mimeType, "output_format": outputFormat}
	if format == "url" {
		raw["url"] = "data:" + mimeType + ";base64," + b64
	} else {
		raw["b64_json"] = b64
	}
	body, _ := json.Marshal(raw)
	artifact, ok := openAIImageArtifactFromResult(task, gjson.ParseBytes(body))
	if !ok {
		return OpenAIImageArtifact{}, false, nil
	}
	if format == "url" && artifact.URL == "" {
		artifact.URL = "data:" + mimeType + ";base64," + b64
	}
	artifact.Width, artifact.Height, _ = imageDimensionsFromBytes(data)
	return artifact, true, nil
}

func fireFlyDownloadedImageFormat(data []byte, header http.Header) (string, string) {
	contentType := ""
	if header != nil {
		contentType = header.Get("Content-Type")
	}
	imageType := resolveFireFlyReferenceImageType(contentType, data)
	return imageType.Format, imageType.MIME
}

type fireFlyReferenceImageType struct {
	MIME      string
	Extension string
	Format    string
}

var fireFlyReferenceImageTypes = []fireFlyReferenceImageType{
	{MIME: "image/jpeg", Extension: "jpg", Format: "jpeg"},
	{MIME: "image/png", Extension: "png", Format: "png"},
	{MIME: "image/webp", Extension: "webp", Format: "webp"},
}

func resolveFireFlyReferenceImageType(contentType string, data []byte) fireFlyReferenceImageType {
	if imageType, ok := fireFlyReferenceImageTypeByMIME(normalizeFireFlyReferenceContentTypeHeader(contentType)); ok {
		return imageType
	}
	return sniffFireFlyReferenceImageType(data)
}

func normalizeFireFlyReferenceImageMIME(contentType string, data []byte) string {
	return resolveFireFlyReferenceImageType(contentType, data).MIME
}

func fireFlyReferenceImageUpload(data []byte, contentType string) ([]byte, string, error) {
	if len(data) == 0 {
		return nil, "", fmt.Errorf("firefly reference image is empty")
	}
	if isFireFlyReferenceGIF(data) {
		webpData, err := convertFireFlyReferenceGIFToWebP(data)
		if err != nil {
			return nil, "", err
		}
		return webpData, "image/webp", nil
	}
	mediaType := normalizeFireFlyReferenceImageMIME(contentType, data)
	return append([]byte(nil), data...), mediaType, nil
}

func isFireFlyReferenceGIF(data []byte) bool {
	if len(data) < 6 {
		return false
	}
	header := string(data[:6])
	return header == "GIF87a" || header == "GIF89a"
}

func convertFireFlyReferenceGIFToWebP(data []byte) ([]byte, error) {
	img, err := gif.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("decode firefly gif reference image: %w", err)
	}
	var buf bytes.Buffer
	if err := webpencoder.Encode(&buf, img, &webpencoder.EncoderOptions{Lossless: true}); err != nil {
		return nil, fmt.Errorf("encode firefly gif reference image as webp: %w", err)
	}
	return buf.Bytes(), nil
}

func normalizeFireFlyReferenceContentTypeHeader(contentType string) string {
	trimmed := strings.TrimSpace(contentType)
	if trimmed == "" {
		return ""
	}
	if separator := strings.Index(trimmed, ";"); separator >= 0 {
		trimmed = strings.TrimSpace(trimmed[:separator])
	}
	trimmed = strings.ToLower(trimmed)
	if trimmed == "image/jpg" {
		return "image/jpeg"
	}
	return trimmed
}

func sniffFireFlyReferenceImageType(data []byte) fireFlyReferenceImageType {
	if len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff {
		return mustFireFlyReferenceImageType("image/jpeg")
	}
	if len(data) >= 8 && string(data[:8]) == "\x89PNG\r\n\x1a\n" {
		return mustFireFlyReferenceImageType("image/png")
	}
	if len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		return mustFireFlyReferenceImageType("image/webp")
	}
	return mustFireFlyReferenceImageType("image/jpeg")
}

func fireFlyReferenceImageTypeByMIME(mimeType string) (fireFlyReferenceImageType, bool) {
	mimeType = strings.ToLower(strings.TrimSpace(mimeType))
	for _, imageType := range fireFlyReferenceImageTypes {
		if imageType.MIME == mimeType {
			return imageType, true
		}
	}
	return fireFlyReferenceImageType{}, false
}

func mustFireFlyReferenceImageType(mimeType string) fireFlyReferenceImageType {
	imageType, ok := fireFlyReferenceImageTypeByMIME(mimeType)
	if ok {
		return imageType
	}
	return fireFlyReferenceImageTypes[0]
}

func fireFlyReferenceImageExtension(mimeType string) string {
	if imageType, ok := fireFlyReferenceImageTypeByMIME(mimeType); ok {
		return imageType.Extension
	}
	return mustFireFlyReferenceImageType("image/jpeg").Extension
}

func fireFlyModelSpecificPayload(parsed *OpenAIImagesRequest) map[string]any {
	if parsed == nil {
		return nil
	}
	payload := map[string]any{}
	if value := strings.TrimSpace(parsed.Quality); value != "" && !strings.EqualFold(value, "auto") {
		payload["quality"] = value
	}
	if value := strings.TrimSpace(parsed.Background); value != "" && !strings.EqualFold(value, "auto") {
		payload["background"] = value
	}
	if value := strings.TrimSpace(parsed.OutputFormat); value != "" {
		payload["output_format"] = value
	}
	if len(payload) == 0 {
		return nil
	}
	return payload
}

func fireFlyGenerateSeeds(n int) []int64 {
	if n <= 0 {
		n = 1
	}
	seeds := make([]int64, n)
	for i := range seeds {
		seeds[i] = int64(190654 + i)
	}
	return seeds
}

func resolveFireFlyImageSize(parsed *OpenAIImagesRequest) FireFlyGenerateSize {
	if parsed == nil {
		return FireFlyGenerateSize{Width: 1024, Height: 1024}
	}
	return parseFireFlyImageSize(parsed.Size, 1024, 1024)
}

func parseFireFlyImageSize(size string, defaultWidth, defaultHeight int) FireFlyGenerateSize {
	if defaultWidth <= 0 {
		defaultWidth = 1024
	}
	if defaultHeight <= 0 {
		defaultHeight = 1024
	}
	trimmed := strings.ToLower(strings.TrimSpace(size))
	if trimmed == "" || trimmed == "auto" {
		return FireFlyGenerateSize{Width: defaultWidth, Height: defaultHeight}
	}
	parts := strings.SplitN(trimmed, "x", 2)
	if len(parts) == 2 {
		width, widthErr := strconv.Atoi(strings.TrimSpace(parts[0]))
		height, heightErr := strconv.Atoi(strings.TrimSpace(parts[1]))
		if widthErr == nil && heightErr == nil && width > 0 && height > 0 {
			return FireFlyGenerateSize{Width: width, Height: height}
		}
	}
	return FireFlyGenerateSize{Width: defaultWidth, Height: defaultHeight}
}

type fireFlyNativeModel struct {
	ID      string
	Version string
}

func resolveFireFlyNativeModel(account *Account, requestModel string, settings *FireFlySettings) (string, string, string) {
	configuredModel := strings.TrimSpace(requestModel)
	if account != nil {
		if mapped := strings.TrimSpace(account.GetMappedModel(requestModel)); mapped != "" {
			configuredModel = mapped
		}
	}
	resolved := resolveFireFlyClientSettings(settings)
	if mapping, ok := fireFlyNativeModelMappingFromSettings(resolved.ModelMappings, configuredModel); ok {
		return mapping.UpstreamModelID, mapping.UpstreamModelVersion, configuredModel
	}
	defaultModel := strings.TrimSpace(resolved.DefaultModelID)
	if mapping, ok := fireFlyNativeModelMappingFromSettings(resolved.ModelMappings, defaultModel); ok {
		return mapping.UpstreamModelID, mapping.UpstreamModelVersion, defaultModel
	}
	if model, ok := fireFlyNativeModelMapping(defaultModel); ok {
		return model.ID, model.Version, defaultModel
	}
	return defaultModel, strings.TrimSpace(resolved.DefaultModelVersion), defaultModel
}

func fireFlyNativeModelMappingFromSettings(mappings []FireFlyModelMapping, modelID string) (FireFlyModelMapping, bool) {
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return FireFlyModelMapping{}, false
	}
	for _, mapping := range normalizeFireFlyModelMappings(mappings) {
		if mapping.ModelID == modelID {
			return mapping, true
		}
	}
	return FireFlyModelMapping{}, false
}

func fireFlyNativeModelMapping(model string) (fireFlyNativeModel, bool) {
	switch strings.ToLower(strings.TrimSpace(model)) {
	case "gpt-image-2", "gpt-image":
		return fireFlyNativeModel{ID: "gpt-image", Version: "2"}, true
	case "gpt-image-1.5":
		return fireFlyNativeModel{ID: "gpt-image", Version: "1.5"}, true
	case "gpt-image-1":
		return fireFlyNativeModel{ID: "gpt-image", Version: "1"}, true
	case "imagen-3":
		return fireFlyNativeModel{ID: "imagen", Version: "3.0-generate-002"}, true
	case "imagen-4":
		return fireFlyNativeModel{ID: "imagen", Version: "4.0-generate-preview"}, true
	case "gemini-flash", "gemini-flash-3":
		return fireFlyNativeModel{ID: "gemini-flash", Version: "nano-banana-3"}, true
	case "gemini-flash-1":
		return fireFlyNativeModel{ID: "gemini-flash", Version: "nano-banana"}, true
	case "flux-pro":
		return fireFlyNativeModel{ID: "fluxPro", Version: "1.1"}, true
	case "flux-ultra":
		return fireFlyNativeModel{ID: "fluxUltra", Version: "1.1"}, true
	case "flux-pro-2":
		return fireFlyNativeModel{ID: "flux", Version: "fluxPro-2"}, true
	case "flux-kontext-pro":
		return fireFlyNativeModel{ID: "flux", Version: "fluxKontextPro"}, true
	case "flux-kontext-max":
		return fireFlyNativeModel{ID: "flux", Version: "fluxKontextMax"}, true
	case "runway":
		return fireFlyNativeModel{ID: "runway-gen4-image", Version: ""}, true
	default:
		return fireFlyNativeModel{}, false
	}
}

func (s *OpenAIGatewayService) resolveFireFlySettings(ctx context.Context) (*FireFlySettings, error) {
	if s == nil {
		return nil, fmt.Errorf("openai gateway service is required")
	}
	if s.settingService != nil {
		settings, err := s.settingService.GetFireFlySettings(ctx)
		if err != nil {
			return nil, err
		}
		if settings != nil {
			return settings, nil
		}
	}
	return defaultFireFlySettings(), nil
}

func (s *OpenAIGatewayService) fireFlyImageClientForRequest() *FireFlyImageClient {
	if s == nil {
		return nil
	}
	if s.fireFlyImageClient != nil {
		return s.fireFlyImageClient.WithProxyResolver(s.proxyResolver)
	}
	return NewFireFlyImageClient(s.httpUpstream, s.proxyResolver)
}

func (s *OpenAIGatewayService) fireFlyAnonymousPoolForRequest() *FireFlyAnonymousPool {
	if s == nil || s.fireFlyAnonymousPool == nil {
		return NewFireFlyAnonymousPool()
	}
	return s.fireFlyAnonymousPool
}

func readFireFlyReferenceHTTPResponse(resp *http.Response) ([]byte, error) {
	if resp == nil {
		return nil, fmt.Errorf("firefly reference response is required")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= http.StatusBadRequest {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, fireFlyReadLimit))
		return nil, fireFlyImageUpstreamError(resp.StatusCode, resp.Header, body)
	}
	return readFireFlyLimitedResponse(resp.Body, fireFlyImageLimit)
}
