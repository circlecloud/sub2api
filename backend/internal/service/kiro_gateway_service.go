package service

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"syscall"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/httpclient"
	"github.com/Wei-Shaw/sub2api/internal/pkg/kiro"
	"github.com/gin-gonic/gin"
)

type kiroUpstreamClient interface {
	Do(ctx context.Context, accessToken string, payload *kiro.KiroPayload) (*kiro.ClientResponse, error)
	DoWithOptions(ctx context.Context, accessToken string, payload *kiro.KiroPayload, opts kiro.RequestOptions) (*kiro.ClientResponse, error)
}

type KiroGatewayServiceDeps struct {
	AccountRepo      AccountRepository
	Cache            GatewayCache
	TokenProvider    *KiroTokenProvider
	RateLimitService *RateLimitService
	Client           kiroUpstreamClient
	UsageFetcher     KiroUsageFetcher
	SettingService   *SettingService
	ProxyResolver    *ProxyResolver
	Config           *config.Config
}

type KiroGatewayService struct {
	accountRepo      AccountRepository
	cache            GatewayCache
	tokenProvider    *KiroTokenProvider
	rateLimitService *RateLimitService
	client           kiroUpstreamClient
	usageFetcher     KiroUsageFetcher
	settingService   *SettingService
	proxyResolver    *ProxyResolver
	cfg              *config.Config

	// streamIdleTimeoutOverride replaces the configured stream idle limit
	// when positive; tests use it for sub-second intervals.
	streamIdleTimeoutOverride time.Duration
}

func NewKiroGatewayService(deps KiroGatewayServiceDeps) *KiroGatewayService {
	return &KiroGatewayService{
		accountRepo:      deps.AccountRepo,
		cache:            deps.Cache,
		tokenProvider:    deps.TokenProvider,
		rateLimitService: deps.RateLimitService,
		client:           deps.Client,
		usageFetcher:     deps.UsageFetcher,
		settingService:   deps.SettingService,
		proxyResolver:    deps.ProxyResolver,
		cfg:              deps.Config,
	}
}

func (s *KiroGatewayService) upstreamClientForAccount(ctx context.Context, account *Account, opts kiro.RequestOptions) (kiroUpstreamClient, error) {
	if s != nil && s.client != nil {
		return s.client, nil
	}
	var proxyResolver *ProxyResolver
	if s != nil {
		proxyResolver = s.proxyResolver
	}
	targetURL := kiro.DefaultIDEEndpoint(opts).URL
	proxyURL, err := ResolveAccountProxyURL(ctx, proxyResolver, account, targetURL)
	if err != nil {
		return nil, fmt.Errorf("resolve kiro upstream proxy: %w", err)
	}
	httpClient, err := httpclient.GetClient(kiroUpstreamHTTPClientOptions(proxyURL))
	if err != nil {
		return nil, fmt.Errorf("build kiro upstream proxy client: %w", err)
	}
	return kiro.NewClient(kiro.ClientOptions{HTTPClient: httpClient, ExchangeObserver: kiroAccountTestExchangeObserver(proxyURL)}), nil
}

// kiroResponseHeaderTimeout bounds only the wait for Kiro response headers,
// matching the other upstreams. The streamed body is not bounded by it.
const kiroResponseHeaderTimeout = 300 * time.Second

// kiroUpstreamHTTPClientOptions sets no total client timeout so long
// generateAssistantResponse streams are not cut off while reading the body.
func kiroUpstreamHTTPClientOptions(proxyURL string) httpclient.Options {
	return httpclient.Options{
		ProxyURL:              proxyURL,
		ResponseHeaderTimeout: kiroResponseHeaderTimeout,
	}
}

func kiroAccountTestExchangeObserver(proxyURL string) kiro.ExchangeObserver {
	return func(req *http.Request, send func() (*http.Response, error)) (*http.Response, error) {
		rememberAccountTestDiagnosticProxy(req, proxyURL)
		return observeAccountTestExchange(req, send)
	}
}

