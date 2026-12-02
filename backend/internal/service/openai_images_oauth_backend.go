package service

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	openaisentinel "github.com/Wei-Shaw/sub2api/internal/pkg/openaisentinel"
	"github.com/Wei-Shaw/sub2api/internal/pkg/proxyurl"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/imroc/req/v3"
	utls "github.com/refraction-networking/utls"
	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"
)

const (
	openAIChatGPTConversationURL        = "https://chatgpt.com/backend-api/f/conversation"
	openAIChatGPTConversationPrepareURL = "https://chatgpt.com/backend-api/f/conversation/prepare"
	openAIChatGPTChatRequirementsURL    = "https://chatgpt.com/backend-api/sentinel/chat-requirements"

	openAIImageBackendAcceptLanguage     = "zh-CN,zh;q=0.9,en;q=0.8,en-GB;q=0.7,en-US;q=0.6"
	openAIImageBackendLanguage           = "zh-CN"
	openAIImageBackendClientVersion      = "prod-be885abbfcfe7b1f511e88b3003d9ee44757fbad"
	openAIImageBackendClientBuildNumber  = "5955942"
	openAIImageBackendPriorityHeader     = "u=1, i"
	openAIImageBackendSecCHUA            = `"Microsoft Edge";v="143", "Chromium";v="143", "Not A(Brand";v="24"`
	openAIImageBackendSecCHUAArch        = `"x86"`
	openAIImageBackendSecCHUABitness     = `"64"`
	openAIImageBackendSecCHUAFullVersion = `"143.0.3650.96"`
	openAIImageBackendSecCHUAFullList    = `"Microsoft Edge";v="143.0.3650.96", "Chromium";v="143.0.7499.147", "Not A(Brand";v="24.0.0.0"`
	openAIImageBackendSecCHUAMobile      = "?0"
	openAIImageBackendSecCHUAModel       = `""`
	openAIImageBackendSecCHUAPlatform    = `"Windows"`
	openAIImageBackendSecCHUAPlatformVer = `"19.0.0"`

	openAIImageUploadMaxAttempts          = 3
	openAIImageUploadConcurrencyLimit     = 4
	openAIImageBackendDirectGenerateReply = "直接生成图片"
)

var (
	// openAIImagesBackendAPIClientFactory is kept for legacy tests/linkname compatibility.
	// The Web Backend factory is the single implementation path.
	openAIImagesBackendAPIClientFactory = func(proxyURL string) (*req.Client, error) {
		return openAIWebBackendAPIClientFactory(proxyURL)
	}
	openAIImageConversationPollTimeout      = 300 * time.Second
	openAIImageConversationInitialPollDelay = 10 * time.Second
	openAIImageConversationPollInterval     = 10 * time.Second
	openAIImageConversationRetryBackoffBase = time.Second
	openAIImageConversationRetryBackoffMax  = 16 * time.Second
	openAIImageConversationRawFallbackDelay = 15 * time.Second
	openAIImageUploadRetryBackoff           = func(int) time.Duration { return 0 }
)

type openAIChatRequirements struct {
	Token          string                                      `json:"token"`
	Turnstile      openaisentinel.ChatGPTWebTurnstileChallenge `json:"turnstile"`
	Arkose         openAIChatRequirementsChallengeRequirement  `json:"arkose"`
	ProofOfWork    openAIChatRequirementsProofOfWork           `json:"proofofwork"`
	ProofToken     string                                      `json:"-"`
	SOToken        string                                      `json:"-"`
	TurnstileToken string                                      `json:"-"`
}

type openAIChatRequirementsChallengeRequirement struct {
	Required bool `json:"required"`
}

type openAIChatRequirementsProofOfWork struct {
	Required   bool   `json:"required"`
	Seed       string `json:"seed"`
	Difficulty string `json:"difficulty"`
}

type openAIUploadedImage struct {
	FieldName string
	FileID    string
	FileName  string
	FileSize  int
	MimeType  string
	Width     int
	Height    int
}

type openAIImageOutputItem struct {
	Size             string
	B64JSON          string
	URL              string
	RevisedPrompt    string
	OutputFormat     string
	ResponseFormat   string
	FrameCount       int
	FrameDurationsMS []int
}

// openAIImageBackendTimezone captures one instant and offset for the entire image
// request, including account retries and a possible DST transition while polling.
type openAIImageBackendTimezone struct {
	Time          time.Time
	Location      *time.Location
	Name          string
	OffsetMinutes int
}

type openAIImageBackendTimezoneContextKey struct{}

const openAIImageBackendTimezoneGinKey = "openai_image_backend_timezone"

func newOpenAIImageBackendTimezone(now time.Time, name string) (*openAIImageBackendTimezone, error) {
	name = strings.TrimSpace(name)
	if name == "" || name == "Local" {
		return nil, fmt.Errorf("backend image timezone must be an IANA timezone")
	}
	location, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("load backend image timezone %q: %w", name, err)
	}
	_, secondsEastUTC := now.In(location).Zone()
	return &openAIImageBackendTimezone{Time: now, Location: location, Name: name, OffsetMinutes: -secondsEastUTC / 60}, nil
}

func openAIImageBackendTimezoneFromContext(ctx context.Context) *openAIImageBackendTimezone {
	if ctx == nil {
		return nil
	}
	zone, _ := ctx.Value(openAIImageBackendTimezoneContextKey{}).(*openAIImageBackendTimezone)
	return zone
}

func applyOpenAIImageBackendTimezone(payload map[string]any, zone *openAIImageBackendTimezone) {
	if zone != nil {
		payload["timezone"] = zone.Name
		payload["timezone_offset_min"] = zone.OffsetMinutes
	}
}

func (s *OpenAIGatewayService) resolveOpenAIImageBackendTimezone(ctx context.Context, c *gin.Context, cfg OpenAIImageBackendConfig) (*openAIImageBackendTimezone, error) {
	if zone := openAIImageBackendTimezoneFromContext(ctx); zone != nil {
		return zone, nil
	}
	if c != nil {
		if value, ok := c.Get(openAIImageBackendTimezoneGinKey); ok {
			if zone, ok := value.(*openAIImageBackendTimezone); ok && zone != nil {
				return zone, nil
			}
		}
	}
	name := strings.TrimSpace(cfg.Timezone)
	if name == "" {
		name = "America/New_York"
	}
	zone, err := newOpenAIImageBackendTimezone(time.Now(), name)
	if err != nil {
		return nil, err
	}
	if c != nil {
		c.Set(openAIImageBackendTimezoneGinKey, zone)
	}
	return zone, nil
}

type openAIImageBackendTimingOptions struct {
	PollTimeout      time.Duration
	InitialPollDelay time.Duration
	PollMinInterval  time.Duration
	RetryBackoffBase time.Duration
	RetryBackoffMax  time.Duration
	RawFallbackDelay time.Duration
}

func defaultOpenAIImageBackendTimingOptions() openAIImageBackendTimingOptions {
	return openAIImageBackendTimingOptions{
		PollTimeout:      openAIImageConversationPollTimeout,
		InitialPollDelay: openAIImageConversationInitialPollDelay,
		PollMinInterval:  openAIImageConversationPollInterval,
		RetryBackoffBase: openAIImageConversationRetryBackoffBase,
		RetryBackoffMax:  openAIImageConversationRetryBackoffMax,
		RawFallbackDelay: openAIImageConversationRawFallbackDelay,
	}
}

func openAIImageBackendTimingOptionsFromConfig(cfg OpenAIImageBackendConfig) openAIImageBackendTimingOptions {
	cfg = NormalizeOpenAIImageBackendConfig(cfg)
	minInterval := time.Duration(cfg.PollMinIntervalSeconds) * time.Second
	// The configured minimum interval is the request-local floor for all backend
	// image polling sleeps: first conversation poll, regular poll cadence, and
	// transient retry sleeps including Retry-After values that resolve to <= 0.
	return openAIImageBackendTimingOptions{
		PollTimeout:      time.Duration(cfg.PollTimeoutSeconds) * time.Second,
		InitialPollDelay: minInterval,
		PollMinInterval:  minInterval,
		RetryBackoffBase: openAIImageConversationRetryBackoffBase,
		RetryBackoffMax:  openAIImageConversationRetryBackoffMax,
		RawFallbackDelay: openAIImageConversationRawFallbackDelay,
	}
}

func (o openAIImageBackendTimingOptions) normalized() openAIImageBackendTimingOptions {
	defaults := defaultOpenAIImageBackendTimingOptions()
	if o.PollTimeout <= 0 {
		o.PollTimeout = defaults.PollTimeout
	}
	if o.PollMinInterval <= 0 {
		o.PollMinInterval = defaults.PollMinInterval
	}
	if o.InitialPollDelay < 0 {
		o.InitialPollDelay = 0
	} else if o.InitialPollDelay == 0 {
		o.InitialPollDelay = o.PollMinInterval
	}
	if o.RetryBackoffBase <= 0 {
		o.RetryBackoffBase = defaults.RetryBackoffBase
	}
	if o.RetryBackoffMax <= 0 {
		o.RetryBackoffMax = defaults.RetryBackoffMax
	}
	if o.RawFallbackDelay <= 0 {
		o.RawFallbackDelay = defaults.RawFallbackDelay
	}
	return o
}

func openAIImageBackendResolveTimingOptionsAndErrorLimit(values ...any) (openAIImageBackendTimingOptions, int64) {
	timing := defaultOpenAIImageBackendTimingOptions()
	limit := openAIImageBackendErrorBodyReadLimit()
	for _, value := range values {
		switch typed := value.(type) {
		case openAIImageBackendTimingOptions:
			timing = typed.normalized()
		case int64:
			limit = openAIImageBackendErrorBodyReadLimit(typed)
		case int:
			limit = openAIImageBackendErrorBodyReadLimit(int64(typed))
		case []int64:
			limit = openAIImageBackendErrorBodyReadLimit(typed...)
		}
	}
	return timing.normalized(), limit
}

type openAIImageBackendExecutionResult struct {
	Items                         []openAIImageOutputItem
	TextImage                     bool
	BillingModel                  string
	AssistantText                 string
	AssistantMessageID            string
	RequestID                     string
	Usage                         OpenAIUsage
	Model                         string
	UpstreamModel                 string
	UpstreamResponseModel         string
	UpstreamResponseModelConflict bool
	ResponseHeaders               http.Header
	Duration                      time.Duration
	FirstTokenMs                  *int
	FirstByteMs                   *int
	StreamFirstEventMs            *int
	ImageCount                    int
	ImageInputCount               int
	FileInputCount                int
	ImageSize                     string
	ImageInputSize                string
	ImageOutputSizes              []string
	ReasoningEffort               *string
	Evidence                      *openAIImageBackendEvidence
	Incomplete                    bool
}

func (r *openAIImageBackendExecutionResult) toForwardResult(stream bool) *OpenAIForwardResult {
	if r == nil {
		return nil
	}
	result := &OpenAIForwardResult{
		RequestID:                     r.RequestID,
		Usage:                         r.Usage,
		Model:                         r.Model,
		BillingModel:                  r.BillingModel,
		webBackendTextImage:           r.TextImage,
		UpstreamModel:                 r.UpstreamModel,
		UpstreamResponseModel:         r.UpstreamResponseModel,
		UpstreamResponseModelConflict: r.UpstreamResponseModelConflict,
		UpstreamEndpoint:              "/backend-api/f/conversation",
		ReasoningEffort:               r.ReasoningEffort,
		Stream:                        stream,
		StreamIncomplete:              stream && r.Incomplete,
		ResponseHeaders:               r.ResponseHeaders,
		Duration:                      r.Duration,
		FirstTokenMs:                  r.FirstTokenMs,
		FirstByteMs:                   r.FirstByteMs,
		StreamFirstEventMs:            r.StreamFirstEventMs,
		ImageCount:                    r.ImageCount,
		ImageInputCount:               r.ImageInputCount,
		FileInputCount:                r.FileInputCount,
		ImageSize:                     r.ImageSize,
		ImageInputSize:                r.ImageInputSize,
		imageInputSizeCaptured:        true,
		ImageOutputSizes:              append([]string(nil), r.ImageOutputSizes...),
	}
	if r.Evidence != nil {
		usage := r.Usage
		result.measuredImageUsage = &usage
		result.imageUsagePresence = r.Evidence.UsagePresence
	}
	return result
}

