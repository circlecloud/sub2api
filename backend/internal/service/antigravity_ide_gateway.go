package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravityide"
	"github.com/Wei-Shaw/sub2api/internal/pkg/proberequest"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// AntigravityIDEInferenceProvider shares credential storage and refresh locks with
// management requests without depending on the default Antigravity gateway.
type AntigravityIDEInferenceProvider interface {
	GetAccessToken(context.Context, *Account) (string, error)
	ForceRefreshAccessToken(context.Context, *Account) (string, error)
	GetProjectID(context.Context, *Account) (string, error)
}

// AntigravityIDEModelDescriptorProvider is an optional account-scoped live model
// capability source. Providers without discovery retain static codec defaults.
type AntigravityIDEModelDescriptorProvider interface {
	GetModelDescriptor(context.Context, *Account, string) (*antigravityide.ModelDescriptor, error)
}

type antigravityIDEChannelPolicy interface {
	GetChannelForGroup(context.Context, int64) (*Channel, error)
	IsModelRestricted(context.Context, int64, string) bool
}

// AntigravityIDEGatewayService owns the IDE inference lifecycle. It deliberately
// has no reference to AntigravityGatewayService or its protocol implementation.
type AntigravityIDEGatewayService struct {
	provider       AntigravityIDEInferenceProvider
	httpUpstream   HTTPUpstream
	settingService *SettingService
	proxyResolver  *ProxyResolver
	channelPolicy  antigravityIDEChannelPolicy
	sessions       antigravityIDESessions
	baseURL        string
	sleep          func(context.Context, time.Duration) error
}

func NewAntigravityIDEGatewayService(provider AntigravityIDEInferenceProvider, httpUpstream HTTPUpstream, settingService *SettingService, proxyResolvers ...*ProxyResolver) *AntigravityIDEGatewayService {
	s := &AntigravityIDEGatewayService{
		provider: provider, httpUpstream: httpUpstream, settingService: settingService,
		baseURL: antigravityide.BaseURL, sleep: antigravityIDESleep,
	}
	if len(proxyResolvers) > 0 {
		s.proxyResolver = proxyResolvers[0]
	}
	return s
}

// SetChannelService installs the final physical-model admission check. Keeping
// this wiring separate preserves standalone construction for account probes.
func (s *AntigravityIDEGatewayService) SetChannelService(channelService *ChannelService) {
	if channelService == nil {
		s.channelPolicy = nil
		return
	}
	s.channelPolicy = channelService
}

type antigravityIDEProtocol uint8

const (
	antigravityIDEMessages antigravityIDEProtocol = iota
	antigravityIDEGemini
	antigravityIDEChat
	antigravityIDEResponses
)

type antigravityIDECall struct {
	protocol     antigravityIDEProtocol
	body         []byte
	originalBody []byte
	model        string
	stream       bool
	finite       bool
	includeUsage bool
	sticky       bool
	conversation string
	parsed       *ParsedRequest
	start        time.Time
	// Set only by the server-owned connection-test entrypoint.
	testPolicy    *antigravityide.ConnectionTestPolicy
	testOptions   AccountTestOptions
	testResult    *TestConnectionResult
	resolvedRoute *antigravityIDEResolvedRoute
}

func (s *AntigravityIDEGatewayService) Forward(ctx context.Context, c *gin.Context, account *Account, body []byte, isStickySession bool) (*ForwardResult, error) {
	return s.forward(ctx, c, account, antigravityIDECall{
		protocol: antigravityIDEMessages, body: body, originalBody: body,
		model: gjson.GetBytes(body, "model").String(), stream: gjson.GetBytes(body, "stream").Bool(),
		sticky: isStickySession, start: time.Now(),
	})
}

func (s *AntigravityIDEGatewayService) ForwardGemini(ctx context.Context, c *gin.Context, account *Account, originalModel string, action string, stream bool, body []byte, isStickySession bool, options ...ForwardGeminiOption) (*ForwardResult, error) {
	if action == "countTokens" {
		c.JSON(http.StatusOK, gin.H{"totalTokens": 0})
		return &ForwardResult{Model: originalModel}, nil
	}
	if action != "generateContent" && action != "streamGenerateContent" {
		return nil, antigravityIDEWriteError(c, antigravityIDEGemini, http.StatusNotFound, "Unsupported action")
	}
	opts := forwardGeminiOptions{}
	for _, apply := range options {
		if apply != nil {
			apply(&opts)
		}
	}
	return s.forward(ctx, c, account, antigravityIDECall{
		protocol: antigravityIDEGemini, body: body, originalBody: body, model: originalModel,
		stream: stream, sticky: isStickySession, conversation: opts.sessionHash, start: time.Now(),
	})
}