func (s *KiroGatewayService) ForwardAnthropic(ctx context.Context, c *gin.Context, account *Account, body []byte, parsed kiro.AnthropicRequest, hasBoundSession bool) (*ForwardResult, error) {
	start := time.Now()
	if s == nil {
		s = NewKiroGatewayService(KiroGatewayServiceDeps{})
	}
	if account == nil {
		return nil, s.writeClaudeError(c, http.StatusBadRequest, "invalid_request_error", "account is nil")
	}

	req, stream, err := parseKiroAnthropicRequest(body, parsed)
	if err != nil {
		return nil, s.writeClaudeError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
	}
	requestModel := strings.TrimSpace(req.Model)
	if requestModel == "" {
		return nil, s.writeClaudeError(c, http.StatusBadRequest, "invalid_request_error", "model is required")
	}
	originalModel := strings.TrimSpace(req.OriginalModel)
	if originalModel == "" {
		originalModel = requestModel
	}
	mappedModel, supported := s.settingService.KiroResolveSupportedModel(ctx, account, requestModel)
	contextWindow := s.resolveKiroContextWindow(ctx, requestModel, mappedModel)
	if !supported {
		return nil, &UpstreamFailoverError{
			Origin:                 GatewayFailureOriginLocal,
			StatusCode:             http.StatusPaymentRequired,
			ResponseBody:           []byte("kiro subscription does not support requested model"),
			RetryableOnSameAccount: false,
			Phase:                  "model_selection",
		}
	}

	payload, err := kiro.TranslateAnthropicRequestWithOptions(req, mappedModel, s.kiroTranslateOptions(ctx))
	if err != nil {
		return nil, s.writeClaudeError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
	}

	accessToken, err := s.getAccessToken(ctx, account)
	if err != nil {
		recordKiroLocalRejection(c, "kiro access token unavailable: "+err.Error())
		return nil, s.writeClaudeError(c, http.StatusBadGateway, "upstream_error", err.Error())
	}

	requestOptions := s.buildKiroRequestOptions(ctx, account)

	client, err := s.upstreamClientForAccount(ctx, account, requestOptions)
	if err != nil {
		return nil, s.handleKiroClientError(ctx, c, account, err, hasBoundSession, GatewayFailureOriginLocal)
	}
	upstreamStart := time.Now()
	clientResp, err := client.DoWithOptions(ctx, accessToken, payload, requestOptions)
	if err != nil {
		return nil, s.handleKiroClientError(ctx, c, account, err, hasBoundSession, GatewayFailureOriginUpstream)
	}
	if clientResp == nil || clientResp.Response == nil {
		return nil, &UpstreamFailoverError{Origin: GatewayFailureOriginUpstream, StatusCode: http.StatusBadGateway, RetryableOnSameAccount: true, Phase: "response_header"}
	}
	firstByteTracker := trackResponseFirstByte(clientResp.Response, upstreamStart)
	defer clientResp.Response.Body.Close()
	contextUsage := s.contextUsageSession(ctx, c)
	cachedContext := contextUsage.cachedContext(ctx)

	usage := ClaudeUsage{}
	var firstTokenMs, streamFirstEventMs *int
	var meteringCreditCost *float64
	var contextUsagePercentage *float64
	clientDisconnect := false
	if stream {
		streamWriter := newKiroStreamWriterWithContextWindow(c, originalModel, start, contextWindow.Window)
		streamWriter.conv.SetCachedContext(cachedContext)
		if err := streamWriter.begin(); err != nil {
			return nil, err
		}
		streamBody := newKiroIdleTimeoutReadCloser(clientResp.Response.Body, s.kiroStreamIdleTimeout())
		defer func() { _ = streamBody.Close() }()
		decoder := kiro.NewEventStreamDecoder(streamBody)
		for {
			event, err := decoder.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				s.recordKiroStreamError(c, account, err)
				return nil, streamWriter.writeError("upstream_error", "Failed to parse Kiro event stream")
			}
			meteringCreditCost = addKiroMeteringCreditCost(meteringCreditCost, event)
			if event.ContextUsagePercentage != nil {
				contextUsagePercentage = cloneFloat64Ptr(event.ContextUsagePercentage)
			}
			if err := streamWriter.handleEvent(event); err != nil {
				return nil, streamWriter.writeError("upstream_error", err.Error())
			}
			recordKiroFirstOutput(firstByteTracker, streamWriter.conv)
		}
		finishErr := streamWriter.finish()
		usage = streamWriter.usage()
		firstTokenMs, streamFirstEventMs = firstByteTracker.OutputLatencies()
		if finishErr != nil {
			// The terminal frames did not reach the client.
			clientDisconnect = true
			_ = streamWriter.writeError("upstream_error", "Failed to finalize Kiro event stream")
		}
	} else {
		events, err := kiro.DecodeEventStream(clientResp.Response.Body)
		if err != nil {
			s.recordKiroStreamError(c, account, err)
			return nil, &UpstreamFailoverError{
				Origin:                 GatewayFailureOriginUpstream,
				StatusCode:             http.StatusBadGateway,
				ResponseBody:           []byte(err.Error()),
				ForceCacheBilling:      hasBoundSession,
				RetryableOnSameAccount: true,
				Phase:                  "first_token",
			}
		}
		if len(events) == 0 {
			s.recordKiroStreamError(c, account, errKiroEmptyEventStream)
			return nil, &UpstreamFailoverError{
				Origin:                 GatewayFailureOriginUpstream,
				StatusCode:             http.StatusBadGateway,
				ResponseBody:           []byte(errKiroEmptyEventStream.Error()),
				ForceCacheBilling:      hasBoundSession,
				RetryableOnSameAccount: true,
				Phase:                  "first_token",
			}
		}
		meteringCreditCost = kiroMeteringCreditCost(events)
		contextUsagePercentage = lastKiroContextUsagePercentage(events)
		usage = writeKiroNonStreamingClaudeResponseWithContextWindow(c, originalModel, events, contextWindow.Window, cachedContext)
	}

	upstreamModel := ""
	if mappedModel != originalModel {
		upstreamModel = mappedModel
	}
	upstreamUsage := kiroMeteringUpstreamUsageMetric(ctx, s.settingService, meteringCreditCost)
	var creditCost *float64
	if upstreamUsage != nil {
		creditCost = &upstreamUsage.Quantity
	}
	result := &ForwardResult{
		RequestID:              requestIDFromHeader(clientResp.Response.Header),
		Usage:                  usage,
		Model:                  originalModel,
		UpstreamModel:          upstreamModel,
		Stream:                 stream,
		Duration:               time.Since(start),
		FirstTokenMs:           firstTokenMs,
		FirstByteMs:            firstByteTracker.Value(),
		StreamFirstEventMs:     streamFirstEventMs,
		ResponseHeaders:        clientResp.Response.Header.Clone(),
		CreditCost:             creditCost,
		UpstreamUsage:          upstreamUsage,
		ContextUsagePercentage: contextUsagePercentage,
		ClientDisconnect:       clientDisconnect,
	}
	contextUsage.remember(ctx, c, result)
	return result, nil
}