func (s *OpenAIGatewayService) resolveOpenAIImageBackendPayloadModel(ctx context.Context, requestedModel string) string {
	backendModel := "auto"
	requestedModel = strings.TrimSpace(requestedModel)
	if s == nil {
		logOpenAIImageBackendModelFallback(ctx, requestedModel, "gateway_service_nil", nil)
		return backendModel
	}
	if s.settingService == nil {
		logOpenAIImageBackendModelFallback(ctx, requestedModel, "setting_service_nil", nil)
		return backendModel
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cfg, fallbackReason, err := s.loadOpenAIImageBackendPayloadModelConfig(ctx)
	if err != nil || fallbackReason != "" {
		logOpenAIImageBackendModelFallback(ctx, requestedModel, fallbackReason, err)
		return backendModel
	}
	return resolveOpenAIImageBackendModel(cfg, requestedModel)
}

func (s *OpenAIGatewayService) loadOpenAIImageBackendPayloadModelConfig(ctx context.Context) (OpenAIImageBackendModelMappingConfig, string, error) {
	defaults := DefaultOpenAIWebBackendModelMappingConfig()
	if s == nil || s.settingService == nil {
		return defaults, "setting_service_nil", nil
	}
	if s.settingService.settingRepo == nil {
		return defaults, "setting_repo_nil", nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	result, err := loadJSONSettingWithFallbackFunc[OpenAIImageBackendModelMappingConfig](ctx, s.settingService.settingRepo, isUsableOpenAIImageBackendModelMappingConfig, SettingKeyOpenAIWebBackendModelMapping, SettingKeyOpenAIImageBackendModelMapping, SettingKeyOpenAIImageBackendModelMappingConfig)
	if err != nil {
		return defaults, "config_read_error", err
	}
	if !result.loaded {
		if result.skippedSemanticEmpty {
			return defaults, "config_default_auto", nil
		}
		return defaults, "config_not_configured", nil
	}

	cfg := normalizeOpenAIImageBackendModelMappingConfigForResolve(result.value)
	return cfg, "", nil
}

func logOpenAIImageBackendModelFallback(ctx context.Context, requestedModel string, reason string, err error) {
	requestedModel = strings.TrimSpace(requestedModel)
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "unspecified"
	}
	fields := []zap.Field{
		zap.String("component", "service.openai_gateway"),
		zap.String("requested_model", requestedModel),
		zap.String("fallback_model", "auto"),
		zap.String("reason", reason),
	}
	if err != nil {
		fields = append(fields, zap.Error(err))
	}
	logger.FromContext(ctx).Warn(
		fmt.Sprintf("OpenAI backend image model mapping unavailable, fallback to auto: requested_model=%s reason=%s", requestedModel, reason),
		fields...,
	)
}

func (s *OpenAIGatewayService) forwardOpenAIWebBackend(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	parsed *OpenAIImagesRequest,
	channelMappedModel string,
) (*OpenAIForwardResult, error) {
	execResult, err := s.executeOpenAIWebBackend(ctx, c, account, parsed, channelMappedModel)
	if err != nil {
		return execResult.toForwardResult(parsed != nil && parsed.Stream), writeOpenAIImageBackendExecutionFailure(c, parsed, execResult, OpenAIImageProtocolImages, err)
	}
	responseBody, _, err := buildOpenAIImageImagesResponseBodyFromItems(execResult.Items)
	if err != nil {
		return nil, err
	}
	c.Data(http.StatusOK, "application/json; charset=utf-8", responseBody)
	return execResult.toForwardResult(parsed != nil && parsed.Stream), nil
}

func (s *OpenAIGatewayService) forwardOpenAIImagesOAuthBackend(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	parsed *OpenAIImagesRequest,
	channelMappedModel string,
) (*OpenAIForwardResult, error) {
	return s.forwardOpenAIWebBackend(ctx, c, account, parsed, channelMappedModel)
}

func (s *OpenAIGatewayService) executeOpenAIWebBackend(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	parsed *OpenAIImagesRequest,
	channelMappedModel string,
) (result *openAIImageBackendExecutionResult, err error) {
	// 使用独立超时 context 控制上游请求；下游断开后仍继续跑完 backend 生图，
	// 以便拿到最终图片结果和 usage 用于账单。
	parentCtx := ctx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	upstreamCtx, cancel := context.WithTimeout(context.WithoutCancel(parentCtx), 600*time.Second)
	defer cancel()
	evidence := &openAIImageBackendEvidence{Phase: "prepare", Submission: openAIImageBackendNotStarted, StartedAt: time.Now()}
	ctx = context.WithValue(upstreamCtx, openAIImageBackendEvidenceContextKey{}, evidence)

	defer func() {
		if err != nil && upstreamCtx.Err() != nil && parentCtx.Err() == nil {
			err = openAIImageBackendPublicError("upstream_timeout", "")
		}
	}()

	if parsed == nil {
		return nil, fmt.Errorf("parsed images request is required")
	}
	errorBodyReadLimit := openAIImageBackendErrorBodyReadLimit()
	if s != nil {
		errorBodyReadLimit = openAIUpstreamErrorBodyReadLimitForConfig(s.cfg)
	}

	// 读取一次 backend runtime 配置，并在本次请求内复用，避免重试路径反复查库。
	backendRuntimeCfg := DefaultOpenAIImageBackendConfig()
	if s.settingService != nil {
		if backendCfg, cfgErr := s.settingService.GetOpenAIImageBackendConfig(ctx); cfgErr == nil {
			backendRuntimeCfg = backendCfg
		}
	}
	backendTimezone, err := s.resolveOpenAIImageBackendTimezone(ctx, c, backendRuntimeCfg)
	if err != nil {
		return nil, err
	}
	ctx = context.WithValue(ctx, openAIImageBackendTimezoneContextKey{}, backendTimezone)
	backendTiming := openAIImageBackendTimingOptionsFromConfig(backendRuntimeCfg)
	if err := truncateOpenAIImageBackendRequestPromptToFile(parsed, backendRuntimeCfg.PromptMaxLength); err != nil {
		return nil, err
	}

	startTime := time.Now()
	requestModel := resolveOpenAIImageBackendRequestModel(parsed, channelMappedModel)
	isSVG := strings.EqualFold(strings.TrimSpace(parsed.OutputFormat), "svg")
	if isSVG {
		if !parsed.ExplicitModel || requestModel == "" || IsOpenAIImageGenerationModel(requestModel) || parsed.SVG != nil || parsed.N > 1 {
			return nil, fmt.Errorf("WebBackend SVG requires an explicit text model or auto and n=1")
		}
	} else if err := validateOpenAIImagesModel(requestModel); err != nil {
		originalToolModel := openAIImageResponsesBodyImageTool(parsed.Body).Get("model").String()
		if !IsOpenAIImageGenerationModel(parsed.Model) && !IsOpenAIImageGenerationModel(originalToolModel) {
			return nil, err
		}
	}
	upstreamModel := s.resolveOpenAIImageBackendPayloadModel(ctx, requestModel)
	if isSVG && IsOpenAIImageGenerationModel(upstreamModel) {
		return nil, fmt.Errorf("WebBackend SVG model mapping must target a text model or auto")
	}
	expectedImageCount := parsed.N
	if expectedImageCount <= 0 {
		expectedImageCount = 1
	}

	logger.LegacyPrintf(
		"service.openai_gateway",
		"[OpenAI] Backend image request request_model=%s endpoint=%s account_type=%s",
		requestModel,
		parsed.Endpoint,
		account.Type,
	)
	progressWriter := OpenAIResponsesImageProgressWriterFromContext(ctx)
	if progressWriter != nil {
		progressWriter.AppendRouteMetadata(map[string]any{
			"route":      string(OpenAIImageProtocolBackend),
			"account":    account.Name,
			"account_id": account.ID,
			"model":      requestModel,
			"upstream":   openAIImageBackendUpstreamEndpoint,
		})
		if err := progressWriter.EmitReasoning("准备生成图片"); err != nil {
			return nil, err
		}
	}

	token, _, err := s.GetAccessToken(ctx, account)
	if err != nil {
		return nil, err
	}
	logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Backend image phase=get_token elapsed=%dms account=%d", time.Since(startTime).Milliseconds(), account.ID)
	proxyURL, err := s.ResolveAccountProxyURL(ctx, account, openAIChatGPTConversationURL)
	if err != nil {
		return nil, fmt.Errorf("resolve proxy: %w", err)
	}
	client, err := openAIWebBackendAPIClientFactory(proxyURL)
	if err != nil {
		return nil, err
	}
	wrapAccountTestOpenAIBackendDiagnostics(ctx, client, proxyURL)
	headers, err := s.buildOpenAIBackendAPIHeaders(ctx, account, token)
	if err != nil {
		return nil, err
	}
	if bootstrapErr := bootstrapOpenAIBackendAPI(ctx, client, headers); bootstrapErr != nil {
		logger.LegacyPrintf("service.openai_gateway", "OpenAI backend image bootstrap failed: %v", bootstrapErr)
	}
	logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Backend image phase=bootstrap elapsed=%dms account=%d", time.Since(startTime).Milliseconds(), account.ID)

	chatReqs, err := fetchOpenAIChatRequirements(ctx, client, headers, errorBodyReadLimit)
	if err != nil {
		return nil, s.wrapOpenAIImageBackendError(ctx, c, account, err)
	}
	logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Backend image phase=chat_requirements elapsed=%dms account=%d", time.Since(startTime).Milliseconds(), account.ID)
	if chatReqs.Arkose.Required {
		return nil, s.wrapOpenAIImageBackendError(
			ctx,
			c,
			account,
			newOpenAIImageSyntheticStatusError(
				GatewayFailureOriginLocal,
				http.StatusForbidden,
				"chat-requirements requires unsupported challenge (arkose)",
				openAIChatGPTChatRequirementsURL,
			),
		)
	}

	// Free (Login) 账号：在进入 prepare/conversation 之前，主动拉取 init 刷新额度缓存，
	// 并基于 blocked_features / limits_progress 做前置熔断，命中时直接 failover 下一个账号。
	if isOpenAIBackendOnlyWebAccount(account) {
		s.maybeProbeChatGPTInitForRequest(ctx, client, headers, account, parsed)
		decision := s.chatgptFreeLimitDecisionForRequest(account, parsed, time.Now())
		if decision.ShouldFailover {
			logger.LegacyPrintf(
				"service.openai_gateway",
				"[OpenAI] Backend image init-probe blocked account=%d feature=%s reason=%s reset_at=%s requested=%d",
				account.ID, decision.Feature, decision.Reason, decision.ResetAt.Format(time.RFC3339), decision.RequestedUnits,
			)
			if decision.Feature == chatgptInitFeatureImageGen && decision.ShouldRateLimit && !decision.ResetAt.IsZero() {
				s.markOpenAIImageBackendLoginRateLimitedByInit(ctx, account, decision.ResetAt)
			}
			message := decision.clientMessage()
			if progressWriter != nil {
				_ = progressWriter.EmitReasoning(message)
			}
			return nil, &UpstreamFailoverError{
				Origin:        GatewayFailureOriginLocal,
				StatusCode:    http.StatusTooManyRequests,
				Phase:         "chatgpt_init_precheck",
				Reason:        GatewayFailureReason(decision.Reason),
				ClientMessage: message,
			}
		}
		s.markOpenAIImageBackendLoginRequestCooldown(ctx, account)
	}

	parentMessageID := uuid.NewString()
	proofToken := openaisentinel.GenerateProofTokenAt(
		chatReqs.ProofOfWork.Required,
		chatReqs.ProofOfWork.Seed,
		chatReqs.ProofOfWork.Difficulty,
		headers.Get("User-Agent"),
		backendTimezone.Time,
		backendTimezone.Location,
	)
	backendPrompt := openAIImagesOAuthBackendPrompt(parsed)
	conduitToken, err := prepareOpenAIImageConversation(ctx, client, headers, backendPrompt, parentMessageID, upstreamModel, chatReqs.Token, proofToken, errorBodyReadLimit, isSVG)
	if err != nil {
		return nil, s.wrapOpenAIImageBackendError(ctx, c, account, err)
	}
	logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Backend image phase=prepare_conversation elapsed=%dms account=%d", time.Since(startTime).Milliseconds(), account.ID)

	evidence.Phase = "upload"
	uploadedImages, err := s.buildOpenAIBackendReferenceUploadedImages(ctx, client, headers, parsed, errorBodyReadLimit)
	if err != nil {
		var preuploadErr *OpenAIImagePreuploadError
		if errors.As(err, &preuploadErr) {
			return nil, err
		}
		return nil, s.wrapOpenAIImageBackendError(ctx, c, account, err)
	}
	logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Backend image phase=upload_references elapsed=%dms account=%d uploads=%d", time.Since(startTime).Milliseconds(), account.ID, len(uploadedImages))
	inputFileIDs := collectOpenAIUploadedImageIDs(uploadedImages)

	conversationRequest := buildOpenAIImageConversationRequest(parsed, parentMessageID, uploadedImages, upstreamModel)
	if isSVG {
		prepareOpenAIImageBackendSVGConversationPayload(conversationRequest, parsed)
	}
	applyOpenAIImageBackendTimezone(conversationRequest, backendTimezone)
	conversationHeaders := cloneHTTPHeader(headers)
	conversationHeaders.Set("Accept", "text/event-stream")
	conversationHeaders.Set("Content-Type", "application/json")
	conversationHeaders.Set("X-Oai-Turn-Trace-Id", uuid.NewString())
	conversationHeaders.Set("openai-sentinel-chat-requirements-token", chatReqs.Token)
	if progressWriter != nil {
		if err := progressWriter.EmitReasoning("生成图片中"); err != nil {
			return nil, err
		}
		if err := progressWriter.EnsureImageGenerationStarted(); err != nil {
			return nil, err
		}
	}
	if conduitToken != "" {
		conversationHeaders.Set("x-conduit-token", conduitToken)
	}
	if proofToken != "" {
		conversationHeaders.Set("openai-sentinel-proof-token", proofToken)
	}

	return s.executeOpenAIImageBackendConversation(ctx, c, account, parsed, client, headers, conversationHeaders, conversationRequest, inputFileIDs, upstreamModel, expectedImageCount, backendTiming, errorBodyReadLimit)

}

func (s *OpenAIGatewayService) executeOpenAIImagesOAuthBackend(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	parsed *OpenAIImagesRequest,
	channelMappedModel string,
) (*openAIImageBackendExecutionResult, error) {
	return s.executeOpenAIWebBackend(ctx, c, account, parsed, channelMappedModel)
}

func resolveOpenAIImageBackendRequestModel(parsed *OpenAIImagesRequest, channelMappedModel string) string {
	requestModel := ""
	if parsed != nil {
		requestModel = resolveOpenAIImagesRequestModel(parsed)
	}
	if mapped := strings.TrimSpace(channelMappedModel); mapped != "" {
		requestModel = mapped
	}
	if requestModel == "" {
		requestModel = "gpt-image-2"
	}
	return requestModel
}

func (s *OpenAIGatewayService) buildOpenAIBackendReferenceUploads(ctx context.Context, parsed *OpenAIImagesRequest) ([]OpenAIImagesUpload, error) {
	if parsed == nil {
		return nil, fmt.Errorf("parsed images request is required")
	}
	inputs, err := collectOpenAIReferenceInputs(parsed)
	if err != nil {
		return nil, err
	}
	if len(inputs) == 0 {
		return nil, nil
	}
	return s.decodeOpenAIReferenceInputsForRequest(ctx, parsed, inputs)
}

func (s *OpenAIGatewayService) buildOpenAIBackendReferenceUploadedImages(ctx context.Context, client *req.Client, headers http.Header, parsed *OpenAIImagesRequest, errorBodyReadLimit int64) ([]openAIUploadedImage, error) {
	if parsed == nil {
		return nil, fmt.Errorf("parsed images request is required")
	}
	ctx = contextWithOpenAIImageBackendErrorBodyReadLimit(ctx, errorBodyReadLimit)
	inputs, err := collectOpenAIReferenceInputs(parsed)
	if err != nil {
		return nil, err
	}
	return s.materializeOpenAIBackendReferenceInputsForRequest(ctx, client, headers, parsed, inputs, parsed.OpenAIImagePreuploadBinding())
}

type openAIImageBackendErrorBodyReadLimitContextKey struct{}

func contextWithOpenAIImageBackendErrorBodyReadLimit(ctx context.Context, errorBodyReadLimit int64) context.Context {
	if errorBodyReadLimit <= 0 {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, openAIImageBackendErrorBodyReadLimitContextKey{}, errorBodyReadLimit)
}

func openAIImageBackendErrorBodyReadLimit(errorBodyReadLimit ...int64) int64 {
	if len(errorBodyReadLimit) > 0 && errorBodyReadLimit[0] > 0 {
		return errorBodyReadLimit[0]
	}
	return openAIUpstreamErrorBodyReadLimitForConfig(nil)
}

func openAIImageBackendErrorBodyReadLimitFromContext(ctx context.Context, errorBodyReadLimit ...int64) int64 {
	if len(errorBodyReadLimit) > 0 && errorBodyReadLimit[0] > 0 {
		return errorBodyReadLimit[0]
	}
	if ctx != nil {
		if limit, ok := ctx.Value(openAIImageBackendErrorBodyReadLimitContextKey{}).(int64); ok && limit > 0 {
			return limit
		}
	}
	return openAIImageBackendErrorBodyReadLimit()
}

func newOpenAIBackendAPIClient(proxyURL string) (*req.Client, error) {
	client := req.C().SetTimeout(180 * time.Second)
	configureOpenAIBackendAPIClientUTLS(client)
	trimmed, _, err := proxyurl.Parse(proxyURL)
	if err != nil {
		return nil, err
	}
	if trimmed != "" {
		client.SetProxyURL(trimmed)
	}
	return client, nil
}

func configureOpenAIBackendAPIClientUTLS(client *req.Client) {
	if client == nil {
		return
	}
	client.SetTLSHandshake(func(ctx context.Context, addr string, plainConn net.Conn) (net.Conn, *tls.ConnectionState, error) {
		host := addr
		if parsedHost, _, err := net.SplitHostPort(addr); err == nil && strings.TrimSpace(parsedHost) != "" {
			host = parsedHost
		}
		tlsConfig := client.GetTLSClientConfig()
		utlsConfig := &utls.Config{
			ServerName:                  host,
			Rand:                        tlsConfig.Rand,
			Time:                        tlsConfig.Time,
			RootCAs:                     tlsConfig.RootCAs,
			NextProtos:                  []string{"http/1.1"},
			ClientCAs:                   tlsConfig.ClientCAs,
			InsecureSkipVerify:          tlsConfig.InsecureSkipVerify,
			CipherSuites:                tlsConfig.CipherSuites,
			SessionTicketsDisabled:      tlsConfig.SessionTicketsDisabled,
			MinVersion:                  tlsConfig.MinVersion,
			MaxVersion:                  tlsConfig.MaxVersion,
			DynamicRecordSizingDisabled: tlsConfig.DynamicRecordSizingDisabled,
			KeyLogWriter:                tlsConfig.KeyLogWriter,
		}
		uconn := utls.UClient(plainConn, utlsConfig, utls.HelloEdge_Auto)
		if err := uconn.BuildHandshakeState(); err != nil {
			return nil, nil, err
		}
		for _, ext := range uconn.Extensions {
			if alpnExt, ok := ext.(*utls.ALPNExtension); ok {
				alpnExt.AlpnProtocols = []string{"http/1.1"}
			}
		}
		if err := uconn.HandshakeContext(ctx); err != nil {
			return nil, nil, err
		}
		cs := uconn.ConnectionState()
		if np := cs.NegotiatedProtocol; np != "" && np != "http/1.1" {
			_ = uconn.Close()
			return nil, nil, fmt.Errorf("unexpected negotiated protocol %q", np)
		}
		return uconn, &tls.ConnectionState{
			Version:                     cs.Version,
			HandshakeComplete:           cs.HandshakeComplete,
			DidResume:                   cs.DidResume,
			CipherSuite:                 cs.CipherSuite,
			NegotiatedProtocol:          cs.NegotiatedProtocol,
			NegotiatedProtocolIsMutual:  cs.NegotiatedProtocolIsMutual,
			ServerName:                  cs.ServerName,
			PeerCertificates:            cs.PeerCertificates,
			VerifiedChains:              cs.VerifiedChains,
			SignedCertificateTimestamps: cs.SignedCertificateTimestamps,
			OCSPResponse:                cs.OCSPResponse,
			TLSUnique:                   cs.TLSUnique,
		}, nil
	}).EnableForceHTTP1()
}

func (s *OpenAIGatewayService) buildOpenAIBackendAPIHeaders(ctx context.Context, account *Account, token string) (http.Header, error) {
	if account == nil {
		return nil, fmt.Errorf("account is required")
	}
	deviceID, sessionID := s.ensureOpenAIImageSessionCredentials(ctx, account)
	headers := make(http.Header)
	headers.Set("Authorization", "Bearer "+token)
	headers.Set("Accept", "application/json")
	headers.Set("Origin", "https://chatgpt.com")
	headers.Set("Referer", "https://chatgpt.com/")
	headers.Set("Sec-Fetch-Dest", "empty")
	headers.Set("Sec-Fetch-Mode", "cors")
	headers.Set("Sec-Fetch-Site", "same-origin")
	headers.Set("Cache-Control", "no-cache")
	headers.Set("Pragma", "no-cache")
	headers.Set("Priority", openAIImageBackendPriorityHeader)
	fp := DefaultOpenAIWebFingerprint()
	if customUA := strings.TrimSpace(account.GetOpenAIUserAgent()); customUA != "" {
		fp.UserAgent = customUA
	}
	applyOpenAIWebFingerprintHeaders(headers, fp)
	if chatgptAccountID := strings.TrimSpace(account.GetChatGPTAccountID()); chatgptAccountID != "" {
		headers.Set("chatgpt-account-id", chatgptAccountID)
	}
	if deviceID != "" {
		headers.Set("oai-device-id", deviceID)
		headers.Set("Cookie", "oai-did="+deviceID)
	}
	if IsOpenAIWebAccount(account) {
		credential, err := OpenAIWebSessionCredentialFromAccount(account)
		if err != nil {
			return nil, err
		}
		cookieHeader := strings.TrimSpace(credential.CookieHeader)
		if cookieHeader != "" {
			headers.Set("Cookie", mergeCookieHeaders(headers.Get("Cookie"), cookieHeader))
		}
	}
	if sessionID != "" {
		headers.Set("oai-session-id", sessionID)
	}
	return headers, nil
}

func cloneOpenAIBackendAPITargetHeaders(headers http.Header, targetURL string) http.Header {
	cloned := cloneHTTPHeader(headers)
	if cloned == nil {
		cloned = make(http.Header)
	}
	if parsed, err := url.Parse(strings.TrimSpace(targetURL)); err == nil {
		if path := strings.TrimSpace(parsed.Path); path != "" {
			cloned.Set("x-openai-target-path", path)
			cloned.Set("x-openai-target-route", path)
		}
	}
	return cloned
}

func headerToMapForOpenAIBackendTarget(headers http.Header, targetURL string) map[string]string {
	return headerToMap(cloneOpenAIBackendAPITargetHeaders(headers, targetURL))
}

func (s *OpenAIGatewayService) ensureOpenAIImageSessionCredentials(ctx context.Context, account *Account) (string, string) {
	if account == nil {
		return "", ""
	}
	if ctx == nil {
		ctx = context.Background()
	}
	deviceID := account.GetOpenAIDeviceID()
	sessionID := account.GetOpenAISessionID()
	if deviceID != "" && sessionID != "" {
		return deviceID, sessionID
	}

	updates := map[string]any{}
	if deviceID == "" {
		deviceID = uuid.NewString()
		updates["openai_device_id"] = deviceID
	}
	if sessionID == "" {
		sessionID = uuid.NewString()
		updates["openai_session_id"] = sessionID
	}
	if account.Extra == nil {
		account.Extra = map[string]any{}
	}
	for key, value := range updates {
		account.Extra[key] = value
	}
	if len(updates) == 0 || s == nil || s.accountRepo == nil {
		return deviceID, sessionID
	}

	updateCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := s.accountRepo.UpdateExtra(updateCtx, account.ID, updates); err != nil {
		logger.LegacyPrintf("service.openai_gateway", "persist openai image session creds failed: account=%d err=%v", account.ID, err)
	}
	return deviceID, sessionID
}

func bootstrapOpenAIBackendAPI(ctx context.Context, client *req.Client, headers http.Header) error {
	userAgent := headers.Get("User-Agent")
	if _, ok := cachedOpenAIWebBootstrapInfo(userAgent); ok || recentOpenAIWebBootstrapFailure(userAgent) {
		return nil
	}
	resp, err := client.R().
		SetContext(ctx).
		DisableAutoReadResponse().
		SetHeaders(headerToMapForOpenAIBackendTarget(headers, openAIChatGPTStartURL)).
		Get(openAIChatGPTStartURL)
	if err != nil {
		markOpenAIWebBootstrapFailure(userAgent)
		return err
	}
	if resp != nil && resp.Body != nil {
		if resp.IsSuccessState() {
			bodyBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, openAIWebBootstrapMaxBodyBytes+1))
			if readErr == nil && int64(len(bodyBytes)) <= openAIWebBootstrapMaxBodyBytes {
				info := ParseOpenAIWebBootstrapInfo(string(bodyBytes))
				if validOpenAIWebBootstrapInfo(info) {
					cacheOpenAIWebBootstrapInfo(userAgent, info)
				} else {
					markOpenAIWebBootstrapFailure(userAgent)
				}
			} else {
				markOpenAIWebBootstrapFailure(userAgent)
			}
		} else {
			markOpenAIWebBootstrapFailure(userAgent)
			_, _ = io.Copy(io.Discard, resp.Body)
		}
		_ = resp.Body.Close()
	}
	return nil
}