func (s *AntigravityIDEGatewayService) ForwardAsChatCompletions(ctx context.Context, c *gin.Context, account *Account, body []byte, parsed *ParsedRequest) (*ForwardResult, error) {
	return s.forward(ctx, c, account, antigravityIDECall{
		protocol: antigravityIDEChat, body: body, originalBody: body,
		model: gjson.GetBytes(body, "model").String(), stream: gjson.GetBytes(body, "stream").Bool(),
		includeUsage: gjson.GetBytes(body, "stream_options.include_usage").Bool(),
		parsed:       parsed, start: time.Now(),
	})
}

func (s *AntigravityIDEGatewayService) ForwardAsResponses(ctx context.Context, c *gin.Context, account *Account, body []byte, parsed *ParsedRequest) (*ForwardResult, error) {
	return s.forward(ctx, c, account, antigravityIDECall{
		protocol: antigravityIDEResponses, body: body, originalBody: body,
		model: gjson.GetBytes(body, "model").String(), stream: gjson.GetBytes(body, "stream").Bool(),
		parsed: parsed, start: time.Now(),
	})
}

func (s *AntigravityIDEGatewayService) forward(ctx context.Context, c *gin.Context, account *Account, call antigravityIDECall) (*ForwardResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if account == nil || account.Platform != PlatformAntigravity || account.Type != AccountTypeOAuth {
		return nil, antigravityIDEWriteError(c, call.protocol, http.StatusBadRequest, "IDE inference requires an Antigravity OAuth account")
	}
	if call.model == "" || !json.Valid(call.body) {
		return nil, antigravityIDEWriteError(c, call.protocol, http.StatusBadRequest, "A model and valid JSON body are required")
	}
	maxBody := int64(256 << 20)
	if s.settingService != nil && s.settingService.cfg != nil && s.settingService.cfg.Gateway.MaxBodySize > 0 {
		maxBody = s.settingService.cfg.Gateway.MaxBodySize
	}
	if int64(len(call.originalBody)) > maxBody || int64(len(call.body)) > maxBody {
		return nil, antigravityIDEWriteError(c, call.protocol, http.StatusRequestEntityTooLarge, "Request body too large")
	}
	if s.provider == nil || s.httpUpstream == nil {
		return nil, antigravityIDEWriteError(c, call.protocol, http.StatusBadGateway, "IDE inference is unavailable")
	}
	model, err := resolveAntigravityIDECallModel(account, call.model, call.resolvedRoute)
	if err != nil {
		return nil, antigravityIDEWriteError(c, call.protocol, http.StatusForbidden, err.Error())
	}
	if geminiImageGenerationDenied(c, call.originalBody, call.model, model) {
		return nil, antigravityIDEWriteError(c, call.protocol, http.StatusBadRequest, ImageGenerationPermissionMessage())
	}
	project, err := s.provider.GetProjectID(ctx, account)
	if err != nil {
		return nil, antigravityIDEAuthError(err)
	}
	token, err := s.provider.GetAccessToken(ctx, account)
	if err != nil {
		return nil, antigravityIDEAuthError(err)
	}
	plan := antigravityide.V1InternalPlan{Project: project, Model: model}
	var encoded []byte
	if call.protocol == antigravityIDEGemini {
		plan = s.sessions.prepare(c, account, call, plan, time.Now())
		descriptor := s.modelDescriptor(ctx, account, antigravityide.PhysicalModelID(model))
		applyAntigravityIDEDetectionThinking(call, descriptor)
		encoded, plan, err = antigravityide.PrepareGeminiWithConnectionTestPolicy(call.body, plan, call.testPolicy, descriptor)
	} else {
		protocol := antigravityide.ProtocolAnthropic
		if call.protocol == antigravityIDEChat {
			protocol = antigravityide.ProtocolOpenAIChat
		} else if call.protocol == antigravityIDEResponses {
			protocol = antigravityide.ProtocolOpenAIResponses
		}
		// Decode the original wire format so source image/search intents and
		// signed tool history survive without a lossy intermediate protocol.
		var request *antigravityide.CanonicalRequest
		request, err = antigravityide.DecodeClientRequestAsForModel(protocol, call.body, model)
		if err == nil {
			plan.Intent = request.RequestIntent()
			plan = s.sessions.prepare(c, account, call, plan, time.Now())
			plan = antigravityide.NormalizePlan(plan)
			descriptor := s.modelDescriptor(ctx, account, plan.Model)
			applyAntigravityIDEDetectionThinking(call, descriptor)
			encoded, err = antigravityide.EncodeV1InternalRequestWithConnectionTestPolicy(request, plan, call.testPolicy, descriptor)
		}
	}
	if err != nil {
		return nil, antigravityIDEWriteError(c, call.protocol, http.StatusBadRequest, err.Error())
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	actualModel := gjson.GetBytes(encoded, "model").String()
	if actualModel == "" {
		actualModel = plan.Model
	}
	if call.resolvedRoute != nil && actualModel != call.resolvedRoute.physicalModel {
		return nil, antigravityIDEWriteError(c, call.protocol, http.StatusBadRequest, "IDE detection model changed during encoding")
	}
	if err := s.checkFinalModel(ctx, c, call, actualModel); err != nil {
		return nil, err
	}
	call.finite = plan.EffectiveAction() == "generateContent"
	if call.finite {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 10*time.Minute)
		defer cancel()
	}
	baseURL := s.baseURL
	if baseURL == "" {
		baseURL = antigravityide.BaseURL
	}
	proxyURL, err := ResolveAccountProxyURL(ctx, s.proxyResolver, account, baseURL)
	if err != nil {
		return nil, fmt.Errorf("resolve IDE proxy: %w", err)
	}
	beginUpstreamResponseModelObservation(c)
	beginGeminiImageOutputObservation(c)
	result := &ForwardResult{Model: call.model, UpstreamModel: actualModel, Stream: call.stream, ImageEndpoint: plan.Intent == antigravityide.IntentImageGen}
	result.ImageInputSize = gjson.GetBytes(encoded, "request.generationConfig.imageConfig.imageSize").String()
	result.imageInputSizeCaptured = true
	result.ImageSize = normalizeOpenAIImageSizeTier(result.ImageInputSize)
	gjson.GetBytes(encoded, "request.contents").ForEach(func(_, content gjson.Result) bool {
		content.Get("parts").ForEach(func(_, part gjson.Result) bool {
			mime := part.Get("inlineData.mimeType").String()
			if strings.HasPrefix(mime, "image/") {
				result.ImageInputCount++
			} else if mime != "" {
				result.FileInputCount++
			}
			return true
		})
		return true
	})
	if effort := gjson.GetBytes(encoded, "request.generationConfig.thinkingConfig.thinkingLevel").String(); effort != "" {
		result.ReasoningEffort = antigravityIDEStringPointer(strings.ToLower(effort))
	}
	result.ReasoningEffortCaptured = true
	result.RequestedReasoningEffort = antigravityIDERequestedEffort(call.originalBody)
	result.ServiceTier = antigravityIDEStringPointer(gjson.GetBytes(call.originalBody, "service_tier").String())
	testUpstream := s.httpUpstream
	if call.testPolicy != nil {
		if ctx.Value(antigravityTestAttachmentsKey{}) == true {
			testUpstream = antigravityTestAttachmentTransport{testUpstream}
		}
		testUpstream = accountTestAuditTransport{testUpstream}
	}
	refreshed, transientRetries := false, 0
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		upstreamCtx := WithHTTPUpstreamRedirectsDisabled(WithHTTPUpstreamProfile(ctx, HTTPUpstreamProfileAntigravityIDE))
		if _, configured := HTTPUpstreamResponseHeaderTimeoutFromContext(upstreamCtx); !configured {
			headerTimeout := 120 * time.Second
			if call.finite {
				headerTimeout = 10 * time.Minute
			}
			upstreamCtx = WithHTTPUpstreamResponseHeaderTimeout(upstreamCtx, headerTimeout)
		}
		req, reqErr := antigravityide.NewAPIRequestWithURL(upstreamCtx, baseURL, plan.EffectiveAction(), token, encoded)
		if reqErr != nil {
			return nil, reqErr
		}
		resp, sendErr := testUpstream.Do(req, proxyURL, account.ID, account.Concurrency)
		if sendErr != nil {
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, &UpstreamFailoverError{StatusCode: http.StatusBadGateway, Origin: GatewayFailureOriginUpstream, Cause: sendErr, ProxyPoolTransportFailure: true}
		}
		if resp == nil || resp.Body == nil {
			return nil, &UpstreamFailoverError{StatusCode: http.StatusBadGateway, Origin: GatewayFailureOriginUpstream, Cause: errors.New("empty IDE HTTP response")}
		}
		if s.proxyResolver != nil {
			s.proxyResolver.ReportUpstreamStatusForContext(ctx, account, "", resp.StatusCode)
		}
		var errorBody []byte
		var upstreamErr *antigravityide.UpstreamError
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if call.parsed != nil && call.parsed.OnUpstreamAccepted != nil {
				call.parsed.OnUpstreamAccepted()
				call.parsed.OnUpstreamAccepted = nil
			}
			result.UpstreamHeaders, result.ResponseHeaders = resp.Header.Clone(), resp.Header.Clone()
			result.RequestID = antigravityIDERequestID(resp.Header)
			consumeErr := s.consume(ctx, c, resp, call, result)
			_ = resp.Body.Close()
			result.Duration = time.Since(call.start)
			if call.testPolicy == nil {
				result.ImageCount = observedGeminiImageOutputs(c)
				applyObservedGeminiImageSizes(c, result, result.ImageInputSize)
				result.ImageCount = max(result.ImageCount, len(result.ImageOutputSizes))
			}
			if consumeErr == nil || c.Writer.Written() || ctx.Err() != nil {
				return result, consumeErr
			}
			if !errors.As(consumeErr, &upstreamErr) {
				return nil, &UpstreamFailoverError{StatusCode: http.StatusBadGateway, Origin: GatewayFailureOriginUpstream, Cause: consumeErr, ResponseHeaders: resp.Header.Clone()}
			}
			// RPC errors may arrive inside an HTTP 200 SSE/JSON envelope.
			// Before commitment they use the same refresh/retry classification.
			resp.StatusCode = upstreamErr.StatusCode
			errorBody, _ = json.Marshal(gin.H{"error": gin.H{"code": upstreamErr.StatusCode, "status": upstreamErr.Status, "reason": upstreamErr.Reason}})
		}
		if upstreamErr == nil {
			var readErr error
			errorBody, readErr = io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
			_ = resp.Body.Close()
			if len(errorBody) > 1<<20 {
				errorBody = errorBody[:1<<20]
			}
			if readErr != nil && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			upstreamErr = antigravityide.ParseUpstreamError(resp.StatusCode, errorBody)
		}
		if resp.StatusCode == http.StatusUnauthorized && !refreshed && !proberequest.Enabled(ctx) {
			refreshed = true
			token, err = s.provider.ForceRefreshAccessToken(ctx, account)
			if err != nil {
				return nil, antigravityIDEAuthError(err)
			}
			continue
		}
		upstreamErr.ObserveRetryAfter(resp.Header.Get("Retry-After"), time.Now())
		// Keep retries bounded while a gateway account slot is held. The outer
		// scheduler owns long cooldowns and account failover, not this service.
		quota := upstreamErr.QuotaResetDelay > 0 || !upstreamErr.QuotaResetTime.IsZero() || strings.Contains(strings.ToUpper(upstreamErr.Reason), "QUOTA")
		transient429 := resp.StatusCode == http.StatusTooManyRequests && !quota
		retryBudget := 2
		if transient429 {
			retryBudget = 5
		} // Source's first short-backoff round.
		retry := (transient429 || resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusBadGateway) && plan.EffectiveAction() == "streamGenerateContent" && transientRetries < retryBudget
		delay := upstreamErr.RetryDelay
		if delay <= 0 {
			delay = 1500 * time.Millisecond
		}
		if retryAfter := time.Until(upstreamErr.RetryAfterTime); retryAfter > delay {
			delay = retryAfter
		}
		if retry && delay <= 3*time.Second && !proberequest.Enabled(ctx) {
			transientRetries++
			wait := s.sleep
			if wait == nil {
				wait = antigravityIDESleep
			}
			if err := wait(ctx, delay); err != nil {
				return nil, err
			}
			continue
		}
		failover := &UpstreamFailoverError{
			StatusCode: resp.StatusCode, Origin: GatewayFailureOriginUpstream, ResponseBody: errorBody,
			ResponseHeaders: resp.Header.Clone(), UpstreamRequestID: antigravityIDERequestID(resp.Header),
			ForceCacheBilling: call.sticky, Cause: upstreamErr,
			HideResponseBodyInError: call.testPolicy != nil && ctx.Value(antigravityTestAttachmentsKey{}) == true,
		}
		if transient429 {
			failover.RequestScopedTransient = true
		}
		switch resp.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests, http.StatusNotFound:
			return nil, failover
		default:
			if resp.StatusCode >= 500 {
				return nil, failover
			}
			return nil, antigravityIDEWriteError(c, call.protocol, resp.StatusCode, "IDE upstream rejected the request")
		}
	}
}