func kiroMeteringCreditCost(events []kiro.KiroEvent) *float64 {
	var total *float64
	for _, event := range events {
		total = addKiroMeteringCreditCost(total, event)
	}
	return total
}

func addKiroMeteringCreditCost(total *float64, event kiro.KiroEvent) *float64 {
	if event.MeteringUsage == nil || *event.MeteringUsage <= 0 {
		return total
	}
	if total == nil {
		initial := 0.0
		total = &initial
	}
	*total += *event.MeteringUsage
	return total
}

func kiroMeteringUpstreamUsageMetric(ctx context.Context, settingService *SettingService, metering *float64) *UpstreamUsageMetric {
	if metering == nil {
		return nil
	}
	rate := defaultKiroCreditUSDRate
	if settingService != nil {
		rate = settingService.GetKiroCreditUSDRate(ctx)
	}
	credits := *metering
	if credits < 0 {
		credits = 0
	}
	return &UpstreamUsageMetric{Quantity: credits, Unit: "kiro_credit", USDPerUnit: rate, Source: "metering_event"}
}

func parseKiroAnthropicRequest(body []byte, parsed kiro.AnthropicRequest) (kiro.AnthropicRequest, bool, error) {
	var envelope struct {
		kiro.AnthropicRequest
		Stream bool `json:"stream"`
	}
	if len(body) > 0 {
		if err := json.Unmarshal(body, &envelope); err != nil {
			return kiro.AnthropicRequest{}, false, err
		}
	}
	req := envelope.AnthropicRequest
	if parsed.Model != "" {
		req.Model = parsed.Model
	}
	if parsed.OriginalModel != "" {
		req.OriginalModel = parsed.OriginalModel
	}
	if len(parsed.Messages) > 0 {
		req.Messages = parsed.Messages
	}
	if len(parsed.System) > 0 {
		req.System = parsed.System
	}
	if parsed.MaxTokens > 0 {
		req.MaxTokens = parsed.MaxTokens
	}
	if parsed.Temperature != nil {
		req.Temperature = parsed.Temperature
	}
	if parsed.TopP != nil {
		req.TopP = parsed.TopP
	}
	if len(parsed.Tools) > 0 {
		req.Tools = parsed.Tools
	}
	return req, envelope.Stream, nil
}