func fetchOpenAIChatRequirements(ctx context.Context, client *req.Client, headers http.Header, errorBodyReadLimit int64) (*openAIChatRequirements, error) {
	var lastErr error
	var requirementsToken string
	if zone := openAIImageBackendTimezoneFromContext(ctx); zone != nil {
		requirementsToken = openaisentinel.GenerateRequirementsTokenAt(headers.Get("User-Agent"), zone.Time, zone.Location)
	} else {
		requirementsToken = openaisentinel.GenerateRequirementsToken(headers.Get("User-Agent"))
	}
	for _, payload := range []map[string]any{{
		"p": nil,
	}, {
		"p": requirementsToken,
	}} {
		var result openAIChatRequirements
		resp, err := client.R().
			SetContext(ctx).
			SetHeaders(headerToMapForOpenAIBackendTarget(headers, openAIChatGPTChatRequirementsURL)).
			SetBodyJsonMarshal(payload).
			SetSuccessResult(&result).
			Post(openAIChatGPTChatRequirementsURL)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.IsSuccessState() && strings.TrimSpace(result.Token) != "" {
			return &result, nil
		}
		lastErr = newOpenAIImageStatusError(resp, "chat-requirements failed", errorBodyReadLimit)
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("chat-requirements failed")
	}
	return nil, lastErr
}