func (s *AntigravityIDEGatewayService) checkFinalModel(ctx context.Context, c *gin.Context, call antigravityIDECall, model string) error {
	if s.channelPolicy == nil {
		return nil
	}
	groupID, selected := AntigravityIDEGroupIDFromContext(ctx)
	if !selected {
		if call.parsed != nil {
			groupID = call.parsed.GroupID
		}
		if groupID == nil {
			if key := getAPIKeyFromContext(c); key != nil {
				groupID = key.GroupID
			}
		}
	}
	if groupID == nil {
		return nil
	}
	channel, err := s.channelPolicy.GetChannelForGroup(ctx, *groupID)
	if err != nil {
		return antigravityIDEWriteError(c, call.protocol, http.StatusBadGateway, "Failed to load channel model policy")
	}
	if channel != nil && channel.RestrictModels && channel.BillingModelSource == BillingModelSourceUpstream && s.channelPolicy.IsModelRestricted(ctx, *groupID, model) {
		MarkOpsClientBusinessLimited(c, OpsClientBusinessLimitedReasonLocalFeatureGate)
		return antigravityIDEWriteError(c, call.protocol, http.StatusForbidden, "The upstream model is not enabled by this channel")
	}
	return nil
}

func (s *AntigravityIDEGatewayService) modelDescriptor(ctx context.Context, account *Account, model string) *antigravityide.ModelDescriptor {
	provider, ok := s.provider.(AntigravityIDEModelDescriptorProvider)
	if !ok {
		return nil
	}
	descriptor, err := provider.GetModelDescriptor(ctx, account, model)
	if err != nil {
		return nil
	}
	return descriptor
}