// KiroAccountSupportsRequestedModel reports whether the default Kiro model list supports the requested model.
func KiroAccountSupportsRequestedModel(account *Account, requestedModel string) bool {
	_, supported := KiroResolveSupportedModel(nil, account, requestedModel)
	return supported
}

func kiroAccountSupportsRequestedModel(account *Account, requestedModel string) bool {
	return KiroAccountSupportsRequestedModel(account, requestedModel)
}

// kiroTranslateOptions resolves per-request image options from Kiro system
// settings. A missing setting service or read failure keeps the defaults
// (history tool result images omitted, no resizing).
func (s *KiroGatewayService) kiroTranslateOptions(ctx context.Context) kiro.TranslateOptions {
	if s == nil || s.settingService == nil {
		return kiro.TranslateOptions{}
	}
	settings := s.settingService.kiroSettingsCached(ctx)
	return kiro.TranslateOptions{
		KeepHistoryImages:   settings.KeepHistoryImagesEnabled,
		DownscaleManyImages: settings.KeepHistoryImagesEnabled && settings.ManyImageDownscaleEnabled,
	}
}

func KiroAccountHasFreeSubscription(account *Account) bool {
	return kiroAccountHasFreeSubscription(account)
}

func kiroAccountHasFreeSubscription(account *Account) bool {
	if account == nil {
		return false
	}
	title := strings.ToUpper(strings.TrimSpace(account.GetExtraString("kiro_subscription_title")))
	return strings.Contains(title, "FREE")
}

func resolveKiroMappedModel(account *Account, requestedModel string) string {
	mappedModel, _ := resolveKiroModelMapping(account, requestedModel)
	return mappedModel
}

func buildKiroRequestOptions(account *Account) kiro.RequestOptions {
	return buildKiroRequestOptionsWithSettings(context.Background(), account, nil)
}

func (s *KiroGatewayService) buildKiroRequestOptions(ctx context.Context, account *Account) kiro.RequestOptions {
	var settingService *SettingService
	if s != nil {
		settingService = s.settingService
	}
	return buildKiroRequestOptionsWithSettings(ctx, account, settingService)
}