func buildOpenAIImageConversationPreparePayload(prompt string, parentMessageID string, backendModel string) map[string]any {
	messageID := uuid.NewString()
	return map[string]any{
		"action":                "next",
		"client_prepare_state":  "success",
		"fork_from_shared_post": false,
		"parent_message_id":     parentMessageID,
		"model":                 fallbackOpenAIImageBackendModel(backendModel),
		"timezone_offset_min":   openAITimezoneOffsetMinutes(),
		"timezone":              openAITimezoneName(),
		"conversation_mode":     map[string]any{"kind": "primary_assistant"},
		"system_hints":          []string{"picture_v2"},
		"supports_buffering":    true,
		"supported_encodings":   []string{"v1"},
		"partial_query": map[string]any{
			"id":     messageID,
			"author": map[string]any{"role": "user"},
			"content": map[string]any{
				"content_type": "text",
				"parts":        []string{coalesceOpenAIImagePrompt(prompt, "Generate an image.")},
			},
		},
		"client_contextual_info": openAIWebClientContextualInfo(DefaultOpenAIWebFingerprint()),
	}
}

func prepareOpenAIImageConversation(
	ctx context.Context,
	client *req.Client,
	headers http.Header,
	prompt string,
	parentMessageID string,
	backendModel string,
	chatToken string,
	proofToken string,
	errorBodyReadLimit int64,
	textConversation ...bool,
) (string, error) {
	payload := buildOpenAIImageConversationPreparePayload(prompt, parentMessageID, backendModel)
	if len(textConversation) > 0 && textConversation[0] {
		delete(payload, "system_hints")
	}
	applyOpenAIImageBackendTimezone(payload, openAIImageBackendTimezoneFromContext(ctx))

	prepareHeaders := cloneHTTPHeader(headers)
	prepareHeaders.Set("Accept", "*/*")
	prepareHeaders.Set("Content-Type", "application/json")
	if strings.TrimSpace(chatToken) != "" {
		prepareHeaders.Set("openai-sentinel-chat-requirements-token", strings.TrimSpace(chatToken))
	}
	if strings.TrimSpace(proofToken) != "" {
		prepareHeaders.Set("openai-sentinel-proof-token", strings.TrimSpace(proofToken))
	}
	var result struct {
		ConduitToken string `json:"conduit_token"`
	}
	resp, err := client.R().
		SetContext(ctx).
		SetHeaders(headerToMapForOpenAIBackendTarget(prepareHeaders, openAIChatGPTConversationPrepareURL)).
		SetBodyJsonMarshal(payload).
		SetSuccessResult(&result).
		Post(openAIChatGPTConversationPrepareURL)
	if err != nil {
		return "", err
	}
	if !resp.IsSuccessState() {
		return "", newOpenAIImageStatusError(resp, "conversation prepare failed", errorBodyReadLimit)
	}
	return strings.TrimSpace(result.ConduitToken), nil
}

func normalizeOpenAIImageBackendUploadMetadata(upload OpenAIImagesUpload) OpenAIImagesUpload {
	if len(upload.Data) == 0 {
		return upload
	}
	if detected := strings.TrimSpace(http.DetectContentType(upload.Data)); strings.HasPrefix(strings.ToLower(detected), "image/") {
		upload.ContentType = detected
	} else if strings.TrimSpace(upload.ContentType) == "" {
		upload.ContentType = detected
	}
	if upload.Width <= 0 || upload.Height <= 0 {
		if cfg, _, err := image.DecodeConfig(bytes.NewReader(upload.Data)); err == nil {
			if upload.Width <= 0 {
				upload.Width = cfg.Width
			}
			if upload.Height <= 0 {
				upload.Height = cfg.Height
			}
		}
	}
	return upload
}