func antigravityIDEAuthError(err error) error {
	return &UpstreamFailoverError{StatusCode: http.StatusBadGateway, Origin: GatewayFailureOriginLocal, Cause: err, ResponseBody: []byte(`{"error":{"message":"Failed to obtain IDE credentials"}}`)}
}

func antigravityIDEWriteError(c *gin.Context, protocol antigravityIDEProtocol, status int, message string) error {
	if c != nil && !c.Writer.Written() {
		switch protocol {
		case antigravityIDEGemini:
			c.JSON(status, gin.H{"error": gin.H{"code": status, "status": http.StatusText(status), "message": message}})
		case antigravityIDEMessages:
			c.JSON(status, gin.H{"type": "error", "error": gin.H{"type": "api_error", "message": message}})
		default:
			c.JSON(status, gin.H{"error": gin.H{"type": "upstream_error", "message": message}})
		}
	}
	return errors.New(message)
}

func antigravityIDESleep(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func antigravityIDERequestID(headers http.Header) string {
	for _, key := range []string{"x-request-id", "x-goog-request-id", "request-id", "x-cloudaicompanion-request-id"} {
		if value := headers.Get(key); value != "" {
			return value
		}
	}
	return ""
}

func antigravityIDEStringPointer(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func antigravityIDERequestedEffort(body []byte) *string {
	for _, key := range []string{"reasoning.effort", "reasoning_effort", "output_config.effort", "generationConfig.thinkingConfig.thinkingLevel"} {
		if value := gjson.GetBytes(body, key).String(); value != "" {
			return antigravityIDEStringPointer(strings.ToLower(value))
		}
	}
	return nil
}