func buildKiroRequestOptionsWithSettings(ctx context.Context, account *Account, settingService *SettingService) kiro.RequestOptions {
	if account == nil {
		return kiro.RequestOptions{}
	}
	region := account.GetCredential("region")
	apiRegion := account.GetCredential("api_region")
	profileARN := account.GetCredential("profile_arn")
	if settingService != nil {
		if settings, err := settingService.kiroSettingsCachedWithError(ctx); err == nil {
			if strings.TrimSpace(region) == "" {
				region = settings.DefaultRegion
			}
			if strings.TrimSpace(apiRegion) == "" {
				apiRegion = settings.DefaultRegion
			}
			if strings.TrimSpace(profileARN) == "" {
				profileARN = settings.DefaultProfileARN
			}
		}
	}
	return kiro.RequestOptions{
		Region:        strings.TrimSpace(region),
		APIRegion:     strings.TrimSpace(apiRegion),
		MachineID:     resolveKiroMachineID(account),
		ProfileARN:    strings.TrimSpace(profileARN),
		KiroVersion:   account.GetCredential("kiro_version"),
		SystemVersion: account.GetCredential("system_version"),
		NodeVersion:   account.GetCredential("node_version"),
		AgentMode:     account.GetCredential("agent_mode"),
		Endpoint:      account.GetCredential("endpoint"),
		IsAPIKey:      account.Type == AccountTypeAPIKey || strings.EqualFold(account.GetCredential("auth_method"), "api_key") || strings.EqualFold(account.GetCredential("auth_method"), "apikey"),
	}
}

func (s *KiroGatewayService) getAccessToken(ctx context.Context, account *Account) (string, error) {
	switch account.Type {
	case AccountTypeAPIKey:
		apiKey := strings.TrimSpace(account.GetCredential("api_key"))
		if apiKey == "" {
			return "", errors.New("kiro api_key not found")
		}
		return apiKey, nil
	case AccountTypeOAuth:
		if s != nil && s.tokenProvider != nil {
			return s.tokenProvider.GetAccessToken(ctx, account)
		}
		accessToken := strings.TrimSpace(account.GetCredential("access_token"))
		if accessToken == "" {
			return "", errors.New("kiro access_token not found")
		}
		return accessToken, nil
	default:
		return "", fmt.Errorf("unsupported kiro account type: %s", account.Type)
	}
}

func (s *KiroGatewayService) handleKiroClientError(ctx context.Context, c *gin.Context, account *Account, err error, hasBoundSession bool, origin GatewayFailureOrigin) error {
	origin = gatewayFailureOriginFromError(err, origin)
	var statusErr *kiro.HTTPStatusError
	if errors.As(err, &statusErr) && statusErr != nil {
		statusCode := statusErr.StatusCode
		body := []byte(statusErr.Body)
		classification := classifyKiroUpstreamStatus(statusCode, body)
		kind := "http_error"
		if classification.Failover {
			kind = "failover"
		}
		upstreamMessage := s.recordKiroHTTPStatusError(c, account, statusCode, body, kind)
		if classification.Failover {
			if s != nil && s.rateLimitService != nil {
				s.rateLimitService.HandleUpstreamError(ctx, account, statusCode, nil, body)
			}
			return &UpstreamFailoverError{
				Origin:                 origin,
				StatusCode:             statusCode,
				ResponseBody:           body,
				ForceCacheBilling:      hasBoundSession,
				RetryableOnSameAccount: classification.RetryableOnSameAccount,
				Phase:                  "response_header",
			}
		}
		return s.writeClaudeError(c, statusCode, classification.ErrType, upstreamMessage)
	}
	s.recordKiroRequestError(c, account, err)
	return &UpstreamFailoverError{
		Origin:                 origin,
		StatusCode:             http.StatusBadGateway,
		ResponseBody:           []byte(err.Error()),
		ForceCacheBilling:      hasBoundSession,
		RetryableOnSameAccount: true,
		Phase:                  "response_header",
	}
}

func (s *KiroGatewayService) recordKiroHTTPStatusError(c *gin.Context, account *Account, statusCode int, body []byte, kind string) string {
	message := sanitizeUpstreamErrorMessage(strings.TrimSpace(kiroErrorMessage(statusCode, body)))
	if message == "" {
		message = http.StatusText(statusCode)
	}
	detail := s.kiroUpstreamErrorDetail(body)
	setOpsUpstreamError(c, statusCode, message, detail)

	platform := PlatformKiro
	var accountID int64
	var accountName string
	if account != nil {
		accountID = account.ID
		accountName = account.Name
		if strings.TrimSpace(account.Platform) != "" {
			platform = account.Platform
		}
	}
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		Platform:           platform,
		AccountID:          accountID,
		AccountName:        accountName,
		UpstreamStatusCode: statusCode,
		Kind:               kind,
		Message:            message,
		Detail:             detail,
	})
	return message
}