func uploadOpenAIImageFiles(ctx context.Context, client *req.Client, headers http.Header, uploads []OpenAIImagesUpload, errorBodyReadLimit ...int64) ([]openAIUploadedImage, error) {
	if len(uploads) == 0 {
		return nil, nil
	}
	resolvedErrorBodyReadLimit := openAIImageBackendErrorBodyReadLimitFromContext(ctx, errorBodyReadLimit...)
	if ctx == nil {
		ctx = context.Background()
	}
	progressWriter := OpenAIResponsesImageProgressWriterFromContext(ctx)
	results := make([]openAIUploadedImage, len(uploads))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(openAIImageUploadConcurrencyLimit)
	var scheduleErr error
	for i := range uploads {
		if err := gctx.Err(); err != nil {
			scheduleErr = err
			break
		}
		index := i
		upload := uploads[i]
		g.Go(func() error {
			uploadErrorBodyReadLimit := resolvedErrorBodyReadLimit
			imageNumber := index + 1
			if err := gctx.Err(); err != nil {
				return fmt.Errorf("upload reference input %d: %w", imageNumber, err)
			}
			if progressWriter != nil {
				label := openAIReferenceUploadProgressLabel(upload, imageNumber)
				if err := progressWriter.EmitReasoning(fmt.Sprintf("正在上传 %s", label)); err != nil {
					return fmt.Errorf("upload reference input %d: %w", imageNumber, err)
				}
			}
			uploaded, err := uploadOpenAIImageFile(gctx, client, headers, upload, index, progressWriter, uploadErrorBodyReadLimit)
			if err != nil {
				return fmt.Errorf("upload reference input %d: %w", imageNumber, err)
			}
			results[index] = uploaded
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	if scheduleErr != nil {
		return nil, scheduleErr
	}
	if progressWriter != nil {
		if err := progressWriter.EmitReasoning("参考图上传完成"); err != nil {
			return nil, err
		}
	}
	return results, nil
}

func uploadOpenAIImageFile(
	ctx context.Context,
	client *req.Client,
	headers http.Header,
	upload OpenAIImagesUpload,
	index int,
	progressWriter *OpenAIResponsesImageProgressWriter,
	errorBodyReadLimit int64,
) (openAIUploadedImage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if client == nil {
		return openAIUploadedImage{}, fmt.Errorf("openai image upload client is required")
	}
	imageNumber := index + 1
	if imageNumber <= 0 {
		imageNumber = 1
	}

	item := normalizeOpenAIImageBackendUploadMetadata(upload)
	fileName := coalesceOpenAIFileName(item.FileName, fmt.Sprintf("image_%d.png", imageNumber))
	mimeType := strings.TrimSpace(item.ContentType)
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	payload := map[string]any{
		"file_name": fileName,
		"file_size": len(item.Data),
		"use_case":  "multimodal",
	}
	if item.Height > 0 {
		payload["height"] = item.Height
	}
	if item.Width > 0 {
		payload["width"] = item.Width
	}
	var created struct {
		FileID    string `json:"file_id"`
		UploadURL string `json:"upload_url"`
	}
	if err := retryOpenAIImageUploadStep(ctx, func() error {
		created = struct {
			FileID    string `json:"file_id"`
			UploadURL string `json:"upload_url"`
		}{}
		resp, err := client.R().
			SetContext(ctx).
			SetHeaders(headerToMapForOpenAIBackendTarget(headers, openAIChatGPTFilesURL)).
			SetBodyJsonMarshal(payload).
			SetSuccessResult(&created).
			Post(openAIChatGPTFilesURL)
		if err != nil {
			return err
		}
		if resp == nil {
			return newOpenAIImageSyntheticStatusError(GatewayFailureOriginUpstream, http.StatusBadGateway, "create upload slot failed: empty response", openAIChatGPTFilesURL)
		}
		if !resp.IsSuccessState() || strings.TrimSpace(created.FileID) == "" || strings.TrimSpace(created.UploadURL) == "" {
			return newOpenAIImageStatusError(resp, "create upload slot failed", errorBodyReadLimit)
		}
		return nil
	}, openAIImageUploadRetryReasoningEmitter(progressWriter, imageNumber, "创建上传槽")); err != nil {
		return openAIUploadedImage{}, err
	}

	uploadHeaders := buildOpenAIImageBlobUploadHeaders(created.UploadURL, mimeType, headers)
	if err := retryOpenAIImageUploadStep(ctx, func() error {
		putResp, err := client.R().
			SetContext(ctx).
			SetHeaders(uploadHeaders).
			SetBody(item.Data).
			DisableAutoReadResponse().
			Put(created.UploadURL)
		if err != nil {
			return err
		}
		if putResp == nil {
			return newOpenAIImageSyntheticStatusError(GatewayFailureOriginUpstream, http.StatusBadGateway, "upload image bytes failed: empty response", created.UploadURL)
		}
		if putResp.StatusCode < http.StatusOK || putResp.StatusCode >= http.StatusMultipleChoices {
			return newOpenAIImageStatusError(putResp, "upload image bytes failed", errorBodyReadLimit)
		}
		if putResp.Response != nil && putResp.Body != nil {
			_, _ = io.Copy(io.Discard, putResp.Body)
			_ = putResp.Body.Close()
		}
		return nil
	}, openAIImageUploadRetryReasoningEmitter(progressWriter, imageNumber, "上传图片字节")); err != nil {
		return openAIUploadedImage{}, err
	}

	uploadedURL := fmt.Sprintf("%s/%s/uploaded", openAIChatGPTFilesURL, created.FileID)
	if err := retryOpenAIImageUploadStep(ctx, func() error {
		uploadedResp, err := client.R().
			SetContext(ctx).
			SetHeaders(headerToMapForOpenAIBackendTarget(headers, uploadedURL)).
			SetBodyJsonMarshal(map[string]any{}).
			Post(uploadedURL)
		if err != nil {
			return err
		}
		if uploadedResp == nil {
			return newOpenAIImageSyntheticStatusError(GatewayFailureOriginUpstream, http.StatusBadGateway, "mark upload complete failed: empty response", uploadedURL)
		}
		if !uploadedResp.IsSuccessState() {
			return newOpenAIImageStatusError(uploadedResp, "mark upload complete failed", errorBodyReadLimit)
		}
		return nil
	}, openAIImageUploadRetryReasoningEmitter(progressWriter, imageNumber, "标记上传完成")); err != nil {
		return openAIUploadedImage{}, err
	}

	return openAIUploadedImage{
		FieldName: strings.TrimSpace(item.FieldName),
		FileID:    created.FileID,
		FileName:  fileName,
		FileSize:  len(item.Data),
		MimeType:  mimeType,
		Width:     item.Width,
		Height:    item.Height,
	}, nil
}

func retryOpenAIImageUploadStep(ctx context.Context, fn func() error, onRetry func(nextAttempt, totalAttempts int) error) error {
	for attempt := 1; attempt <= openAIImageUploadMaxAttempts; attempt++ {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		err := fn()
		if err == nil {
			return nil
		}
		if !isOpenAIImageUploadTransientError(err) || attempt >= openAIImageUploadMaxAttempts {
			return err
		}
		if err := sleepOpenAIImageUploadRetryBackoff(ctx, attempt); err != nil {
			return err
		}
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		if onRetry != nil {
			if err := onRetry(attempt+1, openAIImageUploadMaxAttempts); err != nil {
				return err
			}
		}
	}
	return nil
}

func openAIImageUploadRetryReasoningEmitter(progressWriter *OpenAIResponsesImageProgressWriter, imageNumber int, stage string) func(nextAttempt, totalAttempts int) error {
	if progressWriter == nil {
		return nil
	}
	return func(nextAttempt, totalAttempts int) error {
		message := fmt.Sprintf("第 %d 张参考图上传失败，正在重试第 %d/%d 次（%s）", imageNumber, nextAttempt, totalAttempts, stage)
		return progressWriter.EmitReasoning(message)
	}
}

func isOpenAIImageUploadTransientError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var statusErr *openAIImageStatusError
	if errors.As(err, &statusErr) && statusErr != nil {
		switch statusErr.StatusCode {
		case http.StatusRequestTimeout, http.StatusTooManyRequests:
			return true
		default:
			return statusErr.StatusCode >= http.StatusInternalServerError
		}
	}
	return true
}

func sleepOpenAIImageUploadRetryBackoff(ctx context.Context, attempt int) error {
	delay := openAIImageUploadRetryBackoff(attempt)
	if delay <= 0 {
		return nil
	}
	if ctx == nil {
		time.Sleep(delay)
		return nil
	}
	timer := time.NewTimer(delay)
	defer func() {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func coalesceOpenAIFileName(value string, fallback string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return fallback
	}
	return value
}

func coalesceOpenAIImagePrompt(value string, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func buildOpenAIImageConversationRequest(parsed *OpenAIImagesRequest, parentMessageID string, uploads []openAIUploadedImage, backendModel string) map[string]any {
	promptText := openAIImagesOAuthBackendPrompt(parsed)
	if strings.TrimSpace(promptText) == "" {
		if len(uploads) > 0 {
			promptText = "Edit this image."
		} else {
			promptText = "Generate an image."
		}
	}

	// Separate image uploads from file uploads
	var imageUploads, fileUploads []openAIUploadedImage
	for _, upload := range uploads {
		if isOpenAIUploadedImageType(upload.MimeType) {
			imageUploads = append(imageUploads, upload)
		} else {
			fileUploads = append(fileUploads, upload)
		}
	}

	parts := []any{promptText}
	attachments := make([]map[string]any, 0, len(uploads))
	contentType := "text"
	if len(imageUploads) > 0 {
		parts = make([]any, 0, len(imageUploads)+1)
		for _, upload := range imageUploads {
			parts = append(parts, map[string]any{
				"content_type":  "image_asset_pointer",
				"asset_pointer": "file-service://" + upload.FileID,
				"size_bytes":    upload.FileSize,
				"width":         upload.Width,
				"height":        upload.Height,
			})
			attachment := map[string]any{
				"id":               upload.FileID,
				"upstream_file_id": upload.FileID,
				"mimeType":         upload.MimeType,
				"name":             upload.FileName,
				"size":             upload.FileSize,
			}
			if upload.Width > 0 {
				attachment["width"] = upload.Width
			}
			if upload.Height > 0 {
				attachment["height"] = upload.Height
			}
			attachments = append(attachments, attachment)
		}
		parts = append(parts, promptText)
		contentType = "multimodal_text"
	}

	// Add file attachments (txt, etc.) - they go in attachments only, not as parts
	for _, upload := range fileUploads {
		attachments = append(attachments, map[string]any{
			"id":               upload.FileID,
			"upstream_file_id": upload.FileID,
			"mimeType":         upload.MimeType,
			"name":             upload.FileName,
			"size":             upload.FileSize,
		})
	}

	metadata := map[string]any{
		"developer_mode_connector_ids": []any{},
		"selected_github_repos":        []any{},
		"selected_all_github_repos":    false,
		"system_hints":                 []string{"picture_v2"},
		"serialization_metadata": map[string]any{
			"custom_symbol_offsets": []any{},
		},
	}
	if len(attachments) > 0 {
		metadata["attachments"] = attachments
	}
	message := map[string]any{
		"id":     uuid.NewString(),
		"author": map[string]any{"role": "user"},
		"content": map[string]any{
			"content_type": contentType,
			"parts":        parts,
		},
		"metadata":    metadata,
		"create_time": float64(time.Now().UnixMilli()) / 1000,
	}

	return buildOpenAIImageConversationPayload(parentMessageID, backendModel, []any{message}, "")
}

func buildOpenAIImageConversationContinuationRequest(conversationID string, parentMessageID string, backendModel string) map[string]any {
	message := map[string]any{
		"id":     uuid.NewString(),
		"author": map[string]any{"role": "user"},
		"content": map[string]any{
			"content_type": "text",
			"parts":        []string{openAIImageBackendDirectGenerateReply},
		},
		"metadata": map[string]any{
			"developer_mode_connector_ids": []any{},
			"selected_github_repos":        []any{},
			"selected_all_github_repos":    false,
			"system_hints":                 []string{"picture_v2"},
			"serialization_metadata": map[string]any{
				"custom_symbol_offsets": []any{},
			},
		},
		"create_time": float64(time.Now().UnixMilli()) / 1000,
	}
	return buildOpenAIImageConversationPayload(parentMessageID, backendModel, []any{message}, conversationID)
}

func buildOpenAIImageConversationPayload(parentMessageID string, backendModel string, messages []any, conversationID string) map[string]any {
	payload := map[string]any{
		"action":                               "next",
		"client_prepare_state":                 "sent",
		"parent_message_id":                    parentMessageID,
		"model":                                fallbackOpenAIImageBackendModel(backendModel),
		"timezone_offset_min":                  openAITimezoneOffsetMinutes(),
		"timezone":                             openAITimezoneName(),
		"conversation_mode":                    map[string]any{"kind": "primary_assistant"},
		"enable_message_followups":             true,
		"system_hints":                         []string{"picture_v2"},
		"supports_buffering":                   true,
		"supported_encodings":                  []string{"v1"},
		"paragen_cot_summary_display_override": "allow",
		"force_parallel_switch":                "auto",
		"client_contextual_info":               openAIWebClientContextualInfo(DefaultOpenAIWebFingerprint()),
		"messages":                             messages,
	}
	if conversationID = strings.TrimSpace(conversationID); conversationID != "" {
		payload["conversation_id"] = conversationID
	}
	return payload
}

func isOpenAIUploadedImageType(mimeType string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(mimeType)), "image/")
}

func collectOpenAIUploadedImageIDs(items []openAIUploadedImage) map[string]struct{} {
	if len(items) == 0 {
		return nil
	}
	ids := make(map[string]struct{}, len(items))
	for _, item := range items {
		if id := strings.TrimSpace(item.FileID); id != "" {
			ids[id] = struct{}{}
		}
	}
	return ids
}

func openAIImagePointerMatchesInputFileID(pointer string, inputFileIDs map[string]struct{}) bool {
	pointer = strings.TrimSpace(pointer)
	if pointer == "" || len(inputFileIDs) == 0 {
		return false
	}
	for _, prefix := range []string{"file-service://", "sediment://"} {
		if strings.HasPrefix(pointer, prefix) {
			_, ok := inputFileIDs[strings.TrimSpace(strings.TrimPrefix(pointer, prefix))]
			return ok
		}
	}
	return false
}

func filterOpenAIImagePointerInfosByInputFileIDs(items []openAIImagePointerInfo, inputFileIDs map[string]struct{}) []openAIImagePointerInfo {
	if len(items) == 0 {
		return nil
	}
	filtered := make([]openAIImagePointerInfo, 0, len(items))
	for _, item := range items {
		if openAIImagePointerMatchesInputFileID(item.Pointer, inputFileIDs) {
			continue
		}
		filtered = append(filtered, item)
	}
	return mergeOpenAIImagePointerInfos(nil, filtered)
}

func splitOpenAIImagePointerInfos(items []openAIImagePointerInfo) ([]openAIImagePointerInfo, []openAIImagePointerInfo) {
	if len(items) == 0 {
		return nil, nil
	}
	immediate := make([]openAIImagePointerInfo, 0, len(items))
	rawPointers := make([]openAIImagePointerInfo, 0, len(items))
	for _, item := range items {
		switch {
		case normalizeOpenAIImageBase64(item.B64JSON) != "", strings.TrimSpace(item.DownloadURL) != "":
			immediate = append(immediate, item)
		case strings.TrimSpace(item.Pointer) != "":
			rawPointers = append(rawPointers, item)
		}
	}
	return mergeOpenAIImagePointerInfos(nil, immediate), mergeOpenAIImagePointerInfos(nil, rawPointers)
}

func extractOpenAIImageToolMessages(mapping map[string]any) []openAIImageToolMessage {
	if len(mapping) == 0 {
		return nil
	}
	out := make([]openAIImageToolMessage, 0, 4)
	for messageID, raw := range mapping {
		node, _ := raw.(map[string]any)
		if node == nil {
			continue
		}
		message, _ := node["message"].(map[string]any)
		if message == nil {
			continue
		}
		author, _ := message["author"].(map[string]any)
		metadata, _ := message["metadata"].(map[string]any)
		content, _ := message["content"].(map[string]any)
		if author == nil || metadata == nil || content == nil {
			continue
		}
		if role, _ := author["role"].(string); role != "tool" {
			continue
		}
		if asyncTaskType, _ := metadata["async_task_type"].(string); asyncTaskType != "image_gen" {
			continue
		}
		if contentType, _ := content["content_type"].(string); contentType != "multimodal_text" {
			continue
		}
		messageBytes, err := json.Marshal(message)
		if err != nil {
			continue
		}
		pointerInfos := collectOpenAIImagePointers(messageBytes)
		if len(pointerInfos) == 0 {
			continue
		}
		prompt := strings.TrimSpace(firstNonEmptyString(metadata["image_gen_title"], metadata["prompt"]))
		if prompt != "" {
			for i := range pointerInfos {
				if strings.TrimSpace(pointerInfos[i].Prompt) == "" {
					pointerInfos[i].Prompt = prompt
				}
			}
		}
		item := openAIImageToolMessage{
			MessageID:    messageID,
			PointerInfos: pointerInfos,
		}
		switch createTime := message["create_time"].(type) {
		case float64:
			item.CreateTime = createTime
		case int64:
			item.CreateTime = float64(createTime)
		case int:
			item.CreateTime = float64(createTime)
		}
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreateTime < out[j].CreateTime
	})
	return out
}

func pollOpenAIImageConversation(
	ctx context.Context,
	client *req.Client,
	headers http.Header,
	conversationID string,
	inputFileIDs map[string]struct{},
	optionsOrErrorBodyReadLimit ...any,
) ([]openAIImagePointerInfo, error) {
	conversationID = strings.TrimSpace(conversationID)
	if conversationID == "" {
		return nil, nil
	}
	timing, resolvedErrorBodyReadLimit := openAIImageBackendResolveTimingOptionsAndErrorLimit(optionsOrErrorBodyReadLimit...)
	var observers []func([]byte)
	var stopPolling func() bool
	var scope openAIImageBackendConversationScope
	for _, option := range optionsOrErrorBodyReadLimit {
		if observe, ok := option.(func([]byte)); ok && observe != nil {
			observers = append(observers, observe)
		}
		if stop, ok := option.(func() bool); ok {
			stopPolling = stop
		}
		if turn, ok := option.(openAIImageBackendConversationScope); ok {
			scope = turn
		}
	}
	if !openAIWebSandboxValidID(scope.UserMessageID) {
		return nil, fmt.Errorf("image conversation turn is not bound")
	}
	deadline := time.Now().Add(timing.PollTimeout)
	if contextDeadline, ok := ctx.Deadline(); ok && contextDeadline.Before(deadline) {
		deadline = contextDeadline
	}
	var (
		lastErr           error
		rawFallbackSeenAt time.Time
	)
	if timing.InitialPollDelay > 0 {
		if ok, err := sleepOpenAIImageConversationPoll(ctx, deadline, timing.InitialPollDelay); err != nil {
			return nil, err
		} else if !ok {
			return nil, fmt.Errorf("timed out waiting for image output")
		}
	}
	attempt := 0
	for time.Now().Before(deadline) {
		attempt++
		conversationURL := fmt.Sprintf("https://chatgpt.com/backend-api/conversation/%s", conversationID)
		resp, err := client.R().
			SetContext(ctx).
			SetHeaders(headerToMapForOpenAIBackendTarget(headers, conversationURL)).
			DisableAutoReadResponse().
			Get(conversationURL)
		if err != nil {
			lastErr = err
			sleepFor := openAIImageConversationRetrySleep(attempt, nil, timing)
			logOpenAIImageConversationPollRetry(conversationID, attempt, 0, "", "", sleepFor, err.Error())
			if ok, sleepErr := sleepOpenAIImageConversationPoll(ctx, deadline, sleepFor); sleepErr != nil {
				return nil, sleepErr
			} else if !ok {
				break
			}
			continue
		} else if resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices {
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, openAIEditableFileConversationDetailMaxBytes+1))
			_ = resp.Body.Close()
			if len(body) > openAIEditableFileConversationDetailMaxBytes {
				return nil, fmt.Errorf("conversation detail exceeds the response byte budget")
			}
			for _, observe := range observers {
				observe(body)
			}
			if readErr != nil {
				lastErr = readErr
				if ok, sleepErr := sleepOpenAIImageConversationPoll(ctx, deadline, timing.PollMinInterval); sleepErr != nil {
					return nil, sleepErr
				} else if !ok {
					break
				}
				continue
			}

			if stopPolling != nil && stopPolling() {
				return nil, nil
			}
			// Use the same strict turn/content evidence as streaming. The document
			// must prove current_node descends from the exact submitted user ID;
			// neither metadata nor other mapping branches can create artifacts.
			scoped := &openAIImageBackendEvidence{ConversationID: conversationID, UserMessageID: scope.UserMessageID, InputFileIDs: inputFileIDs}
			scoped.ObserveConversationDetail(body)
			var toolPointers []openAIImagePointerInfo
			for _, message := range scoped.activeMessages() {
				if openAIImageBackendMessageRole(message) == "tool" {
					toolPointers = mergeOpenAIImagePointerInfos(toolPointers, collectOpenAIImageBackendMessageAssets(message))
				}
			}
			toolPointers = filterOpenAIImagePointerInfosByInputFileIDs(toolPointers, inputFileIDs)
			if len(toolPointers) > 0 {
				return toolPointers, nil
			}
			genericPointers := scoped.ScopedAssets()
			immediatePointers, rawPointers := splitOpenAIImagePointerInfos(genericPointers)
			if len(immediatePointers) > 0 {
				return immediatePointers, nil
			}
			if len(rawPointers) > 0 {
				if rawFallbackSeenAt.IsZero() {
					rawFallbackSeenAt = time.Now()
				} else if time.Since(rawFallbackSeenAt) >= timing.RawFallbackDelay {
					return rawPointers, nil
				}
			} else {
				rawFallbackSeenAt = time.Time{}
			}
		} else {
			statusErr := newOpenAIImageStatusError(resp, "conversation poll failed", resolvedErrorBodyReadLimit)
			if isOpenAIImageTransientConversationPollError(statusErr) {
				lastErr = statusErr
				retryAfter := ""
				sleepFor := timing.PollMinInterval
				if typed, ok := statusErr.(*openAIImageStatusError); ok && typed != nil {
					retryAfter = strings.TrimSpace(typed.ResponseHeaders.Get("Retry-After"))
					if typed.StatusCode == http.StatusTooManyRequests || typed.StatusCode >= http.StatusInternalServerError {
						sleepFor = openAIImageConversationRetrySleep(attempt, typed.ResponseHeaders, timing)
					}
					logOpenAIImageConversationPollRetry(conversationID, attempt, typed.StatusCode, retryAfter, typed.RequestID, sleepFor, typed.Message)
				} else {
					logOpenAIImageConversationPollRetry(conversationID, attempt, 0, retryAfter, "", sleepFor, statusErr.Error())
				}
				if ok, sleepErr := sleepOpenAIImageConversationPoll(ctx, deadline, sleepFor); sleepErr != nil {
					return nil, sleepErr
				} else if !ok {
					break
				}
				continue
			}
			return nil, statusErr
		}

		if ok, sleepErr := sleepOpenAIImageConversationPoll(ctx, deadline, timing.PollMinInterval); sleepErr != nil {
			return nil, sleepErr
		} else if !ok {
			break
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("timed out waiting for image output")
	}
	return nil, lastErr
}

func isOpenAIImageTransientConversationPollError(err error) bool {
	if isOpenAIImageTransientConversationNotFoundError(err) {
		return true
	}
	var statusErr *openAIImageStatusError
	if !errors.As(err, &statusErr) || statusErr == nil {
		return false
	}
	return statusErr.StatusCode == http.StatusTooManyRequests || statusErr.StatusCode >= http.StatusInternalServerError
}

func openAIImageConversationRetrySleep(attempt int, headers http.Header, options ...openAIImageBackendTimingOptions) time.Duration {
	timing := defaultOpenAIImageBackendTimingOptions()
	if len(options) > 0 {
		timing = options[0].normalized()
	}
	if resetAt := parseRetryAfterResetTime(headers, time.Now()); resetAt != nil {
		sleepFor := time.Until(*resetAt)
		return floorOpenAIImageBackendRetrySleep(sleepFor, timing.PollMinInterval)
	}
	if attempt < 1 {
		attempt = 1
	}
	shift := attempt
	if shift > 4 {
		shift = 4
	}
	sleepFor := timing.RetryBackoffBase * time.Duration(1<<shift)
	if timing.RetryBackoffMax > 0 && sleepFor > timing.RetryBackoffMax {
		sleepFor = timing.RetryBackoffMax
	}
	return floorOpenAIImageBackendRetrySleep(sleepFor, timing.PollMinInterval)
}

func floorOpenAIImageBackendRetrySleep(sleepFor, minInterval time.Duration) time.Duration {
	if minInterval <= 0 {
		minInterval = openAIImageConversationPollInterval
	}
	if sleepFor < minInterval {
		return minInterval
	}
	return sleepFor
}

func sleepOpenAIImageConversationPoll(ctx context.Context, deadline time.Time, sleepFor time.Duration) (bool, error) {
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return false, nil
	}
	if sleepFor > remaining {
		sleepFor = remaining
	}
	if sleepFor <= 0 {
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		default:
			return true, nil
		}
	}
	timer := time.NewTimer(sleepFor)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case <-timer.C:
		return true, nil
	}
}

func logOpenAIImageConversationPollRetry(conversationID string, attempt int, status int, retryAfter string, requestID string, sleepFor time.Duration, detail string) {
	logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Backend image conversation poll retry attempt=%d status=%d sleep_ms=%d", attempt, status, sleepFor.Milliseconds())
}

func isOpenAIImageConversationPollStatusError(err error) bool {
	var statusErr *openAIImageStatusError
	if !errors.As(err, &statusErr) || statusErr == nil {
		return false
	}
	requestURL := strings.ToLower(strings.TrimSpace(statusErr.URL))
	const conversationPath = "/backend-api/conversation/"
	pathIndex := strings.Index(requestURL, conversationPath)
	if pathIndex < 0 {
		return false
	}
	pathSuffix := requestURL[pathIndex+len(conversationPath):]
	if queryIndex := strings.IndexAny(pathSuffix, "?#"); queryIndex >= 0 {
		pathSuffix = pathSuffix[:queryIndex]
	}
	pathSuffix = strings.Trim(pathSuffix, "/")
	if pathSuffix == "" || strings.Contains(pathSuffix, "/") {
		return false
	}
	if statusErr.StatusCode == http.StatusTooManyRequests {
		return true
	}
	msg := strings.ToLower(strings.TrimSpace(statusErr.Message))
	return strings.Contains(msg, "conversation poll") || strings.Contains(msg, "conversation document")
}

func buildOpenAIImageImagesResponseBody(
	ctx context.Context,
	client *req.Client,
	headers http.Header,
	conversationID string,
	pointers []openAIImagePointerInfo,
	responseFormat string,
) ([]byte, int, error) {
	items, err := resolveOpenAIImageBackendOutputItems(ctx, client, headers, conversationID, pointers, responseFormat, openAIImageBackendErrorBodyReadLimit())
	if err != nil {
		return nil, 0, err
	}
	return buildOpenAIImageImagesResponseBodyFromItems(items)
}