func (s *KiroGatewayService) recordKiroRequestError(c *gin.Context, account *Account, err error) {
	if err == nil {
		return
	}
	message := sanitizeUpstreamErrorMessage(strings.TrimSpace(err.Error()))
	if message == "" {
		message = "kiro upstream request failed"
	}
	detail := kiroRequestErrorCategory(err)
	setOpsUpstreamError(c, 0, message, detail)

	platform, accountID, accountName := kiroOpsAccountAttribution(account)
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		Platform:           platform,
		AccountID:          accountID,
		AccountName:        accountName,
		UpstreamStatusCode: 0,
		Kind:               "request_error",
		Message:            message,
		Detail:             detail,
	})
}

// kiroRequestErrorCategory names the transport failure class of a Kiro
// request error for Ops diagnostics; unknown classes yield "".
func kiroRequestErrorCategory(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.Canceled) {
		return "context_canceled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return "dns"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "timeout"
	}
	var certErr *tls.CertificateVerificationError
	var unknownAuthorityErr x509.UnknownAuthorityError
	var hostnameErr x509.HostnameError
	var recordHeaderErr tls.RecordHeaderError
	var alertErr tls.AlertError
	if errors.As(err, &certErr) || errors.As(err, &unknownAuthorityErr) || errors.As(err, &hostnameErr) ||
		errors.As(err, &recordHeaderErr) || errors.As(err, &alertErr) {
		return "tls"
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return "connection_refused"
	}
	if errors.Is(err, syscall.ECONNRESET) {
		return "connection_reset"
	}
	return ""
}

// errKiroEmptyEventStream marks a 2xx Kiro response that carried no events.
var errKiroEmptyEventStream = errors.New("empty Kiro event stream")

// recordKiroStreamError records a failure that surfaced while decoding a 2xx
// Kiro event stream. The status code stays 0 because the HTTP exchange itself
// succeeded; the in-band exception type and payload go to Ops only.
func (s *KiroGatewayService) recordKiroStreamError(c *gin.Context, account *Account, err error) {
	if err == nil {
		return
	}
	kind := "stream_error"
	message := err.Error()
	detail := ""
	reason := ""
	var messageErr *kiro.EventStreamMessageError
	switch {
	case errors.Is(err, errKiroEmptyEventStream):
		kind = "empty_stream"
	case errors.As(err, &messageErr) && messageErr != nil:
		kind = "stream_exception"
		reason = strings.TrimSpace(messageErr.Code)
		label := reason
		if label == "" {
			label = strings.TrimSpace(messageErr.MessageType)
		}
		message = label
		if text := strings.TrimSpace(messageErr.Message); text != "" {
			if message != "" {
				message += ": "
			}
			message += text
		}
		detail = s.kiroUpstreamErrorDetail([]byte(messageErr.Payload))
	default:
		// Transport failures while reading the body (e.g. timeout) keep the
		// raw error text and name the failure class.
		if category := kiroRequestErrorCategory(err); category == "timeout" || category == "context_canceled" {
			reason = category
			detail = category
		}
	}
	message = truncateString(sanitizeUpstreamErrorMessage(strings.TrimSpace(message)), 2048)
	if message == "" {
		message = "kiro event stream failed"
	}
	setOpsUpstreamError(c, 0, message, detail)

	platform, accountID, accountName := kiroOpsAccountAttribution(account)
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		Platform:           platform,
		AccountID:          accountID,
		AccountName:        accountName,
		UpstreamStatusCode: 0,
		Kind:               kind,
		Reason:             reason,
		Message:            message,
		Detail:             detail,
	})
}