func resolveOpenAIImageBackendOutputItems(
	ctx context.Context,
	client *req.Client,
	headers http.Header,
	conversationID string,
	pointers []openAIImagePointerInfo,
	responseFormat string,
	errorBodyReadLimit int64,
	timingOptions ...openAIImageBackendTimingOptions,
) ([]openAIImageOutputItem, error) {
	resolvedErrorBodyReadLimit := openAIImageBackendErrorBodyReadLimit(errorBodyReadLimit)
	timing := defaultOpenAIImageBackendTimingOptions()
	if len(timingOptions) > 0 {
		timing = timingOptions[0].normalized()
	}
	format := strings.ToLower(strings.TrimSpace(responseFormat))
	if format == "" {
		format = "b64_json"
	}
	progressWriter := OpenAIResponsesImageProgressWriterFromContext(ctx)
	downloadCurrent, _ := ctx.Value(openAIImageBackendDownloadProgressContextKey{}).(*int)
	if downloadCurrent == nil {
		downloadCurrent = new(int)
	}
	items := make([]openAIImageOutputItem, 0, len(pointers))
	for _, pointer := range pointers {
		if progressWriter != nil && openAIImagePointerNeedsDownload(pointer) {
			(*downloadCurrent)++
			if err := progressWriter.EmitReasoning(fmt.Sprintf("下载第 %d 张结果图", *downloadCurrent)); err != nil {
				return items, err
			}
		}
		data, err := resolveOpenAIImageBytes(ctx, client, headers, conversationID, pointer, resolvedErrorBodyReadLimit, timing)
		if err != nil {
			return items, err
		}
		if budget := openAIImageBackendDownloadBudget(ctx); budget != nil && !openAIImagePointerNeedsDownload(pointer) {
			if int64(len(data)) > budget.Limits.DownloadBytes-budget.Downloaded {
				return items, openAIWebSandboxFailure("download_limit")
			}
			budget.Downloaded += int64(len(data))
		}
		b64 := base64.StdEncoding.EncodeToString(data)
		mimeType := strings.TrimSpace(pointer.MimeType)
		if mimeType == "" {
			mimeType = http.DetectContentType(data)
		}
		if !strings.HasPrefix(strings.ToLower(mimeType), "image/") {
			mimeType = "image/png"
		}
		item := openAIImageOutputItem{
			OutputFormat: openAIImageOutputFormatFromMimeType(mimeType),
		}
		if budget := openAIImageBackendDownloadBudget(ctx); budget != nil {
			verified, verifyErr := budget.verifyImage(data, "generated-image")
			if verifyErr != nil {
				return items, verifyErr
			}
			mimeType = verified.MIMEType
			item.OutputFormat = openAIImageOutputFormatFromMimeType(mimeType)
			item.Size = fmt.Sprintf("%dx%d", verified.Width, verified.Height)
			item.FrameCount = verified.FrameCount
			item.FrameDurationsMS = append([]int(nil), verified.FrameDurationsMS...)
		} else {
			item.Size = detectOpenAIImageResultSize(b64)
		}
		if format == "url" {
			item.URL = "data:" + mimeType + ";base64," + b64
		} else {
			item.B64JSON = b64
		}
		if revisedPrompt := strings.TrimSpace(pointer.Prompt); revisedPrompt != "" {
			item.RevisedPrompt = revisedPrompt
		}
		items = append(items, item)
	}
	return items, nil
}

func buildOpenAIImageImagesResponseBodyFromItems(items []openAIImageOutputItem) ([]byte, int, error) {
	type responseItem struct {
		B64JSON          string `json:"b64_json,omitempty"`
		URL              string `json:"url,omitempty"`
		RevisedPrompt    string `json:"revised_prompt,omitempty"`
		FrameCount       int    `json:"frame_count,omitempty"`
		FrameDurationsMS []int  `json:"frame_durations_ms,omitempty"`
	}
	responseItems := make([]responseItem, 0, len(items))
	for _, item := range items {
		responseItems = append(responseItems, responseItem{
			B64JSON:          item.B64JSON,
			URL:              item.URL,
			RevisedPrompt:    item.RevisedPrompt,
			FrameCount:       item.FrameCount,
			FrameDurationsMS: item.FrameDurationsMS,
		})
	}
	payload := map[string]any{
		"created": time.Now().Unix(),
		"data":    responseItems,
	}
	body, err := marshalOpenAIImageJSON(payload)
	if err != nil {
		return nil, 0, err
	}
	return body, len(responseItems), nil
}

func openAIImageOutputFormatFromMimeType(mimeType string) string {
	mimeType = strings.ToLower(strings.TrimSpace(strings.SplitN(mimeType, ";", 2)[0]))
	if !strings.HasPrefix(mimeType, "image/") {
		return "png"
	}
	format := strings.TrimPrefix(mimeType, "image/")
	switch format {
	case "jpeg":
		return "jpg"
	case "png", "webp", "gif":
		return format
	case "svg+xml":
		return "svg"
	default:
		return "png"
	}
}

func handleOpenAIImageBackendError(resp *req.Response, errorBodyReadLimit int64) error {
	return newOpenAIImageStatusError(resp, "backend-api request failed", errorBodyReadLimit)
}

func newOpenAIImageSyntheticStatusError(origin GatewayFailureOrigin, statusCode int, message string, requestURL string) *openAIImageStatusError {
	message = sanitizeUpstreamErrorMessage(strings.TrimSpace(message))
	if message == "" {
		message = "openai image backend request failed"
	}
	var body []byte
	if payload, err := json.Marshal(map[string]string{"detail": message}); err == nil {
		body = payload
	}
	return &openAIImageStatusError{
		Origin:       origin,
		StatusCode:   statusCode,
		Message:      message,
		ResponseBody: body,
		URL:          strings.TrimSpace(requestURL),
		Phase:        normalizeOpenAIImageStatusPhase(message),
	}
}

func (s *OpenAIGatewayService) wrapOpenAIImageBackendError(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	err error,
) error {
	if err == nil {
		return nil
	}
	if evidence := openAIImageBackendEvidenceFromContext(ctx); evidence != nil {
		if classified := s.classifyOpenAIImageBackendAttemptError(ctx, account, evidence, err); classified != nil {
			return classified
		}
	}
	var rateLimitErr *openAIImageBackendRateLimitError
	if errors.As(err, &rateLimitErr) && rateLimitErr != nil {
		s.markOpenAIImageBackendLoginRateLimitedUntil(ctx, account, rateLimitErr.ResetsAt)
		message := fmt.Sprintf("账号已达到免费生图上限，reset=%s", rateLimitErr.ResetsAt.Format(time.RFC3339Nano))
		if progressWriter := OpenAIResponsesImageProgressWriterFromContext(ctx); progressWriter != nil {
			_ = progressWriter.EmitReasoning(message)
		}
		return &UpstreamFailoverError{
			Origin:        GatewayFailureOriginUpstream,
			StatusCode:    http.StatusTooManyRequests,
			Phase:         "conversation_stream",
			Reason:        "image_generation_quota",
			ClientMessage: message,
			Cause:         err,
		}
	}

	var statusErr *openAIImageStatusError
	if !errors.As(err, &statusErr) || statusErr == nil {
		// Non-status errors (stream parse failures, no downloadable images, etc.)
		// still need ops error logging for diagnostics.
		if c != nil && account != nil {
			errMsg := sanitizeUpstreamErrorMessage(err.Error())
			appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
				Platform:    account.Platform,
				AccountID:   account.ID,
				AccountName: account.Name,
				Kind:        "request_error",
				Message:     errMsg,
			})
			setOpsUpstreamError(c, 0, errMsg, "")
		}
		return err
	}

	upstreamMsg := sanitizeUpstreamErrorMessage(statusErr.Message)
	upstreamDetail := ""
	if s != nil && s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
		maxBytes := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
		if maxBytes <= 0 {
			maxBytes = 2048
		}
		upstreamDetail, _ = sanitizeErrorBodyForStorage(string(statusErr.ResponseBody), maxBytes)
	}
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		Platform:             account.Platform,
		AccountID:            account.ID,
		AccountName:          account.Name,
		UpstreamStatusCode:   statusErr.StatusCode,
		UpstreamRequestID:    statusErr.RequestID,
		UpstreamURL:          safeUpstreamURL(statusErr.URL),
		Stage:                strings.TrimSpace(statusErr.Phase),
		UpstreamResponseBody: upstreamDetail,
		Kind:                 "request_error",
		Message:              upstreamMsg,
	})
	setOpsUpstreamError(c, statusErr.StatusCode, upstreamMsg, upstreamDetail)

	if s.shouldFailoverOpenAIUpstreamResponse(account, statusErr.StatusCode, upstreamMsg, statusErr.ResponseBody) {
		isConversationPoll429 := statusErr.StatusCode == http.StatusTooManyRequests && isOpenAIImageConversationPollStatusError(statusErr)
		appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
			Platform:             account.Platform,
			AccountID:            account.ID,
			AccountName:          account.Name,
			UpstreamStatusCode:   statusErr.StatusCode,
			UpstreamRequestID:    statusErr.RequestID,
			UpstreamURL:          safeUpstreamURL(statusErr.URL),
			Stage:                strings.TrimSpace(statusErr.Phase),
			UpstreamResponseBody: upstreamDetail,
			Kind:                 "failover",
			Message:              upstreamMsg,
		})
		retryableOnSameAccount := ShouldRetryFailoverOnSameAccount(account, statusErr.StatusCode)
		if strings.Contains(strings.ToLower(statusErr.Message), "unsupported challenge") {
			retryableOnSameAccount = false
		}
		failoverHeaders := statusErr.ResponseHeaders.Clone()
		if failoverHeaders == nil {
			failoverHeaders = http.Header{}
		}
		failoverHeaders.Set(openAIImageDiagnosticUpstreamURLHeader, safeUpstreamURL(statusErr.URL))
		failoverHeaders.Set(openAIImageDiagnosticUpstreamPhaseHeader, strings.TrimSpace(statusErr.Phase))
		if requestID := strings.TrimSpace(statusErr.RequestID); requestID != "" && strings.TrimSpace(failoverHeaders.Get("x-request-id")) == "" {
			failoverHeaders.Set("x-request-id", requestID)
		}
		var failoverErr *UpstreamFailoverError
		if s.rateLimitService != nil && !isConversationPoll429 {
			failoverErr = s.newOpenAIImagesUpstreamFailoverError(
				ctx,
				account,
				statusErr.StatusCode,
				failoverHeaders,
				statusErr.ResponseBody,
				"",
				retryableOnSameAccount,
			)
		} else {
			failoverErr = openAIImagesUpstreamFailoverErrorFromHTTP(
				statusErr.StatusCode,
				failoverHeaders,
				statusErr.ResponseBody,
				retryableOnSameAccount,
			)
		}
		failoverErr.Origin = statusErr.Origin
		return failoverErr
	}

	return statusErr
}

// markOpenAIImageBackendLoginRateLimited 标记 backend login 账号为限流状态（5 小时窗口）。
// ChatGPT 免费账号每日生图有次数限制，触发后需等待约 5 小时恢复。
func (s *OpenAIGatewayService) markOpenAIImageBackendLoginRateLimited(ctx context.Context, account *Account) {
	if account == nil {
		return
	}
	const backendImageRateLimitWindow = 5 * time.Hour
	resetAt := time.Now().Add(backendImageRateLimitWindow)
	s.markOpenAIImageBackendLoginRateLimitedUntil(ctx, account, resetAt)
}

// markOpenAIImageBackendLoginRateLimitedUntil 标记 backend login 账号为限流状态，直到指定时间 + 10 分钟缓冲。
func (s *OpenAIGatewayService) markOpenAIImageBackendLoginRateLimitedUntil(ctx context.Context, account *Account, resetsAt time.Time) {
	s.markOpenAIImageBackendLoginRateLimitedUntilWithBuffer(ctx, account, resetsAt, 10*time.Minute, "stream_detected_free_plan_limit")
}

// markOpenAIImageBackendLoginRateLimitedByInit 按 ChatGPT init 返回的 reset_after 精确冷却。
func (s *OpenAIGatewayService) markOpenAIImageBackendLoginRateLimitedByInit(ctx context.Context, account *Account, resetsAt time.Time) {
	s.markOpenAIImageBackendLoginRateLimitedUntilWithBuffer(ctx, account, resetsAt, 0, "chatgpt_init_limit")
}

func (s *OpenAIGatewayService) markOpenAIImageBackendLoginRateLimitedUntilWithBuffer(ctx context.Context, account *Account, resetsAt time.Time, buffer time.Duration, reason string) {
	if s == nil || account == nil || !isOpenAIBackendOnlyWebAccount(account) || resetsAt.IsZero() {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	resetAt := resetsAt.Add(buffer)
	s.markOpenAIImageBackendLoginModelCooldown(ctx, account, resetAt, reason)
}

func (s *OpenAIGatewayService) openAILoginImageRequestCooldownSeconds(ctx context.Context) int {
	if s != nil && s.settingService != nil {
		settings := s.settingService.getGatewayForwardingSettings(ctx)
		return NormalizeOpenAILoginImageRequestCooldownSeconds(settings.openAILoginImageRequestCooldownSeconds)
	}
	return defaultOpenAILoginImageRequestCooldownSeconds()
}

func (s *OpenAIGatewayService) markOpenAIImageBackendLoginRequestCooldown(ctx context.Context, account *Account) {
	if s == nil || account == nil || !isOpenAIBackendOnlyWebAccount(account) {
		return
	}
	cooldownSeconds := s.openAILoginImageRequestCooldownSeconds(ctx)
	if cooldownSeconds <= 0 {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	until := time.Now().Add(time.Duration(cooldownSeconds) * time.Second)
	reason := fmt.Sprintf("openai login image request cooldown (%ds)", cooldownSeconds)
	s.markOpenAIImageBackendLoginModelCooldown(ctx, account, until, reason)
}

func (s *OpenAIGatewayService) markOpenAIImageBackendLoginModelCooldown(ctx context.Context, account *Account, until time.Time, reason string) {
	if s == nil || account == nil || !isOpenAIBackendOnlyWebAccount(account) || until.IsZero() {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if account.Extra == nil {
		account.Extra = make(map[string]any)
	}
	limits, _ := account.Extra[modelRateLimitsKey].(map[string]any)
	if limits == nil {
		limits = make(map[string]any)
	}
	limits[openAIImageGenerationRateLimitKey] = map[string]any{
		"rate_limit_reset_at": until.Format(time.RFC3339),
		"reason":              reason,
	}
	account.Extra[modelRateLimitsKey] = limits
	if s.schedulerSnapshot != nil {
		if err := s.schedulerSnapshot.UpdateAccountInCache(ctx, account); err != nil {
			logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Backend login image cooldown cache update failed: account_id=%d error=%v", account.ID, err)
		}
	}
	repo := s.accountRepo
	if repo == nil && s.rateLimitService != nil {
		repo = s.rateLimitService.accountRepo
	}
	if repo == nil {
		return
	}
	updateCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := repo.SetModelRateLimit(updateCtx, account.ID, openAIImageGenerationRateLimitKey, until, reason); err != nil {
		logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Backend login image cooldown persist failed: account_id=%d error=%v", account.ID, err)
	}
}

const chatgptInitProbeImageReferenceFreshThrottleKey = "image_reference_fresh"

// maybeProbeChatGPTInit 在账号节流允许时，主动拉取 chatgpt init 刷新 free 账号的
// blocked_features / limits_progress 缓存到 account.extra。失败只记录日志，不影响主流程。
func (s *OpenAIGatewayService) maybeProbeChatGPTInit(ctx context.Context, client *req.Client, headers http.Header, account *Account) {
	s.maybeProbeChatGPTInitWithThrottleKey(ctx, client, headers, account, "")
}

func (s *OpenAIGatewayService) maybeProbeChatGPTInitForRequest(ctx context.Context, client *req.Client, headers http.Header, account *Account, parsed *OpenAIImagesRequest) {
	if s == nil || account == nil || client == nil {
		return
	}
	now := time.Now()
	throttleKey := ""
	if openAIImagesReferenceInputCount(parsed) > 0 && chatgptInitSnapshotStaleForImageReference(account, now) {
		throttleKey = chatgptInitProbeImageReferenceFreshThrottleKey
	}
	s.maybeProbeChatGPTInitWithThrottleKey(ctx, client, headers, account, throttleKey)
}

func chatgptInitSnapshotStaleForImageReference(account *Account, now time.Time) bool {
	updatedAt := account.ChatGPTFreeInitUpdatedAt()
	if updatedAt == nil {
		return true
	}
	if updatedAt.After(now) {
		return false
	}
	return now.Sub(*updatedAt) >= chatgptInitProbeMinInterval
}

func (s *OpenAIGatewayService) maybeProbeChatGPTInitWithThrottleKey(ctx context.Context, client *req.Client, headers http.Header, account *Account, throttleKey string) {
	if s == nil || account == nil || client == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if !s.getChatGPTInitProbeThrottle().AllowWithKey(account.ID, time.Now(), throttleKey) {
		return
	}
	offsetMinutes := -480
	if zone := openAIImageBackendTimezoneFromContext(ctx); zone != nil {
		offsetMinutes = zone.OffsetMinutes
	}
	observedAt := time.Now()
	resp, err := probeOpenAIChatGPTInitWithOffset(ctx, client, headers, offsetMinutes)
	if err != nil {
		logger.LegacyPrintf(
			"service.openai_gateway",
			"[OpenAI] Backend image chatgpt-init probe failed account=%d err=%v",
			account.ID, err,
		)
		return
	}
	updates := preserveChatGPTLimitsProgress(account.Extra, buildOpenAIChatGPTInitExtraUpdates(resp, observedAt))
	mergeAccountExtra(account, updates)
	if s.accountRepo == nil {
		return
	}
	updateCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := s.accountRepo.UpdateExtra(updateCtx, account.ID, updates); err != nil {
		logger.LegacyPrintf(
			"service.openai_gateway",
			"[OpenAI] Backend image chatgpt-init persist failed account=%d err=%v",
			account.ID, err,
		)
	}
}

type openAIChatGPTInitLimitDecision struct {
	Feature         string
	Description     string
	ResetAt         time.Time
	ShouldFailover  bool
	ShouldRateLimit bool
	Reason          string
	RequestedUnits  int
	Remaining       *float64
}

func (decision openAIChatGPTInitLimitDecision) clientMessage() string {
	remaining, reset := "unknown", "unknown"
	if decision.Remaining != nil {
		remaining = fmt.Sprintf("%g", *decision.Remaining)
	}
	if !decision.ResetAt.IsZero() {
		reset = decision.ResetAt.UTC().Format(time.RFC3339Nano)
	}
	message := fmt.Sprintf("本地配额预检: feature=%s requested=%d remaining=%s reset=%s reason=%s",
		decision.Feature, decision.RequestedUnits, remaining, reset, decision.Reason)
	// Descriptions are optional upstream text, not the source of the decision.
	// Redact credentials before bounding and flattening the supplemental text.
	if description, _ := sanitizeErrorBodyForStorage(decision.Description, 256); description != "" {
		message += " description=" + strings.Join(strings.Fields(description), " ")
	}
	return message
}

// chatgptFreeBlockedForRequest 基于 account.extra 里缓存的 chatgpt init 快照，
// 预判当前请求是否会因为 image_gen / file_upload 额度耗尽而失败。
//
// 返回：
//   - resetAt：耗尽功能的重置时间
//   - reason：耗尽功能名（image_gen / file_upload）；无则为空
//   - description：进度提示文案（取 blocked_features 的 title 或 description）
func (s *OpenAIGatewayService) chatgptFreeBlockedForRequest(account *Account, parsed *OpenAIImagesRequest, now time.Time) (time.Time, string, string) {
	decision := s.chatgptFreeLimitDecisionForRequest(account, parsed, now)
	if !decision.ShouldFailover {
		return time.Time{}, "", ""
	}
	return decision.ResetAt, decision.Feature, decision.Description
}

func (s *OpenAIGatewayService) chatgptFreeLimitDecisionForRequest(account *Account, parsed *OpenAIImagesRequest, now time.Time) openAIChatGPTInitLimitDecision {
	if account == nil || parsed == nil {
		return openAIChatGPTInitLimitDecision{}
	}
	if now.IsZero() {
		now = time.Now()
	}
	imageUnits := parsed.N
	if imageUnits <= 0 {
		imageUnits = 1
	}
	referenceUnits := openAIImagesReferenceInputCount(parsed)
	if referenceUnits > 0 {
		if decision := chatgptFreeFeatureDecision(account, chatgptInitFeatureFileUpload, referenceUnits, now); decision.ShouldFailover {
			return decision
		}
		if strings.EqualFold(strings.TrimSpace(parsed.OutputFormat), "svg") {
			return openAIChatGPTInitLimitDecision{}
		}
		return chatgptFreeFeatureExhaustedDecision(account, chatgptInitFeatureImageGen, imageUnits, now)
	}
	if strings.EqualFold(strings.TrimSpace(parsed.OutputFormat), "svg") {
		return openAIChatGPTInitLimitDecision{}
	}
	return chatgptFreeFeatureDecision(account, chatgptInitFeatureImageGen, imageUnits, now)
}

func chatgptFreeFeatureDecision(account *Account, feature string, requestedUnits int, now time.Time) openAIChatGPTInitLimitDecision {
	remaining, _, _, blocked := account.ChatGPTFreeFeatureSnapshot(feature)
	var resetAt *time.Time
	if account != nil {
		// Inactive blocked resets are historical display data. Active entries
		// use their normalized deadline; explicit null means unknown, while a
		// missing legacy key retains the limits_progress fallback.
		resetKey := "chatgpt_limits_" + feature + "_reset_at"
		if blocked {
			blockedResetKey := "chatgpt_blocked_" + feature + "_resets_at"
			if _, present := account.Extra[blockedResetKey]; present {
				resetKey = blockedResetKey
			}
		}
		if raw, ok := account.Extra[resetKey].(string); ok {
			if parsed, err := parseChatGPTInitTime(raw); err == nil {
				resetAt = &parsed
			}
		}
	}
	if resetAt != nil && !now.Before(*resetAt) {
		return openAIChatGPTInitLimitDecision{}
	}
	decision := openAIChatGPTInitLimitDecision{
		Feature:        feature,
		Description:    chatgptFreeBlockedDescription(account, feature),
		RequestedUnits: requestedUnits,
		Remaining:      remaining,
	}
	if resetAt != nil {
		decision.ResetAt = *resetAt
	}
	resetInFuture := resetAt != nil && now.Before(*resetAt)
	if blocked {
		decision.ShouldFailover = true
		decision.ShouldRateLimit = resetInFuture
		decision.Reason = "blocked_feature"
		return decision
	}
	if remaining == nil {
		return openAIChatGPTInitLimitDecision{}
	}
	if requestedUnits > 0 && float64(requestedUnits) > *remaining {
		decision.ShouldFailover = true
		decision.ShouldRateLimit = false
		decision.Reason = "request_exceeds_remaining"
		return decision
	}
	return openAIChatGPTInitLimitDecision{}
}

func chatgptFreeFeatureExhaustedDecision(account *Account, feature string, requestedUnits int, now time.Time) openAIChatGPTInitLimitDecision {
	decision := chatgptFreeFeatureDecision(account, feature, requestedUnits, now)
	if !decision.ShouldFailover {
		return openAIChatGPTInitLimitDecision{}
	}
	if decision.Reason == "request_exceeds_remaining" {
		return openAIChatGPTInitLimitDecision{}
	}
	return decision
}

// chatgptFreeBlockedDescription 优先取 blocked_features 里的 title，其次 description。
func chatgptFreeBlockedDescription(account *Account, feature string) string {
	if account == nil || len(account.Extra) == 0 {
		return ""
	}
	if raw, ok := account.Extra["chatgpt_blocked_"+feature+"_title"]; ok {
		if str, ok := raw.(string); ok && strings.TrimSpace(str) != "" {
			return str
		}
	}
	if raw, ok := account.Extra["chatgpt_blocked_"+feature+"_description"]; ok {
		if str, ok := raw.(string); ok && strings.TrimSpace(str) != "" {
			return str
		}
	}
	return ""
}