// recordKiroLocalRejection keeps the gateway-side reason for a request that
// never reached Kiro. Only the message is recorded: no upstream status or
// attempt event is synthesized for a local decision.
func recordKiroLocalRejection(c *gin.Context, message string) {
	setOpsUpstreamError(c, 0, truncateString(sanitizeUpstreamErrorMessage(strings.TrimSpace(message)), 2048), "")
}

func kiroOpsAccountAttribution(account *Account) (platform string, accountID int64, accountName string) {
	platform = PlatformKiro
	if account != nil {
		accountID = account.ID
		accountName = account.Name
		if strings.TrimSpace(account.Platform) != "" {
			platform = account.Platform
		}
	}
	return platform, accountID, accountName
}

func (s *KiroGatewayService) kiroUpstreamErrorDetail(body []byte) string {
	if strings.TrimSpace(string(body)) == "" {
		return ""
	}
	if s == nil || s.cfg == nil || !s.cfg.Gateway.LogUpstreamErrorBody {
		return ""
	}
	maxBytes := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
	if maxBytes <= 0 {
		maxBytes = 2048
	}
	return truncateString(string(body), maxBytes)
}

func kiroErrorMessage(statusCode int, body []byte) string {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return http.StatusText(statusCode)
	}
	var payload struct {
		Message string `json:"message"`
		Error   struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &payload); err == nil {
		if strings.TrimSpace(payload.Error.Message) != "" {
			return payload.Error.Message
		}
		if strings.TrimSpace(payload.Message) != "" {
			return payload.Message
		}
	}
	return trimmed
}

func writeKiroNonStreamingClaudeResponse(c *gin.Context, model string, events []kiro.KiroEvent) ClaudeUsage {
	return writeKiroNonStreamingClaudeResponseWithContextWindow(c, model, events, defaultKiroContextWindow, kiro.CachedContext{})
}

// writeKiroNonStreamingClaudeResponseWithContextWindow writes the aggregated
// Anthropic response; input covered by the session's previous request (prev)
// is reported as cache_read_input_tokens.
func writeKiroNonStreamingClaudeResponseWithContextWindow(c *gin.Context, model string, events []kiro.KiroEvent, contextWindow int, prev kiro.CachedContext) ClaudeUsage {
	resp := kiro.AggregateAnthropicResponseWithContextWindow(model, events, contextWindow)
	applyKiroCachedContextSplit(&resp.Usage, prev)
	if c != nil {
		c.JSON(http.StatusOK, gin.H{
			"id":            resp.ID,
			"type":          resp.Type,
			"role":          resp.Role,
			"model":         resp.Model,
			"content":       resp.Content,
			"stop_reason":   resp.StopReason,
			"stop_sequence": resp.StopSequence,
			"usage": ClaudeUsage{
				InputTokens:          resp.Usage.InputTokens,
				OutputTokens:         resp.Usage.OutputTokens,
				CacheReadInputTokens: resp.Usage.CacheReadInputTokens,
			},
		})
	}
	return ClaudeUsage{
		InputTokens:          resp.Usage.InputTokens,
		OutputTokens:         resp.Usage.OutputTokens,
		CacheReadInputTokens: resp.Usage.CacheReadInputTokens,
		ThinkingTokens:       resp.Usage.ThinkingTokens,
	}
}

func (s *KiroGatewayService) writeClaudeError(c *gin.Context, status int, errType string, message string) error {
	if errType == "" {
		errType = "upstream_error"
	}
	if message == "" {
		message = http.StatusText(status)
	}
	if c != nil {
		c.JSON(status, gin.H{
			"type":  "error",
			"error": gin.H{"type": errType, "message": message},
		})
	}
	return fmt.Errorf("%s", message)
}

func requestIDFromHeader(header http.Header) string {
	for _, key := range []string{"x-request-id", "x-amzn-requestid", "x-amz-request-id"} {
		if v := strings.TrimSpace(header.Get(key)); v != "" {
			return v
		}
	}
	return ""
}
